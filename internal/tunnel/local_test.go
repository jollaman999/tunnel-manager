package tunnel

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

// localTestTimeout bounds every wait in these tests. The monitoring interval
// is a second, so a reconnect takes about that long and this leaves room.
const localTestTimeout = 10 * time.Second

// directSSHServer is an SSH server that accepts the password "pass" and opens
// every direct-tcpip channel it is asked for, which is what a Host does for a
// local forward.
type directSSHServer struct {
	addr string
	key  ssh.PublicKey
	ln   net.Listener

	mu      sync.Mutex
	config  *ssh.ServerConfig
	dialed  []string
	conns   []net.Conn
	handled atomic.Int64
	// live is how many SSH connections the server holds at the moment, from
	// the handshake until the connection ends.
	live atomic.Int64
}

func (s *directSSHServer) targets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.dialed...)
}

// drop closes every SSH connection the server holds, the way a Host that went
// away does.
func (s *directSSHServer) drop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, conn := range s.conns {
		_ = conn.Close()
	}
	s.conns = nil
}

// rekey gives the server a host key other than the one it started with, the
// way a server that was rebuilt is given one. A connection that stands keeps
// the key it was made under, and the next one is offered the new key.
func (s *directSSHServer) rekey(t *testing.T) {
	t.Helper()

	config, _ := newDirectSSHServerConfig(t)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.config = config
}

// shut stops the server listening and drops what it holds, the way a Host
// that went down does: the next connection attempt is refused.
func (s *directSSHServer) shut() {
	_ = s.ln.Close()
	s.drop()
}

func (s *directSSHServer) serverConfig() *ssh.ServerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.config
}

// newDirectSSHServerConfig is the configuration of a directSSHServer under a
// host key of its own, and the public half of that key.
func newDirectSSHServerConfig(t *testing.T) (*ssh.ServerConfig, ssh.PublicKey) {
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
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) != "pass" {
				return nil, errors.New("password rejected")
			}
			return nil, nil
		},
	}
	config.AddHostKey(signer)

	return config, signer.PublicKey()
}

func startDirectSSHServer(t *testing.T) *directSSHServer {
	t.Helper()

	config, key := newDirectSSHServerConfig(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	s := &directSSHServer{addr: ln.Addr().String(), key: key, ln: ln, config: config}

	t.Cleanup(func() {
		_ = ln.Close()
		s.drop()
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()

			go s.serve(conn, s.serverConfig())
		}
	}()

	return s
}

func (s *directSSHServer) serve(conn net.Conn, config *ssh.ServerConfig) {
	defer func() {
		_ = conn.Close()
	}()

	sshConn, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer func() {
		_ = sshConn.Close()
	}()

	s.handled.Add(1)
	s.live.Add(1)
	defer s.live.Add(-1)

	go ssh.DiscardRequests(reqs)

	for newChan := range chans {
		if newChan.ChannelType() != "direct-tcpip" {
			_ = newChan.Reject(ssh.UnknownChannelType, "not supported")
			continue
		}

		var target struct {
			DestAddr string
			DestPort uint32
			OrigAddr string
			OrigPort uint32
		}
		err := ssh.Unmarshal(newChan.ExtraData(), &target)
		if err != nil {
			_ = newChan.Reject(ssh.ConnectionFailed, "bad payload")
			continue
		}

		address := net.JoinHostPort(target.DestAddr, strconv.Itoa(int(target.DestPort)))

		s.mu.Lock()
		s.dialed = append(s.dialed, address)
		s.mu.Unlock()

		upstream, err := net.DialTimeout("tcp", address, localTestTimeout)
		if err != nil {
			_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}

		channel, requests, err := newChan.Accept()
		if err != nil {
			_ = upstream.Close()
			continue
		}
		go ssh.DiscardRequests(requests)

		go func() {
			_, _ = io.Copy(channel, upstream)
			_ = channel.CloseWrite()
		}()
		go func() {
			_, _ = io.Copy(upstream, channel)
			_ = upstream.(*net.TCPConn).CloseWrite()
		}()
	}
}

// startEchoService answers every connection with prefix followed by what was
// sent, once the client has closed its writing side.
func startEchoService(t *testing.T, prefix string) (string, int) {
	t.Helper()

	ln := startEchoServiceAt(t, "127.0.0.1:0", prefix)

	return "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
}

// startEchoServiceAt is startEchoService on address, for a test that has to
// open the target on a port it chose and close it again while the forward
// runs. Closing the listener it returns takes the service away.
func startEchoServiceAt(t *testing.T, address, prefix string) net.Listener {
	t.Helper()

	ln, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatalf("failed to listen on %s: %v", address, err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func(conn net.Conn) {
				defer func() {
					_ = conn.Close()
				}()

				_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

				got, err := io.ReadAll(conn)
				if err != nil {
					return
				}
				_, _ = conn.Write(append([]byte(prefix), got...))
			}(conn)
		}
	}()

	return ln
}

// handedOutPorts are the ports freeDualStackPort has given to a test that has
// not ended yet. The kernel knows nothing of them once the probing listener is
// closed, so it may offer the same port again to the next call, and a test
// that takes several ports for rows under a unique index or for listeners of
// its own would then get two of the same.
var handedOutPorts = struct {
	sync.Mutex
	ports map[int]bool
}{ports: map[int]bool{}}

