package main

import (
	"path/filepath"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/models"
)

// newTestCipher returns a cipher over a key that no other test shares, so two
// of them stand for two different key files.
func newTestCipher(t *testing.T) *crypto.Cipher {
	t.Helper()

	key, err := crypto.LoadOrCreateKey(filepath.Join(t.TempDir(), "tunnel-manager.key"))
	if err != nil {
		t.Fatalf("failed to create a key: %v", err)
	}

	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("failed to create a cipher: %v", err)
	}

	return cipher
}

// encryptedWith returns plaintext sealed with cipher.
func encryptedWith(t *testing.T, cipher *crypto.Cipher, plaintext string) string {
	t.Helper()

	encrypted, err := cipher.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("failed to encrypt: %v", err)
	}

	return encrypted
}

func TestCheckStoredPasswordsReportsAWrongKeyWhenNoPasswordOpens(t *testing.T) {
	stored := newTestCipher(t)
	inUse := newTestCipher(t)

	hosts := []models.Host{
		{ID: 1, Address: "192.0.2.1", Password: encryptedWith(t, stored, "test-password")},
		{ID: 2, Address: "192.0.2.2", Password: encryptedWith(t, stored, "test-password-2")},
		{ID: 3, Address: "192.0.2.3", Password: "plain"},
	}

	check := checkStoredPasswords(hosts, inUse)

	if check.decrypted != 0 {
		t.Fatalf("%d passwords opened with a key that sealed none of them", check.decrypted)
	}
	if len(check.hostsThatDoNotOpen) != 2 {
		t.Fatalf("%d Hosts were reported as not opening, want 2", len(check.hostsThatDoNotOpen))
	}
	if check.notEncrypted != 1 {
		t.Fatalf("%d passwords were reported as never encrypted, want 1", check.notEncrypted)
	}
	if check.markedNotOpened != 2 {
		t.Fatalf("%d of the passwords that do not open were reported as marked, want 2", check.markedNotOpened)
	}
	if !check.keyIsWrong() {
		t.Fatal("a key that opens none of the encrypted passwords was not reported as the wrong one")
	}
}

func TestCheckStoredPasswordsAcceptsTheKeyWhenOnePasswordOpens(t *testing.T) {
	inUse := newTestCipher(t)
	other := newTestCipher(t)

	hosts := []models.Host{
		{ID: 1, Address: "192.0.2.1", Password: encryptedWith(t, inUse, "test-password")},
		{ID: 2, Address: "192.0.2.2", Password: encryptedWith(t, other, "test-password-2")},
	}

	check := checkStoredPasswords(hosts, inUse)

	if check.decrypted != 1 {
		t.Fatalf("%d passwords opened, want 1", check.decrypted)
	}
	if len(check.hostsThatDoNotOpen) != 1 || check.hostsThatDoNotOpen[0] != 2 {
		t.Fatalf("the Hosts that do not open were reported as %v, want [2]", check.hostsThatDoNotOpen)
	}

	// One password that opens proves the key is the one in use, so the row that
	// does not open is a fault of that row and must not stop the startup. A
	// value that was never encrypted but happens to look encrypted lands here,
	// and refusing to start over it would take the service down for good.
	if check.keyIsWrong() {
		t.Fatal("a key that opens a stored password was reported as the wrong one")
	}
}

func TestCheckStoredPasswordsHasNothingToCheckWithoutCipherText(t *testing.T) {
	inUse := newTestCipher(t)

	cases := map[string][]models.Host{
		"no hosts at all": nil,
		"every password stored before encryption": {
			{ID: 1, Address: "192.0.2.1", Password: "test-password"},
			{ID: 2, Address: "192.0.2.2", Password: "test-password-2"},
		},
	}

	for name, hosts := range cases {
		t.Run(name, func(t *testing.T) {
			check := checkStoredPasswords(hosts, inUse)

			if len(check.hostsThatDoNotOpen) != 0 {
				t.Fatalf("%d Hosts were reported as not opening, want 0", len(check.hostsThatDoNotOpen))
			}
			if check.notEncrypted != len(hosts) {
				t.Fatalf("%d of %d passwords were reported as never encrypted", check.notEncrypted, len(hosts))
			}
			if check.keyIsWrong() {
				t.Fatal("the key was reported as the wrong one although no password is encrypted")
			}
		})
	}
}

func TestCheckStoredPasswordsAcceptsTheKeyWhenNothingCarriesTheMarker(t *testing.T) {
	inUse := newTestCipher(t)

	// A deployment upgraded from before passwords were encrypted holds nothing
	// but plaintext. One of them is spelled in base64 characters and is long
	// enough to hold a nonce and a tag, which is all an unmarked value needs to
	// look encrypted, so Decrypt reports it as one that does not open.
	hosts := []models.Host{
		{ID: 1, Address: "192.0.2.1", Password: "test-password"},
		{ID: 2, Address: "192.0.2.2", Password: "YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoxMjM0"},
		{ID: 3, Address: "192.0.2.3", Password: "test-password-3"},
	}

	check := checkStoredPasswords(hosts, inUse)

	if check.decrypted != 0 {
		t.Fatalf("%d passwords opened although none is encrypted", check.decrypted)
	}
	if len(check.hostsThatDoNotOpen) != 1 || check.hostsThatDoNotOpen[0] != 2 {
		t.Fatalf("the Hosts that do not open were reported as %v, want [2]", check.hostsThatDoNotOpen)
	}
	if check.markedNotOpened != 0 {
		t.Fatalf("%d passwords were reported as marked although none was encrypted by this package",
			check.markedNotOpened)
	}

	// Nothing carries the marker, so nothing says the key is the wrong one, and
	// stopping here would take down every deployment that still holds a
	// plaintext password of that shape, with no API left to set it again.
	if check.keyIsWrong() {
		t.Fatal("the key was reported as the wrong one although no stored password is marked as encrypted")
	}
}

