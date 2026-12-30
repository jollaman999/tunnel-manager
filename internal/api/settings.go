package api

import (
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/jollaman999/tunnel-manager/internal/alert"
	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gorm.io/gorm"
)

// databaseLogLevel is the handle the level of the logger gorm writes through is
// changed by. *database.LogLevel is what is handed in; it is named as an
// interface so that this package keeps the single dependency it has on that one
// (the *gorm.DB itself) and so that a test can watch what the save puts on it.
type databaseLogLevel interface {
	Set(level string)
}

// SettingsHandler serves the Settings screen. It is apart from Handler because
// it needs no tunnel manager and no cipher, and because it is the one handler
// that changes how this process runs rather than what it keeps rows about.
type SettingsHandler struct {
	db     *gorm.DB
	logger *zap.Logger
	// logLevel and gormLevel are the two ends the stored logging.level reaches
	// the running process through. They are handed in from the startup that
	// built the loggers around them, which is what lets the level hold without a
	// restart. Built here instead they would be handles on nothing: the loggers
	// already in use would keep writing at the level they were built with.
	//
	// There are two because the application lines and the lines gorm writes go
	// through different level checks. Setting only the first would leave the
	// statements gorm reports at the level the process started on, which is the
	// half of "debug" an operator usually turns it on for.
	logLevel  zap.AtomicLevel
	gormLevel databaseLogLevel
	// applying is held by a save from its commit until what it stored is put
	// onto the running process (commitAndApply). Two saves commit one after
	// the other, because the pool holds a single connection, but each puts
	// its level in place only after it has committed, and a save that
	// committed first and put its level in place last would leave the process
	// writing at a level the database no longer holds. Nothing would report
	// that, since a read leaves the settings put into place at once out of
	// pending_restart.
	//
	// An import of the settings writes the same row and puts the same
	// settings in place after it commits, so it holds this lock the same way
	// (TransferHandler.screen), and a save and an import are put into place in
	// the order they committed as well.
	//
	// It is taken only once the transaction is ready to commit, and not
	// around the check of the account password, so that a save waits here
	// for nothing slower than the commit and the setting of a level.
	applying sync.Mutex
	// startup is the set of settings this process read as it came up. It is
	// held rather than dropped so that a read can say which stored settings
	// this process is not running on. Nothing else holds that: the answer to a
	// save says it once, and a screen drawn later, or in another browser, has
	// nothing to read it out of.
	//
	// It is a copy and no save writes to it, so it stays what this process was
	// started with for as long as the process runs. A setting that is put into
	// place as it is stored is left out of the comparison by name, so the copy
	// standing still is not what decides whether a setting is reported.
	startup settings.Settings
	// installDir is the directory the database file is in, which is what the
	// stored paths, every one of them relative, are read against.
	installDir string
	// databaseFile is the database file the process was started with. A save
	// is held against its name, so that neither path setting names it or a
	// file SQLite keeps beside it.
	databaseFile string
	// cipher seals the password of the mail server as it is stored, with the
	// key the passwords of the Hosts are sealed with, and seals and opens the
	// webhook address and the mail settings the settings keep sealed.
	cipher *crypto.Cipher
	// alerts is what the two test presses send through. It is the sender the
	// alert watcher uses, so a test that goes through is one an alert would
	// go through as well.
	alerts *alert.Sender
	// forwardSSHConnections puts a stored tunnel.forward_max_ssh_connections
	// onto the running forwards, which read it every time one of them would
	// open one more connection. It is the one thing of the tunnel manager this
	// handler is handed. Nil leaves the setting stored for the next start.
	forwardSSHConnections func(n int)
}

func NewSettingsHandler(db *gorm.DB, logger *zap.Logger, logLevel zap.AtomicLevel,
	gormLevel databaseLogLevel, startup settings.Settings, installDir string, databaseFile string,
	cipher *crypto.Cipher, alerts *alert.Sender, forwardSSHConnections func(n int)) *SettingsHandler {
	return &SettingsHandler{
		db:                    db,
		logger:                logger,
		logLevel:              logLevel,
		gormLevel:             gormLevel,
		startup:               startup,
		installDir:            installDir,
		databaseFile:          databaseFile,
		cipher:                cipher,
		alerts:                alerts,
		forwardSSHConnections: forwardSSHConnections,
	}
}

// appliedNow and appliedRestart are what became of a stored change. A setting
// the process took on is told from one that is only stored, because the two
// leave the operator with different work to do.
const (
	appliedNow     = "now"
	appliedRestart = "restart"
)

// settingsChange is one setting a save altered, named as the configuration file
// used to spell it.
type settingsChange struct {
	Name    string `json:"name"`
	From    string `json:"from"`
	To      string `json:"to"`
	Applied string `json:"applied"`
}

// settingsSaved is what a save answers with. The stored settings come back
// along with the changes, so the screen draws what the database holds rather
// than what it sent.
//
// restart_required is carried as well as the per change field, because what the
// operator has to do next is about the save as a whole: a screen that had to
// work it out from the list would be the second place that knows the rule.
type settingsSaved struct {
	Settings        *settings.Settings `json:"settings"`
	Changes         []settingsChange   `json:"changes"`
	RestartRequired bool               `json:"restart_required"`
}

// pendingSetting is one setting that is stored with a value this process is not
// running on. running is what the process was started with and stored is what
// it would come back on.
type pendingSetting struct {
	Name    string `json:"name"`
	Running string `json:"running"`
	Stored  string `json:"stored"`
}

// settingsView is what a read answers with. The settings are carried flat, the
// way they were before anything stood beside them, so a client that reads a
// setting out of this answer goes on reading it where it always was, and what
// waits for a restart arrives in the same answer the screen is filled from.
type settingsView struct {
	*settings.Settings

	PendingRestart []pendingSetting `json:"pending_restart"`

	// InstallDir is the directory the stored paths are read against, which
	// every one of them is relative to. It is here so that the screen can say
	// which directory that is rather than describe it, since what it is
	// depends on how the service was started and the operator cannot see it
	// from a browser. It is an absolute path, also when -db was not, which
	// is what lets the screen tell a directory on Windows by its drive.
	InstallDir string `json:"install_dir"`

	// SMTPPasswordSet says whether a password for the mail server is stored.
	// It stands in for the password itself, which no answer carries.
	SMTPPasswordSet bool `json:"smtp_password_set"`

	// AlertWebhookURLSet says whether a webhook address is stored. It stands
	// in for the address, which no answer carries either.
	AlertWebhookURLSet bool `json:"alert_webhook_url_set"`
}

