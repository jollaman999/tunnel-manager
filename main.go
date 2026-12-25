package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gorm.io/gorm"

	"github.com/go-playground/validator/v10"
	"github.com/jollaman999/tunnel-manager/internal/alert"
	"github.com/jollaman999/tunnel-manager/internal/api"
	"github.com/jollaman999/tunnel-manager/internal/auth"
	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/database"
	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/jollaman999/tunnel-manager/internal/tlsserve"
	"github.com/jollaman999/tunnel-manager/internal/tunnel"
	"github.com/jollaman999/tunnel-manager/internal/web"
	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

const version = "5.3.6"

// Maximum time to wait for in-flight HTTP requests to finish on shutdown.
const shutdownTimeout = 10 * time.Second

// Maximum time to wait for the reconcile loop to return on shutdown. The loop
// leaves as soon as the pass it is running ends, and a pass that is dialing a
// Host that does not answer takes as long as the SSH timeouts of the tunnels it
// still has to start. Waiting for it without a bound would hold the process up
// long after the API stopped answering.
const reconcileStopTimeout = 10 * time.Second

// uninstallShutdownLimit is how long a shutdown that finds an uninstall under
// way takes at the most, counted from where the shutdown begins, before the
// process ends with the uninstall unfinished.
//
// It lies between two figures. The unit -install writes has systemd kill the
// process 90 seconds after the stop (TimeoutStopSec), and a process killed there
// says nothing about the uninstall it left halfway, so 15 of those are kept
// for the line that says so and for ending. The uninstall itself waits up to
// reconcileStopTimeout for the reconcile loop and tunnel.StartEndWaitLimit for
// the tunnels that were still connecting, 40 seconds in all, which leaves 35
// for removing the files and for the calls that take the service off the
// system. It is also longer than the 50 seconds of a shutdown that finds no
// uninstall: that one drains the API and then waits for the same two.
const uninstallShutdownLimit = 75 * time.Second

// bootstrapLogLevel is the level the startup logs at until the stored settings
// say otherwise. The level is one of those settings, and it is read out of the
// database, so the steps that open the database have to log at some level
// chosen without it. "info" is the level a fresh deployment gets anyway.
const bootstrapLogLevel = "info"

// apiPrefix is the path every route that is not the UI hangs under, and
// importTunnelsPath and importSettingsPath are the two that take a whole
// exported file in the body.
//
// The three are named rather than written out at the call because the body
// limit below is decided by the route: generalBodyLimit skips these two and
// they carry importBodyLimit instead. A path typed twice would drift, and the
// half that drifted would be the skipper, which fails as an import that is
// refused at a size that used to work.
const (
	apiPrefix          = "/api"
	importTunnelsPath  = "/import/tunnels"
	importSettingsPath = "/import/settings"
)

// generalBodyLimit is the most a request body may hold on every route but the
// two imports. Without it a body is read into memory until the client stops
// sending, and POST /api/login is reached before any session exists, so
// anybody who can open the port decides how much this process allocates.
//
// A megabyte is far more than any of these routes needs. The largest is the
// registration of a TLS certificate (PUT /api/certificate), which carries a
// certificate chain and a PEM private key, and the creation of a Host, which
// carries one PEM private key: a 4096-bit RSA key is around 3KB and a chain a
// few KB more.
const generalBodyLimit int64 = 1_000_000

// importBodyLimit is what the two imports are allowed instead. Their body is a
// whole exported configuration, and the size of that follows from how much the
// installation that wrote it held rather than from anything this code decides.
//
// One Host in an exported file carries its PEM private key, its passphrase and
// its SSH password in the clear (internal/api/transfer.go, hostContent), which
// is a few KB, and the whole file is then base64 encoded, which adds a third.
// So a Host costs on the order of 5KB of body and a service port a hundred
// bytes, and the local port being unique caps the service ports at 65535.
// 32MB carries a few thousand Hosts or every service port an installation can
// hold. An import is behind the session, so what this allows is an
// administrator who is already authenticated.
const importBodyLimit int64 = 32_000_000

// The timeouts the API server runs under. echo builds its http.Server with all
// of them at zero, which means a client that opens a connection and says
// nothing holds it until the process ends.
const (
	// apiReadHeaderTimeout bounds how long the request head may take. It is
	// the same ten seconds the plaintext redirect server on the same port
	// already uses (internal/tlsserve, peekTimeout): a client writes its
	// request straight after connecting, so this covers the network in
	// between and not any thinking on its part.
	apiReadHeaderTimeout = 10 * time.Second
	// apiReadTimeout bounds the head and the body together. It has to hold
	// the largest import importBodyLimit allows, so it is minutes rather than
	// seconds: 32MB over a link of a couple of megabits is already past a
	// minute, and a body cut off half way is an import that failed for a
	// reason nothing in the answer explains. The head is bounded far more
	// tightly by the deadline above, which is what a client that dribbles a
	// request head is stopped by.
	apiReadTimeout = 5 * time.Minute
	// apiIdleTimeout is how long a kept-alive connection may sit between
	// requests. The screens make a handful of calls per draw and poll the
	// status, so two minutes keeps the connection they are using while
	// clearing up the ones nobody came back to.
	apiIdleTimeout = 2 * time.Minute
)

// No WriteTimeout is set, on purpose.
//
// net/http arms the write deadline when the request head has been read and not
// when the handler starts answering (net/http.conn.readRequest, the deferred
// SetWriteDeadline). One value therefore has to cover reading the body,
// running the handler and writing the answer. To leave the largest import room
// it would have to be longer than apiReadTimeout, which makes it no bound on
// the answer at all, and any value short enough to be one would cut those
// imports off.
//
// What it would otherwise protect against is a client that reads the answer a
// byte at a time. The answers here are bounded - the log screen reads at most
// 4MB of the file per request (internal/api, logsMaxBytes) and everything else
// is smaller - so such a client holds one connection and no unbounded memory,
// and apiIdleTimeout takes the connection once the answer is out.

// hstsMaxAgeSeconds is how long a browser is told to reach this installation
// over HTTPS only. It is sent solely while a certificate somebody else signed
// is being served: see securityHeaders.
//
// Thirty days rather than the year that is usual elsewhere. The certificate
// here can be put back to a self-signed one from the Settings screen at any
// time, and a browser holding this header refuses to let anybody click through
// the warning that follows, with no way back but clearing it by hand in the
// browser. A month is long enough to cover the life of a session and short
// enough that a mistake ends.
const hstsMaxAgeSeconds = 30 * 24 * 60 * 60

// coreSwitch holds the core a logger writes through so that it can be exchanged
// while the logger stays the same object.
//
// The startup needs a logger before it has any setting, because the settings
// are in the database and opening it is the step most likely to fail. Building
// a second logger once they are read would leave everything that was handed the
// first one writing to the console for the life of the process, gorm among
// them, and gorm is what reports a query that fails. So the core behind the one
// logger is replaced instead.
type coreSwitch struct {
	current atomic.Pointer[zapcore.Core]
}

func newCoreSwitch(core zapcore.Core) *coreSwitch {
	s := &coreSwitch{}
	s.set(core)

	return s
}

func (s *coreSwitch) set(core zapcore.Core) {
	s.current.Store(&core)
}

func (s *coreSwitch) load() zapcore.Core {
	return *s.current.Load()
}

// switchedCore is the core of a logger built on a coreSwitch. Every call reads
// the core that is in the switch at that moment, so the exchange reaches the
// loggers that were handed out before it.
type switchedCore struct {
	swap   *coreSwitch
	fields []zapcore.Field
}

func (c *switchedCore) Enabled(level zapcore.Level) bool {
	return c.swap.load().Enabled(level)
}

// With keeps the fields beside the switch instead of folding them into the core
// they were added to, since that core is replaced later on and a child logger
// built before the exchange has to write through the new one as well.
func (c *switchedCore) With(fields []zapcore.Field) zapcore.Core {
	joined := make([]zapcore.Field, 0, len(c.fields)+len(fields))
	joined = append(joined, c.fields...)
	joined = append(joined, fields...)

	return &switchedCore{swap: c.swap, fields: joined}
}

func (c *switchedCore) Check(entry zapcore.Entry, checked *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return checked.AddCore(entry, c)
	}

	return checked
}

func (c *switchedCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	core := c.swap.load()
	if len(c.fields) > 0 {
		core = core.With(c.fields)
	}

	return core.Write(entry, fields)
}

func (c *switchedCore) Sync() error {
	return c.swap.load().Sync()
}

func newEncoderConfig() zapcore.EncoderConfig {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "timestamp"
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder

	return encoderConfig
}

// newBootstrapLogger returns the logger the startup runs on until the settings
// are read, together with the switch that replaces its core once they are. It
// writes to the console and nowhere else: the log file is a setting, and the
// step that would say where that file is is the very one this logger is there
// to report on.
func newBootstrapLogger() (*zap.Logger, *coreSwitch) {
	var level zapcore.Level

	// bootstrapLogLevel is a constant of this file, so it parses.
	_ = level.UnmarshalText([]byte(bootstrapLogLevel))

	core := zapcore.NewCore(
		zapcore.NewConsoleEncoder(newEncoderConfig()),
		zapcore.AddSync(os.Stdout),
		level,
	)

	swap := newCoreSwitch(core)

	return zap.New(&switchedCore{swap: swap}, zap.AddCaller()), swap
}

// resolveInstallPath reads a stored path against the directory the database
// file is in rather than against the working directory.
//
// The working directory is not the same twice: systemd leaves it at / unless a
// unit says otherwise, the container image sets it to /, and a person running
// the binary is wherever they happened to be. A relative default read against
// it puts the key and the log somewhere different every time, which is how an
// earlier release wrote the encryption key into the root of the filesystem.
//
// The directory holding the database is what this installation is, so the key,
// the log and the initial password all sit beside it. An absolute path is left
// alone and wins.
func resolveInstallPath(installDir, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}

	return filepath.Join(installDir, path)
}

// logDirMode and logFileMode are what the log file and the directory holding
// it are left at.
//
// The log is not a file of secrets, but it is read back through GET /api/logs
// behind the session check, and the lines it carries say which hosts this
// installation reaches, under which account names, and what a failed query was.
// The account password is not in it, yet a file the rest of the machine can
// read hands a local user the map of everything this installation manages, so
// it is kept to the account this process runs as, as the database and the
// encryption key beside it are.
const (
	logDirMode  os.FileMode = 0700
	logFileMode os.FileMode = 0600
)

// prepareLogFile makes sure the configured log file can be written to.
func prepareLogFile(s *settings.Settings, installDir string) error {
	logFilePath := resolveInstallPath(installDir, s.LoggingFilePath)
	logDir := filepath.Dir(logFilePath)

	// Whether the directory was there is asked first, because it decides
	// whether its mode is set below.
	_, err := os.Stat(logDir)
	madeDir := errors.Is(err, os.ErrNotExist)

	err = crypto.MkdirAllPrivate(logDir, logDirMode)
	if err != nil {
		return fmt.Errorf("failed to create log directory: %v", err)
	}

	// The owner of a log directory or file that was already there is asked
	// about on Windows, as the database's is (crypto.CheckOwner). Its refusal
	// is returned wrapped, so that initLogger tells it from a log file that
	// merely cannot be written and stops the startup over it.
	err = crypto.CheckOwner(logDir)
	if err != nil {
		return fmt.Errorf("refused the log directory: %w", err)
	}

	// A directory this startup made is set again after it is created, because
	// MkdirAll writes the mode through the umask, which may have taken owner
	// bits away as well. One that was already there is left as it is, since it
	// may be shared with whatever else the operator keeps in it: a log file
	// pointed into /tmp would otherwise turn /tmp into 0700 and drop the sticky
	// bit that keeps one user from removing the files of another. What the log
	// holds is in the files, which are narrowed wherever they are, so what a
	// directory left as it was still shows is the names of the files in it.
	//
	// What this and the call below report is dropped, and that is the whole of
	// the handling. A mode that cannot be set is no reason to stop writing logs:
	// the file opened, and an installation on a file system that carries no
	// Unix modes would otherwise come up with its logging turned off over a
	// file it has no way of narrowing.
	if madeDir {
		_ = os.Chmod(logDir, logDirMode)
	}

	// On Windows the file is made with the DACL of the owner, SYSTEM and
	// Administrators before it is opened, since the log directory may be the
	// data directory the operator made and a file created in it by OpenFile
	// takes its DACL. On Unix this does nothing.
	err = crypto.ReservePrivateFile(logFilePath)
	if err != nil {
		return fmt.Errorf("failed to create log file: %v", err)
	}

	err = crypto.CheckOwner(logFilePath)
	if err != nil {
		return fmt.Errorf("refused the log file: %w", err)
	}

	file, err := os.OpenFile(logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, logFileMode)
	if err != nil {
		return fmt.Errorf("failed to create log file: %v", err)
	}

	// The mode handed to OpenFile is masked by the umask and is written only
	// for a file that is being created, so it is set again on the descriptor
	// that was opened. That covers the log an earlier release left at 0644,
	// and it is done through the descriptor rather than the path so that it
	// reaches the file that was just opened and not whatever appeared under
	// that name in the meantime.
	//
	// The rotated files follow from this one. lumberjack copies the mode of the
	// file it rotates onto the one it opens next and onto the compressed copy
	// it writes, so a current log at 0600 is a whole directory of them at 0600.
	_ = file.Chmod(logFileMode)

	// The file is opened to see that it can be written to, nothing else. The
	// logs go through lumberjack, which opens the file on its own, so holding
	// this one open would keep a descriptor for the life of the process.
	err = file.Close()
	if err != nil {
		return fmt.Errorf("failed to close log file: %v", err)
	}

	return nil
}

// narrowInstallFiles brings the files this installation keeps its data in, and
// the directories under its data directory that it made for them, to what they
// are created with on Windows: readable by their owner, SYSTEM and
// Administrators and nobody else. An earlier release created them with the
// DACL of their directory, which under C:\ lets every user read the database,
// the log and whatever the key directory holds. On Unix it does nothing: the
// modes of these files are narrowed where they are opened.
//
// The data directory itself is not narrowed. It may be one the operator made
// and pointed -db at, and its DACL is theirs to decide; what is narrowed is
// what this program put in it. The key file is narrowed where it is loaded,
// and the initial password file where the account is checked.
//
// It runs once the log file is set up, so that what it reports reaches the
// file the Logs screen reads. One line is written for each directory that held
// something wide. A narrowing that fails is reported and the startup goes on,
// as it does for the key file.
func narrowInstallFiles(logger *zap.Logger, installDir, databaseFile string, s *settings.Settings) {
	absDatabase, err := filepath.Abs(databaseFile)
	if err != nil {
		absDatabase = databaseFile
	}

	installDir = filepath.Clean(installDir)

	var dirs []string

	for _, path := range []string{
		resolveInstallPath(installDir, s.SecurityKeyFile),
		resolveInstallPath(installDir, s.LoggingFilePath),
		installReportPath(databaseFile, false),
	} {
		dir := filepath.Clean(filepath.Dir(path))
		if dir != installDir && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}

	files := database.Files(absDatabase)
	files = append(files,
		resolveInstallPath(installDir, s.LoggingFilePath),
		installReportPath(databaseFile, false))

	type outcome struct {
		paths   []string
		readers []string
		errs    []error
	}

	var order []string

	outcomes := map[string]*outcome{}

	record := func(dir, path string, readers []string, err error) {
		if errors.Is(err, os.ErrNotExist) || (err == nil && len(readers) == 0) {
			return
		}

		o, ok := outcomes[dir]
		if !ok {
			o = &outcome{}
			outcomes[dir] = o
			order = append(order, dir)
		}

		o.paths = append(o.paths, path)

		for _, reader := range readers {
			if !slices.Contains(o.readers, reader) {
				o.readers = append(o.readers, reader)
			}
		}

		if err != nil {
			o.errs = append(o.errs, err)
		}
	}

	// The directories go first. Narrowing one hands its DACL down to the files
	// in it that took the DACL of the directory, so those are narrow by the
	// time the files are looked at, and only a file with entries of its own is
	// named on its own.
	for _, dir := range dirs {
		readers, err := crypto.NarrowPrivateDir(dir)
		record(dir, dir, readers, err)
	}

	for _, path := range files {
		readers, err := crypto.NarrowPrivateFile(path)
		record(filepath.Dir(path), path, readers, err)
	}

	for _, dir := range order {
		o := outcomes[dir]

		if len(o.errs) > 0 {
			logger.Warn("failed to narrow files of this installation to their owner, SYSTEM and Administrators, "+
				"so other accounts may be able to read them",
				logid.StartupFilesNarrowFailed.Field(),
				zap.String("dir", dir),
				zap.Strings("paths", o.paths),
				zap.Strings("readers", o.readers),
				zap.Error(errors.Join(o.errs...)))

			continue
		}

		logger.Warn("other accounts could read files of this installation, so they were narrowed to their owner, "+
			"SYSTEM and Administrators",
			logid.StartupFilesNarrowed.Field(),
			zap.String("dir", dir),
			zap.Strings("paths", o.paths),
			zap.Strings("readers", o.readers))
	}
}

