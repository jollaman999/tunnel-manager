package tunnel

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// accepted returns how many connections the server took, logged in or not.
func (s *jumpTestServer) accepted() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.conns)
}

// waitStatus waits until count tunnels carry status.
func (f *jumpFixture) waitStatus(t *testing.T, status string, count int64) {
	t.Helper()

	waitFor(t, localTestTimeout, "every tunnel to be "+status, func() bool {
		var found int64
		err := f.db.Model(&models.Tunnel{}).Where("status = ?", status).Count(&found).Error

		return err == nil && found == count
	})
}

// TestARefusedHostIsLoggedInToOnceForAllOfItsForwards is a Host whose login is
// refused, with several forwards on it. sshd counts every refused login against
// the address it came from and shuts the address out after a few, so the server
// may see one connection for all of them, and one more when somebody asks for a
// reconnect. Put right, every forward connects.
func TestARefusedHostIsLoggedInToOnceForAllOfItsForwards(t *testing.T) {
	const tunnels = 12

	for _, tc := range []struct {
		name   string
		edit   func(target, jump *models.Host)
		jumps  []uint
		server func(f *jumpFixture) *jumpTestServer
		status string
		host   uint
		column string
		right  func(f *jumpFixture) string
	}{
		{"wrong password", func(target, _ *models.Host) { target.Password = "wrong" }, nil, // hook:allow
			func(f *jumpFixture) *jumpTestServer { return f.target }, "error", 1, "password",
			func(*jumpFixture) string { return "pass" }},
		{"host key not approved", func(target, _ *models.Host) { target.HostKey = "" }, nil,
			func(f *jumpFixture) *jumpTestServer { return f.target }, StatusHostKeyUnapproved, 1, "host_key",
			func(f *jumpFixture) string { return MarshalHostKey(f.target.key) }},
		{"wrong password on the jump host", func(_, jump *models.Host) { jump.Password = "wrong" }, []uint{2}, // hook:allow
			func(f *jumpFixture) *jumpTestServer { return f.jump }, "error", 2, "password",
			func(*jumpFixture) string { return "pass" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newJumpFixture(t, tc.edit)
			f.route(t, tc.jumps...)

			for id := uint(1); id <= tunnels; id++ {
				f.storeTunnelPort(t, id, freeDualStackPort(t))
			}
			f.addLocalForward(t, freeDualStackPort(t), "127.0.0.1", 1)

			f.reconcile(t)
			f.waitStatus(t, tc.status, tunnels)
			waitFor(t, localTestTimeout, "the local forward to be refused", func() bool {
				for _, state := range f.m.LocalForwardStatuses() {
					return state.Status == tc.status
				}

				return false
			})

			if n := tc.server(f).accepted(); n != 1 {
				t.Errorf("the server took %d connections for %d refused forwards, want 1", n, tunnels+1)
			}

			f.m.RequestReconnect(tc.host)
			f.reconcile(t)
			f.waitStatus(t, tc.status, tunnels)

			if n := tc.server(f).accepted(); n != 2 {
				t.Errorf("the server took %d connections after a reconnect was asked for, want 2", n)
			}

			err := f.db.Model(&models.Host{}).Where("id = ?", tc.host).Update(tc.column, tc.right(f)).Error
			if err != nil {
				t.Fatalf("failed to put the Host right: %v", err)
			}

			f.reconcile(t)
			f.waitConnected(t, tunnels)
		})
	}
}

// loginForTest is one login through the gate that holds its turn until release
// is closed and then comes to err.
func loginForTest(g *loginGate, id loginID, asked time.Time, release <-chan struct{}, came error,
	began func()) error {
	turn, err := g.enter(nil, "server", id, asked)
	if err != nil {
		return err
	}

	began()
	<-release
	g.leave(turn, came)

	return came
}

