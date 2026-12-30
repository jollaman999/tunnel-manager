package tunnel

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/crypto"
	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
)

// ErrTunnelNotExist reports that the tunnel to stop is not running. Stopping a
// tunnel that was never started is not a failure, so callers that stop tunnels
// in bulk can tell it apart with errors.Is.
var ErrTunnelNotExist = errors.New("tunnel does not exist")

// errPassStopped is what a start of a reconcile pass returns when it registers
// nothing because the loop of the pass was stopped (startTunnel). The pass
// ends on it without counting or logging a failure. Any other error of a start
// is a failure even when the loop was stopped by the time it came back.
var errPassStopped = errors.New("the reconcile loop was stopped, so nothing is started")

// KeyError marks the refusals that are about the private key that was handed
// in, as against a cipher that could not open a stored one or a database that
// could not be read. The caller answers the first with a bad request carrying
// this message, because the message is what says what to do about the key, and
// the second with a plain failure.
//
// Nothing built here carries the key or the passphrase. The message names what
// is wrong with the key, never what is in it, so it is safe to answer with and
// safe to log.
type KeyError struct {
	Reason string
}

func (e *KeyError) Error() string {
	return e.Reason
}

func keyError(format string, args ...any) error {
	return &KeyError{Reason: fmt.Sprintf(format, args...)}
}

// ParsePrivateKey turns a PEM private key into the signer an SSH connection is
// built with. It is exported because the key is read twice: once where a Host
// is registered, so that a key that cannot be used is refused while the
// operator is still looking at the box they pasted it into, and once here,
// where the connection is made.
//
// The key is parsed without the passphrase first. That is what tells a key that
// is protected by one from a key that is simply broken: the library reports the
// first as a PassphraseMissingError, and the difference decides whether the
// operator is asked for a passphrase or told the file is not a key. It also
// means a passphrase sent along with a key that has none is ignored rather than
// refused, since the library takes that combination as an error of its own.
func ParsePrivateKey(keyPEM string, passphrase string) (ssh.Signer, error) {
	keyPEM = strings.TrimSpace(keyPEM)
	if keyPEM == "" {
		return nil, keyError("no private key was given")
	}

	// The PEM is checked for its opening line before it is parsed, so that a
	// file that is plainly not a key, a public key or a certificate among them,
	// is answered with what it is rather than with "no key found".
	if !strings.Contains(keyPEM, "-----BEGIN") {
		return nil, keyError("the private key is not PEM: no -----BEGIN----- line was found in it. " +
			"Paste the private key file itself, not the public key beside it")
	}

	// The trailing newline is put back on. A PEM block that ends without one is
	// what a paste out of a terminal often is, and pem.Decode takes no block
	// that does not end its last line.
	block := []byte(keyPEM + "\n")

	signer, err := ssh.ParsePrivateKey(block)
	if err == nil {
		return signer, nil
	}

	var locked *ssh.PassphraseMissingError
	if !errors.As(err, &locked) {
		return nil, keyError("the private key cannot be read: %v", err)
	}

	if passphrase == "" {
		return nil, keyError("the private key is protected by a passphrase. " +
			"Register it together with the passphrase that opens it")
	}

	signer, err = ssh.ParsePrivateKeyWithPassphrase(block, []byte(passphrase))
	if err == nil {
		return signer, nil
	}

	if errors.Is(err, x509.IncorrectPasswordError) {
		return nil, keyError("the passphrase does not open the private key")
	}

	return nil, keyError("the private key cannot be read with the passphrase that was given: %v", err)
}

type Manager struct {
	db                    *gorm.DB
	tunnels               map[string]*SSHTunnel
	mu                    sync.RWMutex
	logger                *zap.Logger
	cipher                *crypto.Cipher
	monitoringIntervalSec int
	// reconnectMaxIntervalSec is the ceiling of the wait before a failed
	// connection is tried again (reconnectBackoff). It is zero until
	// SetReconnectMaxInterval is called, which leaves every wait at the
	// monitoring interval.
	reconnectMaxIntervalSec int
	// forwardSSHConns is how many SSH connections a local forward or a SOCKS5
	// proxy may hold at once (sshPool). It is read every time one of them
	// would open one more, so a change reaches the running forwards from
	// their next stream on.
	forwardSSHConns atomic.Int32
	// reconcileWake carries the request for a reconcile pass. It holds one
	// wake-up, so a caller never waits for the loop to pick the previous one up.
	reconcileWake chan struct{}
	// localForwards holds the running local forwards by the Host and the
	// number each of them is the row of, which is what the table is keyed by.
	// It is not keyed by the local port, which is unique over the table as
	// well: a forward moved to another port would then be registered under a
	// key that changed with it, and a pass that moves it would start the
	// forward on the new port before stopping the one on the old. It has a
	// lock of its own, since nothing ever needs it together with the tunnels.
	localForwards map[LocalForwardKey]*localTunnel
	localMu       sync.RWMutex
	// socksProxies holds the running SOCKS5 proxies by the ID of their Host,
	// under a lock of its own for the same reason.
	socksProxies map[uint]*socksTunnel
	socksMu      sync.RWMutex
	// desiredCounts is how many tunnels and local forwards the last pass that
	// completed wanted running. The status screen asks for these every few
	// seconds for every browser that has it open, and counting them afresh
	// reads four tables in full each time, so they are taken from the pass,
	// which reads those tables anyway. desiredCounted is false until a pass
	// has completed.
	desiredCounts  desiredCounts
	desiredCounted bool
	desiredMu      sync.Mutex

	// reconnectHosts are the Hosts whose connections the next reconcile pass
	// is to drop and make again, which is what RequestReconnect asks for. The
	// pass takes the set and empties it, so a request is served once.
	reconnectHosts map[uint]bool
	reconnectMu    sync.Mutex

	// stopping holds, under m.mu, the tunnels that StopTunnel has taken out of
	// m.tunnels and is still stopping, by the same key. The channel is closed
	// once the stop is done. The row of a tunnel is keyed by its Host and its
	// service port, which is the key here, so a stop that is still deleting
	// it would take the row of a tunnel started again under the key in the
	// meantime; StartTunnel waits on the channel for that reason.
	stopping map[string]chan struct{}

	// starting holds, under m.mu, the tunnels that StartTunnel has registered
	// in m.tunnels and is still making the row of, by the same key. The
	// channel is closed once the row is made, or once the tunnel is taken out
	// of m.tunnels again because it could not be. A stop of the tunnel waits on
	// it, since the row is what the stop deletes and the start may yet fail.
	starting map[string]chan struct{}

	// rowsLeft holds, under m.mu, the tunnels whose stop could not delete
	// their row, by the same key. The tunnel is out of m.tunnels by then, and
	// nothing else looks at the row again until the process starts over, so it
	// would go on reading as the connection it last was. Every reconcile pass
	// deletes these rows again first (deleteLeftTunnelRows).
	rowsLeft map[string]tunnelRef

	// signers holds the private key of every Host as it was last read, so
	// that the key is read once rather than once for every connection made
	// with it. What is kept and when it is read again is at signerCache.
	signers signerCache

	// logins orders the logins to each SSH server.
	logins loginGate

	// undecryptable holds the sealed values of the Hosts that did not open
	// with the encryption key in use and have been reported, so that each is
	// reported once rather than on every pass. What is kept and when it is let
	// go is at undecryptableValues.
	undecryptable undecryptableValues

	// startEndWait is how long a stop waits for the Starts of the tunnels it
	// stopped (waitForStarts). It is StartEndWaitLimit, and a field so that a
	// test can wait less.
	startEndWait time.Duration
}

// parseHostKey is what a stored private key is read with, rather than
// ParsePrivateKey straight, so that a test can count how often a key is read
// and hold a read open. A key with a passphrase is run through bcrypt to be
// opened, which takes a sizeable part of a second, and how often that happens
// and what waits on it are what those tests are about.
var parseHostKey = ParsePrivateKey

