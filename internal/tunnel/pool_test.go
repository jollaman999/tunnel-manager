package tunnel

import (
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/ssh"
)

// dialDirect connects to a directSSHServer the way a forward does.
func dialDirect(t *testing.T, server *directSSHServer) (*ssh.Client, error) {
	t.Helper()

	client, _, err := dialSSHClient([]sshHop{{addr: server.addr, config: &ssh.ClientConfig{
		User:            "tester",
		Auth:            []ssh.AuthMethod{ssh.Password("pass")},
		HostKeyCallback: ssh.FixedHostKey(server.key),
		Timeout:         localTestTimeout,
	}}})

	return client, err
}

// newTestPool is a pool on a connection to server that dials its extra
// connections to the same server, held to what limit holds, and measures its
// streams on numbers small enough for a test.
func newTestPool(t *testing.T, server *directSSHServer, limit *atomic.Int32, logger *zap.Logger) *sshPool {
	t.Helper()

	main, err := dialDirect(t, server)
	if err != nil {
		t.Fatalf("failed to connect to the SSH server: %v", err)
	}

	p := newSSHPool(main, sshPoolConfig{
		dial:   func() (*ssh.Client, error) { return dialDirect(t, server) },
		limit:  func() int { return int(limit.Load()) },
		logger: logger,
	})
	p.sampleEvery = 50 * time.Millisecond
	p.activeBytes = 64 * 1024
	p.idleAfter = 300 * time.Millisecond

	t.Cleanup(func() {
		p.close()
		_ = main.Close()
	})

	return p
}

// startTransfer opens a stream on the pool to source and reads it as fast as
// it comes until the returned function is called, which ends the stream.
func startTransfer(t *testing.T, p *sshPool, source string) (*poolStream, func()) {
	t.Helper()

	stream := p.open()

	channel, err := stream.client().Dial("tcp", source)
	if err != nil {
		stream.done()
		t.Fatalf("failed to open a channel to %s: %v", source, err)
	}

	counted := stream.counted(channel)
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, _ = io.Copy(io.Discard, counted)
	}()

	var once sync.Once
	end := func() {
		once.Do(func() {
			_ = channel.Close()
			<-read
			stream.done()
		})
	}
	t.Cleanup(end)

	return stream, end
}

// activeOn is how many streams the sampler last found active on the
// connection at index i of the pool, and -1 where there is none.
func (p *sshPool) activeOn(i int) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	if i >= len(p.conns) {
		return -1
	}

	return p.conns[i].active
}

// makeBusy starts two transfers on the main connection of the pool and waits
// for the sampler to find both active, which is what makes the pool busy.
func makeBusy(t *testing.T, p *sshPool, source string) {
	t.Helper()

	for range 2 {
		stream, _ := startTransfer(t, p, source)
		if stream.client() != p.main {
			t.Fatal("a stream of a pool with one connection was not placed on it")
		}
	}

	waitFor(t, localTestTimeout, "two active streams on the main connection", func() bool {
		return p.activeOn(0) >= 2
	})
}

// TestABusyPoolOpensAnotherConnection is two transfers on the one connection
// of a pool that may hold four. The stream that finds them goes on the main
// connection at once rather than waiting, an extra connection is opened to the
// same server beside it, and the stream after it is placed on that one.
func TestABusyPoolOpensAnotherConnection(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.NewNop())

	makeBusy(t, p, source)

	third, _ := startTransfer(t, p, source)
	if third.client() != p.main {
		t.Fatal("the stream that found the pool busy was not placed on the main connection")
	}

	waitFor(t, localTestTimeout, "an extra connection", func() bool {
		return p.count() == 2 && server.live.Load() == 2
	})

	fourth, _ := startTransfer(t, p, source)
	if fourth.client() == p.main {
		t.Fatal("the stream after the extra connection stood was placed on the busy main connection")
	}
}

