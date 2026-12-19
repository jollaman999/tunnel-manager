package settings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// settingsID is the primary key of the single row this package keeps. The
// settings describe the one process that reads them, and this setup takes one
// process per database file, so a second row would be a set of settings nobody
// reads. A fixed key makes every read and every write name the same row instead
// of depending on what happens to be stored.
const settingsID = 1

// Settings holds what used to be the api, monitoring, reconcile, security and
// logging sections of the configuration file.
//
// It is one row with a column per setting rather than a table of key and value
// pairs. A column keeps the type the setting has, so a port stays an int and
// compress stays a bool instead of being parsed back out of text on every read,
// Validate sees the whole set at once, and a save is a single UPDATE, so the
// process never reads half of one save and half of the next. Pairs would make
// adding a setting cheaper, which is the smaller job here: the settings are
// read once at startup and written from one screen.
type Settings struct {
	ID uint `gorm:"primaryKey" json:"-"`

	APIPort int `json:"api_port"`

	// APIHTTPSEnabled is what decides whether the port above is served over
	// TLS. It is stored with a column default of true so that a database
	// written by a version that had no such column reads back as HTTPS on:
	// SQLite fills the rows that are already there with the default as the
	// column is added, and a Tunnel Manager server that is upgraded gets the
	// same answer a fresh one does.
	//
	// The column is named here because the name gorm works out from the field
	// is api_http_s_enabled: it knows HTTP as one word and leaves the S of
	// HTTPS on its own.
	APIHTTPSEnabled bool `gorm:"column:api_https_enabled;default:true" json:"api_https_enabled"`

	MonitoringIntervalSec int `json:"monitoring_interval_sec"`
	// ReconnectMaxIntervalSec is the longest a connection that keeps failing
	// waits before it is tried again. The first wait is the monitoring
	// interval and each failure in a row doubles it up to this, so a Host that
	// is down for an hour is not asked every five seconds for all of it, while
	// one that blinked is back within the interval. A value below the
	// monitoring interval leaves every wait at the interval.
	//
	// The column carries its default so that a Tunnel Manager server upgraded
	// onto this version reads back the same answer a fresh one gives.
	ReconnectMaxIntervalSec int `gorm:"default:60" json:"reconnect_max_interval_sec"`
	ReconcileIntervalSec    int `json:"reconcile_interval_sec"`

	// ForwardMaxSSHConnections is how many SSH connections a local forward or
	// a SOCKS5 proxy may hold to its Host at once. It starts on one, and
	// opens more only while transfers queue up on the ones it has: an SSH
	// server serves a connection on one core, and the transfers on it share
	// that core however many there are. One keeps every forward on a single
	// connection. It applies to no service port: the SSH server
	// opens the port of one on a single connection, and a second could not
	// open it again.
	//
	// It is read by the running forwards every time one of them would open
	// one more connection, so it takes hold the moment it is saved, and a
	// lowered number lets the connections over it go once they carry
	// nothing rather than cutting a transfer.
	//
	// The column carries its default so that a Tunnel Manager server upgraded
	// onto this version reads back the same answer a fresh one gives, and is
	// named because the name gorm works out runs SSH into what follows.
	ForwardMaxSSHConnections int `gorm:"column:forward_max_ssh_connections;default:4" json:"forward_max_ssh_connections"`

	SecurityKeyFile string `json:"security_key_file"`

	LoggingLevel  string `json:"logging_level"`
	LoggingFormat string `json:"logging_format"`

	LoggingFilePath string `json:"logging_file_path"`
	// LoggingFileMaxSize is the size in megabytes the log file is rotated at.
	// Zero is read as 100 by lumberjack, which does the rotating.
	LoggingFileMaxSize int `json:"logging_file_max_size"`
	// LoggingFileMaxBackups is how many rotated log files are kept. Zero
	// removes none of them for how many there are, so every one is kept
	// unless LoggingFileMaxAge removes it for its age.
	LoggingFileMaxBackups int `json:"logging_file_max_backups"`
	// LoggingFileMaxAge is how many days a rotated log file is kept. Zero
	// removes none of them for their age.
	LoggingFileMaxAge int `json:"logging_file_max_age"`
	// LoggingFileCompress is on by default. What it compresses is a log that
	// has already been rotated, which nothing reads again except when something
	// has gone wrong, and the text of a log is most of its size: five backups
	// of 100MB come down to a fraction of that. The cost is paid once per
	// rotation, on a file nobody is writing to any more.
	LoggingFileCompress bool `gorm:"default:true" json:"logging_file_compress"`

	// UIDefaultLanguage is the language a browser that has picked none of its
	// own is shown. A browser that has picked one keeps it: the pick belongs to
	// the person reading the screen, and this is what the Tunnel Manager server
	// shows everybody else.
	//
	// It is empty by default, and empty is a value rather than a gap: it means
	// the Tunnel Manager server names no language, so a browser falls back to
	// the one it asks for, which is what every browser did before this setting
	// existed.
	// Defaulting it to "en" would read the same way to Go and mean something
	// else entirely on screen, turning a Korean browser English at the upgrade
	// that added the column. The two cases have to be told apart, so the
	// absence is spelled as the absence.
	//
	// That is also what a row written before the column existed reads back as.
	// The column carries no default, so SQLite fills such a row with NULL and
	// gorm reads NULL into a string as the empty one: a Tunnel Manager server
	// that is upgraded names no language, which is the same answer a fresh one
	// gives.
	//
	// The column is named here for the reason the HTTPS one is: the name gorm
	// works out from the field is uidefault_language, because it knows UI as
	// one word and then runs it into what follows. Every other column is words
	// divided by underscores, and this one would be the exception nobody
	// remembers when they come to write it in a query.
	UIDefaultLanguage string `gorm:"column:ui_default_language" json:"ui_default_language"`

	// UpdateCheckEnabled is whether the newest release is read on a timer. It
	// is on by default: what it costs is one small answer from a public API,
	// nothing is downloaded and nothing is written, and a Tunnel Manager server
	// that does not know a release exists is one whose operator finds out from
	// somewhere else or not at all.
	//
	// The column carries its default so that a Tunnel Manager server upgraded
	// onto this version reads back the same answer a fresh one gives.
	UpdateCheckEnabled bool `gorm:"default:true" json:"update_check_enabled"`
	// UpdateCheckIntervalHours is how often that read happens. Releases are
	// not a thing that happens by the minute, and the answer is only ever used
	// to draw a line on a screen or, where the setting below is on, to start
	// an install that takes the service down: a day is often enough for both
	// and rare enough that nobody is rate limited for it.
	UpdateCheckIntervalHours int `gorm:"default:24" json:"update_check_interval_hours"`
	// UpdateAutoInstall is whether a release that is newer is installed without
	// anybody pressing anything. It is off by default, and that default is the
	// decision this setting exists to leave with the operator.
	//
	// What an install does is replace the executable and restart the service,
	// which takes down every tunnel that is up. When that may happen is not
	// something this program can work out: it depends on what runs over those
	// tunnels and who is relying on them at the time. An operator who knows
	// that can turn this on; one who has not thought about it gets a service
	// that stays where they left it.
	UpdateAutoInstall bool `gorm:"default:false" json:"update_auto_install"`

	// AlertAfterSec is how long a tunnel, a local forward or a SOCKS5 proxy
	// has to have been without a connection before it is reported as down.
	// A connection that drops and comes back within the monitoring interval
	// or two is what a network does now and then, and a message for each of
	// those would teach whoever receives them to stop reading. Five minutes
	// is past that and short enough that somebody hears about an outage while
	// it is still one.
	//
	// The columns below carry their defaults so that a Tunnel Manager server
	// upgraded onto this version reads back what a fresh one gives, and every
	// column is named here because the name gorm works out for SMTP runs the
	// letters into what follows.
	AlertAfterSec int `gorm:"column:alert_after_sec;default:300" json:"alert_after_sec"`
	// AlertWebhookURL is where a down and an up are posted to as JSON. Empty
	// is the webhook switched off.
	//
	// It and the mail server, its port, the user name and the two addresses
	// are not columns of their own. They are held here in the clear and
	// stored sealed in AlertSecrets; see there.
	//
	// It is kept out of the JSON in both directions, the way SMTPPassword is.
	// An address of the kind a chat service hands out lets whoever holds it
	// post to the channel, so a read says whether one is stored and never
	// what it is, and a save reaches it only through the request.
	AlertWebhookURL string `gorm:"-" json:"-"`

	// SMTPHost is the mail server a down and an up are sent through. Empty is
	// mail switched off, which is what a freshly installed Tunnel Manager
	// server is on: there is no mail server this program could guess at.
	SMTPHost string `gorm:"-" json:"smtp_host"`
	SMTPPort int    `gorm:"-" json:"smtp_port"`
	// SMTPSecurity is how the connection to the server is protected: "none",
	// "starttls" or "tls". Implicit TLS on 465 is the default: RFC 8314 names
	// it next to STARTTLS on 587 and prefers it, since no part of the
	// conversation with the server is sent before TLS is up.
	SMTPSecurity string `gorm:"column:smtp_security;default:tls" json:"smtp_security"`
	// SMTPAuth is how this program logs in to the server: "none", "plain" or
	// "login". Neither of the two that send a password does so over a
	// connection that is not protected by TLS. LOGIN is the default, and PLAIN
	// is there for a server that does not offer it.
	SMTPAuth     string `gorm:"column:smtp_auth;default:login" json:"smtp_auth"`
	SMTPUsername string `gorm:"-" json:"smtp_username"`
	// SMTPPassword is held sealed with the key of this installation, the way
	// the password of a Host is. It is kept out of the JSON in both
	// directions: a read of the settings says whether one is stored and never
	// what it is, and a save reaches it only through the request that seals
	// it on the way in.
	SMTPPassword string `gorm:"column:smtp_password" json:"-"`
	SMTPFrom     string `gorm:"-" json:"smtp_from"`
	// SMTPTo is the addresses a message goes to, separated by commas.
	SMTPTo string `gorm:"-" json:"smtp_to"`
	// SMTPSkipVerify turns off the check of the certificate the mail server
	// presents. It is off by default, and what turning it on costs is that
	// anybody who can get between this program and the server can read the
	// password it logs in with.
	SMTPSkipVerify bool `gorm:"column:smtp_skip_verify;default:false" json:"smtp_skip_verify"`

	// AlertSecrets is the webhook address and the mail settings that say
	// where a message goes and as whom, sealed as one JSON document with the
	// key of this installation. The webhook address often carries a token in
	// its path, and the server, the user and the addresses together say who
	// this installation reports to, so a copy of the database file carries
	// none of them readable. What stays in the clear are the modes: the
	// delay, the connection security, the login method and the certificate
	// check.
	//
	// It is one sealed value rather than one per setting because the six are
	// read and written together, by the watcher and by the Settings screen,
	// and one value keeps the port a number inside it instead of a text
	// column. Empty is the six at their defaults, which is what a fresh
	// installation and a reset store without a key at hand.
	//
	// A read leaves it sealed and the six at their defaults. Open fills them
	// in and empties it, so that in memory it holds something only while the
	// six are not what is stored, and Save refuses a set that still holds
	// something: a caller that forgot the key cannot store the defaults over
	// what was sealed. Save seals the six again from the fields.
	AlertSecrets string `gorm:"column:alert_secrets" json:"-"`

	// UpdatedAt is when the row was last written. It is this end's account of
	// that and not a setting anybody chooses, so it is kept out of the JSON: a
	// save binds the request body onto the stored set, which makes every field
	// JSON names a field a client writes, and a stored time a client named is a
	// row claiming it was saved when nobody saved it.
	//
	// It is kept out in both directions because a tag cannot split them, and
	// nothing is reading it. The times the screens draw belong to a Host and to
	// a service port, which are rows of their own, and a settings file an export
	// writes names the settings it carries one by one rather than this struct.
	UpdatedAt time.Time `json:"-"`
}

