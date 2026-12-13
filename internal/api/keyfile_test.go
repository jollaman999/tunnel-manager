package api

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/settings"
)

// The codes a save and an import answer a key file they cannot use with. They
// are spelled out rather than named by their constants, because they are what
// a script reads and what the screens translate from.
const (
	keyFileAnotherKeyCode       errorCode = "settings.security_key_file.another_key"
	keyFileWriteFailedCode      errorCode = "settings.security_key_file.write_failed"
	importKeyFileAnotherKeyCode errorCode = "import.settings.security_key_file.another_key"
)

// newKey returns a fresh key and the cipher built from it, so that a test can
// put that very key, or another one, where a key file is looked for.
func newKey(t *testing.T) ([]byte, *crypto.Cipher) {
	t.Helper()

	key := make([]byte, crypto.KeySize)

	_, err := io.ReadFull(rand.Reader, key)
	if err != nil {
		t.Fatalf("failed to make a key: %v", err)
	}

	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("failed to build a cipher: %v", err)
	}

	return key, cipher
}

// putKeyFile writes what as the file at path, the way an operator or another
// installation would have left it there.
func putKeyFile(t *testing.T, path string, what []byte) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0700)
	if err != nil {
		t.Fatalf("failed to make the key directory: %v", err)
	}

	err = os.WriteFile(path, what, 0600)
	if err != nil {
		t.Fatalf("failed to write the key file: %v", err)
	}
}

// requireKeyFileOpens holds the file at path to the key cipher was built from:
// a value sealed with cipher has to open with the key the file holds, which is
// what the next startup reads the stored passwords with.
func requireKeyFileOpens(t *testing.T, path string, cipher *crypto.Cipher) {
	t.Helper()

	held, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no key file at %s: %v", path, err)
	}

	read, err := crypto.NewCipher(held)
	if err != nil {
		t.Fatalf("the file at %s is no key: %v", path, err)
	}

	sealed, err := cipher.Encrypt("stored password")
	if err != nil {
		t.Fatalf("failed to seal: %v", err)
	}

	opened, err := read.Decrypt(sealed)
	if err != nil || opened != "stored password" {
		t.Fatalf("the key at %s does not open what the key in use sealed: %q, %v", path, opened, err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("failed to look at the key file: %v", err)
		}

		if perm := info.Mode().Perm(); perm != 0600 {
			t.Errorf("the key file at %s has permission %#o, want 0600", path, perm)
		}
	}
}

// caseInsensitive says whether the file system dir is on takes two spellings
// that differ in case for one name.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()

	probe := filepath.Join(dir, "case-probe")

	err := os.WriteFile(probe, nil, 0600)
	if err != nil {
		t.Fatalf("failed to write a probe: %v", err)
	}

	defer os.Remove(probe)

	_, err = os.Stat(filepath.Join(dir, "CASE-PROBE"))

	return err == nil
}

// keyFileCase is one save that moves the key file, with what is already at the
// paths it names and how the save is to be answered.
type keyFileCase struct {
	name string
	// present is what is put under the data directory before the save, by
	// path. nil stands for the key in use and any other value for itself.
	present map[string][]byte
	body    string
	status  int
	code    errorCode
	// stored is the key file the settings are left naming.
	stored string
	// opens are the files that have to hold the key in use afterwards.
	opens []string
	// untouched are the files of present that have to be left as they were.
	untouched []string
}

