package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// These tests build the real binary and run the non-interactive commands as
// processes: no terminal, a pipe on every stream, and real signals. Unlike
// the terminal tests in e2e_test.go they need nothing but the Go toolchain,
// so they run in a plain "go test ./..."; -short skips them.

var (
	headlessOnce sync.Once
	headlessBin  string
	headlessErr  error
	headlessDir  string
)

// offMachine gives a fake service a name that is not on this machine, for
// the tests of what is sent to an endpoint that is not. See
// llmtest.OffMachine.
var offMachine *llmtest.OffMachine

func TestMain(m *testing.M) {
	// The commands run in this process do not sleep between retries. The
	// binary the process tests start is the real one, and does.
	llm.StubRetryWaits()
	// The proxy and the authority of the run are in the environment before
	// the first request: the HTTP client reads it once.
	var err error
	if offMachine, err = llmtest.StartOffMachine(); err == nil {
		err = offMachine.Setenv()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "the off-machine endpoint could not be started:", err)
		os.Exit(1)
	}
	code := m.Run()
	offMachine.Close()
	if headlessDir != "" {
		os.RemoveAll(headlessDir)
	}
	os.Exit(code)
}

// headlessBinary builds the binary once for the test run.
func headlessBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs the binary; skipped with -short")
	}
	if runtime.GOOS == "windows" {
		t.Skip("these tests send POSIX signals")
	}
	headlessOnce.Do(func() {
		headlessDir, headlessErr = os.MkdirTemp("", "idxr-headless-")
		if headlessErr != nil {
			return
		}
		headlessBin = filepath.Join(headlessDir, "idxr")
		cmd := exec.Command("go", "build", "-o", headlessBin, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			headlessErr = errors.New("build: " + err.Error() + "\n" + string(out))
		}
	})
	if headlessErr != nil {
		t.Fatal(headlessErr)
	}
	return headlessBin
}

// machine is a home, configuration, and cache for processes to run in. The
// environment is reduced to what the program needs, so nothing of the user's
// is read or written and no API key reaches it.
type machine struct {
	t     *testing.T
	bin   string
	base  string
	notes string
	env   []string
}

func newMachine(t *testing.T, notes func(dir string), configure func(*config.Config)) *machine {
	t.Helper()
	bin := headlessBinary(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, bin: bin, base: base, notes: filepath.Join(base, "home", "notes")}
	if err := os.MkdirAll(m.notes, 0o755); err != nil {
		t.Fatal(err)
	}
	notes(m.notes)
	m.env = []string{
		"HOME=" + filepath.Join(base, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(base, "config"),
		"XDG_CACHE_HOME=" + filepath.Join(base, "cache"),
		// Without the OCR programs, so a scanned PDF reads the same on
		// every machine.
		"PATH=" + pathWithoutOCR(t),
		"LANG=C.UTF-8",
	}
	// The configuration is what the setup screen would have saved.
	cfg := config.Default()
	setFolder(&cfg, m.notes)
	if configure != nil {
		configure(&cfg)
	}
	if err := config.Save(filepath.Join(base, "config", "idxr", "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	return m
}

// proc is one running command.
type proc struct {
	cmd *exec.Cmd
	// The buffers are read while the process writes to them.
	stdout, stderr syncBuffer
}

// start runs the binary with no terminal: standard input is stdin, or empty.
func (m *machine) start(stdin string, args ...string) *proc {
	m.t.Helper()
	p := &proc{cmd: exec.Command(m.bin, args...)}
	p.cmd.Env = m.env
	p.cmd.Dir = m.base
	p.cmd.Stdin = strings.NewReader(stdin)
	p.cmd.Stdout, p.cmd.Stderr = &p.stdout, &p.stderr
	if err := p.cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { p.cmd.Process.Kill() })
	return p
}

// wait returns the finished process as a result.
func (m *machine) wait(p *proc) result {
	m.t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			m.t.Fatal(err)
		}
		status := p.cmd.ProcessState.ExitCode()
		if status < 0 {
			m.t.Fatalf("the process was killed by a signal instead of exiting: %v\n%s", p.cmd.ProcessState, p.stderr.String())
		}
		return result{status, p.stdout.String(), p.stderr.String()}
	case <-time.After(60 * time.Second):
		p.cmd.Process.Kill()
		m.t.Fatalf("the process did not exit\nstdout: %s\nstderr: %s", p.stdout.String(), p.stderr.String())
		return result{}
	}
}

func (m *machine) run(stdin string, args ...string) result {
	m.t.Helper()
	return m.wait(m.start(stdin, args...))
}

// until waits for cond.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func fixtureNotes(t *testing.T) func(string) {
	return func(dir string) {
		if err := os.CopyFS(dir, os.DirFS("../../testdata/notes")); err != nil {
			t.Fatal(err)
		}
	}
}

