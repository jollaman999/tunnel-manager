package tunnel

import (
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

// DefaultForwardSSHConnections is how many SSH connections a local forward or
// a SOCKS5 proxy may hold at most until SetForwardSSHConnections says
// otherwise. It is the default of the setting the startup hands over, so a
// manager that is never told runs the way an installation that never changed
// it does.
const DefaultForwardSSHConnections = 4

// The rules a pool grows and shrinks by.
//
// A stream is a client connection the forward carries, and it is active when
// it moved at least poolActiveBytes in the last poolSampleInterval: a megabyte
// a second is a transfer, and what a browser or a shell trickles is not. A
// connection that carries poolBusyStreams active streams or more is busy,
// since that is where the streams start to share what one connection gives,
// which is what the SSH server spends one core on.
//
// An extra connection that has carried nothing for poolIdleClose is closed. A
// minute outlasts the pause between two downloads of a client that fetches
// one after another, so the connection is still there for the next, and it is
// short enough that a burst of transfers does not leave a session per
// connection on the Host for long after.
const (
	poolSampleInterval = time.Second
	poolActiveBytes    = 1 << 20
	poolBusyStreams    = 2
	poolIdleClose      = time.Minute
)

// sshPool is the SSH connections one connection of a local forward or a SOCKS5
// proxy carries its clients over: the one the forward connected with, which
// is the main one, and the extra ones it opens while that one is busy.
//
// The SSH server serves each connection on a core of its own, as OpenSSH
// does, and the channels of one connection share that core. A single
// connection therefore carries two transfers no faster than it carries one,
// and the only way to carry more is more connections. They are opened only
// while transfers queue up on the ones there are, so a forward that is quiet,
// which is most of them most of the time, holds one session on the Host.
//
// Every stream goes to the connection that carries the fewest active streams
// when it starts, and stays there: a TCP connection is one channel, and a
// channel cannot move from one SSH connection to another. An extra connection
// is dialled in the background, so the stream that found the connections busy
// does not wait for it; it goes where the rule puts it among the connections
// there are, and the streams after it find the new one.
//
// The main connection is the forward's: it is what the forward connected
// with, what its status and its reachability probe are about, and what the
// monitor watches, and when it ends the forward closes the pool and connects
// again. An extra connection is the pool's own. It is watched with
// the same keepalive, and one that ends or fails it takes the streams on it
// with it and is dropped, which the forward does not notice otherwise.
type sshPool struct {
	main *ssh.Client
	// dial opens one more connection to the Host, over the whole jump route
	// of the forward, the way the main one was opened.
	dial func() (*ssh.Client, error)
	// limit is how many connections the pool may hold now, the main one
	// included. It is asked every time the pool would grow, so a setting that
	// was changed applies from the next stream on, and a pool that holds more
	// than it now may lets the extra ones go as they fall idle.
	limit func() int
	// interval is the monitoring interval, on which every extra connection
	// is sent the keepalive the monitor sends the main one.
	interval time.Duration
	logger   *zap.Logger
	fields   func(extra ...zap.Field) []zap.Field

	// sampleEvery, activeBytes and idleAfter are poolSampleInterval,
	// poolActiveBytes and poolIdleClose, as fields so that a test can run on
	// smaller numbers.
	sampleEvery time.Duration
	activeBytes int64
	idleAfter   time.Duration

	mu    sync.Mutex
	conns []*poolConn
	// closed is set once the forward let go of the pool. A connection that
	// was being dialled is closed when the dial returns.
	closed bool
	// dialing is set while an extra connection is being dialled, so that one
	// is dialled at a time.
	dialing bool
	// backoff, retryAt and lastFailure are what failed dials leave: the next
	// is not tried before retryAt, and a failure is logged only when it is not
	// the one logged last.
	backoff     reconnectBackoff
	retryAt     time.Time
	lastFailure string
	// sampling is set while the goroutine that measures the streams runs. It
	// runs while there is anything to measure or to let go of, and the next
	// stream starts it again.
	sampling bool
	stop     chan struct{}
	// running counts the goroutines the pool started that close waits for:
	// the sampler and the watcher of every extra connection.
	running sync.WaitGroup
}

// poolConn is one SSH connection of a pool and the streams on it.
type poolConn struct {
	client  *ssh.Client
	streams map[*poolStream]struct{}
	// active is how many of the streams were active at the last sample.
	active int
	// idleSince is when the last stream left an extra connection, and zero
	// while one is on it.
	idleSince time.Time
	// letGo is set before the pool closes the connection itself, so that the
	// keepalive that fails on a connection closed on purpose is not reported
	// as one that went unanswered.
	letGo atomic.Bool
}

// poolStream is one client connection carried on a connection of a pool.
type poolStream struct {
	pool *sshPool
	conn *poolConn
	// moved counts the bytes carried either way, which is what the sampler
	// reads; seen and active are what it made of them last time, under the
	// lock of the pool.
	moved  atomic.Int64
	seen   int64
	active bool
}

// sshPoolConfig is what a pool is built with besides its main connection.
type sshPoolConfig struct {
	dial     func() (*ssh.Client, error)
	limit    func() int
	interval time.Duration
	// maxInterval is the ceiling of the wait after failed dials, the one the
	// forward waits out between attempts to connect at all.
	maxInterval time.Duration
	logger      *zap.Logger
	fields      func(extra ...zap.Field) []zap.Field
}

func newSSHPool(main *ssh.Client, config sshPoolConfig) *sshPool {
	limit := config.limit
	if limit == nil {
		limit = func() int { return 1 }
	}

	logger := config.logger
	if logger == nil {
		logger = zap.NewNop()
	}

	fields := config.fields
	if fields == nil {
		fields = func(extra ...zap.Field) []zap.Field { return extra }
	}

	return &sshPool{
		main:        main,
		dial:        config.dial,
		limit:       limit,
		interval:    config.interval,
		logger:      logger,
		fields:      fields,
		sampleEvery: poolSampleInterval,
		activeBytes: poolActiveBytes,
		idleAfter:   poolIdleClose,
		conns:       []*poolConn{{client: main, streams: make(map[*poolStream]struct{})}},
		backoff:     newReconnectBackoff(config.interval, config.maxInterval),
		stop:        make(chan struct{}),
	}
}

// open places a new stream on the connection that carries the fewest active
// streams, and the fewest streams of any kind among those, and returns it.
// The caller dials over stream.client() and calls done once the stream ends.
//
// A pool that a busy connection is found in, and that may hold more
// connections than it does, starts an extra one as the stream is placed.
func (p *sshPool) open() *poolStream {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Only the connections within the limit take new streams, so that the
	// ones a lowered limit leaves over fall idle and are let go.
	usable := min(len(p.conns), max(p.limit(), 1))

	best := p.conns[0]
	busy := false
	for i, conn := range p.conns {
		if conn.active >= poolBusyStreams {
			busy = true
		}

		if i >= usable {
			continue
		}

		if conn.active < best.active || (conn.active == best.active && len(conn.streams) < len(best.streams)) {
			best = conn
		}
	}

	stream := &poolStream{pool: p, conn: best}
	best.streams[stream] = struct{}{}
	best.idleSince = time.Time{}

	if busy {
		p.growLocked()
	}
	p.sampleLocked()

	return stream
}

// client is the connection the stream is carried on.
func (s *poolStream) client() *ssh.Client {
	return s.conn.client
}

// done takes the stream off its connection.
func (s *poolStream) done() {
	p := s.pool

	p.mu.Lock()
	defer p.mu.Unlock()

	delete(s.conn.streams, s)
	if s.active {
		s.conn.active--
		s.active = false
	}

	if s.conn.client != p.main && len(s.conn.streams) == 0 {
		s.conn.idleSince = time.Now()
	}
}

// counted wraps the channel the stream was dialled on, so that what it carries
// either way is counted for the sampler. The channel is wrapped rather than
// the client connection because it is the side that is always an SSH channel,
// and what it can do besides reading and writing, closing its writing side, is
// all the copy asks of it.
func (s *poolStream) counted(channel net.Conn) net.Conn {
	return &countedConn{Conn: channel, moved: &s.moved}
}

// countedConn is an SSH channel that counts what is read from it and written
// to it.
type countedConn struct {
	net.Conn
	moved *atomic.Int64
}

func (c *countedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.moved.Add(int64(n))

	return n, err
}

func (c *countedConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.moved.Add(int64(n))

	return n, err
}

// errNoHalfClose is what CloseWrite answers for a connection that cannot close
// its writing side alone, which an SSH channel always can.
var errNoHalfClose = errors.New("the connection cannot close its writing side alone")

func (c *countedConn) CloseWrite() error {
	half, ok := c.Conn.(halfCloser)
	if !ok {
		return errNoHalfClose
	}

	return half.CloseWrite()
}

// growLocked starts dialling an extra connection unless one is being dialled,
// the pool holds as many as it may, or the dials before it failed and the
// wait after them has not passed. The caller holds p.mu.
func (p *sshPool) growLocked() {
	if p.closed || p.dialing || p.dial == nil || len(p.conns) >= p.limit() || time.Now().Before(p.retryAt) {
		return
	}

	p.dialing = true

	go p.grow()
}

// grow dials one extra connection and adds it to the pool.
//
// A dial that fails leaves the forward as it was: it is still carried on the
// connections it has, and its status is the main connection's. It is logged
// as a warning, once for a failure that repeats, and the next one is not tried
// until a wait that doubles with each failure in a row has passed, the way a
// forward waits between attempts to connect at all.
func (p *sshPool) grow() {
	client, err := p.dial()

	p.mu.Lock()
	p.dialing = false

	if err != nil {
		wait := p.backoff.failed()
		p.retryAt = time.Now().Add(wait)
		repeated := err.Error() == p.lastFailure
		p.lastFailure = err.Error()
		count := len(p.conns)
		closed := p.closed
		p.mu.Unlock()

		// A dial that fails after the forward let go of the pool failed for
		// nothing anybody is waiting on, as a forward that stopped while it
		// was under way.
		if !repeated && !closed {
			p.logger.Warn("failed to open an extra SSH connection for a busy forward, which goes on over the "+
				strconv.Itoa(count)+" it has; trying again in "+strconv.Itoa(retryInSec(wait))+" seconds at the earliest",
				append([]zap.Field{logid.TunnelExtraSshConnectFailed.Field()},
					p.fields(zap.Int("connections", count), zap.Int("retry_in_sec", retryInSec(wait)),
						zap.Error(err))...)...)
		}

		return
	}

	if p.closed || len(p.conns) >= p.limit() {
		p.mu.Unlock()
		_ = client.Close()

		return
	}

	p.backoff.reset()
	p.retryAt = time.Time{}
	p.lastFailure = ""

	conn := &poolConn{client: client, streams: make(map[*poolStream]struct{}), idleSince: time.Now()}
	p.conns = append(p.conns, conn)
	count := len(p.conns)

	p.running.Add(1)
	// The streams that made the pool busy may all have ended while the dial
	// was under way, and the sampler with them, since it stops once there is
	// nothing to measure. It is started again here, or the connection would
	// stay until the next stream rather than being let go once idle.
	p.sampleLocked()
	p.mu.Unlock()

	p.logger.Debug("opened an extra SSH connection for a busy forward",
		append([]zap.Field{logid.TunnelExtraSshConnected.Field()}, p.fields(zap.Int("connections", count))...)...)

	go p.watch(conn)
}

// watch keeps an extra connection until it ends, sending it the keepalive the
// monitor sends the main connection once an interval, and takes it out of the
// pool once it has ended. One that fails the keepalive is closed, which ends
// it and the streams on it.
func (p *sshPool) watch(conn *poolConn) {
	defer p.running.Done()

	lost := make(chan struct{})
	go func() {
		_ = conn.client.Wait()
		close(lost)
	}()

	p.keepAlive(conn, lost)

	p.mu.Lock()
	removed := p.removeLocked(conn)
	count := len(p.conns)
	p.mu.Unlock()

	if removed {
		p.logger.Debug("an extra SSH connection of the forward ended",
			append([]zap.Field{logid.TunnelExtraSshClosed.Field()},
				p.fields(zap.String("reason", "ended"), zap.Int("connections", count))...)...)
	}
}

// keepAlive sends the client of conn a keepalive once an interval until lost
// is closed, and closes a client that fails one, which closes lost. It waits
// on a timer set again after each check for the reason
// SSHTunnel.monitorConnection does. A pool with no interval sends none and
// only waits. A keepalive that fails because the pool closed the connection
// itself is not logged.
func (p *sshPool) keepAlive(conn *poolConn, lost <-chan struct{}) {
	client := conn.client

	if p.interval <= 0 {
		<-lost
		return
	}

	timer := time.NewTimer(p.interval)
	defer timer.Stop()

	for {
		select {
		case <-lost:
			return
		case <-timer.C:
			err := sendKeepalive(client, monitorCheckTimeout(p.interval))
			if err != nil && !conn.letGo.Load() {
				p.logger.Warn("an extra SSH connection of the forward did not answer its keepalive and was closed",
					append([]zap.Field{logid.TunnelExtraSshKeepaliveFailed.Field()}, p.fields(zap.Error(err))...)...)
				_ = client.Close()
			}
			timer.Reset(p.interval)
		}
	}
}

// removeLocked takes an extra connection out of the pool and reports whether
// it was in it. The caller holds p.mu.
func (p *sshPool) removeLocked(conn *poolConn) bool {
	for i, held := range p.conns {
		if held == conn && i > 0 {
			p.conns = append(p.conns[:i], p.conns[i+1:]...)
			return true
		}
	}

	return false
}

// sampleLocked starts the sampler unless it runs already. The caller holds
// p.mu.
func (p *sshPool) sampleLocked() {
	if p.sampling || p.closed {
		return
	}

	p.sampling = true
	p.running.Add(1)

	go p.sample()
}

// sample measures the streams once every sampleEvery until there is nothing
// left to measure or let go of, or the pool is closed.
func (p *sshPool) sample() {
	defer p.running.Done()

	ticker := time.NewTicker(p.sampleEvery)
	defer ticker.Stop()

	for {
		select {
		case <-p.stop:
			return
		case now := <-ticker.C:
			if !p.sampleOnce(now) {
				return
			}
		}
	}
}

// sampleOnce marks every stream active or not by what it moved since the last
// sample, closes the extra connections that have been idle for idleAfter, and
// those a lowered limit leaves over as soon as they carry nothing, and reports
// whether the sampler is to go on.
func (p *sshPool) sampleOnce(now time.Time) bool {
	p.mu.Lock()

	limit := max(p.limit(), 1)
	streams := 0

	var idle []*poolConn
	kept := p.conns[:0]
	for i, conn := range p.conns {
		conn.active = 0
		for stream := range conn.streams {
			moved := stream.moved.Load()
			stream.active = moved-stream.seen >= p.activeBytes
			stream.seen = moved
			if stream.active {
				conn.active++
			}
		}
		streams += len(conn.streams)

		if i > 0 && len(conn.streams) == 0 && !conn.idleSince.IsZero() &&
			(i >= limit || now.Sub(conn.idleSince) >= p.idleAfter) {
			idle = append(idle, conn)
			continue
		}

		kept = append(kept, conn)
	}
	for i := len(kept); i < len(p.conns); i++ {
		p.conns[i] = nil
	}
	p.conns = kept
	count := len(p.conns)

	more := !p.closed && (count > 1 || streams > 0)
	if !more {
		p.sampling = false
	}
	p.mu.Unlock()

	for _, conn := range idle {
		conn.letGo.Store(true)
		_ = conn.client.Close()

		p.logger.Debug("closed an extra SSH connection the forward no longer needs",
			append([]zap.Field{logid.TunnelExtraSshClosed.Field()},
				p.fields(zap.String("reason", "idle"), zap.Int("connections", count))...)...)
	}

	return more
}

// count is how many connections the pool holds, the main one included. A nil
// pool, which is a forward with no connection, holds none.
func (p *sshPool) count() int {
	if p == nil {
		return 0
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.conns)
}

// close closes every extra connection and waits for the goroutines of the
// pool to end. The main connection is the forward's to close. A connection
// still being dialled is closed as its dial returns, which close does not wait
// for: the dial is bounded by the timeout of every hop, and a Stop that waited
// on it would hold up the reconcile pass behind a Host that does not answer.
func (p *sshPool) close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.running.Wait()

		return
	}

	p.closed = true
	close(p.stop)

	extras := append([]*poolConn(nil), p.conns[1:]...)
	p.conns = p.conns[:1]
	p.mu.Unlock()

	for _, conn := range extras {
		conn.letGo.Store(true)
		_ = conn.client.Close()
	}

	p.running.Wait()
}
