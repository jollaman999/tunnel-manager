package api

import (
	"bufio"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/alert"
	"github.com/jollaman999/tunnel-manager/internal/settings"
)

// The codes the reason of a failed test is named by to a token made without
// read. They are written out as strings, so that what a script matches on is
// what is held still.
const (
	alertReasonRefused = "settings.alert_test.reason.refused"
	alertReasonTLS     = "settings.alert_test.reason.tls"
	alertReasonStatus  = "settings.alert_test.reason.status"
)

// requireKindOnlyReason fails unless the answer is the 502 of a test that did
// not go through, with the reason named by want and nothing in the whole of
// the answer that says any of hidden.
func requireKindOnlyReason(t *testing.T, what string, rec *httptest.ResponseRecorder, want string, hidden ...string) errorArgs {
	t.Helper()

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("%s answered %d, want 502: %s", what, rec.Code, rec.Body.String())
	}

	code, args := refusalOf(t, rec)
	if code != string(errAlertTestFailed) {
		t.Fatalf("%s answered %q, want %q", what, code, errAlertTestFailed)
	}

	if args["reason_code"] != want {
		t.Errorf("%s named its reason %q (%q), want %q", what, args["reason_code"], args["reason"], want)
	} else if said := saidFromTheCodes(t, englishCatalog(t), args); said != args["reason"] {
		t.Errorf("%s gave the reason %q, and the screen says %q from its code", what, args["reason"], said)
	}

	for _, value := range hidden {
		if strings.Contains(rec.Body.String(), value) {
			t.Errorf("%s says %q: %s", what, value, rec.Body.String())
		}
	}

	return args
}

// requireWholeReason fails unless the answer is the 502 of a test that did not
// go through, with the reason as the sender wrote it: every one of shown in it
// and no code beside it.
func requireWholeReason(t *testing.T, what string, rec *httptest.ResponseRecorder, shown ...string) {
	t.Helper()

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("%s answered %d, want 502: %s", what, rec.Code, rec.Body.String())
	}

	_, args := refusalOf(t, rec)

	for _, value := range shown {
		if !strings.Contains(args["reason"], value) {
			t.Errorf("%s gave the reason %q, want %q in it", what, args["reason"], value)
		}
	}

	if _, named := args["reason_code"]; named {
		t.Errorf("%s named its reason %q, want the reason as it is", what, args["reason_code"])
	}
}

// redirectTo is a webhook that sends every post on to target.
func redirectTo(t *testing.T, target string) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)

	return server
}

// statusLine is a webhook that answers every post with the status line given,
// written as it is, which is how a gateway in front of a webhook can put
// whatever it likes after the number.
func statusLine(t *testing.T, line string) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			go func() {
				defer conn.Close()

				_, _ = http.ReadRequest(bufio.NewReader(conn))
				_, _ = conn.Write([]byte(line + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			}()
		}
	}()

	return "http://" + listener.Addr().String() + "/"
}