// freeDualStackPort returns a port nothing listens on at the moment, taken from
// the dual-stack wildcard so that it is free in both families. It is never a
// port it has given to a test still running, and it is held back from the
// other calls until the test that took it ends.
func freeDualStackPort(t *testing.T) int {
	t.Helper()

	const attempts = 100
	for range attempts {
		ln, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatalf("failed to find a free port: %v", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()

		handedOutPorts.Lock()
		taken := handedOutPorts.ports[port]
		if !taken {
			handedOutPorts.ports[port] = true
		}
		handedOutPorts.Unlock()

		if taken {
			continue
		}

		t.Cleanup(func() {
			handedOutPorts.Lock()
			delete(handedOutPorts.ports, port)
			handedOutPorts.Unlock()
		})

		return port
	}

	t.Fatalf("failed to find a free port in %d attempts that no running test was given", attempts)
	return 0
}

// TestFreeDualStackPortGivesNoPortTwiceToRunningTests takes more ports in one
// test than the kernel's range holds without repeating one by chance, and
// every one of them has to differ. The ports of a test that has ended are
// given back, so tests run over and over do not use the range up.
func TestFreeDualStackPortGivesNoPortTwiceToRunningTests(t *testing.T) {
	const picks = 2000

	handedOutPorts.Lock()
	before := len(handedOutPorts.ports)
	handedOutPorts.Unlock()

	t.Run("picks", func(t *testing.T) {
		seen := make(map[int]int, picks)
		for i := range picks {
			port := freeDualStackPort(t)
			if j, ok := seen[port]; ok {
				t.Fatalf("pick %d returned port %d, already returned by pick %d of the same test", i, port, j)
			}
			seen[port] = i
		}

		handedOutPorts.Lock()
		held := len(handedOutPorts.ports)
		handedOutPorts.Unlock()
		if held != before+picks {
			t.Fatalf("%d ports are held back while the test runs, want %d", held, before+picks)
		}
	})

	handedOutPorts.Lock()
	after := len(handedOutPorts.ports)
	handedOutPorts.Unlock()
	if after != before {
		t.Fatalf("%d ports are held back after the test that took them ended, want %d", after, before)
	}
}

// newLocalForwardStubDB answers Host and LocalForward reads from what the
// caller holds, read afresh on every query so a change made between two
// passes is what the next one sees, and accepts every write.
func newLocalForwardStubDB(t *testing.T, mu *sync.Mutex, hosts *[]models.Host, forwards *[]models.LocalForward) *gorm.DB {
	t.Helper()

	db := newFailingDB(t)

	err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		mu.Lock()
		defer mu.Unlock()

		switch dest := tx.Statement.Dest.(type) {
		case *[]models.Host:
			*dest = append([]models.Host(nil), *hosts...)
		case *[]models.LocalForward:
			*dest = append([]models.LocalForward(nil), *forwards...)
		}
	})
	if err != nil {
		t.Fatalf("failed to replace the query callback: %v", err)
	}

	for _, replace := range []func() error{
		func() error { return db.Callback().Create().Replace("gorm:create", func(*gorm.DB) {}) },
		func() error { return db.Callback().Update().Replace("gorm:update", func(*gorm.DB) {}) },
		func() error { return db.Callback().Delete().Replace("gorm:delete", func(*gorm.DB) {}) },
	} {
		err = replace()
		if err != nil {
			t.Fatalf("failed to replace a write callback: %v", err)
		}
	}

	return db
}

// localForwardFixture is a manager with one Host that points at a direct-tcpip
// server and one local forward carried by it.
type localForwardFixture struct {
	m        *Manager
	server   *directSSHServer
	mu       sync.Mutex
	hosts    []models.Host
	forwards []models.LocalForward
}

func newLocalForwardFixture(t *testing.T, scope string, localPort int, targetIP string, targetPort int) *localForwardFixture {
	t.Helper()

	return newLocalForwardFixtureWith(t, zap.NewNop(), 1, scope, localPort, targetIP, targetPort)
}

// newLocalForwardFixtureWith is newLocalForwardFixture with the logger the
// manager writes to and its monitoring interval in seconds.
func newLocalForwardFixtureWith(t *testing.T, logger *zap.Logger, intervalSec int,
	scope string, localPort int, targetIP string, targetPort int) *localForwardFixture {
	t.Helper()

	server := startDirectSSHServer(t)

	serverHost, serverPort, err := net.SplitHostPort(server.addr)
	if err != nil {
		t.Fatalf("failed to split %s: %v", server.addr, err)
	}
	port, err := strconv.Atoi(serverPort)
	if err != nil {
		t.Fatalf("failed to read the port of %s: %v", server.addr, err)
	}

	f := &localForwardFixture{server: server}
	f.hosts = []models.Host{{
		ID: 1, Address: serverHost, Port: port, User: "tester", Password: "pass", // hook:allow
		HostKey: MarshalHostKey(server.key), Enabled: true,
	}}
	f.forwards = []models.LocalForward{{
		Number: 7, HostID: 1, BindScope: scope, LocalPort: localPort, TargetAddress: targetIP, TargetPort: targetPort,
		Enabled: true,
	}}

	m, err := NewManager(newLocalForwardStubDB(t, &f.mu, &f.hosts, &f.forwards), logger, newTestCipher(t), intervalSec)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}
	t.Cleanup(m.StopAllTunnels)

	f.m = m

	return f
}