// initLogger builds the core the process logs through from the stored settings,
// and returns the level handle along with it. The level is held in an
// AtomicLevel rather than fixed into the core so that a change made on the
// Settings screen takes hold without a restart, which is what the screen says
// about it.
//
// A core is returned instead of a logger because the logger already exists by
// the time this is called: the startup built one to report on opening the
// database, and this core is put into it.
//
// The third return is what empties the log file, which the Logs screen offers
// as a press. It comes from here because the writer that holds the file open
// is built here and the emptying has to go through it: see logFileWriter.empty.
// The fourth is what closes the file for good, which the uninstall on the
// Settings screen does right before it removes it: see logFileWriter. Both are
// nil when nothing is writing to a file.
func initLogger(s *settings.Settings, installDir string) (zapcore.Core, zap.AtomicLevel,
	func() error, func() error, error) {
	// An unusable log file is not fatal. The logger falls back to the console
	// only, but the reason has to be visible since nothing is written to the file.
	fileErr := prepareLogFile(s, installDir)

	// A log directory or file owned by an account that is not trusted is the
	// exception, and stops the startup like a key or a database of that
	// account would. It is said on the console, which is all there is to say
	// it on when the log file is the one refused.
	var untrusted *crypto.UntrustedOwnerError
	if errors.As(fileErr, &untrusted) {
		return nil, zap.NewAtomicLevel(), nil, nil, fileErr
	}

	if fileErr != nil {
		log.Printf("Logging to file is disabled: %v (path: %s)", fileErr,
			resolveInstallPath(installDir, s.LoggingFilePath))
	}

	level := zap.NewAtomicLevel()
	err := level.UnmarshalText([]byte(s.LoggingLevel))
	if err != nil {
		return nil, level, nil, nil, fmt.Errorf("failed to parse log level: %v", err)
	}

	encoderConfig := newEncoderConfig()

	var encoder zapcore.Encoder
	if s.LoggingFormat == "json" {
		encoder = zapcore.NewJSONEncoder(encoderConfig)
	} else {
		encoder = zapcore.NewConsoleEncoder(encoderConfig)
	}

	var (
		cores     []zapcore.Core
		empty     func() error
		closeFile func() error
	)

	if fileErr == nil {
		path := resolveInstallPath(installDir, s.LoggingFilePath)

		logWriter := &lumberjack.Logger{
			Filename:   path,
			MaxSize:    s.LoggingFileMaxSize,
			MaxBackups: s.LoggingFileMaxBackups,
			MaxAge:     s.LoggingFileMaxAge,
			Compress:   s.LoggingFileCompress,
		}

		file := &logFileWriter{writer: logWriter}

		empty = func() error {
			return file.empty(path)
		}
		closeFile = file.closeForGood

		cores = append(cores, zapcore.NewCore(
			encoder,
			zapcore.AddSync(file),
			level,
		))
	}

	cores = append(cores, zapcore.NewCore(
		encoder,
		zapcore.AddSync(os.Stdout),
		level,
	))

	core := zapcore.NewTee(cores...)

	if fileErr != nil {
		zap.New(core).Warn("logging to file is disabled",
			logid.LoggingToFileDisabled.Field(),
			zap.String("path", s.LoggingFilePath),
			zap.Error(fileErr),
			zap.String("message", "logs are written to the console only"))
	}

	return core, level, empty, closeFile, nil
}

// logFileWriter is the rotating writer of the log file, with a way to close the
// file for good.
//
// lumberjack opens the file again on the next line after a Close, which is
// what emptying the file on the Logs screen relies on. The uninstall on the
// Settings screen needs the other thing: it closes the file right before it
// removes it, because Windows refuses to delete a file a handle holds open
// without sharing the deletion - which is how the log file, and with it the
// data directory, stayed behind after an uninstall there ("being used by
// another process"). The uninstall goes on logging after that, and a line that
// opened the file again would make it again inside the directory that is being
// removed. So once the file is closed for good a line is dropped here and
// reaches the console core alone, which is the stdout the service manager
// keeps: the journal under systemd, and nothing for a Windows service.
type logFileWriter struct {
	mu     sync.Mutex
	writer *lumberjack.Logger
	closed bool
}

func (w *logFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return len(p), nil
	}

	return w.writer.Write(p)
}

// closeForGood closes the file and keeps it closed.
func (w *logFileWriter) closeForGood() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.closed = true

	return w.writer.Close()
}

// empty empties the file the rotating writer is writing to.
//
// The writer is closed before the file is cut. It holds the file open across
// writes and carries the size it last wrote at, and neither is read again
// while the handle is open: cutting the file under it would leave that size
// far larger than the file, and the next line of any length would be taken for
// one that fills the file and rotate it on the spot. Closed, the writer opens
// the file again on the next line and reads its size then, which is nought.
//
// The close and the cut are made while the lock that every line is written
// under is held. The rest of the service goes on logging while the press is
// handled, and a line that came between the two would open the file again and
// read its size before the cut, which is the same stale size by another way.
// The rotation that follows pushes the oldest backup past the count that is
// kept, and that removes it, when the press only asked for the current file
// to be emptied. Held here, such a line waits and is written to the emptied
// file.
//
// The file is cut rather than removed so that it keeps the mode and the owner
// it was given. Removed, it would be created again by the writer with the mode
// that writer defaults to, which is not the one the startup narrowed it to.
//
// A file closed for good is left alone and the emptying is refused. It was
// closed for the uninstall that is removing it, and on Windows the handle the
// cut opens would be what keeps that removal from deleting it.
func (w *logFileWriter) empty(path string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return errors.New("the log file is closed for good, because it is being removed")
	}

	err := w.writer.Close()
	if err != nil {
		return fmt.Errorf("failed to close the log file: %v", err)
	}

	err = os.Truncate(path, 0)
	if err != nil {
		return fmt.Errorf("failed to empty the log file: %v", err)
	}

	return nil
}

// storedPasswordCheck holds what the sealed values of the Hosts answered when
// they were read with the encryption key in use. Each count is of Hosts: a Host
// is counted under every answer one of its values gave.
type storedPasswordCheck struct {
	decrypted          int
	notEncrypted       int
	markedNotOpened    int
	hostsThatDoNotOpen []uint
}

// checkStoredPasswords sorts the sealed values of every Host into ones that
// open with the key in use, ones that were stored before passwords were
// encrypted, and ones that do not open. A value that does not open is counted
// separately when it carries the marker that Encrypt writes, because only then
// is it certain that it was encrypted at all.
//
// The values are the password, the private key and the passphrase of the key,
// which are the three a Host row holds sealed with this key. A Host registered
// with a key and no password holds nothing in the first, and read alone it
// would leave an installation of such Hosts with nothing to check the key
// against, so a key file lost with it would go unnoticed while no tunnel of it
// could be built. An empty value is a Host that carries none and is passed
// over.
func checkStoredPasswords(hosts []models.Host, cipher *crypto.Cipher) storedPasswordCheck {
	var check storedPasswordCheck

	for _, host := range hosts {
		var opened, notEncrypted, notOpened, markedNotOpened bool

		for _, stored := range []string{host.Password, host.PrivateKey, host.KeyPassphrase} {
			if stored == "" {
				continue
			}

			_, err := cipher.Decrypt(stored)
			switch {
			case err == nil:
				opened = true
			case errors.Is(err, crypto.ErrNotEncrypted):
				notEncrypted = true
			default:
				notOpened = true
				if crypto.IsEncrypted(stored) {
					markedNotOpened = true
				}
			}
		}

		if opened {
			check.decrypted++
		}
		if notEncrypted {
			check.notEncrypted++
		}
		if notOpened {
			check.hostsThatDoNotOpen = append(check.hostsThatDoNotOpen, host.ID)
		}
		if markedNotOpened {
			check.markedNotOpened++
		}
	}

	return check
}

// keyIsWrong reports whether the key in use is not the one the stored values
// were sealed with. A process holds a single key, so a wrong one fails every
// Host at once, and one value that opens, whichever of the three it is, is
// proof that the key is the right one.
//
// Only a value carrying the marker proves the opposite. The marker holds a ':',
// which the base64 alphabet does not, so a marked value can be nothing but the
// output of Encrypt. A value that does not open and carries no marker is either
// the encrypted format from before the marker existed or a password stored
// before encryption that happens to be spelled in base64 characters, and a
// deployment upgraded from that time holds nothing but such passwords. Refusing
// to start over one of them would keep the API that sets a password again from
// ever coming up.
func (c storedPasswordCheck) keyIsWrong() bool {
	return c.markedNotOpened > 0 && c.decrypted == 0
}

// checkEncryptionKey stops the startup when the configured key file opens none
// of the stored passwords and private keys. Every tunnel needs a password or a
// key that opens, so keeping the process up with the wrong key would serve an
// API that looks healthy while no Host can be connected to.
//
// The way on that the refusal names is the key file and nothing served by this
// process, since the refusal keeps the API from coming up. Without that file
// the values cannot be read by anything, and what is left is a database file
// started afresh, with the Hosts registered once more or imported from an
// export, which is sealed with a password of its own and not with this key.
func checkEncryptionKey(db *gorm.DB, cipher *crypto.Cipher, logger *zap.Logger, keyFile string) {
	var hosts []models.Host

	err := db.Find(&hosts).Error
	if err != nil {
		// A read that fails says nothing about the key, and restoring the
		// tunnels reports the same failure, so the startup goes on.
		logger.Warn("failed to read the Hosts to check the encryption key against",
			logid.EncryptionKeyCheckHostsReadFailed.Field(),
			zap.Error(err))
		return
	}

	check := checkStoredPasswords(hosts, cipher)

	if check.keyIsWrong() {
		logger.Fatal("the configured key file opens none of the stored passwords and private keys, so it is "+
			"not the key they were encrypted with. Put the key file that they were stored with back in place. "+
			"If the key file setting was moved off that file, run this program once with -reset-settings: it "+
			"puts every setting back to its default, keys/tunnel-manager.key for the key file among them, and "+
			"leaves the Hosts as they are. Starting against another key is refused because no tunnel could be "+
			"built and none of them could be read. Without that key file nothing can read them again: move the "+
			"database file aside, start afresh and register the Hosts once more, or import an export of them",
			logid.EncryptionKeyOpensNoStoredPassword.Field(),
			zap.String("key_file", keyFile),
			zap.Int("hosts", len(hosts)),
			zap.Int("hosts_that_do_not_open", len(check.hostsThatDoNotOpen)),
			zap.Uints("host_ids_that_do_not_open", check.hostsThatDoNotOpen))
	}

	// Whatever the reason a value does not open, and whichever of the three it
	// is, the operator does the same thing about it, so it is one message and
	// not one per reason.
	if len(check.hostsThatDoNotOpen) > 0 {
		logger.Warn("the stored password or private key of these Hosts does not open with the encryption key in "+
			"use, so no tunnel is built for them. Set it again through the API. The stored value is left as it "+
			"is, because a value that does not open exists nowhere else and is gone once it is written over",
			logid.EncryptionStoredPasswordDoesNotOpen.Field(),
			zap.String("key_file", keyFile),
			zap.Int("hosts_that_do_not_open", len(check.hostsThatDoNotOpen)),
			zap.Uints("host_ids_that_do_not_open", check.hostsThatDoNotOpen),
			zap.Int("hosts_that_open", check.decrypted))
	}

	switch {
	case check.decrypted > 0:
		logger.Info("the encryption key opens the stored passwords and private keys",
			logid.EncryptionKeyOpensStoredPasswords.Field(),
			zap.String("key_file", keyFile),
			zap.Int("hosts_that_open", check.decrypted))
	case len(check.hostsThatDoNotOpen) == 0:
		logger.Info("no stored password or private key is encrypted, so there is nothing to check the "+
			"encryption key against",
			logid.EncryptionNoStoredPasswordEncrypted.Field(),
			zap.Int("hosts", len(hosts)))
	}
}

// ensureUser creates the single account on the first startup. The initial
// password is written to a file next to the database file and never to the
// log, which goes to the console as well as to the log file, so only the path is
// reported. The encryption key file is handled the same way.
func ensureUser(db *gorm.DB, logger *zap.Logger, passwordFile string) {
	created, err := auth.EnsureUser(db, passwordFile)
	if err != nil {
		// The startup stops here rather than going on with a warning. Nothing
		// can log in while the account is missing, so an API that came up would
		// answer nobody, and a directory that cannot be written to is a
		// deployment question the operator has to settle once: point -db at a
		// directory the process may write to, or give it that permission.
		logger.Fatal("failed to set up the account. The initial password is written next to the "+
			"database file, so the process has to be allowed to write to that directory",
			logid.AccountInitialSetupFailed.Field(),
			zap.Error(err),
			zap.String("initial_password_file", passwordFile))
	}

	if created {
		logger.Info("created the account with an initial password. Read the password from the file, log in "+
			"with it, and set a username and a password. The file is written with permission 0600 and holds "+
			"the only copy of the password",
			logid.AccountCreatedWithInitialPassword.Field(),
			zap.String("initial_password_file", passwordFile))
		return
	}

	// A file that is still there was written by an earlier startup, and on
	// Windows one written by an earlier release carries the DACL of its
	// directory. The password in it may still open the account, so it is
	// narrowed here rather than left until the account is set up.
	readers, err := auth.NarrowInitialPasswordFile(passwordFile)
	switch {
	case err != nil:
		logger.Warn("failed to narrow the initial password file to its owner, SYSTEM and Administrators, "+
			"so other accounts may be able to read it",
			logid.AccountInitialPasswordFileNarrowFailed.Field(),
			zap.String("initial_password_file", passwordFile),
			zap.Strings("readers", readers),
			zap.Error(err))
	case len(readers) > 0:
		logger.Warn("other accounts could read the initial password file, so it was narrowed to its owner, "+
			"SYSTEM and Administrators",
			logid.AccountInitialPasswordFileNarrowed.Field(),
			zap.String("initial_password_file", passwordFile),
			zap.Strings("readers", readers))
	}

	logger.Info("the account is already set up", logid.AccountAlreadySetUp.Field())
}

type CustomValidator struct {
	validator *validator.Validate
}

// proxyTrustSetter is the half of the authentication handler this file uses to
// pass the -trust-proxy-headers flag on. It is an interface of one method so
// that what the flag does can be held to in a test: the handler keeps the
// answer to itself, and a test that was handed the handler could only look at
// the cookies of a request to find out.
type proxyTrustSetter interface {
	TrustProxyHeaders(trust bool)
}

