//go:build windows

package tunnel

import "golang.org/x/sys/windows"

// The errnos failureOf names a failure of the network by, as Winsock reports
// them. The syscall package of Windows names ECONNREFUSED and the rest with
// values of its own invention that no socket call returns, so errors.Is
// against those would never match.
var (
	errConnectionRefused  error = windows.WSAECONNREFUSED
	errHostUnreachable    error = windows.WSAEHOSTUNREACH
	errNetworkUnreachable error = windows.WSAENETUNREACH
	errTimedOut           error = windows.WSAETIMEDOUT
	errAddressInUse       error = windows.WSAEADDRINUSE
	errAddressNotHere     error = windows.WSAEADDRNOTAVAIL
	errFamilyNotHere      error = windows.WSAEAFNOSUPPORT
)
