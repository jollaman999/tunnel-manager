package web

import (
	"reflect"
	"strings"
	"testing"
)

// drawHarness stands in for the browser under the two scripts of the page. An
// element is a blank that takes whatever is asked of it, since what a screen is
// built of is not what these tests look at, and no file is ever fetched, so the
// page itself never starts.
const drawHarness = `"use strict";
const blankOwn = {
  length: 0, then: undefined, parentNode: null, textContent: "", value: "", checked: false,
  hidden: false, disabled: false, isConnected: false, activeElement: null
};
function blank() {
  const own = Object.assign({}, blankOwn, { dataset: {}, style: {} });
  return new Proxy(function () {}, {
    get: function (target, name) {
      if (name === Symbol.toPrimitive) { return function () { return ""; }; }
      if (name === Symbol.iterator) { return [][Symbol.iterator].bind([]); }
      if (typeof name === "string" && /^querySelectorAll$/.test(name)) { return function () { return []; }; }
      if (name === "querySelector") { return function () { return null; }; }
      return name in own ? own[name] : blank();
    },
    set: function (target, name, value) { own[name] = value; return true; },
    apply: function () { return blank(); }
  });
}
const document = blank();
const window = blank();
window.location = { pathname: "/ui/", hash: "", port: "", protocol: "https:", hostname: "localhost", origin: "https://localhost" };
window.localStorage = { getItem: function () { return null; }, setItem: function () {}, removeItem: function () {} };
window.setTimeout = function () { return 1; };
window.navigator = { languages: ["en"], language: "en" };
const localStorage = window.localStorage;
globalThis.fetch = function () { return new Promise(function () {}); };
`

// drawControls puts the reads of the API in the hands of the test, which
// answers them in the order it means to, and notes in log what goes up.
const drawControls = `
const log = [];
const reads = [];
apiCall = function (method, path) {
  return new Promise(function (answer, refuse) {
    reads.push({ path: path, answer: answer, refuse: refuse });
  });
};
function settled() { return new Promise(function (done) { setImmediate(done); }); }
// take is the oldest read of a path that is still waiting.
function take(part) {
  const at = reads.findIndex(function (read) { return read.path.indexOf(part) !== -1; });
  if (at < 0) { throw new Error("nothing is reading " + part + ": " + reads.map(function (r) { return r.path; }).join(" ")); }
  return reads.splice(at, 1)[0];
}
function watched(name, draw) {
  return draw.then(function () { log.push(name + " done"); }, function (error) {
    log.push(name + " failed: " + (error instanceof Redirected ? "redirected" : error.message));
  });
}
let rows = [];
buildTable = function (head, lines) {
  rows = lines.map(function (line) {
    const cells = line.cells === undefined ? line : line.cells;
    return cells;
  });
  return blank();
};
notice = null;
`

func runDraws(t *testing.T, steps string) []string {
	t.Helper()

	var log []string

	runScript(t, drawHarness+
		strings.TrimPrefix(readStatic(t, "screens.js"), "\"use strict\";")+
		strings.TrimPrefix(readStatic(t, "app.js"), "\"use strict\";")+
		drawControls+"\n(async function () {\n"+steps+`
})().then(function () {
  process.stdout.write(JSON.stringify(log), function () { process.exit(0); });
}, function (error) {
  process.stderr.write(String(error.stack));
  process.exit(1);
});
`, &log)

	return log
}

func wantLog(t *testing.T, got []string, want ...string) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// drawnScreens is each screen that is drawn from a read: what draws it, the
// read it is drawn from and the answer to that read which puts row id on it.
var drawnScreens = []struct {
	name   string
	draw   string
	path   string
	answer string
}{
	{"status", "drawStatus", "/api/status?", "{ total_rows: 1, tunnels: [{ host_id: id, sp_id: 1, number: 1, status: 'connected' }] }"},
	{"hosts", "drawHosts", "/api/host?", "{ items: [{ id: id, address: 'h' }], total: 1 }"},
	{"service-ports", "drawServicePorts", "/api/service-port?", "{ items: [{ id: id }], total: 1 }"},
	{"logs", "drawLogs", "/api/logs?", "{ lines: [{ message: String(id) }], read: 1, size: 1, path: 'x' }"},
	{"settings", "drawSettings", "/api/settings", "{ id: id }"},
}

