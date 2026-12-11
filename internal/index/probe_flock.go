//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package index

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// probeLock reports whether another open file holds the lock file name
// under root, without waiting and without writing: the file is opened for
// reading only, never created, and a missing one is not held. It takes a
// shared lock for the moment of the test, which any run's exclusive lock
// excludes, and releases it at once.
func probeLock(root *os.Root, name string) (held bool, err error) {
	f, err := openLock(root, name)
	if f == nil || err != nil {
		return false, err
	}
	defer f.Close()
	err = flockNB(f, syscall.LOCK_SH)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// holdLock takes the lock file name under root exclusively without waiting,
// so no run can take it until unlock. A missing lock file is not held, and
// none is created: a run that starts meanwhile makes its own.
func holdLock(root *os.Root, name string) (unlock func(), held bool, err error) {
	f, err := openLock(root, name)
	if err != nil {
		return nil, false, err
	}
	if f == nil {
		return func() {}, false, nil
	}
	err = flockNB(f, syscall.LOCK_EX)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		f.Close()
		return nil, true, nil
	}
	if err != nil {
		f.Close()
		return nil, false, err
	}
	return func() { f.Close() }, false, nil
}

// openLock opens an existing lock file for reading through root, or returns
// nil when there is none. Anything but a regular file is not a lock: a
// named pipe would block an open, and a link is not followed.
func openLock(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, err
	}
	return f, nil
}

func flockNB(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