// Task 6.2: the whole non-interactive path, as a process with no terminal:
// index the fixture folder, ask through a fake local backend, and check the
// answer, the citations, and the exit status.
func TestHeadlessEndToEnd(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	srv.Answer = func(msgs []llmtest.ChatMessage) []string {
		return []string{"Accounts pay a floor ", "of twenty dollars ", "[1]. ", "This claim has no source [41]."}
	}
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen2.5-coder:3b"
		c.Local.URL = srv.URL
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	configFile := filepath.Join(m.base, "config", "idxr", "config.json")
	savedConfig, _ := os.ReadFile(configFile)
	before := tree(t, m.notes)

	// idxr index
	r := m.run("", "index")
	wantStatus(t, r, exitOK)
	files, passages, problems := "4 files with text", "12 passages", "2 problems"
	if _, err := extract.FindPdftotext(); err != nil {
		files, passages, problems = "3 files with text", "", "3 problems" // the PDFs cannot be read
	}
	if !strings.HasPrefix(r.stdout, "Indexed "+m.notes+": "+files) || !strings.Contains(r.stdout, passages) ||
		!strings.HasSuffix(r.stdout, problems+".\n") || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("index summary: %q", r.stdout)
	}
	for _, want := range []string{"idxr: indexing " + m.notes, "idxr: scan.pdf: ", "idxr: tiny.md: too little text", "idxr: embedded "} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("index standard error lacks %q:\n%s", want, r.stderr)
		}
	}

	// idxr ask "question": the answer, a blank line, the cited source.
	r = m.run("", "ask", "what did we decide about pricing")
	wantStatus(t, r, exitOK)
	lines := strings.Split(r.stdout, "\n")
	if len(lines) != 4 || lines[0] != "Accounts pay a floor of twenty dollars [1]. This claim has no source." || lines[1] != "" ||
		!strings.HasPrefix(lines[2], "[1] pricing.md lines ") || lines[3] != "" {
		t.Fatalf("answer:\n%q", r.stdout)
	}
	if !strings.Contains(r.stderr, "Unsupported reference") || !strings.Contains(r.stderr, "asking qwen2.5-coder:3b (local)") {
		t.Errorf("ask standard error:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "unchanged, 0 removed)") {
		t.Errorf("ask did not bring the index up to date first:\n%s", r.stderr)
	}

	// echo "question" | idxr ask --json
	r = m.run("what did we decide about pricing\n", "ask", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["question"] != "what did we decide about pricing" || doc["outcome"] != "answered" || doc["mode"] != "hybrid" ||
		doc["model"] != "qwen2.5-coder:3b" || doc["error"] != "" {
		t.Fatalf("%v", doc)
	}
	c := doc["citations"].([]any)[0].(map[string]any)
	if c["path"] != "pricing.md" || !strings.Contains(c["text"].(string), "usage tiers with a floor") {
		t.Fatalf("citation: %v", c)
	}
	if strings.TrimSpace(r.stderr) != "idxr: Unsupported reference: the model cited a source that was not among the passages it was given. That marker was removed." {
		t.Errorf("--quiet standard error:\n%s", r.stderr)
	}

	// The statuses a script tests.
	wantStatus(t, m.run("", "ask", "--quiet", "--no-index", "xylophone zeppelin quasar"), exitOK) // meaning-based search still finds passages
	wantStatus(t, m.run("", "ask"), exitUsage)                                                    // an empty pipe
	wantStatus(t, m.run("", "ask", "--bogus"), exitUsage)
	wantStatus(t, m.run("", "index", "a", "b"), exitUsage)
	wantStatus(t, m.run("", "index", filepath.Join(m.base, "gone")), exitFailure)

	// Nothing was written in the folder, and the configuration is as setup
	// left it.
	if after := tree(t, m.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}
	if now, _ := os.ReadFile(configFile); string(now) != string(savedConfig) {
		t.Fatal("the configuration file changed")
	}
	// The index is private to the user.
	entries, err := os.ReadDir(filepath.Join(m.base, "cache", "idxr"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("cache: %v %v", entries, err)
	}
	if info, err := os.Stat(filepath.Join(m.base, "cache", "idxr", entries[0].Name(), "index.sqlite")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("index file: %v %v", info, err)
	}
}

// Exit status 3: keyword search and a question that matches nothing.
func TestHeadlessNoPassage(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
	})
	r := m.run("", "ask", "quantum chromodynamics")
	wantStatus(t, r, exitNoPassage)
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("the model was asked %d times with no passage", n)
	}
	if r.stdout != "" || !strings.Contains(r.stderr, "Nothing relevant") {
		t.Fatalf("stdout %q\nstderr %s", r.stdout, r.stderr)
	}
	// With no configuration at all, the commands say to run setup.
	os.Remove(filepath.Join(m.base, "config", "idxr", "config.json"))
	r = m.run("", "index")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr --setup") {
		t.Fatalf("%s", r.stderr)
	}
	// The interactive default is still there: without a terminal it says so.
	r = m.run("")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "needs a terminal") {
		t.Fatalf("%s", r.stderr)
	}
	if r = m.run("", "--version"); r.status != 0 || !strings.HasPrefix(r.stdout, "idxr ") {
		t.Fatalf("--version: %d %q", r.status, r.stdout)
	}
}

