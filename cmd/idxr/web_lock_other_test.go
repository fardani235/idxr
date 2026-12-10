//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package main

import "testing"

// holdWebLock returns nil where there is no advisory lock to hold.
func holdWebLock(t *testing.T, path string) (unlock func()) { return nil }
