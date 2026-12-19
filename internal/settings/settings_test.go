package settings

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// newDB returns a handle on an empty database file that holds the settings
// table and nothing else. A real file is used rather than a fake driver because
// what is under test is what comes back out of the database after a write.
func newDB(t *testing.T) *gorm.DB {
	t.Helper()

	path := filepath.Join(t.TempDir(), "tunnel-manager.db")

	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{
		Logger: gormlogger.Discard,
	})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	err = db.AutoMigrate(&Settings{})
	if err != nil {
		t.Fatalf("failed to migrate the database: %v", err)
	}

	return db
}

// platformAbsolutePath spells the Unix path p as an absolute path of the
// platform the test runs on. filepath decides what is absolute by the rules of
// that platform, and on Windows a path without a drive is not.
func platformAbsolutePath(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}

	return p
}

// TestDefaultsAreTheValuesTheConfigurationFileRanOn holds every default against
// the value the configuration file fell back to before the settings moved into
// the database. A default that drifted here would change what a deployment runs
// on without anybody asking for it.
//
// Two have been changed on purpose since, and are held to the new value rather
// than the old one: api.https_enabled, because the screens carry a password,
// and logging.file.compress, because what it compresses is a rotated log that
// nothing reads again. A stored setting is not touched either way; this is what
// an installation that has none starts on.
//
// ui.default_language was never in the configuration file, and it is held to
// the empty string: an installation that has said nothing about a language
// leaves every browser reading the screen in the language that browser asks
// for, which is what they all did before the setting existed.
func TestDefaultsAreTheValuesTheConfigurationFileRanOn(t *testing.T) {
	d := Defaults()

	cases := []struct {
		name string
		got  interface{}
		want interface{}
	}{
		{"api.port", d.APIPort, 8888},
		{"api.https_enabled", d.APIHTTPSEnabled, true},
		{"monitoring.interval_sec", d.MonitoringIntervalSec, 5},
		{"monitoring.reconnect_max_interval_sec", d.ReconnectMaxIntervalSec, 60},
		{"reconcile.interval_sec", d.ReconcileIntervalSec, 5},
		{"tunnel.forward_max_ssh_connections", d.ForwardMaxSSHConnections, 4},
		{"security.key_file", d.SecurityKeyFile, "keys/tunnel-manager.key"},
		{"logging.level", d.LoggingLevel, "info"},
		{"logging.format", d.LoggingFormat, "json"},
		{"logging.file.path", d.LoggingFilePath, "logs/tunnel-manager.log"},
		{"logging.file.max_size", d.LoggingFileMaxSize, 100},
		{"logging.file.max_backups", d.LoggingFileMaxBackups, 5},
		{"logging.file.max_age", d.LoggingFileMaxAge, 30},
		{"logging.file.compress", d.LoggingFileCompress, true},
		{"ui.default_language", d.UIDefaultLanguage, ""},
	}

	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}

	if err := d.Validate(); err != nil {
		t.Fatalf("the defaults do not pass the validation: %v", err)
	}
}

// TestLoadStoresTheDefaultsOnAFirstStartup covers the empty database a first
// startup finds. The row is written there and then, so the screen that shows
// the settings has something to read and the next startup reads the same values.
func TestLoadStoresTheDefaultsOnAFirstStartup(t *testing.T) {
	db := newDB(t)

	loaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	defaults := Defaults()
	if *loaded != withUpdatedAtOf(defaults, *loaded) {
		t.Fatalf("the settings that came back are %+v, want the defaults %+v", *loaded, defaults)
	}

	var count int64

	err = db.Model(&Settings{}).Count(&count).Error
	if err != nil {
		t.Fatalf("counting the stored settings: %v", err)
	}
	if count != 1 {
		t.Fatalf("%d settings rows were stored, want 1", count)
	}
}

// withUpdatedAtOf returns s with the timestamp of other, so that two sets can
// be compared over the settings alone.
func withUpdatedAtOf(s Settings, other Settings) Settings {
	s.UpdatedAt = other.UpdatedAt
	return s
}

// TestLoadReturnsWhatWasStored is the second startup: the stored row is read
// and the defaults are not written over it.
func TestLoadReturnsWhatWasStored(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	stored.APIPort = 9999
	stored.LoggingLevel = "debug"

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if again.APIPort != 9999 {
		t.Errorf("api.port = %d, want 9999", again.APIPort)
	}
	if again.LoggingLevel != "debug" {
		t.Errorf("logging.level = %q, want debug", again.LoggingLevel)
	}
}

// TestSaveStoresHTTPSTurnedOff is the half of the column default that is easy
// to lose. The column carries DEFAULT true so that a row written before the
// setting existed reads as HTTPS on, and gorm leaves a field at its zero value
// out of an INSERT when it carries such a default. A save that turned HTTPS off
// and came back on would leave the operator with no way to reach a server whose
// certificate their client refuses.
func TestSaveStoresHTTPSTurnedOff(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !stored.APIHTTPSEnabled {
		t.Fatalf("a first startup stored api.https_enabled as off, want on")
	}

	stored.APIHTTPSEnabled = false

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if again.APIHTTPSEnabled {
		t.Fatalf("api.https_enabled came back on after it was saved off")
	}
}

// TestARowWrittenBeforeTheHTTPSSettingReadsAsHTTPSOn covers the installation
// that is upgraded. Its settings row was written by a version whose table had
// no column for HTTPS, and a column added without a default would read back as
// false and quietly leave that installation serving in the clear.
//
// The row that version wrote is built by dropping the column again, which is
// what the table looked like before the migration added it.
func TestARowWrittenBeforeTheHTTPSSettingReadsAsHTTPSOn(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	err = db.Exec("ALTER TABLE settings DROP COLUMN api_https_enabled").Error
	if err != nil {
		t.Fatalf("dropping the column to build a row from before it existed: %v", err)
	}

	err = db.AutoMigrate(&Settings{})
	if err != nil {
		t.Fatalf("migrating the column back: %v", err)
	}

	upgraded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the migration: %v", err)
	}
	if !upgraded.APIHTTPSEnabled {
		t.Fatalf("a row written before the setting existed reads as HTTPS off, want on")
	}
}

// TestARowWrittenBeforeTheReconnectCeilingReadsAsAMinute covers the
// installation that is upgraded onto the reconnect ceiling. A column added
// without a default would read back as zero, which Validate refuses, and the
// upgraded process would not start.
func TestARowWrittenBeforeTheReconnectCeilingReadsAsAMinute(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	err = db.Exec("ALTER TABLE settings DROP COLUMN reconnect_max_interval_sec").Error
	if err != nil {
		t.Fatalf("dropping the column to build a row from before it existed: %v", err)
	}

	err = db.AutoMigrate(&Settings{})
	if err != nil {
		t.Fatalf("migrating the column back: %v", err)
	}

	upgraded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the migration: %v", err)
	}
	if upgraded.ReconnectMaxIntervalSec != 60 {
		t.Fatalf("a row written before the setting existed reads as %d, want 60",
			upgraded.ReconnectMaxIntervalSec)
	}
}

// TestARowWrittenBeforeTheForwardConnectionsReadsAsFour covers the
// installation that is upgraded onto the SSH connections a forward may hold.
// The column is added with its default, so the row that was there reads back
// as what a fresh installation starts on rather than as a zero Validate
// refuses.
func TestARowWrittenBeforeTheForwardConnectionsReadsAsFour(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	err = db.Exec("ALTER TABLE settings DROP COLUMN forward_max_ssh_connections").Error
	if err != nil {
		t.Fatalf("dropping the column to build a row from before it existed: %v", err)
	}

	err = db.AutoMigrate(&Settings{})
	if err != nil {
		t.Fatalf("migrating the column back: %v", err)
	}

	upgraded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the migration: %v", err)
	}
	if upgraded.ForwardMaxSSHConnections != 4 {
		t.Fatalf("a row written before the setting existed reads as %d, want 4",
			upgraded.ForwardMaxSSHConnections)
	}
}

// TestTheForwardConnectionsTakeTheirBounds stores both ends of what the SSH
// connections of a forward may be, and holds the numbers just past them to
// the rule.
func TestTheForwardConnectionsTakeTheirBounds(t *testing.T) {
	db := newDB(t)

	for _, n := range []int{1, MaxForwardSSHConnections} {
		s := Defaults()
		s.ForwardMaxSSHConnections = n

		err := Save(db, &s, nil)
		if err != nil {
			t.Fatalf("Save refused %d SSH connections per forward: %v", n, err)
		}

		loaded, err := Load(db)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.ForwardMaxSSHConnections != n {
			t.Fatalf("the SSH connections per forward read back as %d, want %d", loaded.ForwardMaxSSHConnections, n)
		}
	}

	for _, n := range []int{0, -1, MaxForwardSSHConnections + 1} {
		s := Defaults()
		s.ForwardMaxSSHConnections = n

		err := s.Validate()
		if !errors.Is(err, ErrForwardSSHConnsInvalid) {
			t.Fatalf("%d SSH connections per forward was answered with %v, want %v", n, err, ErrForwardSSHConnsInvalid)
		}
	}
}

