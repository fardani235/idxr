package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// Env is everything the interface takes from outside, so tests can replace
// each part.
type Env struct {
	// ConfigPath is the configuration file.
	ConfigPath string
	// CacheBase overrides the directory indexes are kept in.
	CacheBase string
	// SecretsFor overrides the operating system keyring. It returns the store
	// for one keyring account.
	SecretsFor func(account string) llm.SecretStore
	// Getenv reads the environment; nil means no environment.
	Getenv func(string) string
	// Detect overrides machine detection for the setup screen.
	Detect Detector
	// FolderArg is a folder given on the command line.
	FolderArg string
	// ForceSetup opens the setup screen even when a configuration exists.
	ForceSetup bool
	// PDF runs pdftotext.
	PDF extract.PDFExtractor
}

// secrets returns the keyring entry for the configured endpoint. The entry
// is named after the endpoint's host, so a key is only ever found for the
// host it was entered for. It is nil when the endpoint address is unusable.
func (e Env) secrets(cfg config.Config) llm.SecretStore {
	account := cfg.KeyringAccount()
	if account == "" {
		return nil
	}
	if e.SecretsFor != nil {
		return e.SecretsFor(account)
	}
	return llm.NewOSKeyring(cfg.Credential.KeyringService, account)
}

// backends are the model clients a configuration asks for. chat is nil when
// no model writes answers; embedder is nil for keyword search.
type backends struct {
	chat     llm.Chat
	embedder index.Embedder
	notes    []note
}

func (e Env) buildBackends(cfg config.Config) backends {
	var b backends
	var local *llm.Local
	var remote *llm.Remote
	needLocal := cfg.Chat.Backend == config.ChatLocal ||
		(cfg.Search.Mode == config.SearchHybrid && cfg.Search.EmbeddingBackend == config.EmbedLocal)
	if needLocal {
		var err error
		if local, err = llm.NewLocal(cfg.Local.URL); err != nil {
			b.notes = append(b.notes, note{noteWarn, "The local model service cannot be used: " + err.Error() + "."})
		}
	}
	if cfg.UsesRemote() {
		key, _ := llm.ResolveKey(e.secrets(cfg), e.Getenv, cfg.Credential.Env)
		var err error
		if remote, err = llm.NewRemote(cfg.Remote.URL, key); err != nil {
			b.notes = append(b.notes, note{noteWarn, "The API endpoint cannot be used: " + err.Error() + ". Open settings with ctrl+s."})
		}
	}
	switch cfg.Chat.Backend {
	case config.ChatLocal:
		if local != nil && cfg.Chat.LocalModel != "" {
			b.chat = local.Chat(cfg.Chat.LocalModel)
		}
	case config.ChatRemote:
		if remote != nil && cfg.Chat.RemoteModel != "" {
			b.chat = remote.Chat(cfg.Chat.RemoteModel)
		}
	}
	if cfg.Search.Mode == config.SearchHybrid {
		switch cfg.Search.EmbeddingBackend {
		case config.EmbedLocal:
			if local != nil {
				b.embedder = local.Embedder(cfg.Search.EmbeddingModel)
			}
		case config.EmbedRemote:
			if remote != nil && cfg.Search.RemoteEmbeddingModel != "" {
				b.embedder = remote.Embedder(cfg.Search.RemoteEmbeddingModel)
			}
		}
	}
	return b
}

// localURLFromEnv returns the local service address a first run starts from.
// OLLAMA_HOST is the variable Ollama's own tools read; it is honoured when it
// names this machine and ignored otherwise, because the local backend never
// talks to another host.
func localURLFromEnv(getenv func(string) string, fallback string) string {
	if getenv == nil {
		return fallback
	}
	v := strings.TrimSpace(getenv("OLLAMA_HOST"))
	if v == "" {
		return fallback
	}
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	// A server bound to every interface is reached through loopback.
	v = strings.Replace(v, "://0.0.0.0", "://127.0.0.1", 1)
	local, err := llm.NewLocal(v)
	if err != nil {
		return fallback
	}
	return local.Address()
}

type screen int

