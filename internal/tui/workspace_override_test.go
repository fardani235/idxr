package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	"idxr/internal/tokenizer"
)

// workspace-search-settings, tasks 1.2 and 2.1, the terminal's part: a
// workspace's own search and OCR settings are used when its folder is
// opened, the setup screen shows and saves the global ones, and no save of
// the terminal copies an override into the global settings or drops one.

func floatPtr(v float64) *float64 { return &v }

// The global settings of these tests differ from the defaults and from every
// override, so a value is known to come from where the test says.
const (
	globalTokenizer = "trigram"
	globalMinCosine = 0.2
	globalOCR       = "deu"
)

func globalSettings(c *config.Config) {
	c.Search.Tokenizer = globalTokenizer
	c.Search.Rerank = config.RerankOff
	c.Search.MinCosine = globalMinCosine
	c.OCR = &config.OCR{Language: globalOCR}
}

// workOverrides is what the workspace "work" sets for itself.
func workOverrides() (*config.SearchOverride, *config.OCROverride) {
	return &config.SearchOverride{Tokenizer: "unicode", Rerank: config.RerankOn, MinCosine: floatPtr(0.35)},
		&config.OCROverride{Language: "ind+eng"}
}

// overrideWorld is a machine with two workspaces: "default", the notes
// folder, without settings of its own, and "work" with workOverrides. active
// names the active one.
func overrideWorld(t *testing.T, active string) (*world, string) {
	t.Helper()
	w := newWorld(t)
	work := w.addWork()
	w.configure(func(c *config.Config) {
		globalSettings(c)
		s, o := workOverrides()
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work, Search: s, OCR: o})
		c.Active = active
	})
	return w, work
}

// rawConfig is the configuration file as JSON, with no knowledge of its keys.
func (w *world) rawConfig() map[string]any {
	w.t.Helper()
	data, err := os.ReadFile(w.cfgPath)
	if err != nil {
		w.t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		w.t.Fatal(err)
	}
	return raw
}

// rawWorkspace is the entry of the named workspace in the file, or nil.
func rawWorkspace(raw map[string]any, name string) map[string]any {
	list, _ := raw["workspaces"].([]any)
	for _, e := range list {
		if m, ok := e.(map[string]any); ok && m["name"] == name {
			return m
		}
	}
	return nil
}

// unknownKey is a key no build knows, in a spelling a save must keep.
const unknownKey = "Future_Key"

// addUnknownKey writes the unknown key into the search section of the named
// workspace, as a later build or a person would.
func (w *world) addUnknownKey(name string) {
	w.t.Helper()
	raw := w.rawConfig()
	entry := rawWorkspace(raw, name)
	if entry == nil {
		w.t.Fatalf("the file has no workspace %s", name)
	}
	section, ok := entry["search"].(map[string]any)
	if !ok {
		w.t.Fatalf("the workspace %s has no search section: %v", name, entry)
	}
	section[unknownKey] = 1
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(w.cfgPath, data, 0o600); err != nil {
		w.t.Fatal(err)
	}
	if _, _, err := config.Load(w.cfgPath); err != nil {
		w.t.Fatalf("the file with the unknown key is refused: %v", err)
	}
}

// checkUnknownKey fails when the unknown key is not in the search section of
// the named workspace, in its spelling and with its value.
func (w *world) checkUnknownKey(name string) {
	w.t.Helper()
	entry := rawWorkspace(w.rawConfig(), name)
	section, _ := entry["search"].(map[string]any)
	if v, ok := section[unknownKey]; !ok || v != float64(1) {
		w.t.Fatalf("the unknown key of the workspace %s was not kept: %v\n%s", name, entry, w.configText())
	}
	if !strings.Contains(w.configText(), `"`+unknownKey+`"`) {
		w.t.Fatalf("the spelling of the unknown key was not kept:\n%s", w.configText())
	}
}

// checkWorkOverrides fails when cfg does not hold the overrides of "work" as
// they were written.
func checkWorkOverrides(t *testing.T, where string, cfg config.Config, name string) {
	t.Helper()
	i := cfg.FindWorkspace(name)
	if i < 0 {
		t.Fatalf("%s: no workspace %s in %+v", where, name, cfg.Workspaces)
	}
	s, o := workOverrides()
	got := cfg.Workspaces[i]
	if !reflect.DeepEqual(got.Search, s) || !reflect.DeepEqual(got.OCR, o) {
		t.Fatalf("%s: the overrides of %s are search %+v, ocr %+v", where, name, got.Search, got.OCR)
	}
}

// checkGlobal fails when the search and OCR sections of cfg are not the
// global ones the tests wrote.
func checkGlobal(t *testing.T, where string, cfg config.Config) {
	t.Helper()
	if cfg.Search.Tokenizer != globalTokenizer || cfg.Reranks() || cfg.Search.MinCosine != globalMinCosine ||
		cfg.OCRLanguage() != globalOCR {
		t.Fatalf("%s: not the global settings: search %+v, OCR language %q", where, cfg.Search, cfg.OCRLanguage())
	}
}

// checkWorkEffective fails when cfg is not the global settings with the
// overrides of "work" laid over them.
func checkWorkEffective(t *testing.T, where string, cfg config.Config) {
	t.Helper()
	if cfg.Search.Tokenizer != "unicode" || !cfg.Reranks() || cfg.Search.MinCosine != 0.35 ||
		cfg.OCRLanguage() != "ind+eng" {
		t.Fatalf("%s: not the settings of the workspace: search %+v, OCR language %q", where, cfg.Search, cfg.OCRLanguage())
	}
}

