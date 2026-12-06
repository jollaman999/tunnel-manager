package api

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/go-playground/validator/v10"
	"github.com/jollaman999/tunnel-manager/internal/auth"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// The passwords below are made up. They are never sent anywhere and no account
// is served with them.
const (
	testPassword      = "not-a-real-one-1" // hook:allow
	testOtherPassword = "not-a-real-one-2" // hook:allow
	testNewPassword   = "not-a-real-one-3" // hook:allow
	testUsername      = "operator"
)

// newAccountStubDB answers every read of the account with user, and the host
// listing with one row, so a request that gets past the middleware can be told
// apart from one that does not by its status alone.
func newAccountStubDB(t *testing.T, user models.User) *gorm.DB {
	t.Helper()

	db, _ := newTxRecordingDB(t)

	err := db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *models.User:
			*dest = user
		case *[]models.Host:
			*dest = []models.Host{{ID: 1, Address: "192.0.2.1", Port: 22, User: "root", Enabled: true}}
		}
		tx.RowsAffected = 1
	})
	if err != nil {
		t.Fatalf("failed to replace the query callback: %v", err)
	}

	return db
}

// newTestAccount returns the account row a test logs in against. The password
// is hashed afresh on every call, so that two accounts made here never share a
// hash, and at the lowest cost bcrypt takes, because the tests of the login
// limit have dozens of passwords each compared against it: at the default cost
// one compare takes more than half a second under the race detector, and those
// tests alone would add minutes to a run of this package with it.
func newTestAccount(t *testing.T, setupRequired bool) models.User {
	t.Helper()

	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("failed to hash the password: %v", err)
	}

	return testAccountOf(string(hash), setupRequired)
}

// newSlowTestAccount is newTestAccount with the password hashed the way the
// startup hashes it. It is for the tests that send wrong passwords all at once
// and hold that they are counted as they are let through: they rely on the
// first few still being in bcrypt when the rest ask the limiter, which a
// compare at the lowest cost is over too soon to promise.
func newSlowTestAccount(t *testing.T, setupRequired bool) models.User {
	t.Helper()

	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("failed to hash the password: %v", err)
	}

	return testAccountOf(hash, setupRequired)
}

// testAccountOf is the account row newTestAccount and newSlowTestAccount
// return, around the hash each of them made.
func testAccountOf(hash string, setupRequired bool) models.User {
	user := models.User{ID: 1, PasswordHash: hash, SetupRequired: setupRequired}
	if !setupRequired {
		user.Username = testUsername
	}

	return user
}

// newTestServer wires the routes against an account that is only read, and an
// initial password file that is not there, which is every test but the ones
// that watch the setup write.
func newTestServer(t *testing.T, user models.User) (*echo.Echo, *AuthHandler) {
	t.Helper()

	return newServer(t, newAccountStubDB(t, user), zap.NewNop(),
		filepath.Join(t.TempDir(), "initial-password"))
}

// newServer wires the routes the way main does: the session middleware on the
// /api group, then the login, the logout, the setup and one of the existing
// handlers.
func newServer(t *testing.T, db *gorm.DB, logger *zap.Logger, passwordFile string) (*echo.Echo, *AuthHandler) {
	t.Helper()

	e := echo.New()
	e.Validator = &testValidator{validator: validator.New()}

	authHandler := NewAuthHandler(db, logger, passwordFile)
	h := NewHandler(db, &wakeRecorder{tx: &txConnPool{}}, zap.NewNop(), newTestCipher(t))

	g := e.Group("/api")
	g.Use(authHandler.RequireSession())
	g.POST("/login", authHandler.Login)
	g.POST("/logout", authHandler.Logout)
	g.GET("/setup", authHandler.GetSetup)
	g.POST("/setup", authHandler.Setup)
	g.GET("/host", h.ListHosts)

	return e, authHandler
}

// leaveSessionOnContext puts on the context what RequireSession leaves there:
// the account of the session, and the limiter the failed password checks of
// that session are counted on. It is what a test that calls a handler directly,
// with no middleware in front of it, stands in for.
//
// The limiter is a handler of its own and a fresh one, so nothing has been
// counted against the call before it arrives. It is given no database because
// the counters read none: what it is here for is the address the request came
// from and the failures counted against it.
func leaveSessionOnContext(c *echo.Context, userID uint) {
	c.Set(contextUserIDKey, userID)
	c.Set(contextPasswordLimiterKey, accountPasswordLimiter(NewAuthHandler(nil, zap.NewNop(), "")))
}

// testResponse is models.Response as a client reads it back.
type testResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Data    struct {
		SetupRequired bool   `json:"setup_required"`
		CSRFToken     string `json:"csrf_token"`
		Device        string `json:"device"`
	} `json:"data"`
}

// do sends one request, with the cookies attached that were handed in, and
// returns the recorder. The key of a session rides among them as csrfKey makes
// it, and is put in the header and not in a cookie, which is what the page does
// with the key it keeps: a test that wants a request to arrive without the key
// leaves it out and sends the session cookie alone. carry says the same of the
// device value.
func do(e *echo.Echo, method, target, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return doOverTLS(e, false, method, target, body, cookies...)
}

// doOverTLS is do with a say over whether the request arrived over TLS this
// process terminated itself. That is what decides Secure on the cookies of the
// answer, and with it which name they carry, so a test that reads a name back
// has to be able to send both kinds of request.
func doOverTLS(e *echo.Echo, overTLS bool, method, target, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

	if overTLS {
		// An empty state is enough: echo asks whether there is one.
		req.TLS = &tls.ConnectionState{}
	}

	carry(req, cookies)

	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	return rec
}

// carry puts on req what a client holds. The key of a session and the device
// value ride among the cookies as csrfKey and deviceKey make them, and go in
// the headers they are named after, which is what the page does with what it
// keeps; everything else goes as a cookie.
func carry(req *http.Request, cookies []*http.Cookie) {
	for _, cookie := range cookies {
		if cookie == nil {
			continue
		}

		if cookie.Name == csrfHeaderName || cookie.Name == deviceHeaderName {
			req.Header.Set(cookie.Name, cookie.Value)

			continue
		}

		req.AddCookie(cookie)
	}
}

// isCookieFor reports whether the cookie is the one for base, under the guarded
// name or the bare one. A test does not decide which of the two the server used
// on a given request, so it accepts either and checks the name where the name
// is what is under test.
func isCookieFor(cookie *http.Cookie, base string) bool {
	return cookie.Name == base || cookie.Name == hostCookiePrefix+base
}

// sessionCookieOf returns the session cookie the answer set, or nil.
func sessionCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if isCookieFor(cookie, sessionCookieName) {
			return cookie
		}
	}

	return nil
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) testResponse {
	t.Helper()

	var resp testResponse

	err := json.Unmarshal(rec.Body.Bytes(), &resp)
	if err != nil {
		t.Fatalf("failed to decode the body %q: %v", rec.Body.String(), err)
	}

	return resp
}

// login logs in and returns the answer together with the session cookie it set.
func login(t *testing.T, e *echo.Echo, body string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()

	return loginOverTLS(t, e, false, body)
}

// loginOverTLS is login with a say over how the request arrives, which decides
// the name the cookies of the answer carry.
func loginOverTLS(t *testing.T, e *echo.Echo, overTLS bool, body string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()

	rec := doOverTLS(e, overTLS, http.MethodPost, "/api/login", body, nil)

	return rec, sessionCookieOf(rec)
}

// csrfKey is the key of a session in the shape do takes it in. It is named
// after the header it goes out in, which no cookie is, so do can tell it from
// the cookies it travels among and put it where the page puts it.
func csrfKey(value string) *http.Cookie {
	return &http.Cookie{Name: csrfHeaderName, Value: value}
}

// csrfKeyOf returns the key of the session the login answered with, as csrfKey
// makes it, or nil where the answer carries none. It is read out of the body,
// the one place the server hands it out.
func csrfKeyOf(rec *httptest.ResponseRecorder) *http.Cookie {
	var resp testResponse

	err := json.Unmarshal(rec.Body.Bytes(), &resp)
	if err != nil || resp.Data.CSRFToken == "" {
		return nil
	}

	return csrfKey(resp.Data.CSRFToken)
}

// csrfCookieOf returns the cookie the answer set under the name the key of a
// session went out in before it was taken out of cookies, or nil.
func csrfCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if isCookieFor(cookie, csrfCookieName) {
			return cookie
		}
	}

	return nil
}

