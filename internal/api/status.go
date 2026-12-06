package api

import (
	"github.com/jollaman999/tunnel-manager/internal/models"
	"github.com/jollaman999/tunnel-manager/internal/tunnel"
	"gorm.io/gorm"
)

// The two sorts of forward the status table carries. They are two because they
// run opposite ways: a service port tunnel opens a port on the Host and
// carries it to a service reached from here, and a local forward opens a port
// here and carries it to a target reached from the Host. A row says which one
// it is rather than leaving that to be guessed from the addresses, which look
// alike on both.
const (
	statusKindServicePort  = "service_port"
	statusKindLocalForward = "local_forward"
)

// The three statuses the counts of the status answer are taken over. Each is a
// word a row of either sort carries: what is written on a tunnel row and what a
// running local forward reports are the same words, which is what lets the two
// sorts be counted together.
//
// One status that is none of these words is counted as an error all the same:
// tunnel.StatusJumpHostDisabled, a row whose Host is reached through a Host
// that is disabled. The row belongs to a Host that is on and it does not come
// up, and nothing else in this answer counts it, so it is one more row waiting
// for somebody - to enable the Host passed through or to change the route.
//
// The other statuses - a row still starting, and the two host key refusals -
// are counted under none of the three. They are left out rather than swept
// into the error count, because what an operator does about them is to approve
// or to look at a key, which is what the two counts of Hosts waiting in this
// same answer are for.
const (
	statusConnected    = "connected"
	statusReconnecting = "reconnecting"
	statusError        = "error"
)

// statusRow is one row of the status table, either sort. The tunnel row is
// embedded so that a service port row carries exactly the fields it always
// carried, down to a column added to models.Tunnel later, and a local forward
// fills the few of them that mean something for it: status, last_error,
// retry_count, last_connected_at, jump_seq, jump_host_id and jump_reason from
// what the forward reports, and server, local and remote from where it listens
// and what it reaches. The rest stay at their zero values, because nothing
// measures those for a local forward.
//
// local and remote are the mirror of what they hold on a tunnel row. On a
// tunnel, local is the port opened on the Host and remote the service reached
// from here; on a local forward, local is the port opened on this machine and
// remote the target reached from the Host. Which machine a row is talking
// about is what kind says.
type statusRow struct {
	models.Tunnel
	// Kind is which sort the row is, service_port or local_forward. It is what
	// says which machine local and remote are on, because the two look alike.
	Kind string `json:"kind"`
	// SPID is the service port a tunnel row carries, and null on a local
	// forward row, which no service port carries.
	//
	// It shadows Tunnel.SPID, which is a uint and cannot be empty: a zero
	// there would read as the service port numbered nothing. Both fields are
	// tagged sp_id and this one is the shallower, which is the one
	// encoding/json writes.
	SPID *uint `json:"sp_id"`
	// Number is which forward of its Host a local forward row is, which is
	// what the row is read and changed by. It is left out of a tunnel row
	// rather than written there as null, because a tunnel row is what it was
	// before the forwards stood beside it, field for field, and nothing
	// numbers a tunnel that way.
	Number *uint `json:"number,omitempty"`
	// Connections is how many SSH connections a local forward row holds to
	// its Host, as connections reads on the local forward. It is left out of
	// a tunnel row for the reason Number is, and a tunnel holds one anyway.
	Connections *int `json:"connections,omitempty"`
}

