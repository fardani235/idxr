//go:build !unix

package web

// openFlags is empty where a file cannot be opened without waiting.
const openFlags = 0