// csrfLoginCookies logs in and returns what a client holds afterwards: the
// session cookie and the key that belongs to it, as csrfKey makes it. Every
// request behind the session has to carry both.
func csrfLoginCookies(t *testing.T, e *echo.Echo, body string) []*http.Cookie {
	t.Helper()

	return csrfLoginCookiesOverTLS(t, e, false, body)
}

// csrfLoginCookiesOverTLS is csrfLoginCookies with a say over how the request
// arrives. A test that wants the guarded cookie names has to log in over TLS,
// since that is what the server hands them out on.
func csrfLoginCookiesOverTLS(t *testing.T, e *echo.Echo, overTLS bool, body string) []*http.Cookie {
	t.Helper()

	rec, session := loginOverTLS(t, e, overTLS, body)
	if session == nil {
		t.Fatalf("the login set no session cookie, body: %s", rec.Body.String())
	}

	key := csrfKeyOf(rec)
	if key == nil {
		t.Fatalf("the login answered with no csrf_token, body: %s", rec.Body.String())
	}

	return []*http.Cookie{session, key}
}

// TestApiIsRefusedWithoutASession pins down that the middleware covers the
// routes that were registered before it, which is every route the API had
// before there was a login.
func TestApiIsRefusedWithoutASession(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, true))

	rec := do(e, http.MethodGet, "/api/host", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}
}

// TestLoginBeforeTheSetupTakesThePasswordAlone covers the first login: the
// account has no username yet, so the password is all there is to send, and the
// answer has to say that the setup is still ahead.
func TestLoginBeforeTheSetupTakesThePasswordAlone(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, true))

	rec, cookie := login(t, e, `{"password":"`+testPassword+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	if cookie == nil {
		t.Fatalf("no %s cookie was set, Set-Cookie: %v", sessionCookieName, rec.Result().Header["Set-Cookie"])
	}
	if cookie.Value == "" {
		t.Errorf("the session cookie carries no token")
	}
	if !cookie.HttpOnly {
		t.Errorf("the session cookie is not HttpOnly: %s", rec.Result().Header.Get("Set-Cookie"))
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want %v", cookie.SameSite, http.SameSiteLaxMode)
	}
	if cookie.Path != "/" {
		t.Errorf("path = %q, want /", cookie.Path)
	}
	// The test request is plain HTTP, and a Secure cookie would never come back
	// on it.
	if cookie.Secure {
		t.Errorf("the session cookie is Secure on a plain HTTP request")
	}

	// The token itself is a credential, so only the attributes are logged.
	_, attributes, _ := strings.Cut(rec.Result().Header.Get("Set-Cookie"), ";")
	t.Logf("Set-Cookie: %s=<token>;%s", sessionCookieName, attributes)

	resp := decode(t, rec)
	if !resp.Success {
		t.Errorf("success = false, body: %s", rec.Body.String())
	}
	if !resp.Data.SetupRequired {
		t.Errorf("data.setup_required = false, want true, body: %s", rec.Body.String())
	}
}

// TestFailedLoginsAreAnsweredTheSameWay pins down that the answer does not say
// which half of the credentials was wrong, and that no session is handed out.
func TestFailedLoginsAreAnsweredTheSameWay(t *testing.T) {
	tests := []struct {
		name          string
		setupRequired bool
		body          string
	}{
		{
			name:          "wrong password before the setup",
			setupRequired: true,
			body:          `{"password":"` + testOtherPassword + `"}`,
		},
		{
			name:          "wrong password",
			setupRequired: false,
			body:          `{"username":"` + testUsername + `","password":"` + testOtherPassword + `"}`,
		},
		{
			name:          "wrong username",
			setupRequired: false,
			body:          `{"username":"someone-else","password":"` + testPassword + `"}`,
		},
	}

	bodies := make(map[string]string)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := newTestServer(t, newTestAccount(t, tt.setupRequired))

			rec, cookie := login(t, e, tt.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
			}
			if cookie != nil {
				t.Errorf("a session cookie was set on a failed login")
			}

			resp := decode(t, rec)
			if resp.Success {
				t.Errorf("success = true on a failed login")
			}
			if resp.Error != invalidCredentialsMessage {
				t.Errorf("error = %q, want %q", resp.Error, invalidCredentialsMessage)
			}

			bodies[tt.name] = rec.Body.String()
		})
	}

	// The two failures that differ only in which half was wrong have to read
	// the same, or the answer tells which half was right.
	if bodies["wrong password"] != bodies["wrong username"] {
		t.Errorf("a wrong password and a wrong username are answered differently: %q and %q",
			bodies["wrong password"], bodies["wrong username"])
	}
}

// TestSessionBeforeTheSetupReachesOnlyTheSetup pins down the gate: the session
// is good, and everything but the setup and the logout is still refused.
func TestSessionBeforeTheSetupReachesOnlyTheSetup(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, true))

	cookies := csrfLoginCookies(t, e, `{"password":"`+testPassword+`"}`)

	rec := do(e, http.MethodGet, "/api/host", "", cookies...)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusForbidden, rec.Body.String())
	}

	resp := decode(t, rec)
	if !strings.Contains(resp.Error, "setup") {
		t.Errorf("error = %q, want it to say that the setup is not finished", resp.Error)
	}

	// The setup is the one path the gate lets through. The body is empty, so
	// the handler behind it answers 400, and what is observed here is that the
	// answer came from the handler rather than from the gate.
	rec = do(e, http.MethodPost, setupPath, `{}`, cookies...)
	if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
		t.Errorf("the middleware refused %s with %d", setupPath, rec.Code)
	}
	t.Logf("POST %s with a session from before the setup answered %d", setupPath, rec.Code)
}

// TestSessionAfterTheSetupReachesTheApi covers the ordinary case: a username
// and a password, and the session gets at the API.
func TestSessionAfterTheSetupReachesTheApi(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, false))

	rec, cookie := login(t, e, `{"username":"`+testUsername+`","password":"`+testPassword+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if cookie == nil {
		t.Fatalf("the login set no session cookie")
	}

	resp := decode(t, rec)
	if resp.Data.SetupRequired {
		t.Errorf("data.setup_required = true on an account that is set up")
	}

	rec = do(e, http.MethodGet, "/api/host", "", cookie, csrfKeyOf(rec))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
}

