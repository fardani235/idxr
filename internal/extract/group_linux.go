//go:build linux

package extract

import "golang.org/x/sys/unix"

// awaitExit blocks until the process pid has exited, without reaping it. The
// process stays a zombie, so its id, which is also the id of its process
// group, cannot be given to another process before it is reaped: a signal to
// the group afterwards cannot reach anything but the pipeline's own
// processes. It reports false when that cannot be waited for.
func awaitExit(pid int) bool {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err == unix.EINTR {
			continue
		}
		return err == nil
	}
}
