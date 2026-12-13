package alert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/logid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// fakeForwards is what the watcher under test is told is running.
type fakeForwards struct {
	conditions []Condition
	err        error
}

func (f *fakeForwards) read() ([]Condition, error) {
	return f.conditions, f.err
}

func (f *fakeForwards) set(conditions ...Condition) {
	f.conditions = conditions
}

// webhookOn is a set of settings with somewhere to send to and a delay of five
// minutes.
func webhookOn() Config {
	return Config{After: 5 * time.Minute, WebhookURL: "https://hooks.example.com/alert"}
}

func newTestWatcher(t *testing.T, forwards *fakeForwards, config *Config) *Watcher {
	t.Helper()

	return NewWatcher(zap.NewNop(), forwards.read, func() (Config, error) {
		return *config, nil
	}, nil, "tm.example.com")
}

// drained takes what the scans queued, without sending it.
func drained(w *Watcher) []Event {
	var events []Event

	for {
		select {
		case item := <-w.queue:
			events = append(events, item.event)
		default:
			return events
		}
	}
}

// tracked returns the keys of the forwards being tracked, in order.
func tracked(w *Watcher) []string {
	keys := make([]string, 0, len(w.outages))
	for key := range w.outages {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	return keys
}

func down(key string) Condition {
	return Condition{Key: key, Kind: KindServicePort, Host: "ssh.example.com", LocalPort: 8080,
		LastError: "dial tcp: connection refused"}
}

func up(key string) Condition {
	return Condition{Key: key, Kind: KindServicePort, Host: "ssh.example.com", LocalPort: 8080, Connected: true}
}

// TestADownIsSentOnceTheDelayHasPassed is the rule itself: nothing while the
// outage is shorter than the delay, one down when it reaches it, and nothing
// more for as long as the same outage lasts.
func TestADownIsSentOnceTheDelayHasPassed(t *testing.T) {
	forwards := &fakeForwards{}
	config := webhookOn()
	w := newTestWatcher(t, forwards, &config)

	start := time.Date(2026, time.September, 26, 1, 0, 0, 0, time.UTC)

	forwards.set(down("a"))
	w.Scan(start)
	w.Scan(start.Add(299 * time.Second))

	if events := drained(w); len(events) != 0 {
		t.Fatalf("an outage shorter than the delay sent %v", events)
	}

	w.Scan(start.Add(300 * time.Second))

	events := drained(w)
	if len(events) != 1 {
		t.Fatalf("an outage that reached the delay sent %d alerts, want 1: %v", len(events), events)
	}

	got := events[0]
	want := Event{
		Event:        EventDown,
		Kind:         KindServicePort,
		Host:         "ssh.example.com",
		LocalPort:    8080,
		Since:        "2026-09-26T01:00:00Z",
		LastError:    "dial tcp: connection refused",
		Installation: "tm.example.com",
	}

	if got != want {
		t.Fatalf("the down is %+v, want %+v", got, want)
	}

	for i := 1; i <= 10; i++ {
		w.Scan(start.Add(time.Duration(300+i*5) * time.Second))
	}

	if events := drained(w); len(events) != 0 {
		t.Fatalf("the same outage sent more alerts: %v", events)
	}
}

// TestAnUpIsSentOnceAfterADown covers the way back: one up with the time of the
// down it answers, and nothing for the scans after it.
func TestAnUpIsSentOnceAfterADown(t *testing.T) {
	forwards := &fakeForwards{}
	config := webhookOn()
	w := newTestWatcher(t, forwards, &config)

	start := time.Date(2026, time.September, 26, 1, 0, 0, 0, time.UTC)

	forwards.set(down("a"))
	w.Scan(start)
	w.Scan(start.Add(10 * time.Minute))
	drained(w)

	forwards.set(up("a"))
	w.Scan(start.Add(11 * time.Minute))
	w.Scan(start.Add(12 * time.Minute))

	events := drained(w)
	if len(events) != 1 || events[0].Event != EventUp {
		t.Fatalf("a recovery sent %v, want one up", events)
	}

	if events[0].Since != "2026-09-26T01:00:00Z" {
		t.Fatalf("the up carries since %q, want the start of the outage", events[0].Since)
	}

	if events[0].LastError != "dial tcp: connection refused" {
		t.Fatalf("the up carries last_error %q, want the error of the outage", events[0].LastError)
	}

	if keys := tracked(w); len(keys) != 0 {
		t.Fatalf("a forward that came back is still tracked: %v", keys)
	}

	// A second outage is an outage of its own, with a down of its own.
	forwards.set(down("a"))
	w.Scan(start.Add(20 * time.Minute))
	w.Scan(start.Add(25 * time.Minute))

	events = drained(w)
	if len(events) != 1 || events[0].Event != EventDown || events[0].Since != "2026-09-26T01:20:00Z" {
		t.Fatalf("a second outage sent %v, want one down from 01:20", events)
	}
}

// TestAShortOutageSendsNothing is a forward that comes back before the delay:
// no down was sent, so no up is either.
func TestAShortOutageSendsNothing(t *testing.T) {
	forwards := &fakeForwards{}
	config := webhookOn()
	w := newTestWatcher(t, forwards, &config)

	start := time.Now()

	forwards.set(down("a"))
	w.Scan(start)
	w.Scan(start.Add(time.Minute))

	forwards.set(up("a"))
	w.Scan(start.Add(2 * time.Minute))

	if events := drained(w); len(events) != 0 {
		t.Fatalf("an outage shorter than the delay sent %v", events)
	}
}

// TestAForwardThatStopsRunningIsNotReported covers what is switched off,
// removed or on a Host that was disabled. It stops being among what runs, which
// is not an outage: nothing is sent for it, and a forward that was reported down
// and then removed gets no up.
func TestAForwardThatStopsRunningIsNotReported(t *testing.T) {
	forwards := &fakeForwards{}
	config := webhookOn()
	w := newTestWatcher(t, forwards, &config)

	start := time.Now()

	// "a" is down long enough to be reported and is then removed. "b" is
	// switched off before its delay passes.
	forwards.set(down("a"), down("b"))
	w.Scan(start)

	forwards.set(down("a"))
	w.Scan(start.Add(time.Minute))
	w.Scan(start.Add(2 * time.Minute))
	w.Scan(start.Add(6 * time.Minute))

	events := drained(w)
	if len(events) != 1 || events[0].Event != EventDown {
		t.Fatalf("got %v, want the one down of the forward that stayed", events)
	}

	forwards.set()
	w.Scan(start.Add(7 * time.Minute))
	w.Scan(start.Add(8 * time.Minute))

	if keys := tracked(w); len(keys) != 0 {
		t.Fatalf("forwards that stopped running are still tracked: %v", keys)
	}

	// The key comes back as a forward that is connected, which is a new one
	// rather than the one that was reported.
	forwards.set(up("a"))
	w.Scan(start.Add(9 * time.Minute))

	if events := drained(w); len(events) != 0 {
		t.Fatalf("a removed forward sent %v", events)
	}
}

// TestARebuildIsNotTakenForARemoval is a forward the reconcile pass stops and
// starts again between two scans. It is missing from one scan only, and the up
// of the down that was sent for it still goes out.
func TestARebuildIsNotTakenForARemoval(t *testing.T) {
	forwards := &fakeForwards{}
	config := webhookOn()
	w := newTestWatcher(t, forwards, &config)

	start := time.Now()

	forwards.set(down("a"))
	w.Scan(start)
	w.Scan(start.Add(6 * time.Minute))
	drained(w)

	forwards.set()
	w.Scan(start.Add(7 * time.Minute))

	forwards.set(up("a"))
	w.Scan(start.Add(8 * time.Minute))

	events := drained(w)
	if len(events) != 1 || events[0].Event != EventUp {
		t.Fatalf("a forward rebuilt between two scans sent %v, want one up", events)
	}
}

// TestNothingIsTrackedWhileAlertsAreOff is the installation that has named
// nowhere to send to. An outage that began then is counted from the scan that
// finds alerts on, so turning them on does not set off an alert at once.
func TestNothingIsTrackedWhileAlertsAreOff(t *testing.T) {
	forwards := &fakeForwards{}
	config := Config{After: 5 * time.Minute}
	w := newTestWatcher(t, forwards, &config)

	start := time.Now()

	forwards.set(down("a"))
	w.Scan(start)
	w.Scan(start.Add(time.Hour))

	if keys := tracked(w); len(keys) != 0 {
		t.Fatalf("forwards are tracked while alerts are off: %v", keys)
	}

	config = webhookOn()
	w.Scan(start.Add(time.Hour + time.Minute))

	if events := drained(w); len(events) != 0 {
		t.Fatalf("turning alerts on sent %v at once", events)
	}

	w.Scan(start.Add(time.Hour + 6*time.Minute))

	if events := drained(w); len(events) != 1 {
		t.Fatalf("got %v, want one down five minutes after alerts were turned on", events)
	}
}

// TestAScanThatCannotReadChangesNothing keeps a failed read from being taken
// for every forward having stopped.
func TestAScanThatCannotReadChangesNothing(t *testing.T) {
	forwards := &fakeForwards{}
	config := webhookOn()
	w := newTestWatcher(t, forwards, &config)

	start := time.Now()

	forwards.set(down("a"))
	w.Scan(start)
	w.Scan(start.Add(6 * time.Minute))
	drained(w)

	forwards.err = errors.New("database is locked")
	w.Scan(start.Add(7 * time.Minute))
	w.Scan(start.Add(8 * time.Minute))
	w.Scan(start.Add(9 * time.Minute))

	forwards.err = nil
	forwards.set(up("a"))
	w.Scan(start.Add(10 * time.Minute))

	events := drained(w)
	if len(events) != 1 || events[0].Event != EventUp {
		t.Fatalf("got %v, want the up of the forward that was reported down", events)
	}
}

// TestSMTPAloneTurnsAlertsOn holds that the two ways are switched on apart.
func TestSMTPAloneTurnsAlertsOn(t *testing.T) {
	if (Config{}).Enabled() {
		t.Fatal("a set with nowhere to send to reads as on")
	}

	if !(Config{SMTP: SMTPConfig{Host: "mail.example.com"}}).Enabled() {
		t.Fatal("a set with only a mail server reads as off")
	}

	if !(Config{WebhookURL: "https://hooks.example.com/"}).Enabled() {
		t.Fatal("a set with only a webhook reads as off")
	}
}

// TestAFailedSettingsReadIsLoggedOncePerFailure drives scans one ScanInterval
// apart against stored settings that do not open, the way they fail when the
// key file in use is not the one they were sealed with. The read gives the same
// answer every time, so it is said on the first scan and not again on every
// one after it. A failure that reads differently is said once of its own, and
// after a read that succeeds the old failure coming back is said again.
func TestAFailedSettingsReadIsLoggedOncePerFailure(t *testing.T) {
	doesNotOpen := errors.New("the stored webhook and mail settings do not open with the encryption key in use")
	locked := errors.New("database is locked")

	forwards := &fakeForwards{}
	forwards.set(down("a"))

	// readErrs is what the read of the settings fails with, by scan, and nil
	// where it succeeds. perScan is how many lines saying it failed that scan
	// is to write.
	readErrs := []error{doesNotOpen, doesNotOpen, doesNotOpen, doesNotOpen, doesNotOpen, doesNotOpen,
		locked, locked, nil, doesNotOpen, doesNotOpen}
	perScan := []int{1, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0}

	var readErr error

	core, logs := observer.New(zapcore.DebugLevel)
	w := NewWatcher(zap.New(core), forwards.read, func() (Config, error) {
		if readErr != nil {
			return Config{}, readErr
		}

		return webhookOn(), nil
	}, nil, "tm.example.com")

	start := time.Date(2026, time.December, 6, 1, 0, 0, 0, time.UTC)

	for scan := range readErrs {
		readErr = readErrs[scan]
		w.Scan(start.Add(time.Duration(scan) * ScanInterval))

		failed := 0

		for _, entry := range logs.TakeAll() {
			if entry.ContextMap()["log_id"] != string(logid.AlertSettingsReadFailed) {
				continue
			}

			failed++

			if entry.Level != zapcore.WarnLevel {
				t.Errorf("scan %d: the failed read is logged at %s, want warn", scan, entry.Level)
			}

			if got := entry.ContextMap()["error"]; readErr == nil || got != readErr.Error() {
				t.Errorf("scan %d: the failed read names %v, want %v", scan, got, readErr)
			}
		}

		if failed != perScan[scan] {
			t.Errorf("scan %d: the failed read was logged %d times, want %d", scan, failed, perScan[scan])
		}

		if readErr == nil && len(tracked(w)) != 1 {
			t.Errorf("scan %d: a read that succeeds tracks %v, want the forward that is down", scan, tracked(w))
		}
	}
}

// TestAFailedConditionsReadIsLoggedOncePerFailure drives scans one ScanInterval
// apart while what the forwards report cannot be read, the way it fails while
// the database does not answer. As with the settings, the same failure is said
// on the first scan and not again on every one after it, a failure that reads
// differently is said once of its own, and after a read that succeeds the old
// failure coming back is said again.
func TestAFailedConditionsReadIsLoggedOncePerFailure(t *testing.T) {
	locked := errors.New("failed to fetch tunnels: database is locked")
	closed := errors.New("failed to fetch tunnels: sql: database is closed")

	forwards := &fakeForwards{}
	forwards.set(down("a"))

	// readErrs is what the read of the forwards fails with, by scan, and nil
	// where it succeeds. perScan is how many lines saying it failed that scan
	// is to write.
	readErrs := []error{locked, locked, locked, locked, locked, locked,
		closed, closed, nil, locked, locked}
	perScan := []int{1, 0, 0, 0, 0, 0, 1, 0, 0, 1, 0}

	core, logs := observer.New(zapcore.DebugLevel)
	w := NewWatcher(zap.New(core), forwards.read, func() (Config, error) {
		return webhookOn(), nil
	}, nil, "tm.example.com")

	start := time.Date(2026, time.December, 13, 1, 0, 0, 0, time.UTC)

	for scan := range readErrs {
		forwards.err = readErrs[scan]
		w.Scan(start.Add(time.Duration(scan) * ScanInterval))

		failed := 0

		for _, entry := range logs.TakeAll() {
			if entry.ContextMap()["log_id"] != string(logid.AlertConditionsReadFailed) {
				continue
			}

			failed++

			if entry.Level != zapcore.WarnLevel {
				t.Errorf("scan %d: the failed read is logged at %s, want warn", scan, entry.Level)
			}

			if got := entry.ContextMap()["error"]; forwards.err == nil || got != forwards.err.Error() {
				t.Errorf("scan %d: the failed read names %v, want %v", scan, got, forwards.err)
			}
		}

		if failed != perScan[scan] {
			t.Errorf("scan %d: the failed read was logged %d times, want %d", scan, failed, perScan[scan])
		}

		if forwards.err == nil && len(tracked(w)) != 1 {
			t.Errorf("scan %d: a read that succeeds tracks %v, want the forward that is down", scan, tracked(w))
		}
	}
}

// manyForwards is n forwards told apart by their local port, all down or all
// connected.
func manyForwards(n int, connected bool) []Condition {
	conditions := make([]Condition, n)

	for i := range conditions {
		conditions[i] = Condition{Key: fmt.Sprintf("forward-%d", i), Kind: KindLocalForward, Host: "ssh.example.com",
			LocalPort: 20000 + i, Connected: connected}
		if !connected {
			conditions[i].LastError = "dial tcp: connection refused"
		}
	}

	return conditions
}

// linesWith is the log lines written so far that carry the id.
func linesWith(logs *observer.ObservedLogs, id logid.ID) []observer.LoggedEntry {
	return logs.FilterField(id.Field()).All()
}

// TestAnAlertThatDoesNotFitIsQueuedByALaterScan is more downs and ups in one
// scan than the queue holds, with nothing taking them out until the test does.
// What does not fit is left to the next scan rather than lost, the queue being
// full is said once and not on every scan, and a forward whose down never went
// in gets no up.
func TestAnAlertThatDoesNotFitIsQueuedByALaterScan(t *testing.T) {
	const forwardCount = 100

	forwards := &fakeForwards{}
	core, logs := observer.New(zapcore.DebugLevel)
	w := NewWatcher(zap.New(core), forwards.read, func() (Config, error) {
		return webhookOn(), nil
	}, nil, "tm.example.com")

	start := time.Date(2026, time.December, 13, 1, 0, 0, 0, time.UTC)
	clock := start
	scan := func() {
		w.Scan(clock)
		clock = clock.Add(ScanInterval)
	}

	forwards.set(manyForwards(forwardCount, false)...)
	scan()
	clock = start.Add(5 * time.Minute)
	scan()

	if n := len(linesWith(logs, logid.AlertDown)); n != queueSize {
		t.Fatalf("the scan that found %d forwards down logged %d downs, want the %d that fit", forwardCount, n,
			queueSize)
	}

	// The queue is still full, so the scans after it have nothing to add, and
	// the full queue was said once already.
	scan()
	scan()

	if n := len(linesWith(logs, logid.AlertDown)); n != queueSize {
		t.Fatalf("scans that found the queue still full logged %d downs, want none past the %d that fit", n,
			queueSize)
	}

	if n := len(linesWith(logs, logid.AlertDropped)); n != 1 {
		t.Fatalf("three scans that found the queue full logged it %d times, want 1", n)
	}

	sent := map[int]bool{}

	for _, event := range drained(w) {
		if event.Event != EventDown {
			t.Fatalf("the first scans queued %+v, want only downs", event)
		}

		sent[event.LocalPort] = true
	}

	scan()

	for _, event := range drained(w) {
		if event.Event != EventDown || sent[event.LocalPort] {
			t.Fatalf("the scan after the queue had room queued %+v, want a down not yet sent", event)
		}

		sent[event.LocalPort] = true
	}

	if len(sent) != forwardCount {
		t.Fatalf("%d downs were sent, want one for each of the %d forwards", len(sent), forwardCount)
	}

	// Every forward comes back: the ups fill the queue the same way.
	forwards.set(manyForwards(forwardCount, true)...)
	scan()
	scan()

	ups := map[int]bool{}

	for _, event := range drained(w) {
		if event.Event != EventUp {
			t.Fatalf("the recovery queued %+v, want only ups", event)
		}

		ups[event.LocalPort] = true
	}

	scan()

	for _, event := range drained(w) {
		if event.Event != EventUp || ups[event.LocalPort] {
			t.Fatalf("the scan after the queue had room queued %+v, want an up not yet sent", event)
		}

		ups[event.LocalPort] = true
	}

	if len(ups) != forwardCount {
		t.Fatalf("%d ups were sent, want one for each of the %d forwards", len(ups), forwardCount)
	}

	if keys := tracked(w); len(keys) != 0 {
		t.Fatalf("%d forwards that came back are still tracked", len(keys))
	}

	// Each time the queue filled up was said once, naming how many alerts
	// waited for a later scan. The scan that found room in between let the
	// first go, so the recovery filling it again was said afresh.
	full := linesWith(logs, logid.AlertDropped)
	if len(full) != 2 {
		t.Fatalf("the full queue was logged %d times over two times it filled, want 2", len(full))
	}

	for _, entry := range full {
		if got := entry.ContextMap()["held_back"]; got != int64(forwardCount-queueSize) {
			t.Fatalf("the full queue was logged with %v alerts waiting, want %d", got, forwardCount-queueSize)
		}
	}

	// The forwards go down again and come back before the downs that did not
	// fit went in. Those were never reported down, so they get no up, while
	// those whose down did go in keep their up owed until the queue has room.
	forwards.set(manyForwards(forwardCount, false)...)
	scan()
	clock = clock.Add(5 * time.Minute)
	scan()

	forwards.set(manyForwards(forwardCount, true)...)
	scan()

	reported := map[int]bool{}

	for _, event := range drained(w) {
		if event.Event != EventDown {
			t.Fatalf("the second outage queued %+v before its recovery had room, want only downs", event)
		}

		reported[event.LocalPort] = true
	}

	if len(reported) != queueSize {
		t.Fatalf("the second outage queued %d downs, want the %d that fit", len(reported), queueSize)
	}

	scan()

	recovered := 0

	for _, event := range drained(w) {
		if event.Event != EventUp || !reported[event.LocalPort] {
			t.Fatalf("the second recovery queued %+v, want only ups of forwards reported down", event)
		}

		recovered++
	}

	if recovered != queueSize {
		t.Fatalf("the second recovery queued %d ups, want one for each of the %d downs", recovered, queueSize)
	}

	scan()

	if events := drained(w); len(events) != 0 {
		t.Fatalf("a recovery that had room for every up queued %v afterwards", events)
	}

	if keys := tracked(w); len(keys) != 0 {
		t.Fatalf("%d forwards that came back are still tracked", len(keys))
	}
}

// slowWebhook is a webhook that takes its time over every post and keeps what
// arrived, in the order it arrived.
type slowWebhook struct {
	delay time.Duration

	mu       sync.Mutex
	received []Event
}

func (h *slowWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var event Event
	if err := json.NewDecoder(r.Body).Decode(&event); err == nil {
		h.mu.Lock()
		h.received = append(h.received, event)
		h.mu.Unlock()
	}

	time.Sleep(h.delay)
	w.WriteHeader(http.StatusNoContent)
}

func (h *slowWebhook) events() []Event {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]Event(nil), h.received...)
}