// applyProxyTrust puts the flag on the two places that read what is in front
// of this server: the address every request is named by, and the handler that
// decides the Secure flag of the cookies.
//
// The address rule is set either way, because echo left without one believes
// the leftmost X-Forwarded-For entry, which the client writes. The handler is
// called only for the flag that was given rather than passed false, so that
// off is the state it was built in: what is in front of this server is
// believed only where the operator said something is.
func applyProxyTrust(e *echo.Echo, setter proxyTrustSetter, trust bool) {
	e.IPExtractor = api.ClientAddress(trust)

	if !trust {
		return
	}

	setter.TrustProxyHeaders(true)
}

// indexHTML is the page the UI is drawn from. It is embedded here as well as
// in internal/web, which serves it, because the Content-Security-Policy below
// has to name the scripts written inside that page and there is no way to name
// an inline script but by the hash of its text.
//
// Reading the file rather than keeping the hashes as constants is what makes
// the policy follow the page: somebody editing the theme or the language block
// at the top of index.html changes what its hash is, and a policy holding the
// old one leaves a page that comes up blank with an error only the browser
// console shows.
//
//go:embed internal/web/static/index.html
var indexHTML []byte

// inlineScriptHashes is the CSP source list entry for every script written
// inside html, in the order they appear. A script that names a file with src
// is left out: it is fetched from this origin and 'self' already covers it.
//
// The hash is over the text between the tags exactly as it stands, whitespace
// and all, because that is what a browser hashes when it checks the policy.
func inlineScriptHashes(html []byte) []string {
	var hashes []string

	rest := html

	for {
		open := bytes.Index(rest, []byte("<script"))
		if open < 0 {
			break
		}

		rest = rest[open+len("<script"):]

		tagEnd := bytes.IndexByte(rest, '>')
		if tagEnd < 0 {
			break
		}

		attributes := rest[:tagEnd]
		body := rest[tagEnd+1:]

		end := bytes.Index(body, []byte("</script>"))
		if end < 0 {
			break
		}

		text := body[:end]
		rest = body[end+len("</script>"):]

		if bytes.Contains(attributes, []byte("src")) {
			continue
		}

		sum := sha256.Sum256(text)
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}

	return hashes
}

// contentSecurityPolicy is what every answer carries. It is built from the
// page rather than written out, because of the inline scripts: see indexHTML.
//
// The default is 'none' and every kind of load the UI actually makes is listed
// from there, so a kind nobody thought of is refused rather than allowed. What
// the UI loads was read off the files it is made of: style.css is the one
// stylesheet and holds no url() and no @import, screens.js and app.js are
// fetched from this origin, the catalogs and /api/** are fetched with
// window.fetch from this origin, and the only images are the page icons under
// /ui/icons/ and the one at /favicon.ico; there is no font, frame, worker or
// plugin anywhere in them.
//
// img-src is listed for those icons, which the pages name in their links and a
// browser also asks for at /favicon.ico on its own.
//
// frame-ancestors says what X-Frame-Options says. Both are sent: the header is
// what an older browser reads and the directive is what a current one reads,
// and a current one ignores the header where the directive is present.
func contentSecurityPolicy(html []byte) string {
	scripts := append([]string{"'self'"}, inlineScriptHashes(html)...)

	return strings.Join([]string{
		"default-src 'none'",
		"script-src " + strings.Join(scripts, " "),
		"style-src 'self'",
		"img-src 'self'",
		"connect-src 'self'",
		"base-uri 'none'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

// apiDocsContentSecurityPolicy is what the documentation page carries instead.
// It is built here beside the policy above so that the two are read together,
// and it is put on by the route that serves that page and by nothing else: the
// screens of this product keep the policy above, and what is widened below is
// widened for /ui/api-docs/ alone.
//
// Swagger UI is somebody else's code and does not come up under the policy the
// screens run under. Each difference is a thing it does, read off the files it
// is made of and confirmed by opening the page in a browser with the console
// watched.
//
//   - script-src is 'self' and nothing else. The page names its two scripts as
//     files rather than writing either of them inside itself, so there is no
//     hash to list and no reason for 'unsafe-inline' to appear here, which is
//     the one entry that would let anything at all run on this origin.
//   - style-src has to carry 'unsafe-inline'. The bundle writes style elements
//     into the document while it runs, and there is no hash that covers what a
//     script writes after the page has loaded, so a policy that omits this
//     leaves the documentation unreadable rather than unsafe.
//   - img-src has to carry data:, because the icons of Swagger UI are written
//     into swagger-ui.css as data URLs rather than fetched as files.
//   - connect-src is 'self' and no more. That is what "Try it out" calls, and
//     it reaches this server and nowhere else.
//
// Nothing in the list reaches off this origin. That is the point of serving
// the files out of the binary, and the test over this policy holds it to it.
const apiDocsContentSecurityPolicy = "default-src 'none'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'"

// caIssuedCertificate reports whether the certificate being served was signed
// by somebody other than itself, which is to say that the operator registered
// one rather than letting this installation make its own.
//
// The subject and the issuer are compared as they were encoded, which is what
// a client building a chain compares, and it is the same test the Settings
// screen shows a certificate as self-signed by (internal/api, viewOf).
//
// Everything it cannot answer is answered with false. This decides whether a
// browser is told to refuse plaintext for the next month, and the one thing
// that must not happen is that being turned on for an installation serving a
// certificate no client trusts.
func caIssuedCertificate(keyPair *tls.Certificate) bool {
	if keyPair == nil {
		return false
	}

	leaf := keyPair.Leaf

	if leaf == nil {
		if len(keyPair.Certificate) == 0 {
			return false
		}

		parsed, err := x509.ParseCertificate(keyPair.Certificate[0])
		if err != nil {
			return false
		}

		leaf = parsed
	}

	return !bytes.Equal(leaf.RawSubject, leaf.RawIssuer)
}

// securityHeaders puts the headers on every answer this server writes, the API
// and the UI alike. servedCertificate is read per request rather than once,
// because the certificate is replaced while the process runs: an operator who
// registers a real one on the Settings screen gets the header from the next
// request, and one who goes back to a self-signed one stops getting it.
//
// Strict-Transport-Security is the only one that is conditional, and it is
// held to two things at once. The request has to have arrived over TLS, and
// the certificate being served has to be one somebody else signed. A
// self-signed certificate is what a fresh installation serves, and a browser
// that was told to stay on HTTPS refuses to let anybody past the warning such
// a certificate raises, with no way back from the screens themselves. The
// header is not sent over plaintext either way, which is what a client would
// ignore, so nothing is said where nothing can be meant.
func securityHeaders(policy string, servedCertificate func() *tls.Certificate) echo.MiddlewareFunc {
	hsts := fmt.Sprintf("max-age=%d", hstsMaxAgeSeconds)

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			header := c.Response().Header()

			header.Set(echo.HeaderXFrameOptions, "DENY")
			header.Set(echo.HeaderXContentTypeOptions, "nosniff")
			header.Set(echo.HeaderContentSecurityPolicy, policy)

			if c.IsTLS() && caIssuedCertificate(servedCertificate()) {
				header.Set(echo.HeaderStrictTransportSecurity, hsts)
			}

			return next(c)
		}
	}
}

// isImportRoute is the one place that says which routes carry a body of their
// own size. It reads the registered path and not the one that was asked for,
// so a request that spells the path some other way is measured against the
// general limit.
func isImportRoute(c *echo.Context) bool {
	switch c.Path() {
	case apiPrefix + importTunnelsPath, apiPrefix + importSettingsPath:
		return true
	}

	return false
}

// importBodyLimitMiddleware is what the two import routes are registered with.
func importBodyLimitMiddleware() echo.MiddlewareFunc {
	return bodyLimit(importBodyLimit, nil)
}

// bodyLimit refuses a request body longer than limit with 413. A body that says
// how long it is in Content-Length is refused on that number before anything
// is read; one that does not, which is a chunked request, is cut off by
// http.MaxBytesReader when the handler reads past the limit.
//
// echo's own BodyLimit is not used, because its reader does not stop. Once past
// the limit it goes on reading the body and hands every read back as bytes and
// the 413 together. io.ReadAll stops at the error, but the JSON decoder behind
// c.Bind keeps the bytes and drops the error that came with them, so a chunked
// body of any size was bound in full. http.MaxBytesReader hands back what is
// left up to the limit and from then on nothing but the error, so every reader
// sees it.
//
// A handler that returns the read error as it is gets 413 here, the answer the
// Content-Length check gives. The handlers in internal/api that write their own
// refusal for a body they could not read do the same there.
func bodyLimit(limit int64, skipper middleware.Skipper) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if skipper != nil && skipper(c) {
				return next(c)
			}

			request := c.Request()

			if request.ContentLength > limit {
				return echo.ErrStatusRequestEntityTooLarge
			}

			if request.Body != nil {
				request.Body = http.MaxBytesReader(c.Response(), request.Body, limit)
			}

			err := next(c)

			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				return echo.ErrStatusRequestEntityTooLarge
			}

			return err
		}
	}
}

// newAPIServer is the one http.Server the API and the UI are served by, in the
// clear and over TLS alike, with the deadlines a bare http.Server would run
// without. It is built here rather than in main so that the test of the
// deadlines reads the server main starts.
//
// Errors the server itself runs into, a TLS handshake that failed among them,
// are written to the standard output under the "echo: " prefix, which is where
// and how they were written while echo held the server.
func newAPIServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: apiReadHeaderTimeout,
		ReadTimeout:       apiReadTimeout,
		IdleTimeout:       apiIdleTimeout,
		ErrorLog:          log.New(os.Stdout, "echo: ", 0),
	}
}

// harden is everything this file does to the HTTP server that is not a route:
// the body limits and the headers. It is one function so that a test serves
// through the same wiring main does rather than through a copy of it that has
// drifted.
//
// The headers go on before the body limit and not after it. Everything put on
// the response before the handler runs is carried by whatever answer leaves,
// the ones no handler wrote included: the 413 the limit below refuses an
// oversized body with, and the 304 the UI answers a fresh browser cache with,
// both go out through the same response and both carry the headers.
func harden(e *echo.Echo, servedCertificate func() *tls.Certificate) {
	e.Use(securityHeaders(contentSecurityPolicy(indexHTML), servedCertificate))
	e.Use(bodyLimit(generalBodyLimit, isImportRoute))
}

func (cv *CustomValidator) Validate(i interface{}) error {
	cv.validator.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name, _, _ := strings.Cut(fld.Tag.Get("json"), ",")
		if name == "-" || name == "" {
			return fld.Name
		}
		return name
	})
	return cv.validator.Struct(i)
}

// storedPathRepair is what repairStoredPaths did, held until the log file is
// open: the path settings it put back and the write that failed.
type storedPathRepair struct {
	changes []settings.Change
	err     error
}

// repairStoredPaths puts a stored log file or encryption key file that names a
// place outside the installation directory, a file the installation keeps
// something else in, or on Windows a name Windows opens as another file, back
// to its default, and hands back what it replaced. It
// runs before the settings are read, because the read is what would otherwise
// refuse such a row, and before the logger is opened, which is what would
// write into the key or the database.
//
// It says nothing itself, for the reason repairSocksBindScopes says nothing:
// the logger writes to the console alone until the settings are read, and a
// setting that was replaced is something the operator looks for on the Logs
// screen and in the log file. The log file may be one of the settings put
// back, and the lines then go into the file it was put back to, since that is
// the one the logger opens.
//
// A write that fails is handed back and left there. The read that follows holds
// the row against the same rules and stops the startup naming -reset-settings,
// which is the advice this could only repeat.
func repairStoredPaths(db *gorm.DB, databaseFile string) storedPathRepair {
	changes, err := settings.RepairPaths(db, databaseFile)

	return storedPathRepair{changes: changes, err: err}
}

// log writes what the repair did. Every line is a warning and not an error:
// the process goes on, and it goes on with the path the rule allows rather than
// the one that was stored. What is gone is what the operator wrote, so the line
// carries both halves of it.
func (r storedPathRepair) log(logger *zap.Logger) {
	if r.err != nil {
		logger.Warn("failed to put a stored path setting back to its default",
			logid.SettingsStoreFailed.Field(),
			zap.Error(r.err))

		return
	}

	for _, change := range r.changes {
		logger.Warn("a stored path setting names a place outside the directory the database file "+
			"is in, a file this installation keeps something else in, or a name Windows opens as "+
			"another file, which is no longer allowed, and was put back to its default",
			logid.SettingsSettingPutBackToDefault.Field(),
			zap.String("setting", change.Name),
			zap.String("from", change.From),
			zap.String("to", change.To))
	}
}

// storedIntervalRepair is what repairStoredIntervals did, held until the log
// file is open: the interval settings it lowered and the write that failed.
type storedIntervalRepair struct {
	changes []settings.Change
	err     error
}

// repairStoredIntervals lowers a stored monitoring or reconcile interval above
// the hour the settings hold them to, and hands back what it lowered. It runs
// before the settings are read for the reason repairStoredPaths does: the read
// refuses such a row, and the row is one an earlier version stored and started
// on. It says nothing itself for that same reason as well.
//
// A write that fails is handed back and left there, and the read that follows
// stops the startup naming -reset-settings.
func repairStoredIntervals(db *gorm.DB) storedIntervalRepair {
	changes, err := settings.RepairIntervals(db)

	return storedIntervalRepair{changes: changes, err: err}
}

// log writes what the repair did. Every line is a warning, carrying the value
// that was stored as well as the one the process goes on with, since the
// stored one is gone after this.
func (r storedIntervalRepair) log(logger *zap.Logger) {
	if r.err != nil {
		logger.Warn("failed to lower a stored interval setting to its ceiling",
			logid.SettingsStoreFailed.Field(),
			zap.Error(r.err))

		return
	}

	for _, change := range r.changes {
		logger.Warn("a stored interval setting is longer than the hour it is now held to, "+
			"and was lowered to the hour",
			logid.SettingsSettingLoweredToCeiling.Field(),
			zap.String("setting", change.Name),
			zap.String("from", change.From),
			zap.String("to", change.To))
	}
}

// storedLogLimitRepair is what repairStoredLogLimits did, held until the log
// file is open: the log settings it lowered and the write that failed.
type storedLogLimitRepair struct {
	changes []settings.Change
	err     error
}

// repairStoredLogLimits lowers a stored log size or log age above its ceiling
// to it, and hands back what it lowered. It runs before the settings are read
// for the reason repairStoredIntervals does, and above the logger as well: the
// logger is built from these two numbers, and built from one past its ceiling
// it removes every rotated log file or writes no line at all. It says nothing
// itself for the reason repairStoredPaths gives.
//
// A write that fails is handed back and left there, and the read that follows
// stops the startup naming -reset-settings.
func repairStoredLogLimits(db *gorm.DB) storedLogLimitRepair {
	changes, err := settings.RepairLogLimits(db)

	return storedLogLimitRepair{changes: changes, err: err}
}

// log writes what the repair did, in the shape storedIntervalRepair writes it.
func (r storedLogLimitRepair) log(logger *zap.Logger) {
	if r.err != nil {
		logger.Warn("failed to lower a stored log setting to its ceiling",
			logid.SettingsStoreFailed.Field(),
			zap.Error(r.err))

		return
	}

	for _, change := range r.changes {
		logger.Warn("a stored log setting is above the ceiling it is now held to, "+
			"and was lowered to the ceiling",
			logid.SettingsLogLimitLoweredToCeiling.Field(),
			zap.String("setting", change.Name),
			zap.String("from", change.From),
			zap.String("to", change.To))
	}
}

// socksScopeRepair is what repairSocksBindScopes found, held until the log
// file is open: the Hosts whose proxy it gave loopback, the Hosts whose proxy
// it left running on the wildcard without a scope, and the write that failed.
type socksScopeRepair struct {
	narrowed []models.Host
	open     []models.Host
	err      error
}

