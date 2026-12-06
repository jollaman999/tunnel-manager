package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/jollaman999/tunnel-manager/internal/api"
	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/logid"
)

// keptUpdateView is the part of GET /api/update a restart has to keep.
type keptUpdateView struct {
	Checked    time.Time `json:"checked_at"`
	Tag        string    `json:"tag"`
	Newer      bool      `json:"newer"`
	Comparable bool      `json:"comparable"`
	Problem    string    `json:"problem"`
	Notes      []struct {
		Tag  string `json:"tag"`
		Body string `json:"body"`
		URL  string `json:"url"`
	} `json:"notes"`
}

func (v keptUpdateView) noteTags() string {
	tags := make([]string, 0, len(v.Notes))
	for _, note := range v.Notes {
		tags = append(tags, note.Tag)
	}

	return strings.Join(tags, " ")
}

// updateLife is one life of the service as far as the Update tab goes: the
// handler main makes for version, with every look kept in dataDir and the last
// one read back, the way main does it at startup.
func updateLife(t *testing.T, logger *zap.Logger, dataDir string, version string,
	found func() (install.Latest, error)) *api.UpdateHandler {
	t.Helper()

	check := keptUpdateChecks(logger, dataDir, func(context.Context, string) (install.Latest, error) {
		return found()
	})

	handler := api.NewUpdateHandler(logger, nil, version, true, check, func() error { return nil })

	keepUpdateLooks(logger, dataDir, handler)

	return handler
}

// readUpdateView is GET /api/update on handler.
func readUpdateView(t *testing.T, handler *api.UpdateHandler) keptUpdateView {
	t.Helper()

	rec := httptest.NewRecorder()
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "/api/update", nil), rec)

	err := handler.GetUpdate(c)
	if err != nil {
		t.Fatalf("GetUpdate returned an error: %v", err)
	}

	var resp struct {
		Data keptUpdateView `json:"data"`
	}

	err = json.Unmarshal(rec.Body.Bytes(), &resp)
	if err != nil {
		t.Fatalf("failed to read the answer: %v, body: %s", err, rec.Body.String())
	}

	return resp.Data
}

// releasesBetween is what a check finds where the running version is 3.0.0 and
// the newest release is v3.2.0, with the notes of both releases after it.
func releasesBetween() (install.Latest, error) {
	return install.Latest{Tag: "v3.2.0", Newer: true, Comparable: true, Notes: []install.ReleaseNote{
		{Tag: "v3.2.0", Body: "two", URL: "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.2.0"},
		{Tag: "v3.1.0", Body: "one", URL: "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.1.0"},
	}}, nil
}

// TestWhatALookFoundOutlivesARestart is the restart an update ends with, or a
// machine stopped every night. The loop looks again only an interval after
// the last look, so a restart that forgot what that look found left the
// Update tab saying nothing had ever been looked at for up to a day, which
// read as a check that does not run on its own until somebody pressed it.
func TestWhatALookFoundOutlivesARestart(t *testing.T) {
	dataDir := t.TempDir()

	first := updateLife(t, zap.NewNop(), dataDir, "3.0.0", releasesBetween)

	looked := first.Look(context.Background())
	if looked.Problem != "" {
		t.Fatalf("the look failed: %s", looked.Problem)
	}

	before := readUpdateView(t, first)

	second := updateLife(t, zap.NewNop(), dataDir, "3.0.0", func() (install.Latest, error) {
		t.Error("the restarted service looked before the interval")

		return install.Latest{}, errors.New("not asked")
	})

	after := readUpdateView(t, second)

	if !after.Checked.Equal(before.Checked) || after.Checked.IsZero() {
		t.Errorf("checked_at after the restart = %v, want %v", after.Checked, before.Checked)
	}

	if after.Tag != "v3.2.0" || !after.Newer || !after.Comparable || after.Problem != "" {
		t.Errorf("after the restart tag = %q, newer = %v, comparable = %v, problem = %q, "+
			"want v3.2.0, true, true and none", after.Tag, after.Newer, after.Comparable, after.Problem)
	}

	if after.noteTags() != "v3.2.0 v3.1.0" || after.Notes[1].Body != "one" ||
		after.Notes[0].URL != "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.2.0" {
		t.Errorf("notes after the restart = %+v, want v3.2.0 and v3.1.0 as they were read", after.Notes)
	}

	if !second.NewerAvailable() {
		t.Error("the restarted service does not offer the install of the release it read back")
	}

	// The time the interval is measured from is still read off the same file.
	kept := lastUpdateCheck(zap.NewNop(), dataDir, looked.At.Add(time.Hour))
	if kept.IsZero() || kept.After(looked.At) || looked.At.Sub(kept) > time.Minute {
		t.Errorf("the time of the last look read after keeping what it found is %v, want just before %v",
			kept, looked.At)
	}
}

