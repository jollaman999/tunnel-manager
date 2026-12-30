package tunnel

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"golang.org/x/crypto/ssh"
)

// englishCatalog is the catalog a screen falls back to, which is where the
// English sentence of every failure code is written.
func englishCatalog(t *testing.T) map[string]string {
	t.Helper()

	body, err := os.ReadFile("../web/static/lang/en.json")
	if err != nil {
		t.Fatalf("failed to read the English catalog: %v", err)
	}

	var catalog map[string]string

	err = json.Unmarshal(body, &catalog)
	if err != nil {
		t.Fatalf("failed to parse the English catalog: %v", err)
	}

	return catalog
}

var catalogPlaceholder = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

// writeSentence writes the English sentence of code with values, failing the
// test on a value the sentence asks for and is not handed.
func writeSentence(t *testing.T, catalog map[string]string, code string, values map[string]string) string {
	t.Helper()

	sentence, known := catalog["answer."+code+".text"]
	if !known {
		t.Fatalf("the English catalog has no sentence for %q", code)
	}

	return catalogPlaceholder.ReplaceAllStringFunc(sentence, func(found string) string {
		name := found[1 : len(found)-1]

		value, given := values[name]
		if !given {
			t.Errorf("the sentence of %q asks for {%s}, which the failure does not carry", code, name)
		}

		return value
	})
}

// sayInEnglish writes a failure the way a screen does (app.js, namedValues):
// every value that comes with a code of its own is said from that code, once
// with the values as they came and once more with what the first pass said,
// and the sentence of the failure is then written with the result. In English
// it has to come out as the last error, word for word.
func sayInEnglish(t *testing.T, catalog map[string]string, code string, values map[string]string) string {
	t.Helper()

	said := map[string]string{}
	for name, value := range values {
		said[name] = value
	}

	var named []string
	for name := range values {
		of, isCode := strings.CutSuffix(name, "_code")
		if _, has := values[of]; isCode && has {
			named = append(named, of)
		}
	}

	for _, of := range named {
		said[of] = writeSentence(t, catalog, values[of+"_code"], values)
	}

	words := map[string]string{}
	for name, value := range said {
		words[name] = value
	}

	for _, of := range named {
		said[of] = writeSentence(t, catalog, values[of+"_code"], words)
	}

	return writeSentence(t, catalog, code, said)
}

// refusedAddress is an address on the loopback that nothing listens on.
func refusedAddress(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	addr := ln.Addr().String()
	_ = ln.Close()

	return addr
}

// handshakeRefusedWith runs a real handshake against an SSH server whose key
// the callback refuses with refuse, and hands back what it failed with, which
// is the refusal inside what the library writes around it.
func handshakeRefusedWith(t *testing.T, refuse func(presented string) error) (error, string) {
	t.Helper()

	server := startDirectSSHServer(t)
	config := testClientConfig(5 * time.Second)
	config.HostKeyCallback = func(_ string, _ net.Addr, key ssh.PublicKey) error {
		return refuse(MarshalHostKey(key))
	}

	client, _, err := dialFirstHop(sshHop{addr: server.addr, config: config})
	if err == nil {
		_ = client.Close()
		t.Fatal("a handshake whose host key was refused succeeded")
	}

	return err, MarshalHostKey(server.key)
}

// heldAddressError is a listen refused because the address is held, as net
// hands it over.
func heldAddressError(network string, address string) error {
	addr, _ := net.ResolveTCPAddr(network, address)

	return &net.OpError{Op: "listen", Net: network, Addr: addr, Err: os.NewSyscallError("bind", errAddressInUse)}
}

type failureCase struct {
	name   string
	err    error
	code   string
	values map[string]string
}

