package api

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/tlsserve"
)

// certificateKeyPassphrase is what the keys in these tests are locked with. It
// locks keys made for the test and nothing else.
const certificateKeyPassphrase = "not-a-real-passphrase"

// ecKeyOf is the ECDSA key inside the PKCS#8 block a testPair carries.
func ecKeyOf(t *testing.T, keyPEM string) *ecdsa.PrivateKey {
	t.Helper()

	block, _ := pem.Decode([]byte(keyPEM))
	if block == nil {
		t.Fatalf("no PEM block in the key of the pair")
	}

	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("the key of the pair cannot be parsed: %v", err)
	}

	ec, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		t.Fatalf("the key of the pair is a %T, want ECDSA", key)
	}

	return ec
}

// lockLegacy is the key of the pair as an EC PRIVATE KEY block of the old
// OpenSSL format under the cipher given, which is what openssl pkey
// -traditional writes. It is made here rather than with openssl so that the
// test runs on a machine without it.
func lockLegacy(t *testing.T, keyPEM string, alg x509.PEMCipher) string {
	t.Helper()

	der, err := x509.MarshalECPrivateKey(ecKeyOf(t, keyPEM))
	if err != nil {
		t.Fatalf("failed to encode the key: %v", err)
	}

	block, err := x509.EncryptPEMBlock(rand.Reader, "EC PRIVATE KEY", der, //nolint:staticcheck // The format under test.
		[]byte(certificateKeyPassphrase), alg)
	if err != nil {
		t.Fatalf("failed to lock the key: %v", err)
	}

	return string(pem.EncodeToMemory(block))
}

// lockPKCS8 is the key of the pair as openssl pkey -aes256 writes it, PKCS#8
// under PBES2. It is empty on a machine without openssl.
func lockPKCS8(t *testing.T, keyPEM string) string {
	t.Helper()

	_, err := exec.LookPath("openssl")
	if err != nil {
		return ""
	}

	dir := t.TempDir()

	err = os.WriteFile(filepath.Join(dir, "plain.pem"), []byte(keyPEM), 0o600)
	if err != nil {
		t.Fatalf("writing the key for openssl: %v", err)
	}

	cmd := exec.Command("openssl", "pkey", "-in", "plain.pem", "-aes256",
		"-passout", "pass:"+certificateKeyPassphrase, "-out", "locked.pem")
	cmd.Dir = dir

	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("openssl pkey: %v\n%s", err, output)
	}

	locked, err := os.ReadFile(filepath.Join(dir, "locked.pem"))
	if err != nil {
		t.Fatalf("reading what openssl wrote: %v", err)
	}

	return string(locked)
}

// installLockedBody is a registration of a locked key. passphrase is left out
// of the body when it is nil, the way a script that does not know of it sends
// one.
func installLockedBody(certPEM string, keyPEM string, passphrase *string, withPassword bool) string {
	body := map[string]string{"cert_pem": certPEM, "key_pem": keyPEM}

	if passphrase != nil {
		body["key_passphrase"] = *passphrase
	}

	if withPassword {
		body["account_password"] = testPassword
	}

	encoded, _ := json.Marshal(body)

	return string(encoded)
}

// refusalCodeOf is the error_code of an answer.
func refusalCodeOf(t *testing.T, body []byte) string {
	t.Helper()

	var answer struct {
		Code string `json:"error_code"`
	}

	err := json.Unmarshal(body, &answer)
	if err != nil {
		t.Fatalf("the answer is not JSON: %v, body %q", err, body)
	}

	return answer.Code
}

