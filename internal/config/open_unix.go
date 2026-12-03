//go:build unix

package config

import "syscall"

// openFlags makes opening the configuration file never wait.
const openFlags = syscall.O_NONBLOCK
