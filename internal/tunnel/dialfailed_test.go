package tunnel

import (
	"errors"
	"io"
	"net"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"github.com/jollaman999/tunnel-manager/internal/models"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// dialFailedBurst is how many clients a test sends to a target that is down.
const dialFailedBurst = 200

// deadTarget returns an address on the loopback that nothing listens on, so a
// dial to it is refused at once.
func deadTarget(t *testing.T) (string, int) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	return "127.0.0.1", port
}

// turnedAway connects to address and waits for the connection to be closed
// from the other end, which the forward does only after it has dealt with the
// failed dial.
func turnedAway(t *testing.T, address string) {
	t.Helper()

	conn, err := net.DialTimeout("tcp", address, localTestTimeout)
	if err != nil {
		t.Fatalf("failed to connect to %s: %v", address, err)
	}
	defer func() {
		_ = conn.Close()
	}()

	_ = conn.SetDeadline(time.Now().Add(localTestTimeout))
	n, err := conn.Read(make([]byte, 1))
	if n != 0 || err != io.EOF {
		t.Fatalf("a connection to a target that is down read %d bytes and %v, want it closed", n, err)
	}
}

// dialFailedLines returns how many Error lines of id were written and the sum
// of the failures they carry. A line without the count adds nothing to the
// sum, which then falls short of what was sent.
func dialFailedLines(t *testing.T, logs *observer.ObservedLogs, id logid.ID) (int, int64) {
	t.Helper()

	var lines int
	var sum int64
	for _, line := range logs.FilterField(id.Field()).All() {
		if line.Level != zapcore.ErrorLevel {
			continue
		}
		lines++

		if _, ok := line.ContextMap()["error"]; !ok {
			t.Fatalf("line %d carries no error", lines)
		}
		count, _ := line.ContextMap()["failed"].(int64)
		sum += count
	}

	return lines, sum
}

// TestDialFailuresToATargetThatIsDownAreCounted sends dialFailedBurst clients
// through a local forward and through a service port whose target is down.
// Each of them is turned away, and what that writes is the first failure at
// once and the rest in one line when the forward stops, rather than a line for
// every client. The warning the local forward writes under the same id when it
// finds the target down as it connects is not one of them, and is left out by
// its level.
func TestDialFailuresToATargetThatIsDownAreCounted(t *testing.T) {
	cases := []struct {
		name string
		id   logid.ID
		// start builds the forward to ip:port on f and returns the address a
		// client connects to.
		start func(t *testing.T, f *jumpFixture, ip string, port int) string
	}{
		{
			name: "local forward",
			id:   logid.TunnelLocalForwardTargetDialFailed,
			start: func(t *testing.T, f *jumpFixture, ip string, port int) string {
				local := freeDualStackPort(t)
				f.addLocalForward(t, local, ip, port)

				result := f.reconcile(t)
				if result.Started != 1 || result.Failed != 0 {
					t.Fatalf("the first pass reported %+v, want one started", result)
				}

				state := waitLocalStatus(t, f.m, LocalForwardKey{HostID: 1, Number: 1},
					"the local forward to connect", isConnected)

				return openedLoopback(t, state.OpenReach, local)
			},
		},
		{
			name: "service port",
			id:   logid.TunnelRemoteDialFailed,
			start: func(t *testing.T, f *jumpFixture, ip string, port int) string {
				f.addTunnel(t, ip, port, freeDualStackPort(t))

				result := f.reconcile(t)
				if result.Started != 1 || result.Failed != 0 {
					t.Fatalf("the first pass reported %+v, want one started", result)
				}

				row := f.waitTunnelRow(t, "the tunnel to connect", func(row models.Tunnel) bool {
					return row.Status == statusConnected
				})

				return row.Local
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ip, port := deadTarget(t)
			f, _ := newCutFixture(t, false, nil)

			core, logs := observer.New(zapcore.InfoLevel)
			f.m.logger = zap.New(core)

			address := c.start(t, f, ip, port)
			for range dialFailedBurst {
				turnedAway(t, address)
			}

			lines, sum := dialFailedLines(t, logs, c.id)
			if lines != 1 || sum != 1 {
				t.Fatalf("%d clients turned away wrote %d lines adding up to %d, want 1 line of 1",
					dialFailedBurst, lines, sum)
			}

			f.m.StopAllTunnels()

			waitFor(t, localTestTimeout, "what was counted to be written", func() bool {
				lines, sum = dialFailedLines(t, logs, c.id)
				return sum >= dialFailedBurst
			})
			if lines != 2 || sum != dialFailedBurst {
				t.Fatalf("after the stop %d lines add up to %d, want 2 adding up to %d", lines, sum, dialFailedBurst)
			}
		})
	}
}