// statusView is what the status call answers with: the counts of the whole
// installation and one page of the status table.
//
// The fields are declared in the alphabetical order of their names, which is
// the order the keys of this answer have always been written in. encoding/json
// writes a struct in the order it is declared, so a field added out of that
// order moves the keys after it in the bytes every client has been reading.
type statusView struct {
	// ConnectedTunnels is how many rows of either sort are connected, over
	// every row and not over the page.
	ConnectedTunnels int `json:"connected_tunnels"`
	// DesiredTunnels is how many rows of either sort should be running as of
	// the last reconcile pass, which a change wakes. It is what the other
	// counts are read against: three connected says nothing about a fourth
	// that could not be started until this says there should be four.
	DesiredTunnels int `json:"desired_tunnels"`
	// ErrorTunnels is how many rows of either sort are in error, over every
	// row. A row in jump_host_disabled, whose route passes through a disabled
	// Host, is counted here, because it is waiting for somebody all the same.
	ErrorTunnels int `json:"error_tunnels"`
	// HostKeysMismatched is how many Hosts answered with a key other than the
	// one approved, over every Host. The Hosts are listed by the host key
	// calls rather than here, because this answer is read every few seconds.
	HostKeysMismatched int64 `json:"host_keys_mismatched"`
	// HostKeysUnapproved is how many Hosts are waiting for their first key to
	// be approved, over every Host, for the reason HostKeysMismatched is.
	HostKeysUnapproved int64 `json:"host_keys_unapproved"`
	// Page is the page answered, counted from 1. A page past the last one is
	// answered with the last page, so this can be below the page asked for.
	Page int `json:"page"`
	// ReconnectingTunnels is how many rows of either sort are reconnecting,
	// over every row. A row that is starting or held up at a host key is in
	// none of the three status counts.
	ReconnectingTunnels int `json:"reconnecting_tunnels"`
	// Size is how many rows a page holds.
	Size int `json:"size"`
	// TotalRows is how many rows of both sorts there are, which is what the
	// pages are cut from. A search narrows it with the rows, where it leaves
	// the counts above over every row.
	TotalRows int64 `json:"total_rows"`
	// Tunnels is the page: the tunnels and the local forwards of each Host
	// together, ordered by Host, then by sort, then by the number a row
	// carries within its sort.
	Tunnels []statusRow `json:"tunnels"`
}

// statusRef identifies one row of the status table in the order the table is
// paged in: the Host that carries it, which sort it is, and the number it has
// within that sort - the service port for a tunnel row and the number on its
// Host for a local forward.
//
// It is read off the two tables on its own, without the rest of the row,
// because the page is a cut through both of them together and there is no way
// to know where that cut falls without having both lists in the one order.
type statusRef struct {
	HostID uint
	Kind   string
	Ref    uint
}

// statusKindOrder is where a sort stands within a Host: the service port
// tunnels first and then the local forwards. It is an order this program
// states rather than the alphabetical one of the words, which would put the
// local forwards first and would change under a sort renamed.
func statusKindOrder(kind string) int {
	if kind == statusKindLocalForward {
		return 1
	}

	return 0
}

// before reports whether this row stands ahead of the other one in the order
// the table is paged in. Host first, so that the rows of one Host are together
// on the page rather than the tunnels of every Host and then the forwards of
// every Host.
func (r statusRef) before(other statusRef) bool {
	if r.HostID != other.HostID {
		return r.HostID < other.HostID
	}

	if statusKindOrder(r.Kind) != statusKindOrder(other.Kind) {
		return statusKindOrder(r.Kind) < statusKindOrder(other.Kind)
	}

	return r.Ref < other.Ref
}

// statusTunnelRefs reads the reference of every tunnel row, in the order the
// tunnel table is read in. Only the two key columns are read: what the page
// needs from the rows that are not on it is where they stand.
func statusTunnelRefs(db *gorm.DB) ([]statusRef, error) {
	var refs []statusRef

	err := db.Model(&models.Tunnel{}).
		Select("host_id, sp_id AS ref").
		Order("host_id, sp_id").
		Scan(&refs).Error
	if err != nil {
		return nil, err
	}

	for i := range refs {
		refs[i].Kind = statusKindServicePort
	}

	return refs, nil
}

// statusLocalForwardRefs is statusTunnelRefs over the local forwards.
func statusLocalForwardRefs(db *gorm.DB) ([]statusRef, error) {
	var refs []statusRef

	err := db.Model(&models.LocalForward{}).
		Select("host_id, number AS ref").
		Order("host_id, number").
		Scan(&refs).Error
	if err != nil {
		return nil, err
	}

	for i := range refs {
		refs[i].Kind = statusKindLocalForward
	}

	return refs, nil
}

