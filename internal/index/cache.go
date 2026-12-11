package index

import (
	"cmp"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"
)

// The cache: one directory per indexed folder under the cache base, named by
// a hash of the folder path (see Location). These functions list, measure,
// and remove those directories without opening an index the way a search
// does: no schema gate, no lock taken for longer than a removal, and nothing
// written by a list.

// CacheIDLength is the length of an entry's id, the name of its directory:
// 16 bytes as lowercase hex.
const CacheIDLength = 32

// indexFileName is the index file inside an entry.
const indexFileName = "index.sqlite"

// CacheEntry is one directory of the cache.
type CacheEntry struct {
	// ID is the directory's name, 32 lowercase hex characters.
	ID string
	// Dir is the directory's path.
	Dir string
	// Folder is the folder the index records it was built from, or "" when
	// that cannot be read: no index, a damaged one, or none recorded.
	Folder string
	// Size is the sum of the lengths of the files under Dir. A symbolic
	// link counts as its own length and is not followed; a hard link counts
	// for each name, so the value is an upper bound on what a removal frees.
	Size int64
	// LastChange is the newest modification time of the index files under Dir,
	// without the lock files, the shared-memory file, and an empty write-ahead
	// log. It is zero when there is none.
	LastChange time.Time
	// Held reports that a run holds the open or the write lock.
	Held bool
}

// Errors of RemoveCacheEntry.
var (
	// ErrNoCache reports a cache base that does not exist.
	ErrNoCache = errors.New("the cache directory does not exist")
	// ErrNoEntry reports an id with no entry in the cache.
	ErrNoEntry = errors.New("no such cache entry")
	// ErrNotEntry reports an id that names a file, a link, or anything else
	// that is not a directory.
	ErrNotEntry = errors.New("not a cache directory")
	// ErrBadID reports an id that is not 32 lowercase hex characters.
	ErrBadID = errors.New("not a cache id")
)

// HeldError reports an entry a run holds, by the lock it holds.
type HeldError struct {
	ID, Lock string
}

func (e *HeldError) Error() string {
	return fmt.Sprintf("a run holds the index %s (%s)", e.ID, e.Lock)
}

// FolderMismatchError reports an entry whose index records another folder
// than the one given.
type FolderMismatchError struct {
	ID, Given, Recorded string
}

func (e *FolderMismatchError) Error() string {
	return fmt.Sprintf("the index %s records the folder %s, not %s", e.ID, e.Recorded, e.Given)
}

// LeftoverError reports a removal that took the entry out of the cache but
// could not delete all of it. Path is what is left, under a name the list
// does not show.
type LeftoverError struct {
	Path string
	Err  error
}

func (e *LeftoverError) Error() string {
	return fmt.Sprintf("the entry was taken out of the cache, but %s could not be deleted: %v", e.Path, e.Err)
}

func (e *LeftoverError) Unwrap() error { return e.Err }

