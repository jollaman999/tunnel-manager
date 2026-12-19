package alert

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/textproto"
	"os"
)

// FailureKind is what sort of thing stopped an alert on its way, said without
// where it was going. The English of a failure names the address and the port
// a dial failed on, the name a certificate was not made for and whatever a
// server wrote after its status, and some of whoever is told that a post or a
// message did not go through are not to be told where it went.
type FailureKind string

// The kinds a failure is sorted into. FailureOther is every failure none of
// the others fits, and says nothing of it.
const (
	FailureRefused         FailureKind = "refused"
	FailureTimedOut        FailureKind = "timed_out"
	FailureNoRoute         FailureKind = "no_route"
	FailureNameNotResolved FailureKind = "name_not_resolved"
	FailureTLS             FailureKind = "tls"
	FailureStatus          FailureKind = "status"
	FailureReply           FailureKind = "reply"
	FailureOther           FailureKind = "other"
)

// Failure is a failure to send sorted into its kind. Status is the status the
// webhook answered with for FailureStatus, and the code of the reply of the
// mail server for FailureReply. Neither says where the server is: the number
// is one of a few the protocol defines, while the words after it are the
// server's own and are left out.
type Failure struct {
	Kind   FailureKind
	Status int
}

// statusError is an answer of the webhook outside 2xx.
type statusError struct {
	code   int
	status string
}

func (e *statusError) Error() string {
	return "the webhook answered " + e.status
}

// handshakeError is a failure of TLS with the mail server. crypto/tls gives a
// type of its own to only some of the ways a handshake fails, and the mail
// sender knows which step it was on, so it says so.
type handshakeError struct {
	err error
}

func (e *handshakeError) Error() string {
	return e.err.Error()
}

func (e *handshakeError) Unwrap() error {
	return e.err
}

// timedOutError is a message that failed because the time for it ran out,
// whatever the step it was on failed with.
type timedOutError struct {
	err error
}

func (e *timedOutError) Error() string {
	return e.err.Error()
}

func (e *timedOutError) Unwrap() []error {
	return []error{e.err, context.DeadlineExceeded}
}

// FailureOf sorts what Webhook or Mail failed with. It goes by the errno and
// the type the standard library hands over, never by the words, which differ
// from one platform to the next. A failure that ran out of time is that
// whatever step it was on, which is checked first.
func FailureOf(err error) Failure {
	var (
		status    *statusError
		reply     *textproto.Error
		dnsErr    *net.DNSError
		netErr    net.Error
		handshake *handshakeError
	)

	switch {
	case err == nil:
		return Failure{}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) ||
		isErrno(err, errTimedOut) || (errors.As(err, &netErr) && netErr.Timeout()):
		return Failure{Kind: FailureTimedOut}
	case errors.As(err, &status):
		return Failure{Kind: FailureStatus, Status: status.code}
	case errors.As(err, &reply):
		return Failure{Kind: FailureReply, Status: reply.Code}
	case errors.As(err, &dnsErr):
		return Failure{Kind: FailureNameNotResolved}
	case isErrno(err, errConnectionRefused):
		return Failure{Kind: FailureRefused}
	case isErrno(err, errHostUnreachable, errNetworkUnreachable):
		return Failure{Kind: FailureNoRoute}
	case errors.As(err, &handshake) || isTLSFailure(err):
		return Failure{Kind: FailureTLS}
	}

	return Failure{Kind: FailureOther}
}

// isTLSFailure is whether err is one of the failures of a handshake that
// crypto/tls and crypto/x509 give a type of their own: a certificate that did
// not verify, an alert the server sent, and an answer that was not TLS at all.
func isTLSFailure(err error) bool {
	var (
		verify    *tls.CertificateVerificationError
		alert     tls.AlertError
		record    tls.RecordHeaderError
		authority x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
	)

	return errors.As(err, &verify) || errors.As(err, &alert) || errors.As(err, &record) ||
		errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid)
}

// isErrno is whether err is one of the errnos.
func isErrno(err error, errnos ...error) bool {
	for _, errno := range errnos {
		if errors.Is(err, errno) {
			return true
		}
	}

	return false
}
