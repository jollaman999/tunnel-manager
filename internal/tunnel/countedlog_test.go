package tunnel

import (
	"net"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// countedBurst is how many connections a burst counts, all of them well
// inside one interval.
const countedBurst = 10000

// countedForward is one forward and one of its counted lines, with what the
// line is found by and the field that carries the count.
type countedForward struct {
	name  string
	id    logid.ID
	field string
	// build makes the forward with interval for the line, and returns what
	// counts one connection and what stops the forward.
	build func(logger *zap.Logger, interval time.Duration) (count func(net.Addr), stop func())
}

func countedForwards() []countedForward {
	local := func(logger *zap.Logger) *localTunnel {
		return &localTunnel{logger: logger, done: make(chan struct{}), conns: newConnLimit(2)}
	}
	socks := func(logger *zap.Logger) *socksTunnel {
		return &socksTunnel{logger: logger, done: make(chan struct{}), conns: newConnLimit(2)}
	}

	return []countedForward{
		{
			name: "local forward refused", id: logid.TunnelLocalForwardSourceRefused, field: "refused",
			build: func(logger *zap.Logger, interval time.Duration) (func(net.Addr), func()) {
				f := local(logger)
				f.refusedLog.interval = interval
				return f.refused, f.Stop
			},
		},
		{
			name: "local forward over the limit", id: logid.TunnelConnectionLimitReached, field: "closed",
			build: func(logger *zap.Logger, interval time.Duration) (func(net.Addr), func()) {
				f := local(logger)
				f.overLimit.interval = interval
				return f.closedOverLimit, f.Stop
			},
		},
		{
			name: "proxy refused", id: logid.TunnelSocksSourceRefused, field: "refused",
			build: func(logger *zap.Logger, interval time.Duration) (func(net.Addr), func()) {
				p := socks(logger)
				p.refusedLog.interval = interval
				return p.refused, p.Stop
			},
		},
		{
			name: "proxy over the limit", id: logid.TunnelConnectionLimitReached, field: "closed",
			build: func(logger *zap.Logger, interval time.Duration) (func(net.Addr), func()) {
				p := socks(logger)
				p.overLimit.interval = interval
				return p.closedOverLimit, p.Stop
			},
		},
	}
}

// countedLines returns how many lines of id were written and the sum of the
// counts they carry.
func countedLines(t *testing.T, logs *observer.ObservedLogs, id logid.ID, field string) (int, int64) {
	t.Helper()

	lines := logs.FilterField(id.Field()).All()
	var sum int64
	for _, line := range lines {
		count, ok := line.ContextMap()[field].(int64)
		if !ok {
			t.Fatalf("a line carries %s = %v, want a count", field, line.ContextMap()[field])
		}
		sum += count
	}

	return len(lines), sum
}

// countBurst counts countedBurst connections from the one source.
func countBurst(count func(net.Addr)) {
	source := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 40000}
	for range countedBurst {
		count(source)
	}
}