// TestALookThatFailedOutlivesARestart is a look that could not read the
// release. What the screen said about it is said again after a restart, and
// is not turned into a version that is up to date.
func TestALookThatFailedOutlivesARestart(t *testing.T) {
	dataDir := t.TempDir()

	first := updateLife(t, zap.NewNop(), dataDir, "3.0.0", func() (install.Latest, error) {
		return install.Latest{}, errors.New("the network is down")
	})
	first.Look(context.Background())

	after := readUpdateView(t, updateLife(t, zap.NewNop(), dataDir, "3.0.0", releasesBetween))

	if after.Problem != "the network is down" || after.Tag != "" || after.Newer || after.Checked.IsZero() {
		t.Errorf("after the restart problem = %q, tag = %q, newer = %v, checked_at = %v, "+
			"want the failure with its time and no release", after.Problem, after.Tag, after.Newer, after.Checked)
	}
}

// TestAKeptReleaseIsComparedWithTheVersionRunningNow is the restart an update
// ends with. What the look before it found is the release now running, and
// taken as it was kept it would go on offering an update to itself.
func TestAKeptReleaseIsComparedWithTheVersionRunningNow(t *testing.T) {
	dataDir := t.TempDir()

	updateLife(t, zap.NewNop(), dataDir, "3.0.0", releasesBetween).Look(context.Background())

	tests := []struct {
		version string
		newer   bool
		notes   string
	}{
		{"3.1.0", true, "v3.2.0"},
		{"3.2.0", false, "v3.2.0"},
		{"3.3.0", false, ""},
	}

	for _, tt := range tests {
		handler := updateLife(t, zap.NewNop(), dataDir, tt.version, releasesBetween)
		after := readUpdateView(t, handler)

		if after.Tag != "v3.2.0" || after.Newer != tt.newer || !after.Comparable {
			t.Errorf("running %s: tag = %q, newer = %v, comparable = %v, want v3.2.0, %v, true",
				tt.version, after.Tag, after.Newer, after.Comparable, tt.newer)
		}

		if after.noteTags() != tt.notes {
			t.Errorf("running %s: notes = %q, want %q", tt.version, after.noteTags(), tt.notes)
		}

		if handler.NewerAvailable() != tt.newer {
			t.Errorf("running %s: an install is offered: %v, want %v", tt.version, handler.NewerAvailable(), tt.newer)
		}
	}
}

// TestWhatALookFoundIsKeptAcrossTheTimeOfTheNext is the time written before a
// request goes out. It is written into the same file, and a look that is then
// lost with the process, killed halfway, leaves what the one before it found.
func TestWhatALookFoundIsKeptAcrossTheTimeOfTheNext(t *testing.T) {
	dataDir := t.TempDir()
	clock := stopUpdateClock(t)

	updateLife(t, zap.NewNop(), dataDir, "3.0.0", releasesBetween).Look(context.Background())

	clock.advance(time.Hour)
	keepUpdateCheck(zap.NewNop(), dataDir, time.Unix(0, clock.now.Load()))

	kept := lastUpdateCheck(zap.NewNop(), dataDir, time.Unix(0, clock.now.Load()).Add(time.Hour))
	if !kept.Equal(time.Unix(0, clock.now.Load())) {
		t.Errorf("the time of the last look is %v, want %v", kept, time.Unix(0, clock.now.Load()))
	}

	after := readUpdateView(t, updateLife(t, zap.NewNop(), dataDir, "3.0.0", releasesBetween))
	if after.Tag != "v3.2.0" || after.noteTags() != "v3.2.0 v3.1.0" {
		t.Errorf("after the time of the next look tag = %q, notes = %q, want v3.2.0 with both notes",
			after.Tag, after.noteTags())
	}
}

