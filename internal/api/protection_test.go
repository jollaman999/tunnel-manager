package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// The calls that leave this installation less protected ask for the password
// of the account, the way emptying the log and the exports do. The codes are
// written out as strings here rather than taken from the constants, so that
// what a script matches on is what is held still.
const (
	protectionSettingsRequired    = "settings.account_password.required"
	protectionSettingsWrong       = "settings.account_password.wrong"
	protectionCertificateRequired = "certificate.account_password.required"
	protectionCertificateWrong    = "certificate.account_password.wrong"
	protectionImportRequired      = "import.settings.account_password.required"
	protectionImportWrong         = "import.account_password.wrong"
	protectionRenewRequired       = "certificate.renew.account_password.required"
	protectionRenewWrong          = "certificate.renew.account_password.wrong"
)

// protectionSettingsDB is the database of newSettingsDB with the one account
// in it, whose password is testPassword.
func protectionSettingsDB(t *testing.T) *gorm.DB {
	t.Helper()

	db := newSettingsDB(t)

	addTestAccount(t, db)

	return db
}

// addTestAccount stores the account testPassword opens, hashed at the cost
// transferAccountHash gives for the reason it gives.
func addTestAccount(t *testing.T, db *gorm.DB) {
	t.Helper()

	err := db.AutoMigrate(&models.User{})
	if err != nil {
		t.Fatalf("failed to migrate the account: %v", err)
	}

	hash, err := transferAccountHash()
	if err != nil {
		t.Fatalf("failed to hash the password: %v", err)
	}

	err = db.Create(&models.User{Username: testUsername, PasswordHash: string(hash)}).Error
	if err != nil {
		t.Fatalf("failed to create the account: %v", err)
	}
}

// storeSettings changes what is stored before the save under test, through
// change, the way an earlier save would have left it.
func storeSettings(t *testing.T, db *gorm.DB, h *SettingsHandler, change func(s *settings.Settings)) {
	t.Helper()

	stored, err := settings.LoadOpened(db, h.cipher)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	change(stored)

	err = settings.Save(db, stored, h.cipher)
	if err != nil {
		t.Fatalf("failed to store the settings: %v", err)
	}
}

// protectedSave runs a save with the account left on the context the way the
// session middleware leaves it, which a token leaves as well.
func protectedSave(t *testing.T, h *SettingsHandler, body string) *httptest.ResponseRecorder {
	t.Helper()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	leaveSessionOnContext(c, 1)

	err := h.UpdateSettings(c)
	if err != nil {
		t.Fatalf("the handler returned error: %v", err)
	}

	return rec
}

// carryingAccountPassword puts account_password into a body of one JSON object.
func carryingAccountPassword(t *testing.T, body string, password string) string {
	t.Helper()

	return strings.TrimSuffix(strings.TrimSpace(body), "}") + `,"account_password":` + jsonString(t, password) + `}`
}

// protectionCase is one change that leaves this installation less protected:
// what is stored before it, the body that makes it, and how to tell from the
// stored set whether it was made.
type protectionCase struct {
	name   string
	stored func(s *settings.Settings)
	body   string
	made   func(s *settings.Settings) bool
}

