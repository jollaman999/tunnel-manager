package tunnel

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"

	"golang.org/x/crypto/ssh"
)

// The codes a failure of a tunnel, a local forward or a SOCKS5 proxy is named
// by beside the English of LastError, as models.Tunnel.LastErrorCode, the
// LastErrorCode of LocalForwardState and SocksState carry them. A screen says
// the failure in its own language from the code and the values that come with
// it, and the English stays what a log, a mail and a script read.
//
// Each code stands for one sentence, and the sentence written with the values
// of the failure is LastError, word for word. That is what lets a screen in
// English say exactly what it said before the codes existed, and it is what
// FailureCodes is held to by the tests.
//
// The first group is the sentences this program writes. The second is the
// failures of the network and of the SSH library that come up often enough to
// be worth a sentence of their own; their English is the library's, handed
// over whole as the value detail, so what is put in another language is the
// kind of failure and the English stays beside it for whoever needs the rest.
// Every other failure carries no code and is shown as its English.
const (
	FailureHostKeyMismatch            = "tunnel.error.host_key_mismatch"
	FailureHostKeyUnapproved          = "tunnel.error.host_key_unapproved"
	FailureHostKeyMismatchNotStored   = "tunnel.error.host_key_mismatch_not_stored"
	FailureHostKeyUnapprovedNotStored = "tunnel.error.host_key_unapproved_not_stored"
	FailureJump                       = "tunnel.error.jump_failed"
	FailureJumpRouteTooLong           = "tunnel.error.jump_route_too_long"
	FailureJumpNotRegistered          = "tunnel.error.jump_not_registered"
	FailureJumpIsSelf                 = "tunnel.error.jump_is_self"
	FailureJumpRepeated               = "tunnel.error.jump_repeated"
	FailureJumpDisabled               = "tunnel.error.jump_disabled"
	FailureHandshakeTimeout           = "tunnel.error.handshake_timeout"
	FailureRemoteBind                 = "tunnel.error.remote_bind_failed"
	FailureForwardDenied              = "tunnel.error.forward_denied"
	FailureLocalBind                  = "tunnel.error.local_bind_failed"
	FailureLocalBindV4                = "tunnel.error.local_bind_v4_failed"
	FailureLocalBindV6                = "tunnel.error.local_bind_v6_failed"
	FailureLocalBindScope             = "tunnel.error.local_bind_scope_failed"
	FailureV4AddressInUse             = "tunnel.error.v4_address_in_use"
	FailureV6AddressInUse             = "tunnel.error.v6_address_in_use"
	FailureAccept                     = "tunnel.error.accept_failed"

	FailureConnectionRefused    = "tunnel.error.connection_refused"
	FailureTimedOut             = "tunnel.error.timed_out"
	FailureNoRoute              = "tunnel.error.no_route"
	FailureNameNotResolved      = "tunnel.error.name_not_resolved"
	FailureAuth                 = "tunnel.error.auth_failed"
	FailureChannelProhibited    = "tunnel.error.channel_prohibited"
	FailureChannelConnectFailed = "tunnel.error.channel_connect_failed"
)

// FailureCodes is every code above. The API holds its own list of the
// sentences it names against this one, so that a code added here without a
// sentence there is a failing test rather than a screen that falls back to
// English without anybody noticing.
func FailureCodes() []string {
	return []string{
		FailureHostKeyMismatch,
		FailureHostKeyUnapproved,
		FailureHostKeyMismatchNotStored,
		FailureHostKeyUnapprovedNotStored,
		FailureJump,
		FailureJumpRouteTooLong,
		FailureJumpNotRegistered,
		FailureJumpIsSelf,
		FailureJumpRepeated,
		FailureJumpDisabled,
		FailureHandshakeTimeout,
		FailureRemoteBind,
		FailureForwardDenied,
		FailureLocalBind,
		FailureLocalBindV4,
		FailureLocalBindV6,
		FailureLocalBindScope,
		FailureV4AddressInUse,
		FailureV6AddressInUse,
		FailureAccept,
		FailureConnectionRefused,
		FailureTimedOut,
		FailureNoRoute,
		FailureNameNotResolved,
		FailureAuth,
		FailureChannelProhibited,
		FailureChannelConnectFailed,
	}
}