// repairSocksBindScopes writes loopback into the scope of every SOCKS5 proxy
// that has none and does not run, and hands back what it found. It runs before
// the tunnel manager starts the proxies, so that what they open on is what the
// screen shows. A write that fails is handed back as well, and the startup goes
// on, since the proxies that run are read the way they were.
//
// It says nothing itself. It runs before the settings are read, where the
// logger writes to the console alone, and a proxy left open is something the
// operator has to find on the Logs screen and in the log file, so the lines are
// written by log once the logger the settings describe is in place.
func repairSocksBindScopes(db *gorm.DB) socksScopeRepair {
	narrowed, open, err := database.RepairSocksBindScopes(db)

	return socksScopeRepair{narrowed: narrowed, open: open, err: err}
}

// log writes what the repair found. A narrowed proxy is an info line: it opens
// nothing now, and what changed is where it will open once it is switched on.
// A proxy left open is a warning, written on every startup until somebody picks
// a scope for it: it asks for no password and is open to every machine that
// reaches this one, and nobody chose that for it.
func (r socksScopeRepair) log(logger *zap.Logger) {
	if r.err != nil {
		logger.Warn("failed to store the SOCKS5 proxies that have no scope on loopback",
			logid.DatabaseSocksScopeRepairFailed.Field(),
			zap.Error(r.err))
	}

	for _, host := range r.narrowed {
		logger.Info("the SOCKS5 proxy of a Host had no scope and was not running, "+
			"and was given loopback, which is where it opens once it is switched on",
			logid.DatabaseSocksScopeNarrowed.Field(),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Int("host_port", host.Port))
	}

	for _, host := range r.open {
		logger.Warn("the SOCKS5 proxy of a Host has no scope and runs on every address of this machine "+
			"without a password, as it did before the scope was stored; choose a scope for it on the Hosts screen",
			logid.DatabaseSocksScopeLeftOpen.Field(),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Int("host_port", host.Port),
			zap.Int("socks_port", host.SocksPort))
	}
}

// resetStoredSettings puts every stored setting back to its default and ends
// the process. It is the way out of a stored set that keeps the process from
// starting: the settings are changed on a screen this binary serves, and a
// setting that stops the startup leaves no screen to change it on. It exits
// rather than going on, because the process read nothing yet and going on would
// serve settings that were replaced a moment ago.
func resetStoredSettings(db *gorm.DB, logger *zap.Logger) {
	before, after, err := settings.Reset(db)
	if err != nil {
		logger.Fatal("failed to put the settings back to their defaults", logid.SettingsResetFailed.Field(), zap.Error(err))
	}

	changes := settings.Diff(before, after)

	if len(changes) == 0 {
		logger.Info("every setting was already at its default, so nothing was changed",
			logid.SettingsAlreadyAtDefault.Field())
	}

	for _, change := range changes {
		if before == nil {
			logger.Info("stored a setting that the database did not hold yet",
				logid.SettingsMissingSettingStored.Field(),
				zap.String("setting", change.Name),
				zap.String("to", change.To))
			continue
		}

		logger.Info("put a setting back to its default",
			logid.SettingsSettingPutBackToDefault.Field(),
			zap.String("setting", change.Name),
			zap.String("from", change.From),
			zap.String("to", change.To))
	}

	settings.WarnForwardsOnAPIPort(db, logger, after.APIPort)

	// os.Exit runs no deferred call, so what was logged is flushed here.
	_ = logger.Sync()
	os.Exit(0)
}

// databaseFileName is what the database file is called under the directory the
// platform keeps user data in.
const databaseFileName = "tunnel-manager.db"

// defaultDatabasePath returns the file to use when -db does not name one. It is
// worked out from os.UserConfigDir rather than from the working directory,
// which differs between running from the repository, from the container and
// from systemd, and would put a fresh empty database wherever the process
// happened to be started.
//
// A missing HOME is reported rather than worked around. Inventing a location
// would let one startup build a database in one place and the next one build
// another somewhere else, and the Hosts that were registered would look gone.
func defaultDatabasePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no default location for the database file is available: %w. "+
			"Give -db an absolute path", err)
	}

	return filepath.Join(dir, "tunnel-manager", databaseFileName), nil
}

// installationPaths answers the database file this process runs on and the
// directory of the installation, both as absolute paths.
//
// Everything this installation owns sits beside the database file, so the
// directory holding it is what a stored relative path is read against, and it
// is also the directory the Settings screen names for those paths. A -db named
// relative to the working directory would put "." or "data" on that screen,
// which says nothing to somebody looking at it from a browser, and on Windows a
// directory without a drive is not one the screen can tell is on Windows. So the
// path is read against the working directory once, here, and the startup, the
// screen and every file named from the directory take the same answer. Nothing
// changes the working directory while the process runs, so the absolute path
// opens the very files the relative one would.
func installationPaths(databaseNamed string) (databaseFile string, installDir string, err error) {
	databaseFile, err = filepath.Abs(databaseNamed)
	if err != nil {
		return "", "", fmt.Errorf("failed to read %s against the working directory: %w", databaseNamed, err)
	}

	return databaseFile, filepath.Dir(databaseFile), nil
}

// installation is what the installation flags were given, gathered so that
// the checks between them are made in one place.
//
// binNamed and databaseNamed are carried beside the values because "left out"
// and "given" are different answers here and an empty string cannot tell them
// apart. -db is filled in from defaultDatabasePath for a server that is
// starting, and an install that took that value would register the service with
// the database of whoever happened to run the install instead of the one the
// install lays down.
type installation struct {
	install       bool
	uninstall     bool
	bin           string
	binNamed      bool
	database      string
	databaseNamed bool
	purge         bool
	assumeYes     bool
	// fromUpdate is an -install this service started, from the Update screen
	// or from the loop that installs on its own. See fromUpdateFlag.
	fromUpdate bool
}

// fromUpdateFlag is the flag installCommand starts -install with, which is what
// tells an install this service asked for from one somebody typed.
//
// The two take a release that cannot be checked differently. Typed, the install
// puts the running executable in place instead, which is what a first install
// on a machine that cannot reach GitHub needs. Started by an update, the same
// fallback is the version this service already runs: the service is stopped,
// the same file is copied over itself and started again, the newer release is
// still there to be found, and the loop that installs on its own finds it one
// interval into the process the restart started and does the same again, once
// every interval. So an update installs the release or nothing.
//
// It is left out of the usage. Its name says who started the install, and that
// is the service; an operator has no use for it.
const fromUpdateFlag = "from-update"

// installationAsked reads the installation flags off the command line.
//
// flag.Visit walks the flags that were given rather than all of them, which is
// the only way to tell a -db that was left out from one that was named.
func installationAsked(install bool, uninstall bool, bin string, database string, purge bool,
	assumeYes bool, fromUpdate bool) installation {
	asked := installation{
		install:    install,
		uninstall:  uninstall,
		bin:        bin,
		database:   database,
		purge:      purge,
		assumeYes:  assumeYes,
		fromUpdate: fromUpdate,
	}

	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "bin":
			asked.binNamed = true
		case "db":
			asked.databaseNamed = true
		}
	})

	return asked
}

// asked says this command line is an installation command and not a server that
// is starting.
//
// -bin and -purge count, although neither does anything on its own. They are
// refused below rather than ignored: a run that took them for a server start
// would go on serving while the operator waited for an install, and a -purge
// that was quietly dropped would leave somebody believing their data was gone.
func (a installation) asked() bool {
	return a.install || a.uninstall || a.binNamed || a.purge || a.assumeYes || a.fromUpdate
}

// check reports the combinations that are refused, so that they are refused
// before anything is stopped, written or removed.
func (a installation) check() error {
	if a.install && a.uninstall {
		return errors.New("-install and -uninstall ask for opposite things. Give one of them")
	}

	if a.binNamed && !a.install && !a.uninstall {
		return errors.New("-bin names where the executable of an installation is. " +
			"It goes with -install or with -uninstall")
	}

	if a.purge && !a.uninstall {
		return errors.New("-purge removes the data of an installation that is being taken away. " +
			"It goes with -uninstall")
	}

	if a.assumeYes && !a.uninstall {
		return errors.New("-y answers the question -uninstall asks before it removes anything. " +
			"It goes with -uninstall")
	}

	if a.fromUpdate && !a.install {
		return errors.New("-" + fromUpdateFlag + " is how this service starts an -install of an update. " +
			"It goes with -install")
	}

	return nil
}

// runInstallation carries out -install or -uninstall and reports the status the
// process ends with.
//
// The reports of what was done are written by the install package itself, whole
// and at the end, so nothing here writes one. What is left for this is the
// refusals and the failures, which go to the error output beside the usage the
// flag package writes there.
func runInstallation(asked installation, in io.Reader, out io.Writer) int {
	err := asked.check()
	if err != nil {
		fmt.Fprintf(flag.CommandLine.Output(), "%v\n\n", err)
		flag.Usage()

		return 1
	}

	if asked.install {
		err = asked.runInstall(out)
	} else {
		err = asked.runUninstall(in, out)
	}

	if err != nil {
		fmt.Fprintf(flag.CommandLine.Output(), "%v\n", err)

		return 1
	}

	return 0
}

// runInstall puts this program in place as a service of this system.
//
// The privilege is checked here as well as inside the install, so that an
// operator who cannot install anything is told so before a release is
// downloaded for an install that is going to be refused.
func (a installation) runInstall(out io.Writer) error {
	plan := a.plan()

	// Whether the service manager can be handed the paths, and who may replace
	// the executable, are asked here as well, for the same reason: they are
	// answered before the lock, the download and the stop, so that an update
	// refused over them leaves the service running and says why on the Update
	// screen. They are asked of plan, which is where the executable is put. Who
	// owns the files of the installation is asked at the same point, since the
	// service this install starts would refuse to start over them.
	err := checkPrivilege()
	if err == nil {
		err = install.CheckPlan(plan)
	}

	if err == nil {
		err = install.CheckExecutableDir(plan)
	}

	if err == nil {
		err = checkInstallOwners(plan)
	}

	if err != nil {
		if a.fromUpdate {
			leaveInstallProblem(plan.DataDir, err, out)
		}

		return err
	}

	return installRelease(plan, installSteps{fetch: install.Fetch, put: install.Install}, a.fromUpdate, out)
}

// checkInstallOwners refuses an install over files of the installation that an
// account the startup does not trust owns (crypto.CheckOwner), which on Windows
// is a data directory, a key or a database somebody made before the install.
//
// What is asked about is what an install can name without opening the
// database: the data directory, the database with the files SQLite keeps beside
// it, and the key and the log at their default places with the directories
// they are in. A key or a log the stored settings put somewhere else in the
// data directory is asked about by the service when it starts.
func checkInstallOwners(plan install.Plan) error {
	installDir := filepath.Dir(plan.DatabaseFile)
	defaults := settings.Defaults()
	keyFile := resolveInstallPath(installDir, defaults.SecurityKeyFile)
	logFile := resolveInstallPath(installDir, defaults.LoggingFilePath)

	paths := []string{plan.DataDir}
	paths = append(paths, database.Files(plan.DatabaseFile)...)
	paths = append(paths, filepath.Dir(keyFile), keyFile, filepath.Dir(logFile), logFile)

	for _, path := range paths {
		err := crypto.CheckOwner(path)
		if err != nil {
			return fmt.Errorf("nothing was stopped or replaced: %w", err)
		}
	}

	return nil
}

// checkPrivilege is install.CheckPrivilege, held in a variable so that a test
// follows runInstall past it to the refusals after it. The test is not root and
// cannot become root.
var checkPrivilege = install.CheckPrivilege

// plan is where -install puts things: the defaults, with what the command line
// named in their place.
//
// Only what was actually named is taken. A named -db takes the data directory
// with it, which is WithDatabase's to work out: this process reads the key, the
// log and the initial password file against the directory the database is in,
// and an uninstall works that directory out of the registered -db the same
// way, so a data directory left at the default would be a directory the install
// made and nothing ever wrote to.
func (a installation) plan() install.Plan {
	plan := install.Defaults()

	if a.binNamed {
		plan.ExecutablePath = a.bin
	}

	if a.databaseNamed {
		plan = plan.WithDatabase(a.database)
	}

	return plan
}

// installSteps are the two steps of an install that reach off this machine or
// change it: the download of the release and putting it in place. They are
// handed to installRelease so that a test follows it in the order runInstall
// takes it, without a download and without a service manager.
//
// fetch is handed the version of this process, which a release has to be at
// least to be taken (install.Fetch).
type installSteps struct {
	fetch func(ctx context.Context, dir string, running string) (*install.Fetched, error)
	put   func(plan install.Plan, executable string, source string, out io.Writer) (install.Outcome, error)
}

// installRelease is runInstall once the privilege has been checked and the plan
// worked out: the lock, the download and the install. fromUpdate is an install
// this service started, which takes a release or nothing; see fromUpdateFlag.
//
// An update that fails leaves its error where the service that started it reads
// it (leaveInstallProblem), and it does so before the lock is let go. On systemd
// the lock going is how the service learns the install is over, and a reason
// written after it would be looked for a moment before it was there.
func installRelease(plan install.Plan, steps installSteps, fromUpdate bool, out io.Writer) (err error) {
	// One install of an installation runs at a time. A press on the Update
	// screen, the loop that installs on its own and an operator at a terminal
	// can each start one, and two that overlap would each stop the service and
	// copy over the other. The lock is taken before the download, so that the
	// second is refused before it has done anything at all.
	//
	// What the release is told is whether the install went through. Anything
	// else, a refusal or a failed download among them, takes away the data
	// directory the lock made, so that a refusal leaves nothing behind.
	unlock, err := install.LockInstall(plan.DataDir)
	if err != nil {
		if fromUpdate {
			leaveInstallProblem(plan.DataDir, err, out)
		}

		return err
	}

	// A reason left by an update before this install is read by the service
	// this install starts, which would show it as the last install's. An
	// install typed at a terminal is the last one as much as an update is, so
	// it goes whoever started this one.
	removeErr := os.Remove(installProblemPath(plan.DataDir))
	if removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
		fmt.Fprintf(out, "failed to remove %s, the reason an update before this install left for the "+
			"Update screen, which will show it until the next update: %v\n",
			installProblemPath(plan.DataDir), removeErr)
	}

	installed := false

	defer func() {
		if fromUpdate && err != nil {
			leaveInstallProblem(plan.DataDir, err, out)
		}

		unlock(installed)
	}()

	dir, err := os.MkdirTemp("", "tunnel-manager-install-")
	if err != nil {
		return fmt.Errorf("failed to make a directory to download the release into: %w", err)
	}

	defer func() {
		_ = os.RemoveAll(dir)
	}()

	fetched, err := steps.fetch(context.Background(), dir, version)
	if err != nil {
		return err
	}

	defer fetched.Close()

	// The refusal comes before put, which is the step that stops the service,
	// so an update that ends here leaves the service running as it was.
	if fromUpdate && fetched.Source == install.SourceRunning {
		return fmt.Errorf("the update was not installed and nothing was stopped or replaced: "+
			"the release was not used (%s), and an update installs a release or nothing", fetched.Why)
	}

	_, err = steps.put(plan, fetched.Path, installSource(fetched), out)
	installed = err == nil

	return err
}

