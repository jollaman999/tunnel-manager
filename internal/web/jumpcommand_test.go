package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestTheJumpCommandIsCopiedOnlyWhereAShellReadsItAsWritten holds which routes
// the jump route panel puts a copy button beside. The user name of a Host is
// whatever the one who registered it wrote, an API token among them, and the
// command is pasted into the terminal of whoever reads the screen.
func TestTheJumpCommandIsCopiedOnlyWhereAShellReadsItAsWritten(t *testing.T) {
	script := readStatic(t, "screens.js")

	cases := map[string]bool{
		"root":               true,
		"deploy_1.x-y":       true,
		"user@example.com":   true,
		`DOMAIN\user`:        true,
		"사용자":                true,
		"":                   true,
		"u; echo X #":        false,
		"$(echo X)":          false,
		"`echo X`":           false,
		"a b":                false,
		"a\necho X":          false,
		"-oProxyCommand=X":   false,
		"a,b":                false,
		"a'b":                false,
		"a|b":                false,
		"root\u202e":         false,
		"a&b":                false,
		"trailing newline\n": false,
	}

	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}

	list, err := json.Marshal(names)
	if err != nil {
		t.Fatalf("failed to write the names: %v", err)
	}

	source := strings.Join([]string{
		scriptDeclaration(t, script, "jumpCommandPlain"),
		"const names = " + string(list) + ";",
		`const plain = { address: "192.0.2.1", port: 22, user: "root" };`,
		`console.log(JSON.stringify(names.map(function (user) {
  const host = { address: "192.0.2.2", port: 22, user: user };

  return [jumpCommandPlain(host, [plain]), jumpCommandPlain(plain, [plain, host])];
})));`,
	}, "\n")

	var got [][2]bool
	runScript(t, source, &got)

	for i, name := range names {
		if got[i][0] != cases[name] || got[i][1] != cases[name] {
			t.Errorf("a route with the user %q as its target and on its way is copied %v, want %v for both",
				name, got[i], cases[name])
		}
	}

	if !strings.Contains(script, "jumpCommandPlain(target, hops) ? copyButton(command, ") {
		t.Error("the copy button of the jump route panel is not held to jumpCommandPlain")
	}
}
