package tui

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// The chat keeps its conversations: saving, the history screen, resuming,
// and bookmarks.

var bg = context.Background()

// sessionStore opens the world's session store beside the program, as a
// second run would.
func (w *world) sessionStore() *conversation.Store {
	w.t.Helper()
	s, err := conversation.Open(w.env.StateDir)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { s.Close() })
	return s
}

// root is the notes folder as the program names it: resolved.
func (w *world) root() string {
	w.t.Helper()
	root, err := index.ResolveRoot(w.notes)
	if err != nil {
		w.t.Fatal(err)
	}
	return root
}

// seed stores exchanges as one session of the notes folder.
func (w *world) seed(when time.Time, exchanges ...conversation.Exchange) string {
	w.t.Helper()
	s := w.sessionStore()
	id := ""
	for i, ex := range exchanges {
		var err error
		if id, _, err = s.Save(bg, id, w.root(), config.DefaultWorkspace, ex, when.Add(time.Duration(i)*time.Minute)); err != nil {
			w.t.Fatal(err)
		}
	}
	return id
}

func storedPricing() conversation.Exchange {
	return conversation.Exchange{Question: "what did we decide about pricing", Answer: "Usage tiers with a floor [1], as the deploy notes say [3].", Body: conversation.Prose,
		Model: "stored-model", Origin: "local", Cost: conversation.Cost{Prompt: 665, Context: 8192, Answer: 2048, Used: 4, Dropped: 1},
		Citations: []conversation.Citation{
			{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 5, LastLine: 10, Heading: "Pricing / Decision"},
			{Number: 3, Path: "projects/deploy.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Deploy"},
		}}
}

// saved waits until the exchange has been written to the store.
func (h *harness) saved(ex *exchange) {
	h.t.Helper()
	h.until("the exchange to be saved", func() bool { return ex.seq > 0 && !h.app.savingNow && len(h.app.saveQueue) == 0 })
}

// history opens the history screen and waits for its lists.
func (h *harness) history() {
	h.t.Helper()
	h.keys("ctrl+l")
	h.until("the history screen", func() bool { return h.app.screen == scrHistory && !h.app.hist.loading })
}

// idle waits for what the history screen started.
func (h *harness) idle() {
	h.t.Helper()
	h.until("the history screen to finish", func() bool { return !h.app.hist.busy && !h.app.hist.loading })
}

func (h *harness) sessions(w *world) []conversation.Session {
	h.t.Helper()
	list, err := w.sessionStore().List(bg, w.root())
	if err != nil {
		h.t.Fatal(err)
	}
	return list
}

func (w *world) exchangesOf(id string) []conversation.Exchange {
	w.t.Helper()
	_, exs, err := w.sessionStore().Get(bg, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return exs
}

// notices are the texts of the tool's own lines in the transcript.
func (h *harness) notices() []string {
	var out []string
	for _, item := range h.app.tr.items {
		if item.notice {
			for _, n := range item.notes {
				out = append(out, n.text)
			}
		}
	}
	return out
}

func countContaining(list []string, part string) int {
	n := 0
	for _, s := range list {
		if strings.Contains(s, part) {
			n++
		}
	}
	return n
}

// --- 4.1 saving ---

func TestFinishedExchangeIsSaved(t *testing.T) {
	w, _ := localWorld(t, "Usage tiers with a floor [1].\n")
	h := w.start(100, 40)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	h.saved(ex)

	list := h.sessions(w)
	if len(list) != 1 || list[0].Workspace != config.DefaultWorkspace || list[0].Folder != w.root() || list[0].First != "what did we decide about pricing" ||
		!conversation.ValidID(list[0].ID) || h.app.conv == nil || h.app.conv.id != list[0].ID {
		t.Fatalf("sessions %+v, open %+v", list, h.app.conv)
	}
	got := w.exchangesOf(list[0].ID)
	if len(got) != 1 {
		t.Fatalf("%d exchanges", len(got))
	}
	e := got[0]
	if e.Question != "what did we decide about pricing" || e.Answer != ex.text || e.Body != conversation.Prose || e.Partial ||
		e.Model != "qwen2.5-coder:3b" || e.Origin != "local" || e.Cost.Context != ex.cost.Context || e.Cost.Prompt != ex.cost.Prompt ||
		e.Cost.Used != ex.cost.Used || e.Cost.Dropped != ex.cost.Dropped || e.Cost.Context == 0 || e.At.IsZero() {
		t.Fatalf("stored exchange %+v, on screen cost %+v", e, ex.cost)
	}
	h1 := ex.hits[0]
	if want := []conversation.Citation{{Number: 1, Path: h1.Path, Kind: h1.Kind, FirstLine: h1.FirstLine, LastLine: h1.LastLine, Page: h1.Page, Heading: h1.HeadingPath}}; !reflect.DeepEqual(e.Citations, want) {
		t.Fatalf("stored citations %+v, want %+v", e.Citations, want)
	}

	// The first save is disclosed, in one notice: where the conversation is
	// kept and how to delete it.
	const kept = "This conversation is kept in ~/.local/state/idxr/sessions.db, which only you can read."
	if n := countContaining(h.notices(), kept); n != 1 {
		t.Fatalf("the disclosure is shown %d times: %q", n, h.notices())
	}
	if !strings.Contains(strings.Join(strings.Fields(h.screen()), " "), kept+" ctrl+l opens the history, where d deletes it; idxr sessions delete does the same.") {
		t.Fatalf("the disclosure is not on screen:\n%s", h.screen())
	}

	// The next answer is added to the same session, and is not disclosed
	// again.
	second := h.ask("rollback of a deploy")
	h.saved(second)
	if list := h.sessions(w); len(list) != 1 || list[0].Exchanges != 2 || second.seq != 2 {
		t.Fatalf("sessions %+v, seq %d", list, second.seq)
	}
	if n := countContaining(h.notices(), "This conversation is kept"); n != 1 {
		t.Fatalf("the disclosure is shown %d times", n)
	}

	// The store is private, and holds the place of a source, not its text.
	h.app.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		path := conversation.Path(w.env.StateDir) + suffix
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %o", path, info.Mode().Perm())
		}
		data, _ := os.ReadFile(path)
		if bytes.Contains(data, []byte(strings.TrimSpace(h1.Text)[:40])) {
			t.Errorf("%s holds the passage text", path)
		}
	}
	if info, err := os.Stat(w.env.StateDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory: %v, %v", info.Mode().Perm(), err)
	}
	// Nothing was written inside the folder.
	for _, f := range files(t, w.notes) {
		if strings.Contains(f, "sessions") {
			t.Fatalf("the folder holds %s", f)
		}
	}
}

