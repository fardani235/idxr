package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
)

// Detection is what the setup screen found on this machine.
type Detection struct {
	Done      bool
	LocalAddr string
	LocalErr  string // why the local service cannot be used; "" when it answered
	Models    []llm.ModelInfo
	KeySource string // where an API key was found; "" for none
	// RemoteURL is the endpoint KeySource was looked up for. A key is bound
	// to its endpoint, so the answer only holds for this address.
	RemoteURL    string
	HasPdftotext bool
}

// Detector inspects the machine for the setup screen.
type Detector func(ctx context.Context, cfg config.Config) Detection

// detect is the real Detector.
func (e Env) detect(ctx context.Context, cfg config.Config) Detection {
	d := Detection{Done: true}
	_, err := extract.FindPdftotext()
	d.HasPdftotext = err == nil
	_, d.KeySource = llm.ResolveKey(e.secrets(cfg), e.Getenv, cfg.Credential.Env)

	local, err := llm.NewLocal(cfg.Local.URL)
	if err != nil {
		d.LocalAddr, d.LocalErr = cfg.Local.URL, err.Error()
		return d
	}
	d.LocalAddr = local.Address()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	models, err := local.Models(ctx)
	if err != nil {
		d.LocalErr = "not reachable"
		return d
	}
	d.Models = models
	return d
}

type detectionMsg struct {
	seq int
	d   Detection
}

// setup rows, in screen order. Rows that do not apply are hidden.
type setupRow int

const (
	rowFolder setupRow = iota
	rowChat
	rowLocalModel
	rowSearch
	rowRemoteURL
	rowRemoteChatModel
	rowRemoteEmbedModel
	rowKey
	rowConfirm
)

var (
	chatChoices   = []string{config.ChatNone, config.ChatLocal, config.ChatRemote}
	searchChoices = []string{"keyword", "hybrid-local", "hybrid-remote"}
)

// setupModel is the setup screen.
type setupModel struct {
	first   bool // no configuration exists yet
	base    config.Config
	det     Detection
	seq     int
	row     setupRow
	chat    int // index into chatChoices
	search  int // index into searchChoices
	model   int // index into the detected chat models
	folder  textinput.Model
	url     textinput.Model
	chatMod textinput.Model
	embMod  textinput.Model
	key     textinput.Model
	saving  bool
	errText string
	// browse is the folder browser panel, when it is open.
	browse *browseModel
	// check validates a folder beyond existing: it must not contain the
	// tool's own directories.
	check func(folder string) error
	// warnHidden says the screen as it was last drawn, with the button in
	// focus, had no room for the button together with the warning that the
	// active workspace's own settings send text off the machine. The button
	// does not confirm then.
	warnHidden bool
}

// tooShortToConfirm is shown in place of the button on such a screen.
const tooShortToConfirm = "Make the terminal taller to confirm: the whole warning must be on screen."

func newInput(placeholder string, limit int) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = limit
	return ti
}

func newSetup(cfg config.Config, first bool, folderArg string) setupModel {
	s := setupModel{first: first, base: cfg}
	s.folder = newInput("path to your notes folder", 4096)
	s.url = newInput(llm.DefaultRemoteURL, 2048)
	s.chatMod = newInput("model name, as the endpoint lists it", 200)
	s.embMod = newInput("embedding model name", 200)
	s.key = newInput("paste the key; it goes to the keyring, not the configuration file", 4096)
	s.key.EchoMode = textinput.EchoPassword
	s.key.EchoCharacter = '•'

	s.folder.SetValue(cfg.Folder)
	if folderArg != "" {
		s.folder.SetValue(folderArg)
	}
	s.url.SetValue(cfg.Remote.URL)
	s.chatMod.SetValue(cfg.Chat.RemoteModel)
	s.embMod.SetValue(cfg.Search.RemoteEmbeddingModel)
	for i, c := range chatChoices {
		if c == cfg.Chat.Backend {
			s.chat = i
		}
	}
	if cfg.Search.Mode == config.SearchHybrid {
		s.search = 1
		if cfg.Search.EmbeddingBackend == config.EmbedRemote {
			s.search = 2
		}
	}
	s.focus()
	return s
}

