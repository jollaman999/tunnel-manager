package tunnel

import (
	"context"
	"errors"
	"fmt"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// errConnectionClosed reports that the peer closed the tunnel connection. It is
// not a failure, but the Start loop still has to wait before reconnecting.
var errConnectionClosed = errors.New("connection closed")

// reportedDrop is the error of a connection that was lost after it was made,
// whose loss is on the row already: the tunnel was reported as reconnecting and
// the drop counted in RetryCount, either by acceptForwards or by reconnect
// before it. retryAfter leaves the row alone for it, or one drop would be
// counted twice. It reads and unwraps as the error it carries, so what is
// logged and how long the wait is are those of that error.
//
// It travels with the error rather than in a field of the tunnel because it is
// a fact about that one return, and the error is the one thing that goes from
// where it is known to the one place that reads it.
type reportedDrop struct {
	err error
}

func (e reportedDrop) Error() string { return e.err.Error() }
func (e reportedDrop) Unwrap() error { return e.err }

// errTunnelStopped is what establishConnection returns when Stop came while it
// was connecting, which is not a failure and is not retried.
var errTunnelStopped = errors.New("tunnel stopped")

// localPair is the two addresses a bind scope asks the forwarded port to be
// opened on, one per address family. A forward request carries one address, so
// a scope is two requests, and both of them belong to the one tunnel: the row
// stays the assignment somebody made rather than splitting into a line per
// family.
//
// It has a String of its own so that a log line about the tunnel names both.
// Naming one would say the tunnel reaches half of what it asked for.
type localPair struct {
	v4 *net.TCPAddr
	v6 *net.TCPAddr
}

func (p localPair) String() string {
	return p.v4.String() + " and " + p.v6.String()
}

// port is the local port of the pair. Both addresses carry the same one,
// because a scope is two addresses for the one service port.
func (p localPair) port() int {
	return p.v4.Port
}

type SSHTunnel struct {
	HostID *uint
	SPID   *uint
	// Local is the pair of addresses requested for the remote listeners. The
	// tcpip-forward reply carries a port and nothing else, so the SSH server
	// never confirms which address it bound, only that it bound something.
	Local  localPair
	Server string
	Remote string
	Config *ssh.ClientConfig
	// jumps is the Hosts of the jump route the connection is made through, in
	// the order they are passed through, and empty for a Host connected to
	// directly. refusal is set instead when the route is one not to dial, and
	// the tunnel then reports it and makes no attempt. Both are written before
	// the tunnel is registered and never again, the way connFP is.
	jumps   []sshHop
	refusal *routeRefusal
	// login is sshHop.login for the Host itself, written with jumps.
	login *hopLogin
	// connFP is the fingerprint of the connection settings this tunnel was
	// built from. A reconcile pass compares it with the fingerprint of the
	// settings the tunnel should have. It is written before the tunnel is
	// registered with the manager and never again, so it needs no lock of its
	// own, and it is never formatted, so it cannot reach a log.
	connFP connFingerprint
	// dialFailed is localTunnel.dialFailed for the service.
	dialFailed dialFailures
	// backoff is the wait before the next connection attempt. Start and the
	// connect it runs are the only ones to touch it, and they run on the one
	// goroutine.
	backoff  reconnectBackoff
	client   *ssh.Client
	clientMu sync.RWMutex
	// tunnelMu serializes the tunnel row the Start loop and the monitor both
	// write. It is taken before stopMu and never after it.
	tunnelMu  sync.Mutex
	done      chan struct{}
	isStopped bool
	stopMu    sync.Mutex
	// ended is closed when Start returns, and is nil until Start begins. A
	// stop waits on it before the same tunnel is started again, because a
	// Start that was still dialing or asking for the forwarded port when the
	// stop came finds out only when that is done, and until then the
	// connection it is making may hold the port on the Host that the next one
	// is about to ask for. It is made under stopMu, and Start makes it only
	// while the tunnel is not stopped, so once Stop has returned it either is
	// nil for good or is the channel of the one Start there is.
	ended  chan struct{}
	logger *zap.Logger
	// conns and overLimit are localTunnel.conns and localTunnel.overLimit for
	// the service port.
	conns     *connLimit
	overLimit countedLog
}

// NewSSHTunnel builds the tunnel of one assignment. It takes two local
// addresses rather than one because that is what a bind scope names, and both
// of them are asked for on the same connection.
func NewSSHTunnel(hostID, spID *uint, localV4Addr, localV6Addr, serverAddr, remoteAddr string,
	sshConfig *ssh.ClientConfig, logger *zap.Logger) (*SSHTunnel, error) {
	localV4, err := net.ResolveTCPAddr("tcp", localV4Addr)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve local address: %w", err)
	}

	localV6, err := net.ResolveTCPAddr("tcp", localV6Addr)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve local IPv6 address: %w", err)
	}

	return &SSHTunnel{
		HostID: hostID,
		SPID:   spID,
		Local:  localPair{v4: localV4, v6: localV6},
		Server: dialAddress(serverAddr),
		Remote: dialAddress(remoteAddr),
		Config: sshConfig,
		done:   make(chan struct{}),
		logger: logger,
	}, nil
}

// dialAddress returns a host:port address in the form it is dialled and logged
// in. An IP literal is written the way net.TCPAddr writes it, so a log line
// reads the same as it did when the address was resolved up front, and a name
// is left as it is for the dialer to look up.
func dialAddress(hostPort string) string {
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		return hostPort
	}

	if ip := net.ParseIP(host); ip != nil {
		return net.JoinHostPort(ip.String(), port)
	}

	return hostPort
}

func (t *SSHTunnel) saveTunnelStatus(m *Manager, tunnel *models.Tunnel) {
	t.stopMu.Lock()
	if t.isStopped {
		t.stopMu.Unlock()
		return
	}
	t.stopMu.Unlock()

	err := m.db.Save(tunnel).Error
	if err != nil {
		m.logger.Error("failed to update tunnel connected status", logid.TunnelStatusSaveFailed.Field(), zap.Error(err))
	}
}

// markReconnecting reports that the tunnel is down and waiting for the next
// connection attempt. It reports whether the status was updated, which does not
// happen once Stop deleted the tunnel row.
func (t *SSHTunnel) markReconnecting(m *Manager, tunnel *models.Tunnel) bool {
	t.tunnelMu.Lock()
	defer t.tunnelMu.Unlock()

	t.stopMu.Lock()
	if t.isStopped {
		t.stopMu.Unlock()
		return false
	}
	t.stopMu.Unlock()

	tunnel.Status = "reconnecting"
	tunnel.RetryCount++
	t.saveTunnelStatus(m, tunnel)

	return true
}

// reconnect tears down the connection the caller observed. A connection that is
// no longer the current one is left alone, because the Start loop already
// replaced it and the tunnel is up again.
func (t *SSHTunnel) reconnect(m *Manager, tunnel *models.Tunnel, observed *ssh.Client) {
	t.clientMu.Lock()
	if observed == nil || t.client != observed {
		t.clientMu.Unlock()
		return
	}
	_ = t.client.Close()
	t.client = nil
	t.clientMu.Unlock()

	if !t.markReconnecting(m, tunnel) {
		return
	}

	t.logger.Info("closed current connection, waiting for the tunnel to be re-established",
		logid.TunnelReconnectWaiting.Field(),
		zap.String("local", t.Local.String()),
		zap.String("server", t.Server),
		zap.String("remote", t.Remote))
}

// minMonitorCheckTimeout is the shortest a monitor check waits for the SSH
// server. It is three seconds because that is when TCP has sent a lost packet
// for the second time where it has not measured the link yet (the first retry
// goes out after the initial one second retransmission timeout, RFC 6298, and
// the wait doubles after it), so a keepalive is not given up on after a single
// lost packet. It also keeps a short monitoring interval from turning into a
// limit a loaded link cannot meet.
const minMonitorCheckTimeout = 3 * time.Second

// monitorCheckTimeout returns how long the monitor waits for the SSH server to
// reply to its keepalive.
// The wait is how long a silent server is tolerated before its connection is
// dropped, not a share of the tick: the checks run one after the other and the
// next one is scheduled an interval after the last one ended, so a long wait
// delays the next check instead of overlapping it. A keepalive queues behind
// the forwarded traffic on the same connection, and its reply behind what the
// server sends back, so on a busy or slow link a live server can take a while
// to answer. One interval, and never less than minMonitorCheckTimeout, gives
// it that time without adding a setting of its own. On a link slow enough that
// the queue takes longer than that, what the server keeps sending meanwhile is
// what shows it is there (sendKeepalive).
func monitorCheckTimeout(interval time.Duration) time.Duration {
	if interval < minMonitorCheckTimeout {
		return minMonitorCheckTimeout
	}

	return interval
}

