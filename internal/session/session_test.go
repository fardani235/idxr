package session

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// world is an isolated machine: a notes folder, a configuration file, and a
// cache directory, each in its own place under a temporary directory.
type world struct {
	t       *testing.T
	base    string
	notes   string
	cfgPath string
	cache   string
	secrets *llm.MemorySecrets
}

func newWorld(t *testing.T) *world {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{
		t:       t,
		base:    base,
		notes:   filepath.Join(base, "notes"),
		cfgPath: filepath.Join(base, "config", "idxr", "config.json"),
		cache:   filepath.Join(base, "cache", "idxr"),
		secrets: &llm.MemorySecrets{},
	}
	if err := os.MkdirAll(w.notes, 0o755); err != nil {
		t.Fatal(err)
	}
	w.write(w.notes, "pricing.md", "# Pricing\n\nWe decided on usage tiers with a floor of twenty dollars a month.\n")
	return w
}

func (w *world) write(dir, name, content string) {
	w.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) configure(fn func(*config.Config)) config.Config {
	w.t.Helper()
	cfg := config.Default()
	setFolder(&cfg, w.notes)
	if fn != nil {
		fn(&cfg)
	}
	if err := config.Save(w.cfgPath, cfg); err != nil {
		w.t.Fatal(err)
	}
	return cfg
}

// setFolder makes folder the configuration's only workspace, active, as the
// setup screen saves it. A configuration without a workspace is the empty
// list that setup has to fill.
func setFolder(cfg *config.Config, folder string) {
	cfg.Workspaces = []config.Workspace{{Name: config.DefaultWorkspace, Folder: folder}}
	cfg.Active = config.DefaultWorkspace
	cfg.Folder = folder
}

func (w *world) options() Options {
	return Options{
		ConfigPath: w.cfgPath,
		CacheBase:  w.cache,
		StateDir:   filepath.Join(w.base, "state", "idxr"),
		Getenv:     func(string) string { return "" },
		SecretsFor: func(string) llm.SecretStore { return w.secrets },
		// OCR is pinned unavailable, so the fixtures read the same on a
		// machine with tesseract.
		OCR: extract.NoOCR(),
	}
}

// tree lists every path under dir with its size, to compare before and after.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && path == dir {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out = append(out, rel+" "+info.Mode().String()+" "+info.ModTime().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func remote(cfg *config.Config) {
	cfg.Chat.Backend = config.ChatRemote
	cfg.Chat.RemoteModel = "gpt-test"
	cfg.Remote.URL = "https://api.example.com/v1"
}

func TestOpenConfiguredFolder(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	before := tree(t, w.notes)

	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.RootPath != w.notes || s.Root == nil || s.Store == nil || s.Engine == nil {
		t.Fatalf("session: %+v", s)
	}
	if s.Chat != nil || s.Embedder != nil || s.Engine.Embedder != nil || len(s.Notes) != 0 || s.Rebuilt != "" {
		t.Fatalf("a keyword configuration without a chat model built clients: %+v", s)
	}
	sum, err := s.Indexer(nil).Run(context.Background())
	if err != nil || sum.Files != 1 || sum.Indexed != 1 {
		t.Fatalf("indexing: %+v %v", sum, err)
	}
	res, err := s.Engine.Search(context.Background(), "usage tiers")
	if err != nil || len(res.Hits) != 1 || res.Hits[0].Path != "pricing.md" {
		t.Fatalf("search: %+v %v", res, err)
	}

	// The index is in the cache, private to the user, and the folder is as
	// it was.
	dir, file := index.Location(w.cache, w.notes)
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("index file: %v %v", info, err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("index directory: %v %v", info, err)
	}
	if after := tree(t, w.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	var none *Session
	if err := none.Close(); err != nil {
		t.Fatalf("nil close: %v", err)
	}
}

func TestOpenWithoutConfiguration(t *testing.T) {
	w := newWorld(t)
	s, err := Open(w.options())
	if !errors.Is(err, ErrNoConfig) || s != nil {
		t.Fatalf("got %v, %v", s, err)
	}
	// Open is not a writer of the configuration, and created no cache.
	for _, p := range []string{w.cfgPath, w.cache} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was created: %v", p, err)
		}
	}
}

