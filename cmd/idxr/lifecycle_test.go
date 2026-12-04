package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// These tests cover the index lifecycle through the commands: an index of an
// older schema is upgraded or rebuilt, one of a newer schema is refused, a
// rebuild says why and what it embedded again, and maintenance reports the
// sizes. (index-migrations-and-maintenance 1.3, 2.1, 2.2, 3.2)

func (d *desk) indexFile() string {
	d.t.Helper()
	root, err := index.ResolveRoot(d.notes)
	if err != nil {
		d.t.Fatal(err)
	}
	_, file := index.Location(d.cache, root)
	return file
}

// setSchema rewrites the schema version an index on disk records, as an
// index left behind by another build.
func (d *desk) setSchema(version string) {
	d.t.Helper()
	restore := index.SetMigrationsForTest(1, nil)
	defer restore()
	s, err := index.Open(d.indexFile())
	if err != nil {
		d.t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetMeta(index.MetaSchemaVersion, version); err != nil {
		d.t.Fatal(err)
	}
}

// indexState is the index file's content and the names next to it.
func (d *desk) indexState() string {
	d.t.Helper()
	data, err := os.ReadFile(d.indexFile())
	if err != nil {
		d.t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(d.indexFile()))
	if err != nil {
		d.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + " " + strings.Join(names, ",")
}

func fileBytes(t *testing.T, path string) float64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return float64(info.Size())
}

// hybridRemote sends passages to the endpoint for embedding, and nothing
// else.
func hybridRemote(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Remote.URL = srv.URL + "/v1"
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	}
}

// confirm records the egress confirmation, as the setup screen does.
func (d *desk) confirm(cfg config.Config) {
	d.t.Helper()
	s, err := idxsession.Open(idxsession.Options{ConfigPath: d.cfgPath, CacheBase: d.cache, Config: &cfg, Confirmed: true,
		Getenv: func(k string) string { return d.environ[k] }, SecretsFor: func(string) llm.SecretStore { return d.secrets }})
	if err != nil {
		d.t.Fatal(err)
	}
	s.Close()
}

