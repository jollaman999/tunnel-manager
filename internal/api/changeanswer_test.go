package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
)

// What an operator stored that a token without read is not to be handed by an
// answer to a change. Each is written into one row or setting of the
// installation the tests below build, and none of them is sent in any request
// those tests make.
const (
	storedHostAddress     = "203.0.113.41"
	storedHostUser        = "stored-user"
	storedHostNote        = "stored-host-note"
	storedSocksSources    = "198.51.100.0/24"
	storedForwardSources  = "192.0.2.0/24"
	storedForwardTarget   = "203.0.113.87"
	storedMailServer      = "mail.example.com"
	storedMailRecipients  = "ops@example.com"
	storedServiceAddress  = "198.51.100.140"
	storedServicePortNote = "stored-service-port-note"
)

// changeAnswerServer is every change a token opens whose answer carries rows,
// settings or what a read answers, served the way main serves them, behind the
// session middleware, on one installation that holds one Host with a key
// waiting, one service port, one local forward and mail settings, and that
// finds a newer release when it looks.
type changeAnswerServer struct {
	install *transferInstall
	e       *echo.Echo
	cookies []*http.Cookie
	// fingerprint is that of the key waiting on the Host.
	fingerprint string
}

func newChangeAnswerServer(t *testing.T) *changeAnswerServer {
	t.Helper()

	installed := newTransferInstall(t)
	hosts := installed.handler.hosts
	screen := installed.handler.screen

	pending, fingerprint := newHostKey(t)

	host := models.Host{
		Address:             storedHostAddress,
		Port:                22,
		User:                storedHostUser,
		Description:         storedHostNote,
		Enabled:             true,
		PendingHostKey:      pending,
		SocksAllowedSources: storedSocksSources,
	}

	err := installed.db.Create(&host).Error
	if err != nil {
		t.Fatalf("failed to create the Host: %v", err)
	}

	err = installed.db.Create(&models.ServicePort{ServiceAddress: storedServiceAddress, ServicePort: 5432,
		LocalPort: 15432, Description: storedServicePortNote}).Error
	if err != nil {
		t.Fatalf("failed to create the service port: %v", err)
	}

	err = installed.db.Create(&models.LocalForward{HostID: host.ID, Number: 1, LocalPort: 25432,
		TargetAddress: storedForwardTarget, TargetPort: 3306, AllowedSources: storedForwardSources,
		Enabled: true}).Error
	if err != nil {
		t.Fatalf("failed to create the local forward: %v", err)
	}

	storeSettings(t, installed.db, screen, func(st *settings.Settings) {
		st.SMTPHost = storedMailServer
		st.SMTPPort = 587
		st.SMTPSecurity = settings.SMTPSecurityStartTLS
		st.SMTPAuth = settings.SMTPAuthNone
		st.SMTPFrom = "tunnel-manager@example.com"
		st.SMTPTo = storedMailRecipients
	})

	e := echo.New()
	e.Validator = &testValidator{validator: validator.New()}

	authHandler := NewAuthHandler(installed.db, zap.NewNop(), "")

	g := e.Group("/api")
	g.Use(authHandler.RequireSession())
	g.POST("/login", authHandler.Login)
	g.POST("/token", authHandler.CreateToken)
	g.POST("/host", hosts.CreateHost)
	g.PUT("/host/:id", hosts.UpdateHost)
	g.DELETE("/host/:id", hosts.DeleteHost)
	g.POST("/host/:id/host-key", hosts.ApproveHostKey)
	g.POST("/host/:id/reconnect", hosts.ReconnectHost)
	g.PUT("/host/:id/service-port", hosts.UpdateHostServicePorts)
	g.POST("/host/:id/local-forward", hosts.CreateHostLocalForward)
	g.PUT("/host/:id/local-forward/:number", hosts.UpdateLocalForward)
	g.POST("/service-port", hosts.CreateServicePort)
	g.PUT("/service-port/:id", hosts.UpdateServicePort)
	g.POST("/host-key", hosts.ApproveHostKeys)
	g.PUT("/settings", screen.UpdateSettings)
	g.POST("/import/settings", installed.handler.ImportSettings)

	restart := NewRestartHandler(zap.NewNop(), true, false, func() {})
	restart.restartAfter = time.Millisecond
	g.POST("/restart", restart.Restart)

	update := NewUpdateHandler(zap.NewNop(), installed.db, "3.7.4", true,
		func(context.Context, string) (install.Latest, error) {
			return install.Latest{Tag: "v3.7.5", Newer: true, Comparable: true}, nil
		},
		func() error { return nil })
	g.POST("/update/check", update.CheckUpdate)
	g.POST("/update/install", update.InstallUpdate)

	cookies := csrfLoginCookies(t, e, loginBody(t, testUsername, testPassword))

	return &changeAnswerServer{install: installed, e: e, cookies: cookies, fingerprint: fingerprint}
}

