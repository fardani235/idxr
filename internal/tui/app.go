package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
	"idxr/internal/tokenizer"
)

// Env is everything the interface takes from outside, so tests can replace
// each part.
type Env struct {
	// ConfigPath is the configuration file.
	ConfigPath string
	// CacheBase overrides the directory indexes are kept in.
	CacheBase string
	// StateDir overrides the directory copied citations and exported answers
	// are written under; empty means the user state directory.
	StateDir string
	// SecretsFor overrides the operating system keyring. It returns the store
	// for one keyring account.
	SecretsFor func(account string) llm.SecretStore
	// Getenv reads the environment; nil means no environment.
	Getenv func(string) string
	// Detect overrides machine detection for the setup screen.
	Detect Detector
	// FolderArg is a folder given on the command line. With a configuration
	// it is opened for this run and not saved; on a first run it pre-fills
	// the setup screen.
	FolderArg string
	// ForceSetup opens the setup screen even when a configuration exists.
	ForceSetup bool
	// PDF runs pdftotext.
	PDF extract.PDFExtractor
	// OCR recognizes PDF pages without text when indexing; the zero value
	// looks the OCR programs up on PATH. A source view never runs it: it
	// shows the OCR text cached in the index.
	OCR extract.OCRExtractor
	// Tick schedules one frame of the chat's motion; nil means tea.Tick. A
	// test replaces it to turn the real ticker off and sends the frames
	// itself.
	Tick func(time.Duration, func(time.Time) tea.Msg) tea.Cmd
}

// secrets returns the keyring entry for the configured endpoint, or nil when
// the endpoint address is unusable.
func (e Env) secrets(cfg config.Config) llm.SecretStore {
	return session.Secrets(cfg, e.SecretsFor)
}

// backends are the model clients a configuration asks for. chat is nil when
// no model writes answers; embedder is nil for keyword search.
type backends struct {
	chat     llm.Chat
	embedder index.Embedder
	notes    []note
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
	scrWorkspaces
	scrHistory
	scrContents
	scrRelated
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
	// ws is the workspace screen.
	ws workspaceModel

	// The open index. sess owns it; the fields below are what the screens
	// read.
	sess     *session.Session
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
	input textarea.Model
	// recall is this run's questions, walked with the arrows. Memory only.
	recall    recall
	focus     focus
	tr        transcript
	gen       int
	asking    bool
	cancelAsk context.CancelFunc
	stream    chan streamEvent
	current   *exchange
	// stopped is the exchange of the question the user stopped last, and
	// stoppedGen its generation: an event of it that was on its way when it
	// was stopped can still say what had been redacted and sent.
	stopped    *exchange
	stoppedGen int
	pending    []note // moved to the event log when the chat screen next opens
	// events holds the tool's run notes, and showEvents says whether its
	// panel is on screen. The panel is hidden by default.
	events     eventLog
	showEvents bool
	// filters is the filter the current or last question applied, copied
	// from its search result. It is cleared when a question starts.
	filters index.Filter
	// egressConfirmed is set when the user has just confirmed the setup
	// screen; the confirmation is then recorded next to the index.
	egressConfirmed bool

	src       sourceView
	srcSeq    int
	srcCancel context.CancelFunc

	// cm is the contents screen, and cmCancel stops the read of the index it
	// waits for.
	cm       contentsModel
	cmCancel context.CancelFunc

	// rel is the related screen, and relCancel stops the lookup in the index
	// it waits for.
	rel       relatedModel
	relCancel context.CancelFunc

	// flash is one line about the last copy, export, or editor run. It
	// takes the place of the key hints until the next key is pressed.
	flash string
	// scrollDrag is set while the mouse drags a scrollbar thumb; the screen
	// is the view whose bar it grabbed, and y is the last row.
	scrollDrag       bool
	scrollDragY      int
	scrollDragScreen screen
	// execEditor runs the editor with the interface suspended; a test
	// replaces it to record the command.
	execEditor func(*exec.Cmd, tea.ExecCallback) tea.Cmd
	// now is the clock that names an exported file.
	now func() time.Time

	// The stored conversations. hist is the history screen; conv is the
	// conversation the next finished exchange is added to; convStore is the
	// session store, opened when it is first needed.
	hist historyModel
	conv *convTarget
	// openName is the workspace the open folder was opened under, and ""
	// for a folder given for one run; see workspaceName.
	openName  string
	convStore *lazyStore
	// saveQueue holds the finished exchanges that are not saved yet, oldest
	// first; one is written at a time, so the first save's session id is
	// known before the second is written.
	saveQueue []*exchange
	savingNow bool
	// disclosed says the run has said that the conversation is kept, and
	// saidUnsaved that it has said that it is not.
	disclosed   bool
	saidUnsaved bool
	// lastSaveErr is the last save failure shown, so a store that keeps
	// failing is reported once and not after every answer.
	lastSaveErr string

	// mo is the chat's motion; noColor says the terminal reported no
	// colour, and colour is assumed until it does.
	mo      motion
	noColor bool
}

