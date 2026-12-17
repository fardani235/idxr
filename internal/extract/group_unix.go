//go:build unix

package extract

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// brokenPipe reports whether err is a program ended by SIGPIPE: it wrote to a
// pipe whose reader had gone. For the renderer that reader is the recognizer.
func brokenPipe(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	ws, ok := exit.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGPIPE
}

// inGroup places cmd in the process group pgid, or in a new group of its own
// when pgid is 0. Every process of an OCR pipeline shares one group, so one
// signal stops both programs and anything they started.
func inGroup(cmd *exec.Cmd, pgid int) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
}

// killGroup kills the process group pgid. The caller makes sure its leader
// has not been reaped, so the id still names this group.
func killGroup(pgid int, _ []*os.Process) {
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
}

// ownGroup runs a single probed command in a process group of its own and,
// when the probe is cancelled, kills the group so a wrapper's children do not
// outlive it.
func ownGroup(cmd *exec.Cmd) {
	inGroup(cmd, 0)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
