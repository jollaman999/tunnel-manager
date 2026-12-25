package database

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// newTraceLogger returns a gorm logger at level together with the record of
// everything it writes, so a call can be judged by its output alone. The
// observer is opened at Debug so that no entry is dropped before it is seen.
func newTraceLogger(level gormlogger.LogLevel) (*zapGormLogger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)

	return &zapGormLogger{logger: zap.New(core), level: level}, logs
}

// statement stands in for the callback gorm hands to Trace.
func statement(sql string, rows int64) func() (string, int64) {
	return func() (string, int64) {
		return sql, rows
	}
}

// onlyEntry fails unless exactly one line was logged, since a branch that fires
// twice or not at all is as wrong as one that logs the wrong thing.
func onlyEntry(t *testing.T, logs *observer.ObservedLogs) observer.LoggedEntry {
	t.Helper()

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("expected one log entry, got %d: %v", len(entries), entries)
	}

	return entries[0]
}

func requireNothingLogged(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()

	if entries := logs.All(); len(entries) != 0 {
		t.Fatalf("expected nothing to be logged, got %d entries: %v", len(entries), entries)
	}
}

func requireField(t *testing.T, entry observer.LoggedEntry, key string, want interface{}) {
	t.Helper()

	fields := entry.ContextMap()

	got, ok := fields[key]
	if !ok {
		t.Fatalf("the %q field is missing from %v", key, fields)
	}

	if got != want {
		t.Fatalf("the %q field is %v, want %v", key, got, want)
	}
}

// levelName keeps the subtest names readable, as the gorm levels are plain ints.
func levelName(level gormlogger.LogLevel) string {
	switch level {
	case gormlogger.Silent:
		return "silent"
	case gormlogger.Error:
		return "error"
	case gormlogger.Warn:
		return "warn"
	case gormlogger.Info:
		return "info"
	default:
		return fmt.Sprintf("level(%d)", level)
	}
}

// TestGormLogLevelKeepsStatementTracingToDebug pins the mapping down in both
// directions: only "debug" reaches Info, where gorm traces every statement, and
// anything unknown falls back to the quietest level rather than the loudest.
func TestGormLogLevelKeepsStatementTracingToDebug(t *testing.T) {
	cases := []struct {
		level string
		want  gormlogger.LogLevel
	}{
		{level: "debug", want: gormlogger.Info},
		{level: "info", want: gormlogger.Warn},
		{level: "warn", want: gormlogger.Warn},
		{level: "error", want: gormlogger.Error},
		{level: "fatal", want: gormlogger.Error},
		{level: "", want: gormlogger.Error},
		{level: "DEBUG", want: gormlogger.Error},
	}

	for _, test := range cases {
		t.Run(test.level, func(t *testing.T) {
			if got := gormLogLevel(test.level); got != test.want {
				t.Fatalf("gormLogLevel(%q) is %s, want %s", test.level, levelName(got), levelName(test.want))
			}
		})
	}
}

// TestLogModeLeavesTheOriginalLoggerUntouched holds the copy in LogMode. gorm
// calls LogMode per session, so a logger that changed itself would drag the
// level of one session into every other one.
func TestLogModeLeavesTheOriginalLoggerUntouched(t *testing.T) {
	original, logs := newTraceLogger(gormlogger.Silent)

	copied, ok := original.LogMode(gormlogger.Info).(*zapGormLogger)
	if !ok {
		t.Fatalf("LogMode did not return a *zapGormLogger")
	}

	if copied == original {
		t.Fatalf("LogMode returned the original logger instead of a copy")
	}

	if original.level != gormlogger.Silent {
		t.Fatalf("the original level became %s, want %s",
			levelName(original.level), levelName(gormlogger.Silent))
	}

	if copied.level != gormlogger.Info {
		t.Fatalf("the copied level is %s, want %s",
			levelName(copied.level), levelName(gormlogger.Info))
	}

	// The copy must still write where the original writes, and the original
	// must stay silent now that the copy is louder.
	copied.Trace(context.Background(), time.Now(), statement("SELECT 1", 1), nil)
	original.Trace(context.Background(), time.Now(), statement("SELECT 2", 1), nil)

	entry := onlyEntry(t, logs)
	requireField(t, entry, "sql", "SELECT 1")
}

// TestInfoWarnErrorAreDroppedBelowTheirLevel walks every level so that a
// comparison turned the wrong way shows up as a line that should not be there.
func TestInfoWarnErrorAreDroppedBelowTheirLevel(t *testing.T) {
	cases := []struct {
		level     gormlogger.LogLevel
		wantInfo  bool
		wantWarn  bool
		wantError bool
	}{
		{level: gormlogger.Silent},
		{level: gormlogger.Error, wantError: true},
		{level: gormlogger.Warn, wantWarn: true, wantError: true},
		{level: gormlogger.Info, wantInfo: true, wantWarn: true, wantError: true},
	}

	for _, test := range cases {
		t.Run(levelName(test.level), func(t *testing.T) {
			calls := []struct {
				name  string
				write func(logger *zapGormLogger)
				zap   zapcore.Level
				want  bool
			}{
				{
					name:  "info",
					write: func(l *zapGormLogger) { l.Info(context.Background(), "rows %d", 3) },
					zap:   zapcore.InfoLevel,
					want:  test.wantInfo,
				},
				{
					name:  "warn",
					write: func(l *zapGormLogger) { l.Warn(context.Background(), "rows %d", 3) },
					zap:   zapcore.WarnLevel,
					want:  test.wantWarn,
				},
				{
					name:  "error",
					write: func(l *zapGormLogger) { l.Error(context.Background(), "rows %d", 3) },
					zap:   zapcore.ErrorLevel,
					want:  test.wantError,
				},
			}

			for _, call := range calls {
				t.Run(call.name, func(t *testing.T) {
					logger, logs := newTraceLogger(test.level)
					call.write(logger)

					if !call.want {
						requireNothingLogged(t, logs)
						return
					}

					entry := onlyEntry(t, logs)
					if entry.Level != call.zap {
						t.Fatalf("the entry is at %s, want %s", entry.Level, call.zap)
					}

					// The arguments gorm passes belong in the message.
					if entry.Message != "rows 3" {
						t.Fatalf("the message is %q, want %q", entry.Message, "rows 3")
					}
				})
			}
		})
	}
}

// TestSilentTraceLogsNothingAndBuildsNoStatement covers the early return. The
// callback renders the SQL, so it must not be called either.
func TestSilentTraceLogsNothingAndBuildsNoStatement(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Silent)

	built := false
	fc := func() (string, int64) {
		built = true
		return "SELECT 1", 1
	}

	// A failing and slow query, which every other level would report.
	logger.Trace(context.Background(), time.Now().Add(-time.Second), fc, errors.New("connection reset"))

	requireNothingLogged(t, logs)

	if built {
		t.Fatalf("the statement was rendered even though the logger is silent")
	}
}

// TestRecordNotFoundIsNotLoggedAsAFailedQuery is the reason the exception is
// there: "no rows" is how a lookup reports an absent row, so every such lookup
// would otherwise leave an error line behind.
func TestRecordNotFoundIsNotLoggedAsAFailedQuery(t *testing.T) {
	for _, level := range []gormlogger.LogLevel{gormlogger.Error, gormlogger.Warn, gormlogger.Info} {
		t.Run(levelName(level), func(t *testing.T) {
			logger, logs := newTraceLogger(level)

			logger.Trace(context.Background(), time.Now(),
				statement("SELECT * FROM `users` WHERE `username` = 'nobody'", 0),
				gormlogger.ErrRecordNotFound)

			for _, entry := range logs.All() {
				if entry.Level >= zapcore.ErrorLevel || entry.Message == "query failed" {
					t.Fatalf("a missing row was logged as %q at %s", entry.Message, entry.Level)
				}
			}
		})
	}
}

// TestWrappedRecordNotFoundIsNotLoggedAsAFailedQuery covers the same exception
// for an error that carries the sentinel further down the chain, which is what
// a comparison against the sentinel alone would miss.
func TestWrappedRecordNotFoundIsNotLoggedAsAFailedQuery(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Warn)

	wrapped := fmt.Errorf("find user: %w", gormlogger.ErrRecordNotFound)

	logger.Trace(context.Background(), time.Now(), statement("SELECT 1", 0), wrapped)

	requireNothingLogged(t, logs)
}

// TestAFailedQueryIsLoggedWithTheStatement keeps the fields that make an error
// line worth reading.
func TestAFailedQueryIsLoggedWithTheStatement(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Warn)

	failure := errors.New("connection reset by peer")

	logger.Trace(context.Background(), time.Now().Add(-50*time.Millisecond),
		statement("UPDATE `hosts` SET `enabled` = true", 2), failure)

	entry := onlyEntry(t, logs)

	if entry.Level != zapcore.ErrorLevel {
		t.Fatalf("the entry is at %s, want %s", entry.Level, zapcore.ErrorLevel)
	}

	if entry.Message != "query failed" {
		t.Fatalf("the message is %q, want %q", entry.Message, "query failed")
	}

	requireField(t, entry, "sql", "UPDATE `hosts` SET `enabled` = true")
	requireField(t, entry, "rows", int64(2))
	// zap keeps the error under its own key, rendered as its message.
	requireField(t, entry, "error", failure.Error())

	elapsed, ok := entry.ContextMap()["elapsed_ms"].(float64)
	if !ok {
		t.Fatalf("the elapsed_ms field is missing from %v", entry.ContextMap())
	}

	if elapsed < 50 {
		t.Fatalf("elapsed_ms is %v, want at least 50", elapsed)
	}
}

// TestAFailedQueryIsReportedBeforeItIsReportedAsSlow holds the order of the
// branches. A query that failed after a long wait has to be reported as a
// failure, since the failure is the part that has to be acted on.
func TestAFailedQueryIsReportedBeforeItIsReportedAsSlow(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Info)

	logger.Trace(context.Background(), time.Now().Add(-5*slowQueryThreshold),
		statement("SELECT * FROM `tunnels`", 0), errors.New("connection reset by peer"))

	entry := onlyEntry(t, logs)

	if entry.Message != "query failed" {
		t.Fatalf("the message is %q, want %q", entry.Message, "query failed")
	}
}

// TestASlowQueryIsLoggedWithTheThresholdItPassed checks the warning and the
// threshold that goes with it, so the reader can tell what "slow" meant. The
// elapsed time comes from a begin in the past, so nothing here has to wait.
func TestASlowQueryIsLoggedWithTheThresholdItPassed(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Warn)

	logger.Trace(context.Background(), time.Now().Add(slowQueryThreshold*-2),
		statement("SELECT * FROM `service_ports`", 7), nil)

	entry := onlyEntry(t, logs)

	if entry.Level != zapcore.WarnLevel {
		t.Fatalf("the entry is at %s, want %s", entry.Level, zapcore.WarnLevel)
	}

	if entry.Message != "slow query" {
		t.Fatalf("the message is %q, want %q", entry.Message, "slow query")
	}

	requireField(t, entry, "sql", "SELECT * FROM `service_ports`")
	requireField(t, entry, "rows", int64(7))
	requireField(t, entry, "slow_threshold_ms", float64(200))

	elapsed, ok := entry.ContextMap()["elapsed_ms"].(float64)
	if !ok {
		t.Fatalf("the elapsed_ms field is missing from %v", entry.ContextMap())
	}

	if elapsed <= 200 {
		t.Fatalf("elapsed_ms is %v, want more than the 200 threshold", elapsed)
	}
}

