// Package crypto encrypts and decrypts the secrets that are kept in the database.
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
)

// KeySize is the key length of AES-256 in bytes.
const KeySize = 32

// keyFileMode is the permission a key file is created with and is required to have.
const keyFileMode os.FileMode = 0600

// keyDirMode is the permission the directory of a new key file is created with.
const keyDirMode os.FileMode = 0700

// encryptedPrefix marks a value that Encrypt produced and names the format it
// is in. ':' is not part of the standard base64 alphabet, so a value that was
// never encrypted by this package cannot be a marked one by accident, and the
// version lets a later format be told apart from this one.
const encryptedPrefix = "tmenc:v1:"

// ErrNotEncrypted reports that the value carries no marker and does not have
// the shape of an encrypted one, so it was stored before passwords were
// encrypted. Callers migrate such a value by encrypting it.
var ErrNotEncrypted = errors.New("the value is not encrypted")

// ErrWrongKey reports that the value was encrypted but does not open with the
// key in use. Callers must never overwrite such a value: the plaintext exists
// nowhere else, so writing over it destroys the secret for good.
var ErrWrongKey = errors.New("the value does not decrypt with the encryption key in use")

// ErrKeyFileHoldsAnotherKey reports that a file is already at the path the key
// in use was to be written to and is not a key file that holds that key: a
// key of its own, something that is no key at all, or a file the startup would
// refuse to read, or that sits in a directory the startup would refuse to read
// it from. Callers must leave such a file alone and not point the key
// file setting at it, since the next startup would read it as the key and
// open none of the stored passwords with it.
var ErrKeyFileHoldsAnotherKey = errors.New("the file is not a key file that holds the encryption key in use")

type Cipher struct {
	aead cipher.AEAD
	// key is what the cipher was built from. It is held so that WriteKeyFile
	// can put the key in use where the key file setting is moved to, and
	// never leaves this package otherwise.
	key []byte
}

// NewCipher builds a cipher from a key of KeySize bytes.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("invalid key length: got %d bytes, want %d bytes", len(key), KeySize)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("failed to create the AES cipher: %w", err)
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create the GCM mode: %w", err)
	}

	return &Cipher{aead: aead, key: bytes.Clone(key)}, nil
}

// Encrypt seals the plaintext with AES-256-GCM under a fresh nonce and returns
// the base64 encoded form of the nonce followed by the sealed bytes.
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	_, err := io.ReadFull(rand.Reader, nonce)
	if err != nil {
		return "", fmt.Errorf("failed to generate a nonce: %w", err)
	}

	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)

	return encryptedPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// IsEncrypted reports whether the value carries the marker that Encrypt writes.
// A value that decrypts without carrying it was written in the format that had
// no marker yet.
func IsEncrypted(value string) bool {
	return strings.HasPrefix(value, encryptedPrefix)
}

// Decrypt reverses Encrypt. Every failure is either ErrNotEncrypted, meaning
// the value was stored before passwords were encrypted, or ErrWrongKey, meaning
// the value is encrypted but the key in use is not the one it was sealed with.
// Callers have to tell the two apart, because only the first one may be
// overwritten.
func (c *Cipher) Decrypt(encoded string) (string, error) {
	body, marked := strings.CutPrefix(encoded, encryptedPrefix)

	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		if marked {
			return "", fmt.Errorf("the encrypted value is not base64 encoded: %w", ErrWrongKey)
		}
		return "", fmt.Errorf("the value is not base64 encoded: %w", ErrNotEncrypted)
	}

	nonceSize := c.aead.NonceSize()
	if len(raw) < nonceSize+c.aead.Overhead() {
		if marked {
			return "", fmt.Errorf("the encrypted value is shorter than a nonce and an authentication tag: %w", ErrWrongKey)
		}
		return "", fmt.Errorf("the value is shorter than a nonce and an authentication tag: %w", ErrNotEncrypted)
	}

	plaintext, err := c.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], nil)
	if err != nil {
		// An unmarked value that got this far is base64 of at least a nonce and
		// a tag, which is what the format without a marker looks like, so it is
		// reported as an encrypted value too. Calling it plaintext would let a
		// caller encrypt it again and lose the secret it holds.
		return "", fmt.Errorf("failed to decrypt the value: %w", ErrWrongKey)
	}

	return string(plaintext), nil
}

// LoadOrCreateKey reads the key file at path. The key is generated and stored
// with keyFileMode when the file does not exist yet.
func LoadOrCreateKey(path string) ([]byte, error) {
	return LoadOrCreateKeyWithLogger(path, zap.NewNop())
}

// LoadOrCreateKeyWithLogger is LoadOrCreateKey with the lines about the
// permission of the key file written on logger.
func LoadOrCreateKeyWithLogger(path string, logger *zap.Logger) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("failed to check the key file %s: %w", path, err)
		}
		return createKey(path)
	}

	return readKey(path, info, logger)
}