// TestEveryDownAndUpReachesASlowWebhook is a hundred forwards going down in one
// scan and coming back in another, sent to a webhook that answers each post
// only after a while, so the queue fills up long before the sending empties
// it. The scans go on as Run would drive them, and each one after the queue has
// emptied gets the alerts the last one had no room for to the webhook: every
// forward ends up with one down and then one up.
func TestEveryDownAndUpReachesASlowWebhook(t *testing.T) {
	const forwardCount = 100

	hook := &slowWebhook{delay: 20 * time.Millisecond}
	server := httptest.NewServer(hook)
	defer server.Close()

	config := Config{After: 5 * time.Minute, WebhookURL: server.URL + "/hook"}
	forwards := &fakeForwards{}
	w := NewWatcher(zap.NewNop(), forwards.read, func() (Config, error) {
		return config, nil
	}, NewSender(zap.NewNop(), nil), "tm.example.com")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// This is what deliver does, with a way for the test to learn that the
	// queue is empty and the post taken out last has been answered. Nothing
	// is queued while the test waits on it, since the scans are the test's
	// own, so an empty queue then stays empty.
	idle := make(chan struct{})

	go func() {
		for {
			select {
			case item := <-w.queue:
				w.sender.Send(ctx, item.config, item.event)

				continue
			default:
			}

			select {
			case item := <-w.queue:
				w.sender.Send(ctx, item.config, item.event)
			case idle <- struct{}{}:
			case <-ctx.Done():
				return
			}
		}
	}()

	start := time.Date(2026, time.December, 13, 1, 0, 0, 0, time.UTC)
	clock := start

	// scanUntilSettled scans, waits for what the scan queued to be posted, and
	// goes on until a scan posts nothing more. Ten scans are far more than a
	// hundred alerts in a queue of 64 take.
	scanUntilSettled := func() {
		before := -1

		for range 10 {
			w.Scan(clock)
			clock = clock.Add(ScanInterval)

			select {
			case <-idle:
			case <-time.After(30 * time.Second):
				t.Fatalf("the queue did not empty in 30s; %d alerts arrived", len(hook.events()))
			}

			arrived := len(hook.events())
			if arrived == before {
				return
			}

			before = arrived
		}

		t.Fatalf("ten scans in a row still had alerts to post; %d arrived", len(hook.events()))
	}

	forwards.set(manyForwards(forwardCount, false)...)
	w.Scan(clock)
	clock = start.Add(5 * time.Minute)
	scanUntilSettled()

	forwards.set(manyForwards(forwardCount, true)...)
	scanUntilSettled()

	downs := map[int]int{}
	ups := map[int]int{}
	upWithoutDown := 0

	for _, event := range hook.events() {
		switch event.Event {
		case EventDown:
			downs[event.LocalPort]++
		case EventUp:
			if downs[event.LocalPort] == 0 {
				upWithoutDown++
			}

			ups[event.LocalPort]++
		}
	}

	if len(downs) != forwardCount || len(ups) != forwardCount || upWithoutDown != 0 {
		t.Fatalf("the webhook got downs of %d forwards, ups of %d and %d ups before any down, "+
			"want downs and ups of all %d and no up before its down", len(downs), len(ups), upWithoutDown,
			forwardCount)
	}

	for port, n := range downs {
		if n != 1 || ups[port] != 1 {
			t.Fatalf("the forward on port %d got %d downs and %d ups, want one of each", port, n, ups[port])
		}
	}
}
