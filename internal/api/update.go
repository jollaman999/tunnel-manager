package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// checkResult is what the last look at the releases found, kept so that the
// screen draws what the timer found rather than making a request of its own
// every time it is opened.
//
// It is held in memory and not in the database, and every look hands it to
// keep, which main writes into the data directory beside the time of the look.
// A restart reads it back (RestoreLook). The loop looks again only an interval
// after the last look, and a day is a long time for the screen to say nothing
// was ever looked at after an update restarted the service, or after a machine
// that is stopped every night came up: that read as a check that does not run
// on its own. What is read back is said with the time it was found at, which
// the screen shows beside it.
type checkResult struct {
	At         time.Time
	Tag        string
	Newer      bool
	Comparable bool
	Problem    string
	Notes      []install.ReleaseNote
}

// keptLook is a checkResult as it is written into the data directory.
//
// Newer is not among it. Whether the release is newer is a question about the
// version that is running, and the version running after a restart may be the
// very release the look found, installed since: kept, newer would go on
// offering an update to what is already in place. It is worked out again from
// Tag when the look is read back, and so is Comparable, which is written down
// only so that the file says what the screen said.
type keptLook struct {
	At         time.Time    `json:"checked_at"`
	Tag        string       `json:"tag"`
	Comparable bool         `json:"comparable"`
	Problem    string       `json:"problem"`
	Notes      []UpdateNote `json:"notes"`
}

// UpdateNote is the notes of one release as GET /api/update answers them.
type UpdateNote struct {
	// Tag is the tag of the release, "v3.7.4".
	Tag string `json:"tag"`
	// Published is when the release was published, the zero time where GitHub
	// did not say.
	Published time.Time `json:"published_at"`
	// Body is the notes as the release was written, in Markdown and in
	// English, and cut after 32 KiB. It is text: a screen that shows it puts
	// it on the page as text and runs none of it as markup.
	Body string `json:"body"`
	// URL is the page of the release on github.com, empty where GitHub named
	// anything else.
	URL string `json:"url"`
}

// UpdateHandler serves the Update tab of Settings.
//
// It holds no policy of its own. Whether to look and whether to install are
// settings, and the loop in main is what reads them; this answers what is known
// and does what a press asks for.
type UpdateHandler struct {
	logger  *zap.Logger
	db      *gorm.DB
	version string
	// installable says whether an install can be started from here at all. It
	// is false where this process is not running as a registered service,
	// because what the install does then is register one, which is not what a
	// press on an update screen is asking for.
	installable bool
	// check reads the newest release. start runs the install. Both are handed
	// in so that a test drives them without reaching the network or replacing
	// anything.
	check func(ctx context.Context, version string) (install.Latest, error)
	start func() error

	mu   sync.Mutex
	last *checkResult
	// keep is handed what every look found, written out as a keptLook, for a
	// restart to read back. It is nil until KeepLooks is called. keepMu keeps
	// two looks that end together from writing over each other halfway.
	keep   func(saved []byte)
	keepMu sync.Mutex
	// installing is up from the moment an install is handed to start until
	// InstallEnded is called, or until start fails. A press and the loop that
	// installs on its own both go through it, so that one install this process
	// started is out at a time: two would each stop the service and copy over
	// the other, and on systemd the second collided with the unit of the first
	// and failed while the press answered that it had started.
	//
	// Nothing in this process sees an install that went well end, because
	// what it ends with is a restart that ends this process too, and the flag
	// goes with it. What does have to bring it down is an install that ended
	// without that restart, refused or failed, or every press after it would
	// be refused until the service was restarted by hand. The caller of start
	// reports that through InstallEnded, since it holds the process the
	// install runs in and this does not.
	installing bool
	// installProblem is why the last install ended without going through, as
	// InstallEnded or InstallEndedBefore was told it. It stays until the next
	// install is begun, so that the screen still says it when it is opened
	// after the press.
	installProblem string
	// begun is up once an install has been begun from this process, and it
	// stays up. From then on the last install is one this process knows the
	// end of, and a reason read off the disk about one before it is not the
	// last one's.
	begun bool
	// uninstalling is up once an uninstall has taken its place through
	// BeginUninstall, and it is never lowered. The uninstall stops the tunnels,
	// closes the database and removes the executable, the registration and the
	// data directory, and an install let through beside it would put a service
	// back on that removal: an empty installation with no account, registered
	// and started. It is held under the same lock as installing, so that of an
	// install and an uninstall that both got past their passwords one goes on
	// and the other is refused, whichever came first.
	uninstalling bool
}

