package tunnel

import (
	"errors"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"go.uber.org/zap"
)

// ReconnectCounts is how many forwards ran over one Host when it was asked to
// reconnect, its own and those of the Hosts reached through it, which is how
// many the next pass drops and makes again.
type ReconnectCounts struct {
	Tunnels       int `json:"tunnels"`
	LocalForwards int `json:"local_forwards"`
	Socks         int `json:"socks"`
}

// RequestReconnect asks for every connection of one Host to be dropped and made
// again: its service port tunnels, its local forwards and its SOCKS5 proxy, and
// those of every Host whose jump route passes through it.
//
// It is what a change made on the Host needs and nothing here can see. The SSH
// server reads its configuration once for each connection, so a forward that
// was opened before GatewayPorts was changed stays where it was opened, and a
// request for it again on the same connection is answered under the old
// setting. Only a new connection is served under the new one. A Host on the
// jump route of another carries the connections of that one as channels of its
// own, so they are made again with it: its server answers the channels of a
// connection under the setting it read when that connection was made, and a
// connection that kept failing on it waits out the ceiling of its retries
// before it tries again on its own.
//
// Nothing is stopped here. The Host is written down and the loop is woken, and
// the pass that follows stops and starts what runs over it, the way it does
// for a Host whose settings changed. What comes back is what was running now,
// so that a Host with nothing running can be told so.
func (m *Manager) RequestReconnect(hostID uint) ReconnectCounts {
	counts := m.runningOf(hostID)

	m.reconnectMu.Lock()
	m.reconnectHosts[hostID] = true
	m.reconnectMu.Unlock()

	m.WakeReconcile()

	return counts
}

// runningOf counts what runs over one Host. It reads the running forwards and
// nothing else, since the request it answers is not to wait on the database.
func (m *Manager) runningOf(hostID uint) ReconnectCounts {
	over := map[uint]bool{hostID: true}

	return ReconnectCounts{
		Tunnels:       len(m.tunnelsOver(over)),
		LocalForwards: len(m.localForwardsOver(over)),
		Socks:         len(m.socksOver(over)),
	}
}

// runsOver reports whether a connection of hostID made through jumps runs over
// one of hosts: it is a connection of one of them, or one of them is passed
// through on the way. jumps is the route the connection was built on, which is
// empty for one whose route is refused, and nothing is dialled for that one.
func runsOver(hosts map[uint]bool, hostID uint, jumps []sshHop) bool {
	if hosts[hostID] {
		return true
	}

	for _, hop := range jumps {
		if hosts[hop.hostID] {
			return true
		}
	}

	return false
}

// tunnelsOver returns the running tunnels that run over one of hosts. A
// tunnel registered under a key that cannot be read is left to the pass, which
// reports it.
func (m *Manager) tunnelsOver(hosts map[uint]bool) []tunnelRef {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var refs []tunnelRef
	for key, t := range m.tunnels {
		hostID, spID, ok := parseTunnelKey(key)
		if !ok || !runsOver(hosts, hostID, t.jumps) {
			continue
		}

		refs = append(refs, tunnelRef{hostID: hostID, spID: spID})
	}

	return refs
}

// localForwardsOver returns the running local forwards that run over one of
// hosts.
func (m *Manager) localForwardsOver(hosts map[uint]bool) []LocalForwardKey {
	m.localMu.RLock()
	defer m.localMu.RUnlock()

	var keys []LocalForwardKey
	for key, f := range m.localForwards {
		if runsOver(hosts, key.HostID, f.jumps) {
			keys = append(keys, key)
		}
	}

	return keys
}

// socksOver returns the Hosts whose running SOCKS5 proxy runs over one of
// hosts.
func (m *Manager) socksOver(hosts map[uint]bool) []uint {
	m.socksMu.RLock()
	defer m.socksMu.RUnlock()

	var ids []uint
	for id, p := range m.socksProxies {
		if runsOver(hosts, id, p.jumps) {
			ids = append(ids, id)
		}
	}

	return ids
}

// takeReconnects hands back the Hosts asked to reconnect since the last pass
// and empties the set.
func (m *Manager) takeReconnects() map[uint]bool {
	m.reconnectMu.Lock()
	defer m.reconnectMu.Unlock()

	taken := m.reconnectHosts
	m.reconnectHosts = make(map[uint]bool)

	return taken
}

// dropReconnecting stops everything that runs over the Hosts asked to
// reconnect, the forwards of those Hosts and of every Host reached through one
// of them (runsOver). The pass it is called from starts them again, since they are
// still wanted and are no longer running, and each stop is counted as a
// restart of what the pass then starts.
//
// A stop that fails leaves that forward running on its old connection, which
// is logged; the Host is not asked about again, since the request was served
// as far as it could be. The tunnels are all stopped before their Starts are
// waited for, together and out of wait, the one wait of the pass
// (stopTunnels).
func (m *Manager) dropReconnecting(result *ReconcileResult, wait *stopWait) {
	hosts := m.takeReconnects()
	if len(hosts) == 0 {
		return
	}

	refs := m.tunnelsOver(hosts)

	for i, err := range m.stopTunnels(refs, wait) {
		if err != nil && !errors.Is(err, ErrTunnelNotExist) {
			m.logger.Error("failed to stop a tunnel to reconnect it",
				logid.TunnelStopFailed.Field(),
				zap.Error(err),
				zap.Uint("host_id", refs[i].hostID),
				zap.Uint("sp_id", refs[i].spID))
			result.Failed++
		}
	}

	for _, key := range m.localForwardsOver(hosts) {
		err := m.stopLocalForward(key)
		if err != nil && !errors.Is(err, ErrTunnelNotExist) {
			m.logger.Error("failed to stop a local forward to reconnect it",
				logid.TunnelStopFailed.Field(),
				zap.Error(err),
				zap.Uint("host_id", key.HostID),
				zap.Uint("number", key.Number))
			result.Failed++
		}
	}

	for _, hostID := range m.socksOver(hosts) {
		err := m.stopSocks(hostID)
		if err != nil && !errors.Is(err, ErrTunnelNotExist) {
			m.logger.Error("failed to stop a SOCKS5 proxy to reconnect it",
				logid.TunnelStopFailed.Field(),
				zap.Error(err),
				zap.Uint("host_id", hostID))
			result.Failed++
		}
	}

	for hostID := range hosts {
		m.logger.Info("dropped the connections of a Host to make them again",
			logid.TunnelReconnectRequested.Field(),
			zap.Uint("host_id", hostID))
	}
}