// TestTheReconnectCeilingTakesItsBounds stores both ends of what the ceiling
// is allowed to be. One second is below every monitoring interval but zero,
// which is a ceiling that leaves every wait at the interval, and an hour is the
// longest a Host that came back is left unused.
func TestTheReconnectCeilingTakesItsBounds(t *testing.T) {
	db := newDB(t)

	for _, sec := range []int{1, 3600} {
		s := Defaults()
		s.ReconnectMaxIntervalSec = sec

		err := Save(db, &s, nil)
		if err != nil {
			t.Fatalf("Save refused a reconnect ceiling of %d: %v", sec, err)
		}

		loaded, err := Load(db)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.ReconnectMaxIntervalSec != sec {
			t.Fatalf("the reconnect ceiling reads back as %d, want %d", loaded.ReconnectMaxIntervalSec, sec)
		}
	}
}

// TestTheIntervalsTakeTheirBounds stores both ends of what the monitoring and
// the reconcile interval may be: a second, and the hour that is their ceiling.
func TestTheIntervalsTakeTheirBounds(t *testing.T) {
	db := newDB(t)

	for _, sec := range []int{1, MaxIntervalSec} {
		s := Defaults()
		s.MonitoringIntervalSec = sec
		s.ReconcileIntervalSec = sec

		err := Save(db, &s, nil)
		if err != nil {
			t.Fatalf("Save refused the intervals at %d: %v", sec, err)
		}

		loaded, err := Load(db)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.MonitoringIntervalSec != sec || loaded.ReconcileIntervalSec != sec {
			t.Fatalf("the intervals read back as %d and %d, want %d",
				loaded.MonitoringIntervalSec, loaded.ReconcileIntervalSec, sec)
		}
	}
}

// TestTheLogLimitsTakeTheirBounds stores both ends of what the log size and the
// days a rotated log file is kept may be: zero, which leaves the rotation its
// own default or no bound, and the ceiling of each.
func TestTheLogLimitsTakeTheirBounds(t *testing.T) {
	db := newDB(t)

	for _, bound := range []struct{ size, age int }{{0, 0}, {MaxLogFileSizeMB, MaxLogFileAgeDays}} {
		s := Defaults()
		s.LoggingFileMaxSize = bound.size
		s.LoggingFileMaxAge = bound.age

		err := Save(db, &s, nil)
		if err != nil {
			t.Fatalf("Save refused the log size %d and age %d: %v", bound.size, bound.age, err)
		}

		loaded, err := Load(db)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.LoggingFileMaxSize != bound.size || loaded.LoggingFileMaxAge != bound.age {
			t.Fatalf("the log size and age read back as %d and %d, want %d and %d",
				loaded.LoggingFileMaxSize, loaded.LoggingFileMaxAge, bound.size, bound.age)
		}
	}
}