// TestLogoutEndsTheSession pins down that the cookie a client keeps is worth
// nothing after the logout, and that a logout without a session is not an error.
func TestLogoutEndsTheSession(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, false))

	cookies := csrfLoginCookies(t, e, `{"username":"`+testUsername+`","password":"`+testPassword+`"}`)

	rec := do(e, http.MethodPost, "/api/logout", "", cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	expired := sessionCookieOf(rec)
	if expired == nil || expired.MaxAge >= 0 {
		t.Errorf("the logout did not expire the cookie: %v", expired)
	}

	// The key of the session was never in a cookie, so there is none to
	// expire, and a browser that held none is not handed one either.
	if csrf := csrfCookieOf(rec); csrf != nil {
		t.Errorf("the logout set the %s cookie, MaxAge %d", csrf.Name, csrf.MaxAge)
	}

	rec = do(e, http.MethodGet, "/api/host", "", cookies...)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}

	// A client that has already lost its session still gets an answer it can
	// act on.
	rec = do(e, http.MethodPost, "/api/logout", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout without a session: status = %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestLoginIsNotBehindTheSessionCheck pins down that the middleware does not
// lock out the one request that exists to get past it.
func TestLoginIsNotBehindTheSessionCheck(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, false))

	rec := do(e, http.MethodPost, "/api/login", `{"username":"`+testUsername+`","password":"`+testPassword+`"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
}

// TestAnExpiredSessionIsRefused moves the clock of the store past the lifetime
// rather than waiting for it, and pins down that the session is gone from the
// map afterwards instead of only being refused.
func TestAnExpiredSessionIsRefused(t *testing.T) {
	e, authHandler := newTestServer(t, newTestAccount(t, false))

	_, cookie := login(t, e, `{"username":"`+testUsername+`","password":"`+testPassword+`"}`)
	if cookie == nil {
		t.Fatalf("the login set no session cookie")
	}

	authHandler.sessions.now = func() time.Time {
		return time.Now().Add(sessionLifetime + time.Minute)
	}

	rec := do(e, http.MethodGet, "/api/host", "", cookie)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}

	authHandler.sessions.mu.RLock()
	left := len(authHandler.sessions.sessions)
	authHandler.sessions.mu.RUnlock()

	if left != 0 {
		t.Errorf("the expired session is still in the store: %d left", left)
	}
}

// TestTheSessionDeadlineSlides pins down that a session that keeps being used
// outlives the lifetime counted from the login.
func TestTheSessionDeadlineSlides(t *testing.T) {
	store := NewSessionStore()

	now := time.Now()
	store.now = func() time.Time { return now }

	token, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	// Two lookups, each an hour before the deadline of the one before it.
	for i := 0; i < 2; i++ {
		now = now.Add(sessionLifetime - time.Hour)

		_, _, ok := store.Lookup(token)
		if !ok {
			t.Fatalf("the session was refused %v after the login", time.Duration(i+1)*(sessionLifetime-time.Hour))
		}
	}
}

// TestTheSessionRunsOutAtTheAbsoluteDeadline pins down the bound the sliding
// deadline does not give: a session that is looked up often enough to never
// run out on the sliding deadline is still gone once it is a week old.
//
// The sliding deadline of the session is read out before the last lookup and
// held against the clock that lookup runs at, so that a change which broke the
// sliding renewal could not make this test pass for the wrong reason.
func TestTheSessionRunsOutAtTheAbsoluteDeadline(t *testing.T) {
	store := NewSessionStore()

	start := time.Now()
	now := start
	store.now = func() time.Time { return now }

	token, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	// One lookup an hour before every sliding deadline, for as long as that
	// stays inside the absolute one.
	step := sessionLifetime - time.Hour
	for now.Add(step).Sub(start) < sessionAbsoluteLifetime {
		now = now.Add(step)

		_, _, ok := store.Lookup(token)
		if !ok {
			t.Fatalf("the session was refused %v after the login, which is inside the absolute lifetime of %v",
				now.Sub(start), sessionAbsoluteLifetime)
		}
	}

	if now.Sub(start) <= sessionLifetime {
		t.Fatalf("the session was only kept alive for %v, which is inside one sliding lifetime of %v: "+
			"the loop proves nothing about sliding past it", now.Sub(start), sessionLifetime)
	}

	store.mu.RLock()
	sliding := store.sessions[token].expiresAt
	store.mu.RUnlock()

	now = start.Add(sessionAbsoluteLifetime)

	if !now.Before(sliding) {
		t.Fatalf("the sliding deadline %v had already run out at %v, so a refusal below would not be "+
			"the absolute deadline doing it", sliding.Sub(start), now.Sub(start))
	}

	_, _, ok := store.Lookup(token)
	if ok {
		t.Fatalf("the session was still taken %v after the login, with an absolute lifetime of %v",
			now.Sub(start), sessionAbsoluteLifetime)
	}

	store.mu.RLock()
	left := len(store.sessions)
	store.mu.RUnlock()

	if left != 0 {
		t.Errorf("the session past its absolute deadline is still in the store: %d left", left)
	}
}

// TestASessionInConstantUseIsRefusedOnceItIsTooOld is the same bound seen from
// the outside: the middleware answers a session that is past the absolute
// deadline the way it answers one that has no session at all, while the same
// requests made before that point are served.
func TestASessionInConstantUseIsRefusedOnceItIsTooOld(t *testing.T) {
	e, authHandler := newTestServer(t, newTestAccount(t, false))

	start := time.Now()
	now := start
	authHandler.sessions.now = func() time.Time { return now }

	cookies := csrfLoginCookies(t, e, `{"username":"`+testUsername+`","password":"`+testPassword+`"}`)

	step := sessionLifetime - time.Hour
	for now.Add(step).Sub(start) < sessionAbsoluteLifetime {
		now = now.Add(step)

		rec := do(e, http.MethodGet, "/api/host", "", cookies...)
		if rec.Code != http.StatusOK {
			t.Fatalf("%v after the login: status = %d, want %d, body: %s",
				now.Sub(start), rec.Code, http.StatusOK, rec.Body.String())
		}
	}

	now = start.Add(sessionAbsoluteLifetime)

	rec := do(e, http.MethodGet, "/api/host", "", cookies...)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("%v after the login: status = %d, want %d, body: %s",
			now.Sub(start), rec.Code, http.StatusUnauthorized, rec.Body.String())
	}

	authHandler.sessions.mu.RLock()
	left := len(authHandler.sessions.sessions)
	authHandler.sessions.mu.RUnlock()

	if left != 0 {
		t.Errorf("the session past its absolute deadline is still in the store: %d left", left)
	}
}

// TestALoginDropsTheSessionsThatRanOutUnseen pins down what Lookup cannot do.
// A session whose token is never sent again is never looked up again, so the
// only thing that ever visits that entry is the login of somebody else.
//
// The store is read through the map rather than through Lookup, because a
// Lookup would drop the entry itself and the test would then pass with no
// sweep in Create at all.
func TestALoginDropsTheSessionsThatRanOutUnseen(t *testing.T) {
	store := NewSessionStore()

	now := time.Now()
	store.now = func() time.Time { return now }

	first, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	second, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	now = now.Add(sessionLifetime)

	third, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	store.mu.RLock()
	defer store.mu.RUnlock()

	gone := map[string]string{"first": first, "second": second}
	for name, token := range gone {
		_, ok := store.sessions[token]
		if ok {
			t.Errorf("the %s session was still in the store one sliding lifetime (%v) after it was made, "+
				"having never been looked up", name, sessionLifetime)
		}
	}

	_, ok := store.sessions[third]
	if !ok {
		t.Errorf("the session the login just made is not in the store")
	}

	if len(store.sessions) != 1 {
		t.Errorf("the store holds %d sessions, want the 1 that has not run out", len(store.sessions))
	}
}

// TestALoginKeepsTheSessionsThatAreStillLive is the other half of the sweep:
// it drops what has run out and nothing else, so one client signing in does
// not sign another one out. That is what DeleteAllExcept is for, and it is
// called where the credentials changed rather than on every login.
func TestALoginKeepsTheSessionsThatAreStillLive(t *testing.T) {
	store := NewSessionStore()

	now := time.Now()
	store.now = func() time.Time { return now }

	first, csrfToken, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	now = now.Add(sessionLifetime - time.Hour)

	_, _, err = store.Create(2, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	userID, csrf, ok := store.Lookup(first)
	if !ok {
		t.Fatalf("the session was dropped by a login an hour before its deadline of %v", sessionLifetime)
	}

	if userID != 1 || csrf != csrfToken {
		t.Errorf("the session came back as account %d with CSRF token %q, want account 1 with %q",
			userID, csrf, csrfToken)
	}
}

// TestALoginCrossedByDeleteAllExceptMakesNoSession pins the half of the race
// the store decides. A login takes the generation before it reads the
// account, the credentials change and every other session is ended while its
// bcrypt runs, and the session it then asks for is refused: nothing would be
// left to end it otherwise. A login that took the generation after the change
// is not refused, so the counter is not one that refuses everything after the
// first change.
func TestALoginCrossedByDeleteAllExceptMakesNoSession(t *testing.T) {
	store := NewSessionStore()

	kept, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	before := store.Generation()

	store.DeleteAllExcept(kept)

	token, csrfToken, err := store.Create(1, before)
	if !errors.Is(err, errSessionsEndedSince) {
		t.Fatalf("Create with the generation from before DeleteAllExcept returned %v, want %v",
			err, errSessionsEndedSince)
	}

	if token != "" || csrfToken != "" {
		t.Errorf("the refused Create handed out the tokens %q and %q", token, csrfToken)
	}

	store.mu.RLock()
	left := len(store.sessions)
	store.mu.RUnlock()

	if left != 1 {
		t.Errorf("the store holds %d sessions after the refused Create, want the 1 DeleteAllExcept kept", left)
	}

	after, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create with the generation from after DeleteAllExcept returned an error: %v", err)
	}

	_, _, ok := store.Lookup(after)
	if !ok {
		t.Errorf("the session made after DeleteAllExcept is not in the store")
	}
}

// TestALoginDropsASessionPastOnlyTheAbsoluteDeadline pins that the sweep
// weighs both deadlines and not the sliding one alone.
//
// The session is kept alive by lookups until it is a week old, so its sliding
// deadline is still in the future at the point the login below runs and the
// only thing that has run out is the deadline counted from the login. That is
// checked before the login rather than assumed, so a change to either lifetime
// cannot leave this test passing for the other reason.
func TestALoginDropsASessionPastOnlyTheAbsoluteDeadline(t *testing.T) {
	store := NewSessionStore()

	start := time.Now()
	now := start
	store.now = func() time.Time { return now }

	token, _, err := store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	step := sessionLifetime - time.Hour
	for now.Add(step).Sub(start) < sessionAbsoluteLifetime {
		now = now.Add(step)

		_, _, ok := store.Lookup(token)
		if !ok {
			t.Fatalf("the session was refused %v after the login, which is inside the absolute lifetime of %v",
				now.Sub(start), sessionAbsoluteLifetime)
		}
	}

	store.mu.RLock()
	sliding := store.sessions[token].expiresAt
	store.mu.RUnlock()

	now = start.Add(sessionAbsoluteLifetime)

	if !now.Before(sliding) {
		t.Fatalf("the sliding deadline %v had already run out at %v, so the entry going below would not be "+
			"the absolute deadline doing it", sliding.Sub(start), now.Sub(start))
	}

	_, _, err = store.Create(1, store.Generation())
	if err != nil {
		t.Fatalf("Create returned an error: %v", err)
	}

	store.mu.RLock()
	defer store.mu.RUnlock()

	_, ok := store.sessions[token]
	if ok {
		t.Errorf("the session was still in the store %v after the login that made it, with an absolute "+
			"lifetime of %v", now.Sub(start), sessionAbsoluteLifetime)
	}
}

// TestTheCookieSecureFlagFollowsTheProxySwitch covers what decides Secure on
// the session cookie the login hands out.
//
// The first rows are the behaviour with the switch off, which is what every
// caller that does not turn it on gets: TLS this process terminated itself,
// and nothing else, sets the flag. A forwarded header is a header any client
// can send, so with the switch off it is not read at all. The rest are the
// switch on, which is the operator saying that a proxy they run is the only
// thing that reaches this server.
//
// Every row checks the flags that are not Secure as well, because the switch
// is not supposed to touch them.
func TestTheCookieSecureFlagFollowsTheProxySwitch(t *testing.T) {
	tests := []struct {
		name           string
		trustProxy     bool
		tls            bool
		forwardedProto string
		wantSecure     bool
	}{
		{name: "plain HTTP and the switch off", wantSecure: false},
		{name: "TLS terminated here and the switch off", tls: true, wantSecure: true},
		{name: "the forwarded header is not read while the switch is off", forwardedProto: "https", wantSecure: false},
		{name: "forwarded https with the switch on", trustProxy: true, forwardedProto: "https", wantSecure: true},
		{name: "the forwarded scheme is compared without case", trustProxy: true, forwardedProto: "HTTPS", wantSecure: true},
		{name: "forwarded http with the switch on", trustProxy: true, forwardedProto: "http", wantSecure: false},
		{name: "no forwarded header with the switch on", trustProxy: true, wantSecure: false},
		{name: "the browser end of a chain of proxies is the entry read", trustProxy: true, forwardedProto: "https, http", wantSecure: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, authHandler := newTestServer(t, newTestAccount(t, false))
			authHandler.TrustProxyHeaders(tt.trustProxy)

			body := `{"username":"` + testUsername + `","password":"` + testPassword + `"}`

			req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

			if tt.forwardedProto != "" {
				req.Header.Set(echo.HeaderXForwardedProto, tt.forwardedProto)
			}

			if tt.tls {
				// An empty state is enough: echo asks whether there is one.
				req.TLS = &tls.ConnectionState{}
			}

			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			session := sessionCookieOf(rec)
			if session == nil {
				t.Fatalf("the login set no %s cookie", sessionCookieName)
			}

			if session.Secure != tt.wantSecure {
				t.Errorf("%s: Secure = %t, want %t", session.Name, session.Secure, tt.wantSecure)
			}

			if session.Path != "/" {
				t.Errorf("%s: Path = %q, want %q", session.Name, session.Path, "/")
			}

			if session.SameSite != http.SameSiteLaxMode {
				t.Errorf("%s: SameSite = %v, want %v", session.Name, session.SameSite, http.SameSiteLaxMode)
			}

			if !session.HttpOnly {
				t.Errorf("%s: HttpOnly = false, want true", sessionCookieName)
			}
		})
	}
}

// TestTheCookieNamesAreGuardedWhereTheyAreSecure pins down which name the
// session cookie goes out under, and that the attributes a browser demands of
// the guarded name are all there.
//
// A cookie carries no port, so a service on another port of this host can write
// over a cookie of this one and leave the operator unable to work. The guarded
// name is what stops that, and a browser only takes it from a Secure cookie
// with Path=/ and no Domain: a name that carried the prefix on a plain HTTP
// install would be dropped whole and no login there would ever finish. So the
// name follows Secure, and both halves of that are checked here.
func TestTheCookieNamesAreGuardedWhereTheyAreSecure(t *testing.T) {
	tests := []struct {
		name           string
		overTLS        bool
		trustProxy     bool
		forwardedProto string
		wantGuarded    bool
	}{
		{name: "plain HTTP, which is an install with HTTPS turned off", wantGuarded: false},
		{name: "TLS terminated here", overTLS: true, wantGuarded: true},
		{name: "forwarded https with the switch on", trustProxy: true, forwardedProto: "https", wantGuarded: true},
		{name: "forwarded http with the switch on", trustProxy: true, forwardedProto: "http", wantGuarded: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, authHandler := newTestServer(t, newTestAccount(t, false))
			authHandler.TrustProxyHeaders(tt.trustProxy)

			body := `{"username":"` + testUsername + `","password":"` + testPassword + `"}`

			req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

			if tt.forwardedProto != "" {
				req.Header.Set(echo.HeaderXForwardedProto, tt.forwardedProto)
			}

			if tt.overTLS {
				req.TLS = &tls.ConnectionState{}
			}

			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			session := sessionCookieOf(rec)
			if session == nil {
				t.Fatalf("the login set no session cookie, Set-Cookie: %v", rec.Result().Header["Set-Cookie"])
			}

			wantNames := map[string]string{
				sessionCookieName: sessionCookieName,
			}

			if tt.wantGuarded {
				wantNames[sessionCookieName] = hostCookiePrefix + sessionCookieName
			}

			pairs := []struct {
				base   string
				cookie *http.Cookie
			}{
				{base: sessionCookieName, cookie: session},
			}

			for _, pair := range pairs {
				if pair.cookie.Name != wantNames[pair.base] {
					t.Errorf("name = %q, want %q", pair.cookie.Name, wantNames[pair.base])
				}

				// The three attributes the guarded name is only taken with.
				// They are checked on the bare name as well, since that is
				// where the guarded one has to be able to move to.
				if pair.cookie.Secure != tt.wantGuarded {
					t.Errorf("%s: Secure = %t, want %t", pair.cookie.Name, pair.cookie.Secure, tt.wantGuarded)
				}

				if pair.cookie.Path != "/" {
					t.Errorf("%s: Path = %q, want %q", pair.cookie.Name, pair.cookie.Path, "/")
				}

				if pair.cookie.Domain != "" {
					t.Errorf("%s: Domain = %q, want it unset", pair.cookie.Name, pair.cookie.Domain)
				}
			}

			// The token is a credential, so only the attributes are logged.
			for _, line := range rec.Result().Header["Set-Cookie"] {
				name, rest, _ := strings.Cut(line, "=")
				_, attributes, _ := strings.Cut(rest, ";")
				t.Logf("Set-Cookie: %s=<token>;%s", name, attributes)
			}
		})
	}
}

// TestTheSessionWorksUnderBothCookieNames walks the whole flow on each of the
// two names: log in, make a call that needs the session and its key, log out,
// and check that the session is gone afterwards.
//
// The plain HTTP row is the install with HTTPS turned off, and it is the one
// that would break if the guarded name were put on unconditionally: the browser
// would drop the cookies and the login would never take.
func TestTheSessionWorksUnderBothCookieNames(t *testing.T) {
	tests := []struct {
		name      string
		overTLS   bool
		wantNames []string
	}{
		{
			name:      "plain HTTP",
			wantNames: []string{sessionCookieName},
		},
		{
			name:      "over TLS",
			overTLS:   true,
			wantNames: []string{hostCookiePrefix + sessionCookieName},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := newTestServer(t, newTestAccount(t, false))

			body := `{"username":"` + testUsername + `","password":"` + testPassword + `"}`

			rec := doOverTLS(e, tt.overTLS, http.MethodPost, "/api/login", body)
			if rec.Code != http.StatusOK {
				t.Fatalf("login status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			session := sessionCookieOf(rec)
			key := csrfKeyOf(rec)

			if session == nil || key == nil {
				t.Fatalf("the login set %v and answered %s, want a session cookie and a key",
					rec.Result().Header["Set-Cookie"], rec.Body.String())
			}

			if session.Name != tt.wantNames[0] {
				t.Fatalf("name = %q, want %q", session.Name, tt.wantNames[0])
			}

			cookies := []*http.Cookie{session, key}

			// A read behind the session, which is the name the middleware has
			// to find the session under, and the key it is held to.
			rec = doOverTLS(e, tt.overTLS, http.MethodGet, "/api/host", "", cookies...)
			if rec.Code != http.StatusOK {
				t.Fatalf("read status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			rec = doOverTLS(e, tt.overTLS, http.MethodPost, "/api/logout", "", cookies...)
			if rec.Code != http.StatusOK {
				t.Fatalf("logout status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			expired := sessionCookieOf(rec)
			if expired == nil || expired.Name != tt.wantNames[0] || expired.MaxAge >= 0 {
				t.Errorf("the logout did not expire %s: %v", tt.wantNames[0], expired)
			}

			rec = doOverTLS(e, tt.overTLS, http.MethodGet, "/api/host", "", cookies...)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status after the logout = %d, want %d, body: %s",
					rec.Code, http.StatusUnauthorized, rec.Body.String())
			}
		})
	}
}

// TestTheSessionStoreIsUsedFromManyGoroutines is here for the race detector.
func TestTheSessionStoreIsUsedFromManyGoroutines(t *testing.T) {
	store := NewSessionStore()

	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for j := 0; j < 50; j++ {
				token, _, err := store.Create(1, store.Generation())
				if err != nil {
					t.Errorf("Create returned an error: %v", err)
					return
				}

				_, _, _ = store.Lookup(token)
				store.Delete(token)
			}
		}()
	}

	wg.Wait()
}

// accountRead is one read of the account row: whether it was issued on the
// transaction rather than on the root connection, and whether it asked for a
// row lock. The lock is watched so that one written back in is noticed: gorm
// leaves FOR UPDATE out of SQLite SQL without a word and without an error, so
// it would look like a guard while guarding nothing.
type accountRead struct {
	inTransaction   bool
	lockedForUpdate bool
}

// setupStub is the account the setup runs against together with what the
// transaction did to it. Reads are served from user, the row the handler writes
// is held in pending, and the commit is what moves one to the other, so a login
// that comes after a commit that failed still finds the account that was there
// before.
type setupStub struct {
	mu         sync.Mutex
	user       models.User
	pending    *models.User
	reads      []accountRead
	statements []string
	commits    int
	rollbacks  int
	commitErr  error
	// done is whether the transaction open now has been committed or rolled
	// back. As with a *sql.Tx, only the first of those takes effect and a later
	// one answers sql.ErrTxDone without being counted, so the rollback the
	// handler defers after Begin does not show up on a finished transaction.
	done bool
	// txPool is the connection the transaction is served on. It is set once,
	// before the first request, and only compared against afterwards.
	txPool gorm.ConnPool
}

func (s *setupStub) account() models.User {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.user
}

func (s *setupStub) accountReads() []accountRead {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]accountRead(nil), s.reads...)
}

func (s *setupStub) recordRead(read accountRead) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reads = append(s.reads, read)
}

func (s *setupStub) statementsRun() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.statements...)
}

func (s *setupStub) recordStatement(query string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.statements = append(s.statements, query)
}

func (s *setupStub) recordWrite(user models.User) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.pending = &user
}

// failCommit makes every commit from here on report err.
func (s *setupStub) failCommit(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.commitErr = err
}

// begin starts a new transaction.
func (s *setupStub) begin() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.done = false
}

func (s *setupStub) commit() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.done {
		return sql.ErrTxDone
	}
	s.done = true

	if s.commitErr != nil {
		return s.commitErr
	}

	s.commits++

	if s.pending != nil {
		s.user = *s.pending
		s.pending = nil
	}

	return nil
}

func (s *setupStub) rollback() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.done {
		return sql.ErrTxDone
	}
	s.done = true

	s.rollbacks++
	s.pending = nil

	return nil
}

// counts reports how often the transaction was committed and rolled back.
func (s *setupStub) counts() (commits, rollbacks int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.commits, s.rollbacks
}

// setupTxPool stands in for the transaction the setup writes in. It keeps the
// statements it is handed, so a test can read off which columns the write
// touched, and its commit fails when the stub is told to fail it.
type setupTxPool struct {
	stub *setupStub
}

func (p *setupTxPool) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return nil, errQueryFailed
}

func (p *setupTxPool) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	p.stub.recordStatement(query)

	return fakeResult{}, nil
}

func (p *setupTxPool) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return nil, errQueryFailed
}

func (p *setupTxPool) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return &sql.Row{}
}

func (p *setupTxPool) Commit() error {
	return p.stub.commit()
}

func (p *setupTxPool) Rollback() error {
	return p.stub.rollback()
}

// setupRootPool hands out the transaction on Begin and fails every statement of
// its own, so a write that was issued outside the transaction cannot pass for
// one that was issued inside it.
type setupRootPool struct {
	tx *setupTxPool
}

func (p *setupRootPool) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return nil, errQueryFailed
}

func (p *setupRootPool) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return nil, errQueryFailed
}

func (p *setupRootPool) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return nil, errQueryFailed
}

func (p *setupRootPool) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return sqliteVersionDB.QueryRowContext(ctx, query, args...)
}

func (p *setupRootPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	p.tx.stub.begin()

	return p.tx, nil
}

// setupFixture is a server wired the way main wires it, with the account row in
// memory, an initial password file that a test can put where it wants it, and
// the log the handler wrote to.
type setupFixture struct {
	e            *echo.Echo
	auth         *AuthHandler
	stub         *setupStub
	passwordFile string
	logs         *observer.ObservedLogs
}

// newSetupFixture returns a fixture whose account is in the given state. The
// initial password file is not created: a test that wants one calls
// writeInitialPassword, which is how the file being there and not being there
// are both covered.
func newSetupFixture(t *testing.T, setupRequired bool) *setupFixture {
	t.Helper()

	return newSetupFixtureAt(t, setupRequired, filepath.Join(t.TempDir(), "initial-password"))
}

func newSetupFixtureAt(t *testing.T, setupRequired bool, passwordFile string) *setupFixture {
	t.Helper()

	stub := &setupStub{user: newTestAccount(t, setupRequired)}
	txPool := &setupTxPool{stub: stub}
	stub.txPool = txPool

	db, err := gorm.Open(sqlite.Dialector{Conn: &setupRootPool{tx: txPool}}, &gorm.Config{
		Logger:               gormlogger.Discard,
		DisableAutomaticPing: true,
	})
	if err != nil {
		t.Fatalf("failed to open gorm with the setup conn pool: %v", err)
	}

	err = db.Callback().Query().Replace("gorm:query", func(tx *gorm.DB) {
		switch dest := tx.Statement.Dest.(type) {
		case *models.User:
			_, locked := tx.Statement.Clauses["FOR"]
			stub.recordRead(accountRead{
				inTransaction:   tx.Statement.ConnPool == stub.txPool,
				lockedForUpdate: locked,
			})
			*dest = stub.account()
		case *[]models.Host:
			*dest = []models.Host{{ID: 1, Address: "192.0.2.1", Port: 22, User: "root", Enabled: true}}
		}
		tx.RowsAffected = 1
	})
	if err != nil {
		t.Fatalf("failed to replace the query callback: %v", err)
	}

	// The row the update carried is taken after the statement has been built and
	// run, so the statement the pool recorded and the values it carried are both
	// observed.
	err = db.Callback().Update().After("gorm:update").Register("test:record_account", func(tx *gorm.DB) {
		user, ok := tx.Statement.Dest.(*models.User)
		if ok {
			stub.recordWrite(*user)
		}
	})
	if err != nil {
		t.Fatalf("failed to register the update callback: %v", err)
	}

	core, logs := observer.New(zap.ErrorLevel)

	e, authHandler := newServer(t, db, zap.New(core), passwordFile)

	return &setupFixture{e: e, auth: authHandler, stub: stub, passwordFile: passwordFile, logs: logs}
}

// writeInitialPassword puts a file where the startup would have left the initial
// password, so that its removal can be watched.
func writeInitialPassword(t *testing.T, path string) {
	t.Helper()

	err := os.WriteFile(path, []byte(testPassword+"\n"), 0600)
	if err != nil {
		t.Fatalf("failed to write the initial password file: %v", err)
	}
}

// initialPasswordFileIsGone reports whether the file is no longer there.
func initialPasswordFileIsGone(t *testing.T, path string) bool {
	t.Helper()

	_, err := os.Stat(path)
	if err == nil {
		return false
	}
	if !os.IsNotExist(err) {
		t.Fatalf("failed to stat the initial password file: %v", err)
	}

	return true
}

// setupBody is the request body of the setup, built the way a client builds it.
func setupBody(t *testing.T, username, password string) string {
	t.Helper()

	body, err := json.Marshal(setupRequest{Username: username, Password: password})
	if err != nil {
		t.Fatalf("failed to build the setup body: %v", err)
	}

	return string(body)
}

// loginBeforeTheSetup logs in with the initial password and returns the cookies
// of the session it got.
func loginBeforeTheSetup(t *testing.T, f *setupFixture) []*http.Cookie {
	t.Helper()

	return csrfLoginCookies(t, f.e, `{"password":"`+testPassword+`"}`)
}

// TestSetupWritesTheAccountInOneTransaction covers the whole of the good case:
// the row is read inside the transaction and without a row lock, the three
// columns go out in one statement that is committed once, and the initial
// password file is gone afterwards. What holds two setups apart is the single
// database connection that database.NewDatabase opens, which makes the second
// transaction wait in the pool until the first has committed.
func TestSetupWritesTheAccountInOneTransaction(t *testing.T) {
	f := newSetupFixture(t, true)
	writeInitialPassword(t, f.passwordFile)

	cookies := loginBeforeTheSetup(t, f)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	resp := decode(t, rec)
	if !resp.Success {
		t.Errorf("success = false, body: %s", rec.Body.String())
	}

	account := f.stub.account()
	if account.Username != testUsername {
		t.Errorf("username = %q, want %q", account.Username, testUsername)
	}
	if account.SetupRequired {
		t.Errorf("setup_required = true after the setup")
	}
	if !auth.CheckPassword(account.PasswordHash, testNewPassword) {
		t.Errorf("the stored hash is not the one of the password that was sent")
	}

	commits, rollbacks := f.stub.counts()
	if commits != 1 || rollbacks != 0 {
		t.Errorf("commits = %d, rollbacks = %d, want 1 and 0", commits, rollbacks)
	}

	// The middleware reads the account outside the transaction on every request,
	// so the read the setup made is the last one.
	reads := f.stub.accountReads()
	if len(reads) == 0 {
		t.Fatalf("the account was never read")
	}

	last := reads[len(reads)-1]
	if !last.inTransaction {
		t.Errorf("the setup read the account outside the transaction, so the write does not cover it")
	}
	if last.lockedForUpdate {
		t.Errorf("the setup asks for a row lock that SQLite does not take")
	}

	statements := f.stub.statementsRun()
	if len(statements) != 1 {
		t.Fatalf("the transaction ran %d statements, want 1: %v", len(statements), statements)
	}

	for _, column := range []string{"username", "password_hash", "setup_required"} {
		if !strings.Contains(statements[0], column) {
			t.Errorf("the write does not carry %s: %s", column, statements[0])
		}
	}

	t.Logf("the setup ran %q and committed %d time(s)", statements[0], commits)

	if !initialPasswordFileIsGone(t, f.passwordFile) {
		t.Errorf("the initial password file %s is still there after the setup", f.passwordFile)
	}
}

// TestLoginAfterTheSetupTakesTheNewCredentials pins down what the setup was for:
// the password that was chosen opens the account and the one it replaced does
// not.
func TestLoginAfterTheSetupTakesTheNewCredentials(t *testing.T) {
	f := newSetupFixture(t, true)
	writeInitialPassword(t, f.passwordFile)

	cookies := loginBeforeTheSetup(t, f)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	rec, newCookie := login(t, f.e, `{"username":"`+testUsername+`","password":"`+testNewPassword+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login with the new password: status = %d, want %d, body: %s",
			rec.Code, http.StatusOK, rec.Body.String())
	}
	if newCookie == nil {
		t.Errorf("the login with the new password set no session cookie")
	}

	resp := decode(t, rec)
	if resp.Data.SetupRequired {
		t.Errorf("data.setup_required = true after the setup")
	}

	rec, staleCookie := login(t, f.e, `{"username":"`+testUsername+`","password":"`+testPassword+`"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("login with the initial password: status = %d, want %d, body: %s",
			rec.Code, http.StatusUnauthorized, rec.Body.String())
	}
	if staleCookie != nil {
		t.Errorf("the login with the initial password handed out a session")
	}
}

// TestSetupIsRefusedOnceItIsDone pins down that the setup is not a way to change
// the credentials afterwards. It asks for no current password, so a session that
// was left open would otherwise be enough to take the account over.
func TestSetupIsRefusedOnceItIsDone(t *testing.T) {
	f := newSetupFixture(t, false)
	writeInitialPassword(t, f.passwordFile)

	cookies := csrfLoginCookies(t, f.e, `{"username":"`+testUsername+`","password":"`+testPassword+`"}`)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, "someone-else", testNewPassword), cookies...)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusConflict, rec.Body.String())
	}

	resp := decode(t, rec)
	if resp.Error != setupAlreadyDoneMessage {
		t.Errorf("error = %q, want %q", resp.Error, setupAlreadyDoneMessage)
	}

	account := f.stub.account()
	if account.Username != testUsername || !auth.CheckPassword(account.PasswordHash, testPassword) {
		t.Errorf("the refused setup changed the account: username = %q", account.Username)
	}

	commits, rollbacks := f.stub.counts()
	if commits != 0 || rollbacks != 1 {
		t.Errorf("commits = %d, rollbacks = %d, want 0 and 1", commits, rollbacks)
	}
}

// TestSetupRefusesWhatItCannotStore covers the input the setup turns away, and
// pins down that a refused setup leaves the initial password file where it is:
// that password is still the only one that opens the account.
func TestSetupRefusesWhatItCannotStore(t *testing.T) {
	tests := []struct {
		name     string
		username string
		password string
		want     string
	}{
		{
			name:     "no username",
			username: "",
			password: testNewPassword,
			want:     "empty",
		},
		{
			name:     "username of spaces alone",
			username: "   ",
			password: testNewPassword,
			want:     "empty",
		},
		{
			name:     "password one byte short",
			username: testUsername,
			password: strings.Repeat("x", minPasswordBytes-1),
			want:     "at least",
		},
		{
			name:     "password one byte long",
			username: testUsername,
			password: strings.Repeat("x", maxPasswordBytes+1),
			want:     "at most",
		},
		{
			// 25 Hangul syllables are 75 bytes, which bcrypt would cut short
			// even though it is well under 72 characters.
			name:     "password over the limit in bytes but not in characters",
			username: testUsername,
			password: strings.Repeat("가", 25),
			want:     "at most",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSetupFixture(t, true)
			writeInitialPassword(t, f.passwordFile)

			cookies := loginBeforeTheSetup(t, f)

			rec := do(f.e, http.MethodPost, setupPath, setupBody(t, tt.username, tt.password), cookies...)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}

			resp := decode(t, rec)
			if !strings.Contains(resp.Error, tt.want) {
				t.Errorf("error = %q, want it to say %q", resp.Error, tt.want)
			}
			t.Logf("%d bytes of password, %d of username: %s", len(tt.password), len(tt.username), resp.Error)

			if initialPasswordFileIsGone(t, f.passwordFile) {
				t.Errorf("the refused setup removed the initial password file")
			}

			commits, _ := f.stub.counts()
			if commits != 0 {
				t.Errorf("the refused setup committed %d time(s)", commits)
			}

			if !f.stub.account().SetupRequired {
				t.Errorf("the refused setup took the setup gate down")
			}
		})
	}
}

// TestSetupTakesThePasswordAtEitherEndOfTheRange pins down that the limits
// themselves are allowed, so the message a client is given names the length it
// can actually send.
func TestSetupTakesThePasswordAtEitherEndOfTheRange(t *testing.T) {
	for _, length := range []int{minPasswordBytes, maxPasswordBytes} {
		t.Run(strconv.Itoa(length)+" bytes", func(t *testing.T) {
			f := newSetupFixture(t, true)
			writeInitialPassword(t, f.passwordFile)

			cookies := loginBeforeTheSetup(t, f)
			password := strings.Repeat("x", length)

			rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, password), cookies...)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}
		})
	}
}

// TestSetupStoresTheUsernameTrimmed pins down that the name is stored the way
// the login compares it.
func TestSetupStoresTheUsernameTrimmed(t *testing.T) {
	f := newSetupFixture(t, true)
	writeInitialPassword(t, f.passwordFile)

	cookies := loginBeforeTheSetup(t, f)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, "  "+testUsername+"  ", testNewPassword), cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	account := f.stub.account()
	if account.Username != testUsername {
		t.Errorf("username = %q, want %q", account.Username, testUsername)
	}

	rec, _ = login(t, f.e, `{"username":"`+testUsername+`","password":"`+testNewPassword+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
}

// TestSetupWithoutASessionIsRefused pins down that the setup is behind the
// login like everything else. The gate lets the path through, the session check
// does not.
func TestSetupWithoutASessionIsRefused(t *testing.T) {
	f := newSetupFixture(t, true)
	writeInitialPassword(t, f.passwordFile)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}

	if initialPasswordFileIsGone(t, f.passwordFile) {
		t.Errorf("a setup that was never authenticated removed the initial password file")
	}
}

