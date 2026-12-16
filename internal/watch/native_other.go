//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package watch

// newNative reports that this system has no notification this package uses;
// the caller relies on periodic scans.
func newNative() (backend, error) { return nil, ErrUnsupported }
