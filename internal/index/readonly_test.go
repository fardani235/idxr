package index

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// builtIndex indexes the fixture folder and closes the index, as a finished
// run leaves it. It returns the index file.
func builtIndex(t *testing.T) string {
	t.Helper()
	rootPath, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(t.TempDir(), rootPath)
	ix := indexerAt(t, rootPath, file)
	mustRun(t, ix)
	if err := ix.Store.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

// add-doctor-command 2.2: a read-only open reads the index and changes
// nothing: not the file, and nothing next to it.
func TestOpenReadOnlyChangesNothing(t *testing.T) {
	file := builtIndex(t)
	dir := filepath.Dir(file)
	sum, before := fileSum(t, file), snapshot(t, dir)

	s, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	if root, err := s.Meta(MetaRootPath); err != nil || root == "" {
		t.Fatalf("root %q: %v", root, err)
	}
	files, chunks, err := s.Counts()
	if err != nil || files == 0 || chunks == 0 {
		t.Fatalf("counts %d %d: %v", files, chunks, err)
	}
	if problem, err := s.QuickCheck(context.Background()); err != nil || problem != "" {
		t.Fatalf("quick check: %q %v", problem, err)
	}
	if hits, err := s.SearchKeyword(context.Background(), "pricing", 5); err != nil || len(hits) == 0 {
		t.Fatalf("search: %d %v", len(hits), err)
	}
	// It cannot write, whatever is asked of it.
	if err := s.SetMeta("probe", "1"); err == nil {
		t.Fatal("a read-only store accepted a write")
	}
	if err := s.MarkStale("x"); err == nil {
		t.Fatal("a read-only store accepted a write")
	}
	if s.Changed() {
		t.Fatal("reported a change nobody made")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("the index file changed")
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatalf("the index directory changed:\n%v\n%v", before, after)
	}
}

func TestOpenReadOnlyNeverCreates(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "sub", "index.sqlite")
	if _, err := OpenReadOnly(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing index: %v", err)
	}
	if entries, _ := os.ReadDir(base); len(entries) != 0 {
		t.Fatalf("something was created: %v", entries)
	}
	// A link where the index should be is not followed.
	real := builtIndex(t)
	link := filepath.Join(base, "index.sqlite")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if _, err := OpenReadOnly(link); err == nil {
		t.Fatal("a symbolic link was opened as the index")
	}
	// A directory is not an index either.
	if _, err := OpenReadOnly(base); err == nil {
		t.Fatal("a directory was opened as the index")
	}
}

