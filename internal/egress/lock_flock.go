//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package egress

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// openFlags keeps every open of a log file from following a symbolic link
// and from waiting on a named pipe.
const openFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

// advisoryLock says this platform has the lock lockFile takes.
const advisoryLock = true

// lockFile takes an exclusive advisory lock on the file at path, creating it
// mode 0600, and waits at most wait for another process that holds it. The
// lock belongs to the open file, so a process that dies releases it.
func lockFile(path string, wait time.Duration) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|openFlags, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || !singleLink(info) {
		f.Close()
		if err == nil {
			err = errors.New("the egress lock is not a regular file with one name")
		}
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("the egress log is locked by another run")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// singleLink reports whether the file has one name. A log with a second hard
// link elsewhere is refused, so appending to it and setting its mode cannot
// reach a file by another name.
func singleLink(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return !ok || st.Nlink == 1
}