// failureCases is a failure of every sort that is named, each made the way it
// is made when a connection fails, through the library where one is involved.
func failureCases(t *testing.T) []failureCase {
	t.Helper()

	var cases []failureCase

	trusted := MarshalHostKey(testHostKey(t))

	mismatch, presented := handshakeRefusedWith(t, func(presented string) error {
		return &HostKeyError{Status: StatusHostKeyMismatch, Presented: presented, Trusted: trusted}
	})
	cases = append(cases, failureCase{"host key mismatch", mismatch, FailureHostKeyMismatch,
		map[string]string{"presented": HostKeyFingerprint(presented), "trusted": HostKeyFingerprint(trusted)}})

	unapproved, presented := handshakeRefusedWith(t, func(presented string) error {
		return &HostKeyError{Status: StatusHostKeyUnapproved, Presented: presented}
	})
	cases = append(cases, failureCase{"host key unapproved", unapproved, FailureHostKeyUnapproved,
		map[string]string{"presented": HostKeyFingerprint(presented)}})

	notStored, presented := handshakeRefusedWith(t, func(presented string) error {
		refusal := &HostKeyError{Status: StatusHostKeyMismatch, Presented: presented, Trusted: trusted}
		return hostKeyNotStored(refusal, 7, "192.0.2.7", errors.New("database is locked"))
	})
	cases = append(cases, failureCase{"host key mismatch not stored", notStored, FailureHostKeyMismatchNotStored,
		map[string]string{"presented": HostKeyFingerprint(presented), "trusted": HostKeyFingerprint(trusted),
			"host_id": "7", "host_ip": "192.0.2.7", "detail": "database is locked"}})

	notStoredUnapproved, presented := handshakeRefusedWith(t, func(presented string) error {
		refusal := &HostKeyError{Status: StatusHostKeyUnapproved, Presented: presented}
		return hostKeyNotStored(refusal, 7, "192.0.2.7", errors.New("database is locked"))
	})
	cases = append(cases, failureCase{"host key unapproved not stored", notStoredUnapproved,
		FailureHostKeyUnapprovedNotStored,
		map[string]string{"presented": HostKeyFingerprint(presented),
			"host_id": "7", "host_ip": "192.0.2.7", "detail": "database is locked"}})

	refused := refusedAddress(t)
	_, _, dialRefused := dialFirstHop(sshHop{addr: refused, config: testClientConfig(5 * time.Second)})
	cases = append(cases, failureCase{"connection refused", dialRefused, FailureConnectionRefused,
		map[string]string{"detail": dialRefused.Error()}})

	_, _, authErr := dialFirstHop(sshHop{addr: startRejectingSSHServer(t), config: testClientConfig(5 * time.Second)})
	cases = append(cases, failureCase{"login refused", authErr, FailureAuth,
		map[string]string{"detail": authErr.Error()}})

	silent, _ := startCountingSilentListener(t)
	_, _, timedOut := dialFirstHop(sshHop{addr: silent, config: testClientConfig(200 * time.Millisecond)})
	cases = append(cases, failureCase{"handshake past its deadline", timedOut, FailureTimedOut,
		map[string]string{"detail": timedOut.Error()}})

	_, notResolved := net.DialTimeout("tcp", "tunnel-manager.invalid:22", 5*time.Second)
	cases = append(cases, failureCase{"name not resolved", notResolved, FailureNameNotResolved,
		map[string]string{"detail": notResolved.Error()}})

	noRoute := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errHostUnreachable)}
	cases = append(cases, failureCase{"no route", noRoute, FailureNoRoute,
		map[string]string{"detail": noRoute.Error()}})

	connectFailed := &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "Connection refused"}
	cases = append(cases, failureCase{"channel connect failed", connectFailed, FailureChannelConnectFailed,
		map[string]string{"detail": connectFailed.Error()}})

	_, _, jumpRefused := dialSSHClient([]sshHop{
		{hostID: 2, addr: refused, config: testClientConfig(5 * time.Second)},
		{hostID: 1, addr: refused, config: testClientConfig(5 * time.Second)},
	})
	cases = append(cases, failureCase{"jump host refused the connection", jumpRefused, FailureJump,
		map[string]string{"seq": "1", "host_id": "2", "address": refused, "error": dialRefused.Error(),
			"error_code": FailureConnectionRefused, "detail": dialRefused.Error()}})

	target, route := prohibitingRoute(t)
	_, _, prohibited := dialSSHClient(withTarget(route, 1, target, testClientConfig(time.Second), nil))

	var prohibitedJump *JumpError
	if !errors.As(prohibited, &prohibitedJump) {
		t.Fatalf("a prohibited channel failed with %v, want a JumpError", prohibited)
	}
	cases = append(cases, failureCase{"jump host prohibited the channel", prohibited, FailureJump,
		map[string]string{"seq": "1", "host_id": "2", "address": route[0].addr, "error": prohibitedJump.Err.Error(),
			"error_code": FailureChannelProhibited, "detail": prohibitedJump.Err.Error()}})

	jumpMismatch := &JumpError{Seq: 2, HostID: 5, Address: "192.0.2.5:22", Err: mismatch}
	cases = append(cases, failureCase{"jump host key mismatch", jumpMismatch, FailureJump,
		map[string]string{"seq": "2", "host_id": "5", "address": "192.0.2.5:22", "error": mismatch.Error(),
			"error_code": FailureHostKeyMismatch, "presented": HostKeyFingerprint(presentedKeyOf(t, mismatch)),
			"trusted": HostKeyFingerprint(trusted)}})

	jumpUnnamed := &JumpError{Seq: 1, HostID: 2, Address: "192.0.2.2:22", Err: errors.New("EOF")}
	cases = append(cases, failureCase{"jump host failed with something unnamed", jumpUnnamed, FailureJump,
		map[string]string{"seq": "1", "host_id": "2", "address": "192.0.2.2:22", "error": "EOF"}})

	timeoutCause := errors.New("ssh: handshake failed: the channel was closed")
	handshake := handshakeTimedOut((10 * time.Second).String(), timeoutCause)
	cases = append(cases, failureCase{"handshake over a channel past its time", handshake, FailureHandshakeTimeout,
		map[string]string{"timeout": "10s", "detail": timeoutCause.Error()}})

	denied := errors.New(listenDeniedMessage)
	remote := remoteBindRefused("127.0.0.1:8080", "[::1]:8080", denied, errors.New("EOF"))
	cases = append(cases, failureCase{"the SSH server opened neither half", remote, FailureRemoteBind,
		map[string]string{"v4": "127.0.0.1:8080", "v4_error": listenDeniedMessage, "v4_error_code": FailureForwardDenied,
			"v6": "[::1]:8080", "v6_error": "EOF"}})

	heldV4 := heldAddressError("tcp4", "127.0.0.1:8080")
	heldV6 := heldAddressError("tcp6", "[::1]:8080")
	notHere := &net.OpError{Op: "listen", Net: "tcp6", Err: os.NewSyscallError("bind", errors.New("permission denied"))}

	cases = append(cases, failureCase{"neither half opened here", localBindRefused("127.0.0.1:8080", "[::1]:8080",
		heldV4, notHere), FailureLocalBind,
		map[string]string{"v4": "127.0.0.1:8080", "v4_error": heldV4.Error(), "v4_error_code": FailureV4AddressInUse,
			"v4_detail": heldV4.Error(), "v6": "[::1]:8080", "v6_error": notHere.Error()}})

	cases = append(cases, failureCase{"the IPv6 half is held", localBindV6Refused("[::1]:8080", heldV6),
		FailureLocalBindV6,
		map[string]string{"v6": "[::1]:8080", "v6_error": heldV6.Error(), "v6_error_code": FailureV6AddressInUse,
			"v6_detail": heldV6.Error()}})

	cases = append(cases, failureCase{"the IPv4 half is held", localBindV4Refused("127.0.0.1:8080", heldV4),
		FailureLocalBindV4,
		map[string]string{"v4": "127.0.0.1:8080", "v4_error": heldV4.Error(), "v4_error_code": FailureV4AddressInUse,
			"v4_detail": heldV4.Error()}})

	cases = append(cases, failureCase{"the one Windows socket is held", localBindScopeRefused("[::]:8080", heldV6),
		FailureLocalBindScope,
		map[string]string{"v6": "[::]:8080", "v6_error": heldV6.Error(), "v6_error_code": FailureV6AddressInUse,
			"v6_detail": heldV6.Error()}})

	return cases
}