// Every finished exchange is saved, whatever it ended as; a stopped answer
// is stored as partial.
func TestEveryOutcomeIsSaved(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	h := w.start(100, 40)
	h.untilChat()

	refused := h.ask("kind:spreadsheet what was decided")
	nothing := h.ask("folder:nowhere zeppelin maintenance schedule")
	srv.Set(func(s *llmtest.Server) { s.Answer = func([]llmtest.ChatMessage) []string { return nil } })
	empty := h.ask("what did we decide about pricing")
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"Usage ", "tiers ", "never ", "seen"} }
		s.BlockAfter = 2
	})
	h.typeText("rollback of a deploy")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	h.keys("esc")
	stopped := h.lastExchange()
	h.saved(stopped)

	if refused.body != bodyRefused || nothing.body != bodyNothing || empty.body != bodyPassages || !stopped.partial {
		t.Fatalf("bodies %v %v %v, partial %v", refused.body, nothing.body, empty.body, stopped.partial)
	}
	list := h.sessions(w)
	if len(list) != 1 || list[0].Exchanges != 4 {
		t.Fatalf("sessions %+v", list)
	}
	got := w.exchangesOf(list[0].ID)
	if e := got[0]; e.Body != conversation.Refused || e.Answer != "" || e.Note == "" || len(e.Citations) != 0 || e.Model != "" {
		t.Fatalf("refused: %+v", e)
	}
	if e := got[1]; e.Body != conversation.Nothing || e.Answer != "" || len(e.Citations) != 0 {
		t.Fatalf("nothing found: %+v", e)
	}
	if e := got[2]; e.Body != conversation.Passages || e.Answer != "" || e.Model != "" || len(e.Citations) != len(empty.hits) ||
		e.Note != "The chat model returned no text. Showing search results instead." || e.Cost.Context == 0 {
		t.Fatalf("model returned nothing: %+v", e)
	}
	if e := got[3]; e.Body != conversation.Prose || !e.Partial || e.Answer != "Usage tiers " || e.Model != "qwen2.5-coder:3b" ||
		e.Note != "Stopped. The text above is partial." || e.Whole() {
		t.Fatalf("stopped: %+v", e)
	}
}

// With no chat model the passages are shown, and that is saved too.
func TestPassagesWithoutAModelAreSaved(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 40)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	h.saved(ex)
	got := w.exchangesOf(h.app.conv.id)
	if len(got) != 1 || got[0].Body != conversation.Passages || got[0].Model != "" || got[0].Note != noModelNote ||
		len(got[0].Citations) != len(ex.hits) || got[0].Cost != (conversation.Cost{}) {
		t.Fatalf("stored %+v", got)
	}
}

// A folder given for one run is not a workspace: that chat does not save,
// and says so once.
func TestAFolderOnlyChatIsNotSaved(t *testing.T) {
	w, _ := localWorld(t)
	w.env.FolderArg = w.notes
	h := w.start(100, 40)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	h.ask("rollback of a deploy")
	h.settle()
	if n := countContaining(h.notices(), notSavedText); n != 1 {
		t.Fatalf("the chat says %d times that it is not saved: %q", n, h.notices())
	}
	if countContaining(h.notices(), "is kept in") != 0 || ex.seq != 0 || ex.conv != nil || len(h.app.saveQueue) != 0 {
		t.Fatalf("the exchange was queued or disclosed: %q", h.notices())
	}
	if exists(conversation.Path(w.env.StateDir)) {
		t.Fatal("a session store was written")
	}

	// The history screen lists nothing and says why.
	h.history()
	screen := h.screen()
	if !strings.Contains(screen, "idxr · history") || !strings.Contains(strings.Join(strings.Fields(screen), " "), notSavedText) ||
		len(h.app.hist.sessions) != 0 || h.app.hist.loading {
		t.Fatalf("history screen:\n%s", screen)
	}
	h.keys("tab", "enter", "d", "x", "y")
	h.settle()
	if h.app.screen != scrHistory || h.app.hist.busy || exists(conversation.Path(w.env.StateDir)) {
		t.Fatal("a key did something in a chat that does not save")
	}
	h.keys("esc")
	// Nothing can be bookmarked.
	h.keys("tab", "B")
	if !strings.Contains(h.app.flash, "is not saved") {
		t.Fatalf("flash %q", h.app.flash)
	}
	h.keys("b")
	h.settle()
	if !strings.Contains(h.app.flash, "is not saved") || exists(conversation.Path(w.env.StateDir)) {
		t.Fatalf("flash %q", h.app.flash)
	}
}

