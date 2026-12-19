//go:build !windows

package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/settings"
)

// linkOutCase is a key file named through a symbolic link in the data
// directory, with where the links point and whether the path the process
// opens is outside the data directory once they are followed.
type linkOutCase struct {
	name string
	// links are the links made in the data directory before the save, by the
	// name of the link. {outside} in a target stands for the directory outside
	// and {data} for the data directory, both as absolute paths.
	links [][2]string
	// outsideKey puts the key in use at k.key in the directory outside, the way
	// a key that is taken rather than written would be there.
	outsideKey bool
	key        string
	out        bool
}

// linkOutCases are the ways a key file reaches outside the data directory
// through a link, and two links that stay inside it. outsideFromData is the
// directory outside as a path relative to the data directory.
func linkOutCases(outsideFromData string) []linkOutCase {
	return []linkOutCase{
		{name: "a directory linked outside", links: [][2]string{{"evil", "{outside}"}},
			key: "evil/k.key", out: true},
		{name: "a directory linked outside, reached with ..", links: [][2]string{{"evil", "{outside}"}},
			key: "keys/../evil/k.key", out: true},
		{name: "a link to a link outside", links: [][2]string{{"evil", "{outside}"}, {"evil2", "evil"}},
			key: "evil2/k.key", out: true},
		{name: "a relative link that climbs out", links: [][2]string{{"evil", outsideFromData}},
			key: "evil/k.key", out: true},
		{name: "a linked directory deeper in the path", links: [][2]string{{"keys/sub", "{outside}"}},
			key: "keys/sub/deeper/k.key", out: true},
		{name: "a key file that is a link outside", links: [][2]string{{"k.key", "{outside}/k.key"}},
			outsideKey: true, key: "k.key", out: true},
		{name: "a directory linked inside", links: [][2]string{{"inner", "keys"}},
			key: "inner/k.key", out: false},
		{name: "a directory linked inside by its absolute path", links: [][2]string{{"inner", "{data}/keys"}},
			key: "inner/k.key", out: false},
	}
}

// placeLinks makes the links of a case under data.
func placeLinks(t *testing.T, data string, outside string, links [][2]string) {
	t.Helper()

	for _, link := range links {
		target := strings.NewReplacer("{outside}", outside, "{data}", data).Replace(link[1])
		path := filepath.Join(data, filepath.FromSlash(link[0]))

		err := os.MkdirAll(filepath.Dir(path), 0o700)
		if err != nil {
			t.Fatalf("failed to make the directory of %s: %v", link[0], err)
		}

		err = os.Symlink(target, path)
		if err != nil {
			t.Fatalf("failed to link %s to %s: %v", link[0], target, err)
		}
	}
}

// outsideAndData makes a data directory and a directory beside it that is
// outside it, with the keys directory the default key file is in.
func outsideAndData(t *testing.T) (string, string) {
	t.Helper()

	parent := t.TempDir()
	outside := filepath.Join(parent, "outside")
	data := filepath.Join(parent, "data")

	for _, dir := range []string{outside, filepath.Join(data, "keys")} {
		err := os.MkdirAll(dir, 0o700)
		if err != nil {
			t.Fatalf("failed to make %s: %v", dir, err)
		}
	}

	return outside, data
}

// outsideEntries lists what is in the directory outside, so that a refusal
// can be held to having written nothing there.
func outsideEntries(t *testing.T, outside string) []string {
	t.Helper()

	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatalf("failed to read %s: %v", outside, err)
	}

	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

// checkLinkOut holds the answer to a key file of a case: one whose links lead
// outside is refused under code with the reason of a path that leaves the data
// directory, stores nothing and writes nothing outside, and one whose links
// stay inside is stored with the key in use written where they lead.
func checkLinkOut(t *testing.T, c linkOutCase, rec *httptest.ResponseRecorder, code errorCode, stored string,
	outside string, before []string, data string, cipher *crypto.Cipher) {
	t.Helper()

	if !c.out {
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
		if stored != c.key {
			t.Errorf("security_key_file = %q, want %q", stored, c.key)
		}

		requireKeyFileOpens(t, filepath.Join(data, filepath.FromSlash(c.key)), cipher)

		return
	}

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}

	answer := readRefusal(t, rec)
	if answer.Code != string(code) {
		t.Errorf("error_code = %q, want %q", answer.Code, code)
	}

	want := map[string]string{
		"reason_code":  "settings.reason.path_links_out",
		"value":        c.key,
		"setting":      keyFileWords,
		"setting_code": "settings.name.security_key_file",
	}
	for name, value := range want {
		if answer.Args[name] != value {
			t.Errorf("error_args.%s = %q, want %q", name, answer.Args[name], value)
		}
	}

	said := saidFromTheCodes(t, englishCatalog(t), want)
	if answer.Args["reason"] != said {
		t.Errorf("the reason reads\n%q\nwhile the catalog says\n%q", answer.Args["reason"], said)
	}

	if stored != settings.Defaults().SecurityKeyFile {
		t.Errorf("security_key_file = %q after a refused change", stored)
	}

	after := outsideEntries(t, outside)
	if strings.Join(after, ",") != strings.Join(before, ",") {
		t.Errorf("the directory outside holds %v after the refusal, it held %v", after, before)
	}
}