// presentedKeyOf is the key a host key refusal was presented, read back out of it.
func presentedKeyOf(t *testing.T, err error) string {
	t.Helper()

	refusal := hostKeyRefusal(err)
	if refusal == nil {
		t.Fatalf("%v is not a host key refusal", err)
	}

	return refusal.Presented
}

// TestEveryNamedFailureCarriesItsSentence holds each failure that is named to
// the code it is named by and the values that come with it, and holds the
// English sentence of the code, written with those values, to the last error
// the failure leaves. The second is what keeps a screen in English saying what
// it said before the codes.
func TestEveryNamedFailureCarriesItsSentence(t *testing.T) {
	catalog := englishCatalog(t)

	for _, c := range failureCases(t) {
		t.Run(c.name, func(t *testing.T) {
			code, values := failureFields(c.err)
			if code != c.code {
				t.Fatalf("the failure %q is named %q, want %q", c.err, code, c.code)
			}

			if !reflect.DeepEqual(values, c.values) {
				t.Fatalf("the failure %q carries %v, want %v", c.err, values, c.values)
			}

			if said := sayInEnglish(t, catalog, code, values); said != c.err.Error() {
				t.Fatalf("the sentence of %q says\n%q\nwhere the last error is\n%q", code, said, c.err.Error())
			}
		})
	}
}

