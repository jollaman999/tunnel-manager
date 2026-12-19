package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
)

// ErrInstallRunning reports that another install of the same installation is
// running. Two at once would each download a release, each stop the service and
// each copy an executable over the other's, and the service manager would be
// told to start a service while the other install had it stopped.
var ErrInstallRunning = errors.New("another install of this installation is running")

// installLockFileName is the file an install holds in the data directory for
// as long as it runs. The data directory is what an installation is, since -db
// names it, so two installs of one installation meet there whoever started
// them: a press on the Update screen, the loop that installs on its own, or an
// operator typing -install.
const installLockFileName = "install.lock"

// installLockMode is what the lock is created with. It holds a process id and
// nothing else, but it sits in a directory closed to everybody but the account
// the service runs as, and it is made the way the rest of that directory is.
const installLockMode fs.FileMode = 0o600

// installLockWriteGrace is how long a lock that names no process is taken to
// be one that is still being written. The file is created first and the
// process id written into it after, so for a moment it is there and empty, and
// an install that read it then as left behind would take a lock that another
// one is holding. A lock that still names nothing after this long was left by
// an install that ended between the two steps.
const installLockWriteGrace = time.Minute

// InstallLockFile is where an install of the installation whose data directory
// is dataDir holds its lock.
func InstallLockFile(dataDir string) string {
	return filepath.Join(dataDir, installLockFileName)
}

// LockInstall takes the lock an install holds for as long as it runs, and
// hands back what lets go of it. It fails with ErrInstallRunning where another
// install holds it.
//
// The lock is a file that the install holds a lock of the operating system on,
// flock on Unix and LockFileEx on Windows. Of two installs that ask for it at
// once the system hands it to one, and it takes it back from a process that
// ends, so a lock that an install that was killed, or a machine that lost power
// during one, left behind is free to the next install without anybody removing
// the file by hand. Taking one over is taking the lock of the system on the file
// that is there, which no other install can do at the same time.
//
// The file carries the process id of the install that holds it as well. It is
// what InstallRunning reads and what a refusal names, and it is all an install
// from before the lock of the system goes by. So a file whose process is
// running is refused even where nobody holds the lock of the system on it,
// since an install from before held its lock without one. A process id the
// system has handed to another process since reads as an install still
// running, which is a refusal that names the file and the id so that it can be
// removed by hand.
//
// The data directory is made here if it is not there yet, because the lock
// has to be taken before the release is downloaded, and on a first install
// nothing has made the directory by then. An install that is refused, by this
// lock or by anything after it, says that it touched nothing, so what was made
// for the lock is taken away again unless the install went through: the
// release is told so with installed. Only what this call made and what is
// empty is removed, so a directory that was there before, the installation
// being upgraded, stays, and so does one the service has started writing to.
func LockInstall(dataDir string) (func(installed bool), error) {
	made := missingDirs(dataDir)

	err := crypto.MkdirAllPrivate(dataDir, dataDirMode)
	if err != nil {
		removeEmptyDirs(made)

		return nil, fmt.Errorf("failed to make the data directory %s: %w", dataDir, err)
	}

	path := InstallLockFile(dataDir)

	file, err := takeInstallLock(path)
	if err != nil {
		removeEmptyDirs(made)

		return nil, err
	}

	return func(installed bool) {
		releaseInstallLock(file, path)

		if !installed {
			removeEmptyDirs(made)
		}
	}, nil
}

// InstallHold is the lock of an installation held by an uninstall rather than
// by an install. HoldInstalls says why.
type InstallHold struct {
	file *os.File
	path string
	once sync.Once
}

