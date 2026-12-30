package tunnel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// defaultReconcileIntervalSec is the period the loop falls back to when it is
// given an interval no ticker can be built from. The configuration rejects such
// a value, so it only applies to a caller that built the interval itself.
const defaultReconcileIntervalSec = 5

// ReconcileResult reports what a single pass changed. It is meant to be logged,
// nothing branches on it.
type ReconcileResult struct {
	Started int
	Stopped int
	// Restarted counts the tunnels that were running with connection settings
	// that are no longer the ones they should have, and were stopped and
	// started again in this pass.
	Restarted int
	Failed    int
}

// desiredTunnel is one combination that should be running, with the rows
// StartTunnel needs, so the pass does not read them a second time.
type desiredTunnel struct {
	host *models.Host
	sp   *models.ServicePort
	// bindScope is what the assignment row of this combination stored, and it
	// decides the pair of addresses the forwarded port is asked to be opened
	// on. It is carried here rather than looked up where the tunnel is built,
	// because the assignment row is read by the pass already and is the only
	// place this answer exists.
	bindScope string
}

// connFingerprint stands for the connection settings a tunnel was built from.
// It is an array so it can be compared with ==, and it is never formatted, so
// it cannot reach a log.
type connFingerprint [sha256.Size]byte

// connectionFingerprint derives the fingerprint of the settings a tunnel for
// this combination is built from: the server, remote and local addresses, the
// user, and every credential it logs in with.
//
// The credentials go in as the plaintext they were opened to, not as the values
// the row holds. The stored form is sealed with a fresh nonce every time it is
// written, so the same password would give a different fingerprint on every
// pass and every pass would restart the tunnel.
//
// The private key and its passphrase are in here for the same reason the
// password is. Without them a Host whose key is replaced keeps its tunnel on
// the key it was built with: the save answers as though it took, and the new
// key is not tried until something else drops the connection, which may be
// hours later and looks like the key failing rather than the key never having
// been used.
//
// The bind scope is in here because it decides the local addresses, and those
// are what the tunnel asks the far side to open. A scope that was changed has
// to reach the connection, and the only way a forward changes the address it is
// bound to is by being opened again.
//
// The host key the Host is trusted on is in here because approving one is a
// change to how the connection is made rather than to what it logs in with.
// The trust is read where the tunnel is built, so a tunnel that was refused
// for a key nobody had approved goes on being refused against the empty value
// it was built with. Without this, approving a key would take hold only when
// something else brought the connection down, and a tunnel that was refused
// has no connection left to bring down: it would stay down until the process
// was restarted.
//
// The jump route is in here because every Host it passes through is part of
// the way the connection is made. What each of them puts in, and why a Host
// with no route puts in nothing, is at jumpFingerprintValues.
//
// Every value is written with its length in front, so that two different sets
// of settings cannot produce the same input to the hash.
func connectionFingerprint(host *models.Host, sp *models.ServicePort, bindScope string, creds hostCreds,
	jumps []jumpHop) connFingerprint {
	localV4, localV6, server, remote := tunnelAddresses(host, sp, bindScope)

	h := sha256.New()
	for _, value := range append([]string{
		server, remote, localV4, localV6, host.User,
		creds.password, creds.privateKey, creds.passphrase,
		host.HostKey,
	}, jumpFingerprintValues(jumps)...) {
		_, _ = fmt.Fprintf(h, "%d:%s", len(value), value)
	}

	return connFingerprint(h.Sum(nil))
}

// tunnelKey is the key a tunnel is registered under in m.tunnels.
func tunnelKey(hostID, spID uint) string {
	return fmt.Sprintf("%d-%d", hostID, spID)
}

// parseTunnelKey splits a key of m.tunnels back into the identifiers it was
// built from.
func parseTunnelKey(key string) (uint, uint, bool) {
	hostPart, spPart, found := strings.Cut(key, "-")
	if !found {
		return 0, 0, false
	}

	hostID, err := strconv.ParseUint(hostPart, 10, 0)
	if err != nil {
		return 0, 0, false
	}

	spID, err := strconv.ParseUint(spPart, 10, 0)
	if err != nil {
		return 0, 0, false
	}

	return uint(hostID), uint(spID), true
}

