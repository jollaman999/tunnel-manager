//go:build !windows

package settings

import (
	"errors"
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

// danglingLinkCase is a path setting that reaches a file of the installation
// through symbolic links while that file is not there: the rollback journal
// SQLite creates for a moment on a write, and a write-ahead log that a
// checkpoint has removed. Comparing the two as files says nothing of a file that
// is not there, and the log then creates it under the name SQLite opens.
type danglingLinkCase struct {
	name    string
	links   [][2]string
	remove  string
	key     bool
	path    string
	keyPath string
	rule    error
	what    string
}

// danglingLinkCases are the ways a link reaches a file that is not there: the
// link itself, a chain of them, a directory linked back onto the data
// directory, a target that is absolute, the key file before the first key is
// written, and a .. after a linked directory, which the process takes away by
// name before it opens the path and so lands on the link beside that directory.
func danglingLinkCases() []danglingLinkCase {
	return []danglingLinkCase{
		{
			name:  "the log on the rollback journal",
			links: [][2]string{{"logs-link", "tunnel-manager.db-journal"}},
			path:  "logs-link", rule: ErrLogFileReachesFile, what: "database_journal",
		},
		{
			name:   "the log on a write-ahead log that was removed",
			links:  [][2]string{{"logs-link", "tunnel-manager.db-wal"}},
			remove: "tunnel-manager.db-wal",
			path:   "logs-link", rule: ErrLogFileReachesFile, what: "database_wal",
		},
		{
			name: "the log on the rollback journal through two links",
			links: [][2]string{
				{"logs/first", "../second"},
				{"second", "tunnel-manager.db-journal"},
			},
			path: "logs/first", rule: ErrLogFileReachesFile, what: "database_journal",
		},
		{
			name:  "the log in a directory linked onto the data directory",
			links: [][2]string{{"logs", "."}},
			path:  "logs/tunnel-manager.db-journal", rule: ErrLogFileReachesFile, what: "database_journal",
		},
		{
			name:  "the log on the rollback journal named absolute",
			links: [][2]string{{"logs-link", "<dir>/tunnel-manager.db-journal"}},
			path:  "logs-link", rule: ErrLogFileReachesFile, what: "database_journal",
		},
		{
			name:  "the key on the rollback journal",
			links: [][2]string{{"keys/other.key", "../tunnel-manager.db-journal"}},
			key:   true, path: "keys/other.key", rule: ErrKeyFileReachesFile, what: "database_journal",
		},
		{
			name: "the log on the rollback journal through a .. after a linked directory",
			links: [][2]string{
				{"logs/lk", "../keys"},
				{"logs/x", "../tunnel-manager.db-journal"},
			},
			path: "logs/lk/../x", rule: ErrLogFileReachesFile, what: "database_journal",
		},
		{
			name:    "the log on a key file that is not written yet",
			links:   [][2]string{{"logs-link", "keys/new.key"}},
			path:    "logs-link",
			keyPath: "keys/new.key",
			rule:    ErrLogFileReachesFile, what: settingNames[keyFileSetting],
		},
	}
}

// danglingLinked builds the links of c in the data directory of databaseFile
// and removes the file c says was removed. A target written as <dir> is the
// data directory, so that an absolute target names it wherever the test runs.
func danglingLinked(t *testing.T, databaseFile string, c danglingLinkCase) {
	t.Helper()

	dir := filepath.Dir(databaseFile)

	for _, link := range c.links {
		path := filepath.Join(dir, filepath.FromSlash(link[0]))
		target := strings.ReplaceAll(link[1], "<dir>", dir)

		err := os.MkdirAll(filepath.Dir(path), 0o700)
		if err != nil {
			t.Fatalf("failed to create the directory of %s: %v", link[0], err)
		}

		err = os.Symlink(target, path)
		if err != nil {
			t.Fatalf("failed to link %s to %s: %v", link[0], target, err)
		}
	}

	if c.remove != "" {
		err := os.Remove(filepath.Join(dir, c.remove))
		if err != nil {
			t.Fatalf("failed to remove %s: %v", c.remove, err)
		}
	}
}

// TestValidateFilesRefusesALinkToAFileOfTheInstallationThatIsNotThere is the
// link whose target is not there when the setting is saved. It is refused
// under the rule a link to a file that is there is refused under, naming the
// same file.
func TestValidateFilesRefusesALinkToAFileOfTheInstallationThatIsNotThere(t *testing.T) {
	for _, c := range danglingLinkCases() {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)
			danglingLinked(t, databaseFile, c)

			s := Defaults()
			if c.key {
				s.SecurityKeyFile = c.path
			} else {
				s.LoggingFilePath = c.path
			}
			if c.keyPath != "" {
				s.SecurityKeyFile = c.keyPath
			}

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
			}

			err := s.ValidateFiles(databaseFile)

			var refusal *SettingError
			if !errors.As(err, &refusal) {
				t.Fatalf("ValidateFiles let %q through: %v", c.path, err)
			}
			if refusal.Rule != c.rule || refusal.Value != c.path || refusal.Named["what"] != c.what {
				t.Errorf("ValidateFiles refused %q under %v naming %q, want %v naming %q: %v",
					refusal.Value, refusal.Rule, refusal.Named["what"], c.rule, c.what, err)
			}
		})
	}
}