// A save that fails is a note, and the chat goes on.
func TestAFailedSaveIsANote(t *testing.T) {
	w, _ := localWorld(t)
	// The state directory cannot be made: a file is in its place.
	if err := os.MkdirAll(filepath.Dir(w.env.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.env.StateDir, []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := w.start(100, 40)
	h.untilChat()
	first := h.ask("what did we decide about pricing")
	h.until("the failure", func() bool { return countContaining(h.notices(), "The answer was not saved") == 1 })
	if first.seq != 0 || first.body != bodyProse || h.app.asking || h.app.screen != scrChat {
		t.Fatalf("the chat stopped: seq %d body %v", first.seq, first.body)
	}
	if got, _ := os.ReadFile(w.env.StateDir); string(got) != "in the way" {
		t.Fatal("the file in the way was changed")
	}
	// The same failure is said once, not after every answer.
	second := h.ask("rollback of a deploy")
	h.until("the second save", func() bool { return !h.app.savingNow && len(h.app.saveQueue) == 0 })
	h.settle()
	if second.body != bodyProse || countContaining(h.notices(), "The answer was not saved") != 1 {
		t.Fatalf("notices %q", h.notices())
	}
	// It cannot be bookmarked, and says why.
	h.keys("tab", "B")
	if !strings.Contains(h.app.flash, "not in the session store") {
		t.Fatalf("flash %q", h.app.flash)
	}
}

// A store this build does not use is reported and left alone.
func TestAStoreOfANewerVersionIsNotWritten(t *testing.T) {
	w, _ := localWorld(t)
	s := w.sessionStore()
	s.Close()
	data, err := os.ReadFile(conversation.Path(w.env.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	copy(data[60:64], []byte{0, 0, 0, 7}) // the user version in the header
	if err := os.WriteFile(conversation.Path(w.env.StateDir), data, 0o600); err != nil {
		t.Fatal(err)
	}
	h := w.start(100, 40)
	h.untilChat()
	h.ask("what did we decide about pricing")
	h.until("the failure", func() bool { return countContaining(h.notices(), "newer version of idxr") == 1 })
	h.history()
	if !strings.Contains(h.app.hist.errText, "newer version of idxr") {
		t.Fatalf("history error %q", h.app.hist.errText)
	}
	h.app.Close()
	if after, _ := os.ReadFile(conversation.Path(w.env.StateDir)); !bytes.Equal(after, data) {
		t.Fatal("the newer store was written")
	}
}

// A session another run deleted is let go of: the next answer starts a new
// one.
func TestASessionThatIsGoneStartsANewOne(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(100, 40)
	h.untilChat()
	first := h.ask("what did we decide about pricing")
	h.saved(first)
	old := h.app.conv.id
	if err := w.sessionStore().Delete(bg, old); err != nil {
		t.Fatal(err)
	}
	second := h.ask("rollback of a deploy")
	h.until("the failed save", func() bool { return countContaining(h.notices(), "no longer in the session store") == 1 })
	if h.app.conv.id != "" || second.seq != 0 || first.seq != 0 {
		t.Fatalf("the id was not cleared: %q, seq %d and %d", h.app.conv.id, first.seq, second.seq)
	}
	third := h.ask("fusion constant")
	h.saved(third)
	list := h.sessions(w)
	if len(list) != 1 || list[0].ID == old || list[0].ID != h.app.conv.id || list[0].Exchanges != 1 || list[0].First != "fusion constant" {
		t.Fatalf("sessions %+v", list)
	}
	// The transcript still shows all three.
	questions := 0
	for _, item := range h.app.tr.items {
		if !item.notice {
			questions++
		}
	}
	if questions != 3 {
		t.Fatalf("%d questions on screen", questions)
	}
}

// Switching workspace starts a session of the other folder, and an answer
// stopped by the switch is saved where it was asked.
func TestSessionsFollowTheWorkspace(t *testing.T) {
	w, srv := localWorld(t)
	work := w.addWork()
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen2.5-coder:3b"
		w.withWork(work)(c)
	})
	h := w.start(100, 30)
	h.untilChat()
	first := h.ask("what did we decide about pricing")
	h.saved(first)
	notesID := h.app.conv.id

	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"Usage ", "tiers ", "never ", "seen"} }
		s.BlockAfter = 2
	})
	h.typeText("rollback of a deploy")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	h.keys("ctrl+g", "down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	h.until("the stopped answer to be saved", func() bool { return !h.app.savingNow && len(h.app.saveQueue) == 0 })
	if got := w.exchangesOf(notesID); len(got) != 2 || !got[1].Partial || got[1].Question != "rollback of a deploy" {
		t.Fatalf("the notes session holds %+v", got)
	}

	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 0; s.Answer = nil })
	plan := h.ask("spring plan milestones")
	h.saved(plan)
	s := w.sessionStore()
	inWork, err := s.List(bg, work)
	if err != nil || len(inWork) != 1 || inWork[0].Workspace != "work" || inWork[0].First != "spring plan milestones" || inWork[0].ID == notesID {
		t.Fatalf("work sessions %+v, %v", inWork, err)
	}
	// The answer the switch stopped was saved under its own workspace's
	// name, not the one that was being switched to.
	if inNotes, _ := s.List(bg, w.root()); len(inNotes) != 1 || inNotes[0].Exchanges != 2 || inNotes[0].Workspace != config.DefaultWorkspace {
		t.Fatalf("notes sessions %+v", inNotes)
	}
	// The history screen lists the open workspace's sessions only.
	h.history()
	if len(h.app.hist.sessions) != 1 || h.app.hist.sessions[0].ID != inWork[0].ID {
		t.Fatalf("history lists %+v", h.app.hist.sessions)
	}
}

// Leaving the program from the history screen while an answer is being
// written keeps the answer, as partial, like leaving from the chat.
func TestQuittingFromTheHistoryScreenKeepsTheAnswer(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(100, 30)
	h.untilChat()
	h.typeText("rollback of a deploy")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	h.keys("ctrl+l", "ctrl+c")
	h.until("the program to quit", func() bool { return h.quit })
	h.settle()
	h.app.Close() // waits for the save, as the program does when it ends
	list := h.sessions(w)
	if len(list) != 1 {
		t.Fatalf("sessions %+v", list)
	}
	if got := w.exchangesOf(list[0].ID); len(got) != 1 || !got[0].Partial || got[0].Answer != "Usage tiers " {
		t.Fatalf("stored %+v", got)
	}
}

// A chat whose workspace was removed from the list has no workspace to keep
// its conversation for: it stops saving, and says so, also when another
// workspace was added meanwhile and is the active one.
func TestAChatWhoseWorkspaceWasRemovedStopsSaving(t *testing.T) {
	w, _ := localWorld(t)
	work := w.addWork()
	h := w.start(100, 30)
	h.untilChat()
	first := h.ask("what did we decide about pricing")
	h.saved(first)

	h.keys("ctrl+g", "d", "y")
	h.until("the removal", func() bool { return len(h.app.cfg.Workspaces) == 0 && !h.app.ws.saving })
	h.keys("a")
	h.typeText("work")
	h.keys("enter")
	h.typeText(work)
	h.keys("enter")
	h.until("the new workspace", func() bool { return len(h.app.cfg.Workspaces) == 1 && !h.app.ws.saving })
	h.keys("esc")
	if h.app.screen != scrChat || h.app.rootPath != w.root() || h.app.cfg.Active != "work" {
		t.Fatalf("screen %v, folder %s, active %s", h.app.screen, h.app.rootPath, h.app.cfg.Active)
	}
	second := h.ask("rollback of a deploy")
	h.settle()
	if second.seq != 0 || countContaining(h.notices(), notSavedText) != 1 {
		t.Fatalf("seq %d, notices %q", second.seq, h.notices())
	}
	s := w.sessionStore()
	if inWork, _ := s.List(bg, work); len(inWork) != 0 {
		t.Fatalf("the answer was saved for the other workspace: %+v", inWork)
	}
	if inNotes, _ := s.List(bg, w.root()); len(inNotes) != 1 || inNotes[0].Exchanges != 1 || inNotes[0].Workspace != config.DefaultWorkspace {
		t.Fatalf("notes sessions %+v", inNotes)
	}
}