// TestSaveRefusesASetThatWouldNotStart is why the validation moved here with
// the settings. A stored api.port of 0 keeps the process from serving the very
// screen the setting is changed on, so the save is refused and what is stored
// is left as it was.
func TestSaveRefusesASetThatWouldNotStart(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	broken := *stored
	broken.APIPort = 0

	err = Save(db, &broken, nil)
	if err == nil {
		t.Fatal("Save accepted an API port of 0")
	}
	if !strings.Contains(err.Error(), "API port") {
		t.Errorf("error = %v, want it to name the API port", err)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if again.APIPort != stored.APIPort {
		t.Fatalf("api.port was stored as %d although the save was refused, want %d",
			again.APIPort, stored.APIPort)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Settings)
		want   string
	}{
		{"api port of zero", func(s *Settings) { s.APIPort = 0 }, "API port"},
		{"api port out of range", func(s *Settings) { s.APIPort = 70000 }, "API port"},
		{"zero monitoring interval", func(s *Settings) { s.MonitoringIntervalSec = 0 }, "monitoring interval"},
		{"negative monitoring interval", func(s *Settings) { s.MonitoringIntervalSec = -1 }, "monitoring interval"},
		{"zero reconnect max interval", func(s *Settings) { s.ReconnectMaxIntervalSec = 0 }, "reconnect max interval"},
		{"negative reconnect max interval", func(s *Settings) { s.ReconnectMaxIntervalSec = -1 }, "reconnect max interval"},
		{"reconnect max interval over an hour", func(s *Settings) { s.ReconnectMaxIntervalSec = 3601 },
			"reconnect max interval"},
		{"zero reconcile interval", func(s *Settings) { s.ReconcileIntervalSec = 0 }, "reconcile interval"},
		{"negative reconcile interval", func(s *Settings) { s.ReconcileIntervalSec = -1 }, "reconcile interval"},
		{"monitoring interval over an hour", func(s *Settings) { s.MonitoringIntervalSec = 3601 },
			"monitoring interval"},
		{"reconcile interval over an hour", func(s *Settings) { s.ReconcileIntervalSec = 3601 },
			"reconcile interval"},
		// The number that turns into a negative time.Duration once it is
		// multiplied by a second, which is what time.NewTicker panics on.
		{"monitoring interval past what a duration holds", func(s *Settings) { s.MonitoringIntervalSec = 10000000000 },
			"monitoring interval"},
		{"reconcile interval past what a duration holds", func(s *Settings) { s.ReconcileIntervalSec = 10000000000 },
			"reconcile interval"},
		{"empty key file", func(s *Settings) { s.SecurityKeyFile = "" }, "encryption key file"},
		{"empty log file", func(s *Settings) { s.LoggingFilePath = "" }, "log file"},
		// The two paths name a place inside the installation directory. An
		// absolute one used to win over that directory, which made either
		// setting a way to have this process create and append to any file on
		// the machine and to read its tail back on the Logs screen.
		{"absolute key file", func(s *Settings) { s.SecurityKeyFile = platformAbsolutePath("/etc/cron.d/x") }, "encryption key file"},
		{"absolute log file", func(s *Settings) { s.LoggingFilePath = platformAbsolutePath("/etc/cron.d/x") }, "log file"},
		{"key file that climbs out", func(s *Settings) { s.SecurityKeyFile = "../../etc/cron.d/x" },
			"encryption key file"},
		{"log file that climbs out", func(s *Settings) { s.LoggingFilePath = "../../etc/cron.d/x" },
			"log file"},
		// The climb that is hidden in the middle of a path rather than written
		// at the front of it. filepath.Join resolves it as it puts the path
		// together, so this lands in the same place the one above does.
		{"key file that climbs out halfway", func(s *Settings) { s.SecurityKeyFile = "keys/../../../etc/x" },
			"encryption key file"},
		{"log file that climbs out halfway", func(s *Settings) { s.LoggingFilePath = "logs/../../../etc/x" },
			"log file"},
		{"key file that is the directory itself", func(s *Settings) { s.SecurityKeyFile = "." },
			"encryption key file"},
		{"log file that is the directory itself", func(s *Settings) { s.LoggingFilePath = "./" }, "log file"},
		{"unknown log level", func(s *Settings) { s.LoggingLevel = "verbose" }, "log level"},
		{"unknown log format", func(s *Settings) { s.LoggingFormat = "text" }, "log format"},
		{"negative log max size", func(s *Settings) { s.LoggingFileMaxSize = -1 }, "log max size"},
		{"negative log max backups", func(s *Settings) { s.LoggingFileMaxBackups = -1 }, "log max backups"},
		{"negative log max age", func(s *Settings) { s.LoggingFileMaxAge = -1 }, "log max age"},
		{"log max size over a terabyte", func(s *Settings) { s.LoggingFileMaxSize = 1048577 }, "log max size"},
		// The first size that lumberjack turns into a negative number of bytes
		// once it is multiplied by a megabyte, which leaves no line short
		// enough to be written.
		{"log max size past what a byte count holds", func(s *Settings) { s.LoggingFileMaxSize = 8796093022208 },
			"log max size"},
		{"log max age over ten years", func(s *Settings) { s.LoggingFileMaxAge = 3651 }, "log max age"},
		// A number meant as "keep them for good". Multiplied by a day it no
		// longer fits a time.Duration, and lumberjack then removes every
		// rotated file.
		{"log max age past what a duration holds", func(s *Settings) { s.LoggingFileMaxAge = 999999 },
			"log max age"},
		{"unknown language", func(s *Settings) { s.UIDefaultLanguage = "xx" }, "UI language"},
		// The two near misses. A code is stored as it is written, so the one
		// that is spelled in capitals and the one that carries a region the UI
		// has no catalog for are refused rather than quietly turned into
		// something else.
		{"language in capitals", func(s *Settings) { s.UIDefaultLanguage = "EN" }, "UI language"},
		{"language with a region", func(s *Settings) { s.UIDefaultLanguage = "ko-KR" }, "UI language"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Defaults()
			tc.mutate(&s)

			err := s.Validate()
			if err == nil {
				t.Fatalf("Validate accepted %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

// TestEveryLanguageTheUIOffersCanBeStored walks the list this package holds and
// stores each of them. A code that is offered by the UI and refused here is a
// language an operator can pick on the screen and cannot save.
func TestEveryLanguageTheUIOffersCanBeStored(t *testing.T) {
	db := newDB(t)

	for _, code := range Languages() {
		stored, err := Load(db)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}

		stored.UIDefaultLanguage = code

		err = Save(db, stored, nil)
		if err != nil {
			t.Fatalf("Save of the %s language: %v", code, err)
		}

		again, err := Load(db)
		if err != nil {
			t.Fatalf("Load after saving %s: %v", code, err)
		}
		if again.UIDefaultLanguage != code {
			t.Errorf("ui.default_language came back as %q after %q was saved", again.UIDefaultLanguage, code)
		}
	}
}

// TestNoLanguageIsAValueOfItsOwn is the half of the setting that is easy to
// lose. The empty string is this installation naming no language rather than a
// setting that was got wrong, so it has to pass the rules and it has to survive
// a save: refused or turned into "en" on the way through, every browser that
// has picked nothing would be shown English instead of what it asks for.
func TestNoLanguageIsAValueOfItsOwn(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if stored.UIDefaultLanguage != "" {
		t.Fatalf("a first startup stored ui.default_language as %q, want no language at all",
			stored.UIDefaultLanguage)
	}

	stored.UIDefaultLanguage = "ko"

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	stored.UIDefaultLanguage = ""

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save of no language at all: %v", err)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if again.UIDefaultLanguage != "" {
		t.Fatalf("ui.default_language came back as %q after it was cleared", again.UIDefaultLanguage)
	}
}

// TestAnUnsupportedLanguageIsRefusedUnderItsOwnError is what lets the API
// answer this one refusal with a code of its own and the list of languages in
// it. Wrapped rather than reported as a sentence, so the handler does not have
// to read the English text to know which rule said no.
func TestAnUnsupportedLanguageIsRefusedUnderItsOwnError(t *testing.T) {
	s := Defaults()
	s.UIDefaultLanguage = "xx"

	err := s.Validate()
	if err == nil {
		t.Fatal("Validate accepted a language no catalog is shipped for")
	}
	if !errors.Is(err, ErrLanguageUnsupported) {
		t.Fatalf("error = %v, want it to wrap ErrLanguageUnsupported", err)
	}
	if !strings.Contains(err.Error(), "xx") {
		t.Errorf("error = %v, want it to name the language that was refused", err)
	}

	// Every other refusal has to stay tellable from this one, or the handler
	// would answer a bad port with the sentence about languages.
	broken := Defaults()
	broken.APIPort = 0

	if err := broken.Validate(); errors.Is(err, ErrLanguageUnsupported) {
		t.Errorf("a refused API port reads as an unsupported language: %v", err)
	}
}

// TestARowWrittenBeforeTheLanguageSettingReadsAsNoLanguage covers the
// installation that is upgraded, the way the HTTPS test above does. The column
// is added by the migration and the rows that are already there are filled with
// NULL, which has to read back as the empty string and not stop the startup.
//
// The name of the column is written out here on purpose: gorm works it out from
// the field, and a name that is not what this says would be a column added
// beside the stored one, leaving the setting behind at every upgrade.
func TestARowWrittenBeforeTheLanguageSettingReadsAsNoLanguage(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	stored.LoggingLevel = "debug"

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	err = db.Exec("ALTER TABLE settings DROP COLUMN ui_default_language").Error
	if err != nil {
		t.Fatalf("dropping the column to build a row from before it existed: %v", err)
	}

	err = db.AutoMigrate(&Settings{})
	if err != nil {
		t.Fatalf("migrating the column back: %v", err)
	}

	upgraded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the migration: %v", err)
	}
	if upgraded.UIDefaultLanguage != "" {
		t.Fatalf("a row written before the setting existed reads as %q, want no language",
			upgraded.UIDefaultLanguage)
	}

	// The settings that were stored before the column existed are still there.
	if upgraded.LoggingLevel != "debug" {
		t.Fatalf("logging.level is %q after the migration, want the stored debug", upgraded.LoggingLevel)
	}
}

// TestLoadRefusesAStoredSetThatDoesNotPass covers a row that was written around
// Save, by hand or by an older version. Starting on it would leave the process
// on values nobody chose, so the read stops and names the way out.
func TestLoadRefusesAStoredSetThatDoesNotPass(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	err = db.Model(&Settings{}).Where("id = ?", settingsID).Update("api_port", 0).Error
	if err != nil {
		t.Fatalf("storing an API port of 0 by hand: %v", err)
	}

	loaded, err := Load(db)
	if err == nil {
		t.Fatalf("Load accepted a stored API port of 0: %+v", loaded)
	}
	if !strings.Contains(err.Error(), "-reset-settings") {
		t.Errorf("error = %v, want it to name the flag that puts the defaults back", err)
	}
}

// TestResetPutsTheDefaultsBackAndSaysWhatChanged is the flag that reaches a
// stored set which keeps the process from starting. It has to work on exactly
// the row a read refuses, which is why it reads without validating.
func TestResetPutsTheDefaultsBackAndSaysWhatChanged(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	stored.LoggingLevel = "debug"

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	// A value that Save would refuse, written by hand, is the case the flag
	// exists for.
	err = db.Model(&Settings{}).Where("id = ?", settingsID).Update("api_port", 0).Error
	if err != nil {
		t.Fatalf("storing an API port of 0 by hand: %v", err)
	}

	before, after, err := Reset(db)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}

	defaults := Defaults()
	if *after != withUpdatedAtOf(defaults, *after) {
		t.Fatalf("Reset stored %+v, want the defaults %+v", *after, defaults)
	}

	changes := Diff(before, after)

	got := map[string]Change{}
	for _, change := range changes {
		got[change.Name] = change
	}

	if len(got) != 2 {
		t.Fatalf("Reset reported %d changes, want 2: %+v", len(got), changes)
	}
	if change := got["api.port"]; change.From != "0" || change.To != "8888" {
		t.Errorf("api.port was reported as %q -> %q, want 0 -> 8888", change.From, change.To)
	}
	if change := got["logging.level"]; change.From != "debug" || change.To != "info" {
		t.Errorf("logging.level was reported as %q -> %q, want debug -> info", change.From, change.To)
	}

	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after Reset: %v", err)
	}
	if reloaded.APIPort != 8888 || reloaded.LoggingLevel != "info" {
		t.Fatalf("what was stored after the reset is %+v, want the defaults", *reloaded)
	}
}

// TestResetReportsEverythingWhenNothingWasStored covers the database that holds
// no settings row at all, since the flag may be reached before a first startup.
func TestResetReportsEverythingWhenNothingWasStored(t *testing.T) {
	db := newDB(t)

	before, after, err := Reset(db)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if before != nil {
		t.Fatalf("Reset reported stored settings in an empty database: %+v", *before)
	}

	changes := Diff(before, after)
	if len(changes) != len(values(after)) {
		t.Fatalf("Reset reported %d changes, want every setting (%d)", len(changes), len(values(after)))
	}
	for _, change := range changes {
		if change.From != "" {
			t.Errorf("%s was reported as coming from %q, want nothing", change.Name, change.From)
		}
	}
}

// resetWithForwards stores a moved API port and the given local forwards, runs
// Reset and the check that follows it on the flag, and hands back what was
// logged.
func resetWithForwards(t *testing.T, forwards []models.LocalForward) *observer.ObservedLogs {
	t.Helper()

	return resetWithPorts(t, forwards, nil)
}

