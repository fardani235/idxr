//go:build unix

package httpapi

import (
	"io/fs"
	"syscall"
)

// noFollow makes an open refuse a symbolic link in the last name, and
// nonBlock makes it never wait on a pipe put where the file should be.
const (
	noFollow = syscall.O_NOFOLLOW
	nonBlock = syscall.O_NONBLOCK
)

// private reports whether no one but the owner can read or write the file.
func private(info fs.FileInfo) bool { return info.Mode().Perm()&0o077 == 0 }