// signerCache keeps, for every Host, the signer its stored private key was
// read into, along with the stored key and passphrase it was read from.
//
// The stored values are what an entry is matched against, sealed as they are
// in the row. A key or a passphrase that is replaced is sealed afresh and no
// longer matches, so it is read again without anything having to say it
// changed. Matching the sealed values rather than the opened ones also means a
// lookup opens nothing.
//
// A key that could not be read is kept as well, with the reason. Reading a key
// gives the same answer every time for the same key and passphrase, and a
// wrong passphrase costs the full bcrypt run to find out, so without this a
// Host with a wrong passphrase would pay that run for every forward of it on
// every pass. A value that could not be opened by the cipher is not kept,
// since that is not a reading of the key and opening is cheap.
//
// It has a lock of its own, which is held only to look an entry up or to put
// one in. The key is read outside it, so reading the key of one Host never
// holds up another.
type signerCache struct {
	mu      sync.Mutex
	entries map[uint]signerEntry
}

type signerEntry struct {
	privateKey string
	passphrase string
	signer     ssh.Signer
	err        error
}

// lookup returns what the key of the Host was read into when it was read from
// these stored values, and false when it has not been.
func (c *signerCache) lookup(hostID uint, privateKey, passphrase string) (signerEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[hostID]
	if !ok || entry.privateKey != privateKey || entry.passphrase != passphrase {
		return signerEntry{}, false
	}

	return entry, true
}

// keep records what the key of the Host was read into from these stored
// values, in place of whatever was kept for the Host before.
func (c *signerCache) keep(hostID uint, privateKey, passphrase string, signer ssh.Signer, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.entries == nil {
		c.entries = make(map[uint]signerEntry)
	}

	c.entries[hostID] = signerEntry{privateKey: privateKey, passphrase: passphrase, signer: signer, err: err}
}

// forget drops what was kept for the Host, which is a Host that carries no
// key any more.
func (c *signerCache) forget(hostID uint) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.entries, hostID)
}

// retain drops what was kept for every Host that is not among hosts, which is
// a Host that was removed. A reconcile pass calls it with the Hosts it read.
func (c *signerCache) retain(hosts map[uint]*models.Host) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for hostID := range c.entries {
		if _, ok := hosts[hostID]; !ok {
			delete(c.entries, hostID)
		}
	}
}

// The sealed values of a Host, by the name a line about one of them gives it.
const (
	sealedPassword      = "password" // hook:allow
	sealedPrivateKey    = "private key"
	sealedKeyPassphrase = "key passphrase"
)

// sealedValueOf returns the value of the Host the name stands for, as the row
// stores it.
func sealedValueOf(host *models.Host, what string) string {
	switch what {
	case sealedPassword:
		return host.Password
	case sealedPrivateKey:
		return host.PrivateKey
	case sealedKeyPassphrase:
		return host.KeyPassphrase
	}

	return ""
}

// undecryptableValues keeps, for every Host, the stored values of it that did
// not open with the encryption key in use and have been reported.
//
// Opening such a value gives the same answer every time: the key is fixed for
// the life of the process, and the value is what the row holds. Every pass
// opens the credentials of a Host once for each of its tunnels and once more
// for every route that passes through it, so without this one value that does
// not open writes a line for each of them on every pass, which over a day is a
// log filled with nothing new. Only that line is held back. Every try still
// fails, and the line the failed try is reported on still says why.
//
// An entry is matched against the value as the row stores it, sealed, the way
// signerCache matches its entries, so a value replaced by another that does
// not open either is reported afresh. retain lets an entry go once the row no
// longer holds that value, which is a Host removed or a value replaced, so
// what is kept never outgrows the Hosts and a value that comes back after
// another was stored in between is reported again.
type undecryptableValues struct {
	mu      sync.Mutex
	entries map[undecryptableKey]string
}

type undecryptableKey struct {
	hostID uint
	what   string
}

// firstReport records that the stored value of the Host did not open, and
// reports whether it is to be logged, which it is unless this same value was
// recorded already.
func (c *undecryptableValues) firstReport(hostID uint, what, stored string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	key := undecryptableKey{hostID: hostID, what: what}

	recorded, ok := c.entries[key]
	if ok && recorded == stored {
		return false
	}

	if c.entries == nil {
		c.entries = make(map[undecryptableKey]string)
	}

	c.entries[key] = stored

	return true
}

// retain lets go of every entry whose value the Host no longer holds, or whose
// Host is not among hosts any more. A reconcile pass calls it with the Hosts it
// read.
func (c *undecryptableValues) retain(hosts map[uint]*models.Host) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for key, stored := range c.entries {
		host, ok := hosts[key.hostID]
		if !ok || sealedValueOf(host, key.what) != stored {
			delete(c.entries, key)
		}
	}
}

// desiredCounts is how many of each sort of forward should be running.
type desiredCounts struct {
	tunnels       int
	localForwards int
}

func NewManager(db *gorm.DB, logger *zap.Logger, cipher *crypto.Cipher, monitoringIntervalSec int) (*Manager, error) {
	m := &Manager{
		db:                    db,
		tunnels:               make(map[string]*SSHTunnel),
		stopping:              make(map[string]chan struct{}),
		starting:              make(map[string]chan struct{}),
		rowsLeft:              make(map[string]tunnelRef),
		logger:                logger,
		cipher:                cipher,
		monitoringIntervalSec: monitoringIntervalSec,
		reconcileWake:         make(chan struct{}, 1),
		localForwards:         make(map[LocalForwardKey]*localTunnel),
		socksProxies:          make(map[uint]*socksTunnel),
		reconnectHosts:        make(map[uint]bool),
		startEndWait:          StartEndWaitLimit,
	}
	m.forwardSSHConns.Store(DefaultForwardSSHConnections)

	return m, nil
}

// SetReconnectMaxInterval sets the ceiling of the wait before a failed
// connection is tried again. It is read by every tunnel, local forward and
// SOCKS5 proxy as it starts and never locked, so it is called before the first
// of them is started, which is where the startup calls it. A change stored on
// the Settings screen reaches it at the next start, the way the monitoring
// interval does.
func (m *Manager) SetReconnectMaxInterval(sec int) {
	m.reconnectMaxIntervalSec = sec
}

// SetForwardSSHConnections sets how many SSH connections a local forward or a
// SOCKS5 proxy may hold at once. Unlike the settings above it is read while
// they run, every time one of them would open one more connection, so it is
// put in place as it is saved: a pool that holds more than a lowered number
// lets the extra connections go as they fall idle, and none is cut under a
// transfer. A number below one is taken as one.
func (m *Manager) SetForwardSSHConnections(n int) {
	m.forwardSSHConns.Store(int32(max(n, 1)))
}

// forwardSSHConnections is what SetForwardSSHConnections last set.
func (m *Manager) forwardSSHConnections() int {
	return int(m.forwardSSHConns.Load())
}

// reconnectBackoff returns the backoff a connect loop starts on.
func (m *Manager) reconnectBackoff() reconnectBackoff {
	return newReconnectBackoff(time.Duration(m.monitoringIntervalSec)*time.Second,
		time.Duration(m.reconnectMaxIntervalSec)*time.Second)
}

// hostPassword returns the password to authenticate to the Host with. A stored
// value that was never encrypted is stored encrypted before it is used, and so
// is one that is still in the encrypted format that carried no marker. A value
// that is encrypted but does not open with the key in use is left exactly as it
// is and reported as an error, because overwriting it destroys the password.
//
// A Host that carries no password at all comes back empty and nothing is
// written. That is the Host registered with a private key alone, and without
// this the empty value would be taken for a password that was stored before
// passwords were encrypted and be sealed into the row: the Host would then
// carry a password that is the empty string, which is offered to it on every
// connection and cannot be told from one that was chosen.
func (m *Manager) hostPassword(host *models.Host) (string, error) {
	if host.Password == "" {
		return "", nil
	}

	password, err := m.cipher.Decrypt(host.Password)
	if err == nil {
		if !crypto.IsEncrypted(host.Password) {
			m.storeEncryptedPassword(host, password)
		}
		return password, nil
	}

	if !errors.Is(err, crypto.ErrNotEncrypted) {
		if m.undecryptable.firstReport(host.ID, sealedPassword, host.Password) {
			m.logger.Error("the stored password of the Host does not decrypt with the encryption key in use, "+
				"leaving it as it is. Check that the configured key file is the one the password was stored with",
				logid.TunnelHostPasswordUndecryptable.Field(),
				zap.Uint("host_id", host.ID),
				zap.String("host_ip", host.Address),
				zap.Error(err))
		}
		return "", fmt.Errorf("failed to decrypt the stored password of the Host (host_id=%d): %w", host.ID, err)
	}

	password = host.Password
	m.storeEncryptedPassword(host, password)

	return password, nil
}