// screenSteps is what the steps of a test on one screen are written in: start
// draws, answer and refuse settle the oldest read still waiting, or the one
// after it, and what goes up is noted as "up" and the row.
func screenSteps(name, draw, path, answer string) string {
	return `
currentScreen = "` + name + `";
logRow = function (line) { return [line.message]; };
let shownSettings = null;
readCertificate = readAccount = readTokens = readRestart = readUpdate = async function () { return { view: null, problem: "" }; };
addressAfterRestart = settingsPending = function () { return null; };
settingsForm = function (set) { shownSettings = set.id; return blank(); };
loggingForm = alertsCard = certificateCard = certificateForm = accountCard = tokensCard = transferCard =
  exportTunnelsForm = importTunnelsForm = exportSettingsForm = importSettingsForm = settingsRescue =
  settingsRestart = settingsDangerZone = settingsTabBar = keepSettingsTabInURL = function () { return blank(); };
render = function () {
  log.push("up " + (currentScreen === "settings" || shownSettings !== null ? shownSettings : rows[0][0]));
};
const start = function (name) { return watched(name, ` + draw + `()); };
const held = [];
const hold = function () { held.push(take("` + path + `")); };
const answer = async function (at, id) { held[at].answer(` + answer + `); await settled(); };
const refuse = async function (at, why) { held[at].refuse(why); await settled(); };
`
}

// TestAnAnswerThatWasOvertakenIsNotDrawn starts two draws of one screen and
// lets the answer to the first come back last, as a search typed over the one
// before it does on a slow server. The screen has to stay on the second.
//
// Whoever waited for the first draw goes on when the second is up and not
// before it, and is not told of a failure of either: the first failed for rows
// nobody asks for any more, and the second is told by whoever started it.
func TestAnAnswerThatWasOvertakenIsNotDrawn(t *testing.T) {
	for _, screen := range drawnScreens {
		steps := screenSteps(screen.name, screen.draw, screen.path, screen.answer)

		t.Run(screen.name+"/the older answer is last", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); start("second"); hold();
await answer(1, 2); await answer(0, 1);
`), "up 2", "second done", "first done")
		})

		t.Run(screen.name+"/the older answer is first", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); start("second"); hold();
await answer(0, 1); log.push("between"); await answer(1, 2);
`), "between", "up 2", "second done", "first done")
		})

		t.Run(screen.name+"/a draw on its own", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); await answer(0, 1);
start("second"); hold(); await answer(1, 2);
`), "up 1", "first done", "up 2", "second done")
		})

		t.Run(screen.name+"/the screen was left", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); currentScreen = "manual"; await answer(0, 1);
`), "first done")
		})

		// The log screen draws a failed read as its answer, so what it raises is
		// not looked at with the rest.
		if screen.name == "logs" {
			continue
		}

		t.Run(screen.name+"/the older read fails last", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); start("second"); hold();
await answer(1, 2); await refuse(0, new Error("late"));
`), "up 2", "second done", "first done")
		})

		t.Run(screen.name+"/the newer read fails", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); start("second"); hold();
await answer(0, 1); await refuse(1, new Error("down"));
`), "second failed: down", "first done")
		})

		t.Run(screen.name+"/a read fails after the screen was left", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); currentScreen = "manual"; await refuse(0, new Error("late"));
`), "first done")
		})

		t.Run(screen.name+"/a move to the login is passed on", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
start("first"); hold(); start("second"); hold();
currentScreen = "login"; await refuse(0, new Redirected());
`), "first failed: redirected")
		})
	}
}

// TestADroppedDrawOfTheHostsLeavesItsFormAndReasonsAlone holds the two things
// the Host list carries from one draw to the next. What was typed into the form
// is put back by the draw that goes up, with what stood in the form when it was
// taken down, and never by one that was dropped. The reasons a flip was
// refused go up with the draw that goes up, whichever one that is, once.
func TestADroppedDrawOfTheHostsLeavesItsFormAndReasonsAlone(t *testing.T) {
	hosts := drawnScreens[1]

	wantLog(t, runDraws(t, screenSteps(hosts.name, hosts.draw, hosts.path, hosts.answer)+`
let typed = "a";
typedHostForm = function () { return typed; };
putBackHostForm = function (kept) { log.push("put back " + kept); };
flipRefusalList = function (refusals) { log.push("reasons " + refusals.join()); return blank(); };

start("before the press"); hold();
pickedFlipRefusals = ["one"];
start("the press"); hold();
typed = "ab";
start("a search"); hold();
typed = "abc";
await answer(0, 1); await answer(2, 3); await answer(1, 2);

start("next"); hold(); await answer(3, 4);
`), "reasons one", "up 3", "put back abc", "a search done", "before the press done", "the press done",
		"up 4", "put back abc", "next done")
}

// TestTheWaitForTheServiceIsNotDrawnOver presses a restart, or an install, while
// the settings are still being read, as they are right after a save. The answer
// to that read comes in over the screen that says the service is away, and has
// to be dropped.
func TestTheWaitForTheServiceIsNotDrawnOver(t *testing.T) {
	settings := drawnScreens[4]

	for name, draw := range map[string]string{
		"restart":         `drawRestarting({ exit_in_sec: 1 }, "", null);`,
		"another address": `drawRestarting({ exit_in_sec: 1 }, "", "https://localhost:8443/", 3);`,
		"install":         `drawUpdateStarted(0);`,
	} {
		t.Run(name, func(t *testing.T) {
			wantLog(t, runDraws(t, screenSteps(settings.name, settings.draw, settings.path, settings.answer)+`
restartOutcome = function () { return ""; };
start("after the save"); hold();
render = function () { log.push("the wait is up"); };
`+draw+`
render = function () { log.push("drawn over"); };
await answer(0, 1);
start("back"); hold(); await answer(1, 2);
`), "the wait is up", "after the save done", "drawn over", "back done")
		})
	}
}

