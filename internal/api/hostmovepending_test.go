package api

import (
	"net/http"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// TestUpdateHostTakesTheKeyWaitingAwayWhenItMovesTheHost covers the key a
// server presented at the address, the port and the route a Host had before a
// move. It was shown by the server that was there, and left in place it would
// be put on the screen as the question about whatever answers at the new
// address, and approved there on the session alone. The move takes it away in
// the same write, on a Host that trusts no key and on one whose trusted key a
// server refused.
func TestUpdateHostTakesTheKeyWaitingAwayWhenItMovesTheHost(t *testing.T) {
	trusted, _ := newHostKey(t)

	untrusted := storedHost()

	withKey := storedHost()
	withKey.HostKey = trusted

	for _, base := range []struct {
		name string
		host models.Host
	}{
		{"a Host that trusts no key", untrusted},
		{"a Host trusted on another key", withKey},
	} {
		for _, move := range hostMoves {
			t.Run(base.name+", "+move.name, func(t *testing.T) {
				waiting, _ := newHostKey(t)

				host := base.host
				host.PendingHostKey = waiting

				db := newHostMoveDB(t, host, nil)

				rec, _ := updateHostOn(t, db,
					`{`+move.field+`,"account_password":"`+hostKeyAccountPassword+`"}`)

				if rec.Code != http.StatusOK {
					t.Fatalf("PUT /api/host/1 = %d, want %d, body: %s", rec.Code, http.StatusOK,
						rec.Body.String())
				}

				stored, route := storedHostAndRoute(t, db)
				if !move.moved(stored, route) {
					t.Fatalf("the move was not stored: %+v, route %v", stored, route)
				}

				if stored.PendingHostKey != "" {
					t.Errorf("the moved Host still holds %q waiting, the key the server at the old "+
						"address presented, want none", stored.PendingHostKey)
				}
				if stored.HostKey != base.host.HostKey {
					t.Errorf("the trusted key is %q, want %q", stored.HostKey, base.host.HostKey)
				}
			})
		}
	}
}

// TestUpdateHostKeepsTheKeyWaitingWhereNothingMoves is the other side: a
// change that leaves the address, the port and the route where they are,
// including one that sends them back as they are stored, leaves the question
// that is open where it is.
func TestUpdateHostKeepsTheKeyWaitingWhereNothingMoves(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"the description", `{"description":"renamed"}`},
		{"the address, the port and the route sent back as they are",
			`{"address":"192.0.2.1","port":22,"jump_host_ids":[2],"description":"renamed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waiting, _ := newHostKey(t)

			host := storedHost()
			host.PendingHostKey = waiting

			db := newHostMoveDB(t, host, []uint{2})

			rec, _ := updateHostOn(t, db, tc.body)

			if rec.Code != http.StatusOK {
				t.Fatalf("PUT /api/host/1 = %d, want %d, body: %s", rec.Code, http.StatusOK,
					rec.Body.String())
			}

			stored, _ := storedHostAndRoute(t, db)
			if stored.Description != "renamed" {
				t.Fatalf("the change was not stored: %+v", stored)
			}
			if stored.PendingHostKey != waiting {
				t.Errorf("the key waiting is %q, want %q left where it was", stored.PendingHostKey, waiting)
			}
		})
	}
}