// TestValidateFilesAcceptsALinkToAFileOfItsOwnThatIsNotThere is the other
// half: a link whose target is a file no other part of the installation keeps
// is a log file like any other, and a loop of links is a path nothing can be
// opened under rather than one that opens a file of the installation. A .. after
// a linked directory is taken away by name, as the process does, so the path
// below names a file in logs and not the journal beside the directory the link
// points at.
func TestValidateFilesAcceptsALinkToAFileOfItsOwnThatIsNotThere(t *testing.T) {
	cases := []struct {
		name  string
		links [][2]string
		path  string
	}{
		{"a link to a log of its own", [][2]string{{"logs-link", "logs/other.log"}}, "logs-link"},
		{"a link into a directory that is not there", [][2]string{{"logs-link", "archive/2026/x.log"}},
			"logs-link"},
		{"a loop of links", [][2]string{{"logs-link", "loop-b"}, {"loop-b", "logs-link"}}, "logs-link"},
		{"a .. after a linked directory", [][2]string{{"logs/lk", "../keys"}},
			"logs/lk/../tunnel-manager.db-journal"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)
			danglingLinked(t, databaseFile, danglingLinkCase{links: c.links})

			s := Defaults()
			s.LoggingFilePath = c.path

			err := s.ValidateFiles(databaseFile)
			if err != nil {
				t.Errorf("ValidateFiles refused a link to a file of its own: %v", err)
			}
		})
	}
}

// TestRepairPathsPutsALinkToAFileOfTheInstallationBackToItsDefault is the row
// stored while a link to a file that was not there was accepted. The startup
// has to put it back before the logger opens it, or the log creates the
// journal or the write-ahead log of the database under the name SQLite opens.
func TestRepairPathsPutsALinkToAFileOfTheInstallationBackToItsDefault(t *testing.T) {
	defaults := Defaults()

	for _, c := range danglingLinkCases() {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)
			danglingLinked(t, databaseFile, c)

			db := newDB(t)

			_, err := Load(db)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			key, log := defaults.SecurityKeyFile, defaults.LoggingFilePath
			if c.key {
				key = c.path
			} else {
				log = c.path
			}
			if c.keyPath != "" {
				key = c.keyPath
			}

			storeByHand(t, db, map[string]interface{}{
				"security_key_file": key,
				"logging_file_path": log,
			})

			changes, err := RepairPaths(db, databaseFile)
			if err != nil {
				t.Fatalf("RepairPaths: %v", err)
			}

			want := Change{Name: "logging.file.path", From: c.path, To: defaults.LoggingFilePath}
			if c.key {
				want = Change{Name: "security.key_file", From: c.path, To: defaults.SecurityKeyFile}
			}

			if len(changes) != 1 || changes[0] != want {
				t.Fatalf("RepairPaths reported %+v, want %+v", changes, want)
			}

			reloaded, err := Load(db)
			if err != nil {
				t.Fatalf("Load after the repair: %v", err)
			}

			err = reloaded.ValidateFiles(databaseFile)
			if err != nil {
				t.Errorf("the repaired set is still refused: %v", err)
			}
		})
	}
}

// TestRepairPathsPutsAnotherNameOfAFileThatIsThereBackToItsDefault is the same
// row with the file there: a symbolic link to the database file and a hard link
// to its write-ahead log, which the save refuses as files and the startup has
// to put back for the same reason.
func TestRepairPathsPutsAnotherNameOfAFileThatIsThereBackToItsDefault(t *testing.T) {
	defaults := Defaults()

	cases := []struct {
		name string
		link func(dir string) error
	}{
		{"a symbolic link to the database file", func(dir string) error {
			return os.Symlink("tunnel-manager.db", filepath.Join(dir, "logs-link"))
		}},
		{"a hard link to the write-ahead log", func(dir string) error {
			return os.Link(filepath.Join(dir, "tunnel-manager.db-wal"), filepath.Join(dir, "logs-link"))
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)

			err := c.link(filepath.Dir(databaseFile))
			if err != nil {
				t.Fatalf("failed to link logs-link: %v", err)
			}

			db := newDB(t)

			_, err = Load(db)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			storeByHand(t, db, map[string]interface{}{"logging_file_path": "logs-link"})

			changes, err := RepairPaths(db, databaseFile)
			if err != nil {
				t.Fatalf("RepairPaths: %v", err)
			}

			want := Change{Name: "logging.file.path", From: "logs-link", To: defaults.LoggingFilePath}
			if len(changes) != 1 || changes[0] != want {
				t.Errorf("RepairPaths reported %+v, want %+v", changes, want)
			}
		})
	}
}

