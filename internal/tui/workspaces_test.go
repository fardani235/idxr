package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// addWork writes a second corpus and returns its folder.
func (w *world) addWork() string {
	w.t.Helper()
	work := filepath.Join(w.home, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "plan.md"),
		[]byte("# Plan\n\nThe spring plan names three milestones for the bakery and its sourdough starter.\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
	return work
}

func (w *world) withWork(work string) func(*config.Config) {
	return func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	}
}

func (w *world) saved() config.Config {
	w.t.Helper()
	cfg, _, err := config.Load(w.cfgPath)
	if err != nil {
		w.t.Fatal(err)
	}
	return cfg
}

func (w *world) configText() string {
	w.t.Helper()
	data, _ := os.ReadFile(w.cfgPath)
	return string(data)
}

// Task 5.1 and 5.2: ctrl+g opens the screen; enter saves the choice and opens
// the other folder, with the transcript cleared.
func TestWorkspaceScreenSwitches(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(w.withWork(work))
	h := w.start(100, 30)
	h.untilChat()
	h.ask("pricing floor")
	if len(h.app.tr.items) < 2 {
		t.Fatal("no exchange to clear")
	}
	if !strings.Contains(h.screen(), "ctrl+g workspaces") {
		t.Fatalf("the footer does not name the key:\n%s", h.screen())
	}

	h.keys("ctrl+g")
	if h.app.screen != scrWorkspaces {
		t.Fatalf("screen %v", h.app.screen)
	}
	s := h.screen()
	if !strings.Contains(s, "idxr · workspaces") || !strings.Contains(s, "* default  ~/notes") || !strings.Contains(s, "work     ~/work") {
		t.Fatalf("%s", s)
	}
	checkWidth(t, s, 100)
	h.keys("down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	if cfg := w.saved(); cfg.Active != "work" {
		t.Fatalf("active %q", cfg.Active)
	}
	for _, item := range h.app.tr.items {
		if !item.notice {
			t.Fatalf("the transcript kept an exchange of the old folder")
		}
	}
	if !h.app.filters.Empty() || h.app.current != nil || h.app.input.Value() != "" {
		t.Fatal("the question state was kept")
	}
	if !strings.Contains(h.eventNotes(), "Indexed ~/work") {
		t.Fatalf("%s", h.screen())
	}

	// esc leaves the screen and writes nothing.
	before := w.configText()
	h.keys("ctrl+g", "up", "esc")
	h.settle()
	if h.app.screen != scrChat || h.app.rootPath != work || w.configText() != before {
		t.Fatalf("esc changed something: %v %s", h.app.screen, h.app.rootPath)
	}
	// Choosing the open workspace changes nothing.
	h.keys("ctrl+g", "enter")
	h.settle()
	if h.app.screen != scrChat || w.configText() != before {
		t.Fatal("choosing the open workspace wrote the file")
	}
}

// Task 5.2: a switch while an answer is written stops it.
func TestWorkspaceSwitchStopsAnAnswer(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	work := w.addWork()
	cfg := w.saved()
	cfg.Workspaces = append(cfg.Workspaces, config.Workspace{Name: "work", Folder: work})
	if err := config.Save(w.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	// The work folder needs its own confirmation of nothing: the local
	// backend sends nothing off the machine.
	h := w.start(100, 30)
	h.untilChat()
	h.typeText("what did we decide about pricing")
	h.keys("enter")
	h.untilScreen("Usage tiers")
	if !h.app.asking {
		t.Fatal("the answer is not being written")
	}
	h.keys("ctrl+g", "down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	if h.app.asking || strings.Contains(h.screen(), "Usage tiers") {
		t.Fatalf("the answer was not stopped and cleared:\n%s", h.screen())
	}
}

// Task 5.2: a save that fails keeps the open corpus and shows the error.
func TestWorkspaceSwitchThatCannotSave(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not hold for root")
	}
	w := newWorld(t)
	work := w.addWork()
	w.configure(w.withWork(work))
	h := w.start(100, 30)
	h.untilChat()
	before := w.configText()
	dir := filepath.Dir(w.cfgPath)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	h.keys("ctrl+g", "down", "enter")
	h.until("the error", func() bool { return !h.app.ws.saving && h.app.ws.errText != "" })
	if h.app.screen != scrWorkspaces || h.app.rootPath != w.notes || h.app.store == nil {
		t.Fatalf("the open corpus changed: %v %s", h.app.screen, h.app.rootPath)
	}
	if h.app.cfg.Active != "default" || w.configText() != before {
		t.Fatal("the list in memory or on disk changed")
	}
	if !strings.Contains(h.screen(), "write configuration") {
		t.Fatalf("%s", h.screen())
	}
}

