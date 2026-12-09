package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/conversation"
	"idxr/internal/export"
	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
)

// The chat keeps its conversations: every finished exchange is written to
// the session store, the history screen lists the workspace's conversations
// and bookmarks, and one of them can be resumed, exported, or deleted. All
// of it is the conversation package's; this file is the part that belongs to
// the screen. Every read and write of the store runs in a command, never in
// Update.

// historyKey opens the history screen.
const historyKey = "ctrl+l"

// notSavedText is what a chat in a folder given for one run says.
const notSavedText = "This conversation is not saved: the folder that is open is not the folder of a workspace."

// storeTimeout bounds one read or write of the store. A store another run
// is writing is waited for; one that stays locked is reported.
const storeTimeout = 15 * time.Second

// convTarget is the stored conversation exchanges are added to. The id is
// empty until the first exchange has been saved: the session is created with
// it. An exchange keeps the target it was finished in, so one that is saved
// after another conversation was opened still goes where it belongs.
type convTarget struct {
	id        string
	folder    string
	workspace string
}

// lazyStore is the session store, opened when it is first needed and kept
// for the run. The commands that use it run on their own goroutines.
type lazyStore struct {
	mu     sync.Mutex
	st     *conversation.Store
	closed bool
	// work counts the saves that were started and have not finished.
	work sync.WaitGroup
	// created records the id a save gave to a conversation that had none, so
	// the saves left at quit use it. A save runs on its own goroutine, and a
	// message that would tell the screen has no screen left at quit.
	created map[*convTarget]string
}

// remember records the id a save created for tgt.
func (l *lazyStore) remember(tgt *convTarget, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.created == nil {
		l.created = map[*convTarget]string{}
	}
	l.created[tgt] = id
}

// wait waits, at most for d, for the saves under way, and reports whether
// they finished.
func (l *lazyStore) wait(d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		l.work.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// adopt gives the queued exchanges the id their conversation was created
// with. It runs after the saves under way finished and the screen is gone.
func (l *lazyStore) adopt() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for tgt, id := range l.created {
		tgt.id = id
	}
	l.created = nil
}

// open returns the store, opening it on first use. The state directory is
// checked against the indexed folder each time, with symbolic links
// resolved: idxr writes nothing inside the folder. With create false a
// machine that has no store returns conversation.ErrNoStore, and nothing is
// created.
func (l *lazyStore) open(override, folder string, create bool) (*conversation.Store, error) {
	dir, err := stateDir(override, folder, "")
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return nil, errors.New("the program is closing")
	case l.st != nil:
		return l.st, nil
	}
	var st *conversation.Store
	if create {
		st, err = conversation.Open(dir)
	} else {
		st, err = conversation.OpenExisting(dir)
	}
	if err != nil {
		return nil, err
	}
	l.st = st
	return st, nil
}

