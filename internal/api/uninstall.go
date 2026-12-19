package api

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/auth"
	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// tunnelStopper is what the uninstall needs from the tunnel manager. Nothing
// else of it is reachable from here on purpose: the one thing that has to
// happen before the files go is that no tunnel is left on a remote host.
type tunnelStopper interface {
	StopAllTunnels()
}

// uninstallExitDelay is how long the process stays up after the answer is
// written. The answer is what the browser draws the screen that says the
// installation is gone, and a process that exits while that answer is still on
// the wire leaves the operator with a page that cannot say what happened and
// cannot ask again either, since there is nothing left to ask.
//
// Three seconds is far more than a body of this size needs on a link the UI is
// usable over at all, and it is short enough that an operator watching the
// service does not start wondering whether the process hung.
const uninstallExitDelay = 3 * time.Second

// rotatedLogTimeFormat is the timestamp lumberjack puts into the name of a
// rotated log file. It is spelled out here because that package keeps it
// unexported (gopkg.in/natefinch/lumberjack.v2@v2.2.1, backupTimeFormat), and a
// name is only treated as a rotated log when this parses out of it: matching on
// the prefix alone would take a file somebody else left in the log directory.
const rotatedLogTimeFormat = "2006-01-02T15-04-05.000"

// rotatedLogCompressSuffix is what lumberjack appends to a rotated file it
// compressed (compressSuffix in the same file).
const rotatedLogCompressSuffix = ".gz"

// UninstallPaths names the files this installation is made of.
//
// They are handed in from the startup rather than read out of the settings
// here, so that what is removed is what this process actually opened. A key
// file or a log file that was changed on the Settings screen without a restart
// names a file this process never wrote to, and the running one would be left
// behind while an unrelated file went.
type UninstallPaths struct {
	// DatabaseFile is the SQLite file. The write ahead log and the shared
	// memory file that sit next to it are worked out from this one.
	DatabaseFile string
	// KeyFile holds the key the stored SSH passwords are sealed with. Removing
	// it is the step that cannot be undone even with a backup of the database.
	KeyFile string
	// InitialPasswordFile is written on the first startup and removed once the
	// account is set up, so it is usually not there any more.
	InitialPasswordFile string
	// LogFile is the file the logs are written to. The rotated ones beside it
	// are found by their names.
	LogFile string
	// InstallProblemFile is where an install the Update screen or the update
	// loop started leaves why it failed. It is only there after one failed.
	InstallProblemFile string
	// UpdateCheckFile holds the time of the last look for a newer release. It
	// is there once the service has looked at all.
	UpdateCheckFile string
	// InstallReportFile is what an install started as a plain child process
	// writes its report to. An install that ran as a transient systemd unit
	// wrote to the journal instead, so it is not there on those systems.
	InstallReportFile string
}

// UninstallHandler removes this installation and ends the process.
//
// It is apart from the other handlers because what it needs is not rows: it
// stops the loop that keeps the tunnels up, closes the database and deletes
// files, and every one of those is held by the startup. They are handed in
// rather than reached for here, so that a test can watch the order they are
// used in, which is the part of this that cannot be checked after the fact.
type UninstallHandler struct {
	db      *gorm.DB
	logger  *zap.Logger
	manager tunnelStopper
	// stopReconcile ends the reconcile loop and returns once the pass it was in
	// has ended. A loop that is still running reads the desired state and
	// starts again what was just stopped, so this runs before anything is
	// removed.
	stopReconcile func()
	paths         UninstallPaths
	// begin tells the startup that this uninstall got past its password and
	// is about to stop and remove things. It is called before anything is
	// touched, so that a shutdown that was already on its way for another
	// reason - a restart pressed a moment earlier - ends the process the way
	// this one would, and does not run this program again on the files that
	// are about to go.
	begin func()
	// removeService takes the service this process runs as off the system -
	// its start at boot, its registration, its executable and its data
	// directory - and says what became of each. It is handed the database this
	// process opened, which names the data directory. It is the last step
	// before the answer, after the files have gone. See
	// install.RemoveThisService for why the service is not stopped, and why a
	// process no service manager runs is left as it is.
	removeService func(databaseFile string) install.ServiceRemoval
	// closeLog closes the log file this process writes to, for good: a line
	// logged after it reaches the console alone. It is called right before the
	// log file is removed, because Windows does not delete a file this process
	// holds open, and a log file left there keeps the data directory there as
	// well. It is nil where nothing is written to a file.
	closeLog func() error
	// removeFile removes one file and says whether it had to be left for the
	// next restart of the system, which only Windows answers, for a file some
	// other handle still holds. It is install.RemoveFile, and a field so that a
	// test can answer the Windows case on any platform.
	removeFile func(path string) (bool, error)
	// exit ends the process. It is a function of the startup rather than
	// os.Exit, so that the process goes down the same way a signal takes it
	// down and so that a test is not ended by the code it is testing.
	exit func()
	// exitAfter is the wait between the answer and exit. It is a field and not
	// the constant itself so that a test does not have to sit through it.
	exitAfter time.Duration
	// begun is raised by the one uninstall whose password opened the account,
	// right before it stops anything, and it is never lowered: that one stops
	// the tunnels, closes the database and removes the files, and there is no
	// installation left for a second one to work on. Every other call is
	// answered with a conflict. It is taken only after the password, so a
	// wrong password never holds the place, and the right one sent beside it
	// or a moment after it still goes through.
	begun atomic.Bool
	// beginOverInstalls says whether no install is running, and if so keeps
	// every install from starting from then on. It is nil where nothing is
	// watched, and WatchInstalls says what main hands it.
	beginOverInstalls func() bool
}

