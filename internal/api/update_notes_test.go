package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jollaman999/tunnel-manager/internal/install"
	"github.com/jollaman999/tunnel-manager/internal/logid"
)

// notesLatest is a look from 3.7.4 that found v3.8.0 with the notes of the two
// releases after 3.7.4.
func notesLatest() install.Latest {
	return install.Latest{Tag: "v3.8.0", Newer: true, Comparable: true, Notes: []install.ReleaseNote{
		{Tag: "v3.8.0", Published: time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC), Body: "<script>x</script>",
			URL: "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.8.0"},
		{Tag: "v3.7.5", Body: "five"},
	}}
}

// TestTheUpdateScreenAnswersTheNotes is GET /api/update after a look that read
// notes. They are answered newest first as the check picked them, with the
// body as it was written: what keeps it from running is the screen, which puts
// it on the page as text.
func TestTheUpdateScreenAnswersTheNotes(t *testing.T) {
	call := &updateCall{latest: notesLatest()}
	h, _ := call.handler(t, nil)

	h.Look(context.Background())

	c, rec := updateRequest(t, "/api/update", "", true)

	err := h.GetUpdate(c)
	if err != nil {
		t.Fatalf("GetUpdate returned an error: %v", err)
	}

	view := decodeUpdate(t, rec)

	if len(view.Notes) != 2 || view.Notes[0].Tag != "v3.8.0" || view.Notes[1].Tag != "v3.7.5" {
		t.Fatalf("notes = %+v, want v3.8.0 and v3.7.5", view.Notes)
	}

	if view.Notes[0].Body != "<script>x</script>" || view.Notes[1].Body != "five" {
		t.Errorf("bodies = %q, %q", view.Notes[0].Body, view.Notes[1].Body)
	}

	if !view.Notes[0].Published.Equal(time.Date(2026, 12, 6, 7, 0, 0, 0, time.UTC)) ||
		view.Notes[0].URL != "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.8.0" {
		t.Errorf("published_at = %v, url = %q", view.Notes[0].Published, view.Notes[0].URL)
	}
}

// TestTheNotesAreAListBeforeAnyLook keeps the answer the same shape whether or
// not anything has looked: a list with nothing in it, not null.
func TestTheNotesAreAListBeforeAnyLook(t *testing.T) {
	call := &updateCall{}
	h, _ := call.handler(t, nil)

	c, rec := updateRequest(t, "/api/update", "", true)

	err := h.GetUpdate(c)
	if err != nil {
		t.Fatalf("GetUpdate returned an error: %v", err)
	}

	if !strings.Contains(rec.Body.String(), `"notes":[]`) {
		t.Errorf("the answer is %s, want notes as an empty list", rec.Body.String())
	}
}

// TestNotesThatFailedLeaveTheLookAsItIs is a check that read the newest release
// and not the list. The look is one that worked and found something newer, and
// why the notes are missing is said in the log.
func TestNotesThatFailedLeaveTheLookAsItIs(t *testing.T) {
	call := &updateCall{latest: install.Latest{Tag: "v3.8.0", Newer: true, Comparable: true,
		NotesErr: errors.New("the release notes could not be read: 403")}}
	h, logs := call.handler(t, nil)

	result := h.Look(context.Background())

	if result.Problem != "" || result.Tag != "v3.8.0" || !result.Newer {
		t.Errorf("the look is %+v, want v3.8.0, newer and no problem", result)
	}

	if !h.NewerAvailable() {
		t.Error("notes that could not be read kept the install from being offered")
	}

	if logs.FilterField(logid.UpdateNotesFailed.Field()).Len() != 1 {
		t.Errorf("why the notes are missing was not said: %v", logs.All())
	}
}

// TestEveryLookIsHandedToKeep is what main writes into the data directory. It
// carries what the screen showed except newer, which is worked out again when
// it is read back.
func TestEveryLookIsHandedToKeep(t *testing.T) {
	call := &updateCall{latest: notesLatest()}
	h, _ := call.handler(t, nil)

	var kept [][]byte

	h.KeepLooks(func(saved []byte) {
		kept = append(kept, saved)
	})

	result := h.Look(context.Background())

	if len(kept) != 1 {
		t.Fatalf("%d looks were handed to keep, want one", len(kept))
	}

	var fields map[string]json.RawMessage

	err := json.Unmarshal(kept[0], &fields)
	if err != nil {
		t.Fatalf("what was kept is not JSON: %v: %s", err, kept[0])
	}

	if _, ok := fields["newer"]; ok {
		t.Errorf("what was kept carries newer: %s", kept[0])
	}

	var look keptLook

	err = json.Unmarshal(kept[0], &look)
	if err != nil {
		t.Fatalf("what was kept is not a look: %v", err)
	}

	if !look.At.Equal(result.At) || look.Tag != "v3.8.0" || !look.Comparable || len(look.Notes) != 2 {
		t.Errorf("kept %+v, want the look at %v with v3.8.0 and two notes", look, result.At)
	}
}

// TestALookReadBackLeavesOneMadeSince is a look this process made before what
// an earlier one kept was read back. The one made here is the newer of the two.
func TestALookReadBackLeavesOneMadeSince(t *testing.T) {
	call := &updateCall{latest: notesLatest()}
	h, _ := call.handler(t, nil)

	h.Look(context.Background())

	err := h.RestoreLook([]byte(`{"checked_at":"2026-01-01T00:00:00Z","tag":"v3.7.9","comparable":true}`))
	if err != nil {
		t.Fatalf("RestoreLook returned an error: %v", err)
	}

	if view := h.view(); view.Tag != "v3.8.0" {
		t.Errorf("tag = %q after a look was read back, want v3.8.0 from the look made here", view.Tag)
	}
}

// TestALookReadBackIsWorkedOutForTheVersionRunning is a kept look whose newer
// says true, read back by the version it found. Whether it is newer is not
// taken from what was kept.
func TestALookReadBackIsWorkedOutForTheVersionRunning(t *testing.T) {
	call := &updateCall{}
	h, _ := call.handler(t, nil)

	err := h.RestoreLook([]byte(`{"checked_at":"2026-01-01T00:00:00Z","tag":"v3.7.4","newer":true,` +
		`"comparable":false,"notes":[{"tag":"v3.7.4","body":"this"},{"tag":"v3.7.3","body":"older"}]}`))
	if err != nil {
		t.Fatalf("RestoreLook returned an error: %v", err)
	}

	view := h.view()

	if view.Tag != "v3.7.4" || view.Newer || !view.Comparable || h.NewerAvailable() {
		t.Errorf("tag = %q, newer = %v, comparable = %v, install offered = %v, want v3.7.4, false, true, false",
			view.Tag, view.Newer, view.Comparable, h.NewerAvailable())
	}

	if len(view.Notes) != 1 || view.Notes[0].Body != "this" {
		t.Errorf("notes = %+v, want the notes of v3.7.4 alone", view.Notes)
	}
}