// TestAQueryUnderTheThresholdIsNotSlow guards the comparison itself, which a
// test that only feeds in slow queries would leave open.
func TestAQueryUnderTheThresholdIsNotSlow(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Warn)

	logger.Trace(context.Background(), time.Now().Add(-slowQueryThreshold/2),
		statement("SELECT * FROM `hosts`", 1), nil)

	requireNothingLogged(t, logs)
}

// TestASlowQueryIsNotReportedAtTheErrorLevel is the level check in the slow
// branch: at "error" the setup asked for failed queries alone.
func TestASlowQueryIsNotReportedAtTheErrorLevel(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Error)

	logger.Trace(context.Background(), time.Now().Add(slowQueryThreshold*-2),
		statement("SELECT * FROM `service_ports`", 7), nil)

	requireNothingLogged(t, logs)
}

// TestEveryStatementIsTracedAtDebug covers the last branch. The line goes out
// at zap's Debug even though gorm calls the level Info, which is what keeps
// statement tracing tied to the application "debug" level.
func TestEveryStatementIsTracedAtDebug(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Info)

	logger.Trace(context.Background(), time.Now(), statement("SELECT * FROM `hosts`", 3), nil)

	entry := onlyEntry(t, logs)

	if entry.Level != zapcore.DebugLevel {
		t.Fatalf("the entry is at %s, want %s", entry.Level, zapcore.DebugLevel)
	}

	if entry.Message != "query" {
		t.Fatalf("the message is %q, want %q", entry.Message, "query")
	}

	requireField(t, entry, "sql", "SELECT * FROM `hosts`")
	requireField(t, entry, "rows", int64(3))

	if _, ok := entry.ContextMap()["elapsed_ms"].(float64); !ok {
		t.Fatalf("the elapsed_ms field is missing from %v", entry.ContextMap())
	}

	// The threshold only belongs on a line that reports a slow query.
	if _, ok := entry.ContextMap()["slow_threshold_ms"]; ok {
		t.Fatalf("a plain query carries slow_threshold_ms: %v", entry.ContextMap())
	}
}

// TestAPlainQueryIsNotTracedBelowDebug is the other half: at "info" and "warn"
// the log must not fill up with every statement that ran.
func TestAPlainQueryIsNotTracedBelowDebug(t *testing.T) {
	for _, level := range []gormlogger.LogLevel{gormlogger.Error, gormlogger.Warn} {
		t.Run(levelName(level), func(t *testing.T) {
			logger, logs := newTraceLogger(level)

			logger.Trace(context.Background(), time.Now(), statement("SELECT 1", 1), nil)

			requireNothingLogged(t, logs)
		})
	}
}

// newTestDatabase opens a database under a directory of the test that does not
// exist yet, so every test also walks the path that a first startup takes.
func newTestDatabase(t *testing.T) (*gorm.DB, string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")
	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("failed to open the database at %s: %v", path, err)
	}

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db, path
}

// tableNames returns the tables the database holds, leaving out the ones SQLite
// keeps for itself.
func tableNames(t *testing.T, db *gorm.DB) []string {
	t.Helper()

	var names []string
	err := db.Raw("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").
		Scan(&names).Error
	if err != nil {
		t.Fatalf("failed to read the table list: %v", err)
	}

	sort.Strings(names)

	return names
}

// TestNewDatabaseBuildsTheFileUnderADirectoryThatIsNotThereYet covers the first
// startup of a fresh install. SQLite creates the database file but not the
// directories above it, so a path that does not exist yet would otherwise fail
// to open with nothing created and nothing said about the directory.
func TestNewDatabaseBuildsTheFileUnderADirectoryThatIsNotThereYet(t *testing.T) {
	db, path := newTestDatabase(t)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("the database file was not created: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("the database file at %s is empty", path)
	}

	want := []string{"api_tokens", "host_jumps", "host_service_ports", "hosts", "local_forwards", "service_ports", "settings", "tls_certificates", "tunnels", "user"}
	got := tableNames(t, db)

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the tables are %v, want %v", got, want)
	}
}

// TestNewDatabaseReportsTheResolvedPath holds that the absolute path is what is
// logged. A configured path may be relative, and a relative path is read against
// the working directory, which differs between running from the repository, from
// the container and from systemd, so the value as written names no file.
func TestNewDatabaseReportsTheResolvedPath(t *testing.T) {
	dir := t.TempDir()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("failed to read the working directory: %v", err)
	}

	err = os.Chdir(dir)
	if err != nil {
		t.Fatalf("failed to move into %s: %v", dir, err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(wd)
	})

	core, logs := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(filepath.Join("state", "tunnel-manager.db"), zap.New(core), "error")
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	entries := logs.FilterMessage("opened the database").All()
	if len(entries) != 1 {
		t.Fatalf("the open was logged %d times, want once: %v", len(entries), logs.AllUntimed())
	}

	logged, ok := entries[0].ContextMap()["path"].(string)
	if !ok {
		t.Fatalf("the path is missing from %v", entries[0].ContextMap())
	}

	if !filepath.IsAbs(logged) {
		t.Fatalf("the logged path %q is relative, so it names no file on its own", logged)
	}

	// The symlink is resolved on both sides because the temporary directory of
	// a test is reached through one on macOS.
	wantDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("failed to resolve %s: %v", dir, err)
	}
	gotDir, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(logged)))
	if err != nil {
		t.Fatalf("failed to resolve %s: %v", logged, err)
	}

	if gotDir != wantDir {
		t.Fatalf("the logged path is %q, want it under %q", logged, wantDir)
	}
}

// TestNewDatabaseWrapsAnOpenFailure checks what the caller gets when the path
// cannot be opened as a database. The startup has nothing to retry here, so the
// reason has to travel back whole.
func TestNewDatabaseWrapsAnOpenFailure(t *testing.T) {
	// A directory is a path that exists and that SQLite cannot open as a
	// database file, which is what an operator hits by pointing database.path
	// at a directory.
	path := t.TempDir()

	core, logs := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err == nil {
		t.Fatalf("a directory produced a usable handle: %v", db)
	}
	if db != nil {
		t.Fatalf("a handle was returned along with the error: %v", db)
	}
	if !strings.HasPrefix(err.Error(), "failed to open the database: ") {
		t.Fatalf("the error is %q, want it wrapped as an open failure", err)
	}
	if errors.Unwrap(err) == nil {
		t.Fatalf("the error %q does not carry what the driver reported", err)
	}

	// The returned error is what reports the failure: the caller logs it with
	// its own id. gorm stopped logging a failed open itself in v1.30.0, when it
	// began returning early from a dialector that fails to initialize, which is
	// where the SQLite driver first touches the file. Whatever gorm does log has
	// to go through the logger it was handed, the one built here, and so come
	// out under the "gorm" name rather than going to stderr on its own.
	for _, entry := range logs.All() {
		if entry.LoggerName != "gorm" {
			t.Fatalf("an entry came out under %q, want %q", entry.LoggerName, "gorm")
		}
	}
}

// TestNewDatabaseRefusesAPathWithAQuestionMark is a path the driver would cut
// at the question mark, opening another file, open to everybody, under the name
// that is left. It is refused with nothing made, neither that file nor the
// directories.
func TestNewDatabaseRefusesAPathWithAQuestionMark(t *testing.T) {
	for _, named := range []string{"a?b.db", "a?mode=memory", filepath.Join("a?b", "tm.db"), filepath.Join("new", "a?b.db")} {
		t.Run(named, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, named)

			db, _, err := NewDatabase(path, zap.NewNop(), "error")
			if err == nil {
				sqlDB, dbErr := db.DB()
				if dbErr == nil {
					_ = sqlDB.Close()
				}

				t.Errorf("%q was opened", path)
			} else {
				opened, _, _ := strings.Cut(path, "?")
				if !strings.Contains(err.Error(), "question mark") ||
					!strings.Contains(err.Error(), strconv.Quote(opened)) {
					t.Errorf("the refusal is %q, want it to say why and to name %q", err, opened)
				}
			}

			left, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("failed to list %s: %v", dir, err)
			}

			for _, entry := range left {
				t.Errorf("%q was made", entry.Name())
			}
		})
	}
}

// TestNewDatabaseOpensThePathItIsGiven holds the other characters an address
// gives a meaning to, to being part of the name here.
func TestNewDatabaseOpensThePathItIsGiven(t *testing.T) {
	for _, named := range []string{"a#b.db", "a%3Fb.db", "a&b=c.db", "file:a.db", ":memory:"} {
		t.Run(named, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.Contains(named, ":") {
				t.Skip("Windows takes no colon in a file name")
			}

			path := filepath.Join(t.TempDir(), named)

			db, _, err := NewDatabase(path, zap.NewNop(), "error")
			if err != nil {
				t.Fatalf("failed to open %q: %v", path, err)
			}
			t.Cleanup(func() {
				sqlDB, err := db.DB()
				if err == nil {
					_ = sqlDB.Close()
				}
			})

			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("the database is not at the path given: %v", err)
			}

			if info.Size() == 0 {
				t.Errorf("%q is empty, so what was opened is another file", path)
			}
		})
	}
}

// TestTheDSNCarriesThePragmas reads the parameters back out of the assembled
// DSN. They only reach the driver as text, so a name it does not know would be
// dropped without a word and leave the database in the mode it was made with.
func TestTheDSNCarriesThePragmas(t *testing.T) {
	dsn := sqliteDSN("/var/lib/tunnel-manager/tunnel-manager.db")

	path, params, found := strings.Cut(dsn, "?")
	if !found {
		t.Fatalf("the DSN %q carries no parameters", dsn)
	}
	if path != "/var/lib/tunnel-manager/tunnel-manager.db" {
		t.Fatalf("the DSN points at %q, want the path it was given", path)
	}

	want := []string{"_pragma=journal_mode(WAL)", fmt.Sprintf("_pragma=busy_timeout(%d)", busyTimeout.Milliseconds())}
	for _, param := range want {
		if !strings.Contains(params, param) {
			t.Fatalf("the DSN %q is missing %s", dsn, param)
		}
	}
}

// TestThePragmasReachTheConnection is the other half: the DSN carrying them
// proves nothing unless the connection came up with them. Both are read back
// from the open database.
func TestThePragmasReachTheConnection(t *testing.T) {
	db, _ := newTestDatabase(t)

	var journalMode string
	err := db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error
	if err != nil {
		t.Fatalf("failed to read the journal mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("the journal mode is %q, want wal", journalMode)
	}

	var busy int64
	err = db.Raw("PRAGMA busy_timeout").Scan(&busy).Error
	if err != nil {
		t.Fatalf("failed to read the busy timeout: %v", err)
	}
	if busy != busyTimeout.Milliseconds() {
		t.Fatalf("the busy timeout is %d ms, want %d", busy, busyTimeout.Milliseconds())
	}
}

// writeSpan is when one write transaction started and when it ended.
type writeSpan struct {
	start time.Time
	end   time.Time
}

// runTwoWriteTransactions sends two transactions at the same Host row at once,
// each holding the row for hold, and reports when each of them ran and what it
// came back with. Each one changes a field of its own, so a write that was lost
// shows up as a field that stayed empty.
func runTwoWriteTransactions(t *testing.T, db *gorm.DB, hold time.Duration) ([]writeSpan, []error) {
	t.Helper()

	err := db.Create(&models.Host{Address: "192.0.2.10", Port: 22, User: "root", Password: "x"}).Error
	if err != nil {
		t.Fatalf("failed to store the Host the writes act on: %v", err)
	}

	spans := make([]writeSpan, 2)
	errs := make([]error, 2)

	var wg sync.WaitGroup

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = db.Transaction(func(tx *gorm.DB) error {
				spans[i].start = time.Now()

				var host models.Host
				err := tx.First(&host, 1).Error
				if err != nil {
					spans[i].end = time.Now()
					return err
				}

				// The transaction is held open on purpose, so that two of them
				// running at once cannot be missed for want of time.
				time.Sleep(hold)

				if i == 0 {
					host.Description = "first"
				} else {
					host.User = "second"
				}

				err = tx.Save(&host).Error
				spans[i].end = time.Now()

				return err
			})
		}(i)
	}

	wg.Wait()

	return spans, errs
}

