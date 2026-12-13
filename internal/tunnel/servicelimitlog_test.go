package tunnel

import (
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// TestServicePortOverLimitLinesAreWrittenWhenTheTunnelStops counts a burst of
// connections closed over the limit on the service port of a running tunnel,
// all inside the interval every tunnel runs with, and stops the tunnel: what
// was held back is written by the time its Start has returned.
func TestServicePortOverLimitLinesAreWrittenWhenTheTunnelStops(t *testing.T) {
	m := newSSHTestManager(t, 1)
	tun, row := newSSHTestTunnel(t, startClosingListener(t))
	tun.conns = newConnLimit(2)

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

	countBurst(tun.closedOverLimit)
	if lines, sum := countedLines(t, logs, logid.TunnelConnectionLimitReached, "closed"); lines != 1 || sum != 1 {
		t.Fatalf("before Stop: %d lines adding up to %d, want the first line of 1", lines, sum)
	}

	_ = tun.Stop(m)
	select {
	case <-returned:
	case <-time.After(acceptTestTimeout):
		t.Fatal("Start did not return after Stop")
	}

	if lines, sum := countedLines(t, logs, logid.TunnelConnectionLimitReached, "closed"); lines != 2 || sum != countedBurst {
		t.Fatalf("after Stop: %d lines adding up to %d, want 2 adding up to %d", lines, sum, countedBurst)
	}

	line := logs.FilterField(logid.TunnelConnectionLimitReached.Field()).All()[1].ContextMap()
	if line["source"] != "192.0.2.7:40000" || line["limit"] != int64(2) || line["remote"] != tun.Remote {
		t.Fatalf("the line written at Stop carries %v, want the source, the limit and the remote of the tunnel", line)
	}
}
