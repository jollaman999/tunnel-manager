//go:build !darwin

package tunnel

import "net"

// emptySendQueue does nothing here: a reset reaches the peer whatever is left in
// the send queue.
func emptySendQueue(_ net.Conn) {}
