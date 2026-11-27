//go:build windows

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/settings"
	"go.uber.org/zap"
)

// TestAWindowsNameIsDroppedUnderItsOwnReason is the import on the platform the
// rule is for. Both paths open a file of the installation on Windows, so both
// are stored as their defaults, and the reason each is skipped under is the
// one about how Windows reads the name rather than the one about leaving the
// installation directory, which neither does.
func TestAWindowsNameIsDroppedUnderItsOwnReason(t *testing.T) {
	source := newTransferInstall(t)
	target := newTransferInstall(t)

	stored, err := settings.Load(source.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	content := settingsOf(stored)
	content.LoggingFilePath = "tunnel-manager.db."
	content.SecurityKeyFile = "tunnel-manager.db::$DATA"

	file, err := source.handler.seal(transferKindSettings, content, testExportPassword, time.Now())
	if err != nil {
		t.Fatalf("failed to seal a file: %v", err)
	}

	request, err := json.Marshal(importRequest{Password: testExportPassword, File: file})
	if err != nil {
		t.Fatalf("failed to write the import request: %v", err)
	}

	rec := target.call(t, target.handler.ImportSettings, string(request))
	if rec.Code != http.StatusOK {
		t.Fatalf("the import answered %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	defaults := settings.Defaults()

	after, err := settings.Load(target.db)
	if err != nil {
		t.Fatalf("failed to read the settings: %v", err)
	}

	if after.LoggingFilePath != defaults.LoggingFilePath || after.SecurityKeyFile != defaults.SecurityKeyFile {
		t.Errorf("the paths were stored as %q and %q, want the defaults", after.LoggingFilePath, after.SecurityKeyFile)
	}

	// The line in the log names the Windows rule, which its message cannot,
	// since the message is the one a path outside the installation is logged
	// with as well.
	dropped := target.logs.FilterField(zap.String(logid.FieldKey,
		string(logid.SettingsSettingPutBackToDefault)))
	if dropped.Len() != 2 {
		t.Errorf("the log holds %d lines about a dropped path, want 2", dropped.Len())
	}

	for _, line := range dropped.All() {
		reason, _ := line.ContextMap()["reason"].(string)
		if !strings.Contains(reason, "Windows") {
			t.Errorf("the line about %v gives the reason %q, which does not name the Windows rule",
				line.ContextMap()["setting"], reason)
		}
	}

	checkNamedItems(t, decodeTransfer(t, rec).Data, []namedItem{
		{
			kind: "setting", name: "logging.file.path", action: transferSkipped,
			reason: "the file carries tunnel-manager.db., which Windows opens as another file, since it " +
				"reads a colon as the start of a stream and drops a dot or a space at the end of a name, " +
				"so " + defaults.LoggingFilePath + " was stored instead",
			reasonCode:   textImportReasonPathWindowsName,
			reasonValues: textArgs{"carried": "tunnel-manager.db.", "stored": defaults.LoggingFilePath},
		},
		{
			kind: "setting", name: "security.key_file", action: transferSkipped,
			reason: "the file carries tunnel-manager.db::$DATA, which Windows opens as another file, since it " +
				"reads a colon as the start of a stream and drops a dot or a space at the end of a name, " +
				"so " + defaults.SecurityKeyFile + " was stored instead",
			reasonCode:   textImportReasonPathWindowsName,
			reasonValues: textArgs{"carried": "tunnel-manager.db::$DATA", "stored": defaults.SecurityKeyFile},
		},
	})
}
