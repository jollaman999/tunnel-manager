package web

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestReleaseNotesAreDrawnFromTheirMarkdown runs the function that lays out
// the notes of a release on the Update tab, with a document of plain fields in
// place of the page's, and holds what it makes, written out as HTML, against
// what each piece of Markdown should be drawn as.
//
// A list indented under an item is a list inside it, a fenced block is code
// kept as it is written, a table is a table, and an http or https address is a
// link, bare, between < and > or written [text](address). An address of any
// other kind, or one with a name in it, stays text, and so does anything in the
// notes that reads as HTML: every piece of text is a text node, which is written
// out here with its < and & escaped, so markup that got through would show as a
// tag.
func TestReleaseNotesAreDrawnFromTheirMarkdown(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on the PATH, so the script cannot be run")
	}

	app := readStatic(t, "app.js")
	screens := readStatic(t, "screens.js")

	var source strings.Builder

	source.WriteString(scriptDeclaration(t, app, "element") + "\n")

	for _, name := range []string{"noteLinkURL", "releaseNoteNodes", "noteWidth", "noteCode", "noteUnindent",
		"noteTableRule", "noteTable", "noteCells", "markInline", "noteLinkTarget", "noteBareEnd", "noteLink"} {
		source.WriteString(scriptDeclaration(t, screens, name) + "\n")
	}

	const link = ` target="_blank" rel="noopener noreferrer"`

	cases := []struct {
		Name string `json:"name"`
		Body string `json:"body"`
		Want string `json:"-"`
	}{
		{
			Name: "heading, bold, an item wrapped by hand and a paragraph",
			Body: "## Fixed\n- **a**\n  wrapped\n\npara\nline",
			Want: "<h3>Fixed</h3><ul><li><strong>a</strong> wrapped</li></ul><p>para line</p>",
		},
		{
			Name: "items indented under an item",
			Body: "- Alerts\n  - one\n  - two\n- Other",
			Want: "<ul><li>Alerts<ul><li>one</li><li>two</li></ul></li><li>Other</li></ul>",
		},
		{
			Name: "three levels and back to the first",
			Body: "- a\n  - b\n    - c\n- d",
			Want: "<ul><li>a<ul><li>b<ul><li>c</li></ul></li></ul></li><li>d</li></ul>",
		},
		{
			Name: "a fenced block",
			Body: "Run:\n\n```bash\ncurl -fsSL https://github.com/a/b | sh\n  <b>**x**</b>\n```\nAfter",
			Want: "<p>Run:</p><pre><code>curl -fsSL https://github.com/a/b | sh\n  &lt;b&gt;**x**&lt;/b&gt;</code></pre><p>After</p>",
		},
		{
			Name: "a fence of tildes that is not closed",
			Body: "~~~\na\n\nb",
			Want: "<pre><code>a\n\nb</code></pre>",
		},
		{
			Name: "a fence indented under an item",
			Body: "- Install:\n  ```sh\n  make\n    indented\n  ```\n- Next",
			Want: "<ul><li>Install:<pre><code>make\n  indented</code></pre></li><li>Next</li></ul>",
		},
		{
			Name: "a fence and a line after it inside an item",
			Body: "- a\n  ```\n  code\n  ```\n  still a\n- b",
			Want: "<ul><li>a<pre><code>code</code></pre><p>still a</p></li><li>b</li></ul>",
		},
		{
			Name: "a fence indented with a tab",
			Body: "\t```\n\tcode\n\t\tdeeper\n\t```",
			Want: "<pre><code>code\n\tdeeper</code></pre>",
		},
		{
			Name: "an item indented less than the text of the one over it",
			Body: "- a\n - b\n- c",
			Want: "<ul><li>a</li><li>b</li><li>c</li></ul>",
		},
		{
			Name: "a first item indented",
			Body: "  - a\n- b",
			Want: "<ul><li>a</li><li>b</li></ul>",
		},
		{
			Name: "blank lines between the items of a list",
			Body: "- a\n  - b\n\n  - c\n\n- d\n\n  more of d\n\nafter",
			Want: "<ul><li>a<ul><li>b</li><li>c</li></ul></li><li>d<p>more of d</p></li></ul><p>after</p>",
		},
		{
			Name: "a table",
			Body: "| a | **b** |\n|---|:-:|\n| 1 | `x\\|y` |\n| 2 |\n| 3 | 4 | 5 |\nafter",
			Want: "<table><thead><tr><th>a</th><th><strong>b</strong></th></tr></thead><tbody>" +
				"<tr><td>1</td><td><code>x|y</code></td></tr><tr><td>2</td><td></td></tr>" +
				"<tr><td>3</td><td>4</td></tr></tbody></table><p>after</p>",
		},
		{
			Name: "a line of | with no rule under it",
			Body: "| a | b |\nnext",
			Want: "<p>| a | b | next</p>",
		},
		{
			Name: "bare addresses",
			Body: "See https://github.com/a/b/issues/1. Or http://example.com/x, (https://example.org/p)",
			Want: `<p>See <a href="https://github.com/a/b/issues/1"` + link + `>https://github.com/a/b/issues/1</a>. ` +
				`Or <a href="http://example.com/x"` + link + `>http://example.com/x</a>, ` +
				`(<a href="https://example.org/p"` + link + `>https://example.org/p</a>)</p>`,
		},
		{
			Name: "a bare address with ( ) of its own",
			Body: "https://example.org/a_(b)",
			Want: `<p><a href="https://example.org/a_(b)"` + link + `>https://example.org/a_(b)</a></p>`,
		},
		{
			Name: "links written [text](address)",
			Body: "- [#12](https://github.com/a/b/issues/12) and [**bold** text](http://example.com/)",
			Want: `<ul><li><a href="https://github.com/a/b/issues/12"` + link + `>#12</a> and ` +
				`<a href="http://example.com/"` + link + `><strong>bold</strong> text</a></li></ul>`,
		},
		{
			Name: "an address between < and >",
			Body: "<https://example.com/x> and <b>",
			Want: `<p><a href="https://example.com/x"` + link + `>https://example.com/x</a> and &lt;b&gt;</p>`,
		},
		{
			Name: "a bare address with code written right after it",
			Body: "see https://example.com/a`b` c",
			Want: `<p>see <a href="https://example.com/a"` + link + `>https://example.com/a</a><code>b</code> c</p>`,
		},
		{
			Name: "a link whose address has ( ) of its own",
			Body: "[wiki](https://en.wikipedia.org/wiki/Foo_(bar)) after",
			Want: `<p><a href="https://en.wikipedia.org/wiki/Foo_(bar)"` + link + `>wiki</a> after</p>`,
		},
		{
			Name: "the other ways a link's address and title are written",
			Body: "[y](https://example.com/ \"a (b)\") [z](<https://example.com/a b>) [w](https://example.com/ 'q') " +
				"[v](https://example.com/ (r))",
			Want: `<p><a href="https://example.com/"` + link + `>y</a> <a href="https://example.com/a%20b"` + link +
				`>z</a> <a href="https://example.com/"` + link + `>w</a> <a href="https://example.com/"` + link +
				`>v</a></p>`,
		},
		{
			Name: "addresses that are not made links",
			Body: "[x](javascript:alert(1)) javascript:alert(1) https://github.com@evil.example/ ftp://h/x " +
				"xhttps://github.com/a",
			Want: "<p>[x](javascript:alert(1)) javascript:alert(1) https://github.com@evil.example/ ftp://h/x " +
				"xhttps://github.com/a</p>",
		},
		{
			Name: "a link with a title",
			Body: "[y](https://example.com/ \"title\") [z](https://example.com/ two words)",
			Want: `<p><a href="https://example.com/"` + link + `>y</a> [z](<a href="https://example.com/"` + link +
				`>https://example.com/</a> two words)</p>`,
		},
		{
			Name: "an address inside code",
			Body: "`https://github.com/x`",
			Want: "<p><code>https://github.com/x</code></p>",
		},
		{
			Name: "markup is text",
			Body: "<script>alert(1)</script> <img src=x onerror=alert(1)> &amp;",
			Want: "<p>&lt;script&gt;alert(1)&lt;/script&gt; &lt;img src=x onerror=alert(1)&gt; &amp;amp;</p>",
		},
	}

	encoded, err := json.Marshal(cases)
	if err != nil {
		t.Fatalf("failed to encode the cases: %v", err)
	}

	source.WriteString(`function made(tag) {
  return {
    tagName: tag,
    children: [],
    appendChild: function (child) {
      this.children.push(child);
      return child;
    },
    set textContent(text) {
      this.children = [{ text: String(text) }];
    }
  };
}

const document = {
  createElement: made,
  createTextNode: function (text) {
    return { text: String(text) };
  }
};

function html(node) {
  if (node.text !== undefined) {
    return node.text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  let attributes = "";
  for (const name of ["href", "target", "rel"]) {
    if (node[name] !== undefined) {
      attributes += " " + name + '="' + node[name] + '"';
    }
  }

  return "<" + node.tagName + attributes + ">" + node.children.map(html).join("") + "</" + node.tagName + ">";
}
`)
	source.WriteString("const cases = " + string(encoded) + ";\n")
	source.WriteString(`process.stdout.write(JSON.stringify(cases.map(function (one) {
  return releaseNoteNodes(one.body).map(html).join("");
})));
`)

	file := filepath.Join(t.TempDir(), "releasenotes.js")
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

	var drawn []string
	if err := json.Unmarshal(out, &drawn); err != nil {
		t.Fatalf("node said %q, which is not a list of pages: %v", out, err)
	}

	if len(drawn) != len(cases) {
		t.Fatalf("node drew %d notes for %d cases", len(drawn), len(cases))
	}

	for i, one := range cases {
		if drawn[i] != one.Want {
			t.Errorf("%s: drew\n%s\nwant\n%s", one.Name, drawn[i], one.Want)
		}
	}
}
