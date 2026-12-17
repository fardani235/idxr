//go:build !linux

package extract

// PDFMemoryLimit is the address-space limit of one pdftotext run on Linux.
// It is not applied here.
const PDFMemoryLimit = 4 << 30

// limitMemory is a no-op where a started process cannot be given a memory
// limit from outside. The timeout and the output cap still apply.
func limitMemory(pid int, limit uint64) {}
