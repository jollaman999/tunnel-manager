package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// What a token that cannot read is told in place of the target of a local
// forward in the way, written out as strings, so that what a script matches on
// is what is held still.
const (
	withheldTargetCode = "local_forward.target_withheld"
	withheldTargetText = "a target not shown to a token made without the read scope"
)

// The Host whose SOCKS5 proxy the refusals below run into, and the ports
// the proxy and the local forward of newChangeAnswerServer open.
const (
	storedSocksHostAddress = "203.0.113.42"
	storedSocksPort        = 21080
	storedForwardPort      = 25432
)

// newPortTakenServer is newChangeAnswerServer with a second Host whose SOCKS5
// proxy is switched on, so that a port can be asked for that the local
// forward of the first Host opens and one that the proxy of the second does.
func newPortTakenServer(t *testing.T) *changeAnswerServer {
	t.Helper()

	s := newChangeAnswerServer(t)

	err := s.install.db.Create(&models.Host{Address: storedSocksHostAddress, Port: 22, User: storedHostUser,
		Enabled: true, SocksEnabled: true, SocksPort: storedSocksPort}).Error
	if err != nil {
		t.Fatalf("failed to create the Host with a SOCKS5 proxy: %v", err)
	}

	return s
}

// portTakenCase is one request refused over a port another Host opens, and
// what the refusal names that Host and its forward by.
type portTakenCase struct {
	name   string
	method string
	path   string
	body   func(t *testing.T, s *changeAnswerServer) string
	code   errorCode
	// holder is the id of the Host in the way, and address its address.
	holder  string
	address string
	// target is the target of the local forward in the way, "" for a proxy.
	target string
	// data is whether the refusal carries the apiPortTaken shape.
	data bool
}

func importAPIPortBody(port int) func(t *testing.T, s *changeAnswerServer) string {
	return func(t *testing.T, _ *changeAnswerServer) string {
		return importSettingsBody(t, sealedSettingsFile(t,
			map[string]interface{}{"api_port": port}, testExportPassword))
	}
}

var portTakenCases = []portTakenCase{
	{
		name: "a save of the port of a local forward as api_port", method: http.MethodPut, path: "/api/settings",
		body: fixedBody(`{"api_port":25432}`), code: errSettingsAPIPortLocalForward,
		holder: "1", address: storedHostAddress, target: storedForwardTarget + ":3306", data: true,
	},
	{
		name: "a save of the port of a SOCKS5 proxy as api_port", method: http.MethodPut, path: "/api/settings",
		body: fixedBody(`{"api_port":21080}`), code: errSettingsAPIPortSocks,
		holder: "2", address: storedSocksHostAddress, data: true,
	},
	{
		name: "an import of the port of a local forward as api_port", method: http.MethodPost,
		path: "/api/import/settings", body: importAPIPortBody(storedForwardPort), code: errImportSettingsAPIPortForward,
		holder: "1", address: storedHostAddress, target: storedForwardTarget + ":3306", data: true,
	},
	{
		name: "an import of the port of a SOCKS5 proxy as api_port", method: http.MethodPost,
		path: "/api/import/settings", body: importAPIPortBody(storedSocksPort), code: errImportSettingsAPIPortSocks,
		holder: "2", address: storedSocksHostAddress, data: true,
	},
	{
		name: "a Host registered with a proxy on the port of a local forward", method: http.MethodPost, path: "/api/host",
		body: fixedBody(`{"address":"198.51.100.10","port":22,"user":"sent","password":"sent-password",` + // hook:allow
			`"socks_enabled":true,"socks_port":25432}`),
		code: errHostSocksPortLocalForward, holder: "1", address: storedHostAddress,
	},
	{
		name: "a Host registered with a proxy on the port of another proxy", method: http.MethodPost, path: "/api/host",
		body: fixedBody(`{"address":"198.51.100.10","port":22,"user":"sent","password":"sent-password",` + // hook:allow
			`"socks_enabled":true,"socks_port":21080}`),
		code: errHostSocksPortTaken, holder: "2", address: storedSocksHostAddress,
	},
	{
		name: "a Host changed to a proxy on the port of another proxy", method: http.MethodPut, path: "/api/host/1",
		body: fixedBody(`{"socks_enabled":true,"socks_port":21080}`),
		code: errHostSocksPortTaken, holder: "2", address: storedSocksHostAddress,
	},
	{
		name: "a local forward added on the port of a proxy", method: http.MethodPost, path: "/api/host/1/local-forward",
		body:   fixedBody(`{"local_port":21080,"target_address":"203.0.113.88","target_port":22}`),
		code:   errLocalForwardPortSocks,
		holder: "2", address: storedSocksHostAddress,
	},
	{
		name: "a local forward moved to the port of a proxy", method: http.MethodPut, path: "/api/host/1/local-forward/1",
		body:   fixedBody(`{"local_port":21080,"target_address":"203.0.113.89","target_port":3307}`),
		code:   errLocalForwardPortSocks,
		holder: "2", address: storedSocksHostAddress,
	},
}

