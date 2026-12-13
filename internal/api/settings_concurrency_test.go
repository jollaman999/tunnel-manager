package api

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/settings"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// TestUpdateSettingsKeepsBothOfTwoSavesThatMeet covers two saves of different
// settings that arrive at once, the screen saving one card while a client with
// a token saves another. The row is written whole, so a save that read the set
// before the other one committed would write the other setting back to what
// it was, and both saves would still answer that they stored what they were
// sent.
//
// The pool is held to one connection, as database.NewDatabase holds it. The
// two requests are run many times over because which of them reads first is
// left to the scheduler: a save that reads outside its transaction loses the
// other one on some rounds and not on others.
func TestUpdateSettingsKeepsBothOfTwoSavesThatMeet(t *testing.T) {
	db := newSettingsDB(t)

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	h, _, _, _ := newSettingsHandler(t, db)

	for round := 1; round <= 50; round++ {
		monitoring := 10 + round
		reconcile := 100 + round

		var wg sync.WaitGroup

		codes := make([]int, 2)
		bodies := []string{
			fmt.Sprintf(`{"monitoring_interval_sec":%d}`, monitoring),
			fmt.Sprintf(`{"reconcile_interval_sec":%d}`, reconcile),
		}

		for i, body := range bodies {
			wg.Add(1)

			go func() {
				defer wg.Done()

				codes[i] = settingsRequest(t, h, body).Code
			}()
		}

		wg.Wait()

		for i, code := range codes {
			if code != http.StatusOK {
				t.Fatalf("round %d: the save of %s answered %d", round, bodies[i], code)
			}
		}

		stored, err := settings.Load(db)
		if err != nil {
			t.Fatalf("failed to read the settings: %v", err)
		}

		if stored.MonitoringIntervalSec != monitoring || stored.ReconcileIntervalSec != reconcile {
			t.Fatalf("round %d: stored monitoring %d and reconcile %d, want %d and %d: one save put back what the other stored",
				round, stored.MonitoringIntervalSec, stored.ReconcileIntervalSec, monitoring, reconcile)
		}
	}
}

// TestUpdateSettingsPutsALevelInPlaceInTheOrderItCommitted holds a save that
// has committed at the point before its level is put into place, which is
// where a second save that lands leaves the first one running last. The
// first save leaves the log saying less, so it carries the password of the
// account and writes the line that says so between its commit and the level;
// the line is where it is held. The second save says more again, and is let go
// while the first one is held.
//
// The first save is held until the second has answered, or for long enough
// that a second save that cannot answer while the first is held is plainly
// waiting on it.
func TestUpdateSettingsPutsALevelInPlaceInTheOrderItCommitted(t *testing.T) {
	db := protectionSettingsDB(t)

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	h, level, _, _ := newSettingsHandler(t, db)
	gormLevel := &lockedGormLevel{}
	h.gormLevel = gormLevel

	storeSettings(t, db, h, func(s *settings.Settings) { s.LoggingLevel = "debug" })
	level.SetLevel(zapcore.DebugLevel)

	held := make(chan struct{})
	secondDone := make(chan struct{})

	var once sync.Once

	h.logger = h.logger.WithOptions(zap.Hooks(func(entry zapcore.Entry) error {
		if !strings.HasPrefix(entry.Message, "settings that leave this installation less protected were stored") {
			return nil
		}

		once.Do(func() {
			close(held)

			select {
			case <-secondDone:
			case <-time.After(2 * time.Second):
			}
		})

		return nil
	}))

	firstCode := make(chan int, 1)

	go func() {
		body := carryingAccountPassword(t, `{"logging_level":"error"}`, testPassword)
		firstCode <- protectedSave(t, h, body).Code
	}()

	select {
	case <-held:
	case <-time.After(30 * time.Second):
		t.Fatal("the first save never reached the line it writes after its commit")
	}

	secondCode := make(chan int, 1)

	go func() {
		defer close(secondDone)

		secondCode <- settingsRequest(t, h, `{"logging_level":"warn"}`).Code
	}()

	if code := <-firstCode; code != http.StatusOK {
		t.Fatalf("the save of error answered %d", code)
	}

	if code := <-secondCode; code != http.StatusOK {
		t.Fatalf("the save of warn answered %d", code)
	}

	stored, err := settings.Load(db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	if stored.LoggingLevel != "warn" {
		t.Fatalf("stored %s, want warn: the save that went second did not commit second", stored.LoggingLevel)
	}

	if level.Level().String() != stored.LoggingLevel || gormLevel.last() != stored.LoggingLevel {
		t.Errorf("the loggers run at %s and gorm at %s, while %s is stored: the save that committed first put its level in place last",
			level.Level(), gormLevel.last(), stored.LoggingLevel)
	}
}

// lockedGormLevel is recordedGormLevel for saves that run at once. It is held
// apart because two saves can reach it from two goroutines, and the test reads
// it from a third.
type lockedGormLevel struct {
	mu    sync.Mutex
	level string
}

func (r *lockedGormLevel) Set(level string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.level = level
}

func (r *lockedGormLevel) last() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.level
}