func spansOverlap(spans []writeSpan) bool {
	return spans[0].start.Before(spans[1].end) && spans[1].start.Before(spans[0].end)
}

// TestOneConnectionPutsTheWritesInAQueue is what stands in for the row lock
// that was removed. SQLite takes one writer at a time, and gorm leaves
// SELECT ... FOR UPDATE out of SQLite SQL without a word, so the pool of one
// connection that NewDatabase opens is the only thing holding two write
// transactions apart.
//
// The control below shows what the same two transactions do without it: they
// run at the same time, one of them is refused with "database is locked", and
// the change it carried is gone.
func TestOneConnectionPutsTheWritesInAQueue(t *testing.T) {
	const hold = 150 * time.Millisecond

	db, _ := newTestDatabase(t)

	spans, errs := runTwoWriteTransactions(t, db, hold)

	if spansOverlap(spans) {
		t.Fatalf("the two write transactions ran at the same time: %v", spans)
	}

	for i, err := range errs {
		if err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
	}

	var host models.Host
	err := db.First(&host, 1).Error
	if err != nil {
		t.Fatalf("failed to read the Host back: %v", err)
	}

	if host.Description != "first" {
		t.Errorf("the description is %q, want the first write to have landed", host.Description)
	}
	if host.User != "second" {
		t.Errorf("the user is %q, want the second write to have landed", host.User)
	}

	t.Logf("overlap=%v errs=%v description=%q user=%q",
		spansOverlap(spans), errs, host.Description, host.User)
}

// TestWithoutTheSingleConnectionTheWritesCollide is the control. It opens the
// same file with the same pragmas and leaves the pool unbounded, which is the
// state the code would be in if SetMaxOpenConns(1) were dropped.
func TestWithoutTheSingleConnectionTheWritesCollide(t *testing.T) {
	const hold = 150 * time.Millisecond

	path := filepath.Join(t.TempDir(), "tunnel-manager.db")

	db, err := gorm.Open(sqlite.Open(sqliteDSN(path)), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	err = db.AutoMigrate(&models.Host{})
	if err != nil {
		t.Fatalf("failed to migrate: %v", err)
	}

	spans, errs := runTwoWriteTransactions(t, db, hold)

	if !spansOverlap(spans) {
		t.Skipf("the two transactions did not run at the same time, so there was nothing to collide: %v", spans)
	}

	refused := 0
	for _, err := range errs {
		if err != nil && strings.Contains(err.Error(), "database is locked") {
			refused++
		}
	}

	if refused == 0 {
		t.Fatalf("no write was refused although the two ran at the same time: %v", errs)
	}

	var host models.Host
	err = db.First(&host, 1).Error
	if err != nil {
		t.Fatalf("failed to read the Host back: %v", err)
	}

	t.Logf("overlap=%v errs=%v description=%q user=%q",
		spansOverlap(spans), errs, host.Description, host.User)
}

// newObservedDatabase opens a database together with the handle its logger
// follows and the record of what that logger writes. It is what the tests below
// need that newTestDatabase does not hand back: the level is what is under
// test, and it is judged by the lines that came out of a real query.
func newObservedDatabase(t *testing.T, level string) (*gorm.DB, *LogLevel, *observer.ObservedLogs) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")
	core, logs := observer.New(zapcore.DebugLevel)

	db, handle, err := NewDatabase(path, zap.New(core), level)
	if err != nil {
		t.Fatalf("failed to open the database at %s: %v", path, err)
	}

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db, handle, logs
}

// tracedStatements counts the statements that were traced, which is the line
// the level under test decides on.
func tracedStatements(logs *observer.ObservedLogs) int {
	return logs.FilterMessage("query").Len()
}

// TestTheStoredLevelReachesALoggerThatIsAlreadyInUse is the whole point of the
// handle. The logger is built once, at startup, and the level is stored later
// from the Settings screen, so a level that only counted at build time would
// leave the screen promising something that does not happen.
func TestTheStoredLevelReachesALoggerThatIsAlreadyInUse(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	handle := NewLogLevel("info")
	logger := &zapGormLogger{logger: zap.New(core), level: gormLogLevel("info"), shared: handle}

	logger.Trace(context.Background(), time.Now(), statement("SELECT 1", 1), nil)
	if traced := tracedStatements(logs); traced != 0 {
		t.Fatalf("%d statements were traced at info, want none", traced)
	}

	handle.Set("debug")

	logger.Trace(context.Background(), time.Now(), statement("SELECT 2", 1), nil)
	if traced := tracedStatements(logs); traced != 1 {
		t.Fatalf("%d statements were traced after debug was stored, want one", traced)
	}

	handle.Set("info")

	logger.Trace(context.Background(), time.Now(), statement("SELECT 3", 1), nil)
	if traced := tracedStatements(logs); traced != 1 {
		t.Fatalf("%d statements were traced after info was stored again, want the one from before", traced)
	}
}

// TestLogModeKeepsTheLevelItWasAskedFor is the other half of the handle. A
// session that asked for a level (db.Debug() is that call) has to stay at it,
// so the copy stops following the handle while the logger it was copied from
// keeps following it.
func TestLogModeKeepsTheLevelItWasAskedFor(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	handle := NewLogLevel("info")
	original := &zapGormLogger{logger: zap.New(core), level: gormLogLevel("info"), shared: handle}

	pinned, ok := original.LogMode(gormlogger.Info).(*zapGormLogger)
	if !ok {
		t.Fatalf("LogMode did not return a *zapGormLogger")
	}

	if pinned.shared != nil {
		t.Fatalf("the copy still follows the handle, so the level it was asked for can be taken away")
	}

	if original.shared != handle {
		t.Fatalf("the original stopped following the handle")
	}

	// Storing the quietest level must not silence a session that asked to see
	// its statements.
	handle.Set("error")

	pinned.Trace(context.Background(), time.Now(), statement("SELECT 1", 1), nil)
	if traced := tracedStatements(logs); traced != 1 {
		t.Fatalf("%d statements were traced by the pinned copy, want one", traced)
	}

	original.Trace(context.Background(), time.Now(), statement("SELECT 2", 1), nil)
	if traced := tracedStatements(logs); traced != 1 {
		t.Fatalf("the original traced a statement at the stored level error")
	}
}

// TestTheHandleChangesWhatARealQueryWrites runs the same query at both levels
// through gorm itself. The test above builds the logger by hand, and this one
// answers whether the handle is where gorm actually reads the level from.
func TestTheHandleChangesWhatARealQueryWrites(t *testing.T) {
	db, handle, logs := newObservedDatabase(t, "info")

	var hosts []models.Host

	err := db.Find(&hosts).Error
	if err != nil {
		t.Fatalf("the query failed: %v", err)
	}
	if traced := tracedStatements(logs); traced != 0 {
		t.Fatalf("%d statements were traced at info, want none", traced)
	}

	handle.Set("debug")

	err = db.Find(&hosts).Error
	if err != nil {
		t.Fatalf("the query failed: %v", err)
	}

	traced := tracedStatements(logs)
	if traced == 0 {
		t.Fatalf("no statement was traced after debug was stored")
	}

	handle.Set("info")

	err = db.Find(&hosts).Error
	if err != nil {
		t.Fatalf("the query failed: %v", err)
	}
	if after := tracedStatements(logs); after != traced {
		t.Fatalf("%d statements were traced after info was stored again, want the %d from before",
			after, traced)
	}
}

// TestTheLevelCanBeChangedWhileQueriesRun is why the level is an atomic rather
// than a plain field. The save arrives on the goroutine that serves the request
// while queries run on others, so the two meet on every save, and a field
// written from one goroutine and read from another is a data race whatever the
// values happen to be.
//
// The writer keeps flipping the level until the readers have run all their
// queries, rather than flipping a fixed number of times: a loop that is over
// before the first query is issued never overlaps with one, and a test that
// does not overlap reports nothing. Run with -race.
func TestTheLevelCanBeChangedWhileQueriesRun(t *testing.T) {
	db, handle, _ := newObservedDatabase(t, "info")

	const readers = 4
	const queriesPerReader = 25

	var wg sync.WaitGroup

	wg.Add(readers)
	for reader := 0; reader < readers; reader++ {
		go func() {
			defer wg.Done()

			for query := 0; query < queriesPerReader; query++ {
				var hosts []models.Host
				_ = db.Find(&hosts).Error
			}
		}()
	}

	done := make(chan struct{})
	written := make(chan struct{})

	go func() {
		defer close(written)

		for {
			select {
			case <-done:
				return
			default:
			}

			handle.Set("debug")
			handle.Set("info")
		}
	}()

	wg.Wait()
	close(done)
	<-written
}

// TestNewDatabaseKeepsTheHostsThatAreAlreadyStored is the migration this
// installation is carried through when the private key columns arrive. The
// table it is run against is the one the earlier versions built: a password
// that is NOT NULL and no column for a key.
//
// What it holds is that a row written by the version before this one is still
// there afterwards, with the password it was stored with, and that the columns
// the key needs were added rather than the table being rebuilt empty. A
// migration that drops a Host takes down every tunnel of that Host, and the
// password it held exists nowhere else.
func TestNewDatabaseKeepsTheHostsThatAreAlreadyStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")

	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil {
		t.Fatalf("failed to create the directory of the database: %v", err)
	}

	// The table as the version before this one created it, written out rather
	// than migrated from an old model, because that model is gone from the
	// source and the shape it left behind is what a running installation holds.
	old, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	statements := []string{
		"CREATE TABLE `hosts` (`id` integer PRIMARY KEY AUTOINCREMENT," +
			"`ip` text NOT NULL,`port` integer NOT NULL,`user` text NOT NULL," +
			"`password` text NOT NULL,`description` text,`enabled` numeric DEFAULT true," +
			"`created_at` datetime,`updated_at` datetime)",
		"CREATE UNIQUE INDEX `idx_hosts_ip` ON `hosts`(`ip`)",
		"INSERT INTO `hosts` (`ip`,`port`,`user`,`password`,`description`,`enabled`," +
			"`created_at`,`updated_at`) VALUES ('192.0.2.10',22,'operator'," +
			"'tmenc:v1:the-sealed-password-of-the-test','a host of the version before'," +
			"true,'2026-09-01 00:00:00','2026-09-01 00:00:00')",
	}

	for _, sql := range statements {
		err = old.Exec(sql).Error
		if err != nil {
			t.Fatalf("failed to build the old table: %v", err)
		}
	}

	oldDB, err := old.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = oldDB.Close()
	if err != nil {
		t.Fatalf("failed to close the old handle: %v", err)
	}

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	var hosts []models.Host
	err = db.Find(&hosts).Error
	if err != nil {
		t.Fatalf("failed to read the Hosts: %v", err)
	}

	if len(hosts) != 1 {
		t.Fatalf("%d Hosts are stored after the migration, want the one that was there", len(hosts))
	}

	host := hosts[0]

	if host.Address != "192.0.2.10" || host.User != "operator" || host.Port != 22 {
		t.Fatalf("the stored Host came back as %+v", host)
	}
	if host.Password != "tmenc:v1:the-sealed-password-of-the-test" {
		t.Fatal("the stored password of the Host did not survive the migration")
	}
	if !host.Enabled {
		t.Fatal("the Host was disabled by the migration")
	}
	if host.PrivateKey != "" || host.KeyPassphrase != "" {
		t.Fatal("the migration put something in the key columns of a Host that carries none")
	}
	if host.SocksEnabled || host.SocksPort != 0 || host.SocksBindScope != "" || host.SocksAllowedSources != "" {
		t.Fatalf("the migration gave a Host of the version before a SOCKS5 proxy: %+v", host)
	}

	// The new columns are there to be written, and the password may now be
	// left out: that is the Host registered with a key alone.
	err = db.Create(&models.Host{
		Address:       "192.0.2.11",
		Port:          22,
		User:          "operator",
		PrivateKey:    "tmenc:v1:the-sealed-key-of-the-test",
		KeyPassphrase: "tmenc:v1:the-sealed-passphrase-of-the-test",
		Enabled:       true,
	}).Error
	if err != nil {
		t.Fatalf("a Host with a key and no password was not stored: %v", err)
	}

	var withKey models.Host
	err = db.Where("address = ?", "192.0.2.11").First(&withKey).Error
	if err != nil {
		t.Fatalf("failed to read the Host back: %v", err)
	}
	if withKey.PrivateKey != "tmenc:v1:the-sealed-key-of-the-test" {
		t.Fatalf("the key came back as %q", withKey.PrivateKey)
	}
	if withKey.Password != "" {
		t.Fatalf("the password of a Host that carries none came back as %q", withKey.Password)
	}

	// The SOCKS5 scope is held to the two words on a table that was migrated
	// rather than created, the way the assignment scope is.
	err = db.Create(&models.Host{
		Address: "192.0.2.12", Port: 22, User: "operator", Enabled: true,
		SocksEnabled: true, SocksPort: 1080, SocksBindScope: "elsewhere",
	}).Error
	if err == nil || !strings.Contains(err.Error(), "chk_hosts_socks_bind_scope") {
		t.Fatalf("a Host with a SOCKS5 scope that is neither word was not refused by its constraint: %v", err)
	}
}