// portTakenRefusal is a refusal over a port as a script reads it.
type portTakenRefusal struct {
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Code    string          `json:"error_code"`
	Args    errorArgs       `json:"error_args"`
	Data    json.RawMessage `json:"data"`
}

func runPortTakenCase(t *testing.T, s *changeAnswerServer, tc portTakenCase, token string) (portTakenRefusal, string) {
	t.Helper()

	rec := s.send(tc.method, tc.path, tc.body(t, s), token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("%s answered %d, want 409: %s", tc.name, rec.Code, rec.Body.String())
	}

	var refused portTakenRefusal

	err := json.Unmarshal(rec.Body.Bytes(), &refused)
	if err != nil {
		t.Fatalf("failed to decode the refusal of %s %q: %v", tc.name, rec.Body.String(), err)
	}

	if refused.Success || refused.Code != string(tc.code) {
		t.Fatalf("%s was refused under %q, want %q: %s", tc.name, refused.Code, tc.code, rec.Body.String())
	}

	return refused, rec.Body.String()
}

// TestAPortTakenDoesNotTellATokenThatCannotReadWhoHoldsIt is the way round the
// GET of the Hosts and the local forwards: a token made without read asked for
// a port another Host opens and was told the address of that Host, and of a
// local forward the target it reaches, in the sentence, the args and the data
// of the refusal. The status and the code stay what they are, and the Host is
// named by its id, which a change of the proxy or the forward is made on.
func TestAPortTakenDoesNotTellATokenThatCannotReadWhoHoldsIt(t *testing.T) {
	s := newPortTakenServer(t)
	noRead := s.token(t, TokenScopeHosts, TokenScopeTunnels, TokenScopeSettings, TokenScopeTransfer)

	for _, tc := range portTakenCases {
		refused, body := runPortTakenCase(t, s, tc, noRead)

		for _, value := range []string{storedHostAddress, storedSocksHostAddress, storedForwardTarget} {
			if strings.Contains(body, value) {
				t.Errorf("%s tells a token without read %q: %s", tc.name, value, body)
			}
		}

		if refused.Args["host"] != tc.holder || !strings.Contains(refused.Error, "Host "+tc.holder) {
			t.Errorf("%s names the Host %q in %q, want %q", tc.name, refused.Args["host"], refused.Error, tc.holder)
		}

		if strings.Contains(refused.Error, "{") {
			t.Errorf("%s says %q", tc.name, refused.Error)
		}

		if tc.target != "" {
			if refused.Args["target"] != withheldTargetText || refused.Args["target_code"] != withheldTargetCode ||
				!strings.Contains(refused.Error, withheldTargetText) {
				t.Errorf("%s names the target %q under %q in %q, want %q under %q", tc.name, refused.Args["target"],
					refused.Args["target_code"], refused.Error, withheldTargetText, withheldTargetCode)
			}
		} else if _, named := refused.Args["target_code"]; named {
			t.Errorf("%s names a target it has not got: %v", tc.name, refused.Args)
		}

		if !tc.data {
			continue
		}

		var data apiPortTaken

		err := json.Unmarshal(refused.Data, &data)
		if err != nil {
			t.Fatalf("failed to decode the data of %s %s: %v", tc.name, refused.Data, err)
		}

		if tc.target != "" {
			want := apiPortHolder{Number: 1, HostID: 1, LocalPort: storedForwardPort}
			if data.LocalForward != want || data.SocksHost != nil {
				t.Errorf("%s carries %+v, want the local forward %+v alone", tc.name, data, want)
			}
		} else {
			want := apiPortSocksHolder{HostID: 2, SocksPort: storedSocksPort}
			if data.SocksHost == nil || *data.SocksHost != want || data.LocalForward != (apiPortHolder{}) {
				t.Errorf("%s carries %+v, want the proxy %+v alone", tc.name, data, want)
			}
		}

		if data.SuggestedPort == 0 {
			t.Errorf("%s suggests no port: %s", tc.name, refused.Data)
		}
	}
}