// Defaults returns what a first startup stores.
//
// Every value is the one the configuration file fell back to while the settings
// lived there, so a deployment that drops its settings sections runs on as it
// did. api.port and monitoring.interval_sec are the exception: they had no
// fallback at all, since a file that left them out was refused, so the values
// the configuration file carried before it was removed are used. logging.file.compress had no
// fallback either and a file that left it out ran with it off, which is what
// stands here.
//
// ui.default_language was never in the configuration file at all. It is written
// out as the empty string rather than left to the zero value, because the empty
// string is the choice here and not a field nobody filled in: it is what keeps
// an installation that is upgraded showing each browser the language that
// browser asks for.
func Defaults() Settings {
	return Settings{
		ID:                    settingsID,
		APIPort:               8888,
		APIHTTPSEnabled:       true,
		MonitoringIntervalSec: 5,
		// A minute is long enough that a Host which is down is asked once a
		// minute rather than every interval, and short enough that one which
		// comes back is not left waiting on this long after it answers.
		ReconnectMaxIntervalSec: 60,
		ReconcileIntervalSec:    5,
		// Four lets four transfers run side by side at the speed one gets
		// alone, on an SSH server with the cores for it, and puts at most
		// four sessions on the Host for a forward that is busy.
		ForwardMaxSSHConnections: 4,
		SecurityKeyFile:          "keys/tunnel-manager.key",
		LoggingLevel:             "info",
		LoggingFormat:            "json",
		LoggingFilePath:          "logs/tunnel-manager.log",
		LoggingFileMaxSize:       100,
		LoggingFileMaxBackups:    5,
		LoggingFileMaxAge:        30,
		LoggingFileCompress:      true,
		UIDefaultLanguage:        "",
		// The check is on and the install is off. Reading what the newest
		// release is costs one request and changes nothing; installing it
		// takes the service down, and when that may happen is the operator's
		// to say.
		UpdateCheckEnabled:       true,
		UpdateCheckIntervalHours: 24,
		UpdateAutoInstall:        false,
		// Both ways of being told are off until somebody names where to send
		// to, and the mail settings wait on what a submission port expects.
		AlertAfterSec:   300,
		AlertWebhookURL: "",
		SMTPHost:        "",
		SMTPPort:        465,
		SMTPSecurity:    SMTPSecurityTLS,
		SMTPAuth:        SMTPAuthLogin,
		SMTPSkipVerify:  false,
	}
}

var validLevels = map[string]bool{
	"debug":  true,
	"info":   true,
	"warn":   true,
	"error":  true,
	"dpanic": true,
	"panic":  true,
	"fatal":  true,
}

var validFormats = map[string]bool{
	"json":    true,
	"console": true,
}

// uiLanguages is every language the UI is drawn in, in the order it offers
// them. It is the list a stored ui.default_language is held against: a code
// that is not on it is a code no catalog is shipped for, and storing it would
// leave every browser that has picked nothing looking at a screen drawn in the
// name of its keys.
//
// The list is written here and not read from the UI files, because this package
// is under no obligation to know where those files live and a list taken from
// the thing it checks would agree with it whatever it said. It is the fourth
// place the languages are named, after app.js, index.html and the catalogs
// themselves, and internal/web is where a test holds all four together.
var uiLanguages = []string{"en", "ko", "ja", "zh", "es", "fr", "de", "pt-BR", "ru", "ar", "hi", "vi", "th"}

var validLanguages = func() map[string]bool {
	known := make(map[string]bool, len(uiLanguages))
	for _, code := range uiLanguages {
		known[code] = true
	}

	return known
}()

// Languages returns the languages the UI is drawn in, in the order it offers
// them. The copy is handed out rather than the list itself, so that a caller
// which sorts or appends to what it is given does not decide what this package
// accepts.
func Languages() []string {
	codes := make([]string, len(uiLanguages))
	copy(codes, uiLanguages)

	return codes
}

// The names the two path settings are refused under. They are the words an
// operator reads on the Settings screen rather than the column names, because
// the sentence they end up in is shown beside the box that was filled in.
const (
	keyFileSetting = "encryption key file"
	logFileSetting = "log file"
)

// settingNames is the name each setting refused under words of its own has in
// the JSON of the settings, keyed by those words. A refusal carries the name
// beside the words, so that a caller that says the setting in another language
// finds it by a name that does not change when the English does.
var settingNames = map[string]string{
	keyFileSetting:            "security_key_file",
	logFileSetting:            "logging_file_path",
	monitoringIntervalSetting: "monitoring_interval_sec",
	reconnectIntervalSetting:  "reconnect_max_interval_sec",
	reconcileIntervalSetting:  "reconcile_interval_sec",
}

// The words the three periods are refused under, which are held to one rule.
const (
	monitoringIntervalSetting = "monitoring interval"
	reconnectIntervalSetting  = "reconnect max interval"
	reconcileIntervalSetting  = "reconcile interval"
)

// The rules Validate and ValidateFiles refuse a setting under, the alert
// settings and the language apart. Each is a value for the reason the alert
// rules are: the API tells them apart and names each with a sentence a screen
// can put in its own language. A refusal under a rule more than one setting is
// held to carries the setting it was broken on, and one under a rule about a
// file of the installation carries the file.
//
// The sentence a refusal under one of them reads as is not the rule: it is
// the sentence the refusal is written with, which names the setting, the value
// and what the value was held to.
var (
	ErrAPIPortInvalid             = errors.New("invalid API port")
	ErrIntervalInvalid            = errors.New("invalid interval")
	ErrLogLevelInvalid            = errors.New("invalid log level")
	ErrLogFormatInvalid           = errors.New("invalid log format")
	ErrLogMaxSizeInvalid          = errors.New("invalid log max size")
	ErrLogMaxBackupsInvalid       = errors.New("invalid log max backups")
	ErrLogMaxAgeInvalid           = errors.New("invalid log max age")
	ErrUpdateCheckIntervalInvalid = errors.New("invalid update check interval")
	ErrForwardSSHConnsInvalid     = errors.New("invalid SSH connections per forward")

	ErrPathRequired      = errors.New("a path is required")
	ErrPathAbsolute      = errors.New("an absolute path")
	ErrPathClimbsOut     = errors.New("a path that climbs out of the data directory")
	ErrPathDataDirectory = errors.New("a path that names the data directory")
	ErrPathLinksOut      = errors.New("a path that a symbolic link leads out of the data directory")

	ErrKeyFileNamesFile   = errors.New("a key file path that names a file of the installation")
	ErrKeyFileReachesFile = errors.New("a key file path that is another name of a file of the installation")
	ErrLogFileNamesFile   = errors.New("a log file path that names a file of the installation")
	ErrLogFileReachesFile = errors.New("a log file path that is another name of a file of the installation")
	ErrKeyFileRotatedLog  = errors.New("a key file path that the log rotation takes for a rotated log file")
)

// pathRefused is a refusal of one of the two path settings, written with the
// sentence that names the setting and the path.
func pathRefused(rule error, setting string, path string, sentence string) error {
	return &SettingError{
		Rule:     rule,
		Value:    path,
		Values:   map[string]string{"setting": setting},
		Named:    map[string]string{"setting": settingNames[setting]},
		sentence: sentence,
	}
}

// validateDataPath holds a stored path inside the installation.
//
// Both paths this is used on, the log file and the encryption key file, are
// read against the directory the database file is in, and an absolute one used
// to win over that directory. That made either setting a way to name any file
// on the machine: the startup creates the log file and appends to it, with the
// process running as root in the installation the service registers, and the
// Logs screen reads the tail of that same file back. Saving one setting and
// pressing Restart was therefore enough to have a root process create
// /etc/cron.d/something and write into it. An operator who may change the
// settings is trusted with this installation, which is not the same as being
// trusted with the host it runs on, and the two were the same thing as long as
// the path was free.
//
// So both paths name a place inside the installation directory: a relative
// path, which every default already is, that does not climb back out of it.
// The path is refused rather than repaired, for the reason the language codes
// are: a value repaired on the way in is one the screen goes on showing as it
// was typed while the server runs on something else.
//
// The check is made with filepath, so it is the rules of the platform the
// process runs on that decide what is absolute. A drive letter and a UNC share
// are absolute on Windows and are two more ways of naming a place outside,
// which is what the volume test covers.
func validateDataPath(setting string, path string) error {
	if path == "" {
		return pathRefused(ErrPathRequired, setting, path, fmt.Sprintf("the %s is required", setting))
	}

	if filepath.IsAbs(path) || filepath.VolumeName(path) != "" {
		return pathRefused(ErrPathAbsolute, setting, path, fmt.Sprintf("invalid %s path: %s. It is read "+
			"against the directory the database file is in, so it has to be a relative path and an "+
			"absolute one is refused", setting, path))
	}

	// The names Windows reads as another file are names of their own
	// everywhere else, and refusing them there would refuse a file that is
	// nothing but itself.
	if runtime.GOOS == "windows" {
		err := validateWindowsName(setting, path)
		if err != nil {
			return err
		}
	}

	cleaned := filepath.Clean(path)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return pathRefused(ErrPathClimbsOut, setting, path, fmt.Sprintf("invalid %s path: %s. It has to "+
			"stay under the directory the database file is in, so a path that climbs out of it with .. "+
			"is refused", setting, path))
	}

	if cleaned == "." {
		return pathRefused(ErrPathDataDirectory, setting, path, fmt.Sprintf("invalid %s path: %s. It names "+
			"the data directory itself rather than a file in it", setting, path))
	}

	return nil
}

// validateWindowsName refuses a path that Windows opens as a file other than
// the one it spells.
//
// Windows takes a name apart before it opens it. A dot or a space at the end of
// a name is dropped, so tunnel-manager.db. and "tunnel-manager.db " open the
// database file, and a colon starts the name of a stream of the file before it,
// so tunnel-manager.db::$DATA is the database file as well. Each of them is a
// file of the installation spelt in a way the comparison of names in
// ValidateFiles does not take for that file. A colon has no other use in a
// relative path on Windows, and a name that ends with a dot or a space cannot
// be created there under that name at all, so neither is a file somebody could
// have meant.
//
// It is written without asking which platform it runs on, so that the rule can
// be held to its cases on any of them; validateDataPath is what applies it on
// Windows alone. Both separators are split on, because Windows takes either.
// The . and .. that stand for a directory are not names, and they are left to
// the rules that read the path as a whole.
func validateWindowsName(setting string, path string) error {
	if strings.ContainsRune(path, ':') {
		return pathRefused(ErrPathWindowsColon, setting, path, fmt.Sprintf("invalid %s path: %s. Windows "+
			"reads a colon in a name as the start of a stream of the file before it, so a path with a "+
			"colon in it is refused", setting, path))
	}

	names := strings.FieldsFunc(path, func(r rune) bool {
		return r == '/' || r == '\\'
	})

	for _, name := range names {
		if name == "." || name == ".." {
			continue
		}

		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return pathRefused(ErrPathWindowsEnding, setting, path, fmt.Sprintf("invalid %s path: %s. "+
				"Windows drops a dot or a space at the end of a name and opens the file without it, so a "+
				"name that ends with one is refused", setting, path))
		}
	}

	return nil
}