// TestAPoolHeldToOneConnectionNeverGrows is the same transfers on a pool held
// to one connection, which is what a setting of 1 is: the busy connection is
// seen and nothing is opened beside it.
//
// Each stream is started once the sampler finds the connection busy, rather
// than on a clock, since a sample taken while the machine is loaded can find
// a transfer that moved less than activeBytes. Nothing being dialled is read
// off the dial itself: one the pool started is either under way or has been
// entered.
func TestAPoolHeldToOneConnectionNeverGrows(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	var limit atomic.Int32
	limit.Store(1)
	p := newTestPool(t, server, &limit, zap.NewNop())

	var dials atomic.Int32
	dial := p.dial
	p.dial = func() (*ssh.Client, error) {
		dials.Add(1)
		return dial()
	}

	makeBusy(t, p, source)

	for range 5 {
		waitFor(t, localTestTimeout, "the main connection to be busy", func() bool {
			return p.activeOn(0) >= 2
		})

		stream, _ := startTransfer(t, p, source)
		if stream.client() != p.main {
			t.Fatal("a stream of a pool held to one connection was placed on another")
		}
	}

	p.mu.Lock()
	dialing := p.dialing
	p.mu.Unlock()
	if got := dials.Load(); got != 0 || dialing {
		t.Fatalf("a pool held to one connection dialled %d extra connections (one under way: %v), want none", got, dialing)
	}
	if got := p.count(); got != 1 {
		t.Fatalf("the pool holds %d connections, want 1", got)
	}
	if got := server.live.Load(); got != 1 {
		t.Fatalf("the SSH server holds %d connections, want 1", got)
	}
}

// TestAnIdleExtraConnectionIsClosed is the transfers ending: the extra
// connection carries nothing for the idle time and is closed, and the main
// one stays.
func TestAnIdleExtraConnectionIsClosed(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.NewNop())

	makeBusy(t, p, source)
	_, endThird := startTransfer(t, p, source)
	waitFor(t, localTestTimeout, "an extra connection", func() bool {
		return p.count() == 2
	})
	_, endFourth := startTransfer(t, p, source)

	endThird()
	endFourth()

	waitFor(t, localTestTimeout, "the extra connection to be closed", func() bool {
		return p.count() == 1 && server.live.Load() == 1
	})
}

// TestALoweredLimitLetsTheExtraConnectionGoOnceIdle is the setting lowered
// while a pool holds an extra connection. Nothing is cut under a transfer:
// new streams stay off the extra connection, and it is closed as soon as the
// last stream on it ends, without waiting out the idle time.
func TestALoweredLimitLetsTheExtraConnectionGoOnceIdle(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.NewNop())
	p.idleAfter = time.Hour

	makeBusy(t, p, source)
	startTransfer(t, p, source)
	waitFor(t, localTestTimeout, "an extra connection", func() bool {
		return p.count() == 2
	})
	onExtra, endOnExtra := startTransfer(t, p, source)
	if onExtra.client() == p.main {
		t.Fatal("the stream after the extra connection stood was placed on the main connection")
	}

	limit.Store(1)

	next, _ := startTransfer(t, p, source)
	if next.client() != p.main {
		t.Fatal("a stream was placed on a connection the lowered limit leaves over")
	}

	time.Sleep(4 * p.sampleEvery)
	if got := p.count(); got != 2 {
		t.Fatalf("the pool holds %d connections while a transfer runs on the extra one, want 2", got)
	}

	endOnExtra()

	waitFor(t, localTestTimeout, "the extra connection to be closed", func() bool {
		return p.count() == 1 && server.live.Load() == 1
	})
}

// TestAFailedExtraDialLeavesThePoolAsItWas is an extra connection that cannot
// be opened. The pool goes on over its main connection, the failure is logged
// once however often the same one comes back, and the dials are spaced.
func TestAFailedExtraDialLeavesThePoolAsItWas(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	core, logs := observer.New(zapcore.WarnLevel)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.New(core))

	var dials atomic.Int32
	p.dial = func() (*ssh.Client, error) {
		dials.Add(1)
		return nil, errors.New("dial tcp: connection refused")
	}
	p.backoff = newReconnectBackoff(200*time.Millisecond, 400*time.Millisecond)

	makeBusy(t, p, source)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stream, end := startTransfer(t, p, source)
		if stream.client() != p.main {
			t.Fatal("a stream was placed on a connection that was never opened")
		}
		end()
		time.Sleep(20 * time.Millisecond)
	}

	got := dials.Load()
	if got < 2 || got > 5 {
		t.Fatalf("the extra connection was dialled %d times in a second of busy streams, "+
			"want it tried again after a wait of 200ms and then 400ms", got)
	}
	if count := p.count(); count != 1 {
		t.Fatalf("the pool holds %d connections, want its main one alone", count)
	}
	if lines := logs.FilterField(logid.TunnelExtraSshConnectFailed.Field()).Len(); lines != 1 {
		t.Fatalf("the same failure was logged %d times, want once", lines)
	}
}