// failure is a failure this program writes the sentence of, carrying the code
// of that sentence and the values it is written with next to it. It reads as
// the sentence, so what is logged and what LastError holds are what they were.
// It unwraps to the error the sentence wraps, and to nothing where the
// sentence only quotes what it was caused by, so that errors.Is and errors.As
// answer about it what they answered about the plain error it stands for.
type failure struct {
	code     string
	values   map[string]string
	sentence string
	err      error
}

func (f *failure) Error() string {
	return f.sentence
}

func (f *failure) Unwrap() error {
	return f.err
}

// newFailure builds a failure whose sentence is format written with args.
func newFailure(code string, values map[string]string, cause error, format string, args ...any) *failure {
	return &failure{code: code, values: values, sentence: fmt.Sprintf(format, args...), err: cause}
}

// handshakeFailedPrefix is what x/crypto/ssh puts in front of every error the
// handshake ends with, the one the host key callback returned among them
// (ssh/client.go, NewClientConn).
//
// It is compared as text because the library wraps with fmt.Errorf and
// exports nothing to compare against. A library that rewords it leaves the
// host key refusals without a code, which is a screen that shows them in
// English, and the test of the host key codes runs a real handshake so that it
// is the test and not the screen that notices.
const handshakeFailedPrefix = "ssh: handshake failed: "

// failureOf is the code and the values of err, such that the English sentence
// of the code written with the values is err.Error(). Both are empty for a
// failure no sentence is kept for, which a screen shows as its English.
//
// A failure at a Host of the jump route names the step and carries the code of
// what the step failed with as error_code, with the values of that inner
// failure next to its own. A screen says the inner one first and puts it into
// the outer sentence, the way it says the name of a setting inside the reason
// a setting was refused.
func failureOf(err error) (string, map[string]string) {
	if err == nil {
		return "", nil
	}

	var jumpErr *JumpError
	if errors.As(err, &jumpErr) && jumpErr == err {
		return jumpFailureCode(jumpErr)
	}

	var refused *routeRefusal
	if errors.As(err, &refused) && refused == err {
		return refused.code, refused.values
	}

	var own *failure
	if errors.As(err, &own) && own == err {
		return own.code, own.values
	}

	if code, values := hostKeyFailureOf(err); code != "" {
		return code, values
	}

	return libraryFailureOf(err)
}

// jumpFailureCode is failureOf for a failure at a Host of the jump route.
func jumpFailureCode(jumpErr *JumpError) (string, map[string]string) {
	values := map[string]string{
		"seq":     strconv.Itoa(jumpErr.Seq),
		"host_id": strconv.FormatUint(uint64(jumpErr.HostID), 10),
		"address": jumpErr.Address,
		"error":   jumpErr.Err.Error(),
	}

	innerCode, innerValues := failureOf(jumpErr.Err)
	if innerCode == "" {
		return FailureJump, values
	}

	// A value of the inner failure under a name the outer sentence already
	// uses for something else would have one of the two sentences written
	// with the other's value, so the inner failure is then left as its
	// English rather than said wrongly.
	for name, value := range innerValues {
		if outer, taken := values[name]; taken && outer != value {
			return FailureJump, values
		}
	}

	for name, value := range innerValues {
		values[name] = value
	}

	values["error_code"] = innerCode

	return FailureJump, values
}