// TestSetupThatCannotCommitKeepsTheInitialPassword is why the file is removed
// after the commit and not before it. The account still holds the initial
// password, so the file that carries it has to stay or nobody can log in.
func TestSetupThatCannotCommitKeepsTheInitialPassword(t *testing.T) {
	f := newSetupFixture(t, true)
	writeInitialPassword(t, f.passwordFile)

	cookies := loginBeforeTheSetup(t, f)
	f.stub.failCommit(errors.New("commit failed"))

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), cookies...)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}

	if initialPasswordFileIsGone(t, f.passwordFile) {
		t.Fatalf("the setup removed the initial password file although the commit failed")
	}

	account := f.stub.account()
	if account.Username != "" || !account.SetupRequired {
		t.Errorf("the account changed although the commit failed: %+v", account.Username)
	}

	// The initial password is still the one that opens the account, and the
	// session that was open is still the way back in.
	rec, again := login(t, f.e, `{"password":"`+testPassword+`"}`)
	if rec.Code != http.StatusOK || again == nil {
		t.Errorf("the initial password no longer logs in: status = %d, body: %s", rec.Code, rec.Body.String())
	}
}

// TestSetupSucceedsWithNoInitialPasswordFile covers the file being gone already,
// which is what a second run of the setup or an operator who deleted it leaves
// behind.
func TestSetupSucceedsWithNoInitialPasswordFile(t *testing.T) {
	f := newSetupFixture(t, true)

	if !initialPasswordFileIsGone(t, f.passwordFile) {
		t.Fatalf("the fixture created the initial password file")
	}

	cookies := loginBeforeTheSetup(t, f)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	if f.logs.Len() != 0 {
		t.Errorf("a file that was not there was logged as a failure: %v", f.logs.All())
	}
}

