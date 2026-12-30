//go:build !windows && !darwin

package tunnel

import "net"

// PortHeldBeside answers nothing here: the bind itself is refused where another
// program holds the port on an address that overlaps.
func PortHeldBeside(network string, address *net.TCPAddr) error {
	return nil
}