// desiredTunnels reads the state the tunnels should be in: every service port
// that is assigned to a Host, on every Host that is enabled. A Host that is not
// enabled is left out here, so the tunnels of a Host that was just disabled
// count as running without being wanted and are stopped. Its assignments stay
// in the table, so enabling it again brings its tunnels back.
//
// An assignment that is switched off is left out the same way, and for the
// same reason: its tunnel counts as running without being wanted and is
// stopped, and the row stays, scope and all, so switching it on again brings
// the tunnel back.
//
// The three tables are read once each and paired in memory by
// desiredTunnelsOf, which every pass of the reconcile loop runs through
// readPassRows, so a statement per assignment would put the number of tunnels
// of this installation onto the database every few seconds. desiredTunnels is
// that same read for DesiredTunnelCount before the first pass has completed,
// and it goes through readPassRows as well, so that the count is taken from
// the tables as one transaction sees them. Read one after another, a change
// committed between two of the reads is seen in part: an assignment moved to a
// Host stored with it would name a Host read before the Host was, and be
// passed over.
//
// An assignment naming a Host or a service port that is not there is passed
// over. Nothing can be built from it: the address, the port and the credentials
// all sit on the rows that are gone. It is not logged, because the loop would
// report the same row on every pass for as long as it exists, and it is not
// deleted either, because this is the read side of the loop and a delete here
// would race the handler that is removing the rows.
func (m *Manager) desiredTunnels() (map[string]desiredTunnel, error) {
	rows, err := m.readPassRows()
	if err != nil {
		return nil, err
	}

	return rows.desired, nil
}

// hostsByID reads every Host through db, keyed by its ID. A pass reads it once
// and builds both the tunnels and the local forwards that should run from it.
func hostsByID(db *gorm.DB) (map[uint]*models.Host, error) {
	var hosts []models.Host
	err := db.Find(&hosts).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch hosts: %w", err)
	}

	hostByID := make(map[uint]*models.Host, len(hosts))
	for i := range hosts {
		hostByID[hosts[i].ID] = &hosts[i]
	}

	return hostByID, nil
}

// desiredTunnelsOf is desiredTunnels over Hosts that were read already, with
// the service ports and the assignments read through db.
func desiredTunnelsOf(db *gorm.DB, hostByID map[uint]*models.Host) (map[string]desiredTunnel, error) {
	var servicePorts []models.ServicePort
	err := db.Find(&servicePorts).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch service ports: %w", err)
	}

	var assignments []models.HostServicePort
	err = db.Find(&assignments).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch service port assignments: %w", err)
	}

	spByID := make(map[uint]*models.ServicePort, len(servicePorts))
	for i := range servicePorts {
		spByID[servicePorts[i].ID] = &servicePorts[i]
	}

	desired := make(map[string]desiredTunnel, len(assignments))
	for _, assignment := range assignments {
		if !assignment.Enabled {
			continue
		}

		host, ok := hostByID[assignment.HostID]
		if !ok || !host.Enabled {
			continue
		}

		sp, ok := spByID[assignment.SPID]
		if !ok {
			continue
		}

		desired[tunnelKey(host.ID, sp.ID)] = desiredTunnel{
			host:      host,
			sp:        sp,
			bindScope: assignment.BindScope,
		}
	}

	return desired, nil
}

// runningTunnelKeys returns the keys of the tunnels that are running. The lock
// is released before the caller starts or stops anything, because StartTunnel
// and StopTunnel take it themselves.
func (m *Manager) runningTunnelKeys() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	keys := make([]string, 0, len(m.tunnels))
	for key := range m.tunnels {
		keys = append(keys, key)
	}

	return keys
}

