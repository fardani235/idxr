package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
)

// sgr matches the only escape sequences the interface is allowed to emit:
// colour and style.
var sgr = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// assertNoTerminalControl fails when the drawn screen contains anything that
// could drive the terminal besides colour sequences.
func assertNoTerminalControl(t *testing.T, where, raw string) {
	t.Helper()
	rest := sgr.ReplaceAllString(raw, "")
	for i, r := range rest {
		if r == '\n' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			from := max(0, i-30)
			t.Fatalf("%s: control character %U reached the screen near %q", where, r, rest[from:min(len(rest), i+30)])
		}
		if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			t.Fatalf("%s: bidirectional control %U reached the screen", where, r)
		}
	}
}

// hostile is text that tries to take over the terminal: clear the screen,
// set the title, write the clipboard, hide text, reorder text.
const hostile = "\x1b[2J\x1b[H\x1b]0;owned\x07\x1b]52;c;cm0gLXJmIH4=\x07\x1b[8mhidden\x1b[0m\u009b31m\r\x08\x08" +
	"\u202egnp.exe\u202c \x1bP+q544e\x1b\\ \x1b]8;;http://evil.example/\x07click\x1b]8;;\x07"

// Text from notes, file names, and the model is untrusted. None of it may
// reach the terminal as control sequences: not in the transcript, the rail,
// the status line, or the source view.
func TestTerminalControlNeverReachesTheScreen(t *testing.T) {
	needPdftotext(t)
	w, srv := localWorld(t)
	// A note whose text is hostile.
	w.write("evil.md", "# Wombat"+hostile+"\n\nThe wombat note carries control sequences "+hostile+" in its body text.\n\n```sh\n"+hostile+"\n```\n")
	// A file whose name is hostile.
	evilName := "wombat\x1b[31m\x1b]0;x\x07name.md"
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(filepath.Join(w.notes, evilName), []byte("# Named\n\nThe wombat file has a name with control sequences in it.\n"), 0o644); err != nil {
			t.Skipf("the file system refuses the name: %v", err)
		}
	}
	// A model whose answer is hostile, with a link and an image for good
	// measure.
	srv.Answer = func([]llmtest.ChatMessage) []string {
		return []string{"Wombats ", hostile, " [1] and [2]. ", "[a link](http://x.example/\x1b]0;t\x07) ", "![img](/etc/hostname) ", "\n\n```go\n" + hostile + "\n```\n"}
	}

	h := w.start(100, 40)
	h.untilChat()
	assertNoTerminalControl(t, "chat after indexing", h.raw())

	// While streaming (plain text) and after rendering.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 2 })
	h.typeText("wombat " + "\x1b[2J")
	h.keys("enter")
	h.until("streamed tokens", func() bool { return h.app.current != nil && strings.Contains(h.app.current.raw, "hidden") })
	assertNoTerminalControl(t, "chat while streaming", h.raw())
	h.keys("esc")
	assertNoTerminalControl(t, "chat after cancel", h.raw())

	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 0 })
	ex := h.ask("wombat")
	raw := h.raw()
	assertNoTerminalControl(t, "chat after the answer", raw)
	if strings.Contains(raw, "\x1b]") {
		t.Fatal("an operating system command sequence reached the screen")
	}
	// The visible text survives; only the control part is gone.
	if !strings.Contains(h.screen(), "click") || !strings.Contains(h.screen(), "http://x.example/") {
		t.Fatalf("visible text was lost:\n%s", h.screen())
	}
	// The image was not read from disk: the answer shows its address, not
	// the content of the file.
	if host, err := os.ReadFile("/etc/hostname"); err == nil && len(strings.TrimSpace(string(host))) > 3 &&
		strings.Contains(h.screen(), strings.TrimSpace(string(host))) {
		t.Fatal("a local file named in an answer was read and shown")
	}

	// The rail with the hostile file name, with the cursor on each entry.
	h.keys("tab")
	for i := range ex.cited {
		assertNoTerminalControl(t, "rail", h.raw())
		// Source view of each citation.
		h.keys("enter")
		h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
		assertNoTerminalControl(t, "source view of "+ex.hits[ex.cited[i]-1].Path, h.raw())
		h.keys("pgdown")
		assertNoTerminalControl(t, "source view scrolled", h.raw())
		h.keys("esc", "j")
	}
	seen := false
	for _, n := range ex.cited {
		if strings.Contains(ex.hits[n-1].Path, "name.md") {
			seen = true
		}
	}
	if runtime.GOOS != "windows" && !seen {
		t.Fatalf("the hostile file name was not among the citations: %v", hitSummary(ex))
	}

	// The stale view shows stored text and current text; both are cleaned.
	w.write("evil.md", "changed "+hostile+"\n")
	for i := 0; i < len(ex.cited); i++ {
		h.keys("k")
	}
	for range ex.cited {
		h.keys("enter")
		h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
		assertNoTerminalControl(t, "stale source view", h.raw())
		h.keys("c")
		assertNoTerminalControl(t, "current text view", h.raw())
		h.keys("esc", "j")
	}

	// The prompt carried the passage to the model verbatim, which is fine:
	// it is the screen that must be protected.
	if n := srv.Count("/api/chat"); n == 0 {
		t.Fatal("the model was never called")
	}
}