func NewUninstallHandler(db *gorm.DB, logger *zap.Logger, manager tunnelStopper,
	stopReconcile func(), paths UninstallPaths, begin func(),
	removeService func(databaseFile string) install.ServiceRemoval, closeLog func() error,
	exit func()) *UninstallHandler {
	return &UninstallHandler{
		db:            db,
		logger:        logger,
		manager:       manager,
		stopReconcile: stopReconcile,
		paths:         paths,
		begin:         begin,
		removeService: removeService,
		closeLog:      closeLog,
		removeFile:    install.RemoveFile,
		exit:          exit,
		exitAfter:     uninstallExitDelay,
	}
}

// UnderWay reports whether an uninstall got past its password and is stopping
// and removing things, which it goes on reporting until the process ends. The
// session middleware is handed it through AuthHandler.WatchUninstall, because
// it reads the database ahead of this handler, and an uninstall sent behind
// the running one would otherwise be answered that the account could not be
// read instead of with the conflict.
func (h *UninstallHandler) UnderWay() bool {
	return h.begun.Load()
}

// WatchInstalls hands the uninstall what it asks, once its password opened the
// account and before it touches anything, whether an install is running. It
// is UpdateHandler.BeginUninstall handed the taking of the lock an install
// holds in the data directory (install.HoldInstalls), and it answers false
// where one is running. Taking the lock rather than looking at it is what
// keeps an install typed at a terminal from starting in the seconds the
// uninstall runs for after the look. It is meant
// to be called at the startup before anything is listening, the way
// AuthHandler.WatchUninstall is.
//
// An install runs in a process of its own, and what it does after the
// download and the check of the release is make the data directory, register
// the service and start it. Removed from under it, the installation comes back
// as a service with no account, so the uninstall is refused instead, and
// asked for again once the install has ended.
func (h *UninstallHandler) WatchInstalls(begin func() bool) {
	h.beginOverInstalls = begin
}

// uninstallRequest is what the screen sends. The password of the account is
// asked for again because a session that is open on an unattended screen is
// otherwise one click away from removing the installation.
type uninstallRequest struct {
	Password string `json:"password"`
}

// removedFile is one file the uninstall dealt with, named by what it was so
// that the screen does not have to know what a path means.
type removedFile struct {
	Path string `json:"path"`
	What string `json:"what"`
	// WhatCode names What, so that a screen says it in the language it is
	// drawn in instead of showing the English above.
	WhatCode textCode `json:"what_code"`
	// Error is filled in only for a file that could not be removed.
	Error string `json:"error,omitempty"`
	// AtReboot says the file is among the removed ones because it goes at the
	// next restart of the system, which only Windows answers: a file some
	// other handle still held open.
	AtReboot bool `json:"at_reboot,omitempty"`
}