// TestAnExtraConnectionThatEndsIsDropped is the server dropping an extra
// connection. It is taken out of the pool, and the transfer on the main
// connection goes on.
func TestAnExtraConnectionThatEndsIsDropped(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.NewNop())

	makeBusy(t, p, source)
	startTransfer(t, p, source)
	waitFor(t, localTestTimeout, "an extra connection", func() bool {
		return p.count() == 2 && server.live.Load() == 2
	})

	server.mu.Lock()
	extra := server.conns[1]
	server.mu.Unlock()
	_ = extra.Close()

	waitFor(t, localTestTimeout, "the extra connection to be dropped", func() bool {
		return p.count() == 1
	})

	waitFor(t, localTestTimeout, "the main connection to go on carrying", func() bool {
		return p.activeOn(0) >= 2
	})
}

// readThrough connects to address and reads what comes as fast as it comes
// until the returned function is called.
func readThrough(t *testing.T, address string) func() {
	t.Helper()

	conn, err := net.DialTimeout("tcp", address, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to %s: %v", address, err)
	}

	go func() {
		_, _ = io.Copy(io.Discard, conn)
	}()

	var once sync.Once
	end := func() {
		once.Do(func() {
			_ = conn.Close()
		})
	}
	t.Cleanup(end)

	return end
}

// busyLocalForward starts a local forward to a service that sends without end,
// waits for it to connect, and starts two transfers through it.
func busyLocalForward(t *testing.T, logger *zap.Logger, limit int) (*localForwardFixture, string) {
	t.Helper()

	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)
	targetIP, targetPort, err := net.SplitHostPort(source)
	if err != nil {
		t.Fatalf("failed to split %s: %v", source, err)
	}
	port, err := strconv.Atoi(targetPort)
	if err != nil {
		t.Fatalf("failed to read the port of %s: %v", source, err)
	}

	localPort := freeDualStackPort(t)
	f := newLocalForwardFixtureWith(t, logger, 1, models.BindScopeLoopback, localPort, targetIP, port)
	f.m.SetForwardSSHConnections(limit)
	f.reconcile(t)
	waitLocalStatus(t, f.m, f.key(), "the local forward to connect", isConnected)

	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort))
	readThrough(t, address)
	readThrough(t, address)

	return f, address
}