// close waits, at most for wait, for the saves under way, and releases the
// store.
func (l *lazyStore) close(wait time.Duration) {
	done := make(chan struct{})
	go func() {
		l.work.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(wait):
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.st != nil {
		l.st.Close()
		l.st = nil
	}
}

// bodyOf is the screen's body for a stored one, and bodyKind the reverse.
func bodyOf(b conversation.Body) bodyMode {
	switch b {
	case conversation.Prose:
		return bodyProse
	case conversation.Passages:
		return bodyPassages
	case conversation.NoRoom:
		return bodyNoRoom
	case conversation.Refused:
		return bodyRefused
	}
	return bodyNothing
}

func bodyKind(b bodyMode) conversation.Body {
	switch b {
	case bodyProse:
		return conversation.Prose
	case bodyPassages:
		return conversation.Passages
	case bodyNoRoom:
		return conversation.NoRoom
	case bodyRefused:
		return conversation.Refused
	}
	return conversation.Nothing
}

// keeps reports whether this chat saves its conversation: it does for a
// workspace, and not for a folder given for one run.
func (a *App) keeps() bool {
	return a.env.FolderArg == "" && a.rootPath != "" && a.workspaceName() != ""
}

// liveWorkspace is the name of the active workspace when the folder that is
// open is its folder, and "" otherwise: for a folder given for one run, and
// while the list names another workspace than the one that is open.
func (a *App) liveWorkspace() string {
	w := a.cfg.ActiveWorkspace()
	if w == nil || a.rootPath == "" || a.env.FolderArg != "" {
		return ""
	}
	if w.Folder != a.rootPath {
		if root, err := index.ResolveRoot(w.Folder); err != nil || root != a.rootPath {
			return ""
		}
	}
	return w.Name
}

// workspaceName is the name of the workspace whose folder is open, stored
// as a session's label. While the workspace screen is switching to another
// one the list already names that one; the name the folder was opened under
// is used until the other folder is open, so an answer the switch stopped is
// saved under its own workspace.
func (a *App) workspaceName() string {
	if name := a.liveWorkspace(); name != "" {
		a.openName = name
	}
	return a.openName
}

// target is the conversation the next finished exchange is added to. One of
// another folder is never reused, and the label follows a rename.
func (a *App) target() *convTarget {
	if a.conv == nil || a.conv.folder != a.rootPath {
		a.conv = &convTarget{folder: a.rootPath}
	}
	a.conv.workspace = a.workspaceName()
	return a.conv
}

// notice adds one line from the tool itself to the transcript.
func (a *App) notice(level noteLevel, text string) {
	a.tr.items = append(a.tr.items, &exchange{notice: true, notes: []note{{level, text}}})
}

// queueSave marks a finished exchange to be written to the store. A chat in
// a folder given for one run does not save, and says so once.
func (a *App) queueSave(ex *exchange) {
	ex.at = a.now()
	if !a.keeps() {
		if !a.saidUnsaved {
			a.saidUnsaved = true
			a.notice(noteInfo, notSavedText)
		}
		return
	}
	ex.conv = a.target()
	a.saveQueue = append(a.saveQueue, ex)
	// Said once per run, with the first exchange that is saved, and here
	// rather than when the write returns, so the line is under the answer it
	// is about. A write that fails is reported when it does.
	if !a.disclosed {
		a.disclosed = true
		a.notice(noteInfo, "This conversation is kept in "+displayPath(a.storePath())+", which only you can read. "+
			historyKey+" opens the history, where d deletes it; idxr sessions delete does the same.")
	}
}

// storePath is the file the conversations are kept in.
func (a *App) storePath() string {
	return conversation.Path(session.StateDir(a.env.StateDir))
}

// savedMsg is the result of writing one exchange.
type savedMsg struct {
	ex *exchange
	// sent is the session id the write was given: empty for the write that
	// creates the session.
	sent string
	id   string
	seq  int
	err  error
}

// flushSaves writes the oldest exchange that is waiting, when no write is
// under way. It runs after every update, so an exchange that a key ended
// (a stop, a switch of workspace) is written like one that ended by itself.
func (a *App) flushSaves() tea.Cmd {
	if a.savingNow || len(a.saveQueue) == 0 {
		return nil
	}
	ex := a.saveQueue[0]
	a.saveQueue = a.saveQueue[1:]
	a.savingNow = true
	tgt := ex.conv
	stored := finishedOf(ex)
	sent, folder, workspace := tgt.id, tgt.folder, tgt.workspace
	ls, override, now := a.convStore, a.env.StateDir, a.now()
	ls.work.Add(1)
	return func() tea.Msg {
		defer ls.work.Done()
		st, err := ls.open(override, folder, true)
		if err != nil {
			return savedMsg{ex: ex, sent: sent, err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		id, seq, err := st.Save(ctx, sent, folder, workspace, stored, now)
		if err == nil && sent == "" && id != "" {
			ls.remember(tgt, id)
		}
		return savedMsg{ex: ex, sent: sent, id: id, seq: seq, err: err}
	}
}

// finishedOf is the stored form of a finished exchange.
func finishedOf(ex *exchange) conversation.Exchange {
	return conversation.Finished{Question: ex.question, Body: bodyKind(ex.body), Answer: ex.text, Note: ex.why,
		Model: ex.model, Origin: ex.origin, Partial: ex.partial, Cost: ex.cost, Hits: ex.hits, Cited: ex.cited, At: ex.at}.Build()
}

// drainSaves writes the exchanges still waiting when the program ends. The
// screen is gone, so a failure is silent; the writes use the same builder.
func (a *App) drainSaves() {
	for len(a.saveQueue) > 0 {
		ex := a.saveQueue[0]
		a.saveQueue = a.saveQueue[1:]
		a.saveNow(ex)
	}
}

func (a *App) saveNow(ex *exchange) {
	tgt := ex.conv
	if tgt == nil {
		return
	}
	st, err := a.convStore.open(a.env.StateDir, tgt.folder, true)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	id, _, err := st.Save(ctx, tgt.id, tgt.folder, tgt.workspace, finishedOf(ex), ex.at)
	if err == nil && tgt.id == "" && id != "" {
		tgt.id = id
	}
}

// saved takes the result of a write. A failure is a note and does not stop
// the chat. A session that is gone from the store, because another run
// deleted it, is let go of: the next answer starts a new one.
func (a *App) saved(msg savedMsg) {
	a.savingNow = false
	tgt := msg.ex.conv
	switch {
	case tgt == nil:
	case msg.err == nil && msg.sent != tgt.id:
		// The conversation was let go of while the write was under way: it
		// was deleted in the history screen. The write may have landed just
		// before the delete; either way the exchange names no place in the
		// store, and the id is not taken up again.
	case msg.err == nil:
		tgt.id = msg.id
		msg.ex.seq = msg.seq
		a.lastSaveErr = ""
	case errors.Is(msg.err, conversation.ErrGone) || errors.Is(msg.err, conversation.ErrOtherFolder):
		a.detach(tgt)
		a.notice(noteWarn, "The conversation is no longer in the session store, so the last answer was not saved. The next answer starts a new conversation.")
	default:
		text := "The answer was not saved: " + safetext.Truncate(safetext.Line(msg.err.Error()), 300)
		if text != a.lastSaveErr {
			a.lastSaveErr = text
			a.notice(noteWarn, text+". The chat goes on; it is not kept until the session store can be written.")
		}
	}
}

// detach lets go of a stored conversation that is not in the store any
// more: its id is cleared, so the next answer creates a new session, and the
// exchanges on screen no longer name a place in the store.
func (a *App) detach(tgt *convTarget) {
	if tgt == nil {
		return
	}
	tgt.id = ""
	for _, ex := range a.tr.items {
		if ex.conv == tgt {
			ex.seq = 0
		}
	}
}

// --- the history screen ---

type histTab int

const (
	tabSessions histTab = iota
	tabBookmarks
)

type historyModel struct {
	tab       histTab
	sessions  []conversation.Session
	bookmarks []conversation.Bookmark
	sel       [2]int
	// gen numbers what the screen is waiting for; a result of another
	// number is no longer wanted.
	gen     int
	loading bool
	busy    bool
	// confirm asks before target is deleted.
	confirm bool
	target  conversation.Session
	info    string
	errText string
}

type historyLoadedMsg struct {
	gen       int
	sessions  []conversation.Session
	bookmarks []conversation.Bookmark
	err       error
}

// histOp is a change the history screen makes.
type histOp int

const (
	opDeleteSession histOp = iota
	opExportSession
	opRemoveBookmark
)

type historyDoneMsg struct {
	gen  int
	op   histOp
	id   string
	path string
	err  error
}

// openHistory shows the history screen over the chat.
func (a *App) openHistory() tea.Cmd {
	a.hist = historyModel{gen: a.hist.gen}
	a.screen = scrHistory
	a.input.Blur()
	return a.loadHistory()
}

// closeHistory returns to the chat. What the screen was waiting for is no
// longer wanted.
func (a *App) closeHistory() tea.Cmd {
	a.hist.gen++
	return a.openChat()
}

// loadHistory reads the workspace's sessions and bookmarks. A chat that does
// not save has none to read.
func (a *App) loadHistory() tea.Cmd {
	h := &a.hist
	h.gen++
	if !a.keeps() {
		h.loading = false
		return nil
	}
	h.loading = true
	gen, ls, override, folder := h.gen, a.convStore, a.env.StateDir, a.rootPath
	return func() tea.Msg {
		msg := historyLoadedMsg{gen: gen}
		st, err := ls.open(override, folder, false)
		if errors.Is(err, conversation.ErrNoStore) {
			return msg // nothing was ever saved on this machine
		}
		if err != nil {
			msg.err = err
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if msg.sessions, msg.err = st.List(ctx, folder); msg.err != nil {
			return msg
		}
		msg.bookmarks, msg.err = st.Bookmarks(ctx, folder)
		return msg
	}
}

func (a *App) historyLoaded(msg historyLoadedMsg) {
	h := &a.hist
	if msg.gen != h.gen {
		return
	}
	h.loading, h.busy = false, false
	if msg.err != nil {
		h.errText = "The conversations could not be read: " + safetext.Truncate(safetext.Line(msg.err.Error()), 300)
		return
	}
	h.sessions, h.bookmarks = msg.sessions, msg.bookmarks
	h.sel[tabSessions] = min(h.sel[tabSessions], max(len(h.sessions)-1, 0))
	h.sel[tabBookmarks] = min(h.sel[tabBookmarks], max(len(h.bookmarks)-1, 0))
}

// rows is the number of rows in the open section.
func (h *historyModel) rows() int {
	if h.tab == tabBookmarks {
		return len(h.bookmarks)
	}
	return len(h.sessions)
}

func (a *App) updateHistory(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	h := &a.hist
	if key.String() == "ctrl+c" {
		a.stop() // an answer being written is kept as partial
		return tea.Quit
	}
	if h.confirm {
		// Only y deletes; any other key cancels.
		h.confirm = false
		if key.String() == "y" {
			return a.historyOp(opDeleteSession, h.target.ID)
		}
		return nil
	}
	h.info, h.errText = "", ""
	sel := &h.sel[h.tab]
	switch key.String() {
	case "esc", historyKey:
		return a.closeHistory()
	case "tab":
		h.tab = (h.tab + 1) % 2
		return nil
	case "up", "k":
		if *sel > 0 {
			*sel--
		}
		return nil
	case "down", "j":
		if *sel < h.rows()-1 {
			*sel++
		}
		return nil
	}
	if h.loading || h.busy {
		return nil
	}
	if h.tab == tabBookmarks {
		if *sel >= len(h.bookmarks) {
			return nil
		}
		b := h.bookmarks[*sel]
		switch key.String() {
		case "enter":
			if b.Citation == 0 {
				return a.resume(b.Session, b.Seq)
			}
			return a.showSource(b.Source.Hit(), b.Citation, true, scrHistory)
		case "d":
			return a.removeBookmark(b)
		}
		return nil
	}
	switch key.String() {
	case "n":
		return a.newConversation()
	case "enter":
		if *sel < len(h.sessions) {
			return a.resume(h.sessions[*sel].ID, 0)
		}
	case "d":
		if *sel < len(h.sessions) {
			h.confirm, h.target = true, h.sessions[*sel]
		}
	case "x":
		if *sel < len(h.sessions) {
			return a.historyOp(opExportSession, h.sessions[*sel].ID)
		}
	}
	return nil
}

// newConversation empties the transcript. The session is created when the
// next exchange finishes; the conversation that was open stays in the store.
func (a *App) newConversation() tea.Cmd {
	if a.asking {
		a.stop() // the stopped answer is saved to the conversation it was asked in
	}
	a.stopMotion()
	had := a.tr.selectedExchange() != nil
	a.tr, a.conv = newTranscript(), nil
	a.filters = index.Filter{}
	a.current = nil
	if had && a.keeps() {
		a.notice(noteInfo, "A new conversation. The one before is kept; "+historyKey+" opens the history.")
	}
	return a.closeHistory()
}

// historyOp deletes or exports the session id, in a command.
func (a *App) historyOp(op histOp, id string) tea.Cmd {
	h := &a.hist
	h.gen++
	h.busy = true
	gen, ls, override, folder, now := h.gen, a.convStore, a.env.StateDir, a.rootPath, a.now()
	return func() tea.Msg {
		msg := historyDoneMsg{gen: gen, op: op, id: id}
		st, err := ls.open(override, folder, false)
		if err != nil {
			msg.err = err
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if op == opDeleteSession {
			msg.err = st.Delete(ctx, id)
			return msg
		}
		sess, exchanges, err := st.Get(ctx, id)
		if err != nil {
			msg.err = err
			return msg
		}
		if sess.Folder != folder {
			msg.err = conversation.ErrOtherFolder
			return msg
		}
		dir, err := stateDir(override, folder, exportsDir)
		if err != nil {
			msg.err = err
			return msg
		}
		// A new file, never one that exists, and never inside the folder:
		// the writer of every export.
		data := []byte(conversation.Markdown(sess, exchanges, time.Local))
		msg.path, msg.err = export.WriteNew(dir, "session", now, data, folder)
		return msg
	}
}

// removeBookmark removes one bookmark. The exchange it points at is not
// changed.
func (a *App) removeBookmark(b conversation.Bookmark) tea.Cmd {
	h := &a.hist
	h.gen++
	h.busy = true
	gen, ls, override, folder := h.gen, a.convStore, a.env.StateDir, a.rootPath
	return func() tea.Msg {
		msg := historyDoneMsg{gen: gen, op: opRemoveBookmark}
		st, err := ls.open(override, folder, false)
		if err != nil {
			msg.err = err
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		msg.err = st.RemoveBookmark(ctx, b.Session, b.Seq, b.Citation)
		return msg
	}
}

// historyDone takes the result of a change. What a delete means for the open
// conversation holds whether or not the screen is still waiting for it.
func (a *App) historyDone(msg historyDoneMsg) tea.Cmd {
	gone := errors.Is(msg.err, conversation.ErrNotFound)
	if msg.op == opDeleteSession && (msg.err == nil || gone) && a.conv != nil && a.conv.id == msg.id {
		// The open conversation was deleted: the transcript stays, and the
		// next answer starts a new session.
		a.detach(a.conv)
	}
	h := &a.hist
	if msg.gen != h.gen || a.screen != scrHistory {
		return nil
	}
	h.busy = false
	switch {
	case msg.err != nil && !gone:
		h.errText = "That could not be done: " + safetext.Truncate(safetext.Line(msg.err.Error()), 300)
		return nil
	case msg.op == opExportSession && gone:
		h.errText = "That conversation is no longer in the session store."
	case msg.op == opExportSession:
		h.info = "exported " + displayPath(msg.path)
		return nil
	case msg.op == opDeleteSession:
		h.info = "deleted; no exported file and no note was removed"
	case msg.op == opRemoveBookmark:
		h.info = "bookmark removed"
	}
	// The lists are read again; what the line says stays.
	info, errText := h.info, h.errText
	cmd := a.loadHistory()
	h.info, h.errText = info, errText
	return cmd
}

// --- resuming ---

type resumeMsg struct {
	gen       int
	session   conversation.Session
	exchanges []conversation.Exchange
	// missing are the cited paths that are not files in the folder now.
	missing map[string]bool
	// focus is the exchange a bookmark points at, or 0.
	focus int
	err   error
}

// resume loads the session id into the transcript. focus is the number of
// the exchange to open at, for a bookmarked answer, or 0.
func (a *App) resume(id string, focus int) tea.Cmd {
	h := &a.hist
	h.gen++
	h.busy = true
	gen, ls, override, folder, root := h.gen, a.convStore, a.env.StateDir, a.rootPath, a.root
	return func() tea.Msg {
		msg := resumeMsg{gen: gen, focus: focus, missing: map[string]bool{}}
		st, err := ls.open(override, folder, false)
		if err != nil {
			msg.err = err
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if msg.session, msg.exchanges, msg.err = st.Get(ctx, id); msg.err != nil {
			return msg
		}
		// Looked up here and not in Update: one stat for each cited file.
		seen := map[string]bool{}
		for _, ex := range msg.exchanges {
			for _, c := range ex.Citations {
				if seen[c.Path] {
					continue
				}
				seen[c.Path] = true
				if root == nil || !sourceFileExists(root, filepath.FromSlash(c.Path)) {
					msg.missing[c.Path] = true
				}
			}
		}
		return msg
	}
}

// resumed fills the transcript with a stored conversation and makes it the
// one the next answer is added to.
func (a *App) resumed(msg resumeMsg) tea.Cmd {
	h := &a.hist
	if msg.gen != h.gen || a.screen != scrHistory {
		return nil
	}
	h.busy = false
	switch {
	case errors.Is(msg.err, conversation.ErrNotFound):
		h.errText = "That conversation is no longer in the session store."
		return a.loadHistoryKeeping()
	case msg.err != nil:
		h.errText = "The conversation could not be read: " + safetext.Truncate(safetext.Line(msg.err.Error()), 300)
		return nil
	case msg.session.Folder != a.rootPath:
		// The list is of this folder; a session of another one is not
		// opened here, whatever the store holds.
		h.errText = "That conversation belongs to another folder."
		return nil
	}
	if a.asking {
		a.stop() // the stopped answer is saved to the conversation it was asked in
	}
	a.stopMotion()
	conv := &convTarget{id: msg.session.ID, folder: msg.session.Folder, workspace: a.workspaceName()}
	tr := newTranscript()
	selected := -1
	for _, e := range msg.exchanges {
		tr.items = append(tr.items, restore(e, conv, msg.missing))
		if e.Seq == msg.focus {
			selected = len(tr.items) - 1
		}
	}
	focused := selected >= 0
	if !focused {
		selected = len(tr.items) - 1
	}
	tr.selected = selected
	a.tr, a.conv = tr, conv
	a.filters = index.Filter{}
	a.current = nil
	cmd := a.closeHistory()
	if focused {
		// A bookmarked answer: the conversation opens at it.
		a.focus = focusTranscript
		a.input.Blur()
		a.reveal(selected)
		return nil
	}
	return cmd
}

// loadHistoryKeeping reads the lists again and keeps the line that says why.
func (a *App) loadHistoryKeeping() tea.Cmd {
	info, errText := a.hist.info, a.hist.errText
	cmd := a.loadHistory()
	a.hist.info, a.hist.errText = info, errText
	return cmd
}

// restore is a stored exchange as the transcript shows it. Its model, its
// origin, its prompt cost, its partial flag, and its body are the stored
// ones. Its citations are places with no passage text: the rail, the
// reference line, and opening the file work; a copy or an export of one is
// its reference line.
func restore(e conversation.Exchange, conv *convTarget, missing map[string]bool) *exchange {
	ex := &exchange{question: e.Question, state: stDone, body: bodyOf(e.Body), text: e.Answer, partial: e.Partial,
		model: e.Model, origin: e.Origin, cost: e.Cost.LLMCost(), why: e.Note, at: e.At, stored: true, conv: conv, seq: e.Seq}
	most := 0
	for _, c := range e.Citations {
		most = max(most, c.Number)
	}
	ex.hits = make([]search.Hit, most)
	for _, c := range e.Citations {
		ex.hits[c.Number-1] = c.Hit()
		ex.cited = append(ex.cited, c.Number)
	}
	if e.Note != "" {
		level := noteWarn
		if e.Note == noModelNote {
			level = noteInfo
		}
		ex.notes = append(ex.notes, note{level, e.Note})
	}
	if ex.cost.Context > 0 && ex.cost.Used > 0 {
		ex.notes = append(ex.notes, note{noteInfo, costNote(ex.cost)})
	}
	said := map[string]bool{}
	for _, c := range e.Citations {
		if missing[c.Path] && !said[c.Path] {
			said[c.Path] = true
			ex.notes = append(ex.notes, note{noteWarn, "A cited note is gone from the folder: " + safetext.Line(c.Path)})
		}
	}
	return ex
}

// --- bookmarks ---

type bookmarkMsg struct {
	citation int
	set      bool
	err      error
}

// bookmark sets or removes the bookmark of an answer, or of one of its
// cited sources: citation is the citation number, or 0 for the answer. The
// bookmark is a pointer into the store, so only a saved exchange has one.
func (a *App) bookmark(ex *exchange, citation int) tea.Cmd {
	if !ex.answered() {
		return nil
	}
	if ex.conv == nil || ex.conv.id == "" || ex.seq == 0 {
		if !a.keeps() {
			a.setFlash("this conversation is not saved, so nothing in it can be bookmarked")
		} else {
			a.setFlash("this answer is not in the session store, so it cannot be bookmarked")
		}
		return nil
	}
	id, seq, folder := ex.conv.id, ex.seq, ex.conv.folder
	ls, override, now := a.convStore, a.env.StateDir, a.now()
	return func() tea.Msg {
		msg := bookmarkMsg{citation: citation}
		st, err := ls.open(override, folder, false)
		if err != nil {
			msg.err = err
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		msg.set, msg.err = st.ToggleBookmark(ctx, id, seq, citation, now)
		return msg
	}
}

func (a *App) bookmarked(msg bookmarkMsg) {
	what := "the answer"
	if msg.citation > 0 {
		what = fmt.Sprintf("source [%d]", msg.citation)
	}
	switch {
	case errors.Is(msg.err, conversation.ErrNotFound) || errors.Is(msg.err, conversation.ErrNoStore):
		a.setFlash("that answer is no longer in the session store, so it cannot be bookmarked")
	case msg.err != nil:
		a.setFlash("the bookmark could not be written: " + msg.err.Error())
	case msg.set:
		a.setFlash("bookmarked " + what + "; " + historyKey + " lists the bookmarks")
	default:
		a.setFlash("removed the bookmark of " + what)
	}
}

// --- the view ---

const histStamp = "2006-01-02 15:04"

// sessionRow is one session in the list: the time it was last added to, the
// number of exchanges, and the first question. The open one is marked.
func (a *App) sessionRow(s conversation.Session) string {
	mark := "  "
	if a.conv != nil && a.conv.id != "" && a.conv.id == s.ID {
		mark = "* "
	}
	return fmt.Sprintf("%s%s  %3d  %s", mark, s.Updated.Local().Format(histStamp), s.Exchanges, safetext.Line(s.Title(200)))
}

// bookmarkRow is one bookmark: the answer with its question and the start of
// its answer, or the source with its place and the question. Nothing of it
// is the bookmark's own text; it is read from the exchange.
func bookmarkRow(b conversation.Bookmark) string {
	question := strings.Join(strings.Fields(safetext.Line(b.Question)), " ")
	if b.Citation > 0 {
		c := b.Source
		return fmt.Sprintf("source  [%d] %s %s · %s", b.Citation, safetext.Line(c.Path),
			strings.Replace(c.Locator(), "-", "–", 1), question)
	}
	answer := b.Body.Sentence()
	if b.Body == conversation.Prose {
		answer = ""
		for _, line := range strings.Split(safetext.Display(b.Answer), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				answer = line
				break
			}
		}
	}
	return "answer  " + question + " · " + answer
}

func (a *App) historyView() string {
	h := &a.hist
	th := a.th
	inner := a.w - 4
	tabs := "  " + th.cursor.Render("[Sessions]") + "  " + th.dim.Render(" Bookmarks ")
	if h.tab == tabBookmarks {
		tabs = "  " + th.dim.Render(" Sessions ") + "  " + th.cursor.Render("[Bookmarks]")
	}
	head := []string{th.title.Render("idxr · history"), "", tabs, ""}

	var rows []string
	saves := a.keeps()
	switch {
	case !saves:
		rows = append(rows, indent(wrap(notSavedText, inner), "  ")...)
	case h.loading && h.rows() == 0:
		rows = append(rows, "  "+th.dim.Render("Reading the conversations…"))
	case h.tab == tabSessions && len(h.sessions) == 0:
		rows = append(rows, indent(wrap("No conversation of this workspace is stored yet. One is kept as soon as an answer finishes.", inner), "  ")...)
	case h.tab == tabBookmarks && len(h.bookmarks) == 0:
		rows = append(rows, indent(wrap("No bookmark yet. In the transcript (tab), b bookmarks the selected source and B the answer.", inner), "  ")...)
	}
	sel := h.sel[h.tab]
	if saves {
		row := func(i int, text string) {
			text = fit(text, inner)
			if i == sel && !h.confirm {
				rows = append(rows, th.cursor.Render("▸ ")+text)
			} else {
				rows = append(rows, "  "+text)
			}
		}
		if h.tab == tabSessions {
			for i, s := range h.sessions {
				row(i, a.sessionRow(s))
			}
		} else {
			for i, b := range h.bookmarks {
				row(i, bookmarkRow(b))
			}
		}
	}

	tail := []string{""}
	if h.confirm {
		tail = append(tail, indent(wrap(fmt.Sprintf("Delete the conversation %q with its %s and its bookmarks? Exported files and notes are kept. y delete · any other key cancel",
			safetext.Line(h.target.Title(40)), plural(h.target.Exchanges, "exchange", "exchanges")), inner), "  ")...)
	}
	if h.busy {
		tail = append(tail, "  "+th.dim.Render("Working…"))
	}
	if h.info != "" {
		tail = append(tail, th.accent.Render(fit("  "+elideMiddle(safetext.Line(h.info), inner), a.w)))
	}
	if h.errText != "" {
		for _, l := range wrap(h.errText, inner) {
			tail = append(tail, "  "+th.fail.Render(l))
		}
	}
	help := " ↑/↓ · enter resume · n new · d delete · x export · tab bookmarks · esc back"
	switch {
	case !saves:
		help = " n new conversation · esc back"
	case h.tab == tabBookmarks:
		help = " ↑/↓ · enter open · d remove · tab sessions · esc back"
	}
	// Window the list so the selected row stays visible. The confirmation
	// and the lines below it are reserved first and never cut.
	body := a.h - 1 - len(head) - len(tail)
	if body < 1 {
		body = 1
	}
	start := 0
	if sel >= body {
		start = sel - body + 1
	}
	if start > len(rows)-body {
		start = len(rows) - body
	}
	if start < 0 {
		start = 0
	}
	end := min(len(rows), start+body)
	out := append([]string{}, head...)
	out = append(out, rows[start:end]...)
	out = append(out, tail...)
	for len(out) < a.h-1 {
		out = append(out, "")
	}
	// On a screen too short for all of it the top gives way: what the
	// screen asks, and what it has just done, stay whole.
	if len(out) > a.h-1 {
		out = out[len(out)-(a.h-1):]
	}
	out = append(out, th.dim.Render(fit(help, a.w)))
	return strings.Join(out, "\n")
}
