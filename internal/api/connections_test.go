package api

import (
	"testing"

	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/tunnel"
)

// TestTheAnswersCarryTheConnectionsOfAForward holds the status table, the
// local forwards of a Host and the Host itself to what a running forward
// reports about the SSH connections it holds. A forward that does not run
// holds none, and a tunnel row says nothing about it.
func TestTheAnswersCarryTheConnectionsOfAForward(t *testing.T) {
	hosts := []models.Host{statusHost(1, true)}

	states := map[tunnel.LocalForwardKey]tunnel.LocalForwardState{
		{HostID: 1, Number: 1}: {Status: "connected", OpenReach: "both", Connections: 3},
	}

	db := newRowsDB(t, hosts, nil, nil)
	storeLocalForwards(t, db, []models.LocalForward{
		statusLocalForward(1, 1, 19000, models.BindScopeLoopback, true),
		statusLocalForward(2, 1, 19001, models.BindScopeLoopback, true),
	})

	rows, _ := statusRowsWithStates(t, db, "/api/status", states)
	if len(rows) != 2 {
		t.Fatalf("the answer carries %d rows, want 2", len(rows))
	}

	want := map[float64]float64{1: 3, 2: 0}
	for _, row := range rows {
		number, _ := row["number"].(float64)

		if got, _ := row["connections"].(float64); got != want[number] {
			t.Fatalf("local forward %v carries connections %v, want %v", number, row["connections"], want[number])
		}
	}

	lf := statusLocalForward(1, 1, 19000, models.BindScopeLoopback, true)
	if got := localForwardViewOf(lf, true, states).Connections; got != 3 {
		t.Fatalf("a running forward on 3 connections is viewed with connections %d", got)
	}
	if got := localForwardViewOf(lf, false, states).Connections; got != 0 {
		t.Fatalf("a forward of a disabled Host is viewed with connections %d, want 0", got)
	}

	host := statusHost(1, true)
	host.SocksEnabled = true
	host.SocksPort = 1080

	socks := map[uint]tunnel.SocksState{1: {Status: "connected", Connections: 2}}
	if got := hostViewOf(host, nil, socks).SocksConnections; got != 2 {
		t.Fatalf("a running proxy on 2 connections is viewed with socks_connections %d", got)
	}
	if got := hostViewOf(host, nil, nil).SocksConnections; got != 0 {
		t.Fatalf("a proxy that does not run is viewed with socks_connections %d, want 0", got)
	}
}

// TestATunnelRowSaysNothingOfConnections is the other half: the row of a
// service port is what it was before the local forwards stood beside it.
func TestATunnelRowSaysNothingOfConnections(t *testing.T) {
	row := tunnelStatusRow(models.Tunnel{HostID: 1, SPID: 1, Status: "connected"})
	if row.row.Connections != nil {
		t.Fatalf("a tunnel row carries connections %d, want it left out", *row.row.Connections)
	}
}