// hostKeyFailureOf is failureOf for a host key refusal, which is only ever seen
// through the handshake and so carries the prefix the library writes in front
// of it. The sentences of the four codes start with that prefix, and a refusal
// that does not read as prefix and refusal and nothing else gets no code.
func hostKeyFailureOf(err error) (string, map[string]string) {
	refusal := hostKeyRefusal(err)
	if refusal == nil {
		return "", nil
	}

	values := map[string]string{
		"presented": HostKeyFingerprint(refusal.Presented),
	}

	mismatch := refusal.Status == StatusHostKeyMismatch
	if mismatch {
		values["trusted"] = HostKeyFingerprint(refusal.Trusted)
	}

	var inner error = refusal

	code := FailureHostKeyUnapproved
	if mismatch {
		code = FailureHostKeyMismatch
	}

	var notStored *failure
	if errors.As(err, &notStored) &&
		(notStored.code == FailureHostKeyMismatchNotStored || notStored.code == FailureHostKeyUnapprovedNotStored) {
		inner = notStored
		code = notStored.code

		for name, value := range notStored.values {
			values[name] = value
		}
	}

	if err.Error() != handshakeFailedPrefix+inner.Error() {
		return "", nil
	}

	return code, values
}

// hostKeyNotStored is the refusal of a key that could not be written down for
// approval, written with the reason the write failed.
func hostKeyNotStored(refusal *HostKeyError, hostID uint, hostIP string, cause error) *failure {
	code := FailureHostKeyUnapprovedNotStored
	if refusal.Status == StatusHostKeyMismatch {
		code = FailureHostKeyMismatchNotStored
	}

	return newFailure(code, map[string]string{
		"host_id": strconv.FormatUint(uint64(hostID), 10),
		"host_ip": hostIP,
		"detail":  cause.Error(),
	}, refusal, "%s. The key that was presented could not be stored for approval (host_id=%d, host_ip=%s): %v",
		refusal.Error(), hostID, hostIP, cause)
}

// libraryFailureOf names the failures of the network and of the SSH library
// that come up often enough to say in another language. The English is the
// library's and goes along whole as detail.
//
// The network failures are told apart by the errno or the type the standard
// library hands over, never by the words, which differ by platform. The one
// that is matched by its words is the refused login, which x/crypto/ssh raises
// with fmt.Errorf and nothing to compare against (isAuthFailure).
func libraryFailureOf(err error) (string, map[string]string) {
	code := libraryFailureCode(err)
	if code == "" {
		return "", nil
	}

	return code, map[string]string{"detail": err.Error()}
}