func (s *setupModel) chatBackend() string { return chatChoices[s.chat] }
func (s *setupModel) usesRemote() bool {
	return s.chatBackend() == config.ChatRemote || s.search == 2
}

// visible lists the rows that apply to the current choices.
func (s *setupModel) visible() []setupRow {
	rows := []setupRow{rowFolder, rowChat}
	if s.chatBackend() == config.ChatLocal && len(s.chatModels()) > 1 {
		rows = append(rows, rowLocalModel)
	}
	rows = append(rows, rowSearch)
	if s.usesRemote() {
		rows = append(rows, rowRemoteURL)
		if s.chatBackend() == config.ChatRemote {
			rows = append(rows, rowRemoteChatModel)
		}
		if s.search == 2 {
			rows = append(rows, rowRemoteEmbedModel)
		}
		rows = append(rows, rowKey)
	}
	return append(rows, rowConfirm)
}

func (s *setupModel) input(r setupRow) *textinput.Model {
	switch r {
	case rowFolder:
		return &s.folder
	case rowRemoteURL:
		return &s.url
	case rowRemoteChatModel:
		return &s.chatMod
	case rowRemoteEmbedModel:
		return &s.embMod
	case rowKey:
		return &s.key
	}
	return nil
}

func (s *setupModel) focus() {
	for _, r := range []setupRow{rowFolder, rowRemoteURL, rowRemoteChatModel, rowRemoteEmbedModel, rowKey} {
		if in := s.input(r); r == s.row {
			in.Focus()
		} else {
			in.Blur()
		}
	}
}

func (s *setupModel) move(dir int) {
	rows := s.visible()
	at := 0
	for i, r := range rows {
		if r == s.row {
			at = i
		}
	}
	at += dir
	if at < 0 {
		at = 0
	}
	if at >= len(rows) {
		at = len(rows) - 1
	}
	s.row = rows[at]
	s.focus()
}

// keepRowVisible moves focus off a row that a choice just hid.
func (s *setupModel) keepRowVisible() {
	for _, r := range s.visible() {
		if r == s.row {
			return
		}
	}
	s.row = rowSearch
	s.focus()
}

func (s *setupModel) chatModels() []string {
	var out []string
	for _, m := range s.det.Models {
		if m.Chat {
			out = append(out, m.Name)
		}
	}
	return out
}

// localChatModel is the model that would answer: the chosen one, else the
// configured one, else the largest installed.
func (s *setupModel) localChatModel() (string, bool) {
	models := s.chatModels()
	if len(models) == 0 {
		return "", false
	}
	if s.model >= 0 && s.model < len(models) {
		return models[s.model], true
	}
	return llm.PickChat(s.det.Models, s.base.Chat.LocalModel)
}

func (s *setupModel) localEmbedModel() (string, bool) {
	return llm.PickEmbedding(s.det.Models, s.base.Search.EmbeddingModel)
}

// applyDetection stores a detection result and points the model row at the
// model that would be picked by default.
func (s *setupModel) applyDetection(d Detection) {
	s.det = d
	s.model = 0
	if want, ok := llm.PickChat(d.Models, s.base.Chat.LocalModel); ok {
		for i, m := range s.chatModels() {
			if m == want {
				s.model = i
			}
		}
	}
	s.keepRowVisible()
}

func (s *setupModel) remoteHost() string {
	u, err := llm.CheckRemoteURL(s.urlValue())
	if err != nil {
		return "the endpoint"
	}
	return safetext.Line(u.Host)
}

