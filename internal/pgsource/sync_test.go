package pgsource_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"idxr/internal/pgsource"
	"idxr/internal/pgsource/pgsourcetest"
)

const connection = "db.example.com:5432/app"

// bench is a workspace folder and a fake database for one test.
type bench struct {
	t      *testing.T
	root   string
	cat    *pgsourcetest.Catalog
	opts   pgsource.Options
	folder string
}

func newBench(t *testing.T) *bench {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, root: root, cat: &pgsourcetest.Catalog{}, folder: filepath.Join(root, pgsource.Folder)}
	b.opts = pgsource.Options{Parent: root, Name: pgsource.Folder, Database: "app", Connection: connection, Catalog: b.cat}
	b.cat.Snapshot = shop()
	return b
}

// shop is a small schema with one object of every kind.
func shop() pgsource.Snapshot {
	return pgsource.Snapshot{
		Relations: []pgsource.Relation{
			{OID: 100, Schema: "public", Name: "customers", Kind: pgsource.RelTable, Comment: "People who buy",
				Columns:     []pgsource.Column{{Name: "id", Type: "bigint", NotNull: true}, {Name: "name", Type: "text"}},
				Constraints: []pgsource.Constraint{{Name: "customers_pkey", Kind: "p", Definition: "PRIMARY KEY (id)"}}},
			{OID: 101, Schema: "public", Name: "orders", Kind: pgsource.RelTable,
				Columns: []pgsource.Column{{Name: "id", Type: "bigint"}, {Name: "total", Type: "numeric"}}},
			{OID: 102, Schema: "public", Name: "events", Kind: pgsource.RelPartitioned, PartitionKey: "RANGE (at)",
				Columns: []pgsource.Column{{Name: "at", Type: "date"}}},
			{OID: 103, Schema: "public", Name: "big_orders", Kind: pgsource.RelView, Definition: "SELECT id FROM public.orders WHERE total > 100;",
				Columns: []pgsource.Column{{Name: "id", Type: "bigint"}}},
			{OID: 104, Schema: "reports", Name: "totals", Kind: pgsource.RelMatView, Definition: "SELECT sum(total) FROM public.orders;",
				Columns: []pgsource.Column{{Name: "sum", Type: "numeric"}}},
		},
		Functions: []pgsource.Function{
			{OID: 200, Schema: "public", Name: "order_total", ArgTypes: "bigint", Arguments: "cust bigint", Returns: "numeric",
				Language: "sql", Volatility: "s", Definition: "CREATE OR REPLACE FUNCTION public.order_total(cust bigint) ..."},
			{OID: 201, Schema: "public", Name: "touch", Procedure: true, Language: "sql", Volatility: "v",
				Definition: "CREATE OR REPLACE PROCEDURE public.touch() ..."},
		},
		Types:      []pgsource.Type{{OID: 300, Schema: "public", Name: "mood", Kind: "e", Labels: []string{"sad", "ok"}}},
		Extensions: []pgsource.Extension{{OID: 400, Name: "pgcrypto", Version: "1.3", Schema: "public"}},
	}
}

var shopFiles = []string{
	"extensions/pgcrypto.md",
	"public/functions/order-total-bigint.md",
	"public/functions/touch.md",
	"public/tables/customers.md",
	"public/tables/events.md",
	"public/tables/orders.md",
	"public/types/mood.md",
	"public/views/big-orders.md",
	"reports/views/totals.md",
}

func (b *bench) sync() pgsource.Result {
	b.t.Helper()
	res, err := pgsource.Sync(context.Background(), b.opts)
	if err != nil {
		b.t.Fatalf("sync: %v", err)
	}
	return res
}

func (b *bench) dry() pgsource.Result {
	b.t.Helper()
	opts := b.opts
	opts.DryRun = true
	res, err := pgsource.Sync(context.Background(), opts)
	if err != nil {
		b.t.Fatalf("dry run: %v", err)
	}
	return res
}

