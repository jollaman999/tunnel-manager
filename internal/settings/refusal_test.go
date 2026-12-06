package settings

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

// refusalCase is one rule of Validate or ValidateFiles broken on purpose:
// what the refusal reads as, and what it carries for a caller that says it in
// another language.
type refusalCase struct {
	name     string
	refuse   func(t *testing.T) error
	sentence string
	rule     error
	value    string
	values   map[string]string
	named    map[string]string
}

// validated is a set of the defaults with one change, held to Validate.
func validated(edit func(s *Settings)) func(t *testing.T) error {
	return func(t *testing.T) error {
		s := Defaults()
		edit(&s)

		return s.Validate()
	}
}

// filesValidated is the same held to ValidateFiles, over a data directory
// that holds the database file, its write-ahead log and the key file.
func filesValidated(edit func(t *testing.T, s *Settings, dir string)) func(t *testing.T) error {
	return func(t *testing.T) error {
		databaseFile := linkedDataDirectory(t)

		s := Defaults()
		edit(t, &s, filepath.Dir(databaseFile))

		err := s.Validate()
		if err != nil {
			t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
		}

		return s.ValidateFiles(databaseFile)
	}
}

// linked puts a hard link named link in dir onto target.
func linked(t *testing.T, dir string, target string, link string) {
	t.Helper()

	err := os.Link(filepath.Join(dir, filepath.FromSlash(target)), filepath.Join(dir, link))
	if err != nil {
		t.Fatalf("failed to link %s to %s: %v", link, target, err)
	}
}

// absolutePath is a path the platform the test runs on reads as absolute.
func absolutePath() string {
	if runtime.GOOS == "windows" {
		return `C:\logs\tunnel-manager.log`
	}

	return "/var/log/tunnel-manager.log"
}

