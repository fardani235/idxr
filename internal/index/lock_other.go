//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package index

import "context"

// lockFile is a no-op where there is no advisory file lock to take. Two runs
// that write one index at the same time can then fail with a busy database;
// neither damages the index.
func lockFile(ctx context.Context, path string) (unlock func(), err error) {
	return func() {}, ctx.Err()
}

// lockFileTracked is lockFile with the in-process record, which matters only
// where a probe can see locks; there is no advisory lock here to probe.
func lockFileTracked(ctx context.Context, path string) (unlock func(), err error) {
	unlock, err = lockFile(ctx, path)
	if err != nil {
		return nil, err
	}
	return noteHeld(path, unlock), nil
}