// TestCheckStoredPasswordsReportsAWrongKeyWhenNoPrivateKeyOpens covers an
// installation whose Hosts carry a private key and no password. The key and its
// passphrase are sealed with the same encryption key the password is, so a key
// file that opens none of them is the wrong one in the same way, and a check
// that read the password alone would find nothing to check and let it start.
func TestCheckStoredPasswordsReportsAWrongKeyWhenNoPrivateKeyOpens(t *testing.T) {
	stored := newTestCipher(t)
	inUse := newTestCipher(t)

	hosts := []models.Host{
		{ID: 1, Address: "192.0.2.1", PrivateKey: encryptedWith(t, stored, "test-private-key")},
		{
			ID:            2,
			Address:       "192.0.2.2",
			PrivateKey:    encryptedWith(t, stored, "test-private-key-2"),
			KeyPassphrase: encryptedWith(t, stored, "test-passphrase"),
		},
	}

	check := checkStoredPasswords(hosts, inUse)

	if check.decrypted != 0 {
		t.Fatalf("%d Hosts opened with a key that sealed none of their values", check.decrypted)
	}
	if len(check.hostsThatDoNotOpen) != 2 {
		t.Fatalf("the Hosts that do not open were reported as %v, want [1 2]", check.hostsThatDoNotOpen)
	}
	if check.markedNotOpened != 2 {
		t.Fatalf("%d of the Hosts that do not open were reported as marked, want 2", check.markedNotOpened)
	}
	if !check.keyIsWrong() {
		t.Fatal("a key that opens none of the sealed private keys was not reported as the wrong one")
	}
}

// TestCheckStoredPasswordsReadsEverySealedValueOfAHost pins which values of a
// Host the check reads: the password, the private key and the passphrase. A
// value that opens is proof of the key whichever of the three it is, and one
// that does not open puts its Host among those reported whichever it is.
func TestCheckStoredPasswordsReadsEverySealedValueOfAHost(t *testing.T) {
	inUse := newTestCipher(t)
	other := newTestCipher(t)

	cases := []struct {
		name         string
		host         models.Host
		opens        bool
		doesNotOpen  bool
		markedFailed bool
	}{
		{
			name:  "a private key that opens",
			host:  models.Host{ID: 1, PrivateKey: encryptedWith(t, inUse, "test-private-key")},
			opens: true,
		},
		{
			name: "a passphrase that opens beside a key that opens",
			host: models.Host{
				ID:            1,
				PrivateKey:    encryptedWith(t, inUse, "test-private-key"),
				KeyPassphrase: encryptedWith(t, inUse, "test-passphrase"),
			},
			opens: true,
		},
		{
			name: "a passphrase that does not open beside a key that opens",
			host: models.Host{
				ID:            1,
				PrivateKey:    encryptedWith(t, inUse, "test-private-key"),
				KeyPassphrase: encryptedWith(t, other, "test-passphrase"),
			},
			opens:        true,
			doesNotOpen:  true,
			markedFailed: true,
		},
		{
			name: "a password that opens beside a private key that does not",
			host: models.Host{
				ID:         1,
				Password:   encryptedWith(t, inUse, "test-password"),
				PrivateKey: encryptedWith(t, other, "test-private-key"),
			},
			opens:        true,
			doesNotOpen:  true,
			markedFailed: true,
		},
		{
			// A key put into the row by hand is used as it stands, so it is
			// neither proof of the key nor a value that does not open.
			name: "a private key stored in the clear",
			host: models.Host{ID: 1, PrivateKey: "-----BEGIN TEST KEY-----\nnot base64\n-----END TEST KEY-----"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			check := checkStoredPasswords([]models.Host{tc.host}, inUse)

			if (check.decrypted == 1) != tc.opens {
				t.Errorf("%d Hosts were counted as opening, want opening %v", check.decrypted, tc.opens)
			}
			if (len(check.hostsThatDoNotOpen) == 1) != tc.doesNotOpen {
				t.Errorf("the Hosts that do not open were reported as %v, want not opening %v",
					check.hostsThatDoNotOpen, tc.doesNotOpen)
			}
			if (check.markedNotOpened == 1) != tc.markedFailed {
				t.Errorf("%d Hosts were counted as holding a marked value that does not open, want %v",
					check.markedNotOpened, tc.markedFailed)
			}
			if check.keyIsWrong() {
				t.Fatal("the key was reported as the wrong one although it opens a value or none is marked")
			}
		})
	}
}