// TestSaveRefusesAKeyFileALinkLeadsOutOfTheDataDirectory is a key file named
// through a symbolic link in the data directory that points outside it. The
// save writes the key in use where the path leads, with the directories above
// it, so a link there would have this process write the key into any
// directory it may write to, and the next startup read it from there. The
// link is followed to where it ends however the path reaches it: through ..,
// through a link to a link, through a relative link and as the key file
// itself. A link that ends inside the data directory is a key file of its own.
func TestSaveRefusesAKeyFileALinkLeadsOutOfTheDataDirectory(t *testing.T) {
	for _, c := range linkOutCases("../outside") {
		t.Run(c.name, func(t *testing.T) {
			outside, data := outsideAndData(t)

			db := newSettingsDB(t)
			h, _, _, _ := newSettingsHandler(t, db)

			key, cipher := newKey(t)
			h.cipher = cipher
			h.installDir = data
			h.databaseFile = filepath.Join(data, testDatabaseFile)

			placeLinks(t, data, outside, c.links)
			if c.outsideKey {
				putKeyFile(t, filepath.Join(outside, "k.key"), key)
			}

			before := outsideEntries(t, outside)

			rec := settingsRequest(t, h, `{"security_key_file":`+jsonString(t, c.key)+`}`)

			stored, err := settings.Load(db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			checkLinkOut(t, c, rec, errSettingsRefused, stored.SecurityKeyFile, outside, before, data, cipher)
		})
	}
}

// TestSaveHoldsALinkOutToTheCaseOfTheFileSystem is a directory outside whose
// name differs from the data directory only in case. Where the file system
// tells the two apart it is another directory and the link leads out, and
// where it does not it is the data directory and the key file is inside.
func TestSaveHoldsALinkOutToTheCaseOfTheFileSystem(t *testing.T) {
	outside, data := outsideAndData(t)

	upper := filepath.Join(filepath.Dir(data), "DATA")
	insensitive := caseInsensitive(t, data)

	if !insensitive {
		err := os.Mkdir(upper, 0o700)
		if err != nil {
			t.Fatalf("failed to make %s: %v", upper, err)
		}
	}

	c := linkOutCase{links: [][2]string{{"evil", upper}}, key: "evil/k.key", out: !insensitive}

	db := newSettingsDB(t)
	h, _, _, _ := newSettingsHandler(t, db)

	_, cipher := newKey(t)
	h.cipher = cipher
	h.installDir = data
	h.databaseFile = filepath.Join(data, testDatabaseFile)

	placeLinks(t, data, outside, c.links)

	rec := settingsRequest(t, h, `{"security_key_file":"evil/k.key"}`)

	stored, err := settings.Load(db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	watched := outside
	if !insensitive {
		watched = upper
	}

	checkLinkOut(t, c, rec, errSettingsRefused, stored.SecurityKeyFile, watched, nil, data, cipher)
}

// TestSaveTakesAKeyFileInADataDirectoryThatIsALink is the installation whose
// data directory is itself a link, such as /var/lib/tunnel-manager linked onto
// another disk. The paths are held to the directory the link ends at, so the
// key files inside it are taken, an absolute link into it included.
func TestSaveTakesAKeyFileInADataDirectoryThatIsALink(t *testing.T) {
	cases := []linkOutCase{
		{name: "a key file of its own", key: "keys/other.key"},
		{name: "a directory linked inside by the path the link ends at", links: [][2]string{{"inner", "{data}/keys"}},
			key: "inner/k.key"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			outside, real := outsideAndData(t)

			data := filepath.Join(t.TempDir(), "linked")

			err := os.Symlink(real, data)
			if err != nil {
				t.Fatalf("failed to link the data directory: %v", err)
			}

			db := newSettingsDB(t)
			h, _, _, _ := newSettingsHandler(t, db)

			_, cipher := newKey(t)
			h.cipher = cipher
			h.installDir = data
			h.databaseFile = filepath.Join(data, testDatabaseFile)

			placeLinks(t, real, outside, c.links)

			rec := settingsRequest(t, h, `{"security_key_file":`+jsonString(t, c.key)+`}`)

			stored, err := settings.Load(db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			checkLinkOut(t, c, rec, errSettingsRefused, stored.SecurityKeyFile, outside, nil, real, cipher)
		})
	}
}

// TestImportRefusesAKeyFileALinkLeadsOutOfTheDataDirectory is the same key file
// carried by a settings file, which the import writes the key in use to as a
// save does.
func TestImportRefusesAKeyFileALinkLeadsOutOfTheDataDirectory(t *testing.T) {
	for _, c := range linkOutCases("{relative}") {
		t.Run(c.name, func(t *testing.T) {
			source := newTransferInstall(t)
			target := newTransferInstall(t)

			key, cipher := newKey(t)
			target.handler.hosts.cipher = cipher
			data := filepath.Dir(target.handler.databaseFile)

			outside := t.TempDir()

			err := os.MkdirAll(filepath.Join(data, "keys"), 0o700)
			if err != nil {
				t.Fatalf("failed to make the keys directory: %v", err)
			}

			relative, err := filepath.Rel(data, outside)
			if err != nil {
				t.Fatalf("failed to read %s against %s: %v", outside, data, err)
			}

			var links [][2]string
			for _, link := range c.links {
				links = append(links, [2]string{link[0], strings.ReplaceAll(link[1], "{relative}", relative)})
			}

			placeLinks(t, data, outside, links)
			if c.outsideKey {
				putKeyFile(t, filepath.Join(outside, "k.key"), key)
			}

			before := outsideEntries(t, outside)

			stored, err := settings.Load(source.db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			content := settingsOf(stored)
			content.SecurityKeyFile = c.key

			file, err := source.handler.seal(transferKindSettings, content, testExportPassword, time.Now())
			if err != nil {
				t.Fatalf("failed to seal a file: %v", err)
			}

			rec := target.call(t, target.handler.ImportSettings,
				`{"password":`+jsonString(t, testExportPassword)+`,"file":`+jsonString(t, file)+`}`) // hook:allow

			after, err := settings.Load(target.db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			checkLinkOut(t, c, rec, errImportSettingsRefused, after.SecurityKeyFile, outside, before, data, cipher)
		})
	}
}
