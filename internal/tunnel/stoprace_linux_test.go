// heldAfterStop on Linux looks among the descriptors listed under /dev/fd,
// which lists every open descriptor on Linux and is not relied on to do so
// elsewhere.

package tunnel

import (
	"os"
	"strconv"
	"syscall"
	"testing"
)

// heldAfterStop reports whether this process still listens on port, which in
// stopRace is only ever what was stopped: nothing else the test runs listens
// there.
//
// It asks which process holds the port rather than whether the port can be
// opened again. A port that was free when it was picked is just as free for
// every other process on the machine, and a listener another test binary opens
// on it for a few milliseconds in between makes the port look held although
// what was stopped let it go, or never opened it. Run alongside a process that
// kept short-lived listeners on ports picked the same way, the question asked
// the other way counted a few of every two thousand runs as held, and none of
// them was a listener of this process.
func heldAfterStop(t *testing.T, port int) bool {
	t.Helper()

	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatalf("failed to list the descriptors of this process: %v", err)
	}

	for _, entry := range entries {
		fd, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		if listensOn(fd, port) {
			return true
		}
	}

	return false
}

// listensOn is whether fd is a listening socket bound to port, in either
// family. A descriptor closed since the directory was read answers neither
// call and is not counted.
func listensOn(fd, port int) bool {
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		return false
	}

	switch addr := sa.(type) {
	case *syscall.SockaddrInet4:
		if addr.Port != port {
			return false
		}
	case *syscall.SockaddrInet6:
		if addr.Port != port {
			return false
		}
	default:
		return false
	}

	listening, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)

	return err == nil && listening == 1
}
