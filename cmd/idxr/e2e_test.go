package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"idxr/internal/conversation"
	"idxr/internal/extract"
	"idxr/internal/llm/llmtest"
)

var update = flag.Bool("update", false, "rewrite the recorded screens")

// These tests build the real binary and drive it through a real terminal with
// a scripted key sequence. The terminal is a tmux session on a private socket
// that exists only for the test and is removed when the test ends; the user's
// own tmux server, if any, is never touched.
//
// They start a detached terminal session, so they are opt-in: set IDXR_E2E=1
// to run them. A plain "go test ./..." skips them. The same flows are covered
// without a terminal by the program-level tests in internal/tui. They are
// also skipped where tmux or pdftotext is missing.

// session is one terminal session running the binary.
type session struct {
	t          *testing.T
	socket     string
	base       string
	notes      string
	bin        string
	env        []string
	cols, rows int
	record     []string
}

func buildBinary(t *testing.T, args ...string) string {
	t.Helper()
	if os.Getenv("IDXR_E2E") != "1" {
		t.Skip("set IDXR_E2E=1 to drive the built binary in a tmux session")
	}
	bin := filepath.Join(t.TempDir(), "idxr")
	cmd := exec.Command("go", append(append([]string{"build"}, args...), "-o", bin, ".")...)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// startTerm runs the binary with its own home, configuration, and cache
// directories under the test's temporary directory, so the run reads and
// writes nothing of the user's. The environment is reduced to what the
// program needs, which also means no API key reaches it. ollamaHost is the
// local model service address the program should look at.
func startTerm(t *testing.T, bin, ollamaHost string, cols, rows int, notes func(dir string), extraEnv ...string) *session {
	t.Helper()
	if os.Getenv("IDXR_E2E") != "1" {
		t.Skip("set IDXR_E2E=1 to drive the built binary in a tmux session")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
	base := t.TempDir()
	tm := &session{t: t, base: base, notes: filepath.Join(base, "home", "notes"), bin: bin, cols: cols, rows: rows,
		socket: fmt.Sprintf("idxr-e2e-%d-%d", os.Getpid(), time.Now().UnixNano())}
	if err := os.MkdirAll(tm.notes, 0o755); err != nil {
		t.Fatal(err)
	}
	notes(tm.notes)
	tm.env = []string{
		"HOME=" + filepath.Join(base, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(base, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(base, "cache"),
		// Without the OCR programs, so a scanned PDF reads the same on
		// every machine.
		"PATH=" + pathWithoutOCR(t),
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"OLLAMA_HOST=" + ollamaHost,
	}
	// A later value of a variable replaces an earlier one.
	tm.env = append(tm.env, extraEnv...)
	t.Cleanup(func() { exec.Command("tmux", "-L", tm.socket, "kill-server").Run() })
	// The folder is given as ~/notes, which idxr expands itself, so the
	// recorded screens hold no temporary path.
	tm.launch("~/notes")
	return tm
}

// launch starts the binary with args in the session's terminal, home, and
// directories. It is called again after the previous run has exited, to
// start the program a second time on the same configuration and index.
func (tm *session) launch(args ...string) {
	tm.t.Helper()
	exitFile := filepath.Join(tm.base, "exit")
	os.Remove(exitFile)
	words := []string{shellQuote(tm.bin)}
	for _, a := range args {
		words = append(words, shellQuote(a))
	}
	script := fmt.Sprintf("%s; echo $? > %s", strings.Join(words, " "), shellQuote(exitFile))
	cmd := []string{"-L", tm.socket, "-f", "/dev/null", "new-session", "-d", "-x", fmt.Sprint(tm.cols), "-y", fmt.Sprint(tm.rows),
		"env", "-i"}
	cmd = append(cmd, tm.env...)
	cmd = append(cmd, "sh", "-c", script)
	if out, err := exec.Command("tmux", cmd...).CombinedOutput(); err != nil {
		tm.t.Fatalf("tmux: %v\n%s", err, out)
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (tm *session) tmux(args ...string) string {
	out, _ := exec.Command("tmux", append([]string{"-L", tm.socket}, args...)...).CombinedOutput()
	return string(out)
}

// screen captures the terminal as text.
func (tm *session) screen() string {
	lines := strings.Split(tm.tmux("capture-pane", "-p"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// wait polls the terminal until it shows text.
func (tm *session) wait(text string) string {
	tm.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		s := tm.screen()
		if strings.Contains(s, text) {
			return s
		}
		if time.Now().After(deadline) {
			tm.t.Fatalf("the terminal never showed %q; it shows:\n%s", text, s)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// escPause is how long to wait after a lone Escape. The terminal input
// decoder reads an escape byte followed within 50 ms by another byte as one
// key (Escape then C-c arrives as alt+ctrl+c), so the next key must come
// after that window, as it does from a person at a keyboard.
const escPause = 150 * time.Millisecond

// keys sends named keys (Enter, Tab, Escape, Down, C-c, ...).
func (tm *session) keys(names ...string) {
	for _, n := range names {
		tm.tmux("send-keys", n)
		if n == "Escape" {
			time.Sleep(escPause)
		} else {
			time.Sleep(40 * time.Millisecond)
		}
	}
}

// typeText sends literal text.
func (tm *session) typeText(text string) {
	tm.tmux("send-keys", "-l", text)
	time.Sleep(60 * time.Millisecond)
}

// snap adds a screen to the recording under a title.
func (tm *session) snap(title, screen string) {
	tm.record = append(tm.record, "=== "+title+" ===\n"+screen+"\n")
}

// exitCode waits for the program to end and returns its exit status.
func (tm *session) exitCode() string {
	tm.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(filepath.Join(tm.base, "exit")); err == nil && len(data) > 0 {
			return strings.TrimSpace(string(data))
		}
		time.Sleep(50 * time.Millisecond)
	}
	tm.t.Fatalf("the program did not exit; the terminal shows:\n%s", tm.screen())
	return ""
}

// recorded compares the run's screens with the recorded file, or rewrites it.
func (tm *session) recorded(name string) {
	tm.t.Helper()
	got := strings.Join(tm.record, "\n")
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			tm.t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// The first run records; later runs compare.
		tm.t.Logf("recording %s", path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			tm.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			tm.t.Fatal(err)
		}
		return
	}
	if err != nil {
		tm.t.Fatal(err)
	}
	if got != string(want) {
		tm.t.Errorf("the run differs from %s.\n--- got ---\n%s\n--- recorded ---\n%s", name, got, want)
	}
}

// chat waits for the chat screen with the question field focused.
func (tm *session) chat() {
	tm.t.Helper()
	tm.wait("enter ask · ctrl+o contents")
}

// events opens the event panel, waits for text, and closes it.
func (tm *session) events(text string) string {
	tm.t.Helper()
	tm.keys("C-x")
	s := tm.wait(text)
	tm.keys("C-x")
	return s
}

func copyFixtures(t *testing.T) func(string) {
	return func(dir string) {
		if err := os.CopyFS(dir, os.DirFS("../../testdata/notes")); err != nil {
			t.Fatal(err)
		}
	}
}

// deadPort is a loopback address nothing listens on: a machine without a
// local model service.
const deadPort = "127.0.0.1:9"

// Task 8.1: the whole tool end to end with keyword search only: first-run
// setup, index, ask, open a citation, return, quit.
func TestEndToEndKeywordOnly(t *testing.T) {
	bin := buildBinary(t)
	tm := startTerm(t, bin, deadPort, 80, 30, copyFixtures(t))

	tm.wait("[ Start indexing ]")
	s := tm.wait("not reachable at 127.0.0.1:9")
	tm.snap("first run: setup, nothing indexed yet", s)
	if !strings.Contains(s, "first-run setup") || !strings.Contains(s, "(•) None") || !strings.Contains(s, "(•) Keyword") {
		t.Fatalf("setup screen:\n%s", s)
	}
	if entries, _ := os.ReadDir(filepath.Join(tm.base, "cache")); len(entries) != 0 {
		t.Fatal("something was indexed before setup was confirmed")
	}

	// Defaults are None and Keyword: move to the button and confirm.
	tm.keys("Down", "Down", "Down", "Enter")
	tm.chat()
	s = tm.events("Indexed ~/notes: 4 files with text, 12 passages")
	tm.snap("after indexing", s)
	for _, want := range []string{"scan.pdf — no text layer", "tiny.md — too little text", "No chat model is configured", "· keyword"} {
		if !strings.Contains(s, want) {
			t.Errorf("after indexing, the screen lacks %q:\n%s", want, s)
		}
	}

	tm.typeText("what did we decide about pricing")
	tm.keys("Enter")
	s = tm.wait("Sources")
	tm.snap("answer: ranked passages", s)
	for _, want := range []string{
		"[1] ## Decision We decided on usage tiers with a floor.",
		"Showing search results instead of a written",
		"[1] pricing.md  lines 5–10",
		"search results, no model",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("answer screen lacks %q:\n%s", want, s)
		}
	}

	// Focus the transcript and open citation 1.
	tm.keys("Tab")
	tm.wait("▸ [1] pricing.md")
	tm.keys("Enter")
	s = tm.wait("pricing.md · Pricing / Decision · lines 5–10 · citation [1]")
	tm.snap("source view", s)
	if !strings.Contains(s, "▌  5 │ ## Decision") || !strings.Contains(s, "▌  7 │ We decided on usage tiers with a floor.") {
		t.Errorf("source view:\n%s", s)
	}

	// Return to the same citation.
	tm.keys("Escape")
	s = tm.wait("▸ [1] pricing.md")
	tm.snap("back in the transcript", s)

	// Quit: the program exits cleanly and wrote only outside the folder.
	tm.keys("Escape", "C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("exit status %s", code)
	}
	tm.recorded("e2e_keyword.txt")

	if info, err := os.Stat(filepath.Join(tm.base, "config", "idxr", "config.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("configuration file: %v %v", info, err)
	}
	entries, _ := os.ReadDir(tm.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != ".hidden.md .obsidian archive.zip paper.pdf pricing.md projects scan.pdf tiny.md todo.csv" {
		t.Fatalf("the notes folder changed: %s", got)
	}
}

// Task 8.3: the README's three interactive starts, in a real terminal. The
// first run with a folder opens the first-run setup; a later run with no
// argument goes straight to the chat and checks the folder for changes; a
// run with --setup opens the settings screen before anything else.
func TestEndToEndReadmeStarts(t *testing.T) {
	bin := buildBinary(t)
	tm := startTerm(t, bin, deadPort, 80, 30, copyFixtures(t))

	// idxr ~/notes
	s := tm.wait("[ Start indexing ]")
	if !strings.Contains(s, "idxr · first-run setup") || !strings.Contains(s, "~/notes") {
		t.Fatalf("first run:\n%s", s)
	}
	tm.wait("not reachable at 127.0.0.1:9")
	tm.keys("Down", "Down", "Down", "Enter")
	tm.chat()
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("first run: exit status %s", code)
	}

	// idxr
	tm.launch()
	tm.chat()
	s = tm.events("Indexed ~/notes: 4 files with text, 12 passages (")
	if strings.Contains(s, "idxr · first-run setup") || strings.Contains(s, "idxr · settings") {
		t.Fatalf("a later run showed the setup screen:\n%s", s)
	}
	// The summary wraps at this width, so it is read with the breaks taken out.
	if !strings.Contains(strings.Join(strings.Fields(s), " "), "(0 read, 6 unchanged, 0 removed)") {
		t.Fatalf("a later run did not find the folder unchanged:\n%s", s)
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("later run: exit status %s", code)
	}

	// idxr --setup
	tm.launch("--setup")
	s = tm.wait("idxr · settings")
	if strings.Contains(s, "Indexed ~/notes") {
		t.Fatalf("--setup indexed before the settings were confirmed:\n%s", s)
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("--setup run: exit status %s", code)
	}
}

// Task 8.2: the same flow against a fake local backend serving chat and
// embeddings: a merged result list and a rendered answer with processed
// citations.
func TestEndToEndLocalBackend(t *testing.T) {
	bin := buildBinary(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	srv.Answer = func(msgs []llmtest.ChatMessage) []string {
		n := strings.Count(msgs[len(msgs)-1].Content, "<source number=")
		return strings.SplitAfter(fmt.Sprintf(
			"The benchmark finished in nine milliseconds [1]. Accounts pay a floor of twenty dollars [2]. This claim has no source [%d].\n\n"+
				"```go\nfloor := 20 // dollars a month\n```\n", n+7), " ")
	}
	tm := startTerm(t, bin, strings.TrimPrefix(srv.URL, "http://"), 100, 40, copyFixtures(t))

	tm.wait("available · qwen2.5-coder:3b answers")
	s := tm.wait("Keyword + meaning, local  available · nomic-embed-text")
	tm.snap("first run: setup with a local service", s)

	// Chat backend: local. Search mode: keyword + meaning, local. Confirm.
	tm.keys("Down", "Right", "Down", "Right", "Down", "Enter")
	tm.chat()
	s = tm.events("Embedded 12 passages with nomic-embed-text.")
	tm.snap("after indexing and embedding", s)
	if !strings.Contains(s, "keyword + meaning") || !strings.Contains(s, "qwen2.5-coder:3b (local)") {
		t.Errorf("status line:\n%s", s)
	}

	// "zeppelin" is an exact term in the paper; "how much money do we
	// charge" shares no word with the pricing note and reaches it by meaning.
	tm.typeText("zeppelin and how much money do we charge")
	tm.keys("Enter")
	s = tm.wait("Sources")
	tm.snap("answer: merged results, rendered, citations processed", s)
	for _, want := range []string{
		"The benchmark finished in nine milliseconds [1].",
		"Accounts pay a floor of twenty dollars [2].",
		"Unsupported reference:",
		"floor := 20 // dollars a month",
		"paper.pdf  page 3",
		"pricing.md  lines",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("answer screen lacks %q:\n%s", want, s)
		}
	}
	// The sentence whose marker was removed wraps at this width, so it is
	// looked for with the line breaks taken out.
	if !strings.Contains(strings.Join(strings.Fields(s), " "), "This claim has no source.") {
		t.Errorf("answer screen lacks the sentence whose marker was removed:\n%s", s)
	}
	if regexp.MustCompile(`no source \[\d+\]`).MatchString(s) || strings.Contains(s, "```") {
		t.Errorf("the invented marker or the fence is still shown:\n%s", s)
	}
	// The embedding route was used for the corpus and for the question, and
	// the prompt held both kinds of match.
	if srv.Count("/api/embed") < 2 || srv.Count("/api/chat") != 1 {
		t.Errorf("requests: %d embed, %d chat", srv.Count("/api/embed"), srv.Count("/api/chat"))
	}
	var prompt string
	for _, r := range srv.Requests() {
		if r.Path == "/api/chat" {
			prompt = r.Body
		}
	}
	if !strings.Contains(prompt, `file=\"paper.pdf\" location=\"page 3\"`) || !strings.Contains(prompt, `file=\"pricing.md\"`) {
		t.Errorf("the prompt does not hold both matches:\n%s", prompt)
	}

	// Open citation 2 and return.
	tm.keys("Tab", "j", "Enter")
	s = tm.wait("citation [2]")
	tm.snap("source view of citation 2", s)
	tm.keys("Escape")
	tm.wait("▸ [2]")
	tm.keys("Escape", "C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("exit status %s", code)
	}
	tm.recorded("e2e_local.txt")
}

// Task 8.4: a release binary on a machine with no local model service and no
// API key, on a small folder: it indexes and answers with ranked passages and
// the no-model notice.
func TestReleaseBinaryWithNothingInstalled(t *testing.T) {
	bin := buildBinary(t, "-trimpath", "-ldflags", "-s -w")
	if out, err := exec.Command("file", bin).CombinedOutput(); err == nil && !strings.Contains(string(out), "statically linked") {
		t.Fatalf("the release binary is not static: %s", out)
	}
	tm := startTerm(t, bin, deadPort, 80, 24, func(dir string) {
		os.WriteFile(filepath.Join(dir, "garden.md"), []byte("# Garden\n\nTomatoes need six hours of sun and regular watering through the summer.\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "bread.md"), []byte("# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n"), 0o644)
		os.WriteFile(filepath.Join(dir, "photo.jpg"), []byte("not indexed"), 0o644)
	})
	tm.wait("not reachable at 127.0.0.1:9")
	tm.keys("Down", "Down", "Down", "Enter")
	tm.chat()
	s := tm.events("Indexed ~/notes: 2 files with text, 2 passages")
	if strings.Contains(s, "could not be fully indexed") || strings.Contains(s, "photo.jpg") {
		t.Errorf("an unsupported file was reported:\n%s", s)
	}
	// The unrelated question comes first: a later question is searched
	// together with the one before it (the conversation memory in the
	// cited-chat spec), so asked second it would still find the bread note.
	tm.typeText("quantum chromodynamics")
	tm.keys("Enter")
	tm.wait("Nothing relevant to that question was found in this folder.")
	tm.typeText("how long does sourdough ferment")
	tm.keys("Enter")
	s = tm.wait("Sources")
	for _, want := range []string{
		"[1] # Bread Sourdough needs a long cold ferment overnight in the fridge.",
		"No chat model is configured. Showing search results instead of a written",
		"[1] bread.md  lines 1–3",
		"2 files · 2 passages · keyword",
		"search results, no model",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("screen lacks %q:\n%s", want, s)
		}
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("exit status %s", code)
	}
}

// The editor, the copy, and the export in a real terminal: the editor gets
// the terminal and the chat comes back when it exits, a citation with no
// clipboard goes to a private file, and an answer is exported.
func TestEndToEndEditorCopyExport(t *testing.T) {
	bin := buildBinary(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string {
		return []string{"Accounts pay a floor ", "of twenty dollars [1].\n"}
	}

	// A PATH that holds the shell, pdftotext, and nothing else: whatever
	// clipboard command this machine has, the program finds none.
	tools := filepath.Join(t.TempDir(), "tools")
	if err := os.Mkdir(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sh", "pdftotext", "cat"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is not installed", name)
		}
		if err := os.Symlink(path, filepath.Join(tools, name)); err != nil {
			t.Fatal(err)
		}
	}
	// The editor says what it was given, takes a line from the terminal to
	// show that it has it, and exits.
	edited := filepath.Join(t.TempDir(), "edited")
	editor := filepath.Join(tools, "fake-editor")
	script := "#!/bin/sh\nprintf 'FAKE EDITOR HAS THE TERMINAL\\n'\nread line\n" +
		"{ for a in \"$@\"; do printf '%s\\n' \"$a\"; done; printf 'typed %s\\n' \"$line\"; } > " + shellQuote(edited) + "\n"
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	tm := startTerm(t, bin, strings.TrimPrefix(srv.URL, "http://"), 100, 40, copyFixtures(t),
		"PATH="+tools, "EDITOR="+editor+" --flag")
	tm.wait("available · qwen2.5-coder:3b answers")
	// Chat backend: local. Search mode: keyword. Confirm.
	tm.keys("Down", "Right", "Down", "Down", "Enter")
	tm.chat()
	tm.typeText("what did we decide about pricing")
	tm.keys("Enter")
	tm.wait("Sources")
	tm.keys("Tab")
	s := tm.wait("y copy · w export")

	// Copy: no clipboard command, so a file, and the screen says where.
	tm.keys("y")
	s = tm.wait("clipboard unavailable; wrote ~/.local/state/idxr/citations/citation-")
	if strings.Contains(s, "copied") {
		t.Errorf("a copy was reported:\n%s", s)
	}
	state := filepath.Join(tm.base, "home", ".local", "state", "idxr")
	citations, _ := filepath.Glob(filepath.Join(state, "citations", "citation-*.md"))
	if len(citations) != 1 {
		t.Fatalf("citation files: %v", citations)
	}
	if data, _ := os.ReadFile(citations[0]); !strings.HasPrefix(string(data), "`pricing.md`, lines 5-10, Pricing / Decision\n> ## Decision\n") {
		t.Errorf("the citation file holds:\n%s", data)
	}
	if info, _ := os.Stat(citations[0]); info.Mode().Perm() != 0o600 {
		t.Errorf("citation file mode %o", info.Mode().Perm())
	}

	// Export: the answer with its question and its source.
	tm.keys("w")
	tm.wait("exported ~/.local/state/idxr/exports/answer-")
	exports, _ := filepath.Glob(filepath.Join(state, "exports", "answer-*.md"))
	if len(exports) != 1 {
		t.Fatalf("export files: %v", exports)
	}
	data, _ := os.ReadFile(exports[0])
	if !strings.HasPrefix(string(data), "# what did we decide about pricing\n\nAccounts pay a floor of twenty dollars [1].\n\n---\n\n## Sources cited\n\n- [1] `pricing.md`, lines 5-10, Pricing / Decision\n  > ## Decision\n") {
		t.Errorf("the export holds:\n%s", data)
	}
	if info, _ := os.Stat(exports[0]); info.Mode().Perm() != 0o600 {
		t.Errorf("export file mode %o", info.Mode().Perm())
	}
	for _, dir := range []string{state, filepath.Join(state, "exports"), filepath.Join(state, "citations")} {
		if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
			t.Errorf("%s has mode %o", dir, info.Mode().Perm())
		}
	}

	// The editor: it has the terminal while it runs, and the source view
	// is back when it exits.
	tm.keys("Enter")
	tm.wait("e edit · y copy")
	tm.keys("e")
	s = tm.wait("FAKE EDITOR HAS THE TERMINAL")
	if strings.Contains(s, "citation [1]") {
		t.Errorf("the chat is still drawn while the editor runs:\n%s", s)
	}
	tm.typeText("hello")
	tm.keys("Enter")
	s = tm.wait("pricing.md · Pricing / Decision · lines 5–10 · citation [1]")
	if !strings.Contains(s, "▌  5 │ ## Decision") || !strings.Contains(s, "e edit · y copy") {
		t.Errorf("the source view after the editor:\n%s", s)
	}
	notes, err := filepath.EvalSymlinks(tm.notes)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(edited)
	if want := "--flag\n+5\n" + filepath.Join(notes, "pricing.md") + "\ntyped hello\n"; string(got) != want {
		t.Errorf("the editor was given %q, want %q", got, want)
	}

	// The keys still work after the editor: back, and quit.
	tm.keys("Escape")
	tm.wait("▸ [1] pricing.md")
	tm.keys("Escape", "C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("exit status %s", code)
	}
	// Nothing was written inside the folder.
	entries, _ := os.ReadDir(tm.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != ".hidden.md .obsidian archive.zip paper.pdf pricing.md projects scan.pdf tiny.md todo.csv" {
		t.Fatalf("the notes folder changed: %s", got)
	}
}

// The question field in a real terminal: the keys arrive as the terminal
// sends them, alt+enter as an escape and a carriage return, ctrl+j as a line
// feed. A question is written on three lines, wraps, is sent with enter, and
// is recalled with the arrows; a second start recalls nothing, and no file
// holds a question.
func TestEndToEndQuestionField(t *testing.T) {
	bin := buildBinary(t)
	tm := startTerm(t, bin, deadPort, 80, 30, copyFixtures(t))
	tm.wait("not reachable at 127.0.0.1:9")
	tm.keys("Down", "Down", "Down", "Enter")
	tm.wait("  > Ask about your notes")

	fits := func(s string) {
		t.Helper()
		lines := strings.Split(s, "\n")
		if len(lines) > 30 {
			t.Errorf("the screen has %d rows:\n%s", len(lines), s)
		}
		for _, l := range lines {
			if n := len([]rune(l)); n > 80 {
				t.Errorf("a row is %d columns wide: %q", n, l)
			}
		}
	}

	const marker = "zyzzyvamarker"
	tm.typeText("what did we decide")
	tm.keys("M-Enter")
	tm.typeText("about pricing")
	tm.keys("C-j")
	tm.typeText(marker)
	s := tm.wait("    " + marker)
	tm.snap("a question on three lines", s)
	if !strings.Contains(s, "  > what did we decide\n    about pricing\n    "+marker+"\n") {
		t.Fatalf("the question is not on three lines:\n%s", s)
	}
	if strings.Contains(s, "Sources") {
		t.Fatalf("a line break sent the question:\n%s", s)
	}
	fits(s)

	tm.keys("Enter")
	s = tm.wait("Sources")
	tm.wait("  > Ask about your notes") // sent, and the field is empty
	if !strings.Contains(s, "▌ what did we decide\n  about pricing\n  "+marker+"\n") {
		t.Fatalf("the transcript does not show the question as written:\n%s", s)
	}

	// A question longer than the row wraps, and the field stops at six rows.
	long := strings.TrimSpace(strings.Repeat("how long does sourdough ferment ", 18))
	tm.typeText(long + " END")
	const end = "\n    END\n" // the last word, alone on the last row of the field
	s = tm.wait(end)
	tm.snap("a long question", s)
	fits(s)
	if !strings.Contains(s, "sources · pgup/pgdn") || !strings.Contains(s, "· keyword") {
		t.Fatalf("the rows under the field are gone:\n%s", s)
	}
	rule := strings.LastIndex(s, "──\n")
	if rows := strings.Count(s[rule:], "\n") - 2; rule < 0 || rows != 6 {
		t.Fatalf("the field takes %d rows:\n%s", rows, s)
	}

	// Up keeps that text and recalls the question; down brings it back.
	tm.keys("Up")
	s = tm.wait("  > what did we decide\n    about pricing\n    " + marker)
	tm.snap("the question recalled", s)
	tm.keys("Down")
	tm.wait(end)
	// Paging moves the transcript, not the field.
	tm.keys("PageUp")
	s = tm.wait("↓ more")
	if !strings.Contains(s, end) {
		t.Fatalf("paging changed the field:\n%s", s)
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("exit status %s", code)
	}
	tm.recorded("e2e_field.txt")

	// Nothing on the machine holds the draft, which was never asked. The
	// question that was asked is in its stored conversation and nowhere
	// else: the recall writes nothing.
	stored := false
	err := filepath.WalkDir(tm.base, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "sourdough ferment how") {
			t.Errorf("%s holds the draft", path)
		}
		if strings.Contains(string(data), marker) {
			if !strings.HasPrefix(d.Name(), conversation.FileName) {
				t.Errorf("%s holds a question", path)
			}
			stored = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stored {
		t.Error("the session store does not hold the question that was asked")
	}

	// A second start recalls nothing.
	tm.launch()
	tm.wait("  > Ask about your notes")
	tm.keys("Up", "Up")
	time.Sleep(300 * time.Millisecond)
	if s := tm.screen(); !strings.Contains(s, "  > Ask about your notes") || strings.Contains(s, marker) {
		t.Fatalf("the second start recalled a question:\n%s", s)
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("second run: exit status %s", code)
	}
}

// persistent-conversations: a conversation survives the terminal. The real
// binary, in a real terminal: an answer is saved and disclosed, a second
// start resumes it from the history screen and adds to it, a bookmark is
// set, and idxr sessions lists, exports, and deletes it with the same
// environment.
func TestEndToEndSessions(t *testing.T) {
	bin := buildBinary(t)
	tm := startTerm(t, bin, deadPort, 100, 40, copyFixtures(t))
	tm.wait("[ Start indexing ]")
	tm.wait("not reachable at 127.0.0.1:9")
	tm.keys("Down", "Down", "Down", "Enter")
	tm.chat()

	tm.typeText("what did we decide about pricing")
	tm.keys("Enter")
	s := tm.wait("This conversation is kept in ~/.local/state/idxr/sessions.db")
	if !strings.Contains(s, "what did we decide about pricing") || !strings.Contains(strings.Join(strings.Fields(s), " "), "where d deletes it; idxr sessions delete does the same.") {
		t.Fatalf("the first answer:\n%s", s)
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("first run: exit status %s", code)
	}
	state := filepath.Join(tm.base, "home", ".local", "state", "idxr")
	for path, want := range map[string]os.FileMode{state: 0o700, conversation.Path(state): 0o600} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: %v, %v", path, info, err)
		}
	}

	// A second start: the transcript is empty, and the history screen has
	// the conversation.
	tm.launch()
	tm.wait("enter ask · ctrl+o contents")
	if s := tm.screen(); strings.Contains(s, "what did we decide about pricing") {
		t.Fatalf("the second start shows the conversation before it was resumed:\n%s", s)
	}
	tm.keys("C-l")
	s = tm.wait("idxr · history")
	s = tm.wait("    1  what did we decide about pricing")
	if !strings.Contains(s, "[Sessions]") || !strings.Contains(s, "enter resume · n new · d delete · x export") {
		t.Fatalf("history screen:\n%s", s)
	}
	tm.keys("Enter")
	s = tm.wait("▌ what did we decide about pricing")
	if !strings.Contains(s, "No answer was written; the passages found were shown instead.") || !strings.Contains(s, "pricing.md") {
		t.Fatalf("the resumed conversation:\n%s", s)
	}
	// It is added to, and its answer is bookmarked.
	tm.typeText("rollback of a deploy")
	tm.keys("Enter")
	tm.wait("▌ rollback of a deploy")
	tm.wait("tab sources")
	tm.keys("Tab", "B")
	tm.wait("bookmarked the answer")
	tm.keys("Escape", "C-l")
	tm.wait("    2  what did we decide about pricing")
	tm.keys("Tab")
	tm.wait("answer  rollback of a deploy")
	tm.keys("Escape", "C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("second run: exit status %s", code)
	}

	// The command sees the same store, with the terminal's environment.
	run := func(args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env, cmd.Dir = tm.env, tm.base
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return stdout.String(), stderr.String(), code
	}
	out, _, code := run("sessions", "list")
	fields := strings.Fields(out)
	if code != 0 || strings.Count(out, "\n") != 1 || len(fields) < 5 || !conversation.ValidID(fields[0]) || fields[3] != "2" ||
		!strings.HasSuffix(out, "what did we decide about pricing\n") {
		t.Fatalf("sessions list: status %d\n%s", code, out)
	}
	id := fields[0]
	out, _, code = run("sessions", "show", id)
	if code != 0 || !strings.Contains(out, "> rollback of a deploy") || !strings.Contains(out, "[1] ") {
		t.Fatalf("sessions show: status %d\n%s", code, out)
	}
	// An export inside the folder is refused; one outside is written.
	if _, stderr, code := run("sessions", "export", id, "--out", filepath.Join(tm.notes, "talk.md")); code != 1 || !strings.Contains(stderr, "inside the folder") {
		t.Fatalf("export into the folder: status %d: %s", code, stderr)
	}
	dest := filepath.Join(tm.base, "talk.md")
	if _, stderr, code := run("sessions", "export", id, "--out", dest); code != 0 {
		t.Fatalf("export: status %d: %s", code, stderr)
	}
	exported, err := os.ReadFile(dest)
	if err != nil || !strings.HasPrefix(string(exported), "# Conversation in default, ") || !strings.Contains(string(exported), "Left out of 2: exchanges 1 (passages, no written answer), 2 (passages, no written answer).") {
		t.Fatalf("exported file: %v\n%s", err, exported)
	}
	if _, stderr, code := run("sessions", "delete", id); code != 0 {
		t.Fatalf("delete: status %d: %s", code, stderr)
	}
	if out, _, code := run("sessions", "list"); code != 0 || out != "" {
		t.Fatalf("after the delete: status %d\n%s", code, out)
	}
	// The notes folder holds what it held.
	entries, _ := os.ReadDir(tm.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != ".hidden.md .obsidian archive.zip paper.pdf pricing.md projects scan.pdf tiny.md todo.csv" {
		t.Fatalf("the notes folder changed: %s", got)
	}
}

// corpus-contents: the contents screen in a real terminal. ctrl+o opens the
// tree, the arrows fold and move, enter opens a section's source without a
// citation number, the search line narrows, a starts a scoped question in
// the field without sending it, and the command prints the same tree.
func TestEndToEndContents(t *testing.T) {
	bin := buildBinary(t)
	tm := startTerm(t, bin, deadPort, 90, 30, copyFixtures(t))
	tm.wait("[ Start indexing ]")
	tm.wait("not reachable at 127.0.0.1:9")
	tm.keys("Down", "Down", "Down", "Enter")
	tm.chat()
	tm.typeText("a draft")

	tm.keys("C-o")
	s := tm.wait("idxr · contents · default · 6 files · 9 sections")
	for _, want := range []string{"> ▸ projects/  2 files, 5 sections", "paper.pdf  3 pages", "▸ pricing.md  4 sections", "scan.pdf  no text"} {
		if !strings.Contains(s, want) {
			t.Errorf("the tree lacks %q:\n%s", want, s)
		}
	}
	// Unfold the folder and a file, and open a section.
	tm.keys("Right", "Down", "Right", "Down", "Down")
	s = tm.wait(">     · Deploy checklist / Health check  lines 5–15")
	tm.keys("Enter")
	s = tm.wait("projects/deploy.md · Deploy checklist / Health check · lines 5–15")
	if strings.Contains(s, "citation") || strings.Contains(s, "y copy") || !strings.Contains(s, "▌  5 │ ## Health check") {
		t.Fatalf("the source view:\n%s", s)
	}
	tm.keys("Escape")
	tm.wait(">     · Deploy checklist / Health check  lines 5–15")

	// The search line: a typed a is text, and esc clears the line and stays.
	tm.keys("/")
	tm.typeText("floor")
	s = tm.wait("· Pricing / Floor  lines 11–16")
	if strings.Contains(s, "deploy.md") || !strings.Contains(s, "/ floor") {
		t.Fatalf("the search:\n%s", s)
	}
	tm.keys("Escape")
	tm.wait(">     · Deploy checklist / Health check  lines 5–15")

	// A file with no text says its status.
	tm.keys("End", "Up", "Enter")
	tm.wait("scan.pdf has no text to open: the index recorded it as no text")

	// a puts the scoped question in the field and sends nothing.
	tm.keys("Home", "Down", "a")
	s = tm.wait(`> file:"projects/deploy.md" what does this say?`)
	if strings.Contains(s, "Sources") || strings.Contains(s, "idxr · contents") {
		t.Fatalf("the question was sent, or the screen stayed:\n%s", s)
	}
	// The draft is recalled, and the question is sent with enter.
	tm.keys("Up")
	tm.wait("> a draft")
	tm.keys("Down")
	tm.wait(`> file:"projects/deploy.md" what does this say?`)
	// The words are a start: with keyword search they are replaced by words
	// of the note before the question is sent.
	for range "what does this say?" {
		tm.keys("BSpace")
	}
	tm.typeText("how is a rollback done")
	tm.keys("Enter")
	s = tm.wait("Sources")
	if !strings.Contains(s, `filters: file:"projects/deploy.md"`) || !strings.Contains(s, "deploy.md  lines") || strings.Contains(s, "pricing.md  lines") {
		t.Fatalf("the scoped answer:\n%s", s)
	}
	tm.keys("C-c")
	if code := tm.exitCode(); code != "0" {
		t.Fatalf("exit status %s", code)
	}

	// The command prints the tree of the same index, and writes nothing.
	run := exec.Command(bin, "contents", "--depth", "2")
	run.Env = append(tm.env, "XDG_STATE_HOME="+filepath.Join(tm.base, "home", ".local", "state"))
	var stdout, stderr strings.Builder
	run.Stdout, run.Stderr = &stdout, &stderr
	if err := run.Run(); err != nil {
		t.Fatalf("idxr contents: %v\n%s", err, stderr.String())
	}
	want := "projects/  (2 files, 5 sections)\n  deploy.md  (3 sections)\n  meeting.markdown  (2 sections)\npaper.pdf  (3 pages)\n" +
		"pricing.md  (4 sections)\n  Pricing  (lines 1-4)\n  Pricing / Decision  (lines 5-10)\n  Pricing / Floor  (lines 11-16)\n" +
		"  Pricing / Open questions  (lines 17-20)\nscan.pdf  (no text)\ntiny.md  (no text)\n"
	if stdout.String() != want || stderr.String() != "" {
		t.Fatalf("idxr contents --depth 2:\n%s\nstandard error:\n%s", stdout.String(), stderr.String())
	}
}
