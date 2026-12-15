//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package pgsource

import "os"

// tryLock is a no-op where there is no advisory file lock to take. Two
// writers of one folder at the same time can then fail with a busy state
// database; the state stays consistent, because every change is one
// transaction.
func tryLock(root *os.Root, name string) (unlock func(), err error) {
	return func() {}, nil
}