// storeEncryptedPassword writes the encrypted form of password to the Host row.
// Failing to store it does not keep the password from being used, so it is only
// logged.
//
// The row is written only while it still holds the value host was read with.
// The pass that read it runs outside any transaction, so the Host can be
// edited, or removed, between that read and this write, and writing then would
// put the password that was replaced back over the one that replaced it. A row
// that changed is left alone, and so is host: it keeps the value it was read
// with, the password returned is the one this pass was built on, and the next
// pass reads the new one and finds the connection settings changed.
func (m *Manager) storeEncryptedPassword(host *models.Host, password string) {
	encrypted, err := m.cipher.Encrypt(password)
	if err != nil {
		m.logger.Warn("failed to encrypt the stored password of the Host",
			logid.TunnelHostPasswordEncryptFailed.Field(),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Error(err))
		return
	}

	result := m.db.Model(&models.Host{}).
		Where("id = ? AND password = ?", host.ID, host.Password).
		Update("password", encrypted)
	err = result.Error
	if err != nil {
		m.logger.Warn("failed to store the encrypted password of the Host",
			logid.TunnelHostPasswordStoreFailed.Field(),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Error(err))
		return
	}
	if result.RowsAffected == 0 {
		return
	}

	host.Password = encrypted
	m.logger.Info("replaced the stored password of the Host with an encrypted one",
		logid.TunnelHostPasswordEncrypted.Field(),
		zap.Uint("host_id", host.ID),
		zap.String("host_ip", host.Address))
}

// hostCreds is every secret a connection to a Host is built from, opened out
// of the row. The connection fingerprint is taken over all of them, so that a
// Host whose key is replaced is noticed the same way one whose password is.
type hostCreds struct {
	password   string
	privateKey string
	passphrase string
}

// hostCredentials opens what the Host row holds sealed. An error means a value
// is there and cannot be opened, which is not the same as a Host that carries
// none: the caller leaves the tunnel on what it already has rather than taking
// it down for a secret nobody can read.
func (m *Manager) hostCredentials(host *models.Host) (hostCreds, error) {
	password, err := m.hostPassword(host)
	if err != nil {
		return hostCreds{}, err
	}

	privateKey, err := m.hostSealed(host, sealedPrivateKey)
	if err != nil {
		return hostCreds{}, err
	}

	passphrase, err := m.hostSealed(host, sealedKeyPassphrase)
	if err != nil {
		return hostCreds{}, err
	}

	return hostCreds{password: password, privateKey: privateKey, passphrase: passphrase}, nil
}

// hostAuth returns what to offer the Host to authenticate with, along with the
// credentials those methods were built from, which is what the connection
// fingerprint is taken over.
//
// The key comes first and the password second, which is the order the SSH
// protocol tries them in: a method that is refused is followed by the next one.
// A Host that carries both is therefore still reachable with its password while
// the key that was just registered is not yet the one the Host knows, so
// putting a key on a running installation cannot take its tunnels down.
//
// The credentials are opened before the key is read. A value that does not
// open ends the call either way, and opening it first means it is opened and
// reported once rather than once by each of the two.
func (m *Manager) hostAuth(host *models.Host) ([]ssh.AuthMethod, hostCreds, error) {
	var methods []ssh.AuthMethod

	creds, err := m.hostCredentials(host)
	if err != nil {
		return nil, hostCreds{}, err
	}

	signer, keyErr := m.hostSigner(host)
	if signer != nil {
		methods = append(methods, ssh.PublicKeys(signer))
	}

	if creds.password != "" {
		methods = append(methods, ssh.Password(creds.password))
	}

	if len(methods) == 0 {
		// A key that could not be built is the reason there is nothing to
		// connect with, when there was one, so that is what is reported rather
		// than a Host that carries nothing at all.
		if keyErr != nil {
			return nil, hostCreds{}, keyErr
		}

		return nil, hostCreds{}, fmt.Errorf("the Host carries neither a private key nor a password (host_id=%d)", host.ID)
	}

	if keyErr != nil {
		// The password is there, so the tunnel is made with it. What is
		// wrong with the key goes with the line, since hostSigner reports it
		// only when the key is read.
		m.logger.Warn("connecting to the Host with its password alone, because its stored "+
			"private key cannot be used",
			logid.TunnelHostKeyUnusablePasswordUsed.Field(),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Error(keyErr))
	}

	return methods, creds, nil
}

