//go:build linux

package extract

import "golang.org/x/sys/unix"

// PDFMemoryLimit bounds the address space of one pdftotext run. A crafted PDF
// can expand to far more than its size on disk; the extractor is stopped by
// the kernel instead of taking the machine's memory.
const PDFMemoryLimit = 4 << 30

// limitMemory applies the limit to a started process.
func limitMemory(pid int) {
	lim := unix.Rlimit{Cur: PDFMemoryLimit, Max: PDFMemoryLimit}
	// Best effort: the timeout and the output cap still apply without it.
	_ = unix.Prlimit(pid, unix.RLIMIT_AS, &lim, nil)
}
