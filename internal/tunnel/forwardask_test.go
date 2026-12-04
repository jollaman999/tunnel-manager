package tunnel

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// startSilentForwardSSHServer completes the SSH handshake and then leaves the
// request to open a forwarded port unanswered, neither granting nor refusing
// it, which is a server that went quiet between the handshake and the forward.
// Each connection that asked is handed over on the channel once it has, so a
// test can act while the request is outstanding and see when the connection
// ends.
func startSilentForwardSSHServer(t *testing.T) (string, <-chan *ssh.ServerConn) {
	t.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate host key: %v", err)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("failed to create signer: %v", err)
	}

	config := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
			return nil, nil
		},
	}
	config.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	var mu sync.Mutex
	var conns []net.Conn

	t.Cleanup(func() {
		_ = ln.Close()

		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})

	asked := make(chan *ssh.ServerConn, 16)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()

			go func(conn net.Conn) {
				serverConn, chans, reqs, err := ssh.NewServerConn(conn, config)
				if err != nil {
					_ = conn.Close()
					return
				}

				go func() {
					for newChannel := range chans {
						_ = newChannel.Reject(ssh.Prohibited, "no channels here")
					}
				}()

				for req := range reqs {
					if req.Type != "tcpip-forward" {
						continue
					}

					select {
					case asked <- serverConn:
					default:
					}
				}
			}(conn)
		}
	}()

	return ln.Addr().String(), asked
}

// waitForwardAsked waits for the tunnel to have asked for the forwarded port
// and hands back the server side of the connection it asked on.
func waitForwardAsked(t *testing.T, asked <-chan *ssh.ServerConn) *ssh.ServerConn {
	t.Helper()

	select {
	case serverConn := <-asked:
		return serverConn
	case <-time.After(5 * time.Second):
		t.Fatal("the tunnel never asked the SSH server for the forwarded port")
		return nil
	}
}

// connectionEnded reports whether the server side of a connection ends within
// timeout, which it does once the client closed it.
func connectionEnded(serverConn *ssh.ServerConn, timeout time.Duration) bool {
	ended := make(chan struct{})
	go func() {
		_ = serverConn.Wait()
		close(ended)
	}()

	select {
	case <-ended:
		return true
	case <-time.After(timeout):
		return false
	}
}

// TestStopEndsAStartWaitingOnTheForwardRequest stops a tunnel while its SSH
// server sits on the request for the forwarded port. Stop finds no client to
// close at that point, since the client is kept on the tunnel only once a
// forward is open, so the wait has to end on the stop itself: Start returns and
// the connection is closed, rather than both staying until the server answers
// or TCP gives up. The dial bound is set far past the wait of the test, so it
// is the stop that ends the request and not the bound.
func TestStopEndsAStartWaitingOnTheForwardRequest(t *testing.T) {
	m := newSSHTestManager(t, 1)
	serverAddr, asked := startSilentForwardSSHServer(t)
	tun, tunnel := newSSHTestTunnel(t, serverAddr)
	tun.Config.Timeout = time.Minute

	returned := make(chan struct{})
	go func() {
		tun.Start(m, tunnel)
		close(returned)
	}()

	serverConn := waitForwardAsked(t, asked)

	_ = tun.Stop(m)

	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("Start did not return after Stop, it is still waiting for the SSH server " +
			"to answer the request for the forwarded port")
	}

	if !connectionEnded(serverConn, 3*time.Second) {
		t.Fatal("the connection that asked for the forwarded port is still open after Stop")
	}
}

// TestAnUnansweredForwardRequestFailsTheAttempt leaves the request for the
// forwarded port unanswered with no stop coming. The attempt fails once the
// dial bound of the tunnel has passed, the connection it was made on is closed,
// and the row says the wait timed out, under the code of a timeout and not as
// a refusal of the port, since the server never said no.
func TestAnUnansweredForwardRequestFailsTheAttempt(t *testing.T) {
	m := newSSHTestManager(t, 1)
	serverAddr, asked := startSilentForwardSSHServer(t)
	tun, tunnel := newSSHTestTunnel(t, serverAddr)
	tun.Config.Timeout = 300 * time.Millisecond

	returned := make(chan struct{})
	go func() {
		tun.Start(m, tunnel)
		close(returned)
	}()
	defer func() {
		_ = tun.Stop(m)

		select {
		case <-returned:
		case <-time.After(5 * time.Second):
			t.Error("Start did not return after Stop")
		}
	}()

	serverConn := waitForwardAsked(t, asked)

	if !connectionEnded(serverConn, tun.Config.Timeout+3*time.Second) {
		t.Fatalf("the connection is still open %v after it asked for the forwarded port, "+
			"the request is waited on with no bound", tun.Config.Timeout+3*time.Second)
	}

	var status, lastError, code, kind string
	var args map[string]string

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tun.tunnelMu.Lock()
		status, lastError, code, kind = tunnel.Status, tunnel.LastError, tunnel.LastErrorCode, tunnel.ErrorKind
		args = tunnel.LastErrorArgs
		tun.tunnelMu.Unlock()

		if status == "error" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if status != "error" {
		t.Fatalf("status = %q after the forward request timed out, want %q", status, "error")
	}
	if code != FailureTimedOut {
		t.Fatalf("last_error_code = %q, want %q (last_error %q)", code, FailureTimedOut, lastError)
	}
	if args["detail"] != lastError {
		t.Fatalf("detail = %q, want the last error %q word for word", args["detail"], lastError)
	}
	if kind != "" {
		t.Fatalf("error_kind = %q, want none: the server did not refuse the port", kind)
	}
}