// sendKeepalive asks the SSH server for a reply and gives up once timeout has
// passed with neither the reply nor anything else arriving from the server.
// SendRequest waits on a channel the connection's read loop fills and offers no
// way to stop waiting, so it runs on a goroutine of its own and the wait here is
// on a timer. A peer that neither answers nor refuses would otherwise hold the
// call until TCP gives up retransmitting, which takes minutes.
//
// The reply is not the only sign of a live server. On a slow link carrying a
// bulk transfer the request waits behind the forwarded data on its way out and
// the reply behind it on its way back, and that queue can take longer than any
// timeout short enough to notice a dead link soon. Whatever the connection
// reads while the reply is awaited came from the server, so the wait goes on
// while it keeps reading, and ends timeout after the last read, which is what
// OpenSSH's ServerAliveInterval does with the traffic it sees. A link that went
// silent gets no longer than it did before: a server that sends nothing after
// the request is given up on timeout after it, and one that stops sending
// during the wait timeout after its last bytes. A client that was not built by
// dialHop has no record of its reads, and only the reply counts for it.
//
// No deadline goes on the connection underneath. A deadline there applies to
// every write in progress, the forwarded traffic the client carries included,
// and a write it cut short would fail the transport and with it every forward
// on the connection. When the timer fires the client is closed instead, which
// is what every caller does on a failed keepalive anyway. The closed connection
// ends the read loop and fails a write that is still waiting, so SendRequest
// returns and the goroutine does not outlive the client.
func sendKeepalive(client *ssh.Client, timeout time.Duration) error {
	watched, _ := client.Conn.(*watchedClientConn)

	result := make(chan error, 1)
	go func() {
		_, _, err := client.SendRequest("keepalive@tunnel", true, nil)
		result <- err
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case err := <-result:
			return err
		case <-timer.C:
			if watched != nil {
				if quiet := watched.under.sinceLastRead(); quiet < timeout {
					timer.Reset(timeout - quiet)
					continue
				}
			}

			_ = client.Close()
			return fmt.Errorf("no reply to the keepalive and nothing received within %v", timeout)
		}
	}
}

// monitorConnection checks the connection once an interval until the tunnel
// stops. It waits on a timer that is set again after each check rather than on
// a ticker: a ticker keeps a tick that fell due during a long check and fires
// it at once, which would send the next check straight after the last one.
func (t *SSHTunnel) monitorConnection(m *Manager, tunnel *models.Tunnel, stop <-chan struct{}) {
	interval := time.Duration(m.monitoringIntervalSec) * time.Second
	timer := time.NewTimer(interval)
	defer timer.Stop()

	for {
		select {
		case <-t.done:
			return
		case <-stop:
			return
		case <-timer.C:
			t.checkConnection(m, tunnel, monitorCheckTimeout(interval))
			timer.Reset(interval)
		}
	}
}

// checkConnection is one check of monitorConnection: the SSH server has to
// answer a keepalive on the current connection within timeout, or the
// connection is torn down.
//
// The keepalive is the whole check. It travels the connection the tunnel
// holds, through every jump host on the way, so a reply says that the way to
// the Host and the Host itself are both still there, and a server that is gone
// or cut off fails it on the timer. A TCP connection of its own to the SSH
// server would add nothing to that, and it would cost the Host a line in its
// authentication log every interval: an SSH server logs every connection that
// ends before it logs in ("Connection closed by ... [preauth]" on OpenSSH), and
// a rule that counts such lines as an attack could block this machine.
func (t *SSHTunnel) checkConnection(m *Manager, tunnel *models.Tunnel, timeout time.Duration) {
	t.clientMu.RLock()
	client := t.client
	t.clientMu.RUnlock()

	if client == nil {
		return
	}

	err := sendKeepalive(client, timeout)
	if err != nil {
		t.logger.Warn("SSH keepalive check failed, attempting reconnection",
			logid.TunnelKeepaliveFailed.Field(),
			zap.String("local", t.Local.String()),
			zap.String("server", t.Server),
			zap.String("remote", t.Remote),
			zap.Error(err))
		t.reconnect(m, tunnel, client)
	}
}

// halfCloser is a connection whose writing side can be closed on its own. That
// is what carries the end of a stream to the peer while the other direction
// keeps running. Both connections forward joins have it: remoteConn comes from
// net.Dial and is a *net.TCPConn, and localConn is what the remote listener
// accepted, an *ssh.chanConn (ssh/tcpip.go, tcpListener.Accept) that promotes
// CloseWrite from the ssh.Channel it embeds (ssh/channel.go, Channel).
type halfCloser interface {
	CloseWrite() error
}

// forwardIdleTimeout bounds how long forward holds a connection on which
// nothing moves in either direction. It is not a response time: what travels
// here is whatever the forwarded service speaks, and a live session may well
// sit between two messages, so the bound has to be far longer than any such
// gap. It only exists because a peer that neither sends nor closes would
// otherwise pin this goroutine and both sockets for as long as the process
// runs. An hour is longer than any middlebox on the path keeps a silent flow
// alive (NAT and load balancer idle limits are counted in minutes), so a
// connection cut here is one the path had already dropped.
const forwardIdleTimeout = time.Hour

// forwardDialTimeout bounds the TCP handshake with the forwarded service.
//
// Without one, a service that answers a SYN with nothing at all is waited on
// for as long as the kernel retries, which is around two minutes on Linux. The
// client that opened the tunnel connection has given up long before that, and
// what it leaves behind is a goroutine and a socket per connection: a backend
// that a firewall drops silently, rather than refuses, is enough to pile those
// up. Every other dial in this package is already bounded, the SSH one by the
// client configuration and the monitor by its own interval, and this was the
// one that was not.
//
// Ten seconds is the same bound the SSH dial uses, so there is one number to
// reason about. The forwarded service is reachable from this process by the
// definition of what a tunnel is for, so ten seconds is not a network distance
// being allowed for but a backend that is not answering.
const forwardDialTimeout = 10 * time.Second

// forwardCopyStartSize and forwardCopyBufferSize are how much one direction
// of a forwarded connection moves in one read and one write: the first while
// little comes at a time, the second while a transfer is under way, see
// copyStream.
const (
	forwardCopyStartSize  = 32 << 10
	forwardCopyBufferSize = 256 << 10
)

// forwardCopyLargeWait is how long a read into a buffer of
// forwardCopyBufferSize waits for its src before the copy puts the buffer back
// and waits in the small one, where src takes a deadline, see copyStream. A
// stream in a bulk transfer keeps the large buffer through the short gaps of
// its peer and its network, and one that went quiet holds it for no longer
// than this.
const forwardCopyLargeWait = 100 * time.Millisecond

// forwardCopyBuffers holds the buffers of forwardCopyBufferSize that copies
// are not using. A copy takes one only for as long as a transfer through it is
// under way, so a few copies moving a lot at once share what would otherwise be
// one buffer for every connection that ever moved a lot.
var forwardCopyBuffers = sync.Pool{
	New: func() any {
		buf := make([]byte, forwardCopyBufferSize)

		return &buf
	},
}

// The three readings models.Tunnel.ForwardReach carries. A forwarded port is
// reachable from here, is not, or has not been measured yet, and the third is
// a value of its own because a port nobody has tried must not read as one that
// was tried and answered.
const (
	forwardReachable    = "reachable"
	forwardUnreachable  = "unreachable"
	forwardReachUnknown = "unknown"
)

// The three readings models.Tunnel.OpenReach carries once a connection stands:
// the pair of addresses the scope named both opened, or only the IPv4 one did,
// or only the IPv6 one did. A connection on which neither opened writes none of
// them, because that is a tunnel that failed rather than one that reaches half
// of what was asked for.
const (
	openReachBoth = "both"
	openReachV4   = "ipv4"
	openReachV6   = "ipv6"
)

// errorKindForwardDenied is the one reading models.Tunnel.ErrorKind carries. It
// is the SSH server refusing to open the forwarded port, which is the failure
// the screen has somewhere to send the operator for.
const errorKindForwardDenied = "forward_denied"

// listenDeniedMessage is what x/crypto/ssh says when the server answers the
// request to open the port with a refusal (ssh/tcpip.go, Client.ListenTCP).
//
// It is compared as text because the library raises it with errors.New and
// exports nothing to compare against, so there is no sentinel and no type. That
// makes the comparison a thing that a new version of the library can quietly
// break, which is why it is written down once, here, rather than at the screen:
// a test holds this string to the library, and everything else reads the name
// this program gives it.
const listenDeniedMessage = "ssh: tcpip-forward request denied by peer"

// listenErrorKind names the failure of opening the forwarded port, for the one
// failure that is named. Everything else is left unnamed rather than guessed
// at: a write that failed on the way and a server that refused are not the same
// thing to tell an operator about.
func listenErrorKind(err error) string {
	if err != nil && strings.Contains(err.Error(), listenDeniedMessage) {
		return errorKindForwardDenied
	}

	return ""
}

// forwardProbeTimeout bounds the TCP handshake of the reachability probe, and
// it is there for the reason forwardDialTimeout above is.
//
// A port a firewall drops answers a SYN with nothing at all, and a dial with no
// bound on it then waits for the kernel to stop retransmitting, which is around
// two minutes on Linux. The probe holds a goroutine and a socket for as long as
// it waits and it is run again on every reconnect, so an address that never
// answers would pile those up on a tunnel that keeps dropping.
//
// Ten seconds is what forwardDialTimeout uses, so there is one number to reason
// about. The SSH server was reached a moment earlier over the same network, so
// what is being allowed for here is not a distance but a port that does not
// answer.
const forwardProbeTimeout = 10 * time.Second

