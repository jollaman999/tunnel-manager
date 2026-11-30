package api

import "github.com/jollaman999/tunnel-manager/internal/tunnel"

// The sentences the last error of a tunnel, a local forward or a SOCKS5 proxy
// is named by, one per code of the tunnel package (tunnel.FailureCodes). Each
// is the English that package writes, with the values in it named, so that
// the sentence written with the values an answer carries is the last_error
// beside them.
//
// The values a sentence is written with depend on the sentence: {seq},
// {host_id} and {address} are a step of the jump route, {presented} and
// {trusted} the fingerprints of a host key, {v4} and {v6} the two addresses of
// a bind scope with what each was refused with in {v4_error} and {v6_error},
// and {detail} the English of a failure of the network or of the SSH library,
// whole. {error} is the failure a step of the jump route ended with, which
// comes with a code of its own in error_code, and so may {v4_error} and
// {v6_error}.
const (
	textTunnelErrorHostKeyMismatch            textCode = "tunnel.error.host_key_mismatch"
	textTunnelErrorHostKeyUnapproved          textCode = "tunnel.error.host_key_unapproved"
	textTunnelErrorHostKeyMismatchNotStored   textCode = "tunnel.error.host_key_mismatch_not_stored"
	textTunnelErrorHostKeyUnapprovedNotStored textCode = "tunnel.error.host_key_unapproved_not_stored"
	textTunnelErrorJump                       textCode = "tunnel.error.jump_failed"
	textTunnelErrorJumpRouteTooLong           textCode = "tunnel.error.jump_route_too_long"
	textTunnelErrorJumpNotRegistered          textCode = "tunnel.error.jump_not_registered"
	textTunnelErrorJumpIsSelf                 textCode = "tunnel.error.jump_is_self"
	textTunnelErrorJumpRepeated               textCode = "tunnel.error.jump_repeated"
	textTunnelErrorJumpDisabled               textCode = "tunnel.error.jump_disabled"
	textTunnelErrorHandshakeTimeout           textCode = "tunnel.error.handshake_timeout"
	textTunnelErrorRemoteBind                 textCode = "tunnel.error.remote_bind_failed"
	textTunnelErrorForwardDenied              textCode = "tunnel.error.forward_denied"
	textTunnelErrorLocalBind                  textCode = "tunnel.error.local_bind_failed"
	textTunnelErrorLocalBindV4                textCode = "tunnel.error.local_bind_v4_failed"
	textTunnelErrorLocalBindV6                textCode = "tunnel.error.local_bind_v6_failed"
	textTunnelErrorLocalBindScope             textCode = "tunnel.error.local_bind_scope_failed"
	textTunnelErrorV4AddressInUse             textCode = "tunnel.error.v4_address_in_use"
	textTunnelErrorV6AddressInUse             textCode = "tunnel.error.v6_address_in_use"
	textTunnelErrorAccept                     textCode = "tunnel.error.accept_failed"

	textTunnelErrorConnectionRefused    textCode = "tunnel.error.connection_refused"
	textTunnelErrorTimedOut             textCode = "tunnel.error.timed_out"
	textTunnelErrorNoRoute              textCode = "tunnel.error.no_route"
	textTunnelErrorNameNotResolved      textCode = "tunnel.error.name_not_resolved"
	textTunnelErrorAuth                 textCode = "tunnel.error.auth_failed"
	textTunnelErrorChannelProhibited    textCode = "tunnel.error.channel_prohibited"
	textTunnelErrorChannelConnectFailed textCode = "tunnel.error.channel_connect_failed"
)

// tunnelErrorTexts is the sentence of each code of the tunnel package.
var tunnelErrorTexts = map[string]textCode{
	tunnel.FailureHostKeyMismatch:            textTunnelErrorHostKeyMismatch,
	tunnel.FailureHostKeyUnapproved:          textTunnelErrorHostKeyUnapproved,
	tunnel.FailureHostKeyMismatchNotStored:   textTunnelErrorHostKeyMismatchNotStored,
	tunnel.FailureHostKeyUnapprovedNotStored: textTunnelErrorHostKeyUnapprovedNotStored,
	tunnel.FailureJump:                       textTunnelErrorJump,
	tunnel.FailureJumpRouteTooLong:           textTunnelErrorJumpRouteTooLong,
	tunnel.FailureJumpNotRegistered:          textTunnelErrorJumpNotRegistered,
	tunnel.FailureJumpIsSelf:                 textTunnelErrorJumpIsSelf,
	tunnel.FailureJumpRepeated:               textTunnelErrorJumpRepeated,
	tunnel.FailureJumpDisabled:               textTunnelErrorJumpDisabled,
	tunnel.FailureHandshakeTimeout:           textTunnelErrorHandshakeTimeout,
	tunnel.FailureRemoteBind:                 textTunnelErrorRemoteBind,
	tunnel.FailureForwardDenied:              textTunnelErrorForwardDenied,
	tunnel.FailureLocalBind:                  textTunnelErrorLocalBind,
	tunnel.FailureLocalBindV4:                textTunnelErrorLocalBindV4,
	tunnel.FailureLocalBindV6:                textTunnelErrorLocalBindV6,
	tunnel.FailureLocalBindScope:             textTunnelErrorLocalBindScope,
	tunnel.FailureV4AddressInUse:             textTunnelErrorV4AddressInUse,
	tunnel.FailureV6AddressInUse:             textTunnelErrorV6AddressInUse,
	tunnel.FailureAccept:                     textTunnelErrorAccept,
	tunnel.FailureConnectionRefused:          textTunnelErrorConnectionRefused,
	tunnel.FailureTimedOut:                   textTunnelErrorTimedOut,
	tunnel.FailureNoRoute:                    textTunnelErrorNoRoute,
	tunnel.FailureNameNotResolved:            textTunnelErrorNameNotResolved,
	tunnel.FailureAuth:                       textTunnelErrorAuth,
	tunnel.FailureChannelProhibited:          textTunnelErrorChannelProhibited,
	tunnel.FailureChannelConnectFailed:       textTunnelErrorChannelConnectFailed,
}

// lastErrorText is the code and the values an answer carries beside a last
// error. A code this server has no sentence for, which is a row written by a
// newer release, goes out as no code at all, and the screen shows the English
// the way it does for every failure that carries none.
func lastErrorText(code string, values map[string]string) (string, map[string]string) {
	text, known := tunnelErrorTexts[code]
	if !known {
		return "", nil
	}

	return string(text), values
}