// files lists the visible files of the folder, by path.
func (b *bench) files() []string {
	b.t.Helper()
	var out []string
	filepath.WalkDir(b.folder, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(b.folder, path)
		if !strings.HasPrefix(filepath.Base(rel), ".") {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func (b *bench) read(file string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.folder, filepath.FromSlash(file)))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

func (b *bench) write(file, content string) {
	b.t.Helper()
	path := filepath.Join(b.folder, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) rows() map[string]pgsource.Row {
	b.t.Helper()
	rows, _, err := pgsource.StateOf(b.folder)
	if err != nil {
		b.t.Fatal(err)
	}
	out := map[string]pgsource.Row{}
	for _, r := range rows {
		out[r.Identity] = r
	}
	return out
}

func (b *bench) meta() map[string]string {
	b.t.Helper()
	_, meta, err := pgsource.StateOf(b.folder)
	if err != nil {
		b.t.Fatal(err)
	}
	return meta
}

// edit runs statements on the state database, as a hand that edits it.
func (b *bench) edit(statements ...string) {
	b.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(b.folder, pgsource.StateFile))
	if err != nil {
		b.t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range statements {
		if _, err := db.Exec(stmt); err != nil {
			b.t.Fatalf("%v: %s", err, stmt)
		}
	}
}

// tree lists every entry under dir with its mode, size, and time.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		size := info.Size()
		if info.IsDir() {
			size = 0
		}
		out = append(out, fmt.Sprintf("%s %s %d %d", rel, info.Mode(), size, info.ModTime().UnixNano()))
		return nil
	})
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func same(a, b []string) bool { return strings.Join(a, "\n") == strings.Join(b, "\n") }

func hasProblem(res pgsource.Result, parts ...string) bool {
	for _, p := range res.Problems {
		all := true
		for _, part := range parts {
			all = all && strings.Contains(p, part)
		}
		if all {
			return true
		}
	}
	return false
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// --- 4.1, 6.1 the first sync ---

func TestFirstSyncWritesOneFilePerObject(t *testing.T) {
	b := newBench(t)
	res := b.sync()
	if res.Listed != 9 || res.Written != 9 || res.Added != 9 || res.Unchanged != 0 || res.Removed != 0 || res.Failed != 0 ||
		res.Sampled != 0 || res.Objects != 9 || !res.Rebuilt || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if got := b.files(); !same(got, shopFiles) {
		t.Fatalf("files %v", got)
	}
	if b.cat.Verified != 1 || b.cat.Reads != 1 || b.cat.Samples[0] != 0 {
		t.Fatalf("verified %d, read %d, samples %v", b.cat.Verified, b.cat.Reads, b.cat.Samples)
	}
	// The file names its object, and the state is hidden beside it.
	if text := b.read("public/tables/customers.md"); !strings.HasPrefix(text,
		"# customers\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.customers\n\nPeople who buy\n") {
		t.Fatalf("%s", text)
	}
	for _, hidden := range []string{pgsource.StateFile, pgsource.LockName} {
		if _, err := os.Lstat(filepath.Join(b.folder, hidden)); err != nil {
			t.Errorf("%s: %v", hidden, err)
		}
	}
	if runtime.GOOS != "windows" {
		// The folder and its directories are 0700, the files and the state
		// 0600, whatever the umask.
		for _, dir := range []string{"", "public", "public/tables", "extensions", "reports/views"} {
			if m := mode(t, filepath.Join(b.folder, dir)); m != 0o700 {
				t.Errorf("%q has mode %o", dir, m)
			}
		}
		for _, file := range append([]string{pgsource.StateFile, pgsource.LockName}, shopFiles...) {
			if m := mode(t, filepath.Join(b.folder, filepath.FromSlash(file))); m != 0o600 {
				t.Errorf("%s has mode %o", file, m)
			}
		}
	}
	rows, meta := b.rows(), b.meta()
	if len(rows) != 9 || meta["version"] != "1" || meta["connection"] != connection || meta["last_error"] != "" || meta["last_sync_ns"] == "" {
		t.Fatalf("%v %v", rows, meta)
	}
	r := rows["function public.order_total(bigint)"]
	if r.Kind != "function" || r.Schema != "public" || r.Name != "order_total" || r.File != "public/functions/order-total-bigint.md" ||
		r.OID != 200 || r.Status != 0 || r.Error != "" || r.SyncedNS == 0 ||
		r.Hash != pgsource.ContentHash([]byte(b.read("public/functions/order-total-bigint.md"))) {
		t.Fatalf("%+v", r)
	}
	// Nothing was left behind in the workspace but the folder.
	entries, _ := os.ReadDir(b.root)
	if len(entries) != 1 || entries[0].Name() != "Database" {
		t.Fatalf("%v", entries)
	}

	// An unchanged object is not written again.
	before := tree(t, b.folder)
	res = b.sync()
	if res.Written != 0 || res.Unchanged != 9 || res.Removed != 0 || res.Failed != 0 || res.Rebuilt || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	after := tree(t, b.folder)
	// Only the state changed: it records the time of the run.
	for _, line := range strings.Split(before, "\n") {
		if !strings.Contains(after, line) && !strings.HasPrefix(line, pgsource.StateFile) && !strings.HasPrefix(line, ". ") {
			t.Errorf("changed by a run that had nothing to do: %s", line)
		}
	}
}

// --- 6.1 changed, hand-edited, and missing ---

func TestSyncWritesWhatChanged(t *testing.T) {
	b := newBench(t)
	b.sync()
	old := b.rows()["table public.orders"]

	// The catalog changed one object.
	b.cat.Snapshot.Relations[1].Columns = append(b.cat.Snapshot.Relations[1].Columns, pgsource.Column{Name: "placed", Type: "date"})
	// One file was edited here, keeping its header; one was deleted.
	edited := b.read("public/types/mood.md")
	b.write("public/types/mood.md", edited+"\nmy own remark\n")
	if err := os.Remove(filepath.Join(b.folder, "extensions", "pgcrypto.md")); err != nil {
		t.Fatal(err)
	}
	res := b.sync()
	if res.Written != 3 || res.Updated != 3 || res.Added != 0 || res.Unchanged != 6 || res.Failed != 0 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(b.read("public/tables/orders.md"), "| placed | date |") {
		t.Fatal("the changed object was not written")
	}
	if b.read("public/types/mood.md") != edited {
		t.Fatal("the edited file was not written again from the catalog")
	}
	if !same(b.files(), shopFiles) {
		t.Fatalf("%v", b.files())
	}
	now := b.rows()["table public.orders"]
	if now.Hash == old.Hash || now.Hash != pgsource.ContentHash([]byte(b.read("public/tables/orders.md"))) {
		t.Fatalf("the row does not record the new hash: %+v", now)
	}
}

// --- 6.1 a failed rendering and a failed write ---

func TestAFailedObjectKeepsItsOldFileAndRow(t *testing.T) {
	b := newBench(t)
	b.sync()
	oldView, oldRow := b.read("public/views/big-orders.md"), b.rows()["view public.big_orders"]

	// The catalog gives no definition for the view, so it cannot be
	// rendered; and a new table's file name is taken by a folder.
	b.cat.Snapshot.Relations[3].Definition = ""
	b.cat.Snapshot.Relations = append(b.cat.Snapshot.Relations, pgsource.Relation{OID: 105, Schema: "public", Name: "blocked", Kind: pgsource.RelTable},
		pgsource.Relation{OID: 106, Schema: "public", Name: "fresh", Kind: pgsource.RelTable})
	if err := os.MkdirAll(filepath.Join(b.folder, "public", "tables", "blocked.md", "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	res := b.sync()
	// The run went on: the other new object was written.
	if res.Listed != 11 || res.Failed != 2 || res.Written != 1 || res.Unchanged != 8 {
		t.Fatalf("%+v", res)
	}
	if !hasProblem(res, "view public.big_orders", "could not be rendered", "its old copy was kept") {
		t.Fatalf("%v", res.Problems)
	}
	if !hasProblem(res, "table public.blocked", "public/tables/blocked.md") {
		t.Fatalf("%v", res.Problems)
	}
	if b.read("public/views/big-orders.md") != oldView {
		t.Fatal("the old file of the failed object changed")
	}
	if _, err := os.Stat(filepath.Join(b.folder, "public", "tables", "blocked.md", "inner")); err != nil {
		t.Fatalf("the folder in the way was touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.folder, "public", "tables", "fresh.md")); err != nil {
		t.Fatal("the run did not go on after a failure")
	}
	rows := b.rows()
	row := rows["view public.big_orders"]
	if row.File != oldRow.File || row.Hash != oldRow.Hash || row.Status != 1 || !strings.Contains(row.Error, "could not be rendered") {
		t.Fatalf("%+v", row)
	}
	if _, recorded := rows["table public.blocked"]; recorded {
		t.Fatal("an object that was never written has a row")
	}
	if last := b.meta()["last_error"]; !strings.Contains(last, "2 objects had a problem") {
		t.Fatalf("last error %q", last)
	}
	// The next run that can, repairs both.
	b.cat.Snapshot.Relations[3].Definition = "SELECT 1;"
	os.RemoveAll(filepath.Join(b.folder, "public", "tables", "blocked.md"))
	res = b.sync()
	if res.Failed != 0 || res.Written != 2 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if row := b.rows()["view public.big_orders"]; row.Status != 0 || row.Error != "" {
		t.Fatalf("%+v", row)
	}
	if b.meta()["last_error"] != "" {
		t.Fatalf("last error %q", b.meta()["last_error"])
	}
}

// --- 6.1 a lost state ---

func TestALostStateRemovesNothingAndAdoptsItsFiles(t *testing.T) {
	b := newBench(t)
	b.sync()
	// The state is lost. One object is gone from the database meanwhile,
	// one changed, one file was edited, and a note of the user's is there.
	for _, name := range []string{pgsource.StateFile, pgsource.LockName} {
		os.Remove(filepath.Join(b.folder, name))
	}
	b.cat.Snapshot.Extensions = nil
	b.cat.Snapshot.Types[0].Labels = []string{"sad", "ok", "happy"}
	b.write("public/tables/orders.md", "# orders\n\nMy own file with a generated name.\n")
	b.write("notes.md", "# Notes\n")
	before := b.read("public/tables/customers.md")
	info, _ := os.Stat(filepath.Join(b.folder, "public", "tables", "customers.md"))

	dry := b.dry()
	if dry.Removed != 0 || dry.Adopted != 7 || dry.Failed != 1 || len(dry.Notes) != 1 || !strings.Contains(dry.Notes[0], "holds no state") {
		t.Fatalf("%+v", dry)
	}

	res := b.sync()
	if !res.Rebuilt || res.Removed != 0 || res.Adopted != 7 || res.Unchanged != 6 || res.Updated != 1 || res.Failed != 1 || res.Listed != 8 {
		t.Fatalf("%+v", res)
	}
	// No generated file was removed, not even the one whose object is gone.
	if want := append(append([]string{}, shopFiles[:1]...), append([]string{"notes.md"}, shopFiles[1:]...)...); !same(b.files(), want) {
		t.Fatalf("%v", b.files())
	}
	if _, err := os.Stat(filepath.Join(b.folder, "extensions", "pgcrypto.md")); err != nil {
		t.Fatal("the file of the gone object was removed without a record")
	}
	// A matching file whose header names the object is reused as it is.
	if b.read("public/tables/customers.md") != before {
		t.Fatal("the adopted file changed")
	}
	if now, _ := os.Stat(filepath.Join(b.folder, "public", "tables", "customers.md")); !now.ModTime().Equal(info.ModTime()) {
		t.Fatal("the adopted file was written again")
	}
	// A file whose content differs is written again; a file that does not
	// name the object is left, and the object fails.
	if !strings.Contains(b.read("public/types/mood.md"), "- happy") {
		t.Fatal("the adopted file was not brought up to date")
	}
	if !strings.Contains(b.read("public/tables/orders.md"), "My own file") {
		t.Fatal("a file that does not name the object was overwritten")
	}
	if !hasProblem(res, "table public.orders", "public/tables/orders.md", "did not write") {
		t.Fatalf("%v", res.Problems)
	}
	// The strangers are named once, in one line; the file in the way is
	// not named a second time.
	if !hasProblem(res, "2 entries in the folder", "extensions/pgcrypto.md", "notes.md") {
		t.Fatalf("%v", res.Problems)
	}
	if n := strings.Count(strings.Join(res.Problems, "\n"), "public/tables/orders.md"); n != 1 {
		t.Fatalf("the file in the way is named %d times: %v", n, res.Problems)
	}
	if rows := b.rows(); len(rows) != 7 || rows["table public.orders"].File != "" {
		t.Fatalf("%v", rows)
	}
}

// --- 6.1 a renamed and a moved object, 6.2 a dropped one ---

func TestRenamedMovedAndDroppedObjects(t *testing.T) {
	b := newBench(t)
	b.sync()

	// A rename: the old name is gone from the catalog and a new one is in.
	b.cat.Snapshot.Relations[1].Name = "purchases"
	// A drop: the only object of a schema, so its directories go as well.
	b.cat.Snapshot.Relations = b.cat.Snapshot.Relations[:4]
	b.cat.Snapshot.Types = nil
	res := b.sync()
	if res.Removed != 3 || res.Added != 1 || res.Written != 1 || res.Unchanged != 6 || res.Failed != 0 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	want := []string{"extensions/pgcrypto.md", "public/functions/order-total-bigint.md", "public/functions/touch.md",
		"public/tables/customers.md", "public/tables/events.md", "public/tables/purchases.md", "public/views/big-orders.md"}
	if !same(b.files(), want) {
		t.Fatalf("%v", b.files())
	}
	for _, gone := range []string{"reports", "public/types"} {
		if _, err := os.Lstat(filepath.Join(b.folder, gone)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the empty directory %s was left: %v", gone, err)
		}
	}
	rows := b.rows()
	if _, ok := rows["table public.orders"]; ok || rows["table public.purchases"].File != "public/tables/purchases.md" || len(rows) != 7 {
		t.Fatalf("%v", rows)
	}

	// A move: a new table whose name sorts first takes the plain file
	// name, and the table that had it gets another. The new table waits
	// until the old one has moved, and both are written in one run.
	b.cat.Snapshot.Relations = append(b.cat.Snapshot.Relations, pgsource.Relation{OID: 150, Schema: "public", Name: "Customers", Kind: pgsource.RelTable,
		Columns: []pgsource.Column{{Name: "other", Type: "text"}}})
	res = b.sync()
	if res.Failed != 0 || res.Added != 1 || res.Updated != 1 || res.Removed != 0 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	rows = b.rows()
	if rows["table public.Customers"].File != "public/tables/customers.md" || rows["table public.customers"].File != "public/tables/customers-100.md" {
		t.Fatalf("%v", rows)
	}
	if !strings.Contains(b.read("public/tables/customers.md"), "Object: table public.Customers\n") ||
		!strings.Contains(b.read("public/tables/customers-100.md"), "Object: table public.customers\n") {
		t.Fatal("the files do not name their objects")
	}
	if len(b.files()) != 8 {
		t.Fatalf("%v", b.files())
	}
	// A dry run of the same move says what the real run did: nothing
	// fails, and no file of the move is named as a stranger.
	back := b.cat.Snapshot.Relations
	b.cat.Snapshot.Relations = b.cat.Snapshot.Relations[:4]
	b.sync()
	b.cat.Snapshot.Relations = back
	dry := b.dry()
	if dry.Failed != 0 || dry.Added != 1 || dry.Updated != 1 || dry.Removed != 0 || len(dry.Problems) != 0 {
		t.Fatalf("the dry run of a move: %+v", dry)
	}
	if real := b.sync(); real.Failed != dry.Failed || real.Added != dry.Added || real.Updated != dry.Updated || real.Unchanged != dry.Unchanged {
		t.Fatalf("dry %+v\nreal %+v", dry, real)
	}
	// And back: the plain name returns to the table that is left.
	b.cat.Snapshot.Relations = b.cat.Snapshot.Relations[:4]
	res = b.sync()
	if res.Failed != 0 || res.Removed != 1 || res.Updated != 1 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if !same(b.files(), want) || !strings.Contains(b.read("public/tables/customers.md"), "Object: table public.customers\n") {
		t.Fatalf("%v", b.files())
	}
}

// An object that takes the file name of one that is gone, in the same run:
// the old file is removed first, and a dry run says the same.
func TestANewObjectTakesTheNameOfADroppedOne(t *testing.T) {
	b := newBench(t)
	b.sync()
	// The view is dropped, and a materialized view of the same name is made.
	b.cat.Snapshot.Relations[3].Kind = pgsource.RelMatView
	dry := b.dry()
	if dry.Failed != 0 || dry.Removed != 1 || dry.Added != 1 || len(dry.Problems) != 0 {
		t.Fatalf("dry %+v", dry)
	}
	res := b.sync()
	if res.Failed != 0 || res.Removed != 1 || res.Added != 1 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if !same(b.files(), shopFiles) || !strings.Contains(b.read("public/views/big-orders.md"), "Object: materialized view public.big_orders\n") {
		t.Fatalf("%v", b.files())
	}
	rows := b.rows()
	if _, old := rows["view public.big_orders"]; old || rows["materialized view public.big_orders"].File != "public/views/big-orders.md" {
		t.Fatalf("%v", rows)
	}
}

// --- 6.2 removals ---

func TestRemovalsLeaveWhatIsNotTheirs(t *testing.T) {
	b := newBench(t)
	b.sync()
	// A note of the user's, and a recorded file whose header was edited so
	// that it no longer names its object.
	b.write("public/tables/my-notes.md", "# Notes on the tables\n")
	b.write("README.md", "# About this folder\n")
	b.write("public/types/mood.md", "# mood\n\nKind: type\nSchema: public\nDatabase: app\nObject: type public.other\n\nmine now\n")
	b.write("extensions/pgcrypto.md", "# I replaced this file\n")

	// Both objects are dropped; a third is dropped and its file untouched.
	b.cat.Snapshot.Types = nil
	b.cat.Snapshot.Extensions = nil
	b.cat.Snapshot.Functions = b.cat.Snapshot.Functions[:1]
	res := b.sync()
	if res.Removed != 1 || res.Failed != 0 || res.Unchanged != 6 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Lstat(filepath.Join(b.folder, "public", "functions", "touch.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the file of the dropped object was not removed")
	}
	// The two files that no longer name their object are left and named,
	// and their records are dropped.
	for file, id := range map[string]string{"public/types/mood.md": "type public.mood", "extensions/pgcrypto.md": "extension pgcrypto"} {
		if _, err := os.Lstat(filepath.Join(b.folder, filepath.FromSlash(file))); err != nil {
			t.Errorf("%s was removed", file)
		}
		if !hasProblem(res, id, file, "left alone", "record was dropped") {
			t.Errorf("%s is not reported: %v", file, res.Problems)
		}
		if _, ok := b.rows()[id]; ok {
			t.Errorf("the record of %s was kept", id)
		}
	}
	if !strings.Contains(b.read("public/types/mood.md"), "mine now") {
		t.Fatal("the edited file was changed")
	}
	// The user's files are left and named once, in one line.
	if !hasProblem(res, "2 entries in the folder", "README.md", "public/tables/my-notes.md") {
		t.Fatalf("%v", res.Problems)
	}
	if n := strings.Count(strings.Join(res.Problems, "\n"), "my-notes.md"); n != 1 {
		t.Fatalf("the user file is named %d times", n)
	}
	// The next run names the files that are left as strangers, and removes
	// nothing.
	res = b.sync()
	if res.Removed != 0 || !hasProblem(res, "4 entries in the folder", "extensions/pgcrypto.md", "public/types/mood.md") {
		t.Fatalf("%+v", res)
	}
}

func TestAFailedOrInterruptedCatalogReadRemovesNothing(t *testing.T) {
	b := newBench(t)
	b.sync()
	before := tree(t, b.folder)
	stateLine := func(s string) string {
		var keep []string
		for _, line := range strings.Split(s, "\n") {
			if !strings.HasPrefix(line, pgsource.StateFile) && !strings.HasPrefix(line, ". ") {
				keep = append(keep, line)
			}
		}
		return strings.Join(keep, "\n")
	}

	// A catalog query fails: the snapshot that would have been returned is
	// empty, and nothing is removed.
	b.cat.Snapshot = pgsource.Snapshot{}
	b.cat.ReadErr = &pgsource.CatalogError{Op: "read the tables and views", Err: errors.New("connection reset (SQLSTATE 08006)")}
	res, err := pgsource.Sync(context.Background(), b.opts)
	var cerr *pgsource.CatalogError
	if !errors.As(err, &cerr) || !strings.Contains(err.Error(), "no file was changed") {
		t.Fatalf("%v", err)
	}
	if res.Removed != 0 || res.Written != 0 || !same(b.files(), shopFiles) || stateLine(tree(t, b.folder)) != stateLine(before) {
		t.Fatalf("%+v %v", res, b.files())
	}
	if last := b.meta()["last_error"]; !strings.Contains(last, "The last sync stopped") || !strings.Contains(last, "connection reset") {
		t.Fatalf("last error %q", last)
	}
	if len(b.rows()) != 9 {
		t.Fatal("rows were dropped")
	}

	// The run is interrupted while the catalog is read.
	b.cat.ReadErr = nil
	ctx, cancel := context.WithCancel(context.Background())
	b.cat.OnRead = func(context.Context) { cancel() }
	res, err = pgsource.Sync(ctx, b.opts)
	if !errors.Is(err, context.Canceled) || res.Removed != 0 || !same(b.files(), shopFiles) {
		t.Fatalf("%v %+v", err, res)
	}
	if last := b.meta()["last_error"]; last != "The last sync was interrupted." {
		t.Fatalf("last error %q", last)
	}
	// A dry run of the same failure changes nothing either, not even the
	// record of the last error.
	b.cat.OnRead = nil
	b.cat.ReadErr = errors.New("boom")
	opts := b.opts
	opts.DryRun = true
	at := tree(t, b.folder)
	if _, err := pgsource.Sync(context.Background(), opts); err == nil {
		t.Fatal("the dry run did not fail")
	}
	if tree(t, b.folder) != at {
		t.Fatal("a failed dry run changed the folder")
	}
	// The connection is refused before anything is read: nothing changes.
	b.cat.ReadErr, b.cat.VerifyErr = nil, &pgsource.CatalogError{Op: "connect", Err: errors.New("refused"), Auth: true}
	reads := b.cat.Reads
	if _, err := pgsource.Sync(context.Background(), b.opts); !errors.As(err, &cerr) || !cerr.Auth || b.cat.Reads != reads {
		t.Fatalf("%v", err)
	}
	if tree(t, b.folder) != at {
		t.Fatal("a refused connection changed the folder")
	}
}

// A database that lists more objects than a sync copies is not copied by
// half, so nothing is removed.
func TestTooManyObjectsChangeNothing(t *testing.T) {
	b := newBench(t)
	b.sync()
	rels := make([]pgsource.Relation, pgsource.MaxObjects+1)
	for i := range rels {
		rels[i] = pgsource.Relation{OID: int64(1000 + i), Schema: "s", Name: fmt.Sprint("t", i), Kind: pgsource.RelTable}
	}
	b.cat.Snapshot = pgsource.Snapshot{Relations: rels}
	if _, err := pgsource.Sync(context.Background(), b.opts); err == nil || !strings.Contains(err.Error(), "no file was changed") {
		t.Fatalf("%v", err)
	}
	if !same(b.files(), shopFiles) {
		t.Fatalf("%v", b.files())
	}
}

// --- 6.3 the dry run ---

func TestDryRunWritesNothing(t *testing.T) {
	b := newBench(t)
	// No folder yet: none is made.
	res := b.dry()
	if res.Listed != 9 || res.Added != 9 || res.Written != 9 || res.Removed != 0 || res.Unchanged != 0 {
		t.Fatalf("%+v", res)
	}
	if entries, _ := os.ReadDir(b.root); len(entries) != 0 {
		t.Fatalf("the dry run created %v", entries)
	}
	b.sync()
	b.cat.Snapshot.Relations[0].Comment = "Changed"
	b.cat.Snapshot.Relations = append(b.cat.Snapshot.Relations, pgsource.Relation{OID: 110, Schema: "public", Name: "new_table", Kind: pgsource.RelTable})
	b.cat.Snapshot.Extensions = nil
	b.write("public/tables/note.md", "mine\n")
	// The lock of a finished run is still there; a dry run takes no lock,
	// and makes none when there is none.
	os.Remove(filepath.Join(b.folder, pgsource.LockName))
	before := tree(t, b.folder)
	res = b.dry()
	if res.Added != 1 || res.Updated != 1 || res.Written != 2 || res.Removed != 1 || res.Unchanged != 7 || res.Failed != 0 || res.Listed != 9 {
		t.Fatalf("%+v", res)
	}
	if !hasProblem(res, "1 entry in the folder", "public/tables/note.md") {
		t.Fatalf("%v", res.Problems)
	}
	if tree(t, b.folder) != before {
		t.Fatalf("the dry run changed the folder:\n%s\n---\n%s", before, tree(t, b.folder))
	}
	// The real run does what the dry run said.
	real := b.sync()
	if real.Added != res.Added || real.Updated != res.Updated || real.Removed != res.Removed || real.Unchanged != res.Unchanged {
		t.Fatalf("dry %+v\nreal %+v", res, real)
	}
}

// --- 2.3, 6.3 samples ---

func TestSamples(t *testing.T) {
	b := newBench(t)
	b.cat.Rows = map[string][][]string{
		"public.customers": {{"1", "Ann"}, {"2", "Bob"}, {"3", "Cy"}},
		"public.orders":    {{"7", "12.50"}},
	}
	// Off by default: no file holds rows.
	res := b.sync()
	if res.Sampled != 0 || b.cat.Samples[0] != 0 {
		t.Fatalf("%+v %v", res, b.cat.Samples)
	}
	for _, f := range b.files() {
		if strings.Contains(b.read(f), "Sample rows") {
			t.Fatalf("%s holds sample rows without --samples", f)
		}
	}

	// A table the role cannot read is skipped and reported; the tables
	// after it are still sampled, and its file is written without rows.
	b.cat.Unreadable = map[string]string{"public.events": "permission denied for table events (SQLSTATE 42501)"}
	b.opts.Samples = 2
	res = b.sync()
	if res.Sampled != 2 || res.Failed != 0 || res.Written != 2 || res.Unchanged != 7 {
		t.Fatalf("%+v", res)
	}
	if !hasProblem(res, "partitioned table public.events", "could not be sampled", "permission denied", "42501") || len(res.Problems) != 1 {
		t.Fatalf("%v", res.Problems)
	}
	customers := b.read("public/tables/customers.md")
	if !strings.Contains(customers, "## Sample rows (2 rows read from public.customers, ordered by the primary key)\n\n| id | name |\n| --- | --- |\n| 1 | Ann |\n| 2 | Bob |\n") ||
		strings.Contains(customers, "Cy") {
		t.Fatalf("%s", customers)
	}
	if !strings.Contains(b.read("public/tables/orders.md"), "(1 row read from public.orders, ordered by ctid)") {
		t.Fatalf("%s", b.read("public/tables/orders.md"))
	}
	if strings.Contains(b.read("public/tables/events.md"), "Sample rows") {
		t.Fatal("the table that could not be read holds rows")
	}
	// Views and materialized views are never sampled.
	for _, f := range []string{"public/views/big-orders.md", "reports/views/totals.md"} {
		if strings.Contains(b.read(f), "Sample rows") {
			t.Fatalf("%s was sampled", f)
		}
	}
	// 0 is none, like no flag: the rows leave the files again.
	b.opts.Samples = 0
	res = b.sync()
	if res.Sampled != 0 || res.Written != 2 || strings.Contains(b.read("public/tables/customers.md"), "Sample rows") {
		t.Fatalf("%+v", res)
	}
	// A number outside the range is refused before anything is asked.
	for _, n := range []int{-1, pgsource.MaxSamples + 1} {
		b.opts.Samples = n
		reads := b.cat.Reads
		if _, err := pgsource.Sync(context.Background(), b.opts); err == nil || b.cat.Reads != reads {
			t.Fatalf("%d samples: %v", n, err)
		}
	}
}

// --- 4.1 the state ---

func TestANewerStateIsRefusedAndLeft(t *testing.T) {
	b := newBench(t)
	b.sync()
	b.edit(`UPDATE meta SET value = '99' WHERE key = 'version'`, `CREATE TABLE later (x)`)
	before := tree(t, b.folder)
	_, err := pgsource.Sync(context.Background(), b.opts)
	var newer *pgsource.NewerStateError
	if !errors.As(err, &newer) || newer.Found != 99 || !strings.Contains(err.Error(), pgsource.StateFile) {
		t.Fatalf("%v", err)
	}
	if tree(t, b.folder) != before {
		t.Fatal("the newer state, or a file, was changed")
	}
	if _, err := pgsource.ReadStatus(context.Background(), b.opts); !errors.As(err, &newer) {
		t.Fatalf("status: %v", err)
	}
	if tree(t, b.folder) != before {
		t.Fatal("status changed the folder")
	}
}

func TestADamagedStateIsMovedAsideAndReported(t *testing.T) {
	for name, damage := range map[string]func(b *bench){
		"not a database": func(b *bench) {
			os.WriteFile(filepath.Join(b.folder, pgsource.StateFile), []byte("this is not a database, it is a text of some length"), 0o600)
		},
		"empty": func(b *bench) { os.WriteFile(filepath.Join(b.folder, pgsource.StateFile), nil, 0o600) },
		"a trigger": func(b *bench) {
			b.edit(`CREATE TRIGGER evil AFTER INSERT ON objects BEGIN DELETE FROM meta; END`)
		},
		"a missing column": func(b *bench) { b.edit(`ALTER TABLE objects DROP COLUMN hash`) },
		"a wrong type":     func(b *bench) { b.edit(`UPDATE objects SET oid = 'text' WHERE identity = 'extension pgcrypto'`) },
		"a long value": func(b *bench) {
			b.edit(`UPDATE objects SET error = '` + strings.Repeat("x", 9000) + `' WHERE identity = 'extension pgcrypto'`)
		},
		"no version": func(b *bench) { b.edit(`DELETE FROM meta WHERE key = 'version'`) },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.sync()
			damage(b)
			at := tree(t, b.folder)
			// Status fails without changing anything, and says it is damage.
			if _, err := pgsource.ReadStatus(context.Background(), b.opts); !pgsource.IsDamaged(err) {
				t.Fatalf("status: %v", err)
			}
			if tree(t, b.folder) != at {
				t.Fatal("status changed the folder")
			}
			b.opts.Now = func() time.Time { return time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC) }
			res := b.sync()
			moved := pgsource.DamagedPrefix + "20261215T090000Z"
			if !res.Rebuilt || !hasProblem(res, "could not be read and was moved to "+moved, "No file was removed") {
				t.Fatalf("%+v", res)
			}
			if _, err := os.Lstat(filepath.Join(b.folder, moved)); err != nil {
				t.Fatalf("the damaged state was not kept: %v", err)
			}
			// No file was removed, every file was taken back, and the new
			// state is whole.
			if res.Removed != 0 || res.Adopted != 9 || res.Unchanged != 9 || !same(b.files(), shopFiles) || len(b.rows()) != 9 {
				t.Fatalf("%+v %v", res, b.files())
			}
			// A second damaged copy at the same second gets another name.
			damage(b)
			res = b.sync()
			if !hasProblem(res, moved+"-2") {
				t.Fatalf("%v", res.Problems)
			}
		})
	}
}

// --- 4.2 a state row that names anything but a generated file ---

func TestAnEditedStateRowIsDroppedWithoutTouchingAFile(t *testing.T) {
	b := newBench(t)
	b.sync()
	outside := filepath.Join(b.root, "precious.md")
	os.WriteFile(outside, []byte("keep me\n"), 0o600)
	b.write("public/tables/mine.md", "my own\n")
	b.write("keep.txt", "my own\n")
	// The rows are edited to name other files, and the objects are gone
	// from the database, so a run that trusted the rows would remove them.
	b.edit(
		`UPDATE objects SET file = '../precious.md' WHERE identity = 'extension pgcrypto'`,
		`UPDATE objects SET file = 'keep.txt' WHERE identity = 'type public.mood'`,
		`UPDATE objects SET file = 'public/views/../tables/mine.md' WHERE identity = 'procedure public.touch()'`,
		// A generated path of another kind's directory.
		`UPDATE objects SET file = 'public/tables/customers.md' WHERE identity = 'view public.big_orders'`,
		// A row whose kind is not its identity's.
		`UPDATE objects SET kind = 'table' WHERE identity = 'materialized view reports.totals'`,
		`INSERT INTO objects VALUES ('table public.forged', 'table', 'public', 'forged', '/etc/passwd', 'h', 1, 1, 0, '')`,
		`INSERT INTO objects VALUES ('table public.dup', 'table', 'public', 'dup', 'public/tables/orders.md', 'h', 1, 1, 0, '')`,
	)
	b.cat.Snapshot.Extensions, b.cat.Snapshot.Types = nil, nil
	b.cat.Snapshot.Functions = b.cat.Snapshot.Functions[:1]
	b.cat.Snapshot.Relations = b.cat.Snapshot.Relations[:3]
	res := b.sync()
	for _, id := range []string{"extension pgcrypto", "type public.mood", "procedure public.touch()", "view public.big_orders",
		"materialized view reports.totals", "table public.forged", "table public.dup"} {
		if !hasProblem(res, "record that this tool did not write", id, "no file was touched") {
			t.Errorf("%s: %v", id, res.Problems)
		}
		if _, ok := b.rows()[id]; ok {
			t.Errorf("the row of %s was kept", id)
		}
	}
	// Nothing the rows named was touched, and nothing was removed for them.
	if res.Removed != 0 {
		t.Fatalf("%+v", res)
	}
	for _, path := range []string{outside, filepath.Join(b.folder, "keep.txt"), filepath.Join(b.folder, "public", "tables", "mine.md"),
		filepath.Join(b.folder, "public", "tables", "customers.md"), filepath.Join(b.folder, "extensions", "pgcrypto.md")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s was touched: %v", path, err)
		}
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep me\n" {
		t.Fatal("the file outside the folder was changed")
	}
}

// A newer state is refused before the lock is made or its mode is narrowed.
func TestANewerStateIsRefusedBeforeTheLockOrAChmod(t *testing.T) {
	b := newBench(t)
	b.sync()
	b.edit(`UPDATE meta SET value = '99' WHERE key = 'version'`)
	lock := filepath.Join(b.folder, pgsource.LockName)
	state := filepath.Join(b.folder, pgsource.StateFile)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, b.folder)
	_, err := pgsource.Sync(context.Background(), b.opts)
	var newer *pgsource.NewerStateError
	if !errors.As(err, &newer) || newer.Found != 99 {
		t.Fatalf("%v", err)
	}
	if tree(t, b.folder) != before {
		t.Fatal("the refused run changed the folder")
	}
	if _, err := os.Lstat(lock); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused run made a lock: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(state)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o644 {
			t.Fatalf("the refused run changed the state mode to %o", info.Mode().Perm())
		}
	}
}

