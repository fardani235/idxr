//go:build unix

package conversation

import "syscall"

// openFlags makes opening the file to look at its first bytes never wait: a
// named pipe put at the store path would otherwise block the open.
const openFlags = syscall.O_NONBLOCK