// A workspace whose folder is missing is refused, and the corpus stays.
func TestWorkspaceSwitchToAMissingFolder(t *testing.T) {
	w := newWorld(t)
	w.configure(w.withWork(filepath.Join(w.home, "gone")))
	h := w.start(100, 30)
	h.untilChat()
	h.keys("ctrl+g", "down", "enter")
	h.until("the error", func() bool { return !h.app.ws.saving && h.app.ws.errText != "" })
	if h.app.rootPath != w.notes || w.saved().Active != "default" || !strings.Contains(h.app.ws.errText, "gone") {
		t.Fatalf("%s %q", h.app.rootPath, h.app.ws.errText)
	}
}

// Task 5.3: add, rename, and remove, each written only when it is done.
func TestWorkspaceScreenEdits(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(nil)
	h := w.start(100, 30)
	h.untilChat()
	before := w.configText()

	// Add: a name, then a folder; esc on the way writes nothing.
	h.keys("ctrl+g", "a")
	h.typeText("job")
	h.keys("esc")
	if w.configText() != before || h.app.ws.mode != wsList {
		t.Fatal("a cancelled add wrote the file")
	}
	h.keys("a")
	h.typeText("bad name")
	h.keys("enter")
	if h.app.ws.mode != wsAddName || !strings.Contains(h.app.ws.errText, "is not 1 to 64") {
		t.Fatalf("%v %q", h.app.ws.mode, h.app.ws.errText)
	}
	for range "bad name" {
		h.keys("backspace")
	}
	h.typeText("work")
	h.keys("enter")
	if h.app.ws.mode != wsAddFolder || w.configText() != before {
		t.Fatal("the name step wrote the file")
	}
	h.typeText(work)
	h.keys("enter")
	h.until("the add", func() bool { return !h.app.ws.saving && h.app.ws.mode == wsList })
	cfg := w.saved()
	if len(cfg.Workspaces) != 2 || cfg.Workspaces[1].Name != "work" || cfg.Workspaces[1].Folder != work || cfg.Active != "default" {
		t.Fatalf("%+v", cfg)
	}
	if !strings.Contains(h.screen(), "work     ~/work") || h.app.ws.sel != 1 {
		t.Fatalf("%s", h.screen())
	}
	// The same folder again is refused, with the folder named.
	h.keys("a")
	h.typeText("again")
	h.keys("enter")
	h.typeText(work)
	h.keys("enter")
	h.until("the refusal", func() bool { return !h.app.ws.saving && h.app.ws.errText != "" })
	if !strings.Contains(h.app.ws.errText, work) || len(w.saved().Workspaces) != 2 {
		t.Fatalf("%q", h.app.ws.errText)
	}
	h.keys("esc")

	// Rename the selected one.
	h.keys("r")
	for range "work" {
		h.keys("backspace")
	}
	h.typeText("job")
	h.keys("enter")
	h.until("the rename", func() bool { return !h.app.ws.saving && h.app.ws.mode == wsList })
	if cfg := w.saved(); cfg.Workspaces[1].Name != "job" || cfg.Workspaces[1].Folder != work {
		t.Fatalf("%+v", cfg)
	}

	// Remove asks first; any key but y cancels.
	before = w.configText()
	h.keys("d")
	if !strings.Contains(h.screen(), "Remove the workspace job? Its folder and its index are kept.") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("n")
	if w.configText() != before || h.app.ws.mode != wsList {
		t.Fatal("a cancelled removal wrote the file")
	}
	h.keys("d", "y")
	h.until("the removal", func() bool { return !h.app.ws.saving && len(h.app.cfg.Workspaces) == 1 })
	if cfg := w.saved(); len(cfg.Workspaces) != 1 || cfg.Active != "default" {
		t.Fatalf("%+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(work, "plan.md")); err != nil {
		t.Fatal("the folder was touched")
	}
	// The open corpus stays.
	if h.app.rootPath != w.notes || h.app.store == nil {
		t.Fatal("removing another workspace closed the corpus")
	}
}

// The list is windowed on a short terminal: the selected row and the
// removal question are always drawn.
func TestWorkspaceScreenScrolls(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) {
		for i := range 30 {
			name := fmt.Sprintf("w%02d", i)
			folder := filepath.Join(w.home, name)
			if err := os.MkdirAll(folder, 0o755); err != nil {
				w.t.Fatal(err)
			}
			c.Workspaces = append(c.Workspaces, config.Workspace{Name: name, Folder: folder})
		}
	})
	h := w.start(100, 24)
	h.untilChat()
	h.keys("ctrl+g")
	for range 30 {
		h.keys("down")
	}
	if h.app.ws.sel != 30 || !strings.Contains(h.screen(), "w29") || !strings.Contains(h.screen(), "▸") {
		t.Fatalf("selected %d:\n%s", h.app.ws.sel, h.screen())
	}
	h.keys("d")
	if !strings.Contains(h.screen(), "Remove the workspace w29?") {
		t.Fatalf("no confirmation:\n%s", h.screen())
	}
	h.keys("n")
}

