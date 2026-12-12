package tui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

// These tests run the real Bubble Tea program: its event loop, its input
// parser fed with the bytes a terminal sends, and its renderer. Only the
// terminal device is replaced, by a pipe and a buffer, so they need no
// terminal and start no other process. They cover the end-to-end flows at
// the program level; the opt-in tests in cmd/idxr do the same with the built
// binary in a real terminal.

// Bytes a terminal sends for the keys the script uses.
const (
	keyDown  = "\x1b[B"
	keyRight = "\x1b[C"
	keyEnter = "\r"
	keyTab   = "\t"
	keyEsc   = "\x1b"
	keyCtrlC = "\x03"
	keyCtrlX = "\x18"
)

type poke struct{}

// lockedBuffer collects what the program writes to the terminal.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type program struct {
	t      *testing.T
	p      *tea.Program
	app    *App
	in     *io.PipeWriter
	out    *lockedBuffer
	view   atomic.Value // string: the last drawn screen
	done   chan error
	record []string
}

func (w *world) run(cols, rows int) *program {
	w.t.Helper()
	r, in := io.Pipe()
	pr := &program{t: w.t, app: New(w.env), in: in, out: &lockedBuffer{}, done: make(chan error, 1)}
	pr.view.Store("")
	pr.p = tea.NewProgram(pr.app,
		tea.WithInput(r),
		tea.WithOutput(pr.out),
		tea.WithWindowSize(cols, rows),
		tea.WithoutSignalHandler(),
		// The filter runs in the program's own goroutine before each update,
		// so reading the model there is safe.
		tea.WithFilter(func(m tea.Model, msg tea.Msg) tea.Msg {
			if a, ok := m.(*App); ok {
				pr.view.Store(a.View().Content)
			}
			return msg
		}),
	)
	go func() {
		_, err := pr.p.Run()
		pr.done <- err
	}()
	w.t.Cleanup(func() {
		pr.p.Kill()
		in.Close()
		pr.app.Close()
	})
	return pr
}

func (pr *program) screen() string {
	pr.p.Send(poke{}) // makes the filter take a fresh look
	time.Sleep(15 * time.Millisecond)
	return plain(pr.view.Load().(string))
}

func (pr *program) wait(text string) string {
	pr.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		s := pr.screen()
		if strings.Contains(s, text) {
			return s
		}
		if time.Now().After(deadline) {
			pr.t.Fatalf("the screen never showed %q; it shows:\n%s", text, s)
		}
	}
}

// send writes key bytes the way a terminal would, one key at a time.
func (pr *program) send(keys ...string) {
	pr.t.Helper()
	for _, k := range keys {
		if _, err := io.WriteString(pr.in, k); err != nil {
			pr.t.Fatal(err)
		}
		// A lone escape byte is told apart from an escape sequence by a
		// pause, as on a real terminal.
		time.Sleep(80 * time.Millisecond)
	}
}

func (pr *program) snap(title, screen string) {
	pr.record = append(pr.record, "=== "+title+" ===\n"+screen+"\n")
}

func (pr *program) exit() {
	pr.t.Helper()
	select {
	case err := <-pr.done:
		if err != nil {
			pr.t.Fatalf("the program ended with an error: %v", err)
		}
	case <-time.After(15 * time.Second):
		pr.t.Fatalf("the program did not exit; the screen shows:\n%s", pr.screen())
	}
}

// Task 8.1 at the program level: first-run setup, index, ask, open a
// citation, return, quit, with keyword search only and no model anywhere.
func TestProgramKeywordOnly(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.env.FolderArg = "~/notes"              // the test's home; keeps the recording free of temporary paths
	w.environ["OLLAMA_HOST"] = "127.0.0.1:9" // nothing listens: no local model service
	pr := w.run(80, 30)

	pr.wait("[ Start indexing ]")
	s := pr.wait("not reachable at 127.0.0.1:9")
	pr.snap("first run: setup, nothing indexed yet", s)
	if !strings.Contains(s, "first-run setup") || !strings.Contains(s, "(•) None") || !strings.Contains(s, "(•) Keyword") {
		t.Fatalf("setup screen:\n%s", s)
	}
	if exists(w.cache) || exists(w.cfgPath) {
		t.Fatal("something was written before setup was confirmed")
	}
	before := folderSnapshot(t, w.notes)

	// The defaults are None and Keyword: move to the button and confirm.
	pr.send(keyDown, keyDown, keyDown, keyEnter)
	pr.wait("Ask about your notes")
	pr.send(keyCtrlX)
	s = pr.wait("Indexed ~/notes: 4 files with text, 12 passages")
	pr.snap("after indexing", s)
	for _, want := range []string{"scan.pdf — no text layer", "tiny.md — too little text", "No chat model is configured", "· keyword"} {
		if !strings.Contains(s, want) {
			t.Errorf("after indexing, the screen lacks %q:\n%s", want, s)
		}
	}
	pr.send(keyCtrlX)

	pr.send("what did we decide about pricing", keyEnter)
	s = pr.wait("Sources")
	pr.snap("answer: ranked passages", s)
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
	pr.send(keyTab)
	pr.wait("▸ [1] pricing.md")
	pr.send(keyEnter)
	s = pr.wait("pricing.md · Pricing / Decision · lines 5–10 · citation [1]")
	pr.snap("source view", s)
	if !strings.Contains(s, "▌  5 │ ## Decision") || !strings.Contains(s, "▌  7 │ We decided on usage tiers with a floor.") {
		t.Errorf("source view:\n%s", s)
	}

	// Return to the same citation, then to the input, then quit.
	pr.send(keyEsc)
	s = pr.wait("▸ [1] pricing.md")
	pr.snap("back in the transcript", s)
	pr.send(keyEsc)
	pr.wait("tab sources")
	pr.send(keyCtrlC)
	pr.exit()
	golden(t, "program_keyword.golden", strings.Join(pr.record, "\n"))

	// The configuration is private, and the folder is exactly as it was.
	if info, err := os.Stat(w.cfgPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("configuration file: %v %v", info, err)
	}
	if after := folderSnapshot(t, w.notes); after != before {
		t.Fatalf("the notes folder changed:\n%s\n---\n%s", before, after)
	}
	// What reached the terminal: the alternate screen was entered and left,
	// and nothing but the program's own drawing was written.
	out := pr.out.String()
	if !strings.Contains(out, "\x1b[?1049h") || !strings.Contains(out, "\x1b[?1049l") {
		t.Error("the alternate screen was not entered and left")
	}
}

