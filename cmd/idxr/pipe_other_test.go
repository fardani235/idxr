//go:build !unix

package main

import "errors"

// makePipe creates a named pipe; this system has none.
func makePipe(string) error { return errors.New("no named pipes") }
