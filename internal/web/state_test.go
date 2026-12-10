package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func newState(t *testing.T) (*state, string) {
	t.Helper()
	dir := t.TempDir()
	st, rebuilt, moved, err := openState(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !rebuilt || moved != "" {
		t.Fatalf("a first open: rebuilt %v, moved %q", rebuilt, moved)
	}
	t.Cleanup(func() { st.Close() })
	return st, dir
}

// --- 1.1 the state ---

func TestStateModesAndJournal(t *testing.T) {
	b := newBench(t)
	b.add("https://example.com/a")
	if runtime.GOOS != "windows" {
		info, err := os.Stat(b.web())
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("the Web folder: %v %v", info.Mode(), err)
		}
		info, err = os.Stat(filepath.Join(b.web(), StateFile))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("the state: %v %v", info.Mode(), err)
		}
	}
	st := b.state()
	var mode string
	if err := st.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal mode %q %v: the state must use a rollback journal", mode, err)
	}
	// A reader leaves nothing beside the database.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(filepath.Join(b.web(), StateFile+suffix)); err == nil {
			t.Errorf("%s exists after a read", StateFile+suffix)
		}
	}
	if v, err := st.meta(ctx, metaVersion); err != nil || v != "1" {
		t.Fatalf("version %q %v", v, err)
	}
}

func TestStateCascade(t *testing.T) {
	st, _ := newState(t)
	now := time.Now()
	if _, err := st.addSeed(ctx, "https://a.example/", now); err != nil {
		t.Fatal(err)
	}
	if err := st.putLink(ctx, linkRow{Seed: "https://a.example/", URL: "https://a.example/x"}); err != nil {
		t.Fatal(err)
	}
	// A link row needs its seed: the foreign keys are on.
	if err := st.putLink(ctx, linkRow{Seed: "https://nobody.example/", URL: "https://a.example/x"}); err == nil {
		t.Fatal("a link row was written for a seed that does not exist")
	}
	if removed, err := st.removeSeed(ctx, "https://a.example/"); err != nil || !removed {
		t.Fatal(removed, err)
	}
	links, err := st.links(ctx)
	if err != nil || len(links) != 0 {
		t.Fatalf("the seed's links stayed: %v %v", links, err)
	}
}

func TestStateLastSyncAndError(t *testing.T) {
	st, _ := newState(t)
	if at, err := st.lastSync(ctx); err != nil || !at.IsZero() {
		t.Fatal(at, err)
	}
	when := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if err := st.finish(ctx, when, true, "one page failed"); err != nil {
		t.Fatal(err)
	}
	at, err := st.lastSync(ctx)
	if err != nil || !at.Equal(when) {
		t.Fatal(at, err)
	}
	if e, _ := st.meta(ctx, metaLastError); e != "one page failed" {
		t.Fatal(e)
	}
	// A run that did not complete keeps the last sync and records why.
	if err := st.finish(ctx, when.Add(time.Hour), false, "interrupted"); err != nil {
		t.Fatal(err)
	}
	if at, _ := st.lastSync(ctx); !at.Equal(when) {
		t.Fatal("an incomplete run moved the last sync")
	}
	if e, _ := st.meta(ctx, metaLastError); e != "interrupted" {
		t.Fatal(e)
	}
}

func TestStateDamagedIsMovedAside(t *testing.T) {
	for name, content := range map[string]string{
		"not a database": "this is not a database\n",
		"empty tables":   "",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, StateFile)
			if content == "" {
				// A database of another schema.
				db, err := sql.Open("sqlite", "file:"+path)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`CREATE TABLE other (x)`); err != nil {
					t.Fatal(err)
				}
				db.Close()
			} else if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			when := time.Date(2026, 12, 10, 9, 5, 0, 0, time.UTC)
			st, rebuilt, moved, err := openState(dir, when)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if !rebuilt || moved != ".idxr-web.db.damaged-20261210T090500Z" {
				t.Fatalf("rebuilt %v, moved %q", rebuilt, moved)
			}
			if !strings.HasPrefix(moved, ".") {
				t.Fatal("the damaged copy is not hidden")
			}
			if _, err := os.Stat(filepath.Join(dir, moved)); err != nil {
				t.Fatal("the damaged file is gone:", err)
			}
			if n, err := st.countSeeds(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			// A read-only open of a damaged file says so and moves nothing.
		})
	}
}

func TestStateDamagedReadOnlyChangesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, StateFile)
	if err := os.WriteFile(path, []byte("garbage that is not sqlite at all, long enough to be read as a header"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, dir)
	_, err := openStateReadOnly(dir)
	if !IsDamaged(err) {
		t.Fatalf("a damaged state read as %v", err)
	}
	if after := tree(t, dir); after != before {
		t.Fatalf("a read-only open changed the folder:\n%s\n---\n%s", before, after)
	}
}

func TestStateRefusesHostileSchema(t *testing.T) {
	for name, stmt := range map[string]string{
		"trigger": `CREATE TRIGGER t AFTER INSERT ON seeds BEGIN DELETE FROM pages; END`,
		"view":    `CREATE VIEW v AS SELECT * FROM seeds`,
		"table":   `CREATE TABLE extra (x)`,
		"column":  `ALTER TABLE pages RENAME COLUMN file TO path`,
		"index":   `CREATE INDEX i ON pages (file)`,
		// A value SQLite keeps as another type than the column's: a row no
		// run could read back.
		"text in a number":  `INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns) VALUES ('https://a.example/', 'soon', NULL, 0, '', 0)`,
		"blob in text":      `INSERT INTO pages VALUES (x'00ff', 'a-00000000.md', 't', 'h', '', '', 1, 1, 1, 200, '')`,
		"blob in meta":      `INSERT INTO meta (key, value) VALUES ('last_error', x'1b5b324a')`,
		"a very long value": `INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns) VALUES ('https://c.example/', 1, NULL, 0, printf('%.*c', 9000, 'x'), 0)`,
		"real in a number":  `INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns) VALUES ('https://b.example/', 1, NULL, 2.5, '', 0)`,
	} {
		t.Run(name, func(t *testing.T) {
			st, dir := newState(t)
			st.Close()
			db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, StateFile))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
			db.Close()
			if _, err := openStateReadOnly(dir); !IsDamaged(err) {
				t.Fatalf("a state with a foreign %s was read: %v", name, err)
			}
			again, rebuilt, moved, err := openState(dir, time.Now())
			if err != nil || !rebuilt || moved == "" {
				t.Fatal(rebuilt, moved, err)
			}
			again.Close()
		})
	}
}

