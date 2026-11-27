package api

import (
	"testing"
	"time"

	"go.uber.org/zap"
)

// TestSealPrivateKeyWithAPassphraseWaitsForTheSlot holds the only key-parse
// slot and checks that a key sent with a passphrase does not open while it is
// held, so that many sent at once open one at a time rather than each setting a
// core to work. It opens as soon as the slot is freed.
func TestSealPrivateKeyWithAPassphraseWaitsForTheSlot(t *testing.T) {
	h := NewHandler(nil, nil, zap.NewNop(), newTestCipher(t))
	key := testPrivateKeyPEM(t, "the passphrase")

	keyParseSlots <- struct{}{}

	done := make(chan struct{})
	go func() {
		_, _, _ = h.sealPrivateKey(key, "the passphrase")
		close(done)
	}()

	select {
	case <-done:
		<-keyParseSlots

		t.Fatal("a passphrase key was opened while the slot was held")
	case <-time.After(300 * time.Millisecond):
	}

	<-keyParseSlots

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a passphrase key was not opened after the slot was freed")
	}
}

// TestSealPrivateKeyWithoutAPassphraseTakesNoSlot checks that a key with no
// passphrase, which runs no KDF, does not wait on the slot even while it is
// held.
func TestSealPrivateKeyWithoutAPassphraseTakesNoSlot(t *testing.T) {
	h := NewHandler(nil, nil, zap.NewNop(), newTestCipher(t))
	key := testPrivateKeyPEM(t, "")

	keyParseSlots <- struct{}{}
	defer func() { <-keyParseSlots }()

	done := make(chan struct{})
	go func() {
		_, _, _ = h.sealPrivateKey(key, "")
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a key with no passphrase waited on the key-parse slot")
	}
}
