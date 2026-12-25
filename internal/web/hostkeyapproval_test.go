package web

import (
	"reflect"
	"strings"
	"testing"
)

// TestAnApprovalOfPickedHostsSaysWhatItDid presses the approval of the ticked
// Hosts several times over one panel and holds what each press says against the
// answer to that press. The panel keeps the reason a Host was refused on its row
// until the Host is sent again, so by the second press there are refusals about
// that are not of that press, and they are neither counted in it nor what keeps
// the panel up after it.
func TestAnApprovalOfPickedHostsSaysWhatItDid(t *testing.T) {
	source := scriptDeclaration(t, readStatic(t, "screens.js"), "approvePickedHostKeys") + `
const said = [];
let answer = null;
async function confirmHostKeyApprovals() { return answer; }
function refusalText() { return "changed"; }
function plural(count, one, many) { return count === 1 ? one : many; }
function t(key, values) { return key + (values === undefined ? "" : " " + JSON.stringify(values)); }
function showPanelProblem(line, text) { said.push("panel: " + text); }
function setToast(say) { said.push("toast: " + say()); }

const refusals = {};
const picked = { "1": {}, "2": {}, "3": {}, "4": {}, "5": {} };
const button = {};

async function press(hosts) {
  answer = { hosts: hosts.map(function (one) {
    return { host_id: Math.abs(one), approved: one > 0 };
  }) };
  await approvePickedHostKeys([{}], picked, refusals, button,
    function (how) { said.push("closed " + how); }, {}, async function () { said.push("read again"); });
  said.push("refused " + Object.keys(refusals).join() + " ticked " + Object.keys(picked).join() +
    " held " + button.disabled);
}

(async function () {
  await press([-1, -2, 3]);
  await press([4]);
  await press([5, -1]);
  await press([1, 2]);
  process.stdout.write(JSON.stringify(said));
})();
`

	var said []string
	runScript(t, source, &said)

	want := []string{
		"read again",
		`panel: status.host-keys-refused.notice {"approved":1,"refused":2}`,
		"refused 1,2 ticked 1,2,4,5 held false",

		`toast: status.host-keys-approved-one.notice {"count":1}`,
		"closed approved",
		"refused 1,2 ticked 1,2,5 held false",

		"read again",
		`panel: status.host-keys-refused.notice {"approved":1,"refused":1}`,
		"refused 1,2 ticked 1,2 held false",

		`toast: status.host-keys-approved-many.notice {"count":2}`,
		"closed approved",
		"refused  ticked  held false",
	}

	if !reflect.DeepEqual(said, want) {
		t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(said, "\n  "), strings.Join(want, "\n  "))
	}
}