const (
	scrSetup screen = iota
	scrIndexing
	scrChat
	scrSource
	scrFatal
)

type focus int

const (
	focusInput focus = iota
	focusTranscript
)

// App is the Bubble Tea model for the whole program.
type App struct {
	env Env
	th  theme
	md  *markdown
	w   int
	h   int

	screen screen
	fatal  string

	cfg        config.Config
	configured bool
	setup      setupModel

	// The open index.
	rootPath string
	root     *os.Root
	store    *index.Store
	engine   *search.Engine
	be       backends
	files    int
	chunks   int
	mode     search.Mode

	// Indexing.
	idxRun      int
	idxRunning  bool
	idxCancel   context.CancelFunc
	idxEvents   chan tea.Msg
	idxDone     chan struct{}
	idxProgress index.Progress
	idxStopping bool

	// Chat.
	input     textinput.Model
	focus     focus
	tr        transcript
	gen       int
	asking    bool
	cancelAsk context.CancelFunc
	stream    chan streamEvent
	current   *exchange
	pending   []note // shown as a notice when the chat screen next opens
	// egressConfirmed is set when the user has just confirmed the setup
	// screen; the confirmation is then recorded next to the index.
	egressConfirmed bool

	src       sourceView
	srcSeq    int
	srcCancel context.CancelFunc
}

// New returns the program model.
func New(env Env) *App {
	a := &App{env: env, th: newTheme(true), md: &markdown{dark: true}, w: 80, h: 24, tr: newTranscript()}
	a.input = textinput.New()
	a.input.Prompt = "> "
	a.input.Placeholder = "Ask about your notes"
	a.input.CharLimit = 2000
	a.input.Focus()
	return a
}

// Init loads the configuration and routes: no configuration opens setup, and
// nothing is indexed until the user confirms; a configuration goes to
// indexing and then chat.
func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor}
	cfg, exists, err := config.Load(a.env.ConfigPath)
	if err != nil {
		a.fail("The configuration file cannot be used.\n\n" + safetext.Display(err.Error()) +
			"\n\nFix the file, or delete it to run setup again.")
		return tea.Batch(cmds...)
	}
	folderChanged := false
	if a.env.FolderArg != "" {
		if root, rerr := index.ResolveRoot(a.env.FolderArg); rerr != nil || root != cfg.Folder {
			folderChanged = true
		}
	}
	if !exists {
		cfg.Local.URL = localURLFromEnv(a.env.Getenv, cfg.Local.URL)
	}
	if !exists || a.env.ForceSetup || folderChanged {
		a.cfg, a.configured = cfg, exists
		cmds = append(cmds, a.openSetup(!exists, a.env.FolderArg))
		return tea.Batch(cmds...)
	}
	a.cfg, a.configured = cfg, true
	cmds = append(cmds, a.startIndexing())
	return tea.Batch(cmds...)
}

func (a *App) fail(text string) {
	a.screen, a.fatal = scrFatal, text
}

// Close stops background work and releases the index. Call it after the
// program ends.
func (a *App) Close() {
	a.stopSourceLoad()
	if a.cancelAsk != nil {
		a.cancelAsk()
	}
	if a.idxCancel != nil {
		a.idxCancel()
	}
	if a.idxDone != nil {
		select {
		case <-a.idxDone:
		case <-time.After(5 * time.Second):
		}
	}
	a.closeIndex()
}

func (a *App) closeIndex() {
	if a.store != nil {
		a.store.Close()
		a.store = nil
	}
	if a.root != nil {
		a.root.Close()
		a.root = nil
	}
	a.engine = nil
}

// checkFolder validates a folder choice: it must exist, and it must not
// contain idxr's own cache or configuration directory, because the tool
// never writes inside the indexed folder.
func (a *App) checkFolder(folder string) (string, error) {
	root, err := index.ResolveRoot(folder)
	if err != nil {
		return "", err
	}
	cacheBase, err := index.CacheBase(a.env.CacheBase)
	if err != nil {
		return "", err
	}
	if err := index.CheckOutside(root, cacheBase, filepath.Dir(a.env.ConfigPath)); err != nil {
		return "", err
	}
	return root, nil
}

