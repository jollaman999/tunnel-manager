package tunnel

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// TestPassDeletesTheRowAStopCouldNotDelete covers a tunnel that is no longer
// wanted and whose stop could not delete its row. The tunnel is out of
// m.tunnels by then, so the row would go on reading as a connected tunnel
// until the process starts over. The next pass deletes it.
func TestPassDeletesTheRowAStopCouldNotDelete(t *testing.T) {
	serviceIP, servicePort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)

	f := newJumpFixture(t, nil)
	f.route(t)
	f.addTunnel(t, serviceIP, servicePort, localPort)
	f.reconcile(t)
	f.waitTunnelRow(t, "the tunnel to connect", func(row models.Tunnel) bool { return row.Status == statusConnected })

	var failDelete atomic.Bool
	failDelete.Store(true)
	err := f.db.Callback().Delete().Before("gorm:delete").Register("test:fail_tunnel_delete", func(tx *gorm.DB) {
		if tx.Statement.Table == "tunnels" && failDelete.CompareAndSwap(true, false) {
			_ = tx.AddError(errors.New("disk I/O error"))
		}
	})
	if err != nil {
		t.Fatalf("failed to register the delete callback: %v", err)
	}

	err = f.db.Where("host_id = ? AND sp_id = ?", 1, 1).Delete(&models.HostServicePort{}).Error
	if err != nil {
		t.Fatalf("failed to remove the assignment: %v", err)
	}

	first := f.reconcile(t)
	if first.Failed != 1 || first.Stopped != 0 {
		t.Fatalf("the pass whose delete failed returned %+v, want one failure and nothing stopped", first)
	}
	if running := runningKeys(f.m); len(running) != 0 {
		t.Fatalf("%d tunnels still run after the pass that stopped the only one", len(running))
	}
	if rows := tunnelRows(t, f.db); len(rows) != 1 {
		t.Fatalf("%d rows after the delete failed, want the one it could not delete", len(rows))
	}

	for pass := 2; pass <= 3; pass++ {
		result := f.reconcile(t)
		if result.Failed != 0 {
			t.Fatalf("pass %d returned %+v, want no failure", pass, result)
		}

		rows := tunnelRows(t, f.db)
		if len(rows) != 0 {
			t.Fatalf("after pass %d the row of the stopped tunnel is still there with status %q", pass, rows[0].Status)
		}
	}
}

// TestLeftRowIsNotDeletedUnderARunningTunnel covers a key a tunnel was started
// under again after its stop left the row. The running tunnel took the row
// over, and the row is its own now.
func TestLeftRowIsNotDeletedUnderARunningTunnel(t *testing.T) {
	m, db, host, sp := newLeftRowManager(t)

	err := m.StartTunnel(host, sp, models.BindScopeWildcard, nil)
	if err != nil {
		t.Fatalf("StartTunnel returned an error: %v", err)
	}

	leaveRow(m, host.ID, sp.ID)

	var result ReconcileResult
	m.deleteLeftTunnelRows(&result)

	if result.Failed != 0 {
		t.Fatalf("deleting the left rows returned %+v, want no failure", result)
	}
	if rows := tunnelRows(t, db); len(rows) != 1 {
		t.Fatalf("%d rows under a running tunnel, want its own", len(rows))
	}
	if left := rowsLeftCount(m); left != 0 {
		t.Fatalf("%d rows are still to be deleted, want none: the one left belongs to the running tunnel", left)
	}
}

// TestStartWaitsForTheDeleteOfALeftRow covers a start under a key whose left
// row is being deleted. The start waits for the delete and then makes its own
// row, rather than making it first and having the delete take it.
func TestStartWaitsForTheDeleteOfALeftRow(t *testing.T) {
	m, db, host, sp := newLeftRowManager(t)

	err := db.Create(&models.Tunnel{HostID: host.ID, SPID: sp.ID, Status: statusConnected}).Error
	if err != nil {
		t.Fatalf("failed to store the left row: %v", err)
	}
	leaveRow(m, host.ID, sp.ID)

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	err = db.Callback().Delete().Before("gorm:delete").Register("test:hold_tunnel_delete", func(tx *gorm.DB) {
		once.Do(func() {
			close(entered)
			<-release
		})
	})
	if err != nil {
		t.Fatalf("failed to register the delete callback: %v", err)
	}

	deleted := make(chan ReconcileResult, 1)
	go func() {
		var result ReconcileResult
		m.deleteLeftTunnelRows(&result)
		deleted <- result
	}()

	<-entered

	started := make(chan error, 1)
	go func() {
		started <- m.StartTunnel(host, sp, models.BindScopeWildcard, nil)
	}()

	select {
	case err := <-started:
		close(release)
		t.Fatalf("StartTunnel returned (%v) while the left row under its key was still being deleted", err)
	case <-time.After(200 * time.Millisecond):
	}

	close(release)

	if result := <-deleted; result.Failed != 0 {
		t.Fatalf("deleting the left rows returned %+v, want no failure", result)
	}
	if err := <-started; err != nil {
		t.Fatalf("StartTunnel returned an error: %v", err)
	}

	rows := tunnelRows(t, db)
	if len(rows) != 1 {
		t.Fatalf("%d rows under the tunnel started, want the one it made", len(rows))
	}
	if rows[0].Status == statusConnected {
		t.Fatalf("the tunnel started took over the left row with status %q", rows[0].Status)
	}
}