// TestSetupSucceedsWhenTheFileCannotBeRemoved pins down the answer the operator
// gets when only the deletion fails. The account has been set up by then, so an
// error would send them back to a login the initial password no longer opens.
// keepFromRemoval is what gets the deletion to fail.
func TestSetupSucceedsWhenTheFileCannotBeRemoved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "locked")

	err := os.Mkdir(dir, 0700)
	if err != nil {
		t.Fatalf("failed to create the directory: %v", err)
	}

	f := newSetupFixtureAt(t, true, filepath.Join(dir, "initial-password"))
	writeInitialPassword(t, f.passwordFile)

	keepFromRemoval(t, f.passwordFile)

	cookies := loginBeforeTheSetup(t, f)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), cookies...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	if initialPasswordFileIsGone(t, f.passwordFile) {
		t.Fatalf("the file was removed, so the failure this test is about did not happen")
	}

	entries := f.logs.All()
	if len(entries) != 1 {
		t.Fatalf("the failed removal was logged %d times, want 1: %v", len(entries), entries)
	}

	logged := entries[0].ContextMap()["initial_password_file"]
	if logged != f.passwordFile {
		t.Errorf("initial_password_file = %v, want %s", logged, f.passwordFile)
	}

	// The log goes to the console as well as to a file, so the password must not
	// be anywhere in it.
	line := entries[0].Message + entries[0].Stack + fmt.Sprint(entries[0].ContextMap())
	if strings.Contains(line, testPassword) || strings.Contains(line, testNewPassword) {
		t.Errorf("the log line carries a password: %s", line)
	}

	t.Logf("%s %v", entries[0].Message, entries[0].ContextMap())
}

