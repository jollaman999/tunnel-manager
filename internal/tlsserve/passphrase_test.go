package tlsserve

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testPassphrase is what every key in these tests is locked with. It locks
// keys made for the test and nothing else.
const testPassphrase = "not-a-real-passphrase"

// opensslKeys runs openssl to make the keys these tests open, so that what is
// opened is what an operator would paste and not what this package's own idea
// of the format produces. A machine without openssl skips the test.
type opensslKeys struct {
	t   *testing.T
	dir string
}

func newOpensslKeys(t *testing.T) opensslKeys {
	t.Helper()

	_, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("openssl is not installed, and the keys this test opens are made with it")
	}

	return opensslKeys{t: t, dir: t.TempDir()}
}

// run runs openssl with args, where every argument that is a bare file name is
// a file in the test directory, and returns the text of the file named out.
func (k opensslKeys) run(out string, args ...string) string {
	k.t.Helper()

	cmd := exec.Command("openssl", args...)
	cmd.Dir = k.dir

	output, err := cmd.CombinedOutput()
	if err != nil {
		k.t.Fatalf("openssl %s: %v\n%s", strings.Join(args, " "), err, output)
	}

	text, err := os.ReadFile(filepath.Join(k.dir, out))
	if err != nil {
		k.t.Fatalf("reading what openssl %s wrote: %v", strings.Join(args, " "), err)
	}

	return string(text)
}

// keyOf parses the one private key in a PEM text that is not locked.
func keyOf(t *testing.T, text string) crypto.PrivateKey {
	t.Helper()

	block, _ := pem.Decode([]byte(text))
	if block == nil {
		t.Fatalf("no PEM block in %q", text)
	}

	var (
		key any
		err error
	)

	switch block.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		t.Fatalf("a %q block is not a key this test reads", block.Type)
	}

	if err != nil {
		t.Fatalf("the %q block cannot be parsed: %v", block.Type, err)
	}

	return key
}

// sameKey reports whether two private keys are the same key.
func sameKey(a crypto.PrivateKey, b crypto.PrivateKey) bool {
	equal, ok := a.(interface{ Equal(crypto.PrivateKey) bool })

	return ok && equal.Equal(b)
}