func TestOpenReadOnlySchemaAndDamage(t *testing.T) {
	// Another schema version: reported, and the file is left as it is.
	file := builtIndex(t)
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '0' WHERE key = ?`, MetaSchemaVersion); err != nil {
		t.Fatal(err)
	}
	s.Close()
	sum, before := fileSum(t, file), snapshot(t, filepath.Dir(file))
	var schema *SchemaError
	if _, err := OpenReadOnly(file); !errors.As(err, &schema) || schema.Found != "0" || schema.Plan == nil || !schema.Plan.Destructive {
		t.Fatalf("another version: %v", err)
	}
	if fileSum(t, file) != sum || !reflect.DeepEqual(snapshot(t, filepath.Dir(file)), before) {
		t.Fatal("an index of another version was changed")
	}

	// A database that is not an idxr index.
	empty := filepath.Join(t.TempDir(), "index.sqlite")
	s, err = Open(empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DROP TABLE meta`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := OpenReadOnly(empty); !errors.As(err, &schema) || schema.Plan == nil || !schema.Plan.Destructive {
		t.Fatalf("no meta table: %v", err)
	}

	// A file that is not a database.
	junk := filepath.Join(t.TempDir(), "index.sqlite")
	content := []byte("this is not a database, it is someone's file")
	os.WriteFile(junk, content, 0o600)
	var broken *DamagedError
	if _, err := OpenReadOnly(junk); !errors.As(err, &broken) || broken.Path != junk {
		t.Fatalf("junk file: %v", err)
	}
	if now, _ := os.ReadFile(junk); !bytes.Equal(now, content) {
		t.Fatal("the junk file was changed")
	}

	// A real index with pages overwritten: found at the open or by the
	// integrity check, and never reported as sound.
	file = builtIndex(t)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 5*4096 {
		t.Fatalf("the fixture index is only %d bytes", len(data))
	}
	for i := 4096; i < len(data); i++ {
		data[i] = 0xff
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = OpenReadOnly(file)
	if err != nil {
		if !errors.As(err, &broken) {
			t.Fatalf("overwritten pages: %v", err)
		}
		return
	}
	defer s.Close()
	if problem, err := s.QuickCheck(context.Background()); err != nil || problem == "" {
		t.Fatalf("the integrity check passed a damaged index: %q %v", problem, err)
	}
	if s.Changed() {
		t.Fatal("damage was mistaken for a concurrent write")
	}
}

// An index whose write-ahead log holds changes is not opened: reading it
// would write the log's companion file, and after a crashed run recover the
// log. That holds while a writer is live, after a crash that left the log and
// its companion file, and for a log left alone.
func TestOpenReadOnlyPendingWAL(t *testing.T) {
	src := filepath.Join(t.TempDir(), "index.sqlite")
	s, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(MetaRootPath, "/notes"); err != nil {
		t.Fatal(err)
	}

	// While the writer is open the log holds the schema and the folder.
	live := snapshot(t, filepath.Dir(src))
	liveLog, liveShm := fileSum(t, src+"-wal"), fileSum(t, src+"-shm")
	if _, err := OpenReadOnly(src); !errors.Is(err, ErrPendingWAL) {
		t.Fatalf("an index a writer has open: %v", err)
	}
	if after := snapshot(t, filepath.Dir(src)); !reflect.DeepEqual(after, live) ||
		fileSum(t, src+"-wal") != liveLog || fileSum(t, src+"-shm") != liveShm {
		t.Fatal("the live writer's files were touched")
	}

	// Copy the files as a killed run leaves them: with the companion file,
	// and without it.
	crashed, alone := t.TempDir(), t.TempDir()
	for dir, suffixes := range map[string][]string{crashed: {"", "-wal", "-shm"}, alone: {"", "-wal"}} {
		for _, suffix := range suffixes {
			data, err := os.ReadFile(src + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if suffix == "-wal" && len(data) == 0 {
				t.Fatal("the writer left no log to copy")
			}
			if err := os.WriteFile(filepath.Join(dir, "index.sqlite"+suffix), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.Close()

	for name, dir := range map[string]string{"log and companion file": crashed, "log alone": alone} {
		file := filepath.Join(dir, "index.sqlite")
		before := snapshot(t, dir)
		sums := map[string]string{}
		for rel := range before {
			if rel != "." {
				sums[rel] = fileSum(t, filepath.Join(dir, rel))
			}
		}
		if _, err := OpenReadOnly(file); !errors.Is(err, ErrPendingWAL) {
			t.Fatalf("%s: %v", name, err)
		}
		if after := snapshot(t, dir); !reflect.DeepEqual(after, before) {
			t.Fatalf("%s: the files were touched:\n%v\n%v", name, before, after)
		}
		for rel, sum := range sums {
			if fileSum(t, filepath.Join(dir, rel)) != sum {
				t.Fatalf("%s: %s was written", name, rel)
			}
		}
		// The writing open recovers it, as the next indexing run does.
		w, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		if root, _ := w.Meta(MetaRootPath); root != "/notes" {
			t.Fatalf("%s: recovered root %q", name, root)
		}
		w.Close()
	}
}

// An index another run has open and has not written to is read, and still
// nothing is touched.
func TestOpenReadOnlyNextToAnIdleReader(t *testing.T) {
	file := builtIndex(t)
	other, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, _, err := other.Counts(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(file)
	before, sum := snapshot(t, dir), fileSum(t, file)
	s, err := OpenReadOnly(file)
	if err != nil {
		t.Fatalf("an index an idle run has open: %v", err)
	}
	if problem, err := s.QuickCheck(context.Background()); err != nil || problem != "" {
		t.Fatalf("%q %v", problem, err)
	}
	s.Close()
	if after := snapshot(t, dir); !reflect.DeepEqual(after, before) || fileSum(t, file) != sum {
		t.Fatalf("the open index was touched:\n%v\n%v", before, after)
	}
}

func TestReadOnlyStoreSeesAConcurrentWrite(t *testing.T) {
	file := builtIndex(t)
	ro, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	w, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.SetMeta("probe", "1"); err != nil {
		t.Fatal(err)
	}
	if !ro.Changed() {
		t.Fatal("a write by another run went unnoticed")
	}
	if w.Changed() {
		t.Fatal("a writing store reports changes")
	}
}

func TestQuickCheckIsInterrupted(t *testing.T) {
	s, err := OpenReadOnly(builtIndex(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if problem, err := s.QuickCheck(ctx); !errors.Is(err, context.Canceled) || problem != "" {
		t.Fatalf("%q %v", problem, err)
	}
}