// ErrWindowsName is what a path validateWindowsName refuses is told apart by.
// An import puts such a path back to its default, as it does one outside the
// installation, and it has to say which of the two it was: a path that is
// inside the installation and is refused for how Windows reads it is not
// helped by a reason that sends the operator looking for where it leaves.
var ErrWindowsName = errors.New("a path Windows opens as another file")

// The two rules of validateWindowsName. Each is ErrWindowsName to errors.Is,
// so that what tells the two apart from a path outside the installation is the
// one value, and is a rule of its own beside it, so that a refusal says which
// of the two ways Windows reads the name it was.
var (
	ErrPathWindowsColon  = fmt.Errorf("%w: a colon in a name", ErrWindowsName)
	ErrPathWindowsEnding = fmt.Errorf("%w: a name that ends with a dot or a space", ErrWindowsName)
)

// initialPasswordFileName is the name the first startup writes the initial
// password under, beside the database file. It is the name internal/auth
// writes it under, spelled again here because that one is unexported and the
// settings are not where the password is written.
const initialPasswordFileName = "initial-password"

// installLockFileName is the name an install holds its lock under for as long
// as it runs, beside the database file. It is the name internal/install takes
// the lock under, spelled again here because that package reads the settings
// and this one cannot read it back. An install takes a file under this name
// for its lock: a log kept there would hold every install off, and an install
// that read it while it was still empty would remove it.
const installLockFileName = "install.lock"

// InstallProblemFile is the name an install started by the Update screen or
// the update loop leaves its reason under when it fails, beside the database
// file. The service removes the file before every such install, so a key or a
// log kept there would be gone after the next one. The service and the install
// both name the file by this name, so the name a setting is refused for is the
// file that is removed.
const InstallProblemFile = "update-install.problem"

// updateCheckFileName is the name the time of the last look for a newer
// release is kept under, beside the database file, spelled again here for the
// same reason as installLockFileName. The service writes it over on every
// look, so a key or a log kept there would be replaced by a time at the next.
const updateCheckFileName = "update-check.last"

// InstallReportFile is where an install started by the Update screen or the
// update loop as a plain child of the service, rather than handed to systemd,
// writes what it says, read against the directory the database file is in. The
// service opens it afresh and empty before every such install, so a key or a
// log kept there would be emptied by the next one. The service opens the report
// under this name, so the name a setting is refused for is the file that is
// emptied.
const InstallReportFile = "logs/update-install.log"

// installFile is a file this installation keeps beside the database file under
// a name no setting chooses, together with the words it is named by in a
// refusal and the name a refusal carries beside those words, which does not
// change when the English does.
//
// keyKept marks a file RepairPaths leaves a stored key file on, which
// keyRepaired explains.
type installFile struct {
	name    string
	what    string
	id      string
	keyKept bool
}

// installFiles lists the files beside the database file that a path setting
// may not name. The three that SQLite adds to the name of the database file are
// here as well as the file itself, because a log appended to the write-ahead
// log or the journal breaks the database as surely as one appended to it.
func installFiles(databaseFile string) []installFile {
	base := filepath.Base(databaseFile)

	return []installFile{
		{name: base, what: "the database file", id: "database"},
		{name: base + "-wal", what: "the write-ahead log of the database file", id: "database_wal"},
		{name: base + "-shm", what: "the shared memory file of the database file", id: "database_shm"},
		{name: base + "-journal", what: "the rollback journal of the database file", id: "database_journal"},
		{name: initialPasswordFileName, what: "the initial password file", id: "initial_password"},
		{name: installLockFileName, what: "the lock an install holds while it runs", id: "install_lock"},
		{name: InstallProblemFile, what: "the reason a failed update leaves for the Update screen",
			id: "install_problem"},
		{name: updateCheckFileName, what: "the time of the last look for a newer release", id: "update_check"},
		{name: InstallReportFile, what: "the report of an update install", id: "install_report", keyKept: true},
	}
}

// keyRepaired says whether RepairPaths puts a stored key file that names file,
// or opens it under another name, back to its default.
//
// The report of an update install is the one it does not. The startup neither
// empties nor removes it, and an install that systemd starts does not write it
// at all, so a key stored there may well be the key in use still. Put back to
// the default, the path would have the startup make a new key that opens none
// of the stored passwords and stop on them, which takes the server away from
// an installation that was running. Left as it is, the startup reads the key it
// always read, and a save is refused until the key is moved off the report.
func keyRepaired(file *installFile) bool {
	return file != nil && !file.keyKept
}

// samePath says whether two paths read against the same directory name the
// same file. The case is ignored: on the file systems of Windows and macOS two
// spellings that differ only in case are one file, and a path that differs
// from another only in case is a mistake rather than a choice on any of them.
func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// installFileNamed returns the file of the installation the path names, or nil
// when it names none of them.
func installFileNamed(path string, databaseFile string) *installFile {
	for _, file := range installFiles(databaseFile) {
		if samePath(path, file.name) {
			return &file
		}
	}

	return nil
}

// sameFile says whether two paths read against dir are one file on the disk
// under two names: a hard link, a symbolic link, or a spelling the file system
// takes for the name of a file that samePath does not, such as the short name
// Windows gives a long one. It can only say so of files that are there, and a
// path that names nothing, or that cannot be looked at, is not one of them; a
// file created under it later is a new file of its own.
func sameFile(dir string, a, b string) bool {
	first, err := os.Stat(filepath.Join(dir, a))
	if err != nil {
		return false
	}

	second, err := os.Stat(filepath.Join(dir, b))
	if err != nil {
		return false
	}

	return os.SameFile(first, second)
}

// maxLinks is how many symbolic links resolvedPath follows in one path before
// it gives up. It is above the number every platform this runs on follows
// itself, forty on Linux, thirty-two on macOS and sixty-three on Windows, so a
// path it gives up on is one the platform cannot open either.
const maxLinks = 64

// resolvedPath is the path read against dir as the process opens it: every
// symbolic link on the way, the last name included, is replaced with what it
// points at. It is the path the logger creates a file under when there is
// nothing there, which is what sameFile cannot ask about: a link to the
// rollback journal SQLite creates for a write, or to a write-ahead log a
// checkpoint has removed, points at no file until SQLite opens one under that
// name, and the log then writes into it.
//
// The path is joined to dir with filepath.Join first, because that is how the
// startup turns a setting into the path it opens, and Join takes a .. away
// with the name before it. A .. the file system would read after a linked
// directory is therefore never seen by it when it comes from the setting, and
// reading it that way here would hold the setting to a file the process does
// not open. The .. in the target of a link is the file system's to read, and
// it climbs out of the directory the link is in after the links before it
// have been followed.
//
// The links are followed one name at a time rather than with EvalSymlinks,
// which fails on a link whose target is not there. Where a name is not there,
// the rest of the path is read as it is spelt, since nothing under it can be a
// link yet. A name that is a junction on Windows is read the way a link is.
//
// It reports false for a path with more links in it than maxLinks, which a
// loop of links is.
func resolvedPath(dir string, path string) (string, bool) {
	start, err := filepath.Abs(filepath.Join(dir, path))
	if err != nil {
		return "", false
	}

	volume := filepath.VolumeName(start)
	resolved := volume + string(filepath.Separator)
	pending := pathNames(start[len(volume):])
	links := 0

	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]

		if name == "." {
			continue
		}

		if name == ".." {
			resolved = filepath.Dir(resolved)
			continue
		}

		next := filepath.Join(resolved, name)

		info, err := os.Lstat(next)
		if err != nil {
			return filepath.Join(append([]string{next}, pending...)...), true
		}

		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			resolved = next
			continue
		}

		target, err := os.Readlink(next)
		if err != nil {
			resolved = next
			continue
		}

		links++
		if links > maxLinks {
			return "", false
		}

		targetVolume := filepath.VolumeName(target)

		switch {
		case filepath.IsAbs(target):
			resolved = targetVolume + string(filepath.Separator)
			target = target[len(targetVolume):]
		case targetVolume == "" && target != "" && os.IsPathSeparator(target[0]):
			resolved = filepath.VolumeName(resolved) + string(filepath.Separator)
		}

		pending = append(pathNames(target), pending...)
	}

	return resolved, true
}

// pathNames splits a path into its names on every separator of the platform,
// so that a path typed with / on Windows is split as one typed with \.
func pathNames(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool {
		return r < 0x80 && os.IsPathSeparator(uint8(r))
	})
}

// reaches says whether two paths read against dir open one file: they are
// one file on the disk now, or the links on the way to them end at one name,
// which holds for a file that is not there yet as well.
func reaches(dir string, a, b string) bool {
	if sameFile(dir, a, b) {
		return true
	}

	first, ok := resolvedPath(dir, a)
	if !ok {
		return false
	}

	second, ok := resolvedPath(dir, b)
	if !ok {
		return false
	}

	return samePath(first, second)
}

// installFileReached returns the file of the installation that the path opens
// under another name, or nil when it opens none of them.
func installFileReached(path string, databaseFile string) *installFile {
	dir := filepath.Dir(databaseFile)

	for _, file := range installFiles(databaseFile) {
		if reaches(dir, path, file.name) {
			return &file
		}
	}

	return nil
}

// The timestamp the rotation of the log file puts into the name of a file it
// rotated, and what it appends to one it compressed afterwards. They are spelled
// out because lumberjack keeps them unexported
// (gopkg.in/natefinch/lumberjack.v2@v2.2.1, backupTimeFormat and
// compressSuffix), as internal/install and the uninstall in internal/api spell
// them for the files they remove.
const (
	rotatedLogTimeFormat     = "2006-01-02T15-04-05.000"
	rotatedLogCompressSuffix = ".gz"
)

// isRotatedLogName says whether the rotation of a log file named logName takes
// name, a file in the same directory, for a file it rotated: the name of the
// log file without its extension, a dash, a time in rotatedLogTimeFormat and the
// extension, with rotatedLogCompressSuffix after it or without. The rotation
// reads the directory whenever the logger opens the file, and compresses what
// it finds under such a name or removes it as one too many or too old.
//
// The case is ignored, the T of the time included, for the reason samePath
// ignores it: on a file system that takes two spellings for one name, the name
// the rotation renames a log file to is the file the key is kept in.
func isRotatedLogName(name string, logName string) bool {
	extension := filepath.Ext(logName)
	prefix := strings.TrimSuffix(logName, extension) + "-"

	for _, suffix := range []string{extension, extension + rotatedLogCompressSuffix} {
		if len(name) < len(prefix)+len(suffix) {
			continue
		}

		if !strings.EqualFold(name[:len(prefix)], prefix) || !strings.EqualFold(name[len(name)-len(suffix):], suffix) {
			continue
		}

		_, err := time.Parse(rotatedLogTimeFormat, strings.ToUpper(name[len(prefix):len(name)-len(suffix)]))
		if err == nil {
			return true
		}
	}

	return false
}

