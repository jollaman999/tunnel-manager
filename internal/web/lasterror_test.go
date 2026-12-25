package web

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// scriptDeclaration is the declaration of a script named name, as it is
// written: a function from the line it is declared on to the line that closes
// it, or a const that is written on a line of its own.
func scriptDeclaration(t *testing.T, script, name string) string {
	t.Helper()

	for _, opens := range []string{"\nfunction ", "\nasync function "} {
		at := strings.Index(script, opens+name+"(")
		if at < 0 {
			continue
		}

		body := script[at+1:]

		closes := strings.Index(body, "\n}\n")
		if closes < 0 {
			t.Fatalf("function %s of the script is not closed", name)
		}

		return body[:closes+2]
	}

	if at := strings.Index(script, "\nconst "+name+" = "); at >= 0 {
		body := script[at+1:]

		closes := strings.Index(body, ";\n")
		if closes < 0 {
			t.Fatalf("const %s of the script is not ended on its line", name)
		}

		return body[:closes+1]
	}

	t.Fatalf("the script declares no %s", name)

	return ""
}

// lastErrorCase is one failure of a connection as the server reports it, the
// page it is drawn on, and what the line under the row is to say of it: Want
// on the line and Tip under the pointer, "" for no tip at all.
type lastErrorCase struct {
	Name      string `json:"name"`
	English   string `json:"english"`
	Code      any    `json:"code"`
	Args      any    `json:"args"`
	OnEnglish bool   `json:"on_english"`
	Want      string `json:"-"`
	Tip       string `json:"-"`
}