// resetWithPorts is resetWithForwards with Hosts stored as well, for their
// SOCKS5 proxies.
func resetWithPorts(t *testing.T, forwards []models.LocalForward, hosts []models.Host) *observer.ObservedLogs {
	t.Helper()

	db := newDB(t)

	err := db.AutoMigrate(&models.LocalForward{}, &models.Host{})
	if err != nil {
		t.Fatalf("failed to migrate the local forwards and the Hosts: %v", err)
	}

	for i := range hosts {
		err = db.Create(&hosts[i]).Error
		if err != nil {
			t.Fatalf("storing Host %+v: %v", hosts[i], err)
		}
	}

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	stored.APIPort = 9443

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	for i := range forwards {
		err = db.Create(&forwards[i]).Error
		if err != nil {
			t.Fatalf("storing local forward %+v: %v", forwards[i], err)
		}
	}

	_, after, err := Reset(db)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if after.APIPort != Defaults().APIPort {
		t.Fatalf("Reset stored API port %d, want %d", after.APIPort, Defaults().APIPort)
	}

	core, logs := observer.New(zapcore.DebugLevel)
	WarnForwardsOnAPIPort(db, zap.New(core), after.APIPort)

	return logs
}

// TestResetNamesTheForwardOnTheDefaultAPIPort covers a forward given the
// default API port while the API was on another one. The reset goes through,
// and the forward is named with the port it holds.
func TestResetNamesTheForwardOnTheDefaultAPIPort(t *testing.T) {
	defaultPort := Defaults().APIPort

	logs := resetWithForwards(t, []models.LocalForward{
		{HostID: 3, Number: 1, LocalPort: 15432, TargetAddress: "127.0.0.1", TargetPort: 5432},
		{HostID: 7, Number: 1, LocalPort: defaultPort, TargetAddress: "127.0.0.1", TargetPort: 80},
	})

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("logged %d lines, want 1: %+v", len(entries), entries)
	}

	entry := entries[0]
	if entry.Level != zapcore.WarnLevel {
		t.Errorf("the line was logged at %s, want warn", entry.Level)
	}
	if !strings.Contains(entry.Message, "the next start may listen on another port") {
		t.Errorf("the line %q does not say the next start may listen on another port", entry.Message)
	}

	fields := entry.ContextMap()
	if fields[logid.FieldKey] != string(logid.SettingsDefaultPortHeldByForward) {
		t.Errorf("the line carries log_id %v, want %s", fields[logid.FieldKey], logid.SettingsDefaultPortHeldByForward)
	}
	if fields["local_forward_number"] != uint64(1) {
		t.Errorf("local_forward_number is %v, want 1", fields["local_forward_number"])
	}
	if fields["host_id"] != uint64(7) {
		t.Errorf("host_id is %v, want 7", fields["host_id"])
	}
	if fields["local_port"] != int64(defaultPort) {
		t.Errorf("local_port is %v, want %d", fields["local_port"], defaultPort)
	}
}

// TestResetSaysNothingWhenNoForwardIsOnTheDefaultAPIPort is the other half: a
// forward on any other port is not a reason for a line.
func TestResetSaysNothingWhenNoForwardIsOnTheDefaultAPIPort(t *testing.T) {
	logs := resetWithForwards(t, []models.LocalForward{
		{HostID: 3, LocalPort: 15432, TargetAddress: "127.0.0.1", TargetPort: 5432},
	})

	if entries := logs.All(); len(entries) != 0 {
		t.Fatalf("logged %d lines, want none: %+v", len(entries), entries)
	}
}

// TestResetNamesTheSocksProxyOnTheDefaultAPIPort covers the SOCKS5 proxy of a
// Host given the default API port the way the test above covers a forward. A
// proxy that is switched off opens nothing and is not named.
func TestResetNamesTheSocksProxyOnTheDefaultAPIPort(t *testing.T) {
	defaultPort := Defaults().APIPort

	logs := resetWithPorts(t, nil, []models.Host{
		{ID: 4, Address: "192.0.2.4", Port: 22, User: "root", SocksEnabled: true, SocksPort: defaultPort},
		{ID: 5, Address: "192.0.2.5", Port: 22, User: "root", SocksEnabled: false, SocksPort: defaultPort},
		{ID: 6, Address: "192.0.2.6", Port: 22, User: "root", SocksEnabled: true, SocksPort: 1080},
	})

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("logged %d lines, want 1: %+v", len(entries), entries)
	}

	entry := entries[0]
	if entry.Level != zapcore.WarnLevel {
		t.Errorf("the line was logged at %s, want warn", entry.Level)
	}

	fields := entry.ContextMap()
	if fields[logid.FieldKey] != string(logid.SettingsDefaultPortHeldBySocks) {
		t.Errorf("the line carries log_id %v, want %s", fields[logid.FieldKey], logid.SettingsDefaultPortHeldBySocks)
	}
	if fields["host_id"] != uint64(4) {
		t.Errorf("host_id is %v, want 4", fields["host_id"])
	}
	if fields["socks_port"] != int64(defaultPort) {
		t.Errorf("socks_port is %v, want %d", fields["socks_port"], defaultPort)
	}
}

func TestDiffReportsNothingWhenTheSettingsAreTheSame(t *testing.T) {
	a := Defaults()
	b := Defaults()

	if changes := Diff(&a, &b); len(changes) != 0 {
		t.Fatalf("two identical sets were reported as differing: %+v", changes)
	}
}

// TestTheDefaultPathsPassThePathRule is the rule held against the values every
// installation starts on. A rule the defaults fail is a rule that is wrong: a
// first startup would store a set it refuses to read back, and the repair the
// startup runs would put the refused value in place of the refused value.
func TestTheDefaultPathsPassThePathRule(t *testing.T) {
	d := Defaults()

	err := validateDataPath(keyFileSetting, d.SecurityKeyFile)
	if err != nil {
		t.Errorf("the default security.key_file %q is refused: %v", d.SecurityKeyFile, err)
	}

	err = validateDataPath(logFileSetting, d.LoggingFilePath)
	if err != nil {
		t.Errorf("the default logging.file.path %q is refused: %v", d.LoggingFilePath, err)
	}

	err = d.Validate()
	if err != nil {
		t.Fatalf("the defaults do not pass the validation: %v", err)
	}
}

// TestTheAcceptedPathsAreTheOnesInsideTheInstallation is the other half of the
// rule. What it keeps out is a path that leaves the installation directory,
// not a path with a directory in it, and a rule that took the second with the
// first would leave the defaults as the only paths anybody could store.
func TestTheAcceptedPathsAreTheOnesInsideTheInstallation(t *testing.T) {
	accepted := []string{
		"logs/tunnel-manager.log",
		"keys/tunnel-manager.key",
		"x.log",
		"./x.log",
		"a/b/c/x.log",
		// The climb that comes back. It names a file inside the installation
		// directory, which is the whole of what is asked of it.
		"logs/../x.log",
		// A name with dots in it is not a climb.
		"..hidden.log",
		"logs/..hidden/x.log",
	}

	for _, path := range accepted {
		t.Run(path, func(t *testing.T) {
			err := validateDataPath(logFileSetting, path)
			if err != nil {
				t.Errorf("validateDataPath refused %q: %v", path, err)
			}
		})
	}
}

// testDatabaseFile is the database file the path settings are held apart from.
// It is not the file newDB opens: the rule reads only its name.
const testDatabaseFile = "tunnel-manager.db"

// TestValidateFilesRefusesAPathOnAFileOfTheInstallation is the log or the key
// named as a file the installation keeps something else in. The spellings are
// the ones that reach the same file: a different case, a leading ./ and a
// doubled separator.
func TestValidateFilesRefusesAPathOnAFileOfTheInstallation(t *testing.T) {
	files := []string{
		"tunnel-manager.db",
		"tunnel-manager.db-wal",
		"tunnel-manager.db-shm",
		"tunnel-manager.db-journal",
		"initial-password",
		"Tunnel-Manager.DB",
		"./tunnel-manager.db-wal",
		"logs/../TUNNEL-MANAGER.db-shm",
		"./Initial-Password",
		"install.lock",
		"./Install.Lock",
		"update-install.problem",
		"./Update-Install.Problem",
		"update-check.last",
		"./Update-Check.Last",
		"logs/update-install.log",
		"./Logs/Update-Install.LOG",
		"keys/../logs//update-install.log",
	}

	for _, file := range files {
		t.Run("key "+file, func(t *testing.T) {
			s := Defaults()
			s.SecurityKeyFile = file

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused %q, so the case is not about the files: %v", file, err)
			}
			err := s.ValidateFiles(testDatabaseFile)
			if err == nil || !strings.Contains(err.Error(), keyFileSetting) {
				t.Errorf("ValidateFiles let security.key_file %q through: %v", file, err)
			}
		})

		t.Run("log "+file, func(t *testing.T) {
			s := Defaults()
			s.LoggingFilePath = file

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused %q, so the case is not about the files: %v", file, err)
			}
			err := s.ValidateFiles(testDatabaseFile)
			if err == nil || !strings.Contains(err.Error(), logFileSetting) {
				t.Errorf("ValidateFiles let logging.file.path %q through: %v", file, err)
			}
		})
	}
}