func NewUpdateHandler(logger *zap.Logger, db *gorm.DB, version string, installable bool,
	check func(context.Context, string) (install.Latest, error), start func() error) *UpdateHandler {
	return &UpdateHandler{
		logger:      logger,
		db:          db,
		version:     version,
		installable: installable,
		check:       check,
		start:       start,
	}
}

// updateView is what the screen draws.
type updateView struct {
	// Version is what this process is running, without the leading v, the way
	// the version constant carries it.
	Version string `json:"version"`
	// Checked is when the last look happened, and the three fields under it are
	// what it found. Checked is the zero time where nothing has looked yet,
	// which the screen draws as never rather than as 1970.
	Checked    time.Time `json:"checked_at"`
	Tag        string    `json:"tag"`
	Newer      bool      `json:"newer"`
	Comparable bool      `json:"comparable"`
	// Problem is why the last look found nothing, empty where it worked. A
	// check that failed is not a version that is up to date, and this is what
	// keeps the two apart on the screen.
	Problem string `json:"problem"`
	// Notes are the release notes the last look read: every release after the
	// running version up to tag, newest first, where tag is newer, and the
	// notes of the running version alone where it is not. At most 30. Empty
	// where the look failed, where the versions do not compare, and where the
	// notes could not be read, which leaves the rest of the answer as it is.
	Notes []UpdateNote `json:"notes"`
	// Installable says whether the press that installs is offered. See the
	// field of the same name on the handler.
	Installable bool `json:"installable"`
	// InstallProblem is why the last install started from the Update screen or
	// the loop ended without going through, left out where none has, where it
	// went through, or where another has been started since. It is the one this
	// process started, or else the one a process before it started, as that
	// install left it in the data directory: one that failed after it had
	// stopped the service has only the process it started again to answer it.
	// An install that went through ends with a restart and leaves no reason,
	// so the process that answers after it has none to give.
	InstallProblem string `json:"install_problem,omitempty"`
	// DevBuild says this process is the development build, which installs a
	// release on its checksum without checking the signature over it
	// (install.DevBuild). The version is the same string either way, so this is
	// the one place the screen can learn it from.
	DevBuild bool `json:"dev_build"`
}

func (h *UpdateHandler) view() updateView {
	h.mu.Lock()
	defer h.mu.Unlock()

	view := updateView{Version: h.version, Installable: h.installable, InstallProblem: h.installProblem,
		DevBuild: install.DevBuild, Notes: []UpdateNote{}}

	if h.last != nil {
		view.Checked = h.last.At
		view.Tag = h.last.Tag
		view.Newer = h.last.Newer
		view.Comparable = h.last.Comparable
		view.Problem = h.last.Problem
		view.Notes = updateNotes(h.last.Notes)
	}

	return view
}

// updateNotes is notes as the API answers them, an empty list and not null
// where there are none.
func updateNotes(notes []install.ReleaseNote) []UpdateNote {
	answer := make([]UpdateNote, 0, len(notes))

	for _, note := range notes {
		answer = append(answer, UpdateNote{Tag: note.Tag, Published: note.Published, Body: note.Body, URL: note.URL})
	}

	return answer
}

// releaseNotes is updateNotes the other way, for a look read back.
func releaseNotes(notes []UpdateNote) []install.ReleaseNote {
	answer := make([]install.ReleaseNote, 0, len(notes))

	for _, note := range notes {
		answer = append(answer, install.ReleaseNote{Tag: note.Tag, Published: note.Published, Body: note.Body,
			URL: note.URL})
	}

	return answer
}

