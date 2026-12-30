package tunnel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

// The statuses a local forward reports. The two host key refusals are the
// exported StatusHostKeyUnapproved and StatusHostKeyMismatch, which a failed
// connection leaves through connectFailureStatus the way it does on a tunnel,
// and a route through a disabled Host is the exported StatusJumpHostDisabled.
const (
	localStatusStarting     = "starting"
	localStatusConnected    = "connected"
	localStatusReconnecting = "reconnecting"
	localStatusError        = "error"
)

// LocalForwardKey names one local forward: the Host that carries it and which
// forward of that Host it is. It is the key of the table (models.LocalForward),
// so a running forward is registered and reported under the same pair the row
// is read and written by, and neither has to be looked up to reach the other.
type LocalForwardKey struct {
	HostID uint
	Number uint
}

// localForwardKeyOf is the key of one row.
func localForwardKeyOf(lf *models.LocalForward) LocalForwardKey {
	return LocalForwardKey{HostID: lf.HostID, Number: lf.Number}
}

// LocalForwardState is what a running local forward reports about itself. It
// is kept in memory rather than in a table: a local forward has no row of its
// own to write it to, and what it says is only true of this process anyway.
type LocalForwardState struct {
	Status    string `json:"status"`
	LastError string `json:"last_error"`
	// LastErrorCode and LastErrorArgs are the sentence LastError is and the
	// values it is written with, as models.Tunnel carries them, so that a
	// screen can say it in its own language.
	LastErrorCode   string            `json:"last_error_code"`
	LastErrorArgs   map[string]string `json:"last_error_args,omitempty"`
	RetryCount      int               `json:"retry_count"`
	LastConnectedAt time.Time         `json:"last_connected_at"`
	// JumpSeq, JumpHostID and JumpReason are where on the jump route of the
	// Host the connection stopped and why, as models.Tunnel carries them.
	JumpSeq    int    `json:"jump_seq"`
	JumpHostID uint   `json:"jump_host_id"`
	JumpReason string `json:"jump_reason"`
	// ForwardReach is what the reachability probe, or the last client carried
	// or turned away, found of the target over the connection that stands, in
	// the words a tunnel writes to models.Tunnel.ForwardReach. It is "unknown"
	// from the moment a connection stands until the probe of that connection
	// answers, and it is measured again on every interval of the monitor
	// while it is not reachable.
	ForwardReach string `json:"forward_reach"`
	// OpenReach is which of the two addresses of the bind scope the listen
	// pair of the connection that stands opened on this machine, in the words
	// models.Tunnel.OpenReach carries: "both", "ipv4" or "ipv6". It is empty
	// until a connection has opened the pair, and emptied when the pair could
	// not be opened at all. Unlike on a tunnel it is a measurement and not an
	// answer: the listeners are opened here, so a half that is missing is one
	// this machine refused, most often because something else holds the port
	// on that address. It is only a fact about a forward that is connected; one
	// that is reconnecting keeps what the last connection opened, both while
	// its listeners are closed between attempts and while an attempt holds
	// them open and waits on the Host. One that gave up on a refused login or
	// host key is not coming back on its own, and both readings are emptied
	// on it.
	OpenReach string `json:"open_reach"`
	// Connections is how many SSH connections the forward holds to the Host:
	// the one it connected with and the extra ones it opened while transfers
	// queued up on it (sshPool). It is 0 while none stands. It is not kept
	// in the state like the rest, since the pool changes it on its own, and is
	// read as the state is.
	Connections int `json:"connections"`
}

// localTunnel carries one local forward: an SSH connection to the Host, and
// on this machine a listener pair on the local port whose connections are
// dialled onward from the Host to the target.
//
// It follows SSHTunnel in how it connects, watches and retries, and differs in
// where the listeners are. They are opened here with net.Listen, before the
// Host is dialled, and closed whenever the dial fails or the connection falls,
// so a client of the local port is refused outright between attempts, while
// there is no Host on the way to carry it, rather than being accepted and
// dropped.
type localTunnel struct {
	// id is which forward of its Host this is. Every line about the forward
	// carries it beside hostID, and the two together are the row.
	id     uint
	hostID uint
	// listen is the pair of addresses of this machine the local port is
	// opened on, one per address family.
	listen localPair
	server string
	target string
	// allowed is the parsed LocalForward.AllowedSources. A connection from a
	// source outside it is closed before anything is dialled for it, the way
	// the SOCKS5 proxy closes one.
	allowed []netip.Prefix
	config  *ssh.ClientConfig
	// jumps and refusal are SSHTunnel.jumps and SSHTunnel.refusal for a
	// local forward.
	jumps   []sshHop
	refusal *routeRefusal
	// login is SSHTunnel.login.
	login *hopLogin
	// connFP is written before the forward is registered and never again,
	// the way SSHTunnel.connFP is.
	connFP   connFingerprint
	interval time.Duration
	// maxInterval is the ceiling of the wait before a failed connection is
	// tried again. It is written before the forward starts and never again.
	// Zero leaves every wait at the interval.
	maxInterval time.Duration
	// backoff is the wait before the next attempt. Start and establish are
	// the only ones to touch it, and they run on the one goroutine.
	backoff reconnectBackoff

	client   *ssh.Client
	clientMu sync.RWMutex
	// pool is what the clients of the connection that stands are carried
	// over, with client as its main connection. It is set and emptied with
	// client, under clientMu.
	pool *sshPool
	// opening is the listener pair of an attempt that is dialling the Host,
	// and nil while none is. It is set and emptied under clientMu, so that a
	// Stop that comes during the dial closes the pair itself.
	opening *openForwards
	// maxConns is how many SSH connections the forward may hold at once,
	// read every time it would open one more. Nil holds it to the one.
	maxConns func() int

	// probing is set while a probe the monitor started is still waiting on
	// the target, so that a target that answers nothing is not dialled again
	// on the next interval before the first dial has given up.
	probing atomic.Bool

	stateMu sync.Mutex
	state   LocalForwardState

	// refusedLog is what connections from a source not allowed have been
	// logged.
	refusedLog countedLog

	// conns is the count of forwarded connections this forward takes a place
	// in. Nil is the one the whole process shares; a test gives its own.
	conns *connLimit
	// overLimit is what connections closed over the limit have been logged.
	overLimit countedLog
	// dialFailed is what connections the target could not be reached for
	// have been logged.
	dialFailed dialFailures

	done     chan struct{}
	stopOnce sync.Once
	// listening counts the listener pairs that are open over a connection
	// that stands, so Stop can wait for the local port to be free before a
	// forward rebuilt on it starts. It is only added to under clientMu while
	// done is still open, which keeps the Add ahead of the Wait in Stop. A
	// pair that waits on the dial is not counted: it is opening, which Stop
	// closes.
	listening sync.WaitGroup
	logger    *zap.Logger
}

