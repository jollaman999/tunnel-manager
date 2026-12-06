package tlsserve

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"strings"
)

// maxKeyIterations is the most PBKDF2 rounds a locked private key may ask for.
//
// The count is written into the key by whoever locked it, so without a ceiling
// a pasted key decides how long this process spends on one request. openssl
// writes 2048, and the highest count OWASP recommends for any PRF is 1,300,000
// for HMAC-SHA1, so ten million leaves several times that for a key somebody
// locked harder on purpose. At that count the worst case is HMAC-SHA1 deriving
// an AES-256 key, which takes two blocks of ten million rounds each: tens of
// seconds of one core for the one request that sent it, with no lock held
// meanwhile (see UnlockKey).
const maxKeyIterations = 10_000_000

// The two refusals of a locked key the caller answers with a refusal of its
// own rather than with the sentence: the screen asks for the passphrase on the
// first and says it does not open the key on the second. Both are InputErrors,
// so a caller that knows neither still answers them as a bad request.
var (
	ErrKeyPassphraseRequired = &InputError{Reason: "the private key is protected by a passphrase and " +
		"none was given"}
	ErrKeyPassphraseWrong = &InputError{Reason: "the passphrase does not open the private key"}
)

// The object identifiers RFC 8018 names for PBES2 and what it is built from.
var (
	oidPBES2  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}

	oidHMACWithSHA1   = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 7}
	oidHMACWithSHA224 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 8}
	oidHMACWithSHA256 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidHMACWithSHA384 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 10}
	oidHMACWithSHA512 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 11}

	oidAES128CBC = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 2}
	oidAES192CBC = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22}
	oidAES256CBC = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
)

// keyPRFs and keyCiphers are what a PBES2 key is opened with here: the PRF of
// PBKDF2, and the length of the AES key for each of the three CBC modes.
var (
	keyPRFs = []struct {
		oid  asn1.ObjectIdentifier
		hash func() hash.Hash
	}{
		{oidHMACWithSHA1, sha1.New},
		{oidHMACWithSHA224, sha256.New224},
		{oidHMACWithSHA256, sha256.New},
		{oidHMACWithSHA384, sha512.New384},
		{oidHMACWithSHA512, sha512.New},
	}

	keyCiphers = []struct {
		oid     asn1.ObjectIdentifier
		keySize int
	}{
		{oidAES128CBC, 16},
		{oidAES192CBC, 24},
		{oidAES256CBC, 32},
	}
)

// schemeNames names the schemes that are refused, so that the refusal says
// which one the key was locked with. An identifier that is not here is named by
// its numbers.
var schemeNames = []struct {
	oid  asn1.ObjectIdentifier
	name string
}{
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 3}, "PBES1 (MD5 and DES)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 6}, "PBES1 (MD5 and RC2)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 10}, "PBES1 (SHA-1 and DES)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 11}, "PBES1 (SHA-1 and RC2)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 1}, "PKCS#12 (SHA-1 and RC4-128)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 2}, "PKCS#12 (SHA-1 and RC4-40)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 3}, "PKCS#12 (SHA-1 and 3DES)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 4}, "PKCS#12 (SHA-1 and 2-key 3DES)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 5}, "PKCS#12 (SHA-1 and RC2-128)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 6}, "PKCS#12 (SHA-1 and RC2-40)"},
	{asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 11591, 4, 11}, "scrypt"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 7}, "3DES (DES-EDE3-CBC)"},
	{asn1.ObjectIdentifier{1, 3, 14, 3, 2, 7}, "DES (DES-CBC)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 2}, "RC2 (RC2-CBC)"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 12}, "HMAC-SHA512/224"},
	{asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 13}, "HMAC-SHA512/256"},
}

// legacyCiphers are the ciphers of the old OpenSSL format, the one that puts
// Proc-Type and DEK-Info above the base64, that are opened here. They are the
// AES modes PBES2 is opened with as well, so the two formats are taken and
// refused on the same ciphers.
var legacyCiphers = map[string]bool{
	"AES-128-CBC": true,
	"AES-192-CBC": true,
	"AES-256-CBC": true,
}

