//go:build unix

package pgsource

import "syscall"

// openFlags makes opening a file in the managed folder never wait and never
// follow a link.
const openFlags = syscall.O_NONBLOCK | syscall.O_NOFOLLOW