// LocalForwardAddresses returns the listen pair, the SSH server and the target
// of a local forward. Both the forward and its fingerprint are built from
// these, the way tunnelAddresses is used for the tunnels.
//
// It is exported because the status answer carries those addresses on the rows
// it makes for the local forwards, and where a forward listens is decided by
// the bind scope. Working that out a second time in the API would be a second
// place keeping that rule, and a row would then say one thing while the
// forward did another.
func LocalForwardAddresses(host *models.Host, lf *models.LocalForward) (listenV4, listenV6, server, target string) {
	bindV4, bindV6 := bindScopeAddresses(lf.BindScope)
	port := strconv.Itoa(lf.LocalPort)

	return net.JoinHostPort(bindV4, port),
		net.JoinHostPort(bindV6, port),
		net.JoinHostPort(host.Address, strconv.Itoa(host.Port)),
		net.JoinHostPort(lf.TargetAddress, strconv.Itoa(lf.TargetPort))
}

// localForwardFingerprint is connectionFingerprint for a local forward: the
// server, the user, every credential, the trusted host key, the listen pair,
// the target and the jump route, each with its length in front. The reasons
// each of them is in there are the ones given at connectionFingerprint. The
// allowed sources are in there for the reason socksFingerprint carries them: a
// list that was changed has to reach the forward, and it is read where the
// forward is built.
func localForwardFingerprint(host *models.Host, lf *models.LocalForward, creds hostCreds,
	jumps []jumpHop) connFingerprint {
	listenV4, listenV6, server, target := LocalForwardAddresses(host, lf)

	h := sha256.New()
	for _, value := range append([]string{
		server, target, listenV4, listenV6, host.User,
		creds.password, creds.privateKey, creds.passphrase,
		host.HostKey, lf.AllowedSources,
	}, jumpFingerprintValues(jumps)...) {
		_, _ = fmt.Fprintf(h, "%d:%s", len(value), value)
	}

	return connFingerprint(h.Sum(nil))
}

func newLocalTunnel(lf *models.LocalForward, host *models.Host, config *ssh.ClientConfig,
	interval time.Duration, logger *zap.Logger) (*localTunnel, error) {
	listenV4, listenV6, serverAddr, target := LocalForwardAddresses(host, lf)

	allowed, err := ParseAllowedSources(lf.AllowedSources)
	if err != nil {
		return nil, fmt.Errorf("failed to read the allowed sources: %w", err)
	}

	v4, err := net.ResolveTCPAddr("tcp4", listenV4)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve local address: %w", err)
	}

	v6, err := net.ResolveTCPAddr("tcp6", listenV6)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve local IPv6 address: %w", err)
	}

	return &localTunnel{
		id:       lf.Number,
		hostID:   host.ID,
		listen:   localPair{v4: v4, v6: v6},
		server:   dialAddress(serverAddr),
		target:   target,
		allowed:  allowed,
		config:   config,
		interval: interval,
		state:    LocalForwardState{Status: localStatusStarting},
		done:     make(chan struct{}),
		logger:   logger,
	}, nil
}

// fields are what every line about this forward carries.
func (f *localTunnel) fields(extra ...zap.Field) []zap.Field {
	return append([]zap.Field{
		zap.Uint("local_forward_number", f.id),
		zap.Uint("host_id", f.hostID),
		zap.String("local", f.listen.String()),
		zap.String("server", f.server),
		zap.String("target", f.target),
	}, extra...)
}

func (f *localTunnel) snapshot() LocalForwardState {
	f.stateMu.Lock()
	state := f.state
	f.stateMu.Unlock()

	state.Connections = f.currentPool().count()

	return state
}

// currentPool is the pool of the connection that stands, and nil while none
// does.
func (f *localTunnel) currentPool() *sshPool {
	f.clientMu.RLock()
	defer f.clientMu.RUnlock()

	return f.pool
}

// route is SSHTunnel.route for a local forward.
func (f *localTunnel) route() []sshHop {
	return withTarget(f.jumps, f.hostID, f.server, f.config, f.login)
}