// Tasks 2.2 and 5.2: SIGINT during index exits 130 with cancelled in the
// document, and a later ask still answers from the index as it was.
func TestHeadlessIndexInterrupted(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, func(dir string) {
		os.WriteFile(filepath.Join(dir, "pricing.md"), []byte(pricingNote), 0o644)
	}, func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	wantStatus(t, m.run("", "index", "--quiet"), exitOK)

	for _, c := range []struct {
		signal syscall.Signal
		status int
		note   string
	}{{syscall.SIGINT, 130, "garden.md"}, {syscall.SIGTERM, 143, "bread.md"}} {
		// A new note, and an embedding service that does not answer: the run
		// is part way through the folder when the signal arrives.
		os.WriteFile(filepath.Join(m.notes, c.note), []byte(gardenNote), 0o644)
		srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })
		calls := srv.Count("/api/embed")
		p := m.start("", "index", "--json")
		until(t, "the embedding request", func() bool { return srv.Count("/api/embed") > calls })
		if err := p.cmd.Process.Signal(c.signal); err != nil {
			t.Fatal(err)
		}
		r := m.wait(p)
		wantStatus(t, r, c.status)
		doc, _ := document(t, r.stdout)
		if doc["cancelled"] != true || doc["error"] == "" || doc["indexed"] != 1.0 {
			t.Fatalf("%v: %v", c.signal, doc)
		}
		if !strings.Contains(r.stderr, "Indexing was cancelled. The previous index is still in use, with 1 file updated before the cancel.") {
			t.Fatalf("%v: %s", c.signal, r.stderr)
		}
		srv.Set(func(s *llmtest.Server) { s.BlockEmbed = false })

		// The index still answers, without being updated first.
		r = m.run("", "ask", "--no-index", "--quiet", "what is the pricing floor")
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stdout, "pricing.md lines") {
			t.Fatalf("%v: answer after the cancel:\n%s", c.signal, r.stdout)
		}
	}
	// A later run finishes what the cancelled ones left.
	r := m.run("", "index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["cancelled"] != false || doc["files"] != 3.0 {
		t.Fatalf("%v", doc)
	}
}

// Task 5.2: SIGINT during ask exits 130; the partial answer is in the JSON
// document and nowhere else.
func TestHeadlessAskInterrupted(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers with a floor [1]. ", "never sent"} }
	srv.BlockAfter = 1
	m := newMachine(t, func(dir string) {
		os.WriteFile(filepath.Join(dir, "pricing.md"), []byte(pricingNote), 0o644)
	}, func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
	})

	interrupt := func(args ...string) result {
		t.Helper()
		calls := srv.Count("/api/chat")
		p := m.start("", args...)
		until(t, "the chat request", func() bool { return srv.Count("/api/chat") > calls })
		time.Sleep(300 * time.Millisecond) // let the first token arrive
		if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		return m.wait(p)
	}

	r := interrupt("ask", "what is the pricing floor")
	wantStatus(t, r, 130)
	if r.stdout != "" {
		t.Fatalf("a partial answer was printed: %q", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: Interrupted.") || strings.Contains(r.stderr, "Tiers") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	r = interrupt("ask", "--json", "what is the pricing floor")
	wantStatus(t, r, 130)
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != "interrupted" || doc["answer"] != "Tiers with a floor [1]. " || doc["error"] == "" {
		t.Fatalf("%v", doc)
	}
	if strings.Contains(r.stderr, "Tiers") {
		t.Fatalf("the partial answer is on standard error:\n%s", r.stderr)
	}
}

// Task 6.1: every command in the README's non-interactive section runs as
// written, and the documents shown there have the keys the program writes.
func TestReadmeHeadlessSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Without a terminal\n")
	if !found {
		t.Fatal("the README has no non-interactive section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := func(lang string) []string {
		var out []string
		rest := section
		for {
			_, after, ok := strings.Cut(rest, "```"+lang+"\n")
			if !ok {
				return out
			}
			body, tail, _ := strings.Cut(after, "```")
			out = append(out, strings.TrimSpace(body))
			rest = tail
		}
	}

	srv := llmtest.NewServer(llmtest.ChatModel("llama3.2", 10))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "llama3.2"
		c.Local.URL = srv.URL
	})
	// The README runs ./idxr from the directory that holds it.
	if err := os.Symlink(m.bin, filepath.Join(m.base, "idxr")); err != nil {
		t.Fatal(err)
	}

	commands := blocks("sh")
	if len(commands) < 8 {
		t.Fatalf("found only %d commands in the section", len(commands))
	}
	outputs := map[string]string{}
	for _, command := range commands {
		cmd := exec.Command("sh", "-c", command)
		cmd.Env, cmd.Dir = m.env, m.base
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Errorf("%s\n  failed: %v\n%s", command, err, stderr.String())
		}
		outputs[command] = stdout.String()
	}
	if answer, err := os.ReadFile(filepath.Join(m.base, "answer.txt")); err != nil || !strings.Contains(string(answer), "[1] pricing.md") {
		t.Errorf("the redirect example wrote %q: %v", answer, err)
	}

	// The --out example wrote the export form beside the answer, readable
	// by the user alone, and the --force example replaced it.
	saved, err := os.ReadFile(filepath.Join(m.base, "answer.md"))
	if err != nil || !strings.HasPrefix(string(saved), "# what did we decide about pricing\n\n") ||
		!strings.Contains(string(saved), "\n---\n\n## Sources cited\n\n- [1] `pricing.md`, lines ") {
		t.Errorf("the --out example wrote %q: %v", saved, err)
	}
	if info, err := os.Stat(filepath.Join(m.base, "answer.md")); err == nil && info.Mode().Perm() != 0o600 {
		t.Errorf("the --out example wrote a file of mode %o", info.Mode().Perm())
	}
	if out := outputs[`./idxr ask --out answer.md "what did we decide about pricing"`]; !strings.Contains(out, "[1] pricing.md") {
		t.Errorf("the --out example printed %q", out)
	}
	for _, want := range []string{"--out answer.md --force", "`--out -` is a usage error", "outside the indexed folder", "A leading `~`"} {
		if !strings.Contains(section, want) {
			t.Errorf("the section lacks %q", want)
		}
	}

	// Each JSON example is the output of the command shown just before it.
	examples := blocks("json")
	if len(examples) != 2 {
		t.Fatalf("found %d JSON examples", len(examples))
	}
	for i, command := range []string{"./idxr index --json", `./idxr ask --json "what did we decide about pricing"`} {
		real, ok := outputs[command]
		if !ok {
			t.Fatalf("the README does not show %s", command)
		}
		_, realKeys := document(t, real)
		shown, shownKeys := document(t, examples[i]+"\n")
		if strings.Join(realKeys, " ") != strings.Join(shownKeys, " ") {
			t.Errorf("%s\n  writes %v\n  README %v", command, realKeys, shownKeys)
		}
		if list, ok := shown["citations"].([]any); ok {
			realDoc, _ := document(t, real)
			if a, b := mapKeys(list[0]), mapKeys(realDoc["citations"].([]any)[0]); a != b {
				t.Errorf("citation keys: README %s, program %s", a, b)
			}
		}
		if list, ok := shown["problems"].([]any); ok {
			realDoc, _ := document(t, real)
			if a, b := mapKeys(list[0]), mapKeys(realDoc["problems"].([]any)[0]); a != b {
				t.Errorf("problem keys: README %s, program %s", a, b)
			}
		}
	}
}