func (s *setupModel) urlValue() string {
	if v := strings.TrimSpace(s.url.Value()); v != "" {
		return v
	}
	return llm.DefaultRemoteURL
}

// pullCommand is the exact command that installs a model. The name can come
// from the configuration file, so it is cleaned before it is shown.
func pullCommand(model string) string { return "ollama pull " + safetext.Line(model) }

// problems lists what stops the current choices from working. Indexing does
// not start while the list is not empty.
func (s *setupModel) problems() []string {
	var out []string
	if strings.TrimSpace(s.folder.Value()) == "" {
		out = append(out, "Enter the folder to index.")
	} else if _, err := index.ResolveRoot(s.folder.Value()); err != nil {
		out = append(out, "Folder: "+safetext.Line(err.Error())+".")
	} else if s.check != nil {
		if err := s.check(s.folder.Value()); err != nil {
			out = append(out, "Folder: "+safetext.Line(err.Error())+".")
		}
	}
	if !s.det.Done {
		return append(out, "Still checking this machine…")
	}
	localDown := s.det.LocalErr != ""
	if s.chatBackend() == config.ChatLocal {
		if localDown {
			out = append(out, "The local chat backend is not available. Start it, or choose another chat backend.")
		} else if _, ok := s.localChatModel(); !ok {
			out = append(out, "The local service has no chat model. Run  "+pullCommand(llm.SuggestedChatModel)+"  or choose another chat backend.")
		}
	}
	if s.search == 1 {
		if localDown {
			out = append(out, "Local embeddings are not available. Start the local service, or choose Keyword.")
		} else if _, ok := s.localEmbedModel(); !ok {
			out = append(out, "The embedding model is missing. Run  "+pullCommand(s.base.Search.EmbeddingModel)+"  or choose Keyword.")
		}
	}
	if s.usesRemote() {
		if _, err := llm.CheckRemoteURL(s.urlValue()); err != nil {
			out = append(out, "Endpoint: "+err.Error()+".")
		}
		if s.chatBackend() == config.ChatRemote && strings.TrimSpace(s.chatMod.Value()) == "" {
			out = append(out, "Enter the name of the remote chat model.")
		}
		if s.search == 2 && strings.TrimSpace(s.embMod.Value()) == "" {
			out = append(out, "Enter the name of the remote embedding model.")
		}
		if typed := strings.TrimSpace(s.key.Value()); typed != "" {
			if err := llm.CheckKey(typed); err != nil {
				out = append(out, "API key: "+err.Error()+".")
			}
		} else if s.det.RemoteURL != s.urlValue() {
			out = append(out, "Looking for a stored key for this endpoint…")
		} else if s.det.KeySource == "" {
			out = append(out, "Enter an API key for this endpoint, or choose options that need none.")
		}
	}
	return out
}

// tokenizer names the keyword tokenizer the configuration selects. A
// configuration that names none, as the defaults of a first run that were
// never normalized, uses the default. Text that is not a tokenizer is not
// shown as one: the configuration is refused when it is saved.
func (s *setupModel) tokenizer() string {
	t := s.base.Settings().Tokenizer
	if !t.Valid() {
		return "not set"
	}
	return t.String()
}

