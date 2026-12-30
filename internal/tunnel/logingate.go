package tunnel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/models"
)

// maxLoginsAtOnce is how many logins to one SSH server are under way at the
// same time. Every forward of a Host logs in on a connection of its own, so
// they all come at once when a pass starts them and when the Host is back after
// an outage. OpenSSH begins to drop connections at random once ten of them have
// not logged in yet (MaxStartups 10:30:100), and one that was dropped waits out
// its retry while the others carry traffic. It is below ten to leave room for
// whoever else logs in there.
const maxLoginsAtOnce = 8

// loginAnswerHeld is how long the answer to a login speaks for the next one
// with the same settings. After a login that stood, the ones that follow go
// together, and after one that was refused, those of the same pass are given
// the refusal without asking again.
//
// OpenSSH shuts an address out for five seconds more with every login it
// refuses it, from the moment those seconds add up to fifteen
// (PerSourcePenalties). A login refused once in ten seconds never gets there,
// so a refusal is held for no longer than that: a server that was put right on
// its own side is asked again soon.
const loginAnswerHeld = 10 * time.Second

// errLoginStopped is what waiting for a turn to log in returns once what it was
// for has been stopped.
var errLoginStopped = errors.New("stopped while waiting to log in")

// loginID stands for what a login is made with: where the server is and how it
// is reached, the user, the credentials and the trusted host key. Two logins
// under the same one are given the same answer.
type loginID [sha256.Size]byte

// loginGate orders the logins of every tunnel, local forward and SOCKS5 proxy
// by the server they go to.
//
// The first login with settings that have not been answered lately goes alone,
// and the others with the same settings wait for what it comes to. Once it
// stands they go, up to maxLoginsAtOnce of them at a time. Refused, or failed
// to reach the server, it answers for all of them: they would be told the same,
// and a server that is told the same wrong login once for every forward takes
// it for somebody guessing and shuts this address out, for a while after the
// login was put right as well.
type loginGate struct {
	mu      sync.Mutex
	servers map[string]*loginServer
	// moments counts what a refusal is ordered by: a login being asked for, a
	// pass beginning and a refusal coming in. The clock does not tell two of
	// them apart that fall on one of its ticks, which on Windows are far enough
	// apart for that to happen.
	moments uint64
	// passes is how many reconcile passes are running and passBegan the moment
	// the last of them began. See asked.
	passes    int
	passBegan uint64
}

// loginServer is one SSH server, reached one way. A server reached over two
// jump routes is two of them, since it sees them come from two addresses.
type loginServer struct {
	active  int
	logins  map[loginID]*loginAnswer
	waiting []*loginWaiter
}

// loginAnswer is what the logins with the same settings were last told.
type loginAnswer struct {
	active    int
	stoodAt   time.Time
	refusal   error
	refusedAt time.Time
	// refusedIn is the moment of the gate the refusal came in at.
	refusedIn uint64
}

// loginWaiter is one login waiting for its turn. ready is given nil when the
// turn has come, and the failure when another login answered for it.
type loginWaiter struct {
	answer *loginAnswer
	turn   *loginTurn
	ready  chan error
}

// loginTurn is a login that may go. alone is whether it went as the first with
// its settings, with the others waiting for what it comes to.
type loginTurn struct {
	server *loginServer
	answer *loginAnswer
	alone  bool
}

// hopLogin is what one hop of a route asks its turn with. asked is when it was
// decided to connect: a refusal from before then is not taken for an answer,
// so a Host somebody asked to reconnect is asked again whatever it said last.
type hopLogin struct {
	gate  *loginGate
	id    loginID
	asked uint64
}

// hopLogin is what a connection to host asks its turn to log in with.
func (m *Manager) hopLogin(host *models.Host, creds hostCreds) *hopLogin {
	return &hopLogin{
		gate: &m.logins,
		id: loginIDOf(host.Address, strconv.Itoa(host.Port), host.User,
			creds.password, creds.privateKey, creds.passphrase, host.HostKey),
		asked: m.logins.asked(),
	}
}

// loginIDOf hashes values with the length of each in front, the way
// connectionFingerprint does.
func loginIDOf(values ...string) loginID {
	h := sha256.New()
	for _, value := range values {
		_, _ = fmt.Fprintf(h, "%d:%s", len(value), value)
	}

	return loginID(h.Sum(nil))
}

// beginPass notes that a reconcile pass runs, until the function it returns is
// called.
func (g *loginGate) beginPass() func() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.passes++
	g.passBegan = g.moment()

	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()

		g.passes--
	}
}

// moment is the next one. The caller holds the lock.
func (g *loginGate) moment() uint64 {
	g.moments++

	return g.moments
}

// asked is when what is being started now was asked for. That is the beginning
// of the pass that starts it, since a pass that starts forty forwards of a Host
// is still starting them when the first is refused.
func (g *loginGate) asked() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.passes > 0 {
		return g.passBegan
	}

	return g.moment()
}

