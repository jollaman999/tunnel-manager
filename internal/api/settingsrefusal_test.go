package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/settings"
)

// refusalAnswer is a refusal read back the way a script and a screen read it.
type refusalAnswer struct {
	Error string            `json:"error"`
	Code  string            `json:"error_code"`
	Args  map[string]string `json:"error_args"`
}

func readRefusal(t *testing.T, rec *httptest.ResponseRecorder) refusalAnswer {
	t.Helper()

	var answer refusalAnswer

	err := json.Unmarshal(rec.Body.Bytes(), &answer)
	if err != nil {
		t.Fatalf("failed to read the refusal: %v, body: %s", err, rec.Body.String())
	}

	return answer
}

// englishCatalog is the catalog the screen falls back to, which is where the
// English of every code the server names is written.
func englishCatalog(t *testing.T) map[string]string {
	t.Helper()

	body, err := os.ReadFile("../web/static/lang/en.json")
	if err != nil {
		t.Fatalf("failed to read the English catalog: %v", err)
	}

	var catalog map[string]string

	err = json.Unmarshal(body, &catalog)
	if err != nil {
		t.Fatalf("failed to parse the English catalog: %v", err)
	}

	return catalog
}

// saidFromTheCodes writes the reason the way a screen does: each word the
// refusal names by a code is said first, and the sentence of reason_code is
// then written with those words and the rest of the values. What it writes in
// English has to be the reason the server sent, or a screen that knows the
// codes says something other than what a script reads.
func saidFromTheCodes(t *testing.T, catalog map[string]string, args map[string]string) string {
	t.Helper()

	said := errorArgs{}
	for name, value := range args {
		said[name] = value
	}

	for name, code := range args {
		if !strings.HasSuffix(name, "_code") || name == "reason_code" {
			continue
		}

		phrase, known := catalog["answer."+code+".text"]
		if !known {
			t.Errorf("the English catalog has no sentence for %s %q", name, code)
			continue
		}

		said[strings.TrimSuffix(name, "_code")] = phrase
	}

	phrase, known := catalog["answer."+args["reason_code"]+".text"]
	if !known {
		t.Fatalf("the English catalog has no sentence for the reason %q", args["reason_code"])
	}

	written, filled := renderErrorMessage(phrase, said)
	if !filled {
		t.Errorf("the sentence of %q is not filled by %v", args["reason_code"], said)
	}

	return written
}

// settingsRefusalCase is one rule broken on purpose: the body that breaks it,
// the English reason it has always been answered with, and the values the
// answer names the rule by.
type settingsRefusalCase struct {
	name   string
	body   map[string]interface{}
	reason string
	args   map[string]string
}

// withReason is the values of a case with the reason in them, which every
// refusal under settings.refused carries.
func (c settingsRefusalCase) withReason() map[string]string {
	args := map[string]string{"reason": c.reason}
	for name, value := range c.args {
		args[name] = value
	}

	return args
}

func pathArgs(reasonCode string, setting string, settingCode string, path string) map[string]string {
	return map[string]string{
		"reason_code":  reasonCode,
		"value":        path,
		"setting":      setting,
		"setting_code": settingCode,
	}
}

func fileArgs(reasonCode string, setting string, settingCode string, path string, what string,
	whatCode string) map[string]string {
	args := pathArgs(reasonCode, setting, settingCode, path)
	args["what"] = what
	args["what_code"] = whatCode

	return args
}

const logFileWords = "log file"
const keyFileWords = "encryption key file"