// key is what the manager holds the forward of this fixture under: the Host
// that carries it and its number on that Host. It is not the local port, so a
// test that moves the forward to another port asks after the same forward
// before and after.
func (f *localForwardFixture) key() LocalForwardKey {
	f.mu.Lock()
	defer f.mu.Unlock()

	return LocalForwardKey{HostID: f.forwards[0].HostID, Number: f.forwards[0].Number}
}

func (f *localForwardFixture) change(edit func(hosts []models.Host, forwards *[]models.LocalForward)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	edit(f.hosts, &f.forwards)
}

func (f *localForwardFixture) reconcile(t *testing.T) ReconcileResult {
	t.Helper()

	result, err := f.m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile returned an error: %v", err)
	}

	return result
}

func waitLocalStatus(t *testing.T, m *Manager, key LocalForwardKey, what string,
	done func(LocalForwardState) bool) LocalForwardState {
	t.Helper()

	var last LocalForwardState
	waitFor(t, localTestTimeout, what, func() bool {
		state, ok := m.LocalForwardStatus(key)
		last = state
		return ok && done(state)
	})

	return last
}

func isConnected(state LocalForwardState) bool {
	return state.Status == localStatusConnected
}

// exchange sends payload to the local port at address and returns what came
// back once the far end closed.
func exchange(t *testing.T, address, payload string) string {
	t.Helper()

	conn, err := net.DialTimeout("tcp", address, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the local port %s: %v", address, err)
	}
	defer func() {
		_ = conn.Close()
	}()

	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

	_, err = conn.Write([]byte(payload))
	if err != nil {
		t.Fatalf("failed to write to the local port: %v", err)
	}

	err = conn.(*net.TCPConn).CloseWrite()
	if err != nil {
		t.Fatalf("failed to half-close the connection to the local port: %v", err)
	}

	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("failed to read the answer through the local port: %v", err)
	}

	return string(got)
}

// ipv6LoopbackAvailable reports whether ::1 can be listened on here, which a
// container without IPv6 cannot do.
func ipv6LoopbackAvailable() bool {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = ln.Close()

	return true
}

// portIsFree reports whether the port can be listened on again on the IPv4
// loopback, which is what a forward that was stopped has to leave behind.
func portIsFree(port int) bool {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()

	return true
}

// openedLoopback is the loopback address a client of a forward or a proxy on
// port connects to: 127.0.0.1 where the IPv4 half of the pair opened, and ::1
// where only the IPv6 half did. reach is the OpenReach the forward reports.
//
// The port was free when it was picked and is opened on both addresses of the
// pair. A listener something else opens on one of them in between leaves the
// forward connected on the other alone, and a client of the half that did not
// open reaches that listener instead, which a test would then read as the
// forward.
func openedLoopback(t *testing.T, reach string, port int) string {
	t.Helper()

	switch reach {
	case openReachBoth, openReachV4:
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	case openReachV6:
		return net.JoinHostPort("::1", strconv.Itoa(port))
	}

	t.Fatalf("the forward reports open_reach %q, want one of %q, %q and %q",
		reach, openReachBoth, openReachV4, openReachV6)

	return ""
}

// skipWhereTheOtherHalfIsHeld is for a test that means to reach both halves of
// the pair of a forward that opened one of them. Where the half that did not
// open is held by another listener, the port was taken in between being picked
// and being opened, and the test is skipped. Where that half is free, nothing
// was in the way of the forward and it failed to open it, which is a failure.
func skipWhereTheOtherHalfIsHeld(t *testing.T, scope, reach string, port int) {
	t.Helper()

	v4, v6 := bindScopeAddresses(scope)
	network, host := "tcp4", v4
	if reach == openReachV4 {
		network, host = "tcp6", v6
	}

	address := net.JoinHostPort(host, strconv.Itoa(port))

	ln, err := net.Listen(network, address)
	if err != nil {
		t.Skipf("the forward opened %s alone because %s is held by another listener: %v", reach, address, err)
	}
	_ = ln.Close()

	t.Fatalf("the forward opened %s alone although %s was free", reach, address)
}

