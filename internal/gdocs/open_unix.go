//go:build unix

package gdocs

import "syscall"

// openFlags makes opening a file in the Google Docs folder never wait and never
// follow a link.
const openFlags = syscall.O_NONBLOCK | syscall.O_NOFOLLOW