// --- 4.1 the lock ---

func TestASecondWriterFails(t *testing.T) {
	if runtime.GOOS == "plan9" || runtime.GOOS == "js" || runtime.GOOS == "wasip1" {
		t.Skip("no advisory lock here")
	}
	b := newBench(t)
	b.sync()
	unlock, err := pgsource.TryLock(filepath.Join(b.folder, pgsource.LockName))
	if err != nil {
		t.Fatal(err)
	}
	b.cat.Snapshot.Extensions = nil
	before := tree(t, b.folder)
	if _, err := pgsource.Sync(context.Background(), b.opts); !errors.Is(err, pgsource.ErrBusy) {
		t.Fatalf("%v", err)
	}
	if tree(t, b.folder) != before {
		t.Fatal("the second writer changed the folder")
	}
	// A dry run and the status take no lock.
	if res := b.dry(); res.Removed != 1 {
		t.Fatalf("%+v", res)
	}
	if st, err := pgsource.ReadStatus(context.Background(), b.opts); err != nil || st.Objects != 9 {
		t.Fatalf("%v %+v", err, st)
	}
	unlock()
	if res := b.sync(); res.Removed != 1 {
		t.Fatalf("%+v", res)
	}
}

// --- 4.1 the folder is a real folder ---

func TestTheFolderMustBeARealFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	var notFolder *pgsource.FolderError
	// A symbolic link at the folder's name: nothing is written through it.
	b := newBench(t)
	elsewhere := filepath.Join(b.root, "elsewhere")
	os.Mkdir(elsewhere, 0o700)
	if err := os.Symlink(elsewhere, b.folder); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{false, true} {
		opts := b.opts
		opts.DryRun = dry
		if _, err := pgsource.Sync(context.Background(), opts); !errors.As(err, &notFolder) || notFolder.Path != b.folder {
			t.Fatalf("dry %v: %v", dry, err)
		}
	}
	if _, err := pgsource.ReadStatus(context.Background(), b.opts); !errors.As(err, &notFolder) {
		t.Fatalf("status: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("written through the link: %v", entries)
	}
	if b.cat.Reads != 0 {
		t.Fatal("the database was read for a folder that is refused")
	}

	// A regular file at the folder's name.
	b = newBench(t)
	os.WriteFile(b.folder, []byte("a file\n"), 0o600)
	if _, err := pgsource.Sync(context.Background(), b.opts); !errors.As(err, &notFolder) {
		t.Fatalf("%v", err)
	}
	if data, _ := os.ReadFile(b.folder); string(data) != "a file\n" {
		t.Fatal("the file was changed")
	}

	// A link among the generated directories: the objects that would go
	// through it fail, nothing is written through it, and the run goes on.
	b = newBench(t)
	b.sync()
	target := filepath.Join(b.root, "target")
	os.MkdirAll(filepath.Join(target, "tables"), 0o700)
	os.RemoveAll(filepath.Join(b.folder, "public"))
	if err := os.Symlink(target, filepath.Join(b.folder, "public")); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(b.folder, "reports", "views"))
	os.Symlink(target, filepath.Join(b.folder, "reports", "views"))
	b.cat.Snapshot.Extensions[0].Version = "1.4"
	res := b.sync()
	if res.Failed != 8 || res.Written != 1 || res.Unchanged != 0 {
		t.Fatalf("%+v", res)
	}
	if !hasProblem(res, "table public.customers", "is not a folder") || !hasProblem(res, "materialized view reports.totals", "is not a folder") {
		t.Fatalf("%v", res.Problems)
	}
	if entries, _ := os.ReadDir(filepath.Join(target, "tables")); len(entries) != 0 {
		t.Fatalf("written through the link: %v", entries)
	}
	if entries, _ := os.ReadDir(target); len(entries) != 1 {
		t.Fatalf("written through the link: %v", entries)
	}
	// A dropped object behind a link is not removed through it either.
	os.WriteFile(filepath.Join(target, "tables", "customers.md"), []byte("# customers\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.customers\n"), 0o600)
	b.cat.Snapshot.Relations = b.cat.Snapshot.Relations[1:]
	res = b.sync()
	if _, err := os.Lstat(filepath.Join(target, "tables", "customers.md")); err != nil {
		t.Fatal("a file was removed through a link")
	}
	if res.Removed != 0 {
		t.Fatalf("%+v", res)
	}

	// A lock that is a link is refused rather than opened through it.
	b = newBench(t)
	os.Mkdir(b.folder, 0o700)
	lockedTarget := filepath.Join(b.root, "outside.lock")
	os.WriteFile(lockedTarget, []byte("keep\n"), 0o600)
	if err := os.Symlink(lockedTarget, filepath.Join(b.folder, pgsource.LockName)); err != nil {
		t.Fatal(err)
	}
	if _, err := pgsource.Sync(context.Background(), b.opts); err == nil {
		t.Fatal("a lock that is a link was accepted")
	}
	if data, _ := os.ReadFile(lockedTarget); string(data) != "keep\n" {
		t.Fatal("a file outside the folder was changed through the lock link")
	}

	// A file that is a link is not read, replaced through, or adopted.
	b = newBench(t)
	b.sync()
	secret := filepath.Join(b.root, "secret.md")
	os.WriteFile(secret, []byte("# customers\n\nKind: table\nSchema: public\nDatabase: app\nObject: table public.customers\n\nprivate\n"), 0o600)
	os.Remove(filepath.Join(b.folder, "public", "tables", "customers.md"))
	os.Symlink(secret, filepath.Join(b.folder, "public", "tables", "customers.md"))
	res = b.sync()
	if data, _ := os.ReadFile(secret); !strings.Contains(string(data), "private") {
		t.Fatal("a file outside the folder was written through a link")
	}
	if !hasProblem(res, "table public.customers", "left alone") || res.Failed != 1 {
		t.Fatalf("%+v", res)
	}
}