// newDatabaseFromBefore builds the database of an installation that ran before
// the assignments were stored: the Hosts and the service ports are there and
// the table that pairs them is not. It is written through the models rather
// than by hand because those two tables are unchanged by this migration, and
// what the test is about is the table that is missing.
func newDatabaseFromBefore(t *testing.T, hosts []models.Host, servicePorts []models.ServicePort) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")

	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil {
		t.Fatalf("failed to create the directory of the database: %v", err)
	}

	old, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	err = old.AutoMigrate(&models.Host{}, &models.ServicePort{}, &models.Tunnel{})
	if err != nil {
		t.Fatalf("failed to build the tables as they were: %v", err)
	}

	for i := range hosts {
		err = old.Create(&hosts[i]).Error
		if err != nil {
			t.Fatalf("failed to store the Host %s: %v", hosts[i].Address, err)
		}
	}

	for i := range servicePorts {
		err = old.Create(&servicePorts[i]).Error
		if err != nil {
			t.Fatalf("failed to store the service port %d: %v", servicePorts[i].LocalPort, err)
		}
	}

	sqlDB, err := old.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the old handle: %v", err)
	}

	return path
}

// openAndClose runs a startup against path and closes the handle again, so that
// a test can open the same file more than once the way restarting does.
func openAndClose(t *testing.T, path string) {
	t.Helper()

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the startup against %s failed: %v", path, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the handle: %v", err)
	}
}

// storedAssignments returns the pairs the database holds, read with SQL rather
// than through the model so that the test says what is in the table.
func storedAssignments(t *testing.T, db *gorm.DB) []string {
	t.Helper()

	var pairs []string
	err := db.Raw("SELECT host_id || ':' || sp_id FROM host_service_ports ORDER BY host_id, sp_id").
		Scan(&pairs).Error
	if err != nil {
		t.Fatalf("failed to read the assignments: %v", err)
	}

	return pairs
}

// TestTheFirstStartupAssignsEveryServicePortToEveryHost covers the upgrade of
// an installation that is running. Every Host carried every service port
// before the assignments were stored anywhere, so a table left empty would be
// read as "no Host carries anything" and would take every tunnel down.
func TestTheFirstStartupAssignsEveryServicePortToEveryHost(t *testing.T) {
	path := newDatabaseFromBefore(t,
		[]models.Host{
			{Address: "192.0.2.10", Port: 22, User: "operator", Enabled: true},
			// The second Host is disabled on purpose. Whether a Host runs
			// tunnels is decided where they are reconciled, and one left
			// without assignments here would come back from being enabled
			// with no tunnels at all.
			{Address: "192.0.2.11", Port: 22, User: "operator", Enabled: false},
		},
		[]models.ServicePort{
			{ServiceAddress: "198.51.100.20", ServicePort: 8080, LocalPort: 18080},
			{ServiceAddress: "198.51.100.20", ServicePort: 8081, LocalPort: 18081},
			{ServiceAddress: "198.51.100.21", ServicePort: 8080, LocalPort: 18082},
		},
	)

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	want := []string{"1:1", "1:2", "1:3", "2:1", "2:2", "2:3"}
	got := storedAssignments(t, db)

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the assignments are %v, want %v", got, want)
	}
}

// TestALaterStartupDoesNotPutBackARemovedAssignment is the other half of it.
// The table is filled once, on the startup that creates it, because filling it
// on every startup would undo what the operator took away, which is the whole
// of what the table is for.
func TestALaterStartupDoesNotPutBackARemovedAssignment(t *testing.T) {
	path := newDatabaseFromBefore(t,
		[]models.Host{
			{Address: "192.0.2.10", Port: 22, User: "operator", Enabled: true},
			{Address: "192.0.2.11", Port: 22, User: "operator", Enabled: true},
		},
		[]models.ServicePort{
			{ServiceAddress: "198.51.100.20", ServicePort: 8080, LocalPort: 18080},
			{ServiceAddress: "198.51.100.20", ServicePort: 8081, LocalPort: 18081},
			{ServiceAddress: "198.51.100.21", ServicePort: 8080, LocalPort: 18082},
		},
	)

	openAndClose(t, path)

	removing, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	err = removing.Exec("DELETE FROM host_service_ports WHERE host_id = 1 AND sp_id = 2").Error
	if err != nil {
		t.Fatalf("failed to remove an assignment: %v", err)
	}

	removingDB, err := removing.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = removingDB.Close()
	if err != nil {
		t.Fatalf("failed to close the handle: %v", err)
	}

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the second startup failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	want := []string{"1:1", "1:3", "2:1", "2:2", "2:3"}
	got := storedAssignments(t, db)

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the assignments are %v, want %v", got, want)
	}
}

// TestAFreshInstallIsAssignedNothingAndSaysNothing holds the startup of an
// install that has neither a Host nor a service port. There is nothing to
// assign, and nothing to report about having assigned it.
func TestAFreshInstallIsAssignedNothingAndSaysNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")
	core, logs := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the first startup of a fresh install failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	if pairs := storedAssignments(t, db); len(pairs) != 0 {
		t.Fatalf("a fresh install was given the assignments %v", pairs)
	}

	for _, entry := range logs.All() {
		if entry.Level >= zapcore.WarnLevel {
			t.Fatalf("the startup of a fresh install wrote %s: %s", entry.Level, entry.Message)
		}
		if strings.Contains(entry.Message, "assigned") {
			t.Fatalf("the startup of a fresh install reported an assignment: %s", entry.Message)
		}
	}
}

// TestTheAssignmentsAreWrittenInBatches holds that the rows do not go in one at
// a time. An installation stores every Host against every service port, so the
// rows multiply, and a statement per row is what that turns into on the very
// startup an upgrade is waiting on.
func TestTheAssignmentsAreWrittenInBatches(t *testing.T) {
	var hosts []models.Host
	for i := 0; i < 20; i++ {
		hosts = append(hosts, models.Host{
			Address: fmt.Sprintf("192.0.2.%d", i+10),
			Port:    22,
			User:    "operator",
			Enabled: true,
		})
	}

	var servicePorts []models.ServicePort
	for i := 0; i < 20; i++ {
		servicePorts = append(servicePorts, models.ServicePort{
			ServiceAddress: "198.51.100.20",
			ServicePort:    8080 + i,
			LocalPort:      18080 + i,
		})
	}

	path := newDatabaseFromBefore(t, hosts, servicePorts)
	core, logs := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "debug")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	var count int64
	err = db.Model(&models.HostServicePort{}).Count(&count).Error
	if err != nil {
		t.Fatalf("failed to count the assignments: %v", err)
	}
	if count != 400 {
		t.Fatalf("%d assignments are stored, want 400", count)
	}

	inserts := 0
	for _, entry := range logs.All() {
		sql, ok := entry.ContextMap()["sql"].(string)
		if ok && strings.Contains(sql, "INSERT INTO `host_service_ports`") {
			inserts++
		}
	}

	if inserts == 0 {
		t.Fatal("no insert into the assignment table was traced")
	}

	// 400 rows at assignmentBatchSize a statement. The test names the number
	// the size gives rather than a loose bound, so that a change to the size
	// is a change to be looked at.
	want := (400 + assignmentBatchSize - 1) / assignmentBatchSize
	if inserts != want {
		t.Fatalf("the 400 assignments took %d statements, want %d", inserts, want)
	}
}

// newDatabaseFromTheHostBindAddress builds the database of an installation
// running the release that kept one bind address per Host: the hosts table
// carries the column, and the assignments carry nothing about where their
// forwarded port is opened. It is written out in SQL rather than migrated from
// the models, because the column is gone from the source and the shape it left
// behind is what such an installation holds.
//
// Each Host is given one bind address and the assignments named beside it.
func newDatabaseFromTheHostBindAddress(t *testing.T, hosts map[uint]string, assignments [][2]uint) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")

	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil {
		t.Fatalf("failed to create the directory of the database: %v", err)
	}

	old, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	statements := []string{
		"CREATE TABLE `hosts` (`id` integer PRIMARY KEY AUTOINCREMENT," +
			"`ip` text NOT NULL,`port` integer NOT NULL,`user` text NOT NULL," +
			"`password` text,`private_key` text,`key_passphrase` text," +
			"`host_key` text,`pending_host_key` text,`bind_address` text," +
			"`description` text,`enabled` numeric,`created_at` datetime,`updated_at` datetime)",
		"CREATE UNIQUE INDEX `idx_hosts_ip` ON `hosts`(`ip`)",
		"CREATE TABLE `host_service_ports` (`host_id` integer NOT NULL," +
			"`sp_id` integer NOT NULL,`created_at` datetime," +
			"PRIMARY KEY (`host_id`,`sp_id`))",
	}

	for _, sql := range statements {
		err = old.Exec(sql).Error
		if err != nil {
			t.Fatalf("failed to build the tables as they were: %v", err)
		}
	}

	ids := make([]uint, 0, len(hosts))
	for id := range hosts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, id := range ids {
		err = old.Exec("INSERT INTO `hosts` (`id`,`ip`,`port`,`user`,`password`,`bind_address`,"+
			"`enabled`,`created_at`,`updated_at`) VALUES (?,?,22,'operator',"+
			"'tmenc:v1:the-sealed-password-of-the-test',?,true,"+
			"'2026-09-01 00:00:00','2026-09-01 00:00:00')",
			id, fmt.Sprintf("192.0.2.%d", id), hosts[id]).Error
		if err != nil {
			t.Fatalf("failed to store the Host %d: %v", id, err)
		}
	}

	for _, pair := range assignments {
		err = old.Exec("INSERT INTO `host_service_ports` (`host_id`,`sp_id`,`created_at`) "+
			"VALUES (?,?,'2026-09-01 00:00:00')", pair[0], pair[1]).Error
		if err != nil {
			t.Fatalf("failed to store the assignment %d:%d: %v", pair[0], pair[1], err)
		}
	}

	sqlDB, err := old.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the old handle: %v", err)
	}

	return path
}

