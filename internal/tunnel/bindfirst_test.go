package tunnel

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

// heldPortRetries is how many attempts the tests on a held port wait for. Each
// of them, made in the order of connecting first, was a login to the Host.
const heldPortRetries = 5

// holdLoopbackPair holds port on 127.0.0.1 and, where this machine has IPv6,
// on ::1, which is another program on both halves of a loopback pair.
func holdLoopbackPair(t *testing.T, port int) {
	t.Helper()

	addresses := []struct{ network, address string }{{"tcp4", "127.0.0.1"}}
	if ipv6LoopbackAvailable() {
		addresses = append(addresses, struct{ network, address string }{"tcp6", "::1"})
	}

	for _, a := range addresses {
		ln, err := net.Listen(a.network, net.JoinHostPort(a.address, strconv.Itoa(port)))
		if err != nil {
			t.Fatalf("failed to hold %s on port %d: %v", a.address, port, err)
		}
		t.Cleanup(func() {
			_ = ln.Close()
		})
	}
}

// bindFirstSubject is a local forward or a SOCKS5 proxy on a loopback pair, as
// the tests below drive either of them.
type bindFirstSubject struct {
	start     func()
	stop      func()
	retries   func() int
	lastError func() string
	// carried runs one exchange through a client that connected to the
	// local port before the SSH connection stood, and returns the answer.
	carried func(t *testing.T, conn net.Conn) string
}

// bindFirstSubjects builds the local forward and the SOCKS5 proxy of host on
// port, both carried to an echo service, with interval as their wait between
// attempts and its ceiling.
func bindFirstSubjects(t *testing.T, host *models.Host, config *ssh.ClientConfig, port int,
	interval time.Duration) map[string]func() bindFirstSubject {
	t.Helper()

	targetIP, targetPort := startEchoService(t, "echo:")

	return map[string]func() bindFirstSubject{
		"local forward": func() bindFirstSubject {
			f, err := newLocalTunnel(&models.LocalForward{
				Number: 1, HostID: host.ID, BindScope: models.BindScopeLoopback, LocalPort: port,
				TargetAddress: targetIP, TargetPort: targetPort,
			}, host, config, interval, zap.NewNop())
			if err != nil {
				t.Fatalf("failed to build the forward: %v", err)
			}
			f.maxInterval = interval

			return bindFirstSubject{
				start:     f.Start,
				stop:      f.Stop,
				retries:   func() int { return f.snapshot().RetryCount },
				lastError: func() string { return f.snapshot().LastError },
				carried: func(t *testing.T, conn net.Conn) string {
					t.Helper()

					return socksExchange(t, conn, "early")
				},
			}
		},
		"socks": func() bindFirstSubject {
			proxyHost := *host
			proxyHost.SocksEnabled = true
			proxyHost.SocksPort = port
			proxyHost.SocksBindScope = models.BindScopeLoopback

			p, err := newSocksTunnel(&proxyHost, config, interval, zap.NewNop())
			if err != nil {
				t.Fatalf("failed to build the proxy: %v", err)
			}
			p.maxInterval = interval

			return bindFirstSubject{
				start:     p.Start,
				stop:      p.Stop,
				retries:   func() int { return p.snapshot().RetryCount },
				lastError: func() string { return p.snapshot().LastError },
				carried: func(t *testing.T, conn net.Conn) string {
					t.Helper()

					ip := netip.MustParseAddr(targetIP).As4()
					socksGreet(t, conn)
					if rep := socksRequest(t, conn, socksCmdConnect, socksAtypIPv4, ip[:], targetPort); rep != socksRepSucceeded {
						t.Fatalf("CONNECT to %s:%d was answered with %d", targetIP, targetPort, rep)
					}

					return socksExchange(t, conn, "early")
				},
			}
		},
	}
}

// TestAHeldLocalPortLogsInToNoHost is a forward and a proxy whose port another
// program holds on both loopback addresses. Every attempt fails on the port,
// and none of them may reach the Host: an attempt that logged in before it
// tried the port left a login and a logout in the log of the Host, and on
// every Host of the jump route, once a minute for as long as the port stayed
// held.
func TestAHeldLocalPortLogsInToNoHost(t *testing.T) {
	server := startDirectSSHServer(t)
	host, config := stopRaceHost(t, server)

	port := freeDualStackPort(t)
	holdLoopbackPair(t, port)

	for name, build := range bindFirstSubjects(t, host, config, port, 20*time.Millisecond) {
		t.Run(name, func(t *testing.T) {
			before := server.handled.Load()
			subject := build()

			go subject.start()
			t.Cleanup(subject.stop)

			waitFor(t, localTestTimeout, "the attempts on the held port", func() bool {
				return subject.retries() >= heldPortRetries
			})
			subject.stop()

			if got := server.handled.Load() - before; got != 0 {
				t.Fatalf("the Host saw %d logins over %d attempts on a held port, want 0", got, subject.retries())
			}
			if subject.lastError() == "" {
				t.Fatal("the attempts on a held port report no error")
			}
		})
	}
}

// stallingServer takes TCP connections in place of an SSH server and holds
// each without a word, so an attempt that dialled it waits in its handshake
// for as long as the test likes.
type stallingServer struct {
	port int
	held chan net.Conn
}