// readKey reads the key file at path, which is there and is described by info,
// the way the startup reads it: a directory, a file the group or others may
// read on Unix, and a file of another size than a key are refused.
func readKey(path string, info os.FileInfo, logger *zap.Logger) ([]byte, error) {
	if info.IsDir() {
		return nil, fmt.Errorf("the key file path %s is a directory", path)
	}

	err := checkKeyFilePermission(path, info, logger)
	if err != nil {
		return nil, err
	}

	key, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read the key file %s: %w", path, err)
	}

	if len(key) != KeySize {
		return nil, fmt.Errorf("the key file %s holds %d bytes, want %d bytes", path, len(key), KeySize)
	}

	return key, nil
}

func createKey(path string) ([]byte, error) {
	key := make([]byte, KeySize)
	_, err := io.ReadFull(rand.Reader, key)
	if err != nil {
		return nil, fmt.Errorf("failed to generate a key: %w", err)
	}

	err = writeKey(path, key)
	if err != nil {
		return nil, err
	}

	return key, nil
}

// writeKeyBytes is (*os.File).Write. It is held in a variable so that a test
// can put a failure in its place: a full disk is what makes the write of a key
// file fail, and that is not something a test can bring about.
var writeKeyBytes = (*os.File).Write

// writeKey writes key as a new key file at path, making the directories above
// it with keyDirMode. A file that is already at path is not written over, and
// the error is then os.ErrExist.
//
// A key file this call made and could not finish is removed before the error
// is returned. Left behind, it would be a key file of the wrong size that every
// later startup refuses, even once the disk that filled up has room again.
func writeKey(path string, key []byte) error {
	dir := filepath.Dir(path)
	err := MkdirAllPrivate(dir, keyDirMode)
	if err != nil {
		return fmt.Errorf("failed to create the key directory %s: %w", dir, err)
	}

	f, err := CreatePrivateFile(path)
	if err != nil {
		return fmt.Errorf("failed to create the key file %s: %w", path, err)
	}

	err = fillKeyFile(f, path, key)
	if err != nil {
		// The file is closed by now: Windows does not remove a file that is
		// still open, and CreatePrivateFile opens it without sharing.
		removeErr := os.Remove(path)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return fmt.Errorf("%w, and the unfinished key file could not be removed, so it has to be removed by hand: %v", err, removeErr)
		}
		return err
	}

	return nil
}

// fillKeyFile writes key into f, the new key file at path, gets it and the
// directory entry that names it to the disk and closes f. f is closed on every
// return.
func fillKeyFile(f *os.File, path string, key []byte) error {
	_, err := writeKeyBytes(f, key)
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to write the key file %s: %w", path, err)
	}

	// The mode passed to OpenFile is masked by umask, so it is set again here.
	err = f.Chmod(keyFileMode)
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to set the permission of the key file %s: %w", path, err)
	}

	err = f.Sync()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to flush the key file %s to disk: %w", path, err)
	}

	err = f.Close()
	if err != nil {
		return fmt.Errorf("failed to close the key file %s: %w", path, err)
	}

	// The key is on disk only once the directory entry that names it is too:
	// a key file lost in a crash after passwords were encrypted with its key
	// would have the next startup make a new key that opens none of them.
	dir := filepath.Dir(path)
	err = syncDir(dir)
	if err != nil {
		return fmt.Errorf("failed to flush the key directory %s to disk: %w", dir, err)
	}

	return nil
}

// WriteKeyFile leaves the key this cipher was built from in the key file at
// path, so that a startup that reads its key from path reads this one.
//
// A path with nothing at it gets the key written the way the first startup
// writes a new one, directories included, and never over a file that appeared
// in the meantime. A file that is already there is read the way the startup
// reads one, its owner and its directory's owner included, and is taken when it
// holds this key; anything else at path is left as it is and reported with
// ErrKeyFileHoldsAnotherKey. Any other error is a key that could not be
// written, and nothing at path is a key file the caller may point at.
func (c *Cipher) WriteKeyFile(path string, logger *zap.Logger) error {
	for _, owned := range []string{filepath.Dir(path), path} {
		err := CheckOwner(owned)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrKeyFileHoldsAnotherKey, err)
		}
	}

	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		err = writeKey(path, c.key)
		if !errors.Is(err, os.ErrExist) {
			return err
		}

		info, err = os.Stat(path)
	}
	if err != nil {
		return fmt.Errorf("failed to check the key file %s: %w", path, err)
	}

	held, err := readKey(path, info, logger)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrKeyFileHoldsAnotherKey, err)
	}

	if subtle.ConstantTimeCompare(held, c.key) != 1 {
		return fmt.Errorf("%w: the key file %s holds another key", ErrKeyFileHoldsAnotherKey, path)
	}

	return nil
}