// storedBindScopes returns what every assignment is open to, read with SQL so
// that the test says what is in the table. A row that was never written to
// holds NULL, which the model reads as the empty value, and both mean the
// wildcard.
func storedBindScopes(t *testing.T, db *gorm.DB) []string {
	t.Helper()

	var scopes []string
	err := db.Raw("SELECT host_id || ':' || sp_id || '=' || COALESCE(bind_scope,'') " +
		"FROM host_service_ports ORDER BY host_id, sp_id").Scan(&scopes).Error
	if err != nil {
		t.Fatalf("failed to read the bind scopes: %v", err)
	}

	return scopes
}

// TestTheHostBindAddressIsCarriedOntoEveryAssignmentOfThatHost is the upgrade
// of an installation that pinned a Host to loopback. The answer used to be one
// per Host and is now one per assignment, and a startup that added the column
// and stopped there would hand that Host back to every interface it has,
// without anybody asking for it.
//
// A Host that was on a wildcard, on an address of one of its interfaces, or on
// nothing at all comes out on the wildcard, which is what the empty value in
// the new column already means, so nothing is written for those.
func TestTheHostBindAddressIsCarriedOntoEveryAssignmentOfThatHost(t *testing.T) {
	path := newDatabaseFromTheHostBindAddress(t,
		map[uint]string{
			1: "127.0.0.1",
			2: "::1",
			3: "0.0.0.0",
			// An address of one interface of the machine. It is no longer
			// something that can be asked for, and what is left of it is that
			// it was not the loopback.
			4: "198.51.100.9",
			5: "",
		},
		[][2]uint{{1, 1}, {1, 2}, {2, 1}, {3, 1}, {4, 1}, {5, 1}},
	)

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}

	want := []string{"1:1=loopback", "1:2=loopback", "2:1=loopback", "3:1=", "4:1=", "5:1="}
	got := storedBindScopes(t, db)

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the assignments are open to %v, want %v", got, want)
	}

	// What the operator does next: one of the two assignments of the Host that
	// was on loopback is opened to everything.
	err = db.Model(&models.HostServicePort{}).Where("host_id = ? AND sp_id = ?", 1, 1).
		Update("bind_scope", models.BindScopeWildcard).Error
	if err != nil {
		t.Fatalf("failed to open an assignment to everything: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the handle: %v", err)
	}

	// The column the old answer is read from is still there, so the startup
	// that follows has everything it needs to run the move again. It must not:
	// the answer on the Host is stale from the moment the first startup carried
	// it over, and writing it a second time takes back what was chosen since.
	second, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the second startup failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := second.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	want = []string{"1:1=wildcard", "1:2=loopback", "2:1=loopback", "3:1=", "4:1=", "5:1="}
	got = storedBindScopes(t, second)

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("after the second startup the assignments are open to %v, want %v", got, want)
	}
}

// TestAnUpgradeFromBeforeTheHostBindAddressCarriesNothing is the other kind of
// installation upgrading: one from a release that never stored a bind address
// at all. There is no column to read, and the startup has to come up as it
// always did rather than fail over a column that is not there.
func TestAnUpgradeFromBeforeTheHostBindAddressCarriesNothing(t *testing.T) {
	path := newDatabaseFromBefore(t,
		[]models.Host{
			{Address: "192.0.2.10", Port: 22, User: "operator", Enabled: true},
			{Address: "192.0.2.11", Port: 22, User: "operator", Enabled: true},
		},
		[]models.ServicePort{
			{ServiceAddress: "198.51.100.20", ServicePort: 8080, LocalPort: 18080},
		},
	)

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	want := []string{"1:1=", "2:1="}
	got := storedBindScopes(t, db)

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("the assignments are open to %v, want %v", got, want)
	}
}

// newDatabaseFromBeforeLocalForwardsCouldBeOff builds the database of an
// installation running the release whose local forwards had no enabled
// column, holding forwards on these local ports. It is written out in SQL for
// the reason newDatabaseFromTheHostBindAddress is: the model carries the
// column now.
func newDatabaseFromBeforeLocalForwardsCouldBeOff(t *testing.T, localPorts []int) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")

	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil {
		t.Fatalf("failed to create the directory of the database: %v", err)
	}

	old, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	statements := []string{
		"CREATE TABLE `local_forwards` (`id` integer PRIMARY KEY AUTOINCREMENT," +
			"`host_id` integer NOT NULL,`bind_scope` text,`local_port` integer NOT NULL," +
			"`target_ip` text NOT NULL,`target_port` integer NOT NULL,`description` text," +
			"`created_at` datetime,`updated_at` datetime," +
			"CONSTRAINT `chk_local_forwards_bind_scope` CHECK (bind_scope IN ('','loopback','wildcard')))",
		"CREATE INDEX `idx_local_forwards_host_id` ON `local_forwards`(`host_id`)",
		"CREATE UNIQUE INDEX `idx_local_forwards_local_port` ON `local_forwards`(`local_port`)",
	}

	for _, sql := range statements {
		err = old.Exec(sql).Error
		if err != nil {
			t.Fatalf("failed to build the tables as they were: %v", err)
		}
	}

	for _, port := range localPorts {
		err = old.Exec("INSERT INTO `local_forwards` (`host_id`,`bind_scope`,`local_port`,`target_ip`,"+
			"`target_port`,`created_at`,`updated_at`) VALUES (1,'loopback',?,'127.0.0.1',5432,"+
			"'2026-09-01 00:00:00','2026-09-01 00:00:00')", port).Error
		if err != nil {
			t.Fatalf("failed to store the local forward on %d: %v", port, err)
		}
	}

	sqlDB, err := old.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the old handle: %v", err)
	}

	return path
}

// enabledByLocalPort reads whether each local forward runs, keyed by its local
// port, with SQL so that a NULL is seen as one rather than read as false.
func enabledByLocalPort(t *testing.T, db *gorm.DB) map[int]string {
	t.Helper()

	var rows []struct {
		LocalPort int
		Enabled   string
	}

	err := db.Raw("SELECT local_port, COALESCE(CAST(enabled AS TEXT),'NULL') AS enabled " +
		"FROM local_forwards").Scan(&rows).Error
	if err != nil {
		t.Fatalf("failed to read the local forwards: %v", err)
	}

	got := make(map[int]string, len(rows))
	for _, row := range rows {
		got[row.LocalPort] = row.Enabled
	}

	return got
}

// TestTheUpgradeSwitchesOnTheLocalForwardsThatWereRunning is the upgrade that
// adds the enabled column. Every forward stored before it was running, and
// the NULL AutoMigrate leaves reads back as false. A startup after that one
// leaves a forward that was switched off as it is, and a row written from then
// on holds what it was written with, false included.
func TestTheUpgradeSwitchesOnTheLocalForwardsThatWereRunning(t *testing.T) {
	path := newDatabaseFromBeforeLocalForwardsCouldBeOff(t, []int{15001, 15002})

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}

	got := enabledByLocalPort(t, db)
	if len(got) != 2 || got[15001] != "1" || got[15002] != "1" {
		t.Fatalf("after the upgrade the local forwards hold %v, want both 1", got)
	}

	err = db.Model(&models.LocalForward{}).Where("local_port = ?", 15001).Update("enabled", false).Error
	if err != nil {
		t.Fatalf("failed to switch a local forward off: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the handle: %v", err)
	}

	second, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the second startup failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := second.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	for _, lf := range []models.LocalForward{
		{HostID: 1, Number: 3, BindScope: models.BindScopeLoopback, LocalPort: 15003, TargetAddress: "127.0.0.1", TargetPort: 5432},
		{HostID: 1, Number: 4, BindScope: models.BindScopeLoopback, LocalPort: 15004, TargetAddress: "127.0.0.1", TargetPort: 5432,
			Enabled: true},
	} {
		err = second.Create(&lf).Error
		if err != nil {
			t.Fatalf("failed to store a local forward: %v", err)
		}
	}

	got = enabledByLocalPort(t, second)
	want := map[int]string{15001: "0", 15002: "1", 15003: "0", 15004: "1"}
	if len(got) != len(want) {
		t.Fatalf("after the second startup the local forwards hold %v, want %v", got, want)
	}
	for port, enabled := range want {
		if got[port] != enabled {
			t.Fatalf("after the second startup the local forwards hold %v, want %v", got, want)
		}
	}
}

// enabledByAssignment reads whether each assignment runs, keyed by its pair,
// with SQL so that a NULL is seen as one rather than read as false.
func enabledByAssignment(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()

	var rows []struct {
		Pair    string
		Enabled string
	}

	err := db.Raw("SELECT host_id || ':' || sp_id AS pair, COALESCE(CAST(enabled AS TEXT),'NULL') AS enabled " +
		"FROM host_service_ports").Scan(&rows).Error
	if err != nil {
		t.Fatalf("failed to read the assignments: %v", err)
	}

	got := make(map[string]string, len(rows))
	for _, row := range rows {
		got[row.Pair] = row.Enabled
	}

	return got
}

// TestTheUpgradeKeepsEveryAssignmentRunning is the upgrade that adds the
// column saying whether an assignment runs. Every assignment stored before it
// was running, and the NULL AutoMigrate leaves reads back as false, which would
// take every tunnel of the installation down.
//
// A startup after that one leaves an assignment that was switched off as it
// is, and switches on a row that holds NULL again, which is what a release
// from before the column writes when the installation is taken back to it and
// brought forward again.
func TestTheUpgradeKeepsEveryAssignmentRunning(t *testing.T) {
	path := newDatabaseFromTheHostBindAddress(t,
		map[uint]string{1: "", 2: ""},
		[][2]uint{{1, 1}, {1, 2}, {2, 1}},
	)

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}

	got := enabledByAssignment(t, db)
	want := map[string]string{"1:1": "1", "1:2": "1", "2:1": "1"}
	if len(got) != len(want) {
		t.Fatalf("after the upgrade the assignments hold %v, want %v", got, want)
	}
	for pair, enabled := range want {
		if got[pair] != enabled {
			t.Fatalf("after the upgrade the assignments hold %v, want %v", got, want)
		}
	}

	var running []models.HostServicePort
	err = db.Find(&running).Error
	if err != nil {
		t.Fatalf("failed to read the assignments through the model: %v", err)
	}
	for _, assignment := range running {
		if !assignment.Enabled {
			t.Fatalf("the assignment %d:%d reads back as off after the upgrade", assignment.HostID, assignment.SPID)
		}
	}

	err = db.Model(&models.HostServicePort{}).Where("host_id = ? AND sp_id = ?", 1, 1).Update("enabled", false).Error
	if err != nil {
		t.Fatalf("failed to switch an assignment off: %v", err)
	}

	// A row written the way a release from before the column writes one,
	// with nothing in the column it does not know about.
	err = db.Exec("INSERT INTO `host_service_ports` (`host_id`,`sp_id`,`created_at`) " +
		"VALUES (2,2,'2026-09-01 00:00:00')").Error
	if err != nil {
		t.Fatalf("failed to store an assignment the old way: %v", err)
	}

	// And one written by this release as off, which has to stay off.
	err = db.Create(&models.HostServicePort{HostID: 2, SPID: 3}).Error
	if err != nil {
		t.Fatalf("failed to store an assignment that is off: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the handle: %v", err)
	}

	second, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the second startup failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := second.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	got = enabledByAssignment(t, second)
	want = map[string]string{"1:1": "0", "1:2": "1", "2:1": "1", "2:2": "1", "2:3": "0"}
	if len(got) != len(want) {
		t.Fatalf("after the second startup the assignments hold %v, want %v", got, want)
	}
	for pair, enabled := range want {
		if got[pair] != enabled {
			t.Fatalf("after the second startup the assignments hold %v, want %v", got, want)
		}
	}
}

