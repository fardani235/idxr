//go:build linux

package watch

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// inotify watches directories with Linux inotify, one watch per directory.
type inotify struct {
	fd   int
	file *os.File // fd as a file the runtime poller can wake on close

	mu     sync.Mutex
	byWD   map[int32]string
	byPath map[string]int32

	ch        chan event
	done      chan struct{}
	exited    chan struct{}
	closeOnce sync.Once
}

// inotifyEvents are the events that can change what the indexer finds. A
// write shows as IN_MODIFY while it happens and IN_CLOSE_WRITE at the end; a
// changed modification time as IN_ATTRIB.
const inotifyEvents = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_CLOSE_WRITE |
	unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF

// inotifyFlags make a watch refuse anything but a directory, refuse to follow
// a symbolic link put at the path, and skip events of entries already
// unlinked.
const inotifyFlags = unix.IN_ONLYDIR | unix.IN_DONT_FOLLOW | unix.IN_EXCL_UNLINK

func newNative() (backend, error) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("start inotify: %w", err)
	}
	b := &inotify{
		fd:     fd,
		file:   os.NewFile(uintptr(fd), "inotify"),
		byWD:   map[int32]string{},
		byPath: map[string]int32{},
		ch:     make(chan event, 256),
		done:   make(chan struct{}),
		exited: make(chan struct{}),
	}
	go b.read()
	return b, nil
}

func (b *inotify) watchesFiles() bool   { return false }
func (b *inotify) events() <-chan event { return b.ch }

func (b *inotify) add(path string, isDir bool) error {
	if !isDir {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var wd int
	var err error
	for {
		wd, err = unix.InotifyAddWatch(b.fd, path, inotifyEvents|inotifyFlags)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		if errors.Is(err, unix.ENOSPC) {
			err = errors.New("the system limit on inotify watches is reached (fs.inotify.max_user_watches)")
		}
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	w := int32(wd)
	// The path held another directory: drop the old watch, unless that
	// directory is now watched under another path.
	if old, ok := b.byPath[path]; ok && old != w {
		delete(b.byPath, path)
		if b.byWD[old] == path {
			delete(b.byWD, old)
			unix.InotifyRmWatch(b.fd, uint32(old))
		}
	}
	// The directory was watched under another path and has moved here. The
	// old path no longer owns the watch, so removing it later leaves this
	// one in place.
	if prev, ok := b.byWD[w]; ok && prev != path && b.byPath[prev] == w {
		delete(b.byPath, prev)
	}
	b.byWD[w] = path
	b.byPath[path] = w
	return nil
}

func (b *inotify) remove(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	wd, ok := b.byPath[path]
	if !ok {
		return
	}
	delete(b.byPath, path)
	if b.byWD[wd] == path {
		delete(b.byWD, wd)
		unix.InotifyRmWatch(b.fd, uint32(wd))
	}
}

func (b *inotify) close() error {
	var err error
	b.closeOnce.Do(func() {
		close(b.done)
		err = b.file.Close()
		<-b.exited
		close(b.ch)
	})
	return err
}

func (b *inotify) send(ev event) bool {
	select {
	case b.ch <- ev:
		return true
	case <-b.done:
		return false
	}
}

func (b *inotify) read() {
	defer close(b.exited)
	// Room for many events, each at most a header and a name of NAME_MAX
	// bytes. The buffer is 8-byte aligned, as every header in it then is.
	buf := make([]uint64, 8192)
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), len(buf)*8)
	for {
		n, err := b.file.Read(raw)
		if err != nil {
			if errors.Is(err, os.ErrClosed) {
				return
			}
			select {
			case <-b.done:
				return
			default:
			}
			if errors.Is(err, unix.EINTR) {
				continue
			}
			b.send(event{op: opError, err: err})
			return
		}
		for off := 0; off+unix.SizeofInotifyEvent <= n; {
			ie := (*unix.InotifyEvent)(unsafe.Pointer(&raw[off]))
			end := off + unix.SizeofInotifyEvent + int(ie.Len)
			if end > n {
				break
			}
			name := raw[off+unix.SizeofInotifyEvent : end]
			if i := bytes.IndexByte(name, 0); i >= 0 {
				name = name[:i]
			}
			off = end
			if !b.dispatch(ie.Wd, ie.Mask, string(name)) {
				return
			}
		}
	}
}

// dispatch turns one inotify event into an event, and returns false when the
// backend is closing.
func (b *inotify) dispatch(wd int32, mask uint32, name string) bool {
	if mask&unix.IN_Q_OVERFLOW != 0 {
		return b.send(event{op: opOverflow})
	}
	b.mu.Lock()
	dir, ok := b.byWD[wd]
	if ok && mask&unix.IN_IGNORED != 0 {
		// The kernel dropped the watch: the directory was deleted or its
		// file system unmounted.
		delete(b.byWD, wd)
		if b.byPath[dir] == wd {
			delete(b.byPath, dir)
		}
	}
	b.mu.Unlock()
	if !ok {
		// A watch that was removed; its last events are of no interest.
		return true
	}
	isDir := mask&unix.IN_ISDIR != 0
	switch {
	case mask&(unix.IN_IGNORED|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_UNMOUNT) != 0:
		return b.send(event{path: dir, op: opGone, dir: true})
	case name == "":
		// An event of the watched directory itself, such as a changed mode.
		return true
	case mask&(unix.IN_DELETE|unix.IN_MOVED_FROM) != 0:
		return b.send(event{path: filepath.Join(dir, name), op: opRemove, dir: isDir})
	default:
		return b.send(event{path: filepath.Join(dir, name), op: opChange, dir: isDir})
	}
}
