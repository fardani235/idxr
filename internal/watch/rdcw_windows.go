//go:build windows

package watch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// rdcw watches with ReadDirectoryChangesW, one handle per visible directory
// rather than the subtree flag: the controller keeps the set of visible
// directories as on the other systems, so a hidden directory or a junction is
// never watched. Every handle is bound to one I/O completion port, which one
// goroutine services, so a tree of many directories costs one thread.
//
// The buffer and the OVERLAPPED of a read are on the heap, where they do not
// move, and stay referenced until the kernel has completed or cancelled the
// read: a watch is forgotten only when its last completion has arrived.
type rdcw struct {
	port windows.Handle

	mu      sync.Mutex
	byPath  map[string]*dirWatch
	byKey   map[uintptr]*dirWatch
	nextKey uintptr
	closing bool

	ch        chan event
	done      chan struct{}
	exited    chan struct{}
	closeOnce sync.Once
}

// dirWatch is one watched directory. Its fields other than removing are set
// before the first read and then used only by the reader.
type dirWatch struct {
	path string
	key  uintptr
	h    windows.Handle
	buf  []byte
	ov   *windows.Overlapped
	// removing says the watch was removed or the backend is closing: its
	// next completion closes it instead of reading again. The lock is held.
	removing bool
}

const rdcwFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_ATTRIBUTES | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
	windows.FILE_NOTIFY_CHANGE_CREATION

// rdcwBuffer is the size of the buffer of one read. It must be a multiple of
// four for the records' alignment, and at most 64 KiB for a network share.
const rdcwBuffer = 64 << 10

// wakeKey is the completion key the reader is woken with; watches start at 1.
const wakeKey = 0

func newNative() (backend, error) {
	port, err := windows.CreateIoCompletionPort(windows.InvalidHandle, 0, 0, 1)
	if err != nil {
		return nil, fmt.Errorf("start watching: %w", err)
	}
	b := &rdcw{
		port:    port,
		byPath:  map[string]*dirWatch{},
		byKey:   map[uintptr]*dirWatch{},
		nextKey: 1,
		ch:      make(chan event, 256),
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
	}
	go b.read()
	return b, nil
}

func (b *rdcw) watchesFiles() bool   { return false }
func (b *rdcw) events() <-chan event { return b.ch }

