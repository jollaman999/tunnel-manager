package tunnel

import (
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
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

// TestTheCountsBeforeAPassReadEveryTableAtOneMoment puts a change of another
// request between the read of the Hosts and the reads after it while the
// counts are taken before any pass has completed: the forward of Host 1 moved
// to Host 2, stored in the same transaction, the way an import lands. One
// forward should run before the change and one after it. Counted from Hosts
// read before the change and forwards read after it, the forward names a Host
// the count does not hold and the count is 0, a number no stored state ever
// had.
//
// The hook lets the count go on once the write is either done or seen waiting,
// for the reason TestAPassReadsEveryTableAtOneMoment gives.
func TestTheCountsBeforeAPassReadEveryTableAtOneMoment(t *testing.T) {
	tests := []struct {
		name  string
		move  func(w *gorm.DB) error
		count func(m *Manager) (int, error)
	}{
		{
			name: "tunnels",
			move: func(w *gorm.DB) error {
				err := w.Where("host_id = ?", 1).Delete(&models.HostServicePort{}).Error
				if err != nil {
					return err
				}

				host := enabledHost(2, true)
				host.Address = "127.0.0.2"

				err = w.Create(&host).Error
				if err != nil {
					return err
				}

				return w.Create(&models.HostServicePort{HostID: 2, SPID: 1, Enabled: true}).Error
			},
			count: (*Manager).DesiredTunnelCount,
		},
		{
			name: "local forwards",
			move: func(w *gorm.DB) error {
				err := w.Where("host_id = ?", 1).Delete(&models.LocalForward{}).Error
				if err != nil {
					return err
				}

				host := enabledHost(2, true)
				host.Address = "127.0.0.2"

				err = w.Create(&host).Error
				if err != nil {
					return err
				}

				return w.Create(&models.LocalForward{HostID: 2, Number: 1, BindScope: models.BindScopeLoopback,
					LocalPort: 18102, TargetAddress: "127.0.0.1", TargetPort: 1, Enabled: true}).Error
			},
			count: (*Manager).DesiredLocalForwardCount,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sqlDB, err := sql.Open("sqlite", t.TempDir()+"/tunnel-manager.db")
			if err != nil {
				t.Fatalf("failed to open the database: %v", err)
			}
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() {
				_ = sqlDB.Close()
			})

			db, err := gorm.Open(sqlite.Dialector{Conn: sqlDB}, &gorm.Config{
				Logger:                 logger.Discard,
				SkipDefaultTransaction: true,
			})
			if err != nil {
				t.Fatalf("failed to open gorm: %v", err)
			}

			err = db.AutoMigrate(&models.Host{}, &models.HostJump{}, &models.ServicePort{},
				&models.HostServicePort{}, &models.LocalForward{}, &models.Tunnel{})
			if err != nil {
				t.Fatalf("failed to migrate: %v", err)
			}

			host := enabledHost(1, true)
			sp := testServicePort(1)

			for _, row := range []any{
				&host,
				&sp,
				&models.HostServicePort{HostID: 1, SPID: 1, Enabled: true},
				&models.LocalForward{HostID: 1, Number: 1, BindScope: models.BindScopeLoopback,
					LocalPort: 18101, TargetAddress: "127.0.0.1", TargetPort: 1, Enabled: true},
			} {
				err = db.Create(row).Error
				if err != nil {
					t.Fatalf("failed to store %T: %v", row, err)
				}
			}

			m, err := NewManager(db, zap.NewNop(), newTestCipher(t), 1)
			if err != nil {
				t.Fatalf("failed to create manager: %v", err)
			}
			t.Cleanup(m.StopAllTunnels)

			var hooked atomic.Bool

			done := make(chan struct{})
			var writeErr error

			err = db.Callback().Query().After("gorm:query").Register("test:write_between_reads", func(tx *gorm.DB) {
				if tx.Statement.Table != "hosts" || !hooked.CompareAndSwap(false, true) {
					return
				}

				waitsBefore := sqlDB.Stats().WaitCount

				go func() {
					defer close(done)

					writeErr = db.Transaction(tt.move)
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

			count, err := tt.count(m)
			if err != nil {
				t.Fatalf("the count returned an error: %v", err)
			}

			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the write between the reads did not land after the count")
			}

			if writeErr != nil {
				t.Fatalf("the write between the reads failed: %v", writeErr)
			}

			if !hooked.Load() {
				t.Fatal("the count did not read the Hosts through the hook")
			}

			if count != 1 {
				t.Fatalf("the count with the write between its reads is %d, want 1, "+
					"which it is both before the write and after it", count)
			}
		})
	}
}