// TestValidateFilesRefusesTheLogOnTheKey is the save the startup used to stop
// on: the logger is opened before the key is read, so a log file that names the
// key file writes its first lines into the key.
func TestValidateFilesRefusesTheLogOnTheKey(t *testing.T) {
	cases := []struct{ key, log string }{
		{"keys/tunnel-manager.key", "keys/tunnel-manager.key"},
		{"keys/tunnel-manager.key", "Keys/Tunnel-Manager.KEY"},
		{"keys/tunnel-manager.key", "./keys/tunnel-manager.key"},
		{"./logs/x.log", "logs//x.log"},
		{"logs/tunnel-manager.log", "logs/tunnel-manager.log"},
	}

	for _, c := range cases {
		t.Run(c.key+" "+c.log, func(t *testing.T) {
			s := Defaults()
			s.SecurityKeyFile = c.key
			s.LoggingFilePath = c.log

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
			}
			err := s.ValidateFiles(testDatabaseFile)
			if err == nil || !strings.Contains(err.Error(), logFileSetting) {
				t.Errorf("ValidateFiles let the log %q through onto the key %q: %v", c.log, c.key, err)
			}
		})
	}
}

// TestValidateFilesAcceptsPathsOfTheirOwn is the other half. A name that only
// starts like a file of the installation, or that sits in a directory of its
// own, is a file nothing else is kept in.
func TestValidateFilesAcceptsPathsOfTheirOwn(t *testing.T) {
	cases := []struct{ key, log string }{
		{"keys/tunnel-manager.key", "logs/tunnel-manager.log"},
		{"secrets/x.key", "x.log"},
		{"keys/tunnel-manager.key", "logs/tunnel-manager.db"},
		{"tunnel-manager.db.key", "tunnel-manager.db-wal.log"},
		{"keys/initial-password", "initial-password.log"},
		{"keys/tunnel-manager.key", "keys/tunnel-manager.key.log"},
	}

	for _, c := range cases {
		t.Run(c.key+" "+c.log, func(t *testing.T) {
			s := Defaults()
			s.SecurityKeyFile = c.key
			s.LoggingFilePath = c.log

			err := s.ValidateFiles(testDatabaseFile)
			if err != nil {
				t.Errorf("ValidateFiles refused key %q and log %q: %v", c.key, c.log, err)
			}
		})
	}
}

// TestValidateFilesRefusesTheKeyOnARotatedLog is the key file under a name the
// rotation of the log file takes for one of the files it rotated: the log file
// without its extension, a dash, the time of the rotation and the extension,
// with .gz after it once it is compressed, in the directory of the log file. The
// logger opened at the next startup compresses such a file or removes it as too
// old, and the startup after that makes a new key that opens none of the stored
// passwords. The spellings are the ones that reach that name: a different case,
// a ./ and a .. on the way, a doubled separator, and a log file moved onto the
// directory and the name of a key that was already there.
func TestValidateFilesRefusesTheKeyOnARotatedLog(t *testing.T) {
	cases := []struct{ key, log string }{
		{"logs/tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log"},
		{"logs/tunnel-manager-2000-01-01T00-00-00.000.log.gz", "logs/tunnel-manager.log"},
		{"logs/tunnel-manager-2999-12-31T23-59-59.999.log", "logs/tunnel-manager.log"},
		{"Logs/Tunnel-Manager-2000-01-01t00-00-00.000.LOG", "logs/tunnel-manager.log"},
		{"LOGS/TUNNEL-MANAGER-2000-01-01T00-00-00.000.LOG.GZ", "logs/tunnel-manager.log"},
		{"./logs/../logs//tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log"},
		{"keys/../logs/tunnel-manager-2000-01-01T00-00-00.000.log.gz", "./logs/tunnel-manager.log"},
		{"keys/k-2000-01-01T00-00-00.000.key", "keys/k.key"},
		{"app-2000-01-01T00-00-00.000.log", "app.log"},
		{"logs/app-2000-01-01T00-00-00.000", "logs/app"},
		{"logs/app-2000-01-01T00-00-00.000.gz", "logs/app"},
		{"logs/a.b-2000-01-01T00-00-00.000.c", "logs/a.b.c"},
	}

	for _, c := range cases {
		t.Run(c.key+" "+c.log, func(t *testing.T) {
			s := Defaults()
			s.SecurityKeyFile = c.key
			s.LoggingFilePath = c.log

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
			}

			err := s.ValidateFiles(testDatabaseFile)

			var refusal *SettingError
			if !errors.As(err, &refusal) {
				t.Fatalf("ValidateFiles let the key %q through beside the log %q: %v", c.key, c.log, err)
			}
			if refusal.Value != c.key || refusal.Named["setting"] != "security_key_file" ||
				refusal.Values["log"] != c.log || !strings.Contains(err.Error(), "rotat") {
				t.Errorf("ValidateFiles refused the set as %+v: %v", refusal, err)
			}
		})
	}
}

// TestValidateFilesAcceptsAKeyBesideTheLog is the other half. A key in the
// directory of the log file under a name the rotation does not take is a file
// of its own, and so is a rotated name of the log in another directory, or of
// another log, or one whose time does not read as the rotation writes it.
func TestValidateFilesAcceptsAKeyBesideTheLog(t *testing.T) {
	cases := []struct{ key, log string }{
		{"logs/tunnel-manager.key", "logs/tunnel-manager.log"},
		{"logs/tunnel-manager-old.log", "logs/tunnel-manager.log"},
		{"logs/tunnel-manager-2000-01-01T00-00-00.log", "logs/tunnel-manager.log"},
		{"logs/tunnel-manager-2000-01-01T00-00-00.000.key", "logs/tunnel-manager.log"},
		{"logs/tunnel-manager-2000-01-01T00-00-00.000.log.zip", "logs/tunnel-manager.log"},
		{"logs/other-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log"},
		{"keys/tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log"},
		{"logs/old/tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log"},
		{"tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log"},
	}

	for _, c := range cases {
		t.Run(c.key+" "+c.log, func(t *testing.T) {
			s := Defaults()
			s.SecurityKeyFile = c.key
			s.LoggingFilePath = c.log

			err := s.ValidateFiles(testDatabaseFile)
			if err != nil {
				t.Errorf("ValidateFiles refused key %q and log %q: %v", c.key, c.log, err)
			}
		})
	}
}

// TestValidateFilesReadsTheNameOfTheDatabaseFile covers a -db that names a
// file elsewhere and under a name of its own. The paths are read against the
// directory it is in, so it is its base name that a setting would name it by,
// and the default name is then a file like any other.
func TestValidateFilesReadsTheNameOfTheDatabaseFile(t *testing.T) {
	databaseFile := filepath.Join(t.TempDir(), "data", "other.sqlite")

	s := Defaults()
	s.LoggingFilePath = "OTHER.sqlite-wal"

	err := s.ValidateFiles(databaseFile)
	if err == nil {
		t.Errorf("ValidateFiles let the log onto the write-ahead log of %s", databaseFile)
	}

	s.LoggingFilePath = "tunnel-manager.db"

	err = s.ValidateFiles(databaseFile)
	if err != nil {
		t.Errorf("ValidateFiles refused tunnel-manager.db beside %s: %v", databaseFile, err)
	}
}

// TestTheDefaultPathsPassTheFileRule holds the defaults to the rule the repair
// puts a path back to them under. A default that failed it would be repaired
// into a set the repair refuses again.
func TestTheDefaultPathsPassTheFileRule(t *testing.T) {
	d := Defaults()

	err := d.ValidateFiles(testDatabaseFile)
	if err != nil {
		t.Fatalf("the defaults do not pass the file rule: %v", err)
	}
}

