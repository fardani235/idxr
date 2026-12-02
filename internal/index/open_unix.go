//go:build unix

package index

import "syscall"

// openFlags makes opening a file never wait. A named pipe put where a note
// used to be would otherwise block the open until something wrote to it.
const openFlags = syscall.O_NONBLOCK