// TestARouteRefusalCarriesItsSentence is failureFields for each refusal of a
// stored jump route.
func TestARouteRefusalCarriesItsSentence(t *testing.T) {
	catalog := englishCatalog(t)

	self := &models.Host{ID: 1, Address: "192.0.2.1", Port: 22, Enabled: true}
	jump := &models.Host{ID: 2, Address: "192.0.2.2", Port: 2222, Enabled: true}
	off := &models.Host{ID: 3, Address: "192.0.2.3", Port: 22}

	long := make([]jumpHop, MaxJumps+1)
	for i := range long {
		long[i] = jumpHop{id: uint(10 + i), host: &models.Host{ID: uint(10 + i), Address: "192.0.2.9", Port: 22,
			Enabled: true}}
	}

	cases := []struct {
		name   string
		hops   []jumpHop
		code   string
		values map[string]string
	}{
		{"too long", long, FailureJumpRouteTooLong,
			map[string]string{"count": strconv.Itoa(MaxJumps + 1), "max": strconv.Itoa(MaxJumps)}},
		{"not registered", []jumpHop{{id: 2, host: jump}, {id: 9}}, FailureJumpNotRegistered,
			map[string]string{"seq": "2", "host_id": "9"}},
		{"itself", []jumpHop{{id: 1, host: self}}, FailureJumpIsSelf,
			map[string]string{"seq": "1", "host_id": "1", "address": "192.0.2.1:22"}},
		{"twice", []jumpHop{{id: 2, host: jump}, {id: 2, host: jump}}, FailureJumpRepeated,
			map[string]string{"seq": "2", "host_id": "2", "address": "192.0.2.2:2222", "first": "1"}},
		{"disabled", []jumpHop{{id: 2, host: jump}, {id: 3, host: off}}, FailureJumpDisabled,
			map[string]string{"seq": "2", "host_id": "3", "address": "192.0.2.3:22"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			refusal := checkJumpRoute(self, c.hops)
			if refusal == nil {
				t.Fatal("the route was not refused")
			}

			code, values := failureFields(refusal)
			if code != c.code || !reflect.DeepEqual(values, c.values) {
				t.Fatalf("the refusal %q is named %q with %v, want %q with %v",
					refusal.reason, code, values, c.code, c.values)
			}

			if said := sayInEnglish(t, catalog, code, values); said != refusal.reason {
				t.Fatalf("the sentence of %q says\n%q\nwhere the refusal is\n%q", code, said, refusal.reason)
			}
		})
	}
}

// TestAnUnnamedFailureCarriesNoCode is a failure no sentence is kept for, which
// a screen shows as its English.
func TestAnUnnamedFailureCarriesNoCode(t *testing.T) {
	for _, err := range []error{errors.New("EOF"), errors.New("ssh: handshake failed: EOF"), nil} {
		code, values := failureFields(err)
		if code != "" || values != nil {
			t.Errorf("the failure %v is named %q with %v, want neither", err, code, values)
		}
	}
}

// TestAnAcceptFailureCarriesItsSentence is the error that ended the accept
// loop of a port of this machine.
func TestAnAcceptFailureCarriesItsSentence(t *testing.T) {
	err := &net.OpError{Op: "accept", Net: "tcp", Err: os.NewSyscallError("accept4", errors.New("too many open files"))}

	code, values := acceptFailed(err)
	if code != FailureAccept || !reflect.DeepEqual(values, map[string]string{"detail": err.Error()}) {
		t.Fatalf("the accept failure is named %q with %v", code, values)
	}

	if said := sayInEnglish(t, englishCatalog(t), code, values); said != err.Error() {
		t.Fatalf("the sentence of %q says %q where the error is %q", code, said, err.Error())
	}
}

// TestEveryFailureCodeHasASentence is the list of codes held to the English
// catalog, so that a code added without a sentence is found here rather than
// on a screen that shows the code's English instead.
func TestEveryFailureCodeHasASentence(t *testing.T) {
	catalog := englishCatalog(t)

	for _, code := range FailureCodes() {
		if _, ok := catalog["answer."+code+".text"]; !ok {
			t.Errorf("the English catalog has no sentence for %q", code)
		}
	}
}

