//go:build darwin || freebsd || netbsd || openbsd || dragonfly

package watch

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// kqueue watches with the vnode events of kqueue on macOS and the BSDs. A
// directory event says that an entry was added, removed, or renamed, without
// saying which, so the controller lists the directory again (opRescan); a
// file is written without its directory hearing of it, so each supported
// file has a watch of its own. Every watch holds an open descriptor.
type kqueue struct {
	kq           int
	wakeR, wakeW int // a pipe that wakes the reader to stop

	mu     sync.Mutex
	byFD   map[int]kqWatch
	byPath map[string]int

	ch        chan event
	done      chan struct{}
	exited    chan struct{}
	closeOnce sync.Once
}

type kqWatch struct {
	path string
	dir  bool
}

// kqNotes are the vnode events watched: written to (a directory: an entry
// added, removed, or renamed), grown, attributes changed, deleted, renamed,
// and access revoked (unmounted).
const kqNotes = unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_DELETE | unix.NOTE_RENAME | unix.NOTE_REVOKE

func newNative() (backend, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, fmt.Errorf("start kqueue: %w", err)
	}
	unix.CloseOnExec(kq)
	var p [2]int
	if err := unix.Pipe(p[:]); err != nil {
		unix.Close(kq)
		return nil, fmt.Errorf("start kqueue: %w", err)
	}
	unix.CloseOnExec(p[0])
	unix.CloseOnExec(p[1])
	var wake unix.Kevent_t
	unix.SetKevent(&wake, p[0], unix.EVFILT_READ, unix.EV_ADD|unix.EV_ENABLE)
	if _, err := unix.Kevent(kq, []unix.Kevent_t{wake}, nil, nil); err != nil {
		unix.Close(kq)
		unix.Close(p[0])
		unix.Close(p[1])
		return nil, fmt.Errorf("start kqueue: %w", err)
	}
	b := &kqueue{
		kq: kq, wakeR: p[0], wakeW: p[1],
		byFD:   map[int]kqWatch{},
		byPath: map[string]int{},
		ch:     make(chan event, 256),
		done:   make(chan struct{}),
		exited: make(chan struct{}),
	}
	go b.read()
	return b, nil
}

func (b *kqueue) watchesFiles() bool   { return true }
func (b *kqueue) events() <-chan event { return b.ch }

func (b *kqueue) add(path string, isDir bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fd, ok := b.byPath[path]; ok {
		if b.byFD[fd].dir == isDir && sameEntry(fd, path) {
			return nil
		}
		b.drop(fd)
	}
	// O_NOFOLLOW refuses a link put at the path, and O_NONBLOCK keeps a
	// named pipe put there from blocking the open; the type is checked
	// after it.
	flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | openEventsOnly
	if isDir {
		flags |= unix.O_DIRECTORY
	}
	var fd int
	var err error
	for {
		fd, err = unix.Open(path, flags, 0)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	want := uint32(unix.S_IFREG)
	if isDir {
		want = unix.S_IFDIR
	}
	if uint32(st.Mode)&unix.S_IFMT != want {
		unix.Close(fd)
		return &os.PathError{Op: "watch", Path: path, Err: errors.New("the entry changed type")}
	}
	var kev unix.Kevent_t
	unix.SetKevent(&kev, fd, unix.EVFILT_VNODE, unix.EV_ADD|unix.EV_ENABLE|unix.EV_CLEAR)
	kev.Fflags = kqNotes
	if _, err := unix.Kevent(b.kq, []unix.Kevent_t{kev}, nil, nil); err != nil {
		unix.Close(fd)
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	b.byFD[fd] = kqWatch{path: path, dir: isDir}
	b.byPath[path] = fd
	return nil
}

// sameEntry says the open descriptor is still the entry at path.
func sameEntry(fd int, path string) bool {
	var open, now unix.Stat_t
	if unix.Fstat(fd, &open) != nil || unix.Lstat(path, &now) != nil {
		return false
	}
	return open.Dev == now.Dev && open.Ino == now.Ino
}

// drop closes a watch; closing the descriptor removes its event. The lock
// is held.
func (b *kqueue) drop(fd int) {
	w := b.byFD[fd]
	delete(b.byFD, fd)
	if b.byPath[w.path] == fd {
		delete(b.byPath, w.path)
	}
	unix.Close(fd)
}

func (b *kqueue) remove(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fd, ok := b.byPath[path]; ok {
		b.drop(fd)
	}
}

func (b *kqueue) close() error {
	b.closeOnce.Do(func() {
		close(b.done)
		unix.Write(b.wakeW, []byte{0})
		<-b.exited
		b.mu.Lock()
		for fd := range b.byFD {
			b.drop(fd)
		}
		b.mu.Unlock()
		unix.Close(b.kq)
		unix.Close(b.wakeR)
		unix.Close(b.wakeW)
		close(b.ch)
	})
	return nil
}

func (b *kqueue) send(ev event) bool {
	select {
	case b.ch <- ev:
		return true
	case <-b.done:
		return false
	}
}

func (b *kqueue) read() {
	defer close(b.exited)
	events := make([]unix.Kevent_t, 64)
	for {
		n, err := unix.Kevent(b.kq, nil, events, nil)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			select {
			case <-b.done:
			default:
				b.send(event{op: opError, err: err})
			}
			return
		}
		for _, kev := range events[:n] {
			fd := int(kev.Ident)
			if fd == b.wakeR {
				return
			}
			if kev.Flags&unix.EV_ERROR != 0 {
				continue
			}
			b.mu.Lock()
			w, ok := b.byFD[fd]
			b.mu.Unlock()
			if !ok {
				continue
			}
			var ev event
			switch f := kev.Fflags; {
			case f&(unix.NOTE_DELETE|unix.NOTE_RENAME|unix.NOTE_REVOKE) != 0 && w.dir:
				ev = event{path: w.path, op: opGone, dir: true}
			case f&(unix.NOTE_DELETE|unix.NOTE_RENAME|unix.NOTE_REVOKE) != 0:
				ev = event{path: w.path, op: opRemove}
			case w.dir && f&unix.NOTE_WRITE != 0:
				ev = event{path: w.path, op: opRescan, dir: true}
			case !w.dir && f&(unix.NOTE_WRITE|unix.NOTE_EXTEND|unix.NOTE_ATTRIB) != 0:
				ev = event{path: w.path, op: opChange}
			default:
				continue
			}
			if !b.send(ev) {
				return
			}
		}
	}
}
