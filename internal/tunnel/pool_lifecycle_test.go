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
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/ssh"
)

// sampling says whether the sampler of the pool runs.
func (p *sshPool) isSampling() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.sampling
}

// gatedDial makes the extra connections of p wait for release before they are
// dialled to server, and reports on started when one is under way.
func gatedDial(t *testing.T, p *sshPool, server *directSSHServer) (started <-chan struct{}, release func()) {
	t.Helper()

	gate := make(chan struct{})
	begun := make(chan struct{}, 1)

	p.dial = func() (*ssh.Client, error) {
		select {
		case begun <- struct{}{}:
		default:
		}
		<-gate

		return dialDirect(t, server)
	}

	var once sync.Once

	return begun, func() { once.Do(func() { close(gate) }) }
}

// startBusyStreams starts two transfers on the main connection of the pool,
// waits for the sampler to find both active, and hands back what ends them.
func startBusyStreams(t *testing.T, p *sshPool, source string) []func() {
	t.Helper()

	var ends []func()
	for range 2 {
		_, end := startTransfer(t, p, source)
		ends = append(ends, end)
	}

	waitFor(t, localTestTimeout, "two active streams on the main connection", func() bool {
		return p.activeOn(0) >= 2
	})

	return ends
}

// TestAnExtraConnectionDialledWhileTheStreamsEndedIsClosedOnceIdle is an
// extra connection whose dial outlasts every stream that asked for it. The
// sampler has stopped by the time it stands, for there was nothing left to
// measure, and the connection is still to be let go once it has been idle.
func TestAnExtraConnectionDialledWhileTheStreamsEndedIsClosedOnceIdle(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.NewNop())
	started, release := gatedDial(t, p, server)
	t.Cleanup(release)

	ends := startBusyStreams(t, p, source)
	_, endThird := startTransfer(t, p, source)
	ends = append(ends, endThird)

	select {
	case <-started:
	case <-time.After(localTestTimeout):
		t.Fatal("the busy pool did not start dialling an extra connection")
	}

	for _, end := range ends {
		end()
	}

	waitFor(t, localTestTimeout, "the sampler to stop", func() bool {
		return !p.isSampling()
	})

	release()

	waitFor(t, localTestTimeout, "the extra connection to stand", func() bool {
		return server.live.Load() == 2
	})

	waitFor(t, 10*p.idleAfter, "the idle extra connection to be closed", func() bool {
		return p.count() == 1 && server.live.Load() == 1
	})
}

// TestAnExtraConnectionThatStandsAfterTheForwardLetGoIsClosed is a forward
// stopped while an extra connection is being dialled. The dial is not waited
// for, and what it brings back is closed as it arrives, with nothing logged.
func TestAnExtraConnectionThatStandsAfterTheForwardLetGoIsClosed(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	core, logs := observer.New(zapcore.DebugLevel)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.New(core))
	started, release := gatedDial(t, p, server)
	t.Cleanup(release)

	startBusyStreams(t, p, source)
	startTransfer(t, p, source)

	select {
	case <-started:
	case <-time.After(localTestTimeout):
		t.Fatal("the busy pool did not start dialling an extra connection")
	}

	closed := make(chan struct{})
	go func() {
		p.close()
		close(closed)
	}()

	select {
	case <-closed:
	case <-time.After(localTestTimeout):
		t.Fatal("closing the pool waited for the dial under way")
	}

	release()

	waitFor(t, localTestTimeout, "the late connection to be closed", func() bool {
		return server.handled.Load() == 2 && server.live.Load() == 1
	})

	if got := p.count(); got != 1 {
		t.Fatalf("the pool holds %d connections after it was closed, want its main one", got)
	}
	if lines := logs.FilterField(logid.TunnelExtraSshConnected.Field()).Len(); lines != 0 {
		t.Fatalf("a connection that stood after the pool was closed was logged as opened %d times", lines)
	}
}

