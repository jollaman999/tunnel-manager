//go:build !windows

package crypto

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func TestLoadOrCreateKeyCreatesKeyFileOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tunnel-manager.key")

	_, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatalf("LoadOrCreateKey returned an error: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("the key file was not created: %v", err)
	}

	if info.Mode().Perm() != 0600 {
		t.Fatalf("the key file permission is %#o, want %#o", info.Mode().Perm(), 0600)
	}
}

func TestLoadOrCreateKeyRejectsWidePermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tunnel-manager.key")

	_, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatalf("LoadOrCreateKey returned an error: %v", err)
	}

	err = os.Chmod(path, 0644)
	if err != nil {
		t.Fatalf("failed to widen the key file permission: %v", err)
	}

	_, err = LoadOrCreateKey(path)
	if err == nil {
		t.Fatal("LoadOrCreateKey accepted a key file readable by others")
	}
}

// TestWriteKeyFileRefusesTheKeyInUseReadableByOthers is a file that holds the
// key in use and that the startup would still refuse, for its mode. Taken, it
// would be the key file of a startup that stops on it.
func TestWriteKeyFileRefusesTheKeyInUseReadableByOthers(t *testing.T) {
	inUse := filepath.Join(t.TempDir(), "tunnel-manager.key")

	key, err := LoadOrCreateKey(inUse)
	if err != nil {
		t.Fatalf("LoadOrCreateKey returned an error: %v", err)
	}

	c, err := NewCipher(key)
	if err != nil {
		t.Fatalf("failed to create a cipher: %v", err)
	}

	path := filepath.Join(t.TempDir(), "copy.key")

	err = os.WriteFile(path, key, 0644)
	if err != nil {
		t.Fatalf("failed to write the copy: %v", err)
	}

	err = os.Chmod(path, 0644)
	if err != nil {
		t.Fatalf("failed to widen the copy: %v", err)
	}

	err = c.WriteKeyFile(path, zap.NewNop())
	if !errors.Is(err, ErrKeyFileHoldsAnotherKey) {
		t.Fatalf("WriteKeyFile returned %v, want ErrKeyFileHoldsAnotherKey", err)
	}

	err = os.Chmod(path, 0600)
	if err != nil {
		t.Fatalf("failed to narrow the copy: %v", err)
	}

	err = c.WriteKeyFile(path, zap.NewNop())
	if err != nil {
		t.Fatalf("WriteKeyFile refused a copy of the key in use: %v", err)
	}
}