func keyFileCases(t *testing.T, dir string) []keyFileCase {
	t.Helper()

	anotherKey, _ := newKey(t)

	cases := []keyFileCase{
		{
			name:   "a key file where there is none",
			body:   `{"security_key_file":"keys/other.key"}`,
			status: http.StatusOK,
			stored: "keys/other.key",
			opens:  []string{"keys/other.key"},
		},
		{
			name:   "a key file in a directory there is not yet",
			body:   `{"security_key_file":"secrets/deeper/other.key"}`,
			status: http.StatusOK,
			stored: "secrets/deeper/other.key",
			opens:  []string{"secrets/deeper/other.key"},
		},
		{
			name:      "a key file that holds another key",
			present:   map[string][]byte{"keys/other.key": anotherKey},
			body:      `{"security_key_file":"keys/other.key"}`,
			status:    http.StatusBadRequest,
			code:      keyFileAnotherKeyCode,
			stored:    settings.Defaults().SecurityKeyFile,
			untouched: []string{"keys/other.key"},
		},
		{
			name:      "a file that is no key",
			present:   map[string][]byte{"keys/other.key": []byte("not a key")},
			body:      `{"security_key_file":"keys/other.key"}`,
			status:    http.StatusBadRequest,
			code:      keyFileAnotherKeyCode,
			stored:    settings.Defaults().SecurityKeyFile,
			untouched: []string{"keys/other.key"},
		},
		{
			name:    "a key file that holds the key in use",
			present: map[string][]byte{"keys/other.key": nil},
			body:    `{"security_key_file":"keys/other.key"}`,
			status:  http.StatusOK,
			stored:  "keys/other.key",
			opens:   []string{"keys/other.key"},
		},
		{
			name:    "the key file in use under another spelling",
			present: map[string][]byte{"keys/tunnel-manager.key": nil},
			body:    `{"security_key_file":"./keys/tunnel-manager.key"}`,
			status:  http.StatusOK,
			stored:  "./keys/tunnel-manager.key",
			opens:   []string{"keys/tunnel-manager.key"},
		},
		{
			name:      "a key file that holds another key, with another setting",
			present:   map[string][]byte{"keys/other.key": anotherKey},
			body:      `{"security_key_file":"keys/other.key","monitoring_interval_sec":20}`,
			status:    http.StatusBadRequest,
			code:      keyFileAnotherKeyCode,
			stored:    settings.Defaults().SecurityKeyFile,
			untouched: []string{"keys/other.key"},
		},
		{
			name:   "an absolute key file",
			body:   `{"security_key_file":` + jsonString(t, filepath.Join(dir, "keys", "other.key")) + `}`,
			status: http.StatusBadRequest,
			code:   errSettingsRefused,
			stored: settings.Defaults().SecurityKeyFile,
		},
		{
			name:   "a key file with a setting that is refused",
			body:   `{"security_key_file":"keys/other.key","logging_level":"chatty"}`,
			status: http.StatusBadRequest,
			code:   errSettingsRefused,
			stored: settings.Defaults().SecurityKeyFile,
		},
	}

	// A spelling that differs in case is the file that is there where the
	// file system takes it to be, and a file of its own where it does not.
	upper := keyFileCase{
		name:    "a key file that holds another key, spelled in another case",
		present: map[string][]byte{"keys/other.key": anotherKey},
		body:    `{"security_key_file":"keys/OTHER.key"}`,
	}

	if caseInsensitive(t, dir) {
		upper.status = http.StatusBadRequest
		upper.code = keyFileAnotherKeyCode
		upper.stored = settings.Defaults().SecurityKeyFile
		upper.untouched = []string{"keys/other.key"}
	} else {
		upper.status = http.StatusOK
		upper.stored = "keys/OTHER.key"
		upper.opens = []string{"keys/OTHER.key"}
		upper.untouched = []string{"keys/other.key"}
	}

	return append(cases, upper)
}

// placeKeyFiles puts what a case names under dir, the key in use for nil.
func placeKeyFiles(t *testing.T, dir string, present map[string][]byte, inUse []byte) {
	t.Helper()

	for path, what := range present {
		if what == nil {
			what = inUse
		}

		putKeyFile(t, filepath.Join(dir, filepath.FromSlash(path)), what)
	}
}

// checkKeyFileCase holds what a save or an import left to what the case says.
func checkKeyFileCase(t *testing.T, c keyFileCase, rec *httptest.ResponseRecorder, dir string,
	inUse []byte, cipher *crypto.Cipher, stored *settings.Settings, code errorCode) {
	t.Helper()

	if rec.Code != c.status {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, c.status, rec.Body.String())
	}

	if c.status != http.StatusOK {
		if got := errorCodeOf(t, rec); got != code {
			t.Errorf("error_code = %q, want %q", got, code)
		}
	}

	if stored.SecurityKeyFile != c.stored {
		t.Errorf("security_key_file = %q, want %q", stored.SecurityKeyFile, c.stored)
	}

	if c.status != http.StatusOK && stored.MonitoringIntervalSec != settings.Defaults().MonitoringIntervalSec {
		t.Errorf("a refused save stored the monitoring interval %d", stored.MonitoringIntervalSec)
	}

	for _, path := range c.opens {
		requireKeyFileOpens(t, filepath.Join(dir, filepath.FromSlash(path)), cipher)
	}

	for _, path := range c.untouched {
		want := c.present[path]
		if want == nil {
			want = inUse
		}

		held, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil || !bytes.Equal(held, want) {
			t.Errorf("the file at %s was changed: %v", path, err)
		}
	}

	if c.status != http.StatusOK && len(c.present) == 0 {
		_, err := os.Stat(filepath.Join(dir, "keys", "other.key"))
		if err == nil {
			t.Errorf("a refused save wrote a key file")
		}
	}
}