// countingReader counts what was read from src, which is how forward tells a
// connection that is idle from one that is merely slow. The count only has to
// change while bytes flow, so a plain atomic add is enough.
//
// It also keeps whether reading src failed, which is how a copy that broke
// tells a src that failed from a dst that did: the copy returns either error
// alike.
//
// It passes a read deadline on to src, which copyStream sets on a src that
// takes one. A read that ran out of that deadline is not a failure of src, and
// nothing else sets a deadline on a forwarded connection once it is joined.
type countingReader struct {
	src        io.Reader
	moved      *atomic.Int64
	readFailed bool
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	r.moved.Add(int64(n))

	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrDeadlineExceeded) {
		r.readFailed = true
	}

	return n, err
}

// SetReadDeadline sets the read deadline of src, and reports
// errors.ErrUnsupported for a src that has none.
func (r *countingReader) SetReadDeadline(t time.Time) error {
	deadliner, ok := r.src.(readDeadliner)
	if !ok {
		return errors.ErrUnsupported
	}

	return deadliner.SetReadDeadline(t)
}

// readDeadliner is a reader whose reads can be given a deadline.
type readDeadliner interface {
	SetReadDeadline(t time.Time) error
}

// copyStream copies src to dst until src ends, which it reports as nil, or
// either fails.
//
// It reads into a buffer of forwardCopyStartSize, and reads into one of
// forwardCopyBufferSize from forwardCopyBuffers once a read fills it. Every
// read of a channel hands its size back to the window of the channel
// (x/crypto/ssh, channel.adjustWindow) and every write to a socket is a system
// call, so a bulk transfer costs less CPU in larger pieces. io.Copy is not used
// for the same reason: a *net.TCPConn takes the copy over through its ReadFrom,
// which reads in pieces of its own size.
//
// The large buffer goes back to the pool before the copy waits on a src that
// went quiet, which for a connection kept open between requests can be for an
// hour, see forwardIdleTimeout. A read in progress may still be writing to the
// buffer, so the buffer cannot be taken back from a read that is waiting; the
// copy has to stop reading into it beforehand. Where src takes a read deadline,
// which a TCP connection does, a read into the large buffer is given
// forwardCopyLargeWait, and one that ran out of it puts the buffer back and
// waits in the small one. That keeps the large buffer through every read that
// comes short of it while a transfer is under way, which a socket read does
// whenever it catches up with its peer. A channel takes no deadline
// (x/crypto/ssh, chanConn.SetReadDeadline), so there the buffer goes back as
// soon as a read comes short of it: a read returns what had arrived, so a
// short one means src has run dry for the moment, and the next read is the one
// likely to wait.
func copyStream(dst io.Writer, src io.Reader) error {
	small := make([]byte, forwardCopyStartSize)
	buf := small

	deadliner, _ := src.(readDeadliner)

	var large *[]byte
	release := func() {
		forwardCopyBuffers.Put(large)
		large = nil
		buf = small
	}
	defer func() {
		if large != nil {
			forwardCopyBuffers.Put(large)
		}
	}()

	for {
		if large != nil && deadliner != nil {
			if err := deadliner.SetReadDeadline(time.Now().Add(forwardCopyLargeWait)); err != nil {
				deadliner = nil
			}
		}

		n, err := src.Read(buf)
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}
			if written != n {
				return io.ErrShortWrite
			}
		}

		if large != nil && deadliner != nil && errors.Is(err, os.ErrDeadlineExceeded) {
			release()
			if err := deadliner.SetReadDeadline(time.Time{}); err != nil {
				return err
			}

			continue
		}

		switch {
		case n == len(buf) && large == nil:
			large = forwardCopyBuffers.Get().(*[]byte)
			buf = *large
		case n < len(buf) && large != nil && deadliner == nil:
			release()
		}

		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// isSelfClosed reports whether a copy ended because forward closed the
