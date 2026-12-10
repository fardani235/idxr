//go:build unix

package web

import "syscall"

// openFlags makes opening a file in the Web folder never wait and never
// follow a link.
const openFlags = syscall.O_NONBLOCK | syscall.O_NOFOLLOW