// What became of the service this process runs as, as uninstallService.State
// says it.
const (
	// uninstallServiceNone is a process no service manager runs: one started
	// by hand, or a container. There is no start at boot of its own to turn
	// off.
	uninstallServiceNone = "none"
	// uninstallServiceDisabled is a service whose start at boot was turned
	// off. What became of its registration, its executable and its data
	// directory is in the parts beside the state.
	uninstallServiceDisabled = "disabled"
	// uninstallServiceDisableFailed is a start at boot that could not be
	// turned off, or a service manager that could not be asked whether this
	// process is its service. In the second case there are no parts: nothing
	// of the service was touched. In the first the parts follow, and a
	// registration that went takes the start at boot with it.
	uninstallServiceDisableFailed = "disable_failed"
)

// What became of one part of the service, as uninstallServicePart.State says
// it.
const (
	uninstallPartRemoved = "removed"
	// uninstallPartRemovedAtReboot is a part that goes at the next restart of
	// the system instead, which only Windows answers: the executable, which a
	// running process cannot delete, and a data directory that still holds a
	// file some other handle keeps open.
	uninstallPartRemovedAtReboot = "removed_at_reboot"
	uninstallPartFailed          = "failed"
	// uninstallPartKept is a part left in place on purpose, with the reason as
	// the error: the executable while the registration that names it is still
	// there, or a data directory -purge would refuse to remove as well.
	uninstallPartKept = "kept"
)

// uninstallServicePart is what became of one part of the service.
type uninstallServicePart struct {
	// Path names the part. For the registration on Windows, which is in the
	// registry, it is the name of the service.
	Path string `json:"path"`
	// State is removed, removed_at_reboot, failed or kept.
	State string `json:"state"`
	// Error is what went wrong, or why the part was kept.
	Error string `json:"error,omitempty"`
}

// uninstallService is what became of the service this process runs as.
//
// It is apart from the lists of files because not all of it is a file: on
// Windows the registration is in the registry, and the start at boot is a
// setting turned off rather than something removed.
type uninstallService struct {
	// State is none, disabled or disable_failed.
	State string `json:"state"`
	// Error is what went wrong, filled in only for disable_failed.
	Error string `json:"error,omitempty"`
	// Registration is what became of the unit, the plist or the Windows
	// service entry. It, Executable and DataDir are there only when this
	// process is the service.
	Registration *uninstallServicePart `json:"registration,omitempty"`
	// Executable is what became of the program file the registration starts.
	Executable *uninstallServicePart `json:"executable,omitempty"`
	// DataDir is what became of the directory the database was in, with what
	// was left under it.
	DataDir *uninstallServicePart `json:"data_dir,omitempty"`
}

// uninstallResult is what the uninstall answers with. The files that could not
// be removed are carried apart from the ones that went, because they are the
// ones left for the operator to deal with by hand, and after this answer there
// is no server left to ask about them.
type uninstallResult struct {
	Removed []removedFile `json:"removed"`
	Failed  []removedFile `json:"failed"`
	// Service is what became of the service this process runs as.
	Service uninstallService `json:"service"`
	// ExitInSec is how long the process stays up after this answer. The screen
	// says it, so the number comes from the side that waits it out.
	ExitInSec int `json:"exit_in_sec"`
}

