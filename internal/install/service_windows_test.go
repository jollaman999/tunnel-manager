//go:build windows

package install

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// These tests are what stands in for running this on Windows, which has not
// been done. They cover what is decided in this package and can therefore be
// wrong here: the command line a registration carries, reading it back, and the
// values a service is registered with. What the service control manager does
// with any of it is not covered by anything and has to be checked on a Windows
// machine.

// TestParseServiceCommand holds the reading of BinaryPathName to the shapes it
// actually arrives in.
//
// The first case is the default install and is the one that matters most: the
// executable is under Program Files, so the path has a space in it and the SCM
// hands the line back with the quotes it was written with. A reader that merely
// split on spaces would answer C:\Program, and an uninstall would then find
// nothing to remove and say the installation was not there.
func TestParseServiceCommand(t *testing.T) {
	cases := []struct {
		name       string
		line       string
		executable string
		database   string
	}{
		{
			name:       "the default install",
			line:       `"C:\Program Files\tunnel-manager\tunnel-manager.exe" -db C:\ProgramData\tunnel-manager\tunnel-manager.db`,
			executable: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			database:   `C:\ProgramData\tunnel-manager\tunnel-manager.db`,
		},
		{
			name:       "a database path with a space in it",
			line:       `"C:\Program Files\tunnel-manager\tunnel-manager.exe" -db "D:\Tunnel Data\tunnel-manager.db"`,
			executable: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			database:   `D:\Tunnel Data\tunnel-manager.db`,
		},
		{
			name:       "nothing quoted",
			line:       `C:\tm\tunnel-manager.exe -db C:\tm\tm.db`,
			executable: `C:\tm\tunnel-manager.exe`,
			database:   `C:\tm\tm.db`,
		},
		{
			name:       "no -db at all, which is the process working out its own default",
			line:       `"C:\Program Files\tunnel-manager\tunnel-manager.exe"`,
			executable: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			database:   "",
		},
		{
			name:       "registered by hand with sc.exe, one dash and an equals sign",
			line:       `"C:\Program Files\tunnel-manager\tunnel-manager.exe" -db=C:\tm\tm.db`,
			executable: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			database:   `C:\tm\tm.db`,
		},
		{
			name:       "registered by hand with two dashes",
			line:       `C:\tm\tunnel-manager.exe --db C:\tm\tm.db`,
			executable: `C:\tm\tunnel-manager.exe`,
			database:   `C:\tm\tm.db`,
		},
		{
			name:       "runs of spaces between the arguments",
			line:       `  "C:\Program Files\tunnel-manager\tunnel-manager.exe"   -db    "D:\Tunnel Data\tm.db"  `,
			executable: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			database:   `D:\Tunnel Data\tm.db`,
		},
		{
			name:       "a share rather than a drive, where the path opens with two backslashes",
			line:       `\\build\release\tunnel-manager.exe -db C:\tm\tm.db`,
			executable: `\\build\release\tunnel-manager.exe`,
			database:   `C:\tm\tm.db`,
		},
		{
			name:       "another flag in front of -db",
			line:       `"C:\Program Files\tunnel-manager\tunnel-manager.exe" -reset-settings -db C:\tm\tm.db`,
			executable: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			database:   `C:\tm\tm.db`,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			executable, database, err := parseServiceCommand(c.line)
			if err != nil {
				t.Fatalf("reading %q failed: %v", c.line, err)
			}

			if executable != c.executable {
				t.Errorf("executable of %q is %q, want %q", c.line, executable, c.executable)
			}

			if database != c.database {
				t.Errorf("database of %q is %q, want %q", c.line, database, c.database)
			}

			t.Logf("line       %s\nexecutable %s\ndatabase   %s", c.line, executable, database)
		})
	}
}

// TestParseServiceCommandWithoutACommand checks that a registration with
// nothing in it is a failure and not an empty answer. An empty executable path
// handed back as though it had been read would be a path the uninstall goes on
// to act on.
func TestParseServiceCommandWithoutACommand(t *testing.T) {
	_, _, err := parseServiceCommand("   ")
	if err == nil {
		t.Fatal("reading an empty command line answered without an error")
	}

	t.Log(err)
}