// overrideNotice says which search and OCR settings the active workspace
// runs with when it has settings of its own in the configuration file, and,
// in sends, that its text leaves the machine when they send it. Both are ""
// when the workspace has none: the choices on the screen are then what runs.
//
// The screen shows and edits the global settings, and saving it confirms
// what leaves the machine for the active workspace's folder. Without this a
// workspace entry that turns remote embeddings on would be confirmed by a
// person who was shown only global choices that send nothing.
func (s *setupModel) overrideNotice() (text, sends string) {
	cfg := s.result()
	w := cfg.ActiveWorkspace()
	if w == nil || !w.HasOverrides() {
		return "", ""
	}
	run := cfg.Effective()
	parts := []string{"search " + run.Search.Mode}
	if run.Search.Mode == config.SearchHybrid {
		model := run.ActiveEmbeddingModel()
		if model == "" {
			model = "(none)"
		}
		parts = append(parts, run.Search.EmbeddingBackend+" embeddings with "+model)
	}
	floor := "automatic"
	if run.Search.MinCosine != 0 {
		floor = config.FormatPrice(run.Search.MinCosine)
	}
	parts = append(parts, "tokenizer "+run.Search.Tokenizer, "re-ranking "+run.Search.Rerank, "relevance floor "+floor,
		"OCR language "+run.OCRLanguage())
	text = "The workspace " + w.Name + " has search or OCR settings of its own in the configuration file. " +
		"Its folder runs with them in place of the choices above, and this screen does not change them: " +
		safetext.Line(strings.Join(parts, ", ")) + "."
	if run.RemoteEmbeddings() {
		host := "the endpoint"
		if u, err := llm.CheckRemoteURL(run.Remote.URL); err == nil {
			host = safetext.Line(u.Host)
		}
		sends = "With them the text of every indexed file in this folder leaves this machine: it is sent to " + host +
			" to compute embeddings. Saving confirms that for this folder."
	}
	return text, sends
}

// result builds the configuration the current choices describe.
//
// The folder is the active workspace's: it is written into that workspace's
// entry, or into a first workspace named "default" when there is none. The
// screen has no name field; names are changed on the workspace screen.
func (s *setupModel) result() config.Config {
	cfg := s.base
	cfg.Folder = strings.TrimSpace(s.folder.Value())
	if root, err := index.ResolveRoot(cfg.Folder); err == nil {
		cfg.Folder = root
	}
	cfg.Selected = ""
	cfg.Workspaces = append([]config.Workspace(nil), cfg.Workspaces...)
	if i := cfg.FindWorkspace(cfg.Active); i >= 0 {
		cfg.Workspaces[i].Folder = cfg.Folder
	} else if len(cfg.Workspaces) > 0 {
		// An active name that names none is read as the first workspace.
		cfg.Workspaces[0].Folder, cfg.Active = cfg.Folder, cfg.Workspaces[0].Name
	} else if cfg.Folder != "" {
		cfg.Workspaces = []config.Workspace{{Name: config.DefaultWorkspace, Folder: cfg.Folder}}
		cfg.Active = config.DefaultWorkspace
	}
	cfg.Chat.Backend = s.chatBackend()
	if m, ok := s.localChatModel(); ok && cfg.Chat.Backend == config.ChatLocal {
		cfg.Chat.LocalModel = m
	}
	switch s.search {
	case 0:
		cfg.Search.Mode = config.SearchKeyword
	case 1:
		cfg.Search.Mode, cfg.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedLocal
		if m, ok := s.localEmbedModel(); ok {
			cfg.Search.EmbeddingModel = strings.TrimSuffix(m, ":latest")
		}
	case 2:
		cfg.Search.Mode, cfg.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedRemote
	}
	if s.usesRemote() {
		cfg.Remote.URL = s.urlValue()
		cfg.Chat.RemoteModel = strings.TrimSpace(s.chatMod.Value())
		cfg.Search.RemoteEmbeddingModel = strings.TrimSpace(s.embMod.Value())
	}
	return cfg
}