// keyOnRotatedLog says whether the key file, read against dir, is in the
// directory of the log file under a name the rotation of that log file takes
// for one it rotated.
//
// The names are compared first, which holds for a key that is not written yet.
// The rotation lists the directory the log file is named in, through whatever
// links lead to it, and goes by the name of the log file as it is written, so
// the directory of the log file is followed to where it ends and the key file
// to the name it ends at as well: a directory linked onto the logs, and a key
// file that is a link to a rotated name, put the key where the rotation reaches
// it all the same.
func keyOnRotatedLog(dir string, keyFile string, logFile string) bool {
	logName := filepath.Base(logFile)

	if samePath(filepath.Dir(keyFile), filepath.Dir(logFile)) && isRotatedLogName(filepath.Base(keyFile), logName) {
		return true
	}

	key, ok := resolvedPath(dir, keyFile)
	if !ok {
		return false
	}

	logDir, ok := resolvedPath(dir, filepath.Dir(logFile))
	if !ok {
		return false
	}

	return samePath(filepath.Dir(key), logDir) && isRotatedLogName(filepath.Base(key), logName)
}

// linksOut says whether path, read against dir, ends outside dir once the
// symbolic links on the way are followed.
//
// validateDataPath holds the spelling of the key file inside the data
// directory, and a link in it leads anywhere all the same: a directory linked
// onto /etc, or a key file that is itself a link, has the save write the key in
// use where the link ends, with the directories above it, and the process runs
// as root in the installation the service registers. So both the path
// and dir are followed to where they end, and the one has to be under the
// other. dir is followed as well because an installation whose data
// directory is itself a link, such as /var/lib/tunnel-manager linked onto
// another disk, keeps its files under the directory the link ends at, and a
// link inside it that names that directory by its own path stays inside.
//
// The case is ignored where the file system ignores it, on Windows and macOS,
// so that a link spelling the data directory in another case is taken for it.
// Elsewhere two spellings are two directories, and a directory beside the data
// directory under its name in another case is outside it.
//
// A path with more links in it than resolvedPath follows, which a loop of
// links is, does not leave: the process cannot open it either, so nothing is
// read or written through it anywhere.
func linksOut(dir string, path string) bool {
	base, ok := resolvedPath(dir, ".")
	if !ok {
		return false
	}

	target, ok := resolvedPath(dir, path)
	if !ok {
		return false
	}

	same := func(a, b string) bool { return a == b }
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		same = strings.EqualFold
	}

	if same(target, base) {
		return false
	}

	prefix := base
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}

	return len(target) < len(prefix) || !same(target[:len(prefix)], prefix)
}

// linkedOut is the refusal of a path setting that linksOut says ends outside
// the data directory.
func linkedOut(setting string, path string) error {
	return pathRefused(ErrPathLinksOut, setting, path, fmt.Sprintf("invalid %s path: %s. It has to stay "+
		"under the directory the database file is in, and a symbolic link on the way leads it out of that "+
		"directory", setting, path))
}

// ValidateFiles holds the two path settings apart from each other and from the
// files the installation keeps beside the database file.
//
// validateDataPath keeps both inside the installation directory, and inside it
// is where everything else this installation owns is kept. A log file that
// names the key file, the database file or one of the files SQLite keeps with
// it has the logger append to that file, and the logger is opened first: the
// startup that follows the save writes its lines into the key and then stops
// on a key it cannot read, or into the database and then serves a broken one.
// A key file that names one of them has the startup read, and on a fresh key
// write, a file that is something else.
//
// It is apart from Validate because the name of the database file is not a
// setting: it is the -db the process was started with, so only the caller that
// knows it can ask. The paths are read against the directory the database file
// is in, which is what makes its base name the path a setting would name it by.
//
// A name is not the only way to reach a file. A link in the data directory, or
// a spelling the file system resolves to a name of its own, opens the same file
// under a path no comparison of names catches, so the files that are there are
// also asked whether they are one file. The names are compared first because
// they hold for a file that is not there yet: a log file that names the key
// file before the first key is written still writes into it once it is. For
// the same reason the symbolic links on the way are followed to the name they
// end at whether or not a file is there under it, so a link to the rollback
// journal is refused while there is no journal.
//
// The rotation of the log file is one more thing that writes beside it. A key
// file under a name the rotation takes for a file it rotated is compressed or
// removed by the logger the next startup opens, and the startup after it makes
// a new key that opens none of the stored passwords and stops. It is refused
// whichever of the two paths put it there, since a log file moved onto the
// directory and the name of a key reaches it as surely as a key moved beside
// the log. Only the names the rotation takes are refused, and not the whole
// directory of the log file: a key kept there under a name of its own is
// nothing the rotation touches, and an installation that keeps it there would
// otherwise have every save refused.
//
// The key file may not leave the data directory through a symbolic link on the
// way either, which linksOut explains. RepairPaths leaves a stored key file
// that does alone, for the reason it leaves a key on the report of an update
// install: the key there may be the key in use, and the startup reads it where
// it always did, while a save is refused until the key file is moved inside.
// The log file is not held to it: a logs directory linked onto /var/log is a
// common way to keep the log with the other logs of the host, and holding the
// log to it would refuse every save of such an installation.
//
// It expects both paths to have passed Validate.
func (s *Settings) ValidateFiles(databaseFile string) error {
	dir := filepath.Dir(databaseFile)

	if linksOut(dir, s.SecurityKeyFile) {
		return linkedOut(keyFileSetting, s.SecurityKeyFile)
	}

	file := installFileNamed(s.SecurityKeyFile, databaseFile)
	if file != nil {
		return fileRefused(ErrKeyFileNamesFile, keyFileSetting, s.SecurityKeyFile, *file,
			fmt.Sprintf("invalid %s path: %s. It names %s, which the key would be read from "+
				"and written into", keyFileSetting, s.SecurityKeyFile, file.what))
	}

	file = installFileReached(s.SecurityKeyFile, databaseFile)
	if file != nil {
		return fileRefused(ErrKeyFileReachesFile, keyFileSetting, s.SecurityKeyFile, *file,
			fmt.Sprintf("invalid %s path: %s. It is another name of %s, which the key would be "+
				"read from and written into", keyFileSetting, s.SecurityKeyFile, file.what))
	}

	file = installFileNamed(s.LoggingFilePath, databaseFile)
	if file != nil {
		return fileRefused(ErrLogFileNamesFile, logFileSetting, s.LoggingFilePath, *file,
			fmt.Sprintf("invalid %s path: %s. It names %s, which the log would be written into",
				logFileSetting, s.LoggingFilePath, file.what))
	}

	file = installFileReached(s.LoggingFilePath, databaseFile)
	if file != nil {
		return fileRefused(ErrLogFileReachesFile, logFileSetting, s.LoggingFilePath, *file,
			fmt.Sprintf("invalid %s path: %s. It is another name of %s, which the log would be "+
				"written into", logFileSetting, s.LoggingFilePath, file.what))
	}

	if samePath(s.LoggingFilePath, s.SecurityKeyFile) {
		return fileRefused(ErrLogFileNamesFile, logFileSetting, s.LoggingFilePath, keyFile,
			fmt.Sprintf("invalid %s path: %s. It names the %s, which the log would be written into",
				logFileSetting, s.LoggingFilePath, keyFileSetting))
	}

	if reaches(filepath.Dir(databaseFile), s.LoggingFilePath, s.SecurityKeyFile) {
		return fileRefused(ErrLogFileReachesFile, logFileSetting, s.LoggingFilePath, keyFile,
			fmt.Sprintf("invalid %s path: %s. It is another name of the %s, which the log would "+
				"be written into", logFileSetting, s.LoggingFilePath, keyFileSetting))
	}

	if keyOnRotatedLog(filepath.Dir(databaseFile), s.SecurityKeyFile, s.LoggingFilePath) {
		return &SettingError{
			Rule:   ErrKeyFileRotatedLog,
			Value:  s.SecurityKeyFile,
			Values: map[string]string{"setting": keyFileSetting, "log": s.LoggingFilePath},
			Named:  map[string]string{"setting": settingNames[keyFileSetting]},
			sentence: fmt.Sprintf("invalid %s path: %s. The rotation of the log file %s takes it for a log "+
				"file it rotated, and compresses or removes it", keyFileSetting, s.SecurityKeyFile,
				s.LoggingFilePath),
		}
	}

	return nil
}

// keyFile is the encryption key file as a file the log file may not name. It
// is not among installFiles, because its name is a setting rather than one
// this installation chooses.
var keyFile = installFile{what: "the " + keyFileSetting, id: settingNames[keyFileSetting]}

// fileRefused is a refusal of a path setting that names a file the setting
// may not be, or opens it under another name.
func fileRefused(rule error, setting string, path string, file installFile, sentence string) error {
	return &SettingError{
		Rule:     rule,
		Value:    path,
		Values:   map[string]string{"setting": setting, "what": file.what},
		Named:    map[string]string{"setting": settingNames[setting], "what": file.id},
		sentence: sentence,
	}
}

// ErrLanguageUnsupported is what a ui.default_language that names no catalog is
// refused with. It is a value rather than a sentence built on the spot, so that
// the API can tell this refusal from every other thing Validate says no to and
// answer it under a code of its own, with the list of languages in it.
var ErrLanguageUnsupported = errors.New("invalid UI language")

// The ways the connection to the mail server is protected.
const (
	SMTPSecurityNone     = "none"
	SMTPSecurityStartTLS = "starttls"
	SMTPSecurityTLS      = "tls"
)

// The ways this program logs in to the mail server.
const (
	SMTPAuthNone  = "none"
	SMTPAuthPlain = "plain"
	SMTPAuthLogin = "login"
)

// The bounds of alert.after_sec. Below ten seconds a connection that drops
// for one monitoring interval is already an outage, and past a day the alert
// arrives after whoever needed the tunnel has found out on their own.
const (
	MinAlertAfterSec = 10
	MaxAlertAfterSec = 86400
)

// maxWebhookURLLength bounds the webhook address. It is a URL somebody pastes
// out of another service, and a value much longer than any of those is a paste
// that went wrong.
const maxWebhookURLLength = 2048

// The rules of the alert settings that are refused under a code of their own.
// Each of them is a value rather than a sentence for the reason
// ErrLanguageUnsupported is: the API tells them apart and answers each with a
// sentence a screen can put in its own language.
var (
	ErrAlertAfterInvalid    = errors.New("invalid alert delay")
	ErrWebhookURLInvalid    = errors.New("invalid webhook URL")
	ErrSMTPHostInvalid      = errors.New("invalid mail server")
	ErrSMTPPortInvalid      = errors.New("invalid mail server port")
	ErrSMTPSecurityInvalid  = errors.New("invalid mail connection security")
	ErrSMTPAuthInvalid      = errors.New("invalid mail login method")
	ErrSMTPFromRequired     = errors.New("the sender address is required")
	ErrSMTPFromInvalid      = errors.New("invalid sender address")
	ErrSMTPToRequired       = errors.New("at least one recipient address is required")
	ErrSMTPToInvalid        = errors.New("invalid recipient address")
	ErrSMTPUsernameRequired = errors.New("the mail user name is required")
)