// settingsRefusalCases is every rule of the settings a save answers under
// settings.refused. The two rules that hold a path to Windows names are among
// them on Windows alone, which is the one platform that applies them, and the
// two about a link onto a file of the installation are held by the settings
// package, since a link needs a data directory this handler is not given.
func settingsRefusalCases() []settingsRefusalCase {
	absolute := platformAbsolutePath("/var/log/tunnel-manager.log")
	inside := "It is read against the directory the database file is in, so it has to be a relative " +
		"path and an absolute one is refused"

	cases := []settingsRefusalCase{
		{"API port", map[string]interface{}{"api_port": 0},
			"invalid API port: 0",
			map[string]string{"reason_code": "settings.reason.api_port_invalid", "value": "0"}},
		{"monitoring interval", map[string]interface{}{"monitoring_interval_sec": 3601},
			"invalid monitoring interval: 3601. It is in seconds, from 1 to 3600",
			map[string]string{"reason_code": "settings.reason.interval_invalid", "value": "3601",
				"setting": "monitoring interval", "setting_code": "settings.name.monitoring_interval_sec",
				"max": "3600"}},
		{"reconnect max interval", map[string]interface{}{"reconnect_max_interval_sec": 0},
			"invalid reconnect max interval: 0. It is in seconds, from 1 to 3600",
			map[string]string{"reason_code": "settings.reason.interval_invalid", "value": "0",
				"setting": "reconnect max interval", "setting_code": "settings.name.reconnect_max_interval_sec",
				"max": "3600"}},
		{"reconcile interval", map[string]interface{}{"reconcile_interval_sec": 0},
			"invalid reconcile interval: 0. It is in seconds, from 1 to 3600",
			map[string]string{"reason_code": "settings.reason.interval_invalid", "value": "0",
				"setting": "reconcile interval", "setting_code": "settings.name.reconcile_interval_sec",
				"max": "3600"}},
		{"empty key file", map[string]interface{}{"security_key_file": ""},
			"the encryption key file is required",
			pathArgs("settings.reason.path_required", keyFileWords, "settings.name.security_key_file", "")},
		{"absolute log file", map[string]interface{}{"logging_file_path": absolute},
			"invalid log file path: " + absolute + ". " + inside,
			pathArgs("settings.reason.path_absolute", logFileWords, "settings.name.logging_file_path", absolute)},
		{"log file that climbs out", map[string]interface{}{"logging_file_path": "../tunnel-manager.log"},
			"invalid log file path: ../tunnel-manager.log. It has to stay under the directory the database " +
				"file is in, so a path that climbs out of it with .. is refused",
			pathArgs("settings.reason.path_climbs_out", logFileWords, "settings.name.logging_file_path",
				"../tunnel-manager.log")},
		{"key file that is the data directory", map[string]interface{}{"security_key_file": "keys/.."},
			"invalid encryption key file path: keys/... It names the data directory itself rather than a file in it",
			pathArgs("settings.reason.path_data_directory", keyFileWords, "settings.name.security_key_file",
				"keys/..")},
		{"log level", map[string]interface{}{"logging_level": "loud"},
			"invalid log level: loud",
			map[string]string{"reason_code": "settings.reason.log_level_invalid", "value": "loud"}},
		{"log format", map[string]interface{}{"logging_format": "xml"},
			"invalid log format: xml",
			map[string]string{"reason_code": "settings.reason.log_format_invalid", "value": "xml"}},
		{"log max size", map[string]interface{}{"logging_file_max_size": -1},
			"invalid log max size: -1. It is in megabytes, from 0 to 1048576",
			map[string]string{"reason_code": "settings.reason.log_max_size_invalid", "value": "-1",
				"max": "1048576"}},
		{"log max backups", map[string]interface{}{"logging_file_max_backups": -1},
			"invalid log max backups: -1",
			map[string]string{"reason_code": "settings.reason.log_max_backups_invalid", "value": "-1"}},
		{"log max age", map[string]interface{}{"logging_file_max_age": 3651},
			"invalid log max age: 3651. It is in days, from 0 to 3650",
			map[string]string{"reason_code": "settings.reason.log_max_age_invalid", "value": "3651",
				"max": "3650"}},
		{"update check interval", map[string]interface{}{"update_check_interval_hours": 0},
			"invalid update check interval: 0. It is in hours, from 1 to 8760",
			map[string]string{"reason_code": "settings.reason.update_check_interval_invalid", "value": "0",
				"max": "8760"}},
		{"key file on the database file", map[string]interface{}{"security_key_file": "tunnel-manager.db"},
			"invalid encryption key file path: tunnel-manager.db. It names the database file, which the key " +
				"would be read from and written into",
			fileArgs("settings.reason.key_file_names_file", keyFileWords, "settings.name.security_key_file",
				"tunnel-manager.db", "the database file", "settings.file.database")},
		{"log file on the key file", map[string]interface{}{"logging_file_path": "keys/tunnel-manager.key"},
			"invalid log file path: keys/tunnel-manager.key. It names the encryption key file, which the log " +
				"would be written into",
			fileArgs("settings.reason.log_file_names_file", logFileWords, "settings.name.logging_file_path",
				"keys/tunnel-manager.key", "the encryption key file", "settings.file.security_key_file")},
		keyFileOnInstallReportCase,
		keyFileOnRotatedLogCase,
	}

	// The log file on each file of the installation, so that every file a
	// refusal can name is named by a code the catalogs hold.
	for _, file := range []struct{ path, what, code string }{
		{"tunnel-manager.db-wal", "the write-ahead log of the database file", "settings.file.database_wal"},
		{"tunnel-manager.db-shm", "the shared memory file of the database file", "settings.file.database_shm"},
		{"tunnel-manager.db-journal", "the rollback journal of the database file", "settings.file.database_journal"},
		{"initial-password", "the initial password file", "settings.file.initial_password"},
		{"install.lock", "the lock an install holds while it runs", "settings.file.install_lock"},
		{"update-install.problem", "the reason a failed update leaves for the Update screen",
			"settings.file.install_problem"},
		{"update-check.last", "the time of the last look for a newer release", "settings.file.update_check"},
		{"logs/update-install.log", "the report of an update install", "settings.file.install_report"},
	} {
		cases = append(cases, settingsRefusalCase{"log file on " + file.path,
			map[string]interface{}{"logging_file_path": file.path},
			"invalid log file path: " + file.path + ". It names " + file.what + ", which the log would be " +
				"written into",
			fileArgs("settings.reason.log_file_names_file", logFileWords, "settings.name.logging_file_path",
				file.path, file.what, file.code)})
	}

	if runtime.GOOS == "windows" {
		cases = append(cases,
			settingsRefusalCase{"colon in a name", map[string]interface{}{"logging_file_path": "app.log:x"},
				"invalid log file path: app.log:x. Windows reads a colon in a name as the start of a stream of " +
					"the file before it, so a path with a colon in it is refused",
				pathArgs("settings.reason.path_windows_colon", logFileWords, "settings.name.logging_file_path",
					"app.log:x")},
			settingsRefusalCase{"name that ends with a dot", map[string]interface{}{"logging_file_path": "app.log."},
				"invalid log file path: app.log.. Windows drops a dot or a space at the end of a name and opens " +
					"the file without it, so a name that ends with one is refused",
				pathArgs("settings.reason.path_windows_ending", logFileWords, "settings.name.logging_file_path",
					"app.log.")})
	}

	return cases
}

