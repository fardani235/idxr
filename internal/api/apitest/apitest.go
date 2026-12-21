// Package apitest is an isolated machine for the tests of the local API and
// its two transports: a folder of notes, a configuration, a cache, and a
// state directory under one temporary directory, a keyring in memory, and
// no environment.
package apitest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/session"
)

// The two notes of a desk.
const (
	PricingNote = "# Pricing\n\nWe decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n"
	GardenNote  = "# Garden\n\nTomatoes need six hours of sun and regular watering through the summer.\n"
)

// Desk is an isolated machine for one test.
type Desk struct {
	T          testing.TB
	Base       string
	Notes      string
	ConfigPath string
	Cache      string
	State      string
	Environ    map[string]string
	Secrets    *llm.MemorySecrets
}

// New makes a folder with two notes. Nothing is configured yet.
func New(t testing.TB) *Desk {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &Desk{
		T:          t,
		Base:       base,
		Notes:      filepath.Join(base, "home", "notes"),
		ConfigPath: filepath.Join(base, "config", "idxr", "config.json"),
		Cache:      filepath.Join(base, "cache", "idxr"),
		State:      filepath.Join(base, "state", "idxr"),
		Environ:    map[string]string{},
		Secrets:    &llm.MemorySecrets{},
	}
	d.Write(d.Notes, "pricing.md", PricingNote)
	d.Write(d.Notes, "garden.md", GardenNote)
	return d
}

// Write writes one file, making its directory.
func (d *Desk) Write(dir, name, content string) {
	d.T.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		d.T.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		d.T.Fatal(err)
	}
}

// Configure writes the configuration file, as the setup screen would: one
// workspace named "default" for the notes, active, then what fn changes.
func (d *Desk) Configure(fn func(*config.Config)) config.Config {
	d.T.Helper()
	cfg := config.Default()
	cfg.Workspaces = []config.Workspace{{Name: config.DefaultWorkspace, Folder: d.Notes}}
	cfg.Active = config.DefaultWorkspace
	if fn != nil {
		fn(&cfg)
	}
	if err := config.Save(d.ConfigPath, cfg); err != nil {
		d.T.Fatal(err)
	}
	return cfg
}

// AddWorkspace makes a second folder with one note and returns a function
// that adds it to a configuration under name.
func (d *Desk) AddWorkspace(name, note string) (folder string, add func(*config.Config)) {
	d.T.Helper()
	folder = filepath.Join(d.Base, "home", name)
	d.Write(folder, "note.md", note)
	return folder, func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: name, Folder: folder})
	}
}

// DuplicateCopies are the paths of the one document WriteDuplicates writes
// in three formats, and DuplicateQuestion is a word every passage of every
// copy holds.
var DuplicateCopies = []string{"doc.md", "doc.docx", "doc.epub"}

const DuplicateQuestion = "quorum"

// WriteDuplicates writes one document of about a thousand words as
// Markdown, DOCX, and EPUB into the notes, and a different document of the
// same length that names the same word.
func (d *Desk) WriteDuplicates() {
	d.T.Helper()
	doc := func(seed uint64) []string {
		paras := doctest.Prose(seed, 12, 70)
		for i := range paras {
			paras[i] += " The " + DuplicateQuestion + " met again."
		}
		return paras
	}
	paras := doc(1)
	d.Write(d.Notes, "doc.md", "# Minutes\n\n"+strings.Join(paras, "\n\n")+"\n")
	d.Write(d.Notes, "doc.docx", string(doctest.Paragraphs(append([]string{"Minutes"}, paras...)...)))
	var chapters []doctest.Chapter
	for i := 0; i < len(paras); i += 4 {
		chapters = append(chapters, doctest.Chapter{Name: fmt.Sprintf("c%d.xhtml", i),
			Body: "<p>" + strings.Join(paras[i:i+4], "</p><p>") + "</p>"})
	}
	d.Write(d.Notes, "doc.epub", string(doctest.EPUB(chapters...)))
	d.Write(d.Notes, "other.md", "# Other\n\n"+strings.Join(doc(2), "\n\n")+"\n")
}

// Getenv reads the desk's environment.
func (d *Desk) Getenv(key string) string { return d.Environ[key] }

// SecretsFor is the desk's keyring: one entry for every account.
func (d *Desk) SecretsFor(string) llm.SecretStore { return d.Secrets }

// Options are the options of a service on this desk.
func (d *Desk) Options() api.Options {
	return api.Options{
		Version:    "test",
		ConfigPath: d.ConfigPath,
		CacheBase:  d.Cache,
		StateDir:   d.State,
		Getenv:     d.Getenv,
		SecretsFor: d.SecretsFor,
		// Pinned unavailable, so a run reads the same on a machine with the
		// OCR programs.
		OCR: extract.NoOCR(),
	}
}

// Service is a service on this desk, closed when the test ends.
func (d *Desk) Service() *api.Service {
	d.T.Helper()
	svc := api.New(d.Options())
	d.T.Cleanup(func() { svc.Close() })
	return svc
}

// Index runs an index run of the workspace through the service and waits
// for it. It returns the document of the run.
func (d *Desk) Index(svc *api.Service, workspace string) api.IndexDoneDocument {
	d.T.Helper()
	_, sub, fail := svc.StartIndex(context.Background(), api.WorkspaceRequest{Workspace: workspace}, true)
	if fail != nil {
		d.T.Fatalf("start the index run: %v", fail)
	}
	defer sub.Close()
	select {
	case <-sub.Done():
	case <-time.After(60 * time.Second):
		d.T.Fatal("the index run did not end")
	}
	doc := sub.Result()
	if doc.Error != "" {
		d.T.Fatalf("the index run failed: %s", doc.Error)
	}
	return doc
}