// openIndex opens the index for the configured folder.
func (a *App) openIndex() (rebuilt bool, err error) {
	a.closeIndex()
	root, err := a.checkFolder(a.cfg.Folder)
	if err != nil {
		return false, err
	}
	cacheBase, _ := index.CacheBase(a.env.CacheBase)
	_, file := index.Location(cacheBase, root)
	if a.root, err = os.OpenRoot(root); err != nil {
		return false, err
	}
	if a.store, rebuilt, err = index.OpenOrRebuild(file); err != nil {
		a.closeIndex()
		return false, err
	}
	a.rootPath = root
	a.useBackends()
	return rebuilt, nil
}

// useBackends builds the model clients for the current configuration and
// points the search engine at them.
func (a *App) useBackends() {
	a.be = a.env.buildBackends(a.cfg)
	a.engine = &search.Engine{Store: a.store, Embedder: a.be.embedder, Options: search.DefaultOptions()}
	a.refreshCounts()
}

func (a *App) refreshCounts() {
	if a.store == nil {
		return
	}
	a.files, a.chunks, _ = a.store.Counts()
	a.mode = search.ModeKeyword
	if usable, _, err := search.VectorState(a.store, a.be.embedder); err == nil && usable {
		a.mode = search.ModeHybrid
	}
}

// --- setup ---

func (a *App) openSetup(first bool, folderArg string) tea.Cmd {
	a.setup = newSetup(a.cfg, first, folderArg)
	a.setup.check = func(folder string) error { _, err := a.checkFolder(folder); return err }
	a.screen = scrSetup
	return a.detect()
}

func (a *App) detect() tea.Cmd {
	a.setup.seq++
	seq := a.setup.seq
	a.setup.det.Done = false
	cfg := a.setup.result()
	cfg.Remote.URL = a.setup.urlValue() // the key is looked up for the endpoint on screen
	detector := a.env.Detect
	if detector == nil {
		detector = a.env.detect
	}
	return func() tea.Msg {
		d := detector(context.Background(), cfg)
		d.RemoteURL = cfg.Remote.URL
		return detectionMsg{seq: seq, d: d}
	}
}

type setupSavedMsg struct {
	cfg  config.Config
	err  error
	note string
}

// save stores the key and writes the configuration. The key goes to the
// keyring and only there: the configuration type has no field for it.
func (a *App) save() tea.Cmd {
	cfg := a.setup.result()
	typed := strings.TrimSpace(a.setup.key.Value())
	uses := a.setup.usesRemote()
	a.setup.key.SetValue("")
	a.setup.saving = true
	env := a.env
	return func() tea.Msg {
		msg := setupSavedMsg{cfg: cfg}
		store := env.secrets(cfg)
		envKey := env.Getenv != nil && strings.TrimSpace(env.Getenv(cfg.Credential.Env)) != ""
		switch {
		case uses && typed != "":
			err := llm.ErrNoKeyring
			if store != nil {
				err = store.Set(typed)
			}
			switch {
			case err == nil:
			case envKey:
				msg.note = "No keyring is available, so the typed key was not stored. The key in " + cfg.Credential.Env + " is used instead."
			default:
				msg.err = fmt.Errorf("the key could not be stored: %v. It is never written to the configuration file. "+
					"Set %s in your environment and start idxr again, or choose options that need no key", err, cfg.Credential.Env)
				return msg
			}
		case uses:
			// A stored key belongs to the endpoint it was entered for.
			if _, source := llm.ResolveKey(store, env.Getenv, cfg.Credential.Env); source == "" {
				msg.err = errors.New("no API key is stored for this endpoint; enter the key")
				return msg
			}
		}
		msg.err = config.Save(env.ConfigPath, cfg)
		return msg
	}
}