// newPool is the pool the clients of client are carried over. An extra
// connection is dialled over the whole route the forward connects over, jump
// hosts included, so each of them carries one more session as well.
func (f *localTunnel) newPool(client *ssh.Client) *sshPool {
	return newSSHPool(client, sshPoolConfig{
		dial: func() (*ssh.Client, error) {
			extra, _, err := dialRoute(f.done, f.route())
			return extra, err
		},
		limit:       f.maxConns,
		interval:    f.interval,
		maxInterval: f.maxInterval,
		logger:      f.logger,
		fields:      f.fields,
	})
}

func (f *localTunnel) setState(change func(state *LocalForwardState)) {
	f.stateMu.Lock()
	defer f.stateMu.Unlock()

	change(&f.state)
}

func (f *localTunnel) stopped() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

// errLocalForwardStopped is what establish returns when Stop ended it, which
// is not a failure and is not retried.
var errLocalForwardStopped = errors.New("local forward stopped")

// establish opens the local port, connects, and carries what it accepts until
// the SSH connection or a listener ends.
//
// The port is opened before the Host is dialled. A port that another program
// holds is a failure of this machine that no login changes, and dialled first
// every attempt on it logged in to the Host, and to every Host of its jump
// route, only to log out again once the port was refused, as often as the
// forward was tried again and for as long as the port stayed held. A client
// that connects while the Host is dialled waits in the backlog of the port and
// is carried once the connection stands, or let go when the port is closed on
// a dial that failed.
func (f *localTunnel) establish() error {
	// The port is opened under clientMu, after done is looked at, and stays in
	// opening while the Host is dialled, so a Stop comes either before it and
	// nothing is opened, or after it and closes the port itself. Opened before
	// the lock, a Stop in between would find nothing to close and return with
	// the port still held, and a forward rebuilt on it would be refused the
	// address. Stop closes the port rather than waiting for the attempt,
	// which waits on the Host for as long as the Host takes to answer.
	// Opening is two binds on this machine and waits on nothing across a
	// network, so the lock is not held for longer than the status reads that
	// share it can stand.
	f.clientMu.Lock()
	if f.stopped() {
		f.clientMu.Unlock()

		return errLocalForwardStopped
	}

	opened, err := openLocalListeners(f.listen)
	if err != nil {
		f.clientMu.Unlock()

		f.logger.Error("failed to open the local port of the local forward",
			append([]zap.Field{logid.TunnelLocalForwardListenFailed.Field()}, f.fields(zap.Error(err))...)...)

		f.setState(func(state *LocalForwardState) {
			state.Status = localStatusError
			state.LastError = err.Error()
			state.LastErrorCode, state.LastErrorArgs = failureFields(err)
			jumpFailure{}.setOnLocalForward(state)
			state.OpenReach = ""
		})

		return fmt.Errorf("failed to open the local port: %w", err)
	}
	f.opening = opened
	f.clientMu.Unlock()

	client, _, err := dialRoute(f.done, f.route())

	// The pair is counted in listening under the lock Stop closes done under,
	// so a Stop that comes after it waits for the port to be closed, and one
	// that came before it has closed the port already.
	f.clientMu.Lock()
	f.opening = nil
	if f.stopped() {
		f.clientMu.Unlock()
		opened.close()
		if client != nil {
			_ = client.Close()
		}

		return errLocalForwardStopped
	}

	if err != nil {
		f.clientMu.Unlock()
		opened.close()

		f.logger.Error("failed to establish SSH connection",
			append([]zap.Field{logid.TunnelSshConnectFailed.Field()}, f.fields(zap.Error(err))...)...)

		f.setState(func(state *LocalForwardState) {
			state.Status = connectFailureStatus(err)
			state.LastError = err.Error()
			state.LastErrorCode, state.LastErrorArgs = failureFields(err)
			jumpFailureOf(err).setOnLocalForward(state)

			// A forward that is tried again keeps what its last connection
			// read until the next one stands, since that connection is the
			// one it is on its way back to. One that gives up here is not on
			// its way back to anything: nothing is opened and nothing is
			// carried until somebody answers the refusal, and a reading left
			// on it says a port is open and a target is reached where
			// neither is.
			if stopsRetrying(err) {
				state.ForwardReach = ""
				state.OpenReach = ""
			}
		})

		return fmt.Errorf("failed to establish SSH connection: %w", err)
	}
	pool := f.newPool(client)

	f.listening.Add(1)
	f.client = client
	f.pool = pool
	f.clientMu.Unlock()

	// The pool is closed before the pair is counted out, so that a Stop that
	// returns has let go of the extra connections as well as of the port.
	defer func() {
		opened.close()
		pool.close()
		f.listening.Done()
	}()

	f.backoff.reset()

	f.setState(func(state *LocalForwardState) {
		state.Status = localStatusConnected
		state.RetryCount = 0
		state.LastError = ""
		state.LastErrorCode = ""
		state.LastErrorArgs = nil
		jumpFailure{}.setOnLocalForward(state)
		state.LastConnectedAt = time.Now()
		state.OpenReach = opened.reach
		// What the last connection measured says nothing about this one, which
		// may go to a Host that was reconfigured or to a target that came back
		// in between, so the reading goes back to unknown until the probe below
		// answers for the connection that stands. A tunnel row is emptied the
		// same way on connecting (ssh.go, Start).
		state.ForwardReach = forwardReachUnknown
	})

	// Measured as soon as the connection stands, again by every connection a
	// client makes, and again by the monitor on every interval the reading is
	// not reachable: a target is not bound to the connection, and one that was
	// not up yet when the forward connected, as a container that starts after
	// the service does at boot, would otherwise keep a reading that is no
	// longer true until the forward reconnected. A reachable target is not
	// dialled by the monitor, for the reason measureAgain gives, and one that
	// went away is read as gone by the next client it turns away. It is not
	// measured per status read, which would be one connection to the target
	// per forward per reader.
	go f.recordForwardReach(client)

	// refused is the half of the pair that did not open, and is nil when both
	// did, in which case zap leaves the field out.
	f.logger.Info("local forward connected",
		append([]zap.Field{logid.TunnelLocalForwardConnected.Field()},
			f.fields(zap.String("open_reach", opened.reach), zap.NamedError("refused", opened.refused))...)...)

	listeners := opened.listeners()
	ends := make(chan error, len(listeners))
	closing := make(chan struct{})

	var accepting sync.WaitGroup
	for _, listener := range listeners {
		accepting.Add(1)

		go func(listener net.Listener) {
			defer accepting.Done()

			ends <- f.accept(listener, pool, closing)
		}(listener)
	}

	// client.Wait returns once the SSH connection is gone, whether the far
	// side dropped it, the monitor closed it or Stop did.
	lost := make(chan struct{})
	go func() {
		_ = client.Wait()
		close(lost)
	}()

	var acceptErr error
	select {
	case <-lost:
	case acceptErr = <-ends:
	}

	close(closing)
	opened.close()
	accepting.Wait()

	f.clientMu.Lock()
	if f.client == client {
		f.client = nil
		f.pool = nil
	}
	f.clientMu.Unlock()
	_ = client.Close()
	pool.close()
	<-lost

	if f.stopped() {
		return errLocalForwardStopped
	}

	if acceptErr != nil {
		f.logger.Error("listener accept error",
			append([]zap.Field{logid.TunnelListenerAcceptFailed.Field()}, f.fields(zap.Error(acceptErr))...)...)
	} else {
		f.logger.Info("connection closed",
			append([]zap.Field{logid.TunnelConnectionClosed.Field()}, f.fields()...)...)
	}

	f.setState(func(state *LocalForwardState) {
		state.Status = localStatusReconnecting
		state.RetryCount++
		if acceptErr != nil {
			state.LastError = acceptErr.Error()
			state.LastErrorCode, state.LastErrorArgs = acceptFailed(acceptErr)
		}
	})

	return errConnectionClosed
}