func mapKeys(v any) string {
	var keys []string
	for k := range v.(map[string]any) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, " ")
}

// Runs that overlap, as scheduled jobs do, all finish: on a folder that was
// never indexed, and on one where every file changed.
func TestHeadlessRunsTogether(t *testing.T) {
	m := newMachine(t, func(dir string) {
		for i := 0; i < 300; i++ {
			name := filepath.Join(dir, "note"+string(rune('a'+i%26))+strings.Repeat("x", i/26)+".md")
			os.WriteFile(name, []byte("# Note\n\nThe pricing floor is twenty dollars a month for every account in this note.\n"), 0o644)
		}
	}, nil)
	together := func(round string, commands ...[]string) {
		t.Helper()
		var procs []*proc
		for _, args := range commands {
			procs = append(procs, m.start("", args...))
		}
		for i, p := range procs {
			r := m.wait(p)
			if r.status != exitOK && !(commands[i][0] == "ask" && r.status == exitFailure && strings.Contains(r.stderr, "No chat model")) {
				t.Errorf("%s: %q: status %d\n%s", round, commands[i], r.status, r.stderr)
			}
		}
	}
	index, ask := []string{"index", "--quiet"}, []string{"ask", "--quiet", "pricing floor"}
	together("never indexed", index, index, ask, index, ask, index, ask, index)
	// Every file changes, and the runs overlap again.
	entries, _ := os.ReadDir(m.notes)
	for _, e := range entries {
		os.WriteFile(filepath.Join(m.notes, e.Name()), []byte("# Note\n\nThe pricing floor went up to thirty dollars a month for every account.\n"), 0o644)
	}
	together("all changed", index, index, index, ask, index, ask)
	r := m.run("", "index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["files"] != 300.0 || doc["indexed"] != 0.0 {
		t.Fatalf("%v", doc)
	}
}