// SettingError is a refusal of one setting that carries the value that was
// refused next to the rule it broke, so that the answer can name the value
// without parsing it back out of a sentence.
//
// Values are the other values the sentence of the refusal is written with, in
// English and under the names a sentence of the caller would ask for them by:
// "setting" for the setting a rule more than one setting is held to was broken
// on, "what" for the file a path names, "max" for the bound a number was held
// to. Named says which of them are words of this package rather than a value
// somebody typed, and what each stands for: the name of the setting in the
// JSON of the settings, or the name of the file of the installation. A caller
// that says them in another language finds them by that.
//
// sentence is what the refusal reads as where it says more than the rule and
// the value. The log, the command line and the reason the API answers with all
// carry it, so it is written out in full rather than put together from the
// rule.
type SettingError struct {
	Rule   error
	Value  string
	Values map[string]string
	Named  map[string]string

	sentence string
}

func (e *SettingError) Error() string {
	if e.sentence != "" {
		return e.sentence
	}

	if e.Value == "" {
		return e.Rule.Error()
	}

	return e.Rule.Error() + ": " + e.Value
}

func (e *SettingError) Unwrap() error {
	return e.Rule
}

func refused(rule error, value string) error {
	return &SettingError{Rule: rule, Value: value}
}

// hasLineBreak says whether a value would end a mail header line early. A
// header is a line, so a value carrying a line break is a header of its own
// written by whoever typed the value.
func hasLineBreak(value string) bool {
	return strings.ContainsAny(value, "\r\n")
}

// validMailHost says whether the mail server is a name or an address that can
// be dialled. It is held to the characters a host name is made of rather than
// resolved, because whether it resolves is a fact about the network at the time
// and not about the setting.
func validMailHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}

	if net.ParseIP(host) != nil {
		return true
	}

	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}

		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}

	return true
}

// MailRecipients splits smtp_to into the addresses it names. An entry left
// empty between two commas is passed over, so a list typed with a comma at the
// end is the list without it.
func MailRecipients(to string) []string {
	var recipients []string

	for _, entry := range strings.Split(to, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			recipients = append(recipients, entry)
		}
	}

	return recipients
}

// validateAlerts holds the alert settings to their rules. The mail settings
// that only matter while mail is on are checked only then, except that a
// value that is there is held to its shape either way, so that what the screen
// shows is never a value the server would refuse the moment mail is turned on.
func (s *Settings) validateAlerts() error {
	if s.AlertAfterSec < MinAlertAfterSec || s.AlertAfterSec > MaxAlertAfterSec {
		return refused(ErrAlertAfterInvalid, strconv.Itoa(s.AlertAfterSec))
	}

	if s.AlertWebhookURL != "" {
		parsed, err := url.Parse(s.AlertWebhookURL)
		if err != nil || len(s.AlertWebhookURL) > maxWebhookURLLength ||
			(parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
			hasLineBreak(s.AlertWebhookURL) {
			return refused(ErrWebhookURLInvalid, s.AlertWebhookURL)
		}
	}

	if s.SMTPHost != "" && !validMailHost(s.SMTPHost) {
		return refused(ErrSMTPHostInvalid, s.SMTPHost)
	}

	if s.SMTPPort < 1 || s.SMTPPort > 65535 {
		return refused(ErrSMTPPortInvalid, strconv.Itoa(s.SMTPPort))
	}

	switch s.SMTPSecurity {
	case SMTPSecurityNone, SMTPSecurityStartTLS, SMTPSecurityTLS:
	default:
		return refused(ErrSMTPSecurityInvalid, s.SMTPSecurity)
	}

	switch s.SMTPAuth {
	case SMTPAuthNone, SMTPAuthPlain, SMTPAuthLogin:
	default:
		return refused(ErrSMTPAuthInvalid, s.SMTPAuth)
	}

	if s.SMTPFrom != "" {
		_, err := mail.ParseAddress(s.SMTPFrom)
		if err != nil || hasLineBreak(s.SMTPFrom) {
			return refused(ErrSMTPFromInvalid, s.SMTPFrom)
		}
	}

	for _, recipient := range MailRecipients(s.SMTPTo) {
		_, err := mail.ParseAddress(recipient)
		if err != nil || hasLineBreak(recipient) {
			return refused(ErrSMTPToInvalid, recipient)
		}
	}

	if s.SMTPHost == "" {
		return nil
	}

	if s.SMTPFrom == "" {
		return refused(ErrSMTPFromRequired, "")
	}

	if len(MailRecipients(s.SMTPTo)) == 0 {
		return refused(ErrSMTPToRequired, "")
	}

	if s.SMTPAuth != SMTPAuthNone && s.SMTPUsername == "" {
		return refused(ErrSMTPUsernameRequired, "")
	}

	return nil
}

// MaxIntervalSec is the ceiling of the three periods the tunnels run on: the
// monitoring interval, the longest wait before reconnecting and the reconcile
// interval. It is an hour. Past it a tunnel that died, a Host that came back
// or a Host that was added would sit unnoticed for longer than anybody would
// wait on it without going to look, so a number beyond it is a typo rather
// than a choice.
//
// A ceiling is also what keeps the period a period. Each is turned into a
// time.Duration by multiplying it by a second, and past 9223372036 seconds
// that product no longer fits and comes out negative, which time.NewTicker
// answers by panicking. The reconcile loop builds its ticker as the process
// comes up, so a stored number that large would end every start.
const MaxIntervalSec = 3600

// MaxForwardSSHConnections is the ceiling of ForwardMaxSSHConnections. Each
// connection a busy forward adds takes one more core of the SSH server, and
// past eight a single forward would ask for more of them than most servers it
// reaches have to give. Every connection is also a login on the Host and on
// each jump host on the way, which their logs and their limits count.
const MaxForwardSSHConnections = 8

// MaxLogFileSizeMB is the ceiling of the size a log file is rotated at, in
// megabytes. It is a terabyte, which no single log file of this program grows
// to on purpose, so a number beyond it is a typo rather than a choice.
//
// lumberjack, which rotates the file, turns the size into bytes by multiplying
// it by a megabyte in an int64. From 8796093022208 that product no longer fits
// and comes out negative, and every line is then refused as longer than the
// file may grow: the log file stops and the refusal reaches the console alone.
const MaxLogFileSizeMB = 1048576

// MaxLogFileAgeDays is the ceiling of the days a rotated log file is kept. It
// is ten years. A number past it is somebody asking for the files to be kept
// for good, and that is what zero already says: lumberjack removes nothing for
// its age then.
//
// lumberjack turns the days into a time.Duration by multiplying them by a day,
// and from 106752 that product no longer fits and comes out negative. The
// cutoff it removes rotated files before then lies in the future, so a number
// meant as "keep them for good" removed every rotated file on the first line
// written.
//
// The number of rotated files kept carries no ceiling: lumberjack compares it
// with the files it finds and multiplies it by nothing.
const MaxLogFileAgeDays = 3650

// Validate holds the rules the configuration file was checked against before
// the settings moved into the database. They matter more here than they did
// there: a file that refuses to start can be edited, while a stored setting
// that refuses to start leaves nothing to edit but the database itself.
func (s *Settings) Validate() error {
	if s.APIPort < 1 || s.APIPort > 65535 {
		return refused(ErrAPIPortInvalid, strconv.Itoa(s.APIPort))
	}

	// api.https_enabled carries no rule of its own. It is a bool, and both of
	// its values start a server: one that speaks TLS and one that speaks in the
	// clear. What could go wrong with it, a certificate that cannot be built or
	// cannot be read back, is not a property of this set and is reported where
	// the certificate is read.

	for _, interval := range []struct {
		setting string
		value   int
	}{
		{monitoringIntervalSetting, s.MonitoringIntervalSec},
		{reconnectIntervalSetting, s.ReconnectMaxIntervalSec},
		{reconcileIntervalSetting, s.ReconcileIntervalSec},
	} {
		if interval.value < 1 || interval.value > MaxIntervalSec {
			return &SettingError{
				Rule:   ErrIntervalInvalid,
				Value:  strconv.Itoa(interval.value),
				Values: map[string]string{"setting": interval.setting, "max": strconv.Itoa(MaxIntervalSec)},
				Named:  map[string]string{"setting": settingNames[interval.setting]},
				sentence: fmt.Sprintf("invalid %s: %d. It is in seconds, from 1 to %d",
					interval.setting, interval.value, MaxIntervalSec),
			}
		}
	}

	// The key file is the one rule that was not in the configuration file. An
	// empty path stops the startup where the key is loaded, and a setting that
	// stops the startup can no longer be corrected by editing a file.
	err := validateDataPath(keyFileSetting, s.SecurityKeyFile)
	if err != nil {
		return err
	}

	if !validLevels[s.LoggingLevel] {
		return &SettingError{Rule: ErrLogLevelInvalid, Value: s.LoggingLevel,
			sentence: fmt.Sprintf("invalid log level: %s", s.LoggingLevel)}
	}

	if !validFormats[s.LoggingFormat] {
		return &SettingError{Rule: ErrLogFormatInvalid, Value: s.LoggingFormat,
			sentence: fmt.Sprintf("invalid log format: %s", s.LoggingFormat)}
	}

	// The log file is held to the same rule as the key file, and an empty one
	// is refused with it. Empty is not how file logging is turned off: the
	// Settings screen refuses an empty box, the startup would open no file and
	// say nothing about why, and the Logs screen would then read a file that
	// nothing writes.
	err = validateDataPath(logFileSetting, s.LoggingFilePath)
	if err != nil {
		return err
	}

	if s.LoggingFileMaxSize < 0 || s.LoggingFileMaxSize > MaxLogFileSizeMB {
		return &SettingError{
			Rule:   ErrLogMaxSizeInvalid,
			Value:  strconv.Itoa(s.LoggingFileMaxSize),
			Values: map[string]string{"max": strconv.Itoa(MaxLogFileSizeMB)},
			sentence: fmt.Sprintf("invalid log max size: %d. It is in megabytes, from 0 to %d",
				s.LoggingFileMaxSize, MaxLogFileSizeMB),
		}
	}
	if s.LoggingFileMaxBackups < 0 {
		return refused(ErrLogMaxBackupsInvalid, strconv.Itoa(s.LoggingFileMaxBackups))
	}
	if s.LoggingFileMaxAge < 0 || s.LoggingFileMaxAge > MaxLogFileAgeDays {
		return &SettingError{
			Rule:   ErrLogMaxAgeInvalid,
			Value:  strconv.Itoa(s.LoggingFileMaxAge),
			Values: map[string]string{"max": strconv.Itoa(MaxLogFileAgeDays)},
			sentence: fmt.Sprintf("invalid log max age: %d. It is in days, from 0 to %d",
				s.LoggingFileMaxAge, MaxLogFileAgeDays),
		}
	}

	// The empty language passes, because it is not a language that was got
	// wrong but this installation naming none: a browser then reads the screen
	// in the language it asks for. Everything else has to be a code a catalog
	// is shipped for, and the comparison is exact. A code is matched against
	// what the browser asks for in lowercase by the UI, but what is stored here
	// is the code itself, so "EN" and "ko-KR" are refused rather than repaired:
	// a setting repaired on the way in is one the screen goes on showing as the
	// operator typed it while the server holds something else.
	if s.UIDefaultLanguage != "" && !validLanguages[s.UIDefaultLanguage] {
		return refused(ErrLanguageUnsupported, s.UIDefaultLanguage)
	}

	// The interval is held away from zero rather than only away from negative.
	// A zero here would be a timer that fires as fast as it can be rearmed,
	// against an API that answers a public repository and counts the requests
	// of whoever asks, so the one value that must not be stored is the one a
	// box left empty reads as. The ceiling is a year, which is the far side of
	// the same thought: a number past it is a typo rather than a schedule.
	//
	// Neither of the two switches carries a rule. Both of their values are
	// states this program runs in, and what is risky about the install one is
	// what it does rather than what it is set to.
	if s.UpdateCheckIntervalHours < 1 || s.UpdateCheckIntervalHours > 8760 {
		return &SettingError{
			Rule:   ErrUpdateCheckIntervalInvalid,
			Value:  strconv.Itoa(s.UpdateCheckIntervalHours),
			Values: map[string]string{"max": "8760"},
			sentence: fmt.Sprintf("invalid update check interval: %d. It is in hours, from 1 to 8760",
				s.UpdateCheckIntervalHours),
		}
	}

	// Zero is refused rather than read as one: a forward always holds the
	// connection it carries its clients over, and one is how to say it holds
	// no more than that.
	if s.ForwardMaxSSHConnections < 1 || s.ForwardMaxSSHConnections > MaxForwardSSHConnections {
		return &SettingError{
			Rule:   ErrForwardSSHConnsInvalid,
			Value:  strconv.Itoa(s.ForwardMaxSSHConnections),
			Values: map[string]string{"max": strconv.Itoa(MaxForwardSSHConnections)},
			sentence: fmt.Sprintf("invalid SSH connections per forward: %d. It is from 1 to %d",
				s.ForwardMaxSSHConnections, MaxForwardSSHConnections),
		}
	}

	return s.validateAlerts()
}

// read returns the stored row, or nil when there is none. It does not validate,
// because the callers that reach for it are the ones that have to look at a row
// which does not pass.
func read(db *gorm.DB) (*Settings, error) {
	var s Settings

	err := db.First(&s, settingsID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the settings: %w", err)
	}

	// The sealed settings are not columns, so they read as their defaults
	// until Open fills them in. The defaults pass the rules, so a startup
	// that reads the row before it has the key is not refused over them.
	s.setAlertSecrets(defaultAlertSecrets())

	// Nothing sealed is no mail server, so the modes are settled here. A
	// sealed set is settled by Open, once the server it names is known.
	if s.AlertSecrets == "" {
		s.settleMailModes()
	}

	return &s, nil
}

// settleMailModes reads the connection security, the login and the port as
// their defaults while no mail server is stored. They say how to reach a
// server, and without one they are only what was stored before anybody set
// mail up: the first startup of an older version stored the defaults it had,
// STARTTLS and PLAIN, and those next to the port the defaults now give would
// draw a card whose port does not fit its security. A stored server keeps
// its modes as they are. Nothing is written here; the settled modes are
// stored by the next save, and a save is compared against them, so it is not
// reported as changing modes the operator did not touch.
func (s *Settings) settleMailModes() {
	if s.SMTPHost != "" {
		return
	}

	d := Defaults()
	s.SMTPPort = d.SMTPPort
	s.SMTPSecurity = d.SMTPSecurity
	s.SMTPAuth = d.SMTPAuth
}

// Load returns the stored settings, storing the defaults first when there is no
// row yet, which is what a first startup finds.
//
// A stored set that does not pass Validate stops the startup rather than being
// repaired here. Repairing it would put the process on values nobody chose
// while the screen keeps showing the stored ones, so the failure names the flag
// that puts the defaults back.
func Load(db *gorm.DB) (*Settings, error) {
	stored, err := read(db)
	if err != nil {
		return nil, err
	}

	if stored == nil {
		created := Defaults()

		err = db.Create(&created).Error
		if err != nil {
			return nil, fmt.Errorf("failed to store the default settings: %w", err)
		}

		return &created, nil
	}

	err = stored.Validate()
	if err != nil {
		return nil, fmt.Errorf("the stored settings are refused: %w. Start with -reset-settings "+
			"to put every setting back to its default", err)
	}

	return stored, nil
}

// LoadOpened is Load with the sealed alert settings opened with the key of
// this installation. It is what every reader of the webhook address and the
// mail settings goes through; Load alone is for the startup, which reads the
// settings before it knows where the key is, and for the readers that need
// none of the six.
//
// A sealed value that does not open fails the read rather than coming back
// as the defaults: an empty mail server is mail switched off, and a watcher
// that read it that way would stop sending alerts without a word.
func LoadOpened(db *gorm.DB, cipher *crypto.Cipher) (*Settings, error) {
	stored, err := Load(db)
	if err != nil {
		return nil, err
	}

	err = stored.Open(cipher)
	if err != nil {
		return nil, err
	}

	err = stored.Validate()
	if err != nil {
		return nil, fmt.Errorf("the stored settings are refused: %w. Start with -reset-settings "+
			"to put every setting back to its default", err)
	}

	return stored, nil
}

// ErrAlertSecretsDoNotOpen is what a read fails with when the sealed alert
// settings do not open with the key in use. The error it is wrapped in carries
// the one crypto.Decrypt gave as well, so crypto.ErrWrongKey can be asked for.
var ErrAlertSecretsDoNotOpen = errors.New("the stored webhook and mail settings do not open with the encryption key in use")

// ErrAlertSecretsNotOpened is what Save refuses a set with that was read and
// never opened. Storing it would seal the defaults over what is stored.
var ErrAlertSecretsNotOpened = errors.New("the stored webhook and mail settings were read without being opened, " +
	"so storing the set would replace them with their defaults")

// alertSecrets is what AlertSecrets holds once it is opened.
type alertSecrets struct {
	WebhookURL   string `json:"alert_webhook_url"`
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPUsername string `json:"smtp_username"`
	SMTPFrom     string `json:"smtp_from"`
	SMTPTo       string `json:"smtp_to"`
}

func defaultAlertSecrets() alertSecrets {
	d := Defaults()

	return d.alertSecrets()
}

func (s *Settings) alertSecrets() alertSecrets {
	return alertSecrets{
		WebhookURL:   s.AlertWebhookURL,
		SMTPHost:     s.SMTPHost,
		SMTPPort:     s.SMTPPort,
		SMTPUsername: s.SMTPUsername,
		SMTPFrom:     s.SMTPFrom,
		SMTPTo:       s.SMTPTo,
	}
}

func (s *Settings) setAlertSecrets(secrets alertSecrets) {
	s.AlertWebhookURL = secrets.WebhookURL
	s.SMTPHost = secrets.SMTPHost
	s.SMTPPort = secrets.SMTPPort
	s.SMTPUsername = secrets.SMTPUsername
	s.SMTPFrom = secrets.SMTPFrom
	s.SMTPTo = secrets.SMTPTo
}

// sealedOnly says whether the set holds sealed alert settings that were not
// opened, so the six fields are the defaults read put there and not what is
// stored.
func (s *Settings) sealedOnly() bool {
	return s.AlertSecrets != ""
}

// Open fills the webhook address and the mail settings in from AlertSecrets
// and empties it. A set with nothing sealed needs no key and keeps what its
// fields hold.
func (s *Settings) Open(cipher *crypto.Cipher) error {
	if s.AlertSecrets == "" {
		return nil
	}

	if cipher == nil {
		return fmt.Errorf("%w: no key was given to open them with", ErrAlertSecretsDoNotOpen)
	}

	plaintext, err := cipher.Decrypt(s.AlertSecrets)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAlertSecretsDoNotOpen, err)
	}

	var secrets alertSecrets

	err = json.Unmarshal([]byte(plaintext), &secrets)
	if err != nil {
		return fmt.Errorf("%w: the opened value is not what was sealed: %w", ErrAlertSecretsDoNotOpen, err)
	}

	s.setAlertSecrets(secrets)
	s.AlertSecrets = ""
	s.settleMailModes()

	return nil
}