// TestValidateFilesRefusesALinkToARotatedLog is the key file that reaches a
// name the rotation of the log file takes for a rotated log through symbolic
// links: a directory linked onto the directory of the log file, from either
// side, and a key file that is itself a link to such a name. The rotation lists
// the directory the log file is in through the links on the way to it and
// removes what it finds there under its own names, whatever the key was named
// by. A link elsewhere that leads into another directory is a file of its own.
func TestValidateFilesRefusesALinkToARotatedLog(t *testing.T) {
	cases := []struct {
		name     string
		links    [][2]string
		key, log string
		refused  bool
	}{
		{"a key in a directory linked onto the logs", [][2]string{{"logs-link", "logs"}},
			"logs-link/tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log", true},
		{"a key in a directory linked onto the logs, compressed", [][2]string{{"logs-link", "logs"}},
			"logs-link/TUNNEL-MANAGER-2000-01-01T00-00-00.000.LOG.GZ", "logs/tunnel-manager.log", true},
		{"a log in a directory linked onto the key", [][2]string{{"logs-link", "logs"}},
			"logs/tunnel-manager-2000-01-01T00-00-00.000.log", "logs-link/tunnel-manager.log", true},
		{"a key that is a link to a rotated name",
			[][2]string{{"keys/other.key", "../logs/tunnel-manager-2000-01-01T00-00-00.000.log.gz"}},
			"keys/other.key", "logs/tunnel-manager.log", true},
		{"a key in a directory linked elsewhere", [][2]string{{"logs-link", "archive"}},
			"logs-link/tunnel-manager-2000-01-01T00-00-00.000.log", "logs/tunnel-manager.log", false},
		{"a key that is a link to a name of its own",
			[][2]string{{"keys/other.key", "../logs/tunnel-manager.key"}},
			"keys/other.key", "logs/tunnel-manager.log", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkedDataDirectory(t)
			dir := filepath.Dir(databaseFile)

			for _, name := range []string{"logs", "archive"} {
				err := os.MkdirAll(filepath.Join(dir, name), 0o700)
				if err != nil {
					t.Fatalf("failed to create %s: %v", name, err)
				}
			}

			danglingLinked(t, databaseFile, danglingLinkCase{links: c.links})

			s := Defaults()
			s.SecurityKeyFile = c.key
			s.LoggingFilePath = c.log

			if err := s.Validate(); err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the files: %v", err)
			}

			err := s.ValidateFiles(databaseFile)

			if !c.refused {
				if err != nil {
					t.Errorf("ValidateFiles refused a key of its own: %v", err)
				}
				return
			}

			var refusal *SettingError
			if !errors.As(err, &refusal) {
				t.Fatalf("ValidateFiles let the key %q through beside the log %q: %v", c.key, c.log, err)
			}
			if refusal.Value != c.key || refusal.Named["setting"] != "security_key_file" ||
				!strings.Contains(err.Error(), "rotat") {
				t.Errorf("ValidateFiles refused the set as %+v: %v", refusal, err)
			}
		})
	}
}

// linkOutCase is a key file read through symbolic links in the data
// directory, and whether the links lead it out of the data directory. A
// target written as <out> is a directory outside the data directory and one
// written as <dir> the data directory, both as absolute paths.
type linkOutCase struct {
	name  string
	links [][2]string
	path  string
	out   bool
}