// A folder given for the run is the folder the settings describe after a
// workspace change that does not switch corpora, and the last workspace can
// be removed while its corpus stays open.
func TestOneRunFolderSurvivesAWorkspaceEdit(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(nil)
	w.env.FolderArg = work
	h := w.start(100, 30)
	h.untilChat()
	h.keys("ctrl+g", "d", "y")
	h.until("the removal", func() bool { return !h.app.ws.saving && len(h.app.cfg.Workspaces) == 0 })
	if h.app.rootPath != work || h.app.cfg.Folder != work {
		t.Fatalf("root %q, folder %q", h.app.rootPath, h.app.cfg.Folder)
	}
	if h.app.store == nil {
		t.Fatal("the corpus was closed")
	}
	if !strings.Contains(h.screen(), "There is no workspace yet.") {
		t.Fatalf("%s", h.screen())
	}
}

// Removing the open workspace opens the one that is active now; its index is
// kept on disk.
func TestWorkspaceRemoveTheOpenOne(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(w.withWork(work))
	h := w.start(100, 30)
	h.untilChat()
	_, file := index.Location(w.cache, w.notes)
	h.keys("ctrl+g", "d", "y")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	if cfg := w.saved(); cfg.Active != "work" || len(cfg.Workspaces) != 1 {
		t.Fatalf("%+v", cfg)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the index of the removed workspace is gone: %v", err)
	}
}

// Task 5.1 and 5.5: setup opens the screen with the same key, a typed path
// with spaces stays, and esc returns without saving.
func TestWorkspaceScreenFromSetup(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	w.env.ForceSetup = true
	h := w.start(100, 40)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	if !strings.Contains(h.screen(), "ctrl+g workspaces") {
		t.Fatalf("the help does not name the key:\n%s", h.screen())
	}
	before := w.configText()
	h.app.setup.folder.SetValue("")
	h.typeText("/tmp/a folder with spaces")
	h.keys("ctrl+g")
	if h.app.screen != scrWorkspaces {
		t.Fatalf("screen %v", h.app.screen)
	}
	h.keys("esc")
	if h.app.screen != scrSetup || h.app.setup.folder.Value() != "/tmp/a folder with spaces" || w.configText() != before {
		t.Fatalf("%v %q", h.app.screen, h.app.setup.folder.Value())
	}
	// At 80 columns the help still names the keys and how to leave.
	h.send(tea.WindowSizeMsg{Width: 80, Height: 40})
	if s := h.screen(); !strings.Contains(s, "ctrl+g") || !strings.Contains(s, "ctrl+r check") || !strings.Contains(s, "esc cancel") {
		t.Fatalf("%s", s)
	}
}

// Task 5.4: setup writes the active workspace's folder; the list in memory is
// the normalized one written.
func TestSetupWritesTheActiveWorkspace(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	moved := filepath.Join(w.home, "moved")
	if err := os.CopyFS(moved, os.DirFS(w.notes)); err != nil {
		t.Fatal(err)
	}
	w.configure(w.withWork(work))
	w.env.ForceSetup = true
	h := w.start(100, 44)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	h.app.setup.folder.SetValue(moved)
	h.confirmSetup()
	h.untilChat()
	cfg := w.saved()
	if cfg.Active != "default" || cfg.Workspaces[0].Folder != moved || cfg.Workspaces[1].Folder != work {
		t.Fatalf("%+v", cfg.Workspaces)
	}
	if h.app.cfg.Workspaces[0].Folder != moved || h.app.cfg.Folder != moved || h.app.rootPath != moved {
		t.Fatalf("%+v %s", h.app.cfg, h.app.rootPath)
	}
	// Another workspace's folder is refused.
	h.keys("ctrl+s")
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	h.app.setup.folder.SetValue(work)
	h.confirmSetup()
	h.until("the refusal", func() bool { return !h.app.setup.saving && h.app.setup.errText != "" })
	if !strings.Contains(h.app.setup.errText, "both name the folder") || w.saved().Workspaces[0].Folder != moved {
		t.Fatalf("%q", h.app.setup.errText)
	}
}