// accept carries what one listener accepts and returns what ended it. A
// listener that establish closed itself ends with nil, and so does a wait
// after an Accept error that closing or Stop cut short.
func (f *localTunnel) accept(listener net.Listener, pool *sshPool, closing <-chan struct{}) error {
	err := acceptLoop{
		passes:  acceptErrorPasses,
		closing: closing,
		done:    f.done,
		admit: func(conn net.Conn) bool {
			if sourceAllowed(f.allowed, conn.RemoteAddr()) {
				return true
			}

			_ = conn.Close()
			f.refused(conn.RemoteAddr())
			return false
		},
		limit: f.conns.orShared(),
		over:  f.closedOverLimit,
		begin: f.dialFailed.begin,
		serve: func(conn net.Conn) {
			f.forward(conn, pool, forwardIdleTimeout)
		},
	}.run(listener)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}

	return err
}

// closedOverLimit is socksTunnel.closedOverLimit for a local forward.
func (f *localTunnel) closedOverLimit(source net.Addr) {
	f.overLimit.note(source, f.logClosedOverLimit)
}

func (f *localTunnel) logClosedOverLimit(source net.Addr, count int) {
	f.logger.Warn("closed a connection because the forwarded connections reached their limit",
		append([]zap.Field{logid.TunnelConnectionLimitReached.Field()},
			f.fields(zap.String("source", source.String()), zap.Int("closed", count),
				zap.Int64("limit", f.conns.orShared().ceiling()))...)...)
}

// refused is socksTunnel.refused for a local forward: a connection from a
// source that is not allowed is logged at most once every
// socksRefusalLogInterval, with the number refused since the last line.
func (f *localTunnel) refused(source net.Addr) {
	f.refusedLog.note(source, f.logRefused)
}

func (f *localTunnel) logRefused(source net.Addr, count int) {
	f.logger.Info("refused a connection to the local forward from a source that is not allowed",
		append([]zap.Field{logid.TunnelLocalForwardSourceRefused.Field()},
			f.fields(zap.String("source", source.String()), zap.Int("refused", count))...)...)
}

// forward joins a connection the local port accepted to the target, dialled
// from the Host over the connection of the pool the stream is placed on. The
// dial is bounded by forwardDialTimeout for the reason it bounds the dial of a
// tunnel: the Host waits on the target, and a target that answers nothing
// would otherwise hold the connection for as long as the Host cares to retry.
//
// What the dial finds is written down as the reading of the target only when
// it went over the main connection, which is the connection the readings of
// the forward are kept for. A dial over an extra connection can fail for that
// connection alone, as one that is going away, and the reading would then say
// the target is gone while the main connection reaches it.
//
// The dial was counted with dialFailed.begin before forward was called.
func (f *localTunnel) forward(localConn net.Conn, pool *sshPool, idleTimeout time.Duration) {
	defer func() {
		_ = localConn.Close()
	}()

	stream := pool.open()
	defer stream.done()

	client := stream.client()
	onMain := client == pool.main

	ctx, cancel := context.WithTimeout(context.Background(), forwardDialTimeout)
	remoteConn, err := client.DialContext(ctx, "tcp", f.target)
	cancel()
	if err != nil {
		// The line below is the warning, so the reading is written without
		// one of its own.
		if onMain {
			f.noteForwardReach(client, forwardUnreachable, false)
		}
		f.dialFailed.failed(localConn.RemoteAddr(), func(source net.Addr, count int) {
			f.logDialFailed(source, count, err)
		})
		return
	}
	f.dialFailed.succeeded()
	// A client was carried to the target, which is the very thing the probe
	// asks, so the reading follows it at once rather than on the next
	// interval.
	if onMain {
		f.noteForwardReach(client, forwardReachable, false)
	}
	defer func() {
		_ = remoteConn.Close()
	}()

	joinConns(localConn, stream.counted(remoteConn), client, idleTimeout, f.logger)
}