func checkIndexTokenizer(t *testing.T, h *harness, want tokenizer.Type) {
	t.Helper()
	got, err := h.app.sess.Store.KeywordTokenizer()
	if err != nil || got != want {
		t.Fatalf("the index of %s was built with %q, %v; want %q", h.app.rootPath, got, err, want)
	}
}

// Scenario "Terminal switch applies settings": the corpus a switch opens
// runs with the chosen workspace's settings, and the stored settings stay
// the global ones.
func TestWorkspaceOverrideAppliesOnSwitch(t *testing.T) {
	w, work := overrideWorld(t, config.DefaultWorkspace)
	h := w.start(100, 30)
	h.untilChat()
	// The workspace without settings of its own runs with the global ones.
	checkGlobal(t, "the session of default", h.app.sess.Config)
	checkIndexTokenizer(t, h, tokenizer.Trigram)
	if h.app.reranks() {
		t.Fatal("re-ranking is on for a workspace that does not turn it on")
	}

	h.keys("ctrl+g", "down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	checkWorkEffective(t, "the session of work", h.app.sess.Config)
	checkWorkEffective(t, "running()", h.app.running())
	checkWorkEffective(t, "effective()", h.app.effective())
	if !h.app.reranks() {
		t.Fatal("re-ranking is off though the workspace turns it on")
	}
	// The index of the workspace's folder was built by its tokenizer.
	checkIndexTokenizer(t, h, tokenizer.Unicode)
	// A key the workspace does not set is the global one.
	if got, want := h.app.sess.Config.Search.Mode, h.app.cfg.Search.Mode; got != want {
		t.Fatalf("search mode %q, global %q", got, want)
	}

	// What is stored, in memory and in the file, is the global settings and
	// the override objects as they were.
	checkGlobal(t, "the stored settings", h.app.cfg)
	checkWorkOverrides(t, "the stored settings", h.app.cfg, "work")
	saved := w.saved()
	if saved.Active != "work" {
		t.Fatalf("active %q", saved.Active)
	}
	checkGlobal(t, "the file", saved)
	checkWorkOverrides(t, "the file", saved, "work")
	if i := saved.FindWorkspace(config.DefaultWorkspace); saved.Workspaces[i].HasOverrides() {
		t.Fatalf("the workspace default was given overrides: %+v", saved.Workspaces[i])
	}
}

// Scenario "Switching away restores global settings".
func TestWorkspaceOverrideSwitchingAwayRestoresGlobal(t *testing.T) {
	w, work := overrideWorld(t, "work")
	h := w.start(100, 30)
	h.untilChat()
	if h.app.rootPath != work {
		t.Fatalf("opened %s", h.app.rootPath)
	}
	checkWorkEffective(t, "the session of work", h.app.sess.Config)
	checkIndexTokenizer(t, h, tokenizer.Unicode)
	checkGlobal(t, "the stored settings at the start", h.app.cfg)

	h.keys("ctrl+g", "up", "enter")
	h.until("the notes folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == w.notes })
	checkGlobal(t, "the session of default", h.app.sess.Config)
	checkGlobal(t, "running()", h.app.running())
	if h.app.sess.Config.Search != h.app.cfg.Search {
		t.Fatalf("the session runs with %+v, the stored global settings are %+v", h.app.sess.Config.Search, h.app.cfg.Search)
	}
	if h.app.reranks() {
		t.Fatal("re-ranking of the workspace that was left is still on")
	}
	checkIndexTokenizer(t, h, tokenizer.Trigram)

	// The overrides of the workspace that was left are still stored.
	checkWorkOverrides(t, "the stored settings", h.app.cfg, "work")
	saved := w.saved()
	if saved.Active != config.DefaultWorkspace {
		t.Fatalf("active %q", saved.Active)
	}
	checkGlobal(t, "the file", saved)
	checkWorkOverrides(t, "the file", saved, "work")

	// And back: the overrides apply again, to the index that was built
	// with them.
	h.keys("ctrl+g", "down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	checkWorkEffective(t, "the session of work, opened again", h.app.sess.Config)
	checkIndexTokenizer(t, h, tokenizer.Unicode)
}

// Scenario "Folder-only run uses global settings": a folder given to the
// terminal for one run is not a workspace, also when a workspace names it.
func TestWorkspaceOverrideFolderArgumentUsesGlobal(t *testing.T) {
	for _, c := range []struct {
		name   string
		folder func(w *world, work string) string
	}{
		{"the folder of the overriding workspace", func(_ *world, work string) string { return work }},
		{"a folder no workspace names", func(w *world, _ string) string {
			other := filepath.Join(w.home, "other")
			if err := os.MkdirAll(other, 0o755); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(other, "a.md"), []byte("# A\n\nA note about the harvest.\n"), 0o644); err != nil {
				w.t.Fatal(err)
			}
			return other
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, work := overrideWorld(t, "work")
			folder := c.folder(w, work)
			before := w.configText()
			w.env.FolderArg = folder
			h := w.start(100, 30)
			h.untilChat()
			if h.app.rootPath != folder {
				t.Fatalf("opened %s", h.app.rootPath)
			}
			checkGlobal(t, "the session of the run's folder", h.app.sess.Config)
			checkGlobal(t, "running()", h.app.running())
			checkGlobal(t, "effective()", h.app.effective())
			if h.app.sess.Config.Search != h.app.cfg.Search {
				t.Fatalf("the session runs with %+v, the global settings are %+v", h.app.sess.Config.Search, h.app.cfg.Search)
			}
			if h.app.reranks() {
				t.Fatal("re-ranking of the active workspace is on for a folder given for the run")
			}
			checkIndexTokenizer(t, h, tokenizer.Trigram)
			checkWorkOverrides(t, "the stored settings", h.app.cfg, "work")
			if w.configText() != before {
				t.Fatal("a run with a folder argument wrote the configuration file")
			}

			// Choosing the workspace replaces the folder of the run, and
			// its settings apply from then on.
			h.keys("ctrl+g")
			if got := h.app.cfg.Workspaces[h.app.ws.sel].Name; got != "work" {
				t.Fatalf("the selected row is %s", got)
			}
			h.keys("enter")
			h.until("the workspace", func() bool {
				return h.app.env.FolderArg == "" && h.app.screen == scrChat && h.app.rootPath == work
			})
			checkWorkEffective(t, "the session of work", h.app.sess.Config)
			checkIndexTokenizer(t, h, tokenizer.Unicode)
			checkGlobal(t, "the stored settings", h.app.cfg)
		})
	}
}

// hybridOverrideWorld has global keyword search and one active workspace
// that turns on meaning-based search with a local model of its own, and
// holds a key this build does not know.
func hybridOverrideWorld(t *testing.T) (*world, *llmtest.Server) {
	t.Helper()
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10),
		llmtest.EmbedModel("nomic-embed-text:latest"), llmtest.EmbedModel("mxbai-embed-large:latest"))
	t.Cleanup(srv.Close)
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.OCR = &config.OCR{Language: globalOCR}
		c.Workspaces[0].Search = &config.SearchOverride{
			Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "mxbai-embed-large",
		}
		c.Workspaces[0].OCR = &config.OCROverride{Language: "ind+eng"}
	})
	w.addUnknownKey(config.DefaultWorkspace)
	return w, srv
}

