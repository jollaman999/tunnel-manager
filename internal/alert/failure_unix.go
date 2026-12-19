//go:build !windows

package alert

import "syscall"

// The errnos FailureOf sorts a failure of the network by. They are the ones
// the system call fails with, which errors.Is finds inside what net hands over.
var (
	errConnectionRefused  error = syscall.ECONNREFUSED
	errHostUnreachable    error = syscall.EHOSTUNREACH
	errNetworkUnreachable error = syscall.ENETUNREACH
	errTimedOut           error = syscall.ETIMEDOUT
)
