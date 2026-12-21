package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/ask"
	"idxr/internal/conversation"
	"idxr/internal/export"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/search"
)

var fixedClock = time.Date(2026, 12, 8, 9, 5, 7, 0, time.Local)

// noClipboard makes PATH a directory with no clipboard command in it, so the
// test does not depend on what this machine has installed.
func noClipboard(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	return dir
}

// fakeClipboard installs a clipboard command that keeps its standard input
// in a file and then runs body.
func fakeClipboard(t *testing.T, body string) (got func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake command is a shell script")
	}
	dir := noClipboard(t)
	file := filepath.Join(t.TempDir(), "clipboard")
	script := "#!/bin/sh\n/bin/cat > '" + file + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "wl-copy"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() string {
		data, _ := os.ReadFile(file)
		return string(data)
	}
}

// answered is a chat with one written answer about pricing, the clock
// fixed, and the transcript focused on it.
func answered(t *testing.T, width int) (*world, *harness, *exchange) {
	t.Helper()
	w, _ := localWorld(t, "Usage tiers with a floor [1].\n\n", "```sh\nidxr ask floor\n```\n")
	h := w.start(width, 30)
	h.untilChat()
	h.app.now = func() time.Time { return fixedClock }
	ex := h.ask("what did we decide about pricing")
	if ex.body != bodyProse || !reflect.DeepEqual(ex.cited, []int{1}) || ex.hits[0].Path != "pricing.md" {
		t.Fatalf("exchange: body %v cited %v hits %v", ex.body, ex.cited, hitSummary(ex))
	}
	h.keys("tab")
	if h.app.focus != focusTranscript {
		t.Fatal("the transcript is not focused")
	}
	return w, h, ex
}