// TestTheFirstStartupWritesTheAssignmentsSwitchedOn is the fill of the
// assignment table on the startup that creates it: what it writes is what the
// installation was running, so every row of it runs.
func TestTheFirstStartupWritesTheAssignmentsSwitchedOn(t *testing.T) {
	path := newDatabaseFromBefore(t,
		[]models.Host{
			{Address: "192.0.2.10", Port: 22, User: "operator", Enabled: true},
		},
		[]models.ServicePort{
			{ServiceAddress: "198.51.100.20", ServicePort: 8080, LocalPort: 18080},
			{ServiceAddress: "198.51.100.21", ServicePort: 8081, LocalPort: 18081},
		},
	)

	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	got := enabledByAssignment(t, db)
	if len(got) != 2 || got["1:1"] != "1" || got["1:2"] != "1" {
		t.Fatalf("the assignments the first startup wrote hold %v, want both 1", got)
	}
}

// newDatabaseFromTheIPColumns builds the database of an installation running
// v3.13.6, the last release that stored the addresses under names that said
// IP, holding two Hosts, a service port and a local forward. The statements
// are the ones that release wrote, read out of a database it created, and they
// are written out for the reason newDatabaseFromTheHostBindAddress gives: the
// model carries the new names now.
func newDatabaseFromTheIPColumns(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")

	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil {
		t.Fatalf("failed to create the directory of the database: %v", err)
	}

	old, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	statements := []string{
		"CREATE TABLE `hosts` (`id` integer PRIMARY KEY AUTOINCREMENT,`ip` text NOT NULL," +
			"`port` integer NOT NULL,`user` text NOT NULL,`password` text,`private_key` text," +
			"`key_passphrase` text,`host_key` text,`pending_host_key` text,`description` text," +
			"`enabled` numeric,`socks_enabled` numeric,`socks_port` integer,`socks_bind_scope` text," +
			"`socks_allowed_sources` text,`created_at` datetime,`updated_at` datetime," +
			"CONSTRAINT `chk_hosts_socks_bind_scope` CHECK (socks_bind_scope IN ('','loopback','wildcard')))",
		"CREATE UNIQUE INDEX `idx_hosts_ip` ON `hosts`(`ip`)",
		"CREATE TABLE `local_forwards` (`host_id` integer NOT NULL,`number` integer NOT NULL," +
			"`bind_scope` text,`local_port` integer NOT NULL,`target_ip` text NOT NULL," +
			"`target_port` integer NOT NULL,`description` text,`enabled` numeric," +
			"`created_at` datetime,`updated_at` datetime,PRIMARY KEY (`host_id`,`number`)," +
			"CONSTRAINT `chk_local_forwards_bind_scope` CHECK (bind_scope IN ('','loopback','wildcard')))",
		"CREATE UNIQUE INDEX `idx_local_forwards_local_port` ON `local_forwards`(`local_port`)",
		"CREATE TABLE `service_ports` (`id` integer PRIMARY KEY AUTOINCREMENT,`service_ip` text NOT NULL," +
			"`service_port` integer NOT NULL,`local_port` integer NOT NULL,`description` text," +
			"`created_at` datetime,`updated_at` datetime)",
		"CREATE UNIQUE INDEX `idx_service_local_port` ON `service_ports`(`local_port`)",
		"CREATE UNIQUE INDEX `idx_service_ip_port` ON `service_ports`(`service_ip`,`service_port`)",
		"INSERT INTO `hosts` (`id`,`ip`,`port`,`user`,`password`,`enabled`,`created_at`,`updated_at`) " +
			"VALUES (1,'192.0.2.10',22,'operator','tmenc:v1:the-sealed-password-of-the-test',true," +
			"'2026-09-01 00:00:00','2026-09-01 00:00:00')",
		"INSERT INTO `hosts` (`id`,`ip`,`port`,`user`,`password`,`enabled`,`created_at`,`updated_at`) " +
			"VALUES (2,'2001:db8::10',2222,'operator','tmenc:v1:the-sealed-password-of-the-test',true," +
			"'2026-09-01 00:00:00','2026-09-01 00:00:00')",
		"INSERT INTO `service_ports` (`id`,`service_ip`,`service_port`,`local_port`,`created_at`,`updated_at`) " +
			"VALUES (1,'198.51.100.20',80,18080,'2026-09-01 00:00:00','2026-09-01 00:00:00')",
		"INSERT INTO `local_forwards` (`host_id`,`number`,`bind_scope`,`local_port`,`target_ip`," +
			"`target_port`,`enabled`,`created_at`,`updated_at`) VALUES (1,1,'loopback',15432,'127.0.0.1'," +
			"5432,true,'2026-09-01 00:00:00','2026-09-01 00:00:00')",
	}

	for _, sql := range statements {
		err = old.Exec(sql).Error
		if err != nil {
			t.Fatalf("failed to build the tables as they were: %v", err)
		}
	}

	sqlDB, err := old.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the old handle: %v", err)
	}

	return path
}

// addressSchema is what the database says about the three tables that carry an
// address, one statement a line, so that two startups can be compared by what
// they left behind.
func addressSchema(t *testing.T, db *gorm.DB) []string {
	t.Helper()

	var statements []string

	err := db.Raw("SELECT name || ': ' || sql FROM sqlite_master WHERE sql IS NOT NULL AND " +
		"tbl_name IN ('hosts','service_ports','local_forwards') ORDER BY name").Scan(&statements).Error
	if err != nil {
		t.Fatalf("failed to read the schema: %v", err)
	}

	return statements
}

// openForTest runs a startup against path and closes the handle when the test
// ends.
func openForTest(t *testing.T, path string) *gorm.DB {
	t.Helper()

	db, _, err := NewDatabase(path, zap.NewNop(), "error")
	if err != nil {
		t.Fatalf("the migration failed: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

// TestTheUpgradeMovesTheAddressesOntoTheirNewNames is the upgrade from v3.13.6.
// Every address comes back under the name the model reads it by, the unique
// indexes are renamed rather than doubled and still refuse a second Host at
// the same address and port, and a second startup leaves the file as the first
// one did.
func TestTheUpgradeMovesTheAddressesOntoTheirNewNames(t *testing.T) {
	path := newDatabaseFromTheIPColumns(t)

	db := openForTest(t, path)

	for _, table := range []string{"hosts", "service_ports", "local_forwards"} {
		columns, err := columnsOf(db, table)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range columns {
			if name == "ip" || name == "service_ip" || name == "target_ip" {
				t.Fatalf("%s still has the column %s: %v", table, name, columns)
			}
		}
	}

	var hosts []models.Host
	err := db.Order("id").Find(&hosts).Error
	if err != nil {
		t.Fatalf("failed to read the Hosts: %v", err)
	}
	if len(hosts) != 2 || hosts[0].Address != "192.0.2.10" || hosts[1].Address != "2001:db8::10" {
		t.Fatalf("the Hosts came back as %+v", hosts)
	}

	var sp models.ServicePort
	err = db.First(&sp).Error
	if err != nil {
		t.Fatalf("failed to read the service port: %v", err)
	}
	if sp.ServiceAddress != "198.51.100.20" || sp.ServicePort != 80 {
		t.Fatalf("the service port came back as %+v", sp)
	}

	var lf models.LocalForward
	err = db.First(&lf).Error
	if err != nil {
		t.Fatalf("failed to read the local forward: %v", err)
	}
	if lf.TargetAddress != "127.0.0.1" || lf.TargetPort != 5432 {
		t.Fatalf("the local forward came back as %+v", lf)
	}

	var indexes []string
	err = db.Raw("SELECT name FROM sqlite_master WHERE type = 'index' AND sql IS NOT NULL " +
		"AND tbl_name IN ('hosts','service_ports') ORDER BY name").Scan(&indexes).Error
	if err != nil {
		t.Fatalf("failed to read the indexes: %v", err)
	}
	want := "idx_hosts_address,idx_service_address_port,idx_service_local_port"
	if strings.Join(indexes, ",") != want {
		t.Fatalf("the indexes are %v, want %s", indexes, want)
	}

	err = db.Create(&models.Host{Address: "192.0.2.10", Port: 22, User: "other", Enabled: true}).Error
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("a second Host at the same address and port was not refused by the index: %v", err)
	}

	err = db.Create(&models.ServicePort{ServiceAddress: "198.51.100.20", ServicePort: 80, LocalPort: 18081}).Error
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("a second service port at the same address and port was not refused by the index: %v", err)
	}

	first := addressSchema(t, db)

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the first handle: %v", err)
	}

	second := openForTest(t, path)

	again := addressSchema(t, second)
	if strings.Join(again, "\n") != strings.Join(first, "\n") {
		t.Fatalf("the second startup changed the schema:\nfirst:\n%s\nsecond:\n%s",
			strings.Join(first, "\n"), strings.Join(again, "\n"))
	}

	var count int64
	err = second.Model(&models.Host{}).Where("address = ?", "192.0.2.10").Count(&count).Error
	if err != nil || count != 1 {
		t.Fatalf("after the second startup the Host is there %d times: %v", count, err)
	}
}

// TestRenamingTheAddressesAgainDoesNothing runs the rename over a database that
// already carries the new names, which is every startup after the upgrade and
// every fresh install, and finds nothing to do.
func TestRenamingTheAddressesAgainDoesNothing(t *testing.T) {
	db, _ := newTestDatabase(t)

	before := addressSchema(t, db)

	err := renameAddressColumns(db)
	if err != nil {
		t.Fatalf("the rename failed on a database that needs none: %v", err)
	}

	after := addressSchema(t, db)
	if strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("the rename changed a database that needed none:\nbefore:\n%s\nafter:\n%s",
			strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
}

// TestTheTargetOfAForwardKeyedByIDSurvivesTheNumbering is a database from before
// the local forwards were numbered per Host. The target is renamed before the
// table is rebuilt, so the rebuild carries it over rather than leaving it out
// as a column the two tables do not share.
func TestTheTargetOfAForwardKeyedByIDSurvivesTheNumbering(t *testing.T) {
	path := newDatabaseFromBeforeLocalForwardsCouldBeOff(t, []int{15001})

	db := openForTest(t, path)

	var lf models.LocalForward
	err := db.First(&lf).Error
	if err != nil {
		t.Fatalf("failed to read the local forward: %v", err)
	}
	if lf.TargetAddress != "127.0.0.1" || lf.TargetPort != 5432 || lf.Number != 1 {
		t.Fatalf("the local forward came back as %+v", lf)
	}
}

// theHashOfTheTest stands in for what the account table holds. It is written
// out rather than produced with bcrypt so that the test names the very string
// it then looks for, and so that the check does not depend on the hashing
// package.
const theHashOfTheTest = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// requireNoHashAnywhere fails if the hash reached any part of any line. It
// looks at the whole of every entry rather than at the sql field alone,
// because the point is that the value is not in the log file, and a field
// added later would carry it just as well.
func requireNoHashAnywhere(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()

	for _, entry := range logs.All() {
		rendered := fmt.Sprintf("%s %v", entry.Message, entry.ContextMap())
		if strings.Contains(rendered, theHashOfTheTest) {
			t.Fatalf("the password hash is in the log: %s", rendered)
		}
	}
}

// TestMaskStatementHidesTheAccountTableAndLeavesTheRest walks the forms a
// statement can take. The account table is "user", which is also the name of a
// column of the hosts table, so the cases below are as much about what must
// not be redacted as about what must.
func TestMaskStatementHidesTheAccountTableAndLeavesTheRest(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want bool
	}{
		{
			name: "insert as the driver writes it",
			sql:  "INSERT INTO `user` (`username`,`password_hash`) VALUES ('operator','" + theHashOfTheTest + "')",
			want: true,
		},
		{
			name: "update as the driver writes it",
			sql:  "UPDATE `user` SET `password_hash`='" + theHashOfTheTest + "' WHERE `id` = 1",
			want: true,
		},
		{
			name: "select",
			sql:  "SELECT * FROM `user` WHERE `username` = 'operator' ORDER BY `user`.`id` LIMIT 1",
			want: true,
		},
		{
			name: "delete",
			sql:  "DELETE FROM `user` WHERE `id` = 1",
			want: true,
		},
		{
			name: "unquoted",
			sql:  "UPDATE user SET password_hash = 'x'",
			want: true,
		},
		{
			name: "double quoted",
			sql:  "SELECT * FROM \"user\"",
			want: true,
		},
		{
			name: "the migration that builds it",
			sql:  "CREATE TABLE `user` (`id` integer PRIMARY KEY AUTOINCREMENT,`password_hash` text NOT NULL)",
			want: true,
		},
		{
			name: "broken over lines",
			sql:  "SELECT *\n\tFROM `user`\n\tWHERE `id` = 1",
			want: true,
		},
		{
			name: "the user column of a host",
			sql:  "UPDATE `hosts` SET `user`='operator',`updated_at`='2026-09-22 00:00:00' WHERE `id` = 1",
			want: false,
		},
		{
			name: "a host read back by its user",
			sql:  "SELECT `id`,`address`,`user` FROM `hosts` WHERE `user` = 'operator'",
			want: false,
		},
		{
			name: "the updated_at column is not the update keyword",
			sql:  "SELECT `updated_at` FROM `tunnels`",
			want: false,
		},
		{
			name: "another table",
			sql:  "INSERT INTO `host_service_ports` (`host_id`,`sp_id`) VALUES (1,2)",
			want: false,
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := maskStatement(test.sql)

			if test.want {
				if got != redactedStatement {
					t.Fatalf("maskStatement(%q) is %q, want it redacted", test.sql, got)
				}
				return
			}

			if got != test.sql {
				t.Fatalf("maskStatement(%q) is %q, want it unchanged", test.sql, got)
			}
		})
	}
}

