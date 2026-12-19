//go:build windows

package install

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// stillActive is the exit code GetExitCodeProcess reports for a process that
// has not exited (STILL_ACTIVE, which x/sys/windows does not name).
const stillActive = 259

// processRunning says whether a process with this id is running.
//
// Opening it is not enough on its own. A process that has exited stays
// openable for as long as anything holds a handle to it, so the exit code is
// read as well. A process this account may not open is still a process that is
// there.
func processRunning(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}

	defer func() {
		_ = windows.CloseHandle(handle)
	}()

	var code uint32

	err = windows.GetExitCodeProcess(handle, &code)
	if err != nil {
		return true
	}

	return code == stillActive
}

// openLockKeepsFile says whether a lock that is held keeps its file from being
// removed. Windows does not remove a file that is open, and os.OpenFile does
// not open one that lets it.
const openLockKeepsFile = true

// installLockRegionHigh is the upper half of the offset of the byte LockFileEx
// locks in the lock file. A locked range cannot be read by another process, so
// it is put far past the process id the file carries, where Windows lets a
// lock sit beyond the end of a file, and the id stays readable.
const installLockRegionHigh = 0x40000000

// tryLockInstallFile takes an exclusive LockFileEx lock on file without
// waiting, and answers false where another handle holds it. The lock goes with
// the handle, so the system lets it go when the process that holds it ends,
// however it ends.
func tryLockInstallFile(file *os.File) (bool, error) {
	overlapped := windows.Overlapped{OffsetHigh: installLockRegionHigh}

	err := windows.LockFileEx(windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlapped)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}

	return err == nil, err
}

// unlockInstallFile lets go of a lock this did not keep. The lock is let go of
// before the handle is closed, since Windows lets go of the locks of a closed
// handle only some time after.
func unlockInstallFile(file *os.File) {
	overlapped := windows.Overlapped{OffsetHigh: installLockRegionHigh}

	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &overlapped)
	_ = file.Close()
}

// releaseInstallLock lets go of the lock an install held and removes the file.
// Windows does not remove a file that is open, this handle included, so the
// handle goes first. A file that another install has open in that moment
// stays where it is: that install may hold it now, and one that does not names
// this process, which is a lock left behind once this process has ended.
func releaseInstallLock(file *os.File, path string) {
	unlockInstallFile(file)

	_ = os.Remove(path)
}
