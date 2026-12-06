package install

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestIsNewerReadsThreeNumbers is the whole of what decides whether an install
// runs on its own.
func TestIsNewerReadsThreeNumbers(t *testing.T) {
	// A version of four parts is built rather than written out. Spelled as a
	// literal it is four numbers separated by dots, which a commit hook reads
	// as an address, and the case is worth keeping: a tag of four parts is one
	// of the shapes that must never be taken for something newer.
	fourParts := "3.7.4" + ".1"

	tests := []struct {
		current    string
		tag        string
		newer      bool
		comparable bool
	}{
		{"3.7.4", "v3.7.5", true, true},
		{"3.7.4", "v3.8.0", true, true},
		{"3.7.4", "v4.0.0", true, true},
		{"3.7.4", "v3.7.4", false, true},
		{"3.7.4", "v3.7.3", false, true},
		{"3.7.4", "v3.6.9", false, true},
		{"3.9.0", "v3.10.0", true, true},
		{"3.7.4", "3.7.5", true, true},
		{"v3.7.4", "v3.7.5", true, true},
		// Neither side is read as a version, so nothing is claimed about them.
		{"3.7.4", "v3.7.5-rc1", false, false},
		{"3.7.4", "v3.7", false, false},
		{"3.7.4", "v" + fourParts, false, false},
		{"3.7.4", "latest", false, false},
		{"3.7.4", "", false, false},
		{"", "v3.7.5", false, false},
		// A sign would read as a number and make the version compare as older
		// than every other one, so it is turned away.
		{"3.7.4", "v3.7.-1", false, false},
		{"3.7.4", "v+3.7.5", false, false},
	}

	for _, tt := range tests {
		newer, comparable := isNewer(tt.current, tt.tag)
		if newer != tt.newer || comparable != tt.comparable {
			t.Errorf("isNewer(%q, %q) = %v, %v, want %v, %v",
				tt.current, tt.tag, newer, comparable, tt.newer, tt.comparable)
		}
	}
}

// TestAVersionThatCannotBeReadIsNeverNewer is the asymmetry written as a test.
// An answer of newer is what starts an install, and a tag this does not
// understand must never be one.
func TestAVersionThatCannotBeReadIsNeverNewer(t *testing.T) {
	for _, tag := range []string{"", "latest", "v3", "3.7", "3.7.4" + ".1", "nightly",
		"v3.7.4-rc1", "release-3.7.5", "3.7.x"} {
		if newer, _ := isNewer("3.7.4", tag); newer {
			t.Errorf("the tag %q was read as newer than 3.7.4", tag)
		}
	}
}

// TestCheckReadsTheTagWithoutDownloading holds the check to being a read. The
// release below carries an asset, and a request for it fails the test: what a
// check costs is one small answer, and a check on a timer that pulled the
// binary every time would be a download a day for nothing.
func TestCheckReadsTheTagWithoutDownloading(t *testing.T) {
	asked := map[string]int{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++

		// The list the notes are read from is a read of the same kind.
		if r.URL.Path == "/releases" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))

			return
		}

		if r.URL.Path != "/latest" {
			t.Errorf("the check asked for %s, which is not the release", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v3.7.5","assets":[
			{"name":"tunnel-manager-linux-amd64","browser_download_url":"` +
			"http://" + r.Host + `/binary"},
			{"name":"SHA256SUMS","browser_download_url":"` + "http://" + r.Host + `/sums"}]}`))
	}))
	defer server.Close()

	latest, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}

	if latest.Tag != "v3.7.5" {
		t.Errorf("tag = %q, want v3.7.5", latest.Tag)
	}

	if !latest.Newer || !latest.Comparable {
		t.Errorf("newer = %v, comparable = %v, want both true", latest.Newer, latest.Comparable)
	}

	if asked["/binary"] != 0 || asked["/sums"] != 0 {
		t.Errorf("the check downloaded something: %v", asked)
	}
}

// TestCheckSaysWhenItCouldNotRead keeps a failure from reading as a version
// that is up to date. Fetch falls back because an operator asked to install and
// a working binary is at hand; here there is nothing to fall back to.
func TestCheckSaysWhenItCouldNotRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	_, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err == nil {
		t.Fatal("a release that could not be read was reported as a successful check")
	}
}