// mergeStatusRefs merges the two lists, each already in its own order, into the
// one order the table is paged in.
//
// The merge is done here rather than by a UNION in the database because the
// two lists are already sorted and walking them takes one pass with no SQL
// that either table would have to be described twice in. What is stored is a
// few dozen Hosts with their forwards, and the pool holds one connection
// (internal/database, SetMaxOpenConns(1)), so a query saved is a turn of that
// connection saved.
func mergeStatusRefs(tunnels, forwards []statusRef) []statusRef {
	merged := make([]statusRef, 0, len(tunnels)+len(forwards))

	t, f := 0, 0
	for t < len(tunnels) && f < len(forwards) {
		if forwards[f].before(tunnels[t]) {
			merged = append(merged, forwards[f])
			f++

			continue
		}

		merged = append(merged, tunnels[t])
		t++
	}

	merged = append(merged, tunnels[t:]...)
	merged = append(merged, forwards[f:]...)

	return merged
}

// statusPageSplit is where the page falls on each of the two tables: how many
// rows of that sort stand before the page, which is the offset the rows are
// read from, and how many of them are on it.
type statusPageSplit struct {
	tunnelOffset  int
	tunnelCount   int
	forwardOffset int
	forwardCount  int
}

// splitStatusPage counts the merged references into that split. The rows of a
// page are a run of the merged order, so the rows of one sort on it are a run
// of that sort's own order too, which is what lets each table be read with the
// LIMIT and OFFSET it is already read with rather than by a list of ids.
func splitStatusPage(refs []statusRef, offset, size int) statusPageSplit {
	var split statusPageSplit

	for i, ref := range refs {
		if i >= offset+size {
			break
		}

		onPage := i >= offset

		switch {
		case ref.Kind == statusKindLocalForward && onPage:
			split.forwardCount++
		case ref.Kind == statusKindLocalForward:
			split.forwardOffset++
		case onPage:
			split.tunnelCount++
		default:
			split.tunnelOffset++
		}
	}

	return split
}

// statusPageRow is one row of the page beside the reference it is ordered by.
// The reference is taken from the row itself rather than from the list the
// page was cut with, so that the order of the answer holds even if a row was
// written between the two reads.
type statusPageRow struct {
	ref statusRef
	row statusRow
}

// tunnelStatusRow is one tunnel row as the status table carries it.
func tunnelStatusRow(t models.Tunnel) statusPageRow {
	spID := t.SPID
	t.LastErrorCode, t.LastErrorArgs = lastErrorText(t.LastErrorCode, t.LastErrorArgs)

	return statusPageRow{
		ref: statusRef{HostID: t.HostID, Kind: statusKindServicePort, Ref: t.SPID},
		row: statusRow{Tunnel: t, Kind: statusKindServicePort, SPID: &spID},
	}
}

// localForwardStatusRow is one local forward as the status table carries it:
// what localForwardViewOf says about it, which is the one place that decides
// what a forward reports, on the addresses tunnel.LocalForwardAddresses builds,
// which is the one place that decides where it listens.
//
// host is nil when the row names a Host that is not there. Such a row runs
// nothing, which is what a disabled Host reports, and it has no server address
// to name; GetLocalForward answers one the same way.
//
// The listen address is the one localForwardListenShown picks.
func localForwardStatusRow(lf models.LocalForward, host *models.Host,
	states map[tunnel.LocalForwardKey]tunnel.LocalForwardState) statusPageRow {
	owner := models.Host{}
	if host != nil {
		owner = *host
	}

	listenV4, listenV6, server, target := tunnel.LocalForwardAddresses(&owner, &lf)
	if host == nil {
		server = ""
	}

	view := localForwardViewOf(lf, host != nil && host.Enabled, states)
	number := lf.Number

	return statusPageRow{
		ref: statusRef{HostID: lf.HostID, Kind: statusKindLocalForward, Ref: lf.Number},
		row: statusRow{
			Tunnel: models.Tunnel{
				HostID:          lf.HostID,
				Status:          view.Status,
				LastError:       view.LastError,
				LastErrorCode:   view.LastErrorCode,
				LastErrorArgs:   view.LastErrorArgs,
				RetryCount:      view.RetryCount,
				LastConnectedAt: view.LastConnectedAt,
				JumpSeq:         view.JumpSeq,
				JumpHostID:      view.JumpHostID,
				JumpReason:      view.JumpReason,
				OpenReach:       view.OpenReach,
				Server:          server,
				Local:           localForwardListenShown(listenV4, listenV6, view),
				Remote:          target,
			},
			Kind:        statusKindLocalForward,
			Number:      &number,
			Connections: &view.Connections,
		},
	}
}