// A hostile error body from a backend is shown as one clean line.
func TestBackendErrorTextIsCleaned(t *testing.T) {
	needPdftotext(t)
	w, srv := localWorld(t)
	h := w.start(100, 30)
	h.untilChat()
	srv.Set(func(s *llmtest.Server) { s.Models = nil })
	srv.Answer = func([]llmtest.ChatMessage) []string { return nil } // an empty answer
	ex := h.ask("pricing")
	if ex.body != bodyPassages || !strings.Contains(h.screen(), "The chat model returned no text.") {
		t.Fatalf("empty answer:\n%s", h.screen())
	}
	assertNoTerminalControl(t, "empty answer", h.raw())
}

// The hostile setup: a folder path and model names with control sequences.
func TestSetupScreenCleansDetectedNames(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("evil\x1b[2J\x1b]0;x\x07model", 5), llmtest.EmbedModel("emb\x1b[31m"))
	defer srv.Close()
	w.useServer(srv)
	w.env.FolderArg = w.notes + "\x1b[2J"
	h := w.start(100, 40)
	h.untilScreen("answers")
	assertNoTerminalControl(t, "setup", h.raw())
	h.keys("down", "right", "down", "right")
	h.settle()
	assertNoTerminalControl(t, "setup with local choices", h.raw())
}

// Notes built by the tool can quote names that came from outside: a backend
// error, a model name. They are cleaned where they are drawn.
func TestNotesAreCleanedWhenDrawn(t *testing.T) {
	a := New(Env{})
	a.screen, a.w, a.h = scrChat, 80, 24
	a.tr.items = append(a.tr.items,
		&exchange{notice: true, notes: []note{{noteWarn, "  indented \x1b]0;title\x07 note \x1b[2J"}, {noteInfo, "plain\rnote"}}},
		&exchange{question: "q\x1b[2J", state: stDone, body: bodyNothing, notes: []note{{noteWarn, "failed: \x1b]52;c;AAAA\x07 \u009b31m"}}},
	)
	assertNoTerminalControl(t, "notes", a.View().Content)
	if !strings.Contains(stripANSI(a.View().Content), "indented") {
		t.Fatal("the note text is gone")
	}
	if got := pullCommand("nomic\x1b[2J-embed"); strings.ContainsRune(got, 0x1b) {
		t.Fatalf("install command %q", got)
	}
}

// A short answer must not be able to exhaust memory or freeze the interface.
// Nested block quotes and lists make the Markdown renderer's cost explode,
// so an answer nested past the limit is shown as plain text instead.
func TestDeeplyNestedAnswerIsNotRendered(t *testing.T) {
	md := &markdown{dark: true}
	cases := map[string]string{
		"100 block quotes":      strings.Repeat(">", 100) + " x",
		"20000 block quotes":    strings.Repeat("> ", 20000) + "x",
		"300 nested lists":      nestedList(300),
		"list markers one line": strings.Repeat("- ", 400) + "x",
		"mixed":                 strings.Repeat("> - ", 60) + "x",
		"many emphasis":         strings.Repeat("*", 5000) + "x" + strings.Repeat("*", 5000),
		"nested links":          strings.Repeat("[", 3000) + "x" + strings.Repeat("](u)", 3000),
		"huge":                  strings.Repeat("word ", 60000),
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			lines := md.render(text, 78)
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("rendering took %s", d)
			}
			if len(lines) == 0 {
				t.Fatal("nothing was shown")
			}
			checkWidth(t, strings.Join(lines, "\n"), 78)
			// The text is still there, as plain text.
			if !strings.Contains(strings.Join(lines, ""), "x") && name != "huge" {
				t.Fatal("the answer text is gone")
			}
		})
	}
	// Ordinary nesting is still rendered.
	lines := md.render("> quoted\n>\n> - item\n>   - sub item with `code`\n\n1. one\n   - two\n", 78)
	plainText := plain(strings.Join(lines, "\n"))
	if strings.Contains(plainText, "> quoted") || !strings.Contains(plainText, "• item") {
		t.Fatalf("ordinary nesting was not rendered:\n%s", plainText)
	}
	if renderable(strings.Repeat(">", maxContainerDepth+1)+" x") || !renderable(strings.Repeat(">", maxContainerDepth)+" x") {
		t.Fatal("the nesting limit is not where it is documented")
	}
	// The cheap scan lets ordinary text through and stops the extreme cases
	// before they reach the parser. Indentation inside fenced code is not
	// nesting.
	for text, want := range map[string]bool{
		"plain prose\n\n- a\n  - b\n    - c\n": true,
		"> > > quoted":                         true,
		"1. one\n   2) two\n":                  true,
		"```py\n" + strings.Repeat(" ", 60) + "deeply_indented()\n```\n": true,
		strings.Repeat("> ", 13) + "x":                                   false,
		strings.Repeat("- ", 13) + "x":                                   false,
		strings.Repeat(" ", 40) + "- x":                                  false,
		strings.Repeat("1. ", 13) + "x":                                  false,
		strings.Repeat("\t", 7) + "- x":                                  false,
	} {
		if got := shallow(text); got != want {
			t.Errorf("shallow(%q) = %v, want %v", text, got, want)
		}
	}
}