func (a *App) setupSaved(msg setupSavedMsg) tea.Cmd {
	a.setup.saving = false
	if msg.err != nil {
		a.setup.errText = safetext.Line(msg.err.Error())
		return nil
	}
	old, was := a.cfg, a.configured
	a.cfg, a.configured = msg.cfg, true
	a.egressConfirmed = true // the user has just seen and confirmed these choices
	if msg.note != "" {
		a.pending = append(a.pending, note{noteWarn, msg.note})
	}
	if !was || old.Folder != a.cfg.Folder || a.store == nil {
		if was && old.Folder != a.cfg.Folder {
			a.tr = newTranscript() // citations of the old folder do not apply
		}
		return a.startIndexing()
	}

	// Same folder: the index is kept and no indexing starts. A new chat
	// backend takes effect at once. A new embedding setup cannot use the
	// stored vectors, so the index is marked as needing a rebuild.
	a.useBackends()
	a.recordEgress()
	if id := a.cfg.EmbeddingIdentity(); id != "" && id != old.EmbeddingIdentity() {
		reason := "the embedding settings changed to " + a.cfg.ActiveEmbeddingModel()
		if err := a.store.MarkStale(reason); err != nil {
			a.pending = append(a.pending, note{noteWarn, "The index could not be marked for a rebuild: " + safetext.Line(err.Error())})
		}
		a.pending = append(a.pending, note{noteWarn, "The index needs a rebuild: " + reason +
			". Meaning-based search is off until then. Press ctrl+r to re-index."})
	} else {
		a.pending = append(a.pending, note{noteInfo, "Settings saved. The index was kept; nothing was re-indexed."})
	}
	a.pending = append(a.pending, a.be.notes...)
	return a.openChat()
}

// --- indexing ---

type indexProgressMsg struct {
	run int
	p   index.Progress
}

type indexDoneMsg struct {
	run     int
	sum     index.Summary
	err     error
	rebuilt bool
}

// startIndexing opens the index and brings it up to date in a goroutine.
// Progress arrives as messages; Update never blocks.
func (a *App) startIndexing() tea.Cmd {
	rebuilt, err := a.openIndex()
	if err != nil {
		return a.backToSetup(safetext.Line(err.Error()))
	}
	a.recordEgress()
	// A configuration that sends data off the machine must have been
	// confirmed in the setup screen on this machine, for this folder. One
	// that was not (a file that was edited, copied in, or planted) is shown
	// in setup first; nothing is sent until the user confirms.
	if id := a.cfg.EgressIdentity(); id != "" {
		confirmed, err := a.store.Meta(index.MetaConfirmedEgress)
		if err != nil || confirmed != id {
			a.closeIndex()
			return a.backToSetup("This configuration sends data off this machine, and that has not been confirmed here. " +
				"Check the choices and confirm them, or change them. Nothing has been sent.")
		}
	}
	a.idxRun++
	run := a.idxRun
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan tea.Msg, 256)
	done := make(chan struct{})
	a.idxCancel, a.idxEvents, a.idxDone = cancel, events, done
	a.idxRunning, a.idxStopping = true, false
	a.idxProgress = index.Progress{Phase: "files"}
	a.screen = scrIndexing

	ix := &index.Indexer{
		Store: a.store, Root: a.root, RootPath: a.rootPath,
		Settings: a.cfg.Settings(), PDF: a.env.PDF, Embedder: a.be.embedder,
		OnProgress: func(p index.Progress) {
			select {
			case events <- indexProgressMsg{run: run, p: p}:
			default: // the interface is behind; a later event supersedes this one
			}
		},
	}
	go func() {
		sum, err := ix.Run(ctx)
		close(done)
		events <- indexDoneMsg{run: run, sum: sum, err: err, rebuilt: rebuilt}
	}()
	return waitIndex(events)
}

// backToSetup opens the setup screen with a message instead of indexing.
func (a *App) backToSetup(message string) tea.Cmd {
	cmd := a.openSetup(!a.configured, "")
	a.setup.errText = message
	return cmd
}

// recordEgress stores, next to the index, what the user has just confirmed
// may leave the machine.
func (a *App) recordEgress() {
	if !a.egressConfirmed || a.store == nil {
		return
	}
	a.egressConfirmed = false
	if err := a.store.SetMeta(index.MetaConfirmedEgress, a.cfg.EgressIdentity()); err != nil {
		a.pending = append(a.pending, note{noteWarn, "The confirmation could not be recorded: " + err.Error()})
	}
}

