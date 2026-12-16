//go:build darwin

package watch

import "golang.org/x/sys/unix"

// openEventsOnly opens a descriptor for events only, so a watched volume can
// still be unmounted.
const openEventsOnly = unix.O_EVTONLY
