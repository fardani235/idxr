//go:build !unix

package doctor

import "os/exec"

// ownGroup does nothing here; the program itself is still killed.
func ownGroup(*exec.Cmd) {}