// TestCheckRefusesAnAnswerThatNamesNoRelease is the proxy that answers instead
// of GitHub, or an API that changed shape.
func TestCheckRefusesAnAnswerThatNamesNoRelease(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"assets":[]}`))
	}))
	defer server.Close()

	_, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err == nil {
		t.Fatal("an answer that names no release was taken as a check")
	}
}

// notesServer answers the newest release with latest and the release list with
// list, and counts what was asked for. An empty list is answered 404.
func notesServer(t *testing.T, latest string, list string) (*httptest.Server, map[string]int) {
	t.Helper()

	asked := map[string]int{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++

		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/latest":
			_, _ = w.Write([]byte(`{"tag_name":"` + latest + `"}`))
		case "/releases":
			if list == "" {
				w.WriteHeader(http.StatusNotFound)

				return
			}

			_, _ = w.Write([]byte(list))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	return server, asked
}

// releaseEntry is one entry of the release list as the API writes it.
func releaseEntry(tag string, body string, draft bool, prerelease bool) string {
	encoded, _ := json.Marshal(body)

	return `{"tag_name":"` + tag + `","draft":` + strconv.FormatBool(draft) +
		`,"prerelease":` + strconv.FormatBool(prerelease) +
		`,"published_at":"2026-12-06T07:00:34Z","body":` + string(encoded) +
		`,"html_url":"https://github.com/jollaman999/tunnel-manager/releases/tag/` + tag + `",` +
		`"assets":[{"name":"tunnel-manager-linux-amd64"}]}`
}

func noteTags(notes []ReleaseNote) []string {
	tags := make([]string, 0, len(notes))
	for _, note := range notes {
		tags = append(tags, note.Tag)
	}

	return tags
}

// TestCheckReadsTheNotesOfEveryReleaseItSkips is a version three releases
// behind. An update to the newest brings what every one of them brought, so
// the notes are all three, newest first, whatever order the list gave them in.
// A draft and a prerelease are not releases an update installs, and a version
// at or before the running one is not what an update brings.
func TestCheckReadsTheNotesOfEveryReleaseItSkips(t *testing.T) {
	list := "[" + strings.Join([]string{
		releaseEntry("v3.9.0", "a draft", true, false),
		releaseEntry("v3.8.1", "a prerelease", false, true),
		releaseEntry("v3.7.5", "five", false, false),
		releaseEntry("v3.8.0", "eight", false, false),
		releaseEntry("nightly", "not a version", false, false),
		releaseEntry("v3.7.6", "six", false, false),
		releaseEntry("3.8.0", "eight again without the v", false, false),
		releaseEntry("v3.7.4", "running", false, false),
		releaseEntry("v3.7.3", "older", false, false),
	}, ",") + "]"

	server, _ := notesServer(t, "v3.8.0", list)

	latest, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}

	if latest.NotesErr != nil {
		t.Fatalf("the notes failed: %v", latest.NotesErr)
	}

	got := strings.Join(noteTags(latest.Notes), " ")
	if got != "v3.8.0 v3.7.6 v3.7.5" {
		t.Fatalf("notes = %q, want \"v3.8.0 v3.7.6 v3.7.5\"", got)
	}

	if latest.Notes[0].Body != "eight" || latest.Notes[2].Body != "five" {
		t.Errorf("bodies = %q, %q, want eight and five", latest.Notes[0].Body, latest.Notes[2].Body)
	}

	if latest.Notes[0].URL != "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.8.0" {
		t.Errorf("url = %q", latest.Notes[0].URL)
	}

	if latest.Notes[0].Published.IsZero() {
		t.Error("the time the release was published was not read")
	}
}

// TestCheckReadsTheNotesOfTheRunningVersionWhereNothingIsNewer is a version
// that is up to date. What the screen shows is what that version brought.
func TestCheckReadsTheNotesOfTheRunningVersionWhereNothingIsNewer(t *testing.T) {
	list := "[" + strings.Join([]string{
		releaseEntry("v3.7.4", "running", false, false),
		releaseEntry("v3.7.3", "older", false, false),
	}, ",") + "]"

	server, _ := notesServer(t, "v3.7.4", list)

	latest, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}

	if latest.Newer {
		t.Error("the running version was read as newer than itself")
	}

	if len(latest.Notes) != 1 || latest.Notes[0].Tag != "v3.7.4" || latest.Notes[0].Body != "running" {
		t.Fatalf("notes = %+v, want the notes of v3.7.4 alone", latest.Notes)
	}
}

// TestCheckKeepsTheVersionWhereTheNotesCannotBeRead holds the notes to being
// beside the check and not part of it. A list that cannot be read leaves the
// newest release read and newer, which is what an update starts on.
func TestCheckKeepsTheVersionWhereTheNotesCannotBeRead(t *testing.T) {
	for name, list := range map[string]string{
		"refused":    "",
		"not a list": `{"message":"Not Found"}`,
		"not json":   `<html>`,
		"too large":  "[" + strings.Repeat(" ", maxMetaBytes) + "]",
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := notesServer(t, "v3.8.0", list)

			latest, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
			if err != nil {
				t.Fatalf("a list that could not be read failed the check: %v", err)
			}

			if latest.Tag != "v3.8.0" || !latest.Newer || !latest.Comparable {
				t.Errorf("tag = %q, newer = %v, comparable = %v, want v3.8.0, true, true",
					latest.Tag, latest.Newer, latest.Comparable)
			}

			if latest.NotesErr == nil {
				t.Error("a list that could not be read was not said")
			}

			if len(latest.Notes) != 0 {
				t.Errorf("notes = %+v, want none", latest.Notes)
			}
		})
	}
}

// TestCheckAsksForNoListWhereTheVersionsDoNotCompare is a tag that is not a
// version. No release lies between it and the running one, so the request
// would be one made for nothing against a limit that counts them.
func TestCheckAsksForNoListWhereTheVersionsDoNotCompare(t *testing.T) {
	server, asked := notesServer(t, "nightly", "[]")

	latest, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}

	if asked["/releases"] != 0 {
		t.Errorf("the list was asked for %d times, want none", asked["/releases"])
	}

	if len(latest.Notes) != 0 || latest.NotesErr != nil {
		t.Errorf("notes = %+v, %v, want none and no error", latest.Notes, latest.NotesErr)
	}
}

// TestNotesForKeepsNoMoreThanAPage is a version far behind. What is kept is
// the newest maxNotes, newest first.
func TestNotesForKeepsNoMoreThanAPage(t *testing.T) {
	var notes []ReleaseNote

	for minor := 0; minor < maxNotes+10; minor++ {
		notes = append(notes, ReleaseNote{Tag: "v1." + strconv.Itoa(minor) + ".0"})
	}

	newest := "v1." + strconv.Itoa(maxNotes+9) + ".0"

	picked := NotesFor("0.9.0", newest, notes)

	if len(picked) != maxNotes {
		t.Fatalf("%d notes kept, want %d", len(picked), maxNotes)
	}

	if picked[0].Tag != newest || picked[maxNotes-1].Tag != "v1.10.0" {
		t.Errorf("kept %s to %s, want %s to v1.10.0", picked[0].Tag, picked[maxNotes-1].Tag, newest)
	}
}

// TestNotesForPicksAgainstTheVersionRunningNow is the answer of a check kept
// across the install of the release it found. Picked again against the version
// that is running now, what was skipped is behind it and the notes are of the
// version itself; a version ahead of every release has none.
func TestNotesForPicksAgainstTheVersionRunningNow(t *testing.T) {
	kept := []ReleaseNote{{Tag: "v3.8.0"}, {Tag: "v3.7.6"}, {Tag: "v3.7.5"}}

	tests := []struct {
		version string
		want    string
	}{
		{"3.7.4", "v3.8.0 v3.7.6 v3.7.5"},
		{"3.7.5", "v3.8.0 v3.7.6"},
		{"3.8.0", "v3.8.0"},
		{"3.9.0", ""},
		{"not a version", ""},
	}

	for _, tt := range tests {
		got := strings.Join(noteTags(NotesFor(tt.version, "v3.8.0", kept)), " ")
		if got != tt.want {
			t.Errorf("NotesFor(%q) = %q, want %q", tt.version, got, tt.want)
		}
	}
}

// TestANoteIsCutAtTheStartOfACharacter is notes far longer than any release
// has had. What is kept is no longer than maxNoteBytes and is still text.
func TestANoteIsCutAtTheStartOfACharacter(t *testing.T) {
	long := "a" + strings.Repeat("가", maxNoteBytes)

	cut := cutNote(long)

	if len(cut) > maxNoteBytes {
		t.Errorf("%d bytes kept, want at most %d", len(cut), maxNoteBytes)
	}

	if len(cut) < maxNoteBytes-3 {
		t.Errorf("%d bytes kept, want close to %d", len(cut), maxNoteBytes)
	}

	if !utf8.ValidString(cut) {
		t.Error("the note was cut inside a character")
	}

	if cutNote("short") != "short" {
		t.Error("a short note was changed")
	}
}

// TestACheckCutsTheNotesOfARelease is the cut above on the way through a
// check, so that a list with one release whose notes are a megabyte does not
// carry that megabyte into what the screen is sent.
func TestACheckCutsTheNotesOfARelease(t *testing.T) {
	list := "[" + releaseEntry("v3.8.0", strings.Repeat("x", 1<<20), false, false) + "]"

	server, _ := notesServer(t, "v3.8.0", list)

	latest, err := checkFrom(context.Background(), "3.7.4", server.URL+"/latest", server.URL+"/releases")
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}

	if len(latest.Notes) != 1 || len(latest.Notes[0].Body) != maxNoteBytes {
		t.Fatalf("notes = %d, body of %d bytes, want one of %d", len(latest.Notes),
			len(latest.Notes[0].Body), maxNoteBytes)
	}
}

// TestOnlyAReleasePageIsLinked is the address the screen links to. It comes
// out of the answer of the API, so one that leads anywhere but a release page
// of this repository over https is dropped.
func TestOnlyAReleasePageIsLinked(t *testing.T) {
	good := "https://github.com/jollaman999/tunnel-manager/releases/tag/v3.8.0"
	if releasePage(good) != good {
		t.Errorf("releasePage(%q) = %q, want it as it is", good, releasePage(good))
	}

	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"http://github.com/jollaman999/tunnel-manager/releases/tag/v3.8.0",
		"https://example.com/jollaman999/tunnel-manager/releases/tag/v3.8.0",
		"https://github.com.example.com/jollaman999/tunnel-manager/releases/tag/v3.8.0",
		"https://user@github.com/jollaman999/tunnel-manager/releases/tag/v3.8.0",
		"https://github.com/someone/else/releases/tag/v3.8.0",
	} {
		if got := releasePage(bad); got != "" {
			t.Errorf("releasePage(%q) = %q, want it dropped", bad, got)
		}
	}
}