// leaveInstallProblem writes why an install this service started failed into
// installProblemPath, for the service to read once the install is over and show
// on the Update screen. Where the install failed after it had stopped the
// service, the process that reads it is the one the install started again
// (answerInstallProblemLeft).
//
// The report of the install says the same and more, but it is in the journal or
// in a file beside the log, and the screen that started the install reads
// neither. Without this, all the screen had to go on was a version that did not
// change, three minutes later.
//
// A reason that cannot be written is said in the report, which is the one place
// left to say it. The install has failed either way, and that is the error it
// ends with.
func leaveInstallProblem(dataDir string, problem error, out io.Writer) {
	path := installProblemPath(dataDir)

	// On Windows the file is made with the DACL of the owner, SYSTEM and
	// Administrators first, as the report beside it is. On Unix this does
	// nothing.
	err := crypto.ReservePrivateFile(path)
	if err == nil {
		err = os.WriteFile(path, []byte(problem.Error()), installReportMode)
	}

	if err != nil {
		fmt.Fprintf(out, "failed to leave the reason the install failed for the Update screen in %s: %v\n",
			path, err)
	}
}

// runUninstall takes the service of this system away.
//
// -bin and -db are passed only when they were named. The registration is what
// says where this installation is, and what the two flags are for is the
// machine whose registration is already gone; a path this process worked out
// for itself would be a guess reported as if the removal had found it.
func (a installation) runUninstall(in io.Reader, out io.Writer) error {
	err := install.CheckPrivilege()
	if err != nil {
		return err
	}

	removal := install.Removal{Purge: a.purge, AssumeYes: a.assumeYes}

	if a.binNamed {
		removal.ExecutablePath = a.bin
	}

	if a.databaseNamed {
		removal.DatabaseFile = a.database
	}

	_, err = install.Uninstall(removal, in, out)

	return err
}

// installSource is the line the install report says the executable came from.
//
// Which of the two sources was used is the part of an install that cannot be
// seen afterwards from the machine: the file is in place either way, and an
// operator who believes they installed the release when the download failed
// would look for a fix in it that is not there.
func installSource(fetched *install.Fetched) string {
	if fetched.Source == install.SourceRunning {
		text := "this running process, " + fetched.Path

		if fetched.Why != "" {
			text += " (the release was not used: " + fetched.Why + ")"
		}

		return text
	}

	// A release that reaches here was checked against the SHA256SUMS of the
	// release, and that file against the signature the release key made over
	// it. Fetch leaves on the fallback above whenever there was nothing to check
	// the download against - a release without that file, without its
	// signature, or without an entry for this one in it - and stops with an
	// error when either does not match, so a binary that came from a release is
	// one whose signature and checksum matched.
	//
	// The development build is the exception, and the one place it is said for
	// the install is here: this process has no log, and the report is what an
	// operator or the journal keeps of it.
	if !fetched.Verified {
		return "the " + fetched.Tag + " release, checksum verified, signature not checked (a development build)"
	}

	return "the " + fetched.Tag + " release, signature and checksum verified"
}

// commandLineExitCode is what the process ends with when its command line could
// not be read. It is the status the flag package ends with on a flag it does
// not know, so that both kinds of a mistyped command line end alike. It is not
// uninstalledExitStatus of the install package, which systemd is told to leave
// the service down after, and not the 1 of a command that was read and failed.
const commandLineExitCode = 2

// checkLeftoverArguments refuses a command line with arguments left over after
// the flags. This program takes none.
//
// The flag package stops at the first word that is neither a flag nor the value
// of one and leaves the rest unread. A boolean flag never takes the next word
// as its value, so "-purge false" is -purge turned on and a word left over, and
// "install" without its dash is a command line with no flag at all. Going on
// would remove the data somebody asked to keep, or start the server for
// somebody who asked for an install.
func checkLeftoverArguments(leftover []string) error {
	if len(leftover) == 0 {
		return nil
	}

	quoted := make([]string, 0, len(leftover))
	for _, argument := range leftover {
		quoted = append(quoted, fmt.Sprintf("%q", argument))
	}

	return fmt.Errorf("the command line was read up to %s, which is neither a flag nor the value of one, "+
		"so nothing was done. Not read: %s\n"+
		"A flag starts with a dash: -install, not install. A flag that turns something on or off takes "+
		"its value after an equals sign: -purge=false, not -purge false",
		quoted[0], strings.Join(quoted, " "))
}

// usage is what -help prints and what an unknown flag prints. It says where the
// settings are because this text is the only place left that can: there is no
// configuration file any more, and somebody who goes looking for one has
// nothing else to read.
func usage() {
	out := flag.CommandLine.Output()

	fmt.Fprintf(out, "tunnel-manager keeps SSH tunnels to the registered hosts up and serves the API "+
		"and the web UI that manage them.\n\n")
	fmt.Fprintf(out, "Usage: %s [flags]\n\n", filepath.Base(os.Args[0]))
	fmt.Fprintf(out, "Flags:\n")

	printShownFlags(out)

	fmt.Fprintf(out, "\nThere is no configuration file. The database file is the whole of this "+
		"installation:\nevery other setting is kept in it and is changed on the Settings screen "+
		"of the web UI.\n")
	fmt.Fprintf(out, "\nRun with -install to have this system start and keep this program running, "+
		"and with\n-uninstall to take that away again.\n")
}

// printShownFlags is flag.PrintDefaults without fromUpdateFlag.
//
// The flags are copied onto a set of their own and printed from there, because
// the flag package prints every flag of a set and has no way to leave one out.
// The default is copied as it was registered: a copy made from the value would
// print what this command line set it to, which is not a default.
func printShownFlags(out io.Writer) {
	shown := flag.NewFlagSet(flag.CommandLine.Name(), flag.ContinueOnError)
	shown.SetOutput(out)

	flag.VisitAll(func(f *flag.Flag) {
		if f.Name == fromUpdateFlag {
			return
		}

		shown.Var(f.Value, f.Name, f.Usage)
		shown.Lookup(f.Name).DefValue = f.DefValue
	})

	shown.PrintDefaults()
}

// serviceStopped is closed when the service control manager asks this process
// to stop. It is the sibling of the signal channel and is read by the same
// select, so the shutdown a stop runs is the one a signal runs.
//
// It is out here rather than inside the run because its two ends are apart: the
// function that closes it is handed to the service manager before the run is
// started, and what waits on it is inside the run. The close is guarded the way
// the uninstall and the restart ones are, since the service manager may ask a
// second time while the first shutdown is on its way down.
var serviceStopped = make(chan struct{})

var serviceStopOnce sync.Once

// endOnServiceStop is what the service manager's stop runs.
//
// It returns as soon as the channel is closed. The loop that answers the
// service manager is held up for exactly as long as this takes, and a service
// that stops answering is one the manager kills, so the shutdown itself is left
// to the run this wakes.
func endOnServiceStop() {
	serviceStopOnce.Do(func() {
		close(serviceStopped)
	})
}

// gcPercent and gcMemoryLimit are what the garbage collector runs with when
// GOGC is not given.
//
// What a forwarded connection carries goes through x/crypto/ssh, which takes a
// buffer of its own for every packet it reads, so a transfer leaves garbage at
// the rate it moves bytes while what stays live is a few megabytes. At the
// default of 100 the collector then runs every few megabytes moved, and on a
// loopback transfer it was a fifth of the CPU the receiving side took. At 200
// that CPU came down by about a sixth for a few megabytes more at the peak.
// 400 took off a quarter, but with a thousand idle connections held open the
// process kept three times the memory, for no more bytes moved.
//
// The limit is there because 200 lets the heap grow to three times what is
// live, and what is live grows with the connections held open. It has to sit
// well above anything live: the collector runs at once whenever the heap
// reaches the limit, so a live heap close to it keeps the collector running
// all the time, which on a loopback transfer cost thirty times the CPU. An idle
// connection keeps about 80 kilobytes live, so a gigabyte is three times the
// live heap of some four thousand of them, and the live heap of more than
// ten thousand.
const (
	gcPercent     = 200
	gcMemoryLimit = 1 << 30
)

// tuneGC sets the garbage collector to gcPercent and gcMemoryLimit, leaving
// what the environment of the process gives it as it is. A GOGC that is given
// leaves both alone, since the limit is there for the percent set here. A
// GOMEMLIMIT that is given is kept under gcPercent, which only ever runs the
// collector less often than the default under the same limit.
func tuneGC() {
	percent, limit := gcTuning(os.Getenv)
	if percent > 0 {
		debug.SetGCPercent(percent)
	}
	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
}

// gcTuning is what tuneGC sets, read through getenv: the percent and the limit,
// each 0 where it is left to the runtime. A variable that is empty counts as
// not given, the way the runtime reads it.
func gcTuning(getenv func(string) string) (int, int64) {
	if getenv("GOGC") != "" {
		return 0, 0
	}

	if getenv("GOMEMLIMIT") != "" {
		return gcPercent, 0
	}

	return gcPercent, gcMemoryLimit
}

// The general information the OpenAPI description carries. It sits above main
// because that is the file `make openapi` points swag at, and swag reads the
// general information from the file it was given and the operations from the
// handlers.
//
// @title        Tunnel Manager API
// @version      5.3.6
// @description  The API the Tunnel Manager screens are built on. Every path
// @description  below sits under /api and needs a session, except POST
// @description  /api/login and GET /api/setup.
// @description
// @description  Logging in sets the session cookie, __Host-tm_session over
// @description  HTTPS and tm_session over plain HTTP. A login with the right
// @description  password also answers with data.device, the device value of
// @description  this client, and sets no cookie for it. Sent back as an
// @description  X-TM-Device header on the next login, it keeps a hold on the
// @description  account from refusing this client. The setup and PUT
// @description  /api/account answer with a new one.
// @description
// @description  Every request the session cookie is sent with, GET included,
// @description  also needs the key of the session in an X-CSRF-Token header,
// @description  and without it is answered 401 as if there were no session.
// @description  POST /api/login answers with the key in data.csrf_token and
// @description  hands it out nowhere else: it is in no cookie, because a
// @description  browser sends cookies to every port of the host name. POST
// @description  /api/logout is the one call that does without it.
// @description
// @description  "Try it out" on this page works as soon as you are logged in to
// @description  the screens in the same browser: the screens keep the key and
// @description  the device value, and this page puts both on every call it
// @description  makes to this server. A key pasted into Authorize above is sent
// @description  in its place.
// @description
// @description  A script can use an API token instead of a session. Make one
// @description  on the Settings screen or with POST /api/token, and send it as
// @description  Authorization: Bearer <token>. A request that does needs no
// @description  cookie and no X-CSRF-Token, and reaches only the routes of the
// @description  scopes the token was made with: read opens every GET but
// @description  GET /api/account, and the others open the changes of one area
// @description  each. GET and PUT /api/account, /api/token, /api/setup and
// @description  /api/logout are never open to a token.
// @description
// @description  Every answer has the same shape: {"success":true,"data":...}
// @description  or {"success":false,"error":"..."}. An answer that says no
// @description  carries error_code, which names the refusal and is what a
// @description  script should match on, and error_args, the values its English
// @description  sentence was written with.
//
// The licence is named and not linked. The generated file lands inside the
// directory internal/web embeds, where TestNothingIsFetchedFromTheNetwork holds
// every file to naming nothing outside this server, and the licence is in the
// LICENSE file of the repository anyway.
//
// @license.name  Apache 2.0
//
// @BasePath  /api
//
// @securityDefinitions.apikey  CSRFToken
// @in                          header
// @name                        X-CSRF-Token
// @description                 The key of the session, which POST /api/login
// @description                 answers with in data.csrf_token. Required on
// @description                 every request the session cookie is sent with,
// @description                 GET included. The session cookie goes with it
// @description                 and is sent by the browser on its own.
//
// @securityDefinitions.apikey  BearerToken
// @in                          header
// @name                        Authorization
// @description                 An API token, sent as "Bearer tm_...". Made on
// @description                 the Settings screen or with POST /api/token.
// @description                 A request that carries one needs no session
// @description                 and no X-CSRF-Token.
func main() {
	tuneGC()

	if runningAsService() {
		// Started by a service manager that expects a protocol of it, which is
		// Windows and nowhere else. What the program does is the same; what is
		// around it is the answers the manager waits for, and a process that
		// never gives them is killed for it.
		err := runService(serve, endOnServiceStop)
		if err != nil {
			log.Fatalf("Failed to run under the service manager: %v", err)
		}

		return
	}

	if serve() {
		// The uninstall on the Settings screen ended this run. The status is
		// the one the service manager of this platform is told to leave down,
		// because the registration is still there and would start an empty
		// installation in place of the one that was removed.
		os.Exit(install.UninstalledExitCode())
	}
}

// serve is the whole of this program: it reads the flags, opens the database,
// starts the tunnels and serves the API until it is asked to stop.
//
// It is apart from main so that it can be handed to the service manager on the
// platform that starts it that way. Called from main it is what this program
// has always done from a console.
//
// It answers whether the uninstall on the Settings screen is what ended it.
// What the process ends with afterwards is the caller's: an exit status from a
// console or under systemd and launchd, a state reported to the SCM on Windows.
// logo is the name of the program drawn large. It is what the program puts on
// the terminal first, so that a console someone is watching says what started
// there before any log line does.
const logo = "" +
	"___                 ___\n" +
	" |  |  | |\\ | |\\ | |__  |\n" +
	" |  \\__/ | \\| | \\| |___ |___\n" +
	"                     __   ___  __\n" +
	"|\\/|  /\\  |\\ |  /\\  / _` |__  |__)\n" +
	"|  | /~~\\ | \\| /~~\\ \\__> |___ |  \\"

// printLogo draws the logo with the version beside it. It is skipped for
// -version, whose one line is read by scripts.
func printLogo() {
	fmt.Printf("\n%s  v%s\n\n", logo, version)
}

