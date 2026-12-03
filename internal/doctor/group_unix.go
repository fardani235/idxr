//go:build unix

package doctor

import (
	"os/exec"
	"syscall"
)

// ownGroup runs the program in a process group of its own and, when the
// probe is given up, kills the group: a wrapper script's children do not
// outlive the report.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
