//go:build !(linux || darwin || freebsd)

package doctor

import "errors"

// freeBytes cannot ask this platform; the disk check is skipped.
func freeBytes(string) (uint64, error) { return 0, errors.ErrUnsupported }
