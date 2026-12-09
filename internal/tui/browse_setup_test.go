package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

// A first run opens the folder browser from the folder row, enters a
// directory, and chooses it; the field then holds the chosen folder.
func TestSetupFolderBrowserChoosesAFolder(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)

	h := w.start(80, 30)
	h.untilScreen("Folder to index")
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")
	h.untilScreen("notes")

	// Home lists: Use this folder, .., notes. Enter notes, then choose it.
	h.keys("down", "down", "enter")
	h.settle()
	h.keys("enter")
	h.settle()

	if h.app.setup.browse != nil {
		t.Fatal("the browser stayed open")
	}
	if h.app.screen != scrSetup {
		t.Fatal("choosing a folder left the setup screen")
	}
	want, err := filepath.EvalSymlinks(w.notes)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.app.setup.folder.Value(); got != want {
		t.Fatalf("folder = %q, want %q", got, want)
	}
	if h.app.setup.row != rowFolder {
		t.Fatal("focus did not return to the folder row")
	}
}

// Cancelling the browser keeps the typed folder, and keys typed while it is
// open do not reach the setup form.
func TestSetupFolderBrowserCancelKeepsTheValue(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)

	h := w.start(80, 30)
	h.untilScreen("Folder to index")
	before := h.app.setup.folder.Value()
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")

	h.typeText("x") // the folder field must not see this
	h.keys("tab")   // nor may the form move
	h.settle()
	if h.app.setup.row != rowFolder {
		t.Fatal("a form key moved the row while the browser was open")
	}

	h.keys("esc")
	h.settle()
	if h.app.setup.browse != nil {
		t.Fatal("esc did not close the browser")
	}
	if got := h.app.setup.folder.Value(); got != before {
		t.Fatalf("folder = %q, want the unchanged %q", got, before)
	}
	if h.app.screen != scrSetup {
		t.Fatal("esc left the setup screen instead of closing the browser")
	}
}

// Hidden directories are listed, because the folders this browser is for can
// live under a dot directory.
func TestSetupFolderBrowserListsHiddenDirectories(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)
	if err := os.Mkdir(filepath.Join(w.home, ".secret"), 0o755); err != nil {
		t.Fatal(err)
	}

	h := w.start(80, 30)
	h.untilScreen("Folder to index")
	h.keys("ctrl+o")
	h.untilScreen(".secret")
}

// A folder chosen in the browser is saved by the setup screen like a typed
// one, and the index opens for it.
func TestSetupFolderBrowserSaveKeepsTheFolder(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)
	w.configure(func(c *config.Config) {
		c.Chat.Backend = config.ChatNone
		c.Search.Mode = config.SearchKeyword
	})
	other := filepath.Join(w.home, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	note := "# Other\n\n" + strings.Repeat("another note about pricing. ", 4) + "\n"
	if err := os.WriteFile(filepath.Join(other, "a.md"), []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}

	h := w.start(80, 30)
	h.untilChat()
	h.ask("pricing floor")
	if len(h.app.tr.items) == 0 {
		t.Fatal("the first chat produced no transcript")
	}
	h.keys("ctrl+s")
	h.untilScreen("Folder to index")
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")

	// The browser starts at notes. Go up to home, then choose other: it
	// is below .local, where the state directory is, and notes.
	h.keys("down", "enter") // ..
	h.settle()
	h.keys("down", "down", "down", "down", "enter")
	h.settle()
	h.keys("enter") // Use this folder
	h.settle()

	// folder, chat, search, confirm.
	h.keys("down", "down", "down", "enter")
	h.untilChat()

	for _, item := range h.app.tr.items {
		if item.question != "" {
			t.Fatalf("the old question survived the folder change: %q", item.question)
		}
	}
	cfg, _, err := config.Load(w.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(other)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Folder != want {
		t.Fatalf("saved folder = %q, want %q", cfg.Folder, want)
	}
}

// The panel fits an 80 by 10 terminal, the form still shows behind it, and
// the browser owns every key while it is open.
func TestSetupFolderBrowserAtASmallHeight(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)

	h := w.start(80, 10)
	h.untilScreen("Folder to index")
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")
	checkWidth(t, h.screen(), 80)
	if lines := strings.Split(h.screen(), "\n"); len(lines) > 10 {
		t.Fatalf("the screen has %d lines at a height of 10", len(lines))
	}
	if !strings.Contains(h.screen(), "first-run setup") {
		t.Fatalf("the setup screen is not visible behind the panel:\n%s", h.screen())
	}

	h.keys("down", "down", "up") // movement stays in the panel
	h.settle()
	if h.app.setup.row != rowFolder {
		t.Fatal("the setup row moved while the browser was open")
	}
	h.keys("esc")
	h.settle()
	if h.app.setup.browse != nil {
		t.Fatal("esc did not close the browser")
	}

	// ctrl+o on another row does nothing.
	h.keys("down")
	h.settle()
	h.keys("ctrl+o")
	h.settle()
	if h.app.setup.browse != nil {
		t.Fatal("ctrl+o opened the browser from another row")
	}
}

