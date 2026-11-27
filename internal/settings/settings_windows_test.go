//go:build windows

package settings

import (
	"errors"
	"strings"
	"testing"
)

// TestValidateRefusesAWindowsSpellingOfAnotherFile is the rule on the platform
// it is for. Each of these opens the database file or the key file on Windows,
// and a log stored on one of them writes into that file at the next start.
func TestValidateRefusesAWindowsSpellingOfAnotherFile(t *testing.T) {
	paths := []string{
		"tunnel-manager.db.",
		"tunnel-manager.db ",
		`keys\tunnel-manager.key `,
		"keys/tunnel-manager.key ",
		"tunnel-manager.db::$DATA",
	}

	for _, path := range paths {
		t.Run("log "+path, func(t *testing.T) {
			s := Defaults()
			s.LoggingFilePath = path

			err := s.Validate()
			if err == nil || !strings.Contains(err.Error(), logFileSetting) {
				t.Errorf("Validate let logging.file.path %q through: %v", path, err)
			}
			if !errors.Is(err, ErrWindowsName) {
				t.Errorf("the refusal of %q is not ErrWindowsName: %v", path, err)
			}
		})

		t.Run("key "+path, func(t *testing.T) {
			s := Defaults()
			s.SecurityKeyFile = path

			err := s.Validate()
			if err == nil || !strings.Contains(err.Error(), keyFileSetting) {
				t.Errorf("Validate let security.key_file %q through: %v", path, err)
			}
		})
	}
}

// TestAnAbsolutePathIsNotRefusedAsAWindowsName is the drive letter, whose colon
// the Windows rule would also catch. It is refused as absolute, which is what
// it is, so that an import names the reason that applies.
func TestAnAbsolutePathIsNotRefusedAsAWindowsName(t *testing.T) {
	s := Defaults()
	s.LoggingFilePath = `C:\tunnel-manager\x.log`

	err := s.Validate()
	if err == nil {
		t.Fatalf("Validate let the absolute %q through", s.LoggingFilePath)
	}
	if errors.Is(err, ErrWindowsName) {
		t.Errorf("the absolute %q is refused as a Windows name: %v", s.LoggingFilePath, err)
	}
}

// TestRepairPathsPutsAStoredWindowsSpellingBackToItsDefault is the
// installation that stored one of those names while it was accepted. The
// startup comes up on the default, as it does for a path outside the
// installation, rather than refusing to start on a row it can no longer read.
func TestRepairPathsPutsAStoredWindowsSpellingBackToItsDefault(t *testing.T) {
	defaults := Defaults()

	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{
		"logging_file_path": "tunnel-manager.db.",
	})

	changes, err := RepairPaths(db, testDatabaseFile)
	if err != nil {
		t.Fatalf("RepairPaths: %v", err)
	}

	if len(changes) != 1 || changes[0].Name != "logging.file.path" ||
		changes[0].From != "tunnel-manager.db." || changes[0].To != defaults.LoggingFilePath {
		t.Fatalf("RepairPaths reported %+v, want the log put back to %s", changes, defaults.LoggingFilePath)
	}

	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the repair: %v", err)
	}

	if reloaded.LoggingFilePath != defaults.LoggingFilePath {
		t.Errorf("the stored log file is %q, want %q", reloaded.LoggingFilePath, defaults.LoggingFilePath)
	}
}