// TestAPanelStaysOnThePageTurnedToLast turns a list in a panel to its second
// page and then to its third before the second has come back, and lets the
// second come back last. The panel has to stay on the third page, with the
// controls on it too, and a second page that failed is not said over the third.
func TestAPanelStaysOnThePageTurnedToLast(t *testing.T) {
	for _, panel := range []struct {
		name string
		open string
		path string
	}{
		{"host keys", "openHostKeysPanel()", "/api/host-key?"},
		{"service ports of a host", "openHostServicePorts({ id: 7, address: 'h' })", "/service-port?"},
		{"local forwards of a host", "openHostLocalForwards({ id: 7, address: 'h' })", "/local-forward?"},
		{"hosts to assign to", "pickHostsToAssignTo([{ id: 7 }])", "/api/host?"},
		{"hosts of a service port", "openServicePortHosts({ id: 7 })", "/api/service-port/7/host?"},
	} {
		steps := `
let turn = null;
let on = null;
let up = null;
openModal = function () { return new Promise(function () {}); };
readHostOrNull = async function () { return null; };
readHostsByID = async function () { return {}; };
showPanelProblem = function (line, said) { log.push("said " + said); };
hostKeyRow = function (item) { up = item.host_id; return blank(); };
hostPickRow = function (host) { up = host.id; return blank(); };
servicePortAssignRow = servicePortHostRow = function (item) { return [item.id]; };
localForwardRow = function (item) { return [item.number]; };
pageControls = function (name, page, total, draw) {
  on = page;
  turn = draw;
  if (rows.length > 0) { up = rows[0][0]; }
  log.push("page " + page.number + " row " + up);
  return null;
};
const page = function (number) {
  return { page: number, size: 10, total: 30,
    items: [{ id: number, host_id: number, number: number, address: "h", status: "connected" }] };
};
run(function () { return ` + panel.open + `; });
await settled();
take("` + panel.path + `").answer(page(1));
await settled();
on.number = 2; turn(); const second = take("` + panel.path + `");
on.number = 3; turn(); const third = take("` + panel.path + `");
third.answer(page(3)); await settled();
`

		t.Run(panel.name+"/the older page is last", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
second.answer(page(2)); await settled();
log.push("on " + on.number);
`), "page 1 row 1", "page 3 row 3", "on 3")
		})

		t.Run(panel.name+"/the older page fails last", func(t *testing.T) {
			wantLog(t, runDraws(t, steps+`
second.refuse(new Error("late")); await settled();
log.push("on " + on.number);
`), "page 1 row 1", "page 3 row 3", "on 3")
		})
	}
}

// TestTheHostsOfAJumpRouteAreTheOnesSearchedForLast is the same for the search
// in the jump route panel, which narrows a list of its own.
func TestTheHostsOfAJumpRouteAreTheOnesSearchedForLast(t *testing.T) {
	wantLog(t, runDraws(t, `
let keep = null;
let search = null;
let offered = [];
searchBox = function (name, value, hint, label, take, draw) { keep = take; search = draw; return blank(); };
openModal = function () { return new Promise(function () {}); };
showPanelProblem = function (line, said) { log.push("said " + said); };
actionButton = function (label, name) {
  if (name.indexOf("jump-pick-") === 0) { offered.push(name); }
  return blank();
};
const found = function (id) { return { total: 1, items: [{ id: id, address: "h", user: "u", port: 22, enabled: true }] }; };
run(function () { return openJumpRoute({ known: {}, target: { address: "h", port: 22, user: "u" }, ids: [], save: null }); });
await settled();
take("/api/host?").answer(found(1));
await settled();
keep("a"); search(); const first = take("q=a");
keep("b"); search(); const second = take("q=b");
keep("c"); search(); const third = take("q=c");
third.answer(found(4)); await settled();
first.answer(found(2)); second.refuse(new Error("late")); await settled();
offered = [];
keep("d"); search(); take("q=d").refuse(new Error("down")); await settled();
log.push("offered " + offered.join());
offered = [];
keep("e"); search(); keep("f"); search(); take("q=f").answer(found(6)); await settled();
log.push("offered " + offered[offered.length - 1]);
take("q=e").answer(found(5)); await settled();
log.push("offered " + offered[offered.length - 1]);
`), "said down", "offered ", "offered jump-pick-6", "offered jump-pick-6")
}
