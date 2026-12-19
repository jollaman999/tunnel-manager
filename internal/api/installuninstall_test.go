package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// installUninstallRounds is how many times the install and the uninstall sent
// at once are raced. Either order has to leave one of them refused, so every
// round counts.
const installUninstallRounds = 20

// watchInstalls hands the uninstall what main hands it, less the lock in the
// data directory, which no install in these tests holds.
func watchInstalls(u *UninstallHandler, up *UpdateHandler) {
	u.WatchInstalls(func() bool {
		return up.BeginUninstall(nil)
	})
}

// newInstallingHandler is an Update handler with a newer release found, whose
// start hands an install over and never hears of its end: the install runs in
// a process of its own, which is what an install that is out looks like from
// here. started counts the installs handed over.
func newInstallingHandler(t *testing.T, db *gorm.DB) (*UpdateHandler, *atomic.Int32) {
	t.Helper()

	var started atomic.Int32

	h := NewUpdateHandler(zap.NewNop(), db, "3.7.4", true,
		func(ctx context.Context, version string) (install.Latest, error) {
			return install.Latest{Tag: "v3.7.5", Newer: true, Comparable: true}, nil
		},
		func() error {
			started.Add(1)

			return nil
		})
	h.Look(context.Background())

	return h, &started
}

// sendOn runs one call of handle with the account on the context, and
// answers the status and the error_code. It is safe to call from a goroutine
// other than the test's.
func sendOn(handle echo.HandlerFunc, target string, password string) (int, errorCode) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"password":"`+password+`"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	leaveSessionOnContext(c, 1)

	err := handle(c)
	if err != nil {
		return -1, ""
	}

	var body errorBody

	_ = json.Unmarshal(rec.Body.Bytes(), &body)

	return rec.Code, body.Code
}

// TestAnUninstallIsRefusedWhileAnInstallRuns is an install handed over to its
// own process, which goes on to register and start the service again, and an
// uninstall pressed while it runs. The uninstall stops nothing and removes
// nothing, and goes through once the install has ended.
func TestAnUninstallIsRefusedWhileAnInstallRuns(t *testing.T) {
	inst := newInstallation(t)
	u, steps, _, _ := newUninstallHandler(t, inst)
	countExits(u)

	up, started := newInstallingHandler(t, updateAccountDB(t))
	watchInstalls(u, up)

	status, _ := sendOn(up.InstallUpdate, "/api/update/install", hostKeyAccountPassword)
	if status != http.StatusOK || started.Load() != 1 {
		t.Fatalf("the install answered %d and was started %d times, want 200 and once", status, started.Load())
	}

	status, code := sendOn(u.Uninstall, "/api/uninstall", uninstallPassword)
	if status != http.StatusConflict || code != errUninstallInstallRunning {
		t.Fatalf("the uninstall while an install runs answered %d with error_code %q, want %d with %q",
			status, code, http.StatusConflict, errUninstallInstallRunning)
	}

	if names, _ := steps.taken(); len(names) != 0 {
		t.Fatalf("the uninstall refused while an install runs took these steps: %v", names)
	}

	for _, path := range inst.installedFilePaths() {
		if !exists(t, path) {
			t.Fatalf("%s was removed by an uninstall refused while an install runs", path)
		}
	}

	if u.UnderWay() {
		t.Fatal("the uninstall refused while an install runs reads as under way")
	}

	up.InstallEnded("the release could not be checked")

	status, code = sendOn(u.Uninstall, "/api/uninstall", uninstallPassword)
	if status != http.StatusOK {
		t.Fatalf("the uninstall after the install ended answered %d with error_code %q, want 200", status, code)
	}

	if taken := stepsTaken(steps)["tunnels"]; taken != 1 {
		t.Fatalf("the tunnels were stopped %d times, want once", taken)
	}
}

// blockedStopper holds the uninstall at the step that takes the tunnels down,
// which takes up to forty seconds in a running service and leaves the
// database open all the while.
type blockedStopper struct {
	steps   *uninstallSteps
	entered chan struct{}
	release chan struct{}
}

func (b *blockedStopper) StopAllTunnels() {
	close(b.entered)
	<-b.release
	b.steps.StopAllTunnels()
}