// runningTunnelFingerprints returns the connection fingerprint of every tunnel
// that is running, keyed the way m.tunnels is. The lock is released before the
// caller starts or stops anything, because StartTunnel and StopTunnel take it
// themselves. A fingerprint is written before its tunnel is registered and
// never again, so reading it here reads the settings that tunnel was built
// from.
func (m *Manager) runningTunnelFingerprints() map[string]connFingerprint {
	m.mu.RLock()
	defer m.mu.RUnlock()

	running := make(map[string]connFingerprint, len(m.tunnels))
	for key, t := range m.tunnels {
		running[key] = t.connFP
	}

	return running
}

// tunnelServers returns the addresses of the SSH servers the tunnels a pass is
// about to stop were built to connect to, which for a Host whose address
// changed is the one before the change.
func (m *Manager) tunnelServers(leftover []tunnelRef, restarts []tunnelRestart) map[string]bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	servers := make(map[string]bool)

	add := func(hostID uint, spID uint) {
		t, ok := m.tunnels[tunnelKey(hostID, spID)]
		if ok {
			servers[t.Server] = true
		}
	}

	for _, ref := range leftover {
		add(ref.hostID, ref.spID)
	}

	for _, r := range restarts {
		add(r.want.host.ID, r.want.sp.ID)
	}

	return servers
}

// tunnelRestart is a running tunnel a pass restarts, with the jump route it is
// started again on.
type tunnelRestart struct {
	want  desiredTunnel
	jumps []jumpHop
}

// tunnelStart is a missing tunnel a pass starts, with the jump route it is
// started on, or with what kept the credentials of that route from opening.
type tunnelStart struct {
	want     desiredTunnel
	jumps    []jumpHop
	routeErr error
}

// restartTunnels starts running tunnels again that the pass has just stopped,
// which is what a change to the connection settings needs: the settings are
// read when the tunnel is built, so an existing one keeps using the old ones.
// stopErrs is what stopping each of them returned. A stop that failed leaves
// the tunnel as it is, and a start that fails leaves nothing running under the
// key. Either way the next pass sees the difference again and tries again. A
// pass whose loop was stopped in the meantime starts none of them again: the
// tunnels are being stopped for good.
func (m *Manager) restartTunnels(ctx context.Context, restarts []tunnelRestart, stopErrs []error,
	result *ReconcileResult) {
	for i, r := range restarts {
		if ctx.Err() != nil {
			return
		}

		err := stopErrs[i]
		if err == nil || errors.Is(err, ErrTunnelNotExist) {
			err = m.startTunnel(ctx, r.want.host, r.want.sp, r.want.bindScope, r.jumps)
		}
		if errors.Is(err, errPassStopped) {
			return
		}
		if err != nil {
			m.logger.Error("failed to restart a tunnel whose connection settings changed",
				logid.TunnelRestartFailed.Field(),
				zap.Error(err),
				zap.Uint("host_id", r.want.host.ID),
				zap.Uint("sp_id", r.want.sp.ID))
			result.Failed++
			continue
		}

		result.Restarted++
	}
}

// startTunnels starts the tunnels a pass found missing. A pass whose loop was
// stopped in the meantime starts none of the rest.
func (m *Manager) startTunnels(ctx context.Context, starts []tunnelStart, result *ReconcileResult) {
	for _, s := range starts {
		if ctx.Err() != nil {
			return
		}

		err := s.routeErr
		if err == nil {
			err = m.startTunnel(ctx, s.want.host, s.want.sp, s.want.bindScope, s.jumps)
		}
		if errors.Is(err, errPassStopped) {
			return
		}
		if err != nil {
			m.logger.Error("failed to start tunnel",
				logid.TunnelStartFailed.Field(),
				zap.Error(err),
				zap.String("host_ip", s.want.host.Address),
				zap.Int("service_port", s.want.sp.ServicePort))
			result.Failed++
			continue
		}

		result.Started++
	}
}

// passRows is what a pass reads from the database: every Host keyed by its
// ID, the tunnels and the local forwards that should be running, and the jump
// routes as they are stored.
type passRows struct {
	hostByID     map[uint]*models.Host
	desired      map[string]desiredTunnel
	desiredLocal map[LocalForwardKey]desiredLocalForward
	routes       map[uint][]uint
}

