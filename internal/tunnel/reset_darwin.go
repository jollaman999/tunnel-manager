package tunnel

import (
	"net"
	"syscall"
	"time"
)

const (
	// soNWrite is SO_NWRITE of sys/socket.h, which syscall does not name: how
	// many bytes of the send queue the peer has not taken yet.
	soNWrite = 0x1024
	// resetWait is how long emptySendQueue waits. A peer of this machine that
	// reads empties the queue within milliseconds, and one that does not read
	// for this long is not waited for.
	resetWait = time.Second
)

// emptySendQueue waits until conn has nothing left to send, before it is closed
// with a reset.
//
// macOS 26 loses the reset of a connection closed with bytes still in its send
// queue: about four in ten were lost on the loopback, and none once the queue
// was empty. The peer then waits on a connection that is gone, without an error
// or an end. macOS 15 and Linux lose none.
func emptySendQueue(conn net.Conn) {
	under, ok := conn.(syscall.Conn)
	if !ok {
		return
	}

	raw, err := under.SyscallConn()
	if err != nil {
		return
	}

	// A copy that still writes to conn would keep the queue from emptying.
	_ = conn.SetWriteDeadline(time.Now())

	for deadline := time.Now().Add(resetWait); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		var (
			queued int
			optErr error
		)

		err := raw.Control(func(fd uintptr) {
			queued, optErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, soNWrite)
		})
		if err != nil || optErr != nil || queued == 0 {
			return
		}
	}
}