// refusalCases is every rule of Validate and ValidateFiles apart from the
// alert settings, whose refusals are held to theirs in alerts_test.go.
func refusalCases() []refusalCase {
	absolute := absolutePath()

	return []refusalCase{
		{
			name:     "API port",
			refuse:   validated(func(s *Settings) { s.APIPort = 0 }),
			sentence: "invalid API port: 0",
			rule:     ErrAPIPortInvalid,
			value:    "0",
		},
		{
			name:     "monitoring interval",
			refuse:   validated(func(s *Settings) { s.MonitoringIntervalSec = 3601 }),
			sentence: "invalid monitoring interval: 3601. It is in seconds, from 1 to 3600",
			rule:     ErrIntervalInvalid,
			value:    "3601",
			values:   map[string]string{"setting": "monitoring interval", "max": "3600"},
			named:    map[string]string{"setting": "monitoring_interval_sec"},
		},
		{
			name:     "reconnect max interval",
			refuse:   validated(func(s *Settings) { s.ReconnectMaxIntervalSec = 0 }),
			sentence: "invalid reconnect max interval: 0. It is in seconds, from 1 to 3600",
			rule:     ErrIntervalInvalid,
			value:    "0",
			values:   map[string]string{"setting": "reconnect max interval", "max": "3600"},
			named:    map[string]string{"setting": "reconnect_max_interval_sec"},
		},
		{
			name:     "reconcile interval",
			refuse:   validated(func(s *Settings) { s.ReconcileIntervalSec = -1 }),
			sentence: "invalid reconcile interval: -1. It is in seconds, from 1 to 3600",
			rule:     ErrIntervalInvalid,
			value:    "-1",
			values:   map[string]string{"setting": "reconcile interval", "max": "3600"},
			named:    map[string]string{"setting": "reconcile_interval_sec"},
		},
		{
			name:     "empty key file",
			refuse:   validated(func(s *Settings) { s.SecurityKeyFile = "" }),
			sentence: "the encryption key file is required",
			rule:     ErrPathRequired,
			value:    "",
			values:   map[string]string{"setting": "encryption key file"},
			named:    map[string]string{"setting": "security_key_file"},
		},
		{
			name:   "absolute key file",
			refuse: validated(func(s *Settings) { s.SecurityKeyFile = absolute }),
			sentence: "invalid encryption key file path: " + absolute + ". It is read against the directory " +
				"the database file is in, so it has to be a relative path and an absolute one is refused",
			rule:   ErrPathAbsolute,
			value:  absolute,
			values: map[string]string{"setting": "encryption key file"},
			named:  map[string]string{"setting": "security_key_file"},
		},
		{
			name:     "log level",
			refuse:   validated(func(s *Settings) { s.LoggingLevel = "loud" }),
			sentence: "invalid log level: loud",
			rule:     ErrLogLevelInvalid,
			value:    "loud",
		},
		{
			name:     "log format",
			refuse:   validated(func(s *Settings) { s.LoggingFormat = "xml" }),
			sentence: "invalid log format: xml",
			rule:     ErrLogFormatInvalid,
			value:    "xml",
		},
		{
			name:     "empty log file",
			refuse:   validated(func(s *Settings) { s.LoggingFilePath = "" }),
			sentence: "the log file is required",
			rule:     ErrPathRequired,
			value:    "",
			values:   map[string]string{"setting": "log file"},
			named:    map[string]string{"setting": "logging_file_path"},
		},
		{
			name:   "absolute log file",
			refuse: validated(func(s *Settings) { s.LoggingFilePath = absolute }),
			sentence: "invalid log file path: " + absolute + ". It is read against the directory " +
				"the database file is in, so it has to be a relative path and an absolute one is refused",
			rule:   ErrPathAbsolute,
			value:  absolute,
			values: map[string]string{"setting": "log file"},
			named:  map[string]string{"setting": "logging_file_path"},
		},
		{
			name:   "log file that climbs out",
			refuse: validated(func(s *Settings) { s.LoggingFilePath = "../outside.log" }),
			sentence: "invalid log file path: ../outside.log. It has to stay under the directory the " +
				"database file is in, so a path that climbs out of it with .. is refused",
			rule:   ErrPathClimbsOut,
			value:  "../outside.log",
			values: map[string]string{"setting": "log file"},
			named:  map[string]string{"setting": "logging_file_path"},
		},
		{
			name:     "log file that is the data directory",
			refuse:   validated(func(s *Settings) { s.LoggingFilePath = "logs/.." }),
			sentence: "invalid log file path: logs/... It names the data directory itself rather than a file in it",
			rule:     ErrPathDataDirectory,
			value:    "logs/..",
			values:   map[string]string{"setting": "log file"},
			named:    map[string]string{"setting": "logging_file_path"},
		},
		{
			name:   "colon in a name",
			refuse: func(t *testing.T) error { return validateWindowsName(logFileSetting, "app.log:stream") },
			sentence: "invalid log file path: app.log:stream. Windows reads a colon in a name as the start " +
				"of a stream of the file before it, so a path with a colon in it is refused",
			rule:   ErrPathWindowsColon,
			value:  "app.log:stream",
			values: map[string]string{"setting": "log file"},
			named:  map[string]string{"setting": "logging_file_path"},
		},
		{
			name:   "name that ends with a dot",
			refuse: func(t *testing.T) error { return validateWindowsName(keyFileSetting, "keys/key.") },
			sentence: "invalid encryption key file path: keys/key.. Windows drops a dot or a space at the " +
				"end of a name and opens the file without it, so a name that ends with one is refused",
			rule:   ErrPathWindowsEnding,
			value:  "keys/key.",
			values: map[string]string{"setting": "encryption key file"},
			named:  map[string]string{"setting": "security_key_file"},
		},
		{
			name:     "log max size",
			refuse:   validated(func(s *Settings) { s.LoggingFileMaxSize = -1 }),
			sentence: "invalid log max size: -1. It is in megabytes, from 0 to 1048576",
			rule:     ErrLogMaxSizeInvalid,
			value:    "-1",
			values:   map[string]string{"max": "1048576"},
		},
		{
			name:     "log max backups",
			refuse:   validated(func(s *Settings) { s.LoggingFileMaxBackups = -1 }),
			sentence: "invalid log max backups: -1",
			rule:     ErrLogMaxBackupsInvalid,
			value:    "-1",
		},
		{
			name:     "log max age",
			refuse:   validated(func(s *Settings) { s.LoggingFileMaxAge = 3651 }),
			sentence: "invalid log max age: 3651. It is in days, from 0 to 3650",
			rule:     ErrLogMaxAgeInvalid,
			value:    "3651",
			values:   map[string]string{"max": "3650"},
		},
		{
			name:     "UI language",
			refuse:   validated(func(s *Settings) { s.UIDefaultLanguage = "xx" }),
			sentence: "invalid UI language: xx",
			rule:     ErrLanguageUnsupported,
			value:    "xx",
		},
		{
			name:     "update check interval",
			refuse:   validated(func(s *Settings) { s.UpdateCheckIntervalHours = 0 }),
			sentence: "invalid update check interval: 0. It is in hours, from 1 to 8760",
			rule:     ErrUpdateCheckIntervalInvalid,
			value:    "0",
			values:   map[string]string{"max": "8760"},
		},
		{
			name:     "SSH connections per forward",
			refuse:   validated(func(s *Settings) { s.ForwardMaxSSHConnections = 9 }),
			sentence: "invalid SSH connections per forward: 9. It is from 1 to 8",
			rule:     ErrForwardSSHConnsInvalid,
			value:    "9",
			values:   map[string]string{"max": "8"},
		},
		{
			name:   "key file on the database file",
			refuse: filesValidated(func(t *testing.T, s *Settings, dir string) { s.SecurityKeyFile = "tunnel-manager.db" }),
			sentence: "invalid encryption key file path: tunnel-manager.db. It names the database file, " +
				"which the key would be read from and written into",
			rule:   ErrKeyFileNamesFile,
			value:  "tunnel-manager.db",
			values: map[string]string{"setting": "encryption key file", "what": "the database file"},
			named:  map[string]string{"setting": "security_key_file", "what": "database"},
		},
		{
			name: "key file linked to the write-ahead log",
			refuse: filesValidated(func(t *testing.T, s *Settings, dir string) {
				linked(t, dir, "tunnel-manager.db-wal", "key-link")
				s.SecurityKeyFile = "key-link"
			}),
			sentence: "invalid encryption key file path: key-link. It is another name of the write-ahead " +
				"log of the database file, which the key would be read from and written into",
			rule:  ErrKeyFileReachesFile,
			value: "key-link",
			values: map[string]string{"setting": "encryption key file",
				"what": "the write-ahead log of the database file"},
			named: map[string]string{"setting": "security_key_file", "what": "database_wal"},
		},
		{
			name:   "log file on the install lock",
			refuse: filesValidated(func(t *testing.T, s *Settings, dir string) { s.LoggingFilePath = "install.lock" }),
			sentence: "invalid log file path: install.lock. It names the lock an install holds while it " +
				"runs, which the log would be written into",
			rule:  ErrLogFileNamesFile,
			value: "install.lock",
			values: map[string]string{"setting": "log file",
				"what": "the lock an install holds while it runs"},
			named: map[string]string{"setting": "logging_file_path", "what": "install_lock"},
		},
		{
			name: "log file linked to the database file",
			refuse: filesValidated(func(t *testing.T, s *Settings, dir string) {
				linked(t, dir, "tunnel-manager.db", "log-link")
				s.LoggingFilePath = "log-link"
			}),
			sentence: "invalid log file path: log-link. It is another name of the database file, which " +
				"the log would be written into",
			rule:   ErrLogFileReachesFile,
			value:  "log-link",
			values: map[string]string{"setting": "log file", "what": "the database file"},
			named:  map[string]string{"setting": "logging_file_path", "what": "database"},
		},
		{
			name:   "log file on the key file",
			refuse: filesValidated(func(t *testing.T, s *Settings, dir string) { s.LoggingFilePath = s.SecurityKeyFile }),
			sentence: "invalid log file path: keys/tunnel-manager.key. It names the encryption key file, " +
				"which the log would be written into",
			rule:   ErrLogFileNamesFile,
			value:  "keys/tunnel-manager.key",
			values: map[string]string{"setting": "log file", "what": "the encryption key file"},
			named:  map[string]string{"setting": "logging_file_path", "what": "security_key_file"},
		},
		{
			name: "log file linked to the key file",
			refuse: filesValidated(func(t *testing.T, s *Settings, dir string) {
				linked(t, dir, "keys/tunnel-manager.key", "log-link")
				s.LoggingFilePath = "log-link"
			}),
			sentence: "invalid log file path: log-link. It is another name of the encryption key file, " +
				"which the log would be written into",
			rule:   ErrLogFileReachesFile,
			value:  "log-link",
			values: map[string]string{"setting": "log file", "what": "the encryption key file"},
			named:  map[string]string{"setting": "logging_file_path", "what": "security_key_file"},
		},
	}
}