func (h *harness) openSourceView() {
	h.t.Helper()
	h.keys("enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
}

func (h *harness) untilFlash() string {
	h.t.Helper()
	h.until("a flash", func() bool { return h.app.flash != "" })
	return h.app.flash
}

// lastLines are the last n lines of the screen.
func (h *harness) lastLines(n int) []string {
	lines := strings.Split(h.screen(), "\n")
	return lines[len(lines)-n:]
}

// The session store is left out: every finished answer is saved there, and
// these tests are about what a copy or an export writes. The store has its
// own tests.
func files(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(d.Name(), conversation.FileName) {
			rel, _ := filepath.Rel(dir, path)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// --- the editor ---

func TestEditorArgs(t *testing.T) {
	env := func(editor, visual string) func(string) string {
		return func(k string) string {
			return map[string]string{"EDITOR": editor, "VISUAL": visual}[k]
		}
	}
	const path = "/home/me/My Notes/a b.md"
	for _, c := range []struct {
		name   string
		getenv func(string) string
		line   int
		want   []string
	}{
		{"editor", env("vi", "code"), 14, []string{"vi", "+14", path}},
		{"visual when editor is empty", env("", "nano"), 3, []string{"nano", "+3", path}},
		{"visual when editor is blank", env("  \t", "nano"), 3, []string{"nano", "+3", path}},
		{"arguments are kept", env("vim -u NONE", ""), 7, []string{"vim", "-u", "NONE", "+7", path}},
		{"a line below one is the first line", env("vi", ""), 0, []string{"vi", "+1", path}},
		{"neither is set", env("", ""), 1, nil},
		{"no environment", nil, 1, nil},
		// The stated limitation: a quoted value is split at its spaces, with
		// the quotes left in. It is not given to a shell, so nothing in it
		// runs.
		{"a quoted value is not unquoted", env(`"/opt/My Editor/edit" --wait`, ""), 2,
			[]string{`"/opt/My`, `Editor/edit"`, "--wait", "+2", path}},
		{"shell syntax is only text", env("vi; rm -rf $HOME `id`", ""), 2,
			[]string{"vi;", "rm", "-rf", "$HOME", "`id`", "+2", path}},
	} {
		if got := editorArgs(c.getenv, path, c.line); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// recordEditor replaces the editor run: it records the command and reports
// result as the editor's exit.
func (h *harness) recordEditor(result error) *[][]string {
	var runs [][]string
	h.app.execEditor = func(c *exec.Cmd, done tea.ExecCallback) tea.Cmd {
		runs = append(runs, c.Args)
		return func() tea.Msg { return done(result) }
	}
	return &runs
}

func TestEditKeyOpensTheMarkdownFileAtItsLine(t *testing.T) {
	w, h, ex := answered(t, 80)
	w.environ["EDITOR"] = "/opt/fake/edit -u NONE"
	w.environ["VISUAL"] = "/opt/fake/other"
	runs := h.recordEditor(nil)
	h.openSourceView()
	footer := h.lastLines(1)[0]
	if footer != " e edit · y copy · R related · j/k scroll · g cited passage · G end · esc back" {
		t.Fatalf("footer %q", footer)
	}

	h.keys("e")
	h.until("the editor to exit", func() bool { return len(*runs) == 1 && !h.app.src.loading })
	want := []string{"/opt/fake/edit", "-u", "NONE", "+" + itoa(ex.hits[0].FirstLine), filepath.Join(h.app.rootPath, "pricing.md")}
	if !reflect.DeepEqual((*runs)[0], want) {
		t.Fatalf("ran %q, want %q", (*runs)[0], want)
	}
	if ex.hits[0].FirstLine < 2 {
		t.Fatalf("the test needs a citation that is not at line 1: %+v", ex.hits[0])
	}
	// The interface resumed in the source view, with nothing to report.
	if h.app.screen != scrSource || h.app.flash != "" || !strings.Contains(h.screen(), "pricing.md") {
		t.Fatalf("after the editor: screen %v flash %q\n%s", h.app.screen, h.app.flash, h.screen())
	}

	// $VISUAL is used when $EDITOR is empty.
	w.environ["EDITOR"] = ""
	h.keys("e")
	h.until("the second run", func() bool { return len(*runs) == 2 })
	if (*runs)[1][0] != "/opt/fake/other" {
		t.Fatalf("ran %q", (*runs)[1])
	}
}

// The file the editor changed is read again: the view then says the file
// changed instead of showing it as the indexed text.
func TestSourceIsReadAgainAfterTheEditor(t *testing.T) {
	w, h, _ := answered(t, 80)
	w.environ["EDITOR"] = "/opt/fake/edit"
	h.openSourceView()
	h.app.execEditor = func(c *exec.Cmd, done tea.ExecCallback) tea.Cmd {
		return func() tea.Msg {
			w.write("pricing.md", "# Pricing\n\nEverything is free now.\n")
			return done(nil)
		}
	}
	h.keys("e")
	h.until("the stale notice", func() bool { return h.app.src.data.stale })
	if !strings.Contains(h.screen(), "This file changed since it was indexed") {
		t.Fatalf("the change is not disclosed:\n%s", h.screen())
	}
	if got := h.lastLines(1)[0]; got != " c current file text · r re-index · e edit · y copy · j/k scroll · esc back" {
		t.Fatalf("stale footer %q", got)
	}
	h.keys("c")
	if got := h.lastLines(1)[0]; got != " c indexed passage · r re-index · e edit · y copy · j/k scroll · esc back" {
		t.Fatalf("current-text footer %q", got)
	}
	checkWidth(t, h.screen(), 80)
}

func TestEditKeySaysWhyNothingOpened(t *testing.T) {
	w, h, _ := answered(t, 80)
	runs := h.recordEditor(nil)
	h.openSourceView()
	body := strings.Join(h.lastLines(30)[:28], "\n")

	check := func(what, want string) {
		t.Helper()
		h.keys("e")
		h.settle()
		if len(*runs) != 0 {
			t.Fatalf("%s: an editor ran: %q", what, *runs)
		}
		if h.app.screen != scrSource {
			t.Fatalf("%s: the view closed", what)
		}
		if footer := h.lastLines(1)[0]; !strings.Contains(footer, want) {
			t.Fatalf("%s: footer %q lacks %q", what, footer, want)
		}
		// The flash replaces the footer; the text above keeps its place.
		if got := strings.Join(h.lastLines(30)[:28], "\n"); got != body {
			t.Fatalf("%s: the body moved:\n%s", what, h.screen())
		}
		checkWidth(t, h.screen(), 80)
	}

	// No editor is set.
	check("no editor", "set $EDITOR or $VISUAL")

	// An editor that is not installed.
	w.environ["EDITOR"] = "idxr-no-such-editor-anywhere"
	check("unknown editor", "the editor could not be started")

	// The flash goes at the next key, and the keys are shown again.
	h.keys("j")
	if h.app.flash != "" || !strings.Contains(h.lastLines(1)[0], "e edit · y copy") {
		t.Fatalf("the flash stayed: %q", h.lastLines(1)[0])
	}
	h.keys("k")

	// The file is gone.
	w.environ["EDITOR"] = "/opt/fake/edit"
	if err := os.Remove(filepath.Join(w.notes, "pricing.md")); err != nil {
		t.Fatal(err)
	}
	check("missing file", "the file is gone: pricing.md")

	// A directory where the file was is not a file to edit.
	if err := os.Mkdir(filepath.Join(w.notes, "pricing.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	check("a directory", "the file is gone: pricing.md")
}

func TestEditKeyReportsAFailedEditor(t *testing.T) {
	w, h, _ := answered(t, 80)
	w.environ["EDITOR"] = "/opt/fake/edit"
	runs := h.recordEditor(errors.New("exit status 3\x1b[2J\nsecond line"))
	h.openSourceView()
	h.keys("e")
	h.until("the failure", func() bool { return h.app.flash != "" && !h.app.src.loading })
	if len(*runs) != 1 || h.app.screen != scrSource {
		t.Fatalf("runs %q screen %v", *runs, h.app.screen)
	}
	footer := h.lastLines(1)[0]
	if !strings.Contains(footer, "the editor failed: exit status 3") {
		t.Fatalf("footer %q", footer)
	}
	assertNoTerminalControl(t, "editor failure", h.raw())
}

func TestEditKeyOnAPDF(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	w.environ["EDITOR"] = "/opt/fake/edit"
	h := w.start(80, 24)
	h.untilChat()
	runs := h.recordEditor(nil)
	if ex := h.ask("fusion constant"); ex.hits[0].Page != 2 {
		t.Fatalf("first hit %+v", ex.hits[0])
	}
	h.keys("tab")
	h.openSourceView()
	h.keys("e")
	h.settle()
	if len(*runs) != 0 || h.app.screen != scrSource {
		t.Fatalf("runs %q screen %v", *runs, h.app.screen)
	}
	if footer := h.lastLines(1)[0]; footer != " a PDF page cannot be opened in a line editor" {
		t.Fatalf("footer %q", footer)
	}
}

// The path of a citation comes from the index. One that points outside the
// folder, or that would read as an option, never reaches an editor.
func TestEditKeyNeverLeavesTheFolder(t *testing.T) {
	w, h, _ := answered(t, 80)
	w.environ["EDITOR"] = "/opt/fake/edit"
	runs := h.recordEditor(nil)
	outside := filepath.Join(w.home, "secret.md")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(w.notes, "link.md")); err != nil {
		t.Skip("no symbolic links here")
	}
	h.openSourceView()
	for _, path := range []string{"../secret.md", outside, "notes/../../secret.md", "link.md", "", "."} {
		h.app.src.hit.Path = path
		h.keys("e")
		h.settle()
		if len(*runs) != 0 {
			t.Fatalf("path %q reached an editor: %q", path, *runs)
		}
		if !strings.Contains(h.app.flash, "the file is gone") {
			t.Fatalf("path %q: flash %q", path, h.app.flash)
		}
	}
	// A file whose name starts with a dash is opened by its absolute path,
	// which no editor reads as an option.
	w.write("-c !id.md", "# Dash\n\nText.\n")
	h.app.src.hit.Path = "-c !id.md"
	h.keys("e")
	h.until("the editor", func() bool { return len(*runs) == 1 })
	args := (*runs)[0]
	if last := args[len(args)-1]; !filepath.IsAbs(last) || last != filepath.Join(h.app.rootPath, "-c !id.md") {
		t.Fatalf("ran %q", args)
	}
}

// --- copy ---

func TestCopyKeyFallsBackToAFile(t *testing.T) {
	w, h, ex := answered(t, 80)
	noClipboard(t)
	folder := files(t, w.notes)
	want := export.Citation(export.FromHit(1, ex.hits[0]))
	if !strings.HasPrefix(want, "`pricing.md`, lines ") || !strings.Contains(want, "\n> ") {
		t.Fatalf("citation form:\n%s", want)
	}

	// In the transcript, with the citation selected.
	h.keys("y")
	flash := h.untilFlash()
	path := filepath.Join(w.env.StateDir, "citations", "citation-20261208-090507.md")
	if flash != "clipboard unavailable; wrote "+displayPath(path) {
		t.Fatalf("flash %q", flash)
	}
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Fatalf("the file holds\n%s\nwant\n%s", got, want)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("file mode %o", info.Mode().Perm())
		}
		if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm()&0o077 != 0 {
			t.Errorf("directory mode %o", info.Mode().Perm())
		}
	}
	// The flash takes the hint row; it is shortened in the middle, so the
	// file name stays, and the status line still names the model.
	rows := h.lastLines(2)
	if !strings.HasPrefix(rows[0], "  clipboard unavailable; ") || !strings.HasSuffix(rows[0], "citation-20261208-090507.md") {
		t.Fatalf("hint row %q", rows[0])
	}
	if !strings.Contains(rows[1], "qwen2.5-coder:3b (local)") {
		t.Fatalf("status line %q", rows[1])
	}
	checkWidth(t, h.screen(), 80)
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	if row := h.lastLines(2)[0]; !strings.HasSuffix(row, "citation-20261208-090507.md") {
		t.Fatalf("hint row at 120 columns %q", row)
	}
	checkWidth(t, h.screen(), 120)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 30})

	// The next key clears the flash and the keys are back.
	h.keys("k")
	if got := h.lastLines(2)[0]; got != "  j/k source · [/] answer · y copy · w export · b/B mark · enter open · esc back" {
		t.Fatalf("hint row %q", got)
	}

	// In the source view: the same citation, in a second file.
	h.openSourceView()
	h.keys("y")
	flash = h.untilFlash()
	second := filepath.Join(w.env.StateDir, "citations", "citation-20261208-090507-2.md")
	if flash != "clipboard unavailable; wrote "+displayPath(second) {
		t.Fatalf("flash %q", flash)
	}
	if got, _ := os.ReadFile(second); string(got) != want {
		t.Fatalf("the second file holds\n%s", got)
	}
	footer := h.lastLines(1)[0]
	if !strings.HasPrefix(footer, " clipboard unavailable; ") || !strings.HasSuffix(footer, "citation-20261208-090507-2.md") {
		t.Fatalf("footer %q", footer)
	}
	checkWidth(t, h.screen(), 80)
	// Nothing was written inside the folder.
	if got := files(t, w.notes); !reflect.DeepEqual(got, folder) {
		t.Fatalf("the folder holds %v", got)
	}
}

func TestCopyKeyUsesAClipboardCommand(t *testing.T) {
	_, h, ex := answered(t, 80)
	got := fakeClipboard(t, "exit 0")
	h.keys("y")
	if flash := h.untilFlash(); flash != "copied" {
		t.Fatalf("flash %q", flash)
	}
	if want := export.Citation(export.FromHit(1, ex.hits[0])); got() != want {
		t.Fatalf("the clipboard holds\n%s\nwant\n%s", got(), want)
	}
	if row := h.lastLines(2)[0]; row != "  copied" {
		t.Fatalf("hint row %q", row)
	}
	if left := files(t, h.app.env.StateDir); len(left) != 0 {
		t.Fatalf("a copy that worked wrote %v", left)
	}
}

// No success is reported when nothing took the text.
func TestCopyKeyReportsAFailure(t *testing.T) {
	w, h, _ := answered(t, 80)
	noClipboard(t)
	// The state directory cannot be used: a file is in its place. The
	// directory was made when the answer was saved, so it is removed first.
	h.settle()
	if err := os.RemoveAll(w.env.StateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(w.env.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.env.StateDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.keys("y")
	flash := h.untilFlash()
	if !strings.HasPrefix(flash, "the citation could not be copied or saved: ") || strings.Contains(flash, "copied;") {
		t.Fatalf("flash %q", flash)
	}
}

func TestCopyKeyWithNoCitationDoesNothing(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 30)
	h.untilChat()
	noClipboard(t)
	ex := h.ask("xylophone quasar nebula")
	if ex.body != bodyNothing || len(ex.cited) != 0 {
		t.Fatalf("exchange %+v", ex)
	}
	h.keys("tab", "y")
	h.settle()
	if h.app.flash != "" {
		t.Fatalf("flash %q", h.app.flash)
	}
	if left := files(t, w.env.StateDir); len(left) != 0 {
		t.Fatalf("wrote %v", left)
	}
}

// In the input the three keys are letters.
func TestActionKeysTypeInTheInput(t *testing.T) {
	w, h, _ := answered(t, 80)
	noClipboard(t)
	runs := h.recordEditor(nil)
	h.keys("esc")
	h.typeText("yew")
	h.settle()
	if h.app.input.Value() != "yew" || h.app.flash != "" || len(*runs) != 0 {
		t.Fatalf("input %q flash %q runs %q", h.app.input.Value(), h.app.flash, *runs)
	}
	if left := files(t, w.env.StateDir); len(left) != 0 {
		t.Fatalf("wrote %v", left)
	}
	if hint := h.lastLines(2)[0]; strings.Contains(hint, "y copy") {
		t.Fatalf("the input hint names the keys: %q", hint)
	}
}

// A clipboard command that waits does not hold the screen: Update returns at
// once, other keys are handled, and the result sets the flash when it
// arrives, after the key that cleared the row.
func TestAWaitingClipboardDoesNotBlock(t *testing.T) {
	_, h, _ := answered(t, 80)
	fakeClipboard(t, "/bin/sleep 1\nexit 0")
	h.openSourceView()
	start := time.Now()
	h.keys("y")
	offset := h.app.src.offset
	h.keys("j", "j")
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("the keys took %s", took)
	}
	if h.app.src.offset != offset+2 || h.app.flash != "" {
		t.Fatalf("offset %d → %d, flash %q", offset, h.app.src.offset, h.app.flash)
	}
	if flash := h.untilFlash(); flash != "copied" {
		t.Fatalf("flash %q", flash)
	}
	if time.Since(start) < 900*time.Millisecond {
		t.Fatal("the helper did not wait")
	}
}

// --- export ---

func TestExportKeyWritesTheAnswer(t *testing.T) {
	w, h, ex := answered(t, 80)
	folder := files(t, w.notes)
	h.keys("w")
	flash := h.untilFlash()
	path := filepath.Join(w.env.StateDir, "exports", "answer-20261208-090507.md")
	if flash != "exported "+displayPath(path) {
		t.Fatalf("flash %q", flash)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# what did we decide about pricing\n\n" +
		"Usage tiers with a floor [1].\n\n```sh\nidxr ask floor\n```\n" +
		"\n---\n\n## Sources cited\n\n- [1] " +
		strings.ReplaceAll(strings.TrimSuffix(export.Citation(export.FromHit(1, ex.hits[0])), "\n"), "\n>", "\n  >") + "\n"
	if string(got) != want {
		t.Fatalf("the file holds\n%s\nwant\n%s", got, want)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("file mode %o", info.Mode().Perm())
		}
	}
	row := h.lastLines(2)
	if !strings.HasPrefix(row[0], "  exported ") || !strings.HasSuffix(row[0], "answer-20261208-090507.md") {
		t.Fatalf("hint row %q", row[0])
	}
	if !strings.Contains(row[1], "qwen2.5-coder:3b (local)") {
		t.Fatalf("status line %q", row[1])
	}
	checkWidth(t, h.screen(), 80)

	// The same second again: a second file, and the first is not replaced.
	h.keys("w")
	h.until("the second export", func() bool { return strings.HasSuffix(h.app.flash, "-2.md") })
	if again, _ := os.ReadFile(path); string(again) != want {
		t.Fatal("the first export was replaced")
	}
	if got := files(t, w.env.StateDir); !reflect.DeepEqual(got, []string{
		"exports/answer-20261208-090507-2.md", "exports/answer-20261208-090507.md"}) {
		t.Fatalf("state directory holds %v", got)
	}
	if got := files(t, w.notes); !reflect.DeepEqual(got, folder) {
		t.Fatalf("the folder holds %v", got)
	}
}

// With no state directory override, the files go under XDG_STATE_HOME.
func TestExportUsesTheUserStateDirectory(t *testing.T) {
	w, _ := localWorld(t, "Usage tiers [1].")
	w.env.StateDir = ""
	state := filepath.Join(filepath.Dir(w.home), "xdg-state")
	t.Setenv("XDG_STATE_HOME", state)
	h := w.start(80, 30)
	h.untilChat()
	h.app.now = func() time.Time { return fixedClock }
	h.ask("what did we decide about pricing")
	h.keys("tab", "w")
	h.untilFlash()
	if got := files(t, state); !reflect.DeepEqual(got, []string{"idxr/exports/answer-20261208-090507.md"}) {
		t.Fatalf("state directory holds %v (flash %q)", got, h.app.flash)
	}
}

// When the model cites nothing, the interface lists every passage it was
// given, and so does the export.
func TestExportListsThePassagesOfAnAnswerThatCitesNone(t *testing.T) {
	w, _ := localWorld(t, "The notes do not say.")
	h := w.start(80, 30)
	h.untilChat()
	h.app.now = func() time.Time { return fixedClock }
	ex := h.ask("what did we decide about pricing")
	if len(ex.hits) < 2 || len(ex.cited) != len(ex.hits) {
		t.Fatalf("cited %v of %d hits", ex.cited, len(ex.hits))
	}
	h.keys("tab", "w")
	h.untilFlash()
	got, err := os.ReadFile(filepath.Join(w.env.StateDir, "exports", "answer-20261208-090507.md"))
	if err != nil {
		t.Fatal(err)
	}
	for n := range ex.hits {
		if !strings.Contains(string(got), "\n- ["+itoa(n+1)+"] `") {
			t.Errorf("source %d is not listed:\n%s", n+1, got)
		}
	}
}

// Only a whole, written answer is exported.
func TestExportKeyRefusesWhatIsNotAnAnswer(t *testing.T) {
	prose := func(text string, mod func(*ask.Outcome)) ask.Outcome {
		out := ask.Outcome{Kind: ask.Answered, Text: text, Citations: llm.ProcessCitations(text, 1)}
		if mod != nil {
			mod(&out)
		}
		return out
	}
	cases := []struct {
		name string
		out  ask.Outcome
	}{
		{"passages, no model", ask.Outcome{Kind: ask.NoModel}},
		{"passages, model failed", ask.Outcome{Kind: ask.ModelFailed, Err: errors.New("refused")}},
		{"passages, model empty", ask.Outcome{Kind: ask.ModelEmpty}},
		{"a refused filter", ask.Outcome{Kind: ask.SearchFailed, Err: &search.FilterError{}}},
		{"a failed search", ask.Outcome{Kind: ask.SearchFailed, Err: errors.New("locked")}},
		{"nothing found", ask.Outcome{Kind: ask.NoPassages}},
		{"no room", ask.Outcome{Kind: ask.NoRoom}},
		{"stopped", prose("Half an answer [1]", func(o *ask.Outcome) { o.Stopped = true })},
		{"too long", prose("A cut answer [1]", func(o *ask.Outcome) { o.TooLong = true })},
		{"stream error", prose("A broken answer [1]", func(o *ask.Outcome) { o.Err = errors.New("closed") })},
		{"empty text", prose("  \n", nil)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := filepath.Join(t.TempDir(), "state")
			a := New(Env{StateDir: state})
			a.screen, a.w, a.h = scrChat, 80, 24
			ex := &exchange{question: "q", state: stStreaming, model: "m", origin: "local",
				hits: []search.Hit{{Hit: index.Hit{Path: "a.md", FirstLine: 1, LastLine: 2, Text: "text"}}}}
			a.tr.items = append(a.tr.items, ex)
			a.current, a.asking = ex, true
			a.conclude(ex, c.out)
			a.focus = focusTranscript

			_, cmd := a.Update(key("w"))
			if cmd != nil {
				t.Fatal("an export was started")
			}
			if a.flash != flashNoAnswer {
				t.Fatalf("flash %q", a.flash)
			}
			if !strings.Contains(plain(a.View().Content), " there is no answer to export") {
				t.Fatalf("the screen does not say so:\n%s", plain(a.View().Content))
			}
			if _, err := os.Lstat(state); err == nil {
				t.Fatal("the state directory was created")
			}
		})
	}

	// A notice, a question still being answered, and no selection at all.
	a := longTranscript(1)
	a.focus = focusTranscript
	for name, mod := range map[string]func(){
		"streaming":    func() { a.tr.items[0].state = stStreaming },
		"notice":       func() { a.tr.items[0].state, a.tr.items[0].notice = stDone, true },
		"no selection": func() { a.tr.selected = -1 },
	} {
		mod()
		if _, cmd := a.Update(key("w")); cmd != nil || a.flash != flashNoAnswer {
			t.Errorf("%s: cmd %v flash %q", name, cmd != nil, a.flash)
		}
	}

	// The whole answer of the same shape is exported, so the guard is what
	// refused the others.
	b := longTranscript(1)
	b.env.StateDir = filepath.Join(t.TempDir(), "state")
	b.focus = focusTranscript
	_, cmd := b.Update(key("w"))
	if cmd == nil {
		t.Fatalf("a whole answer was refused: %q", b.flash)
	}
	if msg, ok := cmd().(exportDoneMsg); !ok || msg.err != nil || msg.path == "" {
		t.Fatalf("export result %+v", msg)
	}
}

// conclude marks the answers that are not whole.
func TestPartialAnswersAreMarked(t *testing.T) {
	for name, c := range map[string]struct {
		mod     func(*ask.Outcome)
		partial bool
	}{
		"whole":        {nil, false},
		"stopped":      {func(o *ask.Outcome) { o.Stopped = true }, true},
		"too long":     {func(o *ask.Outcome) { o.TooLong = true }, true},
		"stream error": {func(o *ask.Outcome) { o.Err = errors.New("closed") }, true},
	} {
		a := longTranscript(0)
		ex := &exchange{question: "q", state: stStreaming}
		a.tr.items = append(a.tr.items, ex)
		a.current, a.asking = ex, true
		out := ask.Outcome{Kind: ask.Answered, Text: "Text.", Citations: llm.ProcessCitations("Text.", 0)}
		if c.mod != nil {
			c.mod(&out)
		}
		a.conclude(ex, out)
		if ex.partial != c.partial || ex.exportable() == c.partial {
			t.Errorf("%s: partial %v exportable %v", name, ex.partial, ex.exportable())
		}
	}
}

// A stopped answer in the running interface is not exported.
func TestStoppedAnswerIsNotExported(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(80, 24)
	h.untilChat()
	h.typeText("what did we decide about pricing")
	h.keys("enter")
	h.untilScreen("Usage tiers")
	h.keys("esc")
	h.until("the stop", func() bool { return !h.app.asking })
	h.keys("tab", "w")
	h.settle()
	if h.app.flash != flashNoAnswer {
		t.Fatalf("flash %q", h.app.flash)
	}
	if left := files(t, w.env.StateDir); len(left) != 0 {
		t.Fatalf("wrote %v", left)
	}
}

// --- the folder rule ---

// A folder that would contain the state directory is refused by the setup
// screen: an export would land inside the corpus.
func TestSetupRefusesFolderContainingTheStateDirectory(t *testing.T) {
	w := newWorld(t)
	w.env.StateDir = filepath.Join(w.notes, "sub", "state", "idxr")
	w.env.FolderArg = w.notes
	h := w.start(100, 30)
	h.settle()
	h.keys("down", "down", "down", "enter")
	h.settle()
	if h.app.screen != scrSetup || !strings.Contains(strings.Join(strings.Fields(h.screen()), " "), "contains idxr's own directory") {
		t.Fatalf("the folder was accepted:\n%s", h.screen())
	}
	if exists(w.env.StateDir) {
		t.Fatal("the state directory was created inside the notes folder")
	}
}

// The rule is asked again when a file is written: a link placed under the
// state directory after the folder was opened cannot lead a file into it.
func TestNothingIsWrittenIntoTheFolderThroughALink(t *testing.T) {
	w, h, _ := answered(t, 80)
	noClipboard(t)
	inside := filepath.Join(w.notes, "elsewhere")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(w.env.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"exports", "citations"} {
		if err := os.Symlink(inside, filepath.Join(w.env.StateDir, sub)); err != nil {
			t.Skip("no symbolic links here")
		}
	}
	h.keys("w")
	if flash := h.untilFlash(); !strings.HasPrefix(flash, "the answer could not be exported: ") || !strings.Contains(flash, "inside the indexed folder") {
		t.Fatalf("flash %q", flash)
	}
	h.keys("y")
	if flash := h.untilFlash(); !strings.HasPrefix(flash, "the citation could not be copied or saved: ") || !strings.Contains(flash, "inside the indexed folder") {
		t.Fatalf("flash %q", flash)
	}
	if entries, _ := os.ReadDir(inside); len(entries) != 0 {
		t.Fatalf("something was written inside the folder: %v", entries)
	}
}

// --- the flash ---

func TestFlashIsOneCleanBoundedLine(t *testing.T) {
	a := longTranscript(1)
	a.w, a.h = 80, 24
	a.setFlash("wrote /tmp/a\x1b]52;c;ZXZpbA==\x07\x1b[2J\nsecond\tline " + strings.Repeat("x", 5000))
	if strings.ContainsAny(a.flash, "\x1b\x07\n\t") || len([]rune(a.flash)) > 400 {
		t.Fatalf("flash %q", a.flash)
	}
	for _, focus := range []focus{focusInput, focusTranscript} {
		a.focus = focus
		raw := a.View().Content
		assertNoTerminalControl(t, "flash", raw)
		checkWidth(t, plain(raw), 80)
		if n := len(strings.Split(raw, "\n")); n != 24 {
			t.Fatalf("the screen has %d lines", n)
		}
	}
	a.screen = scrSource
	a.src = sourceView{hit: a.tr.items[0].hits[0], number: 1}
	raw := a.View().Content
	assertNoTerminalControl(t, "source flash", raw)
	checkWidth(t, plain(raw), 80)
	if n := len(strings.Split(raw, "\n")); n != 24 {
		t.Fatalf("the source view has %d lines", n)
	}
}

// While an answer is being written the editor is not opened: it would take
// the terminal, and with it the key that stops the answer.
func TestEditKeyWaitsForTheAnswer(t *testing.T) {
	w, h, _ := answered(t, 80)
	w.environ["EDITOR"] = "/opt/fake/edit"
	runs := h.recordEditor(nil)
	h.openSourceView()
	h.app.asking = true
	h.keys("e")
	h.settle()
	h.app.asking = false
	if len(*runs) != 0 || h.app.screen != scrSource {
		t.Fatalf("runs %q screen %v", *runs, h.app.screen)
	}
	if footer := h.lastLines(1)[0]; !strings.HasPrefix(footer, " an answer is being written; wait for it or stop it") {
		t.Fatalf("footer %q", footer)
	}
	checkWidth(t, h.screen(), 80)
	h.keys("e")
	h.until("the editor", func() bool { return len(*runs) == 1 })
}