// keyFileOnInstallReportCase is the key file on the report an update install
// writes when systemd does not start it, which the install empties as it opens
// it. The next startup then reads a key of no bytes and stops.
var keyFileOnInstallReportCase = settingsRefusalCase{"key file on the report of an update install",
	map[string]interface{}{"security_key_file": "logs/update-install.log"},
	"invalid encryption key file path: logs/update-install.log. It names the report of an update install, " +
		"which the key would be read from and written into",
	fileArgs("settings.reason.key_file_names_file", keyFileWords, "settings.name.security_key_file",
		"logs/update-install.log", "the report of an update install", "settings.file.install_report")}

// keyFileOnRotatedLogCase is the key file under a name the rotation of the log
// file takes for a rotated log, which the logger compresses or removes when the
// next startup opens it, so that the startup after it makes a new key.
var keyFileOnRotatedLogCase = settingsRefusalCase{"key file on a rotated log",
	map[string]interface{}{"security_key_file": "logs/tunnel-manager-2000-01-01T00-00-00.000.log"},
	"invalid encryption key file path: logs/tunnel-manager-2000-01-01T00-00-00.000.log. The rotation of the " +
		"log file logs/tunnel-manager.log takes it for a log file it rotated, and compresses or removes it",
	map[string]string{
		"reason_code":  "settings.reason.key_file_rotated_log",
		"value":        "logs/tunnel-manager-2000-01-01T00-00-00.000.log",
		"setting":      keyFileWords,
		"setting_code": "settings.name.security_key_file",
		"log":          "logs/tunnel-manager.log",
	}}

func bodyOf(t *testing.T, body map[string]interface{}) string {
	t.Helper()

	written, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("failed to write the body: %v", err)
	}

	return string(written)
}

// TestASaveRefusalNamesItsRule is the refusal of each rule a save answers
// under settings.refused. The code and the English reason are what they have
// always been, so a script that matches either goes on matching, and the rule
// is named beside them with the values its sentence is written with, which is
// what a screen in another language says it from.
func TestASaveRefusalNamesItsRule(t *testing.T) {
	catalog := englishCatalog(t)

	for _, c := range settingsRefusalCases() {
		t.Run(c.name, func(t *testing.T) {
			db := newSettingsDB(t)
			h, _, _, _ := newSettingsHandler(t, db)

			rec := settingsRequest(t, h, bodyOf(t, c.body))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d, body: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}

			answer := readRefusal(t, rec)

			if answer.Code != "settings.refused" {
				t.Errorf("error_code = %q, want settings.refused", answer.Code)
			}

			if answer.Error != "The settings are refused: "+c.reason {
				t.Errorf("error = %q, want %q", answer.Error, "The settings are refused: "+c.reason)
			}

			if !reflect.DeepEqual(answer.Args, c.withReason()) {
				t.Errorf("error_args = %v\nwant %v", answer.Args, c.withReason())
			}

			if answer.Args["reason_code"] == "" {
				return
			}

			said := saidFromTheCodes(t, catalog, answer.Args)
			if said != c.reason {
				t.Errorf("the codes say %q in English, and the reason is %q", said, c.reason)
			}
		})
	}
}