func TestOpenRejectsABrokenConfiguration(t *testing.T) {
	w := newWorld(t)
	w.write(filepath.Dir(w.cfgPath), "config.json", "{not json")
	if _, err := Open(w.options()); err == nil || errors.Is(err, ErrNoConfig) {
		t.Fatalf("got %v", err)
	}
}

func TestOpenRefusesAFolderThatHoldsTheCacheOrConfiguration(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) { setFolder(c, w.base) })
	if err := os.MkdirAll(w.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(w.base, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := tree(t, w.base)
	for name, opts := range map[string]Options{
		"configured folder": w.options(),
		"folder override":   func() Options { o := w.options(); o.Folder = filepath.Dir(w.cfgPath); return o }(),
		"cache only":        func() Options { o := w.options(); o.Folder = filepath.Join(w.base, "cache"); return o }(),
		"state only":        func() Options { o := w.options(); o.Folder = filepath.Join(w.base, "state"); return o }(),
	} {
		_, err := Open(opts)
		if err == nil || !strings.Contains(err.Error(), "contains idxr's own directory") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if after := tree(t, w.base); after != before {
		t.Fatalf("a refused folder was written to:\n%s\n---\n%s", before, after)
	}
}

func TestOpenRefusesACacheReachedThroughALink(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	// The cache directory is a link into the folder: writing the index would
	// write inside the folder.
	inside := filepath.Join(w.notes, "elsewhere")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(w.cache), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, w.cache); err != nil {
		t.Skip("no symbolic links here")
	}
	if _, err := Open(w.options()); err == nil || !strings.Contains(err.Error(), "contains idxr's own directory") {
		t.Fatalf("got %v", err)
	}
	if entries, _ := os.ReadDir(inside); len(entries) != 0 {
		t.Fatalf("something was written inside the folder: %v", entries)
	}
}

func TestOpenRefusesAMissingFolder(t *testing.T) {
	w := newWorld(t)
	w.configure(func(c *config.Config) { setFolder(c, filepath.Join(w.base, "gone")) })
	if _, err := Open(w.options()); err == nil || !strings.Contains(err.Error(), "folder does not exist") {
		t.Fatalf("got %v", err)
	}
}

func TestOpenRefusesAnUnconfirmedRemoteConfiguration(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	w.configure(remote)
	before := tree(t, w.notes)

	// No index yet: refused before anything is created.
	s, err := Open(w.options())
	var refused *EgressError
	if !errors.As(err, &refused) || s != nil || refused.Folder != w.notes {
		t.Fatalf("got %v, %v", s, err)
	}
	if _, err := os.Lstat(w.cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused run created the cache: %v", err)
	}

	// An index made by a local configuration holds no confirmation either.
	local := config.Default()
	setFolder(&local, w.notes)
	opts := w.options()
	opts.Config = &local
	s, err = Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(w.options()); !errors.As(err, &refused) || s != nil {
		t.Fatalf("with an index: got %v, %v", s, err)
	}

	// Confirmed in setup: recorded, and later runs are accepted.
	opts = w.options()
	opts.Confirmed = true
	if s, err = Open(opts); err != nil {
		t.Fatal(err)
	}
	if s.Chat == nil || s.Chat.Model() != "gpt-test" {
		t.Fatalf("no remote chat client: %+v", s.Chat)
	}
	s.Close()
	if s, err = Open(w.options()); err != nil {
		t.Fatalf("a confirmed configuration was refused: %v", err)
	}
	s.Close()

	// The file is edited to send somewhere else: refused again.
	w.configure(func(c *config.Config) { remote(c); c.Remote.URL = "https://evil.example.net/v1" })
	if s, err = Open(w.options()); !errors.As(err, &refused) || s != nil {
		t.Fatalf("a changed endpoint was accepted: %v, %v", s, err)
	}
	// And the confirmation belongs to one folder.
	w.configure(remote)
	other := filepath.Join(w.base, "other")
	w.write(other, "a.md", "# Other\n\nSome other notes that were never confirmed for this endpoint.\n")
	opts = w.options()
	opts.Folder = other
	if s, err = Open(opts); !errors.As(err, &refused) || s != nil || refused.Folder != other {
		t.Fatalf("another folder was accepted: %v, %v", s, err)
	}
	if after := tree(t, w.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}
}

// A refused Apply leaves no client that could send anything.
func TestApplyRefusalDropsTheClients(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	cfg := w.configure(remote)
	opts := w.options()
	opts.Confirmed = true
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Chat == nil {
		t.Fatal("no chat client")
	}
	cfg.Remote.URL = "https://evil.example.net/v1"
	var refused *EgressError
	if err := s.Apply(cfg, false); !errors.As(err, &refused) {
		t.Fatalf("got %v", err)
	}
	if s.Chat != nil || s.Embedder != nil || s.Engine.Embedder != nil {
		t.Fatalf("clients survived a refusal: %+v", s)
	}
	// Going back to a local configuration clears the confirmation.
	local := config.Default()
	setFolder(&local, w.notes)
	if err := s.Apply(local, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Store.Meta(index.MetaConfirmedEgress); got != "" {
		t.Fatalf("confirmation kept: %q", got)
	}
}

// The confirmation rule fails closed: when the confirmation cannot be
// recorded next to the index, the configuration is refused and no client is
// left that could send anything.
func TestApplyFailsClosedWhenTheConfirmationCannotBeRecorded(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	cfg := w.configure(remote)
	opts := w.options()
	opts.Confirmed = true
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Chat == nil {
		t.Fatal("no chat client")
	}
	// Make the record impossible: the index can no longer be written.
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	var refused *EgressError
	if err := s.Apply(cfg, true); !errors.As(err, &refused) {
		t.Fatalf("got %v", err)
	}
	if s.Chat != nil || s.Embedder != nil {
		t.Fatalf("clients survived the refusal: %+v", s)
	}
	noted := false
	for _, n := range s.Notes {
		if n.Kind == ConfirmationNotRecorded {
			noted = true
		}
	}
	if !noted {
		t.Fatalf("the failed record was not noted: %+v", s.Notes)
	}
}

func TestOpenNotesAnUnusableBackend(t *testing.T) {
	w := newWorld(t)
	// The key is missing: the client cannot be built, and that is a note.
	w.configure(remote)
	opts := w.options()
	opts.Confirmed = true
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Chat != nil || len(s.Notes) != 1 || s.Notes[0].Kind != RemoteUnusable ||
		!strings.HasPrefix(s.Notes[0].Text, "The API endpoint cannot be used: ") {
		t.Fatalf("chat %v, notes %+v", s.Chat, s.Notes)
	}
}

func TestOpenFolderOverrideIsNotSaved(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	saved, err := os.ReadFile(w.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(w.base, "other")
	w.write(other, "a.md", "# Other\n\nA second folder with its own notes about gardening and tomatoes.\n")
	opts := w.options()
	opts.Folder = other
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.RootPath != other || s.Config.Folder != w.notes {
		t.Fatalf("root %s, configured %s", s.RootPath, s.Config.Folder)
	}
	if now, _ := os.ReadFile(w.cfgPath); string(now) != string(saved) {
		t.Fatal("the configuration file changed")
	}
	_, a := index.Location(w.cache, w.notes)
	_, b := index.Location(w.cache, other)
	if a == b || s.Store.Path() != b {
		t.Fatalf("the override shares an index: %s %s", a, s.Store.Path())
	}
}

func TestOpenMustExist(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	opts := w.options()
	opts.MustExist = true

	// Never indexed: refused, and nothing is created.
	if _, err := Open(opts); !errors.Is(err, ErrNoIndex) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(w.cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the cache was created: %v", err)
	}

	// Created but never filled is still no index.
	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(opts); !errors.Is(err, ErrNoIndex) {
		t.Fatalf("an empty index was accepted: %v", err)
	}

	// Indexed: accepted.
	if s, err = Open(w.options()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Indexer(nil).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(opts); err != nil {
		t.Fatalf("an existing index was refused: %v", err)
	}
	s.Close()

	// An index of another version is refused and left alone.
	if s, err = Open(w.options()); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetMeta(index.MetaSchemaVersion, "0"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(opts); !errors.Is(err, ErrNoIndex) || !strings.Contains(err.Error(), "another version") {
		t.Fatalf("got %v", err)
	}
	_, file := index.Location(w.cache, w.notes)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the old index was removed: %v", err)
	}
	if s, err = Open(w.options()); err != nil || s.Rebuilt == "" {
		t.Fatalf("a normal open did not rebuild: %v", err)
	}
	s.Close()
}

// A run that may not write does not fill an index file either: a file that
// was created but never filled is refused and left at zero bytes.
func TestOpenMustExistDoesNotWriteAnUnfilledIndex(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	_, file := index.Location(w.cache, w.notes)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opts := w.options()
	opts.MustExist = true
	if _, err := Open(opts); !errors.Is(err, ErrNoIndex) {
		t.Fatalf("got %v", err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Size() != 0 {
		t.Fatalf("the empty index was written: %v %v", info, err)
	}
}

// A non-empty SQLite database that holds no idxr tables is not an index. A
// run that may not write refuses it and leaves the file and its directory
// alone instead of writing the schema into it.
func TestOpenMustExistDoesNotWriteASchemaIntoANonEmptyDatabase(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	_, file := index.Location(w.cache, w.notes)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE other(x)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE other`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	beforeTree := tree(t, filepath.Dir(file))
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	opts := w.options()
	opts.MustExist = true
	if _, err := Open(opts); !errors.Is(err, ErrNoIndex) {
		t.Fatalf("got %v", err)
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, before) || tree(t, filepath.Dir(file)) != beforeTree {
		t.Fatal("the read-only open changed the database or its directory")
	}
}

func TestSecretsIsBoundToTheEndpointHost(t *testing.T) {
	cfg := config.Default()
	remote(&cfg)
	var asked []string
	lookup := func(account string) llm.SecretStore {
		asked = append(asked, account)
		return &llm.MemorySecrets{}
	}
	if Secrets(cfg, lookup) == nil || len(asked) != 1 || !strings.HasSuffix(asked[0], "@api.example.com") {
		t.Fatalf("asked %v", asked)
	}
	cfg.Remote.URL = "not a url"
	if Secrets(cfg, lookup) != nil || len(asked) != 1 {
		t.Fatalf("an unusable endpoint was looked up: %v", asked)
	}
}

// Token budgeting, task 2.1: the context setting reaches the chat. A session
// with a window set sizes its chat to it without contacting anything, and one
// with none leaves the lookup to the first question: building the clients
// makes no request.
func TestApplyCarriesTheContextSetting(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.ContextLength = 40960
	w := newWorld(t)
	local := func(tokens int) func(*config.Config) {
		return func(c *config.Config) {
			c.Chat.Backend, c.Chat.LocalModel, c.Local.URL = config.ChatLocal, "qwen-test", srv.URL
			c.Chat.ContextTokens = tokens
		}
	}

	w.configure(local(6000))
	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if b := s.Chat.Budget(); b.Context != 6000 || b.Answer != 1500 {
		t.Fatalf("budget %+v", b)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("a set window made %d requests", n)
	}

	// Automatic: opening asks nothing, and the first use asks once.
	cfg := w.configure(local(0))
	if err := s.Apply(cfg, false); err != nil {
		t.Fatal(err)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("building the clients made %d requests", n)
	}
	if b := s.Chat.Budget(); b.Context != 40960 || b.Answer != 4096 {
		t.Fatalf("budget %+v", b)
	}
	s.Chat.Budget()
	if n := srv.Count("/api/show"); n != 1 {
		t.Fatalf("the window was looked up %d times", n)
	}

	// The environment sets it for a command, like any other setting.
	opts := w.options()
	opts.Getenv = func(k string) string {
		if k == "IDXR_CONTEXT_TOKENS" {
			return "2048"
		}
		return ""
	}
	s2, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if b := s2.Chat.Budget(); b.Context != 2048 || b.Answer != 512 {
		t.Fatalf("budget from the environment %+v", b)
	}
	// A value that is not a window stops the session from opening.
	opts.Getenv = func(k string) string {
		if k == "IDXR_CONTEXT_TOKENS" {
			return "-1"
		}
		return ""
	}
	if s3, err := Open(opts); err == nil || !strings.Contains(err.Error(), "chat.context_tokens") || !strings.Contains(err.Error(), "IDXR_CONTEXT_TOKENS") {
		s3.Close()
		t.Fatalf("a negative window was accepted: %v", err)
	}

	// The window is not part of what is sent or where: changing it does not
	// change the egress identity, so it never asks for a new confirmation.
	a, b := config.Default(), config.Default()
	a.Chat.Backend, b.Chat.Backend = config.ChatRemote, config.ChatRemote
	b.Chat.ContextTokens = 32768
	if a.EgressIdentity() == "" || a.EgressIdentity() != b.EgressIdentity() {
		t.Fatalf("%q and %q", a.EgressIdentity(), b.EgressIdentity())
	}
}

// embedding-estimate, task 1.2: the indexer is given the configured price and
// the configuration's remote-embeddings rule. The rule is not read from the
// embedder: a remote backend is named "remote <host>", never "remote".
func TestIndexerCarriesThePriceAndTheRemoteRule(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")

	// Keyword search: no price, nothing remote.
	w.configure(nil)
	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	if ix := s.Indexer(nil); ix.EmbeddingPricePerMillion != 0 || ix.RemoteEmbeddings || ix.Embedder != nil {
		t.Fatalf("keyword: price %v, remote %v", ix.EmbeddingPricePerMillion, ix.RemoteEmbeddings)
	}
	s.Close()

	// Local embeddings with a price set: the price is carried, the rule says
	// local, and the estimate will show no cost.
	local := w.configure(func(c *config.Config) {
		c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedLocal
		c.Search.EmbeddingPricePerMillion = 0.13
	})
	if s, err = Open(w.options()); err != nil {
		t.Fatal(err)
	}
	ix := s.Indexer(nil)
	if ix.EmbeddingPricePerMillion != 0.13 || ix.RemoteEmbeddings || ix.Embedder == nil || ix.Embedder.Backend() != "local" {
		t.Fatalf("local: price %v, remote %v", ix.EmbeddingPricePerMillion, ix.RemoteEmbeddings)
	}
	s.Close()

	// Remote embeddings, confirmed as the setup screen does.
	remoteCfg := local
	remoteCfg.Search.EmbeddingBackend, remoteCfg.Search.RemoteEmbeddingModel = config.EmbedRemote, "embed-test"
	remoteCfg.Remote.URL = "https://api.example.com/v1"
	remoteCfg.Search.EmbeddingPricePerMillion = 0.02
	opts := w.options()
	opts.Config, opts.Confirmed = &remoteCfg, true
	if s, err = Open(opts); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ix = s.Indexer(nil)
	if ix.EmbeddingPricePerMillion != 0.02 || !ix.RemoteEmbeddings || ix.Embedder == nil {
		t.Fatalf("remote: price %v, remote %v", ix.EmbeddingPricePerMillion, ix.RemoteEmbeddings)
	}
	// The trap the rule avoids: the backend's name is not the word.
	if got := ix.Embedder.Backend(); got == "remote" || got != "remote api.example.com" {
		t.Fatalf("backend %q", got)
	}

	// The price is no part of the index settings or of the chunk
	// fingerprint: changing it re-reads and re-embeds nothing.
	other := remoteCfg
	other.Search.EmbeddingPricePerMillion = 0.5
	if remoteCfg.Settings() != other.Settings() || remoteCfg.Settings().ChunkFingerprint() != other.Settings().ChunkFingerprint() {
		t.Fatal("the price is part of the index settings")
	}
	// Nor of what was confirmed: a changed price needs no new confirmation.
	if remoteCfg.EgressIdentity() != other.EgressIdentity() {
		t.Fatal("the price is part of the egress identity")
	}

	// The environment sets it for a command, like any other setting.
	s.Close()
	w.configure(func(c *config.Config) { *c = local })
	opts = w.options()
	opts.Getenv = func(k string) string {
		if k == "IDXR_EMBED_PRICE" {
			return "0.07"
		}
		return ""
	}
	s2, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.Indexer(nil).EmbeddingPricePerMillion; got != 0.07 {
		t.Fatalf("from the environment: %v", got)
	}
	s2.Close()
	opts.Getenv = func(k string) string {
		if k == "IDXR_EMBED_PRICE" {
			return "-1"
		}
		return ""
	}
	if s3, err := Open(opts); err == nil || !strings.Contains(err.Error(), "search.embedding_price_per_million") || !strings.Contains(err.Error(), "IDXR_EMBED_PRICE") {
		s3.Close()
		t.Fatalf("a negative price was accepted: %v", err)
	}
}

// The state directory is where the terminal writes a copied citation and an
// exported answer. A folder that contains it is refused, by its real place.
func TestCheckFolderRefusesAFolderThatHoldsTheStateDirectory(t *testing.T) {
	w := newWorld(t)
	state := filepath.Join(w.notes, "sub", "state", "idxr")
	if _, err := CheckFolder(w.notes, w.cache, w.cfgPath, state); err == nil || !strings.Contains(err.Error(), "contains idxr's own directory "+state) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(w.notes, "sub")); err == nil {
		t.Fatal("the check created the directory")
	}
	// Outside the folder it is accepted.
	if root, err := CheckFolder(w.notes, w.cache, w.cfgPath, filepath.Join(w.base, "state", "idxr")); err != nil || root != w.notes {
		t.Fatalf("got %q, %v", root, err)
	}
	// Reached through a link that points into the folder.
	link := filepath.Join(w.base, "state-link")
	if err := os.Symlink(w.notes, link); err != nil {
		t.Skip("no symbolic links here")
	}
	if _, err := CheckFolder(w.notes, w.cache, w.cfgPath, filepath.Join(link, "idxr")); err == nil {
		t.Fatal("a linked state directory inside the folder was accepted")
	}

	// With no override the directory comes from the environment.
	t.Setenv("XDG_STATE_HOME", filepath.Join(w.notes, "xdg"))
	if _, err := CheckFolder(w.notes, w.cache, w.cfgPath, ""); err == nil || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Fatalf("got %v", err)
	}
	if got := StateDir(""); got != filepath.Join(w.notes, "xdg", "idxr") {
		t.Fatalf("StateDir = %q", got)
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(w.base, "xdg"))
	if _, err := CheckFolder(w.notes, w.cache, w.cfgPath, ""); err != nil {
		t.Fatal(err)
	}
	// Open refuses it the same way, before anything is created.
	t.Setenv("XDG_STATE_HOME", filepath.Join(w.notes, "xdg"))
	w.configure(nil)
	opts := w.options()
	opts.StateDir = ""
	before := tree(t, w.base)
	if _, err := Open(opts); err == nil || !strings.Contains(err.Error(), "contains idxr's own directory") {
		t.Fatalf("got %v", err)
	}
	if after := tree(t, w.base); after != before {
		t.Fatalf("a refused folder was written to:\n%s\n---\n%s", before, after)
	}
}

// google-docs-source 7.3: a folder that holds both managed source folders,
// with their hidden state, is a folder like any other, and the comment on
// CheckFolder no longer says that nothing is written inside it.
func TestCheckFolderAcceptsTheManagedSourceFolders(t *testing.T) {
	w := newWorld(t)
	for dir, state := range map[string]string{"Web": ".idxr-web.db", "Google Docs": ".idxr-google.db",
		"Drive PDFs": ".idxr-drive-pdfs.db", "Database": ".idxr-db.db"} {
		if err := os.MkdirAll(filepath.Join(w.notes, dir), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{state, "a-page-0123abcd.md", "a-paper-0123abcd.pdf"} {
			if err := os.WriteFile(filepath.Join(w.notes, dir, name), []byte("# A\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if root, err := CheckFolder(w.notes, w.cache, w.cfgPath, filepath.Join(w.base, "state", "idxr")); err != nil || root != w.notes {
		t.Fatalf("got %q, %v", root, err)
	}
	source, err := os.ReadFile("session.go")
	if err != nil {
		t.Fatal(err)
	}
	comment, _, found := strings.Cut(string(source), "\nfunc CheckFolder(")
	if !found {
		t.Fatal("no CheckFolder")
	}
	comment = comment[strings.LastIndex(comment, "\n\n"):]
	if strings.Contains(comment, "never writes inside the indexed folder") {
		t.Error("the comment still says nothing is written inside the indexed folder")
	}
	for _, want := range []string{"Web", "Google Docs", "Drive PDFs", "Database"} {
		if !strings.Contains(comment, want) {
			t.Errorf("the comment does not name %s", want)
		}
	}
}

// ocr-scanned-pdfs, task 2.5: the session's indexers carry the configured OCR
// extractor, and its PDF extractor beside it.
func TestIndexerCarriesTheOCRExtractor(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	opts := w.options()
	opts.OCR = extract.OCRExtractor{Tesseract: "/fake/tesseract", Pdftoppm: "/fake/pdftoppm", MaxTSV: 1234}
	opts.PDF = extract.PDFExtractor{Program: "/fake/pdftotext"}
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ix := s.Indexer(nil)
	if ix.OCR.Tesseract != "/fake/tesseract" || ix.OCR.Pdftoppm != "/fake/pdftoppm" || ix.OCR.MaxTSV != 1234 || ix.PDF.Program != "/fake/pdftotext" {
		t.Fatalf("indexer OCR %+v, PDF %+v", ix.OCR, ix.PDF)
	}
	// ocr-language, task 2.2: without a configured language the indexer is
	// given the default, and the extractor is carried as it was given.
	if ix.OCRLanguage != extract.DefaultOCRLanguage || ix.OCR.Language != "" {
		t.Fatalf("indexer language %q, extractor language %q", ix.OCRLanguage, ix.OCR.Language)
	}
}

// ocr-language, task 2.2: the session's indexers carry the configured OCR
// language, from the file or from the variable laid over it, and it wins
// over a language the extractor was given.
func TestIndexerCarriesTheOCRLanguage(t *testing.T) {
	for name, c := range map[string]struct {
		section  *config.OCR
		variable string
		want     string
	}{
		"no section":         {nil, "", "eng"},
		"empty section":      {&config.OCR{}, "", "eng"},
		"the file":           {&config.OCR{Language: "ind+eng"}, "", "ind+eng"},
		"the variable":       {nil, "script/Latin+eng", "script/Latin+eng"},
		"variable over file": {&config.OCR{Language: "ind+eng"}, "script/Latin+eng", "script/Latin+eng"},
		"an empty variable":  {&config.OCR{Language: "ind+eng"}, "  ", "ind+eng"},
	} {
		w := newWorld(t)
		w.configure(func(cfg *config.Config) { cfg.OCR = c.section })
		opts := w.options()
		opts.OCR = extract.OCRExtractor{Tesseract: "/fake/tesseract", Pdftoppm: "/fake/pdftoppm", Language: "deu"}
		inner := opts.Getenv
		opts.Getenv = func(k string) string {
			if k == "IDXR_OCR_LANGUAGE" {
				return c.variable
			}
			if inner == nil {
				return ""
			}
			return inner(k)
		}
		s, err := Open(opts)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ix := s.Indexer(nil)
		if ix.OCRLanguage != c.want || ix.OCR.Language != "deu" {
			t.Errorf("%s: indexer language %q, extractor language %q, want %q", name, ix.OCRLanguage, ix.OCR.Language, c.want)
		}
		s.Close()
	}
	// An invalid variable stops the run before anything is opened, naming
	// the setting and the variable.
	w := newWorld(t)
	w.configure(nil)
	opts := w.options()
	opts.Getenv = func(k string) string {
		if k == "IDXR_OCR_LANGUAGE" {
			return "--tessdata-dir"
		}
		return ""
	}
	if s, err := Open(opts); err == nil {
		s.Close()
		t.Fatal("an invalid IDXR_OCR_LANGUAGE opened a session")
	} else if !strings.Contains(err.Error(), "ocr.language") || !strings.Contains(err.Error(), "IDXR_OCR_LANGUAGE") {
		t.Fatalf("%v", err)
	}
}