// New returns the program model.
func New(env Env) *App {
	a := &App{env: env, th: newTheme(true), md: &markdown{dark: true}, w: 80, h: 24, tr: newTranscript(),
		execEditor: tea.ExecProcess, now: systemClock, convStore: &lazyStore{}}
	a.input, a.recall = newChatInput(a.th), newRecall()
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
	if !exists {
		cfg.Local.URL = localURLFromEnv(a.env.Getenv, cfg.Local.URL)
	}
	// A file without a workspace is a first run as well: idxr mail setup and
	// idxr config set can write one before the setup screen has run, and the
	// last workspace can be removed. A folder given on the command line
	// pre-fills setup then; otherwise it is opened for this run only.
	first := !exists || len(cfg.Workspaces) == 0
	if first || a.env.ForceSetup {
		a.cfg, a.configured = cfg, !first
		folderArg := ""
		if first {
			folderArg = a.env.FolderArg
		}
		cmds = append(cmds, a.openSetup(first, folderArg))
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
	a.stopMotion()
	a.stopSourceLoad()
	a.stopContentsLoad()
	a.stopRelatedLoad()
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
	// An exchange that finished as the program was left is still written,
	// including any that waited behind one already under way. A store that
	// does not answer is not waited for beyond the timeout.
	if a.convStore.wait(3 * time.Second) {
		a.convStore.adopt()
		a.drainSaves()
	}
	a.convStore.close(3 * time.Second)
	a.closeIndex()
}

func (a *App) closeIndex() {
	a.sess.Close()
	a.sess, a.store, a.root, a.engine = nil, nil, nil, nil
	a.be = backends{}
}

// checkFolder validates a folder choice: it must exist, and it must not
// contain idxr's own cache, configuration, or state directory, because the
// tool never writes inside the indexed folder.
func (a *App) checkFolder(folder string) (string, error) {
	return session.CheckFolder(folder, a.env.CacheBase, a.env.ConfigPath, a.env.StateDir)
}

// openIndex opens a session for the configured folder: the index, the model
// clients, and the egress rule. A confirmation the user has just given in the
// setup screen is recorded by the session.
func (a *App) openIndex() error {
	a.closeIndex()
	cfg := a.cfg
	sess, err := session.Open(session.Options{
		ConfigPath: a.env.ConfigPath,
		CacheBase:  a.env.CacheBase,
		StateDir:   a.env.StateDir,
		Getenv:     a.env.Getenv,
		SecretsFor: a.env.SecretsFor,
		PDF:        a.env.PDF,
		OCR:        a.env.OCR,
		Config:     &cfg,
		Folder:     a.env.FolderArg,
		Confirmed:  a.egressConfirmed,
	})
	var refused *session.EgressError
	if err == nil || errors.As(err, &refused) {
		a.egressConfirmed = false // the confirmation was used, or did not apply
	}
	if err != nil {
		return err
	}
	a.sess = sess
	a.useSession()
	return nil
}

// effective is the settings the folder this run opens runs with: the stored
// ones, with the active workspace's own search and OCR settings laid over
// them. A folder given for the run is not a workspace and uses the stored
// ones as they are. a.cfg itself stays the stored settings: it is what the
// setup screen shows and saves.
func (a *App) effective() config.Config {
	if a.env.FolderArg != "" {
		return a.cfg
	}
	return a.cfg.Effective()
}

// running is the settings the open folder runs with: the session's, and
// before one is open the ones it would be opened with.
func (a *App) running() config.Config {
	if a.sess != nil {
		return a.sess.Config
	}
	return a.effective()
}

// useSession points the screens at the session's index and model clients.
func (a *App) useSession() {
	s := a.sess
	a.root, a.store, a.rootPath, a.engine = s.Root, s.Store, s.RootPath, s.Engine
	a.openName = a.liveWorkspace()
	a.be = backends{chat: s.Chat, embedder: s.Embedder}
	for _, n := range s.Notes {
		switch n.Kind {
		case session.ConfirmationNotRecorded:
			a.pending = append(a.pending, note{noteWarn, n.Text})
		case session.RemoteUnusable:
			a.be.notes = append(a.be.notes, note{noteWarn, n.Text + " Open settings with ctrl+s."})
		default:
			a.be.notes = append(a.be.notes, note{noteWarn, n.Text})
		}
	}
	a.refreshCounts()
}

// egressRefused is what the setup screen says when a configuration that
// sends data off the machine was not confirmed here.
const egressRefused = session.EgressUnconfirmed + " Check the choices and confirm them, or change them. Nothing has been sent."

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
	// changed is the file's workspace list when it is not the ones the screen
	// was showing. Nothing was written then.
	changed       []config.Workspace
	changedActive string
	changedFolder string
}