// connection under it. That is a teardown forward started itself, not a
// failure of a peer, and logging it would make every closed connection look
// like a broken one.
func isSelfClosed(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

// forward joins a connection the remote listener accepted to the service the
// tunnel points at and returns once both directions have ended. Waiting for
// both is what keeps an answer whole: a client that sent its request and then
// closed only its writing side is still waiting to receive, and returning on
// the first of the two copies would close the connection under that answer.
// idleTimeout bounds a connection on which nothing moves at all, see
// forwardIdleTimeout. client is the SSH connection localConn came over. The
// dial it makes was counted with dialFailed.begin before it was called.
func (t *SSHTunnel) forward(localConn net.Conn, client *ssh.Client, idleTimeout time.Duration) {
	defer func() {
		_ = localConn.Close()
	}()

	remoteConn, err := net.DialTimeout("tcp", t.Remote, forwardDialTimeout)
	if err != nil {
		t.dialFailed.failed(localConn.RemoteAddr(), func(source net.Addr, count int) {
			t.logDialFailed(source, count, err)
		})
		return
	}
	t.dialFailed.succeeded()
	defer func() {
		_ = remoteConn.Close()
	}()

	joinConns(remoteConn, localConn, client, idleTimeout, t.logger)
}

// dialFailures is the countedLog of the dials a forward makes onward for the
// connections it accepted, and what keeps it counting until the last of them
// is over. A dial outlives the accept loop that started it, by up to
// forwardDialTimeout on a target that answers nothing, and a countedLog that
// is stopped writes every connection counted after it on a line of its own:
// stopped when the forward stops, every client still waiting on such a target
// would be a line once its dial gave up. The log is therefore stopped by
// whichever comes last, the end of the forward or the end of the last dial
// under way at that moment.
type dialFailures struct {
	log countedLog

	mu      sync.Mutex
	dialing int
	ended   bool
}

// begin counts a dial under way. failed or succeeded ends it. The accept loop
// calls it before it starts the goroutine that dials, and not that goroutine:
// one that runs only after end would count its dial on a log already stopped,
// and its failure would be a line of its own.
func (d *dialFailures) begin() {
	d.mu.Lock()
	d.dialing++
	d.mu.Unlock()
}

// failed ends a dial that failed, and counts it the way countedLog.note does.
func (d *dialFailures) failed(source net.Addr, write func(source net.Addr, count int)) {
	d.log.note(source, write)
	d.finish()
}

func (d *dialFailures) succeeded() {
	d.finish()
}

func (d *dialFailures) finish() {
	d.mu.Lock()
	d.dialing--
	last := d.ended && d.dialing == 0
	d.mu.Unlock()

	if last {
		d.log.stop()
	}
}

// end is called once the forward accepts nothing more. What is counted is
// written now when no dial is under way, and by the last of them to end
// otherwise.
func (d *dialFailures) end() {
	d.mu.Lock()
	d.ended = true
	idle := d.dialing == 0
	d.mu.Unlock()

	if idle {
		d.log.stop()
	}
}

// logDialFailed is localTunnel.logDialFailed for the service.
func (t *SSHTunnel) logDialFailed(source net.Addr, count int, err error) {
	t.logger.Error("failed to dial remote service",
		logid.TunnelRemoteDialFailed.Field(),
		zap.String("local", t.Local.String()),
		zap.String("server", t.Server),
		zap.String("remote", t.Remote),
		zap.String("source", source.String()),
		zap.Int("failed", count),
		zap.Error(err))
}

// joinConns carries bytes between conn, a connection of this machine, and
// channel, a channel of client, until both directions have ended, the way
// forward describes. It is shared with the local forwards and the SOCKS5
// proxies, which join the same two kinds of connection the other way round. It
// closes both where nothing more can be carried, and leaves closing them on
// the way out to the caller.
func joinConns(conn, channel net.Conn, client *ssh.Client, idleTimeout time.Duration, logger *zap.Logger) {
	under := clientUnder(client)

	// closeBoth ends the connection in both directions. It is called where
	// nothing can be carried any further, and it is also what releases a copy
	// that is blocked in a read.
	closeBoth := func() {
		_ = conn.Close()
		_ = channel.Close()
	}

	// cutOff is closeBoth for a stream the SSH connection went away under.
	// conn is closed with a reset rather than the end of its stream: what came
	// through before the loss is not the whole of what was sent, and a peer
	// handed an orderly end would take it for the whole. A reset is the one
	// thing a TCP peer reads as a stream that broke. The channel is closed
	// first, since conn may be waited for (emptySendQueue).
	cutOff := func() {
		_ = channel.Close()

		if tcp, ok := conn.(interface{ SetLinger(sec int) error }); ok {
			emptySendQueue(conn)

			_ = tcp.SetLinger(0)
		}

		closeBoth()
	}

	var moved atomic.Int64
	ended := make(chan struct{}, 2)

	copyOneWay := func(dst, src net.Conn) {
		defer func() {
			ended <- struct{}{}
		}()

		reader := &countingReader{src: src, moved: &moved}

		err := copyStream(dst, reader)
		if err != nil && !errors.Is(err, io.EOF) {
			selfClosed := isSelfClosed(err)
			if !selfClosed {
				logger.Debug("copy error", logid.TunnelForwardCopyFailed.Field(), zap.Error(err))
			}

			// The stream broke. What is left of it cannot be delivered, and
			// the other direction has no peer left to deliver it to either.
			//
			// Where the channel is what failed, the SSH connection failed
			// under it: a channel fails a read or a write other than at its
			// end only with an error of writing to the connection, a read
			// included, since a read hands the window back with a write
			// (x/crypto/ssh, channel.ReadExtended). That write can fail
			// before the read of the connection does, so the record of the
			// read is not there yet. conn is told the stream broke, as cutOff
			// describes, then and wherever the connection is gone.
			channelFailed := !selfClosed && (src == channel) == reader.readFailed
			if under != nil && (channelFailed || under.readEnded()) {
				cutOff()

				return
			}

			closeBoth()

			return
		}

		// A channel reads as ended both when the far end ended it and when
		// the SSH connection went away, since the library ends every channel
		// of a connection it stops reading (x/crypto/ssh, mux.loop). Only the
		// first is the end of the stream. The connection underneath records
		// that its read failed before the library stops reading, so by the
		// time the channel reads as ended the record tells the two apart
		// (watchedConn).
		if src == channel && under.readEnded() {
			cutOff()

			return
		}

		// src reached the end of its stream. Half-closing dst passes that end
		// on and leaves the other direction running, which is what a client
		// that half-closed after its request needs to receive the answer.
		// It takes both sides for that: a src that cannot be half-closed can
		// only have closed the whole connection, and a dst that cannot be
		// half-closed has no way of being told the stream ended other than
		// being closed.
		dstHalf, dstCanHalfClose := dst.(halfCloser)
		_, srcCanHalfClose := src.(halfCloser)
		if !dstCanHalfClose || !srcCanHalfClose {
			closeBoth()

			return
		}

		_ = dstHalf.CloseWrite()
	}

	go copyOneWay(conn, channel)
	go copyOneWay(channel, conn)

	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	seen := moved.Load()
	for left := 2; left > 0; {
		select {
		case <-ended:
			left--
		case <-timer.C:
			if now := moved.Load(); now != seen {
				seen = now
				timer.Reset(idleTimeout)

				continue
			}

			// Nothing was carried for a whole timeout, so both copies are
			// waiting on peers that send nothing and close nothing. Closing
			// releases them, and the loop then collects both.
			closeBoth()
		}
	}
}

// sshHop is one SSH server a connection to a Host is made through, or the Host
// itself as the last of them: the Host it is, the address it is dialled at, and
// what the connection to it is made with. Each carries its own configuration
// because each is a Host of its own, with its own user, credentials and trusted
// host key.
type sshHop struct {
	hostID uint
	addr   string
	config *ssh.ClientConfig
	// login is what the hop asks its turn to log in with, and nil logs in
	// without asking.
	login *hopLogin
}

// JumpError is a connection that failed at a Host of the jump route rather than
// at the Host the connection is for. It names which step of the route and which
// Host it was, because the row that reports the failure is the one of the Host
// at the end of the route, and a refusal read there without this would be taken
// for one of that Host.
//
// It wraps what the step failed with, so a host key refusal or a refused login
// inside it is still recognised as one by hostKeyRefusal and isAuthFailure.
type JumpError struct {
	// Seq is the step of the route, counted from 1 at the Host this machine
	// connects to directly, the way models.HostJump.Seq is.
	Seq     int
	HostID  uint
	Address string
	Err     error
}

func (e *JumpError) Error() string {
	return fmt.Sprintf("jump %d (host #%d %s): %v", e.Seq, e.HostID, e.Address, e.Err)
}

func (e *JumpError) Unwrap() error {
	return e.Err
}

// The reasons a connection is reported as having stopped at a Host of its jump
// route, as models.Tunnel.JumpReason and the states of the local forwards and
// the SOCKS5 proxies carry them. The screen says what to do about each in the
// language it is drawn in, so what travels is one of these words rather than
// the sentence the error was written in.
//
//	disabled - the Host passed through is disabled, and nothing was dialled
//	dial     - the Host passed through was not reached: the TCP connection
//	           or the channel to it did not open, or its handshake did not
//	           finish in time; or it refused outright to open the channel to
//	           the Host after it
//	auth     - the Host passed through refused the login
//	host_key - the key the Host passed through presented is not the one it
//	           is trusted on, or it is trusted on none
//	route    - the route is wrong as it is stored: it names a Host that is
//	           not there, the Host itself, a Host twice, or more than
//	           MaxJumps of them
const (
	JumpReasonDisabled = "disabled"
	JumpReasonDial     = "dial"
	JumpReasonAuth     = "auth"
	JumpReasonHostKey  = "host_key"
	JumpReasonRoute    = "route"
)

// Reason is which of the reasons above the step failed for. A host key refusal
// and a refused login are told apart the way the Host at the end of the route
// is told apart on them, and every other failure of a step is one of reaching
// it, since that is what is left once it answered and was neither.
func (e *JumpError) Reason() string {
	switch {
	case hostKeyRefusal(e.Err) != nil:
		return JumpReasonHostKey
	case isAuthFailure(e.Err):
		return JumpReasonAuth
	default:
		return JumpReasonDial
	}
}

// jumpFailure is where on its jump route a connection stopped and why, as a
// tunnel row and the states of the local forwards and the SOCKS5 proxies
// report it. The zero value is a connection that did not stop on its route: one
// that stands, or one that failed at the Host it is for.
type jumpFailure struct {
	seq    int
	hostID uint
	reason string
}

// jumpFailureOf is the jumpFailure of a connection that failed with err.
func jumpFailureOf(err error) jumpFailure {
	var jumpErr *JumpError
	if !errors.As(err, &jumpErr) {
		return jumpFailure{}
	}

	return jumpFailure{seq: jumpErr.Seq, hostID: jumpErr.HostID, reason: jumpErr.Reason()}
}

// setOn writes the failure onto a tunnel row.
func (j jumpFailure) setOn(tunnel *models.Tunnel) {
	tunnel.JumpSeq = j.seq
	tunnel.JumpHostID = j.hostID
	tunnel.JumpReason = j.reason
}

// setOnLocalForward writes the failure onto what a local forward reports.
func (j jumpFailure) setOnLocalForward(state *LocalForwardState) {
	state.JumpSeq = j.seq
	state.JumpHostID = j.hostID
	state.JumpReason = j.reason
}

// setOnSocks writes the failure onto what a SOCKS5 proxy reports.
func (j jumpFailure) setOnSocks(state *SocksState) {
	state.JumpSeq = j.seq
	state.JumpHostID = j.hostID
	state.JumpReason = j.reason
}

// dialSSH connects to the SSH server and hands back the net.Conn the client was
// built on, which ssh.Dial does not expose. It does what ssh.Dial does
// (ssh/client.go, Dial): dial with the timeout from the configuration, run the
// handshake, and wrap the result. NewClientConn closes the connection itself
// when the handshake fails, so a failure here leaves nothing open.
func (t *SSHTunnel) dialSSH() (*ssh.Client, net.Conn, error) {
	return dialRoute(t.done, t.route())
}

// route is the SSH servers the tunnel connects through, ending at its Host.
func (t *SSHTunnel) route() []sshHop {
	var hostID uint
	if t.HostID != nil {
		hostID = *t.HostID
	}

	return withTarget(t.jumps, hostID, t.Server, t.Config, t.login)
}

// withTarget is the route of jumps with the Host at its end.
func withTarget(jumps []sshHop, hostID uint, addr string, config *ssh.ClientConfig, login *hopLogin) []sshHop {
	route := make([]sshHop, 0, len(jumps)+1)
	route = append(route, jumps...)

	return append(route, sshHop{hostID: hostID, addr: addr, config: config, login: login})
}

// dialSSHClient is dialSSH for any route, so the local forwards and the SOCKS5
// proxies connect the same way the tunnels do. The last hop of the route is the
// Host the connection is for, and every hop before it is a Host of its jump
// route.
//
// The first hop is dialled from here. Every hop after it is dialled by the one
// before it, over a direct-tcpip channel of that connection, and the SSH
// connection to it is run over that channel, which is what ssh -J does. A Host
// passed through is asked to open nothing but that channel.
//
// The client handed back is the one to the last hop, and closing it closes
// every connection it was made through, the last first. The connection each
// hop runs over is what closes the one before it, so the same happens when the
// far end drops it: the library closes the connection a client ran over once
// that client ends (x/crypto/ssh, mux.loop). A hop that drops ends every hop
// after it, since the channels they run over go with it.
//
// A hop that fails closes everything opened before it. A failure at a hop
// before the last is a JumpError naming which one; a failure at the last is
// returned as it is, so a Host with no jump route fails with what it always
// failed with. A channel the Host before a hop is prohibited from opening is a
// JumpError naming that Host instead, the last hop included (prohibitedChannel).
func dialSSHClient(route []sshHop) (*ssh.Client, net.Conn, error) {
	return dialRoute(nil, route)
}

// dialRoute is dialSSHClient for a connection that is given up once stop is
// closed. That ends only the wait for a turn to log in (loginGate), with
// errLoginStopped: a dial that is under way runs to its timeout.
//
// A hop waits for its turn before anything is opened to it, holding the
// connection to the hop before it and no turn, so no two routes wait for each
// other.
func dialRoute(stop <-chan struct{}, route []sshHop) (*ssh.Client, net.Conn, error) {
	var (
		client *ssh.Client
		conn   net.Conn
		server string
		id     loginID
	)

	for i, hop := range route {
		if hop.login != nil {
			// What a login is told depends on the way to the server as well, so
			// both names carry the hops before this one.
			server += "/" + hop.addr
			id = loginIDOf(string(id[:]), string(hop.login.id[:]))
		}

		next, over, err := dialInTurn(stop, client, hop, server, id)
		if err != nil {
			if client != nil {
				_ = client.Close()
			}

			if errors.Is(err, errLoginStopped) {
				return nil, nil, err
			}

			if i > 0 && prohibitedChannel(err) {
				from := route[i-1]
				return nil, nil, &JumpError{Seq: i, HostID: from.hostID, Address: from.addr, Err: err}
			}

			if i < len(route)-1 {
				return nil, nil, &JumpError{Seq: i + 1, HostID: hop.hostID, Address: hop.addr, Err: err}
			}

			return nil, nil, err
		}

		client, conn = next, over
	}

	return client, conn, nil
}

// prohibitedChannel is whether err is the Host before a hop refusing to open
// the channel to it at all, as sshd does when AllowTcpForwarding is off for the
// login (RFC 4254, 5.1: SSH_OPEN_ADMINISTRATIVELY_PROHIBITED). That is put
// right on the Host that refused, so the failure is one of that Host and not of
// the hop the channel was for. Any other refusal of the channel, such as a
// connection failed, is the Host before it trying and not reaching the hop, so
// that one stays a failure of the hop, the way a refused TCP connection to the
// first hop is one of the first hop.
func prohibitedChannel(err error) bool {
	var openErr *ssh.OpenChannelError

	return errors.As(err, &openErr) && openErr.Reason == ssh.Prohibited
}

// dialInTurn is dialHop once the turn of the hop to log in has come. A hop that
// another login answered for fails with what that one failed with, and nothing
// is opened to it.
func dialInTurn(stop <-chan struct{}, through *ssh.Client, hop sshHop, server string, id loginID) (*ssh.Client,
	net.Conn, error) {
	if hop.login == nil {
		return dialHop(through, hop)
	}

	turn, err := hop.login.gate.enter(stop, server, id, hop.login.asked)
	if err != nil {
		return nil, nil, err
	}

	client, conn, err := dialHop(through, hop)
	hop.login.gate.leave(turn, err)

	return client, conn, err
}

// dialHop connects to one hop, from here when through is nil and over a
// channel of through when it is not, and hands back the client and the
// connection it runs over. A failure closes whatever was opened for this hop,
// and leaves through to the caller, which closes it. A handshake that runs out
// of time has closed through already, which is how it was cut short.
func dialHop(through *ssh.Client, hop sshHop) (*ssh.Client, net.Conn, error) {
	if through == nil {
		return dialFirstHop(hop)
	}

	ctx := context.Background()
	if hop.config.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, hop.config.Timeout)
		defer cancel()
	}

	channel, err := through.DialContext(ctx, "tcp", hop.addr)
	if err != nil {
		return nil, nil, err
	}

	chained := &chainedConn{Conn: channel, through: through}
	conn := &watchedConn{Conn: chained}

	// A channel takes no deadline (x/crypto/ssh, chanConn.SetReadDeadline), so
	// the handshake is bounded by closing what it runs on once the timeout
	// passes. The bound is there for the reason dialFirstHop sets a deadline.
	//
	// Closing the channel alone does not end a read of it: that sends the
	// close message and waits for the far end to answer (x/crypto/ssh,
	// channel.Close), and a Host passed through that stopped answering never
	// does, holding the handshake for as long as it stays that way. Closing
	// the connection the channel was opened on ends every read of its
	// channels at once. That connection is closed by the caller on any
	// failure here anyway, so nothing is lost by closing it first, and
	// closing it before the channel spares the close message a write that
	// waits behind a Host that stopped reading (chainedConn.Close).
	var timer *time.Timer
	if hop.config.Timeout > 0 {
		timer = time.AfterFunc(hop.config.Timeout, func() {
			_ = through.Close()
			_ = channel.Close()
		})
	}

	c, chans, reqs, err := ssh.NewClientConn(conn, hop.addr, hop.config)

	// Stop reports false once the timer has fired, which is a connection that
	// was closed under the handshake, whether the handshake noticed or not.
	timedOut := timer != nil && !timer.Stop()
	if timedOut {
		if err == nil {
			_ = c.Close()
			err = errors.New("the channel was closed")
		}

		err = handshakeTimedOut(hop.config.Timeout.String(), err)
	}

	if err != nil {
		// NewClientConn closed conn, which is the channel alone: the
		// connection it was opened on is the caller's, unless the timer
		// closed it.
		return nil, nil, err
	}

	chained.owned.Store(true)

	return newWatchedClient(c, chans, reqs, conn), conn, nil
}