// mayGo is whether a login with these settings may go now.
func (s *loginServer) mayGo(answer *loginAnswer, now time.Time) bool {
	if s.active >= maxLoginsAtOnce {
		return false
	}

	return answer.active == 0 || answer.stands(now)
}

// stands is whether a login with these settings stood lately.
func (a *loginAnswer) stands(now time.Time) bool {
	return !a.stoodAt.IsZero() && now.Sub(a.stoodAt) < loginAnswerHeld
}

// refused is the refusal that answers a login asked for at asked, and nil when
// the server has to be asked.
func (a *loginAnswer) refused(asked uint64, now time.Time) error {
	if a.refusal == nil || a.refusedIn < asked || now.Sub(a.refusedAt) >= loginAnswerHeld {
		return nil
	}

	return a.refusal
}

// take counts a login as under way.
func (s *loginServer) take(answer *loginAnswer, now time.Time) *loginTurn {
	turn := &loginTurn{server: s, answer: answer, alone: !answer.stands(now)}
	s.active++
	answer.active++

	return turn
}

// enter waits for the turn of a login to server, which is the addresses of the
// route up to it. It returns the turn, which is given back through leave with
// what the login came to, or the failure of another login that answered for
// this one, or errLoginStopped once stop is closed.
func (g *loginGate) enter(stop <-chan struct{}, server string, id loginID, asked uint64) (*loginTurn, error) {
	g.mu.Lock()

	now := time.Now()
	g.forget(now)

	s, ok := g.servers[server]
	if !ok {
		if g.servers == nil {
			g.servers = make(map[string]*loginServer)
		}

		s = &loginServer{logins: make(map[loginID]*loginAnswer)}
		g.servers[server] = s
	}

	answer, ok := s.logins[id]
	if !ok {
		answer = &loginAnswer{}
		s.logins[id] = answer
	}

	refusal := answer.refused(asked, now)
	if refusal != nil {
		g.mu.Unlock()

		return nil, refusal
	}

	if s.mayGo(answer, now) {
		turn := s.take(answer, now)
		g.mu.Unlock()

		return turn, nil
	}

	w := &loginWaiter{answer: answer, ready: make(chan error, 1)}
	s.waiting = append(s.waiting, w)
	g.mu.Unlock()

	select {
	case err := <-w.ready:
		return w.turn, err
	case <-stop:
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	for i, other := range s.waiting {
		if other == w {
			s.waiting = append(s.waiting[:i], s.waiting[i+1:]...)

			return nil, errLoginStopped
		}
	}

	// The turn came at the same moment, and is passed on.
	if w.turn != nil {
		s.release(w.turn)
		s.admit(time.Now())
	}

	return nil, errLoginStopped
}

// leave gives a turn back with what the login came to, and lets the next ones
// go or answers them with it.
func (g *loginGate) leave(turn *loginTurn, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()
	s, answer := turn.server, turn.answer
	s.release(turn)

	switch {
	case err == nil:
		answer.stoodAt = now
		answer.refusal = nil
	case stopsRetrying(err):
		answer.stoodAt = time.Time{}
		answer.refusal = err
		answer.refusedAt = now
		answer.refusedIn = g.moment()
		s.answerAll(answer, err)
	default:
		// One of several that went together may have been dropped by itself, so
		// it says nothing about the ones waiting beyond that the next of them
		// goes alone.
		answer.stoodAt = time.Time{}
		if turn.alone {
			s.answerAll(answer, err)
		}
	}

	s.admit(now)
}

// release counts a login as no longer under way.
func (s *loginServer) release(turn *loginTurn) {
	s.active--
	turn.answer.active--
}

// answerAll gives err to every login waiting with the same settings.
func (s *loginServer) answerAll(answer *loginAnswer, err error) {
	var left []*loginWaiter

	for _, w := range s.waiting {
		if w.answer == answer {
			w.ready <- err
		} else {
			left = append(left, w)
		}
	}

	s.waiting = left
}

// admit lets the logins waiting go in the order they came, as far as there is
// room for them.
func (s *loginServer) admit(now time.Time) {
	var left []*loginWaiter

	for i, w := range s.waiting {
		if s.active >= maxLoginsAtOnce {
			left = append(left, s.waiting[i:]...)
			break
		}

		if s.mayGo(w.answer, now) {
			w.turn = s.take(w.answer, now)
			w.ready <- nil
		} else {
			left = append(left, w)
		}
	}

	s.waiting = left
}

// forget lets go of the answers that no longer say anything, so that the
// servers and the credentials of Hosts that are gone are not kept.
func (g *loginGate) forget(now time.Time) {
	for name, s := range g.servers {
		if s.active > 0 || len(s.waiting) > 0 {
			continue
		}

		for id, answer := range s.logins {
			if !answer.stands(now) && (answer.refusal == nil || now.Sub(answer.refusedAt) >= loginAnswerHeld) {
				delete(s.logins, id)
			}
		}

		if len(s.logins) == 0 {
			delete(g.servers, name)
		}
	}
}