// waitIndex returns the newest indexing event, skipping progress that has
// already been superseded.
func waitIndex(events chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg := <-events
		for {
			if _, done := msg.(indexDoneMsg); done {
				return msg
			}
			select {
			case next := <-events:
				msg = next
			default:
				return msg
			}
		}
	}
}

func (a *App) indexDone(msg indexDoneMsg) tea.Cmd {
	a.idxRunning = false
	a.idxCancel()
	sum := msg.sum
	if a.engine != nil {
		a.engine.Invalidate()
	}
	a.refreshCounts()

	folder := displayPath(a.rootPath)
	var notes []note
	switch {
	case sum.Cancelled:
		notes = append(notes, note{noteWarn, fmt.Sprintf(
			"Indexing was cancelled. The previous index is still in use, with %s updated before the cancel. Press ctrl+r to finish.",
			plural(sum.Indexed, "file", "files"))})
	case msg.err != nil:
		notes = append(notes, note{noteWarn, "Indexing stopped: " + safetext.Line(msg.err.Error()) + ". The previous index is still in use."})
	default:
		notes = append(notes, note{noteInfo, fmt.Sprintf("Indexed %s: %s with text, %s (%d read, %d unchanged, %d removed).",
			folder, plural(sum.Files, "file", "files"), plural(sum.Chunks, "passage", "passages"),
			sum.Indexed, sum.Unchanged, sum.Removed)})
	}
	if msg.rebuilt {
		notes = append(notes, note{noteInfo, "The index was rebuilt because it was written by another version."})
	}
	if sum.Rebuilt != "" {
		notes = append(notes, note{noteInfo, "Every file was re-read because " + sum.Rebuilt + "."})
	}
	if sum.Embedded > 0 {
		notes = append(notes, note{noteInfo, fmt.Sprintf("Embedded %s with %s.",
			plural(sum.Embedded, "passage", "passages"), safetext.Line(a.cfg.ActiveEmbeddingModel()))})
	}
	if sum.EmbedError != "" {
		notes = append(notes, note{noteWarn, "Keyword search only for now: " + safetext.Line(sum.EmbedError) + "."})
	}
	if sum.Warning != "" {
		notes = append(notes, note{noteWarn, sum.Warning})
	}
	if n := len(sum.Problems); n > 0 {
		const show = 12
		notes = append(notes, note{noteWarn, fmt.Sprintf("%s could not be fully indexed:", plural(n, "file", "files"))})
		for i, p := range sum.Problems {
			if i == show {
				notes = append(notes, note{noteWarn, fmt.Sprintf("  …and %d more", n-show)})
				break
			}
			notes = append(notes, note{noteWarn, "  " + safetext.Line(p.Path) + " — " + safetext.Line(p.Reason)})
		}
	}
	notes = append(notes, a.be.notes...)
	if a.be.chat == nil {
		notes = append(notes, note{noteInfo, "No chat model is configured. Questions are answered with ranked passages. Press ctrl+s for settings."})
	}
	a.pending = append(notes, a.pending...)
	return a.openChat()
}

func (a *App) indexingView() string {
	p := a.idxProgress
	inner := a.w - 4
	var out []string
	out = append(out, a.th.title.Render("idxr · indexing"), "")
	out = append(out, "  "+elideMiddle(displayPath(a.rootPath), inner), "")
	unit, label := "files", "Reading"
	if p.Phase == "embed" {
		unit, label = "passages", "Embedding with "+safetext.Line(a.cfg.ActiveEmbeddingModel())
	}
	count := fmt.Sprintf("  %d/%d %s", p.Done, p.Total, unit)
	barW := inner - width(count)
	if barW > 50 {
		barW = 50
	}
	if barW < 0 {
		barW = 0
	}
	// The counts come from the index; a damaged index must not be able to
	// push the bar outside its bounds.
	filled := 0
	if p.Total > 0 && p.Done > 0 {
		filled = barW * p.Done / p.Total
	}
	if filled > barW {
		filled = barW
	}
	if filled < 0 {
		filled = 0
	}
	bar := a.th.accent.Render(strings.Repeat("█", filled)) + a.th.dim.Render(strings.Repeat("░", barW-filled))
	out = append(out, "  "+bar+count)
	out = append(out, "  "+a.th.dim.Render(fit(label+" "+safetext.Line(p.Path), inner)))
	out = append(out, "")
	if a.idxStopping {
		out = append(out, indent(wrap("Cancelling… the previous index stays usable.", inner), "  ")...)
	} else {
		out = append(out, indent(wrap("esc cancel (the previous index stays usable)", inner), "  ")...)
	}
	return strings.Join(out, "\n")
}

