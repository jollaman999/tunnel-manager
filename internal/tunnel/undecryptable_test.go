package tunnel

import (
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
)

// TestUndecryptableValuesReportAValueOnce pins what firstReport answers: a
// value is reported the first time, not again while it is the one recorded,
// and afresh once another value of the same Host is recorded in its place.
// Two values of one Host and the same value of two Hosts are told apart.
func TestUndecryptableValuesReportAValueOnce(t *testing.T) {
	var c undecryptableValues

	steps := []struct {
		hostID uint
		what   string
		stored string
		want   bool
	}{
		{1, sealedPrivateKey, "sealed key A", true},
		{1, sealedPrivateKey, "sealed key A", false},
		{1, sealedKeyPassphrase, "sealed key A", true},
		{2, sealedPrivateKey, "sealed key A", true},
		{1, sealedPrivateKey, "sealed key B", true},
		{1, sealedPrivateKey, "sealed key B", false},
		{1, sealedPrivateKey, "sealed key A", true},
	}

	for i, step := range steps {
		got := c.firstReport(step.hostID, step.what, step.stored)
		if got != step.want {
			t.Fatalf("step %d: firstReport(%d, %q, %q) = %v, want %v",
				i+1, step.hostID, step.what, step.stored, got, step.want)
		}
	}
}

// TestReconcileLetsGoOfTheValuesTheRowsNoLongerHold covers what keeps the
// record from growing for good. A pass reads every Host, and an entry of a Host
// that is not among them, or of a value its Host no longer holds, is dropped,
// while the value the Host still holds and that still does not open stays
// recorded.
func TestReconcileLetsGoOfTheValuesTheRowsNoLongerHold(t *testing.T) {
	cipher := newTestCipher(t)

	keyPEM, _ := testPrivateKey(t, "")
	host := sealedHost(t, newTestCipher(t), keyPEM, "", "")
	host.Port = 1

	hosts := []models.Host{*host}

	m, err := NewManager(newStubDB(t, hosts, servicePortsOf(1), nil), zap.NewNop(), cipher, 1)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}
	t.Cleanup(m.StopAllTunnels)

	m.undecryptable.firstReport(1, sealedPassword, "a password Host 1 no longer holds")
	m.undecryptable.firstReport(2, sealedPrivateKey, "the key of a Host that was removed")

	_, err = m.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile returned an error: %v", err)
	}

	m.undecryptable.mu.Lock()
	entries := make(map[undecryptableKey]string, len(m.undecryptable.entries))
	for key, stored := range m.undecryptable.entries {
		entries[key] = stored
	}
	m.undecryptable.mu.Unlock()

	want := map[undecryptableKey]string{{hostID: 1, what: sealedPrivateKey}: hosts[0].PrivateKey}

	if len(entries) != len(want) {
		t.Fatalf("%d values are recorded after the pass, want %d: %v", len(entries), len(want), entries)
	}
	for key, stored := range want {
		if entries[key] != stored {
			t.Fatalf("the value recorded for %+v is %q, want the one the row holds", key, entries[key])
		}
	}
}
