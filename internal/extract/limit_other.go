//go:build !linux

package extract

// limitMemory is a no-op where a started process cannot be given a memory
// limit from outside. The timeout and the output cap still apply.
func limitMemory(pid int) {}