// TestALocalForwardCarriesAConnectionThroughTheHost is the forward end to end:
// a client of the local port reaches the target the Host dials, and the answer
// comes back the same way, for both scopes.
func TestALocalForwardCarriesAConnectionThroughTheHost(t *testing.T) {
	for _, scope := range []string{models.BindScopeLoopback, models.BindScopeWildcard} {
		t.Run(scope, func(t *testing.T) {
			targetIP, targetPort := startEchoService(t, "echo:")
			localPort := freeDualStackPort(t)

			f := newLocalForwardFixture(t, scope, localPort, targetIP, targetPort)

			result := f.reconcile(t)
			if result.Started != 1 || result.Failed != 0 {
				t.Fatalf("the first pass reported started=%d failed=%d, want 1/0", result.Started, result.Failed)
			}

			state := waitLocalStatus(t, f.m, f.key(), "the local forward to connect", isConnected)
			if state.LastConnectedAt.IsZero() || state.RetryCount != 0 || state.LastError != "" {
				t.Fatalf("a connected forward reports %+v", state)
			}

			if ipv6LoopbackAvailable() && state.OpenReach != openReachBoth {
				skipWhereTheOtherHalfIsHeld(t, scope, state.OpenReach, localPort)
			}

			local := openedLoopback(t, state.OpenReach, localPort)
			if got := exchange(t, local, "ping"); got != "echo:ping" {
				t.Fatalf("the answer through the local port was %q, want %q", got, "echo:ping")
			}

			if ipv6LoopbackAvailable() {
				local6 := net.JoinHostPort("::1", strconv.Itoa(localPort))
				if got := exchange(t, local6, "ping6"); got != "echo:ping6" {
					t.Fatalf("the answer through the IPv6 half was %q, want %q", got, "echo:ping6")
				}
			}

			want := net.JoinHostPort(targetIP, strconv.Itoa(targetPort))
			for _, got := range f.server.targets() {
				if got != want {
					t.Fatalf("the Host was asked to dial %q, want %q", got, want)
				}
			}
			if len(f.server.targets()) == 0 {
				t.Fatal("the Host was never asked to dial the target")
			}

			f.m.StopAllTunnels()

			if states := f.m.LocalForwardStatuses(); len(states) != 0 {
				t.Fatalf("local forwards still run after StopAllTunnels: %v", states)
			}
			if !portIsFree(localPort) {
				t.Fatal("the local port is still held after StopAllTunnels")
			}
		})
	}
}

// TestALocalForwardMeasuresWhetherTheTargetAnswers pins the probe: once the
// forward is connected it asks the Host to dial the target, and what came back
// is on the state in the words a tunnel row carries.
//
// A silence is a measurement here, where on a tunnel it is not. The probe asks
// the Host for the very thing a client of the local port asks it for, over the
// connection that client would be carried on, so a target that answers nothing
// is a target this forward cannot carry anything to.
func TestALocalForwardMeasuresWhetherTheTargetAnswers(t *testing.T) {
	answering, answeringPort := startEchoService(t, "echo:")

	// A port on the loopback with nothing listening on it. It was free a
	// moment ago and nothing here opens it, so the Host is dialling an address
	// that refuses.
	silentPort := freeDualStackPort(t)

	tests := []struct {
		name       string
		targetIP   string
		targetPort int
		want       string
	}{
		{"a target that answers", answering, answeringPort, forwardReachable},
		{"a target that is not there", "127.0.0.1", silentPort, forwardUnreachable},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newLocalForwardFixture(t, models.BindScopeLoopback, freeDualStackPort(t), tc.targetIP, tc.targetPort)

			f.reconcile(t)

			state := waitLocalStatus(t, f.m, f.key(), "the local forward to measure the target",
				func(state LocalForwardState) bool {
					return isConnected(state) && state.ForwardReach != forwardReachUnknown
				})

			if state.ForwardReach != tc.want {
				t.Fatalf("the forward reports forward_reach %q, want %q; the whole state is %+v",
					state.ForwardReach, tc.want, state)
			}

			// Nothing has connected to the local port in this test, so what
			// the Host was asked to dial is the probe and nothing else, once
			// on connecting and, for a target that is not there, again on
			// every interval of the monitor since. That is the measurement
			// being what it says it is: the target as the Host sees it, not
			// as this machine does.
			want := net.JoinHostPort(tc.targetIP, strconv.Itoa(tc.targetPort))
			dialed := f.server.targets()

			if len(dialed) == 0 {
				t.Fatalf("the Host was never asked to dial %q", want)
			}
			for _, got := range dialed {
				if got != want {
					t.Fatalf("the Host was asked to dial %v, want only the target %q", dialed, want)
				}
			}
		})
	}
}