// Scenario "Setup screen shows stored global values": the screen has the
// global choices, and a save without a change copies nothing of the
// workspace into them.
func TestSetupShowsGlobalValuesWithWorkspaceOverride(t *testing.T) {
	w, _ := hybridOverrideWorld(t)
	h := w.start(100, 70)
	h.untilChat()
	if st, err := h.app.store.Embedding(); err != nil || st.Model != "mxbai-embed-large" || st.Vectors == 0 {
		t.Fatalf("the workspace was not embedded with its own model: %+v, %v", st, err)
	}
	runs := h.app.idxRun
	rawBefore := w.rawConfig()
	stored := w.saved()

	h.keys("ctrl+s")
	h.until("machine detection", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	s := &h.app.setup
	if searchChoices[s.search] != "keyword" {
		t.Fatalf("the screen selects %s, the global search mode is keyword", searchChoices[s.search])
	}
	if s.base.Search != stored.Search || s.base.OCRLanguage() != globalOCR {
		t.Fatalf("the screen starts from %+v, %q; the file holds %+v", s.base.Search, s.base.OCRLanguage(), stored.Search)
	}
	if got := s.result(); got.Search != stored.Search || got.OCRLanguage() != globalOCR {
		t.Fatalf("the unchanged choices describe %+v, %q; the file holds %+v", got.Search, got.OCRLanguage(), stored.Search)
	}
	screen := h.screen()
	if !strings.Contains(screen, "(•) Keyword  ") || strings.Contains(screen, "(•) Keyword + meaning") {
		t.Fatalf("the screen does not show the global search mode:\n%s", screen)
	}

	h.confirmSetup()
	h.untilChat()
	// The file: the global sections and the workspace entry are what they
	// were, the unknown key included.
	rawAfter := w.rawConfig()
	for _, section := range []string{"search", "ocr", "workspaces", "active"} {
		if !reflect.DeepEqual(rawBefore[section], rawAfter[section]) {
			t.Fatalf("the save changed %s:\nbefore %v\nafter  %v", section, rawBefore[section], rawAfter[section])
		}
	}
	w.checkUnknownKey(config.DefaultWorkspace)
	saved := w.saved()
	if saved.Search != stored.Search || saved.Search.Mode != config.SearchKeyword ||
		saved.Search.EmbeddingModel == "mxbai-embed-large" || saved.OCRLanguage() != globalOCR {
		t.Fatalf("an override was copied into the global settings: %+v, %q", saved.Search, saved.OCRLanguage())
	}
	if !reflect.DeepEqual(saved.Workspaces, stored.Workspaces) {
		t.Fatalf("the workspace entries changed:\nbefore %+v\nafter  %+v", stored.Workspaces, saved.Workspaces)
	}
	if h.app.cfg.Search != stored.Search || !reflect.DeepEqual(h.app.cfg.Workspaces, stored.Workspaces) {
		t.Fatalf("the settings in memory are not the stored ones: %+v", h.app.cfg)
	}

	// The open folder still runs with the workspace's settings, and its
	// vectors are still good.
	run := h.app.sess.Config
	if run.Search.Mode != config.SearchHybrid || run.ActiveEmbeddingModel() != "mxbai-embed-large" || run.OCRLanguage() != "ind+eng" {
		t.Fatalf("the session runs with %+v, %q", run.Search, run.OCRLanguage())
	}
	if h.app.idxRun != runs {
		t.Fatal("a save without a change started indexing")
	}
	if stale, err := h.app.store.Stale(); err != nil || stale != "" {
		t.Fatalf("a save without a change marked the index for a rebuild: %q, %v", stale, err)
	}
	if !strings.Contains(h.eventNotes(), "Settings saved. The index was kept; nothing was re-indexed.") {
		t.Fatalf("no notice:\n%s", h.eventNotes())
	}
}

// Scenario "Setup screen preserves overrides": a global setting the screen
// changes is saved, the overrides stay, and the open folder keeps the
// workspace's value for every key the workspace sets.
func TestSetupPreservesWorkspaceOverride(t *testing.T) {
	t.Run("another chat backend", func(t *testing.T) {
		w, work := overrideWorld(t, "work")
		srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
		t.Cleanup(srv.Close)
		cfg := w.saved()
		cfg.Local.URL = srv.URL
		if err := config.Save(w.cfgPath, cfg); err != nil {
			t.Fatal(err)
		}
		w.addUnknownKey("work")
		h := w.start(100, 70)
		h.untilChat()
		runs := h.app.idxRun

		h.keys("ctrl+s")
		h.untilScreen("available · qwen2.5-coder:3b answers")
		if h.app.setup.folder.Value() != work {
			t.Fatalf("the screen shows the folder %q", h.app.setup.folder.Value())
		}
		h.keys("down", "right") // chat backend: none to local
		h.confirmSetup()
		h.untilChat()

		saved := w.saved()
		if saved.Chat.Backend != config.ChatLocal {
			t.Fatalf("the chat backend was not saved: %+v", saved.Chat)
		}
		checkGlobal(t, "the file", saved)
		checkWorkOverrides(t, "the file", saved, "work")
		w.checkUnknownKey("work")
		checkGlobal(t, "the stored settings", h.app.cfg)
		checkWorkOverrides(t, "the stored settings", h.app.cfg, "work")
		// The session has the new chat backend and the workspace's values.
		if h.app.sess.Config.Chat.Backend != config.ChatLocal || h.app.be.chat == nil {
			t.Fatalf("the new chat backend is not in use: %+v", h.app.sess.Config.Chat)
		}
		checkWorkEffective(t, "the session after the save", h.app.sess.Config)
		if !h.app.reranks() {
			t.Fatal("the save turned the workspace's re-ranking off")
		}
		checkIndexTokenizer(t, h, tokenizer.Unicode)
		if h.app.idxRun != runs {
			t.Fatal("changing the chat backend started indexing")
		}
	})

	// The global search mode changes while the workspace sets its own: the
	// workspace's folder is not re-embedded for a setting it does not use.
	t.Run("another global search mode", func(t *testing.T) {
		w := newWorld(t)
		srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
		t.Cleanup(srv.Close)
		override := &config.SearchOverride{Mode: config.SearchKeyword, Tokenizer: "unicode"}
		w.configure(func(c *config.Config) {
			c.Local.URL = srv.URL
			c.Search.Tokenizer = globalTokenizer
			c.Workspaces[0].Search = &config.SearchOverride{Mode: config.SearchKeyword, Tokenizer: "unicode"}
		})
		w.addUnknownKey(config.DefaultWorkspace)
		h := w.start(100, 70)
		h.untilChat()
		runs := h.app.idxRun

		h.keys("ctrl+s")
		h.untilScreen("Keyword + meaning, local  available · nomic-embed-text")
		h.keys("down", "down", "right") // search mode: keyword to hybrid, local
		h.confirmSetup()
		h.untilChat()

		saved := w.saved()
		if saved.Search.Mode != config.SearchHybrid || saved.Search.EmbeddingBackend != config.EmbedLocal ||
			saved.Search.Tokenizer != globalTokenizer {
			t.Fatalf("the global search settings were not saved: %+v", saved.Search)
		}
		if !reflect.DeepEqual(saved.Workspaces[0].Search, override) || !reflect.DeepEqual(h.app.cfg.Workspaces[0].Search, override) {
			t.Fatalf("the override is %+v in the file and %+v in memory", saved.Workspaces[0].Search, h.app.cfg.Workspaces[0].Search)
		}
		w.checkUnknownKey(config.DefaultWorkspace)
		if h.app.cfg.Search.Mode != config.SearchHybrid {
			t.Fatalf("the stored settings in memory: %+v", h.app.cfg.Search)
		}
		// The folder runs with keyword search, as its workspace says.
		run := h.app.sess.Config
		if run.Search.Mode != config.SearchKeyword || run.Search.Tokenizer != "unicode" || run.ActiveEmbeddingModel() != "" {
			t.Fatalf("the session runs with %+v", run.Search)
		}
		if h.app.be.embedder != nil {
			t.Fatal("the session has an embedder though the workspace uses keyword search")
		}
		if stale, err := h.app.store.Stale(); err != nil || stale != "" {
			t.Fatalf("the index was marked for a rebuild: %q, %v", stale, err)
		}
		notes := h.eventNotes()
		if strings.Contains(notes, "The index needs a rebuild") ||
			!strings.Contains(notes, "Settings saved. The index was kept; nothing was re-indexed.") {
			t.Fatalf("the notes:\n%s", notes)
		}
		if n := srv.Count("/api/embed") + srv.Count("/api/embeddings"); n != 0 || h.app.idxRun != runs {
			t.Fatalf("%d embedding requests, %d indexing runs after the save", n, h.app.idxRun-runs)
		}
	})
}

// The setup screen says, above the button, what the active workspace runs
// with when that differs from the choices on the screen.
func TestSetupOverrideNotice(t *testing.T) {
	const intro = "The workspace work has search or OCR settings of its own in the configuration file."
	const unchanged = "this screen does not change them"
	const sends = "With them the text of every indexed file in this folder leaves this machine"

	base := func(active string, search *config.SearchOverride, ocr *config.OCROverride) config.Config {
		c := config.Default()
		globalSettings(&c)
		c.Remote.URL = "https://api.example.com/v1"
		c.Workspaces = []config.Workspace{
			{Name: config.DefaultWorkspace, Folder: "/notes"},
			{Name: "work", Folder: "/work", Search: search, OCR: ocr},
		}
		c.Active = active
		c.Folder = "/notes"
		if active == "work" {
			c.Folder = "/work"
		}
		return c
	}
	view := func(cfg config.Config, width int) (raw, text string) {
		s := newSetup(cfg, false, "")
		s.det.Done = true
		raw = s.view(width, 200, newTheme(false))
		return raw, plain(raw)
	}

	t.Run("overrides are named with their effective values", func(t *testing.T) {
		so, oo := workOverrides()
		for _, width := range []int{80, 120} {
			_, screen := view(base("work", so, oo), width)
			line := oneLine(screen)
			for _, want := range []string{
				intro, unchanged,
				"search keyword, tokenizer unicode, re-ranking on, relevance floor 0.35, OCR language ind+eng.",
				// The choices of the screen are still the global ones.
				"Keyword tokenizer: " + globalTokenizer + ".",
			} {
				if !strings.Contains(line, want) {
					t.Fatalf("width %d: the screen lacks %q:\n%s", width, want, screen)
				}
			}
			if strings.Contains(line, sends) {
				t.Fatalf("width %d: a warning for overrides that send nothing:\n%s", width, screen)
			}
			// The notice is above the button that confirms it.
			if at, button := strings.Index(screen, "The workspace work"), strings.Index(screen, "[ Save ]"); at < 0 || button < at {
				t.Fatalf("width %d: the notice is not above the button:\n%s", width, screen)
			}
			checkWidth(t, screen, width)
		}
	})

	t.Run("an OCR-only override is named", func(t *testing.T) {
		_, screen := view(base("work", nil, &config.OCROverride{Language: "ind+eng"}), 100)
		line := oneLine(screen)
		if !strings.Contains(line, intro) ||
			!strings.Contains(line, "search keyword, tokenizer "+globalTokenizer+", re-ranking off, relevance floor 0.2, OCR language ind+eng.") {
			t.Fatalf("%s", screen)
		}
	})

	t.Run("a local embedding model of its own is named", func(t *testing.T) {
		_, screen := view(base("work", &config.SearchOverride{
			Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "mxbai-embed-large",
		}, nil), 100)
		line := oneLine(screen)
		if !strings.Contains(line, "search hybrid, local embeddings with mxbai-embed-large, tokenizer "+globalTokenizer) {
			t.Fatalf("%s", screen)
		}
		if strings.Contains(line, sends) {
			t.Fatalf("a warning for local embeddings:\n%s", screen)
		}
	})

	t.Run("no overrides, no notice", func(t *testing.T) {
		so, oo := workOverrides()
		for name, cfg := range map[string]config.Config{
			"no workspace has any":   base("work", nil, nil),
			"another workspace has":  base(config.DefaultWorkspace, so, oo),
			"an empty override":      base("work", &config.SearchOverride{}, &config.OCROverride{}),
			"a first run":            config.Default(),
			"only a default, active": func() config.Config { c := config.Default(); setFolder(&c, "/notes"); return c }(),
		} {
			_, screen := view(cfg, 100)
			line := oneLine(screen)
			if strings.Contains(line, "settings of its own") || strings.Contains(line, unchanged) || strings.Contains(line, sends) {
				t.Fatalf("%s: a notice without overrides of the active workspace:\n%s", name, screen)
			}
		}
		s := newSetup(base("work", nil, nil), false, "")
		if text, warn := s.overrideNotice(); text != "" || warn != "" {
			t.Fatalf("overrideNotice() = %q, %q", text, warn)
		}
	})

	t.Run("remote embeddings are warned of", func(t *testing.T) {
		cfg := base("work", &config.SearchOverride{
			Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "x",
		}, nil)
		for _, width := range []int{80, 120} {
			_, screen := view(cfg, width)
			line := oneLine(screen)
			for _, want := range []string{
				intro,
				"search hybrid, remote embeddings with x,",
				sends + ": it is sent to api.example.com to compute embeddings. Saving confirms that for this folder.",
			} {
				if !strings.Contains(line, want) {
					t.Fatalf("width %d: the screen lacks %q:\n%s", width, want, screen)
				}
			}
			// The global choice on the screen sends nothing, and says so:
			// the warning is the only place the sending is shown.
			if !strings.Contains(line, "Needs no model and no network.") {
				t.Fatalf("width %d: the global choice is not keyword:\n%s", width, screen)
			}
			if at, button := strings.Index(screen, "With them the text"), strings.Index(screen, "[ Save ]"); at < 0 || button < at {
				t.Fatalf("width %d: the warning is not above the button:\n%s", width, screen)
			}
			checkWidth(t, screen, width)
		}
		s := newSetup(cfg, false, "")
		if _, warn := s.overrideNotice(); !strings.Contains(warn, "api.example.com") {
			t.Fatalf("the warning does not name the host: %q", warn)
		}
		// The endpoint typed on the screen is not in use by the global
		// choices, so the stored one is named.
		s.url.SetValue("https://other.example.org/v1")
		if _, warn := s.overrideNotice(); !strings.Contains(warn, "api.example.com") {
			t.Fatalf("the warning names another host: %q", warn)
		}
	})

	// A name of a model comes from the file: it is cleaned.
	t.Run("the notice is safe to draw", func(t *testing.T) {
		cfg := base("work", &config.SearchOverride{
			Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "x\x1b]0;owned\x07",
		}, nil)
		raw, _ := view(cfg, 100)
		if strings.Contains(raw, "\x1b]0;owned") || strings.ContainsRune(raw, 0x07) {
			t.Fatal("terminal control from an override reached the screen")
		}
	})
}

// Through the program: the settings screen of a folder whose workspace has
// overrides shows the notice, and the one of a workspace without does not.
func TestSetupOverrideNoticeInTheProgram(t *testing.T) {
	w, _ := overrideWorld(t, "work")
	w.env.ForceSetup = true
	h := w.start(100, 70)
	h.until("setup", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	line := oneLine(h.screen())
	for _, want := range []string{
		"The workspace work has search or OCR settings of its own in the configuration file.",
		"search keyword, tokenizer unicode, re-ranking on, relevance floor 0.35, OCR language ind+eng.",
		"Keyword tokenizer: " + globalTokenizer + ".",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("the screen lacks %q:\n%s", want, h.screen())
		}
	}
	// Saving opens the folder with the workspace's settings and stores the
	// global ones.
	h.confirmSetup()
	h.untilChat()
	checkWorkEffective(t, "the session", h.app.sess.Config)
	checkGlobal(t, "the stored settings", h.app.cfg)
	checkGlobal(t, "the file", w.saved())
	checkWorkOverrides(t, "the file", w.saved(), "work")

	// The other workspace has none: no notice.
	h.keys("ctrl+g", "up", "enter")
	h.until("the notes folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == w.notes })
	h.keys("ctrl+s")
	h.until("setup", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	if line := oneLine(h.screen()); strings.Contains(line, "settings of its own") {
		t.Fatalf("a notice for a workspace without overrides:\n%s", h.screen())
	}
}

// remoteOverrideWorld has global settings that send nothing, and a workspace
// "work" whose overrides turn remote embeddings on.
func remoteOverrideWorld(t *testing.T, active string) (*world, *llmtest.Server, string) {
	t.Helper()
	w := newWorld(t)
	srv := llmtest.NewServer()
	t.Cleanup(srv.Close)
	w.environ["IDXR_API_KEY"] = "sk-env-cccccccccccccccccccccccc"
	work := w.addWork()
	w.configure(func(c *config.Config) {
		c.Remote.URL = srv.URL + "/v1"
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work, Search: &config.SearchOverride{
			Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "x",
		}})
		c.Active = active
	})
	return w, srv, work
}

// checkUnconfirmedOverride fails when the folder of "work" was opened or
// anything was sent, or when the setup screen does not say what saving it
// would confirm.
func checkUnconfirmedOverride(t *testing.T, w *world, h *harness, srv *llmtest.Server, work string) {
	t.Helper()
	h.settle()
	if h.app.screen != scrSetup {
		t.Fatalf("screen %v", h.app.screen)
	}
	if h.app.store != nil || h.app.sess != nil {
		t.Fatalf("a folder is open though the workspace was not confirmed: %s", h.app.rootPath)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint before the user confirmed: %+v", n, srv.Requests())
	}
	if _, file := index.Location(w.cache, work); exists(file) {
		t.Fatal("an index was made for the unconfirmed folder")
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	line := oneLine(h.screen())
	for _, want := range []string{
		"This configuration sends data off this machine, and that has not been confirmed here.",
		"Nothing has been sent.",
		"The workspace work has search or OCR settings of its own in the configuration file.",
		"search hybrid, remote embeddings with x,",
		"With them the text of every indexed file in this folder leaves this machine: it is sent to " + host +
			" to compute embeddings. Saving confirms that for this folder.",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("the setup screen lacks %q:\n%s", want, h.screen())
		}
	}
	// The choices on the screen are the global ones, which send nothing.
	if searchChoices[h.app.setup.search] != "keyword" || h.app.setup.usesRemote() {
		t.Fatalf("the screen selects %s", searchChoices[h.app.setup.search])
	}
	if h.app.setup.folder.Value() != work {
		t.Fatalf("the screen shows the folder %q", h.app.setup.folder.Value())
	}
}

// The egress rule is decided on what the workspace sends: a switch to a
// workspace whose overrides send text is shown in setup first, with the
// warning, and nothing is sent until it is confirmed there.
func TestWorkspaceOverrideRemoteEmbeddingsNeedConfirmation(t *testing.T) {
	w, srv, work := remoteOverrideWorld(t, config.DefaultWorkspace)
	h := w.start(100, 70)
	// The global settings send nothing: the notes open without a question.
	h.untilChat()
	if h.app.rootPath != w.notes || h.app.be.embedder != nil || len(srv.Requests()) != 0 {
		t.Fatalf("the workspace without overrides: %s, %d requests", h.app.rootPath, len(srv.Requests()))
	}
	// A confirmation that was left unused must not carry over.
	h.app.egressConfirmed = true
	h.keys("ctrl+g", "down", "enter")
	h.untilScreen("has not been confirmed here")
	checkUnconfirmedOverride(t, w, h, srv, work)
	if w.saved().Active != "work" {
		t.Fatalf("active %q", w.saved().Active)
	}
	// esc does not skip the confirmation.
	h.keys("esc")
	h.settle()
	if h.app.screen != scrSetup || len(srv.Requests()) != 0 {
		t.Fatalf("esc skipped the confirmation: %v", h.app.screen)
	}

	// The user reads it and confirms: the folder opens with the workspace's
	// settings, and the confirmation is recorded for them.
	h.confirmSetup()
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	if srv.Count("/v1/embeddings") == 0 {
		t.Fatal("embeddings were not computed after the user confirmed")
	}
	if run := h.app.sess.Config; !run.RemoteEmbeddings() || run.ActiveEmbeddingModel() != "x" {
		t.Fatalf("the session runs with %+v", run.Search)
	}
	confirmed, _ := h.app.store.Meta(index.MetaConfirmedEgress)
	if !strings.Contains(confirmed, srv.URL) || !strings.Contains(confirmed, "embeddings=true") {
		t.Fatalf("recorded confirmation %q", confirmed)
	}
	// The save wrote global settings that send nothing, and kept the entry.
	saved := w.saved()
	if saved.Search.Mode != config.SearchKeyword || saved.RemoteEmbeddings() || h.app.cfg.RemoteEmbeddings() {
		t.Fatalf("the override was copied into the global settings: %+v", saved.Search)
	}
	want := &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "x"}
	if i := saved.FindWorkspace("work"); !reflect.DeepEqual(saved.Workspaces[i].Search, want) {
		t.Fatalf("the override is %+v", saved.Workspaces[i].Search)
	}

	// Back to the workspace without overrides: it sends nothing.
	sent := len(srv.Requests())
	h.keys("ctrl+g", "up", "enter")
	h.until("the notes folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == w.notes })
	if h.app.be.embedder != nil || h.app.sess.Config.RemoteEmbeddings() || len(srv.Requests()) != sent {
		t.Fatalf("the workspace without overrides sent %d requests", len(srv.Requests())-sent)
	}
	h.app.Close()

	// The next start on the confirmed workspace does not ask again.
	cfg := w.saved()
	cfg.Active = "work"
	if err := config.Save(w.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	h = w.start(100, 70)
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
}

// The same at the start: an active workspace whose overrides send text, in a
// file that was edited by hand, is not opened unseen.
func TestWorkspaceOverrideUnconfirmedAtStart(t *testing.T) {
	w, srv, work := remoteOverrideWorld(t, "work")
	h := w.start(100, 70)
	h.untilScreen("has not been confirmed here")
	checkUnconfirmedOverride(t, w, h, srv, work)
	if h.app.idxRun != 0 {
		t.Fatal("indexing started before the user confirmed")
	}
}

// Scenario "workspace screen saves keep global settings unchanged": add,
// rename, and remove write the list only. The global sections stay, and so
// do the overrides of every workspace that is still there, under its new
// name for one that was renamed.
func TestWorkspaceScreenEditsKeepOverrides(t *testing.T) {
	w, work := overrideWorld(t, config.DefaultWorkspace)
	side := filepath.Join(w.home, "side")
	added := filepath.Join(w.home, "added")
	for _, dir := range []string{side, added} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sideSearch := &config.SearchOverride{Tokenizer: "trigram", EmbeddingPricePerMillion: floatPtr(0), MinCosine: floatPtr(0)}
	sideOCR := &config.OCROverride{Language: "fra"}
	cfg := w.saved()
	cfg.Workspaces = append(cfg.Workspaces, config.Workspace{Name: "side", Folder: side,
		Search: &config.SearchOverride{Tokenizer: "trigram", EmbeddingPricePerMillion: floatPtr(0), MinCosine: floatPtr(0)},
		OCR:    &config.OCROverride{Language: "fra"}})
	if err := config.Save(w.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	w.addUnknownKey("work")
	w.addUnknownKey("side")
	rawBefore := w.rawConfig()

	h := w.start(100, 30)
	h.untilChat()
	check := func(step, workName string, haveWork bool) {
		t.Helper()
		raw := w.rawConfig()
		for _, section := range []string{"search", "ocr", "chat", "remote", "local"} {
			if !reflect.DeepEqual(rawBefore[section], raw[section]) {
				t.Fatalf("%s changed the global %s:\nbefore %v\nafter  %v", step, section, rawBefore[section], raw[section])
			}
		}
		for where, c := range map[string]config.Config{step + ", the file": w.saved(), step + ", in memory": h.app.cfg} {
			checkGlobal(t, where, c)
			if haveWork {
				checkWorkOverrides(t, where, c, workName)
			}
			i := c.FindWorkspace("side")
			if i < 0 || !reflect.DeepEqual(c.Workspaces[i].Search, sideSearch) || !reflect.DeepEqual(c.Workspaces[i].OCR, sideOCR) {
				t.Fatalf("%s: the overrides of side: %+v", where, c.Workspaces)
			}
			if i := c.FindWorkspace(config.DefaultWorkspace); i < 0 || c.Workspaces[i].HasOverrides() {
				t.Fatalf("%s: the workspace default: %+v", where, c.Workspaces)
			}
		}
		w.checkUnknownKey("side")
		if haveWork {
			w.checkUnknownKey(workName)
			// The entry in the file is the one that was there, but for
			// its name.
			was, now := rawWorkspace(rawBefore, "work"), rawWorkspace(raw, workName)
			if !reflect.DeepEqual(was["search"], now["search"]) || !reflect.DeepEqual(was["ocr"], now["ocr"]) || now["folder"] != work {
				t.Fatalf("%s: the entry of %s:\nbefore %v\nafter  %v", step, workName, was, now)
			}
		}
		// The explicit zeros of side are written as values, not dropped.
		sideEntry, _ := rawWorkspace(raw, "side")["search"].(map[string]any)
		for _, key := range []string{"min_cosine", "embedding_price_per_million"} {
			if v, ok := sideEntry[key]; !ok || v != float64(0) {
				t.Fatalf("%s: the explicit 0 of side's %s is %v, present %v", step, key, v, ok)
			}
		}
		// The open folder is the workspace without overrides: global.
		checkGlobal(t, step+", the session", h.app.sess.Config)
	}
	check("the start", "work", true)

	// Add.
	h.keys("ctrl+g", "a")
	h.typeText("new")
	h.keys("enter")
	h.typeText(added)
	h.keys("enter")
	h.until("the add", func() bool { return !h.app.ws.saving && h.app.ws.mode == wsList && len(h.app.cfg.Workspaces) == 4 })
	if h.app.ws.errText != "" {
		t.Fatalf("the add: %s", h.app.ws.errText)
	}
	check("the add", "work", true)
	if i := w.saved().FindWorkspace("new"); i < 0 || w.saved().Workspaces[i].HasOverrides() {
		t.Fatalf("the new workspace: %+v", w.saved().Workspaces)
	}

	// Rename the overriding workspace.
	for h.app.cfg.Workspaces[h.app.ws.sel].Name != "work" {
		if h.app.ws.sel == 0 {
			t.Fatal("the row of work was not reached")
		}
		h.keys("up")
	}
	h.keys("r")
	for range "work" {
		h.keys("backspace")
	}
	h.typeText("job")
	h.keys("enter")
	h.until("the rename", func() bool {
		return !h.app.ws.saving && h.app.ws.mode == wsList && h.app.cfg.FindWorkspace("job") >= 0
	})
	if w.saved().FindWorkspace("work") >= 0 {
		t.Fatalf("the old name is still in the file: %+v", w.saved().Workspaces)
	}
	check("the rename", "job", true)

	// Remove the workspace that was added, then the renamed one: the
	// overrides of side stay.
	for _, name := range []string{"new", "job"} {
		for h.app.ws.sel > 0 {
			h.keys("up")
		}
		for h.app.cfg.Workspaces[h.app.ws.sel].Name != name {
			h.keys("down")
		}
		n := len(h.app.cfg.Workspaces)
		h.keys("d", "y")
		h.until("the removal of "+name, func() bool { return !h.app.ws.saving && len(h.app.cfg.Workspaces) == n-1 })
		check("the removal of "+name, "job", name != "job")
	}
	if got := w.saved(); len(got.Workspaces) != 2 || got.Active != config.DefaultWorkspace {
		t.Fatalf("%+v", got.Workspaces)
	}
	if h.app.rootPath != w.notes || h.app.store == nil {
		t.Fatal("the open corpus changed")
	}
}

// A rename of the open workspace keeps its overrides and what its folder
// runs with.
func TestWorkspaceRenameKeepsOverridesOfTheOpenOne(t *testing.T) {
	w, work := overrideWorld(t, "work")
	h := w.start(100, 30)
	h.untilChat()
	runs := h.app.idxRun
	h.keys("ctrl+g")
	if got := h.app.cfg.Workspaces[h.app.ws.sel].Name; got != "work" {
		t.Fatalf("the selected row is %s", got)
	}
	h.keys("r")
	for range "work" {
		h.keys("backspace")
	}
	h.typeText("job")
	h.keys("enter")
	h.until("the rename", func() bool {
		return !h.app.ws.saving && h.app.ws.mode == wsList && h.app.cfg.FindWorkspace("job") >= 0
	})
	h.settle()
	saved := w.saved()
	if saved.Active != "job" {
		t.Fatalf("active %q", saved.Active)
	}
	checkGlobal(t, "the file", saved)
	checkWorkOverrides(t, "the file", saved, "job")
	checkGlobal(t, "the stored settings", h.app.cfg)
	checkWorkOverrides(t, "the stored settings", h.app.cfg, "job")
	if h.app.rootPath != work || h.app.sess == nil {
		t.Fatalf("the open folder is %s", h.app.rootPath)
	}
	checkWorkEffective(t, "the session", h.app.sess.Config)
	checkWorkEffective(t, "effective()", h.app.effective())
	if h.app.idxRun != runs {
		t.Fatal("a rename started indexing")
	}
}