// Uninstall removes this installation.
//
// The order is the whole of it. The password is checked before anything is
// touched, the tunnels are taken down before the files go so that no listener
// is left on a remote host, and the loop that would build them again is stopped
// first of all. The service this process runs as is taken off the system last,
// once the files are gone. The answer is written while the process is still
// up, and the process ends a few seconds later.
//
// @Summary      Uninstall tunnel-manager and end the process
// @Description  Takes the account password. The tunnels come down, the files tunnel-manager keeps are removed, and where a service manager runs this process the service is disabled and its registration, its executable and its data directory are removed, which leaves what -uninstall -purge leaves. The service is not stopped first: the process ends on its own after the answer. The answer is written before the process goes.
// @Tags         uninstall
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  api.uninstallRequest  true  "The account password"
// @Success  200  {object}  models.Response{data=api.uninstallResult}
// @Failure  401  {object}  api.errorBody  "The password does not open this account. Nothing was stopped and nothing was removed"
// @Failure  409  {object}  api.errorBody  "Another uninstall got past its password first and is under way, or an install of an update is running. This one stopped nothing and removed nothing. Behind another uninstall it is answered before the session or the token is looked at, since the database they are checked against is being closed"
// @Router       /uninstall [post]
func (h *UninstallHandler) Uninstall(c *echo.Context) error {
	var req uninstallRequest

	err := c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	userID, limiter, ok := sessionOnContext(c)
	if !ok {
		// The middleware is what puts them there, so getting here means the
		// route was hung somewhere the middleware does not cover.
		h.logger.Error("the uninstall was reached with neither the account nor the limiter of its "+
			"failures on the context", logid.UninstallNoAccountOnContext.Field())
		return failure(c, http.StatusInternalServerError, errAccountReadFailed)
	}

	// An uninstall that is under way has closed the database or is about to,
	// so a call behind it is told so before it reads anything. No password is
	// checked for it, so nothing is counted against the limit either.
	if h.begun.Load() {
		return failure(c, http.StatusConflict, errUninstallRunning)
	}

	// The password is a guess at the same secret the login is a guess at, so it
	// is counted on the same counters and refused once there have been too many
	// of them. Of the calls that ask for the password again this is the one
	// nothing can be taken back of, and the refusal is written before the row
	// is read and before bcrypt runs. The place is reserved rather than only
	// looked at, so that calls sent at once do not all reach bcrypt.
	attempt, refused := limiter.passwordBegin(c, userID)
	if refused != nil {
		return refused.answer(c)
	}
	defer attempt.release()

	var user models.User

	err = h.db.First(&user, userID).Error
	if err != nil {
		// A call that got past the check above while another one was on its
		// way through its password can find the database already closed by
		// that one. The read did not fail on its own then, and the answer is
		// the conflict the check above would have given a moment later.
		if h.begun.Load() {
			return failure(c, http.StatusConflict, errUninstallRunning)
		}

		h.logger.Error("failed to read the account", logid.AccountReadFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errAccountReadFailed)
	}

	if !auth.CheckPassword(user.PasswordHash, req.Password) {
		attempt.failed()

		// Nothing has been touched at this point, and the log says so: an
		// operator reading it later has to be able to tell an uninstall that
		// was refused from one that ran.
		h.logger.Warn("the uninstall was asked for with a password that does not open the account, "+
			"so nothing was stopped and nothing was removed",
			logid.UninstallPasswordWrong.Field())

		return failure(c, http.StatusUnauthorized, errUninstallPasswordWrong)
	}

	attempt.succeeded()

	// An install that is running would put a service back on what this
	// removes. It is asked after the password, for the reason the place below
	// is taken after it, and an answer of true holds every install back from
	// here on.
	if h.beginOverInstalls != nil && !h.beginOverInstalls() {
		return failure(c, http.StatusConflict, errUninstallInstallRunning)
	}

	// Of the calls whose password opened the account, one goes on from here.
	// The place is taken after the password, the way the update takes its
	// own, so that a wrong password is told about the password and never holds
	// back the right one.
	if !h.begun.CompareAndSwap(false, true) {
		return failure(c, http.StatusConflict, errUninstallRunning)
	}

	h.begin()

	h.logger.Warn("the uninstall was asked for and the password opens the account. The tunnels are "+
		"stopped, the files of this installation are removed and the process ends",
		logid.UninstallStarting.Field())

	// The loop goes first. It is the only thing that starts tunnels, and it
	// builds again whatever is stopped while it runs, so stopping the tunnels
	// ahead of it would take them down for one pass of the loop and no longer.
	// This is the order the shutdown at the end of main uses for the same reason.
	h.stopReconcile()

	// Every step says it did its part. This is the one call that cannot be
	// taken back, and the log is all that is left of it: the file it was written
	// to is removed a moment later, but the console the service writes to keeps
	// it, and the order in it is what tells a tunnel that was stopped from one
	// that went down with the process.
	h.logger.Info("stopped the reconcile loop, so nothing starts a tunnel again",
		logid.UninstallReconcileLoopStopped.Field())

	// The tunnels are taken down before any file goes, so that no listener is
	// left behind on a remote host. A process that exits closes its connections,
	// but it is the manager that knows what it opened.
	h.manager.StopAllTunnels()

	h.logger.Info("stopped every tunnel", logid.UninstallTunnelsStopped.Field())

	h.closeDatabase()

	result := h.removeFiles()
	result.Service = h.removeTheService()
	result.ExitInSec = int(h.exitAfter / time.Second)

	// The answer is written before the timer starts, so the wait is the time the
	// browser has to receive it in rather than time the writing ate into.
	err = c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data:    result,
	})
	if err != nil {
		// The files are gone either way. A process left running on an
		// installation that no longer exists serves nothing, so it still ends.
		h.logger.Error("failed to write the answer of the uninstall",
			logid.UninstallAnswerWriteFailed.Field(),
			zap.Error(err))
	}

	time.AfterFunc(h.exitAfter, h.exit)

	return err
}

