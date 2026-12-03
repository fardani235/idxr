package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
)

// ErrPendingWAL reports an index with a write-ahead log that holds changes:
// another run has the index open and has written to it, or an indexing run
// was interrupted. Reading such an index means writing its companion file,
// and after an interrupted run it means recovering the log, so a read-only
// open does neither and reports this instead.
var ErrPendingWAL = errors.New("a write-ahead log is pending")

// DamagedError reports an index file that SQLite cannot read as a database.
type DamagedError struct {
	Path   string
	Reason string
}

func (e *DamagedError) Error() string {
	return fmt.Sprintf("index %s is damaged: %s", e.Path, e.Reason)
}

// readOnly is what a read-only store remembers about the file it opened, so
// a caller can tell a damaged index from one another run wrote meanwhile.
type readOnly struct {
	size  int64
	mtime time.Time
}

// OpenReadOnly opens an existing index without writing anything: not the
// file, not its directory, not a lock file, and not the companion files of
// its write-ahead log. It never creates an index and never replaces one.
//
// SQLite's own read-only mode is not enough for that. On a write-ahead-log
// database it creates the two companion files when they are absent, writes
// the shared-memory one whenever it reads, and rebuilds it from the log after
// a crashed run. So the index is opened as an immutable file, which touches
// nothing and takes no lock, and only when no log with content is pending;
// an index with one returns ErrPendingWAL and is not opened.
//
// The schema is checked as in Open, and nothing is upgraded. An index of an
// older version returns a *SchemaError whose Plan says what the next run that
// may write does: upgrade it in place, or rebuild it and why. An index of a
// newer version returns a *NewerSchemaError. A file that is not a database
// returns a *DamagedError.
func OpenReadOnly(path string) (*Store, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("index path %s is not a regular file", path)
	}
	if pendingWAL(path) {
		return nil, ErrPendingWAL
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() + "?mode=ro&immutable=1"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, path: path, ro: &readOnly{size: info.Size(), mtime: info.ModTime()}}

	fail := func(err error) (*Store, error) {
		db.Close()
		return nil, err
	}
	var tables, meta int
	if err := db.QueryRow(`SELECT count(*), coalesce(sum(name = 'meta'), 0) FROM sqlite_master WHERE type = 'table'`).Scan(&tables, &meta); err != nil {
		if damaged(err) {
			return fail(&DamagedError{Path: path, Reason: err.Error()})
		}
		return fail(err)
	}
	if meta == 0 {
		// Not an idxr index: no tables at all, or none that records a version.
		return fail(schemaPlan(path, ""))
	}
	found, err := s.Meta(MetaSchemaVersion)
	switch {
	case err != nil && damaged(err):
		return fail(&DamagedError{Path: path, Reason: err.Error()})
	case err != nil:
		// A read that failed says nothing about the schema.
		return fail(err)
	case found != currentVersion():
		return fail(schemaPlan(path, found))
	}
	return s, nil
}

// schemaPlan is the error for an index that records version found: what a
// writing run would do about it, or that it is newer than this build.
func schemaPlan(path, found string) error {
	plan, err := PlanUpgrade(found)
	if err != nil {
		return newerAt(err, path)
	}
	return &SchemaError{Path: path, Found: found, Plan: &plan}
}

// pendingWAL reports whether a write-ahead log with content lies next to the
// index.
func pendingWAL(path string) bool {
	info, err := os.Lstat(path + "-wal")
	return err == nil && info.Size() > 0
}

// SQLite primary result codes for a file that is not a usable database.
const (
	sqliteCorrupt = 11
	sqliteNotADB  = 26
)

// damaged reports whether err is SQLite saying the file itself is broken.
func damaged(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code() & 0xff
	return code == sqliteCorrupt || code == sqliteNotADB
}

// Changed reports whether the index file was written since a read-only open.
// An immutable read takes no lock, so a run that writes the index meanwhile
// can make a healthy index read as damaged; a caller checks this before it
// believes a failure. It is always false for a store from Open.
func (s *Store) Changed() bool {
	if s.ro == nil {
		return false
	}
	info, err := os.Lstat(s.path)
	if err != nil {
		return true
	}
	return info.Size() != s.ro.size || !info.ModTime().Equal(s.ro.mtime) || pendingWAL(s.path)
}

// QuickCheck asks SQLite to verify the structure of the index. problem is
// empty for a sound index and otherwise the first line of the result. An
// error means the check could not run, such as when ctx ends first.
func (s *Store) QuickCheck(ctx context.Context) (problem string, err error) {
	var line string
	err = s.db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&line)
	switch {
	case err != nil && ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil && damaged(err):
		return err.Error(), nil
	case err != nil:
		return "", err
	case line == "ok":
		return "", nil
	}
	return line, nil
}