// Look reads the newest release and keeps what it found.
//
// It is exported because the loop in main calls it on its timer. Both callers
// land here so that the screen shows what the timer found, and so that a press
// on the screen moves the timer's answer on rather than keeping a second one
// beside it.
func (h *UpdateHandler) Look(ctx context.Context) checkResult {
	latest, err := h.check(ctx, h.version)

	result := checkResult{At: time.Now()}

	if err != nil {
		result.Problem = err.Error()

		h.logger.Warn("the newest release could not be read",
			logid.UpdateCheckFailed.Field(), zap.Error(err))
	} else {
		result.Tag = latest.Tag
		result.Newer = latest.Newer
		result.Comparable = latest.Comparable
		result.Notes = latest.Notes

		h.logger.Info("read the newest release",
			logid.UpdateChecked.Field(),
			zap.String("running", h.version),
			zap.String("latest", latest.Tag),
			zap.Bool("newer", latest.Newer),
			zap.Bool("comparable", latest.Comparable),
			zap.Int("notes", len(latest.Notes)))

		if latest.NotesErr != nil {
			h.logger.Warn("the release notes could not be read. The newest release was, and the Update "+
				"tab shows it without them",
				logid.UpdateNotesFailed.Field(), zap.Error(latest.NotesErr))
		}
	}

	h.mu.Lock()
	h.last = &result
	h.mu.Unlock()

	h.keepLast()

	return result
}

// KeepLooks hands keep what every look from here on found, written out as a
// keptLook, for main to put in the data directory. RestoreLook reads it back.
//
// keep is called after the look has been taken in, and outside the lock the
// screen reads under, so that writing a file does not hold up the answer to
// GET /api/update. A keep that fails says so itself: the look is answered all
// the same, and what is lost is only that a restart before the next one shows
// nothing.
func (h *UpdateHandler) KeepLooks(keep func(saved []byte)) {
	h.mu.Lock()
	h.keep = keep
	h.mu.Unlock()
}

// keepLast hands keep what is the last look at the moment of the call. Two
// looks that end together write one after the other, and the one written last
// is the one held then, so the file never ends on a look the screen has moved
// past.
func (h *UpdateHandler) keepLast() {
	h.keepMu.Lock()
	defer h.keepMu.Unlock()

	h.mu.Lock()
	keep := h.keep
	last := h.last
	h.mu.Unlock()

	if keep == nil || last == nil {
		return
	}

	saved, err := json.Marshal(keptLook{
		At:         last.At,
		Tag:        last.Tag,
		Comparable: last.Comparable,
		Problem:    last.Problem,
		Notes:      updateNotes(last.Notes),
	})
	if err != nil {
		return
	}

	keep(saved)
}

// RestoreLook takes in a look an earlier process kept (KeepLooks), as what the
// last look found. main calls it at startup.
//
// What it found is worked out again against the version running now rather
// than taken as it was written: whether the release is newer, whether the two
// compare, and which notes go with them (keptLook). The release itself and the
// time it was read stay as they were.
//
// A look taken by this process before the call is newer than anything read
// back, so the call leaves it in place. Nothing read back starts an install:
// the loop installs on its own only on a look it has just made.
//
// What cannot be read as a look is refused with an error and nothing is taken
// in, for main to say in the log.
func (h *UpdateHandler) RestoreLook(saved []byte) error {
	var kept keptLook

	err := json.Unmarshal(saved, &kept)
	if err != nil {
		return fmt.Errorf("it is not a look that was kept: %w", err)
	}

	if kept.At.IsZero() {
		return errors.New("it names no time it was found at")
	}

	if kept.Problem == "" && kept.Tag == "" {
		return errors.New("it names neither a release nor why none was read")
	}

	result := checkResult{At: kept.At, Problem: kept.Problem}

	if kept.Problem == "" {
		result.Tag = kept.Tag
		result.Newer, result.Comparable = install.Newer(h.version, kept.Tag)
		result.Notes = install.NotesFor(h.version, kept.Tag, releaseNotes(kept.Notes))
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if h.last == nil {
		h.last = &result
	}

	return nil
}

// NewerAvailable reports whether the last look found a release that is both
// comparable with what is running and after it.
//
// It is the one condition an install may start on when nobody is asking for it,
// which is why it is here rather than written out at the loop: a check that
// failed and a version that could not be compared both have to answer false,
// and three conditions spelled out at the call site are three chances to drop
// one of them.
func (h *UpdateHandler) NewerAvailable() bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.last == nil {
		return false
	}

	return h.last.Problem == "" && h.last.Comparable && h.last.Newer
}