// TestADialThatFailsAfterTheForwardLetGoIsNotLogged is the same dial failing:
// nobody waits on it any more, so it is no warning.
func TestADialThatFailsAfterTheForwardLetGoIsNotLogged(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)

	core, logs := observer.New(zapcore.WarnLevel)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.New(core))

	gate := make(chan struct{})
	begun := make(chan struct{}, 1)
	returned := make(chan struct{})
	p.dial = func() (*ssh.Client, error) {
		begun <- struct{}{}
		<-gate
		defer close(returned)

		return nil, errors.New("dial tcp: connection refused")
	}

	startBusyStreams(t, p, source)
	startTransfer(t, p, source)

	select {
	case <-begun:
	case <-time.After(localTestTimeout):
		t.Fatal("the busy pool did not start dialling an extra connection")
	}

	p.close()
	close(gate)
	<-returned

	waitFor(t, time.Second, "the dial to be taken in", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()

		return !p.dialing
	})

	if lines := logs.FilterField(logid.TunnelExtraSshConnectFailed.Field()).Len(); lines != 0 {
		t.Fatalf("a dial that failed after the pool was closed was logged %d times", lines)
	}
}

// TestAnExtraConnectionThatStopsAnsweringIsDropped is an extra connection on a
// link that went dead. Its keepalive goes unanswered, it is closed and taken
// out of the pool with a warning, and the main connection carries on.
func TestAnExtraConnectionThatStopsAnsweringIsDropped(t *testing.T) {
	server := startDirectSSHServer(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)
	proxy := startFreezingProxy(t, server.addr)

	core, logs := observer.New(zapcore.WarnLevel)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.New(core))
	p.interval = 200 * time.Millisecond
	p.idleAfter = time.Hour
	p.dial = func() (*ssh.Client, error) {
		return dialDirect(t, &directSSHServer{addr: proxy.addr, key: server.key})
	}

	startBusyStreams(t, p, source)
	startTransfer(t, p, source)

	waitFor(t, localTestTimeout, "an extra connection", func() bool {
		return p.count() == 2
	})

	proxy.frozen.Store(true)

	waitFor(t, 2*monitorCheckTimeout(p.interval)+localTestTimeout, "the dead extra connection to be dropped", func() bool {
		return p.count() == 1
	})

	if lines := logs.FilterField(logid.TunnelExtraSshKeepaliveFailed.Field()).Len(); lines != 1 {
		t.Fatalf("the unanswered keepalive was logged %d times, want once", lines)
	}

	waitFor(t, localTestTimeout, "the main connection to go on carrying", func() bool {
		return p.activeOn(0) >= 2
	})
}

// TestAKeepaliveOnAConnectionThePoolLetGoIsNotLogged is the keepalive of an
// extra connection the pool closed itself, because it fell idle or the forward
// let go. It fails, and that is no connection that went unanswered.
func TestAKeepaliveOnAConnectionThePoolLetGoIsNotLogged(t *testing.T) {
	server := startDirectSSHServer(t)

	core, logs := observer.New(zapcore.WarnLevel)

	var limit atomic.Int32
	limit.Store(4)
	p := newTestPool(t, server, &limit, zap.New(core))
	p.interval = 20 * time.Millisecond

	client, err := dialDirect(t, server)
	if err != nil {
		t.Fatalf("failed to connect to the SSH server: %v", err)
	}

	conn := &poolConn{client: client, streams: make(map[*poolStream]struct{})}
	conn.letGo.Store(true)
	_ = client.Close()

	lost := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { close(lost) })

	p.keepAlive(conn, lost)

	if lines := logs.FilterField(logid.TunnelExtraSshKeepaliveFailed.Field()).Len(); lines != 0 {
		t.Fatalf("a connection the pool closed itself was logged as unanswered %d times", lines)
	}
}

// localPoolOf is the pool of the connection the local forward of f stands on.
func localPoolOf(t *testing.T, f *localForwardFixture) *sshPool {
	t.Helper()

	f.m.localMu.RLock()
	forward := f.m.localForwards[f.key()]
	f.m.localMu.RUnlock()

	if forward == nil {
		t.Fatal("the local forward does not run")
	}

	return forward.currentPool()
}