// dialFirstHop connects to the hop this machine reaches on its own.
func dialFirstHop(hop sshHop) (*ssh.Client, net.Conn, error) {
	conn, err := net.DialTimeout("tcp", hop.addr, hop.config.Timeout)
	if err != nil {
		return nil, nil, err
	}

	// ClientConfig.Timeout bounds only the TCP connect (ssh/client.go, Dial),
	// so a server that accepts and never sends its banner would hold the
	// handshake, and with it the retries of the tunnel, forever.
	if hop.config.Timeout > 0 {
		if err := conn.SetDeadline(time.Now().Add(hop.config.Timeout)); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
	}

	watched := &watchedConn{Conn: conn}

	c, chans, reqs, err := ssh.NewClientConn(watched, hop.addr, hop.config)
	if err != nil {
		return nil, nil, err
	}

	// The deadline was for the handshake. Left in place it would cut the
	// tunnel traffic once the timeout passes.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = c.Close()
		return nil, nil, err
	}

	return newWatchedClient(c, chans, reqs, watched), watched, nil
}

// watchedConn is the connection the SSH connection to a hop runs over, keeping
// the time it last read anything. What it reads is that hop's side of the SSH
// connection and nothing else: for the first hop it is the TCP connection, and
// for a hop after it the channel the hop before it opened, which carries the
// bytes of the hop at its far end alone. A Host passed through adds its own
// messages to the connection under that channel and none to the channel, so a
// read here comes from the hop itself and not from a Host on the way to it.
// sendKeepalive reads the time from the last hop of a route.
//
// It also keeps whether a read of it failed, which joinConns asks of the last
// hop. The SSH connection reads from nothing else, so a failed read is that
// connection ending: the far end dropping it, the connection under a later hop
// ending with the hop before it, or this side closing it, which fails the read
// in progress. The record is set before the read returns, and the library
// stops reading on that error and only then ends the channels of the
// connection (x/crypto/ssh, handshakeTransport.readLoop closing incoming,
// mux.loop ending every channel once its read fails), so a channel that reads
// as ended because the connection went away finds the record already there.
type watchedConn struct {
	net.Conn
	// lastRead is when the last read returned bytes, on readClock.
	lastRead atomic.Int64
	// failed is whether a read returned an error.
	failed atomic.Bool
}

func (c *watchedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.lastRead.Store(int64(readClock()))
	}
	if err != nil {
		c.failed.Store(true)
	}

	return n, err
}

// readEnded reports whether a read of the connection failed. A nil connection
// is one a client not built by dialHop runs over, which keeps no record, and
// reports it never did.
func (c *watchedConn) readEnded() bool {
	return c != nil && c.failed.Load()
}

// sinceLastRead is how long ago the connection last read anything.
func (c *watchedConn) sinceLastRead() time.Duration {
	return readClock() - time.Duration(c.lastRead.Load())
}

// readClockStart is what readClock counts from. Reading the time as a
// duration since it keeps the monotonic clock, which a wall clock that is set
// back or forward does not move.
var readClockStart = time.Now()

func readClock() time.Duration {
	return time.Since(readClockStart)
}

// watchedClientConn is the ssh.Conn of a client built on a watchedConn. The
// client holds it as its Conn, which is how sendKeepalive gets from the client
// to the connection it reads from.
type watchedClientConn struct {
	ssh.Conn
	under *watchedConn
}

// clientUnder is the watchedConn client runs over, or nil for a client that
// was not built on one, a nil client included.
func clientUnder(client *ssh.Client) *watchedConn {
	if client == nil {
		return nil
	}

	watched, ok := client.Conn.(*watchedClientConn)
	if !ok {
		return nil
	}

	return watched.under
}

// newWatchedClient is ssh.NewClient for a connection run over under.
func newWatchedClient(c ssh.Conn, chans <-chan ssh.NewChannel, reqs <-chan *ssh.Request,
	under *watchedConn) *ssh.Client {
	return ssh.NewClient(&watchedClientConn{Conn: c, under: under}, chans, reqs)
}

// chainedConn is the channel a hop after the first runs over. Closing it
// closes the connection the channel was opened on as well, once the hop it
// carries stands, which is what makes closing the client at the end of a route
// close the whole of it.
//
// Until then the connection underneath is left alone. A hop that fails is
// closed by the library through this same Close (x/crypto/ssh, NewClientConn),
// and dialSSHClient closes what came before it itself.
type chainedConn struct {
	net.Conn
	through *ssh.Client
	owned   atomic.Bool
	once    sync.Once
}