// StartInstall runs the install without a request behind it.
//
// It is what the loop calls where the settings ask for an update to be
// installed on its own. The password the handler asks a person for is not asked
// here and there is nobody to ask: what stands in its place is the setting,
// which is off unless an operator turned it on.
func (h *UpdateHandler) StartInstall() error {
	refused := h.beginInstall()
	if refused == errUpdateUninstallRunning {
		return errors.New("an uninstall is under way, and it removes the installation the install would update")
	}

	if refused != "" {
		return fmt.Errorf("an install started from this process has not ended yet: %w", install.ErrInstallRunning)
	}

	return h.handOver()
}

// handOver runs start with the flag already raised, and brings the flag down
// again wherever start did not hand an install over: an error, or a panic,
// which goes on up once the flag is down. A start that panicked started
// nothing that could report its end, so the flag would otherwise stay up and
// refuse every install after it until the service restarted.
//
// No reason is kept for a start that failed. The error is the answer to the
// press, or the log line of the loop, and an install that never ran has no end
// to report.
func (h *UpdateHandler) handOver() error {
	handed := false

	defer func() {
		if !handed {
			h.InstallEnded("")
		}
	}()

	err := h.start()
	handed = err == nil

	return err
}

// beginInstall raises the flag that one install is out, and answers nothing
// where it was down and no uninstall has taken its place, which is when this
// caller may start one. Otherwise it answers the code of the refusal and
// raises nothing. The reason the last one ended with goes with the flag, since
// it is about an install that is no longer the last.
func (h *UpdateHandler) beginInstall() errorCode {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.uninstalling {
		return errUpdateUninstallRunning
	}

	if h.installing {
		return errUpdateInstallRunning
	}

	h.installing = true
	h.begun = true
	h.installProblem = ""

	return ""
}

// BeginUninstall says that an uninstall got past its password and is about to
// stop and remove things, and answers whether it may: false where an install
// this process started is out, or where hold could not be taken. main hands it
// to the uninstall (UninstallHandler.WatchInstalls), which is refused on false
// and touches nothing.
//
// An install that is out is one this process handed to another process, and
// that process goes on whatever happens here. It downloads and checks the
// release while the uninstall would be removing the executable, the
// registration and the data directory, and what it does next is make the data
// directory again, register the service and start it, which is an installation
// with no account in it. An install that ended makes way, so the uninstall
// asked for again then goes through.
//
// Once it has answered true, every install is refused from then on: the press,
// and the loop that installs on its own.
//
// hold takes what refuses an install this process did not start, which is the
// lock in the data directory an install typed at a terminal takes, and answers
// false where it cannot. It is called under the lock installing is held under,
// once no install of this process is found to be out, so that the lock is not
// taken from an install this process has just handed to another process and
// whose own take of it is still to come. It is called once: an uninstall that
// took its place already holds it, and asking again would be refused by that
// very hold. hold may be nil, where nothing but this process starts an
// install.
func (h *UpdateHandler) BeginUninstall(hold func() bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.installing {
		return false
	}

	if h.uninstalling {
		return true
	}

	if hold != nil && !hold() {
		return false
	}

	h.uninstalling = true

	return true
}

// uninstallUnderWay reports whether an uninstall has taken its place through
// BeginUninstall.
func (h *UpdateHandler) uninstallUnderWay() bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.uninstalling
}