// sealAlertSecrets returns what AlertSecrets is stored as for the six fields
// the set holds. The six at their defaults are stored as the empty string, so
// that the defaults a first startup and a reset store need no key.
func (s *Settings) sealAlertSecrets(cipher *crypto.Cipher) (string, error) {
	if s.sealedOnly() {
		return "", ErrAlertSecretsNotOpened
	}

	secrets := s.alertSecrets()
	if secrets == defaultAlertSecrets() {
		return "", nil
	}

	return sealAlertSecrets(secrets, cipher)
}

func sealAlertSecrets(secrets alertSecrets, cipher *crypto.Cipher) (string, error) {
	if cipher == nil {
		return "", errors.New("the webhook and mail settings are sealed with the encryption key, and no key was given")
	}

	plaintext, err := json.Marshal(secrets)
	if err != nil {
		return "", fmt.Errorf("failed to encode the webhook and mail settings: %w", err)
	}

	sealed, err := cipher.Encrypt(string(plaintext))
	if err != nil {
		return "", fmt.Errorf("failed to encrypt the webhook and mail settings: %w", err)
	}

	return sealed, nil
}

// legacyAlertColumns are the columns the six sealed settings were stored in,
// in the clear, by the version that brought the alerts in. That version was
// never released, but a database it wrote may be around, so the columns are
// left in the schema, emptied by SealLegacyAlertColumns and read by nothing
// else.
var legacyAlertColumns = []string{"alert_webhook_url", "smtp_host", "smtp_port", "smtp_username", "smtp_from", "smtp_to"}

// legacyAlertRow is the six legacy columns as they are stored. Every one of
// them may be NULL: AutoMigrate added them to a row that was already there.
type legacyAlertRow struct {
	AlertWebhookURL sql.NullString `gorm:"column:alert_webhook_url"`
	SMTPHost        sql.NullString `gorm:"column:smtp_host"`
	SMTPPort        sql.NullInt64  `gorm:"column:smtp_port"`
	SMTPUsername    sql.NullString `gorm:"column:smtp_username"`
	SMTPFrom        sql.NullString `gorm:"column:smtp_from"`
	SMTPTo          sql.NullString `gorm:"column:smtp_to"`
}

// secrets returns what the row holds, with a port that is not stored read as
// the default.
func (r legacyAlertRow) secrets() alertSecrets {
	port := defaultAlertSecrets().SMTPPort
	if r.SMTPPort.Valid && r.SMTPPort.Int64 != 0 {
		port = int(r.SMTPPort.Int64)
	}

	return alertSecrets{
		WebhookURL:   r.AlertWebhookURL.String,
		SMTPHost:     r.SMTPHost.String,
		SMTPPort:     port,
		SMTPUsername: r.SMTPUsername.String,
		SMTPFrom:     r.SMTPFrom.String,
		SMTPTo:       r.SMTPTo.String,
	}
}

