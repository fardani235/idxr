package index

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// cacheIndex builds an index of a copy of the fixtures in the cache base and
// closes it, as a finished run leaves it. It returns the folder and the id.
func cacheIndex(t *testing.T, base string) (folder, id string) {
	t.Helper()
	folder, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(base, folder)
	ix := indexerAt(t, folder, file)
	mustRun(t, ix)
	if err := ix.Store.Close(); err != nil {
		t.Fatal(err)
	}
	return folder, CacheID(folder)
}

func entryByID(t *testing.T, entries []CacheEntry, id string) CacheEntry {
	t.Helper()
	for _, e := range entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no entry %s in %+v", id, entries)
	return CacheEntry{}
}

func setRaw(t *testing.T, file, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
}

func mkdirEntry(t *testing.T, base, id string) string {
	t.Helper()
	dir := filepath.Join(base, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIsCacheID(t *testing.T) {
	good := strings.Repeat("0123456789abcdef", 2)
	if !IsCacheID(good) {
		t.Fatal(good)
	}
	for _, bad := range []string{"", good[:31], good + "0", strings.ToUpper(good), "../" + good[3:], good[:31] + "/",
		good[:31] + "g", good[:16] + ".." + good[18:], good[:31] + "\x00"} {
		if IsCacheID(bad) {
			t.Errorf("%q is an id", bad)
		}
	}
	if id := CacheID("/some/folder"); !IsCacheID(id) {
		t.Fatalf("CacheID gave %q", id)
	}
	dir, _ := Location("/base", "/some/folder")
	if filepath.Base(dir) != CacheID("/some/folder") {
		t.Fatal("CacheID differs from Location")
	}
}

// cache-management 1.1: every 32-hex directory is an entry, whatever it
// holds; nothing else is.
func TestListCacheEntries(t *testing.T) {
	base := t.TempDir()
	folder, id := cacheIndex(t, base)

	// An older schema: the folder is read without the gate.
	oldFolder, oldID := cacheIndex(t, base)
	setRaw(t, filepath.Join(base, oldID, "index.sqlite"), `UPDATE meta SET value = '1' WHERE key = ?`, MetaSchemaVersion)
	if _, err := OpenReadOnly(filepath.Join(base, oldID, "index.sqlite")); err == nil {
		t.Fatal("the older schema passed the gate; the test proves nothing")
	}
	// An index that records no folder.
	_, noneID := cacheIndex(t, base)
	setRaw(t, filepath.Join(base, noneID, "index.sqlite"), `DELETE FROM meta WHERE key = ?`, MetaRootPath)
	// A damaged index, an empty directory, a database with no meta table.
	damagedID := strings.Repeat("d", 32)
	writeFile(t, filepath.Join(mkdirEntry(t, base, damagedID), "index.sqlite"), strings.Repeat("not a database ", 500))
	emptyID := strings.Repeat("e", 32)
	mkdirEntry(t, base, emptyID)
	bareID := strings.Repeat("b", 32)
	setRaw(t, filepath.Join(mkdirEntry(t, base, bareID), "index.sqlite"), `CREATE TABLE other(x)`)
	// Not entries: a 32-hex file, a 32-hex link to a directory, an
	// uppercase name, another name, and the leftover of a removal.
	writeFile(t, filepath.Join(base, strings.Repeat("f", 32)), "x")
	if err := os.Symlink(filepath.Join(base, emptyID), filepath.Join(base, strings.Repeat("c", 32))); err != nil {
		t.Fatal(err)
	}
	mkdirEntry(t, base, strings.Repeat("A", 32))
	mkdirEntry(t, base, "notes")
	mkdirEntry(t, base, ".removing-"+strings.Repeat("a", 32)+"-0011223344556677")

	entries, err := ListCache(base)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{id: folder, oldID: oldFolder, noneID: "", damagedID: "", emptyID: "", bareID: ""}
	if len(entries) != len(want) {
		t.Fatalf("%d entries, want %d: %+v", len(entries), len(want), entries)
	}
	for i, e := range entries {
		if i > 0 && entries[i-1].ID >= e.ID {
			t.Fatal("the entries are not ordered by id")
		}
		f, ok := want[e.ID]
		if !ok {
			t.Fatalf("unexpected entry %s", e.ID)
		}
		if e.Folder != f {
			t.Errorf("%s: folder %q, want %q", e.ID, e.Folder, f)
		}
		if e.Dir != filepath.Join(base, e.ID) || e.Held {
			t.Errorf("%s: %+v", e.ID, e)
		}
	}
	if e := entryByID(t, entries, damagedID); e.Size != int64(len(strings.Repeat("not a database ", 500))) || e.LastChange.IsZero() {
		t.Errorf("damaged: %+v", e)
	}
	if e := entryByID(t, entries, emptyID); e.Size != 0 || !e.LastChange.IsZero() {
		t.Errorf("empty: %+v", e)
	}
	if e := entryByID(t, entries, id); e.Size == 0 || e.LastChange.IsZero() {
		t.Errorf("normal: %+v", e)
	}
}

// A missing cache base has no entry and is not an error.
func TestListCacheMissingBase(t *testing.T) {
	entries, err := ListCache(filepath.Join(t.TempDir(), "absent"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("%v %v", entries, err)
	}
}

// A journal that is pending holds the folder an indexing run recorded; it is
// still named, and the run's files are not disturbed.
func TestRecordedFolderWithPendingJournal(t *testing.T) {
	base := t.TempDir()
	folder, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(base, folder)
	ix := indexerAt(t, folder, file) // left open: the log is not checkpointed
	mustRun(t, ix)
	if !pendingWAL(file) {
		t.Skip("the run left no pending log")
	}
	// The immutable read alone does not see the log, so this is the
	// fallback at work.
	if got, _ := readRootPath(file, "mode=ro&immutable=1"); got != "" {
		t.Fatalf("the folder is in the main file already (%q); the test proves nothing", got)
	}
	got, err := RecordedFolder(file)
	if err != nil || got != folder {
		t.Fatalf("%q %v, want %q", got, err, folder)
	}
	entries, err := ListCache(base)
	if err != nil || len(entries) != 1 || entries[0].Folder != folder {
		t.Fatalf("%+v %v", entries, err)
	}
	// The run's index still works.
	if v, err := ix.Store.Meta(MetaRootPath); err != nil || v != folder {
		t.Fatalf("%q %v", v, err)
	}
}

// cache-management 1.2: the size counts every file by name, a link by its own
// length; the last change leaves out the lock files, the shared-memory file,
// and an empty write-ahead log.
func TestCacheSizeAndLastChange(t *testing.T) {
	base := t.TempDir()
	id := strings.Repeat("1", 32)
	dir := mkdirEntry(t, base, id)
	writeFile(t, filepath.Join(dir, "index.sqlite"), strings.Repeat("a", 1000))
	writeFile(t, filepath.Join(dir, "index.sqlite-wal"), strings.Repeat("b", 300))
	writeFile(t, filepath.Join(dir, "index.sqlite-shm"), strings.Repeat("c", 70))
	writeFile(t, filepath.Join(dir, "open.lock"), "")
	writeFile(t, filepath.Join(dir, "write.lock"), "")
	// A link to a large file outside counts its own length.
	outside := filepath.Join(t.TempDir(), "big")
	writeFile(t, outside, strings.Repeat("x", 1<<20))
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	linkInfo, err := os.Lstat(filepath.Join(dir, "link"))
	if err != nil {
		t.Fatal(err)
	}
	// A hard link counts for each name.
	if err := os.Link(filepath.Join(dir, "index.sqlite-wal"), filepath.Join(dir, "hard")); err != nil {
		t.Fatal(err)
	}
	// A link to a directory outside is not walked.
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(dir, "dirlink")); err != nil {
		t.Fatal(err)
	}
	dirLinkInfo, err := os.Lstat(filepath.Join(dir, "dirlink"))
	if err != nil {
		t.Fatal(err)
	}

	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	newest := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	future := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, when := range map[string]time.Time{"index.sqlite": old, "index.sqlite-wal": newest, "index.sqlite-shm": future,
		"open.lock": future, "write.lock": future, "hard": newest} {
		if err := os.Chtimes(filepath.Join(dir, name), when, when); err != nil {
			t.Fatal(err)
		}
	}
	// The links were made now, after every file's time: a link is not a
	// use of the index, so its time is left out.

	entries, err := ListCache(base)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%+v %v", entries, err)
	}
	e := entries[0]
	want := int64(1000+300+70+300) + linkInfo.Size() + dirLinkInfo.Size()
	if e.Size != want {
		t.Errorf("size %d, want %d", e.Size, want)
	}
	if !e.LastChange.Equal(newest) {
		t.Errorf("last change %v, want %v", e.LastChange, newest)
	}
}

// An entry whose files cannot be read is still listed, with what is known.
func TestCacheEntryWithNoReadableFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not restrict this user")
	}
	base := t.TempDir()
	id := strings.Repeat("2", 32)
	dir := mkdirEntry(t, base, id)
	writeFile(t, filepath.Join(dir, "index.sqlite"), "x")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	entries, err := ListCache(base)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%+v %v", entries, err)
	}
	if e := entries[0]; e.ID != id || e.Folder != "" || e.Size != 0 || !e.LastChange.IsZero() || e.Held {
		t.Fatalf("%+v", e)
	}
}