// localForwardListenShown is the listen address the status row of a local
// forward carries. It is the IPv4 one of the pair, for the reason the tunnel
// rows carry that one (see models.Tunnel.Local): a scope names two addresses
// and the row carries the one to connect to. Where the running forward opened
// the IPv6 one alone it is that one, as on a tunnel row, because the row has to
// name an address that answers.
//
// The status row and the status search both take it from here, so that a row
// is found by the address it shows.
func localForwardListenShown(listenV4, listenV6 string, view localForwardView) string {
	if view.OpenReach == "ipv6" {
		return listenV6
	}

	return listenV4
}

// mergeStatusRows merges the rows read from the two tables into the order the
// references were paged in, and hands back the rows alone.
func mergeStatusRows(tunnels, forwards []statusPageRow) []statusRow {
	rows := make([]statusRow, 0, len(tunnels)+len(forwards))

	t, f := 0, 0
	for t < len(tunnels) && f < len(forwards) {
		if forwards[f].ref.before(tunnels[t].ref) {
			rows = append(rows, forwards[f].row)
			f++

			continue
		}

		rows = append(rows, tunnels[t].row)
		t++
	}

	for _, left := range tunnels[t:] {
		rows = append(rows, left.row)
	}

	for _, left := range forwards[f:] {
		rows = append(rows, left.row)
	}

	return rows
}

// statusCounts is how many rows are in each of the three statuses the status
// answer counts. The two sorts of forward are added into the one set of
// numbers: a local forward is a tunnel to whoever reads this answer, so what
// the counts say is how much of the installation is up, is coming back and is
// waiting for somebody, whichever sort each row is.
type statusCounts struct {
	connected    int
	reconnecting int
	errored      int
}

// add adds one row in the given status. A route through a disabled Host is
// counted as an error and any other status that is none of the three is
// counted nowhere, for the reasons given where the three are named.
func (c *statusCounts) add(status string, rows int) {
	switch status {
	case statusConnected:
		c.connected += rows
	case statusReconnecting:
		c.reconnecting += rows
	case statusError, tunnel.StatusJumpHostDisabled:
		c.errored += rows
	}
}

// tunnelStatusCounts counts the tunnel rows by the status written on them.
//
// The three are counted in the one read rather than one COUNT per status: the
// pool holds a single connection (internal/database, SetMaxOpenConns(1)), so a
// query saved is a turn of that connection saved, and three reads could also
// straddle a row being written and answer with counts that never held at once.
func tunnelStatusCounts(db *gorm.DB) (statusCounts, error) {
	var rows []struct {
		Status string
		Rows   int
	}

	err := db.Model(&models.Tunnel{}).
		Select("status, count(*) AS rows").
		Group("status").
		Scan(&rows).Error
	if err != nil {
		return statusCounts{}, err
	}

	var counts statusCounts
	for _, row := range rows {
		counts.add(row.Status, row.Rows)
	}

	return counts, nil
}

// localForwardStatusCounts counts the local forwards by the status they
// report. It is counted from what the running forwards say rather than from
// the rows, because that is where the status of a local forward lives: there
// is no column to count, and the rows of forwards that are switched off or
// carried by a disabled Host report nothing at all.
func localForwardStatusCounts(states map[tunnel.LocalForwardKey]tunnel.LocalForwardState) statusCounts {
	var counts statusCounts

	for _, state := range states {
		counts.add(state.Status, 1)
	}

	return counts
}

// plus adds the counts of the other sort to these.
func (c statusCounts) plus(other statusCounts) statusCounts {
	return statusCounts{
		connected:    c.connected + other.connected,
		reconnecting: c.reconnecting + other.reconnecting,
		errored:      c.errored + other.errored,
	}
}
