package api

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/tunnel"
)

// TestEveryFailureCodeIsNamedByTheAPI holds the sentences the API names a
// last error by to the codes the tunnel package names failures by. A code with
// no sentence here would go out as no code at all, and the screen would show
// that failure in English in every language.
func TestEveryFailureCodeIsNamedByTheAPI(t *testing.T) {
	codes := tunnel.FailureCodes()

	for _, code := range codes {
		text, known := tunnelErrorTexts[code]
		if !known {
			t.Errorf("the API names no sentence for the failure %q", code)

			continue
		}

		if string(text) != code {
			t.Errorf("the failure %q is named by the sentence %q, want the same name", code, text)
		}
	}

	if len(tunnelErrorTexts) != len(codes) {
		t.Errorf("the API names %d failures, and the tunnel package %d", len(tunnelErrorTexts), len(codes))
	}
}

// heldHalf is the last error of a forward whose IPv4 half another program
// holds, with the code and the values the tunnel package names it by.
var heldHalf = tunnel.LocalForwardState{
	Status: "error",
	LastError: "the IPv4 address of the bind scope could not be opened on the Tunnel Manager server, and the " +
		"IPv6 one is not opened alone over it since a program holding the IPv4 address would be reached by what " +
		"connects to it (127.0.0.1:19000: listen tcp4 127.0.0.1:19000: bind: address already in use)",
	LastErrorCode: tunnel.FailureLocalBindV4,
	LastErrorArgs: map[string]string{
		"v4":            "127.0.0.1:19000",
		"v4_error":      "listen tcp4 127.0.0.1:19000: bind: address already in use",
		"v4_error_code": tunnel.FailureV4AddressInUse,
		"v4_detail":     "listen tcp4 127.0.0.1:19000: bind: address already in use",
	},
}

// decodedView is v written out and read back, the way a client reads it.
func decodedView(t *testing.T, v interface{}) map[string]interface{} {
	t.Helper()

	encoded, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("failed to serialize: %v", err)
	}

	var view map[string]interface{}

	err = json.Unmarshal(encoded, &view)
	if err != nil {
		t.Fatalf("failed to read back: %v", err)
	}

	return view
}

// argsOf is the values of a last error as an answer carries them.
func argsOf(t *testing.T, view map[string]interface{}, key string) map[string]string {
	t.Helper()

	raw, carried := view[key]
	if !carried {
		return nil
	}

	object, ok := raw.(map[string]interface{})
	if !ok {
		t.Fatalf("%s is %v, want an object", key, raw)
	}

	args := map[string]string{}
	for name, value := range object {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("%s.%s is %v, want a string", key, name, value)
		}

		args[name] = text
	}

	return args
}

// TestALocalForwardCarriesTheCodeOfItsLastError pins last_error_code and
// last_error_args on a local forward: what the running forward names its last
// error by, an empty code and no values where it names none, and the same for
// a code this server keeps no sentence for.
func TestALocalForwardCarriesTheCodeOfItsLastError(t *testing.T) {
	unknown := heldHalf
	unknown.LastErrorCode = "tunnel.error.from_a_newer_release"

	tests := []struct {
		name  string
		state tunnel.LocalForwardState
		code  string
		args  map[string]string
	}{
		{"named", heldHalf, string(textTunnelErrorLocalBindV4), heldHalf.LastErrorArgs},
		{"unnamed", tunnel.LocalForwardState{Status: "reconnecting", LastError: "EOF"}, "", nil},
		{"unknown", unknown, "", nil},
	}

	lf := statusLocalForward(1, 1, 19000, models.BindScopeLoopback, true)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			states := map[tunnel.LocalForwardKey]tunnel.LocalForwardState{{HostID: 1, Number: 1}: tc.state}

			view := decodedView(t, localForwardViewOf(lf, true, states))
			if view["last_error_code"] != tc.code {
				t.Errorf("last_error_code = %v, want %q", view["last_error_code"], tc.code)
			}

			if args := argsOf(t, view, "last_error_args"); !reflect.DeepEqual(args, tc.args) {
				t.Errorf("last_error_args = %v, want %v", args, tc.args)
			}

			if view["last_error"] != tc.state.LastError {
				t.Errorf("last_error = %v, want %q", view["last_error"], tc.state.LastError)
			}
		})
	}
}

