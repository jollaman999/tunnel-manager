package tunnel

import (
	"errors"
	"net"
	"syscall"
)

// PortHeldBeside is the refusal a listen on address would have met had another
// program held its port on an address that overlaps it, and nil where none
// does.
//
// net sets SO_REUSEADDR on every listener, so that a port can be opened again
// while connections of the last one are in TIME_WAIT. On macOS that also lets a
// wildcard bind over a program that holds the port on 127.0.0.1, or on 0.0.0.0
// where the wildcard is the one of both families, and 127.0.0.1 bind over one
// that holds the wildcard. Part of the clients then keep reaching the other
// program while this one reports that it serves the port. The very same address
// is refused all the same, so each address that overlaps is opened and closed
// again to ask.
//
// Only a port in use is an answer. Any other refusal, a family this machine
// does not carry or a port below 1024 among them, is left to the listen itself.
func PortHeldBeside(network string, address *net.TCPAddr) error {
	if address.Port == 0 {
		return nil
	}

	for _, beside := range addressesBeside(network, address) {
		family := "tcp6"
		if beside.IP.To4() != nil {
			family = "tcp4"
		}

		listener, err := net.ListenTCP(family, beside)
		if err == nil {
			_ = listener.Close()

			continue
		}

		if errors.Is(err, syscall.EADDRINUSE) {
			return err
		}
	}

	return nil
}

// addressesBeside is what overlaps address on network: the wildcard of its
// family for one address, and for the wildcard every address of this machine,
// with the wildcard of each family where the network covers both.
func addressesBeside(network string, address *net.TCPAddr) []*net.TCPAddr {
	at := func(ip net.IP) *net.TCPAddr {
		return &net.TCPAddr{IP: ip, Port: address.Port}
	}

	if len(address.IP) > 0 && !address.IP.IsUnspecified() {
		if address.IP.To4() != nil {
			return []*net.TCPAddr{at(net.IPv4zero)}
		}

		return []*net.TCPAddr{at(net.IPv6unspecified)}
	}

	var beside []*net.TCPAddr

	if network == "tcp" {
		beside = append(beside, at(net.IPv4zero), at(net.IPv6unspecified))
	}

	// A machine whose addresses cannot be read is still asked for its
	// wildcards above.
	addresses, _ := net.InterfaceAddrs()

	for _, a := range addresses {
		held, ok := a.(*net.IPNet)
		// A link-local IPv6 address needs its interface to be bound, which is
		// not in this list.
		if !ok || held.IP.IsLinkLocalUnicast() && held.IP.To4() == nil {
			continue
		}

		v4 := held.IP.To4() != nil
		if network == "tcp4" && !v4 || network == "tcp6" && v4 {
			continue
		}

		beside = append(beside, at(held.IP))
	}

	return beside
}