// TestAnInstallIsRefusedWhileAnUninstallRuns is the other order: an uninstall
// that is taking the tunnels down, with the database still open, and a press
// on Install behind it. The press, and the loop that installs on its own,
// start nothing.
func TestAnInstallIsRefusedWhileAnUninstallRuns(t *testing.T) {
	inst := newInstallation(t)
	u, steps, _, _ := newUninstallHandler(t, inst)
	countExits(u)

	blocked := &blockedStopper{steps: steps, entered: make(chan struct{}), release: make(chan struct{})}
	u.manager = blocked

	up, started := newInstallingHandler(t, updateAccountDB(t))
	watchInstalls(u, up)

	uninstalled := make(chan int, 1)

	go func() {
		status, _ := sendOn(u.Uninstall, "/api/uninstall", uninstallPassword)
		uninstalled <- status
	}()

	select {
	case <-blocked.entered:
	case <-time.After(10 * time.Second):
		close(blocked.release)
		t.Fatal("the uninstall never reached the tunnels")
	}

	status, code := sendOn(up.InstallUpdate, "/api/update/install", hostKeyAccountPassword)
	loopErr := up.StartInstall()

	close(blocked.release)

	if status != http.StatusConflict || code != errUpdateUninstallRunning {
		t.Errorf("the install pressed while an uninstall runs answered %d with error_code %q, want %d with %q",
			status, code, http.StatusConflict, errUpdateUninstallRunning)
	}

	if loopErr == nil {
		t.Error("the loop started an install while an uninstall runs")
	}

	if got := started.Load(); got != 0 {
		t.Errorf("an install was started %d times while an uninstall runs, want none", got)
	}

	if got := <-uninstalled; got != http.StatusOK {
		t.Errorf("the uninstall answered %d, want 200", got)
	}
}

// TestAnInstallAndAnUninstallSentAtOnceAreNotBothLetThrough sends the two at
// the same moment, each with the right password. Whichever takes its place
// first goes on, and the other is refused with its own code and starts or
// removes nothing.
func TestAnInstallAndAnUninstallSentAtOnceAreNotBothLetThrough(t *testing.T) {
	for round := 1; round <= installUninstallRounds; round++ {
		inst := newInstallation(t)
		u, steps, _, _ := newUninstallHandler(t, inst)
		countExits(u)

		up, started := newInstallingHandler(t, updateAccountDB(t))
		watchInstalls(u, up)

		var (
			wg                          sync.WaitGroup
			installStatus, uninstStatus int
			installCode, uninstCode     errorCode
		)

		ready := make(chan struct{})

		wg.Add(2)

		go func() {
			defer wg.Done()
			<-ready
			installStatus, installCode = sendOn(up.InstallUpdate, "/api/update/install", hostKeyAccountPassword)
		}()

		go func() {
			defer wg.Done()
			<-ready
			uninstStatus, uninstCode = sendOn(u.Uninstall, "/api/uninstall", uninstallPassword)
		}()

		close(ready)
		wg.Wait()

		installed := installStatus == http.StatusOK
		uninstalled := uninstStatus == http.StatusOK

		switch {
		case installed && uninstalled:
			t.Errorf("round %d: the install and the uninstall both went on", round)
		case installed:
			if uninstStatus != http.StatusConflict || uninstCode != errUninstallInstallRunning {
				t.Errorf("round %d: the uninstall behind the install answered %d with %q, want %d with %q",
					round, uninstStatus, uninstCode, http.StatusConflict, errUninstallInstallRunning)
			}

			if names, _ := steps.taken(); len(names) != 0 {
				t.Errorf("round %d: the refused uninstall took these steps: %v", round, names)
			}
		case uninstalled:
			if installStatus != http.StatusConflict || installCode != errUpdateUninstallRunning {
				t.Errorf("round %d: the install behind the uninstall answered %d with %q, want %d with %q",
					round, installStatus, installCode, http.StatusConflict, errUpdateUninstallRunning)
			}

			if got := started.Load(); got != 0 {
				t.Errorf("round %d: the refused install was started %d times", round, got)
			}
		default:
			t.Errorf("round %d: neither went on: the install answered %d (%q), the uninstall %d (%q)",
				round, installStatus, installCode, uninstStatus, uninstCode)
		}
	}
}