// TestTheHostViewCarriesTheCodeOfTheSocksLastError is the same for the SOCKS5
// proxy of a Host, and nothing of it while no proxy runs.
func TestTheHostViewCarriesTheCodeOfTheSocksLastError(t *testing.T) {
	states := map[uint]tunnel.SocksState{
		1: {Status: heldHalf.Status, LastError: heldHalf.LastError, LastErrorCode: heldHalf.LastErrorCode,
			LastErrorArgs: heldHalf.LastErrorArgs},
	}

	running := decodedView(t, hostViewOf(socksHost(1, true, 1080), nil, states))
	if running["socks_last_error_code"] != string(textTunnelErrorLocalBindV4) {
		t.Errorf("socks_last_error_code = %v, want %q", running["socks_last_error_code"], textTunnelErrorLocalBindV4)
	}

	if args := argsOf(t, running, "socks_last_error_args"); !reflect.DeepEqual(args, heldHalf.LastErrorArgs) {
		t.Errorf("socks_last_error_args = %v, want %v", args, heldHalf.LastErrorArgs)
	}

	stopped := decodedView(t, hostViewOf(socksHost(2, true, 1081), nil, states))
	if stopped["socks_last_error_code"] != "" {
		t.Errorf("a Host whose proxy runs nothing carries socks_last_error_code %v", stopped["socks_last_error_code"])
	}

	if _, carried := stopped["socks_last_error_args"]; carried {
		t.Errorf("a Host whose proxy runs nothing carries socks_last_error_args %v", stopped["socks_last_error_args"])
	}
}

// TestGetStatusCarriesTheCodeOfTheLastError is both sorts of row of the status
// answer: a tunnel row stored with the code and the values of its last error,
// read back out of the database, and a local forward row with what the running
// forward reports.
func TestGetStatusCarriesTheCodeOfTheLastError(t *testing.T) {
	refused := statusTunnel(1, 1, "error")
	refused.LastError = "jump 1 (host #2 192.0.2.2:22): dial tcp 192.0.2.2:22: connect: connection refused"
	refused.LastErrorCode = tunnel.FailureJump
	refused.LastErrorArgs = map[string]string{
		"seq":        "1",
		"host_id":    "2",
		"address":    "192.0.2.2:22",
		"error":      "dial tcp 192.0.2.2:22: connect: connection refused",
		"error_code": tunnel.FailureConnectionRefused,
		"detail":     "dial tcp 192.0.2.2:22: connect: connection refused",
	}

	db := newRowsDB(t, []models.Host{statusHost(1, true), statusHost(2, true)},
		[]models.ServicePort{statusServicePort(1), statusServicePort(2)},
		[]models.Tunnel{refused, statusTunnel(1, 2, "connected")})
	storeLocalForwards(t, db, []models.LocalForward{
		statusLocalForward(1, 2, 19000, models.BindScopeLoopback, true),
	})

	states := map[tunnel.LocalForwardKey]tunnel.LocalForwardState{{HostID: 2, Number: 1}: heldHalf}

	rows, _ := statusRowsWithStates(t, db, "/api/status", states)

	want := map[string]struct {
		code string
		args map[string]string
	}{
		"service_port host=1 sp=1":                   {string(textTunnelErrorJump), refused.LastErrorArgs},
		"service_port host=1 sp=2":                   {"", nil},
		"local_forward host=2 local=127.0.0.1:19000": {string(textTunnelErrorLocalBindV4), heldHalf.LastErrorArgs},
	}

	if len(rows) != len(want) {
		t.Fatalf("the answer carries %d rows, want %d: %v", len(rows), len(want), rows)
	}

	for _, row := range rows {
		name := rowName(t, row)

		expected, ok := want[name]
		if !ok {
			t.Fatalf("the answer carries %s, which is not stored", name)
		}

		if row["last_error_code"] != expected.code {
			t.Errorf("%s carries last_error_code %v, want %q", name, row["last_error_code"], expected.code)
		}

		if args := argsOf(t, row, "last_error_args"); !reflect.DeepEqual(args, expected.args) {
			t.Errorf("%s carries last_error_args %v, want %v", name, args, expected.args)
		}
	}
}
