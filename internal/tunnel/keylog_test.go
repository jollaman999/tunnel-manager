package tunnel

import (
	"strings"
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// TestReconcileLogsAKeyThatCannotBeUsedOncePerKey covers a Host with three
// service ports whose key cannot be used and that has no password to fall back
// on, over three passes. Every pass tries all three tunnels again, and each
// try that fails says why on its own line. What is wrong with the key is said
// once for a key that cannot be read, since the answer is kept and is the same
// every time, and again for a passphrase replaced by another that does not
// open the key either. A value the encryption key in use cannot open is said
// once as well, for the value and not for each tunnel that opens it.
func TestReconcileLogsAKeyThatCannotBeUsedOncePerKey(t *testing.T) {
	const ports = 3
	const passes = 3

	cases := []struct {
		name string
		// otherCipher seals the Host with an encryption key other than the
		// one in use.
		otherCipher bool
		passphrase  string
		// replaceBefore is the pass before which the passphrase is replaced
		// by another wrong one, counted from 1, or 0 for none.
		replaceBefore int
		// perPass is how many lines with each id a pass is to write, by pass.
		perPass []map[logid.ID]int
	}{
		{
			name:          "wrong passphrase",
			passphrase:    "not the passphrase",
			replaceBefore: 3,
			perPass: []map[logid.ID]int{
				{logid.TunnelHostKeyUnreadable: 1, logid.TunnelStartFailed: ports},
				{logid.TunnelStartFailed: ports},
				{logid.TunnelHostKeyUnreadable: 1, logid.TunnelStartFailed: ports},
			},
		},
		{
			name:        "another encryption key",
			otherCipher: true,
			passphrase:  "the passphrase of the test",
			perPass: []map[logid.ID]int{
				{logid.TunnelHostSecretUndecryptable: 1, logid.TunnelStartFailed: ports},
				{logid.TunnelStartFailed: ports},
				{logid.TunnelStartFailed: ports},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cipher := newTestCipher(t)
			sealWith := cipher
			if tc.otherCipher {
				sealWith = newTestCipher(t)
			}

			keyPEM, _ := testPrivateKey(t, "the passphrase of the test")
			host := sealedHost(t, sealWith, keyPEM, tc.passphrase, "")
			host.Port = 1

			hosts := []models.Host{*host}
			db := newStubDB(t, hosts, servicePortsOf(ports), nil)
			core, logs := observer.New(zapcore.DebugLevel)

			m, err := NewManager(db, zap.New(core), cipher, 1)
			if err != nil {
				t.Fatalf("failed to create manager: %v", err)
			}
			t.Cleanup(m.StopAllTunnels)

			for pass := 0; pass < passes; pass++ {
				if pass+1 == tc.replaceBefore {
					replaced := sealedHost(t, sealWith, keyPEM, "nor is this the passphrase", "")
					hosts[0].KeyPassphrase = replaced.KeyPassphrase
				}

				before := logs.Len()

				result, err := m.Reconcile()
				if err != nil {
					t.Fatalf("pass %d failed: %v", pass+1, err)
				}
				if result.Failed != ports {
					t.Fatalf("pass %d failed %d tunnels, want %d", pass+1, result.Failed, ports)
				}

				lines := logs.All()[before:]
				got := make(map[logid.ID]int)
				for _, line := range lines {
					id, _ := line.ContextMap()[logid.FieldKey].(string)
					got[logid.ID(id)]++

					if logid.ID(id) == logid.TunnelStartFailed {
						cause, _ := line.ContextMap()["error"].(string)
						if !strings.Contains(cause, "private key") {
							t.Fatalf("pass %d: a failed start does not say why: %q", pass+1, cause)
						}
					}
				}

				want := tc.perPass[pass]
				t.Logf("pass %d wrote %d lines: %v", pass+1, len(lines), got)

				wantTotal := 0
				for id, n := range want {
					wantTotal += n
					if got[id] != n {
						t.Errorf("pass %d wrote %d lines of %s, want %d", pass+1, got[id], id, n)
					}
				}
				if len(lines) != wantTotal {
					t.Errorf("pass %d wrote %d lines, want %d", pass+1, len(lines), wantTotal)
				}
			}
		})
	}
}

// TestReconcileLogsAValueThatDoesNotOpenOncePerValue covers a Host with three
// service ports whose only credential was sealed with an encryption key other
// than the one in use, over four passes, with the value replaced before the
// last by another that does not open either. The value gives the same answer
// every time it is opened, so what is wrong with it is said the first time and
// not again on every pass for every tunnel, and the value that replaced it is
// said once of its own. Every try still fails on a line that says why.
func TestReconcileLogsAValueThatDoesNotOpenOncePerValue(t *testing.T) {
	const ports = 3

	// perPass is how many lines saying the value does not open a pass is to
	// write, by pass.
	perPass := []int{1, 0, 0, 1}

	cases := []struct {
		name string
		id   logid.ID
		// what is what a failed start names as the value that did not open.
		what string
		// seal returns the Host with its credential sealed with c.
		seal func(t *testing.T, c *crypto.Cipher) *models.Host
	}{
		{
			name: "private key",
			id:   logid.TunnelHostSecretUndecryptable,
			what: "private key",
			seal: func(t *testing.T, c *crypto.Cipher) *models.Host {
				keyPEM, _ := testPrivateKey(t, "")
				return sealedHost(t, c, keyPEM, "", "")
			},
		},
		{
			name: "password",
			id:   logid.TunnelHostPasswordUndecryptable,
			what: "password",
			seal: func(t *testing.T, c *crypto.Cipher) *models.Host {
				return sealedHost(t, c, "", "", "test-password") // hook:allow
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cipher := newTestCipher(t)
			other := newTestCipher(t)

			host := tc.seal(t, other)
			host.Port = 1

			hosts := []models.Host{*host}
			db := newStubDB(t, hosts, servicePortsOf(ports), nil)
			core, logs := observer.New(zapcore.DebugLevel)

			m, err := NewManager(db, zap.New(core), cipher, 1)
			if err != nil {
				t.Fatalf("failed to create manager: %v", err)
			}
			t.Cleanup(m.StopAllTunnels)

			for pass := range perPass {
				if pass == len(perPass)-1 {
					replaced := tc.seal(t, other)
					hosts[0].Password = replaced.Password
					hosts[0].PrivateKey = replaced.PrivateKey
				}

				before := logs.Len()

				result, err := m.Reconcile()
				if err != nil {
					t.Fatalf("pass %d failed: %v", pass+1, err)
				}
				if result.Failed != ports {
					t.Fatalf("pass %d failed %d tunnels, want %d", pass+1, result.Failed, ports)
				}

				said, started := 0, 0
				for _, line := range logs.All()[before:] {
					id, _ := line.ContextMap()[logid.FieldKey].(string)

					switch logid.ID(id) {
					case tc.id:
						said++
					case logid.TunnelStartFailed:
						started++

						cause, _ := line.ContextMap()["error"].(string)
						if !strings.Contains(cause, "decrypt the stored "+tc.what) {
							t.Fatalf("pass %d: a failed start does not say why: %q", pass+1, cause)
						}
					}
				}

				t.Logf("pass %d: %d lines of %s, %d of %s", pass+1, said, tc.id, started, logid.TunnelStartFailed)

				if said != perPass[pass] {
					t.Errorf("pass %d wrote %d lines of %s, want %d", pass+1, said, tc.id, perPass[pass])
				}
				if started != ports {
					t.Errorf("pass %d wrote %d lines of %s, want %d", pass+1, started, logid.TunnelStartFailed, ports)
				}
			}
		})
	}
}
