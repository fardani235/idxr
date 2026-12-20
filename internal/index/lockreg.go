package index

import (
	"os"
	"path/filepath"
	"sync"
)

// The locks this process holds, by the path of the lock file. An advisory
// lock belongs to an open file, not to a process, so a second open of a lock
// file this process already holds reads as held. A caller that asks whether
// another process holds a lock needs to tell the two apart, and the system
// does not say; this registry does.
var (
	heldMu sync.Mutex
	held   = map[string]int{}
)

// noteHeld records that this process holds the lock file at path, and
// returns unlock wrapped so the record is dropped when the lock is released.
func noteHeld(path string, unlock func()) func() {
	heldMu.Lock()
	addHeldLocked(path)
	heldMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			// The lock goes before the record: a probe that runs between the
			// two then misses a lock another process took in that moment, and
			// never reports this process's own lock as another's.
			unlock()
			removeHeld(path)
		})
	}
}

// addHeldLocked records one held lock. The caller holds heldMu.
func addHeldLocked(path string) { held[filepath.Clean(path)]++ }

// removeHeld drops one held lock.
func removeHeld(path string) {
	heldMu.Lock()
	defer heldMu.Unlock()
	key := filepath.Clean(path)
	if held[key]--; held[key] <= 0 {
		delete(held, key)
	}
}

// heldHere reports whether this process holds the lock file at path.
func heldHere(path string) bool {
	heldMu.Lock()
	defer heldMu.Unlock()
	return held[filepath.Clean(path)] > 0
}

// LockState says which lock of an index another process holds.
type LockState string

const (
	// LockNone: no other process holds a lock of the index.
	LockNone LockState = ""
	// LockWrite: another process holds the write lock: an indexing run, an
	// upgrade, or a rebuild is writing the index.
	LockWrite LockState = "write"
	// LockOpen: another process holds only the open lock: it is opening or
	// creating the index.
	LockOpen LockState = "open"
)

// ProbeLocks reports which lock of the index at file another process holds:
// the write lock, else the open lock, else none. A lock this process holds is
// not another's, whichever of its runs took it.
//
// The probe reads only. It creates no lock file and no directory, waits for
// nothing, and opens no index; a missing directory or lock file is not held.
// A lock that cannot be probed is reported as not held. Where the system has
// no advisory file lock it is always LockNone.
func ProbeLocks(file string) LockState {
	dir := filepath.Dir(file)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return LockNone
	}
	defer root.Close()
	// Hold the registry lock across the whole probe. A tracked acquisition
	// takes this lock around its flock call and its registry entry, so no lock
	// of this process can come and go between the registry check and the
	// probe. A lock not in the registry belongs to another process (or to a
	// caller that deliberately took lockFile without tracking it).
	heldMu.Lock()
	defer heldMu.Unlock()
	for _, l := range []struct {
		name  string
		state LockState
	}{{writeLockName, LockWrite}, {openLockName, LockOpen}} {
		path := filepath.Join(dir, l.name)
		if held[filepath.Clean(path)] > 0 {
			continue
		}
		isHeld, err := probeLock(root, l.name)
		if err != nil || !isHeld {
			continue
		}
		return l.state
	}
	return LockNone
}