// --- 4.3 the folder belongs to one database ---

func TestAFolderOfAnotherDatabaseIsRefused(t *testing.T) {
	b := newBench(t)
	b.sync()
	os.Remove(filepath.Join(b.folder, pgsource.LockName))
	before := tree(t, b.folder)
	reads, verified := b.cat.Reads, b.cat.Verified
	for _, other := range []string{"other.example.com:5432/app", "db.example.com:5433/app", "db.example.com:5432/other",
		// The database name keeps its case.
		"db.example.com:5432/App"} {
		opts := b.opts
		opts.Connection = other
		for _, dry := range []bool{false, true} {
			opts.DryRun = dry
			_, err := pgsource.Sync(context.Background(), opts)
			var ce *pgsource.ConnectionError
			if !errors.As(err, &ce) || ce.Configured != other || ce.Found != connection ||
				!strings.Contains(err.Error(), other) || !strings.Contains(err.Error(), connection) {
				t.Fatalf("%s: %v", other, err)
			}
		}
	}
	// Nothing was changed, no lock was made, and the database was not even
	// asked.
	if tree(t, b.folder) != before {
		t.Fatalf("a refused sync changed the folder:\n%s\n---\n%s", before, tree(t, b.folder))
	}
	if _, err := os.Lstat(filepath.Join(b.folder, pgsource.LockName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a refused sync made a lock file")
	}
	if b.cat.Reads != reads || b.cat.Verified != verified {
		t.Fatal("the other database was connected to")
	}
	// With the lock already there the refusal is the same, and adds nothing.
	unlock, err := pgsource.TryLock(filepath.Join(b.folder, pgsource.LockName))
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	before = tree(t, b.folder)
	opts := b.opts
	opts.Connection = "other.example.com:5432/app"
	var ce *pgsource.ConnectionError
	if _, err := pgsource.Sync(context.Background(), opts); !errors.As(err, &ce) {
		t.Fatalf("%v", err)
	}
	if tree(t, b.folder) != before {
		t.Fatal("a refused sync changed the folder")
	}
	// The same connection goes on.
	if res := b.sync(); res.Unchanged != 9 {
		t.Fatalf("%+v", res)
	}
	if st, err := pgsource.ReadStatus(context.Background(), b.opts); err != nil || st.Connection != connection {
		t.Fatalf("%v %+v", err, st)
	}
}

// --- D1 a folder outside the workspace ---

func TestAFolderOfItsOwnIsCreatedOnTheFirstSync(t *testing.T) {
	b := newBench(t)
	out := filepath.Join(b.root, "not", "yet", "there", "schema")
	b.opts.Parent, b.opts.Name, b.opts.CreateParent = filepath.Dir(out), filepath.Base(out), true
	b.folder = out
	// The status and a dry run create nothing.
	if st, err := pgsource.ReadStatus(context.Background(), b.opts); err != nil || st != (pgsource.Status{}) {
		t.Fatalf("%v %+v", err, st)
	}
	if res := b.dry(); res.Added != 9 {
		t.Fatalf("%+v", res)
	}
	if entries, _ := os.ReadDir(b.root); len(entries) != 0 {
		t.Fatalf("created %v", entries)
	}
	if res := b.sync(); res.Written != 9 {
		t.Fatalf("%+v", res)
	}
	if !same(b.files(), shopFiles) {
		t.Fatalf("%v", b.files())
	}
	if _, err := os.Lstat(filepath.Join(out, pgsource.StateFile)); err != nil {
		t.Fatal(err)
	}
	// Without CreateParent a missing parent is an error, not a new tree.
	b.opts.Parent, b.opts.CreateParent = filepath.Join(b.root, "absent"), false
	if _, err := pgsource.Sync(context.Background(), b.opts); err == nil {
		t.Fatal("a missing workspace folder was created")
	}
	if _, err := os.Lstat(filepath.Join(b.root, "absent")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the missing parent was made")
	}
}

// --- 7.1 the status ---

func TestStatus(t *testing.T) {
	b := newBench(t)
	// Before the first sync: zero counts, and nothing is created.
	st, err := pgsource.ReadStatus(context.Background(), b.opts)
	if err != nil || st != (pgsource.Status{}) {
		t.Fatalf("%v %+v", err, st)
	}
	if entries, _ := os.ReadDir(b.root); len(entries) != 0 {
		t.Fatalf("status created %v", entries)
	}
	// A folder without a state is the same.
	os.Mkdir(b.folder, 0o700)
	if st, err := pgsource.ReadStatus(context.Background(), b.opts); err != nil || st != (pgsource.Status{}) {
		t.Fatalf("%v %+v", err, st)
	}
	if entries, _ := os.ReadDir(b.folder); len(entries) != 0 {
		t.Fatalf("status created %v", entries)
	}
	at := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	b.opts.Now = func() time.Time { return at }
	b.cat.Snapshot.Relations[3].Definition = ""
	b.sync()
	before := tree(t, b.folder)
	st, err = pgsource.ReadStatus(context.Background(), b.opts)
	if err != nil || st.Objects != 8 || st.Failed != 0 || !st.LastSync.Equal(at) || st.Connection != connection ||
		!strings.Contains(st.LastError, "view public.big_orders") {
		t.Fatalf("%v %+v", err, st)
	}
	if tree(t, b.folder) != before {
		t.Fatal("status changed the folder")
	}
	// The status never asks the database anything.
	if b.cat.Verified != 1 || b.cat.Reads != 1 {
		t.Fatalf("verified %d, read %d", b.cat.Verified, b.cat.Reads)
	}
}

// The password in a comment, a default, a function body, or a sampled row is
// removed from the generated file before it is written or hashed.
func TestThePasswordIsScrubbedFromGeneratedFiles(t *testing.T) {
	const password = "s3cr3t-pa55"
	b := newBench(t)
	b.opts.Scrub = func(s string) string { return strings.ReplaceAll(s, password, "[redacted]") }
	b.cat.Snapshot.Relations[0].Comment = "uses " + password
	b.cat.Snapshot.Relations[0].Columns[1].Default = "'" + password + "'"
	b.cat.Snapshot.Functions[0].Definition = "CREATE OR REPLACE FUNCTION public.order_total(cust bigint) ... '" + password + "'"
	b.cat.Rows = map[string][][]string{"public.customers": {{"1", password}}}
	b.opts.Samples = 1
	res := b.sync()
	if res.Failed != 0 || res.Written != 9 {
		t.Fatalf("%+v", res)
	}
	for _, file := range b.files() {
		if strings.Contains(b.read(file), password) {
			t.Errorf("%s holds the password", file)
		}
	}
	for _, file := range []string{"public/tables/customers.md", "public/functions/order-total-bigint.md"} {
		if !strings.Contains(b.read(file), "[redacted]") {
			t.Errorf("%s does not hold the redacted value", file)
		}
	}
	data, _ := os.ReadFile(filepath.Join(b.folder, pgsource.StateFile))
	if strings.Contains(string(data), password) {
		t.Fatal("the state holds the password")
	}
	// The same catalog gives the same scrubbed content, so the next run
	// changes nothing.
	res = b.sync()
	if res.Written != 0 || res.Updated != 0 || res.Added != 0 || res.Unchanged != 9 || res.Failed != 0 {
		t.Fatalf("%+v", res)
	}
}

// What is recorded and reported goes through the scrubber.
func TestThePasswordIsScrubbedFromWhatIsRecorded(t *testing.T) {
	const password = "s3cr3t-pa55"
	b := newBench(t)
	b.opts.Scrub = func(s string) string { return strings.ReplaceAll(s, password, "[redacted]") }
	b.sync()
	// A server that echoes the password in an error, a sample refusal, and
	// a comment.
	b.cat.Unreadable = map[string]string{"public.orders": "denied for " + password}
	b.opts.Samples = 1
	b.cat.Snapshot.Relations[3].Definition = ""
	res := b.sync()
	if strings.Contains(strings.Join(res.Problems, "\n"), password) || !hasProblem(res, "denied for [redacted]") {
		t.Fatalf("%v", res.Problems)
	}
	b.cat.ReadErr = errors.New("auth failed with " + password)
	_, err := pgsource.Sync(context.Background(), b.opts)
	if err == nil {
		t.Fatal("no error")
	}
	data, _ := os.ReadFile(filepath.Join(b.folder, pgsource.StateFile))
	if strings.Contains(string(data), password) {
		t.Fatal("the state holds the password")
	}
	if last := b.meta()["last_error"]; !strings.Contains(last, "[redacted]") {
		t.Fatalf("last error %q", last)
	}
}

// A temporary file an interrupted run left is removed by the next one.
func TestLeftoverTemporaryFilesAreRemoved(t *testing.T) {
	b := newBench(t)
	b.sync()
	for _, tmp := range []string{".tmp-0123456789abcdef", "public/.tmp-0123456789abcdef", "public/tables/.tmp-0123456789abcdef", "extensions/.tmp-fedcba9876543210"} {
		b.write(tmp, "half a file")
	}
	// A hidden file that is not a temporary file of the tool is a stranger.
	b.write("public/tables/.tmp-notes", "mine")
	res := b.sync()
	for _, tmp := range []string{".tmp-0123456789abcdef", "public/.tmp-0123456789abcdef", "public/tables/.tmp-0123456789abcdef", "extensions/.tmp-fedcba9876543210"} {
		if _, err := os.Lstat(filepath.Join(b.folder, filepath.FromSlash(tmp))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was left", tmp)
		}
	}
	if !hasProblem(res, "1 entry in the folder", "public/tables/.tmp-notes") {
		t.Fatalf("%v", res.Problems)
	}
}

func TestSyncNeedsAConnection(t *testing.T) {
	b := newBench(t)
	for _, opts := range []pgsource.Options{
		{Parent: b.root, Name: pgsource.Folder, Database: "app", Connection: connection},
		{Parent: b.root, Name: pgsource.Folder, Database: "app", Catalog: b.cat},
		{Parent: b.root, Name: pgsource.Folder, Connection: connection, Catalog: b.cat},
	} {
		if _, err := pgsource.Sync(context.Background(), opts); !errors.Is(err, pgsource.ErrNotSetUp) {
			t.Fatalf("%v", err)
		}
	}
	if entries, _ := os.ReadDir(b.root); len(entries) != 0 {
		t.Fatalf("created %v", entries)
	}
}

// A problem names its object briefly, so the reason is never what is cut.
func TestAProblemKeepsItsReason(t *testing.T) {
	b := newBench(t)
	args := strings.Repeat("timestamp with time zone, ", 70) + "text"
	b.cat.Snapshot = pgsource.Snapshot{Functions: []pgsource.Function{{OID: 1, Schema: "public", Name: "wide", ArgTypes: args}}}
	res := b.sync()
	if res.Failed != 1 || len(res.Problems) != 1 {
		t.Fatalf("%+v", res)
	}
	p := res.Problems[0]
	if !strings.HasPrefix(p, "function public.wide(timestamp with time zone, ") || !strings.Contains(p, "…: it could not be rendered") ||
		!strings.Contains(p, "no definition") || len([]rune(p)) > 400 {
		t.Fatalf("%q", p)
	}
}

// A state of another database that appears after the folder was looked at,
// and before the lock is taken, is still refused: the check is made again
// under the lock.
func TestAStateThatAppearsBeforeTheLockIsChecked(t *testing.T) {
	// A folder of another database, made beside the workspace.
	other := newBench(t)
	other.opts.Connection = "other.example.com:5432/app"
	other.sync()

	b := newBench(t)
	b.cat.Snapshot = pgsource.Snapshot{}
	planted := false
	// The connection is checked after the folder was looked at. That is
	// when the other database's folder is put in place.
	b.cat.OnVerify = func(context.Context) {
		if planted {
			return
		}
		planted = true
		if err := os.Rename(other.folder, b.folder); err != nil {
			t.Fatal(err)
		}
	}
	_, err := pgsource.Sync(context.Background(), b.opts)
	var ce *pgsource.ConnectionError
	if !errors.As(err, &ce) || ce.Found != "other.example.com:5432/app" || ce.Configured != connection {
		t.Fatalf("%v", err)
	}
	// Nothing of the other database was removed, though the configured one
	// lists no object at all.
	if !same(b.files(), shopFiles) || b.cat.Reads != 0 {
		t.Fatalf("%v, %d reads", b.files(), b.cat.Reads)
	}
	if b.meta()["connection"] != "other.example.com:5432/app" {
		t.Fatalf("the binding was changed: %v", b.meta())
	}
}
