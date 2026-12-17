//go:build unix && !linux

package extract

// awaitExit cannot wait for an exit without reaping here. It reports false,
// and the pipeline then signals its group only while it knows the leader is
// still unreaped.
func awaitExit(pid int) bool { return false }
