//go:build !windows

package tunnel

import "syscall"

// The errnos failureOf names a failure of the network by. They are the ones
// the system call fails with, which errors.Is finds inside what net hands over.
var (
	errConnectionRefused  error = syscall.ECONNREFUSED
	errHostUnreachable    error = syscall.EHOSTUNREACH
	errNetworkUnreachable error = syscall.ENETUNREACH
	errTimedOut           error = syscall.ETIMEDOUT
	errAddressInUse       error = syscall.EADDRINUSE
	errAddressNotHere     error = syscall.EADDRNOTAVAIL
	errFamilyNotHere      error = syscall.EAFNOSUPPORT
)