// TestLeftRowDeleteRacingAStartKeepsTheRow runs the delete of a left row and a
// start under the same key at the same time. Whichever goes first, the tunnel
// started has a row.
func TestLeftRowDeleteRacingAStartKeepsTheRow(t *testing.T) {
	m, db, host, sp := newLeftRowManager(t)

	for i := 0; i < 20; i++ {
		err := db.Create(&models.Tunnel{HostID: host.ID, SPID: sp.ID, Status: statusConnected}).Error
		if err != nil {
			t.Fatalf("round %d: failed to store the left row: %v", i, err)
		}
		leaveRow(m, host.ID, sp.ID)

		var wg sync.WaitGroup
		var startErr error
		var result ReconcileResult

		wg.Add(2)
		go func() {
			defer wg.Done()
			startErr = m.StartTunnel(host, sp, models.BindScopeWildcard, nil)
		}()
		go func() {
			defer wg.Done()
			m.deleteLeftTunnelRows(&result)
		}()
		wg.Wait()

		if startErr != nil {
			t.Fatalf("round %d: StartTunnel returned an error: %v", i, startErr)
		}
		if result.Failed != 0 {
			t.Fatalf("round %d: deleting the left rows returned %+v, want no failure", i, result)
		}
		if !m.tunnelRegistered(tunnelKey(host.ID, sp.ID)) {
			t.Fatalf("round %d: the tunnel started is not registered", i)
		}
		if rows := tunnelRows(t, db); len(rows) != 1 {
			t.Fatalf("round %d: %d rows under the tunnel started, want one", i, len(rows))
		}

		err = m.StopTunnel(host.ID, sp.ID)
		if err != nil {
			t.Fatalf("round %d: StopTunnel returned an error: %v", i, err)
		}

		// A start that went first took the row over, and a later pass finds
		// the key free and deletes nothing, since the stop deleted the row.
		m.deleteLeftTunnelRows(&result)
		if left := rowsLeftCount(m); left != 0 {
			t.Fatalf("round %d: %d rows are still to be deleted after the stop", i, left)
		}
		if rows := tunnelRows(t, db); len(rows) != 0 {
			t.Fatalf("round %d: %d rows after the stop, want none", i, len(rows))
		}
	}
}

// newLeftRowManager returns a manager over a database holding only the tunnel
// rows, with a Host whose port refuses, so a tunnel started makes its row and
// no connection.
func newLeftRowManager(t *testing.T) (*Manager, *gorm.DB, *models.Host, *models.ServicePort) {
	t.Helper()

	db := newSingleConnDB(t)
	cipher := newTestCipher(t)

	m, err := NewManager(db, zap.NewNop(), cipher, 1)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}
	t.Cleanup(m.StopAllTunnels)

	host := sealedHost(t, cipher, "", "", "pass")
	host.Port = 1
	sp := testServicePort(2)

	return m, db, host, &sp
}

// leaveRow records the row of the tunnel as one its stop could not delete,
// which is what stopTaken does when Stop fails.
func leaveRow(m *Manager, hostID, spID uint) {
	m.mu.Lock()
	m.rowsLeft[tunnelKey(hostID, spID)] = tunnelRef{hostID: hostID, spID: spID}
	m.mu.Unlock()
}

func rowsLeftCount(m *Manager) int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return len(m.rowsLeft)
}

func tunnelRows(t *testing.T, db *gorm.DB) []models.Tunnel {
	t.Helper()

	var rows []models.Tunnel
	err := db.Find(&rows).Error
	if err != nil {
		t.Fatalf("failed to read the tunnel rows: %v", err)
	}

	return rows
}