func startStallingServer(t *testing.T) *stallingServer {
	t.Helper()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	s := &stallingServer{port: ln.Addr().(*net.TCPAddr).Port, held: make(chan net.Conn, 16)}

	t.Cleanup(func() {
		_ = ln.Close()
		for {
			select {
			case conn := <-s.held:
				_ = conn.Close()
			default:
				return
			}
		}
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.held <- conn
		}
	}()

	return s
}

// next is the connection of the attempt that dialled the server, once it has.
func (s *stallingServer) next(t *testing.T) net.Conn {
	t.Helper()

	select {
	case conn := <-s.held:
		return conn
	case <-time.After(localTestTimeout):
		t.Fatal("no attempt dialled the Host")
		return nil
	}
}

// stallingHost is host pointed at s.
func stallingHost(host *models.Host, s *stallingServer) *models.Host {
	stalled := *host
	stalled.Port = s.port

	return &stalled
}

// TestTheLocalPortIsOpenWhileTheHostIsDialledAndClosedWhenItFails holds the
// order an attempt takes: the port is open before the Host is dialled, a
// client that connects in between is held rather than refused, and an attempt
// that fails to connect closes the port behind it, so the client is let go and
// the port is not held until the next attempt.
func TestTheLocalPortIsOpenWhileTheHostIsDialledAndClosedWhenItFails(t *testing.T) {
	server := startDirectSSHServer(t)
	host, config := stopRaceHost(t, server)
	stalling := startStallingServer(t)

	port := freeDualStackPort(t)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	for name, build := range bindFirstSubjects(t, stallingHost(host, stalling), config, port, time.Hour) {
		t.Run(name, func(t *testing.T) {
			subject := build()

			go subject.start()
			t.Cleanup(subject.stop)

			dialled := stalling.next(t)

			if portIsFree(port) {
				t.Fatal("the local port is free while the Host is dialled, want it opened first")
			}

			client, err := net.DialTimeout("tcp", address, localTestTimeout)
			if err != nil {
				t.Fatalf("a client of the local port was refused while the Host was dialled: %v", err)
			}
			defer func() {
				_ = client.Close()
			}()

			_ = dialled.Close()

			waitFor(t, localTestTimeout, "the attempt to fail", func() bool {
				return subject.lastError() != ""
			})

			if heldAfterStop(t, port) {
				t.Fatal("the local port is still held after the SSH connection failed")
			}

			_ = client.SetDeadline(time.Now().Add(localTestTimeout))
			got, err := io.ReadAll(client)
			if len(got) != 0 {
				t.Fatalf("the client held while the Host was dialled was answered with %q", got)
			}
			if err != nil && !errors.Is(err, syscall.ECONNRESET) {
				t.Fatalf("the client held while the Host was dialled ended with %v, want it closed", err)
			}
		})
	}
}

// TestAClientWaitingOnTheDialIsCarriedOnceTheConnectionStands is the other
// end of that wait: the Host answers, and the client that connected while it
// was dialled is carried to the target like any other.
func TestAClientWaitingOnTheDialIsCarriedOnceTheConnectionStands(t *testing.T) {
	server := startDirectSSHServer(t)
	host, config := stopRaceHost(t, server)
	stalling := startStallingServer(t)

	port := freeDualStackPort(t)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	for name, build := range bindFirstSubjects(t, stallingHost(host, stalling), config, port, time.Hour) {
		t.Run(name, func(t *testing.T) {
			subject := build()

			go subject.start()
			t.Cleanup(subject.stop)

			dialled := stalling.next(t)

			client, err := net.DialTimeout("tcp", address, localTestTimeout)
			if err != nil {
				t.Fatalf("a client of the local port was refused while the Host was dialled: %v", err)
			}
			defer func() {
				_ = client.Close()
			}()
			_ = client.SetDeadline(time.Now().Add(localTestTimeout))

			go server.serve(dialled, server.serverConfig())

			if got := subject.carried(t, client); got != "echo:early" {
				t.Fatalf("the client that waited on the dial was answered with %q, want %q", got, "echo:early")
			}
		})
	}
}

// TestStopWhileTheHostIsDialledFreesThePort is Stop coming while an attempt
// holds the port open and waits on the Host. Stop does not wait for the dial,
// which may take as long as the Host takes to answer, and the port is free
// when it returns.
func TestStopWhileTheHostIsDialledFreesThePort(t *testing.T) {
	server := startDirectSSHServer(t)
	host, config := stopRaceHost(t, server)
	stalling := startStallingServer(t)

	port := freeDualStackPort(t)

	for name, build := range bindFirstSubjects(t, stallingHost(host, stalling), config, port, time.Hour) {
		t.Run(name, func(t *testing.T) {
			subject := build()

			go subject.start()
			t.Cleanup(subject.stop)

			dialled := stalling.next(t)
			defer func() {
				_ = dialled.Close()
			}()

			if portIsFree(port) {
				t.Fatal("the local port is free while the Host is dialled, want it opened first")
			}

			stopped := make(chan struct{})
			go func() {
				subject.stop()
				close(stopped)
			}()

			select {
			case <-stopped:
			case <-time.After(localTestTimeout):
				t.Fatal("Stop waited on the dial of the Host")
			}

			if heldAfterStop(t, port) {
				t.Fatal("the local port is still held after Stop returned")
			}
		})
	}
}