// TestSetupDropsTheOtherSessions pins down that the sessions the initial
// password opened are gone. Whoever read the file it was written to could have
// one of them, and the setup is the point at which that password stops counting.
func TestSetupDropsTheOtherSessions(t *testing.T) {
	f := newSetupFixture(t, true)
	writeInitialPassword(t, f.passwordFile)

	other := loginBeforeTheSetup(t, f)
	mine := loginBeforeTheSetup(t, f)

	rec := do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword), mine...)
	if rec.Code != http.StatusOK {
		t.Fatalf("setup status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	rec = do(f.e, http.MethodGet, "/api/host", "", other...)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the other session: status = %d, want %d, body: %s",
			rec.Code, http.StatusUnauthorized, rec.Body.String())
	}

	// The session that did the setup goes on: the gate is down for it now that
	// the account has a username and a password.
	rec = do(f.e, http.MethodGet, "/api/host", "", mine...)
	if rec.Code != http.StatusOK {
		t.Fatalf("the session that did the setup: status = %d, want %d, body: %s",
			rec.Code, http.StatusOK, rec.Body.String())
	}

	f.auth.sessions.mu.RLock()
	left := len(f.auth.sessions.sessions)
	f.auth.sessions.mu.RUnlock()

	if left != 1 {
		t.Errorf("%d sessions are left, want 1", left)
	}
}

