//go:build !unix

package extract

import (
	"os"
	"os/exec"
)

// inGroup does nothing where there are no process groups.
func inGroup(*exec.Cmd, int) {}

// killGroup kills each process of the pipeline. os.Process.Kill is safe after
// the process was waited for.
func killGroup(_ int, procs []*os.Process) {
	for _, p := range procs {
		_ = p.Kill()
	}
}

// awaitExit cannot wait for an exit without reaping here.
func awaitExit(pid int) bool { return false }

// ownGroup does nothing here; the program itself is still killed.
func ownGroup(*exec.Cmd) {}

// brokenPipe is never true where a closed pipe ends no program by a signal.
func brokenPipe(error) bool { return false }
