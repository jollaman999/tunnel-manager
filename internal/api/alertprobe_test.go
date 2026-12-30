package api

import (
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/settings"
)

// closedPort is a port on 127.0.0.1 nothing listens on, which a connection to
// is refused at once.
func closedPort(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	port := listener.Addr().(*net.TCPAddr).Port

	err = listener.Close()
	if err != nil {
		t.Fatalf("failed to close the listener: %v", err)
	}

	return port
}

// requireFailureReason fails unless the answer is the 502 of a test that did
// not go through, with a reason that says want.
func requireFailureReason(t *testing.T, what string, rec *httptest.ResponseRecorder, want string) {
	t.Helper()

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("%s answered %d, want 502: %s", what, rec.Code, rec.Body.String())
	}

	code, args := refusalOf(t, rec)
	if code != string(errAlertTestFailed) || !strings.Contains(args["reason"], want) {
		t.Fatalf("%s answered %q with the reason %q, want %q in it", what, code, args["reason"], want)
	}
}

// refusedText is what a dial to a port nothing listens on fails with here.
func refusedText() string {
	if runtime.GOOS == "windows" {
		return "actively refused"
	}

	return "connection refused"
}

// TestATokenThatCannotReadDoesNotProbeWithAWebhookTest is the probe: a token
// made with settings and not read named an address in the body of the webhook
// test and was answered whether it was refused, spoke TLS with a certificate
// nobody signed, or answered with a status, for any address this installation
// reaches. A session and a token that reads are still told why, and a token
// that cannot read is told what sort of thing went wrong when the test goes to
// the stored webhook, which it did not pick.
func TestATokenThatCannotReadDoesNotProbeWithAWebhookTest(t *testing.T) {
	const path = "/api/settings/alert/test-webhook"

	closed := "http://127.0.0.1:" + strconv.Itoa(closedPort(t)) + "/"
	body := `{"alert_webhook_url":` + jsonString(t, closed) + `}`

	s := newAlertTargetServer(t)
	settingsOnly := s.token(t, TokenScopeSettings)

	rec := s.send(http.MethodPost, path, body, settingsOnly)
	if strings.Contains(rec.Body.String(), refusedText()) {
		t.Errorf("a settings token was told %s", rec.Body.String())
	}

	requireReadRefusal(t, "a webhook test a settings token aimed", rec, http.MethodPost, path)

	tlsOnly := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsOnly.Close()

	statusOnly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer statusOnly.Close()

	for _, address := range []string{
		tlsOnly.URL + "/",
		statusOnly.URL + "/",
		"HTTP://127.0.0.1:" + strconv.Itoa(closedPort(t)),
	} {
		rec = s.send(http.MethodPost, path, `{"alert_webhook_url":`+jsonString(t, address)+`}`, settingsOnly)
		requireReadRefusal(t, "a webhook test of "+address, rec, http.MethodPost, path)
	}

	rec = s.send(http.MethodPost, path, body, s.token(t, TokenScopeSettings, TokenScopeRead))
	requireFailureReason(t, "a webhook test of a token that reads", rec, refusedText())

	rec = s.send(http.MethodPost, path, body, "")
	requireFailureReason(t, "a webhook test of the session", rec, refusedText())

	rec = s.send(http.MethodPost, path, `{"alert_webhook_url":`+jsonString(t, statusOnly.URL)+`}`, "")
	requireFailureReason(t, "a webhook test of the session to a server that answers 418", rec, "418")

	// The stored webhook, left out of the body or sent again as it is stored.
	s.store(t, func(st *settings.Settings) { st.AlertWebhookURL = closed })

	for _, stored := range []string{`{}`, body, `{"alert_webhook_url":""}`, `{"alert_webhook_url":` + jsonString(t, " "+closed+" ") + `}`} {
		rec = s.send(http.MethodPost, path, stored, settingsOnly)
		requireKindOnlyReason(t, "a test of the stored webhook with "+stored, rec, alertReasonRefused)
	}

	// The stored webhook written another way is taken as somewhere new, the
	// way the save takes it.
	for _, spelled := range []string{
		strings.Replace(closed, "http://", "HTTP://", 1),
		strings.TrimSuffix(closed, "/"),
		closed + "/",
		strings.Replace(closed, "127.0.0.1", "localhost", 1),
	} {
		rec = s.send(http.MethodPost, path, `{"alert_webhook_url":`+jsonString(t, spelled)+`}`, settingsOnly)
		requireReadRefusal(t, "a webhook test of "+spelled, rec, http.MethodPost, path)
	}
}