// token makes a token with the scopes given.
func (s *changeAnswerServer) token(t *testing.T, scopes ...string) string {
	t.Helper()

	rec := do(s.e, http.MethodPost, "/api/token",
		`{"name":"changes","scopes":["`+strings.Join(scopes, `","`)+`"],"account_password":`+jsonString(t, testPassword)+`}`, // hook:allow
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
func (s *changeAnswerServer) send(method, target, body, token string) *httptest.ResponseRecorder {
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

// changeCase is one change, what it answers a token without read with, and
// what of the stored rows it answers a caller that may read with.
type changeCase struct {
	name   string
	method string
	path   string
	body   func(t *testing.T, s *changeAnswerServer) string
	status int
	// bare is the data the change answers a token without read with, as JSON,
	// or "" for an answer that carries none.
	bare string
	// full is a value that was stored before the change and that the change
	// did not send, which the answer to a caller that may read carries.
	full string
}

func fixedBody(body string) func(t *testing.T, s *changeAnswerServer) string {
	return func(*testing.T, *changeAnswerServer) string { return body }
}

// changeCases are in an order that runs against one installation: the key is
// approved once, and the ids the creations are given follow from the rows the
// server was built with.
var changeCases = []changeCase{
	{
		name: "a change of a Host that sends nothing", method: http.MethodPut, path: "/api/host/1",
		body: fixedBody(`{}`), status: http.StatusOK, bare: `{"id":1}`, full: storedHostAddress,
	},
	{
		name: "a change of the description of a Host", method: http.MethodPut, path: "/api/host/1",
		body: fixedBody(`{"description":"sent"}`), status: http.StatusOK, bare: `{"id":1}`, full: storedSocksSources,
	},
	{
		name: "a registration of a Host", method: http.MethodPost, path: "/api/host",
		body:   fixedBody(`{"address":"198.51.100.9","port":22,"user":"sent","password":"sent-password"}`), // hook:allow
		status: http.StatusCreated, bare: `{"id":2}`, full: `"socks_bind_scope"`,
	},
	{
		name: "an approval of a host key", method: http.MethodPost, path: "/api/host/1/host-key",
		body: func(t *testing.T, s *changeAnswerServer) string {
			return `{"fingerprint":` + jsonString(t, s.fingerprint) + `}`
		},
		status: http.StatusOK, bare: `{"id":1}`, full: storedHostUser,
	},
	{
		name: "a reconnect of a Host", method: http.MethodPost, path: "/api/host/1/reconnect",
		body: fixedBody(``), status: http.StatusOK, bare: ``, full: `"local_forwards"`,
	},
	{
		name: "a change of the service ports of a Host", method: http.MethodPut, path: "/api/host/1/service-port",
		body: fixedBody(`{"add":[1]}`), status: http.StatusOK, bare: ``, full: `"added":1`,
	},
	{
		name: "a registration of a service port", method: http.MethodPost, path: "/api/service-port",
		body:   fixedBody(`{"service_address":"198.51.100.150","service_port":80,"local_port":18080}`),
		status: http.StatusCreated, bare: `{"id":2}`, full: `"created_at"`,
	},
	{
		name: "a change of a service port", method: http.MethodPut, path: "/api/service-port/1",
		body:   fixedBody(`{"service_address":"198.51.100.141","service_port":5433,"local_port":15433}`),
		status: http.StatusOK, bare: `{"id":1}`, full: `"created_at"`,
	},
	{
		name: "a local forward added to a Host", method: http.MethodPost, path: "/api/host/1/local-forward",
		body:   fixedBody(`{"local_port":26000,"target_address":"203.0.113.88","target_port":22}`),
		status: http.StatusCreated, bare: `{"host_id":1,"number":2}`, full: `"status"`,
	},
	{
		name: "a change of a local forward", method: http.MethodPut, path: "/api/host/1/local-forward/1",
		body:   fixedBody(`{"local_port":25433,"target_address":"203.0.113.89","target_port":3307}`),
		status: http.StatusOK, bare: `{"host_id":1,"number":1}`, full: storedForwardSources,
	},
	{
		name: "a save of the settings that sends nothing", method: http.MethodPut, path: "/api/settings",
		body: fixedBody(`{}`), status: http.StatusOK, bare: ``, full: storedMailServer,
	},
	{
		name: "a save of one setting", method: http.MethodPut, path: "/api/settings",
		body: fixedBody(`{"alert_after_sec":45}`), status: http.StatusOK, bare: ``, full: storedMailRecipients,
	},
	{
		name: "an import of the settings", method: http.MethodPost, path: "/api/import/settings",
		body: func(t *testing.T, _ *changeAnswerServer) string {
			return importSettingsBody(t, sealedSettingsFile(t,
				map[string]interface{}{"alert_after_sec": 30, "smtp_host": storedMailServer}, testExportPassword))
		},
		status: http.StatusOK, bare: ``, full: storedMailRecipients,
	},
	{
		name: "a look for a newer release", method: http.MethodPost, path: "/api/update/check",
		body: fixedBody(``), status: http.StatusOK, bare: ``, full: `"tag":"v3.7.5"`,
	},
	{
		name: "an install of the newer release", method: http.MethodPost, path: "/api/update/install",
		body:   fixedBody(`{"password":"` + testPassword + `"}`), // hook:allow
		status: http.StatusOK, bare: ``, full: `"version":"3.7.4"`,
	},
	{
		name: "a restart", method: http.MethodPost, path: "/api/restart",
		body: fixedBody(``), status: http.StatusOK, bare: ``, full: `"comes_back":true`,
	},
}

// storedValues are what every change in changeCases leaves unsent.
var storedValues = []string{
	storedHostAddress, storedHostUser, storedHostNote, storedSocksSources, storedForwardSources,
	storedForwardTarget, storedMailRecipients, storedServiceAddress, storedServicePortNote,
}

// changeAnswer is an answer to a change as a script reads it, with data kept as
// it was written.
type changeAnswer struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

func runChangeCase(t *testing.T, s *changeAnswerServer, tc changeCase, token string) changeAnswer {
	t.Helper()

	rec := s.send(tc.method, tc.path, tc.body(t, s), token)
	if rec.Code != tc.status {
		t.Fatalf("%s answered %d, want %d: %s", tc.name, rec.Code, tc.status, rec.Body.String())
	}

	var answer changeAnswer

	err := json.Unmarshal(rec.Body.Bytes(), &answer)
	if err != nil {
		t.Fatalf("failed to decode the answer to %s %q: %v", tc.name, rec.Body.String(), err)
	}

	if !answer.Success {
		t.Fatalf("%s answered without success: %s", tc.name, rec.Body.String())
	}

	return answer
}

// TestAChangeAnswersATokenThatCannotReadOnlyWhatItSent is the leak: a token
// made without read was refused GET /api/host/1 and was handed the same Host by
// PUT /api/host/1 with an empty body, and the settings by PUT /api/settings with
// one, along with every other change whose answer was the row it wrote. The
// mail server is sent in the import, so that what is held back there is the
// setting the file did not name.
func TestAChangeAnswersATokenThatCannotReadOnlyWhatItSent(t *testing.T) {
	s := newChangeAnswerServer(t)
	noRead := s.token(t, TokenScopeHosts, TokenScopeTunnels, TokenScopeHostKeys, TokenScopeSettings,
		TokenScopeTransfer, TokenScopeOperations)

	for _, tc := range changeCases {
		answer := runChangeCase(t, s, tc, noRead)

		got := strings.TrimSpace(string(answer.Data))
		if got != tc.bare {
			t.Errorf("%s answered a token without read with data %s, want %q", tc.name, got, tc.bare)
		}

		for _, value := range storedValues {
			if strings.Contains(got, value) {
				t.Errorf("%s answered a token without read with the stored %q: %s", tc.name, value, got)
			}
		}
	}
}

// TestAChangeAnswersAReaderWhatItWrote holds a session and a token made with
// read to the answers they had: the row or the settings the change left.
func TestAChangeAnswersAReaderWhatItWrote(t *testing.T) {
	for _, caller := range []string{"session", "token with read"} {
		t.Run(caller, func(t *testing.T) {
			s := newChangeAnswerServer(t)

			token := ""
			if caller != "session" {
				token = s.token(t, TokenScopeRead, TokenScopeHosts, TokenScopeTunnels, TokenScopeHostKeys,
					TokenScopeSettings, TokenScopeTransfer, TokenScopeOperations)
			}

			for _, tc := range changeCases {
				answer := runChangeCase(t, s, tc, token)

				if !strings.Contains(string(answer.Data), tc.full) {
					t.Errorf("%s answered the %s without %q: %s", tc.name, caller, tc.full, answer.Data)
				}
			}
		})
	}
}

// wrongFingerprint is a fingerprint no key waiting on a Host has.
const wrongFingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// What a token that cannot read is told in place of the fingerprint waiting,
// written out as strings, so that what a script matches on is what is held
// still.
const (
	withheldFingerprintCode = "host.host_key.fingerprint_withheld"
	withheldFingerprintText = "not shown to a token made without the read scope"
)

// fingerprintRefusal is a refusal of a host key approval as a script reads it,
// whether it is the whole answer or one Host of a bulk approval.
type fingerprintRefusal struct {
	Error string    `json:"error"`
	Code  string    `json:"error_code"`
	Args  errorArgs `json:"error_args"`
}

// fingerprintRefusals sends a wrong fingerprint to the approval of one Host and
// to the bulk approval, and answers the two refusals.
func fingerprintRefusals(t *testing.T, s *changeAnswerServer, token string) []fingerprintRefusal {
	t.Helper()

	rec := s.send(http.MethodPost, "/api/host/1/host-key", `{"fingerprint":"`+wrongFingerprint+`"}`, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("the approval of a wrong fingerprint answered %d, want 409: %s", rec.Code, rec.Body.String())
	}

	var single fingerprintRefusal

	err := json.Unmarshal(rec.Body.Bytes(), &single)
	if err != nil {
		t.Fatalf("failed to decode the refusal %q: %v", rec.Body.String(), err)
	}

	rec = s.send(http.MethodPost, "/api/host-key",
		`{"hosts":[{"host_id":1,"fingerprint":"`+wrongFingerprint+`"}]}`, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("the bulk approval of a wrong fingerprint answered %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var bulk struct {
		Data struct {
			Approved int                  `json:"approved"`
			Hosts    []fingerprintRefusal `json:"hosts"`
		} `json:"data"`
	}

	err = json.Unmarshal(rec.Body.Bytes(), &bulk)
	if err != nil {
		t.Fatalf("failed to decode the bulk answer %q: %v", rec.Body.String(), err)
	}

	if bulk.Data.Approved != 0 || len(bulk.Data.Hosts) != 1 {
		t.Fatalf("the bulk approval of a wrong fingerprint answered %s", rec.Body.String())
	}

	return []fingerprintRefusal{single, bulk.Data.Hosts[0]}
}

// TestAWrongFingerprintDoesNotTellATokenThatCannotReadTheOneWaiting is the
// way round the comparison the approval makes: a token made without read is
// refused the list of the keys waiting, sent a wrong fingerprint, and was told
// the right one in the refusal, which it then approved. The code and the status
// stay what they are; the fingerprint is not in the args or in the sentence.
func TestAWrongFingerprintDoesNotTellATokenThatCannotReadTheOneWaiting(t *testing.T) {
	s := newChangeAnswerServer(t)
	noRead := s.token(t, TokenScopeHostKeys)

	for i, refused := range fingerprintRefusals(t, s, noRead) {
		if refused.Code != string(errHostKeyFingerprintChanged) {
			t.Errorf("refusal %d is under %q, want %q", i, refused.Code, errHostKeyFingerprintChanged)
		}

		whole, _ := json.Marshal(refused)
		if strings.Contains(string(whole), s.fingerprint) {
			t.Errorf("refusal %d tells a token without read the fingerprint waiting: %s", i, whole)
		}

		if refused.Args["waiting_code"] != withheldFingerprintCode ||
			refused.Args["waiting"] != withheldFingerprintText {
			t.Errorf("refusal %d names the fingerprint %q under %q, want %q under %q", i, refused.Args["waiting"],
				refused.Args["waiting_code"], withheldFingerprintText, withheldFingerprintCode)
		}

		if strings.Contains(refused.Error, "{waiting}") || !strings.Contains(refused.Error, withheldFingerprintText) {
			t.Errorf("refusal %d says %q", i, refused.Error)
		}
	}
}

// TestAWrongFingerprintTellsAReaderTheOneWaiting holds a session and a token
// made with read to the refusal they had, which is what the screen shows the
// operator to compare against the server.
func TestAWrongFingerprintTellsAReaderTheOneWaiting(t *testing.T) {
	for _, caller := range []string{"session", "token with read"} {
		t.Run(caller, func(t *testing.T) {
			s := newChangeAnswerServer(t)

			token := ""
			if caller != "session" {
				token = s.token(t, TokenScopeRead, TokenScopeHostKeys)
			}

			for i, refused := range fingerprintRefusals(t, s, token) {
				if refused.Code != string(errHostKeyFingerprintChanged) || refused.Args["waiting"] != s.fingerprint ||
					refused.Args["waiting_code"] != "" || !strings.Contains(refused.Error, s.fingerprint) {
					t.Errorf("refusal %d to the %s is %+v, want the fingerprint %q", i, caller, refused, s.fingerprint)
				}
			}
		})
	}
}
