//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package index

import (
	"context"
	"errors"
	"os"
	"sync"
	"syscall"
	"time"
)

// lockFile takes an exclusive advisory lock on path, creating the file, and
// waits for another process that holds it until ctx ends. The lock belongs
// to the open file, so it is released by unlock and also when the process
// dies; a lock file left behind by a killed run holds nothing.
//
// A lock taken on a file that is no longer at path is no lock: idxr cache
// remove deletes an entry with its lock files while holding them, and a run
// that waited on the old file would then hold a lock no other run sees. So
// once the lock is taken, the file is checked to still be the one at path,
// and is opened again when it is not. When the directory is gone, the open
// fails with an error that wraps fs.ErrNotExist.
func lockFile(ctx context.Context, path string) (unlock func(), err error) {
	for {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		locked, err := waitFlock(ctx, f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if locked && stillAt(f, path) {
			return func() { f.Close() }, nil
		}
		f.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

// lockFileTracked is lockFile for a lock this process records as its own.
// Its flock call and registry entry happen under heldMu, the same lock
// ProbeLocks holds, so a probe never sees a tracked lock that was taken or
// released while it was testing.
func lockFileTracked(ctx context.Context, path string) (unlock func(), err error) {
	for {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		locked, err := waitFlockTracked(ctx, f, path)
		if err != nil {
			f.Close()
			return nil, err
		}
		if locked {
			var once sync.Once
			return func() {
				once.Do(func() {
					f.Close()
					removeHeld(path)
				})
			}, nil
		}
		f.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}

// waitFlockTracked takes an exclusive lock on f and records it, with the
// registry lock held across both.
func waitFlockTracked(ctx context.Context, f *os.File, path string) (bool, error) {
	for {
		heldMu.Lock()
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if !stillAt(f, path) {
				heldMu.Unlock()
				return false, nil
			}
			addHeldLocked(path)
			heldMu.Unlock()
			return true, nil
		}
		heldMu.Unlock()
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return false, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// waitFlock takes an exclusive lock on f, waiting until ctx ends.
func waitFlock(ctx context.Context, f *os.File) (bool, error) {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return false, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// stillAt reports whether the open file f is the file at path, and has not
// been deleted.
func stillAt(f *os.File, path string) bool {
	open, err := f.Stat()
	if err != nil {
		return false
	}
	if st, ok := open.Sys().(*syscall.Stat_t); ok && st.Nlink == 0 {
		return false
	}
	now, err := os.Lstat(path)
	return err == nil && os.SameFile(open, now)
}