// TestReconcileFollowsTheLocalForwardRows holds the pass to the rows: a Host
// that is disabled takes its forwards down and frees their ports, enabling it
// brings them back, a changed target rebuilds the forward on the new one, and
// a row that is deleted is stopped.
func TestReconcileFollowsTheLocalForwardRows(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "first:")
	_, otherPort := startEchoService(t, "second:")
	localPort := freeDualStackPort(t)

	f := newLocalForwardFixture(t, models.BindScopeLoopback, localPort, targetIP, targetPort)

	f.reconcile(t)
	waitLocalStatus(t, f.m, f.key(), "the local forward to connect", isConnected)

	if result := f.reconcile(t); result != (ReconcileResult{}) {
		t.Fatalf("a pass over nothing that changed reported %+v", result)
	}

	f.change(func(hosts []models.Host, _ *[]models.LocalForward) {
		hosts[0].Enabled = false
	})

	result := f.reconcile(t)
	if result.Stopped != 1 {
		t.Fatalf("disabling the Host reported %+v, want one stopped", result)
	}
	if _, ok := f.m.LocalForwardStatus(f.key()); ok {
		t.Fatal("the local forward of a disabled Host still reports a status")
	}
	if !portIsFree(localPort) {
		t.Fatal("the local port is still held after the Host was disabled")
	}

	f.change(func(hosts []models.Host, _ *[]models.LocalForward) {
		hosts[0].Enabled = true
	})

	result = f.reconcile(t)
	if result.Started != 1 {
		t.Fatalf("enabling the Host again reported %+v, want one started", result)
	}
	waitLocalStatus(t, f.m, f.key(), "the local forward to connect again", isConnected)

	f.m.localMu.RLock()
	before := f.m.localForwards[f.key()]
	f.m.localMu.RUnlock()

	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		(*forwards)[0].TargetPort = otherPort
	})

	result = f.reconcile(t)
	if result.Restarted != 1 || result.Started != 0 || result.Stopped != 0 {
		t.Fatalf("changing the target reported %+v, want one restarted", result)
	}

	f.m.localMu.RLock()
	after := f.m.localForwards[f.key()]
	f.m.localMu.RUnlock()

	if after == nil || after == before {
		t.Fatal("the forward kept running on the target it was built with")
	}

	state := waitLocalStatus(t, f.m, f.key(), "the rebuilt local forward to connect", isConnected)

	if got := exchange(t, openedLoopback(t, state.OpenReach, localPort), "ping"); got != "second:ping" {
		t.Fatalf("the answer after the target changed was %q, want %q", got, "second:ping")
	}

	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		*forwards = nil
	})

	result = f.reconcile(t)
	if result.Stopped != 1 {
		t.Fatalf("deleting the row reported %+v, want one stopped", result)
	}
	if states := f.m.LocalForwardStatuses(); len(states) != 0 {
		t.Fatalf("a deleted row still has a forward running: %v", states)
	}
	if !portIsFree(localPort) {
		t.Fatal("the local port is still held after its row was deleted")
	}
}

// TestAForwardWhoseLocalPortChangedIsRebuiltInPlace holds the pass to the
// order a moved forward is rebuilt in. A forward is held under the row it is,
// so a row whose local port changed is the one entry it always was: the pass
// stops it and starts it again, in that order, and the port it was moved off
// is free by the time the pass hands back. Held under the local port, that one
// row would read as an entry that is not running yet and another that is no
// longer wanted, and the pass would open the new port before letting go of the
// old one.
func TestAForwardWhoseLocalPortChangedIsRebuiltInPlace(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "moved:")
	localPort := freeDualStackPort(t)
	movedPort := freeDualStackPort(t)

	if movedPort == localPort {
		t.Skip("the two free ports found are the same one")
	}

	f := newLocalForwardFixture(t, models.BindScopeLoopback, localPort, targetIP, targetPort)

	f.reconcile(t)
	waitLocalStatus(t, f.m, f.key(), "the local forward to connect", isConnected)

	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		(*forwards)[0].LocalPort = movedPort
	})

	result := f.reconcile(t)
	if result != (ReconcileResult{Restarted: 1}) {
		t.Fatalf("moving the forward to another local port reported %+v, want one restarted. "+
			"A pass that reports one started and one stopped has opened the new port first", result)
	}

	if !portIsFree(localPort) {
		t.Fatal("the port the forward was moved off is still held")
	}

	state := waitLocalStatus(t, f.m, f.key(), "the moved local forward to connect", isConnected)

	moved := openedLoopback(t, state.OpenReach, movedPort)
	if got := exchange(t, moved, "ping"); got != "moved:ping" {
		t.Fatalf("the answer through the port it was moved to was %q, want %q", got, "moved:ping")
	}
}

// accepted counts the connections the server has taken since it started or
// since drop, which is how a test sees that nothing dialled the Host.
func (s *directSSHServer) accepted() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.conns)
}

// TestASwitchedOffLocalForwardOpensNothing holds the pass to the enabled flag
// of the row: a forward that is off opens no port and makes no SSH connection,
// switching it on starts it, and switching it off again stops it and frees the
// port.
func TestASwitchedOffLocalForwardOpensNothing(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)

	f := newLocalForwardFixture(t, models.BindScopeLoopback, localPort, targetIP, targetPort)
	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		(*forwards)[0].Enabled = false
	})

	if result := f.reconcile(t); result != (ReconcileResult{}) {
		t.Fatalf("a pass over a switched off forward reported %+v, want nothing", result)
	}
	if _, ok := f.m.LocalForwardStatus(f.key()); ok {
		t.Fatal("a switched off local forward reports a status")
	}
	if !portIsFree(localPort) {
		t.Fatal("a switched off local forward holds its local port")
	}

	if got := f.server.accepted(); got != 0 {
		t.Fatalf("the Host took %d connections for a switched off forward, want 0", got)
	}

	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		(*forwards)[0].Enabled = true
	})

	result := f.reconcile(t)
	if result.Started != 1 {
		t.Fatalf("switching the forward on reported %+v, want one started", result)
	}
	state := waitLocalStatus(t, f.m, f.key(), "the local forward to connect", isConnected)

	if got := exchange(t, openedLoopback(t, state.OpenReach, localPort), "ping"); got != "echo:ping" {
		t.Fatalf("the answer through the switched on forward was %q, want %q", got, "echo:ping")
	}

	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		(*forwards)[0].Enabled = false
	})

	result = f.reconcile(t)
	if result.Stopped != 1 {
		t.Fatalf("switching the forward off reported %+v, want one stopped", result)
	}
	if _, ok := f.m.LocalForwardStatus(f.key()); ok {
		t.Fatal("the local forward still reports a status after it was switched off")
	}
	if !portIsFree(localPort) {
		t.Fatal("the local port is still held after the forward was switched off")
	}
}

