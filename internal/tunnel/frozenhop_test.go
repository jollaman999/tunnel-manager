package tunnel

import (
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// freezingProxy passes TCP between a client and one address, and once frozen
// carries nothing either way: what it reads is dropped and both sockets stay
// open, the way a Host whose process stopped while its kernel still holds the
// connections does. open counts the clients whose side is still open, so a
// test can see the connection toward the Host closed from this end.
type freezingProxy struct {
	addr   string
	frozen atomic.Bool
	open   atomic.Int64
}

func startFreezingProxy(t *testing.T, to string) *freezingProxy {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	p := &freezingProxy{addr: ln.Addr().String()}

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

	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}

			up, err := net.Dial("tcp", to)
			if err != nil {
				_ = client.Close()
				continue
			}

			mu.Lock()
			conns = append(conns, client, up)
			mu.Unlock()

			p.open.Add(1)
			go func() {
				p.carry(up, client)
				p.open.Add(-1)
			}()
			go p.carry(client, up)
		}
	}()

	return p
}

// carry copies src to dst until src ends, dropping what it reads once the
// proxy is frozen. It returns only when src ends, so the caller can tell the
// side it reads from closed. An end seen while frozen is not passed on.
func (p *freezingProxy) carry(dst, src net.Conn) {
	buf := make([]byte, 32*1024)
	writable := true

	for {
		n, err := src.Read(buf)
		if n > 0 && writable && !p.frozen.Load() {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				writable = false
			}
		}

		if err != nil {
			if !p.frozen.Load() {
				_ = dst.Close()
			}
			return
		}
	}
}

// startHearingSilentListener accepts connections and never sends anything, and
// closes heard once it has read the first bytes of one. An SSH client sends its
// version as soon as its connection stands, so heard is the handshake with it
// having begun.
func startHearingSilentListener(t *testing.T) (string, <-chan struct{}) {
	t.Helper()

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

	heard := make(chan struct{})
	var once sync.Once

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()

			go func() {
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						once.Do(func() { close(heard) })
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()

	return ln.Addr().String(), heard
}

// TestAHopBehindAHostThatFreezesIsGivenUpOn is a Host passed through that
// stops answering while the hop after it is in its handshake, with every
// connection still open. Nothing comes back over the channel the handshake
// runs on, so the handshake is bounded by its timeout all the same, and the
// failure is that timeout at the hop it was for, whether that hop is the Host
// at the end or one passed through.
func TestAHopBehindAHostThatFreezesIsGivenUpOn(t *testing.T) {
	const timeout = 300 * time.Millisecond
	const within = 3 * time.Second

	cases := []struct {
		name     string
		passed   bool
		hostID   uint
		wantCode string
		want     jumpFailure
	}{
		{"the Host at the end", false, 1, FailureHandshakeTimeout, jumpFailure{}},
		{"a Host passed through", true, 3, FailureJump, jumpFailure{seq: 2, hostID: 3, reason: JumpReasonDial}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jump := startJumpTestServer(t)
			proxy := startFreezingProxy(t, jump.addr)
			silent, heard := startHearingSilentListener(t)

			route := []sshHop{
				{hostID: 2, addr: proxy.addr, config: testClientConfig(localTestTimeout)},
				{hostID: tc.hostID, addr: silent, config: testClientConfig(timeout)},
			}
			if tc.passed {
				route = append(route, sshHop{hostID: 1, addr: startJumpTestServer(t).addr,
					config: testClientConfig(localTestTimeout)})
			}

			done := make(chan error, 1)
			go func() {
				client, _, err := dialSSHClient(route)
				if client != nil {
					_ = client.Close()
				}
				done <- err
			}()

			select {
			case <-heard:
			case <-time.After(localTestTimeout):
				t.Fatal("the handshake with the hop behind the Host passed through never began")
			}

			proxy.frozen.Store(true)
			frozen := time.Now()

			var err error
			select {
			case err = <-done:
			case <-time.After(within):
				t.Fatalf("the dial was still running %v after the Host passed through froze, with a handshake timeout of %v",
					time.Since(frozen), timeout)
			}

			if err == nil {
				t.Fatal("a hop that never answered was connected to")
			}

			code, values := failureOf(err)
			if code != tc.wantCode {
				t.Fatalf("the error %v reads as %q, want %q", err, code, tc.wantCode)
			}
			if tc.passed && values["error_code"] != FailureHandshakeTimeout {
				t.Fatalf("the error %v of the hop reads as %q, want %q", err, values["error_code"], FailureHandshakeTimeout)
			}
			if got := jumpFailureOf(err); got != tc.want {
				t.Fatalf("the error %v reads as %+v, want %+v", err, got, tc.want)
			}

			waitFor(t, localTestTimeout, "the connection to the Host passed through to close", func() bool {
				return proxy.open.Load() == 0
			})
		})
	}
}

// TestAStoppedTunnelBehindAFrozenJumpHostEndsItsStart is a tunnel stopped while
// the Host it is for is in its handshake behind a Host passed through that
// stopped answering. The stop finds no connection to close yet, so it is the
// handshake timeout that ends the Start, and the connection to the Host passed
// through goes with it rather than being left open behind the stopped tunnel.
func TestAStoppedTunnelBehindAFrozenJumpHostEndsItsStart(t *testing.T) {
	// clientConfig bounds the handshake of every hop at 10s.
	const within = 15 * time.Second

	localPort := freeDualStackPort(t)
	silent, heard := startHearingSilentListener(t)

	var proxy *freezingProxy
	f := newJumpFixture(t, func(target, jump *models.Host) {
		proxy = startFreezingProxy(t, net.JoinHostPort(jump.Address, strconv.Itoa(jump.Port)))
		jump.Address, jump.Port = splitTestAddr(t, proxy.addr)
		target.Address, target.Port = splitTestAddr(t, silent)
	})
	f.m.startEndWait = time.Second
	f.addTunnel(t, "127.0.0.1", freeDualStackPort(t), localPort)

	if r := f.reconcile(t); r.Started != 1 {
		t.Fatalf("the first pass did %+v, want one tunnel started", r)
	}

	f.m.mu.RLock()
	tun := f.m.tunnels[tunnelKey(1, 1)]
	f.m.mu.RUnlock()
	if tun == nil {
		t.Fatal("the tunnel is not registered")
	}

	select {
	case <-heard:
	case <-time.After(localTestTimeout):
		t.Fatal("the handshake with the Host never began")
	}

	proxy.frozen.Store(true)
	frozen := time.Now()

	err := f.m.StopTunnel(1, 1)
	if err != nil {
		t.Fatalf("StopTunnel returned an error: %v", err)
	}

	ended := tun.startEnded()
	if ended == nil {
		t.Fatal("the Start of the tunnel never began")
	}

	select {
	case <-ended:
	case <-time.After(within - time.Since(frozen)):
		t.Fatalf("the Start of the stopped tunnel was still running %v after the Host passed through froze",
			time.Since(frozen))
	}

	waitFor(t, localTestTimeout, "the connection to the Host passed through to close", func() bool {
		return proxy.open.Load() == 0
	})
}
