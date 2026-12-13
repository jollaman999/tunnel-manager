package tunnel

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// stopBehindAHeldStart runs one pass of a loop whose context is cancelled
// while the pass is reading the key of the first thing it starts, and then
// stops every tunnel, the way the shutdown and the uninstall do once their
// wait for the loop has run out. The read is let go only after that, so what
// the pass does from there on happens behind StopAllTunnels. The read is
// refused once it is let go (holdKeyReads).
func stopBehindAHeldStart(t *testing.T, m *Manager) ReconcileResult {
	t.Helper()

	arrived, release := holdKeyReads(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var result ReconcileResult
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		result, _ = m.reconcile(ctx)
	}()

	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass did not read the key of the Host")
	}

	cancel()
	m.StopAllTunnels()
	close(release)

	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass did not return once its key read was let go")
	}

	return result
}

// latePassFixture is a manager with one Host that carries a private key, and
// the local forwards and the proxy a test asks for.
type latePassFixture struct {
	m    *Manager
	logs *observer.ObservedLogs
}

// newLatePassFixture builds a latePassFixture. A Host with a password points
// at a direct-tcpip server and is connected to with the password once its key
// is refused, so what is started connects and listens. One without has
// nothing to connect with once the key is refused, so every start of it fails.
func newLatePassFixture(t *testing.T, withPassword bool, forwards int, socks bool) *latePassFixture {
	t.Helper()

	cipher := newTestCipher(t)
	keyPEM, _ := testPrivateKey(t, "")
	sealedKey, err := cipher.Encrypt(keyPEM)
	if err != nil {
		t.Fatalf("failed to encrypt the key: %v", err)
	}

	host := models.Host{ID: 1, Address: "127.0.0.1", Port: 1, User: "tester", PrivateKey: sealedKey, Enabled: true}
	if withPassword {
		server := startDirectSSHServer(t)

		serverHost, serverPort, err := net.SplitHostPort(server.addr)
		if err != nil {
			t.Fatalf("failed to split %s: %v", server.addr, err)
		}
		port, err := strconv.Atoi(serverPort)
		if err != nil {
			t.Fatalf("failed to read the port of %s: %v", server.addr, err)
		}

		host.Address, host.Port = serverHost, port
		host.Password = "pass" // hook:allow
		host.HostKey = MarshalHostKey(server.key)
	}
	if socks {
		host.SocksEnabled, host.SocksPort, host.SocksBindScope = true, freeDualStackPort(t), models.BindScopeLoopback
	}

	_, target := startEchoService(t, "late:")

	var mu sync.Mutex
	hosts := []models.Host{host}
	var lfs []models.LocalForward
	for i := 0; i < forwards; i++ {
		lfs = append(lfs, models.LocalForward{Number: uint(7 + i), HostID: 1, BindScope: models.BindScopeLoopback,
			LocalPort: freeDualStackPort(t), TargetAddress: "127.0.0.1", TargetPort: target, Enabled: true})
	}

	core, logs := observer.New(zapcore.DebugLevel)

	m, err := NewManager(newLocalForwardStubDB(t, &mu, &hosts, &lfs), zap.New(core), cipher, 1)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}
	t.Cleanup(m.StopAllTunnels)

	return &latePassFixture{m: m, logs: logs}
}

// requireNothingLeft fails the test when a local forward or a proxy is
// registered on m. What was left is waited for to connect, so the symptom
// reported is a port still listening after the stop, not only an entry in a
// map.
func requireNothingLeft(t *testing.T, m *Manager) {
	t.Helper()

	leftForwards := m.runningLocalForwardFingerprints()
	leftProxies := m.runningSocksFingerprints()
	if len(leftForwards) == 0 && len(leftProxies) == 0 {
		return
	}

	listening := 0
	for key := range leftForwards {
		state := waitLocalStatus(t, m, key, "a forward left after the stop to connect", isConnected)
		if state.Status == localStatusConnected {
			listening++
		}
	}
	for id := range leftProxies {
		waitSocksConnected(t, m, id)
		listening++
	}

	t.Fatalf("the pass started %d local forwards and %d proxies after every tunnel was stopped, "+
		"%d of them listening; want none", len(leftForwards), len(leftProxies), listening)
}

// startFailures counts the lines logged on a start that failed.
func startFailures(logs *observer.ObservedLogs) int {
	return logs.FilterField(logid.TunnelStartFailed.Field()).Len()
}

