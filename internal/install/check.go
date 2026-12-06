package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// checkTimeout bounds a check of the latest release.
//
// It is far shorter than fetchTimeout because nothing is downloaded: what is
// read is two JSON answers, the newest release and the list its notes come
// from. A check runs on a timer with nobody watching it, so one that hangs must
// give up while the next one is still an hour away rather than pile up behind
// it.
const checkTimeout = 30 * time.Second

// releasesURL is where the notes of the releases are read from: the releases
// newest first, as many as one page of maxNotes holds.
//
// It is one request for every release between the running version and the
// newest one, where asking for each tag would be a request per release skipped,
// against an API that lets an address without a token make sixty an hour. A
// page carries the assets of every release beside its notes, which is about
// thirteen kilobytes a release, so a page of thirty is some four hundred
// kilobytes a day at the default interval. A version further behind than that
// is shown the notes of the thirty newest, and the release page has the rest.
const releasesURL = "https://api.github.com/repos/jollaman999/tunnel-manager/releases?per_page=30"

// maxNotes is how many releases' notes a check keeps. It is the size of the page
// releasesURL asks for, so that a list that answers with more than it was asked
// for still hands on no more than that.
const maxNotes = 30

// maxNoteBytes is how much of the notes of one release is kept. The longest
// notes released so far are under nine kilobytes, and GitHub takes a body of
// up to 125,000 characters. The notes are kept with the answer of a check and
// sent to every screen that opens the Update tab, so the notes of a release
// that ran to a book are cut rather than carried whole; the rest is on the
// release page, which the screen links to.
const maxNoteBytes = 32 << 10

// releasePagePrefix is what the path of a release page starts with. The address
// comes out of the answer of the API and is put on the screen as a link, so one
// that leads anywhere but a release of this repository is dropped rather than
// linked to.
const releasePagePrefix = "/jollaman999/tunnel-manager/releases/"

// Latest is what the newest release says about itself, without anything being
// downloaded.
type Latest struct {
	// Tag is the release tag as GitHub gave it, "v3.7.4" and not "3.7.4". It is
	// kept as it was written so that what is shown is what the release page
	// shows.
	Tag string
	// Newer says the tag names a version after the one asked about. It is
	// false where the versions compare the other way and false where they
	// cannot be compared at all: see Comparable.
	Newer bool
	// Comparable says the two versions were both read as numbers. Where it is
	// false, Newer says nothing, and what a screen shows is the two versions
	// side by side rather than an answer about them.
	//
	// It is a field of its own because "not newer" and "cannot tell" lead to
	// different things: an install that runs on the first would run on the
	// second too, and the second is exactly where it must not.
	Comparable bool
	// Notes are the notes of the releases after the version asked about up to
	// Tag, newest first, or the notes of the version asked about alone where
	// Tag is not after it (NotesFor). They are empty where the versions do not
	// compare, and empty where the list could not be read, which NotesErr then
	// says. A check whose notes failed is still a check that worked: whether
	// to update is read off Tag, and the notes are only what the screen shows
	// beside it.
	Notes    []ReleaseNote
	NotesErr error
}

// ReleaseNote is what one release says about itself in its notes.
type ReleaseNote struct {
	// Tag is the tag of the release as GitHub gave it.
	Tag string
	// Published is when the release was published, the zero time where the
	// answer said nothing.
	Published time.Time
	// Body is the notes as the release was written, in Markdown and in
	// English, cut at maxNoteBytes. It is text to be shown as text: nothing in
	// it is markup this program wrote.
	Body string
	// URL is the page of the release, empty where the answer named one that is
	// not a release page of this repository on github.com.
	URL string
}

// Check reads the newest release and compares it with the version handed in.
//
// Nothing is downloaded and nothing is written. The binary of the release is
// left alone: what an update needs before it starts is whether to start at all,
// and that is one small answer rather than fifteen megabytes.
//
// A failure is returned as an error rather than being hidden behind a fallback,
// which is where this differs from Fetch. Fetch falls back because an operator
// asked to install and a binary that works is at hand; here there is nothing to
// fall back to, and a check that could not read the release must say so instead
// of reading as a version that is up to date.
func Check(ctx context.Context, version string) (Latest, error) {
	return checkFrom(ctx, version, latestReleaseURL, releasesURL)
}