// removeTheService takes the service this process runs as off the system, and
// says what became of it.
//
// A failure here does not take back what was done: the files are gone, and the
// operator is told on the screen and in the log what is left, which
// -uninstall takes away.
func (h *UninstallHandler) removeTheService() uninstallService {
	removal := h.removeService(absolutePath(h.paths.DatabaseFile))

	service := uninstallService{State: uninstallServiceNone}

	switch {
	case removal.DisableErr != nil:
		h.logger.Error("failed to turn off the start at boot of the service this process runs as, so "+
			"the next boot may start it again unless its registration went. -uninstall takes the "+
			"registration out",
			logid.UninstallServiceDisableFailed.Field(),
			zap.Error(removal.DisableErr))

		service = uninstallService{State: uninstallServiceDisableFailed, Error: removal.DisableErr.Error()}
	case removal.IsService:
		h.logger.Info("turned off the start at boot of the service this process runs as",
			logid.UninstallServiceDisabled.Field())

		service = uninstallService{State: uninstallServiceDisabled}
	default:
		h.logger.Info("no service manager runs this process, so there is no service to take off the "+
			"system and the program file is left where it is",
			logid.UninstallNotAService.Field())
	}

	if !removal.IsService {
		return service
	}

	service.Registration = h.servicePart("the service registration", removal.Registration)
	service.Executable = h.servicePart("the program file", removal.Executable)
	service.DataDir = h.servicePart("the data directory", removal.DataDir)

	return service
}

// servicePart says what became of one part of the service, in the answer and
// in the log.
func (h *UninstallHandler) servicePart(what string, part install.RemovedPart) *uninstallServicePart {
	answer := &uninstallServicePart{Path: part.Path}

	switch {
	case part.Removed && part.AtReboot:
		h.logger.Info("set a part of the service this process ran as to be removed at the next "+
			"restart of the system, since it is in use until then",
			logid.UninstallServicePartAtReboot.Field(),
			zap.String("what", what),
			zap.String("path", part.Path))

		answer.State = uninstallPartRemovedAtReboot
	case part.Removed:
		h.logger.Info("removed a part of the service this process ran as",
			logid.UninstallServicePartRemoved.Field(),
			zap.String("what", what),
			zap.String("path", part.Path))

		answer.State = uninstallPartRemoved
	case part.Kept:
		h.logger.Warn("left a part of the service this process ran as in place",
			logid.UninstallServicePartKept.Field(),
			zap.String("what", what),
			zap.String("path", part.Path),
			zap.String("reason", errorText(part.Err)))

		answer.State = uninstallPartKept
		answer.Error = errorText(part.Err)
	default:
		h.logger.Error("failed to remove a part of the service this process ran as",
			logid.UninstallServicePartRemoveFailed.Field(),
			zap.String("what", what),
			zap.String("path", part.Path),
			zap.Error(part.Err))

		answer.State = uninstallPartFailed
		answer.Error = errorText(part.Err)
	}

	return answer
}

// errorText is the text of err, and nothing for no error.
func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

// closeDatabase closes the handle before the file is removed.
//
// SQLite writes the write ahead log back into the database file and removes the
// -wal and the -shm file as the last connection closes. Removing the file under
// an open connection would leave those two behind instead, and a checkpoint
// that ran afterwards would write a database file back out.
func (h *UninstallHandler) closeDatabase() {
	sqlDB, err := h.db.DB()
	if err != nil {
		h.logger.Error("failed to reach the database handle to close it",
			logid.UninstallDatabaseHandleUnreachable.Field(),
			zap.Error(err))
		return
	}

	err = sqlDB.Close()
	if err != nil {
		// The files are removed anyway. A handle that did not close holds
		// nothing this process needs any more, and it goes with the process.
		h.logger.Error("failed to close the database", logid.UninstallDatabaseCloseFailed.Field(), zap.Error(err))
		return
	}

	h.logger.Info("closed the database", logid.UninstallDatabaseClosed.Field())
}

