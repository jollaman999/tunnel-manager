package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestTheUninstallHoldRefusesEveryInstallUntilItIsLetGo is the uninstall on
// the Settings screen holding the lock while an install asks for it, the way
// an -install typed at a terminal asks for it first of all.
func TestTheUninstallHoldRefusesEveryInstallUntilItIsLetGo(t *testing.T) {
	dir := t.TempDir()

	hold, err := HoldInstalls(dir)
	if err != nil {
		t.Fatalf("the uninstall could not take the lock no install holds: %v", err)
	}

	unlock, err := LockInstall(dir)
	if err == nil {
		unlock(true)
		hold.Release()
		t.Fatal("an install took the lock the uninstall holds")
	}

	if !errors.Is(err, ErrInstallRunning) {
		t.Fatalf("the install behind the uninstall failed with %v, want %v", err, ErrInstallRunning)
	}

	hold.Release()

	_, err = os.Stat(InstallLockFile(dir))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the lock the uninstall let go of is still there (%v)", err)
	}

	unlock, err = LockInstall(dir)
	if err != nil {
		t.Fatalf("an install was refused the lock the uninstall let go of: %v", err)
	}

	hold.Release()

	_, err = os.Stat(InstallLockFile(dir))
	if err != nil {
		t.Fatalf("a second release of the uninstall took the lock of the install after it: %v", err)
	}

	unlock(true)
}

// TestTheUninstallHoldIsRefusedWhileAnInstallRuns is an install that holds the
// lock in another process, which the uninstall is refused by.
func TestTheUninstallHoldIsRefusedWhileAnInstallRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")

	release := holdInstallLockElsewhere(t, dir)

	hold, err := HoldInstalls(dir)
	if err == nil {
		hold.Release()
		t.Fatal("the uninstall took the lock an install holds")
	}

	if !errors.Is(err, ErrInstallRunning) {
		t.Fatalf("the uninstall beside an install failed with %v, want %v", err, ErrInstallRunning)
	}

	release()

	hold, err = HoldInstalls(dir)
	if err != nil {
		t.Fatalf("the uninstall was refused the lock once the install had ended: %v", err)
	}

	hold.Release()
}

// TestTheUninstallHoldMakesNoDataDirectory is an uninstall whose data
// directory is not there. It is refused by the failure to take the lock and
// leaves no directory behind.
func TestTheUninstallHoldMakesNoDataDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")

	hold, err := HoldInstalls(dir)
	if err == nil {
		hold.Release()
		t.Fatal("the uninstall took a lock in a data directory that is not there")
	}

	_, statErr := os.Stat(dir)
	if !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the uninstall left %s behind (%v)", dir, statErr)
	}
}

// TestTheUninstallHoldGoesBeforeTheDataDirectoryOnlyWhereItKeepsIt is the step
// right before the service is taken off the system. Where an open lock keeps
// its file the hold is let go of there, so that the data directory goes with
// the rest; elsewhere it holds on until the process ends.
func TestTheUninstallHoldGoesBeforeTheDataDirectoryOnlyWhereItKeepsIt(t *testing.T) {
	dir := t.TempDir()

	hold, err := HoldInstalls(dir)
	if err != nil {
		t.Fatalf("the uninstall could not take the lock no install holds: %v", err)
	}

	defer hold.Release()

	hold.BeforeRemovingDataDir()

	unlock, err := LockInstall(dir)
	if err == nil {
		unlock(true)
	}

	if refused := err != nil; refused == openLockKeepsFile {
		t.Fatalf("an install after the step before the data directory goes was refused %v, want %v",
			refused, !openLockKeepsFile)
	}
}

// TestTheUninstallHoldLeavesTheLockOfAnInstallAfterTheDataDirectory is the
// uninstall that removed the data directory, lock and all, and an install that
// made the directory and its own lock again before the uninstall let go. What
// the uninstall lets go of is the file it held, not the one at the path now.
func TestTheUninstallHoldLeavesTheLockOfAnInstallAfterTheDataDirectory(t *testing.T) {
	if openLockKeepsFile {
		t.Skip("the hold is let go of before the data directory is removed where an open lock keeps its file")
	}

	dir := filepath.Join(t.TempDir(), "data")

	err := os.Mkdir(dir, 0o700)
	if err != nil {
		t.Fatalf("failed to make the data directory: %v", err)
	}

	hold, err := HoldInstalls(dir)
	if err != nil {
		t.Fatalf("the uninstall could not take the lock no install holds: %v", err)
	}

	err = os.RemoveAll(dir)
	if err != nil {
		t.Fatalf("failed to remove the data directory under the hold: %v", err)
	}

	unlock, err := LockInstall(dir)
	if err != nil {
		hold.Release()
		t.Fatalf("an install was refused once the data directory had gone: %v", err)
	}

	defer unlock(true)

	hold.Release()

	_, err = os.Stat(InstallLockFile(dir))
	if err != nil {
		t.Fatalf("the uninstall letting go removed the lock of the install after it: %v", err)
	}

	again, err := LockInstall(dir)
	if err == nil {
		again(true)
		t.Fatal("a second install took the lock the first one holds once the uninstall let go")
	}
}