// readPassRows reads the five tables a pass is decided from in one
// transaction, so that they are read as they stood at one moment. Read one
// after another, a change another request commits between two of the reads
// is seen in part: a Host stored and put on the jump route of another after
// the Hosts were read leaves a route naming a Host the pass does not hold, and
// what runs over that route is refused until the next pass.
//
// The transaction is let go before anything is opened, started, stopped or
// written. The pool holds a single connection (internal/database,
// SetMaxOpenConns(1)), so every request waits for as long as the transaction
// is open, and opening credentials and dialling Hosts are the slow part of a
// pass.
func (m *Manager) readPassRows() (passRows, error) {
	tx := m.db.Begin()
	if tx.Error != nil {
		return passRows{}, fmt.Errorf("failed to start the transaction of a pass: %w", tx.Error)
	}
	// Nothing is written in the transaction, so rolling it back is how it is
	// ended, on every path, a panic in one of the reads included, which would
	// otherwise leave it holding the one connection.
	defer tx.Rollback()

	var rows passRows
	var err error

	rows.hostByID, err = hostsByID(tx)
	if err != nil {
		return passRows{}, err
	}

	rows.desired, err = desiredTunnelsOf(tx, rows.hostByID)
	if err != nil {
		return passRows{}, err
	}

	rows.desiredLocal, err = desiredLocalForwardsOf(tx, rows.hostByID)
	if err != nil {
		return passRows{}, err
	}

	rows.routes, err = jumpRoutes(tx)
	if err != nil {
		return passRows{}, err
	}

	return rows, nil
}

// Reconcile brings the running tunnels in line with the ones that should be
// running, once. What is missing is started and what is left over is stopped.
// A combination that is on both sides is left alone as long as it is running on
// the connection settings it should have, and stopped and started again when it
// is not, because those settings are only read when the tunnel is built. A
// database that cannot be read ends the pass before anything is changed.
//
// The local forwards are brought in line the same way after the tunnels, and
// counted in the same result. Their rows are read before anything is changed,
// with the rest of the desired state. The SOCKS5 proxies follow last; they are
// read off the Hosts, which the pass has already.
//
// The jump routes are read once for the pass as well, and every Host that has
// one has it opened once, which is what all three of them are started and
// compared with. A route whose credentials do not open is answered the way a
// Host whose own credentials do not open is: what runs keeps running, and
// nothing is started on it.
//
// A pass that completes keeps how many tunnels and local forwards it wanted,
// which is what DesiredTunnelCount and DesiredLocalForwardCount answer. A pass
// that could not read the database keeps nothing, and the counts stay those of
// the last pass that could.
func (m *Manager) Reconcile() (ReconcileResult, error) {
	return m.reconcile(context.Background())
}