// removeFiles deletes everything this installation is made of and reports what
// became of each file.
//
// A file that cannot be removed does not stop the rest. On Windows a file that
// is open cannot be deleted, and a run that stopped at the first failure would
// leave the database and the key behind over one file that could not go. The
// log file this process writes to is closed right before it is removed, which
// is the last of them (installedFiles), and one that some other handle still
// holds is handed to the next restart of the system there.
func (h *UninstallHandler) removeFiles() uninstallResult {
	result := uninstallResult{
		Removed: []removedFile{},
		Failed:  []removedFile{},
	}

	for _, file := range h.installedFiles() {
		if file.WhatCode == textUninstallLog {
			h.closeLogFile()
		}

		atReboot, err := h.removeFile(file.Path)

		switch {
		case err == nil && atReboot:
			h.logger.Info("set a file of the installation to be removed at the next restart of the "+
				"system, since it is in use until then",
				logid.UninstallFileAtReboot.Field(),
				zap.String("what", file.What),
				zap.String("path", file.Path))

			file.AtReboot = true
			result.Removed = append(result.Removed, file)
		case err == nil:
			h.logger.Info("removed a file of the installation",
				logid.UninstallFileRemoved.Field(),
				zap.String("what", file.What),
				zap.String("path", file.Path))

			result.Removed = append(result.Removed, file)
		case errors.Is(err, fs.ErrNotExist):
			// Nothing was there. The initial password file is removed once the
			// account is set up, and SQLite removes the -wal and the -shm file
			// itself as the connection closes, so this is the usual case for
			// several of these and is not worth an entry on the screen.
			h.logger.Debug("a file of the installation was not there",
				logid.UninstallFileNotThere.Field(),
				zap.String("what", file.What),
				zap.String("path", file.Path))
		default:
			h.logger.Error("failed to remove a file of the installation",
				logid.UninstallFileRemoveFailed.Field(),
				zap.String("what", file.What),
				zap.String("path", file.Path),
				zap.Error(err))

			file.Error = err.Error()
			result.Failed = append(result.Failed, file)
		}
	}

	return result
}

// closeLogFile closes the log file this process writes to before it is
// removed.
//
// The line that says so is written before the close, so that it is the last
// line of the file for as long as the file is there. What is logged after it
// reaches the console alone: lumberjack opens the file again on the next line
// after a close, and on Windows that would make the file again inside the
// data directory that is about to be removed.
//
// On Linux and macOS the close changes nothing that can be seen. A file that
// is open is removed all the same there, and the lines a process writes into a
// file that has been removed are read by nobody, so they reached no one before
// either.
func (h *UninstallHandler) closeLogFile() {
	if h.closeLog == nil {
		return
	}

	h.logger.Info("closing the log file so that it can be removed. What is logged from here on "+
		"reaches the console alone",
		logid.UninstallLogFileClosing.Field(),
		zap.String("path", h.paths.LogFile))

	err := h.closeLog()
	if err != nil {
		h.logger.Error("failed to close the log file, so removing it may fail",
			logid.UninstallLogFileCloseFailed.Field(),
			zap.Error(err))
	}
}

// The names of the files the uninstall removes, as the answer says them.
const (
	textUninstallDatabase        textCode = "uninstall.file.database"
	textUninstallDatabaseWAL     textCode = "uninstall.file.database_wal"
	textUninstallDatabaseSHM     textCode = "uninstall.file.database_shm"
	textUninstallEncryptionKey   textCode = "uninstall.file.encryption_key"
	textUninstallInitialPassword textCode = "uninstall.file.initial_password"
	textUninstallInstallProblem  textCode = "uninstall.file.install_problem"
	textUninstallUpdateCheck     textCode = "uninstall.file.update_check"
	textUninstallInstallReport   textCode = "uninstall.file.install_report"
	textUninstallRotatedLog      textCode = "uninstall.file.rotated_log"
	textUninstallLog             textCode = "uninstall.file.log"
)