// encryptedPrivateKeyInfo is RFC 5958 section 3, which is PKCS#8 locked.
type encryptedPrivateKeyInfo struct {
	Algorithm     pkix.AlgorithmIdentifier
	EncryptedData []byte
}

// pbes2Params is RFC 8018 appendix A.4.
type pbes2Params struct {
	KeyDerivationFunc pkix.AlgorithmIdentifier
	EncryptionScheme  pkix.AlgorithmIdentifier
}

// pbkdf2Params is RFC 8018 appendix A.2. The salt is read raw, because it is a
// CHOICE and only the OCTET STRING arm of it is taken here.
type pbkdf2Params struct {
	Salt           asn1.RawValue
	IterationCount int
	KeyLength      int                      `asn1:"optional"`
	PRF            pkix.AlgorithmIdentifier `asn1:"optional"`
}

// pkcs8Shape is the outside of a PKCS#8 private key, read to tell a passphrase
// that opened the key from one that did not. Garbage that came out of a wrong
// passphrase does not read as this, while a key of a kind x509 does not parse
// does, and the two are different things to tell the operator.
type pkcs8Shape struct {
	Version    int
	Algorithm  pkix.AlgorithmIdentifier
	PrivateKey []byte
}

// UnlockKey opens a private key that is protected by a passphrase and hands it
// back as an unlocked PKCS#8 PEM block, which is what Install stores. A key
// that is not locked comes back as it was given and passphrase is not looked
// at. The passphrase is used to open the key here and nowhere else: it is not
// stored, and it is in no refusal.
//
// Two forms are opened. One is PKCS#8 under PBES2, the ENCRYPTED PRIVATE KEY
// block openssl genpkey and openssl pkey write, with PBKDF2 over HMAC-SHA1,
// -SHA224, -SHA256, -SHA384 or -SHA512 and AES-128, -192 or -256 in CBC mode.
// The other is the RSA PRIVATE KEY or EC PRIVATE KEY block of the old OpenSSL
// format with Proc-Type: 4,ENCRYPTED above it, under one of the same AES modes.
// Anything else that is locked, scrypt and DES among it, is refused with the
// openssl line that takes the passphrase off.
//
// It is apart from Install so that a caller can open the key before it takes a
// lock: deriving the key runs as many rounds as the key asks for, up to
// maxKeyIterations, and nothing else has to wait for that.
//
// Every refusal is an *InputError, ErrKeyPassphraseRequired and
// ErrKeyPassphraseWrong among them. An error of another kind is this process
// failing to run a cipher, and is no fault of what was pasted.
func UnlockKey(keyPEM string, passphrase string) (string, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(keyPEM)))
	if block == nil {
		return keyPEM, nil
	}

	var (
		der []byte
		err error
	)

	switch {
	case block.Type == "ENCRYPTED PRIVATE KEY":
		der, err = openPKCS8(block.Bytes, passphrase)
	case isLegacyLocked(block):
		der, err = openLegacy(block, passphrase)
	default:
		return keyPEM, nil
	}

	if err != nil {
		return "", err
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

// isLegacyLocked reports a block of the old OpenSSL format that carries a
// passphrase. It is the test x509.IsEncryptedPEMBlock makes, which is
// deprecated along with the format.
func isLegacyLocked(block *pem.Block) bool {
	_, ok := block.Headers["DEK-Info"]

	return ok
}

// openPKCS8 opens an EncryptedPrivateKeyInfo and returns the PKCS#8 inside it.
//
// Everything that can be read off the key without the passphrase is checked
// before the passphrase is asked for, so that a key this server cannot open is
// refused for that and not answered with a request for a passphrase that would
// not help.
func openPKCS8(der []byte, passphrase string) ([]byte, error) {
	var info encryptedPrivateKeyInfo

	rest, err := asn1.Unmarshal(der, &info)
	if err != nil || len(rest) != 0 {
		return nil, unreadableLock("the outer structure", err)
	}

	if !info.Algorithm.Algorithm.Equal(oidPBES2) {
		return nil, unsupportedLock(info.Algorithm.Algorithm)
	}

	var params pbes2Params

	rest, err = asn1.Unmarshal(info.Algorithm.Parameters.FullBytes, &params)
	if err != nil || len(rest) != 0 {
		return nil, unreadableLock("the PBES2 parameters", err)
	}

	if !params.KeyDerivationFunc.Algorithm.Equal(oidPBKDF2) {
		return nil, unsupportedLock(params.KeyDerivationFunc.Algorithm)
	}

	keySize := 0

	for _, one := range keyCiphers {
		if params.EncryptionScheme.Algorithm.Equal(one.oid) {
			keySize = one.keySize
		}
	}

	if keySize == 0 {
		return nil, unsupportedLock(params.EncryptionScheme.Algorithm)
	}

	var kdf pbkdf2Params

	rest, err = asn1.Unmarshal(params.KeyDerivationFunc.Parameters.FullBytes, &kdf)
	if err != nil || len(rest) != 0 {
		return nil, unreadableLock("the PBKDF2 parameters", err)
	}

	// The other arm of the CHOICE names an algorithm the salt is to be taken
	// from. RFC 8018 reserves it for later and nothing writes it.
	if kdf.Salt.Class != asn1.ClassUniversal || kdf.Salt.Tag != asn1.TagOctetString || kdf.Salt.IsCompound {
		return nil, inputError("the private key is protected by a passphrase with a PBKDF2 salt that is " +
			"not given in the key, which this server does not open. " + takeItOff)
	}

	if kdf.IterationCount < 1 {
		return nil, unreadableLock("the PBKDF2 parameters", fmt.Errorf("an iteration count of %d",
			kdf.IterationCount))
	}

	if kdf.IterationCount > maxKeyIterations {
		return nil, inputError("the private key asks for %d rounds of PBKDF2 to be opened, and this server "+
			"runs at most %d. "+takeItOff, kdf.IterationCount, maxKeyIterations)
	}

	if kdf.KeyLength != 0 && kdf.KeyLength != keySize {
		return nil, unreadableLock("the PBKDF2 parameters", fmt.Errorf("a key length of %d for a cipher "+
			"that takes %d", kdf.KeyLength, keySize))
	}

	// An absent PRF is the DEFAULT RFC 8018 gives it, HMAC-SHA1.
	prf := sha1.New

	if len(kdf.PRF.Algorithm) != 0 {
		prf = nil

		for _, one := range keyPRFs {
			if kdf.PRF.Algorithm.Equal(one.oid) {
				prf = one.hash
			}
		}

		if prf == nil {
			return nil, unsupportedLock(kdf.PRF.Algorithm)
		}
	}

	var iv []byte

	rest, err = asn1.Unmarshal(params.EncryptionScheme.Parameters.FullBytes, &iv)
	if err != nil || len(rest) != 0 {
		return nil, unreadableLock("the initialisation vector", err)
	}

	if len(iv) != aes.BlockSize {
		return nil, unreadableLock("the initialisation vector", fmt.Errorf("%d bytes, not %d",
			len(iv), aes.BlockSize))
	}

	if len(info.EncryptedData) == 0 || len(info.EncryptedData)%aes.BlockSize != 0 {
		return nil, unreadableLock("the encrypted key", fmt.Errorf("%d bytes, which is not a whole "+
			"number of AES blocks", len(info.EncryptedData)))
	}

	if passphrase == "" {
		return nil, ErrKeyPassphraseRequired
	}

	key, err := pbkdf2.Key(prf, passphrase, kdf.Salt.Bytes, kdf.IterationCount, keySize)
	if err != nil {
		return nil, fmt.Errorf("failed to derive the key that opens the private key: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("failed to set up AES for the private key: %w", err)
	}

	plain := make([]byte, len(info.EncryptedData))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, info.EncryptedData)

	// A wrong passphrase gives random bytes, and the padding is the first thing
	// they fail. About one wrong passphrase in 256 ends in a byte of 1 and
	// passes it, which is what reading the result as a key catches.
	plain, ok := unpad(plain)
	if !ok {
		return nil, ErrKeyPassphraseWrong
	}

	var shape pkcs8Shape

	rest, err = asn1.Unmarshal(plain, &shape)
	if err != nil || len(rest) != 0 {
		return nil, ErrKeyPassphraseWrong
	}

	_, err = x509.ParsePKCS8PrivateKey(plain)
	if err != nil {
		return nil, inputError("the passphrase opens the private key, but the key inside cannot be read: %v", err)
	}

	return plain, nil
}

// openLegacy opens a block of the old OpenSSL format and returns the key in it
// as PKCS#8.
func openLegacy(block *pem.Block, passphrase string) ([]byte, error) {
	switch block.Type {
	case "RSA PRIVATE KEY", "EC PRIVATE KEY", "PRIVATE KEY":
	default:
		return nil, inputError("the private key box holds a %q block protected by a passphrase, which this "+
			"server does not open. "+takeItOff, block.Type)
	}

	name, _, _ := strings.Cut(block.Headers["DEK-Info"], ",")
	if !legacyCiphers[name] {
		return nil, inputError("the private key is protected by a passphrase with %s in the old OpenSSL "+
			"format, which this server does not open. "+takeItOff, quoteScheme(name))
	}

	if passphrase == "" {
		return nil, ErrKeyPassphraseRequired
	}

	// The format and the function that reads it are deprecated because the key
	// is derived with one round of MD5 and nothing says whether the passphrase
	// was right. It is still what openssl writes with -traditional and what
	// older openssl wrote by default, so a key from then is opened rather than
	// turned away, and what is stored is the PKCS#8 below.
	der, err := x509.DecryptPEMBlock(block, []byte(passphrase)) //nolint:staticcheck // See above.
	if errors.Is(err, x509.IncorrectPasswordError) {
		return nil, ErrKeyPassphraseWrong
	}
	if err != nil {
		return nil, unreadableLock("the encrypted key", err)
	}

	// The padding is all DecryptPEMBlock checks, so a wrong passphrase that
	// happens to end in valid padding comes back as bytes that are no key.
	var key any

	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(der)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(der)
	default:
		key, err = x509.ParsePKCS8PrivateKey(der)
	}

	if err != nil {
		return nil, ErrKeyPassphraseWrong
	}

	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to encode the opened private key: %w", err)
	}

	return pkcs8, nil
}