func lowerProtectionCases() []protectionCase {
	return []protectionCase{
		{
			name:   "HTTPS turned off",
			stored: func(s *settings.Settings) { s.APIHTTPSEnabled = true },
			body:   `{"api_https_enabled":false}`,
			made:   func(s *settings.Settings) bool { return !s.APIHTTPSEnabled },
		},
		{
			name:   "the level raised from info to warn",
			stored: func(s *settings.Settings) { s.LoggingLevel = "info" },
			body:   `{"logging_level":"warn"}`,
			made:   func(s *settings.Settings) bool { return s.LoggingLevel == "warn" },
		},
		{
			name:   "the level raised from debug to error",
			stored: func(s *settings.Settings) { s.LoggingLevel = "debug" },
			body:   `{"logging_level":"error"}`,
			made:   func(s *settings.Settings) bool { return s.LoggingLevel == "error" },
		},
		{
			name:   "the backups bounded where they were not",
			stored: func(s *settings.Settings) { s.LoggingFileMaxBackups = 0 },
			body:   `{"logging_file_max_backups":5}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxBackups == 5 },
		},
		{
			name:   "fewer backups",
			stored: func(s *settings.Settings) { s.LoggingFileMaxBackups = 10 },
			body:   `{"logging_file_max_backups":1}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxBackups == 1 },
		},
		{
			name:   "the age bounded where it was not",
			stored: func(s *settings.Settings) { s.LoggingFileMaxAge = 0 },
			body:   `{"logging_file_max_age":7}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxAge == 7 },
		},
		{
			name:   "fewer days",
			stored: func(s *settings.Settings) { s.LoggingFileMaxAge = 30 },
			body:   `{"logging_file_max_age":1}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxAge == 1 },
		},
		{
			name: "smaller files while the backups are bounded",
			stored: func(s *settings.Settings) {
				s.LoggingFileMaxSize = 100
				s.LoggingFileMaxBackups = 3
			},
			body: `{"logging_file_max_size":1}`,
			made: func(s *settings.Settings) bool { return s.LoggingFileMaxSize == 1 },
		},
		{
			name: "smaller files than the 100 a size of 0 is",
			stored: func(s *settings.Settings) {
				s.LoggingFileMaxSize = 0
				s.LoggingFileMaxBackups = 3
			},
			body: `{"logging_file_max_size":50}`,
			made: func(s *settings.Settings) bool { return s.LoggingFileMaxSize == 50 },
		},
		{
			name:   "the install turned automatic",
			stored: func(s *settings.Settings) { s.UpdateAutoInstall = false },
			body:   `{"update_auto_install":true}`,
			made:   func(s *settings.Settings) bool { return s.UpdateAutoInstall },
		},
		{
			name:   "HTTPS turned off by a key in capitals",
			stored: func(s *settings.Settings) { s.APIHTTPSEnabled = true },
			body:   `{"API_HTTPS_ENABLED":false}`,
			made:   func(s *settings.Settings) bool { return !s.APIHTTPSEnabled },
		},
		{
			name:   "HTTPS turned off by the second of two keys",
			stored: func(s *settings.Settings) { s.APIHTTPSEnabled = true },
			body:   `{"api_https_enabled":true,"api_https_enabled":false}`,
			made:   func(s *settings.Settings) bool { return !s.APIHTTPSEnabled },
		},
		{
			name: "HTTPS turned off beside a change that asks for nothing",
			stored: func(s *settings.Settings) {
				s.APIHTTPSEnabled = true
				s.MonitoringIntervalSec = 5
			},
			body: `{"monitoring_interval_sec":30,"api_https_enabled":false}`,
			made: func(s *settings.Settings) bool { return !s.APIHTTPSEnabled || s.MonitoringIntervalSec == 30 },
		},
		{
			name:   "the log written to another file",
			stored: func(s *settings.Settings) { s.LoggingFilePath = "logs/tunnel-manager.log" },
			body:   `{"logging_file_path":"logs/elsewhere.log"}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFilePath == "logs/elsewhere.log" },
		},
		{
			name:   "the webhook removed",
			stored: storeMailSettings,
			body:   `{"alert_webhook_url_clear":true}`,
			made:   func(s *settings.Settings) bool { return s.AlertWebhookURL == "" },
		},
		{
			name:   "the webhook replaced",
			stored: storeMailSettings,
			body:   `{"alert_webhook_url":"https://hooks.example.net/elsewhere"}`,
			made:   func(s *settings.Settings) bool { return s.AlertWebhookURL == "https://hooks.example.net/elsewhere" },
		},
		{
			name:   "mail turned off",
			stored: storeMailSettings,
			body:   `{"smtp_host":""}`,
			made:   func(s *settings.Settings) bool { return s.SMTPHost == "" },
		},
		{
			name:   "mail moved to another server",
			stored: storeMailSettings,
			body:   `{"smtp_host":"mail.example.net"}`,
			made:   func(s *settings.Settings) bool { return s.SMTPHost == "mail.example.net" },
		},
		{
			name:   "mail moved to another port",
			stored: storeMailSettings,
			body:   `{"smtp_port":2525}`,
			made:   func(s *settings.Settings) bool { return s.SMTPPort == 2525 },
		},
		{
			name: "a recipient left out",
			stored: func(s *settings.Settings) {
				storeMailSettings(s)
				s.SMTPTo = "ops@example.com, oncall@example.com"
			},
			body: `{"smtp_to":"ops@example.com"}`,
			made: func(s *settings.Settings) bool { return s.SMTPTo == "ops@example.com" },
		},
		{
			name: "a longer delay while only the webhook is set",
			stored: func(s *settings.Settings) {
				s.AlertWebhookURL = "https://hooks.example.com/alert"
				s.AlertAfterSec = 300
			},
			body: `{"alert_after_sec":3600}`,
			made: func(s *settings.Settings) bool { return s.AlertAfterSec == 3600 },
		},
		{
			name: "a longer delay while mail is set",
			stored: func(s *settings.Settings) {
				storeMailSettings(s)
				s.AlertWebhookURL = ""
				s.AlertAfterSec = 300
			},
			body: `{"alert_after_sec":301}`,
			made: func(s *settings.Settings) bool { return s.AlertAfterSec == 301 },
		},
	}
}

// TestASaveThatLowersTheProtectionAsksForTheAccountPassword holds each change
// that leaves this installation less protected to the password of the account:
// refused without it, refused with one that does not open the account, and
// stored with the one that does. Nothing of a refused body is stored, the
// settings beside the one that asked for the password included.
func TestASaveThatLowersTheProtectionAsksForTheAccountPassword(t *testing.T) {
	for _, one := range lowerProtectionCases() {
		t.Run(one.name, func(t *testing.T) {
			db := protectionSettingsDB(t)
			h, _, _, logs := newSettingsHandler(t, db)

			storeSettings(t, db, h, one.stored)

			stored := func() *settings.Settings {
				s, err := settings.LoadOpened(db, h.cipher)
				if err != nil {
					t.Fatalf("failed to read the settings: %v", err)
				}

				return s
			}

			rec := protectedSave(t, h, one.body)
			if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != protectionSettingsRequired {
				t.Fatalf("without a password: %d %q, want 400 %q: %s", rec.Code, refusalCode(t, rec),
					protectionSettingsRequired, rec.Body.String())
			}

			if one.made(stored()) {
				t.Fatalf("a save without the password was stored")
			}

			rec = protectedSave(t, h, carryingAccountPassword(t, one.body, "not the password of this account"))
			if rec.Code != http.StatusUnauthorized || refusalCode(t, rec) != protectionSettingsWrong {
				t.Fatalf("with a wrong password: %d %q, want 401 %q: %s", rec.Code, refusalCode(t, rec),
					protectionSettingsWrong, rec.Body.String())
			}

			if one.made(stored()) {
				t.Fatalf("a save with a wrong password was stored")
			}

			if logs.FilterField(protectionLogID("settings.update_account_password_wrong")).Len() != 1 {
				t.Errorf("the wrong password was not written down")
			}

			for _, entry := range logs.All() {
				if strings.Contains(fmt.Sprint(entry.Message, entry.ContextMap()), "not the password") {
					t.Errorf("the password that was sent is on a line of the log: %v", entry.ContextMap())
				}
			}

			rec = protectedSave(t, h, carryingAccountPassword(t, one.body, testPassword))
			if rec.Code != http.StatusOK {
				t.Fatalf("with the password: %d, want 200: %s", rec.Code, rec.Body.String())
			}

			if !one.made(stored()) {
				t.Fatalf("a save with the password was not stored")
			}

			if logs.FilterField(protectionLogID("settings.protection_lowered")).Len() != 1 {
				t.Errorf("the save that lowered the protection was not written down")
			}
		})
	}
}

// protectionLogID is the field a log line carries its id in, for
// FilterField.
func protectionLogID(id string) zap.Field {
	return zap.String(logid.FieldKey, id)
}

// TestASaveThatKeepsOrRaisesTheProtectionAsksForNothing is the other half: a
// change towards more protection, and a value sent again as it is stored, go
// through without the password. A screen that sends its whole card back would
// otherwise ask for it on every save.
func TestASaveThatKeepsOrRaisesTheProtectionAsksForNothing(t *testing.T) {
	cases := []protectionCase{
		{
			name:   "HTTPS turned on",
			stored: func(s *settings.Settings) { s.APIHTTPSEnabled = false },
			body:   `{"api_https_enabled":true}`,
			made:   func(s *settings.Settings) bool { return s.APIHTTPSEnabled },
		},
		{
			name:   "HTTPS left off",
			stored: func(s *settings.Settings) { s.APIHTTPSEnabled = false },
			body:   `{"api_https_enabled":false,"monitoring_interval_sec":30}`,
			made:   func(s *settings.Settings) bool { return s.MonitoringIntervalSec == 30 },
		},
		{
			name:   "the level lowered from error to debug",
			stored: func(s *settings.Settings) { s.LoggingLevel = "error" },
			body:   `{"logging_level":"debug"}`,
			made:   func(s *settings.Settings) bool { return s.LoggingLevel == "debug" },
		},
		{
			name:   "the level sent again as it is stored",
			stored: func(s *settings.Settings) { s.LoggingLevel = "error" },
			body:   `{"logging_level":"error","logging_format":"console"}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFormat == "console" },
		},
		{
			name:   "the backups unbounded",
			stored: func(s *settings.Settings) { s.LoggingFileMaxBackups = 3 },
			body:   `{"logging_file_max_backups":0}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxBackups == 0 },
		},
		{
			name:   "more backups",
			stored: func(s *settings.Settings) { s.LoggingFileMaxBackups = 3 },
			body:   `{"logging_file_max_backups":10}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxBackups == 10 },
		},
		{
			name:   "the age unbounded",
			stored: func(s *settings.Settings) { s.LoggingFileMaxAge = 7 },
			body:   `{"logging_file_max_age":0}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxAge == 0 },
		},
		{
			name:   "more days",
			stored: func(s *settings.Settings) { s.LoggingFileMaxAge = 7 },
			body:   `{"logging_file_max_age":30}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFileMaxAge == 30 },
		},
		{
			name: "bigger files",
			stored: func(s *settings.Settings) {
				s.LoggingFileMaxSize = 10
				s.LoggingFileMaxBackups = 3
			},
			body: `{"logging_file_max_size":0}`,
			made: func(s *settings.Settings) bool { return s.LoggingFileMaxSize == 0 },
		},
		{
			name: "smaller files while every backup is kept",
			stored: func(s *settings.Settings) {
				s.LoggingFileMaxSize = 100
				s.LoggingFileMaxBackups = 0
			},
			body: `{"logging_file_max_size":10}`,
			made: func(s *settings.Settings) bool { return s.LoggingFileMaxSize == 10 },
		},
		{
			name:   "the install turned off",
			stored: func(s *settings.Settings) { s.UpdateAutoInstall = true },
			body:   `{"update_auto_install":false}`,
			made:   func(s *settings.Settings) bool { return !s.UpdateAutoInstall },
		},
		{
			name: "every setting sent again as it is stored",
			stored: func(s *settings.Settings) {
				s.APIHTTPSEnabled = false
				s.LoggingLevel = "error"
				s.LoggingFileMaxBackups = 1
				s.LoggingFileMaxAge = 1
				s.LoggingFileMaxSize = 1
				s.UpdateAutoInstall = true
			},
			body: `{"api_https_enabled":false,"logging_level":"error","logging_file_max_backups":1,` +
				`"logging_file_max_age":1,"logging_file_max_size":1,"update_auto_install":true,` +
				`"monitoring_interval_sec":30}`,
			made: func(s *settings.Settings) bool { return s.MonitoringIntervalSec == 30 },
		},
		{
			name:   "the log file sent again as it is stored",
			stored: func(s *settings.Settings) { s.LoggingFilePath = "logs/tunnel-manager.log" },
			body:   `{"logging_file_path":"logs/tunnel-manager.log","logging_format":"console"}`,
			made:   func(s *settings.Settings) bool { return s.LoggingFormat == "console" },
		},
		{
			name:   "a webhook set where none was",
			stored: func(s *settings.Settings) { s.AlertWebhookURL = "" },
			body:   `{"alert_webhook_url":"https://hooks.example.com/alert"}`,
			made:   func(s *settings.Settings) bool { return s.AlertWebhookURL == "https://hooks.example.com/alert" },
		},
		{
			name:   "mail turned on",
			stored: func(s *settings.Settings) { s.SMTPHost = "" },
			body: `{"smtp_host":"mail.example.com","smtp_port":587,"smtp_security":"starttls",` +
				`"smtp_auth":"none","smtp_from":"tunnel-manager@example.com","smtp_to":"ops@example.com"}`,
			made: func(s *settings.Settings) bool { return s.SMTPHost == "mail.example.com" },
		},
		{
			name:   "the alert card sent back with the webhook box empty and a shorter delay",
			stored: storeMailSettings,
			body: `{"alert_after_sec":60,"alert_webhook_url":"","smtp_host":"mail.example.com",` +
				`"smtp_port":587,"smtp_security":"starttls","smtp_auth":"none",` +
				`"smtp_from":"tunnel-manager@example.com","smtp_to":"ops@example.com"}`,
			made: func(s *settings.Settings) bool {
				return s.AlertAfterSec == 60 && s.AlertWebhookURL == "https://hooks.example.com/alert"
			},
		},
		{
			name:   "a recipient added",
			stored: storeMailSettings,
			body:   `{"smtp_to":"ops@example.com, oncall@example.com"}`,
			made:   func(s *settings.Settings) bool { return s.SMTPTo == "ops@example.com, oncall@example.com" },
		},
		{
			name:   "another sender address",
			stored: storeMailSettings,
			body:   `{"smtp_from":"alerts@example.com"}`,
			made:   func(s *settings.Settings) bool { return s.SMTPFrom == "alerts@example.com" },
		},
		{
			name: "a longer delay with nowhere to send an alert",
			stored: func(s *settings.Settings) {
				s.AlertWebhookURL = ""
				s.SMTPHost = ""
				s.AlertAfterSec = 300
			},
			body: `{"alert_after_sec":3600}`,
			made: func(s *settings.Settings) bool { return s.AlertAfterSec == 3600 },
		},
	}

	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			db := protectionSettingsDB(t)
			h, _, _, logs := newSettingsHandler(t, db)

			storeSettings(t, db, h, one.stored)

			rec := protectedSave(t, h, one.body)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}

			after, err := settings.LoadOpened(db, h.cipher)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			if !one.made(after) {
				t.Fatalf("the save was not stored")
			}

			if logs.FilterField(protectionLogID("settings.protection_lowered")).Len() != 0 {
				t.Errorf("a save that lowered nothing was written down as one that did")
			}
		})
	}
}