// TestAFailedAccountWriteIsReportedWithoutTheHash is the branch that made this
// worth doing: a failed query is logged at the level the application runs at
// by default, so an INSERT into the account table that hits a constraint would
// write the password hash into a file that is read back through GET /api/logs.
//
// What has to survive the redaction is everything the line is read for, so the
// row count, the elapsed time and the error are checked as well.
func TestAFailedAccountWriteIsReportedWithoutTheHash(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Error)

	failure := errors.New("UNIQUE constraint failed: user.username")

	logger.Trace(context.Background(), time.Now().Add(-50*time.Millisecond),
		statement("INSERT INTO `user` (`username`,`password_hash`,`setup_required`) VALUES ('operator','"+
			theHashOfTheTest+"',false)", 1), failure)

	entry := onlyEntry(t, logs)

	if entry.Message != "query failed" {
		t.Fatalf("the message is %q, want %q", entry.Message, "query failed")
	}

	requireField(t, entry, "sql", redactedStatement)
	requireField(t, entry, "rows", int64(1))
	requireField(t, entry, "error", failure.Error())
	requireNoHashAnywhere(t, logs)

	if _, ok := entry.ContextMap()["elapsed_ms"].(float64); !ok {
		t.Fatalf("the elapsed_ms field is missing from %v", entry.ContextMap())
	}
}

// TestTheAccountTableIsRedactedOnEverySlowAndTracedLine covers the other two
// branches, which all read the statement through the same closure. A guard put
// on one of them alone would leave the hash in the log of an installation that
// runs at debug, or of one where the write was slow.
func TestTheAccountTableIsRedactedOnEverySlowAndTracedLine(t *testing.T) {
	sql := "UPDATE `user` SET `password_hash`='" + theHashOfTheTest + "' WHERE `id` = 1"

	cases := []struct {
		name  string
		level gormlogger.LogLevel
		begin time.Time
		want  string
	}{
		{
			name:  "slow",
			level: gormlogger.Warn,
			begin: time.Now().Add(slowQueryThreshold * -2),
			want:  "slow query",
		},
		{
			name:  "traced",
			level: gormlogger.Info,
			begin: time.Now(),
			want:  "query",
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			logger, logs := newTraceLogger(test.level)

			logger.Trace(context.Background(), test.begin, statement(sql, 1), nil)

			entry := onlyEntry(t, logs)

			if entry.Message != test.want {
				t.Fatalf("the message is %q, want %q", entry.Message, test.want)
			}

			requireField(t, entry, "sql", redactedStatement)
			requireField(t, entry, "rows", int64(1))
			requireNoHashAnywhere(t, logs)
		})
	}
}

// TestAFailedQueryOnAnotherTableKeepsItsStatement is the other half: the
// redaction has to be narrow enough that the log is still worth reading. The
// statement carries the user column of the hosts table, which is the value a
// match on the bare word would trip over.
func TestAFailedQueryOnAnotherTableKeepsItsStatement(t *testing.T) {
	logger, logs := newTraceLogger(gormlogger.Error)

	sql := "UPDATE `hosts` SET `user`='operator',`enabled`=true WHERE `id` = 1"

	logger.Trace(context.Background(), time.Now(), statement(sql, 1), errors.New("database is locked"))

	entry := onlyEntry(t, logs)

	requireField(t, entry, "sql", sql)
}

// TestARealFailedAccountWriteDoesNotLeakTheHash runs the statement through
// gorm and the driver rather than through a hand-built callback, which is what
// answers whether the string the logger is handed in the running program is
// the one the redaction catches. gorm writes the bound values into that string
// itself (Dialector.Explain), so the hash is in it before the logger sees it.
//
// The database is opened at "error", the level an installation runs at by
// default, so the line under test is one an operator would actually have.
func TestARealFailedAccountWriteDoesNotLeakTheHash(t *testing.T) {
	db, _, logs := newObservedDatabase(t, "error")

	err := db.Create(&models.User{ID: 1, Username: "operator", PasswordHash: theHashOfTheTest}).Error
	if err != nil {
		t.Fatalf("failed to store the account: %v", err)
	}

	// The same ID again, which SQLite refuses. It is the failure an account
	// write hits in the running program: a constraint, reported through the
	// logger with the statement that ran.
	err = db.Create(&models.User{ID: 1, Username: "operator", PasswordHash: theHashOfTheTest}).Error
	if err == nil {
		t.Fatal("the second account row was stored, so nothing failed to be logged")
	}

	failures := logs.FilterMessage("query failed").All()
	if len(failures) == 0 {
		t.Fatalf("the failed account write was not logged at all: %v", logs.All())
	}

	for _, entry := range failures {
		requireField(t, entry, "sql", redactedStatement)
	}

	requireNoHashAnywhere(t, logs)
}

// skipWithoutFileModes leaves a test that reads permission bits where there are
// none to read. Windows carries no Unix mode, and os.Chmod there turns the
// read-only attribute on and off rather than writing the bits this asks about.
func skipWithoutFileModes(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("this platform carries no Unix permission bits")
	}
}

// requireMode fails unless the path is at exactly that permission.
func requireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("failed to read the permission of %s: %v", path, err)
	}

	if info.Mode().Perm() != want {
		t.Fatalf("%s has permission %#o, want %#o", path, info.Mode().Perm(), want)
	}
}

// requireSidecarsAreClosed holds the write-ahead log and the shared memory file
// to the mode of the database file. They exist only while a connection is open,
// so one that is not there is passed over rather than failed on.
func requireSidecarsAreClosed(t *testing.T, path string) {
	t.Helper()

	for _, sidecar := range databaseSidecars {
		beside := path + sidecar

		_, err := os.Stat(beside)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		requireMode(t, beside, databaseFileMode)
	}
}

// TestANewDatabaseIsClosedToTheRestOfTheMachine covers the first startup. The
// file holds the hash of the account password, the registered Hosts and the
// certificate of this installation, and the sqlite driver creates it at 0644,
// which hands all of that to any other local user of the machine.
func TestANewDatabaseIsClosedToTheRestOfTheMachine(t *testing.T) {
	skipWithoutFileModes(t)

	_, path := newTestDatabase(t)

	requireMode(t, path, databaseFileMode)
	requireMode(t, filepath.Dir(path), databaseDirMode)
	requireSidecarsAreClosed(t, path)
}

// TestADatabaseFromAnEarlierReleaseIsNarrowedOnTheNextStartup is the half that
// matters to a deployment that is already running. Creating new files narrowly
// does nothing for the installations that hold the secrets today, so the
// startup sets the mode of the files it finds as well as of those it makes.
// The directory they are in is found rather than made on this startup, so it
// is left as it was, for the reason TestADirectoryThatWasAlreadyThereKeepsItsMode
// gives.
func TestADatabaseFromAnEarlierReleaseIsNarrowedOnTheNextStartup(t *testing.T) {
	skipWithoutFileModes(t)

	db, path := newTestDatabase(t)

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}

	err = sqlDB.Close()
	if err != nil {
		t.Fatalf("failed to close the database of the first startup: %v", err)
	}

	// What an earlier release left behind: the file as the driver created it
	// and the directory as MkdirAll made it.
	dir := filepath.Dir(path)

	err = os.Chmod(path, 0644)
	if err != nil {
		t.Fatalf("failed to put the database back to the mode of an earlier release: %v", err)
	}

	err = os.Chmod(dir, 0755)
	if err != nil {
		t.Fatalf("failed to put the directory back to the mode of an earlier release: %v", err)
	}

	core, _ := observer.New(zapcore.DebugLevel)

	again, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the second startup failed to open the database: %v", err)
	}

	t.Cleanup(func() {
		sqlDB, err := again.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	requireMode(t, path, databaseFileMode)
	requireMode(t, dir, 0755)
	requireSidecarsAreClosed(t, path)
}

// TestAModeThatCannotBeSetDoesNotStopTheStartup pins what happens where the
// mode cannot be written: a container volume on a file system that carries no
// Unix permissions, or files owned by another account. The database opened and
// every Host in it can be reached, so refusing to serve over a file this
// process has no way of narrowing would take a running installation away for
// nothing.
func TestAModeThatCannotBeSetDoesNotStopTheStartup(t *testing.T) {
	original := chmod

	t.Cleanup(func() {
		chmod = original
	})

	chmod = func(string, os.FileMode) error {
		return errors.New("this file system carries no permissions")
	}

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")
	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("the startup was stopped by a mode that could not be set: %v", err)
	}

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	// The handle is not only non-nil but usable, since a startup that came up
	// on a database it cannot query is no better than one that stopped.
	if !db.Migrator().HasTable(&models.Host{}) {
		t.Fatalf("the database that was opened holds no hosts table")
	}
}

// TestTightenPermissionsReportsEveryPathItCouldNotSet holds the gathering. The
// paths fail for the same reason when they fail at all, and a report that named
// the first one would leave whoever reads it fixing one file of several.
func TestTightenPermissionsReportsEveryPathItCouldNotSet(t *testing.T) {
	original := chmod

	t.Cleanup(func() {
		chmod = original
	})

	chmod = func(string, os.FileMode) error {
		return errors.New("this file system carries no permissions")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "tunnel-manager.db")

	err := os.WriteFile(path, []byte("x"), 0644)
	if err != nil {
		t.Fatalf("failed to write the file that stands in for the database: %v", err)
	}

	err = tightenPermissions(path, true)
	if err == nil {
		t.Fatal("a chmod that fails everywhere was reported as done")
	}

	for _, named := range []string{dir, path} {
		if !strings.Contains(err.Error(), strconv.Quote(named)) {
			t.Errorf("the report does not name %s: %v", named, err)
		}
	}
}