// --- 4.2 the history screen ---

func TestHistoryScreen(t *testing.T) {
	w, _ := localWorld(t)
	older := w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing())
	h := w.start(80, 24)
	h.untilChat()
	ex := h.ask("rollback of a deploy")
	h.saved(ex)
	open := h.app.conv.id

	h.history()
	screen := h.screen()
	checkWidth(t, screen, 80)
	lines := strings.Split(screen, "\n")
	if lines[0] != "idxr · history" || !strings.Contains(lines[2], "[Sessions]") || !strings.Contains(lines[2], "Bookmarks") {
		t.Fatalf("head:\n%s", screen)
	}
	// Newest first; the open one is marked; each row has the time, the
	// number of exchanges, and the first question.
	if !strings.HasPrefix(lines[4], "▸ * ") || !strings.HasSuffix(lines[4], "    1  rollback of a deploy") ||
		lines[5] != "    2026-12-01 09:00    1  what did we decide about pricing" {
		t.Fatalf("rows:\n%s", screen)
	}
	if got := lines[len(lines)-1]; got != " ↑/↓ · enter resume · n new · d delete · x export · tab bookmarks · esc back" {
		t.Fatalf("help %q", got)
	}
	if h.app.hist.sessions[0].ID != open || h.app.hist.sessions[1].ID != older {
		t.Fatalf("sessions %+v", h.app.hist.sessions)
	}

	// tab: the other section, and back.
	h.keys("tab")
	screen = h.screen()
	if !strings.Contains(screen, "[Bookmarks]") || !strings.Contains(screen, "No bookmark yet.") ||
		!strings.HasSuffix(screen, " ↑/↓ · enter open · d remove · tab sessions · esc back") {
		t.Fatalf("bookmarks section:\n%s", screen)
	}
	h.keys("enter", "d") // nothing to open or remove
	h.keys("tab")
	if h.app.hist.tab != tabSessions {
		t.Fatal("tab did not come back")
	}

	// esc returns to the chat as it was.
	h.keys("down", "esc")
	if h.app.screen != scrChat || h.app.focus != focusInput || h.lastExchange() != ex || h.app.conv.id != open {
		t.Fatal("esc did not return to the chat")
	}
	// The key opens it from the transcript too, and closes it again.
	h.keys("tab")
	h.history()
	h.keys("ctrl+l")
	if h.app.screen != scrChat {
		t.Fatal("ctrl+l did not close the screen")
	}
}

func TestHistoryScreenWindowsItsRows(t *testing.T) {
	w, _ := localWorld(t)
	for i := 0; i < 30; i++ {
		ex := storedPricing()
		ex.Question = fmt.Sprintf("question number %02d %s", i, strings.Repeat("with a very long tail ", 6))
		w.seed(time.Date(2026, 12, 1, 9, i, 0, 0, time.Local), ex)
	}
	h := w.start(80, 24)
	h.untilChat()
	h.history()
	for _, size := range [][2]int{{80, 24}, {40, 12}, {120, 40}, {40, 10}} {
		h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		// Walk to the end and back: the selected row is always on screen,
		// nothing is wider than the terminal, and the help row stays last.
		for i := 0; i < 29; i++ {
			h.keys("down")
		}
		for step := 0; step < 2; step++ {
			screen := h.screen()
			checkWidth(t, screen, size[0])
			lines := strings.Split(screen, "\n")
			if len(lines) != size[1] {
				t.Fatalf("%v: %d lines", size, len(lines))
			}
			sel := h.app.hist.sel[tabSessions]
			want := fmt.Sprintf("question number %02d", 29-sel)
			found := false
			for _, l := range lines {
				if strings.HasPrefix(l, "▸ ") && strings.Contains(l, want[:min(len(want), size[0]-30)]) {
					found = true
				}
			}
			if !found {
				t.Fatalf("%v: the selected row %d is not on screen:\n%s", size, sel, screen)
			}
			if !strings.HasPrefix(lines[len(lines)-1], " ↑/↓ · enter resume") {
				t.Fatalf("%v: last line %q", size, lines[len(lines)-1])
			}
			for i := 0; i < 29; i++ {
				h.keys("up")
			}
		}
		// The confirmation is never cut, at any size.
		h.keys("d")
		if screen := strings.Join(strings.Fields(h.screen()), " "); !strings.Contains(screen, "y delete · any other key cancel") {
			t.Fatalf("%v: the confirmation is cut:\n%s", size, h.screen())
		}
		checkWidth(t, h.screen(), size[0])
		h.keys("esc")
	}
}