// A directory whose name the folder field cannot hold is refused, rather than
// replaced by a different path.
func TestSetupFolderBrowserRejectsAnUnrepresentableName(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)
	if err := os.Mkdir(filepath.Join(w.home, "bad\x01name"), 0o755); err != nil {
		t.Skipf("the file system refuses the name: %v", err)
	}

	h := w.start(80, 30)
	h.untilScreen("Folder to index")
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")
	h.untilScreen("badname")

	// Use, .., badname, notes. Open the bad one, then choose it.
	h.keys("down", "down", "enter")
	h.settle()
	h.keys("enter")
	h.settle()

	if h.app.setup.browse == nil {
		t.Fatal("the panel closed on a path the field cannot hold")
	}
	if got := h.app.setup.folder.Value(); got != "" {
		t.Fatalf("the field holds %q, want the unchanged empty value", got)
	}
	if !strings.Contains(h.screen(), "cannot show") {
		t.Fatalf("no reason is shown:\n%s", h.screen())
	}
}

// On the configured settings screen, esc closes the panel first; the setup
// screen's own esc (back to the chat) runs only on the next press.
func TestSetupFolderBrowserEscClosesThePanelFirst(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)
	w.configure(func(c *config.Config) {
		c.Chat.Backend = config.ChatNone
		c.Search.Mode = config.SearchKeyword
	})

	h := w.start(80, 30)
	h.untilChat()
	h.keys("ctrl+s")
	h.untilScreen("Folder to index")
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")

	h.keys("esc")
	h.settle()
	if h.app.screen != scrSetup || h.app.setup.browse != nil {
		t.Fatal("esc left the setup screen instead of closing the panel")
	}
	h.keys("esc")
	h.untilChat()
}

// A folder chosen in the browser that holds idxr's cache is refused by the
// setup screen, and confirming it starts no indexing.
func TestSetupFolderBrowserRejectsTheCacheFolder(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)
	w.configure(func(c *config.Config) {
		c.Chat.Backend = config.ChatNone
		c.Search.Mode = config.SearchKeyword
	})
	if err := os.MkdirAll(w.cache, 0o755); err != nil {
		t.Fatal(err)
	}

	h := w.start(80, 30)
	h.untilChat()
	h.keys("ctrl+s")
	h.untilScreen("Folder to index")

	h.app.setup.folder.SetValue(w.cache)
	h.keys("ctrl+o")
	h.untilScreen("Choose a folder")
	h.keys("enter") // Use this folder
	h.settle()

	if h.app.screen != scrSetup {
		t.Fatal("choosing the cache folder left the setup screen")
	}
	problems := strings.Join(h.app.setup.problems(), " ")
	if !strings.Contains(problems, w.cache) {
		t.Fatalf("the cache folder is not refused: %q", problems)
	}

	// Move to the confirm button; a bad folder must not start indexing.
	h.keys("down", "down", "down", "enter")
	h.settle()
	if h.app.screen != scrSetup {
		t.Fatalf("confirming a bad folder left the setup screen to %v", h.app.screen)
	}
}
