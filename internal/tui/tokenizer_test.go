package tui

import (
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/tokenizer"
)

// language-aware-search, task 1.4: the setup screen names the tokenizer and
// the command that changes it.
func TestSetupNamesTheTokenizer(t *testing.T) {
	const command = "idxr config set --tokenizer NAME"
	for _, c := range []struct {
		name string
		cfg  func() config.Config
		want string
	}{
		{"the defaults of a first run", config.Default, "Keyword tokenizer: english."},
		// The first-run path can hand over a configuration that names none.
		{"no tokenizer named", func() config.Config { return config.Config{} }, "Keyword tokenizer: english."},
		{"unicode", func() config.Config { c := config.Default(); c.Search.Tokenizer = "unicode"; return c }, "Keyword tokenizer: unicode."},
		{"trigram", func() config.Config { c := config.Default(); c.Search.Tokenizer = "trigram"; return c }, "Keyword tokenizer: trigram."},
		// Text that is not a tokenizer is never drawn as one.
		{"not a tokenizer", func() config.Config {
			c := config.Default()
			c.Search.Tokenizer = "x\x1b]0;owned\x07"
			return c
		}, "Keyword tokenizer: not set."},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, width := range []int{80, 120} {
				s := newSetup(c.cfg(), true, "/notes")
				s.det.Done = true
				raw := s.view(width, 200, newTheme(false))
				screen := plain(raw)
				if !strings.Contains(oneLine(screen), c.want) {
					t.Fatalf("width %d: the screen lacks %q:\n%s", width, c.want, screen)
				}
				// The command is on one line, never wrapped.
				if !strings.Contains(screen, command) {
					t.Fatalf("width %d: the command is missing or wrapped:\n%s", width, screen)
				}
				if strings.Contains(raw, "owned") || strings.ContainsRune(raw, 0x07) {
					t.Fatalf("width %d: text from the configuration reached the screen", width)
				}
				checkWidth(t, screen, width)
			}
			// It is shown for every search choice.
			for search := range searchChoices {
				s := newSetup(c.cfg(), false, "/notes")
				s.det.Done, s.search = true, search
				if screen := plain(s.view(100, 200, newTheme(false))); !strings.Contains(screen, command) {
					t.Fatalf("search choice %d:\n%s", search, screen)
				}
			}
		})
	}
}

// Task 1.4: saving the other choices keeps the tokenizer.
func TestSetupResultKeepsTheTokenizer(t *testing.T) {
	for _, typ := range tokenizer.All() {
		base := config.Default()
		base.Folder = "/notes"
		base.Search.Tokenizer = typ.String()
		s := newSetup(base, false, "")

		if got := s.result().Search.Tokenizer; got != typ.String() {
			t.Fatalf("%s: unchanged choices gave %q", typ, got)
		}
		// Another folder.
		s.folder.SetValue(t.TempDir())
		if got := s.result(); got.Search.Tokenizer != typ.String() || got.Folder == "/notes" {
			t.Fatalf("%s: after a folder change: %+v", typ, got.Search)
		}
		// Every chat backend and every search mode.
		for chat := range chatChoices {
			for search := range searchChoices {
				s.chat, s.search = chat, search
				s.url.SetValue("https://api.example.com/v1")
				s.chatMod.SetValue("gpt-x")
				s.embMod.SetValue("embed-x")
				got := s.result()
				if got.Search.Tokenizer != typ.String() {
					t.Fatalf("%s: chat %d, search %d gave %q", typ, chat, search, got.Search.Tokenizer)
				}
				if err := got.Normalize(); err != nil && strings.Contains(err.Error(), "tokenizer") {
					t.Fatalf("%s: %v", typ, err)
				}
			}
		}
	}
	// The defaults of a first run save english.
	s := newSetup(config.Default(), true, t.TempDir())
	got := s.result()
	if err := got.Normalize(); err != nil || got.Search.Tokenizer != "english" {
		t.Fatalf("first run: %q, %v", got.Search.Tokenizer, err)
	}
}