// add-doctor-command 4.2: doctor as a process with no terminal. With no
// configuration it exits 1 and still reports; with a local service that has
// both models it exits 0; and it changes nothing on the machine.
func TestHeadlessDoctor(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen2.5-coder:3b"
		c.Local.URL = srv.URL
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	configFile := filepath.Join(m.base, "config", "idxr", "config.json")
	saved, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}

	// No configuration: status 1, the report on standard output, and
	// nothing on standard error.
	if err := os.Remove(configFile); err != nil {
		t.Fatal(err)
	}
	before := tree(t, m.base)
	r := m.run("", "doctor")
	wantStatus(t, r, exitFailure)
	for _, want := range []string{"ok    runtime ", "fail  configuration ", "hint ", "idxr --setup", "skip  chat model ", "no configuration", " fail, "} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("the report lacks %q:\n%s", want, r.stdout)
		}
	}
	if r.stderr != "" {
		t.Errorf("standard error: %q", r.stderr)
	}
	r = m.run("", "doctor", "--json")
	wantStatus(t, r, exitFailure)
	doc, keys := document(t, r.stdout)
	if strings.Join(keys, " ") != doctorKeys || doc["ok"] != false || doc["error"] != "1 check failed" || len(checks(t, doc)) != 12 {
		t.Fatalf("%v", doc)
	}
	// Not even the configuration or cache directory was created.
	if after := tree(t, m.base); after != before {
		t.Fatalf("doctor wrote something:\n%s\n---\n%s", before, after)
	}

	// A configuration, a service with both models, and an index: status 0.
	if err := os.WriteFile(configFile, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, m.run("", "index", "--quiet"), exitOK)
	embeds, tags := srv.Count("/api/embed"), srv.Count("/api/tags")
	before = tree(t, m.base)
	r = m.run("", "doctor", "--json")
	wantStatus(t, r, exitOK)
	doc, keys = document(t, r.stdout)
	if strings.Join(keys, " ") != doctorKeys || doc["ok"] != true || doc["error"] != "" || doc["version"] != 1.0 || doc["command"] != "doctor" {
		t.Fatalf("%v", doc)
	}
	cs := checks(t, doc)
	for _, name := range []string{"runtime", "configuration", "folder", "index", "disk", "local service", "chat model", "embedding model"} {
		if cs[name]["status"] != "ok" {
			t.Errorf("%s: %v", name, cs[name])
		}
	}
	// pdftotext is the one part this machine may lack, and that is a warning.
	if s := cs["pdftotext"]["status"]; s != "ok" && s != "warn" {
		t.Errorf("pdftotext: %v", cs["pdftotext"])
	}
	if r.stderr != "" {
		t.Errorf("standard error: %q", r.stderr)
	}
	r = m.run("", "doctor")
	wantStatus(t, r, exitOK)
	if !strings.HasSuffix(r.stdout, " 0 fail, 0 skip\n") || !strings.Contains(r.stdout, "ok    embedding model  nomic-embed-text (local)") || r.stderr != "" {
		t.Fatalf("stdout:\n%s\nstderr: %s", r.stdout, r.stderr)
	}
	// Read-only: the index file, every file in the folder, the
	// configuration, and everything next to them are byte for byte the same.
	if after := tree(t, m.base); after != before {
		t.Fatalf("doctor changed the disk:\n%s\n---\n%s", before, after)
	}
	// It asked the service for its model list, once a run, and sent no text.
	if got := srv.Count("/api/tags") - tags; got != 2 {
		t.Errorf("%d model list requests in two runs", got)
	}
	if srv.Count("/api/embed") != embeds || srv.Count("/api/chat") != 0 {
		t.Error("doctor sent text to the model service")
	}

	// The statuses a script tests.
	wantStatus(t, m.run("", "doctor", "--bogus"), exitUsage)
	wantStatus(t, m.run("", "doctor", "notes"), exitUsage)
	wantStatus(t, m.run("", "doctor", "--folder", filepath.Join(m.base, "gone")), exitFailure)
	if r := m.run("", "doctor", "--help"); r.status != exitOK || r.stdout != "" || !strings.Contains(r.stderr, "idxr doctor [flags]") {
		t.Fatalf("--help: %d %q %s", r.status, r.stdout, r.stderr)
	}
	if r := m.run("", "--help"); !strings.Contains(r.stderr, "idxr doctor [flags]") {
		t.Errorf("the main help does not list doctor:\n%s", r.stderr)
	}
}

// add-doctor-command 1.3: a signal while the model service probe waits
// cancels it; the status is 128 plus the signal number.
func TestHeadlessDoctorInterrupted(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	defer close(srv.Release)
	srv.BlockTags = true
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
	})
	for _, c := range []struct {
		signal syscall.Signal
		status int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}} {
		calls := srv.Count("/api/tags")
		p := m.start("", "doctor", "--json")
		until(t, "the model list request", func() bool { return srv.Count("/api/tags") > calls })
		sent := time.Now()
		if err := p.cmd.Process.Signal(c.signal); err != nil {
			t.Fatal(err)
		}
		r := m.wait(p)
		wantStatus(t, r, c.status)
		if waited := time.Since(sent); waited > 2*time.Second {
			t.Errorf("%v: the probe ran on for %s after the signal", c.signal, waited)
		}
		doc, _ := document(t, r.stdout)
		cs := checks(t, doc)
		if doc["ok"] != false || doc["error"] != "Interrupted." || cs["disk"] == nil || cs["local service"] != nil {
			t.Fatalf("%v: %v", c.signal, doc)
		}
		if strings.TrimSpace(r.stderr) != "idxr: Interrupted." {
			t.Fatalf("%v: standard error %q", c.signal, r.stderr)
		}
	}
}