// TestAnInstallAfterTheUninstallIsRefusedOnTheRoute is a press on Install sent
// through the session middleware after an uninstall closed the database. The
// middleware reads the session's account from that database, and what it
// answers has to be that an uninstall is under way and not that the account
// could not be read. It is answered before any credential is looked at.
func TestAnInstallAfterTheUninstallIsRefusedOnTheRoute(t *testing.T) {
	inst := newInstallation(t)
	u, _, _, db := newUninstallHandler(t, inst)
	countExits(u)

	up, started := newInstallingHandler(t, db)
	watchInstalls(u, up)

	authHandler := NewAuthHandler(db, zap.NewNop(), filepath.Join(inst.dir, "initial"))
	authHandler.WatchUninstall(u.UnderWay)

	e := echo.New()
	e.Use(middleware.Recover())

	g := e.Group("/api")
	g.Use(authHandler.RequireSession())
	g.POST("/login", authHandler.Login)
	g.POST("/uninstall", u.Uninstall)
	g.POST("/update/install", up.InstallUpdate)

	cookies := csrfLoginCookies(t, e, loginBody(t, "operator", uninstallPassword))
	body := `{"password":"` + uninstallPassword + `"}`

	first := do(e, http.MethodPost, "/api/uninstall", body, cookies...)
	if first.Code != http.StatusOK {
		t.Fatalf("POST /api/uninstall = %d (%s), want 200", first.Code, first.Body.String())
	}

	for _, sent := range []struct {
		name string
		rec  *httptest.ResponseRecorder
	}{
		{"on the session", do(e, http.MethodPost, "/api/update/install", body, cookies...)},
		{"with no session", do(e, http.MethodPost, "/api/update/install", body)},
	} {
		if sent.rec.Code != http.StatusConflict || errorCodeOf(t, sent.rec) != errUpdateUninstallRunning {
			t.Errorf("POST /api/update/install %s after the uninstall = %d (%s), want %d with error_code %q",
				sent.name, sent.rec.Code, sent.rec.Body.String(), http.StatusConflict, errUpdateUninstallRunning)
		}
	}

	if got := started.Load(); got != 0 {
		t.Errorf("an install was started %d times after the uninstall, want none", got)
	}
}

// installRouterToken is the API token the install route tests send. It carries
// the operations scope, which is what opens the install to a token.
const installRouterToken = apiTokenPrefix + "install-route-test-token" // hook:allow

// failingReads makes every read of one table fail while a table is named,
// which is what a read of the database an uninstall has closed under it looks
// like from the middleware. Nothing fails while it names none.
type failingReads struct {
	table atomic.Value
}

func newFailingReads(t *testing.T, db *gorm.DB) *failingReads {
	t.Helper()

	f := &failingReads{}
	f.table.Store("")

	err := db.Callback().Query().Before("gorm:query").Register("test:failing_reads", func(tx *gorm.DB) {
		if name, _ := f.table.Load().(string); name != "" && tx.Statement.Table == name {
			_ = tx.AddError(errors.New("sql: database is closed"))
		}
	})
	if err != nil {
		t.Fatalf("failed to register the failing read: %v", err)
	}

	return f
}