// TestATokenThatCannotReadIsToldWhatFailedAndNotWhere is a test of the stored
// places by a token made with settings and not read. GET /api/settings keeps
// the mail server, the webhook and where the webhook sends a post on to from
// that token, and the reason a failed test gave named them: the address and
// the port a dial failed on, the name a certificate was not made for, the
// words a server put after its status. The token is told what sort of thing
// went wrong instead, and a session and a token that reads are told the reason
// as it is.
func TestATokenThatCannotReadIsToldWhatFailedAndNotWhere(t *testing.T) {
	const (
		webhookPath = "/api/settings/alert/test-webhook"
		mailPath    = "/api/settings/alert/test-smtp"
	)

	s := newAlertTargetServer(t)
	settingsOnly := s.token(t, TokenScopeSettings)
	reads := s.token(t, TokenScopeSettings, TokenScopeRead)

	// The stored mail server, on a port nothing listens on.
	mailPort := strconv.Itoa(closedPort(t))

	s.store(t, func(st *settings.Settings) {
		st.SMTPHost = "127.0.0.1"
		st.SMTPPort, _ = strconv.Atoi(mailPort)
		st.SMTPSecurity = settings.SMTPSecurityNone
		st.SMTPAuth = settings.SMTPAuthNone
		st.SMTPFrom = "tm@example.com"
		st.SMTPTo = "ops@example.com"
	})

	rec := s.send(http.MethodPost, mailPath, `{}`, settingsOnly)
	requireKindOnlyReason(t, "a test of the stored mail server", rec, alertReasonRefused, "127.0.0.1", mailPort)

	for _, token := range []string{"", reads} {
		rec = s.send(http.MethodPost, mailPath, `{}`, token)
		requireWholeReason(t, "a test of the stored mail server that may read", rec,
			refusedText(), "127.0.0.1:"+mailPort)
	}

	// A webhook that sends the post on to a port nothing listens on.
	movedPort := strconv.Itoa(closedPort(t))
	moved := redirectTo(t, "http://127.0.0.1:"+movedPort+"/moved")

	s.store(t, func(st *settings.Settings) { st.AlertWebhookURL = moved.URL + "/hook" })

	rec = s.send(http.MethodPost, webhookPath, `{}`, settingsOnly)
	requireKindOnlyReason(t, "a test of a webhook that redirects", rec, alertReasonRefused, "127.0.0.1", movedPort)

	for _, token := range []string{"", reads} {
		rec = s.send(http.MethodPost, webhookPath, `{}`, token)
		requireWholeReason(t, "a test of a webhook that redirects, by one that may read", rec,
			refusedText(), "127.0.0.1:"+movedPort)
	}

	// A webhook whose certificate was not made for the name it is stored by.
	tlsServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	tlsServer.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsServer.StartTLS()
	t.Cleanup(tlsServer.Close)

	tlsURL := strings.Replace(tlsServer.URL, "127.0.0.1", "localhost", 1) + "/hook"
	tlsPort := tlsServer.URL[strings.LastIndex(tlsServer.URL, ":")+1:]

	s.store(t, func(st *settings.Settings) { st.AlertWebhookURL = tlsURL })

	rec = s.send(http.MethodPost, webhookPath, `{}`, settingsOnly)
	requireKindOnlyReason(t, "a test of a webhook that speaks TLS", rec, alertReasonTLS,
		"localhost", "example.com", tlsPort)

	// Windows and macOS check a certificate with a verifier of their own, which
	// may name no host.
	shown := []string{"certificate", "localhost"}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		shown = shown[:1]
	}

	for _, token := range []string{"", reads} {
		rec = s.send(http.MethodPost, webhookPath, `{}`, token)
		requireWholeReason(t, "a test of a webhook that speaks TLS, by one that may read", rec, shown...)
	}

	// A webhook that answers with a status and words of its own after it.
	gatewayPort := strconv.Itoa(closedPort(t))
	gateway := statusLine(t, "HTTP/1.1 503 upstream 127.0.0.1:"+gatewayPort+" is down")

	s.store(t, func(st *settings.Settings) { st.AlertWebhookURL = gateway })

	rec = s.send(http.MethodPost, webhookPath, `{}`, settingsOnly)
	args := requireKindOnlyReason(t, "a test of a webhook that answers 503", rec, alertReasonStatus,
		"upstream", gatewayPort)
	if args["status"] != "503" || !strings.Contains(args["reason"], "503") {
		t.Errorf("a test of a webhook that answers 503 gave the status %q and the reason %q, want 503 in both",
			args["status"], args["reason"])
	}

	for _, token := range []string{"", reads} {
		rec = s.send(http.MethodPost, webhookPath, `{}`, token)
		requireWholeReason(t, "a test of a webhook that answers 503, by one that may read", rec,
			"503", "upstream 127.0.0.1:"+gatewayPort)
	}
}

// TestEveryKindOfFailedAlertTestHasASentence holds the English each kind of
// failure is told by to the sentence a screen writes it with, and every kind
// the sender sorts a failure into to a code of its own.
func TestEveryKindOfFailedAlertTestHasASentence(t *testing.T) {
	catalog := englishCatalog(t)

	kinds := []alert.FailureKind{
		alert.FailureRefused, alert.FailureTimedOut, alert.FailureNoRoute, alert.FailureNameNotResolved,
		alert.FailureTLS, alert.FailureStatus, alert.FailureReply, alert.FailureOther,
	}

	seen := map[textCode]bool{}

	for _, kind := range kinds {
		reason, known := alertTestReasons[kind]
		if !known {
			t.Errorf("the kind %q has no reason", kind)
			continue
		}

		if seen[reason.code] {
			t.Errorf("the kind %q is named %q, which another kind is named as well", kind, reason.code)
		}

		seen[reason.code] = true

		if catalog["answer."+string(reason.code)+".text"] != reason.english {
			t.Errorf("the kind %q is told as %q, and the English catalog says %q", kind, reason.english,
				catalog["answer."+string(reason.code)+".text"])
		}
	}

	if len(alertTestReasons) != len(kinds) {
		t.Errorf("%d kinds have a reason, want the %d the sender sorts into", len(alertTestReasons), len(kinds))
	}
}