// TestTheFirstLoginGoesAloneAndTheRestAFewAtATime is forty logins to one
// server: one goes, and once it stood the others follow with no more than
// maxLoginsAtOnce of them under way.
func TestTheFirstLoginGoesAloneAndTheRestAFewAtATime(t *testing.T) {
	const logins = 40

	g := &loginGate{}

	var active, most, ended atomic.Int64
	first := make(chan struct{})
	step := make(chan struct{})

	var wg sync.WaitGroup
	for range logins {
		wg.Go(func() {
			turn, err := g.enter(nil, "server", loginID{1}, time.Now())
			if err != nil {
				t.Errorf("a login was answered with %v", err)
				return
			}

			now := active.Add(1)
			for {
				seen := most.Load()
				if now <= seen || most.CompareAndSwap(seen, now) {
					break
				}
			}

			select {
			case first <- struct{}{}:
			case <-step:
			}

			active.Add(-1)
			g.leave(turn, nil)
			ended.Add(1)
		})
	}

	waitFor(t, localTestTimeout, "the first login to go", func() bool { return active.Load() == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := active.Load(); n != 1 {
		t.Fatalf("%d logins were under way before the first was answered, want 1", n)
	}

	<-first
	waitFor(t, localTestTimeout, "the others to follow", func() bool { return active.Load() == maxLoginsAtOnce })
	close(step)
	wg.Wait()

	if most.Load() != maxLoginsAtOnce || ended.Load() != logins {
		t.Fatalf("%d logins ended with up to %d under way, want %d with up to %d",
			ended.Load(), most.Load(), logins, maxLoginsAtOnce)
	}
	if left := g.servers["server"]; left.active != 0 || len(left.waiting) != 0 {
		t.Fatalf("%d logins are counted as under way and %d as waiting after all of them ended",
			left.active, len(left.waiting))
	}
}

// TestALoginThatFailedAnswersForTheOnesThatWaited is what the others are told.
func TestALoginThatFailedAnswersForTheOnesThatWaited(t *testing.T) {
	refusal := &HostKeyError{Status: StatusHostKeyUnapproved}
	unreachable := errors.New("connection refused")

	for _, tc := range []struct {
		name string
		came error
		// again is whether a login of the same pass after that asks the server.
		again bool
	}{
		{"refused", refusal, false},
		{"not reached", unreachable, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &loginGate{}
			asked := time.Now()
			release := make(chan struct{})

			var began atomic.Int64
			answers := make(chan error, 10)

			for range 10 {
				go func() {
					answers <- loginForTest(g, loginID{1}, asked, release, tc.came, func() { began.Add(1) })
				}()
			}

			waitFor(t, localTestTimeout, "nine logins to wait", func() bool {
				g.mu.Lock()
				defer g.mu.Unlock()

				return g.servers["server"] != nil && len(g.servers["server"].waiting) == 9
			})
			close(release)

			for range 10 {
				if err := <-answers; !errors.Is(err, tc.came) {
					t.Errorf("a login was answered with %v, want %v", err, tc.came)
				}
			}
			if began.Load() != 1 {
				t.Errorf("%d logins reached the server, want 1", began.Load())
			}

			_ = loginForTest(g, loginID{1}, asked, release, tc.came, func() { began.Add(1) })
			if again := began.Load() == 2; again != tc.again {
				t.Errorf("a login of the same pass asked the server again: %v, want %v", again, tc.again)
			}

			before := began.Load()
			_ = loginForTest(g, loginID{2}, asked, release, tc.came, func() { began.Add(1) })
			_ = loginForTest(g, loginID{1}, time.Now(), release, tc.came, func() { began.Add(1) })
			if n := began.Load() - before; n != 2 {
				t.Errorf("%d of a login with other settings and one asked for later reached the server, want 2", n)
			}
		})
	}
}

// TestAStopEndsTheWaitForATurn is a forward stopped while it waits to log in.
func TestAStopEndsTheWaitForATurn(t *testing.T) {
	g := &loginGate{}

	turn, err := g.enter(nil, "server", loginID{1}, time.Now())
	if err != nil {
		t.Fatalf("the first login was answered with %v", err)
	}

	stop := make(chan struct{})
	answered := make(chan error, 1)
	go func() {
		_, err := g.enter(stop, "server", loginID{1}, time.Now())
		answered <- err
	}()

	waitFor(t, localTestTimeout, "the second login to wait", func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()

		return len(g.servers["server"].waiting) == 1
	})
	close(stop)

	if err := <-answered; !errors.Is(err, errLoginStopped) {
		t.Fatalf("the stopped login was answered with %v", err)
	}

	g.leave(turn, nil)
	if s := g.servers["server"]; s.active != 0 || len(s.waiting) != 0 {
		t.Fatalf("%d logins are counted as under way and %d as waiting, want none", s.active, len(s.waiting))
	}

	g.forget(time.Now().Add(loginAnswerHeld))
	if len(g.servers) != 0 {
		t.Fatal("the server is kept after its answers ran out")
	}
}