func TestHistoryDeleteAsksFirst(t *testing.T) {
	w, _ := localWorld(t)
	keep := w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing())
	gone := w.seed(time.Date(2026, 12, 2, 9, 0, 0, 0, time.Local), storedPricing(), storedPricing())
	if _, err := w.sessionStore().ToggleBookmark(bg, gone, 1, 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	exported := filepath.Join(w.env.StateDir, exportsDir, "session-keep.md")
	if err := os.MkdirAll(filepath.Dir(exported), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exported, []byte("an export\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	notes := files(t, w.notes)
	h := w.start(80, 24)
	h.untilChat()
	h.history()

	h.keys("d")
	screen := strings.Join(strings.Fields(h.screen()), " ")
	if !h.app.hist.confirm || !strings.Contains(screen, `Delete the conversation "what did we decide about pricing" with its 2 exchanges and its bookmarks?`) ||
		!strings.Contains(screen, "y delete · any other key cancel") {
		t.Fatalf("confirmation:\n%s", h.screen())
	}
	// Any key but y cancels: enter, n, Y, esc, d.
	for _, k := range []string{"enter", "n", "Y", "esc", "x"} {
		h.keys(k)
		h.settle()
		if h.app.hist.confirm || h.app.screen != scrHistory || len(h.sessions(w)) != 2 {
			t.Fatalf("%q did not cancel", k)
		}
		h.keys("d")
	}
	h.keys("y")
	h.idle()
	h.until("the list", func() bool { return len(h.app.hist.sessions) == 1 })
	if list := h.sessions(w); len(list) != 1 || list[0].ID != keep {
		t.Fatalf("sessions %+v", list)
	}
	if marks, _ := w.sessionStore().Bookmarks(bg, w.root()); len(marks) != 0 {
		t.Fatalf("bookmarks %+v", marks)
	}
	if !strings.Contains(h.screen(), "deleted; no exported file and no note was removed") {
		t.Fatalf("screen:\n%s", h.screen())
	}
	// No file and no note was removed.
	if got, _ := os.ReadFile(exported); string(got) != "an export\n" || !reflect.DeepEqual(files(t, w.notes), notes) {
		t.Fatal("a delete removed a file")
	}
}

// Deleting the open session clears its id and keeps the transcript; the next
// answer starts a new session.
func TestDeletingTheOpenSession(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(100, 30)
	h.untilChat()
	first := h.ask("what did we decide about pricing")
	h.saved(first)
	old := h.app.conv.id
	h.history()
	h.keys("d", "y")
	h.idle()
	h.until("the list", func() bool { return len(h.app.hist.sessions) == 0 })
	if h.app.conv == nil || h.app.conv.id != "" || first.seq != 0 {
		t.Fatalf("the id was not cleared: %+v, seq %d", h.app.conv, first.seq)
	}
	h.keys("esc")
	if h.lastExchange() != first || !strings.Contains(h.screen(), "what did we decide about pricing") {
		t.Fatalf("the transcript did not stay:\n%s", h.screen())
	}
	// What is on screen from the deleted session cannot be bookmarked.
	h.keys("tab", "B")
	if !strings.Contains(h.app.flash, "not in the session store") {
		t.Fatalf("flash %q", h.app.flash)
	}
	h.keys("esc")
	second := h.ask("rollback of a deploy")
	h.saved(second)
	list := h.sessions(w)
	if len(list) != 1 || list[0].ID == old || list[0].Exchanges != 1 || list[0].First != "rollback of a deploy" || second.seq != 1 {
		t.Fatalf("sessions %+v", list)
	}
}

func TestHistoryExport(t *testing.T) {
	w, _ := localWorld(t)
	partial := conversation.Exchange{Question: "half", Answer: "PARTIAL-TEXT", Body: conversation.Prose, Partial: true}
	id := w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing(), partial)
	h := w.start(100, 24)
	h.untilChat()
	h.app.now = func() time.Time { return fixedClock }
	folder := files(t, w.notes)
	h.history()
	h.keys("x")
	h.idle()
	path := filepath.Join(w.env.StateDir, exportsDir, "session-20261208-090507.md")
	if h.app.hist.info != "exported "+displayPath(path) || !strings.Contains(h.screen(), "exported ~/.local/state/idxr/exports/session-20261208-090507.md") {
		t.Fatalf("info %q:\n%s", h.app.hist.info, h.screen())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Conversation in default, 2026-12-01 09:00\n\n" +
		"# what did we decide about pricing\n\nUsage tiers with a floor [1], as the deploy notes say [3].\n\n---\n\n## Sources cited\n\n" +
		"- [1] `pricing.md`, lines 5-10, Pricing / Decision\n- [3] `projects/deploy.md`, lines 1-3, Deploy\n\n" +
		"---\n\nLeft out of 2: exchange 2 (partial). Only a whole answer written by a model is exported.\n"
	if string(got) != want {
		t.Fatalf("exported:\n%s\nwant:\n%s", got, want)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	// A second export in the same second is a second file, never the first
	// one again; nothing lands in the folder; the session is unchanged.
	h.keys("x")
	h.idle()
	if !exists(filepath.Join(w.env.StateDir, exportsDir, "session-20261208-090507-2.md")) || !reflect.DeepEqual(files(t, w.notes), folder) {
		t.Fatalf("files %v", files(t, w.env.StateDir))
	}
	if exs := w.exchangesOf(id); len(exs) != 2 {
		t.Fatalf("the session changed: %+v", exs)
	}
}

// --- 4.3 resuming ---

func TestResumeASession(t *testing.T) {
	w, srv := localWorld(t)
	stopped := conversation.Exchange{Question: "half an answer", Answer: "Half an", Body: conversation.Prose, Partial: true,
		Model: "stored-model", Origin: "local", Note: "Stopped. The text above is partial."}
	passages := conversation.Exchange{Question: "no model then", Body: conversation.Passages, Note: noModelNote,
		Citations: []conversation.Citation{{Number: 1, Path: "projects/deploy.md", Kind: "markdown", FirstLine: 1, LastLine: 3}}}
	refused := conversation.Exchange{Question: "kind:x what", Body: conversation.Refused, Note: "The filter kind:x is not known."}
	id := w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing(), stopped, passages, refused,
		conversation.Exchange{Question: "small", Body: conversation.NoRoom}, conversation.Exchange{Question: "the last question asked", Body: conversation.Nothing})
	h := w.start(100, 60)
	h.untilChat()
	h.history()
	h.keys("enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })

	if h.app.conv == nil || h.app.conv.id != id || h.app.focus != focusInput {
		t.Fatalf("open conversation %+v", h.app.conv)
	}
	var got []*exchange
	for _, item := range h.app.tr.items {
		if item.notice {
			t.Fatalf("a notice was carried over: %+v", item.notes)
		}
		got = append(got, item)
	}
	if len(got) != 6 {
		t.Fatalf("%d exchanges", len(got))
	}
	// The model, its origin, the prompt cost, the partial flag, and the
	// body are the stored ones.
	first := got[0]
	if first.question != "what did we decide about pricing" || first.text != "Usage tiers with a floor [1], as the deploy notes say [3]." ||
		first.body != bodyProse || first.partial || first.model != "stored-model" || first.origin != "local" || !first.stored || first.seq != 1 ||
		first.cost.Prompt != 665 || first.cost.Context != 8192 || first.cost.Used != 4 || first.cost.Dropped != 1 || !first.answered() {
		t.Fatalf("first exchange %+v", first)
	}
	// The citations are places with no passage text, under their numbers.
	if !reflect.DeepEqual(first.cited, []int{1, 3}) || len(first.hits) != 3 || first.hits[0].Path != "pricing.md" || first.hits[0].Locator() != "lines 5-10" ||
		first.hits[2].Path != "projects/deploy.md" || first.hits[0].Text != "" || first.hits[0].HeadingPath != "Pricing / Decision" {
		t.Fatalf("cited %v hits %s", first.cited, hitSummary(first))
	}
	if !got[1].partial || got[1].body != bodyProse || got[2].body != bodyPassages || got[3].body != bodyRefused || got[4].body != bodyNoRoom || got[5].body != bodyNothing {
		t.Fatal("the bodies were not restored")
	}
	screen := h.screen()
	for _, want := range []string{
		"Usage tiers with a floor [1], as the deploy notes say [3].",
		"· Prompt: about 665 of 8,192 tokens; answer reserve 2,048; sources 4 of 5.",
		"Half an", "! Stopped. The text above is partial.",
		"No answer was written; the passages found were shown instead.", "· " + noModelNote,
		"The question was not asked.", "! The filter kind:x is not known.",
		"No answer was written.", "Nothing relevant to that question was found in this folder.",
	} {
		if !strings.Contains(screen, want) {
			t.Fatalf("the screen lacks %q:\n%s", want, screen)
		}
	}
	checkWidth(t, screen, 100)
	// The status line names the model of the selected answer.
	h.keys("tab", "[", "[", "[", "[", "[")
	if h.app.tr.selectedExchange() != first || !strings.Contains(h.screen(), "stored-model (local)") {
		t.Fatalf("the first answer is not selected:\n%s", h.screen())
	}
	rail := h.screen()
	if !strings.Contains(rail, "▸ [1] pricing.md  lines 5–10") || !strings.Contains(rail, "[3] projects/deploy.md  lines 1–3") {
		t.Fatalf("rail:\n%s", rail)
	}
	h.keys("esc")

	// The next answer uses the recent turns and the previous question, as a
	// live chat does, and is added to the session.
	before := len(chatBodies(srv))
	next := h.ask("what did we decide about pricing again")
	h.saved(next)
	bodies := chatBodies(srv)
	if len(bodies) != before+1 {
		t.Fatalf("%d chat requests", len(bodies)-before)
	}
	prompt := bodies[len(bodies)-1]
	// A prompt holds the last two turns of the conversation: the partial
	// answer and the question that found nothing, which stands in the
	// prompt as the fixed sentence. The bodies that are not part of a
	// conversation, the passages and the refusal, are not among them.
	for _, want := range []string{"half an answer", "Half an", "the last question asked", conversation.NothingAnswer} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, absent := range []string{"no model then", "kind:x what"} {
		if strings.Contains(prompt, absent) {
			t.Fatalf("the prompt holds %q, which is not part of the conversation", absent)
		}
	}
	exs := w.exchangesOf(id)
	if len(exs) != 7 || exs[6].Question != "what did we decide about pricing again" || next.seq != 7 || next.stored {
		t.Fatalf("%d exchanges, seq %d", len(exs), next.seq)
	}
	if list := h.sessions(w); len(list) != 1 {
		t.Fatalf("a second session was made: %+v", list)
	}
}

// chatBodies are the bodies of the chat requests the fake service received.
func chatBodies(srv *llmtest.Server) []string {
	var out []string
	for _, r := range srv.Requests() {
		if r.Path == "/api/chat" || r.Path == "/v1/chat/completions" {
			out = append(out, r.Body)
		}
	}
	return out
}

// A follow-up that names no subject is searched with the last stored
// question.
func TestResumedFollowUpUsesThePreviousQuestion(t *testing.T) {
	w, _ := localWorld(t)
	w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing())
	h := w.start(100, 40)
	h.untilChat()
	alone := h.ask("why exactly")
	if alone.body != bodyNothing {
		t.Fatalf("on its own the question found %s", hitSummary(alone))
	}
	h.history()
	h.keys("down", "enter") // the stored session; the open one is first
	h.until("the resumed chat", func() bool {
		return h.app.screen == scrChat && h.app.conv != nil && h.app.conv.id != "" && len(h.app.tr.items) == 1
	})
	ex := h.ask("why exactly")
	if ex.body != bodyProse || len(ex.hits) == 0 || ex.hits[0].Path != "pricing.md" {
		t.Fatalf("the follow-up found %s", hitSummary(ex))
	}
}

// A citation of a resumed conversation copies and exports as its reference
// line: the passage is not stored.
func TestStoredCitationIsItsReferenceLine(t *testing.T) {
	w, _ := localWorld(t)
	w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing())
	got := fakeClipboard(t, "exit 0")
	h := w.start(100, 40)
	h.untilChat()
	h.app.now = func() time.Time { return fixedClock }
	h.history()
	h.keys("enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })

	h.keys("tab", "y")
	if flash := h.untilFlash(); flash != flashCopied {
		t.Fatalf("flash %q", flash)
	}
	if want := "`pricing.md`, lines 5-10, Pricing / Decision\n"; got() != want {
		t.Fatalf("copied %q, want %q", got(), want)
	}
	// The second citation, from the source view.
	h.keys("j")
	h.openSourceView()
	h.keys("y")
	h.untilFlash()
	if want := "`projects/deploy.md`, lines 1-3, Deploy\n"; got() != want {
		t.Fatalf("copied from the source view %q, want %q", got(), want)
	}
	h.keys("esc")

	// The exported answer keeps the answer and lists the references.
	h.keys("w")
	flash := h.untilFlash()
	path := filepath.Join(w.env.StateDir, exportsDir, "answer-20261208-090507.md")
	if flash != "exported "+displayPath(path) {
		t.Fatalf("flash %q", flash)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "# what did we decide about pricing\n\nUsage tiers with a floor [1], as the deploy notes say [3].\n\n---\n\n## Sources cited\n\n" +
		"- [1] `pricing.md`, lines 5-10, Pricing / Decision\n- [3] `projects/deploy.md`, lines 1-3, Deploy\n"
	if string(data) != want {
		t.Fatalf("exported:\n%s\nwant:\n%s", data, want)
	}
}

// Opening a stored citation shows the file as it is now, at the cited
// lines, and says so.
func TestStoredCitationOpensTheFile(t *testing.T) {
	w, _ := localWorld(t)
	w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing())
	h := w.start(100, 40)
	h.untilChat()
	h.history()
	h.keys("enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })
	h.keys("tab")
	h.openSourceView()
	screen := h.screen()
	if !strings.Contains(strings.Join(strings.Fields(screen), " "), "From a stored conversation: the passage was not kept, so this is the file as it is now.") ||
		!strings.Contains(screen, "pricing.md · Pricing / Decision · lines 5–10 · citation [1]") {
		t.Fatalf("source view:\n%s", screen)
	}
	marked := 0
	for i, l := range h.app.src.doc().lines {
		if l.marked {
			marked++
			if l.num < 5 || l.num > 10 {
				t.Fatalf("line %d (index %d) is marked", l.num, i)
			}
		}
	}
	if marked != 6 || !strings.Contains(screen, "▌  5 │ ## Decision") {
		t.Fatalf("%d lines marked:\n%s", marked, screen)
	}
	checkWidth(t, screen, 100)
	h.keys("esc")
	if h.app.screen != scrChat || h.app.focus != focusTranscript {
		t.Fatal("esc did not return to the transcript")
	}
}

func TestANewConversation(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(100, 40)
	h.untilChat()
	first := h.ask("what did we decide about pricing")
	h.saved(first)
	old := h.app.conv.id
	h.history()
	h.keys("n")
	if h.app.screen != scrChat || h.app.conv != nil || h.app.tr.selectedExchange() != nil {
		t.Fatalf("the chat is not new: %+v", h.app.conv)
	}
	for _, item := range h.app.tr.items {
		if !item.notice {
			t.Fatalf("the transcript holds %q", item.question)
		}
	}
	if strings.Contains(h.screen(), "what did we decide about pricing") || !strings.Contains(h.screen(), "A new conversation.") {
		t.Fatalf("screen:\n%s", h.screen())
	}
	// The next answer starts a session; the one before is kept, and the
	// prompt holds nothing of it.
	second := h.ask("rollback of a deploy")
	h.saved(second)
	list := h.sessions(w)
	if len(list) != 2 || list[0].ID == old || list[0].Exchanges != 1 || list[1].ID != old || h.app.conv.id != list[0].ID || second.seq != 1 {
		t.Fatalf("sessions %+v", list)
	}
}

func TestResumeSaysWhenACitedNoteIsGone(t *testing.T) {
	w, _ := localWorld(t)
	ex := storedPricing()
	ex.Citations = append(ex.Citations, conversation.Citation{Number: 4, Path: "../outside.md", Kind: "markdown", FirstLine: 1, LastLine: 1})
	w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), ex)
	// A file outside the folder that a stored path points at.
	if err := os.WriteFile(filepath.Join(w.home, "outside.md"), []byte("OUTSIDE-SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := w.start(100, 40)
	h.untilChat()
	if err := os.Remove(filepath.Join(w.notes, "projects", "deploy.md")); err != nil {
		t.Fatal(err)
	}
	h.history()
	h.keys("enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })
	screen := h.screen()
	if !strings.Contains(screen, "! A cited note is gone from the folder: projects/deploy.md") || strings.Contains(screen, "gone from the folder: pricing.md") {
		t.Fatalf("screen:\n%s", screen)
	}
	// A path that leaves the folder is not a note of the folder: it is
	// reported as gone, and opening it reads nothing.
	if !strings.Contains(screen, "! A cited note is gone from the folder: ../outside.md") {
		t.Fatalf("screen:\n%s", screen)
	}
	h.keys("tab", "j", "j")
	h.openSourceView()
	if view := h.screen(); strings.Contains(view, "OUTSIDE-SECRET") || !strings.Contains(view, "This file can no longer be read.") {
		t.Fatalf("source view:\n%s", view)
	}
	h.keys("esc", "k")
	h.openSourceView()
	if view := h.screen(); !strings.Contains(view, "This file can no longer be read.") {
		t.Fatalf("source view of the deleted note:\n%s", view)
	}
}

// --- 4.4 bookmarks ---

func TestBookmarkKeys(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(100, 40)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	h.saved(ex)
	id := h.app.conv.id
	if len(ex.cited) < 2 {
		t.Fatalf("the answer cites %v", ex.cited)
	}
	marks := func() []conversation.Bookmark {
		t.Helper()
		list, err := w.sessionStore().Bookmarks(bg, w.root())
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	press := func(k string) string {
		t.Helper()
		h.keys(k)
		return h.untilFlash()
	}

	// b: the selected citation, here the second.
	h.keys("tab", "j")
	second := ex.cited[1]
	if flash := press("b"); flash != fmt.Sprintf("bookmarked source [%d]; ctrl+l lists the bookmarks", second) {
		t.Fatalf("flash %q", flash)
	}
	// B: the answer.
	if flash := press("B"); flash != "bookmarked the answer; ctrl+l lists the bookmarks" {
		t.Fatalf("flash %q", flash)
	}
	got := marks()
	if len(got) != 2 || got[0].Citation != 0 || got[0].Session != id || got[0].Seq != 1 ||
		got[1].Citation != second || got[1].Source.Path != ex.hits[second-1].Path || got[1].Question != "what did we decide about pricing" {
		t.Fatalf("bookmarks %+v", got)
	}
	// A second press removes it.
	if flash := press("b"); flash != fmt.Sprintf("removed the bookmark of source [%d]", second) {
		t.Fatalf("flash %q", flash)
	}
	if got := marks(); len(got) != 1 || got[0].Citation != 0 {
		t.Fatalf("bookmarks %+v", got)
	}
	if flash := press("B"); flash != "removed the bookmark of the answer" {
		t.Fatalf("flash %q", flash)
	}
	if got := marks(); len(got) != 0 {
		t.Fatalf("bookmarks %+v", got)
	}
	// In the question field the keys type.
	h.keys("esc")
	h.typeText("bB")
	if h.app.input.Value() != "bB" || len(marks()) != 0 {
		t.Fatalf("the field holds %q", h.app.input.Value())
	}
	// The exchange was not changed by any of it.
	if exs := w.exchangesOf(id); len(exs) != 1 || exs[0].Answer != ex.text || len(exs[0].Citations) != len(ex.cited) {
		t.Fatalf("the exchange changed: %+v", exs)
	}
}

func TestBookmarksInTheHistoryScreen(t *testing.T) {
	w, _ := localWorld(t)
	id := w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), storedPricing(),
		conversation.Exchange{Question: "and the rollback", Answer: "\n\nRun the script [1].\nThen check.", Body: conversation.Prose,
			Citations: []conversation.Citation{{Number: 1, Path: "projects/deploy.md", Kind: "markdown", FirstLine: 1, LastLine: 3}}},
		conversation.Exchange{Question: "a third", Answer: "Third.", Body: conversation.Prose})
	s := w.sessionStore()
	for i, b := range [][2]int{{1, 3}, {2, 0}} {
		if _, err := s.ToggleBookmark(bg, id, b[0], b[1], time.Date(2026, 12, 2, 9, i, 0, 0, time.Local)); err != nil {
			t.Fatal(err)
		}
	}
	h := w.start(100, 40)
	h.untilChat()
	h.history()
	h.keys("tab")
	screen := h.screen()
	// Newest first: the answer with its question and its first line, then
	// the source with its place and the question.
	if !strings.Contains(screen, "▸ answer  and the rollback · Run the script [1].") ||
		!strings.Contains(screen, "  source  [3] projects/deploy.md lines 1–3 · what did we decide about pricing") {
		t.Fatalf("bookmarks:\n%s", screen)
	}
	checkWidth(t, screen, 100)

	// A source bookmark opens the source view, and esc comes back here.
	h.keys("down", "enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	if view := h.screen(); !strings.Contains(view, "projects/deploy.md") || !strings.Contains(view, "citation [3]") || !strings.Contains(view, "From a stored conversation") {
		t.Fatalf("source view:\n%s", view)
	}
	h.keys("esc")
	if h.app.screen != scrHistory || h.app.hist.tab != tabBookmarks || h.app.hist.sel[tabBookmarks] != 1 {
		t.Fatalf("esc went to screen %v", h.app.screen)
	}

	// An answer bookmark resumes the session at its exchange.
	h.keys("up", "enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })
	sel := h.app.tr.selectedExchange()
	if h.app.conv.id != id || sel == nil || sel.question != "and the rollback" || h.app.focus != focusTranscript || len(h.app.tr.items) != 3 {
		t.Fatalf("resumed at %+v", sel)
	}
	if !strings.Contains(h.screen(), "▸ [1] projects/deploy.md") {
		t.Fatalf("the bookmarked answer's rail is not on screen:\n%s", h.screen())
	}

	// d removes a bookmark, at once, and the exchange is unchanged.
	h.keys("esc")
	h.history()
	h.keys("tab", "d")
	h.idle()
	h.until("the list", func() bool { return len(h.app.hist.bookmarks) == 1 })
	left, _ := s.Bookmarks(bg, w.root())
	if len(left) != 1 || left[0].Citation != 3 || !strings.Contains(h.screen(), "bookmark removed") {
		t.Fatalf("bookmarks %+v:\n%s", left, h.screen())
	}
	if exs := w.exchangesOf(id); len(exs) != 3 || exs[1].Answer != "\n\nRun the script [1].\nThen check." {
		t.Fatalf("the exchange changed: %+v", exs)
	}
}

// --- what the store holds is text from outside ---

// A store can have been written by anything. Nothing in it reaches the
// terminal as it is: not from the history screen, not from the confirmation,
// and not from a resumed transcript.
func TestStoredTextCannotDriveTheTerminal(t *testing.T) {
	w, _ := localWorld(t)
	const esc = "\x1b]0;owned\x07\x1b[2J\x1b[H"
	hostile := conversation.Exchange{Question: "question" + esc + "\r\nsecond line‮", Answer: "answer" + esc + " [1]\n\n\x1b]52;c;ZXZpbA==\x07", Body: conversation.Prose,
		Model: "model" + esc, Origin: "origin" + esc, Note: "note" + esc,
		Citations: []conversation.Citation{{Number: 1, Path: "path" + esc + ".md", Kind: "markdown", FirstLine: 1, LastLine: 2, Heading: "heading" + esc}}}
	id := w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), hostile)
	s := w.sessionStore()
	for _, c := range []int{0, 1} {
		if _, err := s.ToggleBookmark(bg, id, 1, c, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	h := w.start(100, 40)
	h.untilChat()
	clean := func(when string) {
		t.Helper()
		raw := h.raw()
		// Colour sequences are the program's own; nothing else is.
		for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\x1b[H", "\r", "‮"} {
			if strings.Contains(raw, bad) {
				t.Fatalf("%s: the screen holds %q", when, bad)
			}
		}
		if !strings.Contains(h.screen(), "owned") {
			t.Fatalf("%s: the stored text is not shown at all:\n%s", when, h.screen())
		}
	}
	h.history()
	clean("the session list")
	h.keys("d")
	clean("the confirmation")
	h.keys("esc", "tab")
	clean("the bookmark list")
	h.keys("tab", "enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })
	clean("the resumed transcript")
	h.keys("tab")
	clean("the rail and the status line")
	h.keys("enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	clean("the source view")
}

// A session of another folder is not listed, and is not opened even when it
// is asked for by id.
func TestHistoryIsOfThisFolderOnly(t *testing.T) {
	w, _ := localWorld(t)
	s := w.sessionStore()
	other, _, err := s.Save(bg, "", "/somewhere/else", "other", storedPricing(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ToggleBookmark(bg, other, 1, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	h := w.start(100, 40)
	h.untilChat()
	h.history()
	if len(h.app.hist.sessions) != 0 || len(h.app.hist.bookmarks) != 0 {
		t.Fatalf("the screen lists %+v", h.app.hist.sessions)
	}
	h.run(h.app.resume(other, 0))
	h.idle()
	if h.app.screen != scrHistory || h.app.conv != nil || !strings.Contains(h.app.hist.errText, "another folder") {
		t.Fatalf("the session was opened: %q", h.app.hist.errText)
	}
	h.run(h.app.historyOp(opExportSession, other))
	h.idle()
	if h.app.hist.info != "" || h.app.hist.errText == "" || len(files(t, w.env.StateDir)) != 0 {
		t.Fatalf("the session was exported: %q", h.app.hist.info)
	}
}

// Exchanges that finish while an earlier save waits behind a locked store
// are written when the program closes.
func TestSavesWaitingAtQuitAreWritten(t *testing.T) {
	w, _ := localWorld(t)
	st, err := conversation.Open(w.env.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	path := conversation.Path(w.env.StateDir)
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	h := w.start(100, 40)
	h.untilChat()
	h.ask("the first question")
	h.ask("the second question")
	if len(h.app.saveQueue) != 1 {
		t.Fatalf("%d exchanges waiting", len(h.app.saveQueue))
	}
	if _, err := db.Exec(`COMMIT`); err != nil {
		t.Fatal(err)
	}
	h.app.Close()
	st, err = conversation.OpenExisting(w.env.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sessions, err := st.ListAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Exchanges != 2 {
		t.Fatalf("%d sessions; %+v", len(sessions), sessions)
	}
}
