package tui

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/llm"
)

var update = flag.Bool("update", false, "rewrite golden files")

// world is an isolated machine for one test: a home directory holding a
// notes folder, and separate configuration and cache directories.
type world struct {
	t       *testing.T
	home    string
	notes   string
	cfgPath string
	cache   string
	environ map[string]string
	env     Env

	// The fake keyring: one entry per account name.
	mu        sync.Mutex
	keyring   map[string]*llm.MemorySecrets
	noKeyring bool

	// ticks counts the frames the program asked for. The real ticker is
	// off: a test sends motionTickMsg itself, so no frame depends on a
	// clock.
	ticks atomic.Int64
}

// storedKey returns the key held under a keyring account.
func (w *world) storedKey(account string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.keyring[account]; s != nil {
		return s.Value
	}
	return ""
}

// accounts lists the keyring accounts that hold a key.
func (w *world) accounts() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for name, s := range w.keyring {
		if s.Value != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// newWorld copies the fixture folder to ~/notes of a temporary home, so the
// folder is shown as "~/notes" and golden files do not depend on the machine.
func newWorld(t *testing.T) *world {
	t.Helper()
	base := t.TempDir()
	w := &world{
		t:       t,
		home:    filepath.Join(base, "home"),
		cfgPath: filepath.Join(base, "config", "idxr", "config.json"),
		cache:   filepath.Join(base, "cache", "idxr"),
		keyring: map[string]*llm.MemorySecrets{},
		environ: map[string]string{},
	}
	w.notes = filepath.Join(w.home, "notes")
	if err := os.MkdirAll(w.notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(w.notes, os.DirFS("../../testdata/notes")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", w.home)
	w.env = Env{
		// OCR is pinned unavailable, so the fixtures read the same on a
		// machine with tesseract.
		OCR:        extract.NoOCR(),
		ConfigPath: w.cfgPath,
		CacheBase:  w.cache,
		// Under the home directory, as on a real machine, so a line that
		// names the session store reads "~/.local/state/idxr/sessions.db"
		// and not a temporary path.
		StateDir: filepath.Join(w.home, ".local", "state", "idxr"),
		Getenv:   func(k string) string { return w.environ[k] },
		SecretsFor: func(account string) llm.SecretStore {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.noKeyring {
				return &llm.MemorySecrets{Unavailable: true}
			}
			if w.keyring[account] == nil {
				w.keyring[account] = &llm.MemorySecrets{}
			}
			return &lockedSecrets{mu: &w.mu, s: w.keyring[account]}
		},
		Tick: func(time.Duration, func(time.Time) tea.Msg) tea.Cmd {
			w.ticks.Add(1)
			return nil
		},
	}
	return w
}

// lockedSecrets guards a fake keyring entry, which the program reads from
// its own goroutines.
type lockedSecrets struct {
	mu *sync.Mutex
	s  *llm.MemorySecrets
}

func (l *lockedSecrets) Get() (string, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.s.Get() }
func (l *lockedSecrets) Set(k string) error   { l.mu.Lock(); defer l.mu.Unlock(); return l.s.Set(k) }
func (l *lockedSecrets) Delete() error        { l.mu.Lock(); defer l.mu.Unlock(); return l.s.Delete() }

func needPdftotext(t *testing.T) {
	t.Helper()
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
}

// setFolder makes folder the configuration's only workspace, active, as the
// setup screen saves it.
func setFolder(cfg *config.Config, folder string) {
	cfg.Workspaces = []config.Workspace{{Name: config.DefaultWorkspace, Folder: folder}}
	cfg.Active = config.DefaultWorkspace
	cfg.Folder = folder
}

// configure writes a configuration for the notes folder, changed by fn.
func (w *world) configure(fn func(*config.Config)) config.Config {
	w.t.Helper()
	cfg := config.Default()
	setFolder(&cfg, w.notes)
	if fn != nil {
		fn(&cfg)
	}
	if err := config.Save(w.cfgPath, cfg); err != nil {
		w.t.Fatal(err)
	}
	return cfg
}

func (w *world) write(rel, content string) {
	w.t.Helper()
	p := filepath.Join(w.notes, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// harness drives the program model the way Bubble Tea does: messages go to
// Update one at a time, and every command runs in its own goroutine and
// feeds its result back.
type harness struct {
	t    *testing.T
	app  *App
	msgs chan tea.Msg
	quit bool
}

func (w *world) start(width, height int) *harness {
	w.t.Helper()
	h := &harness{t: w.t, app: New(w.env), msgs: make(chan tea.Msg, 4096)}
	w.t.Cleanup(h.app.Close)
	h.run(h.app.Init())
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
	return h
}

func (h *harness) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		if msg := cmd(); msg != nil {
			h.msgs <- msg
		}
	}()
}

func (h *harness) send(msg tea.Msg) {
	switch m := msg.(type) {
	case tea.BatchMsg:
		for _, c := range m {
			h.run(c)
		}
		return
	case tea.QuitMsg:
		h.quit = true
		return
	}
	_, cmd := h.app.Update(msg)
	h.run(cmd)
}

// until processes messages until cond holds.
func (h *harness) until(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for !cond() {
		select {
		case msg := <-h.msgs:
			h.send(msg)
		case <-deadline:
			h.t.Fatalf("timed out waiting for %s; screen:\n%s", what, h.screen())
		}
	}
}

// settle processes messages until none arrives for a short while.
func (h *harness) settle() {
	for {
		select {
		case msg := <-h.msgs:
			h.send(msg)
		case <-time.After(60 * time.Millisecond):
			return
		}
	}
}

func (h *harness) untilScreen(text string) {
	h.t.Helper()
	h.until("screen to show "+text, func() bool { return strings.Contains(h.screen(), text) })
}

func (h *harness) untilChat() {
	h.t.Helper()
	h.until("the chat screen", func() bool { return h.app.screen == scrChat })
}

// key builds a key press from its name.
func key(name string) tea.KeyPressMsg {
	special := map[string]rune{
		"enter": tea.KeyEnter, "tab": tea.KeyTab, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown,
		"left": tea.KeyLeft, "right": tea.KeyRight, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
		"backspace": tea.KeyBackspace, "home": tea.KeyHome, "end": tea.KeyEnd,
	}
	if code, ok := special[name]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	if name == "space" {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	// alt+ goes before a key of any kind: alt+enter, alt+ctrl+j, alt+b.
	if rest, ok := strings.CutPrefix(name, "alt+"); ok {
		k := key(rest)
		k.Mod |= tea.ModAlt
		k.Text = "" // a key held with alt types nothing
		return k
	}
	if rest, ok := strings.CutPrefix(name, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: []rune(rest)[0], Mod: tea.ModCtrl}
	}
	r := []rune(name)
	return tea.KeyPressMsg{Code: r[0], Text: name}
}

// keys presses the named keys in order.
func (h *harness) keys(names ...string) {
	for _, n := range names {
		h.send(key(n))
	}
}

// typeText types text one character at a time.
func (h *harness) typeText(text string) {
	for _, r := range text {
		if r == ' ' {
			h.send(key("space"))
			continue
		}
		h.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

// ask types a question, submits it, and waits for the answer to finish. It
// then leaves the model still, so a screen read after it is the settled one:
// the test seam never runs a real tick, and the default motion would
// otherwise leave the marker on its first fade frame.
func (h *harness) ask(question string) *exchange {
	h.t.Helper()
	h.typeText(question)
	h.keys("enter")
	h.until("the answer to "+question, func() bool { return !h.app.asking })
	h.frames()
	return h.lastExchange()
}

// lastExchange is the last question of the transcript: the notices the tool
// adds after it, such as the line that says the conversation is kept, are
// not exchanges.
func (h *harness) lastExchange() *exchange {
	h.t.Helper()
	for i := len(h.app.tr.items) - 1; i >= 0; i-- {
		if !h.app.tr.items[i].notice {
			return h.app.tr.items[i]
		}
	}
	h.t.Fatal("the transcript holds no question")
	return nil
}

// raw is the screen as the program draws it, with escape sequences.
func (h *harness) raw() string { return h.app.View().Content }

// screen is the screen as text: escape sequences removed and trailing spaces
// trimmed.
func (h *harness) screen() string { return plain(h.raw()) }

// eventText is the event panel as text, whether or not it is on screen.
func (h *harness) eventText() string {
	was := h.app.showEvents
	h.app.showEvents = true
	defer func() { h.app.showEvents = was }()
	return plain(strings.Join(h.app.eventPanel(), "\n"))
}

// eventNotes is the event log's notes as text, one per line.
func (h *harness) eventNotes() string {
	var b strings.Builder
	for _, n := range h.app.events.notes {
		b.WriteString(n.text)
		b.WriteString("\n")
	}
	return b.String()
}

func plain(s string) string {
	lines := strings.Split(stripANSI(s), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// golden compares got with a golden file, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from the golden file.\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

// checkWidth fails when any line of the screen is wider than the terminal.
func checkWidth(t *testing.T, screen string, w int) {
	t.Helper()
	for i, l := range strings.Split(screen, "\n") {
		if n := width(l); n > w {
			t.Errorf("line %d is %d columns wide, terminal is %d: %q", i+1, n, w, l)
		}
	}
}

// confirmSetup waits for machine detection to finish, moves to the confirm
// button, and presses it. Detection runs again when the endpoint changes, and
// the button is not active while it runs.
func (h *harness) confirmSetup() {
	h.t.Helper()
	h.until("machine detection", func() bool { return h.app.setup.det.Done })
	for h.app.setup.row != rowConfirm {
		h.keys("down")
	}
	h.until("machine detection", func() bool { return h.app.setup.det.Done })
	h.keys("enter")
}
