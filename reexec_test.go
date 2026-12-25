package main

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/tunnel"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// reexecRoundEnv is how the helper below knows which time around it is running.
// It is an environment variable because the environment is what reexec hands
// over, so a value set before the call is read by the image that replaces this
// one. The round number is the whole of what tells the two apart: the program,
// the arguments and the PID are the same by design.
const reexecRoundEnv = "TUNNEL_MANAGER_TEST_REEXEC_ROUND"

// reexecRoundLine is what the helper prints on each round. The PID is read out
// of it by the test, which is the check: exec replaces the image of a process
// rather than starting another one, so both rounds have to report the same PID.
var reexecRoundLine = regexp.MustCompile(`(?m)^round (\d+): pid=(\d+)$`)

// TestReexecRunsThisProgramAgainAsTheSameProcess is the property the restart
// rests on. A child process would be started outside the cgroup of the unit and
// taken down with the one that started it, so what is checked here is not that
// the program ran again but that it ran as this very process.
func TestReexecRunsThisProgramAgainAsTheSameProcess(t *testing.T) {
	if !canReexec() {
		t.Skip("this platform replaces no process image, so there is nothing to run again")
	}

	binary, err := os.Executable()
	if err != nil {
		t.Fatalf("failed to find the test binary: %v", err)
	}

	// The test binary is run again as the helper below. It is this program as
	// far as exec is concerned: an executable that is started with arguments
	// and an environment and that runs itself again with both unchanged.
	cmd := exec.Command(binary, "-test.run=TestReexecHelperProcess", "-test.v")
	cmd.Env = append(os.Environ(), reexecRoundEnv+"=1")

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the helper failed: %v\n%s", err, out)
	}

	rounds := reexecRoundLine.FindAllStringSubmatch(string(out), -1)
	if len(rounds) != 2 {
		t.Fatalf("the helper reported %d rounds, want 2\n%s", len(rounds), out)
	}

	if rounds[0][1] != "1" || rounds[1][1] != "2" {
		t.Fatalf("the helper reported rounds %s and %s, want 1 and 2\n%s",
			rounds[0][1], rounds[1][1], out)
	}

	if rounds[0][2] != rounds[1][2] {
		t.Fatalf("the program ran again as PID %s while the first round was PID %s, "+
			"so it was started as another process instead of replacing this one\n%s",
			rounds[1][2], rounds[0][2], out)
	}
}

// TestReexecReportsThatItCannotRunAgainWhereItCannot covers the other build.
// The restart has to be able to tell an operator beforehand that the service
// does not come back on its own, and that answer is canReexec: a build that
// says it cannot and then quietly does nothing would leave the process ended
// with the screen still waiting for it.
func TestReexecReportsThatItCannotRunAgainWhereItCannot(t *testing.T) {
	if canReexec() {
		t.Skip("this platform replaces the process image, which the test above covers")
	}

	err := reexec(0)
	if err == nil {
		t.Fatal("reexec reported no failure on a platform that cannot run this program again")
	}
}

// TestReexecHelperProcess is not a test. It is the program the test above runs:
// it says which round it is on and under which PID, and the first round runs
// itself again.
func TestReexecHelperProcess(t *testing.T) {
	round := os.Getenv(reexecRoundEnv)
	if round == "" {
		t.Skip("this is the helper of TestReexecRunsThisProgramAgainAsTheSameProcess")
	}

	fmt.Printf("round %s: pid=%d\n", round, os.Getpid())

	if round != "1" {
		return
	}

	// The round is raised before the call, because reexec hands over the
	// environment of this process and the image that replaces it reads the
	// value from there. Left as it was, the two rounds would go on replacing
	// each other.
	err := os.Setenv(reexecRoundEnv, "2")
	if err != nil {
		t.Fatalf("failed to set %s: %v", reexecRoundEnv, err)
	}

	err = reexec(0)

	// Only a failure comes back from that call. The message is printed rather
	// than reported through t, so that the test that reads this output says
	// what happened even when the helper is a build that cannot run again.
	fmt.Printf("running this program again failed: %v\n", err)

	// A test binary that reports nothing else would exit 0 and leave the test
	// above reading one round out of the output rather than a failure.
	t.Fatalf("running this program again returned: %v", err)
}

