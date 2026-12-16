package tui

import (
	"fmt"
	"os"
	"testing"

	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// offMachine gives a fake service a name that is not on this machine, for
// the tests of what is sent to an endpoint that is not. See
// llmtest.OffMachine.
var offMachine *llmtest.OffMachine

// The retry waits are not slept in this package's tests. The proxy and the
// authority of the off-machine endpoint are in the environment before the
// first request: the HTTP client reads it once.
func TestMain(m *testing.M) {
	llm.StubRetryWaits()
	var err error
	if offMachine, err = llmtest.StartOffMachine(); err == nil {
		err = offMachine.Setenv()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "the off-machine endpoint could not be started:", err)
		os.Exit(1)
	}
	code := m.Run()
	offMachine.Close()
	os.Exit(code)
}
