//go:build !linux

package tunnel

import (
	"testing"
	"time"
)

// heldAfterStop reports whether port is still held a moment after what was
// stopped returned from Stop. There is no list of the descriptors of this
// process to look the listener up in here, so it is told apart from a listener
// of another process by how long it lasts.
func heldAfterStop(t *testing.T, port int) bool {
	t.Helper()

	if portIsFree(port) {
		return false
	}

	// The attempt that kept the port closes it a moment after Stop
	// returned. A port that is still held well after that is held by a
	// listener of something else, which opened it in between the port being
	// picked and being taken back, and says nothing about Stop.
	time.Sleep(100 * time.Millisecond)

	return portIsFree(port)
}