// TestImportAndSavePutTheSSHConnectionsInPlaceInTheOrderTheyCommitted holds a
// settings import that has committed at the point it hands the SSH connections
// of a forward to the running forwards, which is where a save of the Settings
// screen that lands leaves the import putting its number in place last. The
// import stores 2 and the save stores 3 after it. A read leaves this setting
// out of pending_restart, so forwards running on 2 while 3 is stored would be
// reported by nothing.
//
// The import is held until the save has answered, or for long enough that a
// save that cannot answer while the import is held is plainly waiting on it.
func TestImportAndSavePutTheSSHConnectionsInPlaceInTheOrderTheyCommitted(t *testing.T) {
	source := newTransferInstall(t)

	exported, err := settings.Load(source.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	exported.ForwardMaxSSHConnections = 2

	err = settings.Save(source.db, exported, source.cipher)
	if err != nil {
		t.Fatalf("failed to store the settings: %v", err)
	}

	file := source.exportSettings(t, testExportPassword)

	target := newTransferInstall(t)

	sqlDB, err := target.db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	running := &forwardSSHConnections{}

	screen, _, _, _ := newSettingsHandler(t, target.db)
	screen.forwardSSHConnections = running.set
	target.handler = NewTransferHandler(target.handler.hosts, target.handler.version, target.handler.databaseFile, screen)

	held := make(chan struct{})
	saveDone := make(chan struct{})
	target.handler.hosts.manager = &heldSSHConnections{
		transferWakes: target.manager,
		running:       running,
		held:          held,
		release:       saveDone,
	}

	importCode := make(chan int, 1)

	go func() {
		importCode <- target.call(t, target.handler.ImportSettings,
			`{"password":`+jsonString(t, testExportPassword)+`,"file":`+jsonString(t, file)+`}`).Code // hook:allow
	}()

	select {
	case <-held:
	case <-time.After(30 * time.Second):
		t.Fatal("the import never handed the SSH connections to the running forwards")
	}

	saveCode := make(chan int, 1)

	go func() {
		defer close(saveDone)

		saveCode <- settingsRequest(t, screen, `{"forward_max_ssh_connections":3}`).Code
	}()

	if code := <-importCode; code != http.StatusOK {
		t.Fatalf("the import answered %d", code)
	}

	if code := <-saveCode; code != http.StatusOK {
		t.Fatalf("the save of 3 answered %d", code)
	}

	stored, err := settings.Load(target.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	if stored.ForwardMaxSSHConnections != 3 {
		t.Fatalf("stored %d SSH connections, want 3: the save that went second did not commit second",
			stored.ForwardMaxSSHConnections)
	}

	if got := running.last(); got != stored.ForwardMaxSSHConnections {
		t.Errorf("the forwards run on %d SSH connections while %d is stored: the import that committed first put its number in place last",
			got, stored.ForwardMaxSSHConnections)
	}
}

// forwardSSHConnections is the number the running forwards were last handed,
// by an import and a save alike. It is locked because the two hand it from
// goroutines of their own, and the test reads it from a third.
type forwardSSHConnections struct {
	mu sync.Mutex
	n  int
}

func (f *forwardSSHConnections) set(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.n = n
}

func (f *forwardSSHConnections) last() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.n
}

// heldSSHConnections is the manager of an import that is held as it hands the
// SSH connections on: the first hand-off says so on held and waits for release,
// or for two seconds, before the number reaches running.
type heldSSHConnections struct {
	*transferWakes
	running *forwardSSHConnections
	held    chan struct{}
	release chan struct{}
	once    sync.Once
}

func (m *heldSSHConnections) SetForwardSSHConnections(n int) {
	m.once.Do(func() {
		close(m.held)

		select {
		case <-m.release:
		case <-time.After(2 * time.Second):
		}
	})

	m.running.set(n)
}

// TestImportAndSavePutALevelInPlaceInTheOrderTheyCommitted holds a settings
// import that has committed at the point before its level is put into place,
// which is where a save of the Settings screen that lands leaves the import
// putting its level in place last. The import leaves the log saying less, so it
// carries the password of the account and writes the line that says so between
// its commit and the level; the line is where it is held. The save says more
// again, and is let go while the import is held. A read leaves the level out of
// pending_restart, so loggers running on error while warn is stored would be
// reported by nothing.
//
// The import is held until the save has answered, or for long enough that a
// save that cannot answer while the import is held is plainly waiting on it.
func TestImportAndSavePutALevelInPlaceInTheOrderTheyCommitted(t *testing.T) {
	source := newTransferInstall(t)

	exported, err := settings.Load(source.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	exported.LoggingLevel = "error"

	err = settings.Save(source.db, exported, source.cipher)
	if err != nil {
		t.Fatalf("failed to store the settings: %v", err)
	}

	file := source.exportSettings(t, testExportPassword)

	target := newTransferInstall(t)

	sqlDB, err := target.db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	stored, err := settings.Load(target.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	stored.LoggingLevel = "debug"

	err = settings.Save(target.db, stored, target.cipher)
	if err != nil {
		t.Fatalf("failed to store the settings: %v", err)
	}

	screen, level, _, _ := newSettingsHandler(t, target.db)
	gormLevel := &lockedGormLevel{}
	screen.gormLevel = gormLevel
	level.SetLevel(zapcore.DebugLevel)

	hosts := *target.handler.hosts
	target.handler = NewTransferHandler(&hosts, target.handler.version, target.handler.databaseFile, screen)

	held := make(chan struct{})
	saveDone := make(chan struct{})

	var once sync.Once

	hosts.logger = hosts.logger.WithOptions(zap.Hooks(func(entry zapcore.Entry) error {
		if !strings.HasPrefix(entry.Message, "settings that leave this installation less protected were imported") {
			return nil
		}

		once.Do(func() {
			close(held)

			select {
			case <-saveDone:
			case <-time.After(2 * time.Second):
			}
		})

		return nil
	}))

	importCode := make(chan int, 1)

	go func() {
		body := carryingAccountPassword(t,
			`{"password":`+jsonString(t, testExportPassword)+`,"file":`+jsonString(t, file)+`}`, testPassword) // hook:allow
		importCode <- target.call(t, target.handler.ImportSettings, body).Code
	}()

	select {
	case <-held:
	case <-time.After(30 * time.Second):
		t.Fatal("the import never reached the line it writes after its commit")
	}

	saveCode := make(chan int, 1)

	go func() {
		defer close(saveDone)

		saveCode <- settingsRequest(t, screen, `{"logging_level":"warn"}`).Code
	}()

	if code := <-importCode; code != http.StatusOK {
		t.Fatalf("the import answered %d", code)
	}

	if code := <-saveCode; code != http.StatusOK {
		t.Fatalf("the save of warn answered %d", code)
	}

	after, err := settings.Load(target.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	if after.LoggingLevel != "warn" {
		t.Fatalf("stored %s, want warn: the save that went second did not commit second", after.LoggingLevel)
	}

	if level.Level().String() != after.LoggingLevel || gormLevel.last() != after.LoggingLevel {
		t.Errorf("the loggers run at %s and gorm at %s, while %s is stored: the import that committed first put its level in place last",
			level.Level(), gormLevel.last(), after.LoggingLevel)
	}
}