// reconcile is Reconcile for a pass of RunReconcileLoop, which ends early once
// ctx is done. The shutdown stops the loop, waits for it a short while and then
// stops every tunnel, so a pass still running then must start nothing more: it
// would start a tunnel behind the shutdown that stopped them all. The wait for
// the Starts of what it stops ends with ctx as well, since nothing is going to
// be started after it.
func (m *Manager) reconcile(ctx context.Context) (ReconcileResult, error) {
	var result ReconcileResult

	defer m.logins.beginPass()()

	// Every tunnel the pass stops waits for its Start out of this one wait, so
	// a pass that meets several tunnels still connecting is held up by the
	// limit once and not once for each of them. The tunnels stopped for one
	// reason, a reconnect, a change of settings or no longer being wanted, are
	// all stopped before their Starts are waited for (stopTunnels), so the
	// cancels of their forwards run together.
	wait := m.newStopWait()
	wait.cancel = ctx.Done()

	m.deleteLeftTunnelRows(&result)

	rows, err := m.readPassRows()
	if err != nil {
		return result, err
	}

	hostByID := rows.hostByID
	desired := rows.desired
	desiredLocal := rows.desiredLocal

	// The keys of Hosts that have been removed are let go here, since nothing
	// connects with them any more, and so is the record of a value that did
	// not open once its Host is removed or the value replaced.
	m.signers.retain(hostByID)
	m.undecryptable.retain(hostByID)

	routes := m.hostRoutesOf(hostByID, rows.routes)

	// The Hosts somebody asked to reconnect have what runs over them stopped
	// before anything is compared, so that the loops below find it missing and
	// start it again on a new connection. It is stopped here, inside the pass,
	// rather than by the request, so that it cannot race a pass that is
	// starting or stopping the same forwards.
	m.dropReconnecting(&result, wait)

	running := m.runningTunnelFingerprints()

	var starts []tunnelStart
	var restarts []tunnelRestart

	for key, want := range desired {
		if ctx.Err() != nil {
			return result, nil
		}

		route := routes[want.host.ID]
		current, isRunning := running[key]
		if !isRunning {
			starts = append(starts, tunnelStart{want: want, jumps: route.hops, routeErr: route.err})
			continue
		}

		// A credential that does not decrypt, of the Host or of a Host its
		// route passes through, says nothing about whether the settings
		// changed, and a tunnel restarted on it could not be started again. It
		// keeps running on what it has. hostCredentials logs why, the first
		// time the value is met.
		creds, err := m.hostCredentials(want.host)
		if err != nil || route.err != nil {
			result.Failed++
			continue
		}

		if connectionFingerprint(want.host, want.sp, want.bindScope, creds, route.hops) == current {
			continue
		}

		restarts = append(restarts, tunnelRestart{want: want, jumps: route.hops})
	}

	var leftover []tunnelRef

	for key := range running {
		_, want := desired[key]
		if want {
			continue
		}

		hostID, spID, ok := parseTunnelKey(key)
		if !ok {
			m.logger.Error("a running tunnel is registered under a key that cannot be read",
				logid.TunnelKeyUnreadable.Field(),
				zap.String("tunnel_key", key))
			result.Failed++
			continue
		}

		leftover = append(leftover, tunnelRef{hostID: hostID, spID: spID})
	}

	// What a tunnel opens is a port of the SSH server, and a tunnel can be
	// wanted on the port another lets go of in this pass: a service port taken
	// out and put back under another id, or two that traded their ports. So
	// everything that goes is stopped, and its ports given back, before
	// anything is started on the same server. Started first, it would be
	// refused the port, or be given one address of the pair and stay that way,
	// open to half of what was asked for. A tunnel on a server nothing is
	// stopped on waits for none of it, since a Host that is slow to answer can
	// hold the stops up for as long as the wait of the pass.
	releasing := m.tunnelServers(leftover, restarts)

	var first, after []tunnelStart

	for _, s := range starts {
		_, _, server, _ := tunnelAddresses(s.want.host, s.want.sp, s.want.bindScope)
		if releasing[server] {
			after = append(after, s)
		} else {
			first = append(first, s)
		}
	}

	m.startTunnels(ctx, first, &result)
	if ctx.Err() != nil {
		return result, nil
	}

	refs := make([]tunnelRef, 0, len(leftover)+len(restarts))
	refs = append(refs, leftover...)

	for _, r := range restarts {
		refs = append(refs, tunnelRef{hostID: r.want.host.ID, spID: r.want.sp.ID})
	}

	stopErrs := m.stopTunnels(refs, wait)

	for i, err := range stopErrs[:len(leftover)] {
		if err != nil {
			if errors.Is(err, ErrTunnelNotExist) {
				// Already gone, which is what this pass wanted.
				continue
			}

			m.logger.Error("failed to stop tunnel",
				logid.TunnelStopFailed.Field(),
				zap.Error(err),
				zap.Uint("host_id", leftover[i].hostID),
				zap.Uint("sp_id", leftover[i].spID))
			result.Failed++
			continue
		}

		result.Stopped++
	}

	m.restartTunnels(ctx, restarts, stopErrs[len(leftover):], &result)
	m.startTunnels(ctx, after, &result)

	if ctx.Err() != nil {
		return result, nil
	}

	// The local forwards and the proxies are all stopped before any of them
	// is started, for the reason stopLocalForwardsOfPass gives: one of them
	// can be moved to the port another lets go of in this pass.
	localStarts := m.stopLocalForwardsOfPass(desiredLocal, routes, &result)
	socksStarts := m.stopSocksOfPass(desiredSocksOf(hostByID), routes, &result)

	// The stops above can take a while, and a loop told to stop in the
	// meantime is one whose forwards are being stopped for good: starting
	// them now would open them after that.
	if ctx.Err() != nil {
		return result, nil
	}

	m.startLocalForwardsOfPass(ctx, localStarts, &result)
	m.startSocksOfPass(ctx, socksStarts, &result)

	m.keepDesiredCounts(desiredCounts{tunnels: len(desired), localForwards: len(desiredLocal)})

	return result, nil
}

