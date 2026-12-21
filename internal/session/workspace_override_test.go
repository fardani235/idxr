package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
)

func f64(v float64) *float64 { return &v }

// twoWorkspaces configures the world with the workspace notes, which sets
// nothing of its own and is active, and the workspace legal, which holds
// legal's overrides. fn changes the global settings.
func (w *world) twoWorkspaces(search *config.SearchOverride, ocr *config.OCROverride, fn func(*config.Config)) (config.Config, string) {
	w.t.Helper()
	legal := filepath.Join(w.base, "legal")
	// The file is written once: writing it again would make it a changed
	// file to the next indexing run.
	if _, err := os.Stat(filepath.Join(legal, "contract.md")); err != nil {
		w.write(legal, "contract.md", "# Contract\n\nThe parties agree on a termination notice of ninety days.\n")
	}
	w.configure(func(c *config.Config) {
		c.Workspaces = []config.Workspace{
			{Name: "notes", Folder: w.notes},
			{Name: "legal", Folder: legal, Search: search, OCR: ocr},
		}
		c.Active = "notes"
		if fn != nil {
			fn(c)
		}
	})
	loaded, _, err := config.Load(w.cfgPath)
	if err != nil {
		w.t.Fatal(err)
	}
	return loaded, legal
}

func mustOpen(t *testing.T, opts Options) *Session {
	t.Helper()
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// run indexes with opts and returns the summary.
func runIndex(t *testing.T, opts Options) index.Summary {
	t.Helper()
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sum, err := s.Indexer(nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// Task 1.2: a run on a workspace uses that workspace's settings, whichever
// way the workspace is chosen, and the engine and the indexer are given
// them.
func TestWorkspaceOverrideOpenUsesEffectiveSettings(t *testing.T) {
	w := newWorld(t)
	_, legal := w.twoWorkspaces(
		&config.SearchOverride{Tokenizer: "unicode", Rerank: config.RerankOn, MinCosine: f64(0.25), EmbeddingPricePerMillion: f64(0)},
		&config.OCROverride{Language: "ind+eng"},
		func(c *config.Config) {
			c.Search.Tokenizer, c.Search.MinCosine, c.Search.EmbeddingPricePerMillion = "english", 0.6, 0.1
			c.OCR = &config.OCR{Language: "deu"}
		})
	check := func(name string, s *Session, overridden bool) {
		t.Helper()
		ix := s.Indexer(nil)
		tok, rerank, floor, lang, price := "english", false, float32(0.6), "deu", 0.1
		if overridden {
			tok, rerank, floor, lang, price = "unicode", true, 0.25, "ind+eng", 0
		}
		if s.Config.Search.Tokenizer != tok || string(ix.Settings.Tokenizer) != tok || s.Config.Reranks() != rerank ||
			s.Engine.Options.MinCosine != floor || ix.OCRLanguage != lang || ix.EmbeddingPricePerMillion != price {
			t.Errorf("%s: tokenizer %s/%s, rerank %t, floor %v, OCR %s, price %v", name,
				s.Config.Search.Tokenizer, ix.Settings.Tokenizer, s.Config.Reranks(), s.Engine.Options.MinCosine, ix.OCRLanguage, ix.EmbeddingPricePerMillion)
		}
	}

	// The active workspace sets nothing.
	s := mustOpen(t, w.options())
	check("active without overrides", s, false)
	if s.RootPath != w.notes {
		t.Fatalf("opened %s", s.RootPath)
	}
	// Named by the option, which is the flag.
	opts := w.options()
	opts.Workspace = "LEGAL"
	s = mustOpen(t, opts)
	check("named", s, true)
	if s.RootPath != legal || s.Config.Active != "notes" {
		t.Fatalf("opened %s, active %s", s.RootPath, s.Config.Active)
	}
	// Named by the variable.
	opts = w.options()
	opts.Getenv = func(k string) string {
		if k == "IDXR_WORKSPACE" {
			return "legal"
		}
		return ""
	}
	check("variable", mustOpen(t, opts), true)
	// A variable still wins over the workspace's own value.
	opts.Getenv = func(k string) string {
		return map[string]string{"IDXR_WORKSPACE": "legal", "IDXR_TOKENIZER": "trigram", "IDXR_RERANK": "off"}[k]
	}
	s = mustOpen(t, opts)
	if s.Config.Search.Tokenizer != "trigram" || s.Config.Reranks() || s.Engine.Options.MinCosine != 0.25 {
		t.Fatalf("the environment over an override: %+v", s.Config.Search)
	}

	// The active workspace's overrides apply without a name.
	w.twoWorkspaces(
		&config.SearchOverride{Tokenizer: "unicode", Rerank: config.RerankOn, MinCosine: f64(0.25), EmbeddingPricePerMillion: f64(0)},
		&config.OCROverride{Language: "ind+eng"},
		func(c *config.Config) {
			c.Search.Tokenizer, c.Search.MinCosine, c.Search.EmbeddingPricePerMillion = "english", 0.6, 0.1
			c.OCR = &config.OCR{Language: "deu"}
			c.Active = "legal"
		})
	check("active with overrides", mustOpen(t, w.options()), true)
	opts = w.options()
	opts.Workspace = "notes"
	check("named away from the active one", mustOpen(t, opts), false)
}

// Task 1.2: a folder given for the run uses the global settings, also when
// it is the folder of a workspace with overrides, whichever way it is given.
func TestWorkspaceOverrideFolderRunUsesGlobalSettings(t *testing.T) {
	w := newWorld(t)
	stored, legal := w.twoWorkspaces(&config.SearchOverride{Tokenizer: "unicode", Rerank: config.RerankOn},
		&config.OCROverride{Language: "ind+eng"}, func(c *config.Config) { c.Active = "legal" })
	global := func(name string, s *Session) {
		t.Helper()
		if s.RootPath != legal {
			t.Fatalf("%s: opened %s", name, s.RootPath)
		}
		ix := s.Indexer(nil)
		if s.Config.Search.Tokenizer != "english" || s.Config.Reranks() || ix.OCRLanguage != "eng" || ix.Settings.Tokenizer != "english" {
			t.Errorf("%s: tokenizer %s, rerank %t, OCR %s", name, s.Config.Search.Tokenizer, s.Config.Reranks(), ix.OCRLanguage)
		}
	}
	// The option: --folder, a positional folder, and the terminal's folder
	// argument all arrive here.
	opts := w.options()
	opts.Folder = legal
	global("option", mustOpen(t, opts))
	// The variable.
	opts = w.options()
	opts.Getenv = func(k string) string {
		if k == "IDXR_FOLDER" {
			return legal
		}
		return ""
	}
	global("variable", mustOpen(t, opts))
	// The terminal: it passes the settings it loaded, and a folder argument.
	opts = w.options()
	opts.Config, opts.Folder = &stored, legal
	global("terminal folder argument", mustOpen(t, opts))

	// Without a folder the same workspace runs with its own settings.
	s := mustOpen(t, w.options())
	if s.Config.Search.Tokenizer != "unicode" || !s.Config.Reranks() || s.Indexer(nil).OCRLanguage != "ind+eng" {
		t.Fatalf("the workspace run: %+v", s.Config.Search)
	}
}

// Task 1.2: the terminal passes the stored settings, and the session lays
// the workspace's own over a copy: the terminal's settings stay the stored
// ones, and opening a workspace without overrides afterwards is not given
// the previous workspace's values.
func TestWorkspaceOverrideTerminalSwitchDoesNotMutate(t *testing.T) {
	w := newWorld(t)
	stored, legal := w.twoWorkspaces(&config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "mxbai-embed-large", Tokenizer: "trigram", MinCosine: f64(0)},
		&config.OCROverride{Language: "ind"}, func(c *config.Config) {
			c.Active = "legal"
			c.Search.MinCosine = 0.4
		})
	before, _, err := config.Load(w.cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	opts := w.options()
	opts.Config = &stored
	s := mustOpen(t, opts)
	if s.RootPath != legal || s.Config.Search.Tokenizer != "trigram" || s.Config.ActiveEmbeddingModel() != "mxbai-embed-large" ||
		s.Engine.Options.MinCosine != 0 || s.Indexer(nil).OCRLanguage != "ind" || s.Embedder == nil {
		t.Fatalf("the active workspace: %+v", s.Config.Search)
	}
	// The session holds the stored list, so a later screen still sees the
	// overrides.
	if !reflect.DeepEqual(s.Config.Workspaces, before.Workspaces) {
		t.Fatalf("the session's workspace list: %+v", s.Config.Workspaces)
	}
	// What the terminal holds was not changed.
	if !reflect.DeepEqual(stored, before) {
		t.Fatalf("Open changed the settings it was given:\n%+v\n%+v", before, stored)
	}
	s.Close()

	// The terminal switches: the other workspace is active now.
	stored.Active, stored.Folder = "notes", w.notes
	opts = w.options()
	opts.Config = &stored
	s = mustOpen(t, opts)
	if s.RootPath != w.notes || s.Config.Search.Tokenizer != "english" || s.Config.Search.Mode != config.SearchKeyword ||
		s.Engine.Options.MinCosine != 0.4 || s.Indexer(nil).OCRLanguage != "eng" || s.Embedder != nil {
		t.Fatalf("after switching away: %+v", s.Config.Search)
	}
	// And a workspace named for the session, as the terminal names one.
	opts = w.options()
	opts.Config, opts.Workspace = &stored, "legal"
	s = mustOpen(t, opts)
	if s.RootPath != legal || s.Config.Search.Tokenizer != "trigram" {
		t.Fatalf("named for the session: %s %+v", s.RootPath, s.Config.Search)
	}
}

// Task 1.2: the egress rule is decided on the workspace's effective
// settings. A workspace entry that turns remote embeddings on is refused
// until it is confirmed for its folder, and the other workspace and a
// folder run, which send nothing, are not.
func TestWorkspaceOverrideEnablingRemoteNeedsConfirmation(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	_, legal := w.twoWorkspaces(&config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"},
		nil, func(c *config.Config) { c.Remote.URL = "https://api.example.com/v1" })

	opts := w.options()
	opts.Workspace = "legal"
	s, err := Open(opts)
	var refused *EgressError
	if !errors.As(err, &refused) || s != nil || refused.Folder != legal {
		t.Fatalf("an unconfirmed remote workspace: %v, %v", s, err)
	}
	// The workspace without overrides sends nothing and opens.
	s = mustOpen(t, w.options())
	if s.Embedder != nil || s.Config.EgressIdentity() != "" {
		t.Fatalf("the plain workspace: identity %q", s.Config.EgressIdentity())
	}
	// A folder run on the overriding workspace's folder uses the global
	// settings: nothing is sent, and nothing needs a confirmation.
	opts = w.options()
	opts.Folder = legal
	s = mustOpen(t, opts)
	if s.Embedder != nil || s.Config.EgressIdentity() != "" {
		t.Fatalf("a folder run: identity %q", s.Config.EgressIdentity())
	}
	s.Close()
	// That local index holds no confirmation for the workspace either.
	opts = w.options()
	opts.Workspace = "legal"
	if s, err = Open(opts); !errors.As(err, &refused) || s != nil {
		t.Fatalf("with an index, unconfirmed: %v, %v", s, err)
	}

	// Confirmed for that folder: the workspace's identity is the one
	// recorded, and later runs are accepted.
	opts.Confirmed = true
	s = mustOpen(t, opts)
	identity := s.Config.EgressIdentity()
	recorded, err := s.Store.Meta(index.MetaConfirmedEgress)
	if err != nil || identity == "" || recorded != identity || s.Embedder == nil || s.Embedder.Model() != "embed-test" {
		t.Fatalf("confirmed: identity %q, recorded %q, %v", identity, recorded, err)
	}
	s.Close()
	opts.Confirmed = false
	s = mustOpen(t, opts)
	s.Close()
	// The confirmation is for that folder only: the other workspace, given
	// the same override, is refused.
	w.twoWorkspaces(nil, nil, func(c *config.Config) {
		c.Remote.URL = "https://api.example.com/v1"
		c.Workspaces[0].Search = &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}
	})
	if s, err = Open(w.options()); !errors.As(err, &refused) || s != nil || refused.Folder != w.notes {
		t.Fatalf("another folder with the same override: %v, %v", s, err)
	}
}

// Task 1.2: a workspace that turns remote embeddings off, under global
// settings that send, needs no confirmation and has no embedder.
func TestWorkspaceOverrideDisablingRemoteNeedsNoConfirmation(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	_, legal := w.twoWorkspaces(&config.SearchOverride{Mode: config.SearchKeyword}, nil, remoteEmbeddings)

	// The global settings send, so the plain workspace is refused.
	s, err := Open(w.options())
	var refused *EgressError
	if !errors.As(err, &refused) || s != nil {
		t.Fatalf("the plain workspace under remote settings: %v, %v", s, err)
	}
	opts := w.options()
	opts.Workspace = "legal"
	s = mustOpen(t, opts)
	if s.Config.EgressIdentity() != "" || s.Embedder != nil || s.Config.UsesRemote() {
		t.Fatalf("the workspace that turns it off: identity %q", s.Config.EgressIdentity())
	}
	sum, err := s.Indexer(nil).Run(context.Background())
	if err != nil || sum.Embedded != 0 || sum.Chunks == 0 {
		t.Fatalf("indexing it: %+v, %v", sum, err)
	}
	s.Close()
	// A folder run on that folder uses the global settings, which send, and
	// is refused: the override does not excuse it.
	opts = w.options()
	opts.Folder = legal
	if s, err = Open(opts); !errors.As(err, &refused) || s != nil || refused.Folder != legal {
		t.Fatalf("a folder run under remote settings: %v, %v", s, err)
	}
}

// Task 3.1: two workspaces index with their own tokenizer, a changed
// override rebuilds the keyword index of that folder only, and a folder run
// on a workspace folder flips it to the global tokenizer until the next
// workspace run.
func TestWorkspaceSettingsTokenizerOverrideRebuildsThatFolderOnly(t *testing.T) {
	w := newWorld(t)
	configure := func(tok string) {
		var search *config.SearchOverride
		if tok != "" {
			search = &config.SearchOverride{Tokenizer: tok}
		}
		w.twoWorkspaces(search, nil, nil)
	}
	_, legal := w.twoWorkspaces(&config.SearchOverride{Tokenizer: "unicode"}, nil, nil)
	notesOpts, legalOpts, folderOpts := w.options(), w.options(), w.options()
	legalOpts.Workspace = "legal"
	folderOpts.Folder = legal

	recorded := func(opts Options) string {
		t.Helper()
		s := mustOpen(t, opts)
		defer s.Close()
		tok, err := s.Store.Meta(index.MetaSearchTokenizer)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	first := runIndex(t, legalOpts)
	runIndex(t, notesOpts)
	if first.Indexed != 1 || recorded(legalOpts) != "unicode" || recorded(notesOpts) != "english" {
		t.Fatalf("first runs: %+v, legal %s, notes %s", first, recorded(legalOpts), recorded(notesOpts))
	}
	// Nothing changed: nothing is rebuilt and nothing is read again.
	if sum := runIndex(t, legalOpts); sum.KeywordRebuilt || sum.Indexed != 0 {
		t.Fatalf("an unchanged workspace: %+v", sum)
	}

	// The override changes: that folder's keyword index is rebuilt from the
	// stored passages, and no file is read again.
	configure("trigram")
	sum := runIndex(t, legalOpts)
	if !sum.KeywordRebuilt || sum.Tokenizer != "trigram" || sum.Indexed != 0 || sum.Rebuilt != "" || recorded(legalOpts) != "trigram" {
		t.Fatalf("after the override changed: %+v", sum)
	}
	// The other workspace is not touched.
	if sum := runIndex(t, notesOpts); sum.KeywordRebuilt || sum.Indexed != 0 || recorded(notesOpts) != "english" {
		t.Fatalf("the other workspace: %+v", sum)
	}

	// A folder run on the workspace's folder uses the global tokenizer.
	sum = runIndex(t, folderOpts)
	if !sum.KeywordRebuilt || sum.Tokenizer != "english" || sum.Indexed != 0 {
		t.Fatalf("a folder run: %+v", sum)
	}
	// The next workspace run applies the workspace's again.
	sum = runIndex(t, legalOpts)
	if !sum.KeywordRebuilt || sum.Tokenizer != "trigram" || sum.Indexed != 0 {
		t.Fatalf("the workspace run after a folder run: %+v", sum)
	}

	// The override is removed: the global tokenizer is the effective one.
	configure("")
	sum = runIndex(t, legalOpts)
	if !sum.KeywordRebuilt || sum.Tokenizer != "english" || sum.Indexed != 0 {
		t.Fatalf("after the override was removed: %+v", sum)
	}
}