// installedFiles is every file that goes, in the order it goes.
//
// The executable is not among them, and neither is the data directory. Both
// go only when this process is the service of an installation, which is
// removeTheService's to work out.
//
// The log file is last. Everything above it is reported through the log while
// it is still being written, and on a system where an open file cannot be
// removed it is the one that fails.
func (h *UninstallHandler) installedFiles() []removedFile {
	files := []removedFile{
		{Path: h.paths.DatabaseFile, What: "the database", WhatCode: textUninstallDatabase},
		// The two files SQLite keeps beside the database in WAL mode. The
		// database is in that mode (internal/database/database.go, sqliteDSN),
		// so removing the file alone would leave these behind, and a -wal still
		// holds the rows that were written last.
		{Path: databaseSidecar(h.paths.DatabaseFile, "-wal"), What: "the write ahead log of the database", WhatCode: textUninstallDatabaseWAL},
		{Path: databaseSidecar(h.paths.DatabaseFile, "-shm"), What: "the shared memory file of the database", WhatCode: textUninstallDatabaseSHM},
		{Path: h.paths.KeyFile, What: "the encryption key", WhatCode: textUninstallEncryptionKey},
		{Path: h.paths.InitialPasswordFile, What: "the initial password file", WhatCode: textUninstallInitialPassword},
		// What the updates leave in the data directory. None of them holds a
		// secret, but they are this installation's all the same, and an
		// installation put in the same place afterwards would read the reason
		// a failed update left as its own and wait out an interval from a look
		// it never made.
		{Path: h.paths.InstallProblemFile, What: "the reason a failed update left", WhatCode: textUninstallInstallProblem},
		{Path: h.paths.UpdateCheckFile, What: "the time of the last look for a newer release", WhatCode: textUninstallUpdateCheck},
		{Path: h.paths.InstallReportFile, What: "the report of an update install", WhatCode: textUninstallInstallReport},
	}

	for _, rotated := range h.rotatedLogFiles() {
		files = append(files, removedFile{Path: rotated, What: "a rotated log file", WhatCode: textUninstallRotatedLog})
	}

	files = append(files, removedFile{Path: h.paths.LogFile, What: "the log file", WhatCode: textUninstallLog})

	// A path that was never configured names nothing, and os.Remove("") reports
	// a failure the screen would show as a file that could not be removed.
	kept := make([]removedFile, 0, len(files))

	for _, file := range files {
		if file.Path == "" {
			continue
		}

		file.Path = absolutePath(file.Path)
		kept = append(kept, file)
	}

	return kept
}

// databaseSidecar names one of the two files SQLite keeps next to the database.
// They carry the name of the database file with the suffix appended, extension
// and all, so they are built from the path rather than from its stem.
func databaseSidecar(databaseFile string, suffix string) string {
	if databaseFile == "" {
		return ""
	}

	return databaseFile + suffix
}

// rotatedLogFiles finds what the log rotation left beside the log file.
//
// lumberjack writes a rotated file as the name of the log file with a timestamp
// put in front of the extension, and appends .gz to one it compressed
// afterwards. The directory is read and the names are matched rather than
// globbed, because a path may hold the characters a pattern is made of, and it
// is a delete that is at the end of this.
func (h *UninstallHandler) rotatedLogFiles() []string {
	if h.paths.LogFile == "" {
		return nil
	}

	dir := filepath.Dir(h.paths.LogFile)
	name := filepath.Base(h.paths.LogFile)
	ext := filepath.Ext(name)
	prefix := strings.TrimSuffix(name, ext) + "-"

	entries, err := os.ReadDir(dir)
	if err != nil {
		// The log file itself is removed on its own below, so a directory that
		// cannot be read costs the rotated files and nothing else.
		h.logger.Error("failed to read the log directory, so the rotated log files are left behind",
			logid.UninstallLogDirectoryReadFailed.Field(),
			zap.String("directory", dir),
			zap.Error(err))

		return nil
	}

	var rotated []string

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		if !isRotatedLogName(entry.Name(), prefix, ext) {
			continue
		}

		rotated = append(rotated, filepath.Join(dir, entry.Name()))
	}

	return rotated
}

// isRotatedLogName reports whether a name is one the rotation wrote. The
// timestamp is parsed and not merely looked at, which is what keeps a file
// somebody named tunnel-manager-old.log out of the list.
func isRotatedLogName(name string, prefix string, ext string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}

	stamp := strings.TrimPrefix(name, prefix)
	stamp = strings.TrimSuffix(stamp, rotatedLogCompressSuffix)

	if !strings.HasSuffix(stamp, ext) {
		return false
	}

	stamp = strings.TrimSuffix(stamp, ext)

	_, err := time.Parse(rotatedLogTimeFormat, stamp)

	return err == nil
}

// absolutePath is how a path is reported. The configured value may be relative,
// and a relative path is read against the working directory, which differs
// between running from the repository, from the container and from systemd. A
// path that could not be resolved is reported as it was written, since a
// failure here says nothing about the file.
func absolutePath(path string) string {
	resolved, err := filepath.Abs(path)
	if err != nil {
		return path
	}

	return resolved
}