// add-doctor-command 4.1: the doctor section of the README runs as written,
// and what it shows is the form the program writes.
func TestReadmeDoctorSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Checking the machine\n")
	if !found {
		t.Fatal("the README has no doctor section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := func(lang string) []string {
		var out []string
		rest := section
		for {
			_, after, ok := strings.Cut(rest, "```"+lang+"\n")
			if !ok {
				return out
			}
			body, tail, _ := strings.Cut(after, "```")
			out = append(out, strings.TrimSpace(body))
			rest = tail
		}
	}

	srv := llmtest.NewServer(llmtest.ChatModel("llama3.2", 10))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "llama3.2"
		c.Local.URL = srv.URL
	})
	if err := os.Symlink(m.bin, filepath.Join(m.base, "idxr")); err != nil {
		t.Fatal(err)
	}
	commands := blocks("sh")
	if len(commands) != 3 {
		t.Fatalf("found %d commands in the section", len(commands))
	}
	outputs := map[string]string{}
	for _, command := range commands {
		cmd := exec.Command("sh", "-c", command)
		cmd.Env, cmd.Dir = m.env, m.base
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Errorf("%s\n  failed: %v\n%s%s", command, err, stdout.String(), stderr.String())
		}
		outputs[command] = stdout.String()
	}

	// The text example has the lines of a real report: the twelve checks in
	// order, in the same columns, then the summary.
	name := func(line string) string {
		if len(line) < 23 {
			return line
		}
		return line[:23]
	}
	var shown, real []string
	for _, line := range strings.Split(blocks("text")[0], "\n") {
		if !strings.HasPrefix(line, "      hint ") {
			shown = append(shown, line)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(outputs["./idxr doctor"]), "\n") {
		if !strings.HasPrefix(line, "      hint ") {
			real = append(real, line)
		}
	}
	if len(shown) != 13 || len(real) != 13 {
		t.Fatalf("README shows %d lines, the program writes %d:\n%s", len(shown), len(real), outputs["./idxr doctor"])
	}
	for i := range real[:12] {
		// Past the status, the name and its column are the same.
		if name(shown[i])[6:] != name(real[i])[6:] {
			t.Errorf("line %d: README %q, program %q", i+1, name(shown[i]), name(real[i]))
		}
		switch status := strings.TrimSpace(shown[i][:6]); status {
		case "ok", "warn", "fail", "skip":
		default:
			t.Errorf("line %d: README shows the status %q", i+1, status)
		}
	}
	if !strings.HasSuffix(real[12], " skip") || !strings.HasSuffix(shown[12], " skip") || !strings.Contains(shown[12], " ok, ") {
		t.Errorf("summary: README %q, program %q", shown[12], real[12])
	}

	// The JSON example has the keys the program writes, at both levels.
	examples := blocks("json")
	if len(examples) != 1 {
		t.Fatalf("found %d JSON examples", len(examples))
	}
	realDoc, realKeys := document(t, outputs["./idxr doctor --json"])
	shownDoc, shownKeys := document(t, examples[0]+"\n")
	if strings.Join(realKeys, " ") != strings.Join(shownKeys, " ") || strings.Join(realKeys, " ") != doctorKeys {
		t.Errorf("program writes %v, README shows %v", realKeys, shownKeys)
	}
	checks(t, realDoc) // checks the key set of every check
	checks(t, shownDoc)
}