// keepConnecting opens one more stream through address every 200ms, each of
// them a transfer, until done says so or the wait runs out.
func keepConnecting(t *testing.T, address string, what string, done func() bool) {
	t.Helper()

	deadline := time.Now().Add(localTestTimeout)
	for time.Now().Before(deadline) {
		if done() {
			return
		}

		readThrough(t, address)
		time.Sleep(200 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for %s", what)
}

// TestABusyLocalForwardOpensMoreConnectionsAndStopClosesThemAll is a local
// forward carrying transfers on a manager that allows four connections. It
// opens more, says how many in its status, stays connected, and leaves no
// session on the SSH server once it is stopped.
func TestABusyLocalForwardOpensMoreConnectionsAndStopClosesThemAll(t *testing.T) {
	f, address := busyLocalForward(t, zap.NewNop(), 4)

	keepConnecting(t, address, "the forward to open more connections", func() bool {
		state, _ := f.m.LocalForwardStatus(f.key())
		return state.Connections >= 3 && f.server.live.Load() >= 3
	})

	state, _ := f.m.LocalForwardStatus(f.key())
	if state.Status != localStatusConnected {
		t.Fatalf("the busy forward reports %q, want %q", state.Status, localStatusConnected)
	}
	if state.Connections > 4 {
		t.Fatalf("the forward holds %d connections, want 4 at most", state.Connections)
	}

	err := f.m.stopLocalForward(f.key())
	if err != nil {
		t.Fatalf("failed to stop the forward: %v", err)
	}

	waitFor(t, localTestTimeout, "every session on the SSH server to end", func() bool {
		return f.server.live.Load() == 0
	})
}

// TestReconnectingABusyLocalForwardLeavesOneConnection is a Host asked to
// reconnect while its forward holds extra connections. Every one of them goes
// with the forward, and the forward that comes back holds one.
func TestReconnectingABusyLocalForwardLeavesOneConnection(t *testing.T) {
	f, address := busyLocalForward(t, zap.NewNop(), 4)

	keepConnecting(t, address, "the forward to open more connections", func() bool {
		return f.server.live.Load() >= 2
	})

	f.m.RequestReconnect(1)
	f.reconcile(t)

	waitFor(t, localTestTimeout, "one session on the SSH server", func() bool {
		state, _ := f.m.LocalForwardStatus(f.key())
		return state.Status == localStatusConnected && state.Connections == 1 && f.server.live.Load() == 1
	})
}

// TestALocalForwardHeldToOneConnectionOpensNoMore is a setting of 1:
// transfers queue up on the one connection and nothing is opened beside it.
func TestALocalForwardHeldToOneConnectionOpensNoMore(t *testing.T) {
	f, address := busyLocalForward(t, zap.NewNop(), 1)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		readThrough(t, address)
		time.Sleep(200 * time.Millisecond)
	}

	state, _ := f.m.LocalForwardStatus(f.key())
	if state.Status != localStatusConnected || state.Connections != 1 {
		t.Fatalf("the forward reports %q on %d connections, want %q on 1",
			state.Status, state.Connections, localStatusConnected)
	}
	if got := f.server.live.Load(); got != 1 {
		t.Fatalf("the SSH server holds %d sessions, want 1", got)
	}
}

// TestAnExtraConnectionThatFailsLeavesTheForwardConnected is a Host that stops
// taking connections while the forward is up. The forward goes on over the
// connection it has, reports connected on it, and logs the failed extra
// connection as a warning.
func TestAnExtraConnectionThatFailsLeavesTheForwardConnected(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	f, address := busyLocalForward(t, zap.New(core), 4)

	_ = f.server.ln.Close()

	keepConnecting(t, address, "a failed extra connection to be logged", func() bool {
		return logs.FilterField(logid.TunnelExtraSshConnectFailed.Field()).Len() > 0
	})

	state, _ := f.m.LocalForwardStatus(f.key())
	if state.Status != localStatusConnected || state.Connections != 1 || state.LastError != "" {
		t.Fatalf("the forward reports %q on %d connections with %q, want %q on 1 and no error",
			state.Status, state.Connections, state.LastError, localStatusConnected)
	}
}

// socksConnectTo opens a stream through the proxy on port to address and
// reads what comes as fast as it comes until the returned function is called.
func socksConnectTo(t *testing.T, state SocksState, port int, address string) {
	t.Helper()

	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("failed to split %s: %v", address, err)
	}
	targetPort, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("failed to read the port of %s: %v", address, err)
	}

	conn := dialSocks(t, state, port)
	socksGreet(t, conn)
	if rep := socksRequest(t, conn, socksCmdConnect, socksAtypIPv4, net.ParseIP(host).To4(), targetPort); rep != socksRepSucceeded {
		t.Fatalf("the proxy answered %d, want %d", rep, socksRepSucceeded)
	}
	_ = conn.SetDeadline(time.Time{})

	go func() {
		_, _ = io.Copy(io.Discard, conn)
	}()
}

// TestABusySocksProxyOpensMoreConnectionsAndStopClosesThemAll is the local
// forward test above for a SOCKS5 proxy.
func TestABusySocksProxyOpensMoreConnectionsAndStopClosesThemAll(t *testing.T) {
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	port := freeDualStackPort(t)
	f := newSocksFixture(t, port, "")
	f.reconcile(t)
	state := waitSocksConnected(t, f.m, 3)

	socksConnectTo(t, state, port, source)
	socksConnectTo(t, state, port, source)

	deadline := time.Now().Add(localTestTimeout)
	for {
		current, _ := f.m.SocksStatus(3)
		if current.Connections >= 2 && f.server.live.Load() >= 2 {
			if current.Status != localStatusConnected {
				t.Fatalf("the busy proxy reports %q, want %q", current.Status, localStatusConnected)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the busy proxy holds %d connections, want more than one", current.Connections)
		}

		socksConnectTo(t, state, port, source)
		time.Sleep(200 * time.Millisecond)
	}

	err := f.m.stopSocks(3)
	if err != nil {
		t.Fatalf("failed to stop the proxy: %v", err)
	}

	waitFor(t, localTestTimeout, "every session on the SSH server to end", func() bool {
		return f.server.live.Load() == 0
	})
}