// TestATokenThatCannotReadDoesNotProbeWithAMailTest holds the mail test to
// what the webhook test is held to: the mail server and its port are an
// address and a port the test dials, and a recipient is a name the mail server
// says whether it knows.
func TestATokenThatCannotReadDoesNotProbeWithAMailTest(t *testing.T) {
	const path = "/api/settings/alert/test-smtp"

	port := closedPort(t)
	body := `{"smtp_host":"127.0.0.1","smtp_port":` + strconv.Itoa(port) + `,"smtp_security":"none","smtp_auth":"none",` +
		`"smtp_from":"tm@example.com","smtp_to":"me@example.com"}`

	s := newAlertTargetServer(t)
	settingsOnly := s.token(t, TokenScopeSettings)

	rec := s.send(http.MethodPost, path, body, settingsOnly)
	if strings.Contains(rec.Body.String(), refusedText()) {
		t.Errorf("a settings token was told %s", rec.Body.String())
	}

	requireReadRefusal(t, "a mail test a settings token aimed", rec, http.MethodPost, path)

	rec = s.send(http.MethodPost, path, body, s.token(t, TokenScopeSettings, TokenScopeRead))
	requireFailureReason(t, "a mail test of a token that reads", rec, refusedText())

	rec = s.send(http.MethodPost, path, body, "")
	requireFailureReason(t, "a mail test of the session", rec, refusedText())

	// A mail server an operator stored, with no login.
	s.store(t, func(st *settings.Settings) {
		st.SMTPHost = "127.0.0.1"
		st.SMTPPort = port
		st.SMTPSecurity = settings.SMTPSecurityNone
		st.SMTPAuth = settings.SMTPAuthNone
		st.SMTPFrom = "tm@example.com"
		st.SMTPTo = "ops@example.com, oncall@example.com"
	})

	for _, moved := range []string{
		`{"smtp_port":` + strconv.Itoa(closedPort(t)) + `}`,
		`{"smtp_host":"localhost"}`,
		`{"smtp_to":"ops@example.com, me@example.com"}`,
		`{"smtp_from":"other@example.com"}`,
	} {
		rec = s.send(http.MethodPost, path, moved, settingsOnly)
		requireReadRefusal(t, "a mail test of "+moved, rec, http.MethodPost, path)
	}

	for _, kept := range []string{
		`{}`,
		`{"smtp_host":"127.0.0.1","smtp_port":` + strconv.Itoa(port) + `}`,
		`{"smtp_to":"oncall@example.com"}`,
		`{"smtp_from":"tm@example.com"}`,
	} {
		rec = s.send(http.MethodPost, path, kept, settingsOnly)
		requireKindOnlyReason(t, "a test of the stored mail server with "+kept, rec, alertReasonRefused)
	}

	// The webhook test does not look at the mail settings in its body, and
	// the mail test not at the webhook.
	s.store(t, func(st *settings.Settings) {
		st.AlertWebhookURL = "http://127.0.0.1:" + strconv.Itoa(port) + "/"
	})

	rec = s.send(http.MethodPost, "/api/settings/alert/test-webhook", `{"smtp_host":"mail.attacker.example"}`, settingsOnly)
	requireKindOnlyReason(t, "a webhook test beside another mail server", rec, alertReasonRefused)

	rec = s.send(http.MethodPost, path, `{"alert_webhook_url":"http://attacker.example/x"}`, settingsOnly)
	requireKindOnlyReason(t, "a mail test beside another webhook", rec, alertReasonRefused)
}

// TestATokenThatCannotReadDoesNotSendAMailTestFromAnotherSender is the
// sender of the mail test: a token made with settings and not read named its
// own address as the sender and had the stored mail server take the test
// from it, so that whatever that server sends back about the message goes
// there. A sender sent again as it is stored is the stored mail test, and the
// webhook test does not look at the sender.
func TestATokenThatCannotReadDoesNotSendAMailTestFromAnotherSender(t *testing.T) {
	const path = "/api/settings/alert/test-smtp"

	mail := newCapturingMailServer(t)

	s := newAlertTargetServer(t)
	s.store(t, func(st *settings.Settings) {
		st.SMTPHost = "127.0.0.1"
		st.SMTPPort = mail.port
		st.SMTPSecurity = settings.SMTPSecurityNone
		st.SMTPAuth = settings.SMTPAuthNone
		st.SMTPFrom = "tm@example.com"
		st.SMTPTo = "ops@example.com"
		st.AlertWebhookURL = "http://127.0.0.1:" + strconv.Itoa(closedPort(t)) + "/"
	})

	settingsOnly := s.token(t, TokenScopeSettings)

	for _, moved := range []string{
		`{"smtp_from":"bounce@attacker.example"}`,
		`{"smtp_from":"TM@example.com"}`,
		`{"smtp_host":"127.0.0.1","smtp_from":"Tunnel Manager <bounce@attacker.example>"}`,
	} {
		rec := s.send(http.MethodPost, path, moved, settingsOnly)
		requireReadRefusal(t, "a mail test of "+moved, rec, http.MethodPost, path)
	}

	if _, lines := mail.seen(); strings.Contains(lines, "attacker") || strings.Contains(lines, "TM@") {
		t.Fatalf("a refused test reached the mail server:\n%s", lines)
	}

	for _, kept := range []string{
		`{"smtp_from":"tm@example.com"}`,
		`{"smtp_from":" tm@example.com "}`,
	} {
		rec := s.send(http.MethodPost, path, kept, settingsOnly)
		if rec.Code != http.StatusOK {
			t.Fatalf("a test of the stored mail server with %s answered %d, want 200: %s", kept, rec.Code, rec.Body.String())
		}
	}

	body := `{"smtp_from":"bounce@attacker.example"}`

	for _, who := range []struct {
		name  string
		token string
	}{
		{"a token that reads", s.token(t, TokenScopeSettings, TokenScopeRead)},
		{"the session", ""},
	} {
		rec := s.send(http.MethodPost, path, body, who.token)
		if rec.Code != http.StatusOK {
			t.Fatalf("a mail test of %s from another sender answered %d, want 200: %s", who.name, rec.Code, rec.Body.String())
		}
	}

	if _, lines := mail.seen(); strings.Count(lines, "MAIL FROM:<bounce@attacker.example>") != 2 {
		t.Fatalf("the tests of a token that reads and of the session were not sent from the sender they named:\n%s", lines)
	}

	rec := s.send(http.MethodPost, "/api/settings/alert/test-webhook", body, settingsOnly)
	requireKindOnlyReason(t, "a webhook test beside another sender", rec, alertReasonRefused)
}
