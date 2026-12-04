package tunnel

import (
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// reachWarnings counts the warnings the probe logs when the reading turns to
// unreachable. The error a client that ran into the target logs is left out:
// it is logged at error, not at warn.
func reachWarnings(logs *observer.ObservedLogs) int {
	count := 0

	for _, entry := range logs.FilterLevelExact(zapcore.WarnLevel).All() {
		for _, field := range entry.Context {
			if field.Key == logid.FieldKey && field.String == string(logid.TunnelLocalForwardTargetDialFailed) {
				count++
			}
		}
	}

	return count
}

// TestALocalForwardMeasuresTheTargetAgainWhileItStands holds the reading to the
// target rather than to the moment the forward connected. A target that is not
// up yet when the forward connects, as a container that starts after the
// service does at boot, turns the reading to reachable on a later interval of
// the monitor with no client connecting. One that goes away is not dialled by
// the monitor while the reading is reachable, and turns it back the moment a
// client is turned away. The warning is logged once when the probe turns the
// reading to unreachable, not on every interval it stays there.
func TestALocalForwardMeasuresTheTargetAgainWhileItStands(t *testing.T) {
	targetPort := freeDualStackPort(t)
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(targetPort))

	localPort := freeDualStackPort(t)

	core, logs := observer.New(zapcore.WarnLevel)
	f := newLocalForwardFixtureWith(t, zap.New(core), 1, models.BindScopeLoopback, localPort,
		"127.0.0.1", targetPort)

	f.reconcile(t)

	waitLocalStatus(t, f.m, f.key(), "the forward to find the target down",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach == forwardUnreachable
		})

	// Two intervals more of the target staying down: the probe on connecting
	// and at least two after it.
	waitFor(t, localTestTimeout, "the monitor to measure the target again", func() bool {
		return len(f.server.targets()) >= 3
	})

	if got := reachWarnings(logs); got != 1 {
		t.Fatalf("a target down for %d probes logged %d warnings, want 1", len(f.server.targets()), got)
	}

	ln := startEchoServiceAt(t, target, "echo:")

	state := waitLocalStatus(t, f.m, f.key(), "the reading to turn to reachable with no client connecting",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach == forwardReachable
		})

	_ = ln.Close()

	// A client is what reads a reachable target as gone. It logs an error of
	// its own, so the warning of the probe stays at the one it was.
	local := openedLoopback(t, state.OpenReach, localPort)
	conn, err := net.DialTimeout("tcp", local, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the local port %s: %v", local, err)
	}
	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))
	_, _ = io.ReadAll(conn)
	_ = conn.Close()

	waitLocalStatus(t, f.m, f.key(), "the reading to turn back to unreachable once a client was turned away",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach == forwardUnreachable
		})

	if got := reachWarnings(logs); got != 1 {
		t.Fatalf("a target the probe and then a client found down logged %d warnings, want 1", got)
	}
}

// TestAClientConnectionSetsTheReadingAtOnce holds the reading to what a client
// of the forward was just told: carried to the target, it reads reachable, and
// turned away, unreachable, without waiting for the monitor. The interval is an
// hour, so nothing but the client can have moved it.
func TestAClientConnectionSetsTheReadingAtOnce(t *testing.T) {
	targetPort := freeDualStackPort(t)
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(targetPort))
	localPort := freeDualStackPort(t)

	f := newLocalForwardFixtureWith(t, zap.NewNop(), 3600, models.BindScopeLoopback, localPort,
		"127.0.0.1", targetPort)

	f.reconcile(t)

	state := waitLocalStatus(t, f.m, f.key(), "the forward to find the target down",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach == forwardUnreachable
		})

	local := openedLoopback(t, state.OpenReach, localPort)
	ln := startEchoServiceAt(t, target, "echo:")

	if got := exchange(t, local, "ping"); got != "echo:ping" {
		t.Fatalf("the answer through the local port was %q, want %q", got, "echo:ping")
	}

	if got, _ := f.m.LocalForwardStatus(f.key()); got.ForwardReach != forwardReachable {
		t.Fatalf("after a client reached the target the forward reports forward_reach %q, want %q",
			got.ForwardReach, forwardReachable)
	}

	_ = ln.Close()

	// The forward closes the client once the Host could not reach the target,
	// which may come back as an end of stream or as a reset. Either way
	// nothing is answered.
	conn, err := net.DialTimeout("tcp", local, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to the local port %s: %v", local, err)
	}
	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))
	_, _ = conn.Write([]byte("ping"))
	got, _ := io.ReadAll(conn)
	_ = conn.Close()

	if len(got) != 0 {
		t.Fatalf("the answer through the local port to a target that is gone was %q, want nothing", got)
	}

	if got, _ := f.m.LocalForwardStatus(f.key()); got.ForwardReach != forwardUnreachable {
		t.Fatalf("after a client was turned away the forward reports forward_reach %q, want %q",
			got.ForwardReach, forwardUnreachable)
	}
}

// countingTarget is a target that answers every connection and counts the ones
// it accepted, which is what a service that keeps a tally per address, as
// MariaDB does in its host cache, sees of the forward.
type countingTarget struct {
	ln       net.Listener
	accepted atomic.Int64
}

func startCountingTarget(t *testing.T) *countingTarget {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
	})

	c := &countingTarget{ln: ln}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			c.accepted.Add(1)

			go func(conn net.Conn) {
				defer func() {
					_ = conn.Close()
				}()

				_ = conn.SetDeadline(time.Now().Add(localTestTimeout))
				_, _ = io.Copy(io.Discard, conn)
			}(conn)
		}
	}()

	return c
}

// TestAReachableTargetIsNotDialledByTheMonitor holds the monitor off a target
// that reads reachable. Every probe is a connection the target accepts and
// sees closed before a byte, and a service that counts those against the Host,
// as MariaDB does with max_connect_errors, blocks the Host after enough of
// them while the reading still says reachable. Once the probe on connecting
// has answered, the target accepts nothing more over several intervals with no
// client connecting.
func TestAReachableTargetIsNotDialledByTheMonitor(t *testing.T) {
	target := startCountingTarget(t)
	targetPort := target.ln.Addr().(*net.TCPAddr).Port

	f := newLocalForwardFixtureWith(t, zap.NewNop(), 1, models.BindScopeLoopback, freeDualStackPort(t),
		"127.0.0.1", targetPort)

	f.reconcile(t)

	waitLocalStatus(t, f.m, f.key(), "the forward to find the target up",
		func(state LocalForwardState) bool {
			return isConnected(state) && state.ForwardReach == forwardReachable
		})

	waitFor(t, localTestTimeout, "the target to accept the probe on connecting", func() bool {
		return target.accepted.Load() >= 1
	})
	before := target.accepted.Load()
	handled := f.server.handled.Load()

	// Four intervals of the monitor, each of which checks the connection and
	// would have dialled the target.
	time.Sleep(4 * time.Second)

	if got := f.server.handled.Load(); got != handled {
		t.Fatalf("the forward reconnected while it was waited on, %d SSH connections where there were %d, "+
			"and a connection that stands probes the target on its own", got, handled)
	}

	if got := target.accepted.Load(); got != before {
		t.Fatalf("the target accepted %d connections over four intervals with no client, want none", got-before)
	}

	if got, _ := f.m.LocalForwardStatus(f.key()); got.ForwardReach != forwardReachable {
		t.Fatalf("the forward reports forward_reach %q with the target still up, want %q",
			got.ForwardReach, forwardReachable)
	}
}
