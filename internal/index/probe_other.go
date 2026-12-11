//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package index

import "os"

// probeLock reports no lock where there is no advisory file lock to test:
// a run there takes none (see lockFile). Removing an index another process
// has open then fails, because the system refuses to delete an open file.
func probeLock(root *os.Root, name string) (held bool, err error) {
	return false, nil
}

// holdLock takes nothing where there is no advisory file lock.
func holdLock(root *os.Root, name string) (unlock func(), held bool, err error) {
	return func() {}, false, nil
}
