package tunnel

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"gorm.io/gorm"
)

// TestAPassReadsEveryTableAtOneMoment puts a change of another request between
// the read of the Hosts and the reads after it: a Host stored and put on the
// jump route of Host 1 in one transaction, the way an import lands. A pass
// whose Hosts were read before the change and whose jump routes after it finds
// a route naming a Host it does not hold, and refuses the tunnel of Host 1
// until the next pass, although nothing stored was ever wrong.
//
// The pool holds one connection as the process's does. Once the pass reads in
// one transaction, the write queues for that connection until the reads are
// done, so the hook lets the pass go on as soon as the write is either done or
// seen waiting.
func TestAPassReadsEveryTableAtOneMoment(t *testing.T) {
	serviceIP, servicePort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)

	f := newJumpFixture(t, nil)
	f.route(t)
	f.addTunnel(t, serviceIP, servicePort, localPort)
	f.reconcile(t)
	f.waitTunnelRow(t, "the direct tunnel to connect", func(row models.Tunnel) bool {
		return row.Status == statusConnected
	})

	sqlDB, err := f.db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}

	third := startJumpTestServer(t)
	jump := hostAt(t, 3, third)

	var hooked atomic.Bool

	done := make(chan struct{})
	var writeErr error

	err = f.db.Callback().Query().After("gorm:query").Register("test:write_between_reads", func(tx *gorm.DB) {
		if tx.Statement.Table != "hosts" || !hooked.CompareAndSwap(false, true) {
			return
		}

		waitsBefore := sqlDB.Stats().WaitCount

		go func() {
			defer close(done)

			writeErr = f.db.Transaction(func(w *gorm.DB) error {
				err := w.Create(&jump).Error
				if err != nil {
					return err
				}

				return w.Create(&models.HostJump{HostID: 1, Seq: 1, JumpHostID: jump.ID}).Error
			})
		}()

		deadline := time.Now().Add(10 * time.Second)

		for time.Now().Before(deadline) {
			select {
			case <-done:
				return
			default:
			}

			if sqlDB.Stats().WaitCount > waitsBefore {
				return
			}

			time.Sleep(time.Millisecond)
		}

		t.Error("the write between the reads neither landed nor waited for the connection")
	})
	if err != nil {
		t.Fatalf("failed to register the callback: %v", err)
	}

	result := f.reconcile(t)

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the write between the reads did not land after the pass")
	}

	if writeErr != nil {
		t.Fatalf("the write between the reads failed: %v", writeErr)
	}

	if !hooked.Load() {
		t.Fatal("the pass did not read the Hosts through the hook")
	}

	if result.Failed != 0 || result.Started != 0 || result.Stopped != 0 || result.Restarted > 1 {
		t.Fatalf("the pass with the write between its reads reported %+v, "+
			"want the tunnel left alone or restarted through Host 3", result)
	}

	row := f.waitTunnelRow(t, "the tunnel to settle", func(row models.Tunnel) bool {
		return row.Status != localStatusStarting
	})
	if row.Status != statusConnected || row.LastError != "" {
		t.Fatalf("after the pass with the write between its reads the tunnel is %q with %q, want connected",
			row.Status, row.LastError)
	}

	f.reconcile(t)

	f.waitTunnelRow(t, "the tunnel to connect through Host 3", func(row models.Tunnel) bool {
		return row.Status == statusConnected
	})

	if third.handshakes.Load() == 0 {
		t.Fatal("the tunnel never went through Host 3 once its route named it")
	}
}