// csrfGoodLogin is the body that logs in against an account that is set up.
const csrfGoodLogin = `{"username":"` + testUsername + `","password":"` + testPassword + `"}`

// csrfMethods is every method a route of this API is served on, the reads
// included: the key of the session is asked for on all of them.
var csrfMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete}

// csrfProbe stands in for the handlers behind the middleware. It counts the
// calls that reached it, so a request the middleware refused can be told apart
// from one that was answered further in.
type csrfProbe struct {
	calls int
}

func (p *csrfProbe) handle(c *echo.Context) error {
	p.calls++

	return c.JSON(http.StatusOK, models.Response{Success: true})
}

// csrfProbeServer wires the middleware the way main does and hangs the probe
// behind it on one route per method. The login is registered as well, because
// it is where the key comes from.
func csrfProbeServer(t *testing.T) (*echo.Echo, *csrfProbe) {
	t.Helper()

	e := echo.New()
	probe := &csrfProbe{}

	authHandler := NewAuthHandler(newAccountStubDB(t, newTestAccount(t, false)), zap.NewNop(),
		filepath.Join(t.TempDir(), "initial-password"))

	g := e.Group("/api")
	g.Use(authHandler.RequireSession())
	g.POST("/login", authHandler.Login)

	for _, method := range csrfMethods {
		g.Add(method, "/probe", probe.handle)
	}

	return e, probe
}

// TestCsrfTheSessionCookieAloneIsRefused is the session cookie read off another
// port of this host name, or sent along by a page on another site: it arrives
// without the key, and it is answered the way no session at all is. That holds
// for a read as much as for a change, since what a read hands back is what the
// cookie was taken for. The refusal has to come before the handler.
func TestCsrfTheSessionCookieAloneIsRefused(t *testing.T) {
	for _, method := range csrfMethods {
		t.Run(method, func(t *testing.T) {
			e, probe := csrfProbeServer(t)

			cookies := csrfLoginCookies(t, e, csrfGoodLogin)
			session := cookies[0]

			rec := do(e, method, "/api/probe", "", session)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
			}

			if probe.calls != 0 {
				t.Errorf("the handler ran %d times on a request with no key", probe.calls)
			}

			// The page moves to the login on this code and on no other 401
			// but the ones it names, so the refusal has to be this one.
			code := errorCodeOf(t, rec)
			if code != errAuthRequired {
				t.Errorf("error_code = %q, want %q", code, errAuthRequired)
			}
		})
	}
}

// TestCsrfATokenFromSomewhereElseIsRefused covers what a cookie on its own
// cannot: something that can write cookies for this host sets the cookie the
// key used to be handed out in and the header to a value of its own. They agree
// with each other and still do not open anything, because the key that counts
// is the one the session holds.
func TestCsrfATokenFromSomewhereElseIsRefused(t *testing.T) {
	for _, method := range csrfMethods {
		t.Run(method, func(t *testing.T) {
			e, probe := csrfProbeServer(t)

			cookies := csrfLoginCookies(t, e, csrfGoodLogin)
			const value = "a-token-the-session-never-had"
			planted := &http.Cookie{Name: csrfCookieName, Value: value}

			rec := do(e, method, "/api/probe", "", cookies[0], planted, csrfKey(value))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
			}

			if probe.calls != 0 {
				t.Errorf("the handler ran %d times on a planted key", probe.calls)
			}
		})
	}
}