// logDialFailed writes the line for connections the target could not be
// reached for. Every client of a forward whose target is down is turned away
// the same way, and one that retries at once would otherwise write a line per
// attempt, so the line is written at most once every socksRefusalLogInterval
// with the number turned away since the last one. err is what the last of them
// was told.
func (f *localTunnel) logDialFailed(source net.Addr, count int, err error) {
	f.logger.Error("failed to reach the target of the local forward through the Host",
		append([]zap.Field{logid.TunnelLocalForwardTargetDialFailed.Field()},
			f.fields(zap.String("source", source.String()), zap.Int("failed", count), zap.Error(err))...)...)
}

// probeLocalForwardReach reports whether the target answers a connection
// opened from the Host, in the words models.Tunnel.ForwardReach carries.
//
// A silence is written down as the target being unreachable, where a tunnel
// writes one down as unknown. The difference is what does the dialling. A
// tunnel probes the forwarded port from this process, which is not the machine
// the port was opened on and cannot try every address it may have been opened
// at, so nothing coming back may mean only that the probe was in no position
// to see it. This probe asks the Host to dial the target, which is the very
// thing every connection to the local port asks of it, over the connection
// those connections are carried on: what the probe is told is what a client of
// this forward would be told a moment later, so there is nothing here that a
// silence could mean instead.
//
// The connection is closed as soon as it stands, for the reason the tunnel
// probe closes its own: the dial is the whole measurement and a probe left
// open is a channel held for the life of the connection.
func probeLocalForwardReach(client *ssh.Client, target string, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	conn, err := client.DialContext(ctx, "tcp", target)
	if err != nil {
		return forwardUnreachable
	}
	_ = conn.Close()

	return forwardReachable
}

// recordForwardReach measures the target and writes the reading to the state
// of the forward.
//
// It runs beside the accept loop and the monitor rather than in them, for the
// reason the tunnel runs its own probe apart: the dial waits out its whole
// bound against a target that answers nothing, and the loops it would hold are
// the one carrying the traffic of the forward and the one that watches the
// connection.
func (f *localTunnel) recordForwardReach(measured *ssh.Client) {
	reach := probeLocalForwardReach(measured, f.target, forwardProbeTimeout)

	f.noteForwardReach(measured, reach, true)
}

// noteForwardReach writes reach as the reading of the forward when measured is
// still the connection that stands. warn logs the warning below when the
// reading turns to unreachable, which the probe asks for and a client that ran
// into the target does not, since it logs a line of its own. A reading that
// stays unreachable is not logged again, so a target that is down for an hour
// is one line and not one per interval.
//
// A reading taken on a connection that is no longer the current one is
// dropped. The forward reconnected while the probe was waiting, a probe of its
// own is running for the connection that replaced it, and writing here would
// put the reading of a connection that is gone on the forward that is up.
//
// The connection is looked at inside setState, in the same hold of stateMu as
// the write, for the reason SSHTunnel.recordListenAddresses looks at it under
// tunnelMu: establish makes a connection current before it writes the state
// that sets the reading back to unknown, so either the replacement is current
// by the time this looks, or its write comes after this one. stateMu is taken
// before clientMu here and nowhere the other way round: establish and Stop
// take clientMu and let it go before they write the state.
func (f *localTunnel) noteForwardReach(measured *ssh.Client, reach string, warn bool) {
	turned := false

	f.setState(func(state *LocalForwardState) {
		f.clientMu.RLock()
		current := f.client
		f.clientMu.RUnlock()

		if current != measured {
			return
		}

		turned = state.ForwardReach != reach
		state.ForwardReach = reach
	})

	if !warn || !turned || reach != forwardUnreachable {
		return
	}

	// Logged under the id the same failure carries when a client runs into it,
	// because it is that failure: the Host could not reach the target. What is
	// different is only that nobody was waiting on this one.
	f.logger.Warn("the target of the local forward did not answer a connection dialled from the Host, so "+
		"the forward is connected but carries nothing. Check that the target is listening and that the "+
		"Host is allowed to reach it, and that the SSH server allows this connection to open one "+
		"(AllowTcpForwarding and PermitOpen in sshd_config for OpenSSH)",
		append([]zap.Field{logid.TunnelLocalForwardTargetDialFailed.Field()}, f.fields()...)...)
}

// monitor checks the SSH connection every interval the way
// SSHTunnel.monitorConnection does, and closes one that no longer answers:
// establish sees the connection end and takes the forward down to be connected
// again. A connection that answers has its target measured again while the
// reading is not reachable, see measureAgain.
func (f *localTunnel) monitor(stop <-chan struct{}) {
	watchSSHConnection(stop, f.interval, f.currentClient, f.logger, f.fields, f.measureAgain)
}