// TestCountedLinesAreWrittenOnceTheIntervalEnds counts a burst that ends well
// inside the interval. The first connection is written at once and the rest
// are held back; once the interval ends with nothing more arriving they are
// written in one more line, so the lines add up to the whole burst.
func TestCountedLinesAreWrittenOnceTheIntervalEnds(t *testing.T) {
	const interval = 300 * time.Millisecond

	for _, forward := range countedForwards() {
		t.Run(forward.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			count, stop := forward.build(zap.New(core), interval)
			defer stop()

			start := time.Now()
			countBurst(count)
			if elapsed := time.Since(start); elapsed >= interval {
				t.Skipf("the burst took %v, not inside the interval of %v", elapsed, interval)
			}

			if lines, sum := countedLines(t, logs, forward.id, forward.field); lines != 1 || sum != 1 {
				t.Fatalf("inside the interval: %d lines adding up to %d, want the first line of 1", lines, sum)
			}

			deadline := time.Now().Add(interval + acceptTestTimeout)
			for {
				lines, sum := countedLines(t, logs, forward.id, forward.field)
				if sum == countedBurst {
					if lines != 2 {
						t.Fatalf("%d lines add up to the burst, want 2", lines)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d lines add up to %d long after the interval ended, want %d",
						lines, sum, countedBurst)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// TestCountedLinesAreWrittenWhenTheForwardStops counts a burst under the
// interval every forward runs with and stops the forward inside it: what was
// held back is written by Stop, and nothing is written after, so no timer is
// left behind to write it a second time.
func TestCountedLinesAreWrittenWhenTheForwardStops(t *testing.T) {
	for _, forward := range countedForwards() {
		t.Run(forward.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			count, stop := forward.build(zap.New(core), 0)

			countBurst(count)
			if lines, sum := countedLines(t, logs, forward.id, forward.field); lines != 1 || sum != 1 {
				t.Fatalf("before Stop: %d lines adding up to %d, want the first line of 1", lines, sum)
			}

			stop()
			if lines, sum := countedLines(t, logs, forward.id, forward.field); lines != 2 || sum != countedBurst {
				t.Fatalf("after Stop: %d lines adding up to %d, want 2 adding up to %d", lines, sum, countedBurst)
			}

			stop()
			if lines, _ := countedLines(t, logs, forward.id, forward.field); lines != 2 {
				t.Fatalf("a second Stop left %d lines, want the 2", lines)
			}
		})
	}
}

// TestCountedLogStopLeavesNoTimer arms the timer with a short interval, stops
// the log inside it, and waits well past the end of the interval: the timer is
// gone after stop, it never writes, and a connection counted after stop is
// written at once rather than arming a timer again.
func TestCountedLogStopLeavesNoTimer(t *testing.T) {
	const interval = 100 * time.Millisecond

	var writes []int
	write := func(_ net.Addr, count int) {
		writes = append(writes, count)
	}
	source := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 40000}

	c := &countedLog{interval: interval}
	for range 3 {
		c.note(source, write)
	}

	c.mu.Lock()
	armed := c.timer != nil
	c.mu.Unlock()
	if !armed {
		t.Fatal("no timer is armed for the two held back")
	}

	c.stop()
	c.note(source, write)

	c.mu.Lock()
	left := c.timer
	c.mu.Unlock()
	if left != nil {
		t.Fatal("a timer is left after stop")
	}

	time.Sleep(3 * interval)

	c.mu.Lock()
	got := append([]int(nil), writes...)
	c.mu.Unlock()
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 1 {
		t.Fatalf("writes = %v, want [1 2 1]: the first, the two stop wrote, the one after stop", got)
	}
}

// TestServicePortOverLimitLinesAreWrittenOnceTheIntervalEnds is
// TestCountedLinesAreWrittenOnceTheIntervalEnds for the service port of a
// tunnel.
func TestServicePortOverLimitLinesAreWrittenOnceTheIntervalEnds(t *testing.T) {
	const interval = 300 * time.Millisecond

	core, logs := observer.New(zapcore.InfoLevel)
	tun := &SSHTunnel{logger: zap.New(core), conns: newConnLimit(2)}
	tun.overLimit.interval = interval
	defer tun.overLimit.stop()

	start := time.Now()
	countBurst(tun.closedOverLimit)
	if elapsed := time.Since(start); elapsed >= interval {
		t.Skipf("the burst took %v, not inside the interval of %v", elapsed, interval)
	}

	if lines, sum := countedLines(t, logs, logid.TunnelConnectionLimitReached, "closed"); lines != 1 || sum != 1 {
		t.Fatalf("inside the interval: %d lines adding up to %d, want the first line of 1", lines, sum)
	}

	deadline := time.Now().Add(interval + acceptTestTimeout)
	for {
		lines, sum := countedLines(t, logs, logid.TunnelConnectionLimitReached, "closed")
		if sum == countedBurst {
			if lines != 2 {
				t.Fatalf("%d lines add up to the burst, want 2", lines)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d lines add up to %d long after the interval ended, want %d", lines, sum, countedBurst)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestAStoppedTunnelLeavesNoOverLimitTimer arms the timer of the service port
// with a short interval, stops the tunnel inside it and waits well past its
// end: what was held back is written once, by the time Start returns, and
// nothing is written after.
func TestAStoppedTunnelLeavesNoOverLimitTimer(t *testing.T) {
	const interval = 200 * time.Millisecond

	m := newSSHTestManager(t, 1)
	tun, row := newSSHTestTunnel(t, startClosingListener(t))
	tun.conns = newConnLimit(2)
	tun.overLimit.interval = interval

	core, logs := observer.New(zapcore.InfoLevel)
	tun.logger = zap.New(core)

	returned := make(chan struct{})
	go func() {
		tun.Start(m, row)
		close(returned)
	}()

	deadline := time.Now().Add(acceptTestTimeout)
	for tun.startEnded() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the tunnel did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}

	source := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 40000}
	for range 3 {
		tun.closedOverLimit(source)
	}

	tun.overLimit.mu.Lock()
	armed := tun.overLimit.timer != nil
	tun.overLimit.mu.Unlock()
	if !armed {
		t.Fatal("no timer is armed for the two held back")
	}

	_ = tun.Stop(m)
	select {
	case <-returned:
	case <-time.After(acceptTestTimeout):
		t.Fatal("Start did not return after Stop")
	}

	tun.overLimit.mu.Lock()
	left := tun.overLimit.timer
	tun.overLimit.mu.Unlock()
	if left != nil {
		t.Fatal("a timer is left after the tunnel stopped")
	}

	if lines, sum := countedLines(t, logs, logid.TunnelConnectionLimitReached, "closed"); lines != 2 || sum != 3 {
		t.Fatalf("after Stop: %d lines adding up to %d, want 2 adding up to 3", lines, sum)
	}

	time.Sleep(3 * interval)

	if lines, sum := countedLines(t, logs, logid.TunnelConnectionLimitReached, "closed"); lines != 2 || sum != 3 {
		t.Fatalf("past the interval: %d lines adding up to %d, want the 2 adding up to 3", lines, sum)
	}
}