// TestALocalPortInUseLeavesTheForwardInError is the port being taken by
// something else on this machine. Nothing can be carried, the Host is not
// dialled for a port that cannot be opened, and the status has to say why.
func TestALocalPortInUseLeavesTheForwardInError(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")

	// A dual-stack wildcard listener, which holds the port in both families
	// and so refuses both halves of the pair.
	taken, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("failed to take a port: %v", err)
	}
	defer func() {
		_ = taken.Close()
	}()
	localPort := taken.Addr().(*net.TCPAddr).Port

	f := newLocalForwardFixture(t, models.BindScopeWildcard, localPort, targetIP, targetPort)
	f.reconcile(t)

	state := waitLocalStatus(t, f.m, f.key(), "the local forward to report the port in use", func(state LocalForwardState) bool {
		return state.Status == localStatusError
	})

	if !strings.Contains(state.LastError, ":"+strconv.Itoa(localPort)) {
		t.Fatalf("the forward reports the error %q, want the port in use named", state.LastError)
	}
	if state.OpenReach != "" {
		t.Fatalf("a forward that opened neither half reports open_reach %q, want it empty", state.OpenReach)
	}
	if got := f.server.accepted(); got != 0 {
		t.Fatalf("the Host took %d connections for a forward whose port is in use, want 0", got)
	}
}

// holdIPv4Loopback opens a listener of its own on 127.0.0.1 at port, which is
// another program holding the IPv4 half of a loopback pair. Whatever connects
// to it is answered with "held:" and closed, so a test that reaches it rather
// than the forward can tell.
func holdIPv4Loopback(t *testing.T, port int) {
	t.Helper()

	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("failed to hold 127.0.0.1:%d: %v", port, err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			_, _ = conn.Write([]byte("held:"))
			_ = conn.Close()
		}
	}()
}

// TestALocalForwardFailsWhenOneHalfIsHeld is the IPv4 half of a loopback
// forward held by another program. The forward does not open the IPv6 half
// alone over it, because a client that connected to ::1 would reach that
// program, so it fails as a whole with the held port named and open_reach
// empty.
func TestALocalForwardFailsWhenOneHalfIsHeld(t *testing.T) {
	if !ipv6LoopbackAvailable() {
		t.Skip("::1 cannot be listened on here, so there is no IPv6 half to hold against")
	}

	targetIP, targetPort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)
	holdIPv4Loopback(t, localPort)

	f := newLocalForwardFixture(t, models.BindScopeLoopback, localPort, targetIP, targetPort)
	f.reconcile(t)

	state := waitLocalStatus(t, f.m, f.key(), "the local forward to report the held half", func(state LocalForwardState) bool {
		return state.Status == localStatusError
	})

	if !strings.Contains(state.LastError, ":"+strconv.Itoa(localPort)) {
		t.Fatalf("the forward reports the error %q, want the held port named", state.LastError)
	}
	if state.OpenReach != "" {
		t.Fatalf("a forward that opened neither half reports open_reach %q, want it empty", state.OpenReach)
	}

	// Nothing of this server listens on the IPv6 half: the one listener on the
	// port is the program holding the IPv4 one.
	if ln, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(localPort))); err != nil {
		t.Fatalf("the IPv6 half is still held after the forward failed: %v", err)
	} else {
		_ = ln.Close()
	}
}

// TestALocalForwardRefusedOnItsHostKeyStopsTrying is the refusal of a Host
// that has no approved key, which a local forward gives up on the way a
// tunnel does, leaving the status that says so.
func TestALocalForwardRefusedOnItsHostKeyStopsTrying(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")

	f := newLocalForwardFixture(t, models.BindScopeLoopback, freeDualStackPort(t), targetIP, targetPort)
	f.change(func(hosts []models.Host, _ *[]models.LocalForward) {
		hosts[0].HostKey = ""
	})

	f.reconcile(t)

	waitLocalStatus(t, f.m, f.key(), "the local forward to report the host key", func(state LocalForwardState) bool {
		return state.Status == StatusHostKeyUnapproved
	})

	// The interval is a second, so a forward that kept retrying would have
	// reached the server again by now.
	time.Sleep(1500 * time.Millisecond)

	state, _ := f.m.LocalForwardStatus(f.key())
	if state.Status != StatusHostKeyUnapproved || state.RetryCount != 0 {
		t.Fatalf("the refused forward went on to %+v", state)
	}
}