// TestAPassCancelledDuringALocalForwardStartLeavesNothingAfterTheStop covers
// a pass that is starting local forwards and a proxy when the loop is stopped
// and every tunnel stopped behind it. Nothing the pass starts from then on is
// in what StopAllTunnels took down, so it would stay open on a process that
// is ending, or on an installation that is being removed.
func TestAPassCancelledDuringALocalForwardStartLeavesNothingAfterTheStop(t *testing.T) {
	f := newLatePassFixture(t, true, 2, true)

	stopBehindAHeldStart(t, f.m)

	requireNothingLeft(t, f.m)
}

// TestAPassCancelledDuringASocksStartLeavesNothingAfterTheStop is the same for
// a Host with a proxy and no local forward, so the start under way when the
// loop is stopped is the one of the proxy.
func TestAPassCancelledDuringASocksStartLeavesNothingAfterTheStop(t *testing.T) {
	f := newLatePassFixture(t, true, 0, true)

	stopBehindAHeldStart(t, f.m)

	requireNothingLeft(t, f.m)
}

// TestAPassCancelledDuringATunnelStartLeavesNothingAfterTheStop is the same
// for a tunnel: the pass asks whether the loop was stopped before each start,
// and the start under way when it is goes on to register the tunnel after
// StopAllTunnels looked.
func TestAPassCancelledDuringATunnelStartLeavesNothingAfterTheStop(t *testing.T) {
	cipher := newTestCipher(t)
	keyPEM, _ := testPrivateKey(t, "")
	sealedKey, err := cipher.Encrypt(keyPEM)
	if err != nil {
		t.Fatalf("failed to encrypt the key: %v", err)
	}

	host := enabledHost(1, true)
	host.PrivateKey = sealedKey
	hosts := []models.Host{host}
	sps := servicePortsOf(2)

	m, err := NewManager(newWritableStubDB(t, hosts, sps), zap.NewNop(), cipher, 1)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}
	t.Cleanup(m.StopAllTunnels)

	stopBehindAHeldStart(t, m)

	if running := runningKeys(m); len(running) != 0 {
		keys := make([]string, 0, len(running))
		for key := range running {
			keys = append(keys, key)
		}
		t.Fatalf("the pass started tunnels %v after every tunnel was stopped, want none", keys)
	}
}

// TestAStartThatFailsAfterTheLoopIsStoppedIsStillReported covers a start under
// way when the loop is stopped that then fails for a reason of its own: the
// key of a Host that has nothing else to connect with is refused. The pass
// starts nothing more, but the failure is one, logged and counted the way it
// is when the loop runs on, since it is not the stop that ended the start.
func TestAStartThatFailsAfterTheLoopIsStoppedIsStillReported(t *testing.T) {
	t.Run("tunnel", func(t *testing.T) {
		cipher := newTestCipher(t)
		keyPEM, _ := testPrivateKey(t, "")
		sealedKey, err := cipher.Encrypt(keyPEM)
		if err != nil {
			t.Fatalf("failed to encrypt the key: %v", err)
		}

		host := enabledHost(1, true)
		host.PrivateKey, host.Password = sealedKey, ""
		hosts := []models.Host{host}

		core, logs := observer.New(zapcore.DebugLevel)

		m, err := NewManager(newWritableStubDB(t, hosts, servicePortsOf(2)), zap.New(core), cipher, 1)
		if err != nil {
			t.Fatalf("failed to create manager: %v", err)
		}
		t.Cleanup(m.StopAllTunnels)

		result := stopBehindAHeldStart(t, m)

		if got := startFailures(logs); got != 1 || result.Failed != 1 {
			t.Fatalf("the start that failed after the loop was stopped was logged %d times and counted %d, "+
				"want 1 and 1", got, result.Failed)
		}
	})

	t.Run("local forward", func(t *testing.T) {
		f := newLatePassFixture(t, false, 1, false)

		result := stopBehindAHeldStart(t, f.m)

		if got := startFailures(f.logs); got != 1 || result.Failed != 1 {
			t.Fatalf("the start that failed after the loop was stopped was logged %d times and counted %d, "+
				"want 1 and 1", got, result.Failed)
		}
	})

	t.Run("proxy", func(t *testing.T) {
		f := newLatePassFixture(t, false, 0, true)

		result := stopBehindAHeldStart(t, f.m)

		if got := startFailures(f.logs); got != 1 || result.Failed != 1 {
			t.Fatalf("the start that failed after the loop was stopped was logged %d times and counted %d, "+
				"want 1 and 1", got, result.Failed)
		}
	})
}