// TestTightenPermissionsPassesOverAFileThatIsNotThere covers the database
// nobody has open. The write-ahead log and the shared memory file are removed
// when the last connection closes cleanly, so their absence is the normal state
// of such a file rather than something to report.
func TestTightenPermissionsPassesOverAFileThatIsNotThere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tunnel-manager.db")

	err := os.WriteFile(path, []byte("x"), 0644)
	if err != nil {
		t.Fatalf("failed to write the file that stands in for the database: %v", err)
	}

	err = tightenPermissions(path, true)
	if err != nil {
		t.Fatalf("a database with no files beside it was reported as a failure: %v", err)
	}
}

// TestADirectoryThatWasAlreadyThereKeepsItsMode covers a database path the
// operator pointed into a directory of their own. The directory is shared with
// whatever else lives in it, so narrowing it would take it away from those as
// well: -db /tmp/tunnel-manager.db run as root would turn /tmp into 0700 and
// drop the sticky bit that keeps one user from removing the files of another.
// What holds the secrets is the file, and that is narrowed either way.
func TestADirectoryThatWasAlreadyThereKeepsItsMode(t *testing.T) {
	skipWithoutFileModes(t)

	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{"0755", 0755},
		{"01777", 0777 | os.ModeSticky},
	} {
		mode := tc.mode

		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "shared")

			err := os.Mkdir(dir, 0700)
			if err != nil {
				t.Fatalf("failed to make the directory the operator made: %v", err)
			}

			// Mkdir is masked by umask and takes no sticky bit, so the mode
			// is written after it.
			err = os.Chmod(dir, mode)
			if err != nil {
				t.Fatalf("failed to put the directory at %#o: %v", mode, err)
			}

			path := filepath.Join(dir, "tunnel-manager.db")
			core, _ := observer.New(zapcore.DebugLevel)

			db, _, err := NewDatabase(path, zap.New(core), "error")
			if err != nil {
				t.Fatalf("failed to open the database: %v", err)
			}

			t.Cleanup(func() {
				sqlDB, err := db.DB()
				if err == nil {
					_ = sqlDB.Close()
				}
			})

			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("failed to read the mode of %s: %v", dir, err)
			}

			got := info.Mode() & (os.ModePerm | os.ModeSticky | os.ModeSetuid | os.ModeSetgid)
			if got != mode {
				t.Fatalf("%s is at %v after the startup, want %v as it was", dir, got, mode)
			}

			requireMode(t, path, databaseFileMode)
			requireSidecarsAreClosed(t, path)
		})
	}
}

// TestADirectoryThisProgramMakesIsClosedToTheRestOfTheMachine is the other
// half: a directory that was not there is made by this program for the
// database alone, so it is made for the account this process runs as.
func TestADirectoryThisProgramMakesIsClosedToTheRestOfTheMachine(t *testing.T) {
	skipWithoutFileModes(t)

	path := filepath.Join(t.TempDir(), "state", "tunnel-manager.db")
	core, _ := observer.New(zapcore.DebugLevel)

	db, _, err := NewDatabase(path, zap.New(core), "error")
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})

	requireMode(t, filepath.Dir(path), databaseDirMode)
	requireMode(t, path, databaseFileMode)
}

// newDatabaseWithTheAddressIndexAlone writes a database whose Hosts are unique
// on the address alone, which is the shape every release before the port was
// put into the index left, with one Host in it, and returns its path.
func newDatabaseWithTheAddressIndexAlone(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "tunnel-manager.db")

	db, err := gorm.Open(sqlite.Open(sqliteDSN(path)), &gorm.Config{Logger: gormlogger.Discard})
	if err != nil {
		t.Fatalf("failed to open the database: %v", err)
	}

	err = db.AutoMigrate(&models.Host{})
	if err != nil {
		t.Fatalf("failed to migrate: %v", err)
	}

	for _, statement := range []string{
		"DROP INDEX `idx_hosts_address`",
		"CREATE UNIQUE INDEX `idx_hosts_address` ON `hosts`(`address`)",
	} {
		err = db.Exec(statement).Error
		if err != nil {
			t.Fatalf("failed to run %q: %v", statement, err)
		}
	}

	err = db.Create(&models.Host{Address: "192.0.2.10", Port: 22, User: "operator", Enabled: true}).Error
	if err != nil {
		t.Fatalf("failed to store the Host: %v", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to reach the connection pool: %v", err)
	}
	_ = sqlDB.Close()

	return path
}

// hostAddressIndexSQL is what the database holds the unique index over where a
// Host is reached as.
func hostAddressIndexSQL(t *testing.T, db *gorm.DB) string {
	t.Helper()

	var statement string
	err := db.Raw("SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", hostAddressIndex).
		Scan(&statement).Error
	if err != nil {
		t.Fatalf("failed to read the index: %v", err)
	}

	return statement
}

// TestTheUpgradePutsThePortIntoTheAddressIndex covers an installation whose
// Hosts are unique on the address alone. AutoMigrate finds the index by its
// name and leaves it, so the startup has to widen it itself: afterwards it
// covers the address and the port, a second Host at the same address on
// another port is stored, and one on the same port is still refused. A second
// startup leaves the index as the first one made it.
func TestTheUpgradePutsThePortIntoTheAddressIndex(t *testing.T) {
	path := newDatabaseWithTheAddressIndexAlone(t)

	db := openForTest(t, path)

	columns, err := hostAddressIndexColumns(db)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(columns, ",") != "address,port" {
		t.Fatalf("the index covers %v, want address and port", columns)
	}

	err = db.Create(&models.Host{Address: "192.0.2.10", Port: 2222, User: "other", Enabled: true}).Error
	if err != nil {
		t.Fatalf("a second Host at the same address on another port was refused: %v", err)
	}

	err = db.Create(&models.Host{Address: "192.0.2.10", Port: 22, User: "third", Enabled: true}).Error
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("a Host at the same address and port was not refused by the index: %v", err)
	}

	first := hostAddressIndexSQL(t, db)

	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	_ = sqlDB.Close()

	again := openForTest(t, path)

	if second := hostAddressIndexSQL(t, again); second != first {
		t.Fatalf("the second startup changed the index from %q to %q", first, second)
	}

	var count int64
	err = again.Model(&models.Host{}).Count(&count).Error
	if err != nil {
		t.Fatalf("failed to count the Hosts: %v", err)
	}
	if count != 2 {
		t.Fatalf("%d Hosts are stored after the second startup, want 2", count)
	}
}

// TestANewDatabaseHasThePortInTheAddressIndex covers a first startup, which
// builds the index from the model and has nothing to widen.
func TestANewDatabaseHasThePortInTheAddressIndex(t *testing.T) {
	db, _ := newTestDatabase(t)

	columns, err := hostAddressIndexColumns(db)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(columns, ",") != "address,port" {
		t.Fatalf("the index covers %v, want address and port", columns)
	}
}

// storedSocksScopes returns the scope column and the time of the last change
// of every Host, as "<id>=<scope>@<updated_at>", read with SQL so that a NULL
// and an empty value are told apart.
func storedSocksScopes(t *testing.T, db *gorm.DB) []string {
	t.Helper()

	var scopes []string
	err := db.Raw("SELECT id || '=' || COALESCE(socks_bind_scope,'NULL') || '@' || updated_at " +
		"FROM hosts ORDER BY id").Scan(&scopes).Error
	if err != nil {
		t.Fatalf("failed to read the SOCKS5 scopes: %v", err)
	}

	return scopes
}

// hostIDs is the id of every Host given, in order.
func hostIDs(hosts []models.Host) []uint {
	ids := make([]uint, 0, len(hosts))
	for _, host := range hosts {
		ids = append(ids, host.ID)
	}

	return ids
}

// TestTheProxiesStoredWithoutAScopeAreRepaired is an installation with Hosts
// stored before the SOCKS5 scope was, or imported without one. A proxy that is
// not running is written down as loopback, NULL included, which is what the
// next switch of it on would open it on; one that is running is left on the
// wildcard it has been running on, and is named so the startup can say so.
// A Host that carries a scope is left alone either way, and so is the time of
// the last change of every row.
func TestTheProxiesStoredWithoutAScopeAreRepaired(t *testing.T) {
	db, _ := newTestDatabase(t)

	rows := []string{
		// Off, with every SOCKS5 column NULL: a row from before the columns.
		"(1,'192.0.2.1',22,'operator',true,NULL,NULL,NULL)",
		// Running without a scope.
		"(2,'192.0.2.2',22,'operator',true,true,1080,'')",
		// Running on the wildcard somebody chose.
		"(3,'192.0.2.3',22,'operator',true,true,1081,'wildcard')",
		// Off with a port and no scope.
		"(4,'192.0.2.4',22,'operator',true,false,1082,'')",
		// Off on the wildcard somebody chose.
		"(5,'192.0.2.5',22,'operator',true,false,1083,'wildcard')",
		// Switched on with no port, which opens nothing.
		"(6,'192.0.2.6',22,'operator',true,true,0,'')",
		// Running without a scope on a Host that is disabled, which runs again
		// as it was once the Host is enabled.
		"(7,'192.0.2.7',22,'operator',false,true,1084,NULL)",
	}
	for _, row := range rows {
		err := db.Exec("INSERT INTO `hosts` (`id`,`address`,`port`,`user`,`enabled`,`socks_enabled`," +
			"`socks_port`,`socks_bind_scope`,`created_at`,`updated_at`) VALUES " +
			strings.TrimSuffix(row, ")") + ",'2026-09-01 00:00:00','2026-09-01 00:00:00')").Error
		if err != nil {
			t.Fatalf("failed to store the Host %s: %v", row, err)
		}
	}

	narrowed, open, err := RepairSocksBindScopes(db)
	if err != nil {
		t.Fatalf("the repair failed: %v", err)
	}

	if got := hostIDs(narrowed); !reflect.DeepEqual(got, []uint{1, 4, 6}) {
		t.Errorf("the repair narrowed the Hosts %v, want 1, 4 and 6", got)
	}
	if got := hostIDs(open); !reflect.DeepEqual(got, []uint{2, 7}) {
		t.Errorf("the repair named the Hosts %v as open, want 2 and 7", got)
	}
	if len(narrowed) > 0 && (narrowed[0].Address != "192.0.2.1" || narrowed[0].Port != 22) {
		t.Errorf("the first Host narrowed is named %s:%d, want 192.0.2.1:22", narrowed[0].Address, narrowed[0].Port)
	}
	if len(open) > 0 && open[0].SocksPort != 1080 {
		t.Errorf("the first Host named as open carries the port %d, want 1080", open[0].SocksPort)
	}

	const at = "@2026-09-01 00:00:00"

	want := []string{"1=loopback" + at, "2=" + at, "3=wildcard" + at, "4=loopback" + at,
		"5=wildcard" + at, "6=loopback" + at, "7=NULL" + at}
	if got := storedSocksScopes(t, db); !reflect.DeepEqual(got, want) {
		t.Fatalf("after the repair the Hosts hold %v, want %v", got, want)
	}

	narrowed, open, err = RepairSocksBindScopes(db)
	if err != nil {
		t.Fatalf("the second repair failed: %v", err)
	}
	if len(narrowed) != 0 || !reflect.DeepEqual(hostIDs(open), []uint{2, 7}) {
		t.Errorf("the second repair narrowed %v and named %v as open, want nothing and 2 and 7",
			hostIDs(narrowed), hostIDs(open))
	}
}