// TestASaveRefusalUnderACodeOfItsOwnStaysAsItWas holds the rules a save
// answers under a code of their own to the answer they have always had: the
// code, and the values of its sentence and nothing else.
func TestASaveRefusalUnderACodeOfItsOwnStaysAsItWas(t *testing.T) {
	cases := []struct {
		body map[string]interface{}
		code string
		args map[string]string
	}{
		{map[string]interface{}{"smtp_port": 0}, "settings.smtp_port.invalid", map[string]string{"value": "0"}},
		{map[string]interface{}{"alert_after_sec": 5}, "settings.alert_after.invalid",
			map[string]string{"value": "5", "min": "10", "max": "86400"}},
		{map[string]interface{}{"ui_default_language": "xx"}, "settings.ui_language.unsupported",
			map[string]string{"language": "xx", "languages": strings.Join(settings.Languages(), ", ")}},
	}

	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			db := newSettingsDB(t)
			h, _, _, _ := newSettingsHandler(t, db)

			answer := readRefusal(t, settingsRequest(t, h, bodyOf(t, c.body)))

			if answer.Code != c.code {
				t.Errorf("error_code = %q, want %q", answer.Code, c.code)
			}

			if !reflect.DeepEqual(answer.Args, c.args) {
				t.Errorf("error_args = %v, want %v", answer.Args, c.args)
			}
		})
	}
}

// TestASettingsImportRefusalNamesItsRule is the same for an import of the
// settings. It answers under import.settings.refused for every rule, the
// language and the alert settings among them, as it always has, and names the
// rule beside it the way a save does.
func TestASettingsImportRefusalNamesItsRule(t *testing.T) {
	catalog := englishCatalog(t)

	cases := []settingsRefusalCase{
		{"API port", map[string]interface{}{"api_port": 0},
			"invalid API port: 0",
			map[string]string{"reason_code": "settings.reason.api_port_invalid", "value": "0"}},
		{"reconcile interval", map[string]interface{}{"reconcile_interval_sec": 0},
			"invalid reconcile interval: 0. It is in seconds, from 1 to 3600",
			map[string]string{"reason_code": "settings.reason.interval_invalid", "value": "0",
				"setting": "reconcile interval", "setting_code": "settings.name.reconcile_interval_sec",
				"max": "3600"}},
		{"log file on the key file", map[string]interface{}{"logging_file_path": "keys/tunnel-manager.key"},
			"invalid log file path: keys/tunnel-manager.key. It names the encryption key file, which the log " +
				"would be written into",
			fileArgs("settings.reason.log_file_names_file", logFileWords, "settings.name.logging_file_path",
				"keys/tunnel-manager.key", "the encryption key file", "settings.file.security_key_file")},
		{"key file on the write-ahead log", map[string]interface{}{"security_key_file": "tunnel-manager.db-wal"},
			"invalid encryption key file path: tunnel-manager.db-wal. It names the write-ahead log of the " +
				"database file, which the key would be read from and written into",
			fileArgs("settings.reason.key_file_names_file", keyFileWords, "settings.name.security_key_file",
				"tunnel-manager.db-wal", "the write-ahead log of the database file", "settings.file.database_wal")},
		keyFileOnInstallReportCase,
		keyFileOnRotatedLogCase,
		{"UI language", map[string]interface{}{"ui_default_language": "xx"},
			"invalid UI language: xx",
			map[string]string{"reason_code": "settings.reason.ui_language_unsupported", "value": "xx"}},
		{"mail server port", map[string]interface{}{"smtp_port": 0},
			"invalid mail server port: 0",
			map[string]string{"reason_code": "settings.reason.smtp_port_invalid", "value": "0"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			source := newTransferInstall(t)
			target := newTransferInstall(t)

			file, err := source.handler.seal(transferKindSettings, c.body, testExportPassword, time.Now())
			if err != nil {
				t.Fatalf("failed to seal a file: %v", err)
			}

			rec := target.call(t, target.handler.ImportSettings,
				`{"password":`+jsonString(t, testExportPassword)+`,"file":`+jsonString(t, file)+`}`) // hook:allow
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("the import answered %d, want %d: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}

			answer := readRefusal(t, rec)

			if answer.Code != "import.settings.refused" {
				t.Errorf("error_code = %q, want import.settings.refused", answer.Code)
			}

			want := "Nothing was imported. The settings in the file are refused: " + c.reason
			if answer.Error != want {
				t.Errorf("error = %q, want %q", answer.Error, want)
			}

			if !reflect.DeepEqual(answer.Args, c.withReason()) {
				t.Errorf("error_args = %v\nwant %v", answer.Args, c.withReason())
			}

			if answer.Args["reason_code"] == "" {
				return
			}

			said := saidFromTheCodes(t, catalog, answer.Args)
			if said != c.reason {
				t.Errorf("the codes say %q in English, and the reason is %q", said, c.reason)
			}
		})
	}
}