// legacyAlertColumnsPresent says whether the table still has every one of
// the legacy columns. A database made by this version has none of them.
func legacyAlertColumnsPresent(db *gorm.DB) bool {
	for _, column := range legacyAlertColumns {
		if !db.Migrator().HasColumn(&Settings{}, column) {
			return false
		}
	}

	return true
}

// blankedLegacyAlertColumns is what the legacy columns are written as once
// what they held is sealed: nothing, and the port its default, which says
// nothing about any server.
func blankedLegacyAlertColumns() map[string]interface{} {
	return map[string]interface{}{
		"alert_webhook_url": "",
		"smtp_host":         "",
		"smtp_port":         defaultAlertSecrets().SMTPPort,
		"smtp_username":     "",
		"smtp_from":         "",
		"smtp_to":           "",
	}
}

// readLegacyAlertColumns returns what the legacy columns hold, and whether
// they hold anything other than the defaults. A table without them holds
// nothing.
func readLegacyAlertColumns(db *gorm.DB) (alertSecrets, bool, error) {
	if !legacyAlertColumnsPresent(db) {
		return alertSecrets{}, false, nil
	}

	var row legacyAlertRow

	err := db.Table("settings").Select(legacyAlertColumns).Where("id = ?", settingsID).Take(&row).Error
	if err != nil {
		return alertSecrets{}, false, fmt.Errorf("failed to read the webhook and mail settings stored in the clear: %w", err)
	}

	legacy := row.secrets()

	return legacy, legacy != defaultAlertSecrets(), nil
}

// SealLegacyAlertColumns moves the six settings a database written by the
// version before this one holds in the clear into AlertSecrets, sealed with
// the key of this installation, and empties the columns they were in. It
// reports whether it changed anything, and it changes nothing the second time
// it runs: the columns are empty by then.
//
// What is sealed already is not written over. A row holds both only when the
// older version was started on the database again after this one had sealed
// the settings, and the sealed value is the one this version stored and
// answered with. The columns are emptied either way, so no copy stays in the
// clear.
//
// It runs at startup once the key is loaded, which is after the first read of
// the settings. That read does not look at the columns, so it is not refused
// or misled by what they hold.
func SealLegacyAlertColumns(db *gorm.DB, cipher *crypto.Cipher) (bool, error) {
	stored, err := read(db)
	if err != nil {
		return false, err
	}

	if stored == nil {
		return false, nil
	}

	legacy, held, err := readLegacyAlertColumns(db)
	if err != nil || !held {
		return false, err
	}

	update := blankedLegacyAlertColumns()

	if stored.AlertSecrets == "" {
		sealed, err := sealAlertSecrets(legacy, cipher)
		if err != nil {
			return false, err
		}

		update["alert_secrets"] = sealed
	}

	err = db.Table("settings").Where("id = ?", settingsID).Updates(update).Error
	if err != nil {
		return false, fmt.Errorf("failed to store the webhook and mail settings sealed: %w", err)
	}

	return true, nil
}

// RepairPaths puts a stored path that names a place outside the installation
// directory, or one that ValidateFiles refuses against databaseFile, by its name
// or as a link or another name of a file of the installation, back to its
// default, and reports what it changed so the caller can log it. It is run
// by the startup, before the settings are read and before the logger the
// settings describe is opened, which is what would write into the file.
//
// It is here rather than left to Load refusing the row, because the rule the
// two paths are held to is newer than the installations it applies to. A path
// that was stored while an absolute one was accepted is a setting somebody
// chose and the server used to run on, so a startup that refused it would take
// an installation that was working and leave it with no server, and the screen
// that would correct the setting is served by that server. The way out would
// be -reset-settings, which puts back every other setting as well.
//
// Coming up on the default is the safe half of both: the process runs, the log
// and the key are inside the installation directory where the rule wants them,
// and the operator reads in the log what was replaced. What it costs is that a
// key deliberately kept on a volume of its own is no longer read, and the
// startup then creates a new key beside the database and cannot open the
// stored passwords with it. That is loud rather than quiet: the check of the
// stored passwords stops the startup, and the line this writes says which path
// was dropped.
//
// A key file is not put back where the key in it may still be the key in use:
// on the report of an update install (keyRepaired), which only an install
// systemd does not start empties, and under a name the rotation of the log file
// takes for a rotated log, which the rotation compresses or removes only as far
// as the compress setting and the two bounds on the rotated files say. While
// the key is there, putting the path back would turn a startup that reads it
// into one that makes a new key and stops. ValidateFiles still refuses the set,
// so the next save moves the key off it.
//
// The repair is stored and not just held for this process, so that the screen
// shows the path the server is running on. Only the columns that were repaired
// are written, so a row that is refused for some other reason is left for Load
// to report rather than being half repaired here.
func RepairPaths(db *gorm.DB, databaseFile string) ([]Change, error) {
	stored, err := read(db)
	if err != nil {
		return nil, err
	}

	if stored == nil {
		return nil, nil
	}

	defaults := Defaults()
	dir := filepath.Dir(databaseFile)

	keyFile := stored.SecurityKeyFile
	if validateDataPath(keyFileSetting, keyFile) != nil || keyRepaired(installFileNamed(keyFile, databaseFile)) ||
		keyRepaired(installFileReached(keyFile, databaseFile)) {
		keyFile = defaults.SecurityKeyFile
	}

	// A log file that names the key file is the one put back, since it is the
	// log that writes into the key and not the other way round. The key is put
	// back as well only when it sits on the default log file, which is the one
	// place the log can be put back to; the two defaults name different files.
	logFile := stored.LoggingFilePath
	if validateDataPath(logFileSetting, logFile) != nil || installFileNamed(logFile, databaseFile) != nil ||
		installFileReached(logFile, databaseFile) != nil || samePath(logFile, keyFile) ||
		reaches(dir, logFile, keyFile) {
		logFile = defaults.LoggingFilePath
	}

	if samePath(logFile, keyFile) || reaches(dir, logFile, keyFile) {
		keyFile = defaults.SecurityKeyFile
	}

	var changes []Change

	repaired := map[string]interface{}{}

	if keyFile != stored.SecurityKeyFile {
		changes = append(changes, Change{
			Name: "security.key_file",
			From: stored.SecurityKeyFile,
			To:   keyFile,
		})
		repaired["security_key_file"] = keyFile
	}

	if logFile != stored.LoggingFilePath {
		changes = append(changes, Change{
			Name: "logging.file.path",
			From: stored.LoggingFilePath,
			To:   logFile,
		})
		repaired["logging_file_path"] = logFile
	}

	if len(repaired) == 0 {
		return nil, nil
	}

	err = db.Model(&Settings{}).Where("id = ?", settingsID).Updates(repaired).Error
	if err != nil {
		return nil, fmt.Errorf("failed to store the repaired path settings: %w", err)
	}

	return changes, nil
}

// unboundedIntervals are the two periods that were stored with no ceiling
// before MaxIntervalSec held them to one. The longest wait before reconnecting
// is not among them: it carried the ceiling from the version that added it, so
// no installation holds it above.
var unboundedIntervals = []struct {
	name   string
	column string
	field  func(*Settings) *int
}{
	{
		name:   "monitoring.interval_sec",
		column: "monitoring_interval_sec",
		field:  func(s *Settings) *int { return &s.MonitoringIntervalSec },
	},
	{
		name:   "reconcile.interval_sec",
		column: "reconcile_interval_sec",
		field:  func(s *Settings) *int { return &s.ReconcileIntervalSec },
	},
}

// LowerIntervals puts a monitoring or reconcile interval above MaxIntervalSec
// down to it, and reports each one it lowered as a Change from the value it
// held to the ceiling.
//
// The ceiling rather than the default is what it lands on. Somebody who stored
// two hours asked for the tunnels to be looked at seldom, and an hour is the
// nearest the rule allows to that; five seconds would be the opposite of what
// was chosen. A value of zero or below is left alone, since no version ever
// stored one, and it stays for Validate to refuse.
func LowerIntervals(s *Settings) []Change {
	changes, _ := lowerIntervals(s)

	return changes
}

// lowerIntervals is LowerIntervals that also hands back the columns it changed,
// for RepairIntervals to write and nothing else.
func lowerIntervals(s *Settings) ([]Change, map[string]interface{}) {
	var changes []Change

	lowered := map[string]interface{}{}

	for _, interval := range unboundedIntervals {
		field := interval.field(s)
		if *field <= MaxIntervalSec {
			continue
		}

		changes = append(changes, Change{
			Name: interval.name,
			From: strconv.Itoa(*field),
			To:   strconv.Itoa(MaxIntervalSec),
		})
		lowered[interval.column] = MaxIntervalSec
		*field = MaxIntervalSec
	}

	return changes, lowered
}

// RepairIntervals lowers a stored monitoring or reconcile interval above
// MaxIntervalSec to it, and reports what it changed so the caller can log it.
// It is run by the startup before the settings are read, for the reason
// RepairPaths is: the ceiling is newer than the installations it applies to,
// and a number stored while there was none is one the server used to start on.
// Refused by Load, it would leave that installation with no server and so with
// no screen to correct the setting on, and -reset-settings would put back
// every other setting as well.
//
// It is a function of its own rather than a part of RepairPaths because the
// two repairs say different things. A path is put back to its default for
// where it points; an interval is lowered to the ceiling for how large it is,
// and the line the startup writes for it has to say that rather than that a
// default was put back.
//
// Only the columns that were lowered are written, so a row that is refused for
// some other reason is left for Load to report.
func RepairIntervals(db *gorm.DB) ([]Change, error) {
	stored, err := read(db)
	if err != nil {
		return nil, err
	}

	if stored == nil {
		return nil, nil
	}

	changes, lowered := lowerIntervals(stored)
	if len(lowered) == 0 {
		return nil, nil
	}

	err = db.Model(&Settings{}).Where("id = ?", settingsID).Updates(lowered).Error
	if err != nil {
		return nil, fmt.Errorf("failed to store the lowered interval settings: %w", err)
	}

	return changes, nil
}

// unboundedLogLimits are the two numbers of the log rotation that were stored
// with no ceiling before MaxLogFileSizeMB and MaxLogFileAgeDays held them to
// one, each with its ceiling.
var unboundedLogLimits = []struct {
	name    string
	column  string
	ceiling int
	field   func(*Settings) *int
}{
	{
		name:    "logging.file.max_size",
		column:  "logging_file_max_size",
		ceiling: MaxLogFileSizeMB,
		field:   func(s *Settings) *int { return &s.LoggingFileMaxSize },
	},
	{
		name:    "logging.file.max_age",
		column:  "logging_file_max_age",
		ceiling: MaxLogFileAgeDays,
		field:   func(s *Settings) *int { return &s.LoggingFileMaxAge },
	},
}

// LowerLogLimits puts a log size above MaxLogFileSizeMB or a log age above
// MaxLogFileAgeDays down to its ceiling, and reports each one it lowered as a
// Change from the value it held to the ceiling.
//
// The ceiling is what it lands on for the reason LowerIntervals gives: a large
// number asked for a large bound, and the ceiling is the nearest the rule
// allows to it. A negative number is left alone, since no version ever stored
// one, and it stays for Validate to refuse.
func LowerLogLimits(s *Settings) []Change {
	changes, _ := lowerLogLimits(s)

	return changes
}