// Task 5.4: the first run creates "default"; with a configuration, a folder
// argument is opened for the run and not saved.
func TestFolderArgument(t *testing.T) {
	w := newWorld(t)
	w.env.FolderArg = w.notes
	h := w.start(100, 44)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	if h.app.setup.folder.Value() != w.notes {
		t.Fatalf("not pre-filled: %q", h.app.setup.folder.Value())
	}
	h.confirmSetup()
	h.untilChat()
	if cfg := w.saved(); cfg.Active != "default" || len(cfg.Workspaces) != 1 || cfg.Workspaces[0].Folder != w.notes {
		t.Fatalf("%+v", cfg)
	}

	other := newWorld(t)
	work := other.addWork()
	other.configure(nil)
	before := other.configText()
	other.env.FolderArg = work
	h = other.start(100, 30)
	h.untilChat()
	if h.app.rootPath != work || h.app.cfg.Folder != other.notes || other.configText() != before {
		t.Fatalf("%s %s", h.app.rootPath, h.app.cfg.Folder)
	}
	// The screen says the folder is for this run; choosing a workspace
	// replaces it.
	h.keys("ctrl+g")
	if !strings.Contains(h.screen(), "Open for this run: ~/work") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("enter")
	h.until("the notes", func() bool { return h.app.screen == scrChat && h.app.rootPath == other.notes })
	if h.app.env.FolderArg != "" {
		t.Fatal("the folder of the run still applies")
	}
}

// An empty list is a first run: setup opens and creates the first one.
func TestEmptyListOpensSetup(t *testing.T) {
	w := newWorld(t)
	if err := config.Save(w.cfgPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	h := w.start(100, 44)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	if !h.app.setup.first {
		t.Fatal("an empty list is not a first run")
	}
	h.app.setup.folder.SetValue(w.notes)
	h.confirmSetup()
	h.untilChat()
	if cfg := w.saved(); cfg.Active != "default" || cfg.Workspaces[0].Folder != w.notes {
		t.Fatalf("%+v", cfg)
	}
}

// A hostile folder name is cleaned on the screen.
func TestWorkspaceScreenIsSafe(t *testing.T) {
	w := newWorld(t)
	evil := filepath.Join(w.home, "n\x1b[2J‮gnp\x07")
	if err := os.MkdirAll(evil, 0o755); err != nil {
		if errors.Is(err, os.ErrInvalid) {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	w.configure(w.withWork(evil))
	h := w.start(100, 30)
	h.untilChat()
	h.keys("ctrl+g")
	raw := h.raw()
	for _, bad := range []string{"\x1b[2J", "‮", "\x07"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("raw %q on the screen", bad)
		}
	}
}

// remoteConfirmed configures remote embeddings and chat at an endpoint, with
// a second workspace, and confirms the choices for the notes folder in the
// setup screen. It returns the harness at the chat, the endpoint, and the
// work folder.
func remoteConfirmed(t *testing.T) (*world, *harness, *llmtest.Server, string) {
	t.Helper()
	w := newWorld(t)
	srv := llmtest.NewServer()
	t.Cleanup(srv.Close)
	w.environ["IDXR_API_KEY"] = "sk-env-cccccccccccccccccccccccc"
	work := w.addWork()
	w.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
		c.Remote.URL = srv.URL + "/v1"
		c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "text-embedding-test"
		c.Chat.Backend, c.Chat.RemoteModel = config.ChatRemote, "gpt-test"
	})
	h := w.start(100, 44)
	h.untilScreen("has not been confirmed here")
	h.confirmSetup()
	h.untilChat()
	return w, h, srv, work
}