// TestAPortTakenTellsAReaderWhoHoldsIt holds a session and a token made with
// read to the refusal they had, which is what the screen offers to move one of
// the two from.
func TestAPortTakenTellsAReaderWhoHoldsIt(t *testing.T) {
	for _, caller := range []string{"session", "token with read"} {
		t.Run(caller, func(t *testing.T) {
			s := newPortTakenServer(t)

			token := ""
			if caller != "session" {
				token = s.token(t, TokenScopeRead, TokenScopeHosts, TokenScopeTunnels, TokenScopeSettings,
					TokenScopeTransfer)
			}

			for _, tc := range portTakenCases {
				refused, _ := runPortTakenCase(t, s, tc, token)

				if refused.Args["host"] != tc.address || !strings.Contains(refused.Error, tc.address) {
					t.Errorf("%s names the Host %q in %q to the %s, want %q", tc.name, refused.Args["host"],
						refused.Error, caller, tc.address)
				}

				if refused.Args["target"] != tc.target || refused.Args["target_code"] != "" {
					t.Errorf("%s names the target %q under %q to the %s, want %q", tc.name, refused.Args["target"],
						refused.Args["target_code"], caller, tc.target)
				}

				if !tc.data {
					continue
				}

				var data apiPortTaken

				err := json.Unmarshal(refused.Data, &data)
				if err != nil {
					t.Fatalf("failed to decode the data of %s %s: %v", tc.name, refused.Data, err)
				}

				if tc.target != "" {
					want := apiPortHolder{Number: 1, HostID: 1, HostAddress: storedHostAddress,
						LocalPort: storedForwardPort, TargetAddress: storedForwardTarget, TargetPort: 3306}
					if data.LocalForward != want {
						t.Errorf("%s carries %+v to the %s, want %+v", tc.name, data.LocalForward, caller, want)
					}
				} else {
					want := apiPortSocksHolder{HostID: 2, HostAddress: storedSocksHostAddress, SocksPort: storedSocksPort}
					if data.SocksHost == nil || *data.SocksHost != want {
						t.Errorf("%s carries %+v to the %s, want %+v", tc.name, data.SocksHost, caller, want)
					}
				}
			}
		})
	}
}

// storedJumpHostAddress is the Host the delete below is asked for, which the
// Host of newChangeAnswerServer goes through.
const storedJumpHostAddress = "203.0.113.43"