// TestTheWindowsNameRuleRefusesASpellingOfAnotherFile holds the rule Windows
// reads a name by to its cases. It is run on every platform, because the rule
// is written without asking which one it is on; whether it applies is the
// business of validateDataPath and is held by the tests of each platform.
func TestTheWindowsNameRuleRefusesASpellingOfAnotherFile(t *testing.T) {
	refused := []string{
		"tunnel-manager.db.",
		"tunnel-manager.db ",
		"keys/tunnel-manager.key ",
		"tunnel-manager.db::$DATA",
		"a:b.log",
		`keys\tunnel-manager.key.`,
		"logs./x.log",
		"logs /x.log",
		"x.log...",
		".../x.log",
	}

	for _, path := range refused {
		t.Run("refused "+path, func(t *testing.T) {
			err := validateWindowsName(logFileSetting, path)
			if err == nil || !strings.Contains(err.Error(), logFileSetting) {
				t.Errorf("validateWindowsName let %q through: %v", path, err)
			}
			if !errors.Is(err, ErrWindowsName) {
				t.Errorf("the refusal of %q is not ErrWindowsName: %v", path, err)
			}
		})
	}

	accepted := []string{
		"logs/tunnel-manager.log",
		"keys/tunnel-manager.key",
		"a.b/c.log",
		"./x.log",
		`.\x.log`,
		"logs/../x.log",
		"logs/./x.log",
		"..hidden.log",
		" x.log",
		"logs//x.log",
	}

	for _, path := range accepted {
		t.Run("accepted "+path, func(t *testing.T) {
			err := validateWindowsName(logFileSetting, path)
			if err != nil {
				t.Errorf("validateWindowsName refused %q: %v", path, err)
			}
		})
	}
}

// linkedDataDirectory returns the database file of a data directory that holds
// it, its write-ahead log and a key file, for a path setting to be linked onto.
func linkedDataDirectory(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	databaseFile := filepath.Join(dir, "tunnel-manager.db")

	for _, name := range []string{"tunnel-manager.db", "tunnel-manager.db-wal", "keys/tunnel-manager.key"} {
		path := filepath.Join(dir, filepath.FromSlash(name))

		err := os.MkdirAll(filepath.Dir(path), 0o700)
		if err != nil {
			t.Fatalf("failed to create the directory of %s: %v", name, err)
		}

		err = os.WriteFile(path, []byte(name), 0o600)
		if err != nil {
			t.Fatalf("failed to create %s: %v", name, err)
		}
	}

	return databaseFile
}

// TestValidateFilesRefusesAHardLinkToAFileOfTheInstallation is a path whose
// name is a file of its own and which opens a file of the installation all the
// same. A comparison of names lets it through, and the log is then appended to
// the database or the key.
func TestValidateFilesRefusesAHardLinkToAFileOfTheInstallation(t *testing.T) {
	cases := []struct {
		name   string
		target string
		key    bool
		want   string
	}{
		{"the log on the database file", "tunnel-manager.db", false, "the database file"},
		{"the log on the write-ahead log", "tunnel-manager.db-wal", false, "the write-ahead log"},
		{"the key on the database file", "tunnel-manager.db", true, "the database file"},
		{"the log on the key", "keys/tunnel-manager.key", false, "the " + keyFileSetting},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)
			dir := filepath.Dir(databaseFile)

			err := os.Link(filepath.Join(dir, filepath.FromSlash(c.target)), filepath.Join(dir, "logs-link"))
			if err != nil {
				t.Fatalf("failed to link logs-link to %s: %v", c.target, err)
			}

			s := Defaults()
			setting := logFileSetting
			if c.key {
				s.SecurityKeyFile = "logs-link"
				setting = keyFileSetting
			} else {
				s.LoggingFilePath = "logs-link"
			}

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
			}

			err = s.ValidateFiles(databaseFile)
			if err == nil || !strings.Contains(err.Error(), setting) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("ValidateFiles let %s through onto %s: %v", setting, c.target, err)
			}
		})
	}
}

// TestValidateFilesHoldsAPathThatIsNotThereToItsName is the other half. A
// path that names nothing yet cannot be another name of a file, so the names
// are all there is to hold it to, and a name of its own is let through.
func TestValidateFilesHoldsAPathThatIsNotThereToItsName(t *testing.T) {
	databaseFile := linkedDataDirectory(t)

	s := Defaults()
	s.LoggingFilePath = "logs-link"
	s.SecurityKeyFile = "keys/other.key"

	err := s.ValidateFiles(databaseFile)
	if err != nil {
		t.Errorf("ValidateFiles refused a log and a key that are not there: %v", err)
	}

	err = os.WriteFile(filepath.Join(filepath.Dir(databaseFile), "logs-link"), []byte("log"), 0o600)
	if err != nil {
		t.Fatalf("failed to create logs-link: %v", err)
	}

	err = s.ValidateFiles(databaseFile)
	if err != nil {
		t.Errorf("ValidateFiles refused a log that is a file of its own: %v", err)
	}
}

// storeByHand writes columns straight into the settings row, which is how a
// value that Save refuses today is put there. It stands for the installation
// that stored it while it was still accepted.
func storeByHand(t *testing.T, db *gorm.DB, columns map[string]interface{}) {
	t.Helper()

	err := db.Model(&Settings{}).Where("id = ?", settingsID).Updates(columns).Error
	if err != nil {
		t.Fatalf("storing %v by hand: %v", columns, err)
	}
}

// TestRepairPathsPutsAStoredAbsolutePathBackToItsDefault is the installation
// that is upgraded. It stored an absolute log file and an absolute key file
// while both were accepted, and the startup has to come up on the defaults
// rather than refuse to start: the screen that would correct the setting is
// served by the server that would not be running.
func TestRepairPathsPutsAStoredAbsolutePathBackToItsDefault(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	keyFile := platformAbsolutePath("/etc/tunnel-manager/x.key")
	logFile := platformAbsolutePath("/etc/cron.d/x")

	storeByHand(t, db, map[string]interface{}{
		"security_key_file": keyFile,
		"logging_file_path": logFile,
	})

	changes, err := RepairPaths(db, testDatabaseFile)
	if err != nil {
		t.Fatalf("RepairPaths: %v", err)
	}

	got := map[string]Change{}
	for _, change := range changes {
		got[change.Name] = change
	}

	if len(got) != 2 {
		t.Fatalf("RepairPaths reported %d changes, want 2: %+v", len(changes), changes)
	}

	defaults := Defaults()

	if change := got["security.key_file"]; change.From != keyFile ||
		change.To != defaults.SecurityKeyFile {
		t.Errorf("security.key_file was reported as %q -> %q, want %s -> %q",
			change.From, change.To, keyFile, defaults.SecurityKeyFile)
	}
	if change := got["logging.file.path"]; change.From != logFile ||
		change.To != defaults.LoggingFilePath {
		t.Errorf("logging.file.path was reported as %q -> %q, want %s -> %q",
			change.From, change.To, logFile, defaults.LoggingFilePath)
	}

	// The read that follows in the startup is the point of the repair: it is
	// the one that would otherwise refuse the row and stop the process.
	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the repair: %v", err)
	}
	if reloaded.SecurityKeyFile != defaults.SecurityKeyFile {
		t.Errorf("security.key_file is %q after the repair, want %q",
			reloaded.SecurityKeyFile, defaults.SecurityKeyFile)
	}
	if reloaded.LoggingFilePath != defaults.LoggingFilePath {
		t.Errorf("logging.file.path is %q after the repair, want %q",
			reloaded.LoggingFilePath, defaults.LoggingFilePath)
	}
}

// TestRepairPathsRepairsOnlyThePathThatIsRefused holds the repair to the one
// column that needs it. A stored path that is inside the installation is a
// path the operator chose, and putting it back to the default with the other
// one would take it away for nothing.
func TestRepairPathsRepairsOnlyThePathThatIsRefused(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	stored.SecurityKeyFile = "secrets/its-own-name.key"

	err = Save(db, stored, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{"logging_file_path": "../../var/log/x"})

	changes, err := RepairPaths(db, testDatabaseFile)
	if err != nil {
		t.Fatalf("RepairPaths: %v", err)
	}
	if len(changes) != 1 || changes[0].Name != "logging.file.path" {
		t.Fatalf("RepairPaths reported %+v, want the log file alone", changes)
	}

	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the repair: %v", err)
	}
	if reloaded.SecurityKeyFile != "secrets/its-own-name.key" {
		t.Errorf("security.key_file is %q after the repair, want the stored secrets/its-own-name.key",
			reloaded.SecurityKeyFile)
	}
}