// A confirmation is for the folder the setup screen showed: a switch to a
// workspace that was never confirmed is shown in setup first, and nothing of
// its folder is sent.
func TestWorkspaceSwitchNeedsItsOwnConfirmation(t *testing.T) {
	_, h, srv, work := remoteConfirmed(t)
	sent := srv.Count("/v1/embeddings")
	// A confirmation that was left unused must not carry over either.
	h.app.egressConfirmed = true
	h.keys("ctrl+g", "down", "enter")
	h.untilScreen("has not been confirmed here")
	h.settle()
	if h.app.screen != scrSetup || h.app.rootPath == work && h.app.store != nil {
		t.Fatalf("the work folder opened unconfirmed: %v", h.app.screen)
	}
	if n := srv.Count("/v1/embeddings"); n != sent {
		t.Fatalf("%d embedding requests were sent for an unconfirmed folder", n-sent)
	}
}

// A folder given for one run that was never confirmed is not opened, and a
// confirmation in the setup screen, which shows the active folder, does not
// reach it.
func TestOneRunFolderIsNotConfirmedUnseen(t *testing.T) {
	w, h, srv, work := remoteConfirmed(t)
	h.app.Close()
	w.env.FolderArg = work
	h = w.start(100, 44)
	h.untilScreen("the folder given for this run")
	if !strings.Contains(strings.Join(strings.Fields(h.screen()), " "), "~/work") || h.app.env.FolderArg != "" {
		t.Fatalf("%s", h.screen())
	}
	h.confirmSetup()
	h.untilChat()
	if h.app.rootPath != w.notes {
		t.Fatalf("opened %s", h.app.rootPath)
	}
	_, file := index.Location(w.cache, work)
	if _, err := os.Stat(file); err == nil {
		t.Fatal("an index, and so a confirmation, was made for the folder of the run")
	}
	// What was sent after the restart is the notes folder's, which was
	// confirmed; nothing for the work folder.
	for _, r := range srv.Requests() {
		if strings.Contains(string(r.Body), "spring plan") {
			t.Fatalf("the work folder's text was sent")
		}
	}
}

// A setup save drops a folder given for the run and opens the folder the
// screen showed, so a confirmation never reaches the run's folder.
func TestSetupSaveDropsTheRunFolder(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(nil)
	w.env.FolderArg = work
	h := w.start(100, 44)
	h.untilChat()
	if h.app.rootPath != work {
		t.Fatalf("%s", h.app.rootPath)
	}
	h.ask("spring plan")
	h.keys("ctrl+s")
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	if h.app.setup.folder.Value() != w.notes {
		t.Fatalf("setup shows %q", h.app.setup.folder.Value())
	}
	h.confirmSetup()
	h.until("the notes", func() bool { return h.app.screen == scrChat && h.app.rootPath == w.notes })
	if h.app.env.FolderArg != "" {
		t.Fatal("the run's folder still applies")
	}
	for _, item := range h.app.tr.items {
		if !item.notice {
			t.Fatal("the transcript of the run's folder was kept")
		}
	}
}

// On a first run the folder argument only pre-fills the field: what is saved
// and confirmed is what the field holds.
func TestFirstRunOpensTheSavedFolder(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.env.FolderArg = work
	h := w.start(100, 44)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	h.app.setup.folder.SetValue(w.notes)
	h.confirmSetup()
	h.untilChat()
	if h.app.rootPath != w.notes || w.saved().Workspaces[0].Folder != w.notes {
		t.Fatalf("%s", h.app.rootPath)
	}
	_, file := index.Location(w.cache, work)
	if _, err := os.Stat(file); err == nil {
		t.Fatal("the folder argument was indexed though the field was changed")
	}
}

// When the workspace screen changes the active workspace under setup, the
// folder field follows, so a save does not write the old folder into the new
// active workspace.
func TestSetupFieldFollowsTheActiveWorkspace(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(w.withWork(work))
	w.env.ForceSetup = true
	h := w.start(100, 44)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	h.keys("ctrl+g", "d", "y")
	h.until("the removal", func() bool { return !h.app.ws.saving && len(h.app.cfg.Workspaces) == 1 })
	if h.app.screen == scrWorkspaces {
		h.keys("esc")
	}
	h.until("setup or chat", func() bool { return h.app.screen == scrSetup || h.app.screen == scrChat })
	if h.app.setup.folder.Value() != work {
		t.Fatalf("the field holds %q", h.app.setup.folder.Value())
	}
}