// Once the hop stands, the connection underneath is closed before the channel.
// Closing the channel writes its close message to that connection, and the
// write waits behind any other write on it: a Host passed through that stopped
// reading leaves such a write blocked on a full socket buffer for as long as
// it does not read, and the close with it. Closing the socket first fails that
// write, and the channel close after it then returns at once.
func (c *chainedConn) Close() error {
	if c.owned.Load() {
		c.once.Do(func() {
			_ = c.through.Close()
		})
	}

	return c.Conn.Close()
}

// connectFailureStatus is the status a connection that was not made leaves on
// the tunnel row. A host key that was refused is a state of its own rather
// than a plain error: it is the one failure that is answered on the screen
// instead of being fixed on the Host, and which of the two refusals it was
// decides what the operator is shown and what is asked of them.
func connectFailureStatus(err error) string {
	if refusal := hostKeyRefusal(err); refusal != nil {
		return refusal.Status
	}

	return "error"
}

func (t *SSHTunnel) establishConnection(m *Manager, tunnel *models.Tunnel) error {
	client, _, err := t.dialSSH()
	if errors.Is(err, errLoginStopped) {
		return errTunnelStopped
	}
	if err != nil {
		m.logger.Error("failed to establish SSH connection",
			logid.TunnelSshConnectFailed.Field(),
			zap.String("local", t.Local.String()),
			zap.String("server", t.Server),
			zap.String("remote", t.Remote), zap.Error(err))

		t.tunnelMu.Lock()
		tunnel.Status = connectFailureStatus(err)
		tunnel.LastError = err.Error()
		tunnel.LastErrorCode, tunnel.LastErrorArgs = failureFields(err)
		// The kind is of the last error, and a connection that was not made
		// asked for no forward, so a refusal left from an earlier attempt is
		// no longer what LastError says.
		tunnel.ErrorKind = ""
		jumpFailureOf(err).setOn(tunnel)

		// A tunnel that is tried again keeps what its last connection read,
		// for the reason a local forward keeps it (localTunnel.establish). One
		// that gives up here has nothing open on the Host until somebody
		// answers the refusal, so which half opened, what the Host said is
		// listening and the address of the half that opened all go, and the
		// row names the IPv4 address that was asked for, as it does before a
		// connection has stood.
		if stopsRetrying(err) {
			tunnel.OpenReach = ""
			tunnel.ListenAddresses = ""
			tunnel.Local = t.Local.v4.String()
		}

		t.saveTunnelStatus(m, tunnel)
		t.tunnelMu.Unlock()

		return fmt.Errorf("failed to establish SSH connection: %w", err)
	}

	// A stop that came while the connection was being made is seen before the
	// forwarded port is asked for. The tunnel is about to be started again or
	// to go away, and asking would have the Host open the port for a
	// connection that is closed a moment later, holding it against the next
	// one in the meantime.
	select {
	case <-t.done:
		_ = client.Close()

		return errTunnelStopped
	default:
	}

	opened, err := t.askForForwards(client)
	if errors.Is(err, errTunnelStopped) {
		return err
	}
	if err != nil {
		// The client is kept on the tunnel only once a forward is open, so on
		// this way out nothing else would ever close it. Closing it closes
		// the connection it was built on as well.
		_ = client.Close()

		m.logger.Error("failed to start remote listener",
			logid.TunnelRemoteListenerFailed.Field(),
			zap.String("local", t.Local.String()),
			zap.String("server", t.Server),
			zap.String("remote", t.Remote), zap.Error(err))

		t.tunnelMu.Lock()
		tunnel.Status = "error"
		tunnel.LastError = err.Error()
		tunnel.LastErrorCode, tunnel.LastErrorArgs = failureFields(err)
		tunnel.ErrorKind = listenErrorKind(err)
		jumpFailure{}.setOn(tunnel)
		// Nothing of the pair is open, so what the last connection opened is
		// no longer true of this one. It goes back to the empty value rather
		// than staying at what it was, or a tunnel that is now failing would
		// go on reporting the reach of a connection that is gone.
		tunnel.OpenReach = ""
		// What the Host said was listening was said about a port that is not
		// open now, so it goes with it.
		tunnel.ListenAddresses = ""
		// The banner is written on the way out as well as on the way in. What
		// the screen says about a refusal differs by which server refused, and
		// the handshake is behind us by the time we are here, so the one thing
		// that tells them apart is known and would otherwise be thrown away.
		tunnel.ServerBanner = string(client.ServerVersion())
		t.saveTunnelStatus(m, tunnel)
		t.tunnelMu.Unlock()

		return fmt.Errorf("failed to start remote listener: %w", err)
	}
	defer opened.close()

	// Stop takes the client it finds here, and one that came while the
	// connection was being made found none. Checked under the same lock, so
	// either Stop takes this client and the stop is seen where the forwards
	// are carried (acceptForwards), or this sees that Stop has been and lets
	// go of the forwards and the connection itself. Either way the forwards
	// are cancelled before the connection is closed (cancelForwards), and a
	// stopped tunnel is never left holding a client.
	t.clientMu.Lock()
	select {
	case <-t.done:
		t.clientMu.Unlock()
		t.cancelForwards(client, opened)

		return errTunnelStopped
	default:
	}
	t.client = client
	t.clientMu.Unlock()

	t.backoff.reset()

	boundPort := opened.confirmedPort(t.Local.port())

	t.tunnelMu.Lock()
	tunnel.Local = opened.shown()
	tunnel.Status = "connected"
	tunnel.RetryCount = 0
	tunnel.LastError = ""
	tunnel.LastErrorCode = ""
	tunnel.LastErrorArgs = nil
	tunnel.ErrorKind = ""
	jumpFailure{}.setOn(tunnel)
	tunnel.LastConnectedAt = time.Now()
	tunnel.ServerBanner = string(client.ServerVersion())
	// Which halves of the pair opened is a fact about this connection for the
	// same reason, and it was settled a moment ago for this one.
	tunnel.OpenReach = opened.reach
	// And so is what the Host has listening on the port, which this connection
	// has not asked about yet. It goes back to the empty value, which reads as
	// not known, rather than staying at what the last connection was told.
	tunnel.ListenAddresses = ""
	t.saveTunnelStatus(m, tunnel)
	t.tunnelMu.Unlock()

	t.logger.Info("tunnel connected successfully",
		logid.TunnelConnected.Field(),
		zap.String("local", t.Local.String()),
		zap.String("open_reach", opened.reach),
		zap.String("server", t.Server),
		zap.String("remote", t.Remote))

	// Asked here and not on every pass: what decides it is the configuration of
	// the SSH server, which does not change under a connection that stands. It
	// is asked on a goroutine of its own so that accepting does not wait on it.
	go t.recordListenAddresses(m, tunnel, client, boundPort)

	return t.acceptForwards(m, tunnel, client, opened)
}

// askForForwards is openForwards with an end to the wait. The library waits on
// the answer to each request with no bound and no way to stop waiting
// (ssh/tcpip.go, Client.Listen), so a server that completes the handshake and
// then answers neither yes nor no would hold the attempt, and the connection,
// until TCP gives up. Nothing else can end it from outside: Stop closes no
// connection and leaves that to the Start, which is the one waiting here, and
// the client is kept on the tunnel only once a forward is open, so the monitor
// finds none to check.
//
// The wait ends on whichever comes first of the answer and the bound. The bound
// is the timeout of the client configuration, the one the dial and the
// handshake of the same connection are held to, because asking for the port is
// the last step of making that connection and a server that answered the
// handshake in time has no reason to take longer over a reply to one request.
//
// A stop does not end the wait while there is a bound. Closing the connection
// while the server is still working on the request leaves the server to open
// the port and let go of it after the connection is gone, on its own time,
// and a start of the same tunnel waits only for this one to end
// (Manager.waitForStarts) before it asks for the same port, which it can then
// find still held. Waiting for the answer has the server done with the request
// while the connection stands, and the caller then cancels the forwards and
// closes the connection (cancelForwards), as it does for any stop that came
// while the forwards were being opened. The stop waits at most the bound for
// the answer and at most the bound again for the cancel, and the two together
// are still shorter than the limit a stop waits for a Start.
//
// A configuration with no timeout leaves the dial and the handshake unbounded
// as well, and the request with them. There a stop does end the wait, since
// nothing else would: a server that never answers would otherwise hold the
// Start, and the stop waiting for it, for as long as TCP keeps the connection.
//
// Either way out other than the answer closes the client, which is what fails
// the request that is still waiting, and the goroutine asking is waited for so
// that it does not outlive the attempt. A stop, or the bound passing after a
// stop, is errTunnelStopped, so the caller writes nothing to a row that is
// going away. The bound passing otherwise is a timeout and wraps
// os.ErrDeadlineExceeded, so the row carries the code of a timeout and not the
// one of a refused port: the server never refused it.
func (t *SSHTunnel) askForForwards(client *ssh.Client) (*openForwards, error) {
	type answer struct {
		opened *openForwards
		err    error
	}

	answered := make(chan answer, 1)
	go func() {
		opened, err := t.openForwards(client)
		answered <- answer{opened: opened, err: err}
	}()

	timeout := t.Config.Timeout

	var expired <-chan time.Time
	var stopped <-chan struct{}
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	} else {
		stopped = t.done
	}

	select {
	case a := <-answered:
		return a.opened, a.err
	case <-stopped:
		_ = client.Close()
		<-answered

		return nil, errTunnelStopped
	case <-expired:
		_ = client.Close()
		<-answered

		select {
		case <-t.done:
			return nil, errTunnelStopped
		default:
		}

		return nil, fmt.Errorf("the SSH server did not answer the request to open the forwarded port within %v: %w",
			timeout, os.ErrDeadlineExceeded)
	}
}