// hostSigner returns the signer built from the stored private key of the Host,
// or nil when the Host carries no key. An error means the Host carries one that
// cannot be used, which is not the same thing: the caller falls back to the
// password with it and reports it only when there is no password to fall back
// on.
//
// Nothing of the key reaches the log. What is written is which Host it belongs
// to and what is wrong with it, never a line of the key itself and never the
// passphrase.
//
// The key is read once for the stored values it is read from and kept in
// m.signers, and a key that cannot be read is reported when it is read and not
// again. Every pass tries the tunnels of such a Host again, one for each of
// its ports, and each of them answered from what was kept would otherwise
// write the same line. Each try that fails says why on a line of its own, and
// a key that is replaced is read and reported afresh.
func (m *Manager) hostSigner(host *models.Host) (ssh.Signer, error) {
	if host.PrivateKey == "" {
		m.signers.forget(host.ID)
		return nil, nil
	}

	kept, ok := m.signers.lookup(host.ID, host.PrivateKey, host.KeyPassphrase)
	signer, err := kept.signer, kept.err
	if !ok {
		keyPEM, sealErr := m.hostSealed(host, sealedPrivateKey)
		if sealErr != nil {
			return nil, sealErr
		}

		passphrase, sealErr := m.hostSealed(host, sealedKeyPassphrase)
		if sealErr != nil {
			return nil, sealErr
		}

		signer, err = parseHostKey(keyPEM, passphrase)
		m.signers.keep(host.ID, host.PrivateKey, host.KeyPassphrase, signer, err)

		if err != nil {
			m.logger.Error("the stored private key of the Host cannot be read",
				logid.TunnelHostKeyUnreadable.Field(),
				zap.Uint("host_id", host.ID),
				zap.String("host_ip", host.Address),
				zap.Error(err))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the stored private key of the Host (host_id=%d): %w", host.ID, err)
	}

	return signer, nil
}

// hostSealed opens a value the Host row holds sealed. An empty value stays
// empty, because that is a Host that carries none rather than one that cannot
// be opened.
//
// Unlike the password, nothing is written back here. The key and its passphrase
// have been sealed since the day they could be registered, so there is no row
// holding a plaintext one to migrate: a value that does not open is the wrong
// encryption key, and overwriting it would destroy the key it holds. A value
// that was never sealed is one somebody put into the row by hand, and it is
// used as it stands.
//
// A value that does not open is reported the first time it is met and not
// again while the row holds it (undecryptableValues). The error is returned
// every time.
func (m *Manager) hostSealed(host *models.Host, what string) (string, error) {
	stored := sealedValueOf(host, what)
	if stored == "" {
		return "", nil
	}

	plaintext, err := m.cipher.Decrypt(stored)
	if err == nil {
		return plaintext, nil
	}

	if errors.Is(err, crypto.ErrNotEncrypted) {
		return stored, nil
	}

	if m.undecryptable.firstReport(host.ID, what, stored) {
		m.logger.Error("the stored "+what+" of the Host does not decrypt with the encryption key in use, "+
			"leaving it as it is. Check that the configured key file is the one it was stored with",
			logid.TunnelHostSecretUndecryptable.Field(),
			zap.String("secret", what),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Error(err))
	}

	return "", fmt.Errorf("failed to decrypt the stored %s of the Host (host_id=%d): %w", what, host.ID, err)
}

// The four addresses the two bind scopes are made of, one pair per scope and
// one address per family within a pair. A scope is what is stored and what
// somebody chose; these are what a forward request can actually carry, since
// the protocol asks for one address at a time.
const (
	loopbackBindAddressV4 = "127.0.0.1"
	loopbackBindAddressV6 = "::1"
	wildcardBindAddressV4 = "0.0.0.0"
	wildcardBindAddressV6 = "::"
)

// bindScopeAddresses returns the two addresses an assignment of this scope asks
// its forwarded port to be opened on, one per address family.
//
// Anything that is not the loopback scope gives the wildcard pair, the empty
// value among them. That is the reading models.HostServicePort.BindScope is
// documented with: every row written before the column existed holds the empty
// value, and those tunnels were requested on the wildcard, so reading it as
// anything else would narrow what they reach on a startup that was asked for
// nothing of the sort. A value that is neither word cannot be stored, since
// the column carries a rule refusing it, and one somebody wrote by hand is
// answered the same way rather than by leaving the tunnel with no address.
func bindScopeAddresses(scope string) (v4, v6 string) {
	if scope == models.BindScopeLoopback {
		return loopbackBindAddressV4, loopbackBindAddressV6
	}

	return wildcardBindAddressV4, wildcardBindAddressV6
}

// tunnelAddresses returns the local, server and remote addresses a tunnel for
// this combination is built from. Both the tunnel and its fingerprint are built
// from these, so the comparison sees what was connected to.
//
// There are two local addresses because a scope names a pair, and the tunnel
// asks for both. They are returned as a pair rather than as one address chosen
// here, because the two families do not stand in for each other: whoever chose
// a scope chose it for the machine, and half of it is not what they asked for.
//
// All of them are joined with net.JoinHostPort rather than with a format
// string, because an IPv6 address has colons of its own: "2001:db8::1" and port
// 22 written plainly reads "2001:db8::1:22", which no dialer can take apart.
// JoinHostPort puts the brackets in, giving "[2001:db8::1]:22". The local
// addresses go through it too, since ::1 and :: are among the ones a Host is
// asked to bind.
func tunnelAddresses(host *models.Host, sp *models.ServicePort, bindScope string) (localV4, localV6, server, remote string) {
	bindV4, bindV6 := bindScopeAddresses(bindScope)
	port := strconv.Itoa(sp.LocalPort)

	return net.JoinHostPort(bindV4, port),
		net.JoinHostPort(bindV6, port),
		net.JoinHostPort(host.Address, strconv.Itoa(host.Port)),
		net.JoinHostPort(sp.ServiceAddress, strconv.Itoa(sp.ServicePort))
}

// The two statuses a tunnel is left in when the host key check refused the
// connection. They stand apart from the other statuses because they are the
// only ones an operator answers rather than fixes: every other failure is
// something to put right on the Host or on the way to it, and these two are a
// question about the identity of the server that only a person can settle.
//
// They are exported because the approval API and the screens branch on them.
// A Host that has never been approved and a Host whose key changed under it
// are shown differently and approved differently, and which of the two it is
// is decided here, where the keys were compared.
const (
	// StatusHostKeyUnapproved is a Host that carries no trusted key. The
	// server presented one, nobody has said it is the right one, and there is
	// nothing to compare it against until somebody does.
	StatusHostKeyUnapproved = "host_key_unapproved"
	// StatusHostKeyMismatch is a Host that carries a trusted key and was
	// presented a different one. Either the server was rebuilt and given a
	// new key, or the connection is not reaching the server at all, and the
	// two cannot be told apart from here.
	StatusHostKeyMismatch = "host_key_mismatch"
)

// MarshalHostKey writes a public key the way a Host row holds one:
// "<algorithm> <base64>", an authorized_keys line without the comment that may
// follow it.
//
// Every key that is stored and every key that is compared goes through this
// one function, so the comparison is a string comparison and cannot fail on
// two spellings of the same key.
func MarshalHostKey(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// HostKeyFingerprint returns the SHA256 fingerprint of a key held in the form
// a Host row holds one: "SHA256:" followed by the digest in unpadded base64,
// which is what ssh(1) prints and what ssh-keygen -lf reports for the key file
// on the server. That is the form an operator can compare; the key in full is
// a line nobody reads to the end.
//
// A stored value that is empty or that cannot be read as a key gives an empty
// string. Neither is a failure worth reporting: the first is a Host that
// carries no key, which is the normal state of one that has never been
// approved, and the second is a row somebody wrote by hand, which is answered
// by showing no fingerprint rather than by taking the screen down.
func HostKeyFingerprint(stored string) string {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return ""
	}

	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(stored))
	if err != nil {
		return ""
	}

	return ssh.FingerprintSHA256(key)
}

// HostKeyError reports that the SSH server is not the one the Host is trusted
// on. It is raised inside the handshake, which runs the host key check before
// any authentication, so a server that fails it is never offered the password
// or the private key of the Host.
//
// It carries the status the tunnel row is left in, so that what is shown and
// what is asked before the key is approved follow from the refusal itself
// rather than from a second comparison somewhere else.
type HostKeyError struct {
	// Status is StatusHostKeyUnapproved or StatusHostKeyMismatch.
	Status string
	// Presented is the key the server offered, in the stored form.
	Presented string
	// Trusted is the key the Host is trusted on, in the stored form, and is
	// empty for a Host that carries none.
	Trusted string
}

func (e *HostKeyError) Error() string {
	if e.Status == StatusHostKeyMismatch {
		return fmt.Sprintf("the SSH server presented the host key %s, and this Host is trusted on %s. "+
			"Either the server was rebuilt and given a new key, or this connection is not reaching the "+
			"server it is meant for. Find out which before approving the key that was presented",
			HostKeyFingerprint(e.Presented), HostKeyFingerprint(e.Trusted))
	}

	return fmt.Sprintf("the SSH server presented the host key %s and no host key has been approved for "+
		"this Host. Compare it with the fingerprint the server itself reports, ssh-keygen -lf on its host "+
		"key file, and approve it to let the tunnels connect", HostKeyFingerprint(e.Presented))
}

// hostKeyRefusal returns the host key refusal inside err, and nil when err is
// not one. The library wraps whatever the callback returned into the error it
// reports the handshake with (x/crypto/ssh, NewClientConn), so the refusal is
// unwrapped out of it rather than compared against.
func hostKeyRefusal(err error) *HostKeyError {
	var refusal *HostKeyError
	if errors.As(err, &refusal) {
		return refusal
	}

	return nil
}

// hostKeyCallback builds what the handshake asks whether the server that
// answered is the one this Host is trusted on.
//
// A Host that carries no approved key reaches nothing. Trusting the first key
// that is presented is what an ssh client does and is far less work for
// whoever registers a Host, but it settles the question at the one moment it
// cannot be answered: somebody on the path while a Host is registered has
// their own key written down as the trusted one, and every connection after
// that is checked against it and passes. Registering a Host happens rarely and
// reading a fingerprint once is cheap, while a trust fixed on the wrong key is
// never noticed at all.
//
// A key that is refused is written to the Host row so that there is something
// to show and to approve. It is written under PendingHostKey and never under
// HostKey, because nothing this end sees makes a key the right one; the only
// thing that does is a person who compared the fingerprint with the server.
// It is written only while the row is still trusted on the key this handshake
// was built on, since a row whose trust moved in the meantime has had its
// question answered, and the tunnel built again on the new trust writes down
// whatever it is shown then.
//
// What the trust is compared against is read here, where the tunnel is built,
// and not in the callback. A key approved in the meantime changes the
// connection fingerprint of the tunnel, and a reconcile pass then builds the
// tunnel again, rather than the trust of a connection that already stands
// changing underneath it.
func (m *Manager) hostKeyCallback(host *models.Host) ssh.HostKeyCallback {
	hostID, hostIP, hostPort, trusted := host.ID, host.Address, host.Port, host.HostKey

	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		presented := MarshalHostKey(key)
		if trusted != "" && presented == trusted {
			return nil
		}

		refusal := &HostKeyError{
			Status:    StatusHostKeyUnapproved,
			Presented: presented,
			Trusted:   trusted,
		}
		if trusted != "" {
			refusal.Status = StatusHostKeyMismatch
		}

		// The key is written only while the row is still trusted on what this
		// handshake was built on. An approval saved between the two moves the
		// trust and empties the key waiting, and a key written after it would
		// be the one just approved, waiting under the key it is trusted as.
		// Such a row is left alone and the refusal still stands: this
		// connection was made on the trust it had, and the change of trust is
		// what makes the reconcile pass build the tunnel again, which checks
		// the key against the new trust and writes down whatever it is shown
		// then. The trust is read through COALESCE for the reason
		// hostKeysWaiting in the api package gives: a row written before the
		// column existed holds NULL, which equals nothing.
		//
		// The row is held to the address and the port this handshake dialled
		// as well. A Host moved while the connection was on its way has had
		// the key waiting taken away (UpdateHost in the api package), and a
		// key from the server at the old address written after that would be
		// shown and approved as the key of the new one. The jump route is not
		// in the condition: a Host is dialled as a step of the route of other
		// Hosts as well as through its own, so a key it presented is not tied
		// to any one route, and the route the move changes is the one the
		// reconcile pass builds the tunnel again on.
		err := m.db.Model(&models.Host{}).
			Where("id = ? AND COALESCE(host_key, '') = ? AND address = ? AND port = ?",
				hostID, trusted, hostIP, hostPort).
			Update("pending_host_key", presented).Error
		if err != nil {
			// The connection is refused either way. A key that could not be
			// written down is one nobody can approve, which is worse than the
			// refusal and is no reason to let the connection through. It is
			// carried on the refusal instead of being logged on its own, so
			// that it reaches the tunnel row and the line the caller writes
			// about the connection that was not made.
			return hostKeyNotStored(refusal, hostID, hostIP, err)
		}

		return refusal
	}
}

