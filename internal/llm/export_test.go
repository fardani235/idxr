package llm

import "time"

// SetIdleTimeout changes the idle timeout for a test and returns a function
// that restores it.
func SetIdleTimeout(d time.Duration) (restore func()) {
	old := idleTimeout
	idleTimeout = d
	return func() { idleTimeout = old }
}

// LoopbackControl exposes the dial hook to tests.
var LoopbackControl = loopbackControl

// MaxStreamBytes exposes the stream cap to tests.
const MaxStreamBytes = maxStreamBytes

// ScrubKey and ErrorMessageWithoutKey expose the key removal to tests.
var (
	ScrubKey               = scrubKey
	ErrorMessageWithoutKey = errorMessageWithoutKey
)