// TestUnlockKeyOpensWhatOpensslLocked is every lock this server opens, as
// openssl writes it: the right passphrase opens it into the key it was made
// from, a wrong one and a missing one are told apart from each other and from
// a broken file.
func TestUnlockKeyOpensWhatOpensslLocked(t *testing.T) {
	k := newOpensslKeys(t)
	pass := "pass:" + testPassphrase

	// genpkey -aes256 is what a key made locked from the start looks like:
	// PBES2 with PBKDF2 over HMAC-SHA256 and AES-256-CBC. The keys it locks
	// are opened by openssl itself to have the plain one to compare with.
	locked := map[string]string{}
	plain := map[string]string{}

	for _, kind := range []struct {
		name string
		args []string
	}{
		{"ec", []string{"-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-256"}},
		{"rsa", []string{"-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048"}},
		{"ed25519", []string{"-algorithm", "ed25519"}},
	} {
		args := append([]string{"genpkey"}, kind.args...)
		args = append(args, "-aes256", "-pass", pass, "-out", kind.name+"-locked.pem")
		locked[kind.name] = k.run(kind.name+"-locked.pem", args...)
		plain[kind.name] = k.run(kind.name+".pem", "pkey", "-in", kind.name+"-locked.pem",
			"-passin", pass, "-out", kind.name+".pem")
	}

	cases := []struct {
		name   string
		locked string
		plain  string
	}{
		{"PKCS#8, AES-256-CBC and PBKDF2-SHA256 from genpkey, ECDSA", locked["ec"], plain["ec"]},
		{"PKCS#8, AES-256-CBC and PBKDF2-SHA256 from genpkey, RSA", locked["rsa"], plain["rsa"]},
		{"PKCS#8, AES-256-CBC and PBKDF2-SHA256 from genpkey, Ed25519", locked["ed25519"], plain["ed25519"]},
		{
			"PKCS#8, AES-128-CBC and PBKDF2-SHA1",
			k.run("ec-aes128-sha1.pem", "pkcs8", "-topk8", "-in", "ec.pem", "-v2", "aes-128-cbc",
				"-v2prf", "hmacWithSHA1", "-passout", pass, "-out", "ec-aes128-sha1.pem"),
			plain["ec"],
		},
		{
			"PKCS#8, AES-192-CBC and PBKDF2-SHA512",
			k.run("ec-aes192-sha512.pem", "pkcs8", "-topk8", "-in", "ec.pem", "-v2", "aes-192-cbc",
				"-v2prf", "hmacWithSHA512", "-passout", pass, "-out", "ec-aes192-sha512.pem"),
			plain["ec"],
		},
		{
			"PKCS#8, AES-256-CBC and PBKDF2-SHA384",
			k.run("rsa-aes256-sha384.pem", "pkcs8", "-topk8", "-in", "rsa.pem", "-v2", "aes-256-cbc",
				"-v2prf", "hmacWithSHA384", "-passout", pass, "-out", "rsa-aes256-sha384.pem"),
			plain["rsa"],
		},
		{
			"PKCS#8, AES-128-CBC and PBKDF2-SHA224",
			k.run("ed25519-aes128-sha224.pem", "pkcs8", "-topk8", "-in", "ed25519.pem", "-v2", "aes-128-cbc",
				"-v2prf", "hmacWithSHA224", "-passout", pass, "-out", "ed25519-aes128-sha224.pem"),
			plain["ed25519"],
		},
		{
			"the old format, RSA PRIVATE KEY under AES-256-CBC",
			k.run("rsa-traditional.pem", "pkey", "-in", "rsa.pem", "-traditional", "-aes256",
				"-passout", pass, "-out", "rsa-traditional.pem"),
			plain["rsa"],
		},
		{
			"the old format, EC PRIVATE KEY under AES-256-CBC",
			k.run("ec-traditional.pem", "pkey", "-in", "ec.pem", "-traditional", "-aes256",
				"-passout", pass, "-out", "ec-traditional.pem"),
			plain["ec"],
		},
		{
			"the old format, EC PRIVATE KEY under AES-128-CBC",
			k.run("ec-traditional-128.pem", "pkey", "-in", "ec.pem", "-traditional", "-aes128",
				"-passout", pass, "-out", "ec-traditional-128.pem"),
			plain["ec"],
		},
	}

	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			want := keyOf(t, one.plain)

			opened, err := UnlockKey(one.locked, testPassphrase)
			if err != nil {
				t.Fatalf("the right passphrase was refused: %v", err)
			}

			block, _ := pem.Decode([]byte(opened))
			if block == nil || block.Type != "PRIVATE KEY" || len(block.Headers) != 0 {
				t.Fatalf("what came back is not an unlocked PKCS#8 block: %q", opened)
			}
			if !sameKey(keyOf(t, opened), want) {
				t.Error("the right passphrase opened the key into another key than the one it was made from")
			}
			if strings.Contains(opened, testPassphrase) {
				t.Error("the passphrase is in what came back")
			}

			_, err = UnlockKey(one.locked, testPassphrase+"-wrong")
			if !errors.Is(err, ErrKeyPassphraseWrong) {
				t.Errorf("a wrong passphrase came back as %v, want ErrKeyPassphraseWrong", err)
			}

			_, err = UnlockKey(one.locked, "")
			if !errors.Is(err, ErrKeyPassphraseRequired) {
				t.Errorf("no passphrase came back as %v, want ErrKeyPassphraseRequired", err)
			}
		})
	}

	// A key that is not locked is handed back as it is, whatever passphrase
	// came with it.
	for _, name := range []string{"ec", "rsa", "ed25519"} {
		got, err := UnlockKey(plain[name], testPassphrase)
		if err != nil || got != plain[name] {
			t.Errorf("the %s key that is not locked came back as %q, %v, want it as it was", name, got, err)
		}
	}
}

// TestUnlockKeyRefusesLocksItDoesNotOpen is every other lock openssl writes.
// Each is refused for what it is, with the line that turns it into a key this
// server takes, and not answered with a request for a passphrase that would
// not help: the right passphrase is refused the same way.
func TestUnlockKeyRefusesLocksItDoesNotOpen(t *testing.T) {
	k := newOpensslKeys(t)
	pass := "pass:" + testPassphrase

	k.run("ec.pem", "genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-256", "-out", "ec.pem")

	cases := []struct {
		name   string
		locked string
		names  string
	}{
		{
			"PKCS#8 under scrypt",
			k.run("scrypt.pem", "pkcs8", "-topk8", "-in", "ec.pem", "-scrypt", "-passout", pass, "-out", "scrypt.pem"),
			"scrypt",
		},
		{
			"PKCS#8, PBES2 with 3DES",
			k.run("des3.pem", "pkcs8", "-topk8", "-in", "ec.pem", "-v2", "des3", "-passout", pass, "-out", "des3.pem"),
			"3DES",
		},
		{
			"PKCS#8, PBES1",
			k.run("pbes1.pem", "pkcs8", "-topk8", "-in", "ec.pem", "-v1", "PBE-SHA1-3DES", "-passout", pass,
				"-out", "pbes1.pem"),
			"PKCS#12",
		},
		{
			"the old format under 3DES",
			k.run("traditional-des3.pem", "pkey", "-in", "ec.pem", "-traditional", "-des3", "-passout", pass,
				"-out", "traditional-des3.pem"),
			"DES-EDE3-CBC",
		},
	}

	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			for _, passphrase := range []string{testPassphrase, ""} {
				_, err := UnlockKey(one.locked, passphrase)

				var refused *InputError
				if !errors.As(err, &refused) {
					t.Fatalf("the key came back as %v, want a refusal of what was pasted", err)
				}
				if errors.Is(err, ErrKeyPassphraseRequired) || errors.Is(err, ErrKeyPassphraseWrong) {
					t.Fatalf("the key was answered as %q, want it refused for the lock it carries", err)
				}
				if !strings.Contains(err.Error(), one.names) || !strings.Contains(err.Error(), "openssl pkey") {
					t.Errorf("the refusal reads %q, want it to name %q and give the openssl line", err, one.names)
				}
			}
		})
	}
}