// TestDialFailuresWaitForTheDialsUnderWayAtTheEnd ends the forward while every
// dial is still under way, as clients waiting on a target that answers nothing
// are when it stops, and fails them after: the first is written at once and
// the rest in one line once the last of them is over, not a line each. A dial
// that succeeds is the last one in a second round and stops the log as well,
// and a forward that ends with nothing under way writes what it counted at
// once.
func TestDialFailuresWaitForTheDialsUnderWayAtTheEnd(t *testing.T) {
	source := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 40000}

	var writes []int
	write := func(_ net.Addr, count int) {
		writes = append(writes, count)
	}
	stopped := func(d *dialFailures) bool {
		d.log.mu.Lock()
		defer d.log.mu.Unlock()

		return d.log.stopped && d.log.timer == nil
	}

	t.Run("failed", func(t *testing.T) {
		writes = nil
		var d dialFailures
		for range dialFailedBurst {
			d.begin()
		}
		d.end()
		if stopped(&d) {
			t.Fatal("the log was stopped with every dial still under way")
		}

		for range dialFailedBurst {
			d.failed(source, write)
		}
		if len(writes) != 2 || writes[0] != 1 || writes[1] != dialFailedBurst-1 {
			t.Fatalf("writes = %v, want [1 %d]", writes, dialFailedBurst-1)
		}
		if !stopped(&d) {
			t.Fatal("the log is not stopped after the last dial")
		}
	})

	t.Run("succeeded last", func(t *testing.T) {
		writes = nil
		var d dialFailures
		for range 3 {
			d.begin()
		}
		d.end()
		d.failed(source, write)
		d.failed(source, write)
		if len(writes) != 1 {
			t.Fatalf("writes = %v before the last dial, want the first line alone", writes)
		}

		d.succeeded()
		if len(writes) != 2 || writes[0] != 1 || writes[1] != 1 || !stopped(&d) {
			t.Fatalf("writes = %v, stopped %v, want [1 1] and stopped", writes, stopped(&d))
		}
	})

	t.Run("nothing under way", func(t *testing.T) {
		writes = nil
		var d dialFailures
		for range 3 {
			d.begin()
			d.failed(source, write)
		}
		if len(writes) != 1 || stopped(&d) {
			t.Fatalf("writes = %v, stopped %v, want the first line and a log still running", writes, stopped(&d))
		}

		d.end()
		if len(writes) != 2 || writes[1] != 2 || !stopped(&d) {
			t.Fatalf("writes = %v, stopped %v, want [1 2] and stopped", writes, stopped(&d))
		}
	})
}

// queuedListener hands out the connections it was given without ever waiting,
// and then ends with net.ErrClosed, so that the accept loop over it returns as
// soon as it has started a goroutine for each of them.
type queuedListener struct {
	mu    sync.Mutex
	conns []net.Conn
}

func (l *queuedListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.conns) == 0 {
		return nil, net.ErrClosed
	}
	conn := l.conns[0]
	l.conns = l.conns[1:]

	return conn, nil
}

func (l *queuedListener) Close() error { return nil }

func (l *queuedListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1080}
}

// queuePipes returns a queuedListener of n pipe ends and the other ends, which
// a test reads from to see each connection closed.
func queuePipes(t *testing.T, n int) (*queuedListener, []net.Conn) {
	t.Helper()

	listener := &queuedListener{}
	peers := make([]net.Conn, 0, n)
	for range n {
		server, peer := net.Pipe()
		t.Cleanup(func() {
			_ = peer.Close()
			_ = server.Close()
		})
		listener.conns = append(listener.conns, server)
		peers = append(peers, peer)
	}

	return listener, peers
}

