package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/settings"
)

// reasonPhrase is what a token made without read is told in place of a reason
// that names where the installation is or what it goes out through.
const reasonPhrase = "a reason not shown to a token made without the read scope"

// checkReasonWithheld holds a refusal answered to a token made without read:
// it has the code and the status a session is answered with, the phrase where
// the reason goes, and none of secrets anywhere.
func checkReasonWithheld(t *testing.T, rec *httptest.ResponseRecorder, status int, code string,
	reasonCode string, secrets ...string) {
	t.Helper()

	if rec.Code != status {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, status, rec.Body.String())
	}

	for _, secret := range secrets {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the answer tells a token without read %q: %s", secret, rec.Body.String())
		}
	}

	got, args := refusalOf(t, rec)
	if got != code || args["reason"] != reasonPhrase || args["reason_code"] != reasonCode {
		t.Errorf("answered under %q with %v, want %q with the phrase under %q", got, args, code, reasonCode)
	}

	if said := englishCatalog(t)["answer."+reasonCode+".text"]; said != reasonPhrase {
		t.Errorf("the screen says %q for %s, want %q", said, reasonCode, reasonPhrase)
	}
}

// checkReasonTold holds the same refusal answered to a session or to a token
// made with read, which are told the reason whole.
func checkReasonTold(t *testing.T, rec *httptest.ResponseRecorder, status int, code string, reason string) {
	t.Helper()

	if rec.Code != status {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, status, rec.Body.String())
	}

	got, args := refusalOf(t, rec)
	if got != code || !strings.Contains(args["reason"], reason) || args["reason_code"] != "" {
		t.Errorf("answered under %q with %v, want %q with a reason that has %q", got, args, code, reason)
	}
}

// withScopes serves a request the way one that carries a token with scopes is
// served, or the way one of a session is with none.
func withScopes(scopes string, handler func(*echo.Context) error) func(*echo.Context) error {
	return func(c *echo.Context) error {
		if scopes != "" {
			c.Set(contextTokenScopesKey, scopes)
		}

		return handler(c)
	}
}

// TestAKeyFileRefusalKeepsTheDirectoryFromATokenThatCannotRead asks for a key
// file path that is taken. What is wrong with what is there is said with the
// data directory in front, which a token made without read is refused by
// GET /api/settings.
func TestAKeyFileRefusalKeepsTheDirectoryFromATokenThatCannotRead(t *testing.T) {
	another, _ := newKey(t)

	taken := map[string]func(t *testing.T, dir string){
		"a directory":      func(t *testing.T, dir string) { putKeyFile(t, filepath.Join(dir, "taken", "in"), another) },
		"another key":      func(t *testing.T, dir string) { putKeyFile(t, filepath.Join(dir, "taken"), another) },
		"something else":   func(t *testing.T, dir string) { putKeyFile(t, filepath.Join(dir, "taken"), []byte("notes")) },
		"below a file":     func(t *testing.T, dir string) { putKeyFile(t, filepath.Join(dir, "taken"), another) },
		"spelled with a .": func(t *testing.T, dir string) { putKeyFile(t, filepath.Join(dir, "taken"), another) },
	}
	paths := map[string]string{"below a file": "taken/key", "spelled with a .": "./taken"}

	for name, put := range taken {
		path := paths[name]
		if path == "" {
			path = "taken"
		}

		save := func(t *testing.T, scopes string) (*httptest.ResponseRecorder, string) {
			db := newSettingsDB(t)
			h, _, _, _ := newSettingsHandler(t, db)
			_, h.cipher = newKey(t)
			h.installDir = t.TempDir()
			put(t, h.installDir)

			req := httptest.NewRequest(http.MethodPut, "/api/settings",
				strings.NewReader(`{"security_key_file":`+jsonString(t, path)+`}`))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
			rec := httptest.NewRecorder()

			err := withScopes(scopes, h.UpdateSettings)(echo.New().NewContext(req, rec))
			if err != nil {
				t.Fatalf("the handler returned error: %v", err)
			}

			return rec, h.installDir
		}

		bring := func(t *testing.T, scopes string) (*httptest.ResponseRecorder, string) {
			source := newTransferInstall(t)
			target := newTransferInstall(t)
			_, target.handler.hosts.cipher = newKey(t)
			dir := filepath.Dir(target.handler.databaseFile)
			put(t, dir)

			stored, err := settings.Load(source.db)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			content := settingsOf(stored)
			content.SecurityKeyFile = path

			file, err := source.handler.seal(transferKindSettings, content, testExportPassword, time.Now())
			if err != nil {
				t.Fatalf("failed to seal a file: %v", err)
			}

			return target.call(t, withScopes(scopes, target.handler.ImportSettings),
				`{"password":`+jsonString(t, testExportPassword)+`,"file":`+jsonString(t, file)+`}`), dir // hook:allow
		}

		calls := []struct {
			name string
			ask  func(*testing.T, string) (*httptest.ResponseRecorder, string)
			code errorCode
		}{
			{"a save", save, keyFileAnotherKeyCode},
			{"an import", bring, importKeyFileAnotherKeyCode},
		}

		for _, call := range calls {
			t.Run(call.name+" over "+name, func(t *testing.T) {
				rec, dir := call.ask(t, TokenScopeSettings+","+TokenScopeTransfer)
				if strings.Contains(rec.Body.String(), dir) {
					t.Errorf("the answer tells a token without read the data directory: %s", rec.Body.String())
				}

				// A path below a file cannot be looked at or written at all,
				// which is answered with no reason to anybody.
				if name == "below a file" {
					return
				}

				checkReasonWithheld(t, rec, http.StatusBadRequest, string(call.code),
					"settings.security_key_file.reason_withheld", dir)

				for _, scopes := range []string{"", TokenScopeRead + "," + TokenScopeSettings + "," + TokenScopeTransfer} {
					rec, dir = call.ask(t, scopes)
					checkReasonTold(t, rec, http.StatusBadRequest, string(call.code), dir)
				}
			})
		}
	}
}