// measureAgain starts a probe of the target over client while the reading is
// anything but reachable, unless the one it started last is still waiting.
//
// A reading of reachable is left to the clients of the forward. Every probe is
// a connection the target accepts and sees closed before a byte is sent, and a
// service that counts those against the address they came from, as MariaDB
// does with its host cache, blocks the Host after a hundred or so, which at
// one per interval is minutes, while the reading would go on saying reachable.
// A client that is turned away sets the reading to unreachable at once, see
// forward, so a target that went away is read as gone on the next connection
// anyone makes to it, and from then on the monitor dials it again on every
// interval to see it come back.
//
// A target that answers nothing holds a probe for forwardProbeTimeout, which
// may be longer than the interval, and a second dial into the same silence
// would tell nothing the first does not.
func (f *localTunnel) measureAgain(client *ssh.Client) {
	if f.snapshot().ForwardReach == forwardReachable {
		return
	}

	if !f.probing.CompareAndSwap(false, true) {
		return
	}

	go func() {
		defer f.probing.Store(false)
		f.recordForwardReach(client)
	}()
}

func (f *localTunnel) currentClient() *ssh.Client {
	f.clientMu.RLock()
	defer f.clientMu.RUnlock()

	return f.client
}

// watchSSHConnection is the loop of monitor, shared with the SOCKS5 proxies,
// which hold their connection the same way. current returns the connection
// that stands, or a nil client while there is none, and fields are what every
// line about the owner carries. answered, when it is not nil, is handed a
// connection that answered its check. It waits on a timer set again after each
// check for the reason SSHTunnel.monitorConnection does.
func watchSSHConnection(stop <-chan struct{}, interval time.Duration,
	current func() *ssh.Client, logger *zap.Logger, fields func(extra ...zap.Field) []zap.Field,
	answered func(client *ssh.Client)) {
	timer := time.NewTimer(interval)
	defer timer.Stop()

	timeout := monitorCheckTimeout(interval)

	for {
		select {
		case <-stop:
			return
		case <-timer.C:
			client := current()
			if checkSSHConnection(client, timeout, logger, fields) && answered != nil {
				answered(client)
			}
			timer.Reset(interval)
		}
	}
}

// checkSSHConnection is one check of watchSSHConnection. It is
// SSHTunnel.checkConnection for a connection that has nothing to report but
// its end: a client that fails the check is closed, and a nil one is skipped.
// The keepalive is the whole check, for the reason SSHTunnel.checkConnection
// gives. It reports whether client answered, which a nil one did not.
func checkSSHConnection(client *ssh.Client, timeout time.Duration,
	logger *zap.Logger, fields func(extra ...zap.Field) []zap.Field) bool {
	if client == nil {
		return false
	}

	err := sendKeepalive(client, timeout)
	if err != nil {
		logger.Warn("SSH keepalive check failed, attempting reconnection",
			append([]zap.Field{logid.TunnelKeepaliveFailed.Field()}, fields(zap.Error(err))...)...)
		_ = client.Close()
		return false
	}

	return true
}

// waitBeforeRetry waits for wait and reports whether the forward should keep
// running.
func (f *localTunnel) waitBeforeRetry(wait time.Duration) bool {
	return waitUnlessDone(f.done, wait)
}

// waitUnlessDone waits for wait and reports false if done closes first. It is
// waitBeforeRetry for anything that retries on an interval until it is
// stopped.
func waitUnlessDone(done <-chan struct{}, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-done:
		return false
	case <-timer.C:
		return true
	}
}

// stopsRetrying reports whether err is one of the refusals a tunnel, a local
// forward and a SOCKS5 proxy give up on rather than try again: credentials the
// server refused and a host key that was not approved, for the reasons
// SSHTunnel.Start gives.
func stopsRetrying(err error) bool {
	return isAuthFailure(err) || hostKeyRefusal(err) != nil
}

// Start runs the forward until Stop, and gives up early on the refusals that
// SSHTunnel.Start gives up on, for the reasons given there.
func (f *localTunnel) Start() {
	f.logger.Info("attempting to start tunnel",
		append([]zap.Field{logid.TunnelStarting.Field()}, f.fields()...)...)

	// A route that is not to be dialled is reported and waited out, for the
	// reason SSHTunnel.Start gives.
	if f.refusal != nil {
		f.logger.Error("local forward connection failed and will not be retried until its settings change",
			append([]zap.Field{logid.TunnelLocalForwardConnectFailedGivingUp.Field()},
				f.fields(zap.Error(f.refusal))...)...)

		f.setState(func(state *LocalForwardState) {
			state.Status = f.refusal.status
			state.LastError = f.refusal.reason
			state.LastErrorCode, state.LastErrorArgs = failureFields(f.refusal)
			f.refusal.jump.setOnLocalForward(state)
		})

		return
	}

	stopMonitor := make(chan struct{})
	var monitorWg sync.WaitGroup

	monitorWg.Add(1)
	go func() {
		defer monitorWg.Done()
		f.monitor(stopMonitor)
	}()

	defer func() {
		close(stopMonitor)
		monitorWg.Wait()
	}()

	f.backoff = newReconnectBackoff(f.interval, f.maxInterval)

	for !f.stopped() {
		err := f.establish()
		if errors.Is(err, errLocalForwardStopped) {
			return
		}

		if errors.Is(err, errConnectionClosed) {
			if !f.waitBeforeRetry(f.interval) {
				return
			}
			continue
		}

		if stopsRetrying(err) {
			f.logger.Error("local forward connection failed and will not be retried until its settings change",
				append([]zap.Field{logid.TunnelLocalForwardConnectFailedGivingUp.Field()}, f.fields(zap.Error(err))...)...)
			return
		}

		wait, reason := f.backoff.after(err)
		f.logger.Error("local forward connection failed, retrying in "+strconv.Itoa(retryInSec(wait))+" seconds",
			append([]zap.Field{logid.TunnelLocalForwardConnectFailedRetrying.Field()},
				f.fields(zap.Int("retry_in_sec", retryInSec(wait)), retryReasonField(reason), zap.Error(err))...)...)

		if !f.waitBeforeRetry(wait) {
			return
		}

		f.setState(func(state *LocalForwardState) {
			state.Status = localStatusReconnecting
			state.RetryCount++
		})
	}
}