// TestARefusalReadsAsItsSentence holds every refusal to the sentence it is
// written with, word for word. The log, the command line and the reason the
// API answers with carry it, and a script may have been written against it.
func TestARefusalReadsAsItsSentence(t *testing.T) {
	for _, c := range refusalCases() {
		t.Run(c.name, func(t *testing.T) {
			err := c.refuse(t)
			if err == nil {
				t.Fatalf("nothing was refused, want %q", c.sentence)
			}

			if err.Error() != c.sentence {
				t.Errorf("the refusal reads\n%q\nwant\n%q", err.Error(), c.sentence)
			}
		})
	}
}

// TestARefusalNamesItsRuleAndValues holds every refusal to the rule it broke
// and the values its sentence is written with, which are what the API names
// the refusal by for a screen in another language. A value the package itself
// words has to be named as well, or the screen has nothing to say it by.
func TestARefusalNamesItsRuleAndValues(t *testing.T) {
	for _, c := range refusalCases() {
		t.Run(c.name, func(t *testing.T) {
			err := c.refuse(t)

			var refused *SettingError
			if !errors.As(err, &refused) {
				t.Fatalf("the refusal is not a SettingError: %v", err)
			}

			if !errors.Is(err, c.rule) || refused.Rule != c.rule {
				t.Errorf("the refusal is under %v, want %v", refused.Rule, c.rule)
			}

			if refused.Value != c.value {
				t.Errorf("the refusal names the value %q, want %q", refused.Value, c.value)
			}

			if len(refused.Values) != 0 || len(c.values) != 0 {
				if !reflect.DeepEqual(refused.Values, c.values) {
					t.Errorf("the refusal is written with %v, want %v", refused.Values, c.values)
				}
			}

			if len(refused.Named) != 0 || len(c.named) != 0 {
				if !reflect.DeepEqual(refused.Named, c.named) {
					t.Errorf("the refusal names %v, want %v", refused.Named, c.named)
				}
			}

			for name := range refused.Named {
				if refused.Values[name] == "" {
					t.Errorf("the refusal names %q and carries no words for it", name)
				}
			}
		})
	}
}
