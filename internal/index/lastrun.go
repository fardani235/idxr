package index

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// lastIndexedName is the file beside the index that records when the last
// indexing run completed. It is not part of the index: the schema does not
// know it, a rebuild that discards the index leaves it, and removing the
// cache entry removes it with everything else.
const lastIndexedName = "last-indexed"

// maxLastIndexedBytes bounds what is read of the file. A time is far
// shorter; a longer file is not one.
const maxLastIndexedBytes = 64

// LastIndexedPath is the file that records the last completed run of the
// index at file.
func LastIndexedPath(file string) string {
	return filepath.Join(filepath.Dir(file), lastIndexedName)
}

// LastIndexed is when the last indexing run of the index at file completed,
// in UTC. ok is false when no run has completed, or when the record cannot be
// read as a time: the file is beside an index, and what it holds is not
// trusted to be what this program wrote. It opens no index and writes
// nothing; a link is not followed.
func LastIndexed(file string) (at time.Time, ok bool) {
	path := LastIndexedPath(file)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxLastIndexedBytes {
		return time.Time{}, false
	}
	f, err := openNoFollow(path)
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return time.Time{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLastIndexedBytes+1))
	if err != nil || len(data) > maxLastIndexedBytes {
		return time.Time{}, false
	}
	at, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil || at.IsZero() {
		return time.Time{}, false
	}
	return at.UTC(), true
}

// setLastIndexed records at as the time the last run of the index at file
// completed. The record is written to a temporary file in the index's
// directory and renamed over the old one, so a reader sees the old time or
// the new one, never part of one. Only a completed run calls it: a run that
// failed or was cancelled leaves the previous time.
func setLastIndexed(file string, at time.Time) error {
	if at.IsZero() {
		return errors.New("no time to record")
	}
	dir := filepath.Dir(file)
	tmp, err := os.CreateTemp(dir, "."+lastIndexedName+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := tmp.WriteString(at.UTC().Format(time.RFC3339Nano) + "\n"); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, LastIndexedPath(file)); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// openNoFollow opens path for reading without following a link in its last
// name and without waiting on a pipe.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|openFlags|noFollow, 0)
}