// Stop ends the forward and waits for its listeners to be closed, so the
// local port is free by the time a forward rebuilt on it starts. It does not
// wait for a connection attempt that is under way: establish opens the port
// only under clientMu with done still open, so an attempt that has not opened
// it by the time Stop takes the lock opens nothing, one that is dialling the
// Host has its port closed here, and one whose connection stands is counted
// in listening and waited for.
func (f *localTunnel) Stop() {
	f.stopOnce.Do(func() {
		f.clientMu.Lock()
		close(f.done)
		if f.opening != nil {
			f.opening.close()
		}
		if f.client != nil {
			_ = f.client.Close()
		}
		f.clientMu.Unlock()
	})

	f.listening.Wait()

	// The listeners are closed, so nothing more is counted, and what was
	// counted after the last lines is written now rather than lost with the
	// forward.
	f.refusedLog.stop()
	f.overLimit.stop()
	f.dialFailed.end()
}

// startLocalForward builds and starts the forward of one row. The caller has
// read the Host and its jump route already, and a Host that is not enabled is
// not asked for. Once ctx, the one of the pass, is done it registers nothing
// and returns errPassStopped, for the reason startTunnel gives.
func (m *Manager) startLocalForward(ctx context.Context, host *models.Host, lf *models.LocalForward,
	jumps []jumpHop) error {
	if m.localForwardRegistered(localForwardKeyOf(lf)) {
		return fmt.Errorf("local forward already exists")
	}

	// The forward is built before m.localMu is taken, for the reason
	// StartTunnel builds a tunnel before it takes m.mu: reading the keys can
	// take a good part of a second, and the status calls wait on the lock.
	auth, creds, err := m.hostAuth(host)
	if err != nil {
		return err
	}

	route, refusal, err := m.jumpRoute(host, jumps)
	if err != nil {
		return err
	}

	config := m.clientConfig(host, auth)

	f, err := newLocalTunnel(lf, host, config, time.Duration(m.monitoringIntervalSec)*time.Second, m.logger)
	if err != nil {
		return fmt.Errorf("failed to create local forward: %w", err)
	}

	f.jumps = route
	f.refusal = refusal
	f.login = m.hopLogin(host, creds)
	f.connFP = localForwardFingerprint(host, lf, creds, jumps)
	f.maxInterval = time.Duration(m.reconnectMaxIntervalSec) * time.Second
	f.maxConns = m.forwardSSHConnections

	m.localMu.Lock()
	defer m.localMu.Unlock()

	// Asked under the lock StopAllTunnels reads the running forwards under,
	// as startTunnel asks it under m.mu.
	if ctx.Err() != nil {
		return errPassStopped
	}

	if _, exists := m.localForwards[localForwardKeyOf(lf)]; exists {
		return fmt.Errorf("local forward already exists")
	}

	m.localForwards[localForwardKeyOf(lf)] = f

	go f.Start()

	return nil
}

// localForwardRegistered reports whether a local forward runs under key.
func (m *Manager) localForwardRegistered(key LocalForwardKey) bool {
	m.localMu.RLock()
	defer m.localMu.RUnlock()

	_, exists := m.localForwards[key]
	return exists
}

// stopLocalForward stops the forward of one row. It returns ErrTunnelNotExist
// for one that is not running, which the callers pass over the way they do for
// a tunnel.
func (m *Manager) stopLocalForward(key LocalForwardKey) error {
	m.localMu.Lock()
	f, exists := m.localForwards[key]
	if exists {
		delete(m.localForwards, key)
	}
	m.localMu.Unlock()

	if !exists {
		return ErrTunnelNotExist
	}

	f.Stop()

	return nil
}

// runningLocalForwardFingerprints returns the fingerprint of every running
// local forward, keyed by the row it is.
func (m *Manager) runningLocalForwardFingerprints() map[LocalForwardKey]connFingerprint {
	m.localMu.RLock()
	defer m.localMu.RUnlock()

	running := make(map[LocalForwardKey]connFingerprint, len(m.localForwards))
	for key, f := range m.localForwards {
		running[key] = f.connFP
	}

	return running
}

// LocalForwardStatus returns what the local forward of one row reports. The
// second value is false when no forward runs for it, which is a row that is
// switched off, one whose Host is disabled or one the reconcile pass has not
// reached yet.
func (m *Manager) LocalForwardStatus(key LocalForwardKey) (LocalForwardState, bool) {
	m.localMu.RLock()
	f, exists := m.localForwards[key]
	m.localMu.RUnlock()

	if !exists {
		return LocalForwardState{}, false
	}

	return f.snapshot(), true
}

// LocalForwardStatuses returns what every running local forward reports,
// keyed by the row it is, so a list is answered without a call per row.
func (m *Manager) LocalForwardStatuses() map[LocalForwardKey]LocalForwardState {
	m.localMu.RLock()
	forwards := make(map[LocalForwardKey]*localTunnel, len(m.localForwards))
	for key, f := range m.localForwards {
		forwards[key] = f
	}
	m.localMu.RUnlock()

	states := make(map[LocalForwardKey]LocalForwardState, len(forwards))
	for key, f := range forwards {
		states[key] = f.snapshot()
	}

	return states
}