// cache-management 2.1 and 2.2: a held lock is seen, an idle index is not,
// and a probe creates nothing.
func TestCacheLockProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	base := t.TempDir()
	_, id := cacheIndex(t, base)
	file := filepath.Join(base, id, "index.sqlite")
	emptyID := strings.Repeat("e", 32)
	mkdirEntry(t, base, emptyID)
	before := snapshot(t, base)

	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{id + "/write.lock", id + "/open.lock", emptyID + "/write.lock"} {
		if held, err := probeLock(root, name); held || err != nil {
			t.Fatalf("%s: idle index held=%v err=%v", name, held, err)
		}
	}
	if entries, _ := ListCache(base); entryByID(t, entries, id).Held {
		t.Fatal("an idle index is held")
	}
	if after := snapshot(t, base); !sameTree(before, after) {
		t.Fatalf("a probe changed the cache:\n%v\n%v", before, after)
	}

	for _, lock := range []string{"write.lock", "open.lock"} {
		unlock, err := lockFile(context.Background(), filepath.Join(filepath.Dir(file), lock))
		if err != nil {
			t.Fatal(err)
		}
		if held, err := probeLock(root, id+"/"+lock); !held || err != nil {
			t.Fatalf("%s held by a run: held=%v err=%v", lock, held, err)
		}
		if entries, _ := ListCache(base); !entryByID(t, entries, id).Held {
			t.Fatalf("%s: the entry is not held", lock)
		}
		unlock()
	}
	// An open idle session takes no lock: the known limit.
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if entries, _ := ListCache(base); entryByID(t, entries, id).Held {
		t.Fatal("an open idle index is held")
	}
}