// TestAnUpdateThatFailsKeepsTheReasonFromATokenThatCannotRead is a look and a
// start of an install that fail on something that names what is around this
// installation: the proxy the way out goes through, the executable.
func TestAnUpdateThatFailsKeepsTheReasonFromATokenThatCannotRead(t *testing.T) {
	const (
		proxy      = "proxyconnect tcp: dial tcp 192.0.2.7:3128: connect: connection refused"
		executable = "failed to run /opt/tunnel-manager/tunnel-manager with -install: permission denied"
	)

	ask := func(t *testing.T, scopes string, start bool) *httptest.ResponseRecorder {
		t.Helper()

		call := &updateCall{
			latest:      install.Latest{Tag: "v3.7.5", Newer: true, Comparable: true},
			installable: true,
			startErr:    errors.New(executable),
		}
		h, logs := call.handler(t, nil)

		target, body, handler, logged := "/api/update/check", "", h.CheckUpdate, proxy
		if start {
			h.Look(context.Background())

			target, handler, logged = "/api/update/install", h.InstallUpdate, executable
			body = `{"password":` + jsonString(t, hostKeyAccountPassword) + `}`
		} else {
			call.checkErr = errors.New(proxy)
		}

		c, rec := updateRequest(t, target, body, true)

		err := withScopes(scopes, handler)(c)
		if err != nil {
			t.Fatalf("the handler returned error: %v", err)
		}

		// Whoever is answered, the reason is in the log.
		found := false
		for _, line := range logs.All() {
			for _, value := range line.ContextMap() {
				found = found || value == logged
			}
		}
		if !found {
			t.Errorf("the log does not carry %q", logged)
		}

		return rec
	}

	calls := []struct {
		name   string
		start  bool
		status int
		code   string
		reason string
	}{
		{"a look", false, http.StatusBadGateway, "update.check_failed", proxy},
		{"the start of an install", true, http.StatusInternalServerError, "update.install_failed", executable},
	}

	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			rec := ask(t, TokenScopeOperations, call.start)
			checkReasonWithheld(t, rec, call.status, call.code, "update.reason_withheld",
				"192.0.2.7", "3128", "/opt/tunnel-manager")

			for _, scopes := range []string{"", TokenScopeRead + "," + TokenScopeOperations} {
				checkReasonTold(t, ask(t, scopes, call.start), call.status, call.code, call.reason)
			}
		})
	}
}