// Confirm records the egress confirmation of cfg for the notes, as the setup
// screen does, and creates the index when there is none.
func (d *Desk) Confirm(cfg config.Config) {
	d.T.Helper()
	cfg.Folder = d.Notes
	s, err := session.Open(session.Options{ConfigPath: d.ConfigPath, CacheBase: d.Cache, StateDir: d.State, Config: &cfg,
		Confirmed: true, Getenv: d.Getenv, SecretsFor: d.SecretsFor})
	if err != nil {
		d.T.Fatal(err)
	}
	s.Close()
}

// IndexFile is the index file of a folder on this desk.
func (d *Desk) IndexFile(folder string) string {
	d.T.Helper()
	root, err := index.ResolveRoot(folder)
	if err != nil {
		d.T.Fatal(err)
	}
	_, file := index.Location(d.Cache, root)
	return file
}

// RawIndex changes the index file of a folder with SQL, as a run of another
// build or a damaged disk would have left it, and leaves no write-ahead log
// behind. The driver is the one the index package registers.
func (d *Desk) RawIndex(folder string, statements ...string) {
	d.T.Helper()
	file := d.IndexFile(folder)
	db, err := sql.Open("sqlite", file)
	if err != nil {
		d.T.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range append(statements, `PRAGMA wal_checkpoint(TRUNCATE)`) {
		if _, err := db.Exec(q); err != nil {
			d.T.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.Close(); err != nil {
		d.T.Fatal(err)
	}
	if info, err := os.Lstat(file + "-wal"); err == nil && info.Size() > 0 {
		d.T.Fatal("a write-ahead log was left behind")
	}
}

// ContentsNotes are the paths WriteContents adds to the notes: Markdown in
// nested folders, and one file of every other kind but PDF.
var ContentsNotes = []string{"projects/alpha/plan.md", "projects/beta.md", "Archive/old.txt", "page.html", "report.docx", "book.epub"}

// WriteContents adds notes in nested folders and of every kind the index
// reads without another program, so a contents tree has folders, files,
// sections, and files without sections.
func (d *Desk) WriteContents() {
	d.T.Helper()
	d.Write(filepath.Join(d.Notes, "projects", "alpha"), "plan.md",
		"Alpha notes before any heading, long enough to be a passage of their own.\n\n# Alpha\n\nThe alpha plan has three milestones.\n\n## Pricing\n\nAlpha pricing has a floor of ten dollars a month.\n")
	d.Write(filepath.Join(d.Notes, "projects"), "beta.md", "# Beta\n\nThe beta plan follows the alpha plan by one quarter.\n")
	d.Write(filepath.Join(d.Notes, "Archive"), "old.txt", "An old plain text note about the harvest of the year before last.\n")
	d.Write(d.Notes, "page.html", "<html><head><title>Page</title></head><body><h1>Page</h1><p>A saved page about sourdough starters and their care.</p></body></html>\n")
	d.Write(d.Notes, "report.docx", string(doctest.Paragraphs("Report", "The quarterly report names four risks and two decisions.")))
	d.Write(d.Notes, "book.epub", string(doctest.EPUB(doctest.Chapter{Name: "c1.xhtml", Body: "<p>The first chapter is about the lighthouse and its keeper.</p>"})))
}

// RelatedNotes are the paths of the notes about prices that WriteRelated
// adds. Each is related to the pricing note of a desk: by meaning, because
// the fake embedding puts the words about prices on one dimension, and by
// keyword, because each shares a word with it.
var RelatedNotes = []string{"costs.md", "invoices.md"}

// RelatedBook is a book WriteRelated adds whose one chapter holds several
// passages, so the chapter alone names no one passage.
const RelatedBook = "book.epub"

// WriteRelated adds notes to the notes of a desk for a related lookup: two
// notes about prices, the second with a weaker section, a second section in
// the pricing note itself, and a book of made-up words.
func (d *Desk) WriteRelated() {
	d.T.Helper()
	d.Write(d.Notes, "pricing.md", PricingNote+
		"\n## Billing\n\nBilling is charged monthly and the cost is priced in dollars, with a minimum charge for money owed.\n")
	d.Write(d.Notes, "invoices.md", "# Invoices\n\nWhat we charge each customer is the money owed for the month, as billed by finance.\n")
	d.Write(d.Notes, "costs.md", "# Costs\n\nThe expensive plan costs more: prices and charges are billed with the cost of every tier.\n\n"+
		"## Detail\n\nA price is what a customer pays, and one cost here sits beside a long note on the weather of the hills.\n")
	d.Write(d.Notes, RelatedBook, string(doctest.EPUB(doctest.Chapter{Name: "c1.xhtml",
		Body: "<p>" + strings.Join(doctest.Prose(7, 8, 70), "</p><p>") + "</p>"})))
}

// LocalChat points a configuration at a fake local service for its chat
// model.
func LocalChat(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
	}
}

// HybridLocal adds meaning-based search with the local service to LocalChat.
func HybridLocal(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		LocalChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	}
}

// RemoteChat points a configuration at a fake API endpoint for its chat
// model.
func RemoteChat(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = srv.URL + "/v1"
	}
}

// HybridRemote sends passages to the endpoint for embedding, and nothing
// else.
func HybridRemote(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Remote.URL = srv.URL + "/v1"
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	}
}

// Tree lists every path under dir with its mode and size, so a test can
// assert that nothing was created or changed.
func Tree(t testing.TB, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == dir {
				return nil
			}
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[rel] = info.Mode().String()
		if info.Mode().IsRegular() {
			out[rel] += " " + info.ModTime().UTC().Format(time.RFC3339Nano) + " " + itoa(info.Size())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