// TestInstallOpensALockedKeyWithItsPassphrase is the registration of a key
// that is protected by a passphrase: the right one stores the key as it opened
// and serves it, a missing one and a wrong one are refused under codes of
// their own and change nothing, and neither the passphrase nor the key that
// opened reaches the answer.
func TestInstallOpensALockedKeyWithItsPassphrase(t *testing.T) {
	now := time.Now()

	type locked struct {
		name string
		pair testPair
		key  string
	}

	var cases []locked

	legacyPair := issuedPair(t, now)
	cases = append(cases, locked{"the old format under AES-256-CBC", legacyPair,
		lockLegacy(t, legacyPair.keyPEM, x509.PEMCipherAES256)})

	pkcs8Pair := issuedPair(t, now)
	if key := lockPKCS8(t, pkcs8Pair.keyPEM); key != "" {
		cases = append(cases, locked{"PKCS#8 from openssl pkey -aes256", pkcs8Pair, key})
	} else {
		t.Log("openssl is not installed, so the PKCS#8 key openssl locks is not tried here")
	}

	right := certificateKeyPassphrase
	wrong := certificateKeyPassphrase + "-wrong"
	empty := ""

	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			refusals := []struct {
				name       string
				passphrase *string
				code       errorCode
			}{
				{"no key_passphrase at all", nil, errCertificateKeyPassphraseRequired},
				{"an empty key_passphrase", &empty, errCertificateKeyPassphraseRequired},
				{"a key_passphrase that does not open the key", &wrong, errCertificateKeyPassphraseWrong},
			}

			h, db, cipher, holder, _ := newCertificateHandler(t)
			before := fingerprintOf(t, holder.Current())

			for _, refusal := range refusals {
				rec := certificateRequest(t, h, http.MethodPut,
					installLockedBody(one.pair.certPEM, one.key, refusal.passphrase, true))
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("%s: the answer is %d, want 400. Body: %s", refusal.name, rec.Code, rec.Body.String())
				}
				if got := refusalCodeOf(t, rec.Body.Bytes()); got != string(refusal.code) {
					t.Errorf("%s: the refusal is under %q, want %q", refusal.name, got, refusal.code)
				}
				if fingerprintOf(t, holder.Current()) != before {
					t.Fatalf("%s: a refused key was put in front of the clients anyway", refusal.name)
				}
			}

			// The password of the account is asked for before the key is
			// looked at, the same as for a key that is not locked.
			rec := certificateRequest(t, h, http.MethodPut,
				installLockedBody(one.pair.certPEM, one.key, &right, false))
			if got := refusalCodeOf(t, rec.Body.Bytes()); got != string(errCertificateAccountPasswordRequired) {
				t.Errorf("without account_password the refusal is under %q, want %q",
					got, errCertificateAccountPasswordRequired)
			}

			rec = certificateRequest(t, h, http.MethodPut,
				installLockedBody(one.pair.certPEM, one.key, &right, true))
			if rec.Code != http.StatusOK {
				t.Fatalf("the right passphrase is answered %d, want 200. Body: %s", rec.Code, rec.Body.String())
			}

			if strings.Contains(rec.Body.String(), certificateKeyPassphrase) ||
				strings.Contains(rec.Body.String(), "PRIVATE KEY") {
				t.Error("the answer carries the passphrase or a private key")
			}

			if fingerprintOf(t, holder.Current()) != one.pair.fingerprint {
				t.Error("the certificate whose key was opened is not the one being served")
			}

			var row tlsserve.Certificate

			err := db.First(&row, 1).Error
			if err != nil {
				t.Fatalf("reading the stored certificate: %v", err)
			}

			if strings.Contains(row.KeyPEM, certificateKeyPassphrase) {
				t.Error("the passphrase is in the database")
			}

			opened, err := cipher.Decrypt(row.KeyPEM)
			if err != nil {
				t.Fatalf("the stored private key does not open: %v", err)
			}

			block, _ := pem.Decode([]byte(opened))
			if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 {
				t.Fatalf("the stored key is not an unlocked PKCS#8 block: %q", opened)
			}
			if !ecKeyOf(t, opened).Equal(ecKeyOf(t, one.pair.keyPEM)) {
				t.Error("the stored key is not the key that was locked")
			}

			// The next startup reads the key back with no passphrase, which is
			// what says it was stored opened.
			_, info, err := tlsserve.LoadOrCreate(db, cipher, time.Now())
			if err != nil {
				t.Fatalf("LoadOrCreate after the install: %v", err)
			}
			if info.Created || info.Fingerprint != one.pair.fingerprint {
				t.Errorf("the startup after the install serves %s (made: %v, %s), want %s",
					info.Fingerprint, info.Created, info.Reason, one.pair.fingerprint)
			}
		})
	}
}

// TestInstallRefusesALockItDoesNotOpen is a key locked a way this server does
// not open. It is refused for that, with what to do about it, and not asked
// for a passphrase that would not help.
func TestInstallRefusesALockItDoesNotOpen(t *testing.T) {
	pair := issuedPair(t, time.Now())
	key := lockLegacy(t, pair.keyPEM, x509.PEMCipher3DES)
	right := certificateKeyPassphrase

	h, _, _, holder, _ := newCertificateHandler(t)
	before := fingerprintOf(t, holder.Current())

	rec := certificateRequest(t, h, http.MethodPut, installLockedBody(pair.certPEM, key, &right, true))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("the answer is %d, want 400. Body: %s", rec.Code, rec.Body.String())
	}
	if got := refusalCodeOf(t, rec.Body.Bytes()); got != string(errCertificateInstallRefused) {
		t.Errorf("the refusal is under %q, want %q", got, errCertificateInstallRefused)
	}

	_, failure, _ := decodeCertificateAnswer(t, rec)
	if !strings.Contains(failure, "DES-EDE3-CBC") || !strings.Contains(failure, "openssl pkey") {
		t.Errorf("the refusal reads %q, want it to name the cipher and give the openssl line", failure)
	}

	if fingerprintOf(t, holder.Current()) != before {
		t.Error("a refused key was put in front of the clients anyway")
	}
}