// HoldInstalls takes the lock an install takes (LockInstall) for an uninstall,
// the one on the Settings screen or an -uninstall typed at a terminal, and
// fails with ErrInstallRunning where an install or another uninstall holds it. Every install of the installation is refused from then on, an
// -install typed at a terminal among them, since the lock is the first thing
// an install takes and what it is refused by. An install let through beside
// the uninstall downloads a release while the files are removed and then makes
// the data directory again, registers the service and starts it, which is an
// installation with no account in it.
//
// Looking at the lock and going on after (InstallRunning) leaves the gap
// between the two to an install, and the uninstall is seconds long after the
// look, so the lock is taken instead: of the two that ask for it, the system
// hands it to one.
//
// The data directory is not made here, and a directory that is not there is
// a failure that says so (fs.ErrNotExist). Making it would leave a directory
// behind for an uninstall that removes what is in it.
//
// The lock goes with the process, however the process ends, so an uninstall
// that never reaches its end holds nothing once its process has gone.
// BeforeRemovingDataDir and Release say when it goes before that.
func HoldInstalls(dataDir string) (*InstallHold, error) {
	path := InstallLockFile(dataDir)

	file, err := takeInstallLock(path)
	if err != nil {
		return nil, err
	}

	return &InstallHold{file: file, path: path}, nil
}

// BeforeRemovingDataDir is called right before the uninstall removes the data
// directory the lock is in: the uninstall on the Settings screen right before
// it takes the service off the system, and -uninstall -purge right before the
// purge. Where an
// open lock keeps its file, which is Windows, the hold is let go of here, or
// the data directory would be left to the next restart of the system for the
// lock alone. Elsewhere the lock goes with the directory and is held on until
// Release. On the Settings screen the steps left after it are taking the
// registration out and removing the executable, a moment against the download
// an install starts with; for -purge only the purge itself is left.
func (h *InstallHold) BeforeRemovingDataDir() {
	if openLockKeepsFile {
		h.Release()
	}
}

// Release lets go of the hold. It is called once the process that holds it
// has stopped everything it was going to stop, and a second call does
// nothing. The file is removed only where it is still the one held: a data
// directory the uninstall removed takes the file with it, and one an install
// has made since holds a lock of that install's.
func (h *InstallHold) Release() {
	h.once.Do(func() {
		releaseInstallLock(h.file, h.path)
	})
}

// installLockAttempts is how many times an install opens the lock again
// because the file it locked was removed or replaced before it held it. Each
// time is another install that let the lock go in between, so a few are plenty.
const installLockAttempts = 3

// installLockMadeWait is how long an install that made the lock file waits for
// the lock of the system on it. Another install that opened the file in the
// moment between the two holds it only for as long as it takes to read it, and
// it finds the file empty and young and lets it go refused, so the wait is a
// moment and the limit is never reached unless something else holds the file.
const installLockMadeWait = 5 * time.Second

// takeInstallLock takes the lock at path, taking over one that was left
// behind, and answers the file it holds the lock of the system on.
func takeInstallLock(path string) (*os.File, error) {
	for range installLockAttempts {
		file, made, err := openInstallLock(path)
		if err != nil {
			return nil, err
		}

		if file == nil {
			continue
		}

		locked, err := lockInstallFile(file, made)
		if err != nil {
			_ = file.Close()

			return nil, fmt.Errorf("failed to lock %s: %w", path, err)
		}

		if !locked {
			_ = file.Close()

			return nil, installLockRefusal(path)
		}

		// An install that let the lock go removed the file before it let the
		// lock of the system go, so the file this holds may be one that is no
		// longer at path. Holding that is holding nothing.
		if !installLockStillAt(file, path) {
			unlockInstallFile(file)

			continue
		}

		if !made {
			_, held := installLockHolder(path, time.Now())
			if held {
				unlockInstallFile(file)

				return nil, installLockRefusal(path)
			}
		}

		err = recordInstallLockHolder(file)
		if err != nil {
			releaseInstallLock(file, path)

			return nil, fmt.Errorf("failed to write the install lock %s: %w", path, err)
		}

		return file, nil
	}

	return nil, fmt.Errorf("%w: %s was taken by another install", ErrInstallRunning, path)
}

// openInstallLock opens the lock, making it where it is not there, and says
// whether it made it. It answers no file and no error where the lock was there
// and is gone again before it could be opened, which is a lock let go in
// between and another try.
func openInstallLock(path string) (*os.File, bool, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, installLockMode)
	if err == nil {
		return file, true, nil
	}

	if !errors.Is(err, fs.ErrExist) {
		return nil, false, fmt.Errorf("failed to make the install lock %s: %w", path, err)
	}

	file, err = os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("failed to open the install lock %s: %w", path, err)
	}

	return file, false, nil
}