// TestSaveLeavesTheKeyInUseWhereTheKeyFileMoves is a save of
// security_key_file. The next startup reads its key from the path stored, and
// a path with no file there has it make a new key that opens none of the stored
// passwords, which stops it. So the save puts the key in use there, takes a file
// that holds that key already, and refuses one that holds anything else.
func TestSaveLeavesTheKeyInUseWhereTheKeyFileMoves(t *testing.T) {
	for _, c := range keyFileCases(t, t.TempDir()) {
		t.Run(c.name, func(t *testing.T) {
			db := newSettingsDB(t)
			h, _, _, _ := newSettingsHandler(t, db)

			key, cipher := newKey(t)
			h.cipher = cipher
			h.installDir = t.TempDir()

			if c.name == "an absolute key file" {
				c.body = `{"security_key_file":` + jsonString(t, filepath.Join(h.installDir, "keys", "other.key")) + `}`
			}

			placeKeyFiles(t, h.installDir, c.present, key)

			rec := settingsRequest(t, h, c.body)

			stored, err := settings.Load(db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			checkKeyFileCase(t, c, rec, h.installDir, key, cipher, stored, c.code)
		})
	}
}

// TestImportLeavesTheKeyInUseWhereTheKeyFileMoves is the same for a settings
// file, which names security_key_file as a save does.
func TestImportLeavesTheKeyInUseWhereTheKeyFileMoves(t *testing.T) {
	for _, c := range keyFileCases(t, t.TempDir()) {
		if c.name == "an absolute key file" || c.name == "a key file with a setting that is refused" {
			// An import puts an absolute path back to the default rather
			// than refusing it, and answers a refused setting under its own
			// code, both of which the transfer tests hold it to.
			continue
		}

		t.Run(c.name, func(t *testing.T) {
			source := newTransferInstall(t)
			target := newTransferInstall(t)

			key, cipher := newKey(t)
			target.handler.hosts.cipher = cipher
			dir := filepath.Dir(target.handler.databaseFile)

			placeKeyFiles(t, dir, c.present, key)

			stored, err := settings.Load(source.db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			content := settingsOf(stored)

			var asked map[string]interface{}

			err = json.Unmarshal([]byte(c.body), &asked)
			if err != nil {
				t.Fatalf("failed to read the body of the case: %v", err)
			}

			content.SecurityKeyFile = asked["security_key_file"].(string)
			if interval, named := asked["monitoring_interval_sec"]; named {
				content.MonitoringIntervalSec = int(interval.(float64))
			}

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

			code := c.code
			if code == keyFileAnotherKeyCode {
				code = importKeyFileAnotherKeyCode
			}

			checkKeyFileCase(t, c, rec, dir, key, cipher, after, code)
		})
	}
}

// TestSaveStoresNoKeyFileItCouldNotWrite is a key file whose directory this
// process may not write to. The save is refused before it commits, so the
// stored path stays one the next startup finds the key at.
func TestSaveStoresNoKeyFileItCouldNotWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a directory is kept from being written to by its mode on Unix")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes into a directory whatever its mode")
	}

	db := newSettingsDB(t)
	h, _, _, _ := newSettingsHandler(t, db)

	_, cipher := newKey(t)
	h.cipher = cipher
	h.installDir = t.TempDir()

	locked := filepath.Join(h.installDir, "locked")

	err := os.Mkdir(locked, 0500)
	if err != nil {
		t.Fatalf("failed to make the directory: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })

	rec := settingsRequest(t, h, `{"security_key_file":"locked/other.key"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}
	if code := errorCodeOf(t, rec); code != keyFileWriteFailedCode {
		t.Errorf("error_code = %q, want %q", code, keyFileWriteFailedCode)
	}

	stored, err := settings.Load(db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}
	if stored.SecurityKeyFile != settings.Defaults().SecurityKeyFile {
		t.Errorf("security_key_file = %q after a save that could not write the key", stored.SecurityKeyFile)
	}
}