// update handles a key on the setup screen. confirm is true when the user
// confirmed choices that have no problems.
func (s *setupModel) update(msg tea.Msg) (confirm bool, cmd tea.Cmd) {
	key, isKey := msg.(tea.KeyPressMsg)
	if !isKey {
		if in := s.input(s.row); in != nil {
			*in, cmd = in.Update(msg)
		}
		return false, cmd
	}
	s.errText = ""
	switch key.String() {
	case "up", "shift+tab":
		s.move(-1)
		return false, nil
	case "down", "tab":
		s.move(1)
		return false, nil
	case "enter":
		if s.row != rowConfirm {
			s.move(1)
			return false, nil
		}
		if s.warnHidden {
			// What would be confirmed is not on screen in full.
			return false, nil
		}
		return len(s.problems()) == 0 && !s.saving, nil
	case "ctrl+o":
		if s.row == rowFolder {
			s.browse = newBrowse(s.folder.Value())
			return false, nil
		}
	case "left", "right":
		dir := 1
		if key.String() == "left" {
			dir = -1
		}
		switch s.row {
		case rowChat:
			s.chat = clampIndex(s.chat+dir, len(chatChoices))
			return false, nil
		case rowSearch:
			s.search = clampIndex(s.search+dir, len(searchChoices))
			return false, nil
		case rowLocalModel:
			s.model = clampIndex(s.model+dir, len(s.chatModels()))
			return false, nil
		}
	}
	if in := s.input(s.row); in != nil {
		*in, cmd = in.Update(msg)
	}
	return false, cmd
}

func clampIndex(i, n int) int {
	if i < 0 {
		return 0
	}
	if i >= n {
		return n - 1
	}
	return i
}