// A read-only cache is listed and probed.
func TestCacheReadOnlyBase(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not restrict this user")
	}
	base := t.TempDir()
	folder, id := cacheIndex(t, base)
	dir := filepath.Join(base, id)
	os.Remove(filepath.Join(dir, "open.lock"))
	for _, d := range []string{dir, base} {
		if err := os.Chmod(d, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(base, 0o700); os.Chmod(dir, 0o700) })
	before := snapshot(t, base)
	entries, err := ListCache(base)
	if err != nil || len(entries) != 1 || entries[0].Folder != folder {
		t.Fatalf("%+v %v", entries, err)
	}
	if _, err := RemoveCacheEntry(base, id, ""); err == nil {
		t.Fatal("removed from a read-only cache")
	}
	if after := snapshot(t, base); !sameTree(before, after) {
		t.Fatalf("the cache changed:\n%v\n%v", before, after)
	}
}

// cache-management 4.x: removal by id takes one entry and nothing else.
func TestRemoveCacheEntry(t *testing.T) {
	base := t.TempDir()
	folder, id := cacheIndex(t, base)
	otherFolder, otherID := cacheIndex(t, base)
	notes := snapshot(t, folder)

	// A folder that differs from the recorded one is refused.
	var mismatch *FolderMismatchError
	if _, err := RemoveCacheEntry(base, id, otherFolder); !errors.As(err, &mismatch) || mismatch.Recorded != folder {
		t.Fatalf("mismatch: %v", err)
	}
	e, err := RemoveCacheEntry(base, id, folder)
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != id || e.Folder != folder || e.Size == 0 || e.Held {
		t.Fatalf("%+v", e)
	}
	if _, err := os.Lstat(filepath.Join(base, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("still there: %v", err)
	}
	if entries, _ := ListCache(base); len(entries) != 1 || entries[0].ID != otherID {
		t.Fatalf("the other entry: %+v", entries)
	}
	if after := snapshot(t, folder); !sameTree(notes, after) {
		t.Fatal("the folder changed")
	}
	// Nothing else is left in the cache base.
	names, _ := os.ReadDir(base)
	if len(names) != 1 || names[0].Name() != otherID {
		t.Fatalf("left behind: %v", names)
	}
	// Removed once; a second time there is no entry.
	if _, err := RemoveCacheEntry(base, id, ""); !errors.Is(err, ErrNoEntry) {
		t.Fatalf("again: %v", err)
	}
}

func TestRemoveCacheEntryRefusals(t *testing.T) {
	base := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(target, "keep"), "keep")

	fileID := strings.Repeat("f", 32)
	writeFile(t, filepath.Join(base, fileID), "x")
	linkID := strings.Repeat("c", 32)
	if err := os.Symlink(target, filepath.Join(base, linkID)); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, base)
	for _, c := range []struct {
		id   string
		want error
	}{
		{strings.Repeat("0", 32), ErrNoEntry},
		{fileID, ErrNotEntry},
		{linkID, ErrNotEntry},
		{"..", ErrBadID},
		{"../" + strings.Repeat("0", 29), ErrBadID},
		{strings.ToUpper(strings.Repeat("ab", 16)), ErrBadID},
		{"", ErrBadID},
	} {
		if _, err := RemoveCacheEntry(base, c.id, ""); !errors.Is(err, c.want) {
			t.Errorf("%q: %v, want %v", c.id, err, c.want)
		}
	}
	if after := snapshot(t, base); !sameTree(before, after) {
		t.Fatal("the cache changed")
	}
	if data, err := os.ReadFile(filepath.Join(target, "keep")); err != nil || string(data) != "keep" {
		t.Fatal("the link was followed")
	}
	if _, err := RemoveCacheEntry(filepath.Join(base, "absent"), strings.Repeat("0", 32), ""); !errors.Is(err, ErrNoCache) {
		t.Fatalf("missing cache: %v", err)
	}
}