// Task 1.4, through the program: the settings screen of a configured folder
// names its tokenizer, and saving another choice writes the same one.
func TestSavingSettingsKeepsTheTokenizer(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) { c.Search.Tokenizer = "trigram" })
	h := w.start(100, 50)
	h.untilChat()
	if got, err := h.app.sess.Store.KeywordTokenizer(); err != nil || got != tokenizer.Trigram {
		t.Fatalf("the first run built %q, %v", got, err)
	}

	h.keys("ctrl+s")
	h.untilScreen("Keyword tokenizer: trigram.")
	// Another folder, saved.
	other := t.TempDir()
	h.until("machine detection", func() bool { return h.app.setup.det.Done })
	h.app.setup.folder.SetValue(other)
	h.confirmSetup()
	h.until("the configuration to be saved", func() bool {
		cfg, _, err := config.Load(w.cfgPath)
		return err == nil && cfg.Folder != w.notes
	})
	cfg, _, err := config.Load(w.cfgPath)
	if err != nil || cfg.Search.Tokenizer != "trigram" {
		t.Fatalf("saved tokenizer %q, %v", cfg.Search.Tokenizer, err)
	}
}

// Task 4.3: the note after indexing says the keyword index was rebuilt, and
// why.
func TestKeywordRebuildNote(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	h := w.start(120, 40)
	h.untilChat()
	if strings.Contains(oneLine(h.eventNotes()), "keyword index was rebuilt") {
		t.Fatalf("a first run with the default tokenizer:\n%s", h.eventNotes())
	}
	const want = "The keyword index was rebuilt for the trigram tokenizer. " +
		"No file was read again for it and nothing was embedded again."

	h.app.idxRun++
	h.app.idxCancel = func() {}
	h.send(indexDoneMsg{run: h.app.idxRun, sum: index.Summary{Tokenizer: "trigram", KeywordRebuilt: true}})
	if screen := oneLine(h.eventNotes()); !strings.Contains(screen, want) {
		t.Fatalf("the note:\n%s", h.eventNotes())
	}
	// A run that rebuilt nothing has no note, and neither has a summary
	// that names something that is not a tokenizer.
	for _, sum := range []index.Summary{
		{Tokenizer: "trigram"},
		{Tokenizer: "evil\x1b]0;owned\x07", KeywordRebuilt: true},
		{KeywordRebuilt: true},
	} {
		h.app.idxRun++
		h.send(indexDoneMsg{run: h.app.idxRun, sum: sum})
	}
	if n := strings.Count(oneLine(h.eventNotes()), "The keyword index was rebuilt"); n != 1 {
		t.Fatalf("noted %d times:\n%s", n, h.eventNotes())
	}
	h.app.showEvents = true
	if strings.Contains(h.raw(), "owned") {
		t.Fatal("text from a summary reached the screen")
	}
	// A cancelled run says it too: the rebuild is not undone by the cancel.
	h.app.idxRun++
	h.send(indexDoneMsg{run: h.app.idxRun, sum: index.Summary{Tokenizer: "unicode", KeywordRebuilt: true, Cancelled: true}})
	if screen := oneLine(h.eventNotes()); !strings.Contains(screen, "The keyword index was rebuilt for the unicode tokenizer") {
		t.Fatalf("after a cancel:\n%s", h.eventNotes())
	}
}

// Task 4.3, through the program: a changed tokenizer is rebuilt by the run
// at the start, the note says so, and a question uses the new rules.
func TestProgramRebuildsForAChangedTokenizer(t *testing.T) {
	w := newWorld(t)
	w.write("harga.md", "# Harga\n\nKami menaikkan harga langganan bulan ini setelah diskusi panjang dengan seluruh tim.\n")
	w.configure(nil)
	h := w.start(120, 50)
	h.untilChat()
	h.app.Close()

	w.configure(func(c *config.Config) { c.Search.Tokenizer = "trigram" })
	h = w.start(120, 50)
	h.untilChat()
	screen := oneLine(h.eventNotes())
	if !strings.Contains(screen, "The keyword index was rebuilt for the trigram tokenizer") {
		t.Fatalf("the note is missing:\n%s", h.eventNotes())
	}
	if !strings.Contains(screen, "(0 read,") {
		t.Fatalf("files were read for a tokenizer change:\n%s", h.screen())
	}
	ex := h.ask("arga")
	found := false
	for _, hit := range ex.hits {
		found = found || hit.Path == "harga.md"
	}
	if !found {
		t.Fatalf("a substring question found %v", ex.hits)
	}
}
