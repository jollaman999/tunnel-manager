package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-playground/validator/v10"
	"github.com/jollaman999/tunnel-manager/internal/alert"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// The code and the scope a token that cannot read is refused with when it
// would send the alerts somewhere new. They are written out as strings, so
// that what a script matches on is what is held still.
const (
	alertTargetScopeCode = "auth.token.scope_missing"
	alertTargetScope     = "read"
)

// attackerWebhook is an address a token that cannot read would point the
// alerts at, to read there what every down and up carries.
const attackerWebhook = "http://attacker.example/x"

// alertTargetServer is the settings save, the two test presses and the import
// of the settings served the way main serves them, behind the session
// middleware, on one installation, with a session to make tokens with.
type alertTargetServer struct {
	install  *transferInstall
	settings *SettingsHandler
	e        *echo.Echo
	cookies  []*http.Cookie
}

func newAlertTargetServer(t *testing.T) *alertTargetServer {
	t.Helper()

	install := newTransferInstall(t)

	startup, err := settings.Load(install.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	logger := zap.NewNop()
	h := NewSettingsHandler(install.db, logger, zap.NewAtomicLevelAt(zapcore.InfoLevel), &recordedGormLevel{},
		*startup, t.TempDir(), testDatabaseFile, install.cipher, alert.NewSender(logger, install.cipher), nil)

	e := echo.New()
	e.Validator = &testValidator{validator: validator.New()}

	authHandler := NewAuthHandler(install.db, zap.NewNop(), "")

	g := e.Group("/api")
	g.Use(authHandler.RequireSession())
	g.POST("/login", authHandler.Login)
	g.POST("/token", authHandler.CreateToken)
	g.PUT("/settings", h.UpdateSettings)
	g.POST("/settings/alert/test-webhook", h.TestAlertWebhook)
	g.POST("/settings/alert/test-smtp", h.TestAlertSMTP)
	g.POST("/import/settings", install.handler.ImportSettings)

	cookies := csrfLoginCookies(t, e, loginBody(t, testUsername, testPassword))

	return &alertTargetServer{install: install, settings: h, e: e, cookies: cookies}
}

// token makes a token with the scopes given, named after them, since two
// tokens do not share a name.
func (s *alertTargetServer) token(t *testing.T, scopes ...string) string {
	t.Helper()

	rec := do(s.e, http.MethodPost, "/api/token",
		`{"name":`+jsonString(t, strings.Join(scopes, "+"))+`,"scopes":["`+strings.Join(scopes, `","`)+`"],"account_password":`+jsonString(t, testPassword)+`}`, // hook:allow
		s.cookies...)
	if rec.Code != http.StatusCreated {
		t.Fatalf("the creation of the token answered %d, want 201: %s", rec.Code, rec.Body.String())
	}

	var created tokenCreated

	err := json.Unmarshal(decodeTokenAnswer(t, rec).Data, &created)
	if err != nil {
		t.Fatalf("failed to read the created token: %v", err)
	}

	return created.Token
}

// send sends one request with the token given, or with the session when token
// is empty.
func (s *alertTargetServer) send(method, target, body, token string) *httptest.ResponseRecorder {
	if token == "" {
		return do(s.e, method, target, body, s.cookies...)
	}

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	req.Header.Set(echo.HeaderAuthorization, "Bearer "+token)

	rec := httptest.NewRecorder()
	s.e.ServeHTTP(rec, req)

	return rec
}

// store puts what an operator left in place, through change.
func (s *alertTargetServer) store(t *testing.T, change func(st *settings.Settings)) {
	t.Helper()

	storeSettings(t, s.install.db, s.settings, change)
}

// stored reads the settings back in the clear.
func (s *alertTargetServer) stored(t *testing.T) *settings.Settings {
	t.Helper()

	st, err := settings.LoadOpened(s.install.db, s.install.cipher)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	return st
}

// requireReadRefusal fails unless the answer is the 403 of a token that lacks
// read, under the route it was sent to.
func requireReadRefusal(t *testing.T, what string, rec *httptest.ResponseRecorder, method, path string) {
	t.Helper()

	if rec.Code != http.StatusForbidden {
		t.Fatalf("%s answered %d, want 403: %s", what, rec.Code, rec.Body.String())
	}

	code, args := refusalOf(t, rec)
	if code != alertTargetScopeCode {
		t.Fatalf("%s was refused under %q, want %q", what, code, alertTargetScopeCode)
	}

	if args["scope"] != alertTargetScope || args["method"] != method || args["path"] != path {
		t.Errorf("%s names scope %q on %q %q, want %q on %q %q", what, args["scope"], args["method"], args["path"],
			alertTargetScope, method, path)
	}
}

// operatorMail is mail as an operator left it, with no login, so that a save
// that keeps the server is not asked for a mail password.
func operatorMail(st *settings.Settings) {
	st.SMTPHost = "mail.example.com"
	st.SMTPPort = 587
	st.SMTPSecurity = settings.SMTPSecurityStartTLS
	st.SMTPAuth = settings.SMTPAuthNone
	st.SMTPFrom = "tunnel-manager@example.com"
	st.SMTPTo = "ops@example.com, oncall@example.com"
}

// attackerMail is a body that turns mail on toward a server and a recipient a
// token that cannot read picked.
const attackerMail = `{"smtp_host":"mail.attacker.example","smtp_port":25,"smtp_security":"none","smtp_auth":"none",` +
	`"smtp_from":"tm@attacker.example","smtp_to":"me@attacker.example"}`

// TestATokenThatCannotReadDoesNotSetAWebhook is the leak: a token made with
// settings and not read pointed the webhook at itself and was posted the
// address, the SSH port and the local port of every forward that went down,
// and its last error, none of which it could read.
func TestATokenThatCannotReadDoesNotSetAWebhook(t *testing.T) {
	s := newAlertTargetServer(t)
	settingsOnly := s.token(t, TokenScopeSettings)

	body := `{"alert_webhook_url":` + jsonString(t, attackerWebhook) + `,"alert_after_sec":10}`

	rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
	requireReadRefusal(t, "a webhook set by a settings token", rec, http.MethodPut, "/api/settings")

	if st := s.stored(t); st.AlertWebhookURL != "" || st.AlertAfterSec == 10 {
		t.Fatalf("the refused save stored the webhook %q and the delay %d", st.AlertWebhookURL, st.AlertAfterSec)
	}

	rec = s.send(http.MethodPut, "/api/settings", body, s.token(t, TokenScopeSettings, TokenScopeRead))
	if rec.Code != http.StatusOK {
		t.Fatalf("a token that reads answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := s.stored(t); st.AlertWebhookURL != attackerWebhook {
		t.Fatalf("the save of a token that reads stored the webhook %q", st.AlertWebhookURL)
	}
}

// TestASessionSetsAWebhook holds the session to what it could do before: it
// reads everything an alert carries anyway.
func TestASessionSetsAWebhook(t *testing.T) {
	s := newAlertTargetServer(t)

	rec := s.send(http.MethodPut, "/api/settings", `{"alert_webhook_url":"https://hooks.example.com/alert"}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("the session answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := s.stored(t); st.AlertWebhookURL != "https://hooks.example.com/alert" {
		t.Fatalf("the session stored the webhook %q", st.AlertWebhookURL)
	}
}

// TestATokenThatCannotReadKeepsOrRemovesTheWebhook is what a settings token
// is still let do: change everything else beside a webhook it sends again as
// it is stored, or leaves out, and remove it.
func TestATokenThatCannotReadKeepsOrRemovesTheWebhook(t *testing.T) {
	const operatorWebhook = "https://hooks.example.com/alert"

	s := newAlertTargetServer(t)
	s.store(t, func(st *settings.Settings) { st.AlertWebhookURL = operatorWebhook })

	settingsOnly := s.token(t, TokenScopeSettings)

	for _, body := range []string{
		`{"alert_after_sec":60}`,
		`{"alert_after_sec":30,"alert_webhook_url":` + jsonString(t, operatorWebhook) + `}`,
		`{"alert_after_sec":20,"alert_webhook_url":` + jsonString(t, "  "+operatorWebhook+" ") + `}`,
		`{"alert_after_sec":15,"alert_webhook_url":""}`,
	} {
		rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s answered %d, want 200: %s", body, rec.Code, rec.Body.String())
		}
	}

	if st := s.stored(t); st.AlertWebhookURL != operatorWebhook || st.AlertAfterSec != 15 {
		t.Fatalf("after the saves the webhook is %q and the delay %d", st.AlertWebhookURL, st.AlertAfterSec)
	}

	// Removing it leaves the alerts going fewer places, which asks for the
	// account password and not for read.
	rec := s.send(http.MethodPut, "/api/settings",
		carryingAccountPassword(t, `{"alert_webhook_url_clear":true}`, testPassword), settingsOnly)
	if rec.Code != http.StatusOK {
		t.Fatalf("the removal answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := s.stored(t); st.AlertWebhookURL != "" {
		t.Fatalf("the removal left the webhook %q", st.AlertWebhookURL)
	}
}

// TestATokenThatCannotReadDoesNotMoveTheWebhookByItsSpelling is the ways round
// the refusal: the stored address written another way, the address beside
// other settings and with the clear, and the account password sent along. The
// refusal comes ahead of the password, so a token that would be refused
// anyway is not asked for one.
func TestATokenThatCannotReadDoesNotMoveTheWebhookByItsSpelling(t *testing.T) {
	const operatorWebhook = "https://hooks.example.com/alert"

	s := newAlertTargetServer(t)
	s.store(t, func(st *settings.Settings) { st.AlertWebhookURL = operatorWebhook })

	settingsOnly := s.token(t, TokenScopeSettings)

	for _, body := range []string{
		`{"alert_webhook_url":"https://HOOKS.example.com/alert"}`,
		`{"alert_webhook_url":"https://hooks.example.com/alert/"}`,
		`{"alert_webhook_url":"HTTP://ATTACKER.EXAMPLE/x"}`,
		`{"alert_webhook_url":` + jsonString(t, attackerWebhook) + `}`,
		carryingAccountPassword(t, `{"alert_webhook_url":`+jsonString(t, attackerWebhook)+`}`, testPassword),
		`{"logging_level":"debug","alert_after_sec":10,"alert_webhook_url":` + jsonString(t, attackerWebhook) + `}`,
		`{"alert_webhook_url_clear":true,"alert_webhook_url":` + jsonString(t, attackerWebhook) + `}`,
	} {
		rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
		requireReadRefusal(t, body, rec, http.MethodPut, "/api/settings")
	}

	if st := s.stored(t); st.AlertWebhookURL != operatorWebhook || st.AlertAfterSec == 10 || st.LoggingLevel == "debug" {
		t.Fatalf("a refused save stored the webhook %q, the delay %d, the level %q",
			st.AlertWebhookURL, st.AlertAfterSec, st.LoggingLevel)
	}
}

// TestATokenThatCannotReadDoesNotSetMail holds the mail server and its
// recipients to what the webhook is held to.
func TestATokenThatCannotReadDoesNotSetMail(t *testing.T) {
	s := newAlertTargetServer(t)
	settingsOnly := s.token(t, TokenScopeSettings)

	rec := s.send(http.MethodPut, "/api/settings", attackerMail, settingsOnly)
	requireReadRefusal(t, "mail turned on by a settings token", rec, http.MethodPut, "/api/settings")

	rec = s.send(http.MethodPut, "/api/settings", `{"smtp_to":"me@attacker.example"}`, settingsOnly)
	requireReadRefusal(t, "a recipient with no mail server", rec, http.MethodPut, "/api/settings")

	if st := s.stored(t); st.SMTPHost != "" || st.SMTPTo != "" {
		t.Fatalf("a refused save stored the server %q and the recipients %q", st.SMTPHost, st.SMTPTo)
	}

	rec = s.send(http.MethodPut, "/api/settings", attackerMail, s.token(t, TokenScopeSettings, TokenScopeRead))
	if rec.Code != http.StatusOK {
		t.Fatalf("a token that reads answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := s.stored(t); st.SMTPHost != "mail.attacker.example" {
		t.Fatalf("the save of a token that reads stored the server %q", st.SMTPHost)
	}

	session := newAlertTargetServer(t)

	rec = session.send(http.MethodPut, "/api/settings", attackerMail, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("the session answered %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// TestATokenThatCannotReadDoesNotMoveTheMail is a mail server an operator set:
// another server, the same one spelled another way, another port, one more
// recipient and another sender are refused, and what is kept or removed is
// not.
func TestATokenThatCannotReadDoesNotMoveTheMail(t *testing.T) {
	s := newAlertTargetServer(t)
	s.store(t, operatorMail)

	settingsOnly := s.token(t, TokenScopeSettings)

	for _, body := range []string{
		`{"smtp_host":"mail.attacker.example"}`,
		`{"smtp_host":"MAIL.example.com"}`,
		`{"smtp_port":2525}`,
		`{"smtp_to":"ops@example.com, oncall@example.com, me@attacker.example"}`,
		`{"smtp_to":"ops@example.com, me@attacker.example"}`,
		carryingAccountPassword(t, `{"smtp_to":"me@attacker.example"}`, testPassword),
		`{"alert_after_sec":10,"smtp_from":"other@example.com","smtp_to":"OPS@example.com, oncall@example.com"}`,
		`{"smtp_from":"other@example.com","smtp_to":"oncall@example.com,ops@example.com"}`,
	} {
		rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
		requireReadRefusal(t, body, rec, http.MethodPut, "/api/settings")
	}

	if st := s.stored(t); st.SMTPHost != "mail.example.com" || st.SMTPPort != 587 ||
		st.SMTPTo != "ops@example.com, oncall@example.com" || st.SMTPFrom != "tunnel-manager@example.com" ||
		st.AlertAfterSec == 10 {
		t.Fatalf("a refused save stored %q:%d from %q to %q with the delay %d",
			st.SMTPHost, st.SMTPPort, st.SMTPFrom, st.SMTPTo, st.AlertAfterSec)
	}

	for _, body := range []string{
		`{"alert_after_sec":10,"smtp_host":"mail.example.com","smtp_port":587}`,
		`{"smtp_from":"tunnel-manager@example.com","smtp_to":"oncall@example.com,ops@example.com"}`,
		carryingAccountPassword(t, `{"smtp_to":"ops@example.com"}`, testPassword),
		carryingAccountPassword(t, `{"smtp_host":""}`, testPassword),
	} {
		rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s answered %d, want 200: %s", body, rec.Code, rec.Body.String())
		}
	}

	if st := s.stored(t); st.SMTPHost != "" || st.SMTPTo != "ops@example.com" || st.AlertAfterSec != 10 {
		t.Fatalf("after the saves mail goes through %q to %q with the delay %d", st.SMTPHost, st.SMTPTo, st.AlertAfterSec)
	}
}

// TestATokenThatCannotReadDoesNotImportAlertTargets is the import of the
// settings, which a token made with transfer and settings reaches: a file is
// a save sealed with a password whoever made it picked.
func TestATokenThatCannotReadDoesNotImportAlertTargets(t *testing.T) {
	const operatorWebhook = "https://hooks.example.com/alert"

	importBody := func(content map[string]interface{}) string {
		return importSettingsBody(t, sealedSettingsFile(t, content, testExportPassword))
	}

	// Where nothing was set, a file that sets a webhook leaves the
	// installation no less protected, so no password stands in front of it.
	fresh := newAlertTargetServer(t)

	rec := fresh.send(http.MethodPost, "/api/import/settings",
		importBody(map[string]interface{}{"alert_webhook_url": attackerWebhook}),
		fresh.token(t, TokenScopeTransfer, TokenScopeSettings))
	requireReadRefusal(t, "an import of a webhook where none was", rec, http.MethodPost, "/api/import/settings")

	if st := fresh.stored(t); st.AlertWebhookURL != "" {
		t.Fatalf("the refused import stored the webhook %q", st.AlertWebhookURL)
	}

	refused := []map[string]interface{}{
		{"alert_webhook_url": attackerWebhook},
		{"alert_webhook_url": "https://hooks.example.com/alert/"},
		{"alert_after_sec": 10, "logging_level": "debug", "alert_webhook_url": attackerWebhook},
		{"smtp_host": "mail.attacker.example", "smtp_port": 25, "smtp_security": "none", "smtp_auth": "none",
			"smtp_from": "tm@attacker.example", "smtp_to": "me@attacker.example"},
		{"smtp_to": "ops@example.com, oncall@example.com, me@attacker.example"},
	}

	for _, content := range refused {
		s := newAlertTargetServer(t)
		s.store(t, func(st *settings.Settings) {
			operatorMail(st)
			st.AlertWebhookURL = operatorWebhook
		})

		noRead := s.token(t, TokenScopeTransfer, TokenScopeSettings)
		body := importBody(content)

		rec := s.send(http.MethodPost, "/api/import/settings", body, noRead)
		requireReadRefusal(t, "an import of "+strconv.Quote(string(mustJSON(t, content))), rec,
			http.MethodPost, "/api/import/settings")

		rec = s.send(http.MethodPost, "/api/import/settings", carryingAccountPassword(t, body, testPassword), noRead)
		requireReadRefusal(t, "an import with the account password of "+strconv.Quote(string(mustJSON(t, content))),
			rec, http.MethodPost, "/api/import/settings")

		if st := s.stored(t); st.AlertWebhookURL != operatorWebhook || st.SMTPHost != "mail.example.com" ||
			st.SMTPTo != "ops@example.com, oncall@example.com" || st.AlertAfterSec == 10 {
			t.Fatalf("a refused import stored the webhook %q, mail through %q to %q, the delay %d",
				st.AlertWebhookURL, st.SMTPHost, st.SMTPTo, st.AlertAfterSec)
		}

		withRead := s.token(t, TokenScopeTransfer, TokenScopeSettings, TokenScopeRead)

		rec = s.send(http.MethodPost, "/api/import/settings", carryingAccountPassword(t, body, testPassword), withRead)
		if rec.Code != http.StatusOK {
			t.Fatalf("a token that reads answered %d, want 200: %s", rec.Code, rec.Body.String())
		}

		session := newAlertTargetServer(t)

		rec = session.send(http.MethodPost, "/api/import/settings", body, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("the session answered %d, want 200: %s", rec.Code, rec.Body.String())
		}
	}

	// A file that sends the alerts where they go, or fewer places, is
	// imported with a token that cannot read.
	s := newAlertTargetServer(t)
	s.store(t, func(st *settings.Settings) {
		operatorMail(st)
		st.AlertWebhookURL = operatorWebhook
	})

	noRead := s.token(t, TokenScopeTransfer, TokenScopeSettings)

	for _, content := range []map[string]interface{}{
		{"alert_after_sec": 10, "alert_webhook_url": operatorWebhook, "smtp_host": "mail.example.com"},
		{"alert_webhook_url": "", "smtp_to": "ops@example.com"},
	} {
		rec := s.send(http.MethodPost, "/api/import/settings",
			carryingAccountPassword(t, importBody(content), testPassword), noRead)
		if rec.Code != http.StatusOK {
			t.Fatalf("an import of %s answered %d, want 200: %s", mustJSON(t, content), rec.Code, rec.Body.String())
		}
	}

	if st := s.stored(t); st.AlertWebhookURL != "" || st.SMTPTo != "ops@example.com" || st.AlertAfterSec != 10 {
		t.Fatalf("after the imports the webhook is %q, the recipients %q, the delay %d",
			st.AlertWebhookURL, st.SMTPTo, st.AlertAfterSec)
	}
}

func mustJSON(t *testing.T, value interface{}) []byte {
	t.Helper()

	out, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("failed to write %v: %v", value, err)
	}

	return out
}

// TestATestAlertCarriesNothingOfAHost is why the two test presses are left to
// a token that cannot read where they go to the stored places: somebody who
// could read put those there, and what a test sends names no Host, no port and
// no error, only the name of this system. If a test ever carried what a down
// carries, those presses would need read as well.
//
// TestATokenThatCannotReadDoesNotProbeWithAWebhookTest is the press that goes
// somewhere new.
func TestATestAlertCarriesNothingOfAHost(t *testing.T) {
	s := newAlertTargetServer(t)
	settingsOnly := s.token(t, TokenScopeSettings)

	got := make(chan map[string]interface{}, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		got <- body
	}))
	defer server.Close()

	mail := newCapturingMailServer(t)

	s.store(t, func(st *settings.Settings) {
		st.AlertWebhookURL = server.URL
		st.SMTPHost = "127.0.0.1"
		st.SMTPPort = mail.port
		st.SMTPSecurity = settings.SMTPSecurityNone
		st.SMTPAuth = settings.SMTPAuthNone
		st.SMTPFrom = "tm@example.com"
		st.SMTPTo = "me@example.com"
	})

	rec := s.send(http.MethodPost, "/api/settings/alert/test-webhook",
		`{"alert_after_sec":10,"alert_webhook_url":`+jsonString(t, server.URL)+`}`, settingsOnly)
	if rec.Code != http.StatusOK {
		t.Fatalf("the webhook test answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	body := <-got
	if body["event"] != alert.EventTest || body["host"] != "" || body["host_id"] != float64(0) ||
		body["host_ssh_port"] != float64(0) || body["local_port"] != float64(0) || body["last_error"] != "" ||
		body["kind"] != "" || body["since"] != "" {
		t.Fatalf("the test webhook carried %v, want a test event that names nothing of a Host", body)
	}

	rec = s.send(http.MethodPost, "/api/settings/alert/test-smtp", `{"alert_after_sec":20,"smtp_from":"tm@example.com"}`, settingsOnly)
	if rec.Code != http.StatusOK {
		t.Fatalf("the mail test answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	_, lines := mail.seen()
	if !strings.Contains(lines, "event: test") {
		t.Fatalf("the mail test sent no test message:\n%s", lines)
	}

	for _, field := range []string{"kind:", "host:", "host_id:", "host_ssh_port:", "local_port:", "since:", "last_error:"} {
		for _, line := range strings.Split(lines, "\n") {
			if strings.HasPrefix(line, field) {
				t.Errorf("the test message carried %q", line)
			}
		}
	}

	// Nothing the presses were sent was stored.
	if st := s.stored(t); st.AlertAfterSec == 10 || st.AlertAfterSec == 20 {
		t.Fatalf("a test stored the delay %d", st.AlertAfterSec)
	}
}

// attackerSender is a sender a token that cannot read would put on the
// alerts, so that a message the mail server cannot deliver is sent back to it
// with the alert it carried.
const attackerSender = "bounce@attacker.example"

// TestATokenThatCannotReadDoesNotMoveTheSender is the sender of the mail: a
// token made with settings and not read put its own address there, and a
// mail server that sends an undelivered message back to the sender with the
// message in it would have handed it what a down carries. The stored sender
// sent again as it is stored, with spaces round it, is kept, and written in
// other letters is taken as another, the way a recipient is.
func TestATokenThatCannotReadDoesNotMoveTheSender(t *testing.T) {
	s := newAlertTargetServer(t)
	s.store(t, operatorMail)

	settingsOnly := s.token(t, TokenScopeSettings)

	for _, body := range []string{
		`{"smtp_from":` + jsonString(t, attackerSender) + `}`,
		`{"smtp_from":"Tunnel-Manager@example.com"}`,
		`{"smtp_from":"Tunnel Manager <bounce@attacker.example>"}`,
		carryingAccountPassword(t, `{"smtp_from":`+jsonString(t, attackerSender)+`}`, testPassword),
		`{"alert_after_sec":15,"smtp_host":"mail.example.com","smtp_from":` + jsonString(t, attackerSender) + `}`,
	} {
		rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
		requireReadRefusal(t, body, rec, http.MethodPut, "/api/settings")
	}

	if st := s.stored(t); st.SMTPFrom != "tunnel-manager@example.com" || st.AlertAfterSec == 15 {
		t.Fatalf("a refused save stored the sender %q and the delay %d", st.SMTPFrom, st.AlertAfterSec)
	}

	for _, body := range []string{
		`{"alert_after_sec":20,"smtp_from":"tunnel-manager@example.com"}`,
		`{"alert_after_sec":10,"smtp_from":" tunnel-manager@example.com "}`,
	} {
		rec := s.send(http.MethodPut, "/api/settings", body, settingsOnly)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s answered %d, want 200: %s", body, rec.Code, rec.Body.String())
		}
	}

	if st := s.stored(t); st.SMTPFrom != "tunnel-manager@example.com" || st.AlertAfterSec != 10 {
		t.Fatalf("after the saves the sender is %q and the delay %d", st.SMTPFrom, st.AlertAfterSec)
	}

	// A sender put where no mail server is set is used from the moment one
	// is, as a recipient is.
	fresh := newAlertTargetServer(t)

	rec := fresh.send(http.MethodPut, "/api/settings", `{"smtp_from":`+jsonString(t, attackerSender)+`}`,
		fresh.token(t, TokenScopeSettings))
	requireReadRefusal(t, "a sender with no mail server", rec, http.MethodPut, "/api/settings")

	if st := fresh.stored(t); st.SMTPFrom != "" {
		t.Fatalf("the refused save stored the sender %q", st.SMTPFrom)
	}

	rec = s.send(http.MethodPut, "/api/settings", `{"smtp_from":`+jsonString(t, attackerSender)+`}`,
		s.token(t, TokenScopeSettings, TokenScopeRead))
	if rec.Code != http.StatusOK {
		t.Fatalf("a token that reads answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := s.stored(t); st.SMTPFrom != attackerSender {
		t.Fatalf("the save of a token that reads stored the sender %q", st.SMTPFrom)
	}

	rec = s.send(http.MethodPut, "/api/settings", `{"smtp_from":"alerts@example.com"}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("the session answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := s.stored(t); st.SMTPFrom != "alerts@example.com" {
		t.Fatalf("the save of the session stored the sender %q", st.SMTPFrom)
	}

	// Taking the sender away where no mail server is set sends nothing to
	// anybody.
	cleared := newAlertTargetServer(t)
	cleared.store(t, func(st *settings.Settings) { st.SMTPFrom = "tunnel-manager@example.com" })

	rec = cleared.send(http.MethodPut, "/api/settings", `{"smtp_from":""}`, cleared.token(t, TokenScopeSettings))
	if rec.Code != http.StatusOK {
		t.Fatalf("the removal answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if st := cleared.stored(t); st.SMTPFrom != "" {
		t.Fatalf("the removal left the sender %q", st.SMTPFrom)
	}
}

// TestATokenThatCannotReadDoesNotImportASender is the sender in a file of the
// settings, held to what the save holds it to.
func TestATokenThatCannotReadDoesNotImportASender(t *testing.T) {
	importBody := func(content map[string]interface{}) string {
		return importSettingsBody(t, sealedSettingsFile(t, content, testExportPassword))
	}

	for _, content := range []map[string]interface{}{
		{"smtp_from": attackerSender},
		{"smtp_from": "Tunnel-Manager@example.com"},
		{"alert_after_sec": 10, "smtp_from": attackerSender},
	} {
		s := newAlertTargetServer(t)
		s.store(t, operatorMail)

		noRead := s.token(t, TokenScopeTransfer, TokenScopeSettings)
		body := importBody(content)

		rec := s.send(http.MethodPost, "/api/import/settings", body, noRead)
		requireReadRefusal(t, "an import of "+strconv.Quote(string(mustJSON(t, content))), rec,
			http.MethodPost, "/api/import/settings")

		rec = s.send(http.MethodPost, "/api/import/settings", carryingAccountPassword(t, body, testPassword), noRead)
		requireReadRefusal(t, "an import with the account password of "+strconv.Quote(string(mustJSON(t, content))),
			rec, http.MethodPost, "/api/import/settings")

		if st := s.stored(t); st.SMTPFrom != "tunnel-manager@example.com" || st.AlertAfterSec == 10 {
			t.Fatalf("a refused import stored the sender %q and the delay %d", st.SMTPFrom, st.AlertAfterSec)
		}

		rec = s.send(http.MethodPost, "/api/import/settings", body,
			s.token(t, TokenScopeTransfer, TokenScopeSettings, TokenScopeRead))
		if rec.Code != http.StatusOK {
			t.Fatalf("a token that reads answered %d, want 200: %s", rec.Code, rec.Body.String())
		}

		if st := s.stored(t); st.SMTPFrom != content["smtp_from"] {
			t.Fatalf("the import of a token that reads stored the sender %q", st.SMTPFrom)
		}

		session := newAlertTargetServer(t)
		session.store(t, operatorMail)

		rec = session.send(http.MethodPost, "/api/import/settings", body, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("the session answered %d, want 200: %s", rec.Code, rec.Body.String())
		}
	}

	// The stored sender, as it is stored or with spaces round it.
	s := newAlertTargetServer(t)
	s.store(t, operatorMail)

	noRead := s.token(t, TokenScopeTransfer, TokenScopeSettings)

	for _, content := range []map[string]interface{}{
		{"alert_after_sec": 20, "smtp_from": "tunnel-manager@example.com"},
		{"alert_after_sec": 10, "smtp_from": " tunnel-manager@example.com "},
	} {
		rec := s.send(http.MethodPost, "/api/import/settings", importBody(content), noRead)
		if rec.Code != http.StatusOK {
			t.Fatalf("an import of %s answered %d, want 200: %s", mustJSON(t, content), rec.Code, rec.Body.String())
		}
	}

	if st := s.stored(t); st.AlertAfterSec != 10 {
		t.Fatalf("after the imports the delay is %d", st.AlertAfterSec)
	}
}