// TestALocalForwardThatGaveUpOnAChangedKeyCarriesNoReading is a forward that
// stood, whose server came back with another host key. The forward gives up on
// the key, and what its last connection read goes with it: the port is closed
// and nothing reaches the target until the key is answered, so a reading of
// both halves open and the target reached would be about a connection that is
// gone and is not coming back on its own.
func TestALocalForwardThatGaveUpOnAChangedKeyCarriesNoReading(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")

	f := newLocalForwardFixture(t, models.BindScopeLoopback, freeDualStackPort(t), targetIP, targetPort)
	f.reconcile(t)

	waitLocalStatus(t, f.m, f.key(), "the local forward to measure the target", func(state LocalForwardState) bool {
		return isConnected(state) && state.ForwardReach == forwardReachable && state.OpenReach != ""
	})

	f.server.rekey(t)
	f.server.drop()

	state := waitLocalStatus(t, f.m, f.key(), "the local forward to report the changed key",
		func(state LocalForwardState) bool {
			return state.Status == StatusHostKeyMismatch
		})

	if state.ForwardReach != "" || state.OpenReach != "" {
		t.Fatalf("a forward that gave up on its host key reports forward_reach %q and open_reach %q, "+
			"want both empty; the whole state is %+v", state.ForwardReach, state.OpenReach, state)
	}
}

// TestALocalForwardBeingTriedAgainKeepsItsReadings is the other side of that:
// a forward whose Host went down is tried again, and until a connection stands
// it carries what the last one read.
func TestALocalForwardBeingTriedAgainKeepsItsReadings(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")

	f := newLocalForwardFixture(t, models.BindScopeLoopback, freeDualStackPort(t), targetIP, targetPort)
	f.reconcile(t)

	first := waitLocalStatus(t, f.m, f.key(), "the local forward to measure the target",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach == forwardReachable && state.OpenReach != ""
		})

	f.server.shut()

	state := waitLocalStatus(t, f.m, f.key(), "the local forward to fail to connect again",
		func(state LocalForwardState) bool {
			return !isConnected(state) && state.LastError != ""
		})

	if state.Status != localStatusError && state.Status != localStatusReconnecting {
		t.Fatalf("a Host that went down left the forward in %q, want %q or %q",
			state.Status, localStatusError, localStatusReconnecting)
	}
	if state.ForwardReach != forwardReachable || state.OpenReach != first.OpenReach {
		t.Fatalf("a forward being tried again reports forward_reach %q and open_reach %q, "+
			"want %q and %q from its last connection; the whole state is %+v",
			state.ForwardReach, state.OpenReach, forwardReachable, first.OpenReach, state)
	}
}

// TestALocalForwardReconnectsAfterTheHostDropsIt is the SSH connection going
// away under a forward that stands: the forward waits the interval, connects
// again and carries traffic once more.
func TestALocalForwardReconnectsAfterTheHostDropsIt(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)

	f := newLocalForwardFixture(t, models.BindScopeLoopback, localPort, targetIP, targetPort)
	f.reconcile(t)

	first := waitLocalStatus(t, f.m, f.key(), "the local forward to connect", isConnected)

	f.server.drop()

	again := waitLocalStatus(t, f.m, f.key(), "the local forward to connect again", func(state LocalForwardState) bool {
		return state.Status == localStatusConnected && state.LastConnectedAt.After(first.LastConnectedAt)
	})

	if got := exchange(t, openedLoopback(t, again.OpenReach, localPort), "again"); got != "echo:again" {
		t.Fatalf("the answer after reconnecting was %q, want %q", got, "echo:again")
	}
	if handled := f.server.handled.Load(); handled < 2 {
		t.Fatalf("the server saw %d SSH connections, want a second one after the drop", handled)
	}
}

// stopRaceRuns is how many times stopRace starts and stops a forward. Run
// against an attempt that opened the port before looking at whether it was
// stopped, two thousand runs landed on the moment that matters a few times
// each time this was tried.
const stopRaceRuns = 2000

// stopRace starts what start builds on a free port and stops it at a moment
// picked over its first connection, stopRaceRuns times over, and returns in
// how many of them the port was still held after Stop returned. start hands
// back the Stop of what it started.
//
// The moment that matters is a few microseconds wide, between the port being
// opened and the attempt looking at whether it was stopped, so no one run is
// sure to land on it.
func stopRace(t *testing.T, start func(port int) func()) int {
	t.Helper()

	held := 0
	for i := 0; i < stopRaceRuns; i++ {
		port := freeDualStackPort(t)

		stop := start(port)

		time.Sleep(time.Duration(i%30) * 100 * time.Microsecond)
		stop()

		if heldAfterStop(t, port) {
			held++
		}
	}

	return held
}

// stopRaceHost is a Host that points at server, and the client configuration
// that logs in to it, for stopRace.
func stopRaceHost(t *testing.T, server *directSSHServer) (*models.Host, *ssh.ClientConfig) {
	t.Helper()

	serverHost, serverPort, err := net.SplitHostPort(server.addr)
	if err != nil {
		t.Fatalf("failed to split %s: %v", server.addr, err)
	}
	sshPort, err := strconv.Atoi(serverPort)
	if err != nil {
		t.Fatalf("failed to read the port of %s: %v", server.addr, err)
	}

	return &models.Host{ID: 1, Address: serverHost, Port: sshPort}, &ssh.ClientConfig{
		User:            "tester",
		Auth:            []ssh.AuthMethod{ssh.Password("pass")}, // hook:allow
		HostKeyCallback: ssh.FixedHostKey(server.key),
	}
}

