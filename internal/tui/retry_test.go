package tui

import (
	"os"
	"testing"

	"idxr/internal/llm"
)

// The retry waits are not slept in this package's tests.
func TestMain(m *testing.M) {
	llm.StubRetryWaits()
	os.Exit(m.Run())
}