// jumpUsedRefusal sends the delete of a Host that the first Host goes through,
// and answers the refusal and the body it was read from.
func jumpUsedRefusal(t *testing.T, token string) (portTakenRefusal, []jumpUser, string) {
	t.Helper()

	s := newChangeAnswerServer(t)

	jump := models.Host{Address: storedJumpHostAddress, Port: 22, User: storedHostUser, Enabled: true}

	err := s.install.db.Create(&jump).Error
	if err != nil {
		t.Fatalf("failed to create the jump host: %v", err)
	}

	err = s.install.db.Create(&models.HostJump{HostID: 1, Seq: 1, JumpHostID: jump.ID}).Error
	if err != nil {
		t.Fatalf("failed to put the jump host on the route of the Host: %v", err)
	}

	if token != "" {
		token = s.token(t, strings.Split(token, ",")...)
	}

	rec := s.send(http.MethodDelete, "/api/host/2", "", token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("the delete of a jump host answered %d, want 409: %s", rec.Code, rec.Body.String())
	}

	var refused portTakenRefusal

	err = json.Unmarshal(rec.Body.Bytes(), &refused)
	if err != nil {
		t.Fatalf("failed to decode the refusal %q: %v", rec.Body.String(), err)
	}

	if refused.Success || refused.Code != string(errHostDeleteUsedAsJump) {
		t.Fatalf("the delete of a jump host was refused under %q, want %q: %s", refused.Code,
			errHostDeleteUsedAsJump, rec.Body.String())
	}

	var users []jumpUser

	err = json.Unmarshal(refused.Data, &users)
	if err != nil {
		t.Fatalf("failed to decode the data of the refusal %s: %v", refused.Data, err)
	}

	return refused, users, rec.Body.String()
}

// What a token that cannot read is told in place of the addresses of the
// Hosts a delete is refused over, and the sentence it is told, written out as
// strings for the reason withheldTargetText is.
const (
	withheldJumpUsersCode     = "host.delete.addresses_withheld"
	withheldJumpUsersText     = "whose addresses are not shown to a token made without the read scope"
	withheldJumpUsersSentence = "The Host was not deleted: the Hosts " + withheldJumpUsersText +
		" (id 1) use it as a jump host. Take it off those routes first"
)

// TestADeleteRefusedOverAJumpRouteDoesNotTellATokenThatCannotReadWhoUsesIt is
// the same way round GET /api/host as a port taken: a token made without read
// asked to delete a Host and was told the address and the SSH port of every
// Host whose route goes through it. It is told their ids, under the same code
// and status, and the sentence names each id once, with a phrase where the
// addresses would be.
func TestADeleteRefusedOverAJumpRouteDoesNotTellATokenThatCannotReadWhoUsesIt(t *testing.T) {
	refused, users, body := jumpUsedRefusal(t, TokenScopeHosts)

	if strings.Contains(body, storedHostAddress) {
		t.Errorf("the refusal tells a token without read %q: %s", storedHostAddress, body)
	}

	if refused.Args["host_ids"] != "1" || refused.Args["hosts"] != withheldJumpUsersText ||
		refused.Args["hosts_code"] != withheldJumpUsersCode {
		t.Errorf("the refusal names the Hosts %v, want the id 1 and the phrase %q under %q",
			refused.Args, withheldJumpUsersText, withheldJumpUsersCode)
	}

	if refused.Error != withheldJumpUsersSentence || strings.Count(refused.Error, "1") != 1 {
		t.Errorf("the refusal reads %q, want %q, which names the id once", refused.Error,
			withheldJumpUsersSentence)
	}

	want := []jumpUser{{ID: 1}}
	if len(users) != 1 || users[0] != want[0] {
		t.Errorf("the refusal carries %+v, want %+v", users, want)
	}
}

// TestADeleteRefusedOverAJumpRouteTellsAReaderWhoUsesIt holds a session and a
// token made with read to the refusal they had, which the screen points at the
// rows with.
func TestADeleteRefusedOverAJumpRouteTellsAReaderWhoUsesIt(t *testing.T) {
	for _, caller := range []string{"session", "token with read"} {
		t.Run(caller, func(t *testing.T) {
			token := ""
			if caller != "session" {
				token = TokenScopeRead + "," + TokenScopeHosts
			}

			refused, users, _ := jumpUsedRefusal(t, token)

			if refused.Args["hosts"] != storedHostAddress+":22" || refused.Args["host_ids"] != "1" ||
				!strings.Contains(refused.Error, storedHostAddress) {
				t.Errorf("the refusal names the Hosts %v in %q to the %s", refused.Args, refused.Error, caller)
			}

			want := jumpUser{ID: 1, Address: storedHostAddress, Port: 22}
			if len(users) != 1 || users[0] != want {
				t.Errorf("the refusal carries %+v to the %s, want %+v", users, caller, want)
			}
		})
	}
}