// lockInstallFile takes the lock of the system on file without waiting for
// it, and answers false where another process holds it. A file this made is
// waited on for up to installLockMadeWait (see there).
func lockInstallFile(file *os.File, made bool) (bool, error) {
	deadline := time.Now().Add(installLockMadeWait)

	for {
		locked, err := tryLockInstallFile(file)
		if err != nil || locked || !made || time.Now().After(deadline) {
			return locked, err
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// installLockStillAt says whether file is the file at path.
func installLockStillAt(file *os.File, path string) bool {
	held, err := file.Stat()
	if err != nil {
		return false
	}

	there, err := os.Stat(path)
	if err != nil {
		return false
	}

	return os.SameFile(held, there)
}

// recordInstallLockHolder puts this process in the lock, in place of whatever
// a lock left behind carried.
func recordInstallLockHolder(file *os.File) error {
	err := file.Truncate(0)
	if err != nil {
		return err
	}

	_, err = file.WriteAt([]byte(strconv.Itoa(os.Getpid())), 0)

	return err
}

// installLockRefusal is the refusal of an install that found the lock held,
// with what the lock says about who holds it.
func installLockRefusal(path string) error {
	holder, _ := installLockHolder(path, time.Now())
	if holder > 0 {
		return fmt.Errorf("%w: process %d holds %s. If no install or uninstall of this installation is "+
			"running, remove that file", ErrInstallRunning, holder, path)
	}

	return fmt.Errorf("%w: %s names no process yet, or holds something other than a process id. "+
		"If no install or uninstall is running, look at what is in it and remove it", ErrInstallRunning, path)
}

// missingDirs is dir and each of its parents that is not there, the deepest
// first, which is what making dir is going to make and the order they can be
// removed in.
func missingDirs(dir string) []string {
	var missing []string

	for current := filepath.Clean(dir); ; {
		_, err := os.Lstat(current)
		if !errors.Is(err, fs.ErrNotExist) {
			return missing
		}

		missing = append(missing, current)

		parent := filepath.Dir(current)
		if parent == current {
			return missing
		}

		current = parent
	}
}

// removeEmptyDirs removes the directories, the deepest first, and stops at the
// first that cannot go. os.Remove takes only an empty directory, so one that
// something has been put in since stays, and every one above it holds it and
// stays as well. Two installs that met here each made the directory as far as
// they know; the one that holds the lock has its lock in it, so the other one
// cannot take it away.
func removeEmptyDirs(dirs []string) {
	for _, dir := range dirs {
		if os.Remove(dir) != nil {
			return
		}
	}
}

// InstallRunning reports whether an install of the installation whose data
// directory is dataDir holds its lock now. It reads the lock the way
// LockInstall does, so a lock that was left behind is not an install running.
func InstallRunning(dataDir string) bool {
	_, held := installLockHolder(InstallLockFile(dataDir), time.Now())

	return held
}

// installLockHolder reads the process id out of the lock and says whether the
// lock is held: there is a lock, and its process is running, or it is empty
// and younger than installLockWriteGrace, or it holds something other than a
// process id.
func installLockHolder(path string, now time.Time) (int, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		// A lock that cannot be read is not one this can judge. Only a lock
		// that is not there is free; anything else is left to the creation,
		// which fails on it and says why.
		return 0, !errors.Is(err, fs.ErrNotExist)
	}

	text := strings.TrimSpace(string(content))
	if text == "" {
		info, err := os.Stat(path)
		if err != nil {
			return 0, !errors.Is(err, fs.ErrNotExist)
		}

		return 0, now.Sub(info.ModTime()) < installLockWriteGrace
	}

	// Anything but a process id is a file this did not write, and a lock taken
	// over is a file removed. It is held instead, so that what is in it stays
	// and the refusal names the file for somebody to look at.
	pid, err := strconv.Atoi(text)
	if err != nil || pid <= 0 {
		return 0, true
	}

	// A lock that names this process was not made by it, since this process
	// asks for the lock once. It was left by an earlier process that had the
	// same id, which in a container that starts its processes afresh every
	// time is the usual case rather than a rare one.
	if pid == os.Getpid() {
		return pid, false
	}

	return pid, processRunning(pid)
}