func nestedList(depth int) string {
	var b strings.Builder
	for i := 0; i < depth; i++ {
		b.WriteString(strings.Repeat("  ", i) + "- x\n")
	}
	return b.String()
}

// The Markdown renderer decodes character references, so "&#27;" becomes an
// escape byte after the input was cleaned. The output is cleaned as well.
func TestCharacterReferencesCannotSmuggleControl(t *testing.T) {
	needPdftotext(t)
	smuggled := "Title &#27;]0;owned&#7; clipboard &#27;]52;c;cm0gLXJm&#7; device &#27;P+q544e&#27;\\ " +
		"clear &#x1b;[2J&#x1B;[H csi &#155;31m bidi &#x202e;txt.exe&#x202c; iso &#x2066;x&#x2069; " +
		"cr &#13; bs &#8; nul &#0; named &NewLine; &Tab; link [a](http://x.example/&#27;]0;t&#7;) " +
		"code `&#27;[2J` and\n\n```\n&#27;[2J\n```\n\n| a |\n|---|\n| &#27;[2J |\n"
	w, _ := localWorld(t, "See [1]. ", smuggled)
	h := w.start(100, 40)
	h.untilChat()
	ex := h.ask("pricing")
	if ex.body != bodyProse {
		t.Fatalf("body %v", ex.body)
	}
	assertNoTerminalControl(t, "rendered answer", h.raw())
	// The renderer really did decode them: the visible marker for a removed
	// escape is on screen.
	if !strings.Contains(h.screen(), "␛") {
		t.Fatalf("the test did not exercise decoding:\n%s", h.screen())
	}

	// Directly: every line the renderer returns is text and colour only.
	md := &markdown{dark: true}
	for _, line := range md.render(smuggled, 80) {
		assertNoTerminalControl(t, "renderer output", line)
	}
}

// Whatever a screen is built from, the final frame holds text and colour
// sequences only.
func TestFinalFrameIsAlwaysCleaned(t *testing.T) {
	a := New(Env{})
	a.w, a.h = 80, 24
	a.fail("fatal \x1b]0;t\x07 \x1bP+q\x1b\\ message \u202e")
	assertNoTerminalControl(t, "fatal screen", a.View().Content)
	a.screen, a.rootPath = scrIndexing, "/tmp/\x1b[2Jevil\x1b]52;c;QQ==\x07"
	a.idxProgress.Path = "note\x1b[31m\r.md"
	assertNoTerminalControl(t, "indexing screen", a.View().Content)
}

// Whatever an answer contains, rendering it returns promptly and yields
// lines of text and colour only, none wider than the terminal.
func FuzzRenderIsSafe(f *testing.F) {
	for _, seed := range []string{
		"plain [1]", "> > > q", "&#27;[2J &#x202e; &NewLine;", "```go\nx := 1\n```", "| a | b |\n|---|---|\n| 1 | 2 |",
		"[l](http://x/\x1b]0;t\x07)", "![i](/etc/passwd)", "<script>alert(1)</script>", strings.Repeat("- ", 30) + "x",
		"\x1b]52;c;QQ==\x07", "* a\n  * b\n    * c\n      * d\n        * e\n          * f\n            * g\n", "# h\n===\n---\n",
	} {
		f.Add(seed, 60)
	}
	md := &markdown{dark: true}
	f.Fuzz(func(t *testing.T, text string, w int) {
		if w < 8 || w > 200 || len(text) > 4096 {
			return
		}
		start := time.Now()
		lines := md.render(text, w)
		if d := time.Since(start); d > renderTimeout+2*time.Second {
			t.Fatalf("rendering took %s", d)
		}
		for _, line := range lines {
			assertNoTerminalControl(t, "rendered line", line)
			if width(line) > w {
				t.Fatalf("a line is %d columns wide, limit %d: %q", width(line), w, line)
			}
		}
	})
}
