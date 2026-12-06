package tunnel

import (
	"maps"
	"slices"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
)

// TestRequestReconnectIsServedOnce pins the set a pass reads: a Host asked
// for is handed to the next pass, the loop is woken for it, and the pass after
// that is handed nothing.
func TestRequestReconnectIsServedOnce(t *testing.T) {
	m, err := NewManager(newTunnelStubDB(t, nil, nil), zap.NewNop(), nil, 5)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	counts := m.RequestReconnect(4)
	if counts != (ReconnectCounts{}) {
		t.Errorf("a Host with nothing running reports %+v, want zero counts", counts)
	}

	select {
	case <-m.reconcileWake:
	default:
		t.Errorf("the loop was not woken")
	}

	taken := m.takeReconnects()
	if len(taken) != 1 || !taken[4] {
		t.Fatalf("the pass was handed %v, want Host 4", taken)
	}

	if again := m.takeReconnects(); len(again) != 0 {
		t.Errorf("the next pass was handed %v, want nothing", again)
	}
}

// TestReconnectingAJumpHostReconnectsTheHostsReachedThroughIt is Host 1
// reached through Host 2, whose server refuses the channel to Host 1 at first.
// Its tunnel, its local forward and its SOCKS5 proxy fail on that step and wait
// out the ceiling of their retries before trying again. Once the server of
// Host 2 is put right, asking Host 2 to reconnect makes them again at once and
// counts them, since they run over Host 2.
func TestReconnectingAJumpHostReconnectsTheHostsReachedThroughIt(t *testing.T) {
	serviceIP, servicePort := startEchoService(t, "echo:")
	targetIP, targetPort := startEchoService(t, "local:")
	localPort := freeDualStackPort(t)
	socksPort := freeDualStackPort(t)

	f := newJumpFixture(t, func(target, _ *models.Host) {
		target.SocksEnabled = true
		target.SocksPort = socksPort
		target.SocksBindScope = models.BindScopeLoopback
	})
	f.m.SetReconnectMaxInterval(3600)
	f.jump.prohibit.Store(true)
	f.addTunnel(t, serviceIP, servicePort, freeDualStackPort(t))
	f.addLocalForward(t, localPort, targetIP, targetPort)

	result := f.reconcile(t)
	if result.Started != 3 || result.Failed != 0 {
		t.Fatalf("the first pass reported %+v, want three started", result)
	}

	dialFailure := jumpFailure{seq: 1, hostID: 2, reason: JumpReasonDial}

	row := f.waitTunnelRow(t, "the tunnel to fail on the Host passed through", func(row models.Tunnel) bool {
		return row.JumpReason != ""
	})
	assertJumpFailure(t, "the tunnel", row.JumpSeq, row.JumpHostID, row.JumpReason, dialFailure)

	state := waitLocalStatus(t, f.m, LocalForwardKey{HostID: 1, Number: 1},
		"the local forward to fail on the Host passed through",
		func(state LocalForwardState) bool { return state.JumpReason != "" })
	assertJumpFailure(t, "the local forward", state.JumpSeq, state.JumpHostID, state.JumpReason, dialFailure)

	var socks SocksState
	waitFor(t, localTestTimeout, "the SOCKS5 proxy to fail on the Host passed through", func() bool {
		var ok bool
		socks, ok = f.m.SocksStatus(1)
		return ok && socks.JumpReason != ""
	})
	assertJumpFailure(t, "the SOCKS5 proxy", socks.JumpSeq, socks.JumpHostID, socks.JumpReason, dialFailure)

	f.jump.prohibit.Store(false)

	counts := f.m.RequestReconnect(2)
	if want := (ReconnectCounts{Tunnels: 1, LocalForwards: 1, Socks: 1}); counts != want {
		t.Errorf("reconnecting the Host passed through counted %+v, want %+v: what Host 1 runs over it", counts, want)
	}

	result = f.reconcile(t)
	if result.Failed != 0 {
		t.Fatalf("the pass after the reconnect reported %+v, want nothing failed", result)
	}

	row = f.waitTunnelRow(t, "the tunnel to connect again", func(row models.Tunnel) bool {
		return row.Status == statusConnected
	})
	if got := exchange(t, row.Local, "ping"); got != "echo:ping" {
		t.Fatalf("the answer through the tunnel was %q, want %q", got, "echo:ping")
	}

	state = waitLocalStatus(t, f.m, LocalForwardKey{HostID: 1, Number: 1}, "the local forward to connect again",
		isConnected)
	if got := exchange(t, openedLoopback(t, state.OpenReach, localPort), "ping"); got != "local:ping" {
		t.Fatalf("the answer through the local forward was %q, want %q", got, "local:ping")
	}

	waitSocksConnected(t, f.m, 1)
}

// TestReconnectingAHostLeavesTheHostsNotReachedThroughItAlone pins which
// forwards a reconnect of Host 2 counts and drops: those of Host 2, those of a
// Host whose route passes through it at any step, and nothing of a Host
// connected to directly or through another Host.
func TestReconnectingAHostLeavesTheHostsNotReachedThroughItAlone(t *testing.T) {
	m, err := NewManager(newStubDB(t, nil, nil, nil), zap.NewNop(), newTestCipher(t), 1)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}

	through := func(ids ...uint) []sshHop {
		hops := make([]sshHop, 0, len(ids))
		for _, id := range ids {
			hops = append(hops, sshHop{hostID: id})
		}
		return hops
	}

	// Host 2 is asked to reconnect. Host 1 is reached through it, Host 4
	// through Host 5 and then it, Host 3 directly and Host 6 through Host 5
	// alone.
	routes := map[uint][]sshHop{1: through(2), 2: nil, 3: nil, 4: through(5, 2), 6: through(5)}

	for hostID, jumps := range routes {
		tun := registerStoppedTunnel(t, m, hostID, 1)
		tun.jumps = jumps
	}

	for _, hostID := range []uint{1, 3} {
		m.localForwards[LocalForwardKey{HostID: hostID, Number: 1}] = &localTunnel{
			done: make(chan struct{}), jumps: routes[hostID]}
		m.socksProxies[hostID] = &socksTunnel{done: make(chan struct{}), jumps: routes[hostID]}
	}

	counts := m.RequestReconnect(2)
	if want := (ReconnectCounts{Tunnels: 3, LocalForwards: 1, Socks: 1}); counts != want {
		t.Fatalf("RequestReconnect counted %+v, want %+v", counts, want)
	}

	var result ReconcileResult
	m.dropReconnecting(&result, m.newStopWait())
	if result.Failed != 0 {
		t.Fatalf("dropping the forwards reported %d failed, want none", result.Failed)
	}

	running := runningKeys(m)
	if len(running) != 2 || running[tunnelKey(3, 1)] == nil || running[tunnelKey(6, 1)] == nil {
		t.Fatalf("the tunnels left running are %v, want those of Hosts 3 and 6", slices.Sorted(maps.Keys(running)))
	}

	if forwards := m.runningLocalForwardFingerprints(); len(forwards) != 1 {
		t.Fatalf("%d local forwards are left running, want the one of Host 3", len(forwards))
	} else if _, ok := forwards[LocalForwardKey{HostID: 3, Number: 1}]; !ok {
		t.Fatalf("the local forwards left running are %v, want the one of Host 3", forwards)
	}

	if proxies := m.runningSocksFingerprints(); len(proxies) != 1 {
		t.Fatalf("%d SOCKS5 proxies are left running, want the one of Host 3", len(proxies))
	} else if _, ok := proxies[3]; !ok {
		t.Fatalf("the SOCKS5 proxies left running are %v, want the one of Host 3", proxies)
	}
}