func serve() bool {
	flag.Usage = usage

	versionFlag := flag.Bool("version", false, "print the version and exit")
	dbPath := flag.String("db", "",
		"path of the database file, which holds the settings, the registered hosts and the\n"+
			"account. It is created, directories above it included, if it is not there.\n"+
			"Left out, it is "+databaseFileName+" under the directory this platform keeps user\n"+
			"data in (on Linux $XDG_CONFIG_HOME/tunnel-manager, or $HOME/.config/tunnel-manager).")
	resetSettings := flag.Bool("reset-settings", false,
		"put every stored setting back to its default and exit. It is the way out of a\n"+
			"stored setting that keeps the server from starting, since the Settings screen\n"+
			"that would change it is served by the server that will not start.\n"+
			"Only the settings go back. The registered hosts, the service ports, the account\n"+
			"and the certificate are left as they are.")
	installFlag := flag.Bool("install", false,
		"install this program as a service of this system and exit. The executable is put\n"+
			"in place, the data directory is made and the service is registered to start at\n"+
			"boot and to come back on its own. The binary that is installed is the latest\n"+
			"release, or this running one if the release cannot be reached.\n"+
			"It needs root, or an administrator on Windows. Where things go is -bin and -db.")
	uninstallFlag := flag.Bool("uninstall", false,
		"stop the service, take its registration out, remove the installed executable and\n"+
			"exit. Where the installation is comes from the registration itself, so nothing\n"+
			"has to be named. If the registration is already gone, name what is left with\n"+
			"-bin and -db.\n"+
			"The data is kept. -purge is what removes it.")
	binPath := flag.String("bin", "",
		"path the -install puts the executable at, and what the registered service is\n"+
			"started from. Left out, it is the place this platform keeps programs an\n"+
			"administrator installed (on Linux and macOS /usr/local/bin/tunnel-manager).\n"+
			"It goes with -install or with -uninstall and means nothing on its own.")
	purge := flag.Bool("purge", false,
		"remove the data directory as well, for -uninstall. It cannot be taken back: the\n"+
			"database, the key the stored passwords are sealed with and every host and\n"+
			"credential in it go with it.\n"+
			"Without this an uninstall leaves the data where it is and says where that is.")
	trustProxyHeaders := flag.Bool("trust-proxy-headers", false,
		"believe the X-Forwarded-Proto and X-Forwarded-For headers of whatever is in front\n"+
			"of this server. Turn it on when a reverse proxy terminates TLS and reaches this\n"+
			"server in the clear: the session cookies are then marked Secure, which the\n"+
			"connection this process sees would not ask for, and the address the login limit\n"+
			"counts by, the access log writes and the API writes on its log lines is the\n"+
			"rightmost X-Forwarded-For entry, the one the proxy appended. The lines of the\n"+
			"redirect of plain HTTP and of the TLS split in front of the API still name the\n"+
			"connection. One proxy in front is assumed, and it has to append to that\n"+
			"header rather than pass on what the client sent. Without the flag the address is\n"+
			"the one of the connection.\n"+
			"It is a flag and not a setting because it describes the deployment around this\n"+
			"process rather than something to change while it runs. Leave it out when\n"+
			"nothing is in front, since the header is one any client can send.")
	assumeYes := flag.Bool("y", false,
		"answer yes to the question -uninstall asks before it removes anything. The list\n"+
			"of what would go is still printed.\n"+
			"An uninstall whose standard input is not a terminal - one run from a script -\n"+
			"has nobody to ask and is refused without this.")
	fromUpdate := flag.Bool(fromUpdateFlag, false,
		"with -install, install the release or nothing. The service starts its updates with it.")
	flag.Parse()

	// Above everything the flags ask for, -version included: what stands after
	// the argument that was left over was not read, so none of it is known to
	// be what was meant.
	err := checkLeftoverArguments(flag.Args())
	if err != nil {
		fmt.Fprintf(flag.CommandLine.Output(), "%v\n\n", err)
		flag.Usage()
		os.Exit(commandLineExitCode)
	}

	if *versionFlag {
		fmt.Printf("tunnel-manager v%s\n", version)
		os.Exit(0)
	}

	printLogo()

	// The installation commands are done here and end the process, above
	// everything that opens the database. An install has no use for the
	// database of the installation it is laying down, and opening one first
	// would build it under whoever ran the command rather than where the
	// service is about to be registered to read it from.
	installation := installationAsked(*installFlag, *uninstallFlag, *binPath, *dbPath, *purge, *assumeYes,
		*fromUpdate)
	if installation.asked() {
		// The standard input is handed over because the uninstall asks before
		// it removes anything, and whether there is anybody to answer is read
		// off this very file: a terminal is asked, a pipe is refused.
		os.Exit(runInstallation(installation, os.Stdin, os.Stdout))
	}

	// The path of the database file is the one thing this process has to be
	// told. Every other setting is read out of that database further down.
	//
	// databaseNamed is kept as it was named for the install an update starts,
	// which hands it on as its -db and is refused unless that -db is the one
	// the registration of this service passes, compared as written.
	databaseNamed := *dbPath

	if databaseNamed == "" {
		var err error

		databaseNamed, err = defaultDatabasePath()
		if err != nil {
			log.Fatalf("Failed to work out where the database file goes: %v", err)
		}
	}

	databaseFile, installDir, err := installationPaths(databaseNamed)
	if err != nil {
		log.Fatalf("Failed to work out where the database file goes: %v", err)
	}

	// This logger exists so that the steps below have somewhere to report to.
	// Where the logs belong is itself a setting, and the settings are in the
	// database, so the step that opens it runs before anything is known about
	// the logging. Its core is replaced once the settings are read.
	logger, loggerSwitch := newBootstrapLogger()
	defer func() {
		_ = logger.Sync()
	}()

	logger.Info("Starting tunnel-manager...", logid.StartupStarting.Field(), zap.String("version", version))

	// The database is a file, so there is nothing to wait for. A file that
	// cannot be opened is not a problem that comes right on the next try, and
	// retrying would only delay the message that says which path failed.
	// gormLevel is the handle the level of the logger gorm writes through is
	// changed by. It is held from here to the Settings handler for the same
	// reason logLevel below is: the level is a stored setting, and a change to
	// it has to reach a logger that is already in use.
	db, gormLevel, err := database.NewDatabase(databaseFile, logger, bootstrapLogLevel)
	if err != nil {
		logger.Fatal("failed to open the database",
			logid.DatabaseOpenFailed.Field(),
			zap.String("path", databaseFile),
			zap.Error(err))
	}

	// The reset runs before the settings are read, because the set it is there
	// to repair is exactly the one a read refuses.
	if *resetSettings {
		resetStoredSettings(db, logger)
	}

	// A path stored while an absolute one was still accepted is put back to
	// its default here, above the read that would refuse it. An installation
	// that was working goes on working, on a path inside its own directory.
	// What was put back is logged below, once the log file is open.
	pathRepair := repairStoredPaths(db, databaseFile)

	// An interval stored while there was no ceiling on it is lowered to the
	// ceiling here, for the same reason and above the same read, and logged
	// below for the same reason as well.
	intervalRepair := repairStoredIntervals(db)

	// A log size or age stored while there was no ceiling on it is lowered
	// to the ceiling here, above the same read and above the logger that is
	// built from it, and logged below for the same reason as well.
	logLimitRepair := repairStoredLogLimits(db)

	// A SOCKS5 proxy stored with no scope is written down as loopback here
	// while it does not run, before the tunnel manager reads the Hosts. What
	// was found is logged below, once the log file is open.
	socksRepair := repairSocksBindScopes(db)

	// A startup that stops before the log file is open writes what the
	// repairs did on the console it stops on, since a write that failed is
	// what the read below refuses and the line that names it is the reason.
	set, err := settings.Load(db)
	if err != nil {
		pathRepair.log(logger)
		intervalRepair.log(logger)
		logLimitRepair.log(logger)
		logger.Fatal("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
	}

	// From here the logger is the one the settings describe. logLevel is the
	// handle the Settings screen changes the level through, which is why the
	// level is not fixed into the core.
	core, logLevel, emptyLog, closeLog, err := initLogger(set, installDir)
	if err != nil {
		pathRepair.log(logger)
		intervalRepair.log(logger)
		logLimitRepair.log(logger)
		logger.Fatal("failed to initialize the logger", logid.LoggingInitFailed.Field(), zap.Error(err))
	}

	loggerSwitch.set(core)

	// The database was opened at bootstrapLogLevel, since the level it should
	// run at was inside it. Without this the stored logging.level would reach
	// everything but the statements gorm reports, which is where a query that
	// fails is named.
	//
	// The level goes on the handle rather than on db.Logger, so that the same
	// handle carries every later change as well. Set through db.Logger it would
	// be fixed here once and the Settings screen would have nothing to change.
	gormLevel.Set(set.LoggingLevel)

	// A development build installs an update without checking its signature
	// (install.DevBuild). It is said here, after the logger was switched, so
	// that it lands in the log file and on the Logs screen and not only on the
	// standard output of the first moments.
	if install.DevBuild {
		logger.Warn("this build does not check the signature of a release", logid.StartupDevBuild.Field())
	}

	logger.Info("read the settings from the database",
		logid.SettingsRead.Field(),
		zap.String("log_level", logLevel.String()),
		zap.String("log_format", set.LoggingFormat),
		zap.String("log_file", resolveInstallPath(installDir, set.LoggingFilePath)),
		zap.Int("api_port", set.APIPort),
		zap.Int("monitoring_interval_sec", set.MonitoringIntervalSec),
		zap.Int("reconnect_max_interval_sec", set.ReconnectMaxIntervalSec),
		zap.Int("reconcile_interval_sec", set.ReconcileIntervalSec),
		zap.Int("forward_max_ssh_connections", set.ForwardMaxSSHConnections))

	pathRepair.log(logger)
	intervalRepair.log(logger)
	logLimitRepair.log(logger)
	socksRepair.log(logger)

	warnIfNotPrivileged(logger)

	checkUlimit(logger)

	// Without the key no stored password can be read, so a key that cannot be
	// loaded stops the startup instead of leaving every tunnel unable to connect.
	keyFile := resolveInstallPath(installDir, set.SecurityKeyFile)

	// The key directory and the key file are held to the owners the database
	// was held to (crypto.CheckOwner), and before narrowInstallFiles rewrites
	// the DACL of what is in them: a key another account put there is one that
	// account knows, and narrowing it would only hide that it was planted.
	for _, path := range []string{filepath.Dir(keyFile), keyFile} {
		err = crypto.CheckOwner(path)
		if err != nil {
			logger.Fatal("failed to load the encryption key",
				logid.EncryptionKeyLoadFailed.Field(),
				zap.String("key_file", keyFile),
				zap.Error(err))
		}
	}

	narrowInstallFiles(logger, installDir, databaseFile, set)

	key, err := crypto.LoadOrCreateKeyWithLogger(keyFile, logger)
	if err != nil {
		logger.Fatal("failed to load the encryption key",
			logid.EncryptionKeyLoadFailed.Field(),
			zap.String("key_file", keyFile),
			zap.Error(err))
	}

	cipher, err := crypto.NewCipher(key)
	if err != nil {
		logger.Fatal("failed to initialize the encryption", logid.EncryptionInitFailed.Field(), zap.Error(err))
	}
	// The path is reported as an absolute one. The configured value may be
	// relative, and a relative path is read against the working directory,
	// which differs between running from the repository, from the container and
	// from systemd. Logging it as it was written tells the operator nothing
	// about which file was actually opened.
	keyPath, err := filepath.Abs(keyFile)
	if err != nil {
		keyPath = keyFile
	}

	logger.Info("loaded the encryption key", logid.EncryptionKeyLoaded.Field(), zap.String("path", keyPath))

	// A database written by the version before this one holds the webhook
	// address and the mail settings in the clear. They are sealed as soon as
	// there is a key to seal them with. A write that fails stops the startup,
	// because nothing reads those columns any more and alerts would go
	// nowhere without a word.
	_, err = settings.SealLegacyAlertColumns(db, cipher)
	if err != nil {
		logger.Fatal("failed to seal the webhook and mail settings stored in the clear",
			logid.SettingsStoreFailed.Field(),
			zap.Error(err))
	}

	// The signals are taken over before anything that has to be torn down is
	// built, because until they are the default disposition kills the process
	// and leaves the tunnels behind. The same channel is read by the shutdown
	// at the end of main.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)

	// The stored passwords and private keys are read before any tunnel is
	// built, so a key that opens none of them stops the startup here instead of
	// letting every Host fail one SSH attempt at a time behind an API that
	// answers normally.
	checkEncryptionKey(db, cipher, logger, set.SecurityKeyFile)

	// The account is set up before anything is served and before any tunnel is
	// built. The table it reads is created by the migration that NewDatabase
	// runs, and a failure here stops the startup while there is nothing to tear
	// down. Leaving it to a later point would let the API come up with no
	// account to authenticate against.
	// The path is worked out once and handed to both the startup, which writes
	// the file, and the setup, which deletes it once the account is settled. It
	// sits beside the database file: that directory is where this installation
	// keeps its data, the process already writes to it, and it exists by now
	// since opening the database made it.
	initialPasswordFile := auth.InitialPasswordFile(databaseFile)

	ensureUser(db, logger, initialPasswordFile)

	manager, err := tunnel.NewManager(db, logger, cipher, set.MonitoringIntervalSec)
	if err != nil {
		logger.Fatal("failed to create the tunnel manager", logid.TunnelManagerCreateFailed.Field(), zap.Error(err))
	}

	manager.SetReconnectMaxInterval(set.ReconnectMaxIntervalSec)
	manager.SetForwardSSHConnections(set.ForwardMaxSSHConnections)

	// The first reconcile pass runs before anything is served, so the tunnels
	// of the rows that are already stored are up by the time the first request
	// can ask about them.
	logger.Info("Restoring all tunnels...", logid.TunnelRestoreStarting.Field())
	err = manager.RestoreAllTunnels()
	if err != nil {
		logger.Error("failed to restore tunnels", logid.TunnelRestoreFailed.Field(), zap.Error(err))
	}

	// From here on the loop is the only thing that starts and stops tunnels. The
	// handlers write rows and wake it up. reconcileDone reports that it returned,
	// because stopping the tunnels while it still runs would let it start them
	// again.
	reconcileCtx, stopReconcile := context.WithCancel(context.Background())
	reconcileDone := make(chan struct{})

	go func() {
		defer close(reconcileDone)
		manager.RunReconcileLoop(reconcileCtx, set.ReconcileIntervalSec)
	}()

	// stopReconcileLoop ends the loop and waits for the pass it is in to end.
	// Both the shutdown at the bottom of main and the uninstall stop it through
	// this one function, because both go on to stop the tunnels and a loop that
	// is still running starts them again.
	//
	// The wait is given up after reconcileStopTimeout: a pass that is still
	// dialing holds nothing that survives this process, which is on its way out
	// either way.
	stopReconcileLoop := func() {
		stopReconcile()

		select {
		case <-reconcileDone:
		case <-time.After(reconcileStopTimeout):
			logger.Warn("the reconcile loop did not return in time, stopping the tunnels anyway",
				logid.TunnelReconcileStopTimedOut.Field(),
				zap.Duration("waited", reconcileStopTimeout))
		}
	}

	// uninstalled is what the uninstall ends the process through. It removed
	// the files and left the browser the seconds it needs to draw the answer by
	// the time this is closed, and what follows is the same shutdown a signal
	// runs, so the API is taken down in order and the logs are flushed.
	//
	// The handler lets one uninstall past its password and answers every other
	// with a conflict, so this is closed once. The close is guarded all the
	// same, so that a second call reaching it by some other way ends the
	// process the once it was going to end anyway rather than panic on a
	// channel that is already closed.
	uninstalled := make(chan struct{})

	var uninstallOnce sync.Once

	endAfterUninstall := func() {
		uninstallOnce.Do(func() {
			close(uninstalled)
		})
	}

	// uninstallBegun is set by the uninstall once the password has opened the
	// account and before it stops or removes anything, seconds before it
	// closes the channel above. The shutdown reads it and not only that
	// channel, because the select below wakes up to whichever channel closes
	// first: a restart pressed a moment before the uninstall closes its own
	// channel first, and running this program again then would start an empty
	// installation in place of the one the uninstall removed.
	var uninstallBegun atomic.Bool

	beginUninstall := func() {
		uninstallBegun.Store(true)
	}

	// uninstallHold is the lock of the installation the uninstall takes once
	// its password opened the account, which refuses every install from then
	// on. It is taken on the goroutine of the request and let go of here, at
	// the end of the shutdown.
	var uninstallHold atomic.Pointer[install.InstallHold]

	// restarting is what the Settings screen asks for a restart through. It is
	// the sibling of the channel above and is read by the same select, so a
	// restart runs the very shutdown a signal runs: the API is drained, the
	// port is released, the reconcile loop is stopped and the tunnels come
	// down. Only once all of that has ended does this process run this program
	// again, because the image that replaces it binds the port this one is
	// serving on.
	//
	// The close is guarded for the same reason the one above is: a second press
	// while the first restart is on its way down would panic on a channel that
	// is already closed.
	restarting := make(chan struct{})

	var restartOnce sync.Once

	endBeforeRestart := func() {
		restartOnce.Do(func() {
			close(restarting)
		})
	}

	e := echo.New()
	e.Validator = &CustomValidator{validator: validator.New()}
	e.Use(api.AccessLog(os.Stdout))
	e.Use(middleware.Recover())

	// There is no CORS middleware on purpose. The UI is built into this binary
	// and served from /ui/, so every call it makes is same-origin and needs no
	// grant from one. With no Access-Control-Allow-Origin header in the answer,
	// a browser refuses to hand any page on another origin what this API said,
	// and it refuses the preflight that a cross-origin request carrying the
	// CSRF header would need. Clients that are not browsers, curl and scripts
	// among them, are untouched: CORS is a rule browsers apply to pages, not a
	// check this server performs.

	h := api.NewHandler(db, manager, logger, cipher)
	authHandler := api.NewAuthHandler(db, logger, initialPasswordFile)
	// The holder is what the certificate is replaced through while the process
	// runs. It is built empty and here, above both the routes and the listener,
	// because the handler that replaces the certificate and the listener that
	// serves it have to be looking at the same one. It stays empty while HTTPS
	// is off, and the handler answers with what that means rather than with a
	// certificate nothing is serving.
	certHolder := tlsserve.NewHolder(nil)

	// The body limits, the security headers and the server deadlines. They are
	// put on here rather than beside the two lines above because the headers
	// read the certificate being served, and the holder that answers for it
	// has to exist first. echo applies what e.Use carries at the time a request
	// is served and not at the time a route is added, so this reaches the
	// routes below and the UI alike.
	harden(e, certHolder.Current)

	certificateHandler := api.NewCertificateHandler(db, cipher, logger, certHolder)

	// The port is taken here, above the Settings handler, because a stored
	// port another program holds is traded for one the system picks, and the
	// handler has to be told the port this process is on. A failure goes
	// through serverErr below and not out of the process from here.
	//
	// The ports the local forwards and the SOCKS5 proxies open are left for
	// them. They are read only when the stored port turned out to be taken,
	// and a read that fails lets no other port through, so the start fails as
	// it would have without one.
	address := fmt.Sprintf(":%d", set.APIPort)

	var (
		forwardPorts    map[int]bool
		forwardsReadErr error
	)

	previousAPIPort := takePreviousAPIPort()

	listener, apiPort, fallbackReason, listenErr := listenAPI("", set.APIPort, previousAPIPort, func(port int) bool {
		if forwardsReadErr != nil {
			return true
		}

		if forwardPorts == nil {
			forwardPorts, forwardsReadErr = heldLocalPorts(db)
			if forwardsReadErr != nil {
				return true
			}
		}

		return forwardPorts[port]
	})
	if listenErr != nil && forwardsReadErr != nil {
		listenErr = fmt.Errorf("%w; no other port was tried, since the local forwards and the SOCKS5 "+
			"proxies could not be read: %v", listenErr, forwardsReadErr)
	}

	if listenErr == nil && apiPort != set.APIPort {
		logger.Warn("the stored API port could not be opened, because another program holds it (reason in_use) "+
			"or Windows keeps it reserved (reason reserved), so this start listens on another port instead. "+
			"The stored setting is left as it is, and the next start tries it again",
			logid.ApiServerPortTakenFallback.Field(),
			zap.String("reason", fallbackReason),
			zap.Int("stored_port", set.APIPort),
			zap.Int("port", apiPort),
			zap.Bool("reused_previous", apiPort == previousAPIPort))
	}

	// The Settings handler holds what this process runs on against what is
	// stored, so it is handed the port that was opened rather than the one
	// that was read.
	running := *set
	running.APIPort = apiPort
	h.SetRunningAPIPort(apiPort)

	// The level handle goes to the handler that stores the settings, so that a
	// stored logging.level reaches the running loggers as it is saved. It is
	// the one setting this process can take on without being started again.
	//
	// The settings this startup read go with it, so that a read can hold them
	// against what is stored and name the settings a restart is still owed for.
	// Dropped here, the only place that knew would be the answer to the save
	// that stored them, which is gone as soon as the screen is left.
	//
	// The alert sender goes with them, so that the test presses on the screen
	// send through the very sender the watcher below uses, and so does the
	// setter of the SSH connections a forward may hold, which the running
	// forwards read as they go.
	alertSender := alert.NewSender(logger, cipher)
	settingsHandler := api.NewSettingsHandler(db, logger, logLevel, gormLevel, running, installDir,
		databaseFile, cipher, alertSender, manager.SetForwardSSHConnections)
	// The log screen is handed the path this process resolved, the same one the
	// logger above writes through. Worked out on the screen instead it would be
	// a second place that knows what a relative logging.file.path is read
	// against, and a path changed on the Settings screen without a restart
	// would send the screen to a file nothing is being written to.
	logsHandler := api.NewLogsHandler(logger, resolveInstallPath(installDir, set.LoggingFilePath),
		db, emptyLog)
	// The uninstall is handed what this process holds: the manager whose
	// tunnels have to come down, the function that stops the loop that would
	// build them again, the database handle it closes and the paths of the
	// files this installation is made of. The paths are the ones the startup
	// opened, so what goes is what was in use and not what a setting saved
	// without a restart names. What the updates leave is named from the same
	// data directory the update handler below writes it in. The service this
	// process runs as, if a service manager runs it, is taken off the system
	// last: its start at boot, its registration, its executable and its data
	// directory.
	updateDataDir := install.Defaults().WithDatabase(databaseFile).DataDir
	uninstallHandler := api.NewUninstallHandler(db, logger, manager, stopReconcileLoop,
		api.UninstallPaths{
			DatabaseFile:        databaseFile,
			KeyFile:             keyFile,
			InitialPasswordFile: initialPasswordFile,
			LogFile:             resolveInstallPath(installDir, set.LoggingFilePath),
			InstallProblemFile:  installProblemPath(updateDataDir),
			UpdateCheckFile:     updateCheckPath(updateDataDir),
			InstallReportFile:   installReportPath(databaseFile, false),
		}, beginUninstall, func(databaseFile string) install.ServiceRemoval {
			hold := uninstallHold.Load()
			if hold != nil {
				hold.BeforeRemovingDataDir()
			}

			return install.RemoveThisService(databaseFile)
		}, closeLog, endAfterUninstall)
	// The session middleware is told when that uninstall is under way, so that
	// an uninstall sent behind it is answered with the conflict before the
	// middleware reads the database it closes.
	authHandler.WatchUninstall(uninstallHandler.UnderWay)
	// The restart is handed the shutdown above and what this build can do about
	// coming back. canReexec and serviceStartsAgain are asked here, in the one
	// place that knows it is the process, rather than in the handler: the
	// handler answers with them, and a screen that had to work it out would be
	// guessing from the browser it runs in.
	restartHandler := api.NewRestartHandler(logger, canReexec(), serviceStartsAgain(), endBeforeRestart)
	// The update screen is handed what it needs to look and what it needs to
	// install. Both are functions rather than the packages themselves, so that
	// a test drives the handler without reaching GitHub or replacing anything.
	//
	// The install reports its end back to the handler, which holds one install
	// out at a time and is otherwise never told that one is over. Every look
	// leaves its time in the data directory, which the loop below measures its
	// interval from after a restart.
	//
	// Where an update puts the release is worked out once, here, and both the
	// handler and the loop below take the answer. It is read out of the
	// registration, and what changes the registration - an install or an
	// uninstall - stops this service on the way.
	var updateHandler *api.UpdateHandler

	updateTarget := updateExecutable()

	updateHandler = api.NewUpdateHandler(logger, db, version, updateTarget != "",
		keptUpdateChecks(logger, updateDataDir, install.Check), func() error {
			return startUpdateInstall(logger, updateTarget, databaseNamed, updateHandler.InstallEnded)
		})
	// What every look found is kept beside its time, and what the last one
	// before this start found is read back, so that the Update tab does not say
	// nothing was ever looked at for the interval until the loop looks again.
	keepUpdateLooks(logger, updateDataDir, updateHandler)
	// The uninstall asks whether an install is running before it touches
	// anything, and holds every install back once it goes on. The handler
	// knows the installs this process started; the lock in the data directory
	// is what an install typed at a terminal takes first, and the uninstall
	// takes it in the same step it asks in, so that no install starts between
	// the two. It is held until the process ends, or on Windows until the
	// service is taken off the system (install.InstallHold).
	//
	// A lock that cannot be taken for any other reason than an install
	// holding it lets the uninstall go on without it, the way it went before
	// there was a lock to take, and the log says why. The service runs as root
	// or as LocalSystem, and an install needs root or an administrator and
	// takes the lock in the same directory first of all, so what keeps this
	// from taking it keeps an install from taking it as well: that install is
	// refused before it does anything, and cannot run beside the uninstall.
	// Refusing the uninstall over it would tell the operator that an install
	// is running when none is.
	uninstallHandler.WatchInstalls(func() bool {
		return updateHandler.BeginUninstall(func() bool {
			hold, err := install.HoldInstalls(updateDataDir)
			if errors.Is(err, install.ErrInstallRunning) {
				return false
			}

			if err != nil {
				logger.Warn("failed to take the lock of the installation for the uninstall. An install "+
					"cannot take it either, so the uninstall goes on without it",
					logid.UninstallInstallLockFailed.Field(),
					zap.String("path", install.InstallLockFile(updateDataDir)),
					zap.Error(err))

				return true
			}

			uninstallHold.Store(hold)

			return true
		})
	})
	// An install that failed after it stopped this service started it again,
	// and this process may be what it started. The reason it left is answered
	// here, since the process that would have read it is the one it stopped.
	answerInstallProblemLeft(logger, install.Defaults().WithDatabase(databaseFile).DataDir,
		updateHandler.InstallEndedBefore)
	// The export and the import are handed the handler that serves the Hosts,
	// because an imported Host has to be stored the way a created one is. The
	// version goes into the file, so that a file found later says what wrote it.
	// The handler of the Settings screen goes with them, so that an import of
	// the settings and a save are put into place under the one lock.
	transferHandler := api.NewTransferHandler(h, version, databaseFile, settingsHandler)
	// The forwarding headers are believed only where -trust-proxy-headers said
	// so, and this is settled here, above the routes, so that nothing is
	// serving while the answer is written.
	applyProxyTrust(e, authHandler, *trustProxyHeaders)
	g := e.Group(apiPrefix)

	// The session check is put on the group before any route is added to it.
	// echo binds the middleware a group carries at the time the route is added,
	// so a route added first would be served without it. The UI is registered
	// on the instance instead, and stays outside this check on purpose: the
	// login screen is served from there and would otherwise be behind the very
	// login it is there to offer.
	g.Use(authHandler.RequireSession())

	g.POST("/login", authHandler.Login)
	g.POST("/logout", authHandler.Logout)
	g.GET("/setup", authHandler.GetSetup)
	g.POST("/setup", authHandler.Setup)

	g.GET("/account", authHandler.GetAccount)
	g.PUT("/account", authHandler.ChangeAccount)

	// The API tokens are made, listed and revoked by a session. The session
	// middleware refuses all three to a token, the way it refuses the change
	// of the account above: see TokenRouteRule.
	g.GET("/token", authHandler.ListTokens)
	g.POST("/token", authHandler.CreateToken)
	g.DELETE("/token/:id", authHandler.DeleteToken)

	g.POST("/host", h.CreateHost)
	g.GET("/host", h.ListHosts)
	g.GET("/host/:id", h.GetHost)
	g.PUT("/host/:id", h.UpdateHost)
	g.DELETE("/host/:id", h.DeleteHost)

	// Approving the host key of a Host is a change to the Host, so it hangs
	// under it and behind the same session check. It is a POST and carries a
	// body, because a Host whose trusted key is being replaced is approved
	// with the password of the account, and a password in a URL is written to
	// the access log of this server and to the history of the browser that
	// sent it.
	g.POST("/host/:id/host-key", h.ApproveHostKey)

	// Dropping the connections of a Host and making them again changes nothing
	// stored, so it is a POST of its own rather than an update of the Host.
	g.POST("/host/:id/reconnect", h.ReconnectHost)

	// The keys waiting to be approved across every Host, read a page at a time
	// and approved together. It is its own path and not a filter on /host,
	// because what a row of it carries is the pair of fingerprints and nothing
	// else of the Host, and because the press over it writes to several Hosts
	// at once and so belongs to no single one of them. The POST carries a body
	// for the reason the one above it does.
	g.GET("/host-key", h.ListHostKeysWaiting)
	g.POST("/host-key", h.ApproveHostKeys)

	// The service ports a Host carries are read and changed under the Host, on
	// the group that carries the session check, because an assignment decides
	// which tunnels this installation runs.
	g.GET("/host/:id/service-port", h.ListHostServicePorts)
	g.PUT("/host/:id/service-port", h.UpdateHostServicePorts)

	// The local forwards of a Host are added, read, changed and removed under
	// it. One of them is named by its number on that Host and not by a
	// table-wide id: numbers are handed out per Host, so a path that left the
	// Host out would name a row on every Host and none of them in particular.
	g.GET("/host/:id/local-forward", h.ListHostLocalForwards)
	g.POST("/host/:id/local-forward", h.CreateHostLocalForward)
	g.GET("/host/:id/local-forward/:number", h.GetLocalForward)
	g.PUT("/host/:id/local-forward/:number", h.UpdateLocalForward)
	g.DELETE("/host/:id/local-forward/:number", h.DeleteLocalForward)

	g.POST("/service-port", h.CreateServicePort)
	g.GET("/service-port", h.ListServicePorts)
	g.GET("/service-port/:id", h.GetServicePort)
	g.PUT("/service-port/:id", h.UpdateServicePort)
	g.DELETE("/service-port/:id", h.DeleteServicePort)

	// The Hosts that carry a service port, read from the side of the service
	// port. It is a read alone: the change is made through the route under the
	// Host, one Host at a time, so an assignment is written by one route
	// whichever list it was ticked on.
	g.GET("/service-port/:id/host", h.ListServicePortHosts)

	g.GET("/status", h.GetStatus)
	g.GET("/status/:hostId", h.GetHostStatus)

	// The metrics are the status again, in the text format Prometheus scrapes.
	// They sit behind the same session check, and a scraper reaches them with
	// an API token that carries the read scope.
	g.GET("/metrics", api.NewMetricsHandler(h, version).GetMetrics)

	g.GET("/settings", settingsHandler.GetSettings)
	g.PUT("/settings", settingsHandler.UpdateSettings)
	// The two test presses are POST: each sends a message to somewhere else,
	// which is not a thing a link or a prefetch may set off.
	g.POST("/settings/alert/test-webhook", settingsHandler.TestAlertWebhook)
	g.POST("/settings/alert/test-smtp", settingsHandler.TestAlertSMTP)

	// The exports are POST because the password that seals the file is in the
	// body. A password in a URL is written to the access log of this server and
	// to the history of the browser that asked for it.
	//
	// The two imports carry a body limit of their own, since what they are
	// given is a whole exported configuration and the general limit is sized
	// for a request that carries a form: see importBodyLimit. The route-level
	// middleware is what isImportRoute leaves room for by skipping these two
	// paths on the instance.
	g.POST("/export/tunnels", transferHandler.ExportTunnels)
	g.POST(importTunnelsPath, transferHandler.ImportTunnels, importBodyLimitMiddleware())
	g.POST("/export/settings", transferHandler.ExportSettings)
	g.POST(importSettingsPath, transferHandler.ImportSettings, importBodyLimitMiddleware())

	g.GET("/certificate", certificateHandler.GetCertificate)
	g.POST("/certificate/renew", certificateHandler.RenewCertificate)
	g.PUT("/certificate", certificateHandler.InstallCertificate)

	g.GET("/logs", logsHandler.GetLogs)
	// The emptying is a POST and not a DELETE on the path above because the
	// password of the account is in the body. It is the shape the uninstall and
	// the exports are on, and for the same reason.
	g.POST("/logs/clear", logsHandler.ClearLogs)

	g.GET("/restart", restartHandler.GetRestart)
	g.POST("/restart", restartHandler.Restart)

	g.POST("/uninstall", uninstallHandler.Uninstall)

	// The look for a newer release runs on the same context the reconcile loop
	// does, so the shutdown that stops one stops the other. It is started after
	// the handler exists because both of them keep the one answer.
	go runUpdateChecks(reconcileCtx, logger, db, updateHandler, updateTarget != "", updateDataDir)

	// The alert watcher runs on the same context, so the shutdown that stops
	// the tunnels stops the scans of them as well. It reads the stored alert
	// settings on every scan, which is what lets a save take hold without a
	// restart.
	alertWatcher := alert.NewWatcher(logger, manager.AlertConditions, func() (alert.Config, error) {
		stored, err := settings.LoadOpened(db, cipher)
		if err != nil {
			return alert.Config{}, err
		}

		return alert.ConfigOf(stored), nil
	}, alertSender, alert.InstallationName())

	go alertWatcher.Run(reconcileCtx, alert.ScanInterval)

	g.GET("/update", updateHandler.GetUpdate)
	// Both of these are POST rather than GET. The check makes a request to
	// another host, and the install replaces the executable; neither is a thing
	// a link or a prefetch may set off.
	g.POST("/update/check", updateHandler.CheckUpdate)
	g.POST("/update/install", updateHandler.InstallUpdate)

	// The UI is put on the instance itself and not on the group above. It is
	// the same bytes for every client and carries no data of its own, while
	// everything it shows comes from /api/**, which stays behind the session.
	web.RegisterRoutes(e, version)

	// The API documentation goes on beside it, on the instance and not on the
	// group, so that it is reachable without a session: it describes the login
	// call among the rest, and a client reading it to find out how to log in
	// has none yet. The policy it needs is built here, where every other
	// header this server sends is decided, and it reaches that prefix alone.
	web.RegisterAPIDocs(e, apiDocsContentSecurityPolicy)

	// A server that never comes up must not end the process on the spot. The
	// tunnels are restored by now and their rows are in the database, and
	// logger.Fatal would leave both behind.
	serverErr := make(chan error, 1)

	// One server serves the API and the UI whether HTTPS is on or off, and the
	// shutdown at the bottom of main takes it down either way.
	apiServer := newAPIServer(e)

	// While HTTPS is on there is still one port, and two servers behind it.
	// portSplit accepts on the port and sorts the connections by their first
	// byte: the ones that opened a TLS handshake go to echo, and everything
	// else goes to redirectServer, which answers with the same address under
	// https and reads no request body.
	//
	// Both are held here because the shutdown at the bottom of main has to take
	// them down as well, and they are nil while HTTPS is off.
	var portSplit *tlsserve.Splitter

	var redirectServer *http.Server

	if set.APIHTTPSEnabled {
		cert, certInfo, certErr := tlsserve.LoadOrCreate(db, cipher, time.Now())
		if certErr != nil {
			// Carrying on in the clear is not an option here. The operator
			// turned HTTPS on, the screens send the password of the account,
			// and a server that quietly fell back would put it on the wire
			// under an address that says https in nobody's browser.
			logger.Fatal("failed to prepare the TLS certificate. Start with api.https_enabled turned "+
				"off to serve in the clear while this is sorted out",
				logid.CertificatePrepareFailed.Field(),
				zap.Error(certErr))
		}

		if certInfo.Created {
			logger.Info("generated a certificate for this installation and stored it in the database. "+
				"Nobody signed for it, so a client shows a warning until the certificate is trusted on "+
				"that machine. The fingerprint is what to check it against",
				logid.CertificateGenerated.Field(),
				zap.String("reason", certInfo.Reason),
				zap.String("fingerprint_sha256", certInfo.Fingerprint),
				zap.Strings("hosts", certInfo.Hosts),
				zap.Time("not_after", certInfo.NotAfter))
		} else {
			logger.Info("read the certificate of this installation from the database",
				logid.CertificateReadFromDatabase.Field(),
				zap.String("fingerprint_sha256", certInfo.Fingerprint),
				zap.Strings("hosts", certInfo.Hosts),
				zap.Time("not_after", certInfo.NotAfter))
		}

		// The port was taken above rather than inside the server, so that a
		// port that could not be opened is reported through the channel the
		// startup below watches. That is where it was reported from before,
		// and it is what leaves the tunnels to be taken down in order.
		if listenErr != nil {
			serverErr <- fmt.Errorf("failed to listen on %s: %w", address, listenErr)
		} else {
			portSplit = tlsserve.NewSplitter(listener, logger)
			redirectServer = tlsserve.NewRedirectServer(apiPort, certHolder, logger)

			// The server is handed the connections that opened a handshake,
			// wrapped in TLS here, and serves them the way it serves the
			// plain ones while HTTPS is off.
			certHolder.Set(cert)

			apiServer.TLSConfig = tlsserve.ServerConfig(certHolder)
			tlsListener := tls.NewListener(portSplit.TLS(), apiServer.TLSConfig)

			go func() {
				err := redirectServer.Serve(portSplit.Plain())
				// A closed listener is how this server ends every time: the
				// shutdown closes the port out from under it.
				if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
					logger.Error("the server that redirects plaintext requests stopped",
						logid.ApiServerRedirectServerStopped.Field(),
						zap.Error(err))
				}
			}()

			go func() {
				err := apiServer.Serve(tlsListener)
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					serverErr <- err
				}
			}()

			logger.Info("serving the API and the web UI over HTTPS. A request that arrives in the clear "+
				"on the same port is answered with a redirect to https",
				logid.ApiServerServingHttps.Field(),
				zap.String("address", listener.Addr().String()),
				zap.Int("port", apiPort))
		}
	} else {
		// The port was taken above for the same reason, and so that the line
		// below can name the address the listener bound instead of the one
		// that was asked for.
		if listenErr != nil {
			serverErr <- fmt.Errorf("failed to listen on %s: %w", address, listenErr)
		} else {
			go func() {
				err := apiServer.Serve(listener)
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					serverErr <- err
				}
			}()

			logger.Warn("HTTPS is turned off, so the API and the web UI are served in the clear. Everything "+
				"the screens send travels as it is, the password of the account among it",
				logid.ApiServerServingPlain.Field(),
				zap.String("address", listener.Addr().String()),
				zap.Int("port", apiPort))
		}
	}

	var startErr error

	// restartAsked separates the one shutdown that is not the end of this
	// process from the others. What follows is the same for all of them, and
	// what it is followed by is not.
	restartAsked := false

	select {
	case sig := <-sigChan:
		logger.Info("Received signal, shutting down...",
			logid.ShutdownSignalReceived.Field(),
			zap.String("signal", sig.String()))
	case <-serviceStopped:
		// Reported under the signal id. A stop from the service manager is what
		// a signal is on the platform that has no signals, and the shutdown it
		// asks for is the same one.
		logger.Info("The service manager asked for a stop, shutting down...",
			logid.ShutdownSignalReceived.Field(),
			zap.String("signal", "service manager stop"))
	case <-uninstalled:
		logger.Info("The installation was removed, shutting down...", logid.ShutdownUninstalled.Field())
	case <-restarting:
		restartAsked = true

		logger.Info("A restart was asked for, shutting down before this program is run again...",
			logid.ShutdownRestartAsked.Field())
	case startErr = <-serverErr:
		logger.Error("failed to start API server", logid.ApiServerStartFailed.Field(), zap.Error(startErr))
	}

	// The API server goes down first so that no request observes tunnels
	// being torn down underneath it. A server that failed to bind has nothing
	// left to serve and answers right away.
	//
	// A request that is still being answered when the time is up goes on being
	// answered until the process ends. The uninstall is the one that is waited
	// for past this, further down, so running out of time over it is not a
	// failure.
	uninstallDeadline := time.Now().Add(uninstallShutdownLimit)

	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err = apiServer.Shutdown(ctx)
	if err != nil && !uninstallBegun.Load() {
		logger.Error("failed to shut down API server gracefully", logid.ApiServerShutdownFailed.Field(), zap.Error(err))
	}

	// The redirect server is drained the same way, so a browser that was being
	// sent to https gets its answer rather than a reset connection.
	if redirectServer != nil {
		err = redirectServer.Shutdown(ctx)
		if err != nil {
			logger.Error("failed to shut down the redirect server gracefully",
				logid.ApiServerRedirectShutdownFailed.Field(),
				zap.Error(err))
		}
	}

	// Closing the API server closed the port already, since the listener it was
	// given is one side of the split. This is here for the startup that built
	// the split and never got to serve on it, and closing what is closed costs
	// nothing.
	if portSplit != nil {
		err = portSplit.Close()
		if err != nil && !errors.Is(err, net.ErrClosed) {
			logger.Error("failed to close the API port", logid.ApiServerPortCloseFailed.Field(), zap.Error(err))
		}
	}

	// The loop is stopped before the tunnels are, because it starts again what
	// is stopped while it runs. An uninstall stops both itself, so they are left
	// to it: waiting here for what it waits for as well would add up to more
	// than the shutdown is given.
	if !uninstallBegun.Load() {
		stopReconcileLoop()

		logger.Info("Stopping all tunnels...", logid.ShutdownStoppingTunnels.Field())
		manager.StopAllTunnels()
	}

	// Asked last, so that an uninstall whose request was still arriving when
	// the shutdown began is waited for as well.
	waitForUninstall(logger, &uninstallBegun, uninstalled, uninstallDeadline)

	// The restart comes last of all. Everything above it is what a signal does
	// too, and every one of those steps is one the image that replaces this
	// process needs to have finished: the port above all, since a listener that
	// is still open is one the new image cannot bind.
	//
	// The flag is read here, once the API has been drained, so that an
	// uninstall that was being answered when the shutdown began has said
	// whether it began by the time this asks.
	begun := uninstallBegun.Load()

	stopSignal := ""
	if restartAsked && !begun {
		stopSignal = stopAskedMeanwhile(sigChan, serviceStopped)
	}

	runAgain, uninstalledEnd := endOfShutdown(restartAsked, stopSignal != "", begun)

	if stopSignal != "" {
		logger.Info("a stop was asked for while the restart was shutting down, so this process ends "+
			"instead of running this program again",
			logid.ShutdownStopDuringRestart.Field(),
			zap.String("signal", stopSignal))
	}

	if restartAsked && begun {
		logger.Info("an uninstall began after the restart was asked for and removed what the restart "+
			"would run, so this process ends instead of running this program again",
			logid.ShutdownUninstalled.Field())
	}

	if runAgain {
		finishRestart(logger, apiPort)
	}

	// The lock would go with the process all the same. It is let go of here
	// so that its file goes with it, which an uninstall of a process no
	// service manager runs would otherwise leave in the data directory.
	hold := uninstallHold.Load()
	if hold != nil {
		hold.Release()
	}

	logger.Info("Exiting tunnel-manager...", logid.ShutdownExiting.Field())

	if startErr != nil {
		// os.Exit does not run the deferred Sync, so the logs are flushed here.
		_ = logger.Sync()
		os.Exit(1)
	}

	return uninstalledEnd
}