// streamsOn is how many streams the connection at index i of the pool
// carries, and -1 where there is none.
func (p *sshPool) streamsOn(i int) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	if i >= len(p.conns) {
		return -1
	}

	return len(p.conns[i].streams)
}

// streamCount is how many streams the connections of the pool carry
// together.
func (p *sshPool) streamCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	streams := 0
	for _, conn := range p.conns {
		streams += len(conn.streams)
	}

	return streams
}

// growing says whether the pool dials an extra connection or holds one.
func (p *sshPool) growing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.dialing || len(p.conns) > 1
}

// TestAStreamOnAnExtraConnectionThatDropsIsReset is the server dropping an
// extra connection under a transfer. The stream on it is told it broke with a
// reset, the way a stream on a main connection that drops is, and the forward
// goes on over its main connection.
//
// The forward may hold two connections, so that the one the server drops is
// the only extra one there is. A forward that may hold more dials another for
// every stream that finds the main connection busy, the one that is to be cut
// among them, and would go on over that one as well. Each client is waited for
// until the forward has placed it, since a client the forward takes in after
// the drop would find the main connection busy and dial the extra one again.
// A client is opened again when the one before it did not start the extra
// connection, which is a sample taken under load finding the main connection
// less busy than it is.
func TestAStreamOnAnExtraConnectionThatDropsIsReset(t *testing.T) {
	f, address := busyLocalForward(t, zap.NewNop(), 2)
	p := localPoolOf(t, f)

	clients := 2
	for attempt := 0; ; attempt++ {
		if attempt == 5 {
			t.Fatal("no client the forward took in while its main connection was busy started an extra connection")
		}

		waitFor(t, localTestTimeout, "two active streams on the main connection", func() bool {
			return p.streamCount() == clients && p.activeOn(0) >= 2
		})

		readThrough(t, address)
		clients++

		waitFor(t, localTestTimeout, "the forward to place the client", func() bool {
			return p.streamCount() == clients
		})

		if p.growing() {
			break
		}
	}

	waitFor(t, localTestTimeout, "an extra connection", func() bool {
		return p.streamCount() == clients && p.count() == 2 && f.server.live.Load() == 2
	})

	if got := p.streamsOn(1); got != 0 {
		t.Fatalf("the extra connection carries %d streams before the client that is to be cut, want none", got)
	}

	victim, err := net.DialTimeout("tcp", address, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the local port: %v", err)
	}
	t.Cleanup(func() { _ = victim.Close() })
	_ = victim.SetDeadline(time.Now().Add(localTestTimeout))

	_, err = io.ReadFull(victim, make([]byte, 64<<10))
	if err != nil {
		t.Fatalf("the stream did not start: %v", err)
	}

	if got := p.streamsOn(1); got != 1 {
		t.Fatalf("the extra connection, which carries the fewest, carries %d streams, want the new one", got)
	}

	f.server.mu.Lock()
	extra := f.server.conns[1]
	f.server.mu.Unlock()
	_ = extra.Close()

	var read int64
	buf := make([]byte, 64<<10)
	for {
		n, err := victim.Read(buf)
		read += int64(n)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			assertReset(t, "the stream on the extra connection", read, err)
			break
		}
	}

	waitFor(t, localTestTimeout, "the forward to go on over its main connection", func() bool {
		state, _ := f.m.LocalForwardStatus(f.key())
		return state.Status == localStatusConnected && state.Connections == 1 && f.server.live.Load() == 1
	})
}

// TestReconnectingABusySocksProxyLeavesOneConnection is
// TestReconnectingABusyLocalForwardLeavesOneConnection for a SOCKS5 proxy.
func TestReconnectingABusySocksProxyLeavesOneConnection(t *testing.T) {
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
	for f.server.live.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the busy proxy opened no extra connection")
		}

		socksConnectTo(t, state, port, source)
		time.Sleep(200 * time.Millisecond)
	}

	f.m.RequestReconnect(3)
	f.reconcile(t)

	waitFor(t, localTestTimeout, "one session on the SSH server", func() bool {
		current, _ := f.m.SocksStatus(3)
		return current.Status == localStatusConnected && current.Connections == 1 && f.server.live.Load() == 1
	})
}