// TestStateEmptyFileIsMovedAside covers a state file that exists and is
// zero bytes. It cannot hold a seed list, so it is damage like any other
// file that cannot be read, and the loss is reported.
func TestStateEmptyFileIsMovedAside(t *testing.T) {
	st, dir := newState(t)
	if _, err := st.addSeed(ctx, "https://a.example/", time.Now()); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := os.WriteFile(filepath.Join(dir, StateFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openStateReadOnly(dir); !IsDamaged(err) {
		t.Fatalf("an empty state was read as the state: %v", err)
	}
	again, rebuilt, moved, err := openState(dir, time.Now())
	if err != nil || !rebuilt || moved == "" {
		t.Fatalf("rebuilt %v, moved %q: %v", rebuilt, moved, err)
	}
	defer again.Close()
	n, err := again.countSeeds(ctx)
	if err != nil || n != 0 {
		t.Fatalf("%d seeds: %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, moved)); err != nil {
		t.Fatalf("the empty file was not kept: %v", err)
	}
}

// TestStateHotJournalIsDiagnosedAndRepaired covers a run killed inside a
// transaction. A read-only open cannot roll the journal back and must say so,
// and the next writing open repairs the state and keeps the seed list.
func TestStateHotJournalIsDiagnosedAndRepaired(t *testing.T) {
	dir := t.TempDir()
	st, _, _, err := openState(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.addSeed(ctx, "https://a.example/", time.Now()); err != nil {
		t.Fatal(err)
	}
	st.Close()

	raw, err := sql.Open("sqlite", stateDSN(filepath.Join(dir, StateFile), false))
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	// A small page cache makes the transaction spill its dirty pages into the
	// database before it commits, which is what leaves a journal that has to
	// be rolled back.
	if _, err := raw.Exec(`PRAGMA cache_size = 1`); err != nil {
		t.Fatal(err)
	}
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`,
			fmt.Sprintf("probe%d", i), strings.Repeat("x", 7000)); err != nil {
			t.Fatal(err)
		}
	}
	// The pair the disk holds while the transaction is still open is what a
	// killed run leaves behind.
	victim := t.TempDir()
	for _, suffix := range []string{"", "-journal"} {
		data, err := os.ReadFile(filepath.Join(dir, StateFile+suffix))
		if err != nil {
			t.Fatalf("read %q: %v", suffix, err)
		}
		if err := os.WriteFile(filepath.Join(victim, StateFile+suffix), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tx.Rollback()
	raw.Close()

	if _, err := openStateReadOnly(victim); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("a hot journal read-only: %v", err)
	}
	repaired, rebuilt, moved, err := openState(victim, time.Now())
	if err != nil || rebuilt || moved != "" {
		t.Fatalf("rebuilt %v, moved %q: %v", rebuilt, moved, err)
	}
	defer repaired.Close()
	seeds, err := repaired.seeds(ctx)
	if err != nil || len(seeds) != 1 || seeds[0].URL != "https://a.example/" {
		t.Fatalf("the seed list after the repair: %v %v", seeds, err)
	}
}

func TestStateNewerVersionIsRefusedAndKept(t *testing.T) {
	st, dir := newState(t)
	if _, err := st.addSeed(ctx, "https://a.example/", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.setMeta(ctx, metaVersion, "2"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	before, _ := os.ReadFile(filepath.Join(dir, StateFile))
	_, _, _, err := openState(dir, time.Now())
	var newer *NewerStateError
	if !errors.As(err, &newer) || newer.Found != 2 {
		t.Fatalf("a newer state: %v", err)
	}
	if !strings.Contains(err.Error(), StateFile) || !strings.Contains(err.Error(), "version 2") {
		t.Fatalf("the refusal does not name the state and its version: %v", err)
	}
	if _, err := openStateReadOnly(dir); !errors.As(err, &newer) {
		t.Fatalf("a newer state read-only: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, StateFile))
	if string(after) != string(before) {
		t.Fatal("a newer state was rewritten")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("a newer state was moved: %v", entries)
	}
}

func TestStateRefusesALinkAsTheStateOrJournal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.db")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, StateFile)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := openState(dir, time.Now()); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("a linked state was opened: %v", err)
	}
	os.Remove(filepath.Join(dir, StateFile))
	if err := os.Symlink(outside, filepath.Join(dir, StateFile+"-journal")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := openState(dir, time.Now()); err == nil || !strings.Contains(err.Error(), "journal") {
		t.Fatalf("a linked journal was accepted: %v", err)
	}
	if info, _ := os.Stat(outside); info.Size() != 0 {
		t.Fatal("the file outside the folder was written")
	}
}

// A state file switched to a write-ahead log is not one this build wrote.
// Reading it would make a log and a shared-memory file, so it is refused
// before it is opened, and status still writes nothing.
func TestStateInWALModeIsDamage(t *testing.T) {
	b := newBench(t)
	b.add("https://example.com/a")
	path := filepath.Join(b.web(), StateFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[18], data[19] = 2, 2
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(b.web(), lockName))
	before := tree(t, b.root)
	if _, err := ReadStatus(ctx, b.opts); !IsDamaged(err) {
		t.Fatalf("status of a state with a write-ahead log: %v", err)
	}
	dry := b.opts
	dry.DryRun = true
	if res, err := Sync(ctx, dry); err != nil || !res.Nothing {
		t.Fatalf("%+v %v", res, err)
	}
	if after := tree(t, b.root); after != before {
		t.Fatalf("reading the state wrote something:\n%s\n---\n%s", before, after)
	}
	res := b.sync()
	if !res.Rebuilt || !has(res.Problems, "moved to .idxr-web.db.damaged-") {
		t.Fatalf("%+v", res)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			t.Errorf("%s was made", StateFile+suffix)
		}
	}
}

// A damaged state loses the seed list, and the run says so.
func TestDamagedStateReportsTheLostList(t *testing.T) {
	b := newBench(t)
	b.add("https://example.com/a")
	if err := os.WriteFile(filepath.Join(b.web(), StateFile), []byte("no longer a database, only some text in its place"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := b.sync()
	if !res.Rebuilt || !has(res.Problems, "moved to .idxr-web.db.damaged-") || !has(res.Problems, "add them again with idxr web add") {
		t.Fatalf("the report: %+v", res)
	}
	if res.Seeds != 0 {
		t.Fatal("the new state has seeds")
	}
	// An add after the damage says the same.
	if err := os.WriteFile(filepath.Join(b.web(), StateFile), []byte("damaged again, and again not a database file at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	ch, err := Add(ctx, b.opts, "https://example.com/b")
	if err != nil || !has(ch.Problems, "add them again") || len(ch.Seeds) != 1 {
		t.Fatalf("%+v %v", ch, err)
	}
}

// --- 1.2 the lock ---

func TestSecondWriterIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory lock")
	}
	b := newBench(t)
	b.add("https://example.com/a")
	unlock, err := tryLock(filepath.Join(b.web(), lockName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Add(ctx, b.opts, "https://example.com/b"); !errors.Is(err, ErrBusy) {
		t.Fatalf("add while another writes: %v", err)
	}
	if _, err := Remove(ctx, b.opts, "https://example.com/a"); !errors.Is(err, ErrBusy) {
		t.Fatalf("remove while another writes: %v", err)
	}
	if _, err := Sync(ctx, b.opts); !errors.Is(err, ErrBusy) {
		t.Fatalf("sync while another writes: %v", err)
	}
	// Status and a dry run take no lock, so they are not refused.
	if st, err := ReadStatus(ctx, b.opts); err != nil || len(st.Seeds) != 1 {
		t.Fatalf("status while another writes: %+v %v", st, err)
	}
	dry := b.opts
	dry.DryRun = true
	if _, err := Sync(ctx, dry); err != nil {
		t.Fatalf("a dry run while another writes: %v", err)
	}
	unlock()
	if _, err := Add(ctx, b.opts, "https://example.com/b"); err != nil {
		t.Fatalf("add after the lock was released: %v", err)
	}
}

// --- 1.3 the records ---

func TestRecordsRoundTrip(t *testing.T) {
	st, _ := newState(t)
	t0 := time.Unix(100, 0)
	for i, u := range []string{"https://b.example/", "https://a.example/", "https://c.example/"} {
		added, err := st.addSeed(ctx, u, t0.Add(time.Duration(i)*time.Second))
		if err != nil || !added {
			t.Fatal(added, err)
		}
	}
	if added, err := st.addSeed(ctx, "https://a.example/", t0.Add(time.Hour)); err != nil || added {
		t.Fatalf("a duplicate was added: %v %v", added, err)
	}
	seeds, err := st.seeds(ctx)
	if err != nil || len(seeds) != 3 || seeds[0].URL != "https://b.example/" || seeds[1].URL != "https://a.example/" || seeds[2].URL != "https://c.example/" {
		t.Fatalf("seeds are not in add order: %+v %v", seeds, err)
	}
	if seeds[0].Page != "" || seeds[0].AttemptedNS != 0 {
		t.Fatalf("a new seed: %+v", seeds[0])
	}

	page := pageRow{URL: "https://b.example/final", File: "pricing-0a1b2c3d.md", Title: "Pricing", BodyHash: "h",
		ETag: `"e1"`, LastModified: "Thu, 10 Dec 2026 09:00:00 GMT", FetchedNS: 7, Size: 42, MTimeNS: 99, Status: 200}
	if err := st.putPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	second := pageRow{URL: "https://a.example/x", File: "x-11111111.md", Title: "X", BodyHash: "h2", FetchedNS: 8}
	if err := st.putPage(ctx, second); err != nil {
		t.Fatal(err)
	}
	// An update keeps the page's place in the order.
	page.Title, page.Error, page.Status = "Prices", "the site answered 503", 503
	if err := st.putPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	pages, err := st.pages(ctx)
	if err != nil || len(pages) != 2 || pages[0] != page || pages[1] != second {
		t.Fatalf("pages: %+v %v", pages, err)
	}

	// Two seeds that end at one final URL share the page.
	for _, u := range []string{"https://b.example/", "https://a.example/"} {
		if err := st.putSeed(ctx, seedRow{URL: u, Page: page.URL, Status: 200, AttemptedNS: 5}); err != nil {
			t.Fatal(err)
		}
	}
	seeds, _ = st.seeds(ctx)
	if seeds[0].Page != page.URL || seeds[1].Page != page.URL || seeds[2].Page != "" {
		t.Fatalf("%+v", seeds)
	}
	if n, _ := st.countPages(ctx); n != 2 {
		t.Fatalf("%d pages for two seeds on one final URL and one other", n)
	}

	// A link row exists before its page does.
	link := linkRow{Seed: "https://c.example/", URL: "https://c.example/later"}
	if err := st.putLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	links, _ := st.links(ctx)
	if len(links) != 1 || links[0] != link || links[0].FinalURL != "" {
		t.Fatalf("%+v", links)
	}

	// The pages a removal would take: the ones no seed and no link keeps.
	unkept, err := st.unkept(ctx)
	if err != nil || len(unkept) != 1 || unkept[0] != second.URL {
		t.Fatalf("unkept: %v %v", unkept, err)
	}
	link.FinalURL, link.Status = second.URL, 200
	if err := st.putLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	if unkept, _ := st.unkept(ctx); len(unkept) != 0 {
		t.Fatalf("a linked page is not kept: %v", unkept)
	}
	// Removing the seed removes its link, and the page is no longer kept.
	if _, err := st.removeSeed(ctx, "https://c.example/"); err != nil {
		t.Fatal(err)
	}
	if unkept, _ := st.unkept(ctx); len(unkept) != 1 || unkept[0] != second.URL {
		t.Fatalf("after the seed was removed: %v", unkept)
	}

	// Forgetting a page clears the pointers to it.
	if err := st.deletePage(ctx, page.URL); err != nil {
		t.Fatal(err)
	}
	seeds, _ = st.seeds(ctx)
	if seeds[0].Page != "" || seeds[1].Page != "" {
		t.Fatalf("%+v", seeds)
	}
}

func TestReplaceLinksIsOneTransaction(t *testing.T) {
	st, _ := newState(t)
	seed := "https://a.example/"
	if _, err := st.addSeed(ctx, seed, time.Now()); err != nil {
		t.Fatal(err)
	}
	old := []linkRow{{Seed: seed, URL: "https://a.example/1"}, {Seed: seed, URL: "https://a.example/2"}}
	if err := st.replaceLinks(ctx, seedRow{URL: seed, Status: 200}, old); err != nil {
		t.Fatal(err)
	}
	// A replacement that fails part way leaves the rows as they were.
	bad := []linkRow{{Seed: seed, URL: "https://a.example/3"}, {Seed: seed, URL: "https://a.example/3"}}
	if err := st.replaceLinks(ctx, seedRow{URL: seed, Status: 200}, bad); err == nil {
		t.Fatal("a duplicate link row was written")
	}
	links, _ := st.links(ctx)
	if len(links) != 2 || links[0].URL != "https://a.example/1" {
		t.Fatalf("a failed replacement changed the rows: %+v", links)
	}
}
