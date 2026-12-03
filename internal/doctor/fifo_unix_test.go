//go:build unix

package doctor

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A named pipe where the configuration should be does not hold doctor up.
func TestConfigurationThatIsANamedPipe(t *testing.T) {
	b := newBench(t)
	if err := os.MkdirAll(filepath.Dir(b.cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(b.cfgPath, 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan Report, 1)
	go func() { done <- b.run() }()
	select {
	case r := <-done:
		want(t, r, CheckConfiguration, Fail, b.cfgPath+" is not a regular file", "idxr --setup")
		want(t, r, CheckFolder, Skip, "no configuration", "")
	case <-time.After(10 * time.Second):
		t.Fatal("doctor waits on the named pipe")
	}
}