// TestABusyLocalForwardThroughAJumpHostOpensMoreOverTheWholeRoute is a local
// forward of a Host reached through another. An extra connection is dialled
// over the whole route, so the Host passed through carries one more session as
// well as the Host at the end, and stopping the forward ends all of them.
func TestABusyLocalForwardThroughAJumpHostOpensMoreOverTheWholeRoute(t *testing.T) {
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	source := startSourceService(t, stop)
	targetIP, targetPortText, err := net.SplitHostPort(source)
	if err != nil {
		t.Fatalf("failed to split %s: %v", source, err)
	}
	targetPort, err := strconv.Atoi(targetPortText)
	if err != nil {
		t.Fatalf("failed to read the port of %s: %v", source, err)
	}

	localPort := freeDualStackPort(t)
	f := newJumpFixture(t, nil)
	f.addLocalForward(t, localPort, targetIP, targetPort)
	f.reconcile(t)

	key := LocalForwardKey{HostID: 1, Number: 1}
	state := waitLocalStatus(t, f.m, key, "the local forward to connect", isConnected)
	address := openedLoopback(t, state.OpenReach, localPort)

	readThrough(t, address)
	readThrough(t, address)

	keepConnecting(t, address, "an extra connection over the whole route", func() bool {
		current, _ := f.m.LocalForwardStatus(key)
		return current.Connections >= 2 && f.jump.active.Load() >= 2 && f.target.active.Load() >= 2
	})

	err = f.m.stopLocalForward(key)
	if err != nil {
		t.Fatalf("failed to stop the forward: %v", err)
	}

	waitFor(t, localTestTimeout, "every session on both servers to end", func() bool {
		return f.jump.active.Load() == 0 && f.target.active.Load() == 0
	})
}

// TestADialThatFailsOnAnExtraConnectionLeavesTheReadingAlone is a client of a
// local forward placed on an extra connection whose Host refuses the channel.
// That says nothing of the target as the main connection reaches it, so the
// reading stays where it was, while the same failure on the main connection
// is still written down.
func TestADialThatFailsOnAnExtraConnectionLeavesTheReadingAlone(t *testing.T) {
	server := startDirectSSHServer(t)
	refusing := startJumpTestServer(t)
	refusing.prohibit.Store(true)

	main, err := dialDirect(t, server)
	if err != nil {
		t.Fatalf("failed to connect to the SSH server: %v", err)
	}
	t.Cleanup(func() { _ = main.Close() })

	extra, err := dialDirect(t, &directSSHServer{addr: refusing.addr, key: refusing.key})
	if err != nil {
		t.Fatalf("failed to connect to the refusing SSH server: %v", err)
	}

	p := newSSHPool(main, sshPoolConfig{limit: func() int { return 2 }})
	p.conns = append(p.conns, &poolConn{client: extra, streams: make(map[*poolStream]struct{})})
	t.Cleanup(p.close)

	f := &localTunnel{logger: zap.NewNop(), target: "127.0.0.1:9", done: make(chan struct{}), client: main}
	f.state.ForwardReach = forwardReachable

	carry := func() {
		local, peer := net.Pipe()
		defer func() { _ = peer.Close() }()

		f.dialFailed.begin()
		f.forward(local, p, time.Second)
	}

	p.mu.Lock()
	p.conns[0].active = poolBusyStreams
	p.mu.Unlock()

	carry()

	if got := f.snapshot().ForwardReach; got != forwardReachable {
		t.Fatalf("a refusal on an extra connection turned the reading to %q, want it left at %q", got, forwardReachable)
	}

	p.mu.Lock()
	p.conns[0].active = 0
	p.conns[1].active = poolBusyStreams
	p.mu.Unlock()

	carry()

	if got := f.snapshot().ForwardReach; got != forwardUnreachable {
		t.Fatalf("a target the main connection could not reach is read as %q, want %q", got, forwardUnreachable)
	}
}