// TestAJumpHostKeyRefusalIsNamedOnTheTunnelRow is a tunnel whose Host passed
// through presented a key nobody approved. The row in the database carries
// the step and the refusal inside it by their codes, and they read back as
// they were written.
func TestAJumpHostKeyRefusalIsNamedOnTheTunnelRow(t *testing.T) {
	f := newJumpFixture(t, func(_, jump *models.Host) {
		jump.HostKey = ""
	})
	f.addTunnel(t, "127.0.0.1", 1, freeDualStackPort(t))

	f.reconcile(t)

	row := f.waitTunnelRow(t, "the tunnel to be refused on the host key", func(row models.Tunnel) bool {
		return row.Status == StatusHostKeyUnapproved
	})

	want := map[string]string{
		"seq":        "1",
		"host_id":    "2",
		"address":    f.jump.addr,
		"error":      strings.TrimPrefix(row.LastError, f.jumpPrefix()+": "),
		"error_code": FailureHostKeyUnapproved,
		"presented":  HostKeyFingerprint(MarshalHostKey(f.jump.key)),
	}

	if row.LastErrorCode != FailureJump || !reflect.DeepEqual(row.LastErrorArgs, want) {
		t.Fatalf("the row is named %q with %v, want %q with %v", row.LastErrorCode, row.LastErrorArgs, FailureJump, want)
	}

	if said := sayInEnglish(t, englishCatalog(t), row.LastErrorCode, row.LastErrorArgs); said != row.LastError {
		t.Fatalf("the row says\n%q\nin English where its last error is\n%q", said, row.LastError)
	}
}

// TestARefusedForwardIsNamedOnTheTunnelRow is a Host that refuses to open the
// forwarded port on either address, which the row names along with each
// refusal.
func TestARefusedForwardIsNamedOnTheTunnelRow(t *testing.T) {
	f := newJumpFixture(t, nil)
	f.route(t)
	f.target.denyForwardConns.Store(1 << 20)

	localPort := freeDualStackPort(t)
	f.addTunnel(t, "127.0.0.1", 1, localPort)

	f.reconcile(t)

	row := f.waitTunnelRow(t, "the tunnel to fail on the forward", func(row models.Tunnel) bool {
		return row.Status == localStatusError && row.LastError != ""
	})

	port := strconv.Itoa(localPort)
	want := map[string]string{
		"v4":            "127.0.0.1:" + port,
		"v4_error":      listenDeniedMessage,
		"v4_error_code": FailureForwardDenied,
		"v6":            "[::1]:" + port,
		"v6_error":      listenDeniedMessage,
		"v6_error_code": FailureForwardDenied,
	}

	if row.LastErrorCode != FailureRemoteBind || !reflect.DeepEqual(row.LastErrorArgs, want) {
		t.Fatalf("the row is named %q with %v, want %q with %v", row.LastErrorCode, row.LastErrorArgs,
			FailureRemoteBind, want)
	}

	if said := sayInEnglish(t, englishCatalog(t), row.LastErrorCode, row.LastErrorArgs); said != row.LastError {
		t.Fatalf("the row says\n%q\nin English where its last error is\n%q", said, row.LastError)
	}
}

// TestAHeldLocalPortIsNamedOnTheForward is a local forward whose IPv4 half
// another program holds. The forward names the failure and, inside it, that
// the address was held.
func TestAHeldLocalPortIsNamedOnTheForward(t *testing.T) {
	if !ipv6LoopbackAvailable() {
		t.Skip("::1 cannot be listened on here, so there is no IPv6 half to hold against")
	}

	targetIP, targetPort := startEchoService(t, "echo:")
	localPort := freeDualStackPort(t)
	holdIPv4Loopback(t, localPort)

	f := newLocalForwardFixture(t, models.BindScopeLoopback, localPort, targetIP, targetPort)
	f.reconcile(t)

	state := waitLocalStatus(t, f.m, f.key(), "the local forward to report the held half", func(state LocalForwardState) bool {
		return state.Status == localStatusError
	})

	if state.LastErrorCode != FailureLocalBindV4 {
		t.Fatalf("the forward is named %q (%q), want %q", state.LastErrorCode, state.LastError, FailureLocalBindV4)
	}

	address := "127.0.0.1:" + strconv.Itoa(localPort)
	if state.LastErrorArgs["v4"] != address || state.LastErrorArgs["v4_error_code"] != FailureV4AddressInUse {
		t.Fatalf("the forward carries %v, want %s named as held", state.LastErrorArgs, address)
	}

	if said := sayInEnglish(t, englishCatalog(t), state.LastErrorCode, state.LastErrorArgs); said != state.LastError {
		t.Fatalf("the forward says\n%q\nin English where its last error is\n%q", said, state.LastError)
	}
}