func protectedCertificateInstall(t *testing.T, h *CertificateHandler, body string) *httptest.ResponseRecorder {
	t.Helper()

	e := echo.New()
	req := httptest.NewRequest(http.MethodPut, "/api/certificate", strings.NewReader(body))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	leaveSessionOnContext(c, 1)

	err := h.InstallCertificate(c)
	if err != nil {
		t.Fatalf("the handler returned error: %v", err)
	}

	return rec
}

// TestInstallingACertificateAsksForTheAccountPassword holds the registration of
// a certificate of the operator's own to the password of the account. Whoever
// holds the key of the certificate being served can read what passes between a
// browser and this server, so a refused install leaves the served one in place.
func TestInstallingACertificateAsksForTheAccountPassword(t *testing.T) {
	h, _, _, _, _ := newCertificateHandler(t)
	served := fingerprintOf(t, h.holder.Current())

	pair := issuedPair(t, time.Now())
	body := `{"cert_pem":` + quote(pair.certPEM) + `,"key_pem":` + quote(pair.keyPEM) + `}`

	rec := protectedCertificateInstall(t, h, body)
	if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != protectionCertificateRequired {
		t.Fatalf("without a password: %d %q, want 400 %q: %s", rec.Code, refusalCode(t, rec),
			protectionCertificateRequired, rec.Body.String())
	}

	if fingerprintOf(t, h.holder.Current()) != served {
		t.Fatalf("an install without the password replaced the certificate")
	}

	rec = protectedCertificateInstall(t, h, carryingAccountPassword(t, body, "not the password of this account"))
	if rec.Code != http.StatusUnauthorized || refusalCode(t, rec) != protectionCertificateWrong {
		t.Fatalf("with a wrong password: %d %q, want 401 %q: %s", rec.Code, refusalCode(t, rec),
			protectionCertificateWrong, rec.Body.String())
	}

	if fingerprintOf(t, h.holder.Current()) != served {
		t.Fatalf("an install with a wrong password replaced the certificate")
	}

	rec = protectedCertificateInstall(t, h, carryingAccountPassword(t, body, testPassword))
	if rec.Code != http.StatusOK {
		t.Fatalf("with the password: %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if fingerprintOf(t, h.holder.Current()) == served {
		t.Fatalf("an install with the password did not replace the certificate")
	}
}

// TestRenewingTheCertificateAsksForTheAccountPassword holds a renewal to the
// password of the account, the way a registration is held to it. A renewal
// puts a certificate nobody signed in place of the one being served, so a
// refused one leaves the served one in place.
func TestRenewingTheCertificateAsksForTheAccountPassword(t *testing.T) {
	h, _, _, _, logs := newCertificateHandler(t)
	served := fingerprintOf(t, h.holder.Current())

	rec := certificateRequest(t, h, http.MethodPost, "")
	if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != protectionRenewRequired {
		t.Fatalf("without a body: %d %q, want 400 %q: %s", rec.Code, refusalCode(t, rec),
			protectionRenewRequired, rec.Body.String())
	}

	rec = certificateRequest(t, h, http.MethodPost, `{}`)
	if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != protectionRenewRequired {
		t.Fatalf("without a password: %d %q, want 400 %q: %s", rec.Code, refusalCode(t, rec),
			protectionRenewRequired, rec.Body.String())
	}

	if fingerprintOf(t, h.holder.Current()) != served {
		t.Fatalf("a renewal without the password replaced the certificate")
	}

	rec = certificateRequest(t, h, http.MethodPost, `{"account_password":"not the password of this account"}`)
	if rec.Code != http.StatusUnauthorized || refusalCode(t, rec) != protectionRenewWrong {
		t.Fatalf("with a wrong password: %d %q, want 401 %q: %s", rec.Code, refusalCode(t, rec),
			protectionRenewWrong, rec.Body.String())
	}

	if fingerprintOf(t, h.holder.Current()) != served {
		t.Fatalf("a renewal with a wrong password replaced the certificate")
	}

	if logs.FilterField(protectionLogID("certificate.renew_account_password_wrong")).Len() != 1 {
		t.Errorf("the wrong password was not written down")
	}

	for _, entry := range logs.All() {
		if strings.Contains(fmt.Sprint(entry.Message, entry.ContextMap()), "not the password") {
			t.Errorf("the password that was sent is on a line of the log: %v", entry.ContextMap())
		}
	}

	rec = certificateRequest(t, h, http.MethodPost, renewBody())
	if rec.Code != http.StatusOK {
		t.Fatalf("with the password: %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if fingerprintOf(t, h.holder.Current()) == served {
		t.Fatalf("a renewal with the password did not replace the certificate")
	}
}

// sealedSettingsFile seals a settings content the way an export does, for the
// files no export of this version writes: one from an earlier version that
// names fewer settings, and one somebody wrote by hand.
func sealedSettingsFile(t *testing.T, content map[string]interface{}, password string) string {
	t.Helper()

	body, err := json.Marshal(content)
	if err != nil {
		t.Fatalf("failed to write the content: %v", err)
	}

	plaintext, err := json.Marshal(transferFile{
		Kind:          transferKindSettings,
		FormatVersion: transferFormatVersion,
		ExportedAt:    time.Now(),
		ExportedBy:    "0.0.0-test",
		Content:       body,
	})
	if err != nil {
		t.Fatalf("failed to write the file: %v", err)
	}

	file, err := crypto.EncryptWithPassword(string(plaintext), password)
	if err != nil {
		t.Fatalf("failed to seal a file: %v", err)
	}

	return file
}

func importSettingsBody(t *testing.T, file string) string {
	t.Helper()

	return `{"password":` + jsonString(t, testExportPassword) + `,"file":` + jsonString(t, file) + `}` // hook:allow
}

// TestAnImportThatLowersTheProtectionAsksForTheAccountPassword is the import
// of the settings held to what a save is held to. The file is sealed with a
// password whoever made it picked, so without this the import would be the
// way round the save.
func TestAnImportThatLowersTheProtectionAsksForTheAccountPassword(t *testing.T) {
	target := newTransferInstall(t)

	file := sealedSettingsFile(t, map[string]interface{}{
		"api_https_enabled":        false,
		"logging_level":            "error",
		"logging_file_max_backups": 1,
		"logging_file_max_age":     1,
		"update_auto_install":      true,
	}, testExportPassword)

	unchanged := func() bool {
		s, err := settings.Load(target.db)
		if err != nil {
			t.Fatalf("failed to read the settings: %v", err)
		}

		return s.APIHTTPSEnabled && s.LoggingLevel == "info" && !s.UpdateAutoInstall
	}

	rec := target.call(t, target.handler.ImportSettings, importSettingsBody(t, file))
	if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != protectionImportRequired {
		t.Fatalf("without a password: %d %q, want 400 %q: %s", rec.Code, refusalCode(t, rec),
			protectionImportRequired, rec.Body.String())
	}

	if !unchanged() {
		t.Fatalf("an import without the password was stored")
	}

	rec = target.call(t, target.handler.ImportSettings,
		carryingAccountPassword(t, importSettingsBody(t, file), "not the password of this account"))
	if rec.Code != http.StatusUnauthorized || refusalCode(t, rec) != protectionImportWrong {
		t.Fatalf("with a wrong password: %d %q, want 401 %q: %s", rec.Code, refusalCode(t, rec),
			protectionImportWrong, rec.Body.String())
	}

	if !unchanged() {
		t.Fatalf("an import with a wrong password was stored")
	}

	rec = target.call(t, target.handler.ImportSettings,
		carryingAccountPassword(t, importSettingsBody(t, file), testPassword))
	if rec.Code != http.StatusOK {
		t.Fatalf("with the password: %d, want 200: %s", rec.Code, rec.Body.String())
	}

	if unchanged() {
		t.Fatalf("an import with the password was not stored")
	}
}

// TestAnImportThatMovesTheLogOrSilencesAlertsAsksForTheAccountPassword holds
// a file that writes the log elsewhere, or sends the alerts nowhere or later,
// to the password the same change asks for on the Settings screen.
func TestAnImportThatMovesTheLogOrSilencesAlertsAsksForTheAccountPassword(t *testing.T) {
	files := []struct {
		name    string
		content map[string]interface{}
		named   string
	}{
		{
			name:    "the log written to another file",
			content: map[string]interface{}{"logging_file_path": "logs/elsewhere.log"},
			named:   "logging.file.path",
		},
		{
			name:    "the webhook removed",
			content: map[string]interface{}{"alert_webhook_url": ""},
			named:   "alert.webhook_url",
		},
		{
			name:    "mail turned off",
			content: map[string]interface{}{"smtp_host": ""},
			named:   "alert.smtp.host",
		},
		{
			name:    "a longer delay",
			content: map[string]interface{}{"alert_after_sec": 3600},
			named:   "alert.after_sec",
		},
	}

	for _, one := range files {
		t.Run(one.name, func(t *testing.T) {
			target := newTransferInstall(t)

			stored, err := settings.LoadOpened(target.db, target.cipher)
			if err != nil {
				t.Fatalf("failed to read the settings: %v", err)
			}

			storeMailSettings(stored)
			stored.AlertAfterSec = 300

			err = settings.Save(target.db, stored, target.cipher)
			if err != nil {
				t.Fatalf("failed to store the settings: %v", err)
			}

			unchanged := func() bool {
				s, err := settings.LoadOpened(target.db, target.cipher)
				if err != nil {
					t.Fatalf("failed to read the settings: %v", err)
				}

				return s.LoggingFilePath == stored.LoggingFilePath && s.AlertWebhookURL == stored.AlertWebhookURL &&
					s.SMTPHost == stored.SMTPHost && s.AlertAfterSec == stored.AlertAfterSec
			}

			file := sealedSettingsFile(t, one.content, testExportPassword)

			rec := target.call(t, target.handler.ImportSettings, importSettingsBody(t, file))
			if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != protectionImportRequired {
				t.Fatalf("without a password: %d %q, want 400 %q: %s", rec.Code, refusalCode(t, rec),
					protectionImportRequired, rec.Body.String())
			}

			if !strings.Contains(rec.Body.String(), one.named) {
				t.Errorf("the refusal does not name %s: %s", one.named, rec.Body.String())
			}

			if !unchanged() {
				t.Fatalf("an import without the password was stored")
			}

			rec = target.call(t, target.handler.ImportSettings,
				carryingAccountPassword(t, importSettingsBody(t, file), "not the password of this account"))
			if rec.Code != http.StatusUnauthorized || refusalCode(t, rec) != protectionImportWrong {
				t.Fatalf("with a wrong password: %d %q, want 401 %q: %s", rec.Code, refusalCode(t, rec),
					protectionImportWrong, rec.Body.String())
			}

			if !unchanged() {
				t.Fatalf("an import with a wrong password was stored")
			}

			rec = target.call(t, target.handler.ImportSettings,
				carryingAccountPassword(t, importSettingsBody(t, file), testPassword))
			if rec.Code != http.StatusOK {
				t.Fatalf("with the password: %d, want 200: %s", rec.Code, rec.Body.String())
			}

			if unchanged() {
				t.Fatalf("an import with the password was not stored")
			}
		})
	}
}

// TestAnImportThatLowersNothingAsksForNothing holds the files that were
// imported without the password before it was asked for to being imported
// without it still: an export of this installation taken back in, and a file
// of an earlier version that names fewer settings than this one stores.
func TestAnImportThatLowersNothingAsksForNothing(t *testing.T) {
	install := newTransferInstall(t)

	stored, err := settings.Load(install.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	stored.APIHTTPSEnabled = false
	stored.LoggingLevel = "error"
	stored.LoggingFileMaxBackups = 1
	stored.UpdateAutoInstall = true

	err = settings.Save(install.db, stored, install.cipher)
	if err != nil {
		t.Fatalf("failed to store the settings: %v", err)
	}

	file := install.exportSettings(t, testExportPassword)

	rec := install.call(t, install.handler.ImportSettings, importSettingsBody(t, file))
	if rec.Code != http.StatusOK {
		t.Fatalf("an export taken back in answered %d: %s", rec.Code, rec.Body.String())
	}

	older := sealedSettingsFile(t, map[string]interface{}{
		"api_port":                9443,
		"api_https_enabled":       true,
		"monitoring_interval_sec": 10,
		"logging_level":           "info",
		"logging_format":          "json",
		"logging_file_path":       "logs/tunnel-manager.log",
	}, testExportPassword)

	rec = install.call(t, install.handler.ImportSettings, importSettingsBody(t, older))
	if rec.Code != http.StatusOK {
		t.Fatalf("a file of an earlier version answered %d: %s", rec.Code, rec.Body.String())
	}

	after, err := settings.Load(install.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	if after.APIPort != 9443 || !after.APIHTTPSEnabled || after.LoggingLevel != "info" {
		t.Errorf("the file of an earlier version was not stored: %+v", after)
	}
}

// storeMailSettings stores a mail server and a webhook, which the settings keep
// sealed, so that a test reads the set the way an installation that sends
// alerts holds it.
func storeMailSettings(s *settings.Settings) {
	s.AlertWebhookURL = "https://hooks.example.com/alert"
	s.SMTPHost = "mail.example.com"
	s.SMTPPort = 587
	s.SMTPSecurity = settings.SMTPSecurityStartTLS
	s.SMTPAuth = settings.SMTPAuthNone
	s.SMTPFrom = "tunnel-manager@example.com"
	s.SMTPTo = "ops@example.com"
}

// TestTheAccountPasswordOpensASaveBesideSealedSettings holds the check to the
// set as it is stored, the sealed alert settings among it. The set the
// password is decided on ahead of the transaction has to be the one the save
// is decided on inside it, or the password would be asked for and never taken.
func TestTheAccountPasswordOpensASaveBesideSealedSettings(t *testing.T) {
	db := protectionSettingsDB(t)
	h, _, _, _ := newSettingsHandler(t, db)

	storeSettings(t, db, h, func(s *settings.Settings) {
		storeMailSettings(s)
		s.APIHTTPSEnabled = true
	})

	rec := protectedSave(t, h, carryingAccountPassword(t, `{"api_https_enabled":false}`, testPassword))
	if rec.Code != http.StatusOK {
		t.Fatalf("with the password: %d, want 200: %s", rec.Code, rec.Body.String())
	}

	after, err := settings.LoadOpened(db, h.cipher)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	if after.APIHTTPSEnabled || after.SMTPHost != "mail.example.com" {
		t.Fatalf("the save was not stored as it was sent: https %v, mail server %q",
			after.APIHTTPSEnabled, after.SMTPHost)
	}

	target := newTransferInstall(t)

	stored, err := settings.LoadOpened(target.db, target.cipher)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	storeMailSettings(stored)

	err = settings.Save(target.db, stored, target.cipher)
	if err != nil {
		t.Fatalf("failed to store the settings: %v", err)
	}

	file := sealedSettingsFile(t, map[string]interface{}{"api_https_enabled": false}, testExportPassword)

	rec = target.call(t, target.handler.ImportSettings,
		carryingAccountPassword(t, importSettingsBody(t, file), testPassword))
	if rec.Code != http.StatusOK {
		t.Fatalf("the import with the password: %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// TestARefusedValueIsNotAnsweredAsAMissingPassword keeps the rules ahead of
// the password: a set they refuse is refused under their code whether or not
// it also lowers the protection, so that the screen says what is wrong with
// the value rather than asking for a password that would not make it right.
func TestARefusedValueIsNotAnsweredAsAMissingPassword(t *testing.T) {
	db := protectionSettingsDB(t)
	h, _, _, _ := newSettingsHandler(t, db)

	rec := protectedSave(t, h, `{"api_https_enabled":false,"logging_file_max_size":-1}`)
	if rec.Code != http.StatusBadRequest || refusalCode(t, rec) != "settings.refused" {
		t.Fatalf("status = %d %q, want 400 settings.refused: %s", rec.Code, refusalCode(t, rec),
			rec.Body.String())
	}
}