// TestRepairPathsLeavesASetThatPassesAlone covers the startup every
// installation but the upgraded one runs: there is nothing to repair, nothing
// is written and nothing is logged.
func TestRepairPathsLeavesASetThatPassesAlone(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	changes, err := RepairPaths(db, testDatabaseFile)
	if err != nil {
		t.Fatalf("RepairPaths: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairPaths changed %+v in a set that passes", changes)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !again.UpdatedAt.Equal(stored.UpdatedAt) {
		t.Errorf("the row was written although there was nothing to repair: %v became %v",
			stored.UpdatedAt, again.UpdatedAt)
	}
}

// TestRepairPathsPutsAPathOnAFileOfTheInstallationBackToItsDefault is the row
// stored before the two paths were held apart from the other files: the log on
// the key, which stopped the startup, and the key on the database file.
func TestRepairPathsPutsAPathOnAFileOfTheInstallationBackToItsDefault(t *testing.T) {
	defaults := Defaults()

	cases := []struct {
		name     string
		key, log string
		want     map[string]Change
	}{
		{
			name: "the log on the key",
			key:  "keys/tunnel-manager.key",
			log:  "Keys/./tunnel-manager.key",
			want: map[string]Change{
				"logging.file.path": {From: "Keys/./tunnel-manager.key", To: defaults.LoggingFilePath},
			},
		},
		{
			name: "the log on the write-ahead log",
			key:  "secrets/x.key",
			log:  "./tunnel-manager.db-WAL",
			want: map[string]Change{
				"logging.file.path": {From: "./tunnel-manager.db-WAL", To: defaults.LoggingFilePath},
			},
		},
		{
			name: "the key on the database file",
			key:  "TUNNEL-MANAGER.DB",
			log:  "x.log",
			want: map[string]Change{
				"security.key_file": {From: "TUNNEL-MANAGER.DB", To: defaults.SecurityKeyFile},
			},
		},
		{
			name: "the key on the initial password",
			key:  "initial-password",
			log:  "x.log",
			want: map[string]Change{
				"security.key_file": {From: "initial-password", To: defaults.SecurityKeyFile},
			},
		},
		{
			// The log is already on its default, which is the file the key
			// is on, so it is the key that has to go back.
			name: "both on the default log file",
			key:  defaults.LoggingFilePath,
			log:  defaults.LoggingFilePath,
			want: map[string]Change{
				"security.key_file": {From: defaults.LoggingFilePath, To: defaults.SecurityKeyFile},
			},
		},
		{
			name: "the log on the default key once the key is put back",
			key:  platformAbsolutePath("/etc/x.key"),
			log:  defaults.SecurityKeyFile,
			want: map[string]Change{
				"security.key_file": {From: platformAbsolutePath("/etc/x.key"), To: defaults.SecurityKeyFile},
				"logging.file.path": {From: defaults.SecurityKeyFile, To: defaults.LoggingFilePath},
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := newDB(t)

			_, err := Load(db)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			storeByHand(t, db, map[string]interface{}{
				"security_key_file": c.key,
				"logging_file_path": c.log,
			})

			changes, err := RepairPaths(db, testDatabaseFile)
			if err != nil {
				t.Fatalf("RepairPaths: %v", err)
			}

			got := map[string]Change{}
			for _, change := range changes {
				got[change.Name] = Change{From: change.From, To: change.To}
			}

			if len(got) != len(c.want) {
				t.Fatalf("RepairPaths reported %+v, want %+v", changes, c.want)
			}
			for name, want := range c.want {
				if got[name] != want {
					t.Errorf("%s was reported as %+v, want %+v", name, got[name], want)
				}
			}

			reloaded, err := Load(db)
			if err != nil {
				t.Fatalf("Load after the repair: %v", err)
			}

			err = reloaded.ValidateFiles(testDatabaseFile)
			if err != nil {
				t.Errorf("the repaired set is still refused: %v", err)
			}
		})
	}
}

// TestRepairPathsLeavesAKeyThatMayStillBeTheKeyInUse is the installation that
// stored its key on the report of an update install, or on a name the rotation
// of the log file takes for a rotated log, while either was accepted. Neither
// file is emptied or removed by the startup itself, so the key there is still
// the one the stored passwords open with, and a key path put back to its
// default would have the startup make a new key that opens none of them. The
// startup comes up on the path as it was, as it did before the save refused it;
// a log file on the report is a log like any other, and goes back to its
// default the way a log on any other file of the installation does.
func TestRepairPathsLeavesAKeyThatMayStillBeTheKeyInUse(t *testing.T) {
	defaults := Defaults()

	cases := []struct {
		name     string
		key, log string
		want     []Change
	}{
		{
			name: "the key on the report of an update install",
			key:  "logs/update-install.log",
			log:  defaults.LoggingFilePath,
		},
		{
			name: "the key on a rotated log",
			key:  "logs/tunnel-manager-2000-01-01T00-00-00.000.log",
			log:  defaults.LoggingFilePath,
		},
		{
			name: "the log on the report of an update install",
			key:  defaults.SecurityKeyFile,
			log:  "./Logs/update-install.log",
			want: []Change{{Name: "logging.file.path", From: "./Logs/update-install.log",
				To: defaults.LoggingFilePath}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db := newDB(t)

			_, err := Load(db)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			storeByHand(t, db, map[string]interface{}{
				"security_key_file": c.key,
				"logging_file_path": c.log,
			})

			changes, err := RepairPaths(db, testDatabaseFile)
			if err != nil {
				t.Fatalf("RepairPaths: %v", err)
			}

			if len(changes) != len(c.want) {
				t.Fatalf("RepairPaths reported %+v, want %+v", changes, c.want)
			}
			for i := range c.want {
				if changes[i] != c.want[i] {
					t.Errorf("RepairPaths reported %+v, want %+v", changes[i], c.want[i])
				}
			}

			reloaded, err := Load(db)
			if err != nil {
				t.Fatalf("Load after the repair: %v", err)
			}

			if reloaded.SecurityKeyFile != c.key {
				t.Errorf("security.key_file = %q after the repair, want %q", reloaded.SecurityKeyFile, c.key)
			}
		})
	}
}

// TestRepairPathsHasNothingToDoBeforeAFirstStartup covers the empty database.
// The repair runs above the read that stores the defaults, so the row it looks
// for is not there yet on a first startup.
func TestRepairPathsHasNothingToDoBeforeAFirstStartup(t *testing.T) {
	db := newDB(t)

	changes, err := RepairPaths(db, testDatabaseFile)
	if err != nil {
		t.Fatalf("RepairPaths: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairPaths changed %+v in an empty database", changes)
	}
}

// TestRepairIntervalsLowersAStoredIntervalAboveTheHour is the installation that
// is upgraded from a version that held the two intervals to no ceiling. One
// interval is the number that ended every start, the other is merely long, and
// both come up on the hour rather than stopping the startup at Load.
func TestRepairIntervalsLowersAStoredIntervalAboveTheHour(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{
		"monitoring_interval_sec": 10000000000,
		"reconcile_interval_sec":  7200,
	})

	_, err = Load(db)
	if err == nil {
		t.Fatal("Load accepted intervals above the hour, so there is nothing for the repair to do")
	}

	changes, err := RepairIntervals(db)
	if err != nil {
		t.Fatalf("RepairIntervals: %v", err)
	}

	want := []Change{
		{Name: "monitoring.interval_sec", From: "10000000000", To: "3600"},
		{Name: "reconcile.interval_sec", From: "7200", To: "3600"},
	}
	if len(changes) != len(want) {
		t.Fatalf("RepairIntervals reported %+v, want %+v", changes, want)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Errorf("change %d is %+v, want %+v", i, changes[i], want[i])
		}
	}

	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the repair: %v", err)
	}
	if reloaded.MonitoringIntervalSec != MaxIntervalSec || reloaded.ReconcileIntervalSec != MaxIntervalSec {
		t.Fatalf("the intervals are %d and %d after the repair, want %d",
			reloaded.MonitoringIntervalSec, reloaded.ReconcileIntervalSec, MaxIntervalSec)
	}
}

// TestRepairIntervalsWritesOnlyTheIntervalItLowers holds the repair to its
// column. The other interval sits on the ceiling, which is allowed and stays,
// and a path that is refused stays refused for RepairPaths and Load to deal
// with rather than being written over here.
func TestRepairIntervalsWritesOnlyTheIntervalItLowers(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	logFile := platformAbsolutePath("/etc/cron.d/x")

	storeByHand(t, db, map[string]interface{}{
		"monitoring_interval_sec": MaxIntervalSec,
		"reconcile_interval_sec":  MaxIntervalSec + 1,
		"logging_file_path":       logFile,
	})

	changes, err := RepairIntervals(db)
	if err != nil {
		t.Fatalf("RepairIntervals: %v", err)
	}
	if len(changes) != 1 || changes[0].Name != "reconcile.interval_sec" {
		t.Fatalf("RepairIntervals reported %+v, want the reconcile interval alone", changes)
	}

	stored, err := read(db)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if stored.MonitoringIntervalSec != MaxIntervalSec {
		t.Errorf("the monitoring interval is %d, want it left at %d", stored.MonitoringIntervalSec, MaxIntervalSec)
	}
	if stored.ReconcileIntervalSec != MaxIntervalSec {
		t.Errorf("the reconcile interval is %d, want it lowered to %d", stored.ReconcileIntervalSec, MaxIntervalSec)
	}
	if stored.LoggingFilePath != logFile {
		t.Errorf("the log file is %q, want the refused %q left for the path repair", stored.LoggingFilePath, logFile)
	}
}