// InstallEnded says that the install handed to start has ended without ending
// this process, so another one may be started. main calls it once the install
// it started is over; see the installing field for why nothing else can.
//
// problem is why the install did not go through, as the install left it, and
// empty where it left nothing. GET /api/update answers it as install_problem.
func (h *UpdateHandler) InstallEnded(problem string) {
	h.mu.Lock()
	h.installing = false
	h.installProblem = problem
	h.mu.Unlock()
}

// InstallEndedBefore says why an install that ended before this process
// started did not go through, as the install left it. main calls it at startup
// with the reason it finds in the data directory.
//
// An install that fails after it has stopped the service starts the service
// again on its way out, and the process that started the install is gone by
// then: it was stopped. The process that comes up in its place is the only one
// left to say why, and the reason is otherwise a file nobody reads.
//
// It may be told after this process has served for a while, since the install
// lets its lock go only once it has written the reason, and the process it
// started may be up before that. An install begun from here in between is the
// last one from then on, so the reason is not taken once one has been.
func (h *UpdateHandler) InstallEndedBefore(problem string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.begun {
		return
	}

	h.installProblem = problem
}

// GetUpdate answers with what is known, without looking again.
//
// @Summary      What the last look for a newer release found
// @Description  The version running, the newest release, whether it is newer, the release notes, whether an install can be started from here, and why the last install started from here did not go through.
// @Description  What the last look found is kept in the data directory and answered again after a restart, with newer and comparable worked out again against the version running then and notes picked again for it.
// @Tags         update
// @Produce  json
// @Success  200  {object}  models.Response{data=api.updateView}
// @Router       /update [get]
func (h *UpdateHandler) GetUpdate(c *echo.Context) error {
	return c.JSON(http.StatusOK, models.Response{Success: true, Data: h.view()})
}

// What a token made without read is told in place of why a look or the start of
// an install did not go through, and its English.
const (
	textUpdateReasonWithheld textCode = "update.reason_withheld"
	updateReasonWithheld     string   = "a reason not shown to a token made without the read scope"
)

// updateFailure is the answer to a look or to the start of an install that did
// not go through, with what went wrong as reason.
//
// What went wrong names the proxy or the name server the way out goes through,
// or the executable and the data directory of the installation. GET /api/update
// and GET /api/settings keep those from a token made without read, so it is
// told the code and the status with the phrase above in place of the reason.
// The whole of it is in the log.
func updateFailure(c *echo.Context, status int, code errorCode, reason string) *refusal {
	if !tokenLacksScope(c, TokenScopeRead) {
		return refuse(status, code, errorArgs{"reason": reason})
	}

	return refuse(status, code, errorArgs{"reason": updateReasonWithheld}).
		named(map[string]textCode{"reason": textUpdateReasonWithheld}, nil)
}

// CheckUpdate looks now.
//
// @Summary      Read the newest release now
// @Description  Answers what GET /api/update would then answer. A POST because it makes a request to another host, which is not a thing a link or a prefetch may set off.
// @Tags         update
// @Produce  json
// @Security  CSRFToken
// @Success  200  {object}  models.Response{data=api.updateView}  "What GET /api/update then answers. A token made without the read scope is answered with no data"
// @Failure  502  {object}  api.errorBody  "The newest release could not be read. A token made without the read scope is not told the reason: error_args.reason carries a phrase named by error_args.reason_code"
// @Router       /update/check [post]
func (h *UpdateHandler) CheckUpdate(c *echo.Context) error {
	result := h.Look(c.Request().Context())

	if result.Problem != "" {
		return updateFailure(c, http.StatusBadGateway, errUpdateCheckFailed, result.Problem).answer(c)
	}

	// What the look found is what GET /update answers under read, the version
	// running and why the last install did not go through among it, so a token
	// that cannot read is answered with no data.
	return answerChange(c, http.StatusOK, h.view(), nil)
}

// updateInstallRequest is what the press sends. The password is the password of
// the account, the way the uninstall and the log emptying ask for one.
type updateInstallRequest struct {
	Password string `json:"password"`
}

