//go:build unix

package export

import "syscall"

func setUmask(mask int) int { return syscall.Umask(mask) }
