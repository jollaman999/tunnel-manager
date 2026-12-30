package tunnel

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// storeTunnelPort stores a service port that opens localPort on the Host and
// its assignment to the target Host.
func (f *jumpFixture) storeTunnelPort(t *testing.T, id uint, localPort int) {
	t.Helper()

	err := f.db.Create(&models.ServicePort{ID: id, ServiceAddress: "127.0.0.1", ServicePort: int(id),
		LocalPort: localPort}).Error
	if err != nil {
		t.Fatalf("failed to store service port %d: %v", id, err)
	}

	err = f.db.Create(&models.HostServicePort{HostID: 1, SPID: id, BindScope: models.BindScopeLoopback,
		Enabled: true}).Error
	if err != nil {
		t.Fatalf("failed to store the assignment of service port %d: %v", id, err)
	}
}

// dropTunnelPort takes a service port and its assignment away.
func (f *jumpFixture) dropTunnelPort(t *testing.T, id uint) {
	t.Helper()

	err := f.db.Where("sp_id = ?", id).Delete(&models.HostServicePort{}).Error
	if err != nil {
		t.Fatalf("failed to take the assignment of service port %d away: %v", id, err)
	}

	err = f.db.Where("id = ?", id).Delete(&models.ServicePort{}).Error
	if err != nil {
		t.Fatalf("failed to take service port %d away: %v", id, err)
	}
}

// waitConnected waits until count tunnels are connected with both addresses of
// their pair open.
func (f *jumpFixture) waitConnected(t *testing.T, count int64) {
	t.Helper()

	waitFor(t, localTestTimeout, "every tunnel to connect with both addresses", func() bool {
		var connected int64
		err := f.db.Model(&models.Tunnel{}).Where("status = ? AND open_reach = ?", "connected", openReachBoth).
			Count(&connected).Error

		return err == nil && connected == count
	})
}

// TestATunnelIsStartedOnThePortAnotherLetsGoOfInThePass is a pass that finds a
// port of the Host wanted by another tunnel than the one that holds it. The
// Host takes a while over each port it closes, as one with many of them does,
// so a tunnel started before the other has let go is refused the port. No
// request may be refused: the tunnel would be back only after its retry, and
// one refused a single address of the pair stays open to half its scope.
func TestATunnelIsStartedOnThePortAnotherLetsGoOfInThePass(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, f *jumpFixture, first int, second int)
		want   ReconcileResult
	}{
		{"put back under other ids", func(t *testing.T, f *jumpFixture, first int, second int) {
			f.dropTunnelPort(t, 1)
			f.dropTunnelPort(t, 2)
			f.storeTunnelPort(t, 3, first)
			f.storeTunnelPort(t, 4, second)
		}, ReconcileResult{Started: 2, Stopped: 2}},
		{"moved to the port of one taken away", func(t *testing.T, f *jumpFixture, first int, second int) {
			f.dropTunnelPort(t, 2)
			f.storeTunnelPort(t, 3, freeDualStackPort(t))

			err := f.db.Model(&models.ServicePort{}).Where("id = ?", 1).Update("local_port", second).Error
			if err != nil {
				t.Fatalf("failed to move the service port: %v", err)
			}
		}, ReconcileResult{Started: 1, Restarted: 1, Stopped: 1}},
		{"added on the port of one that moved", func(t *testing.T, f *jumpFixture, first int, second int) {
			err := f.db.Model(&models.ServicePort{}).Where("id = ?", 1).
				Update("local_port", freeDualStackPort(t)).Error
			if err != nil {
				t.Fatalf("failed to move the service port: %v", err)
			}

			f.storeTunnelPort(t, 3, first)
		}, ReconcileResult{Started: 1, Restarted: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newJumpFixture(t, nil)
			f.route(t)

			first, second := freeDualStackPort(t), freeDualStackPort(t)
			f.storeTunnelPort(t, 1, first)
			f.storeTunnelPort(t, 2, second)

			f.reconcile(t)
			f.waitConnected(t, 2)

			var refused atomic.Int64
			f.target.onForward(func(int64, string) func(bool) {
				return func(opened bool) {
					if !opened {
						refused.Add(1)
					}
				}
			})
			f.target.cancelDelay.Store(int64(200 * time.Millisecond))

			tc.change(t, f, first, second)

			result, err := f.m.Reconcile()
			if err != nil {
				t.Fatalf("Reconcile returned an error: %v", err)
			}
			if result != tc.want {
				t.Errorf("the pass reported %+v, want %+v", result, tc.want)
			}

			var wanted int64
			err = f.db.Model(&models.ServicePort{}).Count(&wanted).Error
			if err != nil {
				t.Fatalf("failed to count the service ports: %v", err)
			}

			f.waitConnected(t, wanted)

			if n := refused.Load(); n != 0 {
				t.Errorf("the Host refused %d requests for a port another tunnel of the pass still held", n)
			}
		})
	}
}

// TestAStartOnAnotherServerDoesNotWaitForTheStops is a pass that stops the
// tunnel of a Host that answers no cancel, which holds the stop up to its
// limit, and starts one on another Host. Nothing the first gives back is
// wanted by the second, so it is up long before the stop has ended.
func TestAStartOnAnotherServerDoesNotWaitForTheStops(t *testing.T) {
	f := newJumpFixture(t, nil)
	f.route(t)
	f.storeTunnelPort(t, 1, freeDualStackPort(t))

	f.reconcile(t)
	f.waitConnected(t, 1)

	f.target.ignoreCancels.Store(true)
	f.dropTunnelPort(t, 1)

	other := startJumpTestServer(t)
	host := hostAt(t, 50, other)

	err := f.db.Create(&host).Error
	if err != nil {
		t.Fatalf("failed to store the other Host: %v", err)
	}

	err = f.db.Create(&models.ServicePort{ID: 5, ServiceAddress: "127.0.0.1", ServicePort: 5,
		LocalPort: freeDualStackPort(t)}).Error
	if err != nil {
		t.Fatalf("failed to store the service port: %v", err)
	}

	err = f.db.Create(&models.HostServicePort{HostID: 50, SPID: 5, BindScope: models.BindScopeLoopback,
		Enabled: true}).Error
	if err != nil {
		t.Fatalf("failed to store the assignment: %v", err)
	}

	passed := make(chan struct{})
	go func() {
		defer close(passed)

		_, _ = f.m.Reconcile()
	}()
	t.Cleanup(func() { <-passed })

	waitFor(t, 3*time.Second, "the tunnel of the other Host to connect", func() bool {
		return other.handshakes.Load() > 0
	})

	select {
	case <-passed:
		t.Fatal("the pass did not wait for the Host that answers no cancel, so the test shows nothing")
	default:
	}
}