func linkOutCases() []linkOutCase {
	return []linkOutCase{
		{"a directory linked outside", [][2]string{{"evil", "<out>"}}, "evil/x", true},
		{"a directory linked outside, reached with ..", [][2]string{{"evil", "<out>"}}, "keys/../evil/x", true},
		{"a link to a link outside", [][2]string{{"evil", "<out>"}, {"evil2", "evil"}}, "evil2/x", true},
		{"a relative link that climbs out", [][2]string{{"evil", "../out"}}, "evil/x", true},
		{"a relative link that climbs out through a directory inside", [][2]string{{"keys/evil", "../../out"}},
			"keys/evil/x", true},
		{"a linked directory deeper in the path", [][2]string{{"keys/sub", "<out>"}}, "keys/sub/deeper/x", true},
		{"a file that is a link outside", [][2]string{{"x", "<out>/x"}}, "x", true},
		{"a file that is a link to the directory above", [][2]string{{"x", ".."}}, "x", true},
		{"a directory beside the data directory in another case", [][2]string{{"evil", "<dir>/../DATA"}},
			"evil/x", true},
		{"a directory linked inside", [][2]string{{"inner", "keys"}}, "inner/x", false},
		{"a directory linked inside by its absolute path", [][2]string{{"inner", "<dir>/keys"}}, "inner/x", false},
		{"a link that climbs out and back in", [][2]string{{"inner", "../data/keys"}}, "inner/x", false},
		{"a link onto the data directory", [][2]string{{"inner", "."}}, "inner/x", false},
		{"a loop of links", [][2]string{{"loop-a", "loop-b"}, {"loop-b", "loop-a"}}, "loop-a/x", false},
	}
}

// linkOutDirectories makes a data directory named data with the files of the
// installation in it, and a directory named out beside it, and the directory
// DATA beside both where the file system tells it from data. It returns the
// database file.
func linkOutDirectories(t *testing.T) string {
	t.Helper()

	parent := t.TempDir()
	dir := filepath.Join(parent, "data")

	for _, name := range []string{"data/keys", "out"} {
		err := os.MkdirAll(filepath.Join(parent, filepath.FromSlash(name)), 0o700)
		if err != nil {
			t.Fatalf("failed to create %s: %v", name, err)
		}
	}

	_, err := os.Stat(filepath.Join(parent, "DATA"))
	if err != nil {
		err = os.Mkdir(filepath.Join(parent, "DATA"), 0o700)
		if err != nil {
			t.Fatalf("failed to create DATA: %v", err)
		}
	}

	return filepath.Join(dir, "tunnel-manager.db")
}

// placeLinkOut makes the links of c in the data directory of databaseFile.
func placeLinkOut(t *testing.T, databaseFile string, c linkOutCase) {
	t.Helper()

	dir := filepath.Dir(databaseFile)
	out := filepath.Join(filepath.Dir(dir), "out")

	for _, link := range c.links {
		target := strings.NewReplacer("<out>", out, "<dir>", dir).Replace(link[1])
		path := filepath.Join(dir, filepath.FromSlash(link[0]))

		err := os.Symlink(target, path)
		if err != nil {
			t.Fatalf("failed to link %s to %s: %v", link[0], target, err)
		}
	}
}

// caseIgnored says whether the file system of dir takes data and DATA for one
// name.
func caseIgnored(t *testing.T, dir string) bool {
	t.Helper()

	lower, err := os.Stat(filepath.Join(filepath.Dir(dir), "data"))
	if err != nil {
		t.Fatalf("failed to look at data: %v", err)
	}

	upper, err := os.Stat(filepath.Join(filepath.Dir(dir), "DATA"))
	if err != nil {
		t.Fatalf("failed to look at DATA: %v", err)
	}

	return os.SameFile(lower, upper)
}

// TestValidateFilesRefusesAKeyFileALinkLeadsOut is a key file whose spelling
// stays in the data directory while a symbolic link on the way leads it out,
// where the save would write the key in use. The link is followed however the
// path reaches it, and a link that ends inside the data directory is a key file
// of its own. A directory beside the data directory under its name in another
// case is outside it where the file system tells the two apart.
func TestValidateFilesRefusesAKeyFileALinkLeadsOut(t *testing.T) {
	for _, c := range linkOutCases() {
		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkOutDirectories(t)
			placeLinkOut(t, databaseFile, c)

			out := c.out
			if strings.Contains(c.name, "another case") && caseIgnored(t, filepath.Dir(databaseFile)) {
				out = false
			}

			s := Defaults()
			s.SecurityKeyFile = c.path

			err := s.Validate()
			if err != nil {
				t.Fatalf("Validate refused the set, so the case is not about the links: %v", err)
			}

			err = s.ValidateFiles(databaseFile)
			if !out {
				if err != nil {
					t.Errorf("ValidateFiles refused a key file that stays inside: %v", err)
				}
				return
			}

			var refusal *SettingError
			if !errors.As(err, &refusal) || refusal.Rule != ErrPathLinksOut {
				t.Fatalf("ValidateFiles answered %q with %v, want %v", c.path, err, ErrPathLinksOut)
			}

			want := "invalid encryption key file path: " + c.path + ". It has to stay under the directory the " +
				"database file is in, and a symbolic link on the way leads it out of that directory"
			if err.Error() != want {
				t.Errorf("the refusal reads\n%q\nwant\n%q", err.Error(), want)
			}

			if refusal.Value != c.path || refusal.Values["setting"] != keyFileSetting ||
				refusal.Named["setting"] != "security_key_file" {
				t.Errorf("the refusal names %q, %v, %v", refusal.Value, refusal.Values, refusal.Named)
			}
		})
	}
}