// openForwards asks the SSH server to open both addresses of the bind scope
// and reports which of them it did.
//
// Both are asked for on the one connection, because they are the one
// assignment. The far side answers each request on its own and may refuse one
// of them, and a refusal of one is not a failure of the tunnel: what opened
// carries traffic, and what did not is reported so that whoever chose the
// scope can see they got half of it.
//
// Both being refused is a failure, and the error names both refusals. The two
// cannot be reported apart: the row holds one LastError, and a caller shown
// only the first would go and look at the address family that may not be the
// one at fault.
func (t *SSHTunnel) openForwards(client *ssh.Client) (*openForwards, error) {
	listenerV4, errV4 := client.Listen("tcp", t.Local.v4.String())
	listenerV6, errV6 := client.Listen("tcp", t.Local.v6.String())

	switch {
	case errV4 != nil && errV6 != nil:
		return nil, remoteBindRefused(t.Local.v4.String(), t.Local.v6.String(), errV4, errV6)
	case errV6 != nil:
		return &openForwards{v4: listenerV4, reach: openReachV4, refused: errV6}, nil
	case errV4 != nil:
		return &openForwards{v6: listenerV6, reach: openReachV6, refused: errV4}, nil
	}

	return &openForwards{v4: listenerV4, v6: listenerV6, reach: openReachBoth}, nil
}

// openForwards is what came of asking for the two addresses of a bind scope.
type openForwards struct {
	// v4 and v6 are the forwards that opened. For a remote forward either is
	// nil when the SSH server refused that address. For a local forward or a
	// SOCKS5 proxy either is nil when this machine could not open it, except
	// on Windows, where the wildcard scope is opened as one dual-stack socket
	// on [::] held in v6: v4 is then nil although IPv4 is reached, and reach
	// is openReachBoth (local_listen_windows.go). They are never both nil: a
	// connection on which neither opened is a failure and never reaches here.
	v4 net.Listener
	v6 net.Listener
	// reach is what models.Tunnel.OpenReach is left at, one of openReachBoth,
	// openReachV4 and openReachV6.
	reach string
	// refused is why the address that did not open was not opened, as the SSH
	// server said it for a remote forward and as this machine said it for a
	// local one, and is nil when both opened. It is kept for the line that is logged
	// about it rather than for the row, because a tunnel that carries traffic
	// over one family is connected and not in error.
	refused error
	// closeOnce guards the forwards against being closed twice. The connection
	// closes them on the way out and the accept loops close them to end each
	// other, and the two orders overlap.
	closeOnce sync.Once
}

// listeners returns the forwards that opened, in the order their addresses were
// asked for.
func (o *openForwards) listeners() []net.Listener {
	opened := make([]net.Listener, 0, 2)
	for _, listener := range []net.Listener{o.v4, o.v6} {
		if listener != nil {
			opened = append(opened, listener)
		}
	}

	return opened
}

// shown returns the address the tunnel row carries, which is the one to
// connect to. Both addresses of a pair are open in the ordinary case and only
// one of them can be in the row, so the IPv4 one is preferred: that is the
// address every row held before a scope named two, and a screen reading the
// row goes on seeing what it saw. When only the IPv6 address opened it is that
// one, because the row has to name an address that answers.
//
// It is the address the listener reports rather than the one that was asked
// for, since that is the requested address with the port the SSH server
// confirmed (x/crypto/ssh, tcpListener.Addr), and the port is the part a
// request for port 0 does not know in advance.
func (o *openForwards) shown() string {
	return o.listeners()[0].Addr().String()
}

// confirmedPort returns the port the SSH server bound the forwards on, falling
// back to requested for a listener that reports an address of another kind.
//
// Only the port of the reported address is known to be real: the address
// itself is the one that was asked for, which the reply to a tcpip-forward
// request never confirms. A listener that reports anything but a TCP address
// leaves the port that was asked to be forwarded, which is the port the server
// confirmed in every case but a request for port 0.
func (o *openForwards) confirmedPort(requested int) int {
	if bound, ok := o.listeners()[0].Addr().(*net.TCPAddr); ok {
		return bound.Port
	}

	return requested
}

func (o *openForwards) close() {
	o.closeOnce.Do(func() {
		for _, listener := range o.listeners() {
			_ = listener.Close()
		}
	})
}

// cancelForwards lets go of the forwards of a connection that is not to be
// kept, and then closes the connection.
//
// The forwards are cancelled while the connection stands. Closing a forward
// sends cancel-tcpip-forward and waits for the answer, which the server gives
// once the port is closed, so the port is free on the Host by the time the
// connection is closed. Closing the connection first would leave the server to
// let go of the port when it sees the connection end, on its own time, and a
// start of the same tunnel waits only for this one to end
// (Manager.waitForStarts) before it asks for the same port, which it can then
// find still held.
//
// The wait for the answers is held to the timeout of the client configuration,
// for the reason the request for the port is (askForForwards), and closing the
// connection once it passes fails the cancel still waiting. A configuration
// with no timeout gives no bound to hold it to, so there the connection is
// closed at once and the forwards after it, as nothing else would end a wait
// on a server that never answers.
func (t *SSHTunnel) cancelForwards(client *ssh.Client, opened *openForwards) {
	timeout := t.Config.Timeout
	if timeout <= 0 {
		_ = client.Close()
		opened.close()

		return
	}

	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)

		opened.close()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-cancelled:
	case <-timer.C:
	}

	_ = client.Close()
	<-cancelled
}

// acceptForwards carries what the forwards of this connection accept, and
// returns when the first of them ends.
//
// The first to end ends the connection rather than leaving the other running.
// Both forwards belong to the one assignment and to the one SSH connection, so
// a forward that ended on its own leaves the tunnel reaching half of what it
// was built for, with nothing that would ever open the other half again short
// of connecting anew. What ended the first is what the caller is told, and the
// second ends with it: closing a forward ends its accept with io.EOF
// (x/crypto/ssh, forwardList.remove closing the channel tcpListener.Accept
// reads).
//
// A stop is taken here and not in Stop. The forwards are cancelled and the
// connection closed after them (cancelForwards), for the reason a stop that
// came while they were being opened has them cancelled: closing the connection
// first leaves the Host to let go of the port on its own time, and a Host that
// is told of the end late, as one is when the connection has data queued
// ahead of the end, still holds the port when the restarted tunnel asks for
// it. Doing it on this goroutine keeps Stop quick, so a pass or
// a shutdown that stops many tunnels has their cancels waited for together,
// in the wait for their Starts (Manager.waitForStarts), and not one after the
// other.
func (t *SSHTunnel) acceptForwards(m *Manager, tunnel *models.Tunnel, client *ssh.Client, opened *openForwards) error {
	listeners := opened.listeners()

	// Buffered for every loop, so the ones that are not read from still end.
	ends := make(chan error, len(listeners))

	var accepting sync.WaitGroup

	for _, listener := range listeners {
		accepting.Add(1)

		go func(listener net.Listener) {
			defer accepting.Done()

			ends <- t.acceptForward(listener, client)
		}(listener)
	}

	var err error
	select {
	case err = <-ends:
	case <-t.done:
		t.cancelForwards(client, opened)
		err = <-ends
	}

	opened.close()
	accepting.Wait()

	closed := errors.Is(err, io.EOF)
	if closed {
		t.logger.Info("connection closed",
			logid.TunnelConnectionClosed.Field(),
			zap.String("local", t.Local.String()),
			zap.String("server", t.Server),
			zap.String("remote", t.Remote))
	} else {
		m.logger.Error("listener accept error",
			logid.TunnelListenerAcceptFailed.Field(),
			zap.String("local", t.Local.String()),
			zap.String("server", t.Server),
			zap.String("remote", t.Remote), zap.Error(err))
	}

	// Either way the connection is gone (acceptForward), so the dead client
	// is dropped and the tunnel reported as reconnecting for the wait before
	// the next attempt. Otherwise the row would say connected for that wait,
	// and the monitor would keep checking the client and tear down the
	// connection the Start loop establishes next.
	//
	// A client that is no longer the current one was dropped by reconnect,
	// which already reported the tunnel as reconnecting, or taken by Stop,
	// which deleted the row, and reporting it here again would count one drop
	// twice. It is closed all the same: Stop leaves closing it to this
	// goroutine, and a stop seen after the first forward had ended on its own
	// went past the cancel above.
	t.clientMu.Lock()
	current := t.client == client
	if current {
		t.client = nil
	}
	t.clientMu.Unlock()

	_ = client.Close()

	if current {
		t.markReconnecting(m, tunnel)
	}

	if closed {
		return errConnectionClosed
	}

	return reportedDrop{err: fmt.Errorf("listener accept error: %w", err)}
}