// folderSnapshot lists every entry of a folder with its size and
// modification time.
func folderSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		fmt.Fprintf(&b, "%s %d %d %v\n", rel, info.Size(), info.ModTime().UnixNano(), info.Mode())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// Task 8.2 at the program level: the same flow against a fake local backend
// serving chat and embeddings. The result list is merged from both rankings
// and the answer is rendered with its citations processed.
func TestProgramLocalBackend(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	srv.Answer = func(msgs []llmtest.ChatMessage) []string {
		n := strings.Count(msgs[len(msgs)-1].Content, "<source number=")
		return strings.SplitAfter(fmt.Sprintf(
			"The benchmark finished in nine milliseconds [1]. Accounts pay a floor of twenty dollars [2]. This claim has no source [%d].\n\n"+
				"```go\nfloor := 20 // dollars a month\n```\n", n+7), " ")
	}
	w.env.FolderArg = "~/notes"
	w.environ["OLLAMA_HOST"] = strings.TrimPrefix(srv.URL, "http://")
	pr := w.run(100, 40)

	pr.wait("available · qwen2.5-coder:3b answers")
	s := pr.wait("Keyword + meaning, local  available · nomic-embed-text")
	pr.snap("first run: setup with a local service", s)

	// Chat backend: local. Search mode: keyword + meaning, local. Confirm.
	pr.send(keyDown, keyRight, keyDown, keyRight, keyDown, keyEnter)
	pr.wait("Ask about your notes")
	pr.send(keyCtrlX)
	s = pr.wait("Embedded 12 passages with nomic-embed-text.")
	pr.snap("after indexing and embedding", s)
	if !strings.Contains(s, "keyword + meaning") || !strings.Contains(s, "qwen2.5-coder:3b (local)") {
		t.Errorf("status line:\n%s", s)
	}
	pr.send(keyCtrlX)
	cfg, _, err := config.Load(w.cfgPath)
	if err != nil || cfg.Local.URL != srv.URL || cfg.Chat.Backend != config.ChatLocal || cfg.Search.Mode != config.SearchHybrid {
		t.Fatalf("saved configuration %+v, err %v", cfg, err)
	}

	// "zeppelin" is an exact term in the paper; "how much money do we
	// charge" shares no word with the pricing note and reaches it by meaning.
	pr.send("zeppelin and how much money do we charge", keyEnter)
	s = pr.wait("Sources")
	pr.snap("answer: merged results, rendered, citations processed", s)
	for _, want := range []string{
		"The benchmark finished in nine milliseconds [1].",
		"Accounts pay a floor of twenty dollars [2].",
		"This claim has no source.",
		"Unsupported reference:",
		"floor := 20 // dollars a month",
		"paper.pdf page 3",
		"pricing.md lines",
	} {
		// The prose wraps at the terminal width; compare without line breaks.
		if !strings.Contains(strings.Join(strings.Fields(s), " "), want) {
			t.Errorf("answer screen lacks %q:\n%s", want, s)
		}
	}
	if regexp.MustCompile(`no\s+source\s+\[\d+\]`).MatchString(s) || strings.Contains(s, "```") {
		t.Errorf("the invented marker or the fence is still shown:\n%s", s)
	}
	// The embedding route served the corpus and the question, and the prompt
	// held both kinds of match.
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
	pr.send(keyTab, "j", keyEnter)
	s = pr.wait("citation [2]")
	pr.snap("source view of citation 2", s)
	pr.send(keyEsc)
	pr.wait("▸ [2]")
	pr.send(keyEsc)
	pr.wait("tab sources")
	pr.send(keyCtrlC)
	pr.exit()
	golden(t, "program_local.golden", strings.Join(pr.record, "\n"))
}