// TestRepairIntervalsLeavesAnIntervalItDidNotAllowAlone covers the value the
// repair is not for. No version stored an interval of zero, so one in the row
// is not lowered or raised but left for Load to refuse.
func TestRepairIntervalsLeavesAnIntervalItDidNotAllowAlone(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{"monitoring_interval_sec": 0})

	changes, err := RepairIntervals(db)
	if err != nil {
		t.Fatalf("RepairIntervals: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairIntervals changed %+v, want a zero interval left alone", changes)
	}

	_, err = Load(db)
	if err == nil || !strings.Contains(err.Error(), "monitoring interval") {
		t.Fatalf("Load = %v, want it to refuse the zero monitoring interval", err)
	}
}

// TestRepairIntervalsLeavesASetThatPassesAlone covers every installation but
// the upgraded one: nothing is lowered and the row is not written.
func TestRepairIntervalsLeavesASetThatPassesAlone(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	changes, err := RepairIntervals(db)
	if err != nil {
		t.Fatalf("RepairIntervals: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairIntervals changed %+v in a set that passes", changes)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !again.UpdatedAt.Equal(stored.UpdatedAt) {
		t.Errorf("the row was written although there was nothing to lower: %v became %v",
			stored.UpdatedAt, again.UpdatedAt)
	}
}

// TestRepairIntervalsHasNothingToDoBeforeAFirstStartup covers the empty
// database, where the row the repair looks for is not there yet.
func TestRepairIntervalsHasNothingToDoBeforeAFirstStartup(t *testing.T) {
	db := newDB(t)

	changes, err := RepairIntervals(db)
	if err != nil {
		t.Fatalf("RepairIntervals: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairIntervals changed %+v in an empty database", changes)
	}
}

// TestRepairLogLimitsLowersAStoredLimitAboveItsCeiling is the installation that
// is upgraded from a version that held the log size and age to no ceiling,
// with the size that stopped the log file and the age that removed every
// rotated one. Both come up on their ceiling rather than stopping the startup
// at Load.
func TestRepairLogLimitsLowersAStoredLimitAboveItsCeiling(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{
		"logging_file_max_size": int64(8796093022208),
		"logging_file_max_age":  999999,
	})

	_, err = Load(db)
	if err == nil {
		t.Fatal("Load accepted log limits above their ceiling, so there is nothing for the repair to do")
	}

	changes, err := RepairLogLimits(db)
	if err != nil {
		t.Fatalf("RepairLogLimits: %v", err)
	}

	want := []Change{
		{Name: "logging.file.max_size", From: "8796093022208", To: "1048576"},
		{Name: "logging.file.max_age", From: "999999", To: "3650"},
	}
	if len(changes) != len(want) {
		t.Fatalf("RepairLogLimits reported %+v, want %+v", changes, want)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Errorf("change %d is %+v, want %+v", i, changes[i], want[i])
		}
	}

	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the repair: %v", err)
	}
	if reloaded.LoggingFileMaxSize != MaxLogFileSizeMB || reloaded.LoggingFileMaxAge != MaxLogFileAgeDays {
		t.Fatalf("the log size and age are %d and %d after the repair, want %d and %d",
			reloaded.LoggingFileMaxSize, reloaded.LoggingFileMaxAge, MaxLogFileSizeMB, MaxLogFileAgeDays)
	}
}

// TestRepairLogLimitsWritesOnlyTheLimitItLowers holds the repair to its column.
// The size sits on its ceiling, which is allowed and stays, and an interval
// above the hour stays for RepairIntervals rather than being written here.
func TestRepairLogLimitsWritesOnlyTheLimitItLowers(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{
		"logging_file_max_size":   MaxLogFileSizeMB,
		"logging_file_max_age":    MaxLogFileAgeDays + 1,
		"monitoring_interval_sec": MaxIntervalSec + 1,
	})

	changes, err := RepairLogLimits(db)
	if err != nil {
		t.Fatalf("RepairLogLimits: %v", err)
	}
	if len(changes) != 1 || changes[0].Name != "logging.file.max_age" {
		t.Fatalf("RepairLogLimits reported %+v, want the log age alone", changes)
	}

	stored, err := read(db)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if stored.LoggingFileMaxSize != MaxLogFileSizeMB {
		t.Errorf("the log size is %d, want it left at %d", stored.LoggingFileMaxSize, MaxLogFileSizeMB)
	}
	if stored.LoggingFileMaxAge != MaxLogFileAgeDays {
		t.Errorf("the log age is %d, want it lowered to %d", stored.LoggingFileMaxAge, MaxLogFileAgeDays)
	}
	if stored.MonitoringIntervalSec != MaxIntervalSec+1 {
		t.Errorf("the monitoring interval is %d, want %d left for the interval repair",
			stored.MonitoringIntervalSec, MaxIntervalSec+1)
	}
}

// TestRepairLogLimitsLeavesALimitItDidNotAllowAlone covers the value the
// repair is not for. No version stored a negative log size, so one in the row
// is left for Load to refuse.
func TestRepairLogLimitsLeavesALimitItDidNotAllowAlone(t *testing.T) {
	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{"logging_file_max_size": -1})

	changes, err := RepairLogLimits(db)
	if err != nil {
		t.Fatalf("RepairLogLimits: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairLogLimits changed %+v, want a negative log size left alone", changes)
	}

	_, err = Load(db)
	if err == nil || !strings.Contains(err.Error(), "log max size") {
		t.Fatalf("Load = %v, want it to refuse the negative log size", err)
	}
}

// TestRepairLogLimitsLeavesASetThatPassesAlone covers every installation but
// the upgraded one, and the empty database of a first startup: nothing is
// lowered and the row is not written.
func TestRepairLogLimitsLeavesASetThatPassesAlone(t *testing.T) {
	db := newDB(t)

	changes, err := RepairLogLimits(db)
	if err != nil {
		t.Fatalf("RepairLogLimits on an empty database: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairLogLimits changed %+v in an empty database", changes)
	}

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	changes, err = RepairLogLimits(db)
	if err != nil {
		t.Fatalf("RepairLogLimits: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairLogLimits changed %+v in a set that passes", changes)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !again.UpdatedAt.Equal(stored.UpdatedAt) {
		t.Errorf("the row was written although there was nothing to lower: %v became %v",
			stored.UpdatedAt, again.UpdatedAt)
	}
}

// TestTheStoredTimestampComesFromTheServerAndNotTheBody covers what a save can
// be told. PUT /api/settings binds the request body onto the stored set, so
// every field of this struct that JSON names is a field a client writes, and
// the timestamp is not a setting: it is this end's account of when the row was
// last written, which is the whole of what it is read for. A body that named it
// would leave the row saying it was saved at a time nobody saved it at, and the
// account would be worth nothing to whoever reads it afterwards.
func TestTheStoredTimestampComesFromTheServerAndNotTheBody(t *testing.T) {
	db := newDB(t)

	stored, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	claimed := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

	// The body is read onto the stored set the way the handler binds it, so
	// what is held here is the struct itself rather than a copy of the rule.
	// The port travels with it to show that the body does reach the settings:
	// a body nothing at all was taken from would pass the timestamp check
	// without the field being kept out of anything.
	sent := *stored

	err = json.Unmarshal([]byte(`{"api_port":9999,"updated_at":"2000-01-01T00:00:00Z"}`), &sent)
	if err != nil {
		t.Fatalf("binding the body: %v", err)
	}

	if sent.APIPort != 9999 {
		t.Fatalf("the body reached none of the settings: the port is %d, want 9999", sent.APIPort)
	}
	if sent.UpdatedAt.Equal(claimed) {
		t.Fatalf("the body named the timestamp and it was taken: %v", sent.UpdatedAt)
	}

	before := time.Now().Truncate(time.Second)

	err = Save(db, &sent, nil)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	again, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if again.UpdatedAt.Equal(claimed) {
		t.Fatalf("the stored timestamp is the one the body named: %v", again.UpdatedAt)
	}
	if again.UpdatedAt.Before(before) {
		t.Errorf("the stored timestamp is %v, which is before the save at %v, so the save did not set it",
			again.UpdatedAt, before)
	}
}