// The config command as a process, with the real environment: a machine
// with no configuration is configured, checked, and used without a terminal.
func TestHeadlessConfig(t *testing.T) {
	m := newMachine(t, fixtureNotes(t), nil)
	configFile := filepath.Join(m.base, "config", "idxr", "config.json")
	if err := os.RemoveAll(filepath.Dir(configFile)); err != nil {
		t.Fatal(err)
	}

	r := m.run("", "config")
	wantStatus(t, r, exitFailure)
	if !strings.HasSuffix(r.stdout, "\nnot usable\n") || !strings.Contains(r.stderr, "IDXR_FOLDER") {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	r = m.run("", "index")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr config set") {
		t.Fatalf("%s", r.stderr)
	}
	if _, err := os.Lstat(configFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the configuration was created: %v", err)
	}

	// The folder comes from the environment, the rest from flags.
	plain := m.env
	m.env = append(append([]string{}, plain...), "IDXR_FOLDER="+m.notes, "IDXR_CHAT=")
	r = m.run("", "config", "set", "--search", "keyword", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["ok"] != true || doc["written"] != true || doc["path"] != configFile || r.stderr != "" {
		t.Fatalf("%v %q", doc, r.stderr)
	}
	info, err := os.Stat(configFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	m.env = plain
	r = m.run("", "config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "folder         "+m.notes+"\n") || !strings.HasSuffix(r.stdout, "\nok\n") || r.stderr != "" {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	wantStatus(t, m.run("", "index", "--quiet"), exitOK)
	r = m.run("", "ask", "--json", "pricing")
	if r.status != exitOK && r.status != exitNoPassage && r.status != exitFailure {
		t.Fatalf("status %d: %s", r.status, r.stderr)
	}
	document(t, r.stdout)

	// A variable changes a command and not the file.
	saved, _ := os.ReadFile(configFile)
	m.env = append(append([]string{}, plain...), "IDXR_FOLDER="+filepath.Join(m.base, "gone"))
	wantStatus(t, m.run("", "index"), exitFailure)
	wantStatus(t, m.run("", "config"), exitFailure)
	wantStatus(t, m.run("", "config", "set"), exitFailure)
	if now, _ := os.ReadFile(configFile); string(now) != string(saved) {
		t.Fatalf("the file changed:\n%s", now)
	}
	// Usage errors and help, through main.
	m.env = plain
	wantStatus(t, m.run("", "config", "--bogus"), exitUsage)
	wantStatus(t, m.run("", "config", "set", "extra"), exitUsage)
	r = m.run("", "config", "set", "--help")
	wantStatus(t, r, exitOK)
	if r.stdout != "" || !strings.Contains(r.stderr, "IDXR_REMOTE_EMBED_MODEL") {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	r = m.run("", "--help")
	if !strings.Contains(r.stderr, "idxr config set [flags]") {
		t.Fatalf("the main help does not list the command:\n%s", r.stderr)
	}
}

// The configuration section of the README is held to the program: its
// commands run, its examples have the program's lines and keys, and its
// table lists every variable and flag.
func TestReadmeConfigSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Configuration\n")
	if !found {
		t.Fatal("the README has no configuration section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := func(lang string) []string {
		var out []string
		rest := section
		for {
			_, after, ok := strings.Cut(rest, "```"+lang+"\n")
			if !ok {
				return out
			}
			body, tail, _ := strings.Cut(after, "```")
			out = append(out, strings.TrimSpace(body))
			rest = tail
		}
	}

	m := newMachine(t, fixtureNotes(t), nil)
	if err := os.Symlink(m.bin, filepath.Join(m.base, "idxr")); err != nil {
		t.Fatal(err)
	}
	commands := blocks("sh")
	if len(commands) != 3 {
		t.Fatalf("found %d commands in the section", len(commands))
	}
	outputs := map[string]string{}
	for _, command := range commands {
		cmd := exec.Command("sh", "-c", command)
		cmd.Env, cmd.Dir = m.env, m.base
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Errorf("%s\n  failed: %v\n%s%s", command, err, stdout.String(), stderr.String())
		}
		outputs[command] = stdout.String()
	}

	// The text example has the lines of the program, label for label, and
	// the same values past the paths of this machine.
	texts := blocks("text")
	if len(texts) != 2 {
		t.Fatalf("found %d text examples", len(texts))
	}
	shown := strings.Split(texts[0], "\n")
	real := strings.Split(strings.TrimSpace(outputs["./idxr config"]), "\n")
	if len(shown) != len(real) {
		t.Fatalf("README shows %d lines, the program writes %d:\n%s", len(shown), len(real), outputs["./idxr config"])
	}
	for i := range real {
		label, _, _ := strings.Cut(real[i], " ")
		if label == "configuration" || label == "folder" || label == "workspaces" {
			// The paths are this machine's; the label and the name are not.
			n := 15
			if label == "workspaces" {
				n = len("workspaces     default  ")
			}
			if !strings.HasPrefix(shown[i], real[i][:n]) {
				t.Errorf("line %d: README %q, program %q", i+1, shown[i], real[i])
			}
			continue
		}
		if shown[i] != real[i] {
			t.Errorf("line %d: README %q, program %q", i+1, shown[i], real[i])
		}
	}
	// The warning example is the sentence the program writes.
	cfg := config.Default()
	cfg.Folder, cfg.Chat.Backend, cfg.Remote.URL = "/home/you/notes", config.ChatRemote, "https://api.example.com/v1"
	if want := "idxr: " + remoteWarning(cfg); texts[1] != want {
		t.Errorf("README shows\n%s\nthe program writes\n%s", texts[1], want)
	}

	// The JSON example has the keys the program writes, at every level.
	examples := blocks("json")
	if len(examples) != 1 {
		t.Fatalf("found %d JSON examples", len(examples))
	}
	var keysOf func(prefix string, v any, out *[]string)
	keysOf = func(prefix string, v any, out *[]string) {
		if m, ok := v.(map[string]any); ok {
			for k, v := range m {
				*out = append(*out, prefix+k)
				keysOf(prefix+k+".", v, out)
			}
		}
	}
	realDoc, _ := document(t, outputs["./idxr config --json"])
	shownDoc, _ := document(t, examples[0]+"\n")
	var realKeys, shownKeys []string
	keysOf("", realDoc, &realKeys)
	keysOf("", shownDoc, &shownKeys)
	sort.Strings(realKeys)
	sort.Strings(shownKeys)
	if strings.Join(realKeys, " ") != strings.Join(shownKeys, " ") {
		t.Errorf("program writes %v\nREADME shows %v", realKeys, shownKeys)
	}

	// The table has a row for every variable, with its flag.
	for i, name := range config.EnvNames() {
		row := "| `" + name + "` | `--" + configFlags[i].name + "` |"
		if !strings.Contains(section, row) {
			t.Errorf("the table lacks the row %s", row)
		}
	}
	// The set example wrote what it says.
	saved, _, err := config.Load(filepath.Join(m.base, "config", "idxr", "config.json"))
	if err != nil || saved.Chat.Backend != config.ChatLocal || saved.Chat.LocalModel != "llama3.2" || saved.Folder != m.notes {
		t.Fatalf("%+v %v", saved, err)
	}
}

// watch-mode 2.5: the real binary watching, stopped by real signals: while
// idle, during a run, and by a second signal while a run is stopping.
func TestHeadlessWatch(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, func(dir string) {
		os.WriteFile(filepath.Join(dir, "pricing.md"), []byte(pricingNote), 0o644)
	}, func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})

	// Idle: SIGINT exits 130 with the stopped event last.
	p := m.start("", "watch", "--json")
	until(t, "the first run", func() bool { return strings.Count(p.stdout.String(), `"event":"run"`) == 1 })
	if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	r := m.wait(p)
	wantStatus(t, r, 130)
	if got := eventNames(events(t, r.stdout)); strings.Join(got, " ") != "ready run stopped" {
		t.Fatalf("events %v\n%s", got, r.stderr)
	}

	// During a run: a change starts a run that blocks on the embedding
	// service; SIGTERM cancels it, reports it, and exits 143.
	p = m.start("", "watch", "--json")
	until(t, "the first run", func() bool { return strings.Count(p.stdout.String(), `"event":"run"`) == 1 })
	srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })
	calls := srv.Count("/api/embed")
	os.WriteFile(filepath.Join(m.notes, "garden.md"), []byte(gardenNote), 0o644)
	until(t, "the embedding request", func() bool { return srv.Count("/api/embed") > calls })
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	r = m.wait(p)
	wantStatus(t, r, 143)
	list := events(t, r.stdout)
	if got := eventNames(list); strings.Join(got, " ") != "ready run run stopped" {
		t.Fatalf("events %v\n%s", got, r.stderr)
	}
	if list[2]["cancelled"] != true || list[2]["error"] == "" {
		t.Fatalf("cancelled run %v", list[2])
	}
	if !strings.Contains(r.stderr, "Indexing was cancelled. The previous index is still in use") {
		t.Fatalf("%s", r.stderr)
	}
	// The previous index still answers.
	srv.Set(func(s *llmtest.Server) { s.BlockEmbed = false })
	r = m.run("", "ask", "--no-index", "--quiet", "what is the pricing floor")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "pricing.md lines") {
		t.Fatalf("answer after the cancel:\n%s", r.stdout)
	}
	srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })

	// Two signals during a run: status 130 and nothing hangs. The direct
	// immediate-exit path of the second signal is proved separately by
	// TestSecondSignalEndsTheProcessAtOnce.
	os.WriteFile(filepath.Join(m.notes, "bread.md"), []byte(gardenNote), 0o644)
	calls = srv.Count("/api/embed")
	p = m.start("", "watch")
	until(t, "the embedding request", func() bool { return srv.Count("/api/embed") > calls })
	p.cmd.Process.Signal(syscall.SIGINT)
	p.cmd.Process.Signal(syscall.SIGINT)
	r = m.wait(p)
	if r.status != 130 {
		t.Fatalf("status %d\n%s", r.status, r.stderr)
	}
	srv.Set(func(s *llmtest.Server) { s.BlockEmbed = false })
}