// 2.1, 2.2: an index that cannot be upgraded is rebuilt, and the run says
// why, how many passages it embedded again, and with what.
func TestIndexDisclosesARebuild(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	d.configure(hybridLocal(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	embeds := srv.Count("/api/embed")
	d.setSchema("0")

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	const reason = "this build has no upgrade from schema version 0 to 1"
	disclosure := "The index was rebuilt because " + reason + ". 2 passages were embedded with nomic-embed-text (local)."
	if doc["rebuilt"] != reason || doc["warning"] != disclosure {
		t.Fatalf("rebuilt %q\nwarning %q", doc["rebuilt"], doc["warning"])
	}
	if doc["indexed"] != 3.0 || doc["unchanged"] != 0.0 || doc["passages"] != 2.0 {
		t.Fatalf("the rebuild did not read every file again: %v", doc)
	}
	if srv.Count("/api/embed") == embeds {
		t.Fatal("the rebuild did not embed again")
	}
	// A rebuild is maintained, and the sizes are those of the file.
	if doc["maintained"] != true || doc["index_bytes"] != fileBytes(t, d.indexFile()) || doc["vector_bytes"].(float64) <= 0 {
		t.Fatalf("sizes: maintained %v, index %v, vectors %v", doc["maintained"], doc["index_bytes"], doc["vector_bytes"])
	}
	if !strings.Contains(r.stderr, "idxr: "+disclosure+"\n") || !strings.Contains(r.stderr, "idxr: index ") ||
		!strings.Contains(r.stderr, ", vectors ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// A local address is not an egress, and is not named.
	if strings.Contains(r.stdout+r.stderr, srv.URL) {
		t.Fatalf("the local address is in the output:\n%s\n%s", r.stdout, r.stderr)
	}

	// The text form says the same, and --quiet does not hide it, nor the
	// sizes, which are a result and not progress.
	d.setSchema("0")
	r = d.run("index", "--quiet")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "idxr: "+disclosure+"\n") {
		t.Fatalf("--quiet hid the rebuild:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "idxr: index ") || !strings.HasPrefix(r.stdout, "Indexed ") {
		t.Fatalf("--quiet:\n%s\n%s", r.stdout, r.stderr)
	}

	// The next run is an ordinary one: nothing rebuilt, nothing embedded.
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["rebuilt"] != "" || doc["warning"] != "" || doc["maintained"] != false {
		t.Fatalf("the run after the rebuild: %v", doc)
	}
	if strings.Contains(r.stderr, "rebuilt") || strings.Contains(r.stderr, "embedded") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	// ask indexes before it answers, so it can be the run that rebuilds. It
	// discloses the same, also with --quiet.
	d.setSchema("0")
	r = d.run("ask", "--json", "--quiet", "pricing floor")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	found := false
	for _, w := range doc["warnings"].([]any) {
		found = found || w == disclosure
	}
	if !found || !strings.Contains(r.stderr, "idxr: "+disclosure+"\n") {
		t.Fatalf("ask did not disclose the rebuild: %v\n%s", doc["warnings"], r.stderr)
	}
	r = d.run("ask", "--json", "--quiet", "pricing floor")
	if doc, _ = document(t, r.stdout); len(doc["warnings"].([]any)) != 0 {
		t.Fatalf("the ask after the rebuild: %v", doc["warnings"])
	}
}

// 2.2: a rebuild that sends the passages to a remote endpoint names the
// endpoint's address. Neither the API key nor any text of the notes is in
// the output.
func TestRemoteRebuildNamesTheAddress(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	const key = "sk-SECRET-lifecycle-key"
	srv.Key = key
	d.environ[llm.KeyEnvVar] = key
	cfg := d.configure(hybridRemote(srv))
	d.confirm(cfg)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	sent := srv.Count("/v1/embeddings")
	if sent == 0 {
		t.Fatal("the first run embedded nothing")
	}

	clean := func(r result) {
		t.Helper()
		out := r.stdout + r.stderr
		for _, secret := range []string{key, "SECRET", "twenty dollars", "Tomatoes", "usage tiers"} {
			if strings.Contains(out, secret) {
				t.Fatalf("%q is in the output:\n%s", secret, out)
			}
		}
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	where := "embed-test (remote " + host + ", at " + srv.URL + "/v1)"

	// An ordinary run names where the passages went as well.
	d.write(d.notes, "extra.md", "# Extra\n\nA further note about bicycles and their maintenance schedule.\n")
	r := d.run("index")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "idxr: embedded 1 passage with "+where+"\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	clean(r)

	// The chunk settings change: every passage is sent again.
	d.configure(func(c *config.Config) {
		hybridRemote(srv)(c)
		c.Chunking = &config.Chunking{MaxChars: 900, Overlap: 100}
	})
	sent = srv.Count("/v1/embeddings")
	for _, form := range [][]string{{"index", "--json"}} {
		r := d.run(form...)
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		want := "The index was rebuilt because the chunk settings changed. 3 passages were embedded with " + where + "."
		if doc["rebuilt"] != "the chunk settings changed" || doc["warning"] != want || !strings.Contains(r.stderr, "idxr: "+want+"\n") {
			t.Fatalf("warning %q\nwant    %q\n%s", doc["warning"], want, r.stderr)
		}
		if doc["maintained"] != true {
			t.Fatalf("a rebuild was not maintained: %v", doc)
		}
		clean(r)
	}
	if srv.Count("/v1/embeddings") == sent {
		t.Fatal("the rebuild did not embed again")
	}

	// A schema rebuild discards the index, and the confirmation with it. The
	// passages are not sent again until that is confirmed in the setup
	// screen, and until then the index is not discarded either.
	d.setSchema("0")
	sent = len(srv.Requests())
	kept := d.indexState()
	for _, form := range [][]string{{"index"}, {"index", "--json"}, {"ask", "pricing floor"}} {
		r := d.run(form...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "has not been confirmed here") || !strings.Contains(r.stderr, "Nothing has been sent.") {
			t.Fatalf("%q after a schema rebuild:\n%s", form, r.stderr)
		}
		clean(r)
	}
	if n := len(srv.Requests()); n != sent {
		t.Fatalf("%d requests reached the endpoint from refused runs", n-sent)
	}
	if d.indexState() != kept {
		t.Fatal("a refused run discarded the index")
	}
	d.confirm(cfg)
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	// The run that does send them again still says that the index was
	// rebuilt and why, although an earlier, refused run discarded it.
	want := "The index was rebuilt because this build has no upgrade from schema version 0 to 1. 3 passages were embedded with " + where + "."
	if doc, _ := document(t, r.stdout); doc["warning"] != want || doc["maintained"] != true {
		t.Fatalf("after the confirmation: %v", doc)
	}
	clean(r)
	// Reported once.
	r = d.run("index", "--json")
	if doc, _ := document(t, r.stdout); doc["rebuilt"] != "" || doc["warning"] != "" {
		t.Fatalf("the rebuild was reported twice: %v", doc)
	}
}

// 1.2, 1.3: an index written by a newer build is refused by every command,
// with a message that names the version, and is left exactly as it is.
func TestCommandsRefuseANewerIndex(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	d.setSchema("7")
	before := d.indexState()

	for _, form := range [][]string{{"index"}, {"index", "--json"}, {"ask", "pricing floor"}, {"ask", "--json", "pricing floor"}} {
		r := d.run(form...)
		wantStatus(t, r, exitFailure)
		for _, want := range []string{"written by a newer build of idxr", "schema version 7", "this build uses 1", "remove the index file"} {
			if !strings.Contains(r.stderr, want) {
				t.Fatalf("%q: the message lacks %q:\n%s", form, want, r.stderr)
			}
		}
		if after := d.indexState(); after != before {
			t.Fatalf("%q changed a newer index:\n%s\n%s", form, before, after)
		}
	}
	// A run that may not write refuses it as well.
	r := d.run("ask", "--no-index", "pricing floor")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "written by another version") || d.indexState() != before {
		t.Fatalf("--no-index on a newer index:\n%s", r.stderr)
	}
	// The doctor reports it as a failure and says what to do.
	r = d.run("doctor")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stdout+r.stderr, "newer build of idxr (schema 7, this build uses 1)") || d.indexState() != before {
		t.Fatalf("doctor on a newer index:\n%s\n%s", r.stdout, r.stderr)
	}
}

// 1.3: ask --no-index never upgrades or rebuilds. On an older index it
// refuses and writes nothing, whatever the next writing run would do.
func TestNoIndexNeverMigrates(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)

	ran := false
	step := index.Step{To: 2, Apply: func(ctx context.Context, tx *sql.Tx) error {
		ran = true
		_, err := tx.ExecContext(ctx, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`)
		return err
	}}
	t.Cleanup(index.SetMigrationsForTest(2, []index.Step{step}))
	before, notes := d.indexState(), tree(t, d.notes)

	for _, form := range [][]string{{"ask", "--no-index", "pricing floor"}, {"ask", "--no-index", "--json", "pricing floor"}} {
		r := d.run(form...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "No index exists for this folder: the one on disk was written by another version") {
			t.Fatalf("%q:\n%s", form, r.stderr)
		}
	}
	if ran || d.indexState() != before || tree(t, d.notes) != notes {
		t.Fatalf("--no-index changed an older index (step ran: %v)", ran)
	}
	// The doctor reads the plan, and writes nothing either.
	r := d.run("doctor")
	if !strings.Contains(r.stdout, "the next run upgrades this index in place and keeps its passages") {
		t.Fatalf("doctor:\n%s", r.stdout)
	}
	if ran || d.indexState() != before {
		t.Fatal("doctor changed an older index")
	}

	// A run that may write upgrades it in place: nothing is read again and
	// nothing is reported as rebuilt.
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if !ran || doc["rebuilt"] != "" || doc["warning"] != "" || doc["indexed"] != 0.0 || doc["unchanged"] != 3.0 || doc["passages"] != 2.0 {
		t.Fatalf("the upgrading run (step ran: %v): %v", ran, doc)
	}
}

// 2.1: a step that fails is reported, and the index is not rebuilt.
func TestIndexReportsAFailedUpgrade(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	restore := index.SetMigrationsForTest(2, []index.Step{{To: 2, Apply: func(context.Context, *sql.Tx) error {
		return fmt.Errorf("the disk said no \x1b[2J")
	}}})
	before := d.indexState()
	r := d.run("index", "--json")
	restore()
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	msg := doc["error"].(string)
	for _, want := range []string{"could not be upgraded from schema version 1", "the step to version 2 failed", "the disk said no", "left as it was"} {
		if !strings.Contains(msg, want) || !strings.Contains(r.stderr, want) {
			t.Fatalf("the message lacks %q:\n%s", want, r.stderr)
		}
	}
	if strings.Contains(r.stderr, "\x1b") {
		t.Fatalf("an escape sequence reached the terminal: %q", r.stderr)
	}
	if d.indexState() != before {
		t.Fatal("a failed upgrade changed the index")
	}
	// Still the index it was: the build that wrote it finds nothing to do.
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["rebuilt"] != "" || doc["unchanged"] != 3.0 || doc["passages"] != 2.0 {
		t.Fatalf("the index after a failed upgrade: %v", doc)
	}
}

// 3.2 and the document: the sizes are in every index document, a small run
// is not maintained, and after a compaction the size is the compacted one.
func TestIndexDocumentCarriesTheSizes(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	for i := 0; i < 120; i++ {
		d.write(d.notes, fmt.Sprintf("n%03d.md", i), fmt.Sprintf("# Note %d\n\n", i)+
			strings.Repeat(fmt.Sprintf("Sentence about harbour number %d and its lighthouse keeper. ", i), 40))
	}
	r := d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	first := doc["index_bytes"].(float64)
	if doc["maintained"] != true || first != fileBytes(t, d.indexFile()) || doc["vector_bytes"] != 0.0 || doc["warning"] != "" {
		t.Fatalf("the first run: %v", doc)
	}

	// One note changed: not maintained, and the sizes are still reported.
	d.write(d.notes, "garden.md", gardenNote+"\nBasil grows well next to them.\n")
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["maintained"] != false || doc["indexed"] != 1.0 || doc["index_bytes"].(float64) <= 0 || doc["vector_bytes"] != 0.0 {
		t.Fatalf("the small run: %v", doc)
	}
	if strings.Contains(r.stderr, "idxr: index ") {
		t.Fatalf("a run that was not maintained printed sizes:\n%s", r.stderr)
	}

	// Most notes removed: compacted, and the size is the one after it.
	for i := 0; i < 115; i++ {
		if err := os.Remove(filepath.Join(d.notes, fmt.Sprintf("n%03d.md", i))); err != nil {
			t.Fatal(err)
		}
	}
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	after := doc["index_bytes"].(float64)
	if doc["maintained"] != true || doc["removed"] != 115.0 || after != fileBytes(t, d.indexFile()) || after >= first/2 {
		t.Fatalf("the removal run: %v (the first run left %v bytes)", doc, first)
	}
	if !strings.Contains(r.stderr, "idxr: index "+index.FormatBytes(int64(after))+", vectors 0 bytes\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

// A run that rebuilt the index and was then interrupted says so in the text
// form as well, and the run that finishes the work says it again.
func TestInterruptedRebuildIsDisclosed(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	d.setSchema("0")
	const disclosure = "idxr: The index was rebuilt because this build has no upgrade from schema version 0 to 1.\n"

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := d.runWith(invocation{ctx: ctx, signal: 2}, "index", "--quiet")
	wantStatus(t, r, 130)
	if !strings.Contains(r.stderr, disclosure) || !strings.Contains(r.stderr, "Indexing was cancelled") {
		t.Fatalf("the interrupted run:\n%s", r.stderr)
	}
	r = d.run("index", "--quiet")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, disclosure) {
		t.Fatalf("the run that finished the rebuild:\n%s", r.stderr)
	}
	if r = d.run("index", "--quiet"); strings.Contains(r.stderr, "rebuilt") {
		t.Fatalf("reported again:\n%s", r.stderr)
	}
}
