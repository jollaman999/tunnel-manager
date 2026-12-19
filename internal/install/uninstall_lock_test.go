package install

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// TestUninstallIsRefusedWhileAnInstallHoldsTheLock is an -uninstall typed at a
// terminal while an -install of the same installation runs in another process
// and holds the lock in the data directory. Let through, the uninstall stops
// the service and removes the executable and the registration while the
// install downloads, and the install then puts them all back. It is refused
// instead, and touches nothing.
func TestUninstallIsRefusedWhileAnInstallHoldsTheLock(t *testing.T) {
	allowPrivilege(t)

	registered, plan := installedIn(t)
	svc := &fakeService{current: registered}

	release := holdInstallLockElsewhere(t, plan.DataDir)
	defer release()

	var out strings.Builder

	_, err := uninstall(svc, Removal{AssumeYes: true}, nil, &out)
	if !errors.Is(err, ErrInstallRunning) {
		t.Fatalf("the uninstall beside an install answered %v, want %v; the console:\n%s",
			err, ErrInstallRunning, out.String())
	}

	if strings.Join(svc.calls, ",") != "current" {
		t.Errorf("the uninstall refused beside an install used the backend as %v, want the read alone", svc.calls)
	}

	_, statErr := os.Stat(plan.ExecutablePath)
	if statErr != nil {
		t.Errorf("the uninstall refused beside an install removed the executable: %v", statErr)
	}
}

// TestUninstallHoldsTheLockUntilItEnds is the uninstall that went through. An
// install asked for while it ran would have been refused, and once it has
// ended it leaves no lock behind in the data directory it kept.
func TestUninstallHoldsTheLockUntilItEnds(t *testing.T) {
	allowPrivilege(t)

	registered, plan := installedIn(t)

	var heldDuring error

	svc := &fakeService{current: registered}
	svc.onStop = func() {
		unlock, err := LockInstall(plan.DataDir)
		if err == nil {
			unlock(true)
		}

		heldDuring = err
	}

	var out strings.Builder

	_, err := uninstall(svc, Removal{AssumeYes: true}, nil, &out)
	if err != nil {
		t.Fatalf("the uninstall failed: %v; the console:\n%s", err, out.String())
	}

	if !errors.Is(heldDuring, ErrInstallRunning) {
		t.Errorf("an install asked for while the uninstall stopped the service answered %v, want %v",
			heldDuring, ErrInstallRunning)
	}

	_, err = os.Stat(InstallLockFile(plan.DataDir))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the uninstall left its lock in the data directory it kept (%v)", err)
	}
}

// TestUninstallGoesOnWhereTheLockCannotBeTaken is a lock that cannot be taken
// for a reason other than an install holding it: here a directory stands
// where the file goes. An install is refused by it all the same, so the
// uninstall goes on and says on the console why it holds no lock, rather than
// refusing over an install that is not running.
func TestUninstallGoesOnWhereTheLockCannotBeTaken(t *testing.T) {
	allowPrivilege(t)

	registered, plan := installedIn(t)
	svc := &fakeService{current: registered}

	err := os.Mkdir(InstallLockFile(plan.DataDir), 0o700)
	if err != nil {
		t.Fatalf("failed to put a directory where the lock goes: %v", err)
	}

	var out strings.Builder

	_, err = uninstall(svc, Removal{AssumeYes: true}, nil, &out)
	if err != nil {
		t.Fatalf("the uninstall was refused over a lock no install holds: %v; the console:\n%s", err, out.String())
	}

	if !strings.Contains(svc.calls[len(svc.calls)-1], "unregister") {
		t.Errorf("the uninstall used the backend as %v, want it to end with the registration taken out", svc.calls)
	}

	if !strings.Contains(out.String(), "the lock of the installation could not be taken") {
		t.Errorf("the console does not say the lock could not be taken:\n%s", out.String())
	}
}