// TestAnInstallTheMiddlewareLetThroughBeforeTheCloseIsRefusedAsUnderWay is a
// press on Install that was looked at a moment before an uninstall took its
// place, and whose read of the database came after that one closed it. The
// read fails because of the uninstall and not on its own, so the answer is the
// conflict of the Update screen, whether the press came on a session or with
// a token and whichever of the token and the account the read was of. Nothing
// is installed either way.
func TestAnInstallTheMiddlewareLetThroughBeforeTheCloseIsRefusedAsUnderWay(t *testing.T) {
	db := updateAccountDB(t)

	err := db.AutoMigrate(&models.APIToken{})
	if err != nil {
		t.Fatalf("failed to migrate the tokens: %v", err)
	}

	err = db.Create(&models.APIToken{Name: "script", Hash: hashAPIToken(installRouterToken),
		Scopes: TokenScopeOperations}).Error
	if err != nil {
		t.Fatalf("failed to write the token: %v", err)
	}

	up, started := newInstallingHandler(t, db)

	var looked atomic.Int32

	authHandler := NewAuthHandler(db, zap.NewNop(), filepath.Join(t.TempDir(), "initial"))
	authHandler.WatchUninstall(func() bool {
		return looked.Add(1) > 1
	})

	e := echo.New()
	e.Use(middleware.Recover())

	g := e.Group("/api")
	g.Use(authHandler.RequireSession())
	g.POST("/login", authHandler.Login)
	g.POST("/update/install", up.InstallUpdate)

	cookies := csrfLoginCookies(t, e, loginBody(t, "operator", hostKeyAccountPassword))
	body := `{"password":"` + hostKeyAccountPassword + `"}`

	withToken := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/update/install", strings.NewReader(body))
		req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
		req.Header.Set(echo.HeaderAuthorization, bearerScheme+" "+installRouterToken)

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		return rec
	}

	withSession := func() *httptest.ResponseRecorder {
		return do(e, http.MethodPost, "/api/update/install", body, cookies...)
	}

	reads := newFailingReads(t, db)

	for _, sent := range []struct {
		name  string
		table string
		send  func() *httptest.ResponseRecorder
	}{
		{"on the session, with the account read failing", "user", withSession},
		{"with a token, with the token read failing", "api_tokens", withToken},
		{"with a token, with the account read failing", "user", withToken},
	} {
		looked.Store(0)
		reads.table.Store(sent.table)

		rec := sent.send()

		reads.table.Store("")

		if rec.Code != http.StatusConflict || errorCodeOf(t, rec) != errUpdateUninstallRunning {
			t.Errorf("POST /api/update/install %s = %d (%s), want %d with error_code %q", sent.name,
				rec.Code, rec.Body.String(), http.StatusConflict, errUpdateUninstallRunning)
		}
	}

	looked.Store(1)

	rec := withToken()
	if rec.Code != http.StatusConflict || errorCodeOf(t, rec) != errUpdateUninstallRunning {
		t.Errorf("POST /api/update/install with a token while an uninstall is under way = %d (%s), "+
			"want %d with error_code %q", rec.Code, rec.Body.String(), http.StatusConflict, errUpdateUninstallRunning)
	}

	if got := started.Load(); got != 0 {
		t.Errorf("an install was started %d times beside the uninstall, want none", got)
	}
}

// TestTheUninstallTakesTheInstallLockOncePastTheInstallsOfThisProcess is what
// BeginUninstall does with the lock in the data directory main hands it the
// taking of. It is not taken while an install of this process is out, whose
// own take of it is still to come; a refusal of it is an uninstall refused
// that holds no install back; and an uninstall behind the one that took it is
// not sent to take it again, which the hold of the first would refuse.
func TestTheUninstallTakesTheInstallLockOncePastTheInstallsOfThisProcess(t *testing.T) {
	up, _ := newInstallingHandler(t, updateAccountDB(t))

	var taken atomic.Int32

	var refused atomic.Bool

	hold := func() bool {
		taken.Add(1)

		return !refused.Load()
	}

	if code := up.beginInstall(); code != "" {
		t.Fatalf("the install was refused with %q before anything else ran", code)
	}

	if up.BeginUninstall(hold) {
		t.Fatal("the uninstall went on beside an install of this process")
	}

	if got := taken.Load(); got != 0 {
		t.Fatalf("the lock was taken %d times beside an install of this process, want none", got)
	}

	up.InstallEnded("")

	refused.Store(true)

	if up.BeginUninstall(hold) {
		t.Fatal("the uninstall went on though the lock in the data directory could not be taken")
	}

	if up.uninstallUnderWay() {
		t.Fatal("the uninstall refused by the lock reads as under way")
	}

	if code := up.beginInstall(); code != "" {
		t.Fatalf("an install after the uninstall refused by the lock was refused with %q", code)
	}

	up.InstallEnded("")

	refused.Store(false)

	if !up.BeginUninstall(hold) {
		t.Fatal("the uninstall was refused with no install running")
	}

	if !up.BeginUninstall(hold) {
		t.Fatal("the uninstall behind the one under way was told an install is running")
	}

	if got := taken.Load(); got != 2 {
		t.Fatalf("the lock was asked for %d times, want twice: once refused and once taken", got)
	}

	if code := up.beginInstall(); code != errUpdateUninstallRunning {
		t.Fatalf("an install behind the uninstall was answered %q, want %q", code, errUpdateUninstallRunning)
	}
}