// --- program ---

// Update handles one message. It never blocks: indexing, searching, model
// calls, and file reads all run in commands.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = msg.Width, msg.Height
		return a, nil
	case tea.BackgroundColorMsg:
		if dark := msg.IsDark(); dark != a.th.dark {
			a.th, a.md = newTheme(dark), &markdown{dark: dark}
		}
		return a, nil
	case detectionMsg:
		if msg.seq == a.setup.seq {
			a.setup.applyDetection(msg.d)
		}
		return a, nil
	case setupSavedMsg:
		return a, a.setupSaved(msg)
	case indexProgressMsg:
		if msg.run != a.idxRun {
			return a, nil
		}
		a.idxProgress = msg.p
		return a, waitIndex(a.idxEvents)
	case indexDoneMsg:
		if msg.run != a.idxRun {
			return a, nil
		}
		return a, a.indexDone(msg)
	case streamMsg:
		return a, a.onStream(msg)
	case sourceLoadedMsg:
		if msg.data.id == a.src.id {
			a.src.setData(msg.data)
		}
		return a, nil
	}

	switch a.screen {
	case scrFatal:
		if _, ok := msg.(tea.KeyPressMsg); ok {
			return a, tea.Quit
		}
	case scrSetup:
		return a, a.updateSetup(msg)
	case scrIndexing:
		if key, ok := msg.(tea.KeyPressMsg); ok {
			switch key.String() {
			case "esc", "ctrl+c":
				if a.idxStopping && key.String() == "ctrl+c" {
					return a, tea.Quit
				}
				a.idxStopping = true
				a.idxCancel()
			}
		}
	case scrChat:
		return a, a.updateChat(msg)
	case scrSource:
		return a, a.updateSource(msg)
	}
	return a, nil
}

func (a *App) updateSetup(msg tea.Msg) tea.Cmd {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "ctrl+c":
			return tea.Quit
		case "ctrl+r":
			return a.detect()
		case "esc":
			if a.configured && a.store != nil {
				return a.openChat()
			}
			return nil
		}
	}
	confirm, cmd := a.setup.update(msg)
	if confirm {
		return a.save()
	}
	// The key status on screen belongs to one endpoint. When the endpoint
	// field was edited and left, look the key up again for the new one.
	if s := &a.setup; s.usesRemote() && s.det.Done && s.row != rowRemoteURL && s.det.RemoteURL != s.urlValue() {
		return tea.Batch(cmd, a.detect())
	}
	return cmd
}

// View draws the current screen.
func (a *App) View() tea.View {
	var content string
	switch {
	case a.w < 40 || a.h < 10:
		content = "idxr needs a terminal of at least 40 by 10."
	case a.screen == scrFatal:
		content = strings.Join(wrap(a.fatal, a.w-2), "\n") + "\n\n" + a.th.dim.Render("Press any key to quit.")
	case a.screen == scrSetup:
		content = a.setup.view(a.w, a.h, a.th)
	case a.screen == scrIndexing:
		content = a.indexingView()
	case a.screen == scrSource:
		content = a.src.view(a.w, a.h, a.th)
	default:
		content = a.chatView()
	}
	// The last line of defence: whatever a screen was built from, only text
	// and colour sequences go to the terminal.
	v := tea.NewView(strings.ReplaceAll(safetext.Styled(content), "\t", "    "))
	v.AltScreen = true
	v.WindowTitle = "idxr"
	return v
}