// TestValidateFilesTakesALogALinkLeadsOut is the log file kept through a link
// out of the data directory, such as a logs directory linked onto /var/log,
// which is a common way to keep the log with the other logs of the host. The
// rule the key file is held to is not the log file's, so such an installation
// can go on saving its settings.
func TestValidateFilesTakesALogALinkLeadsOut(t *testing.T) {
	for _, c := range linkOutCases() {
		if !c.out {
			continue
		}

		t.Run(c.name, func(t *testing.T) {
			databaseFile := linkOutDirectories(t)
			placeLinkOut(t, databaseFile, c)

			s := Defaults()
			s.LoggingFilePath = c.path

			err := s.ValidateFiles(databaseFile)
			if err != nil {
				t.Errorf("ValidateFiles refused the log %q: %v", c.path, err)
			}
		})
	}
}

// TestValidateFilesTakesPathsInADataDirectoryThatIsALink is the installation
// whose data directory is itself a link, such as /var/lib/tunnel-manager
// linked onto another disk, started with -db on the link. Its paths are held
// to the directory the link ends at, so the defaults are taken, and so is a
// link inside that names the data directory by either of its two paths.
func TestValidateFilesTakesPathsInADataDirectoryThatIsALink(t *testing.T) {
	real := filepath.Dir(linkOutDirectories(t))
	linked := filepath.Join(t.TempDir(), "linked")

	err := os.Symlink(real, linked)
	if err != nil {
		t.Fatalf("failed to link the data directory: %v", err)
	}

	databaseFile := filepath.Join(linked, "tunnel-manager.db")

	placeLinkOut(t, filepath.Join(real, "tunnel-manager.db"), linkOutCase{links: [][2]string{
		{"by-real", real + "/keys"},
		{"by-link", linked + "/keys"},
		{"climbing", "../" + filepath.Base(real) + "/keys"},
	}})

	for _, path := range []string{Defaults().SecurityKeyFile, "by-real/x", "by-link/x", "climbing/x"} {
		s := Defaults()
		s.SecurityKeyFile = path

		err := s.ValidateFiles(databaseFile)
		if err != nil {
			t.Errorf("ValidateFiles refused %q in a data directory that is a link: %v", path, err)
		}
	}

	s := Defaults()
	s.SecurityKeyFile = "evil/x"
	placeLinkOut(t, filepath.Join(real, "tunnel-manager.db"), linkOutCase{links: [][2]string{{"evil", "<out>"}}})

	err = s.ValidateFiles(databaseFile)
	if !errors.Is(err, ErrPathLinksOut) {
		t.Errorf("ValidateFiles answered a link out of a data directory that is a link with %v", err)
	}
}

// TestRepairPathsLeavesAKeyFileALinkLeadsOut is the installation that keeps
// its key through a link out of the data directory, which was taken until the
// save refused it. The key there is the key the stored passwords open with,
// and a default in its place would have the startup make a new key and stop,
// so the startup comes up on the path as it was and Load reads it. The save is
// what refuses it, until the key file is moved inside.
func TestRepairPathsLeavesAKeyFileALinkLeadsOut(t *testing.T) {
	databaseFile := linkOutDirectories(t)
	placeLinkOut(t, databaseFile, linkOutCase{links: [][2]string{{"evil", "<out>"}}})

	db := newDB(t)

	_, err := Load(db)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	storeByHand(t, db, map[string]interface{}{"security_key_file": "evil/tunnel-manager.key"})

	changes, err := RepairPaths(db, databaseFile)
	if err != nil {
		t.Fatalf("RepairPaths: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("RepairPaths changed %+v", changes)
	}

	reloaded, err := Load(db)
	if err != nil {
		t.Fatalf("Load after the repair: %v", err)
	}

	if reloaded.SecurityKeyFile != "evil/tunnel-manager.key" {
		t.Errorf("the startup reads the key %q, want evil/tunnel-manager.key", reloaded.SecurityKeyFile)
	}

	err = reloaded.ValidateFiles(databaseFile)
	if !errors.Is(err, ErrPathLinksOut) {
		t.Errorf("a save of the set as it is stored is answered with %v, want %v", err, ErrPathLinksOut)
	}
}