// workspacesChangedText is what the setup screen says when it did not save
// because the file's workspaces or their own settings changed.
const workspacesChangedText = "the workspaces or their search or OCR settings were changed in the configuration file " +
	"while this screen was open. Nothing was saved. They are shown now: check them, then save again"

// workspacesDiffer reports whether the file's workspaces or their own search
// and OCR settings are not the ones the screen was showing.
func workspacesDiffer(shown, file config.Config) bool {
	if shown.Active != file.Active {
		return true
	}
	return !reflect.DeepEqual(shown.Workspaces, file.Workspaces)
}

// save stores the key and writes the configuration. The key goes to the
// keyring and only there: the configuration type has no field for it.
func (a *App) save() tea.Cmd {
	cfg := a.setup.result()
	shown := a.setup.base
	// The configuration kept in memory is the one the file will hold.
	normErr := cfg.Normalize()
	typed := strings.TrimSpace(a.setup.key.Value())
	uses := a.setup.usesRemote()
	a.setup.key.SetValue("")
	a.setup.saving = true
	env := a.env
	return func() tea.Msg {
		msg := setupSavedMsg{cfg: cfg}
		if normErr != nil {
			msg.err = normErr
			return msg
		}
		// Another workspace reached through a symbolic link is the same
		// folder, and would share the index.
		if other := session.WorkspaceAt(cfg, cfg.Folder, cfg.Active); cfg.Folder != "" && other != "" {
			msg.err = fmt.Errorf("the folder %s is the folder of the workspace %s already; a folder may be used once", cfg.Folder, other)
			return msg
		}
		// A workspace's own search and OCR settings are edited in the file,
		// and this screen holds the ones it read when it opened. Writing
		// those over newer ones would undo an edit made meanwhile, and taking
		// the newer ones as they are would confirm settings this screen never
		// showed. So neither is done: nothing is saved, and the screen is
		// given the file's to show. A file that cannot be read is refused
		// rather than overwritten.
		file, exists, err := config.Load(env.ConfigPath)
		if err != nil {
			msg.err = fmt.Errorf("the configuration file changed while this screen was open and cannot be read: %s. Nothing was saved",
				safetext.Line(err.Error()))
			return msg
		}
		if exists && workspacesDiffer(shown, file) {
			msg.err = errors.New(workspacesChangedText)
			msg.changed, msg.changedActive, msg.changedFolder = file.Workspaces, file.Active, file.Folder
			return msg
		}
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
		if msg.changed != nil {
			list := append([]config.Workspace(nil), msg.changed...)
			a.cfg.Workspaces, a.setup.base.Workspaces = list, append([]config.Workspace(nil), list...)
			a.cfg.Active, a.setup.base.Active = msg.changedActive, msg.changedActive
			a.cfg.Folder, a.setup.base.Folder = msg.changedFolder, msg.changedFolder
			a.setup.folder.SetValue(msg.changedFolder)
		}
		return nil
	}
	old, was := a.cfg, a.configured
	// What the open folder runs with now: the session's settings, which a
	// change to the list in memory has not reached.
	oldRun := a.running()
	a.cfg, a.configured = msg.cfg, true
	a.egressConfirmed = true // the user has just seen and confirmed these choices
	if msg.note != "" {
		a.pending = append(a.pending, note{noteWarn, msg.note})
	}
	// The screen showed, and the person confirmed, the active workspace's
	// folder. A folder given for this run was not on it, so the run's folder
	// is dropped and the confirmed one is opened: a confirmation never
	// reaches a folder the screen did not show.
	runFolder := a.env.FolderArg != ""
	a.env.FolderArg = ""
	if !was || runFolder || old.Folder != a.cfg.Folder || a.store == nil {
		if runFolder || (was && old.Folder != a.cfg.Folder) {
			a.tr, a.conv = newTranscript(), nil // citations of the old folder do not apply
		}
		return a.startIndexing()
	}

	// Same folder: the index is kept and no indexing starts. A new chat
	// backend takes effect at once. A new embedding setup cannot use the
	// stored vectors, so the index is marked as needing a rebuild.
	// The session runs with the workspace's own settings over the saved
	// ones. A workspace that sets its own embedding model is not re-embedded
	// because the global one changed.
	a.egressConfirmed = false
	run := a.effective()
	err := a.sess.Apply(run, true)
	a.useSession()
	if err != nil {
		return a.backToSetup(egressRefused)
	}
	if id := run.EmbeddingIdentity(); id != "" && id != oldRun.EmbeddingIdentity() {
		reason := "the embedding settings changed to " + run.ActiveEmbeddingModel()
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
	run int
	sum index.Summary
	err error
	// embeddedWith names the model, the backend, and a remote address the
	// run embedded with; see session.EmbeddedWith.
	embeddedWith string
}

// startIndexing opens the index and brings it up to date in a goroutine.
// Progress arrives as messages; Update never blocks.
func (a *App) startIndexing() tea.Cmd {
	// A configuration that sends data off the machine must have been
	// confirmed in the setup screen on this machine, for this folder. One
	// that was not (a file that was edited, copied in, or planted) is shown
	// in setup first; nothing is sent until the user confirms.
	err := a.openIndex()
	var refused *session.EgressError
	switch {
	case errors.As(err, &refused) && a.env.FolderArg != "":
		// The setup screen shows the active workspace's folder, not the one
		// given for this run, so a confirmation there would be given for a
		// folder the screen did not show. That folder is not opened.
		a.env.FolderArg = ""
		return a.backToSetup(session.EgressUnconfirmed + " It was not confirmed for " +
			safetext.Line(displayPath(refused.Folder)) + ", the folder given for this run, so that folder was not opened. " +
			"To send from it, add it as a workspace with ctrl+g and confirm it here. Nothing has been sent.")
	case errors.As(err, &refused):
		return a.backToSetup(egressRefused)
	case err != nil:
		return a.backToSetup(safetext.Line(err.Error()))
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

	ix := a.sess.Indexer(func(p index.Progress) {
		select {
		case events <- indexProgressMsg{run: run, p: p}:
		default: // the interface is behind; a later event supersedes this one
		}
	})
	embeddedWith := a.sess.EmbeddedWith()
	go func() {
		sum, err := ix.Run(ctx)
		close(done)
		events <- indexDoneMsg{run: run, sum: sum, err: err, embeddedWith: embeddedWith}
	}()
	return waitIndex(events)
}

// backToSetup opens the setup screen with a message instead of indexing.
func (a *App) backToSetup(message string) tea.Cmd {
	cmd := a.openSetup(!a.configured, "")
	a.setup.errText = message
	return cmd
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
	// The headline goes last, so it is the line the hidden panel shows at its
	// bottom; the detail and the backend notes come before it.
	var details []note
	var headline note
	switch {
	case sum.Cancelled:
		headline = note{noteWarn, fmt.Sprintf(
			"Indexing was cancelled. The previous index is still in use, with %s updated before the cancel. Press ctrl+r to finish.",
			plural(sum.Indexed, "file", "files"))}
	case msg.err != nil:
		headline = note{noteWarn, "Indexing stopped: " + safetext.Line(msg.err.Error()) + ". The previous index is still in use."}
	default:
		headline = note{noteInfo, fmt.Sprintf("Indexed %s: %s with text, %s (%d read, %d unchanged, %d removed).",
			folder, plural(sum.Files, "file", "files"), plural(sum.Chunks, "passage", "passages"),
			sum.Indexed, sum.Unchanged, sum.Removed)}
	}
	switch {
	case sum.Rebuilt != "":
		// A rebuild read everything again, and embedded it again. Say why,
		// how much, and where the text went.
		text := "The index was rebuilt because " + safetext.Line(sum.Rebuilt) + "."
		if sum.Embedded > 0 {
			text += " " + embeddedSentence(sum.Embedded, msg.embeddedWith)
		}
		details = append(details, note{noteInfo, text})
	case sum.Embedded > 0:
		details = append(details, note{noteInfo, fmt.Sprintf("Embedded %s with %s.",
			plural(sum.Embedded, "passage", "passages"), safetext.Line(a.running().ActiveEmbeddingModel()))})
	}
	if t, err := tokenizer.Parse(sum.Tokenizer); sum.KeywordRebuilt && err == nil {
		// Said also for a run that was cancelled or stopped afterwards: the
		// rebuild happens before any file is read and is not undone.
		details = append(details, note{noteInfo, "The keyword index was rebuilt for the " + t.String() +
			" tokenizer. No file was read again for it and nothing was embedded again."})
	}
	if sum.Maintained {
		details = append(details, note{noteInfo, fmt.Sprintf("The index was tidied: index %s, vectors %s.",
			index.FormatBytes(sum.IndexBytes), index.FormatBytes(sum.VectorBytes))})
	}
	if sum.VectorBuild > 0 {
		// Said once, by the run that built it. The status line keeps saying
		// "keyword + meaning": the mode is the same, only how it is searched.
		details = append(details, note{noteInfo, fmt.Sprintf(
			"Built the approximate vector index for meaning-based search: %s in %s. A question now reads about %s of vectors instead of all of them, and can miss a passage an exact search would find.",
			plural(sum.VectorLists, "list", "lists"), sum.VectorBuild.Round(100*time.Millisecond), index.FormatBytes(sum.VectorIndexBytes))})
	}
	if sum.EmbedError != "" {
		details = append(details, note{noteWarn, "Keyword search only for now: " + safetext.Line(sum.EmbedError) + "."})
	}
	if sum.Warning != "" {
		details = append(details, note{noteWarn, sum.Warning})
	}
	if n := len(sum.Problems); n > 0 {
		const show = 12
		details = append(details, note{noteWarn, fmt.Sprintf("%s could not be fully indexed:", plural(n, "file", "files"))})
		for i, p := range sum.Problems {
			if i == show {
				details = append(details, note{noteWarn, fmt.Sprintf("  …and %d more", n-show)})
				break
			}
			details = append(details, note{noteWarn, "  " + safetext.Line(p.Path) + " — " + safetext.Line(p.Reason)})
		}
	}
	details = append(details, a.be.notes...)
	if a.be.chat == nil {
		details = append(details, note{noteInfo, "No chat model is configured. Questions are answered with ranked passages. Press ctrl+s for settings."})
	}
	notes := append(details, headline)
	a.pending = append(notes, a.pending...)
	return a.openChat()
}

// embeddedSentence reports the embedding a rebuild caused: how many passages,
// and with what. with comes from session.EmbeddedWith and can quote the
// configuration.
func embeddedSentence(n int, with string) string {
	verb := "were"
	if n == 1 {
		verb = "was"
	}
	return fmt.Sprintf("%s %s embedded with %s.", plural(n, "passage", "passages"), verb, safetext.Line(with))
}

func (a *App) indexingView() string {
	p := a.idxProgress
	inner := a.w - 4
	var out []string
	out = append(out, a.th.title.Render("idxr · indexing"), "")
	out = append(out, "  "+elideMiddle(displayPath(a.rootPath), inner), "")
	unit, label := "files", "Reading"
	if p.Phase == "embed" {
		unit, label = "passages", "Embedding with "+safetext.Line(a.running().ActiveEmbeddingModel())
	}
	if p.Phase == "ivf" {
		unit, label = "vectors", "Building the vector index"
	}
	if p.Phase == "ocr" {
		// The pages of one PDF that had no text, not the files.
		unit, label = "pages", "Recognizing text (OCR) in"
	}
	count := fmt.Sprintf("  %d/%d %s", p.Done, p.Total, unit)
	if p.Phase == "maintain" {
		// The work is done; the index is being optimised and compacted.
		count, label = "", "Tidying the index"
	}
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
	if p.Phase == "embed" && p.Plan != nil {
		// The estimate, in the words the commands write. Every event of the
		// embedding run carries it, so it stays while the count moves.
		out = append(out, indent(wrap(p.Plan.Sentence(), inner), "  ")...)
		out = append(out, "")
	}
	if a.idxStopping {
		out = append(out, indent(wrap("Cancelling… the previous index stays usable.", inner), "  ")...)
	} else {
		out = append(out, indent(wrap("esc cancel (the previous index stays usable)", inner), "  ")...)
	}
	return strings.Join(out, "\n")
}

// --- program ---

// Update handles one message. It never blocks: indexing, searching, model
// calls, and file reads all run in commands. After each message the motion is
// brought in step with what the message changed: it stops when the chat is
// left, and the ticker runs only while something moves.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := a.update(msg)
	return a, tea.Batch(cmd, a.syncMotion(), a.flushSaves())
}

func (a *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// The flash lasts until the next key. A copy or an export that is still
	// running reports after this, so its result is not cleared by the key
	// that started it.
	if _, ok := msg.(tea.KeyPressMsg); ok {
		a.flash = ""
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = msg.Width, msg.Height
		if a.screen == scrRelated {
			// A smaller window keeps the selected note on screen.
			a.rel.reveal(a.relatedBody())
		}
		return a, nil
	case tea.BackgroundColorMsg:
		if dark := msg.IsDark(); dark != a.th.dark {
			a.th, a.md = newTheme(dark), &markdown{dark: dark}
			styleChatInput(&a.input, a.th)
		}
		return a, nil
	case tea.ColorProfileMsg:
		a.colorProfile(msg.Profile)
		return a, nil
	case tea.MouseWheelMsg:
		return a, a.updateMouseWheel(msg)
	case tea.MouseClickMsg:
		return a, a.mouseClick(msg)
	case tea.MouseMotionMsg:
		return a, a.mouseMotion(msg)
	case tea.MouseReleaseMsg:
		a.scrollDrag = false
		return a, nil
	case motionTickMsg:
		return a, a.onTick(msg)
	case detectionMsg:
		if msg.seq == a.setup.seq {
			a.setup.applyDetection(msg.d)
		}
		return a, nil
	case setupSavedMsg:
		return a, a.setupSaved(msg)
	case workspaceSavedMsg:
		return a, a.workspaceSaved(msg)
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
			a.src.setData(msg.data, a.w, a.h)
		}
		return a, nil
	case copyDoneMsg:
		a.copied(msg)
		return a, nil
	case exportDoneMsg:
		a.exported(msg)
		return a, nil
	case editorDoneMsg:
		return a, a.editorDone(msg)
	case savedMsg:
		a.saved(msg)
		return a, nil
	case historyLoadedMsg:
		a.historyLoaded(msg)
		return a, nil
	case historyDoneMsg:
		return a, a.historyDone(msg)
	case resumeMsg:
		return a, a.resumed(msg)
	case bookmarkMsg:
		a.bookmarked(msg)
		return a, nil
	case contentsLoadedMsg:
		a.contentsLoaded(msg)
		return a, nil
	case relatedLoadedMsg:
		a.relatedLoaded(msg)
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
	case scrWorkspaces:
		return a, a.updateWorkspaces(msg)
	case scrHistory:
		return a, a.updateHistory(msg)
	case scrContents:
		return a, a.updateContents(msg)
	case scrRelated:
		return a, a.updateRelated(msg)
	}
	return a, nil
}

