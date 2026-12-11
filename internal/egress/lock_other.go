//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package egress

import (
	"os"
	"time"
)

// openFlags is empty where there is no O_NOFOLLOW; the opened file is still
// checked to be a regular file before it is written.
const openFlags = 0

// advisoryLock says this platform has no lock across processes.
const advisoryLock = false

// lockFile is a no-op where there is no advisory file lock. The writes of
// one process are still serialized by the log's mutex.
func lockFile(path string, wait time.Duration) (unlock func(), err error) {
	return func() {}, nil
}

// singleLink is true where the number of links cannot be asked.
func singleLink(info os.FileInfo) bool { return true }