// desiredLocalForward is one local forward that should be running, with the
// Host it is carried by.
type desiredLocalForward struct {
	host *models.Host
	lf   *models.LocalForward
}

// desiredLocalForwardsOf reads the local forwards that should be running
// through db: every row that is enabled and whose Host is there and enabled. A
// row naming a Host that is not there is passed over for the reasons
// desiredTunnels passes over an assignment.
func desiredLocalForwardsOf(db *gorm.DB, hostByID map[uint]*models.Host) (map[LocalForwardKey]desiredLocalForward, error) {
	var rows []models.LocalForward
	err := db.Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch local forwards: %w", err)
	}

	desired := make(map[LocalForwardKey]desiredLocalForward, len(rows))
	for i := range rows {
		if !rows[i].Enabled {
			continue
		}

		host, ok := hostByID[rows[i].HostID]
		if !ok || !host.Enabled {
			continue
		}

		desired[localForwardKeyOf(&rows[i])] = desiredLocalForward{host: host, lf: &rows[i]}
	}

	return desired, nil
}

// DesiredLocalForwardCount returns how many local forwards should be running.
// It is taken from the last pass that completed, the way DesiredTunnelCount is
// over the tunnels, so it cannot drift from what the loop tries to start, and
// before the first pass it is counted with the code a pass uses, from the
// tables read in one transaction as a pass reads them. A count above the
// number that report connected means a forward that should be up is not.
func (m *Manager) DesiredLocalForwardCount() (int, error) {
	counts, ok := m.keptDesiredCounts()
	if ok {
		return counts.localForwards, nil
	}

	rows, err := m.readPassRows()
	if err != nil {
		return 0, err
	}

	return len(rows.desiredLocal), nil
}

// localForwardStart is a forward a pass starts once it has stopped everything
// it stops: one that was not running, or one it stopped to rebuild, which
// restart says and which decides whether it is counted as started or as
// restarted.
type localForwardStart struct {
	want    desiredLocalForward
	route   hostRoute
	restart bool
}

// stopLocalForwardsOfPass is the first local forward step of a pass, with the
// rules Reconcile applies to the tunnels: it stops what runs on settings it
// should no longer have and what is not wanted, and returns what is to be
// started, which startLocalForwardsOfPass does once the proxies have been
// stopped as well.
//
// Nothing is started until everything is stopped because a port a forward is
// moved to can be the one another forward or a proxy is moved off in the same
// pass, as when two of them trade ports in an import. Started first, the
// forward would find the port still held and report an error until the retry
// after it. Stopping waits for the port to be let go (localTunnel.Stop), so
// once every stop has returned, the ports the pass frees are free.
func (m *Manager) stopLocalForwardsOfPass(desired map[LocalForwardKey]desiredLocalForward,
	routes map[uint]hostRoute, result *ReconcileResult) []localForwardStart {
	running := m.runningLocalForwardFingerprints()

	var starts []localForwardStart
	for key, want := range desired {
		route := routes[want.host.ID]
		current, isRunning := running[key]
		if !isRunning {
			starts = append(starts, localForwardStart{want: want, route: route})
			continue
		}

		creds, err := m.hostCredentials(want.host)
		if err != nil || route.err != nil {
			result.Failed++
			continue
		}

		if localForwardFingerprint(want.host, want.lf, creds, route.hops) == current {
			continue
		}

		// The only error stopping returns is a forward that is already gone,
		// which leaves nothing in the way of starting it again.
		_ = m.stopLocalForward(key)

		starts = append(starts, localForwardStart{want: want, route: route, restart: true})
	}

	for key := range running {
		if _, want := desired[key]; want {
			continue
		}

		err := m.stopLocalForward(key)
		if err != nil {
			// The only error is a forward that is already gone, which is what
			// this pass wanted.
			continue
		}

		result.Stopped++
	}

	return starts
}

// startLocalForwardsOfPass starts what stopLocalForwardsOfPass returned. A
// pass whose loop is stopped while it is at it starts none of the rest: they
// would be opened behind the stop of every forward that follows.
func (m *Manager) startLocalForwardsOfPass(ctx context.Context, starts []localForwardStart, result *ReconcileResult) {
	for _, start := range starts {
		if ctx.Err() != nil {
			return
		}

		want := start.want

		err := start.route.err
		if err == nil {
			err = m.startLocalForward(ctx, want.host, want.lf, start.route.hops)
		}
		if errors.Is(err, errPassStopped) {
			return
		}
		if err != nil {
			if start.restart {
				m.logger.Error("failed to restart a tunnel whose connection settings changed",
					logid.TunnelRestartFailed.Field(),
					zap.Error(err),
					zap.Uint("local_forward_number", want.lf.Number),
					zap.Uint("host_id", want.host.ID))
			} else {
				m.logger.Error("failed to start tunnel",
					logid.TunnelStartFailed.Field(),
					zap.Error(err),
					zap.Uint("local_forward_number", want.lf.Number),
					zap.String("host_ip", want.host.Address),
					zap.Int("local_port", want.lf.LocalPort))
			}
			result.Failed++
			continue
		}

		if start.restart {
			result.Restarted++
		} else {
			result.Started++
		}
	}
}

// stopAllLocalForwards stops every running local forward. Like StopAllTunnels
// it reads no rows.
func (m *Manager) stopAllLocalForwards() {
	for key := range m.runningLocalForwardFingerprints() {
		_ = m.stopLocalForward(key)
	}
}