// unpad takes the PKCS#7 padding off, and reports whether there was a valid
// one to take.
func unpad(data []byte) ([]byte, bool) {
	if len(data) == 0 {
		return nil, false
	}

	n := int(data[len(data)-1])
	if n == 0 || n > aes.BlockSize || n > len(data) {
		return nil, false
	}

	for _, b := range data[len(data)-n:] {
		if int(b) != n {
			return nil, false
		}
	}

	return data[:len(data)-n], true
}

// takeItOff is what every refusal of a lock this server does not open ends
// with: the two openssl lines that turn the key into one it does.
const takeItOff = "Take the passphrase off it first, with openssl pkey -in key.pem -out plain.pem, and paste " +
	"the result, or lock it again with openssl pkey -in key.pem -aes256 -out locked.pem"

func unsupportedLock(oid asn1.ObjectIdentifier) error {
	name := "the scheme " + oid.String()

	for _, one := range schemeNames {
		if oid.Equal(one.oid) {
			name = one.name
		}
	}

	return inputError("the private key is protected by a passphrase with %s, which this server does "+
		"not open. "+takeItOff, name)
}

func unreadableLock(part string, err error) error {
	reason := "it is malformed"
	if err != nil {
		reason = err.Error()
	}

	return inputError("the private key says it is protected by a passphrase, but %s of it cannot be read: %s",
		part, reason)
}

func quoteScheme(name string) string {
	if name == "" {
		return "a cipher it does not name"
	}

	return name
}
