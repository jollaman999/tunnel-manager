package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/install"
)

const argumentsHelperEnv = "TUNNEL_MANAGER_TEST_ARGUMENTS"

// runWithArguments starts the program on -version and the arguments, and
// answers what it ended with and wrote.
//
// -version is always there and always first. It is read whatever stands after
// it, and it ends the process above the installation commands, so no argument
// here can reach an install or an uninstall of the system the test runs on.
func runWithArguments(t *testing.T, arguments ...string) (int, string, string) {
	t.Helper()

	encoded, err := json.Marshal(append([]string{"-version"}, arguments...))
	if err != nil {
		t.Fatalf("failed to encode the arguments: %v", err)
	}

	var stdout, stderr bytes.Buffer

	cmd := exec.Command(os.Args[0], "-test.run=^TestArgumentsHelperProcess$")
	cmd.Env = append(os.Environ(), argumentsHelperEnv+"="+string(encoded))
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()

	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("failed to run the program: %v", err)
	}

	return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
}

// TestArgumentsHelperProcess is not a test. It is the program runWithArguments
// starts.
func TestArgumentsHelperProcess(t *testing.T) {
	encoded := os.Getenv(argumentsHelperEnv)
	if encoded == "" {
		t.Skip("this is the helper of runWithArguments")
	}

	var arguments []string

	err := json.Unmarshal([]byte(encoded), &arguments)
	if err != nil || len(arguments) == 0 || arguments[0] != "-version" {
		t.Fatalf("the arguments %q do not start with -version: %v", encoded, err)
	}

	os.Args = append([]string{os.Args[0]}, arguments...)

	serve()
}

// TestLeftoverArgumentsAreRefusedBeforeAnything holds that a command line that
// was not read to its end does nothing, not even print the version.
func TestLeftoverArgumentsAreRefusedBeforeAnything(t *testing.T) {
	cases := []struct {
		name      string
		arguments []string
		notRead   string
	}{
		{"a value apart from its boolean flag", []string{"-uninstall", "-y", "-purge", "false"},
			`Not read: "false"` + "\n"},
		{"a flag without its dash", []string{"install"}, `Not read: "install"` + "\n"},
		{"flags after the word", []string{"install", "-bin", "/opt/tm/tunnel-manager"},
			`Not read: "install" "-bin" "/opt/tm/tunnel-manager"` + "\n"},
		{"an empty word", []string{""}, `Not read: ""` + "\n"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runWithArguments(t, tt.arguments...)

			if code != 2 {
				t.Errorf("the program ended with %d, want 2", code)
			}

			if stdout != "" {
				t.Errorf("the program went on and wrote %q", stdout)
			}

			for _, want := range []string{tt.notRead, "-purge=false", "Usage: "} {
				if !strings.Contains(stderr, want) {
					t.Errorf("the error output does not hold %q:\n%s", want, stderr)
				}
			}
		})
	}
}

// TestLeftoverArgumentsDoNotEndLikeAnUninstall holds the status apart from the
// one the service managers leave the service down after.
func TestLeftoverArgumentsDoNotEndLikeAnUninstall(t *testing.T) {
	if commandLineExitCode == 0 || commandLineExitCode == install.UninstalledExitCode() {
		t.Errorf("a refused command line ends with %d, the status of an uninstall or of a success",
			commandLineExitCode)
	}
}

// TestABooleanFlagLeavesTheNextWordOver is what the refusal rests on, and that
// the spelling it names is read as it is meant.
func TestABooleanFlagLeavesTheNextWordOver(t *testing.T) {
	for _, tt := range []struct {
		arguments []string
		purge     bool
		refused   bool
	}{
		{[]string{"-uninstall", "-y", "-purge", "false"}, true, true},
		{[]string{"-uninstall", "-y", "-purge=false"}, false, false},
		{[]string{"-uninstall", "-y", "-purge"}, true, false},
	} {
		set := flag.NewFlagSet("tunnel-manager", flag.ContinueOnError)
		set.SetOutput(io.Discard)
		set.Bool("uninstall", false, "")
		set.Bool("y", false, "")
		purge := set.Bool("purge", false, "")

		err := set.Parse(tt.arguments)
		if err != nil {
			t.Fatalf("%q was not parsed: %v", tt.arguments, err)
		}

		refused := checkLeftoverArguments(set.Args()) != nil
		if *purge != tt.purge || refused != tt.refused {
			t.Errorf("%q: purge %v refused %v, want purge %v refused %v",
				tt.arguments, *purge, refused, tt.purge, tt.refused)
		}
	}
}

// TestTheCommandLinesThisProgramIsStartedWithAreRead goes through what starts
// this program without anybody typing it. A restart hands the arguments of the
// running process on as they are, so it is one of these again.
func TestTheCommandLinesThisProgramIsStartedWithAreRead(t *testing.T) {
	running := filepath.Join(t.TempDir(), "tunnel-manager")
	databaseFile := filepath.Join(t.TempDir(), "tunnel-manager.db")

	update, _, done, err := installCommand(running, databaseFile)
	if err != nil {
		t.Fatalf("failed to build the install an update starts: %v", err)
	}
	defer done()

	at := slices.Index(update.Args, running)
	if at < 0 {
		t.Fatalf("the install an update starts does not name %s: %q", running, update.Args)
	}

	dockerfile, err := os.ReadFile("Dockerfile")
	if err != nil {
		t.Fatalf("failed to read the Dockerfile: %v", err)
	}

	var image []string

	for line := range strings.Lines(string(dockerfile)) {
		command, found := strings.CutPrefix(line, "CMD ")
		if !found {
			continue
		}

		err = json.Unmarshal([]byte(command), &image)
		if err != nil {
			t.Fatalf("failed to read %q: %v", line, err)
		}
	}

	if len(image) == 0 {
		t.Fatal("the Dockerfile has no CMD")
	}

	for _, tt := range []struct {
		name      string
		arguments []string
	}{
		{"no arguments", nil},
		{"a registered service", []string{"-db", databaseFile}},
		{"a path with a space, as launchd and Windows carry it", []string{"-db", "/opt/tunnel data/tm.db"}},
		{"the image", image[1:]},
		{"the install of an update", update.Args[at+1:]},
		{"a setting reset", []string{"-db", databaseFile, "-reset-settings"}},
		{"behind a proxy", []string{"-db", databaseFile, "-trust-proxy-headers"}},
		{"an uninstall that names everything", []string{"-uninstall", "-bin", running, "-db", databaseFile,
			"-purge=false", "-y"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runWithArguments(t, tt.arguments...)

			if code != 0 || stdout != "tunnel-manager v"+version+"\n" {
				t.Errorf("%q ended with %d and wrote %q, want the version; the error output:\n%s",
					tt.arguments, code, stdout, stderr)
			}
		})
	}
}