// watch-mode 2.6: the commands of the README's watch section run as written,
// and its JSON examples have the keys the program writes.
func TestReadmeWatchSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Watching a folder\n")
	if !found {
		t.Fatal("the README has no watch section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := func(lang string) []string {
		var out []string
		rest := section
		for {
			_, after, ok := strings.Cut(rest, "```"+lang+"\n")
			if !ok {
				return out
			}
			body, tail, _ := strings.Cut(after, "```")
			out = append(out, strings.TrimSpace(body))
			rest = tail
		}
	}
	m := newMachine(t, fixtureNotes(t), nil)
	if err := os.Symlink(m.bin, filepath.Join(m.base, "idxr")); err != nil {
		t.Fatal(err)
	}
	commands := blocks("sh")
	if len(commands) != 2 {
		t.Fatalf("found %d commands", len(commands))
	}
	outputs := map[string]string{}
	for _, command := range commands {
		cmd := exec.Command("sh", "-c", "exec "+command)
		cmd.Env, cmd.Dir = m.env, m.base
		var stdout, stderr syncBuffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		until(t, command+" to run once", func() bool { return strings.Contains(stderr.String(), "idxr: Indexed ") })
		cmd.Process.Signal(syscall.SIGINT)
		err := cmd.Wait()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 130 {
			t.Errorf("%s: %v\n%s", command, err, stderr.String())
		}
		if !strings.Contains(stderr.String(), "idxr: watching ") {
			t.Errorf("%s: no start line\n%s", command, stderr.String())
		}
		outputs[command] = stdout.String()
	}
	if outputs["./idxr watch"] != "" {
		t.Errorf("text mode wrote %q", outputs["./idxr watch"])
	}
	real := events(t, outputs["./idxr watch --json"])
	shown := blocks("json")
	if len(shown) != 3 || len(real) != 3 {
		t.Fatalf("README %d examples, program %d events", len(shown), len(real))
	}
	for i := range shown {
		var ev map[string]any
		if err := json.Unmarshal([]byte(shown[i]), &ev); err != nil {
			t.Fatalf("%v: %s", err, shown[i])
		}
		if a, b := strings.Join(keysOf(ev), " "), strings.Join(keysOf(real[i]), " "); a != b || ev["event"] != real[i]["event"] {
			t.Errorf("event %d: README %s (%v), program %s (%v)", i, a, ev["event"], b, real[i]["event"])
		}
	}
	for _, want := range []string{"5 minutes", "half a second", "idxr cache remove", "130 or 143", "fs.inotify.max_user_watches"} {
		if !strings.Contains(section, want) {
			t.Errorf("the section lacks %q", want)
		}
	}
	whole := string(readme)
	for _, want := range []string{
		"With `--json`, each command except `watch` writes exactly one document",
		"`index`, `ask`, `doctor`, and `watch` take only `--workspace` and `--folder`",
		"`index`, `ask`,\n`related`, `doctor`, `config`, `contents`, and `watch` take `--workspace NAME`",
		"the argument of `index` or `watch`",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("the README lacks %q", want)
		}
	}
}