// MaxJumps is the most Hosts a jump route may pass through on its way to the
// Host it is for. Every step waits out the connection timeout on its own when
// it does not answer, so a route this long already takes the better part of a
// minute and a half to give up on.
const MaxJumps = 8

// StatusJumpHostDisabled is a tunnel, a local forward or a SOCKS5 proxy whose
// Host is reached through a Host that is disabled. Nothing is dialled for it:
// a disabled Host is one nobody is to connect to, and passing through it is
// connecting to it. The route is kept, so enabling the Host passed through
// brings the connection back.
//
// It is exported because the screens and the API name it, the way they name
// the host key refusals.
const StatusJumpHostDisabled = "jump_host_disabled"

// jumpHop is one step of the jump route of a Host as a pass read it: the ID
// the row names, the Host of that ID, and the credentials opened out of it.
// host is nil when no Host carries the ID, which is a route left naming a Host
// that was removed.
type jumpHop struct {
	id    uint
	host  *models.Host
	creds hostCreds
}

// jumpRoutes reads every jump route through db, keyed by the Host each is for,
// with the Hosts of each in the order they are passed through. It is one
// statement for the whole installation, for the reason desiredTunnels reads
// each table once.
func jumpRoutes(db *gorm.DB) (map[uint][]uint, error) {
	var rows []models.HostJump

	err := db.Order("host_id, seq").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch jump routes: %w", err)
	}

	routes := make(map[uint][]uint)
	for _, row := range rows {
		routes[row.HostID] = append(routes[row.HostID], row.JumpHostID)
	}

	return routes, nil
}

// hostRoute is the jump route of one Host as a pass read it, or why it could
// not be read. err is a credential of a Host passed through that does not open,
// which is answered the way one of the Host itself is: what runs keeps running
// and nothing new is started on it.
type hostRoute struct {
	hops []jumpHop
	err  error
}

// hostRoutesOf opens the jump route of every Host that has one. It is taken
// once per pass rather than per tunnel, because every tunnel, local forward
// and proxy of a Host shares the route, and each step opens the credentials of
// a Host.
func (m *Manager) hostRoutesOf(hostByID map[uint]*models.Host, routes map[uint][]uint) map[uint]hostRoute {
	opened := make(map[uint]hostRoute, len(routes))

	for hostID, ids := range routes {
		if _, ok := hostByID[hostID]; !ok {
			continue
		}

		hops, err := m.jumpHopsOf(ids, hostByID)
		opened[hostID] = hostRoute{hops: hops, err: err}
	}

	return opened
}

// jumpHopsOf opens the steps of one stored route. An ID no Host carries is
// kept as a step with no Host, so that the route is refused where it is
// started, with a reason, rather than passed over here without one.
func (m *Manager) jumpHopsOf(ids []uint, hostByID map[uint]*models.Host) ([]jumpHop, error) {
	hops := make([]jumpHop, 0, len(ids))

	for i, id := range ids {
		host, ok := hostByID[id]
		if !ok {
			hops = append(hops, jumpHop{id: id})
			continue
		}

		creds, err := m.hostCredentials(host)
		if err != nil {
			return nil, &JumpError{Seq: i + 1, HostID: host.ID, Address: hostServer(host), Err: err}
		}

		hops = append(hops, jumpHop{id: id, host: host, creds: creds})
	}

	return hops, nil
}

// hostServer is the address the SSH server of a Host is dialled at.
func hostServer(host *models.Host) string {
	return dialAddress(net.JoinHostPort(host.Address, strconv.Itoa(host.Port)))
}

// routeRefusal is a jump route that is not dialled at all, and the status and
// the reason what it was for is left in. It is decided before anything is
// dialled, from what is stored, so that no attempt is made that could only
// fail or that would connect to a Host nobody is to connect to.
//
// jump is the same refusal as the reason a connection stopped on its route,
// naming the step and the Host where the refusal is about one of them, and
// code and values are the sentence of reason and what it is written with, the
// way failureOf names a failure.
type routeRefusal struct {
	status string
	reason string
	code   string
	values map[string]string
	jump   jumpFailure
}

// refuseRoute builds a refusal whose reason is format written with args.
func refuseRoute(status string, jump jumpFailure, code string, values map[string]string,
	format string, args ...any) *routeRefusal {
	return &routeRefusal{status: status, reason: fmt.Sprintf(format, args...), code: code, values: values, jump: jump}
}

// hopValues are the values of a refusal that names one step of the route.
func hopValues(seq int, id uint, host *models.Host) map[string]string {
	values := map[string]string{
		"seq":     strconv.Itoa(seq),
		"host_id": strconv.FormatUint(uint64(id), 10),
	}

	if host != nil {
		values["address"] = hostServer(host)
	}

	return values
}

func (r *routeRefusal) Error() string {
	return r.reason
}

// checkJumpRoute refuses a route that cannot be dialled as it is stored. The
// API refuses these where a route is written, and this is what stands where
// one was written some other way, into the table by hand or by a release that
// did not ask.
//
// A route longer than MaxJumps, one naming a Host that is not there, one that
// passes through the Host it is for and one that passes through a Host twice
// are errors in what is stored, and are checked first over the whole route. A
// route that passes through itself goes round in a circle, and passing through
// a Host twice is a longer way to the same place with a second login on it. A
// Host passed through that is disabled comes after those, since it is a route
// that is right and waits for the Host to be enabled.
func checkJumpRoute(host *models.Host, hops []jumpHop) *routeRefusal {
	if len(hops) > MaxJumps {
		return refuseRoute(localStatusError, jumpFailure{reason: JumpReasonRoute}, FailureJumpRouteTooLong,
			map[string]string{"count": strconv.Itoa(len(hops)), "max": strconv.Itoa(MaxJumps)},
			"the jump route of this Host has %d jump hosts, and a route may have %d at most",
			len(hops), MaxJumps)
	}

	seen := make(map[uint]int, len(hops))
	for i, hop := range hops {
		at := jumpFailure{seq: i + 1, hostID: hop.id, reason: JumpReasonRoute}

		if hop.host == nil {
			return refuseRoute(localStatusError, at, FailureJumpNotRegistered, hopValues(i+1, hop.id, nil),
				"jump %d names host #%d, which is not registered", i+1, hop.id)
		}

		if hop.id == host.ID {
			return refuseRoute(localStatusError, at, FailureJumpIsSelf, hopValues(i+1, hop.id, hop.host),
				"jump %d (host #%d %s) is this Host itself", i+1, hop.id, hostServer(hop.host))
		}

		if first, ok := seen[hop.id]; ok {
			values := hopValues(i+1, hop.id, hop.host)
			values["first"] = strconv.Itoa(first)

			return refuseRoute(localStatusError, at, FailureJumpRepeated, values,
				"jump %d (host #%d %s) is jump %d as well", i+1, hop.id, hostServer(hop.host), first)
		}
		seen[hop.id] = i + 1
	}

	for i, hop := range hops {
		if !hop.host.Enabled {
			return refuseRoute(StatusJumpHostDisabled, jumpFailure{seq: i + 1, hostID: hop.id, reason: JumpReasonDisabled},
				FailureJumpDisabled, hopValues(i+1, hop.id, hop.host),
				"jump %d (host #%d %s) is disabled, so the route to this Host is not dialled",
				i+1, hop.id, hostServer(hop.host))
		}
	}

	return nil
}