// IsCacheID reports whether name is an entry id: exactly 32 lowercase hex
// characters. Nothing else is, so an id can never name a path outside its
// own directory.
func IsCacheID(name string) bool {
	if len(name) != CacheIDLength {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CacheID is the id of the entry for a folder path: the name of the
// directory Location gives.
func CacheID(root string) string {
	dir, _ := Location("", root)
	return filepath.Base(dir)
}

// ListCache returns every entry in the cache base, ordered by id. A missing
// cache base has no entry. It writes nothing: a lock is probed without being
// created, and an index is read as an immutable file unless a journal is
// pending (see RecordedFolder).
func ListCache(base string) ([]CacheEntry, error) {
	root, err := os.OpenRoot(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	names, err := dir.Readdirnames(-1)
	dir.Close()
	if err != nil {
		return nil, err
	}
	entries := []CacheEntry{}
	for _, name := range names {
		if !IsCacheID(name) {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() {
			// A stray file, a link, or one removed meanwhile.
			continue
		}
		entries = append(entries, readEntry(root, base, name))
	}
	slices.SortFunc(entries, func(a, b CacheEntry) int { return cmp.Compare(a.ID, b.ID) })
	return entries, nil
}

// readEntry measures one entry. Nothing in it fails: what cannot be read is
// left unknown.
func readEntry(root *os.Root, base, id string) CacheEntry {
	e := CacheEntry{ID: id, Dir: filepath.Join(base, id)}
	e.Size, e.LastChange = measure(root, id)
	if info, err := root.Lstat(path.Join(id, indexFileName)); err == nil && info.Mode().IsRegular() {
		e.Folder, _ = RecordedFolder(filepath.Join(e.Dir, indexFileName))
	}
	e.Held = lockHeld(root, id)
	return e
}

// measure walks an entry without following a link. The size counts regular
// files and links, each by its own length; the last change is the newest time
// among the regular files, without the lock files, the shared-memory file, and
// an empty write-ahead log, which a read-only question creates and removes. A
// part that cannot be read is skipped.
func measure(root *os.Root, id string) (size int64, last time.Time) {
	fs.WalkDir(root.FS(), id, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
			return nil
		}
		size += info.Size()
		if !info.Mode().IsRegular() {
			return nil
		}
		if name := path.Base(p); path.Dir(p) == id {
			switch name {
			case openLockName, writeLockName, indexFileName + "-shm":
				return nil
			case indexFileName + "-wal":
				if info.Size() == 0 {
					return nil // the empty log of a read-only open
				}
			}
		}
		if t := info.ModTime(); t.After(last) {
			last = t
		}
		return nil
	})
	return size, last
}

// RecordedFolder reads the folder an index records, without the schema
// gate: any file with a meta table that holds root_path names its folder,
// whatever version it records. It returns "" and no error for an index that
// records none.
//
// The file is read as immutable, which takes no lock and writes nothing.
// That read does not see a write-ahead log, and an indexing run records the
// folder in one, so when a log with content is pending and the immutable read
// found nothing, the file is read once more in SQLite's read-only mode, which
// reads the log and may write its shared-memory file. Either read runs no
// function a schema names.
func RecordedFolder(file string) (string, error) {
	folder, err := readRootPath(file, "mode=ro&immutable=1")
	if folder == "" && pendingWAL(file) {
		folder, err = readRootPath(file, "mode=ro&_pragma=busy_timeout(1000)")
	}
	return folder, err
}

func readRootPath(file, mode string) (string, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String() + "?" + mode +
		"&_pragma=trusted_schema(0)&_pragma=query_only(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var folder string
	err = db.QueryRow(`SELECT value FROM meta WHERE key = ?`, MetaRootPath).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return folder, nil
}

// lockHeld reports whether a run holds either lock of an entry. A lock that
// cannot be probed is taken as not held.
func lockHeld(root *os.Root, id string) bool {
	for _, name := range []string{writeLockName, openLockName} {
		if held, _ := probeLock(root, path.Join(id, name)); held {
			return true
		}
	}
	return false
}

// RemoveCacheEntry removes the entry id from the cache base and nothing
// else. When folder is not "", the index must not record another folder; an
// index whose folder cannot be read is removed without the comparison.
//
// It refuses an id that is not one, a missing cache base (ErrNoCache), a
// missing entry (ErrNoEntry), anything but a directory (ErrNotEntry), and an
// entry whose open or write lock a run holds (*HeldError). The locks are
// taken without waiting and kept until the entry is gone, so no run starts
// on it meanwhile. The entry is first renamed inside the cache base, which
// takes it out of the cache in one step and changes nothing when the cache
// base is read-only, and then deleted. Everything goes through the cache
// base as an os.Root: no path leaves it, and no link is followed.
func RemoveCacheEntry(base, id, folder string) (CacheEntry, error) {
	if !IsCacheID(id) {
		return CacheEntry{}, ErrBadID
	}
	root, err := os.OpenRoot(base)
	if errors.Is(err, fs.ErrNotExist) {
		return CacheEntry{}, ErrNoCache
	}
	if err != nil {
		return CacheEntry{}, err
	}
	defer root.Close()
	info, err := root.Lstat(id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return CacheEntry{}, ErrNoEntry
	case err != nil:
		return CacheEntry{}, err
	case !info.IsDir():
		return CacheEntry{}, ErrNotEntry
	}

	for _, name := range []string{writeLockName, openLockName} {
		unlock, held, err := holdLock(root, path.Join(id, name))
		if err != nil {
			return CacheEntry{}, fmt.Errorf("probe %s: %w", name, err)
		}
		if held {
			return CacheEntry{}, &HeldError{ID: id, Lock: name}
		}
		defer unlock()
	}

	e := readEntry(root, base, id)
	// The locks are ours now; readEntry saw them held by this process.
	e.Held = false
	if folder != "" && e.Folder != "" && e.Folder != folder {
		return e, &FolderMismatchError{ID: id, Given: folder, Recorded: e.Folder}
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return e, err
	}
	trash := ".removing-" + id + "-" + hex.EncodeToString(suffix[:])
	if err := root.Rename(id, trash); err != nil {
		return e, err
	}
	if err := root.RemoveAll(trash); err != nil {
		return e, &LeftoverError{Path: filepath.Join(base, trash), Err: err}
	}
	return e, nil
}
