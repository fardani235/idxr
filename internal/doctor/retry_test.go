package doctor

import (
	"os"
	"testing"

	"idxr/internal/llm"
)

// The retry waits are not slept in this package's tests. The probe deadline
// still bounds every retry, as it does in the program.
func TestMain(m *testing.M) {
	llm.StubRetryWaits()
	os.Exit(m.Run())
}
