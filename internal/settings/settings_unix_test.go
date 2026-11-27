//go:build !windows

package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheWindowsNameRuleIsNotAppliedHere is the platform the rule is not for.
// Outside Windows a name that ends with a dot or a space, or that has a colon
// in it, is a file of its own and not another spelling of the database file,
// so it is stored like any other name and is not a file of the installation.
func TestTheWindowsNameRuleIsNotAppliedHere(t *testing.T) {
	paths := []string{
		"tunnel-manager.db.",
		"tunnel-manager.db ",
		"keys/tunnel-manager.key ",
		"tunnel-manager.db::$DATA",
		"a:b.log",
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			s := Defaults()
			s.LoggingFilePath = path

			err := s.Validate()
			if err != nil {
				t.Fatalf("Validate refused %q: %v", path, err)
			}

			err = s.ValidateFiles(testDatabaseFile)
			if err != nil {
				t.Errorf("ValidateFiles refused %q: %v", path, err)
			}
		})
	}
}

// TestValidateFilesRefusesASymbolicLinkToAFileOfTheInstallation is the link
// that is made without being allowed to write into the directory of its
// target: a symbolic link to the database file, and a directory linked back
// onto the data directory, which makes every file of the installation a file
// under it.
func TestValidateFilesRefusesASymbolicLinkToAFileOfTheInstallation(t *testing.T) {
	cases := []struct {
		name   string
		link   string
		target string
		path   string
	}{
		{"a link to the database file", "logs-link", "tunnel-manager.db", "logs-link"},
		{"a directory linked onto the data directory", "logs", ".", "logs/tunnel-manager.db"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)
			dir := filepath.Dir(databaseFile)

			err := os.Symlink(c.target, filepath.Join(dir, c.link))
			if err != nil {
				t.Fatalf("failed to link %s to %s: %v", c.link, c.target, err)
			}

			s := Defaults()
			s.LoggingFilePath = c.path

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
			}

			err = s.ValidateFiles(databaseFile)
			if err == nil || !strings.Contains(err.Error(), "the database file") {
				t.Errorf("ValidateFiles let the log %q through onto the database file: %v", c.path, err)
			}
		})
	}
}