// TestCsrfRequestsWithTheKeyPass is the flow the page walks: log in, keep the
// key the answer carried, and send it back on everything.
func TestCsrfRequestsWithTheKeyPass(t *testing.T) {
	for _, method := range csrfMethods {
		t.Run(method, func(t *testing.T) {
			e, probe := csrfProbeServer(t)

			cookies := csrfLoginCookies(t, e, csrfGoodLogin)

			rec := do(e, method, "/api/probe", "", cookies...)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			if probe.calls != 1 {
				t.Errorf("the handler ran %d times, want 1", probe.calls)
			}

			// Nothing on the way out puts the key in a cookie, where it would
			// go along with the session cookie to every port of the host.
			if csrf := csrfCookieOf(rec); csrf != nil {
				t.Errorf("the answer set the %s cookie, MaxAge %d", csrf.Name, csrf.MaxAge)
			}
		})
	}
}

// TestCsrfTheLoginHandsTheKeyOutInTheBodyAlone pins down the one call that
// cannot have a key yet, that it is where the key comes from, and that it puts
// the key in no cookie.
func TestCsrfTheLoginHandsTheKeyOutInTheBodyAlone(t *testing.T) {
	e, _ := csrfProbeServer(t)

	for _, overTLS := range []bool{false, true} {
		rec := doOverTLS(e, overTLS, http.MethodPost, "/api/login", csrfGoodLogin)
		if rec.Code != http.StatusOK {
			t.Fatalf("over TLS %t: status = %d, want %d, body: %s", overTLS, rec.Code, http.StatusOK, rec.Body.String())
		}

		if resp := decode(t, rec); resp.Data.CSRFToken == "" {
			t.Errorf("over TLS %t: data.csrf_token is empty, body: %s", overTLS, rec.Body.String())
		}

		if csrf := csrfCookieOf(rec); csrf != nil {
			t.Errorf("over TLS %t: the login set the %s cookie, MaxAge %d", overTLS, csrf.Name, csrf.MaxAge)
		}

		if sessionCookieOf(rec) == nil {
			t.Errorf("over TLS %t: the login set no session cookie", overTLS)
		}
	}
}

// TestCsrfAnOldKeyCookieIsDropped is a browser that signed in under a version
// that handed the key out in a cookie. Whatever it sends next, the login among
// it, is answered with a Set-Cookie that drops that cookie under the name it
// came under, and an answer to a request that carries none sets none.
func TestCsrfAnOldKeyCookieIsDropped(t *testing.T) {
	tests := []struct {
		name    string
		overTLS bool
		cookie  string
	}{
		{name: "the bare name over plain HTTP", cookie: csrfCookieName},
		{name: "the guarded name over TLS", overTLS: true, cookie: hostCookiePrefix + csrfCookieName},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := csrfProbeServer(t)

			old := &http.Cookie{Name: tt.cookie, Value: "a-key-from-before"}

			for _, step := range []struct {
				method, path, body string
			}{
				{http.MethodPost, "/api/login", csrfGoodLogin},
				{http.MethodGet, "/api/probe", ""},
			} {
				rec := doOverTLS(e, tt.overTLS, step.method, step.path, step.body, old)

				dropped := csrfCookieOf(rec)
				if dropped == nil {
					t.Errorf("%s %s: nothing was set under the %s name", step.method, step.path, tt.cookie)

					continue
				}

				if dropped.Name != tt.cookie || dropped.MaxAge >= 0 || dropped.Value != "" {
					t.Errorf("%s %s: the %s cookie was not dropped: %s set with MaxAge %d and a value of %d bytes",
						step.method, step.path, tt.cookie, dropped.Name, dropped.MaxAge, len(dropped.Value))
				}

				if dropped.Path != "/" {
					t.Errorf("%s %s: Path = %q, want /", step.method, step.path, dropped.Path)
				}

				if tt.overTLS && !dropped.Secure {
					t.Errorf("%s %s: the guarded name was dropped without Secure, which a browser ignores",
						step.method, step.path)
				}
			}

			rec := doOverTLS(e, tt.overTLS, http.MethodGet, "/api/probe", "")
			if csrf := csrfCookieOf(rec); csrf != nil {
				t.Errorf("an answer to a request with no old cookie set %s, MaxAge %d", csrf.Name, csrf.MaxAge)
			}
		})
	}
}

// TestCsrfTheLogoutNeedsNoKey is a page that has lost the key, or never had
// it: it can still end the session its cookie names, and the session is gone
// for the key as well afterwards.
func TestCsrfTheLogoutNeedsNoKey(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, false))

	cookies := csrfLoginCookies(t, e, csrfGoodLogin)
	session := cookies[0]

	rec := do(e, http.MethodPost, "/api/logout", "", session)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout with the cookie alone: status = %d, want %d, body: %s",
			rec.Code, http.StatusOK, rec.Body.String())
	}

	expired := sessionCookieOf(rec)
	if expired == nil || expired.MaxAge >= 0 {
		t.Errorf("the logout did not expire the session cookie: %v", expired)
	}

	rec = do(e, http.MethodGet, "/api/host", "", cookies...)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the cookie and the key after the logout: status = %d, want %d, body: %s",
			rec.Code, http.StatusUnauthorized, rec.Body.String())
	}
}

// TestTheSessionCookieAloneReadsNothing is the leak this check is for, walked
// on the route the reference names: the session cookie the browser hands to a
// service on another port of the host name opens GET /api/host on its own no
// more, and the same cookie with the key does.
func TestTheSessionCookieAloneReadsNothing(t *testing.T) {
	e, _ := newTestServer(t, newTestAccount(t, false))

	cookies := csrfLoginCookies(t, e, csrfGoodLogin)

	rec := do(e, http.MethodGet, "/api/host", "", cookies[0])
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/host with the session cookie alone: status = %d, want %d, body: %s",
			rec.Code, http.StatusUnauthorized, rec.Body.String())
	}

	rec = do(e, http.MethodGet, "/api/host", "", cookies...)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /api/host with the cookie and the key: status = %d, want %d, body: %s",
			rec.Code, http.StatusOK, rec.Body.String())
	}
}

// causeOnlySetupRequest builds the setup request the handler is called with
// directly, carrying the account that the session middleware would have left on
// the context.
func causeOnlySetupRequest(t *testing.T) (*echo.Context, *httptest.ResponseRecorder) {
	t.Helper()

	e := echo.New()
	e.Validator = &testValidator{validator: validator.New()}

	req := httptest.NewRequest(http.MethodPost, setupPath,
		strings.NewReader(setupBody(t, testUsername, testNewPassword)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(contextUserIDKey, uint(1))

	return c, rec
}

// TestSetupKeepsTheCauseOfATransactionThatFailedOutOfTheAnswer covers the two
// failures of the setup that carried the text of the database: the transaction
// it could not start and the one it could not commit. The setup is reached
// before anyone has logged in with a password of their own, so what it answers
// is read by whoever can reach the port.
func TestSetupKeepsTheCauseOfATransactionThatFailedOutOfTheAnswer(t *testing.T) {
	tests := []struct {
		name string
		pool func() gorm.ConnPool
	}{
		{
			name: "the transaction cannot be started",
			pool: func() gorm.ConnPool { return &causeOnlyBeginFailingPool{} },
		},
		{
			name: "the transaction cannot be committed",
			pool: func() gorm.ConnPool {
				return &causeOnlyCommitFailingRoot{failing: &causeOnlyCommitFailingTx{}}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, logs := errPathLogger()
			h := NewAuthHandler(causeOnlyDB(t, tt.pool()), logger, "")

			c, rec := causeOnlySetupRequest(t)

			err := h.Setup(c)
			if err != nil {
				t.Fatalf("Setup returned an error: %v", err)
			}

			causeOnlyCheckAnswer(t, rec, logs)
		})
	}
}

// TestTheSetupStateIsReadWithoutASession pins the one read that is open to a
// reader who has not signed in: the login screen asks it to decide whether
// the hint about the first sign in is still true. It answers before the setup
// and after it, and the write beside it stays behind the session.
func TestTheSetupStateIsReadWithoutASession(t *testing.T) {
	for _, tc := range []struct {
		name          string
		setupRequired bool
	}{
		{"before the setup", true},
		{"after the setup", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSetupFixture(t, tc.setupRequired)

			rec := do(f.e, http.MethodGet, setupPath, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusOK, rec.Body.String())
			}

			var resp struct {
				Success bool `json:"success"`
				Data    struct {
					SetupRequired bool `json:"setup_required"`
				} `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("failed to decode: %v", err)
			}
			if !resp.Success {
				t.Errorf("success = false, body: %s", rec.Body.String())
			}
			if resp.Data.SetupRequired != tc.setupRequired {
				t.Errorf("setup_required = %v, want %v", resp.Data.SetupRequired, tc.setupRequired)
			}

			// The write is not opened with it.
			rec = do(f.e, http.MethodPost, setupPath, setupBody(t, testUsername, testNewPassword))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("POST without a session: status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
		})
	}
}