// closedByForward waits for each peer to be closed from the other end.
func closedByForward(t *testing.T, peers []net.Conn) {
	t.Helper()

	for _, peer := range peers {
		_ = peer.SetReadDeadline(time.Now().Add(acceptTestTimeout))
		if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("read from a forwarded connection = %v, want it closed by forward", err)
		}
	}
}

// dialFailedLate is how many connections a test has the accept loop start
// goroutines for just before the forward ends.
const dialFailedLate = 5

// TestDialFailuresCountTheConnectionsAcceptedJustBeforeTheEnd has the accept
// loop start the goroutines of dialFailedLate connections and return, and ends
// the forward before any of those goroutines has run, the order establish and
// Stop (or acceptForwards and Start) reach when the listeners close right after
// a burst of clients. The dials of those connections fail after the end, and
// what they write is one line for them all, not a line each: the first failure
// before them was written at once, so they are held back with the rest.
//
// The local forward holds them in pool.open, which runs before the dial. The
// service port has nothing it waits on before the dial, so it is held by a
// single P: neither the accept loop nor the end gives up the P on the way, and
// the goroutines run only once the test waits on them.
func TestDialFailuresCountTheConnectionsAcceptedJustBeforeTheEnd(t *testing.T) {
	t.Run("local forward", func(t *testing.T) {
		client, cleanup := newLoopbackSSHClient(t)
		defer cleanup()

		core, logs := observer.New(zapcore.InfoLevel)
		f := &localTunnel{logger: zap.New(core), target: "127.0.0.1:9", done: make(chan struct{}),
			conns: newConnLimit(100)}
		pool := newSSHPool(client, sshPoolConfig{})
		t.Cleanup(pool.close)

		first, peers := queuePipes(t, 1)
		if err := f.accept(first, pool, make(chan struct{})); err != nil {
			t.Fatalf("the accept loop ended on %v", err)
		}
		closedByForward(t, peers)

		late, peers := queuePipes(t, dialFailedLate)
		pool.mu.Lock()
		err := f.accept(late, pool, make(chan struct{}))
		f.dialFailed.end()
		pool.mu.Unlock()
		if err != nil {
			t.Fatalf("the accept loop ended on %v", err)
		}
		closedByForward(t, peers)

		waitFor(t, acceptTestTimeout, "what was counted to be written", func() bool {
			_, sum := dialFailedLines(t, logs, logid.TunnelLocalForwardTargetDialFailed)
			return sum >= 1+dialFailedLate
		})
		lines, sum := dialFailedLines(t, logs, logid.TunnelLocalForwardTargetDialFailed)
		if lines != 2 || sum != 1+dialFailedLate {
			t.Fatalf("%d lines add up to %d, want 2 adding up to %d", lines, sum, 1+dialFailedLate)
		}
	})

	t.Run("service port", func(t *testing.T) {
		ip, port := deadTarget(t)

		core, logs := observer.New(zapcore.InfoLevel)
		tun := &SSHTunnel{logger: zap.New(core), Remote: net.JoinHostPort(ip, strconv.Itoa(port)),
			conns: newConnLimit(100)}

		first, peers := queuePipes(t, 1)
		if err := tun.acceptForward(first, nil); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("the accept loop ended on %v, want net.ErrClosed", err)
		}
		closedByForward(t, peers)

		late, peers := queuePipes(t, dialFailedLate)
		procs := runtime.GOMAXPROCS(1)
		err := tun.acceptForward(late, nil)
		tun.dialFailed.end()
		runtime.GOMAXPROCS(procs)
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("the accept loop ended on %v, want net.ErrClosed", err)
		}
		closedByForward(t, peers)

		waitFor(t, acceptTestTimeout, "what was counted to be written", func() bool {
			_, sum := dialFailedLines(t, logs, logid.TunnelRemoteDialFailed)
			return sum >= 1+dialFailedLate
		})
		lines, sum := dialFailedLines(t, logs, logid.TunnelRemoteDialFailed)
		if lines != 2 || sum != 1+dialFailedLate {
			t.Fatalf("%d lines add up to %d, want 2 adding up to %d", lines, sum, 1+dialFailedLate)
		}
	})
}