// A link inside an entry is removed, not followed.
func TestRemoveCacheEntryDoesNotFollowLinks(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "keep"), "keep")
	id := strings.Repeat("3", 32)
	dir := mkdirEntry(t, base, id)
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "keep"), filepath.Join(dir, "index.sqlite")); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveCacheEntry(base, id, "/whatever"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(data) != "keep" {
		t.Fatalf("followed a link: %v", err)
	}
}

// A damaged index is removed by its id, with no folder to compare.
func TestRemoveDamagedEntryByID(t *testing.T) {
	base := t.TempDir()
	id := strings.Repeat("d", 32)
	writeFile(t, filepath.Join(mkdirEntry(t, base, id), "index.sqlite"), "garbage")
	if _, err := RemoveCacheEntry(base, id, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(base, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("still there")
	}
}

// cache-management 4.3: an entry a run holds is kept; an open idle index is
// removed, the known limit.
func TestRemoveHeldEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	base := t.TempDir()
	_, id := cacheIndex(t, base)
	dir := filepath.Join(base, id)
	for _, lock := range []string{"write.lock", "open.lock"} {
		unlock, err := lockFile(context.Background(), filepath.Join(dir, lock))
		if err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, base)
		var held *HeldError
		if _, err := RemoveCacheEntry(base, id, ""); !errors.As(err, &held) || held.Lock != lock || held.ID != id {
			t.Fatalf("%s: %v", lock, err)
		}
		if after := snapshot(t, base); !sameTree(before, after) {
			t.Fatalf("%s: the cache changed", lock)
		}
		unlock()
	}
	// While the removal holds the locks, a run waits for them.
	s, err := Open(filepath.Join(dir, "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := RemoveCacheEntry(base, id, ""); err != nil {
		t.Fatalf("an open idle index: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("still there")
	}
}

// sameTree compares snapshots by mode, size, and time.
func sameTree(a, b map[string]entry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A run that waits on a lock while the entry is removed under it does not
// end up holding a lock on the deleted file, which no other run would see:
// a waiter on open.lock takes the lock in the directory it makes again, and
// a waiter on write.lock, whose index is gone, fails.
func TestRemoveUnderAWaitingRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	for _, lock := range []string{openLockName, writeLockName} {
		t.Run(lock, func(t *testing.T) {
			base := t.TempDir()
			id := strings.Repeat("7", 32)
			dir := mkdirEntry(t, base, id)
			file := filepath.Join(dir, "index.sqlite")
			writeFile(t, filepath.Join(dir, lock), "")
			// The removal holds the lock, as RemoveCacheEntry does.
			root, err := os.OpenRoot(base)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			release, held, err := holdLock(root, id+"/"+lock)
			if err != nil || held {
				t.Fatal(held, err)
			}
			type got struct {
				unlock func()
				err    error
			}
			waiter := make(chan got, 1)
			go func() {
				var g got
				if lock == openLockName {
					g.unlock, g.err = lockOpen(file)
				} else {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					g.unlock, g.err = lockWrite(ctx, file)
				}
				waiter <- g
			}()
			time.Sleep(150 * time.Millisecond) // the waiter is polling
			if err := root.Rename(id, ".removing-test"); err != nil {
				t.Fatal(err)
			}
			if err := root.RemoveAll(".removing-test"); err != nil {
				t.Fatal(err)
			}
			release()
			g := <-waiter
			if lock == writeLockName {
				if g.err == nil {
					g.unlock()
					t.Fatal("a writer took a lock on a removed index")
				}
				return
			}
			if g.err != nil {
				t.Fatal(g.err)
			}
			defer g.unlock()
			// The lock it holds is the one at the path: another run waits,
			// and a removal sees it held.
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			if again, err := lockFile(ctx, filepath.Join(dir, lock)); err == nil {
				again()
				t.Fatal("a second run took the lock the first holds")
			}
			var heldErr *HeldError
			if _, err := RemoveCacheEntry(base, id, ""); !errors.As(err, &heldErr) {
				t.Fatalf("removed an entry a run holds: %v", err)
			}
		})
	}
}

// An empty write-ahead log is the one a read-only question creates; it is not
// a change of the index.
func TestLastChangeIgnoresAnEmptyLog(t *testing.T) {
	base := t.TempDir()
	id := strings.Repeat("3", 32)
	dir := mkdirEntry(t, base, id)
	writeFile(t, filepath.Join(dir, "index.sqlite"), "x")
	writeFile(t, filepath.Join(dir, "index.sqlite-wal"), "")
	writeFile(t, filepath.Join(dir, "index.sqlite-shm"), "")
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	future := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"index.sqlite"} {
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"index.sqlite-wal", "index.sqlite-shm"} {
		if err := os.Chtimes(filepath.Join(dir, name), future, future); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := ListCache(base)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%+v %v", entries, err)
	}
	if e := entries[0]; !e.LastChange.Equal(old) {
		t.Fatalf("last change %v, want %v", e.LastChange, old)
	}
}

// The folder is read when the cache base is relative, as an exported caller
// may give it.
func TestRecordedFolderWithARelativePath(t *testing.T) {
	base := t.TempDir()
	folder, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(base, folder)
	ix := indexerAt(t, folder, file)
	mustRun(t, ix)
	ix.Store.Close()
	parent := filepath.Dir(base)
	t.Chdir(parent)
	rel, err := filepath.Rel(parent, file)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RecordedFolder(rel)
	if err != nil || got != folder {
		t.Fatalf("%q %v, want %q", got, err, folder)
	}
}