// jumpRoute builds what the connection to host is made through: one hop per
// Host of its jump route, each with the user, the credentials and the trusted
// host key of that Host. A host key that is refused on a hop is written to the
// row of the Host passed through, which is the one that presented it and the
// one an approval has to be given to.
//
// A route that is not to be dialled comes back as a refusal and no hops. A
// Host passed through that has nothing to log in with is an error, the way
// one the connection is for is at StartTunnel.
func (m *Manager) jumpRoute(host *models.Host, hops []jumpHop) ([]sshHop, *routeRefusal, error) {
	if len(hops) == 0 {
		return nil, nil, nil
	}

	if refusal := checkJumpRoute(host, hops); refusal != nil {
		return nil, refusal, nil
	}

	route := make([]sshHop, 0, len(hops))
	for i, hop := range hops {
		auth, _, err := m.hostAuth(hop.host)
		if err != nil {
			return nil, nil, &JumpError{Seq: i + 1, HostID: hop.id, Address: hostServer(hop.host), Err: err}
		}

		route = append(route, sshHop{
			hostID: hop.id,
			addr:   hostServer(hop.host),
			config: m.clientConfig(hop.host, auth),
			login:  m.hopLogin(hop.host, hop.creds),
		})
	}

	return route, nil, nil
}

// clientConfig is what a connection to one Host is made with. The tunnels, the
// local forwards, the SOCKS5 proxies and every Host a jump route passes through
// are connected to with it, so each of them is checked against the key its own
// Host is trusted on.
func (m *Manager) clientConfig(host *models.Host, auth []ssh.AuthMethod) *ssh.ClientConfig {
	return &ssh.ClientConfig{
		User:            host.User,
		Auth:            auth,
		HostKeyCallback: m.hostKeyCallback(host),
		Timeout:         time.Second * 10,
	}
}

// jumpFingerprintValues is what the jump route of a Host puts into the
// fingerprint of a connection to it: for every Host passed through, where it
// is, who logs in there and with what, the key it is trusted on and whether it
// is enabled. Those are what the connection is made through, so a change to
// any of them has to reach the connection the way a change to the Host itself
// does, and enabling a Host passed through is what brings back the connections
// that were waiting on it.
//
// A Host with no route puts nothing in, so its fingerprint is the one it had
// before routes existed and an upgrade does not rebuild every connection.
func jumpFingerprintValues(hops []jumpHop) []string {
	if len(hops) == 0 {
		return nil
	}

	values := []string{"jumps", strconv.Itoa(len(hops))}
	for _, hop := range hops {
		values = append(values, strconv.FormatUint(uint64(hop.id), 10))

		if hop.host == nil {
			values = append(values, "missing")
			continue
		}

		values = append(values, "present",
			hop.host.Address, strconv.Itoa(hop.host.Port), hop.host.User,
			hop.creds.password, hop.creds.privateKey, hop.creds.passphrase,
			hop.host.HostKey, strconv.FormatBool(hop.host.Enabled))
	}

	return values
}

// StartTunnel builds and starts the tunnel for one assignment. bindScope is
// what that assignment stored, models.HostServicePort.BindScope, and it decides
// the pair of addresses the forwarded port is asked to be opened on. It is
// passed in rather than read here because the reconcile pass has already read
// every assignment row, and reading it again would put a statement per tunnel
// onto the database every few seconds. jumps is the jump route of the Host,
// read by the pass for the same reason, and empty for a Host that is connected
// to directly.
func (m *Manager) StartTunnel(host *models.Host, sp *models.ServicePort, bindScope string, jumps []jumpHop) error {
	return m.startTunnel(context.Background(), host, sp, bindScope, jumps)
}

// startTunnel is StartTunnel for a reconcile pass, which registers nothing
// once ctx is done. The shutdown and the uninstall cancel the loop before they
// stop every tunnel, and give up waiting for the pass after a while, so a
// start that was building its tunnel when the loop was cancelled can reach
// the registration after StopAllTunnels has looked. It returns errPassStopped
// then.
func (m *Manager) startTunnel(ctx context.Context, host *models.Host, sp *models.ServicePort, bindScope string,
	jumps []jumpHop) error {
	if !host.Enabled {
		m.logger.Info("skipped starting tunnel for disabled Host",
			logid.TunnelStartSkippedHostDisabled.Field(),
			zap.Uint("host_id", host.ID),
			zap.String("host_ip", host.Address),
			zap.Int("service_port", sp.ServicePort))
		return nil
	}

	key := tunnelKey(host.ID, sp.ID)
	if m.tunnelRegistered(key) {
		return fmt.Errorf("tunnel already exists")
	}

	// Everything the tunnel is built from is made before m.mu is taken.
	// Reading the private key of the Host and of every Host its route passes
	// through can take a good part of a second for a key with a passphrase, and m.mu
	// is what the status calls wait on. None of it reads m.tunnels, which is
	// all m.mu guards: the credentials come off the Host rows the caller read,
	// the signer is kept under a lock of its own, and the rest is the cipher,
	// the logger and the database, each of which is safe to share.
	auth, creds, err := m.hostAuth(host)
	if err != nil {
		return err
	}

	route, refusal, err := m.jumpRoute(host, jumps)
	if err != nil {
		return err
	}

	sshConfig := m.clientConfig(host, auth)

	localV4, localV6, server, remote := tunnelAddresses(host, sp, bindScope)

	tunnel := models.Tunnel{
		HostID: host.ID,
		SPID:   sp.ID,
		Status: "starting",
		// The row carries one address because it is the one to connect to,
		// and the scope asks for two. The IPv4 one of the pair stands here
		// until a connection says which of the two opened, which is what
		// every row held before the pair existed and so is what a reader that
		// has not been changed goes on seeing.
		Local:  localV4,
		Server: server,
		Remote: remote,
		// OpenReach is left empty for the same reason, except that for it the
		// empty value is the one that says nothing has been measured. Nothing
		// has been asked of the far side yet, so there is no half of the pair
		// to report as missing.
		OpenReach: "",
	}

	t, err := NewSSHTunnel(
		&tunnel.HostID,
		&tunnel.SPID,
		localV4,
		localV6,
		tunnel.Server,
		tunnel.Remote,
		sshConfig,
		m.logger,
	)
	if err != nil {
		return fmt.Errorf("failed to create tunnel: %w", err)
	}

	t.jumps = route
	t.refusal = refusal
	t.login = m.hopLogin(host, creds)

	// The settings this tunnel is connecting with, so a later pass can tell
	// whether the ones it should have are still the same.
	t.connFP = connectionFingerprint(host, sp, bindScope, creds, jumps)

	m.mu.Lock()

	// A stop of the tunnel under this key that has not finished is waited
	// for, since it is still to delete the row this start is about to make.
	for {
		stopped, stopping := m.stopping[key]
		if !stopping {
			break
		}

		m.mu.Unlock()
		<-stopped
		m.mu.Lock()
	}

	// Asked under m.mu, which StopAllTunnels reads the running tunnels under.
	// A start that registers after it looked comes after the cancel that went
	// before it, so it finds ctx done here, and one that registers before is
	// among the tunnels it stops.
	if ctx.Err() != nil {
		m.mu.Unlock()
		return errPassStopped
	}

	// Asked again under the lock, since another start of the same tunnel can
	// have registered it while this one was being built.
	if _, exists := m.tunnels[key]; exists {
		m.mu.Unlock()
		return fmt.Errorf("tunnel already exists")
	}

	// The tunnel is registered before its row is made, and the row is made
	// with m.mu let go. Making it takes as long as the database does, and
	// every status call and every pass waits on m.mu. Registered, the key is
	// taken for that time, so another start of the same tunnel is refused, and
	// whatever reads m.tunnels finds the tunnel there, which is what it found
	// when it had to wait for the row to be made under the lock. The key is
	// marked in m.starting until the row is made, which StopTunnel waits on.
	started := make(chan struct{})
	m.tunnels[key] = t
	m.starting[key] = started
	m.mu.Unlock()

	err = m.db.Where("host_id = ? AND sp_id = ?", host.ID, sp.ID).
		Attrs(tunnel).
		FirstOrCreate(&tunnel).Error

	if err == nil {
		go func(m *Manager, t *SSHTunnel, tunnel *models.Tunnel) {
			t.Start(m, tunnel)
		}(m, t, &tunnel)
	}

	m.mu.Lock()
	delete(m.starting, key)
	// A tunnel without a row was not started, so it does not keep the key
	// taken. Nothing else took it out in the meantime: a start of the same
	// tunnel is refused and a stop of it waits for this one.
	if err != nil {
		delete(m.tunnels, key)
	}
	m.mu.Unlock()
	close(started)

	if err != nil {
		return fmt.Errorf("failed to create tunnel information: %w", err)
	}

	return nil
}

