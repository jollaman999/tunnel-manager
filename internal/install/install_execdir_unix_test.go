//go:build linux || darwin

package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstallRefusesAnExecutableDirAnotherUserOwnsBeforeAnythingIsStopped
// installs into a directory of the test, which the user running the tests owns
// and root does not, over a service that is registered at the same paths and
// running. That is the directory an Intel Mac with Homebrew has at
// /usr/local/bin.
//
// What is held is when the refusal comes: before the service is stopped, the
// executable copied or anything registered. The judgement itself is
// TestCheckExecutableDirs'.
//
// allowPrivilege is not used, because it turns the check this is about off;
// only the privilege is let through.
func TestInstallRefusesAnExecutableDirAnotherUserOwnsBeforeAnythingIsStopped(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("this runs as root, and the directories a test makes are root's own")
	}

	was := privileged
	privileged = func() bool { return true }

	wasCancel := cancelRemovalAtReboot
	cancelRemovalAtReboot = nil

	t.Cleanup(func() {
		privileged = was
		cancelRemovalAtReboot = wasCancel
	})

	plan := planIn(t)
	source := writeFile(t, filepath.Join(t.TempDir(), "downloaded"), "the new build")

	registered := Installed{
		ExecutablePath: plan.ExecutablePath,
		DatabaseFile:   plan.DatabaseFile,
		DefinitionPath: "/lib/systemd/system/tunnel-manager.service",
	}
	svc := &fakeService{current: registered, afterRegister: registered}

	_, err := install(svc, plan, source, "the release", &strings.Builder{})
	if err == nil {
		t.Fatalf("the install went ahead into %s, which uid %d owns, and the backend was used as %v",
			filepath.Dir(plan.ExecutablePath), os.Getuid(), svc.calls)
	}

	for _, call := range svc.calls {
		if call == "stop" || call == "register" || call == "start" {
			t.Errorf("the backend was used as %v before the directory was refused", svc.calls)

			break
		}
	}

	if _, statErr := os.Stat(plan.ExecutablePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("the executable was copied to %s before the directory was refused: %v",
			plan.ExecutablePath, statErr)
	}

	if _, statErr := os.Stat(plan.DataDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("the data directory %s was made before the directory was refused: %v", plan.DataDir, statErr)
	}

	if !strings.Contains(err.Error(), fmt.Sprintf("owned by uid %d", os.Getuid())) {
		t.Errorf("the refusal %q does not say the directory is owned by uid %d", err, os.Getuid())
	}

	t.Logf("refused as it should: %v", err)
}
