package index

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
)

// useMigrations makes this build write schema version and use steps, for one
// test.
func useMigrations(t *testing.T, version int, steps ...Step) {
	t.Helper()
	t.Cleanup(SetMigrationsForTest(version, steps))
}

func sqlStep(to int, statement string) Step {
	return Step{To: to, Apply: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, statement)
		return err
	}}
}

// embeddedIndex indexes the fixture folder with a fake embedder and closes
// the index. It returns the index file.
func embeddedIndex(t *testing.T) string {
	t.Helper()
	rootPath, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(t.TempDir(), rootPath)
	ix := indexerAt(t, rootPath, file)
	ix.Embedder = &llmtest.Embedder{}
	if sum := mustRun(t, ix); sum.Embedded == 0 || sum.EmbedError != "" {
		t.Fatalf("the fixture index has no vectors: %+v", sum)
	}
	if err := ix.Store.SetMeta(MetaConfirmedEgress, "confirmed-here"); err != nil {
		t.Fatal(err)
	}
	makeVersion1(t, ix.Store)
	if err := ix.Store.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

// makeVersion1 turns an index this build wrote into the index a version 1
// build wrote: the same files, chunks, and vectors, without the tables of the
// approximate vector index and the index that counts the vectors, and without
// the sections. The tests of the migration engine start there and pretend
// their own later versions.
func makeVersion1(t *testing.T, s *Store) {
	t.Helper()
	dropSections(t, s)
	for _, q := range []string{
		`DROP TABLE vector_map`,
		`DROP TABLE vector_lists`,
		`DROP INDEX vectors_dims`,
		`DELETE FROM meta WHERE key LIKE 'vector_index_%'`,
		`DELETE FROM meta WHERE key = 'search_tokenizer'`,
		`UPDATE meta SET value = '1' WHERE key = 'schema_version'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// dropFingerprints removes what schema version 6 added, leaving the index as
// a version 5 build wrote it: the file sketches.
func dropFingerprints(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.Exec(`DROP TABLE file_fingerprints`); err != nil {
		t.Fatal(err)
	}
}

// makeVersion5 turns an index this build wrote into the one a version 5 build
// wrote: the same files, passages, sections, vectors, and OCR state, without
// the file sketches.
func makeVersion5(t *testing.T, s *Store) {
	t.Helper()
	dropFingerprints(t, s)
	if _, err := s.db.Exec(`UPDATE meta SET value = '5' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
}

// dropOCR removes what schema versions 5 and 6 added, leaving the index as a
// version 4 build wrote it: the file sketches, the OCR page cache, and the
// files' OCR state.
func dropOCR(t *testing.T, s *Store) {
	t.Helper()
	dropFingerprints(t, s)
	for _, q := range []string{
		`DROP TABLE ocr_pages`,
		`ALTER TABLE files DROP COLUMN ocr`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// makeVersion4 turns an index this build wrote into the one a version 4 build
// wrote: the same files, passages, sections, and vectors, without the OCR
// page cache and state.
func makeVersion4(t *testing.T, s *Store) {
	t.Helper()
	dropOCR(t, s)
	if _, err := s.db.Exec(`UPDATE meta SET value = '4' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
}

// dropSections removes what schema versions 4 to 6 added, leaving the
// passages as a version 3 build wrote them. The order matters: the index and
// the column go before the table, because dropping the table first would
// remove every passage through the cascade.
func dropSections(t *testing.T, s *Store) {
	t.Helper()
	dropOCR(t, s)
	for _, q := range []string{
		`DROP INDEX chunks_section`,
		`ALTER TABLE chunks DROP COLUMN section_id`,
		`DROP TABLE chunk_sections`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// makeVersion3 turns an index this build wrote into the one a version 3 build
// wrote: the same files, passages, and vectors, without the sections.
func makeVersion3(t *testing.T, s *Store) {
	t.Helper()
	dropSections(t, s)
	if _, err := s.db.Exec(`UPDATE meta SET value = '3' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
}

// keywordPaths asks the full-text table alone. The tests of the migration
// engine pretend their own versions on an index of version 1, which has no
// sections, so they cannot use the query a hit is read with.
func keywordPaths(t *testing.T, s *Store, match string) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT c.path FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid
		WHERE chunks_fts MATCH ? ORDER BY c.id`, match)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

type rowCounts struct{ Files, Chunks, Vectors, FTS int }

func countRows(t *testing.T, s *Store) rowCounts {
	t.Helper()
	var c rowCounts
	err := s.db.QueryRow(`SELECT (SELECT count(*) FROM files), (SELECT count(*) FROM chunks),
		(SELECT count(*) FROM vectors), (SELECT count(*) FROM chunks_fts)`).Scan(&c.Files, &c.Chunks, &c.Vectors, &c.FTS)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// countsOf opens the index whatever its version, counts, and closes.
func countsOf(t *testing.T, file string) (rowCounts, string) {
	t.Helper()
	s, found, err := openAny(file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	return countRows(t, s), found
}

func hasTable(t *testing.T, s *Store, name string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// setVersion rewrites the recorded schema version of a closed index.
func setVersion(t *testing.T, file, version string) {
	t.Helper()
	s, _, err := openAny(file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetMeta(MetaSchemaVersion, version); err != nil {
		t.Fatal(err)
	}
}

// Task 1.1: the plan for each kind of recorded version.
func TestPlanUpgrade(t *testing.T) {
	noop := func(context.Context, *sql.Tx) error { return nil }
	chain := []Step{{To: 2, Apply: noop}, {To: 3, Apply: noop}, {To: 4, Apply: noop}}
	gap := []Step{{To: 2, Apply: noop}, {To: 4, Apply: noop}}
	destructive := []Step{{To: 2, Apply: noop}, {To: 3, Destructive: true}, {To: 4, Apply: noop}}

	cases := []struct {
		name        string
		steps       []Step
		from        string
		wantFrom    int
		wantSteps   []int
		destructive bool
		reason      string
		newer       bool
	}{
		{name: "the same version", steps: chain, from: "4", wantFrom: 4},
		{name: "a complete chain", steps: chain, from: "1", wantFrom: 1, wantSteps: []int{2, 3, 4}},
		{name: "part of a chain", steps: chain, from: "3", wantFrom: 3, wantSteps: []int{4}},
		{name: "a gap", steps: gap, from: "1", wantFrom: 1, destructive: true, reason: "no upgrade from schema version 2 to 3"},
		{name: "past the gap", steps: gap, from: "3", wantFrom: 3, wantSteps: []int{4}},
		{name: "a destructive step", steps: destructive, from: "1", wantFrom: 1, destructive: true, reason: "schema version 3 cannot keep"},
		{name: "past the destructive step", steps: destructive, from: "3", wantFrom: 3, wantSteps: []int{4}},
		{name: "version zero has no path", steps: chain, from: "0", wantFrom: 0, destructive: true, reason: "no upgrade from schema version 0 to 1"},
		{name: "a newer version", steps: chain, from: "5", wantFrom: 5, newer: true},
		{name: "a far newer version", steps: chain, from: "999", wantFrom: 999, newer: true},
		{name: "digits past any number", steps: chain, from: strings.Repeat("9", 40), wantFrom: -1, newer: true},
		{name: "no version", steps: chain, from: "", wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "not a database", steps: chain, from: unreadableVersion, wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "a negative version", steps: chain, from: "-1", wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "a signed version", steps: chain, from: "+2", wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "a leading zero", steps: chain, from: "04", wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "a padded version", steps: chain, from: " 4", wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "a fraction", steps: chain, from: "4.0", wantFrom: -1, destructive: true, reason: "no schema version"},
		{name: "text a terminal acts on", steps: chain, from: "\x1b[2J5", wantFrom: -1, destructive: true, reason: "no schema version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			useMigrations(t, 4, c.steps...)
			plan, err := PlanUpgrade(c.from)
			var newer *NewerSchemaError
			if errors.As(err, &newer) != c.newer || (err != nil && !c.newer) {
				t.Fatalf("err = %v, want newer %v", err, c.newer)
			}
			if c.newer {
				if newer.Found != c.from || newer.Build != 4 {
					t.Fatalf("newer = %+v", newer)
				}
				return
			}
			var got []int
			for _, s := range plan.Steps {
				got = append(got, s.To)
			}
			if plan.From != c.wantFrom || plan.To != 4 || !reflect.DeepEqual(got, c.wantSteps) || plan.Destructive != c.destructive {
				t.Fatalf("plan = %+v, steps %v", plan, got)
			}
			if !strings.Contains(plan.Reason, c.reason) || (plan.Reason != "") != c.destructive {
				t.Fatalf("reason = %q, want %q", plan.Reason, c.reason)
			}
			if plan.Current() != (!c.destructive && len(c.wantSteps) == 0) {
				t.Fatalf("Current() = %v for %+v", plan.Current(), plan)
			}
			// The reason is shown to a person: it never carries what the
			// index recorded.
			if c.destructive && c.from != "" && len(c.from) > 1 && strings.Contains(plan.Reason, c.from) {
				t.Fatalf("the reason quotes the index: %q", plan.Reason)
			}
		})
	}
}

// The registry this build ships is sound: the current version is current,
// version 1 has a path that keeps the index, version 0 has none, and a newer
// one is refused.
func TestShippedMigrations(t *testing.T) {
	if err := checkMigrations(migrations, targetVersion); err != nil {
		t.Fatal(err)
	}
	if currentVersion() != SchemaVersion {
		t.Fatalf("current version %q, SchemaVersion %q", currentVersion(), SchemaVersion)
	}
	if plan, err := PlanUpgrade(SchemaVersion); err != nil || !plan.Current() {
		t.Fatalf("the current version: %+v %v", plan, err)
	}
	if plan, err := PlanUpgrade("0"); err != nil || !plan.Destructive || plan.Reason == "" {
		t.Fatalf("version 0: %+v %v", plan, err)
	}
	for from, want := range map[string][]int{"1": {2, 3, 4, 5, 6}, "2": {3, 4, 5, 6}, "3": {4, 5, 6}, "4": {5, 6}, "5": {6}} {
		plan, err := PlanUpgrade(from)
		var got []int
		for _, s := range plan.Steps {
			got = append(got, s.To)
		}
		if err != nil || plan.Destructive || !reflect.DeepEqual(got, want) {
			t.Fatalf("version %s: %+v %v", from, plan, err)
		}
	}
	if SchemaVersion != "6" {
		t.Fatalf("SchemaVersion %q", SchemaVersion)
	}
	var newer *NewerSchemaError
	if _, err := PlanUpgrade("7"); !errors.As(err, &newer) {
		t.Fatalf("version 7: %v", err)
	}

	noop := func(context.Context, *sql.Tx) error { return nil }
	for name, steps := range map[string][]Step{
		"out of order":    {{To: 3, Apply: noop}, {To: 2, Apply: noop}},
		"repeated":        {{To: 2, Apply: noop}, {To: 2, Apply: noop}},
		"to version one":  {{To: 1, Apply: noop}},
		"past the target": {{To: 4, Apply: noop}},
		"does nothing":    {{To: 2}},
	} {
		if err := checkMigrations(steps, 3); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := checkMigrations([]Step{{To: 2, Apply: noop}, {To: 3, Destructive: true}}, 3); err != nil {
		t.Errorf("a sound registry: %v", err)
	}
}

// Task 1.2: an older index is carried forward in place. The files, chunks,
// and vectors are the ones it had, and so is everything else recorded in it.
func TestUpgradeKeepsTheIndex(t *testing.T) {
	file := embeddedIndex(t)
	before, version := countsOf(t, file)
	if version != "1" || before.Chunks == 0 || before.Vectors != before.Chunks || before.FTS != before.Chunks {
		t.Fatalf("fixture: %+v at version %s", before, version)
	}

	useMigrations(t, 3,
		sqlStep(2, `CREATE TABLE sections(id INTEGER PRIMARY KEY, chunk_id INTEGER NOT NULL REFERENCES chunks(id) ON DELETE CASCADE, title TEXT NOT NULL)`),
		sqlStep(3, `ALTER TABLE files ADD COLUMN language TEXT NOT NULL DEFAULT ''`),
	)
	// A run that may not write refuses it and leaves it alone.
	sum := fileSum(t, file)
	var schema *SchemaError
	if _, err := Open(file); !errors.As(err, &schema) || schema.Found != "1" {
		t.Fatalf("Open upgraded or accepted an older index: %v", err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("Open changed an older index")
	}

	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("upgrade: rebuilt %q, %v", rebuilt, err)
	}
	defer s.Close()
	if v, _ := s.Meta(MetaSchemaVersion); v != "3" {
		t.Fatalf("version after the upgrade: %q", v)
	}
	if after := countRows(t, s); after != before {
		t.Fatalf("rows changed: before %+v after %+v", before, after)
	}
	if !hasTable(t, s, "sections") {
		t.Fatal("the first step did not run")
	}
	if _, err := s.db.Exec(`UPDATE files SET language = 'en'`); err != nil {
		t.Fatalf("the second step did not run: %v", err)
	}
	if err := s.integrity(); err != nil {
		t.Fatalf("the full-text index is out of step: %v", err)
	}
	if got := keywordPaths(t, s, `"rollback"`); len(got) == 0 {
		t.Fatal("the full-text index does not answer after the upgrade")
	}
	// The confirmation of what may leave the machine is kept: the index was
	// not discarded, so nothing has to be confirmed again.
	if v, _ := s.Meta(MetaConfirmedEgress); v != "confirmed-here" {
		t.Fatalf("the egress confirmation was lost: %q", v)
	}
	if set, err := s.Vectors(context.Background()); err != nil || set.Len() != before.Vectors {
		t.Fatalf("vectors after the upgrade: %v", err)
	}
	s.Close()

	// The upgraded index is a current one: the next open changes nothing.
	sum = fileSum(t, file)
	s2, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("second open: %q %v", rebuilt, err)
	}
	s2.Close()
	if fileSum(t, file) != sum {
		t.Fatal("opening the upgraded index changed it")
	}
}

// Task 1.2: a step that fails leaves the version and the rows, including
// what the steps before it did, and the index is still usable.
func TestFailedStepLeavesTheIndex(t *testing.T) {
	boom := errors.New("injected failure")
	orphan := func(ctx context.Context, tx *sql.Tx) error {
		// Rows that refer to nothing, slipped past the deferred check.
		if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO vectors(chunk_id, dims, scale, blob) VALUES (987654321, 1, 1.0, x'00')`)
		return err
	}
	cases := []struct {
		name string
		last Step
		want string
		to   int
	}{
		{"an error", Step{To: 3, Apply: func(context.Context, *sql.Tx) error { return boom }}, "injected failure", 3},
		{"a panic", Step{To: 3, Apply: func(context.Context, *sql.Tx) error { panic("step blew up") }}, "step blew up", 3},
		{"a statement that fails", sqlStep(3, `ALTER TABLE nowhere ADD COLUMN x`), "nowhere", 3},
		{"a step that does nothing", Step{To: 3}, "does nothing", 3},
		{"rows left without their parents", Step{To: 3, Apply: orphan}, "missing rows", 3},
		{"a step that deletes the version", sqlStep(3, `DELETE FROM meta WHERE key = 'schema_version'`), "changed during the upgrade", 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := embeddedIndex(t)
			before, _ := countsOf(t, file)
			restore := SetMigrationsForTest(3, []Step{
				sqlStep(2, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`),
				// The first step also removes rows, to show they come back.
				c.last,
			})
			defer restore()
			migrations[0] = Step{To: 2, Apply: func(ctx context.Context, tx *sql.Tx) error {
				if _, err := tx.ExecContext(ctx, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, `DELETE FROM vectors`)
				return err
			}}

			s, rebuilt, err := OpenUpgrade(context.Background(), file)
			var failed *UpgradeError
			if !errors.As(err, &failed) || s != nil || rebuilt != "" {
				t.Fatalf("got store %v, rebuilt %q, err %v", s, rebuilt, err)
			}
			if failed.From != 1 || failed.To != c.to || failed.Path != file || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v (%+v)", err, failed)
			}
			if !strings.Contains(err.Error(), "schema version 1") || !strings.Contains(err.Error(), "left as it was") {
				t.Fatalf("the error does not name the version: %v", err)
			}
			if c.name == "an error" && !errors.Is(err, boom) {
				t.Fatal("the cause is not wrapped")
			}
			after, version := countsOf(t, file)
			if version != "1" || after != before {
				t.Fatalf("version %q, rows before %+v after %+v", version, before, after)
			}

			// Not rebuilt, and usable by the build that wrote it.
			restore()
			defer SetMigrationsForTest(1, nil)()
			st, err := Open(file)
			if err != nil {
				t.Fatalf("the index is not usable after the failed step: %v", err)
			}
			defer st.Close()
			if hasTable(t, st, "sections") {
				t.Fatal("the step before the failed one was kept")
			}
			if err := st.integrity(); err != nil {
				t.Fatal(err)
			}
			if got := keywordPaths(t, st, `"rollback"`); len(got) == 0 {
				t.Fatal("the index does not answer after the failed step")
			}
		})
	}
}

// Task 1.2: an upgrade that is interrupted while a step runs changes nothing.
func TestUpgradeInterruptedInAStep(t *testing.T) {
	file := embeddedIndex(t)
	before, _ := countsOf(t, file)
	ctx, cancel := context.WithCancel(context.Background())
	useMigrations(t, 3,
		sqlStep(2, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`),
		Step{To: 3, Apply: func(ctx context.Context, tx *sql.Tx) error {
			cancel()
			_, err := tx.ExecContext(ctx, `CREATE TABLE more(id INTEGER PRIMARY KEY)`)
			return err
		}},
	)
	_, _, err := OpenUpgrade(ctx, file)
	var failed *UpgradeError
	if !errors.As(err, &failed) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if after, version := countsOf(t, file); version != "1" || after != before {
		t.Fatalf("version %q, rows %+v", version, after)
	}
}

// Task 1.2: an index written by a newer build is refused, by every open, and
// is not touched. It is refused at once, without waiting for a writer.
func TestNewerIndexIsRefused(t *testing.T) {
	for _, version := range []string{"7", "999", strings.Repeat("7", 64)} {
		file := embeddedIndex(t)
		setVersion(t, file, version)
		sum := fileSum(t, file)

		unlock, err := lockWrite(context.Background(), file)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s, rebuilt, err := OpenUpgrade(ctx, file)
		cancel()
		unlock()
		var newer *NewerSchemaError
		if !errors.As(err, &newer) || s != nil || rebuilt != "" {
			t.Fatalf("version %s: store %v, rebuilt %q, err %v", version, s, rebuilt, err)
		}
		if newer.Path != file || newer.Found != version || newer.Build != 6 {
			t.Fatalf("newer = %+v", newer)
		}
		msg := err.Error()
		if !strings.Contains(msg, "newer build") || !strings.Contains(msg, shortVersion(version)) ||
			!strings.Contains(msg, "this build uses 6") || len(msg) > len(file)+300 {
			t.Fatalf("message: %s", msg)
		}

		var schema *SchemaError
		if _, err := Open(file); !errors.As(err, &schema) || schema.Found != version {
			t.Fatalf("Open: %v", err)
		}
		if _, err := OpenReadOnly(file); !errors.As(err, &newer) || newer.Path != file {
			t.Fatalf("OpenReadOnly: %v", err)
		}
		if fileSum(t, file) != sum {
			t.Fatalf("version %s: the newer index was changed", version)
		}
		if c, v := countsOf(t, file); v != version || c.Chunks == 0 {
			t.Fatalf("the newer index lost its rows: %+v %q", c, v)
		}
	}
}

// Task 1.2: an upgrade waits for a run that is writing the index, can be
// interrupted while it waits, and is applied once when several runs start
// together.
func TestUpgradeWaitsForAWriter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	file := embeddedIndex(t)
	before, _ := countsOf(t, file)
	var applied atomic.Int32
	useMigrations(t, 2, Step{To: 2, Apply: func(ctx context.Context, tx *sql.Tx) error {
		applied.Add(1)
		_, err := tx.ExecContext(ctx, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`)
		return err
	}})

	unlock, err := lockWrite(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		store   *Store
		rebuilt string
		err     error
	}
	const openers = 6
	done := make(chan result, openers)
	for i := 0; i < openers; i++ {
		go func() {
			st, rebuilt, err := OpenUpgrade(context.Background(), file)
			done <- result{st, rebuilt, err}
		}()
	}
	select {
	case r := <-done:
		t.Fatalf("the upgrade did not wait for the writer: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	if applied.Load() != 0 {
		t.Fatal("a step ran under a writer")
	}

	// Interrupted while waiting: nothing was changed.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := OpenUpgrade(ctx, file); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an interrupted wait: %v", err)
	}
	if after, version := countsOf(t, file); version != "1" || after != before {
		t.Fatalf("changed while a writer held it: %q %+v", version, after)
	}

	unlock()
	for i := 0; i < openers; i++ {
		select {
		case r := <-done:
			if r.err != nil || r.rebuilt != "" || r.store == nil {
				t.Fatalf("upgrade: %+v", r)
			}
			if v, _ := r.store.Meta(MetaSchemaVersion); v != "2" {
				t.Fatalf("version %q", v)
			}
			r.store.Close()
		case <-time.After(20 * time.Second):
			t.Fatal("the upgrade never ran")
		}
	}
	if n := applied.Load(); n != 1 {
		t.Fatalf("the step ran %d times", n)
	}
	if after, _ := countsOf(t, file); after != before {
		t.Fatalf("rows changed: %+v", after)
	}
}

// Task 1.2: a destructive step, a missing step, and a file that records no
// version discard the index, and the reason comes back.
func TestDestructivePlanRebuilds(t *testing.T) {
	cases := []struct {
		name    string
		version string
		target  int
		steps   []Step
		reason  string
	}{
		{"a destructive step", "1", 2, []Step{{To: 2, Destructive: true}}, "schema version 2 cannot keep the stored passages"},
		{"a missing step", "1", 3, []Step{sqlStep(3, `CREATE TABLE x(id INTEGER)`)}, "no upgrade from schema version 1 to 2"},
		{"no step at all", "0", 1, nil, "no upgrade from schema version 0 to 1"},
		{"no usable version", "one", 1, nil, "no schema version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := embeddedIndex(t)
			setVersion(t, file, c.version)
			useMigrations(t, c.target, c.steps...)
			s, rebuilt, err := OpenUpgrade(context.Background(), file)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if !strings.Contains(rebuilt, c.reason) {
				t.Fatalf("reason %q, want %q", rebuilt, c.reason)
			}
			if got := countRows(t, s); got != (rowCounts{}) {
				t.Fatalf("the rebuilt index is not empty: %+v", got)
			}
			if v, _ := s.Meta(MetaSchemaVersion); v != currentVersion() {
				t.Fatalf("version %q", v)
			}
			// A rebuilt index has no confirmation: what leaves the machine
			// must be confirmed again before anything is sent.
			if v, _ := s.Meta(MetaConfirmedEgress); v != "" {
				t.Fatalf("the egress confirmation survived a rebuild: %q", v)
			}
			if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("the rebuilt index: %v %v", info, err)
			}
			// The reason is kept in the new index until a run reports it:
			// through a run that never indexed, and through a cancelled one.
			if v, _ := s.Meta(MetaRebuildReason); v != rebuilt {
				t.Fatalf("recorded reason %q, returned %q", v, rebuilt)
			}
			s.Close()
			dir := t.TempDir()
			write(t, dir, "a.md", note(1))
			rootPath, err := ResolveRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			ix := indexerAt(t, rootPath, file)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if sum, err := ix.Run(ctx); err == nil || sum.Rebuilt != rebuilt {
				t.Fatalf("a cancelled run: %+v %v", sum, err)
			}
			if sum := mustRun(t, ix); sum.Rebuilt != rebuilt || !sum.Maintained {
				t.Fatalf("the run after the rebuild: %+v", sum)
			}
			if sum := mustRun(t, ix); sum.Rebuilt != "" {
				t.Fatalf("the rebuild was reported twice: %+v", sum)
			}
		})
	}

	// A file that is not a database is replaced, with a reason.
	junk := filepath.Join(t.TempDir(), "index.sqlite")
	if err := os.WriteFile(junk, []byte("this is not a database, it is someone's file"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, rebuilt, err := OpenUpgrade(context.Background(), junk)
	if err != nil || !strings.Contains(rebuilt, "no schema version") {
		t.Fatalf("junk: %q %v", rebuilt, err)
	}
	s.Close()
}

// An index that could not be read is not taken for an outdated one: only a
// file that is not a database, or one that records another version, is ever
// replaced.
func TestUnreadableIndexIsNotReplaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("file permissions do not stop this user")
	}
	file := embeddedIndex(t)
	sum := fileSum(t, file)
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(file, 0o600)
	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	var schema *SchemaError
	if err == nil || errors.As(err, &schema) || s != nil || rebuilt != "" {
		t.Fatalf("store %v, rebuilt %q, err %v", s, rebuilt, err)
	}
	if _, err := Open(file); err == nil || errors.As(err, &schema) {
		t.Fatalf("Open: %v", err)
	}
	os.Chmod(file, 0o600)
	if fileSum(t, file) != sum {
		t.Fatal("an index that could not be read was replaced")
	}
}

// Task 1.3: a read-only open of an older index returns the plan and writes
// nothing: not the file, and nothing next to it.
func TestOpenReadOnlyReturnsThePlan(t *testing.T) {
	file := embeddedIndex(t)
	sum, before := fileSum(t, file), snapshot(t, filepath.Dir(file))
	unchanged := func(what string) {
		t.Helper()
		if fileSum(t, file) != sum || !reflect.DeepEqual(snapshot(t, filepath.Dir(file)), before) {
			t.Fatalf("%s: the read-only open wrote something", what)
		}
	}
	ran := false
	step := Step{To: 2, Apply: func(context.Context, *sql.Tx) error { ran = true; return nil }}

	t.Run("upgrade", func(t *testing.T) {
		useMigrations(t, 2, step)
		var schema *SchemaError
		if _, err := OpenReadOnly(file); !errors.As(err, &schema) || schema.Found != "1" {
			t.Fatalf("err = %v", err)
		}
		p := schema.Plan
		if p == nil || p.Destructive || len(p.Steps) != 1 || p.From != 1 || p.To != 2 || p.Reason != "" {
			t.Fatalf("plan = %+v", p)
		}
		if ran {
			t.Fatal("a read-only open ran a step")
		}
		unchanged("upgrade")
	})
	t.Run("rebuild", func(t *testing.T) {
		useMigrations(t, 2, Step{To: 2, Destructive: true})
		var schema *SchemaError
		if _, err := OpenReadOnly(file); !errors.As(err, &schema) {
			t.Fatalf("err = %v", err)
		}
		if p := schema.Plan; p == nil || !p.Destructive || p.Reason == "" || len(p.Steps) != 0 {
			t.Fatalf("plan = %+v", p)
		}
		unchanged("rebuild")
	})
	t.Run("current", func(t *testing.T) {
		useMigrations(t, 1) // the build that wrote the fixture
		s, err := OpenReadOnly(file)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		unchanged("current")
	})
}

// journalMode sets or reads the journal mode of a closed index, without the
// write-ahead-log default this package opens with.
func journalMode(t *testing.T, file, set string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query := `PRAGMA journal_mode`
	if set != "" {
		query += ` = ` + set
	}
	var mode string
	if err := db.QueryRow(query).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}

// An index of another version is read before anything is written to it. A
// newer one that is not in write-ahead-log mode is refused without being
// switched to it; an older one is switched once it has been upgraded.
func TestJournalModeIsNotChangedBeforeTheVersionIsKnown(t *testing.T) {
	file := embeddedIndex(t)
	setVersion(t, file, "7")
	if mode := journalMode(t, file, "DELETE"); mode != "delete" {
		t.Fatalf("fixture journal mode %q", mode)
	}
	sum, before := fileSum(t, file), snapshot(t, filepath.Dir(file))
	var newer *NewerSchemaError
	if _, _, err := OpenUpgrade(context.Background(), file); !errors.As(err, &newer) {
		t.Fatalf("OpenUpgrade: %v", err)
	}
	var schema *SchemaError
	if _, err := Open(file); !errors.As(err, &schema) {
		t.Fatalf("Open: %v", err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("a newer index was written to before it was refused")
	}
	after := snapshot(t, filepath.Dir(file))
	for _, name := range []string{"index.sqlite", "index.sqlite-wal", "index.sqlite-shm"} {
		if !reflect.DeepEqual(after[name], before[name]) {
			t.Fatalf("%s changed: %+v, was %+v", name, after[name], before[name])
		}
	}
	if mode := journalMode(t, file, ""); mode != "delete" {
		t.Fatalf("the newer index is now in %s mode", mode)
	}

	// The same index as an older one: upgraded, and then in the usual mode.
	setVersion(t, file, "1")
	journalMode(t, file, "DELETE")
	useMigrations(t, 2, sqlStep(2, `CREATE TABLE sections(id INTEGER PRIMARY KEY)`))
	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("upgrade: %q %v", rebuilt, err)
	}
	s.Close()
	if mode := journalMode(t, file, ""); mode != "wal" {
		t.Fatalf("the upgraded index is in %s mode", mode)
	}
}

// A rebuild whose embedding failed still owes the embedding. The reason is
// kept until a run has embedded, so the run that sends every passage says
// that it does so because the index was rebuilt.
func TestRebuildReasonOutlivesAFailedEmbedding(t *testing.T) {
	file := embeddedIndex(t)
	setVersion(t, file, "0")
	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt == "" {
		t.Fatalf("rebuild: %q %v", rebuilt, err)
	}
	s.Close()

	rootPath, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	ix := indexerAt(t, rootPath, file)
	ix.Embedder = &llmtest.Embedder{FailAfter: -1}
	sum := mustRun(t, ix)
	if sum.Rebuilt != rebuilt || sum.EmbedError == "" || sum.Embedded != 0 {
		t.Fatalf("the run whose backend failed: %+v", sum)
	}
	if v, _ := ix.Store.Meta(MetaRebuildReason); v != rebuilt {
		t.Fatalf("the reason was dropped with the embedding still owed: %q", v)
	}

	ix.Embedder = &llmtest.Embedder{}
	sum = mustRun(t, ix)
	if sum.Rebuilt != rebuilt || sum.Embedded != sum.Chunks || sum.Embedded == 0 || sum.Indexed != 0 {
		t.Fatalf("the run that embedded: %+v", sum)
	}
	if sum = mustRun(t, ix); sum.Rebuilt != "" || sum.Embedded != 0 {
		t.Fatalf("the run after it: %+v", sum)
	}
}