// waitForUninstall holds the shutdown until an uninstall that is under way has
// ended, and answers whether nothing of one is left undone.
//
// The uninstall runs on the goroutine of its request. A process that ended
// under it would leave the database, the key and the service registration
// behind, after the password was given for removing them, and end with the
// status the service manager is told to leave down. What is waited for is the
// channel the uninstall ends the process through, which it closes once its
// answer has had the time to reach the browser.
//
// The uninstall waits for nothing the shutdown does, so the two cannot hold
// each other up. The wait ends at deadline all the same, because whoever asked
// for the stop kills the process at some point, and the line written here is
// then the only word of what was left.
func waitForUninstall(logger *zap.Logger, begun *atomic.Bool, ended <-chan struct{}, deadline time.Time) bool {
	if !begun.Load() {
		return true
	}

	select {
	case <-ended:
		return true
	default:
	}

	left := time.Until(deadline)

	logger.Info("an uninstall is under way, so the shutdown waits for it to end",
		logid.ShutdownUninstallWaiting.Field(),
		zap.Duration("at_most", left))

	timer := time.NewTimer(left)
	defer timer.Stop()

	select {
	case <-ended:
		return true
	case <-timer.C:
	}

	logger.Error("the uninstall did not end within the time a shutdown is given, so this process ends "+
		"with it unfinished. Files of the installation and its service registration may be left",
		logid.ShutdownUninstallTimedOut.Field())

	return false
}

