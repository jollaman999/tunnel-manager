package api

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"gorm.io/gorm"
)

// routeThroughNewHost is the change another request makes while an export
// reads: it stores a Host and puts it on the jump route of an existing one, in
// one transaction, the way an update of the route that names a new Host lands.
func routeThroughNewHost(db *gorm.DB, sealedPassword string, routedID uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		jump := models.Host{
			Address:  "192.0.2.12",
			Port:     22,
			User:     "operator",
			Password: sealedPassword,
			Enabled:  true,
		}

		err := tx.Create(&jump).Error
		if err != nil {
			return err
		}

		return tx.Create(&models.HostJump{HostID: routedID, Seq: 1, JumpHostID: jump.ID}).Error
	})
}

// TestAnExportReadsEveryTableAtOneMoment puts a change of another request
// between the read of the Hosts and the reads after it. A file whose Hosts
// were read before the change and whose jump routes after it names a Host it
// does not hold, and the import refuses it, so a file that was exported
// without complaint would be one that cannot be put back.
//
// The pool holds one connection as the server's does. Once the export reads in
// one transaction, the write queues for that connection until the export is
// done, so the hook lets the export go on as soon as the write is either done
// or seen waiting.
func TestAnExportReadsEveryTableAtOneMoment(t *testing.T) {
	install := newTransferInstall(t)

	sqlDB, err := install.db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}

	sqlDB.SetMaxOpenConns(1)

	withKey, withPassword := twoHosts(t)
	routed := install.registerHost(t, withKey)
	install.registerHost(t, withPassword)

	sealedPassword, err := install.handler.hosts.sealPassword("the password of the jump Host")
	if err != nil {
		t.Fatalf("failed to seal the password: %v", err)
	}

	var hooked atomic.Bool

	done := make(chan struct{})
	var writeErr error

	err = install.db.Callback().Query().After("gorm:query").Register("test:write_between_reads", func(tx *gorm.DB) {
		if tx.Statement.Table != "hosts" || !hooked.CompareAndSwap(false, true) {
			return
		}

		waitsBefore := sqlDB.Stats().WaitCount

		go func() {
			defer close(done)

			writeErr = routeThroughNewHost(install.db, sealedPassword, routed.ID)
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

	file := install.exportTunnels(t, testExportPassword)

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the write between the reads did not land after the export")
	}

	if writeErr != nil {
		t.Fatalf("the write between the reads failed: %v", writeErr)
	}

	if !hooked.Load() {
		t.Fatal("the export did not read the Hosts through the hook")
	}

	stored := install.count(t, &models.Host{})
	if stored != 3 {
		t.Fatalf("%d Hosts are stored after the write, want 3", stored)
	}

	other := newTransferInstall(t)

	rec := other.importTunnels(t, file, testExportPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("the import of the exported file answered %d: %s", rec.Code, rec.Body.String())
	}

	hosts := other.count(t, &models.Host{})
	routes := other.count(t, &models.HostJump{})

	if (hosts != 2 || routes != 0) && (hosts != 3 || routes != 1) {
		t.Fatalf("the imported file holds %d Hosts and %d jumps, want the change left out (2 and 0) or taken whole (3 and 1)",
			hosts, routes)
	}
}
