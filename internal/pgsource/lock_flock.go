//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package pgsource

import (
	"errors"
	"os"
	"syscall"
)

// tryLock takes an exclusive advisory lock on name inside root without
// waiting, creating the file. It returns ErrBusy when another process holds
// it. The lock belongs to the open file, so a killed run leaves nothing held.
func tryLock(root *os.Root, name string) (unlock func(), err error) {
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}