// endOfShutdown says what follows the ordered shutdown: whether this program
// is run again in place of this process, and whether the process ends as the
// uninstall on the Settings screen ends it.
//
// An uninstall that got past its password decides, whatever the select woke
// up to. The restart and the uninstall each wait three seconds after their
// answer before they close their channel, so a restart pressed just before an
// uninstall is the one the select sees, and running this program again then
// would start an empty installation on the files the uninstall removed. A
// signal or a stop from the service manager that arrived during an uninstall
// ends it the same way, since the installation is gone either way.
//
// A stop that arrived after the restart was asked for wins over the restart.
// Whoever sent it waits for this process to end, and exec keeps the process:
// systemd would wait out its stop timeout and kill the program that was run
// again, tunnels and all.
func endOfShutdown(restartAsked bool, stopAsked bool, uninstallBegun bool) (runAgain bool, uninstalled bool) {
	if uninstallBegun {
		return false, true
	}

	return restartAsked && !stopAsked, false
}

// stopAskedMeanwhile answers what asked this process to stop since the select
// at the end of serve woke up to something else, and nothing where nothing
// did. It does not wait.
//
// The signals are let go of before the channel is looked at. signal.Stop
// returns once every signal that has arrived is in the channel, and one that
// arrives after it ends the process on the spot, which is what it asks for and
// costs nothing by then, since the shutdown is over. Looked at with the
// signals still taken over, one that arrived between the look and the exec
// would go down with the image it was delivered to.
func stopAskedMeanwhile(signals chan os.Signal, serviceStop <-chan struct{}) string {
	signal.Stop(signals)

	select {
	case sig := <-signals:
		return sig.String()
	case <-serviceStop:
		return "service manager stop"
	default:
		return ""
	}
}

// finishRestart runs this program again in place of this process.
//
// It is called only once the ordered shutdown above has ended. The port is free
// by then, which is the one thing the image that replaces this process cannot
// do without: it binds the same port a moment later.
//
// A platform without exec ends here instead. The process goes down in order and
// what starts it again, if anything does, is whatever supervises it. The screen
// was told which of the two this is before the operator pressed anything.
func finishRestart(logger *zap.Logger, apiPort int) {
	if !canReexec() {
		logger.Info("the restart ends with this process. This platform cannot replace the "+
			"image of a running process, so starting this program again is left to whatever "+
			"supervises this service",
			logid.RestartEndsWithThisProcess.Field())

		return
	}

	logger.Info("the shutdown has ended and the port is free, so this process now runs this "+
		"program again with the arguments and the environment it was started with",
		logid.RestartRunningAgain.Field())

	// exec replaces the image of this process and runs no deferred call, so
	// what has been logged is written out here. Without this the last lines of
	// this process, the one above among them, are lost in the buffer.
	_ = logger.Sync()

	err := reexec(apiPort)

	// Only a failure comes back from that call. The logger is still the one of
	// this process, since nothing was replaced.
	logger.Error("failed to run this program again, so this process ends instead. A service "+
		"that is supervised is started again from here; one that was started by hand is not",
		logid.RestartExecFailed.Field(),
		zap.Error(err))

	// The exit code says the process did not end the way it meant to, which is
	// what a supervisor reads to decide whether to start it again.
	_ = logger.Sync()
	os.Exit(1)
}

// heldLocalPorts is every port on this machine that a local forward or a
// SOCKS5 proxy opens, which the port the API falls back to stays clear of. A
// proxy counts while it is switched on with a port, whether its Host is
// enabled or not, the way a local forward of a disabled Host counts: enabling
// the Host is what opens it.
func heldLocalPorts(db *gorm.DB) (map[int]bool, error) {
	var ports []int

	err := db.Model(&models.LocalForward{}).Pluck("local_port", &ports).Error
	if err != nil {
		return nil, err
	}

	var proxies []int

	err = db.Model(&models.Host{}).Where("socks_enabled = ? AND socks_port > 0", true).
		Pluck("socks_port", &proxies).Error
	if err != nil {
		return nil, err
	}

	held := make(map[int]bool, len(ports)+len(proxies))
	for _, p := range append(ports, proxies...) {
		held[p] = true
	}

	return held, nil
}