// WakeReconcile asks for a reconcile pass. It never blocks and never waits for
// the pass, so a request handler can call it and answer right away. A wake-up
// that is already queued is left as it is, because a pass reads the state at
// the time it runs and so covers every change made before it.
func (m *Manager) WakeReconcile() {
	select {
	case m.reconcileWake <- struct{}{}:
	default:
	}
}

// reconcileInterval returns how long the loop waits for the next pass when no
// wake-up arrives.
func reconcileInterval(intervalSec int) time.Duration {
	if intervalSec <= 0 {
		intervalSec = defaultReconcileIntervalSec
	}

	return time.Duration(intervalSec) * time.Second
}

// RunReconcileLoop reconciles until ctx is done. It runs a pass right away and
// then whenever WakeReconcile is called or the interval elapses. A pass that
// could not read the database is skipped and the loop waits for the next
// reason to run, so a database that is briefly away does not end it.
func (m *Manager) RunReconcileLoop(ctx context.Context, intervalSec int) {
	ticker := time.NewTicker(reconcileInterval(intervalSec))
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		result, err := m.reconcile(ctx)
		if err != nil {
			m.logger.Error("reconcile pass failed, waiting for the next one", logid.TunnelReconcileFailed.Field(), zap.Error(err))
		} else if result.Started > 0 || result.Stopped > 0 || result.Restarted > 0 || result.Failed > 0 {
			m.logger.Info("reconciled tunnels",
				logid.TunnelReconciled.Field(),
				zap.Int("started", result.Started),
				zap.Int("stopped", result.Stopped),
				zap.Int("restarted", result.Restarted),
				zap.Int("failed", result.Failed))
		}

		select {
		case <-ctx.Done():
			return
		case <-m.reconcileWake:
		case <-ticker.C:
		}
	}
}

// keepDesiredCounts records what a pass that completed wanted running, for
// DesiredTunnelCount and DesiredLocalForwardCount to answer from.
func (m *Manager) keepDesiredCounts(counts desiredCounts) {
	m.desiredMu.Lock()
	defer m.desiredMu.Unlock()

	m.desiredCounts = counts
	m.desiredCounted = true
}

// keptDesiredCounts returns what the last pass that completed wanted running,
// and false when no pass has completed yet.
func (m *Manager) keptDesiredCounts() (desiredCounts, bool) {
	m.desiredMu.Lock()
	defer m.desiredMu.Unlock()

	return m.desiredCounts, m.desiredCounted
}

// DesiredTunnelCount returns how many tunnels should be running. It is the
// size of the desired state of the last pass that completed, so it cannot
// drift from what the loop tries to start, and it reads nothing. A change
// written since that pass shows once the next one completes, which a handler
// that writes one asks for at once by waking the loop. Before the first pass
// has completed it is counted with the code a pass uses. A count above the
// number of tunnels that exist means a pass could not start all of them.
func (m *Manager) DesiredTunnelCount() (int, error) {
	counts, ok := m.keptDesiredCounts()
	if ok {
		return counts.tunnels, nil
	}

	desired, err := m.desiredTunnels()
	if err != nil {
		return 0, err
	}

	return len(desired), nil
}