// GetSettings answers with what is stored, along with what is stored but not
// being run on.
//
// @Summary      The stored settings, and in pending_restart the ones this process is not running on
// @Tags         settings
// @Produce  json
// @Success  200  {object}  models.Response{data=api.settingsView}
// @Router       /settings [get]
func (h *SettingsHandler) GetSettings(c *echo.Context) error {
	stored, err := settings.LoadOpened(h.db, h.cipher)
	if err != nil {
		h.logger.Error("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errSettingsReadFailed)
	}

	return c.JSON(http.StatusOK, models.Response{
		Success: true,
		Data: settingsView{
			Settings:           stored,
			PendingRestart:     h.pendingRestart(stored),
			InstallDir:         h.installDir,
			SMTPPasswordSet:    stored.SMTPPassword != "",
			AlertWebhookURLSet: stored.AlertWebhookURL != "",
		},
	})
}

// updateSettingsRequest is the whole of what a save is allowed to name. It
// stands between the body and the stored settings so that what a client can
// write is decided here, next to the handler, rather than by which fields
// settings.Settings happens to spell in JSON.
//
// Bound onto the stored set directly, the two lists were the same list: every
// field that struct named in JSON was a field a body wrote, and a field this
// end is meant to decide became writable the moment somebody added it with a
// tag on it. The stored timestamp was such a field once and is kept out of the
// JSON for it, which works only for as long as whoever adds the next one
// remembers why that tag is there. Here there is nothing to remember: a field
// that is not written out below cannot be reached by a request at all.
//
// Every field is a pointer because a save sends the settings it has. The
// screens write the boxes of one card at a time, so a body names some of the
// settings and leaves the rest alone. nil is the field the body left out, and
// a value that arrived is stored as it stands, the zero ones included: an empty
// language is the installation naming none, which is a choice and not a box
// nobody filled in.
type updateSettingsRequest struct {
	APIPort         *int  `json:"api_port"`
	APIHTTPSEnabled *bool `json:"api_https_enabled"`

	MonitoringIntervalSec   *int `json:"monitoring_interval_sec"`
	ReconnectMaxIntervalSec *int `json:"reconnect_max_interval_sec"`
	ReconcileIntervalSec    *int `json:"reconcile_interval_sec"`

	ForwardMaxSSHConnections *int `json:"forward_max_ssh_connections"`

	SecurityKeyFile *string `json:"security_key_file"`

	LoggingLevel  *string `json:"logging_level"`
	LoggingFormat *string `json:"logging_format"`

	LoggingFilePath       *string `json:"logging_file_path"`
	LoggingFileMaxSize    *int    `json:"logging_file_max_size"`
	LoggingFileMaxBackups *int    `json:"logging_file_max_backups"`
	LoggingFileMaxAge     *int    `json:"logging_file_max_age"`
	LoggingFileCompress   *bool   `json:"logging_file_compress"`

	UIDefaultLanguage *string `json:"ui_default_language"`

	UpdateCheckEnabled       *bool `json:"update_check_enabled"`
	UpdateCheckIntervalHours *int  `json:"update_check_interval_hours"`
	UpdateAutoInstall        *bool `json:"update_auto_install"`

	AlertAfterSec *int `json:"alert_after_sec"`
	// AlertWebhookURL is held the way SMTPPassword is: a read never carries
	// it, so an empty or missing one leaves the stored address alone, and
	// AlertWebhookURLClear is what removes it.
	AlertWebhookURL      *string `json:"alert_webhook_url"`
	AlertWebhookURLClear *bool   `json:"alert_webhook_url_clear"`

	SMTPHost     *string `json:"smtp_host"`
	SMTPPort     *int    `json:"smtp_port"`
	SMTPSecurity *string `json:"smtp_security"`
	SMTPAuth     *string `json:"smtp_auth"`
	SMTPUsername *string `json:"smtp_username"`
	// SMTPPassword is the password of the mail server in the clear, sealed
	// before it is stored. It is the one field where an empty value is not
	// stored as it stands: a read never carries the password, so a screen
	// that sends back what it read sends none, and that has to leave the
	// stored one alone. Clearing it is what SMTPPasswordClear is for.
	SMTPPassword      *string `json:"smtp_password"`
	SMTPPasswordClear *bool   `json:"smtp_password_clear"`
	SMTPFrom          *string `json:"smtp_from"`
	SMTPTo            *string `json:"smtp_to"`
	SMTPSkipVerify    *bool   `json:"smtp_skip_verify"`

	// AccountPassword is the password of the account. It is no setting and is
	// never stored: it is asked for when the save leaves this installation
	// less protected, which protectionLowered decides, and is not read
	// otherwise.
	AccountPassword string `json:"account_password"`
}

// apply puts what the body named onto the stored settings and leaves the rest
// of them as they were.
//
// The fields are copied one at a time rather than by anything that walks the
// two structs, because the copying is the list: what a request can write is
// read off these lines, and a field of the stored settings that is not on them
// is one no body reaches. Nothing is validated here. The set that comes out
// goes through the rules as a whole, which is where a value that was refused
// is told apart from a database that could not be written to.
func (r *updateSettingsRequest) apply(s *settings.Settings) {
	if r.APIPort != nil {
		s.APIPort = *r.APIPort
	}
	if r.APIHTTPSEnabled != nil {
		s.APIHTTPSEnabled = *r.APIHTTPSEnabled
	}

	if r.MonitoringIntervalSec != nil {
		s.MonitoringIntervalSec = *r.MonitoringIntervalSec
	}
	if r.ReconnectMaxIntervalSec != nil {
		s.ReconnectMaxIntervalSec = *r.ReconnectMaxIntervalSec
	}
	if r.ReconcileIntervalSec != nil {
		s.ReconcileIntervalSec = *r.ReconcileIntervalSec
	}

	if r.ForwardMaxSSHConnections != nil {
		s.ForwardMaxSSHConnections = *r.ForwardMaxSSHConnections
	}

	if r.SecurityKeyFile != nil {
		s.SecurityKeyFile = *r.SecurityKeyFile
	}

	if r.LoggingLevel != nil {
		s.LoggingLevel = *r.LoggingLevel
	}
	if r.LoggingFormat != nil {
		s.LoggingFormat = *r.LoggingFormat
	}

	if r.LoggingFilePath != nil {
		s.LoggingFilePath = *r.LoggingFilePath
	}
	if r.LoggingFileMaxSize != nil {
		s.LoggingFileMaxSize = *r.LoggingFileMaxSize
	}
	if r.LoggingFileMaxBackups != nil {
		s.LoggingFileMaxBackups = *r.LoggingFileMaxBackups
	}
	if r.LoggingFileMaxAge != nil {
		s.LoggingFileMaxAge = *r.LoggingFileMaxAge
	}
	if r.LoggingFileCompress != nil {
		s.LoggingFileCompress = *r.LoggingFileCompress
	}

	if r.UIDefaultLanguage != nil {
		s.UIDefaultLanguage = *r.UIDefaultLanguage
	}

	if r.UpdateCheckEnabled != nil {
		s.UpdateCheckEnabled = *r.UpdateCheckEnabled
	}
	if r.UpdateCheckIntervalHours != nil {
		s.UpdateCheckIntervalHours = *r.UpdateCheckIntervalHours
	}
	if r.UpdateAutoInstall != nil {
		s.UpdateAutoInstall = *r.UpdateAutoInstall
	}

	if r.AlertAfterSec != nil {
		s.AlertAfterSec = *r.AlertAfterSec
	}
	if r.AlertWebhookURL != nil && strings.TrimSpace(*r.AlertWebhookURL) != "" {
		s.AlertWebhookURL = strings.TrimSpace(*r.AlertWebhookURL)
	} else if r.AlertWebhookURLClear != nil && *r.AlertWebhookURLClear {
		s.AlertWebhookURL = ""
	}

	if r.SMTPHost != nil {
		s.SMTPHost = strings.TrimSpace(*r.SMTPHost)
	}
	if r.SMTPPort != nil {
		s.SMTPPort = *r.SMTPPort
	}
	if r.SMTPSecurity != nil {
		s.SMTPSecurity = *r.SMTPSecurity
	}
	if r.SMTPAuth != nil {
		s.SMTPAuth = *r.SMTPAuth
	}
	if r.SMTPUsername != nil {
		s.SMTPUsername = *r.SMTPUsername
	}
	if r.SMTPFrom != nil {
		s.SMTPFrom = strings.TrimSpace(*r.SMTPFrom)
	}
	if r.SMTPTo != nil {
		s.SMTPTo = strings.TrimSpace(*r.SMTPTo)
	}
	if r.SMTPSkipVerify != nil {
		s.SMTPSkipVerify = *r.SMTPSkipVerify
	}
}

// applyPassword puts the password the body carries onto the stored settings,
// sealed. It is apart from apply because sealing can fail, and a failure there
// is this end failing rather than a value that was refused.
//
// A password that is sent is stored; an empty or missing one leaves the stored
// one as it is; smtp_password_clear with no password removes it.
func (r *updateSettingsRequest) applyPassword(s *settings.Settings, cipher *crypto.Cipher) error {
	if r.SMTPPassword != nil && *r.SMTPPassword != "" {
		sealed, err := cipher.Encrypt(*r.SMTPPassword)
		if err != nil {
			return err
		}

		s.SMTPPassword = sealed

		return nil
	}

	if r.SMTPPasswordClear != nil && *r.SMTPPasswordClear {
		s.SMTPPassword = ""
	}

	return nil
}

// namesProtection says whether the body names one of the settings
// protectionLowered reads. A body that names none of them cannot lower the
// protection, so the save reads nothing ahead of its transaction for it.
func (r *updateSettingsRequest) namesProtection() bool {
	return r.APIHTTPSEnabled != nil || r.LoggingLevel != nil || r.LoggingFilePath != nil ||
		r.LoggingFileMaxSize != nil || r.LoggingFileMaxBackups != nil || r.LoggingFileMaxAge != nil ||
		r.UpdateAutoInstall != nil || r.AlertAfterSec != nil || r.AlertWebhookURL != nil ||
		r.AlertWebhookURLClear != nil || r.SMTPHost != nil || r.SMTPPort != nil || r.SMTPTo != nil
}

// lumberjackDefaultMaxSizeMB is the size a log file is rotated at when the
// stored size is 0. The startup hands the stored size to lumberjack as it is,
// and lumberjack reads 0 as this.
const lumberjackDefaultMaxSizeMB = 100

// protectionLowered names each setting a change from before to after leaves
// this installation less protected by, under the name the change is reported
// by, or nothing when after is protected as well as before.
//
// These are the settings that do what the calls asking for the password of the
// account do, without it. Serving over plain HTTP hands the session cookie and
// every password typed into the screens to whoever is on the path. A log
// written at a higher level leaves out the lines that would show what a
// session did, and a log kept for fewer files, fewer days or smaller files
// throws away the lines that already did, which is what emptying the log asks
// the password for. An install that runs on its own installs and restarts the
// way the update asks the password for. A log written to another file leaves
// the one that is watched without the lines that follow, and an alert sent
// later, or no longer sent where it went, leaves the people who watch for it
// not hearing of an outage that somebody working through a session that is not
// theirs can cause.
//
// Only a change in that direction is named. Turning HTTPS on, writing more of
// the log, keeping more of it and turning the install off are not, and neither
// is a value sent again as it is stored, so that a screen that sends its whole
// card back is not asked for the password over the boxes nobody touched. The
// log file is named whatever it is moved to, since this end cannot tell a file
// somebody watches from one nobody does.
//
// An alert is named by where it goes: the webhook address and the mail server,
// its port and its recipients. Setting one where none was, and adding a
// recipient, are not named, since every place an alert went before is a place
// it still goes. The delay is named only where an alert was sent somewhere
// before, since with nowhere to send it a longer delay holds back nothing.
// The other mail settings are not named: they say how a message is sent and
// not where to, and the ones that move the stored mail password ask for that
// password already.
//
// A 0 is read the way lumberjack reads it: a count or an age of 0 removes
// nothing on its own account, so 0 to any number keeps less, and any number to
// 0 keeps more. A size of 0 is lumberjackDefaultMaxSizeMB. The size is named
// only while a count of files bounds the log, since with no count it changes
// how the lines are split up and not how many of them are kept.
func protectionLowered(before *settings.Settings, after *settings.Settings) []string {
	var lowered []string

	if before.APIHTTPSEnabled && !after.APIHTTPSEnabled {
		lowered = append(lowered, "api.https_enabled")
	}

	if logLevelRaised(before.LoggingLevel, after.LoggingLevel) {
		lowered = append(lowered, "logging.level")
	}

	if fewerKept(before.LoggingFileMaxBackups, after.LoggingFileMaxBackups) {
		lowered = append(lowered, "logging.file.max_backups")
	}

	if fewerKept(before.LoggingFileMaxAge, after.LoggingFileMaxAge) {
		lowered = append(lowered, "logging.file.max_age")
	}

	if after.LoggingFileMaxBackups > 0 &&
		logFileSizeMB(after.LoggingFileMaxSize) < logFileSizeMB(before.LoggingFileMaxSize) {
		lowered = append(lowered, "logging.file.max_size")
	}

	if before.LoggingFilePath != after.LoggingFilePath {
		lowered = append(lowered, "logging.file.path")
	}

	if !before.UpdateAutoInstall && after.UpdateAutoInstall {
		lowered = append(lowered, "update.auto_install")
	}

	return append(lowered, alertsLowered(before, after)...)
}

// alertsLowered names each alert setting a change from before to after leaves
// an alert reaching fewer of the places it reached, or reaching them later, the
// way protectionLowered describes.
func alertsLowered(before *settings.Settings, after *settings.Settings) []string {
	var lowered []string

	if alert.ConfigOf(before).Enabled() && after.AlertAfterSec > before.AlertAfterSec {
		lowered = append(lowered, "alert.after_sec")
	}

	if before.AlertWebhookURL != "" && after.AlertWebhookURL != before.AlertWebhookURL {
		lowered = append(lowered, "alert.webhook_url")
	}

	if before.SMTPHost == "" {
		return lowered
	}

	// Mail turned off, or moved to another server, is named once, under the
	// server. The port and the recipients are named while the server stays.
	if after.SMTPHost != before.SMTPHost {
		return append(lowered, "alert.smtp.host")
	}

	if after.SMTPPort != before.SMTPPort {
		lowered = append(lowered, "alert.smtp.port")
	}

	if recipientDropped(before.SMTPTo, after.SMTPTo) {
		lowered = append(lowered, "alert.smtp.to")
	}

	return lowered
}

// recipientDropped says whether an address before sends mail to is not among
// the ones after sends it to.
func recipientDropped(before string, after string) bool {
	kept := make(map[string]bool)

	for _, recipient := range settings.MailRecipients(after) {
		kept[recipient] = true
	}

	for _, recipient := range settings.MailRecipients(before) {
		if !kept[recipient] {
			return true
		}
	}

	return false
}

// alertTargetsAdded names each alert setting a change from before to after
// sends an alert somewhere it was not sent, under the name the change is
// reported by, or nothing when every place after sends an alert to is a place
// before sent it to.
//
// The places are the webhook address, the mail server and its port, the
// recipients, and the sender. A webhook or a mail server set where none was,
// or replaced, is named, and so is the port of a mail server that stays. A
// recipient is named when after sends to an address before did not, which is
// recipientDropped read the other way, whether or not a mail server is set: a
// recipient added now is sent to from the moment one is. The sender is a place
// as well, since a mail server that cannot deliver a message sends it back to
// the sender, often with the alert in it, and it is named the way a recipient
// is: set where none was or replaced, spaces round it aside, whether or not a
// mail server is set. Removing one of them, and sending one again as it is
// stored, names nothing.
func alertTargetsAdded(before *settings.Settings, after *settings.Settings) []string {
	var added []string

	if after.AlertWebhookURL != "" && after.AlertWebhookURL != before.AlertWebhookURL {
		added = append(added, "alert.webhook_url")
	}

	if after.SMTPHost != "" && after.SMTPHost != before.SMTPHost {
		added = append(added, "alert.smtp.host")
	} else if after.SMTPHost != "" && after.SMTPPort != before.SMTPPort {
		added = append(added, "alert.smtp.port")
	}

	if recipientDropped(after.SMTPTo, before.SMTPTo) {
		added = append(added, "alert.smtp.to")
	}

	from := strings.TrimSpace(after.SMTPFrom)
	if from != "" && from != strings.TrimSpace(before.SMTPFrom) {
		added = append(added, "alert.smtp.from")
	}

	return added
}

// alertTargetsRefused refuses a change from before to after that sends the
// alerts somewhere they were not sent, when the request came with a token that
// was not made with the read scope, and answers nil otherwise.
//
// An alert carries the address, the SSH port and the id of the Host a forward
// goes through, the port the forward opens and the last error it failed with,
// on every down and up, which is what read is the scope for. The settings
// scope opens the save, so without this a token that cannot read one Host
// could have every alert sent to an address it picked and read them there. A
// session reads all of it anyway, and is not held to this. Removing a place,
// which leaves the alerts reaching fewer of them, is protectionLowered's to
// decide.
func alertTargetsRefused(c *echo.Context, before *settings.Settings, after *settings.Settings) *refusal {
	if !tokenLacksScope(c, TokenScopeRead) || len(alertTargetsAdded(before, after)) == 0 {
		return nil
	}

	return tokenScopeRefusal(c, TokenScopeRead)
}

// logLevelRaised says whether after writes fewer lines than before. A level
// the logger does not know is no level to compare: the rules refuse it on the
// way in, and a stored one is what setLogLevel reports.
func logLevelRaised(before string, after string) bool {
	from, err := zapcore.ParseLevel(before)
	if err != nil {
		return false
	}

	to, err := zapcore.ParseLevel(after)
	if err != nil {
		return false
	}

	return to > from
}

// fewerKept says whether a bound on the rotated log files, a count or a number
// of days, keeps less after than before, where 0 is no bound at all.
func fewerKept(before int, after int) bool {
	if after <= 0 {
		return false
	}

	return before <= 0 || after < before
}

// logFileSizeMB is the size a log file is rotated at, as lumberjack reads the
// stored one.
func logFileSizeMB(stored int) int {
	if stored == 0 {
		return lumberjackDefaultMaxSizeMB
	}

	return stored
}

// keyFileCodes are the codes keyFileRefused answers under: those of a save, or
// those of an import of the settings.
type keyFileCodes struct {
	anotherKey  errorCode
	writeFailed errorCode
}

// What a token made without read is told in place of what is wrong with the
// file at the key path it named, and its English.
const (
	textKeyFileReasonWithheld textCode = "settings.security_key_file.reason_withheld"
	keyFileReasonWithheld     string   = "a reason not shown to a token made without the read scope"
)

// keyFileRefused leaves the key in use in the key file after names, where that
// differs from the one before names, and hands back what to refuse the change
// with when it cannot, or nil.
//
// The next startup reads its key from the stored path, and makes a new one
// where there is no file. A new key opens none of the stored passwords, and a
// startup that finds them all closed stops rather than serving an API that
// cannot build a tunnel, so a path stored with nothing behind it is a service
// that does not come back after its next restart. The key in use is written
// there instead, with the directories above it, the way the first startup
// writes a new one. A file that is there already is taken when it holds the
// key in use, which a path spelled another way for the same file does, and is
// otherwise left alone and refused: written over, it would be a key somebody
// else may still need.
//
// The path is read against installDir the way the startup reads it, and only
// after the rules have passed it: they are what keep it off the database file
// and off the files SQLite keeps beside it. The key is written while the
// transaction is open, and is written into a small file, which is no wait the
// single connection has to be held through for long.
//
// withheld is a token made without read. What is wrong with the file is said
// with the directory of the installation in front of the path, which
// GET /api/settings keeps from that token, so it is told the code and the path
// it named with a phrase for the rest. The whole of it is in the log.
func keyFileRefused(cipher *crypto.Cipher, logger *zap.Logger, installDir string, before *settings.Settings,
	after *settings.Settings, codes keyFileCodes, withheld bool) *refusal {
	if after.SecurityKeyFile == before.SecurityKeyFile {
		return nil
	}

	path := after.SecurityKeyFile
	if !filepath.IsAbs(path) {
		path = filepath.Join(installDir, path)
	}

	err := cipher.WriteKeyFile(path, logger)
	if errors.Is(err, crypto.ErrKeyFileHoldsAnotherKey) {
		logger.Warn("the key file the settings name is there already and is not one that holds the "+
			"encryption key in use. The settings were not stored",
			logid.SettingsKeyFileRefused.Field(),
			zap.String("key_file", path),
			zap.Error(err))

		if withheld {
			return refuse(http.StatusBadRequest, codes.anotherKey,
				errorArgs{"path": after.SecurityKeyFile, "reason": keyFileReasonWithheld}).
				named(map[string]textCode{"reason": textKeyFileReasonWithheld}, nil)
		}

		return refuse(http.StatusBadRequest, codes.anotherKey,
			errorArgs{"path": after.SecurityKeyFile, "reason": err.Error()})
	}
	if err != nil {
		logger.Error("failed to write the encryption key in use to the key file the settings name. "+
			"The settings were not stored",
			logid.SettingsKeyFileWriteFailed.Field(),
			zap.String("key_file", path),
			zap.Error(err))
		return refuse(http.StatusInternalServerError, codes.writeFailed, errorArgs{"path": after.SecurityKeyFile})
	}

	return nil
}

// passwordChanged says whether the body asked for the stored password to be
// replaced or removed.
func (r *updateSettingsRequest) passwordChanged() bool {
	return (r.SMTPPassword != nil && *r.SMTPPassword != "") ||
		(r.SMTPPasswordClear != nil && *r.SMTPPasswordClear)
}

// mailTargetMoved says whether the password stored for one mail server would
// now be sent somewhere else, or sent where it can be read on the way: the
// server, its port, the user it logs in as or the connection security changed,
// or the check of the certificate was turned off.
func mailTargetMoved(before *settings.Settings, after *settings.Settings) bool {
	return before.SMTPHost != after.SMTPHost ||
		before.SMTPPort != after.SMTPPort ||
		before.SMTPUsername != after.SMTPUsername ||
		before.SMTPSecurity != after.SMTPSecurity ||
		(!before.SMTPSkipVerify && after.SMTPSkipVerify)
}

// guardStoredPassword keeps the stored mail password with the server it was
// given for.
//
// A read never answers with the password, and that is worth nothing if a body
// can name another server and have the stored password sent to it: a save
// would send it with the next alert and a test would send it at once. So a
// body that moves the target has to carry the password again. One that turns
// the login off or clears the password does not, and the stored password is
// dropped for it: kept, it would go to the new server the moment the login was
// turned back on, which the next body could do without moving anything.
func guardStoredPassword(req *updateSettingsRequest, before *settings.Settings, after *settings.Settings) *refusal {
	if before.SMTPPassword == "" || !mailTargetMoved(before, after) {
		return nil
	}

	if req.SMTPPassword != nil && *req.SMTPPassword != "" {
		return nil
	}

	if after.SMTPAuth == settings.SMTPAuthNone || (req.SMTPPasswordClear != nil && *req.SMTPPasswordClear) {
		after.SMTPPassword = ""

		return nil
	}

	return refuse(http.StatusBadRequest, errSettingsSMTPPasswordRequired)
}

// settingsRefusal answers a set Validate or ValidateFiles refused on a save or
// a test of the alerts. The language and the alert settings are answered under
// codes of their own, since what a screen does with them is more than repeat
// the value; the rest under settings.refused, by settingRefused.
func settingsRefusal(err error, updated *settings.Settings) *refusal {
	if errors.Is(err, settings.ErrLanguageUnsupported) {
		return refuse(http.StatusBadRequest, errSettingsLanguageUnsupported, errorArgs{
			"language":  updated.UIDefaultLanguage,
			"languages": strings.Join(settings.Languages(), ", "),
		})
	}

	var refused *settings.SettingError
	if errors.As(err, &refused) {
		value := refused.Value

		switch refused.Rule {
		case settings.ErrAlertAfterInvalid:
			return refuse(http.StatusBadRequest, errSettingsAlertAfterInvalid, errorArgs{
				"value": value,
				"min":   strconv.Itoa(settings.MinAlertAfterSec),
				"max":   strconv.Itoa(settings.MaxAlertAfterSec),
			})
		case settings.ErrWebhookURLInvalid:
			return refuse(http.StatusBadRequest, errSettingsWebhookURLInvalid, errorArgs{"value": value})
		case settings.ErrSMTPHostInvalid:
			return refuse(http.StatusBadRequest, errSettingsSMTPHostInvalid, errorArgs{"value": value})
		case settings.ErrSMTPPortInvalid:
			return refuse(http.StatusBadRequest, errSettingsSMTPPortInvalid, errorArgs{"value": value})
		case settings.ErrSMTPSecurityInvalid:
			return refuse(http.StatusBadRequest, errSettingsSMTPSecurityInvalid, errorArgs{"value": value})
		case settings.ErrSMTPAuthInvalid:
			return refuse(http.StatusBadRequest, errSettingsSMTPAuthInvalid, errorArgs{"value": value})
		case settings.ErrSMTPFromRequired:
			return refuse(http.StatusBadRequest, errSettingsSMTPFromRequired)
		case settings.ErrSMTPFromInvalid:
			return refuse(http.StatusBadRequest, errSettingsSMTPFromInvalid, errorArgs{"value": value})
		case settings.ErrSMTPToRequired:
			return refuse(http.StatusBadRequest, errSettingsSMTPToRequired)
		case settings.ErrSMTPToInvalid:
			return refuse(http.StatusBadRequest, errSettingsSMTPToInvalid, errorArgs{"value": value})
		case settings.ErrSMTPUsernameRequired:
			return refuse(http.StatusBadRequest, errSettingsSMTPUserRequired)
		}
	}

	return settingRefused(err, errSettingsRefused)
}

// settingRefused answers a refusal of the settings under code, with the
// sentence the settings package wrote in {reason}.
//
// The code stays the one the call has always answered with, and so does the
// sentence, so a script that matches either goes on matching. What a rule of
// the settings package refused is named beside them, the way named hands a
// value over: reason_code is the sentence of the rule, and the values it is
// written with arrive under their own names, the setting and the file of the
// installation it names among them with a code of their own. A screen that
// knows the codes says the reason in its own language, and one that does not
// shows the English.
//
// A settings import answers through here alone rather than through
// settingsRefusal. Its refusal has always been import.settings.refused, the
// language and the alert settings included, and a script that imports a file
// tells a refused file by that code; the rule is in reason_code either way.
func settingRefused(err error, code errorCode) *refusal {
	answer := refuse(http.StatusBadRequest, code, errorArgs{"reason": err.Error()})

	var refused *settings.SettingError
	if !errors.As(err, &refused) {
		return answer
	}

	reasonCode, known := settingsReasonTexts[refused.Rule]
	if !known {
		return answer
	}

	codes := map[string]textCode{"reason": reasonCode}
	values := textArgs{"value": refused.Value}

	for name, value := range refused.Values {
		values[name] = value
	}

	for name, id := range refused.Named {
		named, known := settingsWordTexts[name][id]
		if known {
			codes[name] = named
		}
	}

	return answer.named(codes, values)
}

// The sentences a refusal of the settings gives its reason by, one per rule of
// the settings package. Each is the sentence that package writes, with the
// values in it named: {value} is the value that was refused, {setting} the
// setting a rule more than one setting is held to was broken on, {what} the
// file a path names, {log} the log file whose rotation a key file is refused
// beside, and {max} the bound a number was held to.
const (
	textSettingsReasonAPIPortInvalid       textCode = "settings.reason.api_port_invalid"
	textSettingsReasonIntervalInvalid      textCode = "settings.reason.interval_invalid"
	textSettingsReasonPathRequired         textCode = "settings.reason.path_required"
	textSettingsReasonPathAbsolute         textCode = "settings.reason.path_absolute"
	textSettingsReasonPathClimbsOut        textCode = "settings.reason.path_climbs_out"
	textSettingsReasonPathDataDirectory    textCode = "settings.reason.path_data_directory"
	textSettingsReasonPathLinksOut         textCode = "settings.reason.path_links_out"
	textSettingsReasonPathWindowsColon     textCode = "settings.reason.path_windows_colon"
	textSettingsReasonPathWindowsEnding    textCode = "settings.reason.path_windows_ending"
	textSettingsReasonKeyFileNamesFile     textCode = "settings.reason.key_file_names_file"
	textSettingsReasonKeyFileReachesFile   textCode = "settings.reason.key_file_reaches_file"
	textSettingsReasonLogFileNamesFile     textCode = "settings.reason.log_file_names_file"
	textSettingsReasonLogFileReachesFile   textCode = "settings.reason.log_file_reaches_file"
	textSettingsReasonKeyFileRotatedLog    textCode = "settings.reason.key_file_rotated_log"
	textSettingsReasonLogLevelInvalid      textCode = "settings.reason.log_level_invalid"
	textSettingsReasonLogFormatInvalid     textCode = "settings.reason.log_format_invalid"
	textSettingsReasonLogMaxSizeInvalid    textCode = "settings.reason.log_max_size_invalid"
	textSettingsReasonLogMaxBackupsInvalid textCode = "settings.reason.log_max_backups_invalid"
	textSettingsReasonLogMaxAgeInvalid     textCode = "settings.reason.log_max_age_invalid"
	textSettingsReasonLanguageUnsupported  textCode = "settings.reason.ui_language_unsupported"
	textSettingsReasonUpdateCheckInvalid   textCode = "settings.reason.update_check_interval_invalid"
	textSettingsReasonForwardSSHInvalid    textCode = "settings.reason.forward_max_ssh_connections_invalid"

	textSettingsReasonAlertAfterInvalid    textCode = "settings.reason.alert_after_invalid"
	textSettingsReasonWebhookURLInvalid    textCode = "settings.reason.alert_webhook_url_invalid"
	textSettingsReasonSMTPHostInvalid      textCode = "settings.reason.smtp_host_invalid"
	textSettingsReasonSMTPPortInvalid      textCode = "settings.reason.smtp_port_invalid"
	textSettingsReasonSMTPSecurityInvalid  textCode = "settings.reason.smtp_security_invalid"
	textSettingsReasonSMTPAuthInvalid      textCode = "settings.reason.smtp_auth_invalid"
	textSettingsReasonSMTPFromRequired     textCode = "settings.reason.smtp_from_required"
	textSettingsReasonSMTPFromInvalid      textCode = "settings.reason.smtp_from_invalid"
	textSettingsReasonSMTPToRequired       textCode = "settings.reason.smtp_to_required"
	textSettingsReasonSMTPToInvalid        textCode = "settings.reason.smtp_to_invalid"
	textSettingsReasonSMTPUsernameRequired textCode = "settings.reason.smtp_username_required"
)

// The words a reason names a setting by, and the files of the installation a
// path setting may not name.
const (
	textSettingsNameKeyFile         textCode = "settings.name.security_key_file"
	textSettingsNameLogFile         textCode = "settings.name.logging_file_path"
	textSettingsNameMonitoring      textCode = "settings.name.monitoring_interval_sec"
	textSettingsNameReconnect       textCode = "settings.name.reconnect_max_interval_sec"
	textSettingsNameReconcile       textCode = "settings.name.reconcile_interval_sec"
	textSettingsFileDatabase        textCode = "settings.file.database"
	textSettingsFileDatabaseWAL     textCode = "settings.file.database_wal"
	textSettingsFileDatabaseSHM     textCode = "settings.file.database_shm"
	textSettingsFileDatabaseJournal textCode = "settings.file.database_journal"
	textSettingsFileInitialPassword textCode = "settings.file.initial_password"
	textSettingsFileInstallLock     textCode = "settings.file.install_lock"
	textSettingsFileInstallProblem  textCode = "settings.file.install_problem"
	textSettingsFileUpdateCheck     textCode = "settings.file.update_check"
	textSettingsFileInstallReport   textCode = "settings.file.install_report"
	textSettingsFileKeyFile         textCode = "settings.file.security_key_file"
)

// settingsReasonTexts is the sentence of each rule of the settings package.
var settingsReasonTexts = map[error]textCode{
	settings.ErrAPIPortInvalid:             textSettingsReasonAPIPortInvalid,
	settings.ErrIntervalInvalid:            textSettingsReasonIntervalInvalid,
	settings.ErrPathRequired:               textSettingsReasonPathRequired,
	settings.ErrPathAbsolute:               textSettingsReasonPathAbsolute,
	settings.ErrPathClimbsOut:              textSettingsReasonPathClimbsOut,
	settings.ErrPathDataDirectory:          textSettingsReasonPathDataDirectory,
	settings.ErrPathLinksOut:               textSettingsReasonPathLinksOut,
	settings.ErrPathWindowsColon:           textSettingsReasonPathWindowsColon,
	settings.ErrPathWindowsEnding:          textSettingsReasonPathWindowsEnding,
	settings.ErrKeyFileNamesFile:           textSettingsReasonKeyFileNamesFile,
	settings.ErrKeyFileReachesFile:         textSettingsReasonKeyFileReachesFile,
	settings.ErrLogFileNamesFile:           textSettingsReasonLogFileNamesFile,
	settings.ErrLogFileReachesFile:         textSettingsReasonLogFileReachesFile,
	settings.ErrKeyFileRotatedLog:          textSettingsReasonKeyFileRotatedLog,
	settings.ErrLogLevelInvalid:            textSettingsReasonLogLevelInvalid,
	settings.ErrLogFormatInvalid:           textSettingsReasonLogFormatInvalid,
	settings.ErrLogMaxSizeInvalid:          textSettingsReasonLogMaxSizeInvalid,
	settings.ErrLogMaxBackupsInvalid:       textSettingsReasonLogMaxBackupsInvalid,
	settings.ErrLogMaxAgeInvalid:           textSettingsReasonLogMaxAgeInvalid,
	settings.ErrLanguageUnsupported:        textSettingsReasonLanguageUnsupported,
	settings.ErrUpdateCheckIntervalInvalid: textSettingsReasonUpdateCheckInvalid,
	settings.ErrForwardSSHConnsInvalid:     textSettingsReasonForwardSSHInvalid,

	settings.ErrAlertAfterInvalid:    textSettingsReasonAlertAfterInvalid,
	settings.ErrWebhookURLInvalid:    textSettingsReasonWebhookURLInvalid,
	settings.ErrSMTPHostInvalid:      textSettingsReasonSMTPHostInvalid,
	settings.ErrSMTPPortInvalid:      textSettingsReasonSMTPPortInvalid,
	settings.ErrSMTPSecurityInvalid:  textSettingsReasonSMTPSecurityInvalid,
	settings.ErrSMTPAuthInvalid:      textSettingsReasonSMTPAuthInvalid,
	settings.ErrSMTPFromRequired:     textSettingsReasonSMTPFromRequired,
	settings.ErrSMTPFromInvalid:      textSettingsReasonSMTPFromInvalid,
	settings.ErrSMTPToRequired:       textSettingsReasonSMTPToRequired,
	settings.ErrSMTPToInvalid:        textSettingsReasonSMTPToInvalid,
	settings.ErrSMTPUsernameRequired: textSettingsReasonSMTPUsernameRequired,
}

// settingsWordTexts is the code of each word a refusal of the settings package
// names, by the name of the value it is written under and then by what the
// settings package says the word stands for.
var settingsWordTexts = map[string]map[string]textCode{
	"setting": {
		"security_key_file":          textSettingsNameKeyFile,
		"logging_file_path":          textSettingsNameLogFile,
		"monitoring_interval_sec":    textSettingsNameMonitoring,
		"reconnect_max_interval_sec": textSettingsNameReconnect,
		"reconcile_interval_sec":     textSettingsNameReconcile,
	},
	"what": {
		"database":          textSettingsFileDatabase,
		"database_wal":      textSettingsFileDatabaseWAL,
		"database_shm":      textSettingsFileDatabaseSHM,
		"database_journal":  textSettingsFileDatabaseJournal,
		"initial_password":  textSettingsFileInitialPassword,
		"install_lock":      textSettingsFileInstallLock,
		"install_problem":   textSettingsFileInstallProblem,
		"update_check":      textSettingsFileUpdateCheck,
		"install_report":    textSettingsFileInstallReport,
		"security_key_file": textSettingsFileKeyFile,
	},
}

// UpdateSettings stores what the request carries and puts into place whatever
// the running process can take on.
//
// @Summary      Store the settings in the body over the stored ones
// @Description  Answers with what changed and whether a restart is needed. logging.level is the one setting this process takes on without being started again.
// @Description  A new api_port that a local forward opens as its local port is refused with 409; data then carries that local forward and suggested_port, a port neither a local forward, a SOCKS5 proxy nor the stored or asked for api_port holds, or 0 when there is none.
// @Description  A new api_port that the SOCKS5 proxy of a Host opens is refused with 409 under its own error_code; data then carries that Host in socks_host, local_forward left empty, and suggested_port.
// @Description  smtp_password is write-only: a read says only smtp_password_set, an empty or missing one keeps the stored password, and smtp_password_clear removes it. While a password is stored, a body that changes smtp_host, smtp_port, smtp_username or smtp_security, or turns smtp_skip_verify on, has to carry smtp_password, or it is refused with 400 under settings.smtp_password.required; with smtp_auth none or smtp_password_clear the stored password is removed instead.
// @Description  alert_webhook_url is write-only in the same way: a read says only alert_webhook_url_set, an empty or missing one keeps the stored address, and alert_webhook_url_clear removes it. A new address and the clear in one body store the address.
// @Description  A security_key_file that changes has the encryption key in use written to that file before anything is stored, with permission 0600 and the directories above it, so that the next start reads the key the stored passwords open with. A file already there is taken when it holds that key, and is otherwise left as it is and refused with 400 under settings.security_key_file.another_key; a key that cannot be written is answered with 500 under settings.security_key_file.write_failed. Either way nothing was stored.
// @Description  A security_key_file is refused with 400 under settings.refused before anything is written when it names logs/update-install.log, which an update install empties, or a name the rotation of logging_file_path takes for a file it rotated: the log file name without its extension, a dash, a time such as 2026-12-19T01-02-03.000 and the extension, with .gz or without, in the directory of the log file. The case is ignored, a directory linked onto the one the log file is in counts as that directory, and either path changing onto the other is refused. error_args.reason_code is settings.reason.key_file_rotated_log for the rotation, and error_args.log the log file.
// @Description  A security_key_file that a symbolic link on the way leads out of the directory the database file is in is refused with 400 under settings.refused before anything is written, error_args.reason_code settings.reason.path_links_out. Every link is followed to where it ends, the last name included, and so is that directory, so a data directory that is itself a link keeps its key file. A key file stored that way is left as it is at the start, and every save is refused until it is moved inside. logging_file_path is not held to this.
// @Description  A token that was not made with the read scope is refused with 403 under auth.token.scope_missing, scope read, when the save sends the alerts somewhere they did not go: an alert_webhook_url set where none was or replaced, an smtp_host set where none was or replaced, smtp_port changed while smtp_host stays, an address added to smtp_to, or an smtp_from set where none was or replaced, since a mail server sends what it could not deliver back to the sender. An alert carries the address, the SSH port and the id of a Host, the local port and the last error, which read is the scope for. An address that differs only in case is another address, and spaces round one are no change. Removing a webhook, a mail server, a recipient or the sender, and sending one again as it is stored, does not need read, and neither does a session. This is decided before account_password is.
// @Description  account_password is the password of the account. It is asked for when the save leaves this installation less protected: api_https_enabled from true to false, a logging_level that writes fewer lines (debug, info, warn, error, dpanic, panic, fatal in that order), logging_file_max_backups or logging_file_max_age from 0 to a number or to a smaller number, logging_file_max_size to a smaller size while logging_file_max_backups is not 0 (0 is read as 100), logging_file_path to any other path, update_auto_install from false to true, alert_after_sec to a longer delay while a webhook or a mail server is set, a stored alert_webhook_url removed or replaced, a stored smtp_host removed or replaced, smtp_port changed while smtp_host stays, or an address of smtp_to left out while smtp_host stays. A 0 count or age deletes nothing, so a change to 0 is not asked, and neither is a webhook or a mail server set where none was, an address added to smtp_to, or a value sent again as it is stored. Without it that save is refused with 400 under settings.account_password.required, error_args.settings naming the settings, with one that does not open the account with 401 under settings.account_password.wrong, and after too many of those with 429, on the counters the login uses.
// @Tags         settings
// @Accept   json
// @Produce  json
// @Security  CSRFToken
// @Param   body  body  api.updateSettingsRequest  true  "The settings as they should stand"
// @Success  200  {object}  models.Response{data=api.settingsSaved}  "The settings as stored and what changed. A token made without the read scope is answered with no data"
// @Failure  400  {object}  api.errorBody  "A setting broke one of the rules, security_key_file names a file that does not hold the encryption key in use, or account_password is empty where it is asked for. Nothing was stored"
// @Failure  401  {object}  api.errorBody  "account_password does not open this account"
// @Failure  403  {object}  api.errorBody  "The save sends the alerts somewhere they did not go or from another sender and the token does not carry the read scope. Nothing was stored"
// @Failure  409  {object}  api.errorBody{data=api.apiPortTaken}  "api_port is the local port of a local forward or the port of a SOCKS5 proxy. Nothing was stored. A token made without the read scope is told the Host in the way by its id alone, in error_args.host and in data, and of a local forward not where it reaches: error_args.target carries a phrase in its place, named by error_args.target_code, and host_address, target_address and target_port of data are empty"
// @Failure  429  {object}  api.errorBody  "Too many passwords that do not open this account were tried. Retry-After says when to try again"
// @Router       /settings [put]
func (h *SettingsHandler) UpdateSettings(c *echo.Context) error {
	// The body is read into a request of its own and put onto what is stored,
	// so a request that names some of the settings changes those and leaves the
	// rest alone, and a field the request does not carry is one no body can
	// write. Bound onto the stored set itself, every setting the body left out
	// would still keep its value, but the list of what a body may name would be
	// whatever settings.Settings spells in JSON.
	var req updateSettingsRequest

	err := c.Bind(&req)
	if err != nil {
		return unreadableBody(err).answer(c)
	}

	// The password of the account is checked here, before the transaction is
	// opened, for the reason UpdateHost checks its own there: the pool holds a
	// single connection and accountPasswordRefused reads the account through
	// the default handle. The set read for it is read for no other reason than
	// to find out whether the password has to be asked for; what is stored is
	// decided on the set read again inside the transaction.
	passwordWasChecked := false

	if req.namesProtection() {
		var refused *refusal

		passwordWasChecked, refused = h.protectionPasswordRefused(c, &req)
		if refused != nil {
			return refused.answer(c)
		}
	}

	// The stored set is read inside the transaction the write goes into, and
	// through it. The row is written whole, so a set read before the
	// transaction is a set another save may have changed by the time this one
	// writes, and its change would be put back without a word while both saves
	// answered that they stored what they were sent. The single connection the
	// pool holds keeps a second transaction waiting until the first commits,
	// which is what makes the read below see what the first one wrote. The
	// read goes through tx and not h.db, which would wait on that connection
	// forever.
	tx := h.db.Begin()
	err = tx.Error
	if err != nil {
		h.logger.Error("failed to start the transaction", logid.DatabaseTransactionStartFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionBeginFailed)
	}
	defer rollbackUnlessDone(tx)

	stored, err := settings.LoadOpened(tx, h.cipher)
	if err != nil {
		h.logger.Error("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errSettingsReadFailed)
	}

	before := *stored

	updated := *stored
	req.apply(&updated)

	// The rules are run here as well as inside Save so that a value they refuse
	// is answered as a bad request while a database that could not be written
	// to stays a 500. Save reports the two as one error, and the client can act
	// on only one of them.
	err = updated.Validate()
	if err != nil {
		return settingsRefusal(err, &updated).answer(c)
	}

	err = updated.ValidateFiles(h.databaseFile)
	if err != nil {
		return settingsRefusal(err, &updated).answer(c)
	}

	refused := guardStoredPassword(&req, &before, &updated)
	if refused != nil {
		return refused.answer(c)
	}

	// Decided on the set read inside the transaction, for the reason the
	// password is decided again below: a save that landed in between can have
	// turned an address sent again as it was stored into one this save would
	// put back.
	refused = alertTargetsRefused(c, &before, &updated)
	if refused != nil {
		return refused.answer(c)
	}

	// The set the password was decided on was read before the transaction, and
	// a save that landed in between can have turned a change that lowered
	// nothing then into one that lowers something now. It is refused under the
	// code of a missing password, because that is what the client has to do
	// about it: send one.
	lowered := protectionLowered(&before, &updated)
	if len(lowered) > 0 && !passwordWasChecked {
		return refuse(http.StatusBadRequest, errSettingsAccountPasswordRequired,
			errorArgs{"settings": strings.Join(lowered, ", ")}).answer(c)
	}

	// Sealed after the rules are run, so that a set that is refused never
	// has a password sealed for it.
	err = req.applyPassword(&updated, h.cipher)
	if err != nil {
		h.logger.Error("failed to encrypt the mail password", logid.SettingsSmtpPasswordSealFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errSettingsSMTPPasswordSeal)
	}

	// Only a port that changes is held to the local forwards, so a save of
	// another setting is not refused over a port that is already stored.
	if updated.APIPort != before.APIPort {
		refused, err := apiPortRefused(tx, apiPortCodes{errSettingsAPIPortLocalForward, errSettingsAPIPortSocks}, updated.APIPort, before.APIPort,
			h.startup.APIPort, tokenLacksScope(c, TokenScopeRead))
		if err != nil {
			tx.Rollback()
			h.logger.Error("failed to fetch local forwards", logid.LocalForwardListFetchFailed.Field(),
				zap.Error(err), zap.Int("api_port", updated.APIPort))
			return failure(c, http.StatusInternalServerError, errLocalForwardListFailed)
		}
		if refused != nil {
			tx.Rollback()
			return refused.answer(c)
		}
	}

	// Last before the write, so that a save refused for anything else leaves
	// no key file behind, and before the commit, so that a key that could not
	// be put there leaves the stored path where the key is.
	refused = keyFileRefused(h.cipher, h.logger, h.installDir, &before, &updated,
		keyFileCodes{errSettingsKeyFileAnotherKey, errSettingsKeyFileWriteFailed}, tokenLacksScope(c, TokenScopeRead))
	if refused != nil {
		tx.Rollback()
		return refused.answer(c)
	}

	err = settings.Save(tx, &updated, h.cipher)
	if err != nil {
		tx.Rollback()
		h.logger.Error("failed to store the settings", logid.SettingsStoreFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errSettingsStoreFailed)
	}

	changes, err := h.commitAndApply(tx, lowered, &before, &updated)
	if err != nil {
		h.logger.Error("failed to commit the transaction", logid.DatabaseTransactionCommitFailed.Field(), zap.Error(err))
		return failure(c, http.StatusInternalServerError, errTransactionCommitFailed)
	}

	// A password replaced by another is written as the same mask on both
	// sides, so the list above does not see it. The save says so itself,
	// since a save that answered "nothing changed" to a new password would be
	// read as one that did not take it.
	if req.passwordChanged() && before.SMTPPassword != updated.SMTPPassword && !namesChange(changes, smtpPasswordSetting) {
		changes = append(changes, settingsChange{
			Name:    smtpPasswordSetting,
			From:    maskedPassword(before.SMTPPassword),
			To:      maskedPassword(updated.SMTPPassword),
			Applied: appliedNow,
		})
	}

	restart := false
	for _, change := range changes {
		if change.Applied == appliedRestart {
			restart = true
		}
	}

	// A token that cannot read is answered with no data. The settings are
	// what GET /settings answers under read, each change carries what the
	// setting was before, and even the names of the changes say which of the
	// values sent were already stored.
	return answerChange(c, http.StatusOK, settingsSaved{
		Settings:        &updated,
		Changes:         changes,
		RestartRequired: restart,
	}, nil)
}

// commitAndApply commits the save and puts what it stored onto the running
// process, under applying, so that two saves are put into place in the order
// they committed. It answers with every change and what became of it, or with
// the error the commit failed on, in which case nothing was put into place.
//
// Nothing under the lock reads the database: a save that waits on it does so
// inside its own transaction, holding the one connection the pool has.
func (h *SettingsHandler) commitAndApply(tx *gorm.DB, lowered []string, before *settings.Settings,
	after *settings.Settings) ([]settingsChange, error) {
	h.applying.Lock()
	defer h.applying.Unlock()

	err := tx.Commit().Error
	if err != nil {
		return nil, err
	}

	// Written before the changes are put into place, so that a level raised by
	// this very save does not keep the line out of the log, for the reason the
	// line of ClearLogs goes in before the file is emptied.
	if len(lowered) > 0 {
		h.logger.Warn("settings that leave this installation less protected were stored with the "+
			"password of the account",
			logid.SettingsProtectionLowered.Field(),
			zap.Strings("settings", lowered))
	}

	return h.applyChanges(before, after), nil
}

// protectionPasswordRefused reads the stored settings and, where the save
// lowers the protection the way protectionLowered describes, checks the password
// of the account the save carries. It answers whether the password was checked,
// and what to refuse the save with, or nil to go on.
//
// It reads through the default handle and is not to be called from inside a
// transaction, for the reason accountPasswordRefused gives.
func (h *SettingsHandler) protectionPasswordRefused(c *echo.Context, req *updateSettingsRequest) (bool, *refusal) {
	stored, err := settings.LoadOpened(h.db, h.cipher)
	if err != nil {
		h.logger.Error("failed to read the settings", logid.SettingsReadFailed.Field(), zap.Error(err))
		return false, refuse(http.StatusInternalServerError, errSettingsReadFailed)
	}

	updated := *stored
	req.apply(&updated)

	// A set the rules refuse is left to the refusal inside the transaction, so
	// that a value that is wrong is answered as wrong and not as a password
	// that is missing. Nothing of such a set is stored either way. The same
	// goes for a mail server moved without its password, so that the screen
	// asks for that one before it asks for the password of the account rather
	// than after it, which would have the operator type the second one twice.
	if updated.Validate() != nil || updated.ValidateFiles(h.databaseFile) != nil ||
		guardStoredPassword(req, stored, &updated) != nil {
		return false, nil
	}

	// Ahead of the password, so that a token the save is refused to whatever
	// it types is not asked for one, and a password it sends is not checked
	// and counted for a save that cannot go through.
	refused := alertTargetsRefused(c, stored, &updated)
	if refused != nil {
		return false, refused
	}

	lowered := protectionLowered(stored, &updated)
	if len(lowered) == 0 {
		return false, nil
	}

	// An empty box is refused ahead of the check, so that a save with nothing
	// typed is not counted as a guess, and under a code of its own, which is
	// what the screen opens the box on.
	if req.AccountPassword == "" {
		return false, refuse(http.StatusBadRequest, errSettingsAccountPasswordRequired,
			errorArgs{"settings": strings.Join(lowered, ", ")})
	}

	refused = accountPasswordRefused(c, h.db, h.logger, req.AccountPassword, errSettingsAccountPasswordWrong)
	if refused != nil {
		// Written down for the reason the refused emptying of the log is: what
		// the save would have done is what somebody working through a session
		// that is not theirs would want done, and it leaves nothing else
		// behind. The password that was sent is on no line of it.
		if refused.code == errSettingsAccountPasswordWrong {
			h.logger.Warn("a save of the settings that leaves this installation less protected was "+
				"refused: the password does not open the account",
				logid.SettingsUpdateAccountPasswordWrong.Field(),
				zap.Strings("settings", lowered))
		}

		return false, refused
	}

	return true, nil
}

// appliedNowSettings is every setting this process puts into place as it is
// stored, each along with what putting it into place means.
//
// logging.level and ui.default_language are the list. The loggers were built
// around the handle above at startup, so setting the level reaches every logger
// that was handed out, including the one gorm writes through. The periods of
// the monitoring and the reconcile loops are read once by the loops that run on
// them and the port is read once by the server that listens on it, so those are
// stored and wait for a restart.
//
// Which setting belongs in that list is decided here, next to the code that
// puts the value in place, and is carried to the screen in the answer. A screen
// that held the list of its own would go on saying a setting took hold after
// this stopped putting it into place.
//
// It is the one list because two answers are built from it: a save says what
// became of each change, and a read leaves out of what waits for a restart the
// settings that never wait for one. Decided twice, the screen could call the
// same setting in place in one card and still waiting in another.
var appliedNowSettings = map[string]func(h *SettingsHandler, s *settings.Settings) bool{
	"logging.level": func(h *SettingsHandler, s *settings.Settings) bool {
		return h.setLogLevel(s.LoggingLevel)
	},
	// The language has nothing to put into place. This process never reads it:
	// it is read by the browser, out of the answer to the very request that
	// stored it and out of every read after that, so the next screen that is
	// drawn is already drawn in it. Left out of this list it would be reported
	// as waiting for a restart that would change nothing, and the screen would
	// carry that notice until somebody restarted the service to clear it.
	"ui.default_language": func(h *SettingsHandler, s *settings.Settings) bool {
		return true
	},
	// The alert settings are read by the alert watcher on every scan, so the
	// scan after a save runs on what was stored.
	"alert.after_sec":        alertSettingInPlace,
	"alert.webhook_url":      alertSettingInPlace,
	"alert.smtp.host":        alertSettingInPlace,
	"alert.smtp.port":        alertSettingInPlace,
	"alert.smtp.security":    alertSettingInPlace,
	"alert.smtp.auth":        alertSettingInPlace,
	"alert.smtp.username":    alertSettingInPlace,
	smtpPasswordSetting:      alertSettingInPlace,
	"alert.smtp.from":        alertSettingInPlace,
	"alert.smtp.to":          alertSettingInPlace,
	"alert.smtp.skip_verify": alertSettingInPlace,
	// The update settings are read by the update loop on every pass. The
	// interval is one of them: the loop's timer runs at a fixed minute and the
	// pass holds the stored interval against the time of the last look, so a
	// changed interval is the one the next pass decides on.
	"update.check_enabled":        updateSettingInPlace,
	"update.check_interval_hours": updateSettingInPlace,
	"update.auto_install":         updateSettingInPlace,
	// The running forwards read it every time one of them would open one more
	// SSH connection, so it is in place for the next stream they carry.
	forwardSSHConnectionsSetting: func(h *SettingsHandler, s *settings.Settings) bool {
		if h.forwardSSHConnections == nil {
			return false
		}

		h.forwardSSHConnections(s.ForwardMaxSSHConnections)

		return true
	},
}

// forwardSSHConnectionsSetting is the name the SSH connections of a forward go
// by in the list of changes. A settings import puts it into place as a save
// does.
const forwardSSHConnectionsSetting = "tunnel.forward_max_ssh_connections"

// smtpPasswordSetting is the name the password of the mail server goes by in
// the list of changes.
const smtpPasswordSetting = "alert.smtp.password"

func alertSettingInPlace(h *SettingsHandler, s *settings.Settings) bool {
	return true
}

func updateSettingInPlace(h *SettingsHandler, s *settings.Settings) bool {
	return true
}

// namesChange says whether a list of changes has one for the setting.
func namesChange(changes []settingsChange, name string) bool {
	for _, change := range changes {
		if change.Name == name {
			return true
		}
	}

	return false
}

func maskedPassword(sealed string) string {
	if sealed == "" {
		return ""
	}

	return settings.SecretMask
}

// applyChanges puts into place what this process can take on and reports every
// change with what became of it.
func (h *SettingsHandler) applyChanges(before *settings.Settings, after *settings.Settings) []settingsChange {
	diff := settings.Diff(before, after)

	// The list is built even when it is empty, so that a save that changed
	// nothing answers with an empty list rather than with a null the screen
	// would have to tell from a list it failed to read.
	changes := make([]settingsChange, 0, len(diff))

	for _, change := range diff {
		state := appliedRestart

		put, now := appliedNowSettings[change.Name]
		if now && put(h, after) {
			state = appliedNow
		}

		changes = append(changes, settingsChange{
			Name:    change.Name,
			From:    change.From,
			To:      change.To,
			Applied: state,
		})
	}

	return changes
}

// pendingRestart is every setting that is stored with a value this process is
// not running on. It is what the screen says a restart is still owed for.
//
// It is worked out on every read rather than remembered from the save that
// caused it, so that a session opened an hour later and a second browser are
// told the same thing, and so that it clears itself: the process that comes
// back from a restart reads the stored settings as the ones it runs on, and
// there is nothing left to compare against.
//
// The settings above are left out. Their stored value is in place already,
// while the set this process started with still holds the value it started
// with, so a plain comparison would report a log level that is being written
// at. A level the logger refused is the one case that is left out here and
// reported as waiting by a save; it is logged where it is refused, and a level
// that passed Validate is one zap knows.
func (h *SettingsHandler) pendingRestart(stored *settings.Settings) []pendingSetting {
	diff := settings.Diff(&h.startup, stored)

	// The list is built even when it is empty for the same reason the changes
	// of a save are: the screen tells an empty list from one it failed to read
	// by what is in it, not by whether it is there.
	pending := make([]pendingSetting, 0, len(diff))

	for _, change := range diff {
		_, now := appliedNowSettings[change.Name]
		if now {
			continue
		}

		pending = append(pending, pendingSetting{
			Name:    change.Name,
			Running: change.From,
			Stored:  change.To,
		})
	}

	return pending
}

// setLogLevel puts the stored level on the running loggers and reports whether
// it holds. The level passed the rules before it was stored, so a level zap
// cannot read means the two lists of levels drifted apart: that is worth a log
// of its own, and the process stays at the level it was running at rather than
// the answer claiming a level nothing is writing at.
//
// The database handle is set after zap and only once zap took the level, so
// that a level that was refused does not reach half of the logging.
func (h *SettingsHandler) setLogLevel(level string) bool {
	parsed, err := zapcore.ParseLevel(level)
	if err != nil {
		h.logger.Error("the stored log level is not one the logger knows",
			logid.SettingsLogLevelUnknown.Field(),
			zap.String("level", level),
			zap.Error(err))

		return false
	}

	h.logLevel.SetLevel(parsed)
	h.gormLevel.Set(level)

	return true
}