// TestAKeptLookStartsNoInstall is a service set to install on its own that
// comes back up with a newer release read back. The install starts on a look
// the loop has just made, which is due an interval after the last one, and
// not on what was read back.
func TestAKeptLookStartsNoInstall(t *testing.T) {
	db := newSettingsDB(t)
	storeUpdateSettings(t, db, true, true, 24)

	dataDir := t.TempDir()
	clock := stopUpdateClock(t)

	updateLife(t, zap.NewNop(), dataDir, "3.0.0", releasesBetween).Look(context.Background())

	var looks, starts atomic.Int32

	check := keptUpdateChecks(zap.NewNop(), dataDir, func(context.Context, string) (install.Latest, error) {
		looks.Add(1)

		return releasesBetween()
	})

	handler := api.NewUpdateHandler(zap.NewNop(), db, "3.0.0", true, check, func() error {
		starts.Add(1)

		return nil
	})
	keepUpdateLooks(zap.NewNop(), dataDir, handler)

	if !handler.NewerAvailable() {
		t.Fatal("the newer release was not read back")
	}

	clock.advance(time.Hour)
	runUpdateLoopIn(t, clock, db, handler, dataDir)

	clock.advance(22 * time.Hour)
	time.Sleep(100 * time.Millisecond)

	if looks.Load() != 0 || starts.Load() != 0 {
		t.Fatalf("looks = %d, installs = %d before the interval, want none: what was read back "+
			"started an install", looks.Load(), starts.Load())
	}

	clock.advance(time.Hour)
	waitForLooks(&looks, 1)

	if looks.Load() != 1 || starts.Load() != 1 {
		t.Errorf("looks = %d, installs = %d an interval after the last look, want one of each",
			looks.Load(), starts.Load())
	}
}

// TestAKeptLookThatCannotBeReadIsLeft is every file in place of a look that
// can be read back. What is there and is not a look is said in the log and the
// screen says nothing was looked at; a file of the time alone, which is what an
// earlier version wrote, and no file at all are nothing to say.
func TestAKeptLookThatCannotBeReadIsLeft(t *testing.T) {
	const at = "2026-01-01T00:00:00Z"

	cases := []struct {
		name    string
		content string
		said    bool
	}{
		{"no file", "", false},
		{"the time alone", at, false},
		{"the time alone with a line break", at + "\n", false},
		{"not json", at + "\n{\"checked_at\":", true},
		{"no time", at + "\n" + `{"tag":"v3.2.0","comparable":true}`, true},
		{"neither a release nor a problem", at + "\n" + `{"checked_at":"` + at + `"}`, true},
		{"a list", at + "\n[]", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dataDir := t.TempDir()

			if c.content != "" {
				err := os.WriteFile(updateCheckPath(dataDir), []byte(c.content), 0o600)
				if err != nil {
					t.Fatalf("failed to write the file: %v", err)
				}
			}

			core, logs := observer.New(zap.WarnLevel)

			after := readUpdateView(t, updateLife(t, zap.New(core), dataDir, "3.0.0", releasesBetween))

			if !after.Checked.IsZero() || after.Tag != "" || after.Problem != "" || len(after.Notes) != 0 {
				t.Errorf("the screen says %+v, want nothing looked at", after)
			}

			said := logs.FilterField(logid.UpdateCheckResultNotRead.Field()).Len() == 1
			if said != c.said {
				t.Errorf("a warning was said: %v, want %v (%v)", said, c.said, logs.All())
			}
		})
	}
}
