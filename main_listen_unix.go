//go:build !windows

package main

import (
	"errors"
	"net"
	"syscall"

	"github.com/jollaman999/tunnel-manager/internal/tunnel"
)

// listenAPIPort opens one address for the API. On Linux a socket that holds
// the port on any address already makes the bind fail. macOS binds over one that
// holds it on another address, so there it is asked for first.
func listenAPIPort(address string) (net.Listener, error) {
	resolved, err := net.ResolveTCPAddr("tcp", address)
	if err != nil {
		return nil, err
	}

	err = tunnel.PortHeldBeside("tcp", resolved)
	if err != nil {
		return nil, err
	}

	return net.Listen("tcp", address)
}

// portUnavailable says whether a listen failed because another socket holds the
// address, so that another port may be tried. EACCES is left out: here it means
// a port below 1024 without the privilege for it, which is a setting to fix.
func portUnavailable(err error) bool {
	return portUnavailableReason(err) != ""
}

// portUnavailableReason is why portUnavailable reads the failure as a port to
// move away from, or empty when it does not. Here the only reason is a port
// another socket holds.
func portUnavailableReason(err error) string {
	if errors.Is(err, syscall.EADDRINUSE) {
		return apiPortInUse
	}

	return ""
}