func (b *rdcw) add(path string, isDir bool) error {
	if !isDir {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing {
		return &os.PathError{Op: "watch", Path: path, Err: os.ErrClosed}
	}
	if _, ok := b.byPath[path]; ok {
		// A watch whose directory went away is dropped from byPath by the
		// reader, so one still here is live.
		return nil
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	// FILE_FLAG_OPEN_REPARSE_POINT opens a link or junction put at the path
	// itself rather than its target, and it is then refused below.
	h, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return &os.PathError{Op: "watch", Path: path, Err: errors.New("not a plain directory")}
	}
	key := b.nextKey
	b.nextKey++
	if _, err := windows.CreateIoCompletionPort(h, b.port, key, 0); err != nil {
		windows.CloseHandle(h)
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	w := &dirWatch{path: path, key: key, h: h, buf: make([]byte, rdcwBuffer), ov: new(windows.Overlapped)}
	if err := w.issue(); err != nil {
		windows.CloseHandle(h)
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	b.byPath[path] = w
	b.byKey[key] = w
	return nil
}

// issue starts the next read. Its completion is queued on the port.
func (w *dirWatch) issue() error {
	*w.ov = windows.Overlapped{}
	return windows.ReadDirectoryChanges(w.h, &w.buf[0], uint32(len(w.buf)), false, rdcwFilter, nil, w.ov, 0)
}

// cancel asks for the pending read of w to end; its completion, aborted or
// not, then closes it. The lock is held.
func (b *rdcw) cancel(w *dirWatch) {
	if b.byPath[w.path] == w {
		delete(b.byPath, w.path)
	}
	if !w.removing {
		w.removing = true
		windows.CancelIoEx(w.h, w.ov)
	}
}

func (b *rdcw) remove(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if w, ok := b.byPath[path]; ok {
		b.cancel(w)
	}
}

func (b *rdcw) close() error {
	b.closeOnce.Do(func() {
		close(b.done)
		b.mu.Lock()
		b.closing = true
		for _, w := range b.byKey {
			b.cancel(w)
		}
		b.mu.Unlock()
		// Wake the reader in case no read is pending; it ends once every
		// cancelled read has completed.
		windows.PostQueuedCompletionStatus(b.port, 0, wakeKey, nil)
		<-b.exited
		windows.CloseHandle(b.port)
		close(b.ch)
	})
	return nil
}

func (b *rdcw) send(ev event) bool {
	select {
	case b.ch <- ev:
		return true
	case <-b.done:
		return false
	}
}

// finished reports, with the lock held, that the backend is closing and no
// read is left in flight.
func (b *rdcw) finished() bool { return b.closing && len(b.byKey) == 0 }

// forget closes w after its last completion. The lock is held.
func (b *rdcw) forget(w *dirWatch) {
	delete(b.byKey, w.key)
	if b.byPath[w.path] == w {
		delete(b.byPath, w.path)
	}
	windows.CloseHandle(w.h)
}

func (b *rdcw) read() {
	defer close(b.exited)
	for {
		var n uint32
		var key uintptr
		var ov *windows.Overlapped
		err := windows.GetQueuedCompletionStatus(b.port, &n, &key, &ov, windows.INFINITE)
		if ov == nil {
			// Either the wake-up of close, or the port itself failed.
			b.mu.Lock()
			done := b.finished()
			b.mu.Unlock()
			if done {
				return
			}
			if err != nil {
				// The port failed and no completion will come. Closing the
				// handles cancels their reads; the buffers stay referenced
				// by byKey for as long as the backend is.
				b.mu.Lock()
				for _, w := range b.byKey {
					w.removing = true
					windows.CloseHandle(w.h)
				}
				b.byPath = map[string]*dirWatch{}
				b.closing = true
				b.mu.Unlock()
				b.send(event{op: opError, err: fmt.Errorf("wait for changes: %w", err)})
				return
			}
		}
		b.mu.Lock()
		w, ok := b.byKey[key]
		if !ok {
			b.mu.Unlock()
			continue
		}
		if w.removing {
			b.forget(w)
			done := b.finished()
			b.mu.Unlock()
			if done {
				return
			}
			continue
		}
		b.mu.Unlock()

		var events []event
		gone := false
		switch {
		case errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR), err == nil && n == 0:
			// The changes did not fit in the buffer.
			events = append(events, event{op: opOverflow})
		case err != nil:
			// The directory was deleted, or its volume went away.
			gone = true
		default:
			events = parseNotify(w.path, w.buf[:n])
		}
		// The buffer has been read; the next read may reuse it.
		b.mu.Lock()
		if !gone && !w.removing {
			if err := w.issue(); err != nil {
				gone = true
			}
		}
		if gone || w.removing {
			// No read is pending: close it now.
			b.forget(w)
		}
		done := b.finished()
		b.mu.Unlock()
		if gone {
			events = append(events, event{path: w.path, op: opGone, dir: true})
		}
		for _, ev := range events {
			if !b.send(ev) {
				break
			}
		}
		if done {
			return
		}
	}
}

// parseNotify reads the FILE_NOTIFY_INFORMATION records of one completed
// read. Every record is checked against the bytes read, and a name that is
// not one plain entry name is skipped.
func parseNotify(dir string, buf []byte) []event {
	const header = int(unsafe.Offsetof(windows.FileNotifyInformation{}.FileName))
	var out []event
	for off := 0; off+header <= len(buf); {
		if off%4 != 0 {
			break
		}
		info := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[off]))
		size := int(info.FileNameLength)
		if size%2 != 0 || off+header+size > len(buf) {
			break
		}
		var name string
		if size > 0 {
			name = windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&buf[off+header])), size/2))
		}
		if name != "" && name == filepath.Base(name) && name != "." && name != ".." {
			ev := event{path: filepath.Join(dir, name), op: opChange}
			if info.Action == windows.FILE_ACTION_REMOVED || info.Action == windows.FILE_ACTION_RENAMED_OLD_NAME {
				ev.op = opRemove
			}
			out = append(out, ev)
		}
		next := int(info.NextEntryOffset)
		if next <= 0 {
			break
		}
		off += next
	}
	return out
}