// checkFrom is Check with the API addresses handed in, so the tests run against
// an httptest server. Nothing else may point this anywhere but the constants.
//
// The notes are read after the newest release and apart from it. The newest
// release is what decides whether to update, and it is read the way it was
// before there were notes to show; a list that cannot be read takes the notes
// away and leaves that answer as it is.
func checkFrom(ctx context.Context, version string, latestURL string, listURL string) (Latest, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	client := newFetchClient()

	latest, err := latestRelease(ctx, client, latestURL)
	if err != nil {
		return Latest{}, fmt.Errorf("the latest release could not be read: %w", err)
	}

	newer, comparable := isNewer(version, latest.TagName)

	answer := Latest{Tag: latest.TagName, Newer: newer, Comparable: comparable}

	// Versions that do not compare have no releases between them to show the
	// notes of, so the list is not asked for.
	if !comparable {
		return answer, nil
	}

	listed, err := listedNotes(ctx, client, listURL)
	if err != nil {
		answer.NotesErr = fmt.Errorf("the release notes could not be read: %w", err)

		return answer, nil
	}

	answer.Notes = NotesFor(version, latest.TagName, listed)

	return answer, nil
}

// listedRelease is the part of one entry of the release list that the notes
// need. Draft and prerelease are read so that those releases can be left out:
// a draft is not listed to an address without a token today, and neither is a
// release an update installs.
type listedRelease struct {
	TagName     string    `json:"tag_name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
}

// listedNotes reads the release list and answers the notes of every release in
// it that is neither a draft nor a prerelease, in the order it was listed.
func listedNotes(ctx context.Context, client *http.Client, listURL string) ([]ReleaseNote, error) {
	body, err := readBody(ctx, client, listURL, maxMetaBytes)
	if err != nil {
		return nil, err
	}

	var listed []listedRelease

	err = json.Unmarshal(body, &listed)
	if err != nil {
		return nil, fmt.Errorf("the answer is not a list of releases: %w", err)
	}

	notes := make([]ReleaseNote, 0, len(listed))

	for _, release := range listed {
		if release.Draft || release.Prerelease || release.TagName == "" {
			continue
		}

		notes = append(notes, ReleaseNote{
			Tag:       release.TagName,
			Published: release.PublishedAt,
			Body:      cutNote(release.Body),
			URL:       releasePage(release.HTMLURL),
		})
	}

	return notes, nil
}

// NotesFor picks out of notes the ones a screen running version shows beside
// latest, the newest release, newest first.
//
// Where latest is after version these are the releases after version up to
// latest, every one of them: an update to latest brings what each release in
// between brought, and the notes of latest alone leave out what was skipped.
// Where it is not, they are the notes of version itself, which is what is
// running and what the screen says is up to date. A version ahead of every
// release, which is a build of the next one, has none.
//
// A tag that does not read as three numbers is not picked, and neither is a
// second tag that names a version already picked. It is exported because the
// answer of an earlier check is read back after a restart, and the version
// running then may be the one that check found: what it shows is picked again
// against the version that is running now rather than taken as it was kept.
func NotesFor(version string, latest string, notes []ReleaseNote) []ReleaseNote {
	running, ok := versionParts(version)
	if !ok {
		return nil
	}

	newest, ok := versionParts(latest)
	if !ok {
		return nil
	}

	ahead := compareParts(newest, running) > 0

	type picked struct {
		note  ReleaseNote
		parts [3]int
	}

	var chosen []picked

	seen := map[[3]int]bool{}

	for _, note := range notes {
		parts, ok := versionParts(note.Tag)
		if !ok || seen[parts] {
			continue
		}

		if ahead {
			if compareParts(parts, running) <= 0 || compareParts(parts, newest) > 0 {
				continue
			}
		} else if parts != running {
			continue
		}

		seen[parts] = true
		chosen = append(chosen, picked{note: note, parts: parts})
	}

	sort.SliceStable(chosen, func(i, j int) bool {
		return compareParts(chosen[i].parts, chosen[j].parts) > 0
	})

	if len(chosen) > maxNotes {
		chosen = chosen[:maxNotes]
	}

	answer := make([]ReleaseNote, 0, len(chosen))
	for _, c := range chosen {
		answer = append(answer, c.note)
	}

	return answer
}

// cutNote cuts body to maxNoteBytes, at the start of a character so that what
// is kept is still text.
func cutNote(body string) string {
	if len(body) <= maxNoteBytes {
		return body
	}

	end := maxNoteBytes
	for end > 0 && !utf8.RuneStart(body[end]) {
		end--
	}

	return body[:end]
}

// releasePage answers raw where it is the page of a release of this
// repository on github.com over https, and an empty string where it is
// anything else.
func releasePage(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	if parsed.Scheme != "https" || parsed.Host != "github.com" || parsed.User != nil ||
		!strings.HasPrefix(parsed.Path, releasePagePrefix) {
		return ""
	}

	return parsed.String()
}

// Newer is isNewer for the callers outside this package: whether tag names a
// version after current, and whether the two could be compared at all.
func Newer(current string, tag string) (newer bool, comparable bool) {
	return isNewer(current, tag)
}

// isNewer compares two versions and says whether the second is after the first,
// and whether the question could be answered at all.
//
// Only three numbers separated by dots are read, with a leading v allowed on
// either side because the tag carries one and the version constant does not.
// Anything else is not compared: a tag with a suffix, a tag with four parts, a
// tag that is a word. Those answer false for both, which reads as "cannot tell"
// and never as "there is something newer".
//
// That asymmetry is the point. An answer of "newer" is what starts an install,
// and a version this does not understand is not grounds for replacing the
// binary of a running service.
func isNewer(current string, tag string) (newer bool, comparable bool) {
	running, ok := versionParts(current)
	if !ok {
		return false, false
	}

	released, ok := versionParts(tag)
	if !ok {
		return false, false
	}

	return compareParts(released, running) > 0, true
}

// compareParts answers 1 where a is the later version, -1 where b is, and 0
// where they are the same.
func compareParts(a [3]int, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return 1
			}

			return -1
		}
	}

	return 0
}

// versionParts reads "3.7.4" or "v3.7.4" as its three numbers.
func versionParts(value string) ([3]int, bool) {
	var parts [3]int

	trimmed := strings.TrimPrefix(strings.TrimSpace(value), "v")

	fields := strings.Split(trimmed, ".")
	if len(fields) != 3 {
		return parts, false
	}

	for i, field := range fields {
		// A field has to be digits and nothing else. Atoi takes a leading sign,
		// which would read "-1" as a number and make a version compare as
		// older than every other, so the sign is turned away here.
		if field == "" || strings.IndexFunc(field, func(r rune) bool { return r < '0' || r > '9' }) != -1 {
			return parts, false
		}

		number, err := strconv.Atoi(field)
		if err != nil {
			return parts, false
		}

		parts[i] = number
	}

	return parts, true
}

// RegisteredFor reports whether this platform has a service registration that
// starts the executable handed in.
//
// It is what decides whether an update may be installed from inside the running
// program. The install ends by restarting the service, and on a machine where
// no service is registered there is nothing to restart: an install started
// there would register one, which is a different thing from updating and not
// what a press on an update screen is asking for.
//
// A platform with no backend, and a registration that names some other
// executable, both answer false. Only a failure of the ask itself is an error,
// so that a machine which could not be asked is told apart from one that
// answered no.
func RegisteredFor(executable string) (bool, error) {
	backend, err := newService()
	if err != nil {
		// No backend for this platform. It is not a failure to report: this
		// build simply cannot register a service, so it certainly is not
		// running as one.
		return false, nil
	}

	current, err := backend.Current()
	if err != nil {
		if errors.Is(err, ErrNotInstalled) {
			return false, nil
		}

		return false, err
	}

	// The comparison is of the paths as they are. A registration that starts
	// some other file is not this process's registration, and installing over
	// it would move an installation that nobody asked to move.
	return current.ExecutablePath != "" && current.ExecutablePath == executable, nil
}