// lowerLogLimits is LowerLogLimits that also hands back the columns it changed,
// for RepairLogLimits to write and nothing else.
func lowerLogLimits(s *Settings) ([]Change, map[string]interface{}) {
	var changes []Change

	lowered := map[string]interface{}{}

	for _, limit := range unboundedLogLimits {
		field := limit.field(s)
		if *field <= limit.ceiling {
			continue
		}

		changes = append(changes, Change{
			Name: limit.name,
			From: strconv.Itoa(*field),
			To:   strconv.Itoa(limit.ceiling),
		})
		lowered[limit.column] = limit.ceiling
		*field = limit.ceiling
	}

	return changes, lowered
}

// RepairLogLimits lowers a stored log size or log age above its ceiling to it,
// and reports what it changed so the caller can log it. It is run by the
// startup before the settings are read, for the reason RepairIntervals is: the
// ceiling is newer than the installations it applies to, and a number stored
// while there was none is one the server used to start on.
//
// It is a function of its own rather than a part of RepairIntervals because the
// line the startup writes for it says something else: an interval is lowered
// to the hour, while these are lowered to a size and a number of days.
//
// Only the columns that were lowered are written, so a row that is refused for
// some other reason is left for Load to report.
func RepairLogLimits(db *gorm.DB) ([]Change, error) {
	stored, err := read(db)
	if err != nil {
		return nil, err
	}

	if stored == nil {
		return nil, nil
	}

	changes, lowered := lowerLogLimits(stored)
	if len(lowered) == 0 {
		return nil, nil
	}

	err = db.Model(&Settings{}).Where("id = ?", settingsID).Updates(lowered).Error
	if err != nil {
		return nil, fmt.Errorf("failed to store the lowered log settings: %w", err)
	}

	return changes, nil
}

// Save validates before it writes, so a set that would keep the process from
// starting again never reaches the database. The whole row is written in one
// statement: a save that landed field by field could leave a set that no screen
// ever asked for if the process ended in the middle of it.
//
// The webhook address and the mail settings are sealed with cipher on the way
// in. cipher may be nil only while the six are at their defaults, which are
// stored without a key.
func Save(db *gorm.DB, s *Settings, cipher *crypto.Cipher) error {
	err := s.Validate()
	if err != nil {
		return err
	}

	stored := *s
	stored.ID = settingsID

	stored.AlertSecrets, err = s.sealAlertSecrets(cipher)
	if err != nil {
		return err
	}

	err = db.Save(&stored).Error
	if err != nil {
		return fmt.Errorf("failed to store the settings: %w", err)
	}

	// The set handed back is an opened one, as the caller gave it.
	stored.AlertSecrets = ""
	*s = stored

	return nil
}

// Reset puts every setting back to its default and reports what was stored
// before, so the caller can say what it changed. It is the way out of a stored
// set that keeps the process from starting, which is why it reads the row
// without validating it.
func Reset(db *gorm.DB) (before *Settings, after *Settings, err error) {
	before, err = read(db)
	if err != nil {
		return nil, nil, err
	}

	// What the legacy columns hold is what the reset puts back, so it stands
	// in the set reported as before. Diff writes it out masked. Nothing that
	// is sealed already is replaced by it, since the sealed value is the one
	// SealLegacyAlertColumns would have kept.
	if before != nil && before.AlertSecrets == "" {
		legacy, held, err := readLegacyAlertColumns(db)
		if err != nil {
			return nil, nil, err
		}

		if held {
			before.setAlertSecrets(legacy)
		}
	}

	defaults := Defaults()

	err = Save(db, &defaults, nil)
	if err != nil {
		return nil, nil, err
	}

	// The reset runs before the key is loaded, so the columns a database of
	// the version before this one holds in the clear are emptied here rather
	// than left for SealLegacyAlertColumns to seal back in.
	if legacyAlertColumnsPresent(db) {
		err = db.Table("settings").Where("id = ?", settingsID).Updates(blankedLegacyAlertColumns()).Error
		if err != nil {
			return nil, nil, fmt.Errorf("failed to empty the webhook and mail settings stored in the clear: %w", err)
		}
	}

	return before, &defaults, nil
}

// WarnForwardsOnAPIPort names every local forward and every SOCKS5 proxy that
// opens the port the API is set to be served on. Reset calls for it: it puts the API port back to its
// default, and a forward may have been given that port while the API was on
// another one. The reset is not refused over it, because it is the way out of a
// process that will not start, and the next start is not stopped by it either:
// whichever of the two opens the port first holds it, and when that is the
// forward the API is served on another port. What is left is to say so, so that
// the operator knows to look for the screen elsewhere or to move the forward.
//
// A read that fails is reported and left there, since the reset it follows has
// already been stored.
func WarnForwardsOnAPIPort(db *gorm.DB, logger *zap.Logger, apiPort int) {
	var forwards []models.LocalForward

	err := db.Where("local_port = ?", apiPort).Order("host_id, number").Find(&forwards).Error
	if err != nil {
		logger.Warn("failed to fetch local forwards",
			logid.LocalForwardListFetchFailed.Field(),
			zap.Error(err))

		return
	}

	for _, forward := range forwards {
		logger.Warn("a local forward opens the port the API was put back to, "+
			"so the next start may listen on another port",
			logid.SettingsDefaultPortHeldByForward.Field(),
			zap.Uint("local_forward_number", forward.Number),
			zap.Uint("host_id", forward.HostID),
			zap.Int("local_port", forward.LocalPort))
	}

	// A proxy is named while it is switched on, whether its Host is enabled or
	// not, since enabling the Host is what opens it.
	var hosts []models.Host

	err = db.Where("socks_enabled = ? AND socks_port = ?", true, apiPort).Order("id").Find(&hosts).Error
	if err != nil {
		logger.Warn("failed to fetch Hosts",
			logid.HostListFetchFailed.Field(),
			zap.Error(err))

		return
	}

	for _, host := range hosts {
		logger.Warn("the SOCKS5 proxy of a Host opens the port the API was put back to, "+
			"so the next start may listen on another port",
			logid.SettingsDefaultPortHeldBySocks.Field(),
			zap.Uint("host_id", host.ID),
			zap.Int("socks_port", host.SocksPort))
	}
}

// Change is one setting that differs between two sets, named as the
// configuration file used to spell it.
type Change struct {
	Name string
	From string
	To   string
}

// value is one setting as a name and the text of its value. Everything that
// walks the settings one by one goes through this list, so a setting that is
// added is named in one place.
type value struct {
	name string
	text string
}

// sealedSettings are the settings stored in AlertSecrets. Diff compares them
// and never writes them out: a change of one is reported with SecretMask on
// either side.
var sealedSettings = map[string]bool{
	"alert.webhook_url":   true,
	"alert.smtp.host":     true,
	"alert.smtp.port":     true,
	"alert.smtp.username": true,
	"alert.smtp.from":     true,
	"alert.smtp.to":       true,
}

// sealedText is what a sealed setting of a set that was not opened is
// compared as. The fields hold the defaults read put there, so it is the
// sealed value that is compared: it differs from anything opened, and a set
// that was not opened is reported as changing all six.
const sealedText = "\x00sealed:"

// alertSecret is one of the six sealed settings as Diff sees it.
func (s *Settings) alertSecret(name string, text string) value {
	if s.sealedOnly() {
		text = sealedText + s.AlertSecrets
	}

	return value{name, text}
}

func values(s *Settings) []value {
	return []value{
		{"api.port", strconv.Itoa(s.APIPort)},
		{"api.https_enabled", strconv.FormatBool(s.APIHTTPSEnabled)},
		{"monitoring.interval_sec", strconv.Itoa(s.MonitoringIntervalSec)},
		{"monitoring.reconnect_max_interval_sec", strconv.Itoa(s.ReconnectMaxIntervalSec)},
		{"reconcile.interval_sec", strconv.Itoa(s.ReconcileIntervalSec)},
		{"tunnel.forward_max_ssh_connections", strconv.Itoa(s.ForwardMaxSSHConnections)},
		{"security.key_file", s.SecurityKeyFile},
		{"logging.level", s.LoggingLevel},
		{"logging.format", s.LoggingFormat},
		{"logging.file.path", s.LoggingFilePath},
		{"logging.file.max_size", strconv.Itoa(s.LoggingFileMaxSize)},
		{"logging.file.max_backups", strconv.Itoa(s.LoggingFileMaxBackups)},
		{"logging.file.max_age", strconv.Itoa(s.LoggingFileMaxAge)},
		{"logging.file.compress", strconv.FormatBool(s.LoggingFileCompress)},
		{"ui.default_language", s.UIDefaultLanguage},
		{"update.check_enabled", strconv.FormatBool(s.UpdateCheckEnabled)},
		{"update.check_interval_hours", strconv.Itoa(s.UpdateCheckIntervalHours)},
		{"update.auto_install", strconv.FormatBool(s.UpdateAutoInstall)},
		{"alert.after_sec", strconv.Itoa(s.AlertAfterSec)},
		s.alertSecret("alert.webhook_url", s.AlertWebhookURL),
		s.alertSecret("alert.smtp.host", s.SMTPHost),
		s.alertSecret("alert.smtp.port", strconv.Itoa(s.SMTPPort)),
		{"alert.smtp.security", s.SMTPSecurity},
		{"alert.smtp.auth", s.SMTPAuth},
		s.alertSecret("alert.smtp.username", s.SMTPUsername),
		{"alert.smtp.password", maskedSecret(s.SMTPPassword)},
		s.alertSecret("alert.smtp.from", s.SMTPFrom),
		s.alertSecret("alert.smtp.to", s.SMTPTo),
		{"alert.smtp.skip_verify", strconv.FormatBool(s.SMTPSkipVerify)},
	}
}

// SecretMask is what a stored secret is written as wherever the settings are
// named one by one: in the changes a save answers with and in the lines a
// reset logs. Those go to a browser and to the log file, and the password of
// the mail server is not for either, sealed or not, and neither are the
// webhook address and the mail settings that are stored sealed.
//
// The mask is the same whatever the secret is, so one password replaced by
// another is not a change this list can see. The save that replaces it says so
// itself. The sealed settings are compared in the clear and only written out
// masked, so a change of one of them is listed.
const SecretMask = "********"

func maskedSecret(secret string) string {
	if secret == "" {
		return ""
	}

	return SecretMask
}

// Diff returns the settings that differ between the two sets. A nil before
// stands for a database that held no settings at all, and every setting is
// reported as new.
func Diff(before *Settings, after *Settings) []Change {
	newValues := values(after)

	if before == nil {
		changes := make([]Change, 0, len(newValues))
		for _, v := range newValues {
			changes = append(changes, Change{Name: v.name, From: "", To: v.shown()})
		}
		return changes
	}

	oldValues := values(before)

	var changes []Change

	for i, v := range newValues {
		if oldValues[i].text == v.text {
			continue
		}
		changes = append(changes, Change{Name: v.name, From: oldValues[i].shown(), To: v.shown()})
	}

	return changes
}

// shown is the text a change writes the value out as.
func (v value) shown() string {
	if sealedSettings[v.name] {
		return maskedSecret(v.text)
	}

	return v.text
}