// acceptForward carries the connections one forward accepts and returns what
// ended it.
//
// No Accept error is waited out here, the way one is on a local port. The
// listener is the remote end of the SSH connection (tcpListener in
// golang.org/x/crypto/ssh): its Accept opens no descriptor on this machine, and
// fails only with io.EOF once the connection has closed its forwards, or with
// the error of writing the confirmation of the channel, which the transport
// keeps and returns for every write after it (handshakeTransport.writeError).
// Both are the connection gone, and returning them is what starts the
// reconnect. client is the SSH connection the listener is of.
func (t *SSHTunnel) acceptForward(listener net.Listener, client *ssh.Client) error {
	return acceptLoop{
		limit: t.conns.orShared(),
		over:  t.closedOverLimit,
		begin: t.dialFailed.begin,
		serve: func(conn net.Conn) {
			t.forward(conn, client, forwardIdleTimeout)
		},
	}.run(listener)
}

// closedOverLimit is socksTunnel.closedOverLimit for the service port.
func (t *SSHTunnel) closedOverLimit(source net.Addr) {
	t.overLimit.note(source, t.logClosedOverLimit)
}

func (t *SSHTunnel) logClosedOverLimit(source net.Addr, count int) {
	t.logger.Warn("closed a connection because the forwarded connections reached their limit",
		logid.TunnelConnectionLimitReached.Field(),
		zap.String("local", t.Local.String()),
		zap.String("server", t.Server),
		zap.String("remote", t.Remote),
		zap.String("source", source.String()),
		zap.Int("closed", count),
		zap.Int64("limit", t.conns.orShared().ceiling()))
}

// authFailureMessage is what golang.org/x/crypto/ssh reports when the server
// refused every configured authentication method. The library builds it with
// fmt.Errorf and offers no error type or sentinel to match on, so the text is
// the only handle there is (ssh/client_auth.go, clientAuthenticate).
// TestAuthFailureIsRecognized fails if a library update rewords it.
const authFailureMessage = "ssh: unable to authenticate"

// isAuthFailure reports whether the server refused the credentials of the
// tunnel. Retrying such a connection never succeeds.
func isAuthFailure(err error) bool {
	if err == nil {
		return false
	}

	return strings.Contains(err.Error(), authFailureMessage)
}

// waitBeforeRetry waits for wait and reports whether the tunnel should keep
// running.
func (t *SSHTunnel) waitBeforeRetry(wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-t.done:
		return false
	case <-timer.C:
		return true
	}
}

// begin makes the channel Start closes when it returns, and reports whether
// Start is to go on. A tunnel that was stopped before Start began is not
// started at all and gets no channel, so a stop has nothing to wait for.
func (t *SSHTunnel) begin() bool {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()

	if t.isStopped {
		return false
	}

	t.ended = make(chan struct{})

	return true
}

// startEnded returns the channel that is closed when Start returns, or nil when
// Start never began. It is asked after Stop, when neither can change any more.
func (t *SSHTunnel) startEnded() <-chan struct{} {
	t.stopMu.Lock()
	defer t.stopMu.Unlock()

	return t.ended
}

func (t *SSHTunnel) Start(m *Manager, tunnel *models.Tunnel) {
	if !t.begin() {
		return
	}
	defer close(t.ended)

	// Every forward this Start opened has been closed and its accept loop has
	// ended by the time it returns (acceptForwards), so nothing more is
	// counted, and what was counted after the last line is written now rather
	// than lost with the tunnel. It is done before ended is closed, so a stop
	// that waits for the Start finds the line written.
	defer t.overLimit.stop()

	t.logger.Info("attempting to start tunnel",
		logid.TunnelStarting.Field(),
		zap.String("local", t.Local.String()),
		zap.String("server", t.Server),
		zap.String("remote", t.Remote))

	// A route that is not to be dialled is reported and waited out rather
	// than retried, for the reason a refused host key is: nothing changes by
	// trying again, and what does change it, a Host passed through being
	// enabled or the route being put right, changes the fingerprint, so a
	// reconcile pass builds the tunnel again.
	if t.refusal != nil {
		t.logger.Error("connection failed",
			logid.TunnelConnectFailedGivingUp.Field(),
			zap.String("local", t.Local.String()),
			zap.String("server", t.Server),
			zap.String("remote", t.Remote),
			zap.Error(t.refusal))

		t.tunnelMu.Lock()
		tunnel.Status = t.refusal.status
		tunnel.LastError = t.refusal.reason
		tunnel.LastErrorCode, tunnel.LastErrorArgs = failureFields(t.refusal)
		tunnel.ErrorKind = ""
		t.refusal.jump.setOn(tunnel)
		t.saveTunnelStatus(m, tunnel)
		t.tunnelMu.Unlock()

		return
	}

	stopMonitor := make(chan struct{})
	var monitorWg sync.WaitGroup

	monitorWg.Add(1)
	go func() {
		defer monitorWg.Done()
		t.monitorConnection(m, tunnel, stopMonitor)
	}()

	defer func() {
		close(stopMonitor)
		monitorWg.Wait()
	}()

	// Every connection is accepted from here on, and none once Start
	// returns.
	defer t.dialFailed.end()

	t.backoff = m.reconnectBackoff()

	for {
		select {
		case <-t.done:
			return
		default:
			t.stopMu.Lock()
			if t.isStopped {
				t.stopMu.Unlock()
				return
			}
			t.stopMu.Unlock()

			err := t.establishConnection(m, tunnel)
			if err != nil {
				if errors.Is(err, errTunnelStopped) {
					return
				}

				if errors.Is(err, errConnectionClosed) {
					if !t.waitBeforeRetry(time.Duration(m.monitoringIntervalSec) * time.Second) {
						return
					}
					continue
				}

				// Credentials the server refused and a host key that was not
				// approved are both refusals that no number of attempts turns
				// into a connection. The first needs the credentials of the
				// Host changed and the second needs a person to compare a
				// fingerprint, and neither happens because a tunnel tried
				// again. Retrying would write a line every interval, for
				// every tunnel of that Host, for as long as the process runs,
				// and the log an operator has to read to find out why would
				// be the thing burying it.
				//
				// Giving up does not leave the tunnel unreachable. Both of
				// those changes are changes to the connection settings, so a
				// reconcile pass sees a fingerprint that no longer matches
				// and builds the tunnel again, and until then the tunnel row
				// says which refusal it was.
				if stopsRetrying(err) {
					t.logger.Error("connection failed",
						logid.TunnelConnectFailedGivingUp.Field(),
						zap.String("local", t.Local.String()),
						zap.String("server", t.Server),
						zap.String("remote", t.Remote),
						zap.Error(err))
					return
				}

				if !t.retryAfter(m, tunnel, err) {
					return
				}
			}
		}
	}
}

// retryAfter waits out err, the failure of an attempt to connect that is to be
// tried again, and reports the tunnel as reconnecting before the next attempt,
// unless it was reported for this failure already (reportedDrop). It reports whether that attempt is to be made, which it is not once the
// tunnel was stopped during the wait.
func (t *SSHTunnel) retryAfter(m *Manager, tunnel *models.Tunnel, err error) bool {
	wait, reason := t.backoff.after(err)
	t.logger.Error("connection failed, retrying in "+strconv.Itoa(retryInSec(wait))+" seconds",
		logid.TunnelConnectFailedRetrying.Field(),
		zap.Int("retry_in_sec", retryInSec(wait)),
		retryReasonField(reason),
		zap.String("local", t.Local.String()),
		zap.String("server", t.Server),
		zap.String("remote", t.Remote),
		zap.Error(err))

	if !t.waitBeforeRetry(wait) {
		return false
	}

	var reported reportedDrop
	if errors.As(err, &reported) {
		return true
	}

	t.tunnelMu.Lock()
	tunnel.Status = "reconnecting"
	tunnel.RetryCount++
	t.saveTunnelStatus(m, tunnel)
	t.tunnelMu.Unlock()

	return true
}

func (t *SSHTunnel) Stop(m *Manager) error {
	t.tunnelMu.Lock()
	defer t.tunnelMu.Unlock()

	t.stopMu.Lock()
	if t.isStopped {
		t.stopMu.Unlock()
		return nil
	}

	defer func() {
		t.isStopped = true
		t.stopMu.Unlock()
	}()

	close(t.done)

	// The client is taken and not closed. The Start that holds it cancels its
	// forwards and then closes it when it sees the stop (acceptForwards), and
	// taking it keeps the monitor from closing it under that cancel, since
	// reconnect leaves alone a client that is no longer the current one.
	t.clientMu.Lock()
	t.client = nil
	t.clientMu.Unlock()

	err := m.deleteTunnelRow(*t.HostID, *t.SPID)
	if err != nil {
		return fmt.Errorf("failed to delete tunnel: %w", err)
	}

	return nil
}
