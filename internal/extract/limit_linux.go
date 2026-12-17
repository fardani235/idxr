//go:build linux

package extract

import "golang.org/x/sys/unix"

// PDFMemoryLimit bounds the address space of one pdftotext run. A crafted PDF
// can expand to far more than its size on disk; the extractor is stopped by
// the kernel instead of taking the machine's memory.
const PDFMemoryLimit = 4 << 30

// limitMemory applies an address-space limit of limit bytes to a started
// process. Callers give the process its untrusted input only after this, so
// the limit is in place before the input can make it grow.
func limitMemory(pid int, limit uint64) {
	lim := unix.Rlimit{Cur: limit, Max: limit}
	// Best effort: the timeout and the output cap still apply without it.
	_ = unix.Prlimit(pid, unix.RLIMIT_AS, &lim, nil)
}
