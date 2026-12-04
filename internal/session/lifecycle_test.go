package session

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

func (w *world) indexFile() string {
	_, file := index.Location(w.cache, w.notes)
	return file
}

// indexed opens a session, runs the indexer, and closes it.
func (w *world) indexed(opts Options) index.Summary {
	w.t.Helper()
	s, err := Open(opts)
	if err != nil {
		w.t.Fatal(err)
	}
	defer s.Close()
	sum, err := s.Indexer(nil).Run(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return sum
}

func (w *world) setSchema(version string) {
	w.t.Helper()
	s, err := index.Open(w.indexFile())
	if err != nil {
		w.t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetMeta(index.MetaSchemaVersion, version); err != nil {
		w.t.Fatal(err)
	}
}

// index-migrations-and-maintenance 2.1: an older index with a step that
// keeps its data is upgraded by the open, and nothing is reported rebuilt.
func TestOpenUpgradesAnOlderIndex(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	w := newWorld(t)
	w.configure(nil)
	first := w.indexed(w.options())
	if first.Rebuilt != "" || first.Chunks == 0 {
		t.Fatalf("the first run: %+v", first)
	}
	t.Cleanup(index.SetMigrationsForTest(2, []index.Step{{To: 2, Apply: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`)
		return err
	}}}))

	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Rebuilt != "" {
		t.Fatalf("an upgrade was reported as a rebuild: %q", s.Rebuilt)
	}
	if v, _ := s.Store.Meta(index.MetaSchemaVersion); v != "2" {
		t.Fatalf("version %q", v)
	}
	sum, err := s.Indexer(nil).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Rebuilt != "" || sum.Indexed != 0 || sum.Unchanged != first.Total || sum.Chunks != first.Chunks || sum.Maintained {
		t.Fatalf("the run after the upgrade read the folder again: %+v", sum)
	}
}

// 2.1: the reason an index was discarded comes back from the open as text,
// reaches the indexer, and is in the summary of the run.
func TestOpenReportsWhyItRebuilt(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	w := newWorld(t)
	w.configure(nil)
	w.indexed(w.options())
	t.Cleanup(index.SetMigrationsForTest(2, []index.Step{{To: 2, Destructive: true}}))

	const reason = "the change to schema version 2 cannot keep the stored passages"
	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	if s.Rebuilt != reason {
		t.Fatalf("reason %q", s.Rebuilt)
	}
	ix := s.Indexer(nil)
	if ix.RebuildReason != reason {
		t.Fatalf("the indexer was given %q", ix.RebuildReason)
	}
	// The session is closed before it indexes, as a run that was
	// interrupted: the reason is not lost with it.
	s.Close()

	s, err = Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	if s.Rebuilt != "" {
		t.Fatalf("the second open rebuilt again: %q", s.Rebuilt)
	}
	sum, err := s.Indexer(nil).Run(context.Background())
	s.Close()
	if err != nil || sum.Rebuilt != reason || sum.Indexed != sum.Total || !sum.Maintained {
		t.Fatalf("the run after the rebuild: %+v %v", sum, err)
	}
	if again := w.indexed(w.options()); again.Rebuilt != "" || again.Maintained {
		t.Fatalf("the rebuild was reported twice: %+v", again)
	}
}

// 1.2: a newer index is refused by the open and left alone, and a step that
// fails is an error, not a rebuild.
func TestOpenRefusesWhatItCannotUpgrade(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	w := newWorld(t)
	w.configure(nil)
	w.indexed(w.options())
	w.setSchema("3")
	before, err := os.ReadFile(w.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	same := func(what string) {
		t.Helper()
		if now, _ := os.ReadFile(w.indexFile()); string(now) != string(before) {
			t.Fatalf("%s: the index was changed", what)
		}
	}

	var newer *index.NewerSchemaError
	if s, err := Open(w.options()); !errors.As(err, &newer) || s != nil || newer.Found != "3" {
		t.Fatalf("a newer index: %v, %v", s, err)
	}
	same("a newer index")
	opts := w.options()
	opts.MustExist = true
	if _, err := Open(opts); !errors.Is(err, ErrNoIndex) {
		t.Fatalf("a newer index, read only: %v", err)
	}
	same("a newer index, read only")

	t.Cleanup(index.SetMigrationsForTest(4, []index.Step{{To: 4, Apply: func(context.Context, *sql.Tx) error {
		return errors.New("injected failure")
	}}}))
	var failed *index.UpgradeError
	if s, err := Open(w.options()); !errors.As(err, &failed) || s != nil || failed.From != 3 || failed.To != 4 {
		t.Fatalf("a failing step: %v, %v", s, err)
	}
	same("a failing step")
}

// A rebuild discards the confirmation of what may leave the machine with the
// index. Nothing is sent until it is confirmed again; an upgrade in place
// keeps the confirmation.
func TestRebuildNeedsTheEgressConfirmedAgain(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	w := newWorld(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	w.secrets.Set("sk-test")
	remoteEmbeddings := func(c *config.Config) {
		c.Remote.URL = srv.URL + "/v1"
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	}
	w.configure(remoteEmbeddings)
	confirmed := w.options()
	confirmed.Confirmed = true
	if sum := w.indexed(confirmed); sum.Embedded == 0 {
		t.Fatalf("nothing was embedded: %+v", sum)
	}

	// Upgraded in place: still confirmed, and nothing is sent again.
	restore := index.SetMigrationsForTest(2, []index.Step{{To: 2, Apply: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`)
		return err
	}}})
	sent := len(srv.Requests())
	if sum := w.indexed(w.options()); sum.Embedded != 0 || sum.Rebuilt != "" {
		t.Fatalf("after the upgrade: %+v", sum)
	}
	if n := len(srv.Requests()); n != sent {
		t.Fatalf("an upgrade in place sent %d requests", n-sent)
	}
	restore()

	// A rebuild is due: refused, with no client that could send. The index
	// is not discarded for a run that cannot go on to use the new one.
	t.Cleanup(index.SetMigrationsForTest(3, []index.Step{{To: 3, Destructive: true}}))
	before, err := os.ReadFile(w.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	var refused *EgressError
	for i := 0; i < 2; i++ {
		if s, err := Open(w.options()); !errors.As(err, &refused) || s != nil || refused.Folder != w.notes {
			t.Fatalf("a run that would rebuild was not refused: %v, %v", s, err)
		}
	}
	if now, _ := os.ReadFile(w.indexFile()); string(now) != string(before) {
		t.Fatal("the index was discarded by a run that was refused")
	}
	if n := len(srv.Requests()); n != sent {
		t.Fatalf("%d requests from a refused run", n-sent)
	}

	// Confirmed again: the run embeds again and says why and where.
	s, err := Open(confirmed)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sum, err := s.Indexer(nil).Run(context.Background())
	if err != nil || sum.Embedded == 0 || sum.Rebuilt != "the change to schema version 3 cannot keep the stored passages" {
		t.Fatalf("the run after the confirmation: %+v %v", sum, err)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if got, want := s.EmbeddedWith(), "embed-test (remote "+host+", at "+srv.URL+"/v1)"; got != want {
		t.Fatalf("EmbeddedWith() = %q, want %q", got, want)
	}
	if strings.Contains(s.EmbeddedWith(), "sk-test") {
		t.Fatal("the key is in the disclosure")
	}
}

// A damaged index cannot hold a usable confirmation either, and the same
// rule applies: a run that may not rebuild it is refused before the file is
// discarded.
func TestDamagedIndexIsNotDiscardedByARefusedRun(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	w.secrets.Set("sk-test")
	w.configure(func(c *config.Config) {
		c.Remote.URL = srv.URL + "/v1"
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	})
	confirmed := w.options()
	confirmed.Confirmed = true
	w.indexed(confirmed)

	damaged := []byte("this is not a database")
	if err := os.WriteFile(w.indexFile(), damaged, 0o600); err != nil {
		t.Fatal(err)
	}
	var refused *EgressError
	if s, err := Open(w.options()); !errors.As(err, &refused) || s != nil {
		t.Fatalf("got %v, %v", s, err)
	}
	if now, err := os.ReadFile(w.indexFile()); err != nil || string(now) != string(damaged) {
		t.Fatalf("the damaged index was replaced: %v", err)
	}
	// The confirmed run rebuilds it and records the confirmation again.
	s, err := Open(confirmed)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Rebuilt == "" {
		t.Fatalf("a damaged index was not rebuilt: %+v", s)
	}
}

// 2.2: what a run embeds with: the model and backend, and the address only
// when the passages leave the machine.
func TestEmbeddedWith(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	s, err := Open(w.options())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.EmbeddedWith(); got != "" {
		t.Fatalf("keyword search: %q", got)
	}
	s.Close()

	w.configure(func(c *config.Config) {
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	if s, err = Open(w.options()); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.EmbeddedWith(); got != "nomic-embed-text (local)" {
		t.Fatalf("local embeddings: %q", got)
	}
}