// TestCommandLineForTheDefaultInstall holds the string that is written into the
// registration.
//
// It is written out rather than built from the plan, for the reason the default
// paths are in install_test.go: this is the one record of where an installation
// is, and a change to how it is spelled is a change an uninstall reads back.
func TestCommandLineForTheDefaultInstall(t *testing.T) {
	plan := plannedFor("windows")

	const want = `"C:\Program Files\tunnel-manager\tunnel-manager.exe" -db C:\ProgramData\tunnel-manager\tunnel-manager.db`

	line := commandLineFor(plan.ExecutablePath, serviceArguments(plan))
	if line != want {
		t.Errorf("the registration carries %q, want %q", line, want)
	}

	t.Log(line)
}

// TestCommandLineRoundTrip is the pair of the two above: whatever paths an
// operator names, what is written has to read back as the paths that were
// written. It is what stops the writer and the reader drifting apart over a
// path neither of the tables above happens to hold.
func TestCommandLineRoundTrip(t *testing.T) {
	plans := []Plan{
		plannedFor("windows"),
		{
			ExecutablePath: `D:\Tunnel Manager\bin\tunnel-manager.exe`,
			DatabaseFile:   `D:\Tunnel Manager\data\tunnel-manager.db`,
		},
		{
			ExecutablePath: `C:\tm\tunnel-manager.exe`,
			DatabaseFile:   `C:\tm\tm.db`,
		},
		{
			// A trailing backslash is the one shape where the rules for the
			// first argument and the rules for the rest differ, and EscapeArg
			// writes it as a quoted run of doubled backslashes.
			ExecutablePath: `C:\Program Files\tunnel-manager\tunnel-manager.exe`,
			DatabaseFile:   `D:\Tunnel Data\`,
		},
	}

	for _, plan := range plans {
		t.Run(plan.ExecutablePath+" "+plan.DatabaseFile, func(t *testing.T) {
			line := commandLineFor(plan.ExecutablePath, serviceArguments(plan))

			executable, database, err := parseServiceCommand(line)
			if err != nil {
				t.Fatalf("reading back %q failed: %v", line, err)
			}

			if executable != plan.ExecutablePath {
				t.Errorf("%q read back as executable %q, want %q", line, executable, plan.ExecutablePath)
			}

			if database != plan.DatabaseFile {
				t.Errorf("%q read back as database %q, want %q", line, database, plan.DatabaseFile)
			}

			t.Log(line)
		})
	}
}

// TestCheckServicePaths covers what CheckPlan and Register refuse before
// anything is registered: a % in either path, which the SCM would read as the
// start of an environment variable, and a byte that UTF-16 cannot carry. The
// paths that pass are the ones the round trip above writes, a space and a
// trailing backslash among them, since refusing those would refuse the default
// install, and a lone surrogate, which a file name on NTFS may hold.
func TestCheckServicePaths(t *testing.T) {
	cases := []struct {
		name   string
		plan   Plan
		refuse bool
		// reason is a part of the refusal that says why, so that a path refused
		// by the other check does not pass for the one the case is about.
		reason string
	}{
		{name: "the default paths", plan: plannedFor("windows")},
		{
			name: "a space in both paths",
			plan: Plan{
				ExecutablePath: `D:\Tunnel Manager\bin\tunnel-manager.exe`,
				DatabaseFile:   `D:\Tunnel Manager\data\tunnel-manager.db`,
			},
		},
		{
			name: "a trailing backslash in the database path",
			plan: Plan{ExecutablePath: `C:\tm\tunnel-manager.exe`, DatabaseFile: `D:\Tunnel Data\`},
		},
		{
			name:   "a variable in the executable path",
			plan:   Plan{ExecutablePath: `C:\%TEMP%\tunnel-manager.exe`, DatabaseFile: `C:\tm\tm.db`},
			refuse: true,
			reason: "%",
		},
		{
			name:   "a variable in the database path",
			plan:   Plan{ExecutablePath: `C:\tm\tunnel-manager.exe`, DatabaseFile: `%USERPROFILE%\tm.db`},
			refuse: true,
			reason: "%",
		},
		{
			name:   "a lone percent sign in the database path",
			plan:   Plan{ExecutablePath: `C:\tm\tunnel-manager.exe`, DatabaseFile: `C:\100%\tm.db`},
			refuse: true,
			reason: "%",
		},
		{
			name:   "a byte that is not UTF-8 in the database path",
			plan:   Plan{ExecutablePath: `C:\tm\tunnel-manager.exe`, DatabaseFile: "C:\\a\xff\\tm.db"},
			refuse: true,
			reason: "cannot be carried in UTF-16",
		},
		{
			name:   "a cut off character in the executable path",
			plan:   Plan{ExecutablePath: "C:\\a\xe2\x82\\tunnel-manager.exe", DatabaseFile: `C:\tm\tm.db`},
			refuse: true,
			reason: "cannot be carried in UTF-16",
		},
		{
			// U+D800 alone, as WTF-8 spells it: what a file name holding one
			// comes into a Go program as on Windows.
			name: "a lone surrogate in the database path",
			plan: Plan{ExecutablePath: `C:\tm\tunnel-manager.exe`, DatabaseFile: "C:\\a\xed\xa0\x80\\tm.db"},
		},
		{
			name: "characters outside ASCII in both paths",
			plan: Plan{ExecutablePath: `C:\터널\tunnel-manager.exe`, DatabaseFile: `D:\données\tm.db`},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkServicePaths(c.plan)

			switch {
			case c.refuse && err == nil:
				t.Errorf("checkServicePaths(%+v) allowed it, want a refusal", c.plan)
			case !c.refuse && err != nil:
				t.Errorf("checkServicePaths(%+v) refused it: %v", c.plan, err)
			case c.refuse && !strings.Contains(err.Error(), c.reason):
				t.Errorf("checkServicePaths(%+v) refused it with %q, want a refusal that says %q", c.plan, err, c.reason)
			case c.refuse:
				t.Logf("refused as it should: %v", err)
			}

			allowed := (scmService{}).CheckPlan(c.plan) == nil
			if allowed == c.refuse {
				t.Errorf("CheckPlan(%+v) does not answer as checkServicePaths does", c.plan)
			}
		})
	}
}

// TestServiceConfig holds every value the service is registered with.
//
// These are the SCM half of the design's table for Windows - automatic start,
// the LocalSystem account - and none of them can be checked on this machine by
// registering anything, so they are checked as the values that would be handed
// over.
func TestServiceConfig(t *testing.T) {
	config := serviceConfig(plannedFor("windows"))

	if config.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS {
		t.Errorf("service type is %d, want SERVICE_WIN32_OWN_PROCESS (%d)",
			config.ServiceType, windows.SERVICE_WIN32_OWN_PROCESS)
	}

	if config.StartType != mgr.StartAutomatic {
		t.Errorf("start type is %d, want mgr.StartAutomatic (%d)", config.StartType, mgr.StartAutomatic)
	}

	if config.ErrorControl != mgr.ErrorNormal {
		t.Errorf("error control is %d, want mgr.ErrorNormal (%d)", config.ErrorControl, mgr.ErrorNormal)
	}

	// The empty account is the whole of how LocalSystem is asked for, so it is
	// checked as such. A name here would be a service running as somebody else
	// with a password this program would have had to invent.
	if config.ServiceStartName != "" {
		t.Errorf("the account is %q, want it empty, which is LocalSystem", config.ServiceStartName)
	}

	if config.Password != "" {
		t.Errorf("a password is set on the registration, %q", config.Password)
	}

	if config.DisplayName != serviceDisplayName {
		t.Errorf("display name is %q, want %q", config.DisplayName, serviceDisplayName)
	}

	if config.Description == "" {
		t.Error("the registration carries no description, so services.msc shows an empty column for it")
	}

	if config.DelayedAutoStart {
		t.Error("the service is registered as a delayed automatic start, which the design does not ask for")
	}

	const wantPath = `"C:\Program Files\tunnel-manager\tunnel-manager.exe" -db C:\ProgramData\tunnel-manager\tunnel-manager.db`

	if config.BinaryPathName != wantPath {
		t.Errorf("binary path is %q, want %q", config.BinaryPathName, wantPath)
	}

	t.Logf("service type   %d\nstart type     %d\nerror control  %d\naccount        %q (empty is LocalSystem)\n"+
		"display name   %s\ndescription    %s\nbinary path    %s",
		config.ServiceType, config.StartType, config.ErrorControl, config.ServiceStartName,
		config.DisplayName, config.Description, config.BinaryPathName)
}

// TestDisabledAtBootChangesTheStartTypeAlone holds what the uninstall on the
// Settings screen hands ChangeServiceConfig: the start type set to disabled,
// and SERVICE_NO_CHANGE for the two numbers beside it, which is how that call
// is told to leave them as they are.
func TestDisabledAtBootChangesTheStartTypeAlone(t *testing.T) {
	change := disabledAtBoot()

	if change.startType != windows.SERVICE_DISABLED {
		t.Errorf("start type is %d, want SERVICE_DISABLED (%d)", change.startType, windows.SERVICE_DISABLED)
	}

	if change.serviceType != windows.SERVICE_NO_CHANGE {
		t.Errorf("service type is %#x, want SERVICE_NO_CHANGE (%#x)", change.serviceType, windows.SERVICE_NO_CHANGE)
	}

	if change.errorControl != windows.SERVICE_NO_CHANGE {
		t.Errorf("error control is %#x, want SERVICE_NO_CHANGE (%#x)", change.errorControl,
			uint32(windows.SERVICE_NO_CHANGE))
	}

	// Register writes the automatic start back, which is what lets -install
	// bring up a service this turned off.
	if serviceConfig(plannedFor("windows")).StartType == change.startType {
		t.Errorf("Register writes the start type this turns the service off with")
	}
}

// TestDeletedAnswer holds how Unregister and UnregisterSelf read what
// DeleteService answered. A registration already marked for deletion is the
// one the uninstall on the Settings screen leaves until its process ends, and a
// second removal of it asks for the state it is in.
func TestDeletedAnswer(t *testing.T) {
	if err := deletedAnswer(nil); err != nil {
		t.Errorf("a deletion that worked is answered %v", err)
	}

	if err := deletedAnswer(windows.ERROR_SERVICE_MARKED_FOR_DELETE); err != nil {
		t.Errorf("a registration already marked for deletion is answered %v", err)
	}

	err := deletedAnswer(windows.ERROR_ACCESS_DENIED)
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("a refused deletion is answered %v, want it to carry ERROR_ACCESS_DENIED", err)
	}
}

// TestFailureActions holds what the service does after it fails, which is the
// design's sc failure restart/5000 line.
//
// The two fields of the structure are in two different units - the delay of an
// action is milliseconds and the reset period is seconds - so the numbers are
// written out here as the numbers the SCM is handed, which is the mistake this
// is here to catch.
func TestFailureActions(t *testing.T) {
	failure, actions := failureActions()

	const wantReset = 24 * 60 * 60

	if failure.ResetPeriod != wantReset {
		t.Errorf("reset period is %d, want %d seconds, which is a day", failure.ResetPeriod, wantReset)
	}

	if failure.ActionsCount != uint32(len(actions)) {
		t.Errorf("the count says %d actions and there are %d", failure.ActionsCount, len(actions))
	}

	if len(actions) != 3 {
		t.Fatalf("there are %d actions, want 3 restarts", len(actions))
	}

	if failure.Actions != &actions[0] {
		t.Error("the structure does not point at the actions it was answered with")
	}

	// Nothing else is set. A command would be run as LocalSystem and a reboot
	// would take the machine down over one service failing to start.
	if failure.Command != nil || failure.RebootMsg != nil {
		t.Error("the failure actions carry a command or a reboot message, and neither was asked for")
	}

	const wantDelay = 5000

	for i, action := range actions {
		if action.Type != windows.SC_ACTION_RESTART {
			t.Errorf("action %d is type %d, want SC_ACTION_RESTART (%d)", i, action.Type, windows.SC_ACTION_RESTART)
		}

		if action.Delay != wantDelay {
			t.Errorf("action %d waits %d, want %d milliseconds", i, action.Delay, wantDelay)
		}
	}

	t.Logf("reset period %d seconds\nactions      %d x restart after %d ms",
		failure.ResetPeriod, len(actions), actions[0].Delay)
}

// TestRecoverySettingsTurnTheFlagOn holds the calls a registration makes after
// the service exists. The flag is what has the actions apply to a service that
// reported it stopped with an exit code other than 0, which is how the restart
// on the Settings screen ends the process; without it the SCM left the service
// stopped after that restart on Windows, with event 7024 and no restart.
func TestRecoverySettingsTurnTheFlagOn(t *testing.T) {
	settings := recoverySettings()

	if len(settings) != 2 {
		t.Fatalf("a registration makes %d ChangeServiceConfig2 calls, want 2: the actions and the flag",
			len(settings))
	}

	actionsCall := settings[0]

	if actionsCall.infoLevel != windows.SERVICE_CONFIG_FAILURE_ACTIONS {
		t.Errorf("the first call is level %d, want SERVICE_CONFIG_FAILURE_ACTIONS (%d)",
			actionsCall.infoLevel, windows.SERVICE_CONFIG_FAILURE_ACTIONS)
	}

	if actionsCall.failure == nil || actionsCall.failure.ActionsCount != serviceRestartActions ||
		actionsCall.failure.Actions != &actionsCall.actions[0] {
		t.Errorf("the first call does not carry the restart actions: %+v", actionsCall.failure)
	}

	if actionsCall.pointer() != (*byte)(unsafe.Pointer(actionsCall.failure)) {
		t.Error("the first call hands the SCM a pointer to something other than the actions")
	}

	flagCall := settings[1]

	if flagCall.infoLevel != windows.SERVICE_CONFIG_FAILURE_ACTIONS_FLAG {
		t.Errorf("the second call is level %d, want SERVICE_CONFIG_FAILURE_ACTIONS_FLAG (%d)",
			flagCall.infoLevel, windows.SERVICE_CONFIG_FAILURE_ACTIONS_FLAG)
	}

	if flagCall.flag == nil || flagCall.flag.FailureActionsOnNonCrashFailures != 1 {
		t.Fatalf("the second call sets the flag to %+v, want FailureActionsOnNonCrashFailures 1",
			flagCall.flag)
	}

	if flagCall.pointer() != (*byte)(unsafe.Pointer(flagCall.flag)) {
		t.Error("the second call hands the SCM a pointer to something other than the flag")
	}

	t.Logf("level %d: %d actions\nlevel %d: FailureActionsOnNonCrashFailures %d",
		actionsCall.infoLevel, actionsCall.failure.ActionsCount,
		flagCall.infoLevel, flagCall.flag.FailureActionsOnNonCrashFailures)
}

// TestRestartsAfterFailure holds what the restart on the Settings screen is
// told about coming back. A registration an earlier release made has the
// actions and not the flag, and that one is left down after the restart.
func TestRestartsAfterFailure(t *testing.T) {
	restart := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: serviceRestartDelay}
	nothing := mgr.RecoveryAction{Type: mgr.NoAction}

	cases := []struct {
		name    string
		flag    bool
		actions []mgr.RecoveryAction
		want    bool
	}{
		{"what Register writes", true, []mgr.RecoveryAction{restart, restart, restart}, true},
		{"the actions an earlier release wrote, without the flag", false,
			[]mgr.RecoveryAction{restart, restart, restart}, false},
		{"the flag with no actions", true, nil, false},
		{"a later failure that does nothing", true, []mgr.RecoveryAction{restart, nothing}, false},
	}

	for _, c := range cases {
		got := restartsAfterFailure(c.flag, c.actions)
		if got != c.want {
			t.Errorf("%s: answered %v, want %v", c.name, got, c.want)
		}
	}
}

// TestPollLimitIsBounded checks that the wait for a start or a stop ends.
//
// A service that never reaches the state it was asked for is the case this
// covers: the wait is a count of turns, and a count of zero or a limit of hours
// would leave an install sitting there with nothing on the console.
func TestPollLimitIsBounded(t *testing.T) {
	if servicePollLimit <= 0 {
		t.Fatalf("the poll limit is %d, so nothing would ever be waited for", servicePollLimit)
	}

	longest := time.Duration(servicePollLimit) * servicePollInterval
	if longest > time.Minute {
		t.Errorf("a start or a stop is waited for up to %s, which is longer than an operator waits "+
			"in front of a console with nothing written on it", longest)
	}

	t.Logf("%d turns of %s, at most %s", servicePollLimit, servicePollInterval, longest)
}