// TestStopLeavesTheLocalPortFreeWhateverTheAttemptWasDoing holds Stop to what
// it says: the local port is free by the time it returns, even where it came
// while a connection attempt was opening the port.
func TestStopLeavesTheLocalPortFreeWhateverTheAttemptWasDoing(t *testing.T) {
	host, config := stopRaceHost(t, startDirectSSHServer(t))

	held := stopRace(t, func(port int) func() {
		f, err := newLocalTunnel(&models.LocalForward{
			Number: 1, HostID: 1, BindScope: models.BindScopeLoopback, LocalPort: port,
			TargetAddress: "127.0.0.1", TargetPort: 9,
		}, host, config, time.Hour, zap.NewNop())
		if err != nil {
			t.Fatalf("failed to build the forward: %v", err)
		}

		go f.Start()

		return f.Stop
	})

	if held != 0 {
		t.Fatalf("the local port was still held after Stop returned in %d of %d runs", held, stopRaceRuns)
	}
}

// dialRefused connects to the local port at address, sends nothing and returns
// how long the forward held the connection before closing it, failing the test
// if anything came back.
func dialRefused(t *testing.T, address string) time.Duration {
	t.Helper()

	conn, err := net.DialTimeout("tcp", address, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the local port %s: %v", address, err)
	}
	defer func() {
		_ = conn.Close()
	}()

	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))

	began := time.Now()
	got, err := io.ReadAll(conn)
	waited := time.Since(began)

	if len(got) != 0 {
		t.Fatalf("a source that is not allowed was answered with %q", got)
	}
	if err != nil && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("the connection of a source that is not allowed ended with %v, want it closed", err)
	}

	return waited
}

// TestALocalForwardClosesASourceThatIsNotAllowed holds the forward on every
// interface to its allowed sources: a client from outside the list is closed
// without the Host being asked for anything, a list that takes the client in
// carries it, and an empty list lets every address in. Each change of the list
// rebuilds the forward, since the list is read where the forward is built.
func TestALocalForwardClosesASourceThatIsNotAllowed(t *testing.T) {
	targetIP, targetPort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)

	f := newLocalForwardFixture(t, models.BindScopeWildcard, localPort, targetIP, targetPort)
	f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
		(*forwards)[0].AllowedSources = "192.0.2.0/24"
	})

	f.reconcile(t)
	state := waitLocalStatus(t, f.m, f.key(), "the local forward to connect and measure the target",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach != forwardReachUnknown
		})

	// The probe is the one dial made so far. A refused client adds none.
	probed := len(f.server.targets())

	if waited := dialRefused(t, openedLoopback(t, state.OpenReach, localPort)); waited >= forwardDialTimeout/2 {
		t.Fatalf("the connection was held for %v before it was closed", waited)
	}
	if dialed := f.server.targets(); len(dialed) != probed {
		t.Fatalf("the Host was asked to dial for a source that is not allowed: %v", dialed)
	}

	for _, allowed := range []string{"198.51.100.0/24, 127.0.0.0/8 ::1", ""} {
		f.change(func(_ []models.Host, forwards *[]models.LocalForward) {
			(*forwards)[0].AllowedSources = allowed
		})

		if result := f.reconcile(t); result != (ReconcileResult{Restarted: 1}) {
			t.Fatalf("changing the allowed sources to %q reported %+v, want one restarted", allowed, result)
		}

		state := waitLocalStatus(t, f.m, f.key(), "the rebuilt local forward to connect", isConnected)

		if got := exchange(t, openedLoopback(t, state.OpenReach, localPort), "ping"); got != "echo:ping" {
			t.Fatalf("with the allowed sources %q the answer through the local port was %q, want %q",
				allowed, got, "echo:ping")
		}
	}
}

// TestTheLocalForwardFingerprintCarriesTheAllowedSources pins the list into
// the fingerprint: two lists are two fingerprints, and the same list is the
// same one.
func TestTheLocalForwardFingerprintCarriesTheAllowedSources(t *testing.T) {
	host := &models.Host{ID: 1, Address: "192.0.2.10", Port: 22, User: "tester"}
	creds := hostCreds{password: "pass"} // hook:allow

	forward := func(allowed string) *models.LocalForward {
		return &models.LocalForward{
			HostID: 1, Number: 1, BindScope: models.BindScopeWildcard, LocalPort: 8080,
			TargetAddress: "198.51.100.20", TargetPort: 80, AllowedSources: allowed,
		}
	}

	open := localForwardFingerprint(host, forward(""), creds, nil)
	listed := localForwardFingerprint(host, forward("192.0.2.0/24"), creds, nil)
	other := localForwardFingerprint(host, forward("198.51.100.0/24"), creds, nil)

	if open == listed || listed == other {
		t.Fatal("a change of the allowed sources left the fingerprint as it was")
	}
	if again := localForwardFingerprint(host, forward("192.0.2.0/24"), creds, nil); again != listed {
		t.Fatal("the same allowed sources gave two fingerprints")
	}
}