// tunnelRegistered reports whether a tunnel runs under key, or is being started
// under it and its row is still being made. StartTunnel asks it before
// building anything, so that a tunnel that is running costs no reading of its
// key, and asks again under the lock before it registers one.
func (m *Manager) tunnelRegistered(key string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, exists := m.tunnels[key]
	return exists
}

// StopTunnel stops the tunnel running under the Host and the service port and
// deletes its row.
//
// m.mu is held only to take the tunnel out of m.tunnels and not while it is
// stopped. Stopping it waits for a write of its status that is under way and
// then deletes its row, both of which take as long as the database does, and
// every status call and every pass waits on m.mu. The key is marked in
// m.stopping for that time, which StartTunnel waits on.
//
// A tunnel whose start is still making its row is waited for, and stopped once
// the row is made. That is the tunnel the stop found when the start made the
// row under the lock, and a stop that went ahead would delete a row the start
// then makes. A start that could not make the row leaves nothing to stop.
//
// The key stays marked until the Start of the tunnel has returned as well, for
// up to StartEndWaitLimit (waitForStarts).
func (m *Manager) StopTunnel(hostID uint, spID uint) error {
	return m.stopTunnel(hostID, spID, m.newStopWait())
}

// stopTunnel is StopTunnel with the wait for the Start of the tunnel taken out
// of wait, which a reconcile pass shares between every tunnel it stops.
func (m *Manager) stopTunnel(hostID uint, spID uint, wait *stopWait) error {
	s, err := m.takeTunnel(hostID, spID)
	if err != nil {
		return err
	}

	err = m.stopTaken(s)

	m.waitForStarts([]*stoppingTunnel{s}, wait)
	m.letGo(s)

	if err != nil {
		return fmt.Errorf("failed to stop tunnel: %w", err)
	}

	return nil
}

// tunnelRef names one tunnel by the Host and the service port it runs under.
type tunnelRef struct {
	hostID uint
	spID   uint
}

// stopTunnels is stopTunnel for several tunnels of one reconcile pass. Every
// one of them is stopped first, and their Starts are then waited for together
// out of wait and let go after, the way StopAllTunnels does it. What stopping
// each returned comes back in the order given, as stopTunnel returns it.
//
// A Start whose tunnel is connected cancels its forwarded ports before it ends,
// which takes up to the timeout of the client configuration on a Host that is
// slow to answer the cancel (cancelForwards). Waiting for each Start before
// the next tunnel is stopped would have the cancels run one after the other,
// so the one wait of a pass would be spent on the first few of them, and the
// rest would be let go, and started again, while the Host still held their
// ports.
func (m *Manager) stopTunnels(refs []tunnelRef, wait *stopWait) []error {
	errs := make([]error, len(refs))
	stopped := make([]*stoppingTunnel, 0, len(refs))

	for i, ref := range refs {
		s, err := m.takeTunnel(ref.hostID, ref.spID)
		if err != nil {
			errs[i] = err
			continue
		}

		stopped = append(stopped, s)

		err = m.stopTaken(s)
		if err != nil {
			errs[i] = fmt.Errorf("failed to stop tunnel: %w", err)
		}
	}

	m.waitForStarts(stopped, wait)

	for _, s := range stopped {
		m.letGo(s)
	}

	return errs
}

// StartEndWaitLimit is how long a stop waits for the Start of the tunnel to
// return, and how long a reconcile pass and StopAllTunnels wait for all the
// Starts of the tunnels they stop. One attempt to connect to a Host gives up
// after ten seconds, and nothing else is reconciled while a pass waits. The
// shutdown takes up to this long on top of its own waits, which is why it is
// exported: the stop the Windows service reports is told it.
const StartEndWaitLimit = 30 * time.Second

// stopWait is one wait for the Starts of stopped tunnels, shared by every stop
// that is given it. A pass hands the same one to every tunnel it stops, so
// what it waits in all is the limit once rather than once for every tunnel
// still connecting, one after the other. The limit starts to run the first
// time a stop has a Start to wait for, so the work a pass does before that
// does not eat into it. It is used from one goroutine and has no lock.
//
// cancel, when closed, ends the wait at once, which is what a pass of a loop
// that is being stopped needs. It is nil for a wait that only the limit ends.
type stopWait struct {
	limit    time.Duration
	deadline time.Time
	cancel   <-chan struct{}
}

func (m *Manager) newStopWait() *stopWait {
	return &stopWait{limit: m.startEndWait}
}

// forEnd waits for ended to be closed until the wait runs out and reports
// whether it was.
func (w *stopWait) forEnd(ended <-chan struct{}) bool {
	select {
	case <-ended:
		return true
	default:
	}

	if w.deadline.IsZero() {
		w.deadline = time.Now().Add(w.limit)
	}

	left := time.Until(w.deadline)
	if left > 0 {
		timer := time.NewTimer(left)
		defer timer.Stop()

		select {
		case <-ended:
			return true
		case <-timer.C:
		case <-w.cancel:
		}
	}

	select {
	case <-ended:
		return true
	default:
		return false
	}
}

// stoppingTunnel is a tunnel StopTunnel has taken out of m.tunnels, with the
// key it is marked under in m.stopping and the channel closed when it is let
// go. deleteLeftTunnelRows marks a key the same way for a row whose tunnel is
// gone, and tunnel is nil then.
type stoppingTunnel struct {
	hostID  uint
	spID    uint
	key     string
	tunnel  *SSHTunnel
	stopped chan struct{}
}

// takeTunnel takes the tunnel under the Host and the service port out of
// m.tunnels and marks its key in m.stopping, which StartTunnel waits on until
// letGo. A start that is still making the row of the tunnel is waited for
// first.
func (m *Manager) takeTunnel(hostID uint, spID uint) (*stoppingTunnel, error) {
	key := tunnelKey(hostID, spID)

	m.mu.Lock()
	defer m.mu.Unlock()

	for {
		started, starting := m.starting[key]
		if !starting {
			break
		}

		m.mu.Unlock()
		<-started
		m.mu.Lock()
	}

	tunnel, exists := m.tunnels[key]
	if !exists {
		return nil, ErrTunnelNotExist
	}

	s := &stoppingTunnel{hostID: hostID, spID: spID, key: key, tunnel: tunnel, stopped: make(chan struct{})}
	delete(m.tunnels, key)
	m.stopping[key] = s.stopped

	return s, nil
}

// letGo takes the key of a stopped tunnel out of m.stopping, which lets a
// start under it go ahead.
func (m *Manager) letGo(s *stoppingTunnel) {
	m.mu.Lock()
	delete(m.stopping, s.key)
	m.mu.Unlock()
	close(s.stopped)
}

