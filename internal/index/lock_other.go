//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package index

import "context"

// lockFile is a no-op where there is no advisory file lock to take. Two runs
// that write one index at the same time can then fail with a busy database;
// neither damages the index.
func lockFile(ctx context.Context, path string) (unlock func(), err error) {
	return func() {}, ctx.Err()
}
