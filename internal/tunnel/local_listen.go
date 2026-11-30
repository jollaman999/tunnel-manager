package tunnel

import (
	"errors"
	"net"
	"syscall"
)

// openEachAddress opens the local port on both addresses of the pair, each
// with the network of its own family, and reports which of them it did.
//
// One of them opening is enough only where the other did not open because its
// family is not on this machine: a machine without IPv6 leaves ::1 and [::]
// unbindable, and the IPv4 half stands alone. Any other reason the second did
// not open, a program that already holds the port on that address among them,
// fails the pair as a whole: a half opened over a held port would carry the
// clients of the half that is held to the forward's target, which is the one
// that connects to the address this server could not take. Neither opening is
// the error as well, which names both refusals.
func openEachAddress(pair localPair, listen func(network string, address *net.TCPAddr) (net.Listener, error)) (*openForwards, error) {
	listenerV4, errV4 := listen("tcp4", pair.v4)
	listenerV6, errV6 := listen("tcp6", pair.v6)

	switch {
	case errV4 != nil && errV6 != nil:
		return nil, localBindRefused(pair.v4.String(), pair.v6.String(), errV4, errV6)
	case errV6 != nil:
		if !familyUnavailable(errV6) {
			_ = listenerV4.Close()

			return nil, localBindV6Refused(pair.v6.String(), errV6)
		}

		return &openForwards{v4: listenerV4, reach: openReachV4, refused: errV6}, nil
	case errV4 != nil:
		if !familyUnavailable(errV4) {
			_ = listenerV6.Close()

			return nil, localBindV4Refused(pair.v4.String(), errV4)
		}

		return &openForwards{v6: listenerV6, reach: openReachV6, refused: errV4}, nil
	}

	return &openForwards{v4: listenerV4, v6: listenerV6, reach: openReachBoth}, nil
}

// familyUnavailable is whether err is the refusal a machine gives for an
// address family it does not carry: EADDRNOTAVAIL where the address cannot be
// assigned, which is ::1 or [::] on a machine without IPv6, and EAFNOSUPPORT
// where a socket of the family cannot be made at all. Those are the only
// refusals openEachAddress opens the port on the other family alone over. The
// values are the Winsock ones as well on Windows, where x/sys maps WSAEADDRNOTAVAIL
// and WSAEAFNOSUPPORT onto them.
func familyUnavailable(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT)
}