// InstallUpdate starts the install and answers that it started.
//
// It cannot answer that it finished. What the install does at the end is
// restart the service, which ends this process, so the last thing this handler
// can say is that the work was handed over. The screen says that and then
// waits for the service to answer again.
//
// The password of the account is asked for because what this starts replaces
// the executable and takes every tunnel down with the restart.
//
// @Summary      Start the install of the newest release
// @Description  Takes the account password. It answers that the install started and never that it finished: what the install ends with is a restart of the service answering the request.
// @Tags         update
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  api.updateInstallRequest  true  "The account password"
// @Success  200  {object}  models.Response{data=api.updateView}  "What GET /api/update answers as the install is handed over. A token made without the read scope is answered with no data"
// @Failure  401  {object}  api.errorBody  "The password does not open this account"
// @Failure  409  {object}  api.errorBody  "There is nothing newer, this build cannot install one, an install is already running, or an uninstall is under way"
// @Failure  500  {object}  api.errorBody  "The install could not be started. A token made without the read scope is not told the reason: error_args.reason carries a phrase named by error_args.reason_code"
// @Router       /update/install [post]
func (h *UpdateHandler) InstallUpdate(c *echo.Context) error {
	var req updateInstallRequest

	err := c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	// An uninstall that is under way removes what the install would update,
	// and it closes the database the password is checked against. A press
	// behind it is told so before anything is read, and nothing is counted
	// against the limit of the password.
	if h.uninstallUnderWay() {
		return failure(c, http.StatusConflict, errUpdateUninstallRunning)
	}

	if !h.installable {
		return failure(c, http.StatusConflict, errUpdateNotInstallable)
	}

	// The install takes whatever the newest release is, whatever this process
	// is running. A press where the last look found nothing newer would put the
	// same release in place again, which takes every tunnel down for nothing,
	// or put an older one over a build that is ahead of what was released. So
	// a press asks what the loop asks before it installs on its own, and what
	// the screen asks before it offers the press.
	if !h.NewerAvailable() {
		return failure(c, http.StatusConflict, errUpdateNothingNewer)
	}

	if req.Password == "" {
		return failure(c, http.StatusBadRequest, errUpdatePasswordMissing)
	}

	refused := accountPasswordRefused(c, h.db, h.logger, req.Password, errUpdatePasswordWrong)
	if refused != nil {
		// An uninstall that took its place while the password was being
		// checked can have closed the database under the read. The read did
		// not fail on its own then, and the answer is the conflict.
		if refused.code == errAccountReadFailed && h.uninstallUnderWay() {
			return failure(c, http.StatusConflict, errUpdateUninstallRunning)
		}

		if refused.code == errUpdatePasswordWrong {
			h.logger.Warn("an update was asked for with a password that does not open the account. "+
				"Nothing was installed",
				logid.UpdateInstallPasswordWrong.Field())
		}

		return refused.answer(c)
	}

	// The flag is raised after the password, so that a press with the wrong
	// one is told about the password and not about an install it could not
	// have started anyway. An uninstall that took its place after the look
	// above is found here, under the lock it takes its place under.
	refusedBy := h.beginInstall()
	if refusedBy != "" {
		return failure(c, http.StatusConflict, refusedBy)
	}

	h.logger.Warn("an update was asked for on the Update tab of Settings. The newest release is being "+
		"installed and this service is restarted at the end of it, which takes every tunnel down",
		logid.UpdateInstallAsked.Field(), zap.String("running", h.version))

	err = h.handOver()
	if err != nil {
		h.logger.Error("failed to start the install",
			logid.UpdateInstallStartFailed.Field(), zap.Error(err))

		// An install this process did not start, such as one an operator typed
		// at a terminal, is found by start, and it is the same answer.
		if errors.Is(err, install.ErrInstallRunning) {
			return failure(c, http.StatusConflict, errUpdateInstallRunning)
		}

		return updateFailure(c, http.StatusInternalServerError, errUpdateInstallFailed, err.Error()).answer(c)
	}

	// With no data to a token that cannot read, for the reason CheckUpdate
	// gives.
	return answerChange(c, http.StatusOK, h.view(), nil)
}