// view renders the setup screen at w by h, scrolled so the focused row is
// visible when the screen is short.
func (s *setupModel) view(w, h int, th theme) string {
	var lines []string
	focusLine := 0
	add := func(l ...string) { lines = append(lines, l...) }
	head := func(r setupRow, title string) {
		if s.row == r {
			focusLine = len(lines)
			add(th.cursor.Render("▸ " + title))
		} else {
			add("  " + th.title.Render(title))
		}
	}
	radio := func(r setupRow, selected int, i int, label, state string) {
		dot := "( )"
		if selected == i {
			dot = "(•)"
		}
		line := fmt.Sprintf("    %s %-25s", dot, label)
		if selected == i && s.row == r {
			line = th.cursor.Render(line)
		}
		add(fit(line+" "+th.dim.Render(state), w))
	}
	detail := func(text ...string) {
		for _, t := range text {
			for _, l := range wrap(t, w-8) {
				add("        " + l)
			}
		}
	}
	field := func(r setupRow, title string, in *textinput.Model) {
		head(r, title)
		in.SetWidth(w - 8)
		in.SetCursor(in.Position()) // recompute the visible part for this width
		add("    " + in.View())
	}

	title := "idxr · settings"
	if s.first {
		title = "idxr · first-run setup"
	}
	add(th.title.Render(title), "")

	field(rowFolder, "Folder to index", &s.folder)
	add(th.dim.Render("    Markdown, PDF, text, HTML, DOCX, and EPUB files in it are indexed into a"))
	add(th.dim.Render("    local cache. Nothing in the folder is created, changed, or deleted."))
	add(th.dim.Render("    ctrl+o opens a folder browser."), "")

	checking := !s.det.Done
	addr := strings.TrimPrefix(strings.TrimPrefix(safetext.Line(s.det.LocalAddr), "http://"), "https://")
	localState := func(have bool, name, missing string) string {
		switch {
		case checking:
			return "checking…"
		case s.det.LocalErr != "":
			return safetext.Line(s.det.LocalErr) + " at " + addr
		case !have:
			return missing
		}
		return "available · " + safetext.Line(name)
	}
	keyState := "needs an API key"
	if s.det.KeySource != "" && s.det.RemoteURL == s.urlValue() {
		keyState = "key found in " + s.det.KeySource
	}
	host := s.remoteHost()

	head(rowChat, "Chat backend")
	chatModel, haveChat := s.localChatModel()
	radio(rowChat, s.chat, 0, "None", "always available · ranked passages")
	radio(rowChat, s.chat, 1, "Local model (Ollama)", localState(haveChat, chatModel+" answers", "no chat model installed"))
	radio(rowChat, s.chat, 2, "API key", keyState+" · remote model answers")
	switch s.chatBackend() {
	case config.ChatNone:
		detail("A question is answered with the best-matching passages and their citations. No model writes prose.")
	case config.ChatLocal:
		switch {
		case checking:
		case s.det.LocalErr != "":
			detail("The local model service did not answer at " + addr + ". Start it, then press ctrl+r:")
			add("            " + th.command.Render("ollama serve"))
			detail("Or choose None to get ranked passages without a model.")
		case !haveChat:
			detail("The local service has no chat model. Install one, then press ctrl+r:")
			add("            " + th.command.Render(pullCommand(llm.SuggestedChatModel)))
			detail("Or choose None to get ranked passages without a model.")
		default:
			detail("Answers are written on this machine. Nothing is sent anywhere.")
		}
	case config.ChatRemote:
		detail(th.warn.Render("Sends each question with its passages or sections to " + host + "."))
	}
	add("")

	if s.chatBackend() == config.ChatLocal && len(s.chatModels()) > 1 {
		head(rowLocalModel, "Local chat model")
		add(fmt.Sprintf("    ‹ %s ›  %s", safetext.Line(chatModel), th.dim.Render(fmt.Sprintf("%d of %d installed", s.model+1, len(s.chatModels())))), "")
	}

	head(rowSearch, "Search mode")
	embModel, haveEmb := s.localEmbedModel()
	radio(rowSearch, s.search, 0, "Keyword", "always available · exact words")
	radio(rowSearch, s.search, 1, "Keyword + meaning, local", localState(haveEmb, strings.TrimSuffix(embModel, ":latest"), "embedding model missing"))
	radio(rowSearch, s.search, 2, "Keyword + meaning, remote", keyState+" · remote embeddings")
	switch s.search {
	case 0:
		detail("Finds passages that share words with the question. Needs no model and no network.")
	case 1:
		switch {
		case checking:
		case s.det.LocalErr != "":
			detail("The local model service did not answer at " + addr + ". Start it, then press ctrl+r:")
			add("            " + th.command.Render("ollama serve"))
			detail("Or choose Keyword, which needs nothing.")
		case !haveEmb:
			detail("Meaning-based search needs an embedding model, and none is installed. Install it, then press ctrl+r:")
			add("            " + th.command.Render(pullCommand(s.base.Search.EmbeddingModel)))
			detail("Or choose Keyword, which needs nothing.")
		default:
			detail("Also finds passages that mean the same as the question in other words. Embeddings are computed on this machine; nothing is sent anywhere.")
		}
	case 2:
		detail(th.warn.Render("The text of every indexed file leaves this machine: it is sent to " + host + " to compute embeddings."))
	}
	// The tokenizer is not a choice of this screen: it is shown, with the
	// command that changes it, and saving keeps it.
	// The command is on a line of its own, so it is never wrapped.
	detail("Keyword tokenizer: " + s.tokenizer() + ".")
	detail("To change it, with english, unicode, or trigram as NAME:")
	add("            " + th.command.Render("idxr config set --tokenizer NAME"))
	add("")

	if s.usesRemote() {
		field(rowRemoteURL, "API endpoint (OpenAI-compatible)", &s.url)
		if s.chatBackend() == config.ChatRemote {
			field(rowRemoteChatModel, "Remote chat model", &s.chatMod)
		}
		if s.search == 2 {
			field(rowRemoteEmbedModel, "Remote embedding model", &s.embMod)
		}
		field(rowKey, "API key", &s.key)
		source := s.det.KeySource
		if s.det.RemoteURL != s.urlValue() {
			source = "" // looked up for another endpoint
		}
		switch source {
		case llm.KeyFromKeyring:
			add(th.dim.Render("    A key for this endpoint is stored in the keyring. Leave this empty to keep it."))
		case llm.KeyFromEnv:
			add(th.dim.Render("    A key is set in " + safetext.Line(s.base.Credential.Env) + ". Leave this empty to use it."))
		default:
			add(th.dim.Render("    Stored in the keyring for this endpoint only, never in the configuration file."))
		}
		add("")
	}

	if s.det.Done && !s.det.HasPdftotext {
		detail(th.warn.Render("PDF files will be reported as unreadable: pdftotext is not installed. Install poppler to index PDF files. Markdown is not affected."))
		add("")
	}

	// The choices above are the global ones. A workspace's own settings are
	// used in their place for its folder, and the confirmation given here is
	// recorded for what that folder then sends, so they are shown here, right
	// above the button that confirms them.
	noticeLine, warnLine := -1, -1
	if text, sends := s.overrideNotice(); text != "" {
		noticeLine = len(lines)
		detail(text)
		if sends != "" {
			warnLine = len(lines)
			detail(th.warn.Render(sends))
		}
		add("")
	}

	button := "[ Save ]"
	if s.first {
		button = "[ Start indexing ]"
	}
	problems := s.problems()
	buttonLine := len(lines)
	if s.row == rowConfirm {
		focusLine = buttonLine
	}
	switch {
	case s.saving:
		add("  " + th.dim.Render("Saving…"))
	case len(problems) > 0:
		prefix := "  "
		if s.row == rowConfirm {
			prefix = th.cursor.Render("▸ ")
		}
		add(prefix + th.dim.Render(button+"  not yet:"))
		for _, p := range problems {
			for _, l := range wrap(p, w-8) {
				add("      " + th.warn.Render(l))
			}
		}
	case s.row == rowConfirm:
		add(th.cursor.Render("▸ "+button) + th.dim.Render("  press enter"))
	default:
		add("  " + button)
	}
	if s.errText != "" {
		for _, l := range wrap(s.errText, w-6) {
			add("    " + th.fail.Render(l))
		}
	}

	// The keys, in the longest form that fits. The short form abbreviates
	// the workspace key but keeps ctrl+r, which the setup screen needs to
	// check a service again.
	last := " · ctrl+c quit"
	if !s.first {
		last = " · esc cancel"
	}
	help := " ↑/↓ move · ←/→ choose · enter next · ctrl+o browse · ctrl+g workspaces · ctrl+r check" + last
	if width(help) > w {
		help = " ↑/↓ ←/→ · enter next · ctrl+o browse · ctrl+g · ctrl+r check" + last
	}

	body := h - 2
	if body < 3 {
		body = 3
	}
	start := 0
	if len(lines) > body {
		// Keep the focused row, and the detail lines under it, in view.
		start = focusLine - body/3
		if start > len(lines)-body {
			start = len(lines) - body
		}
		if start < 0 {
			start = 0
		}
	}
	// The button that confirms is never on screen without the whole warning
	// about what the active workspace's own settings send: with the button in
	// focus the part shown runs from the warning to the button at least, and
	// from the start of the notice when the rows allow. A screen with no room
	// for the warning and the button shows the warning, and the button does
	// not confirm.
	s.warnHidden = false
	if s.row == rowConfirm && warnLine >= 0 && len(lines) > body {
		if buttonLine-warnLine < body {
			start = min(max(noticeLine, buttonLine-body+1), warnLine)
			// What follows the button, a problem or an error, is shown as
			// far as the warning allows.
			if rest := len(lines) - body; start < rest {
				start = min(rest, warnLine)
			}
		} else {
			start, s.warnHidden = warnLine, true
		}
	}
	end := start + body
	if end > len(lines) {
		end = len(lines)
	}
	out := append([]string{}, lines[start:end]...)
	if s.warnHidden {
		out[len(out)-1] = "  " + th.fail.Render(fit(tooShortToConfirm, w-2))
	}
	for len(out) < body {
		out = append(out, "")
	}
	more := ""
	if end < len(lines) {
		more = " ↓ more below"
	}
	out = append(out, th.dim.Render(more), th.dim.Render(fit(help, w)))
	return strings.Join(out, "\n")
}