// TestTheLastErrorIsSaidInTheLanguageOfThePage runs the line the screens draw
// under a connection that failed, with the catalogs given here in place of the
// ones in lang/ and a node of plain fields in place of an element, and holds
// what comes out against the sentence each should be and the tip it carries.
//
// A failure the server named is said from the catalog of the page, with its
// values written in and a value that is a code of its own said first. One the
// server did not name, or named with a code no catalog has heard of, is the
// English the server wrote, which is what the screen showed before there were
// codes and what it has to show against a server from before them.
//
// The tip is the English the server wrote, and it is there only where the line
// says something else. A value written into a sentence is written between
// isolates, which are drawn as nothing, so a sentence of the English catalog
// that reads as the server's own is the same line and carries no tip.
func TestTheLastErrorIsSaidInTheLanguageOfThePage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on the PATH, so the script cannot be run")
	}

	app := readStatic(t, "app.js")
	screens := readStatic(t, "screens.js")

	var source strings.Builder

	for _, name := range []string{"placeholderSpan", "placeholderSplit", "placeholderName",
		"isolateOpen", "isolateClose", "codeSuffix"} {
		source.WriteString(scriptDeclaration(t, app, name) + "\n")
	}

	for _, name := range []string{"t", "entry", "namedValues", "serverTextKey", "serverText"} {
		source.WriteString(scriptDeclaration(t, app, name) + "\n")
	}

	source.WriteString(scriptDeclaration(t, screens, "lastErrorText") + "\n")
	source.WriteString(scriptDeclaration(t, screens, "lastErrorNote") + "\n")
	source.WriteString(`function element(tag, text) {
  return { tagName: tag, textContent: String(text) };
}
`)

	const (
		opens  = "\u2068"
		closes = "\u2069"
	)

	english := map[string]any{
		"answer.tunnel.error.port_in_use.text":  "Port {port} is in use: {detail}",
		"answer.tunnel.error.only_english.text": "Only in English: {detail}",
		"answer.tunnel.scope.loopback.text":     "loopback",
	}

	korean := map[string]any{
		"answer.tunnel.error.port_in_use.text":   "포트 {port} 는 이미 쓰이고 있습니다: {detail}",
		"answer.tunnel.error.bind_refused.text":  "{scope} 에 열지 못했습니다",
		"answer.tunnel.scope.loopback.text":      "루프백",
		"answer.tunnel.error.no_values.text":     "연결이 끊겼습니다",
		"answer.tunnel.error.not_a_string.text":  map[string]any{"one": "x"},
		"answer.tunnel.error.names_a_scope.text": "{scope} 범위의 {port} 포트가 거부됐습니다",
	}

	cases := []lastErrorCase{
		{
			Name:    "a named failure is said in the language of the page with its values",
			English: "port 8080 is in use: listen tcp 127.0.0.1:8080: bind: address already in use",
			Code:    "tunnel.error.port_in_use",
			Args:    map[string]any{"port": "8080", "detail": "listen tcp 127.0.0.1:8080: bind: address already in use"},
			Want:    "포트 " + opens + "8080" + closes + " 는 이미 쓰이고 있습니다: " + opens + "listen tcp 127.0.0.1:8080: bind: address already in use" + closes,
			Tip:     "port 8080 is in use: listen tcp 127.0.0.1:8080: bind: address already in use",
		},
		{
			Name:    "a value named by a code of its own is said first",
			English: "could not open on loopback",
			Code:    "tunnel.error.bind_refused",
			Args:    map[string]any{"scope": "loopback", "scope_code": "tunnel.scope.loopback"},
			Want:    opens + "루프백" + closes + " 에 열지 못했습니다",
			Tip:     "could not open on loopback",
		},
		{
			Name:    "a value whose code no catalog knows stays in English",
			English: "port 22 on wildcard was refused",
			Code:    "tunnel.error.names_a_scope",
			Args:    map[string]any{"scope": "wildcard", "scope_code": "tunnel.scope.wildcard", "port": "22"},
			Want:    opens + "wildcard" + closes + " 범위의 " + opens + "22" + closes + " 포트가 거부됐습니다",
			Tip:     "port 22 on wildcard was refused",
		},
		{
			Name:    "a failure the page language lacks is said from the English catalog",
			English: "only in english: x",
			Code:    "tunnel.error.only_english",
			Args:    map[string]any{"detail": "x"},
			Want:    "Only in English: " + opens + "x" + closes,
			Tip:     "only in english: x",
		},
		{
			Name:    "a named failure with no values is the sentence of the catalog",
			English: "the connection dropped",
			Code:    "tunnel.error.no_values",
			Args:    nil,
			Want:    "연결이 끊겼습니다",
			Tip:     "the connection dropped",
		},
		{
			Name:    "values that are not an object are read as none",
			English: "the connection dropped",
			Code:    "tunnel.error.no_values",
			Args:    "detail",
			Want:    "연결이 끊겼습니다",
			Tip:     "the connection dropped",
		},
		{
			Name:    "an empty code is the English the server wrote",
			English: "ssh: handshake failed: EOF",
			Code:    "",
			Args:    map[string]any{"detail": "EOF"},
			Want:    "ssh: handshake failed: EOF",
		},
		{
			Name:    "no code at all, from a server before the codes, is the English",
			English: "ssh: handshake failed: EOF",
			Code:    nil,
			Args:    nil,
			Want:    "ssh: handshake failed: EOF",
		},
		{
			Name:    "a code no catalog has heard of is the English",
			English: "something newer went wrong",
			Code:    "tunnel.error.from_a_newer_server",
			Args:    map[string]any{"detail": "x"},
			Want:    "something newer went wrong",
		},
		{
			Name:    "a catalog entry that is not a string is the English",
			English: "not a string",
			Code:    "tunnel.error.not_a_string",
			Args:    nil,
			Want:    "not a string",
		},
		{
			Name:      "on the English page a sentence that reads as the server's own carries no tip",
			English:   "Port 8080 is in use: listen tcp 127.0.0.1:8080: bind: address already in use",
			Code:      "tunnel.error.port_in_use",
			Args:      map[string]any{"port": "8080", "detail": "listen tcp 127.0.0.1:8080: bind: address already in use"},
			OnEnglish: true,
			Want:      "Port " + opens + "8080" + closes + " is in use: " + opens + "listen tcp 127.0.0.1:8080: bind: address already in use" + closes,
		},
		{
			Name:      "on the English page a sentence worded apart from the server's carries the server's",
			English:   "only in english: x",
			Code:      "tunnel.error.only_english",
			Args:      map[string]any{"detail": "x"},
			OnEnglish: true,
			Want:      "Only in English: " + opens + "x" + closes,
			Tip:       "only in english: x",
		},
		{
			Name:      "on the English page a failure with no code carries no tip",
			English:   "ssh: handshake failed: EOF",
			Code:      "",
			OnEnglish: true,
			Want:      "ssh: handshake failed: EOF",
		},
	}

	encoded := func(of any) string {
		body, err := json.Marshal(of)
		if err != nil {
			t.Fatalf("failed to encode %v: %v", of, err)
		}

		return string(body)
	}

	source.WriteString("const korean = " + encoded(korean) + ";\n")
	source.WriteString("let texts = null;\n")
	source.WriteString("let baseTexts = " + encoded(english) + ";\n")
	source.WriteString("const cases = " + encoded(cases) + ";\n")
	source.WriteString(`process.stdout.write(JSON.stringify(cases.map(function (one) {
  texts = one.on_english ? baseTexts : korean;
  const note = lastErrorNote(one.english, one.code === null ? undefined : one.code, one.args);
  return {
    said: note === null ? null : note.textContent,
    tip: note === null || note.title === undefined ? "" : note.title
  };
})));
`)

	file := filepath.Join(t.TempDir(), "lasterror.js")
	if err := os.WriteFile(file, []byte(source.String()), 0o600); err != nil {
		t.Fatalf("failed to write the script: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	out, err := exec.CommandContext(ctx, node, file).Output()
	if err != nil {
		stderr := ""
		if exit, ok := err.(*exec.ExitError); ok {
			stderr = string(exit.Stderr)
		}

		t.Fatalf("node failed on the script: %v\n%s", err, stderr)
	}

	var said []struct {
		Said *string `json:"said"`
		Tip  string  `json:"tip"`
	}
	if err := json.Unmarshal(out, &said); err != nil {
		t.Fatalf("node said %q, which is not a list of lines: %v", out, err)
	}

	if len(said) != len(cases) {
		t.Fatalf("node said %d sentences for %d failures", len(said), len(cases))
	}

	for i, one := range cases {
		if said[i].Said == nil {
			t.Errorf("%s: drew no line, want %q", one.Name, one.Want)

			continue
		}

		if *said[i].Said != one.Want {
			t.Errorf("%s: said %q, want %q", one.Name, *said[i].Said, one.Want)
		}

		if said[i].Tip != one.Tip {
			t.Errorf("%s: tip %q, want %q", one.Name, said[i].Tip, one.Tip)
		}
	}
}

// TestEveryLastErrorIsDrawnThroughOneNote keeps every place that draws the
// last error of a connection on the one function that says it in the language
// of the page. A place that read the field and drew it itself would draw the
// English on every screen, which is what the codes are there to end, and a
// place that handed the note the sentence of one field and the code of another
// would say the failure of something else.
func TestEveryLastErrorIsDrawnThroughOneNote(t *testing.T) {
	script := readStatic(t, "screens.js")

	const call = "lastErrorNote("

	args := regexp.MustCompile(
		`^(\w+)\.((?:socks_)?last_error), (\w+)\.((?:socks_)?last_error)_code, (\w+)\.((?:socks_)?last_error)_args$`)

	inside := 0
	calls := 0

	for from := 0; ; {
		next := strings.Index(script[from:], call)
		if next < 0 {
			break
		}

		at := from + next
		start := at + len(call)
		depth := 1
		end := start

		for ; end < len(script) && depth > 0; end++ {
			switch script[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
		}

		from = end

		if strings.HasSuffix(script[:at], "function ") {
			continue
		}

		calls++
		handed := script[start : end-1]
		inside += strings.Count(handed, "last_error")

		named := args.FindStringSubmatch(handed)
		if named == nil || named[1] != named[3] || named[3] != named[5] ||
			named[2] != named[4] || named[4] != named[6] {
			line := strings.Count(script[:at], "\n") + 1
			t.Errorf("screens.js:%d hands lastErrorNote %q, not the sentence, the code and the values "+
				"of one failure of one row", line, handed)
		}
	}

	// The status screen, the SOCKS5 proxy of a Host and the local forwards of
	// a Host.
	if calls < 3 {
		t.Fatalf("found %d places that draw the last error through lastErrorNote, want at least 3", calls)
	}

	if all := strings.Count(script, "last_error"); all != inside {
		t.Fatalf("screens.js names last_error %d times and %d of them are handed to lastErrorNote, "+
			"so a place draws it on its own", all, inside)
	}
}