// stopTaken stops a tunnel takeTunnel took out of m.tunnels. Stop fails only
// when the row of the tunnel could not be deleted, and the row is then left to
// the next reconcile pass. It is recorded while the key is still marked in
// m.stopping, so no start under the key can have made a row of its own yet.
func (m *Manager) stopTaken(s *stoppingTunnel) error {
	err := s.tunnel.Stop(m)
	if err != nil {
		m.mu.Lock()
		m.rowsLeft[s.key] = tunnelRef{hostID: s.hostID, spID: s.spID}
		m.mu.Unlock()
	}

	return err
}

// deleteTunnelRow deletes the row of the tunnel under the Host and the service
// port.
func (m *Manager) deleteTunnelRow(hostID uint, spID uint) error {
	return m.db.Where("host_id = ? and sp_id = ?", hostID, spID).
		Delete(&models.Tunnel{}).Error
}

// deleteLeftTunnelRows deletes again the rows the stops of their tunnels could
// not delete (stopTaken). A reconcile pass calls it before it reads anything,
// so a tunnel the pass starts again under one of the keys makes a row of its
// own rather than taking over the one left, with the status it last had.
//
// The row is the one a start under the same key makes, so it is deleted the
// way StopTunnel deletes it: the key is marked in m.stopping under m.mu, which
// StartTunnel waits on before it registers, and the delete runs with m.mu let
// go. A key a tunnel is registered under is not marked. A running tunnel made
// its row after the stop that left it, and the row is that tunnel's, so it is
// no longer left. A tunnel still being started may yet fail to make its row,
// which leaves the old one, so its key is tried again at the next pass. A key
// marked by a stop that has not finished is tried again at the next pass too.
func (m *Manager) deleteLeftTunnelRows(result *ReconcileResult) {
	var marked []*stoppingTunnel

	m.mu.Lock()
	for key, ref := range m.rowsLeft {
		if _, starting := m.starting[key]; starting {
			continue
		}

		if _, running := m.tunnels[key]; running {
			delete(m.rowsLeft, key)
			continue
		}

		if _, stopping := m.stopping[key]; stopping {
			continue
		}

		s := &stoppingTunnel{hostID: ref.hostID, spID: ref.spID, key: key, stopped: make(chan struct{})}
		m.stopping[key] = s.stopped
		marked = append(marked, s)
	}
	m.mu.Unlock()

	for _, s := range marked {
		err := m.deleteTunnelRow(s.hostID, s.spID)
		if err != nil {
			m.logger.Error("failed to stop tunnel",
				logid.TunnelStopFailed.Field(),
				zap.Error(fmt.Errorf("failed to delete tunnel: %w", err)),
				zap.Uint("host_id", s.hostID),
				zap.Uint("sp_id", s.spID))
			result.Failed++
		} else {
			m.mu.Lock()
			delete(m.rowsLeft, s.key)
			m.mu.Unlock()
		}

		m.letGo(s)
	}
}

// waitForStarts waits for the Start of every tunnel given to return, out of
// the one wait given, and is called after Stop.
//
// Stop closes no connection itself. A Start whose tunnel is connected cancels
// its forwarded ports when it sees the stop and closes the connection after
// them, which takes up to the timeout of the client configuration on a Host
// that does not answer the cancel (cancelForwards), and a Start that was still
// dialing or still asking for the forwarded port ends only once that is done.
// Until then the connection may hold the port on the Host, and a start of the
// same tunnel that asked for it in the meantime would be refused it, or be
// given one address of the pair and keep running on it. A Start that does not
// end within the wait is logged and left to end on its own, which it does as
// soon as it sees the stop. A tunnel whose Start never began has nothing to
// wait for.
//
// It holds no lock while it waits: Start takes the locks of the tunnel and
// m.mu is what every status call waits on.
func (m *Manager) waitForStarts(stopped []*stoppingTunnel, wait *stopWait) {
	for _, s := range stopped {
		ended := s.tunnel.startEnded()
		if ended == nil || wait.forEnd(ended) {
			continue
		}

		m.logger.Warn("a stopped tunnel was still connecting and did not end in time, going on without waiting for it",
			logid.TunnelStopWaitTimedOut.Field(),
			zap.Uint("host_id", s.hostID),
			zap.Uint("sp_id", s.spID),
			zap.Duration("waited", wait.limit),
			zap.String("local", s.tunnel.Local.String()),
			zap.String("server", s.tunnel.Server),
			zap.String("remote", s.tunnel.Remote))
	}
}

func (m *Manager) GetHostTunnels(hostID uint) (*[]models.Tunnel, error) {
	var tunnels []models.Tunnel
	err := m.db.Where("host_id = ?", hostID).Find(&tunnels).Error
	if err != nil {
		m.logger.Error(fmt.Sprintf("failed to fetch Host's tunnels (host_id=%d)", hostID),
			logid.TunnelHostTunnelsFetchFailed.Field(),
			zap.Uint("host_id", hostID),
			zap.Error(err))
		return nil, fmt.Errorf("failed to fetch Host's tunnels (host_id=%d): %w", hostID, err)
	}

	return &tunnels, nil
}

func (m *Manager) GetAllTunnels() (*[]models.Tunnel, error) {
	var tunnels []models.Tunnel
	err := m.db.Find(&tunnels).Error
	if err != nil {
		m.logger.Error("failed to fetch tunnels", logid.TunnelTunnelsFetchFailed.Field(), zap.Error(err))
		return nil, fmt.Errorf("failed to fetch tunnels: %w", err)
	}

	return &tunnels, nil
}

// RestoreAllTunnels starts the tunnels that should be running. It is the first
// reconcile pass: the process holds no tunnel yet, so every combination of the
// desired state is started here. The tunnel rows left by the previous process
// are dropped first, because the SSH connections they describe died with it.
func (m *Manager) RestoreAllTunnels() error {
	err := m.db.Where("1 = 1").Delete(&models.Tunnel{}).Error
	if err != nil {
		m.logger.Error("failed to reset tunnel status", logid.TunnelStatusResetFailed.Field(), zap.Error(err))
		return fmt.Errorf("failed to reset tunnel status: %w", err)
	}

	result, err := m.Reconcile()
	if err != nil {
		m.logger.Error("failed to restore tunnels", logid.TunnelRestoreFailed.Field(), zap.Error(err))
		return err
	}

	m.logger.Info("restored tunnels",
		logid.TunnelRestored.Field(),
		zap.Int("started", result.Started),
		zap.Int("failed", result.Failed))

	return nil
}

// StopAllTunnels stops every running tunnel, local forward and SOCKS5 proxy.
// It is a reconcile pass with an empty desired state, and it reads no rows:
// what is running is in m.tunnels, m.localForwards and m.socksProxies, and a
// database that is away on shutdown must not leave a tunnel up.
//
// Every tunnel is stopped first and their Starts are waited for together
// afterwards, against one limit for all of them. Waiting after each stop would
// add the wait of every tunnel that was still connecting to the shutdown, one
// after the other.
func (m *Manager) StopAllTunnels() {
	defer m.stopAllSocks()
	defer m.stopAllLocalForwards()

	var stopped []*stoppingTunnel

	for _, key := range m.runningTunnelKeys() {
		hostID, spID, ok := parseTunnelKey(key)
		if !ok {
			m.logger.Error("a running tunnel is registered under a key that cannot be read",
				logid.TunnelKeyUnreadable.Field(),
				zap.String("tunnel_key", key))
			continue
		}

		s, err := m.takeTunnel(hostID, spID)
		if err != nil {
			m.logger.Debug("no tunnel to stop",
				logid.TunnelStopSkippedNotRunning.Field(),
				zap.Uint("host_id", hostID),
				zap.Uint("sp_id", spID))
			continue
		}

		stopped = append(stopped, s)

		err = m.stopTaken(s)
		if err != nil {
			m.logger.Error("failed to stop tunnel",
				logid.TunnelStopFailed.Field(),
				zap.Error(fmt.Errorf("failed to stop tunnel: %w", err)),
				zap.Uint("host_id", hostID),
				zap.Uint("sp_id", spID))
		}
	}

	m.waitForStarts(stopped, m.newStopWait())

	for _, s := range stopped {
		m.letGo(s)
	}
}