func (a *App) updateSetup(msg tea.Msg) tea.Cmd {
	if a.setup.browse != nil {
		if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "ctrl+c" {
			return tea.Quit
		}
		result, path := a.setup.browse.update(msg)
		switch result {
		case browseChoose:
			// The field is a text input, and its sanitizer drops some control
			// characters. A path it cannot hold exactly is refused rather
			// than silently replaced by a different, existing folder.
			old := a.setup.folder.Value()
			a.setup.folder.SetValue(path)
			if a.setup.folder.Value() != path {
				a.setup.folder.SetValue(old)
				a.setup.browse.err = "This folder's name has characters the field cannot show. Choose another folder."
				return nil
			}
			a.setup.browse = nil
			a.setup.row = rowFolder
			a.setup.focus()
		case browseCancel:
			a.setup.browse = nil
			a.setup.row = rowFolder
			a.setup.focus()
		}
		return nil
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "ctrl+c":
			return tea.Quit
		case "ctrl+r":
			return a.detect()
		case workspaceKey:
			return a.openWorkspaces()
		case "esc":
			if a.configured && a.store != nil {
				return a.openChat()
			}
			return nil
		}
	}
	if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "enter" &&
		a.setup.row == rowConfirm && (a.w < 40 || a.h < 10) {
		// Below the minimum size the setup screen is not drawn, so the
		// warning about what the workspace sends cannot be shown.
		return nil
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
		if a.setup.browse != nil {
			content = a.setup.browse.overlay(content, a.w, a.h, a.th)
		}
	case a.screen == scrIndexing:
		content = a.indexingView()
	case a.screen == scrSource:
		content = a.src.view(a.w, a.h, a.th, a.flash)
	case a.screen == scrWorkspaces:
		content = a.workspacesView()
		if a.ws.browse != nil {
			content = a.ws.browse.overlay(content, a.w, a.h, a.th)
		}
	case a.screen == scrHistory:
		content = a.historyView()
	case a.screen == scrContents:
		content = a.contentsView()
	case a.screen == scrRelated:
		content = a.relatedView()
	default:
		content = a.chatView()
	}
	// The last line of defence: whatever a screen was built from, only text
	// and colour sequences go to the terminal.
	v := tea.NewView(strings.ReplaceAll(safetext.Styled(content), "\t", "    "))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "idxr"
	return v
}