// lockPBES2 locks key the way RFC 8018 says, with PBKDF2-SHA256 and
// AES-256-CBC, under the iteration count given. It is how the tests below make
// a key openssl would take too long to, or would not, write.
func lockPBES2(t *testing.T, der []byte, passphrase string, iterations int) string {
	t.Helper()

	salt := make([]byte, 16)
	iv := make([]byte, aes.BlockSize)

	_, _ = rand.Read(salt)
	_, _ = rand.Read(iv)

	padding := aes.BlockSize - len(der)%aes.BlockSize
	padded := append([]byte{}, der...)

	for range padding {
		padded = append(padded, byte(padding))
	}

	// The data is encrypted for real only at a count that is quick to derive.
	// Above it the header alone is what is under test.
	encrypted := make([]byte, len(padded))

	if iterations <= 100_000 {
		key, err := pbkdf2.Key(sha256.New, passphrase, salt, iterations, 32)
		if err != nil {
			t.Fatalf("pbkdf2: %v", err)
		}

		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatalf("aes: %v", err)
		}

		cipher.NewCBCEncrypter(block, iv).CryptBlocks(encrypted, padded)
	}

	mustMarshal := func(v any) []byte {
		out, err := asn1.Marshal(v)
		if err != nil {
			t.Fatalf("asn1: %v", err)
		}

		return out
	}

	kdf := mustMarshal(struct {
		Salt           []byte
		IterationCount int
		PRF            pkix.AlgorithmIdentifier
	}{salt, iterations, pkix.AlgorithmIdentifier{Algorithm: oidHMACWithSHA256, Parameters: asn1.NullRawValue}})

	params := mustMarshal(pbes2Params{
		KeyDerivationFunc: pkix.AlgorithmIdentifier{Algorithm: oidPBKDF2, Parameters: asn1.RawValue{FullBytes: kdf}},
		EncryptionScheme:  pkix.AlgorithmIdentifier{Algorithm: oidAES256CBC, Parameters: asn1.RawValue{FullBytes: mustMarshal(iv)}},
	})

	info := mustMarshal(encryptedPrivateKeyInfo{
		Algorithm:     pkix.AlgorithmIdentifier{Algorithm: oidPBES2, Parameters: asn1.RawValue{FullBytes: params}},
		EncryptedData: encrypted,
	})

	return string(pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: info}))
}

func testKeyDER(t *testing.T) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate a key: %v", err)
	}

	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("failed to encode the key: %v", err)
	}

	return der, key
}

// TestUnlockKeyOpensAKeyLockedByTheRFC is the same opening without openssl, so
// that a machine that does not have it still runs the code that opens a key.
func TestUnlockKeyOpensAKeyLockedByTheRFC(t *testing.T) {
	der, key := testKeyDER(t)
	locked := lockPBES2(t, der, testPassphrase, 2048)

	opened, err := UnlockKey(locked, testPassphrase)
	if err != nil {
		t.Fatalf("the right passphrase was refused: %v", err)
	}
	if !sameKey(keyOf(t, opened), key) {
		t.Error("the right passphrase opened the key into another key")
	}

	_, err = UnlockKey(locked, "another passphrase")
	if !errors.Is(err, ErrKeyPassphraseWrong) {
		t.Errorf("a wrong passphrase came back as %v, want ErrKeyPassphraseWrong", err)
	}
}

// TestUnlockKeyRefusesTooManyRounds is the ceiling on what a pasted key may
// make this process spend. The count is read off the key before any round is
// run, so the refusal is immediate and asks for no passphrase.
func TestUnlockKeyRefusesTooManyRounds(t *testing.T) {
	der, _ := testKeyDER(t)

	for _, passphrase := range []string{testPassphrase, ""} {
		locked := lockPBES2(t, der, passphrase, maxKeyIterations+1)

		start := time.Now()
		_, err := UnlockKey(locked, passphrase)
		took := time.Since(start)

		var refused *InputError
		if !errors.As(err, &refused) || errors.Is(err, ErrKeyPassphraseRequired) {
			t.Fatalf("a key that asks for %d rounds came back as %v, want it refused for that",
				maxKeyIterations+1, err)
		}
		if !strings.Contains(err.Error(), "rounds") {
			t.Errorf("the refusal reads %q, want it to say how many rounds it runs", err)
		}
		if took > 2*time.Second {
			t.Errorf("the refusal took %s, want it made before the rounds are run", took)
		}
	}
}
