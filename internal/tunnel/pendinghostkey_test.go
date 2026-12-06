package tunnel

import (
	"net"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
)

// TestAHandshakeBuiltBeforeAnApprovalLeavesNoKeyWaiting is a handshake that
// was built on the trust a Host carried before somebody approved a key, and
// that reaches its host key check after the approval was saved. The callback
// still holds the old trust and refuses, which the reconcile pass answers by
// building the tunnel again. What it must not do is write the key it was shown
// back as the one waiting: that is the key the approval just made trusted, and
// a row holding the same key under both columns shows an answered question as
// an open one, on the list of changed keys as a key compared with itself.
//
// The other cases are the writes the callback is there for, which the
// condition on the trust must leave as they were: a Host never approved, a
// Host trusted on another key, and a row written before the column existed,
// which holds NULL rather than the empty string.
func TestAHandshakeBuiltBeforeAnApprovalLeavesNoKeyWaiting(t *testing.T) {
	key := testHostKey(t)
	presented := MarshalHostKey(key)
	other := MarshalHostKey(testHostKey(t))

	cases := []struct {
		name string
		// built is the trust the handshake was built on, and stored the
		// trust the row carries when the server answers.
		built  string
		stored string
		null   bool
		// wantPending is what the row is to carry as the key waiting.
		wantPending string
		wantStatus  string
	}{
		{"the presented key was approved on a Host that carried none",
			"", presented, false, "", StatusHostKeyUnapproved},
		{"the presented key was approved in place of another one",
			other, presented, false, "", StatusHostKeyMismatch},
		{"a Host that carries no approved key",
			"", "", false, presented, StatusHostKeyUnapproved},
		{"a Host whose trust column was never written",
			"", "", true, presented, StatusHostKeyUnapproved},
		{"a Host that is trusted on another key",
			other, other, false, presented, StatusHostKeyMismatch},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newSingleConnDB(t)

			err := db.AutoMigrate(&models.Host{})
			if err != nil {
				t.Fatalf("failed to migrate: %v", err)
			}

			m, err := NewManager(db, zap.NewNop(), newTestCipher(t), 1)
			if err != nil {
				t.Fatalf("failed to create manager: %v", err)
			}

			host := &models.Host{Address: "127.0.0.1", Port: 22, User: "user",
				HostKey: tc.built, PendingHostKey: presented, Enabled: true}

			err = db.Create(host).Error
			if err != nil {
				t.Fatalf("failed to create the Host: %v", err)
			}

			callback := m.hostKeyCallback(host)

			if tc.stored != tc.built {
				err = db.Model(&models.Host{}).Where("id = ?", host.ID).
					Updates(map[string]interface{}{"host_key": tc.stored, "pending_host_key": ""}).Error
				if err != nil {
					t.Fatalf("failed to approve the key: %v", err)
				}
			} else {
				err = db.Model(&models.Host{}).Where("id = ?", host.ID).
					Update("pending_host_key", "").Error
				if err != nil {
					t.Fatalf("failed to clear the key waiting: %v", err)
				}
			}

			if tc.null {
				err = db.Exec("UPDATE hosts SET host_key = NULL WHERE id = ?", host.ID).Error
				if err != nil {
					t.Fatalf("failed to set the trust column to NULL: %v", err)
				}
			}

			refusal := hostKeyRefusal(callback("127.0.0.1:22", &net.TCPAddr{}, key))
			if refusal == nil {
				t.Fatal("the callback let through a key the handshake was not built to trust")
			}
			if refusal.Status != tc.wantStatus {
				t.Fatalf("the refusal carries the status %q, want %q", refusal.Status, tc.wantStatus)
			}

			var row models.Host
			err = db.First(&row, host.ID).Error
			if err != nil {
				t.Fatalf("failed to read the Host back: %v", err)
			}

			if row.PendingHostKey != tc.wantPending {
				t.Fatalf("the key waiting is %q, want %q (trusted %q)",
					row.PendingHostKey, tc.wantPending, row.HostKey)
			}
			if row.HostKey != tc.stored {
				t.Fatalf("the trusted key is %q, want %q", row.HostKey, tc.stored)
			}
		})
	}
}

// TestAHandshakeToTheOldAddressOfAMovedHostLeavesNoKeyWaiting is a handshake
// that was built on the address and the port a Host had before it was moved,
// and that reaches its host key check after the move was saved. The move took
// the key waiting away, and the key this handshake was shown came from the
// server at the old address: written after the move it would be shown and
// approved as the key of the server at the new one. The row the handshake was
// built on, left where it was, still takes the key.
func TestAHandshakeToTheOldAddressOfAMovedHostLeavesNoKeyWaiting(t *testing.T) {
	key := testHostKey(t)
	presented := MarshalHostKey(key)

	cases := []struct {
		name string
		// moved is what the row is changed to after the handshake was built,
		// nil for a row left where it was.
		moved       map[string]interface{}
		wantPending string
	}{
		{"the address was moved", map[string]interface{}{"address": "198.51.100.7"}, ""},
		{"the SSH port was moved", map[string]interface{}{"port": 2222}, ""},
		{"the Host was left where it was", nil, presented},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newSingleConnDB(t)

			err := db.AutoMigrate(&models.Host{})
			if err != nil {
				t.Fatalf("failed to migrate: %v", err)
			}

			m, err := NewManager(db, zap.NewNop(), newTestCipher(t), 1)
			if err != nil {
				t.Fatalf("failed to create manager: %v", err)
			}

			host := &models.Host{Address: "192.0.2.1", Port: 22, User: "user", Enabled: true}

			err = db.Create(host).Error
			if err != nil {
				t.Fatalf("failed to create the Host: %v", err)
			}

			callback := m.hostKeyCallback(host)

			if tc.moved != nil {
				err = db.Model(&models.Host{}).Where("id = ?", host.ID).Updates(tc.moved).Error
				if err != nil {
					t.Fatalf("failed to move the Host: %v", err)
				}
			}

			refusal := hostKeyRefusal(callback("192.0.2.1:22", &net.TCPAddr{}, key))
			if refusal == nil {
				t.Fatal("the callback let through a key the handshake was not built to trust")
			}
			if refusal.Status != StatusHostKeyUnapproved {
				t.Fatalf("the refusal carries the status %q, want %q", refusal.Status, StatusHostKeyUnapproved)
			}

			var row models.Host
			err = db.First(&row, host.ID).Error
			if err != nil {
				t.Fatalf("failed to read the Host back: %v", err)
			}

			if row.PendingHostKey != tc.wantPending {
				t.Fatalf("the key waiting is %q, want %q (at %s:%d)",
					row.PendingHostKey, tc.wantPending, row.Address, row.Port)
			}
		})
	}
}