// TestAnUninstallDecidesHowTheShutdownEnds is the order a restart and an
// uninstall can arrive in. The select in serve wakes up to whichever of the
// two closes its channel first, and a restart pressed a moment before an
// uninstall is that one: running this program again then would start an
// empty installation on the files the uninstall removed, under the same PID
// the service manager is watching.
func TestAnUninstallDecidesHowTheShutdownEnds(t *testing.T) {
	cases := []struct {
		name           string
		restartAsked   bool
		stopAsked      bool
		uninstallBegun bool
		runAgain       bool
		uninstalled    bool
	}{
		{name: "a restart", restartAsked: true, runAgain: true},
		{name: "a restart, then an uninstall", restartAsked: true, uninstallBegun: true, uninstalled: true},
		{name: "a restart, then a stop", restartAsked: true, stopAsked: true},
		{name: "a restart, then a stop and an uninstall", restartAsked: true, stopAsked: true,
			uninstallBegun: true, uninstalled: true},
		{name: "an uninstall", uninstallBegun: true, uninstalled: true},
		{name: "a signal"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			runAgain, uninstalled := endOfShutdown(c.restartAsked, c.stopAsked, c.uninstallBegun)

			if runAgain != c.runAgain || uninstalled != c.uninstalled {
				t.Errorf("the shutdown ends with runAgain=%v uninstalled=%v, want runAgain=%v uninstalled=%v",
					runAgain, uninstalled, c.runAgain, c.uninstalled)
			}
		})
	}
}

// TestTheShutdownWaitsForAnUninstallUpToItsLimit drives the wait with an
// uninstall that ends, one that never does and none at all.
func TestTheShutdownWaitsForAnUninstallUpToItsLimit(t *testing.T) {
	const (
		short = 200 * time.Millisecond
		long  = time.Minute
	)

	cases := []struct {
		name     string
		begun    bool
		endAfter time.Duration
		limit    time.Duration
		over     bool
		atLeast  time.Duration
		logged   []logid.ID
	}{
		{name: "no uninstall", endAfter: -1, limit: long, over: true},
		{name: "one that ended already", begun: true, limit: long, over: true},
		{name: "one that ends in time", begun: true, endAfter: short, limit: long, over: true, atLeast: short,
			logged: []logid.ID{logid.ShutdownUninstallWaiting}},
		{name: "one that does not end", begun: true, endAfter: -1, limit: short, atLeast: short,
			logged: []logid.ID{logid.ShutdownUninstallWaiting, logid.ShutdownUninstallTimedOut}},
		{name: "one found with no time left", begun: true, endAfter: -1, limit: -short,
			logged: []logid.ID{logid.ShutdownUninstallWaiting, logid.ShutdownUninstallTimedOut}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.DebugLevel)

			var begun atomic.Bool

			begun.Store(c.begun)

			ended := make(chan struct{})

			began := time.Now()

			switch {
			case c.endAfter == 0:
				close(ended)
			case c.endAfter > 0:
				time.AfterFunc(c.endAfter, func() { close(ended) })
			}

			over := waitForUninstall(zap.New(core), &begun, ended, began.Add(c.limit))
			took := time.Since(began)

			if over != c.over {
				t.Errorf("the wait answered %v, want %v", over, c.over)
			}

			if took < c.atLeast || took > long/2 {
				t.Errorf("the wait took %s, want at least %s and far less than %s", took, c.atLeast, long)
			}

			var ids []logid.ID

			for _, entry := range logs.All() {
				id, _ := entry.ContextMap()[logid.FieldKey].(string)
				ids = append(ids, logid.ID(id))
			}

			if fmt.Sprint(ids) != fmt.Sprint(c.logged) {
				t.Errorf("the wait logged %v, want %v", ids, c.logged)
			}
		})
	}
}

// TestTheShutdownLimitsFitTheStopTimeout holds the limits to each other: the
// one for a shutdown with an uninstall under way covers what the uninstall and
// an ordinary shutdown wait for, and stays under the TimeoutStopSec=90 of the
// systemd unit.
func TestTheShutdownLimitsFitTheStopTimeout(t *testing.T) {
	const stopTimeout = 90 * time.Second

	ordinary := shutdownTimeout + reconcileStopTimeout + tunnel.StartEndWaitLimit

	if uninstallShutdownLimit <= ordinary {
		t.Errorf("the limit with an uninstall is %s, which an ordinary shutdown of %s goes past",
			uninstallShutdownLimit, ordinary)
	}

	if uninstallShutdownLimit > stopTimeout-10*time.Second {
		t.Errorf("the limit with an uninstall is %s, which leaves too little of the %s systemd gives a stop",
			uninstallShutdownLimit, stopTimeout)
	}
}
