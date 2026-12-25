package web

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestTheUpdateCardSavesItsOwnSettingsAlone presses Save on the update card
// and holds what goes out against the three settings that card has. The server
// keeps what a request does not name, so a setting of another card that went
// out with them would be written back as this screen read it, over whatever
// was saved since.
//
// The card is built with every setting the screen reads, and the press goes
// through the submit of the form it builds, so it does not matter which of the
// functions on the way the other settings would come in by.
func TestTheUpdateCardSavesItsOwnSettingsAlone(t *testing.T) {
	screens := readStatic(t, "screens.js")

	source := scriptDeclaration(t, screens, "updateSettingsCard") + "\n" +
		scriptDeclaration(t, screens, "saveUpdateSettings") + `
let form = null;
let sent = null;
const document = {
  createElement: function () { return { dataset: {}, appendChild: function () {} }; }
};
function element() { return {}; }
function buildForm(spec) { form = spec; return {}; }
function t(key) { return key; }
function asNumber(value) { return Number(value); }
function saySettingsSaved() {}
function drawSettings() {}
const portCharacters = null;
const checkUpdateInterval = null;
async function putSettings(body) { sent = body; return null; }

updateSettingsCard({
  api_port: 8888,
  monitoring_interval_sec: 5,
  forward_max_ssh_connections: 4,
  update_check_enabled: true,
  update_check_interval_hours: 24,
  update_auto_install: true
});

Promise.resolve(form.onSubmit({
  update_check_enabled: false,
  update_check_interval_hours: "48",
  update_auto_install: false
})).then(function () {
  process.stdout.write(JSON.stringify(sent));
});
`

	var sent map[string]any
	runScript(t, source, &sent)

	want := map[string]any{
		"update_check_enabled":        false,
		"update_check_interval_hours": float64(48),
		"update_auto_install":         false,
	}

	if !reflect.DeepEqual(sent, want) {
		got, _ := json.Marshal(sent)
		t.Fatalf("the update card sent %s, want its own three settings alone: %v", got, want)
	}
}