func libraryFailureCode(err error) string {
	var openErr *ssh.OpenChannelError
	var dnsErr *net.DNSError
	var netErr net.Error

	switch {
	case isAuthFailure(err):
		return FailureAuth
	case errors.As(err, &openErr) && openErr.Reason == ssh.Prohibited:
		return FailureChannelProhibited
	case errors.As(err, &openErr) && openErr.Reason == ssh.ConnectionFailed:
		return FailureChannelConnectFailed
	case errors.As(err, &dnsErr):
		return FailureNameNotResolved
	case isErrno(err, errConnectionRefused):
		return FailureConnectionRefused
	case isErrno(err, errHostUnreachable, errNetworkUnreachable):
		return FailureNoRoute
	case errors.Is(err, os.ErrDeadlineExceeded) || isErrno(err, errTimedOut) ||
		(errors.As(err, &netErr) && netErr.Timeout()):
		return FailureTimedOut
	}

	return ""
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

// handshakeTimedOut is the failure of a handshake over a channel that did not
// finish in time, which dialHop cuts short by closing the channel.
func handshakeTimedOut(timeout string, cause error) *failure {
	return newFailure(FailureHandshakeTimeout, map[string]string{"timeout": timeout, "detail": cause.Error()},
		cause, "the SSH handshake did not finish within %s: %v", timeout, cause)
}

// halfValues are the values of one half of a bind scope in a failure that
// names it: the address under name, the English of why it did not open under
// name_error, and, where that was another program holding the address on this
// machine, a code of its own under name_error_code. The code is said with
// name_detail, which is the same English: a sentence cannot be written with
// the value it is the sentence of.
func halfValues(values map[string]string, name string, address string, err error, inUse string) {
	values[name] = address
	values[name+"_error"] = err.Error()

	if inUse != "" && isErrno(err, errAddressInUse) {
		values[name+"_error_code"] = inUse
		values[name+"_detail"] = err.Error()
	}
}

// remoteHalfValues is halfValues for a half of a bind scope the SSH server
// refused, where the one refusal that is named is the server saying no to the
// request (listenDeniedMessage). Its sentence is the library's words as they
// are, so nothing else is needed to write it.
func remoteHalfValues(values map[string]string, name string, address string, err error) {
	values[name] = address
	values[name+"_error"] = err.Error()

	if err.Error() == listenDeniedMessage {
		values[name+"_error_code"] = FailureForwardDenied
	}
}

// remoteBindRefused is the SSH server opening neither address of the bind
// scope of a service port.
func remoteBindRefused(v4, v6 string, errV4, errV6 error) *failure {
	values := map[string]string{}
	remoteHalfValues(values, "v4", v4, errV4)
	remoteHalfValues(values, "v6", v6, errV6)

	return newFailure(FailureRemoteBind, values, nil,
		"the SSH server opened neither address of the bind scope (%s: %v; %s: %v)", v4, errV4, v6, errV6)
}

// localBindRefused is neither address of the bind scope of a local forward or
// a SOCKS5 proxy opening on this machine. Both causes are kept: they may
// differ, and the one shown alone may be the one that is not at fault.
func localBindRefused(v4, v6 string, errV4, errV6 error) *failure {
	values := map[string]string{}
	halfValues(values, "v4", v4, errV4, FailureV4AddressInUse)
	halfValues(values, "v6", v6, errV6, FailureV6AddressInUse)

	return newFailure(FailureLocalBind, values, nil,
		"neither address of the bind scope could be opened on the Tunnel Manager server (%s: %v; %s: %v)",
		v4, errV4, v6, errV6)
}

// localBindV6Refused is the IPv6 half of the pair not opening for a reason
// other than the family missing from this machine, after the IPv4 half did.
func localBindV6Refused(v6 string, errV6 error) *failure {
	values := map[string]string{}
	halfValues(values, "v6", v6, errV6, FailureV6AddressInUse)

	return newFailure(FailureLocalBindV6, values, nil,
		"the IPv6 address of the bind scope could not be opened on the Tunnel Manager server, "+
			"and the IPv4 one is not opened alone over it since a program holding the IPv6 address would be reached "+
			"by what connects to it (%s: %v)", v6, errV6)
}

// localBindV4Refused is localBindV6Refused the other way round.
func localBindV4Refused(v4 string, errV4 error) *failure {
	values := map[string]string{}
	halfValues(values, "v4", v4, errV4, FailureV4AddressInUse)

	return newFailure(FailureLocalBindV4, values, nil,
		"the IPv4 address of the bind scope could not be opened on the Tunnel Manager server, "+
			"and the IPv6 one is not opened alone over it since a program holding the IPv4 address would be reached "+
			"by what connects to it (%s: %v)", v4, errV4)
}

// localBindScopeRefused is the one socket Windows opens the wildcard scope
// with being refused (local_listen_windows.go). It is here rather than there
// so that its sentence is held to its code on every platform the tests run on.
func localBindScopeRefused(v6 string, errV6 error) *failure {
	values := map[string]string{}
	halfValues(values, "v6", v6, errV6, FailureV6AddressInUse)

	return newFailure(FailureLocalBindScope, values, nil,
		"the bind scope could not be opened on the Tunnel Manager server (%s: %v)", v6, errV6)
}

// acceptFailed is the code and the values of an error that ended the accept
// loop of a local port or a proxy port. What it says is the library's; that it
// is the port that stopped accepting is what the code adds.
func acceptFailed(err error) (string, map[string]string) {
	return FailureAccept, map[string]string{"detail": err.Error()}
}

// failureFields is the code and the values of err in the form a state carries
// them: an empty map is left out of the answer, so it is nil rather than
// empty.
// It is a copy, so that a state handed out by value shares no map with the
// failure it was read from.
func failureFields(err error) (string, map[string]string) {
	code, values := failureOf(err)

	return code, copyValues(values)
}

func copyValues(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}

	copied := make(map[string]string, len(values))
	for name, value := range values {
		copied[name] = value
	}

	return copied
}
