//go:build !unix

package httpapi

import "io/fs"

const (
	noFollow = 0
	nonBlock = 0
)

// private is always true where a file has no group and other permission
// bits to look at: the file is protected by the profile directory it is in.
func private(info fs.FileInfo) bool { return true }
