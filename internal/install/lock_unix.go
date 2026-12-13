//go:build !windows

package install

import (
	"errors"
	"os"
	"syscall"
)

// processRunning says whether a process with this id is running.
//
// Signal 0 is checked for and not sent. A process that runs as another account
// refuses it with EPERM, which is still a process that is there.
func processRunning(pid int) bool {
	err := syscall.Kill(pid, 0)

	return err == nil || errors.Is(err, syscall.EPERM)
}

// tryLockInstallFile takes an exclusive flock on file without waiting, and
// answers false where another open of the file holds one. The flock goes with
// the open file, so the system lets it go when the process that holds it ends,
// however it ends.
func tryLockInstallFile(file *os.File) (bool, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return false, err
	}

	var lockErr error

	err = conn.Control(func(fd uintptr) {
		for {
			lockErr = syscall.Flock(int(fd), syscall.LOCK_EX|syscall.LOCK_NB)
			if !errors.Is(lockErr, syscall.EINTR) {
				return
			}
		}
	})
	if err != nil {
		return false, err
	}

	if errors.Is(lockErr, syscall.EWOULDBLOCK) {
		return false, nil
	}

	return lockErr == nil, lockErr
}

// unlockInstallFile lets go of a lock this did not keep. Closing the file is
// what lets the flock go.
func unlockInstallFile(file *os.File) {
	_ = file.Close()
}

// releaseInstallLock lets go of the lock an install held. The file is removed
// while the flock is still held, so that an install that opened it meanwhile
// and gets the flock after finds it is no longer at path and opens it again,
// rather than holding a file that nobody else can find.
func releaseInstallLock(file *os.File, path string) {
	_ = os.Remove(path)
	_ = file.Close()
}
