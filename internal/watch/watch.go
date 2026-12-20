// Package watch reports when a folder may have changed in a way that matters
// to the index: a visible file of a kind that is indexed, or a visible
// directory, was created, changed, renamed, or removed. It watches the folder and its
// visible subdirectories with the native notification of the system, and
// keeps that set of watches in step as directories come and go.
//
// It follows the indexer's walk: a name that starts with a dot is hidden and
// a hidden directory is not watched; a symbolic link is never followed and
// never watched. It does not compute which files changed. It sends one signal
// for any change, and the incremental indexer finds the difference, so a run
// it triggers does exactly what idxr index does.
//
// Only paths are looked at, with Lstat and by listing directories through an
// os.Root of the folder; no file is read and no path outside the folder is
// followed. On a system without a native notification Start fails with
// ErrUnsupported and the caller falls back to periodic scans.
package watch

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"idxr/internal/extract"
)

// ErrUnsupported reports that this system has no native file-change
// notification this package can use.
var ErrUnsupported = errors.New("this system has no file-change notification idxr can use")

// op is what a backend saw.
type op uint8

const (
	// opChange: the entry at path was created, written, had its attributes
	// changed, or was renamed to path. What it is now is looked up.
	opChange op = iota + 1
	// opRemove: the entry at path was removed or renamed away.
	opRemove
	// opRescan: the entries of the directory at path changed, and the
	// backend cannot say which (kqueue).
	opRescan
	// opGone: the watched directory at path itself was removed, renamed, or
	// unmounted, and its watch is no longer valid.
	opGone
	// opOverflow: the system dropped events.
	opOverflow
	// opError: the backend stopped; err says why. No event follows.
	opError
)

// event is one notification from a backend. path is absolute and built from
// a watched path. dir says the backend knows the entry is a directory.
type event struct {
	path string
	op   op
	dir  bool
	err  error
}

// backend is the native notification of one system.
type backend interface {
	// add watches path: a directory, or a regular file when watchesFiles.
	// Adding a path that is already watched checks that the watch is still
	// on the entry now at path, and moves it there when it is not.
	add(path string, isDir bool) error
	// remove stops watching path. It is a no-op for a path not watched.
	remove(path string)
	// watchesFiles says the backend sees only that a directory's entries
	// changed (opRescan) and needs a watch on each file to see it written.
	watchesFiles() bool
	// events delivers the notifications. It is closed by close.
	events() <-chan event
	// close stops the backend and releases every watch. It is safe to call
	// more than once.
	close() error
}

// Watcher watches one folder. Its methods are safe for concurrent use.
type Watcher struct {
	root  string
	b     backend
	files bool

	// The fields below belong to the loop goroutine, and to start before it
	// runs.
	//
	// dirs are the watched directories. With a backend that watches files,
	// each holds the visible entries it had when it was last listed: a
	// directory name with a trailing slash, a supported file name without.
	dirs map[string]map[string]bool
	// watched are the watched files, for a backend that watches files.
	watched map[string]bool
	// known are the visible supported files last known in the folder, for
	// every backend. They tell a link put in place of an indexed file from
	// a new link at a name the indexer never read.
	known map[string]bool
	// failed are the paths that could not be watched, so each is reported
	// once until it can be watched again.
	failed map[string]bool
	// overflowed says an overflow was reported since the last periodic
	// rescan, so a burst of overflows is reported once.
	overflowed bool

	changes   chan struct{}
	warnings  chan string
	rescan    chan struct{}
	done      chan struct{}
	stopped   chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// warningBuffer is how many warnings wait for the caller. Further warnings
// are dropped until the caller reads; the periodic scan still covers what
// they were about.
const warningBuffer = 32

// Start watches root, an absolute and resolved directory path, and its
// visible subdirectories. The watches are in place when it returns, so a
// change made after that is reported. It fails with ErrUnsupported on a
// system without a native notification, and with the reason when the
// notification cannot be started or root cannot be watched. A subdirectory
// that cannot be watched is a warning, not a failure.
func Start(root string) (*Watcher, error) {
	b, err := newNative()
	if err != nil {
		return nil, err
	}
	return start(root, b)
}

func start(root string, b backend) (*Watcher, error) {
	w, err := prepare(root, b)
	if err != nil {
		return nil, err
	}
	go w.loop()
	return w, nil
}

// prepare makes the Watcher and its first watches, without the goroutine
// that handles events.
func prepare(root string, b backend) (*Watcher, error) {
	w := &Watcher{
		root:     filepath.Clean(root),
		b:        b,
		files:    b.watchesFiles(),
		dirs:     map[string]map[string]bool{},
		watched:  map[string]bool{},
		known:    map[string]bool{},
		failed:   map[string]bool{},
		changes:  make(chan struct{}, 1),
		warnings: make(chan string, warningBuffer),
		rescan:   make(chan struct{}, 1),
		done:     make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	rootDir, err := openTreeRoot(w.root)
	if err == nil {
		rootDir.Close()
		err = b.add(w.root, true)
	}
	if err != nil {
		b.close()
		return nil, err
	}
	w.dirs[w.root] = nil
	w.sync(w.root, false)
	return w, nil
}

// openTreeRoot opens path as an os.Root only when its entry in the parent is
// a real directory. Comparing the opened directory with the entry refuses a
// symbolic link or a directory swapped for one while it is opened.
func openTreeRoot(path string) (*os.Root, error) {
	path = filepath.Clean(path)
	parent, base := filepath.Dir(path), filepath.Base(path)
	if parent == path {
		root, err := os.OpenRoot(path)
		if err != nil {
			return nil, err
		}
		info, err := root.Stat(".")
		if err != nil || !info.IsDir() {
			root.Close()
			if err == nil {
				err = &fs.PathError{Op: "open", Path: path, Err: errors.New("not a directory")}
			}
			return nil, err
		}
		return root, nil
	}
	pr, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer pr.Close()
	info, err := pr.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open", Path: path, Err: errors.New("not a directory")}
	}
	root, err := pr.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	if !os.SameFile(info, opened) {
		root.Close()
		return nil, &fs.PathError{Op: "open", Path: path, Err: errors.New("the directory changed while it was opened")}
	}
	return root, nil
}

// rel is path relative to the watched root, and false for a path outside it.
func (w *Watcher) rel(path string) (string, bool) {
	if !w.within(path) {
		return "", false
	}
	rel, err := filepath.Rel(w.root, path)
	if err != nil {
		return "", false
	}
	return rel, true
}

// rootLstat looks at rel below root without following a symbolic link in any
// part of the path.
func rootLstat(root *os.Root, rel string) (fs.FileInfo, error) {
	rel = filepath.Clean(rel)
	if rel == "." {
		return root.Lstat(".")
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur := ""
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if i == len(parts)-1 {
			return info, nil
		}
		if !info.IsDir() {
			return nil, &fs.PathError{Op: "lstat", Path: filepath.ToSlash(rel), Err: errors.New("a symbolic link or non-directory is on the way")}
		}
	}
	return nil, &fs.PathError{Op: "lstat", Path: filepath.ToSlash(rel), Err: fs.ErrInvalid}
}

// lstat looks at path inside the watched root without following a symbolic
// link.
func (w *Watcher) lstat(path string) (fs.FileInfo, error) {
	rel, ok := w.rel(path)
	if !ok {
		return nil, fs.ErrNotExist
	}
	root, err := openTreeRoot(w.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return rootLstat(root, rel)
}

// readDir lists path inside the watched root, after checking that every
// component to it is a real directory.
func (w *Watcher) readDir(path string) ([]fs.DirEntry, error) {
	rel, ok := w.rel(path)
	if !ok {
		return nil, fs.ErrNotExist
	}
	root, err := openTreeRoot(w.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := rootLstat(root, rel)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "readdir", Path: path, Err: errors.New("not a directory")}
	}
	return fs.ReadDir(root.FS(), filepath.ToSlash(rel))
}

// Changes receives a value after one or more changes. Changes that arrive
// before the value is received are folded into it.
func (w *Watcher) Changes() <-chan struct{} { return w.changes }

// Warnings receives a sentence for each problem: a directory that cannot be
// watched, an overflow of the system's queue, or a watch that stopped. The
// text can name a path, so it is escaped before it is shown.
func (w *Watcher) Warnings() <-chan string { return w.warnings }

// Rescan asks for the tree to be walked again, adding watches for
// directories that appeared and dropping those that are gone. It returns at
// once; the walk happens in the background. Requests made while one is
// pending are folded into it.
func (w *Watcher) Rescan() {
	select {
	case w.rescan <- struct{}{}:
	default:
	}
}

// Close stops watching and releases every watch. It is safe to call more
// than once, and on a nil Watcher.
func (w *Watcher) Close() error {
	if w == nil {
		return nil
	}
	w.closeOnce.Do(func() {
		close(w.done)
		<-w.stopped
		w.closeErr = w.b.close()
	})
	return w.closeErr
}

func (w *Watcher) loop() {
	defer close(w.stopped)
	events := w.b.events()
	for {
		select {
		case <-w.done:
			return
		case <-w.rescan:
			// The periodic walk: an overflow after it is reported again.
			w.overflowed = false
			w.sync(w.root, true)
		case ev, ok := <-events:
			if !ok {
				// The backend ended without saying why, which it does only
				// when closed; wait for Close.
				events = nil
				continue
			}
			w.handle(ev)
		}
	}
}

func (w *Watcher) signal() {
	select {
	case w.changes <- struct{}{}:
	default:
	}
}

func (w *Watcher) warn(text string) {
	select {
	case w.warnings <- text:
	default:
	}
}

// hidden is the indexer's rule: a name that starts with a dot.
func hidden(name string) bool { return strings.HasPrefix(name, ".") }

// supported says a file of this name is one the indexer reads.
func supported(name string) bool {
	_, ok := extract.KindOf(name)
	return ok && utf8.ValidString(name)
}

// within says path is root or below it.
func (w *Watcher) within(path string) bool {
	if path == w.root {
		return true
	}
	prefix := w.root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(path, prefix)
}

// below says path is dir or inside it.
func below(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func (w *Watcher) handle(ev event) {
	switch ev.op {
	case opOverflow:
		if !w.overflowed {
			w.overflowed = true
			w.warn("Some changes were missed because the system's queue of file events was full; the folder is walked again.")
		}
		w.sync(w.root, true)
		w.signal()
		return
	case opError:
		w.warn(fmt.Sprintf("Changes are no longer watched: %v. The folder is still scanned every 5 minutes.", ev.err))
		return
	}
	path := filepath.Clean(ev.path)
	if !w.within(path) {
		return
	}
	switch ev.op {
	case opGone:
		w.gone(path)
	case opRescan:
		w.relist(path)
	case opRemove:
		w.removed(path, ev.dir)
	case opChange:
		w.changed(path, ev.dir)
	}
}

// gone handles a watched directory that is no longer there.
func (w *Watcher) gone(path string) {
	if _, ok := w.dirs[path]; !ok {
		return
	}
	w.drop(path)
	// The event can be late: the directory may be back, put there again or
	// re-added by a walk, and a backend that reuses descriptor numbers can
	// attribute an old event to a new watch. A real directory at the path
	// is watched again.
	if info, err := w.lstat(path); err == nil && info.IsDir() {
		w.sync(path, false)
	} else if path == w.root {
		w.warn(fmt.Sprintf("The folder %s was removed or moved; it is watched again when it is back, and scanned every 5 minutes.", w.root))
	}
	w.signal()
}

// removed handles an entry that was removed or renamed away.
func (w *Watcher) removed(path string, dir bool) {
	if path == w.root {
		w.gone(path)
		return
	}
	if hidden(filepath.Base(path)) {
		return
	}
	_, watchedDir := w.dirs[path]
	if watchedDir || dir || w.failed[path] {
		w.drop(path)
		w.signal()
		return
	}
	if !supported(filepath.Base(path)) {
		return
	}
	if w.watched[path] {
		w.b.remove(path)
		delete(w.watched, path)
	}
	delete(w.known, path)
	// A file saved by renaming another over it is removed and is there
	// again: watch the new one.
	if info, err := w.lstat(path); err == nil && info.Mode().IsRegular() {
		w.known[path] = true
		w.watchFile(path)
	}
	w.signal()
}

// changed handles an entry that was created, written, or renamed to path.
func (w *Watcher) changed(path string, dir bool) {
	if path == w.root {
		return
	}
	name := filepath.Base(path)
	if hidden(name) {
		return
	}
	info, err := w.lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			w.removed(path, dir)
		}
		return
	}
	switch {
	case info.IsDir():
		// A new directory, or one put in place of a watched one: watch it
		// and what is below it. Files may have been written in it before
		// its watch existed, so the run is scheduled either way.
		w.sync(path, false)
		w.signal()
	case info.Mode().IsRegular():
		if _, ok := w.dirs[path]; ok {
			w.drop(path)
			w.signal()
		}
		if !supported(name) {
			return
		}
		w.known[path] = true
		w.watchFile(path)
		w.signal()
	default:
		// A symbolic link or another kind of entry is not followed. One put
		// where a watched directory or known supported file was replaces it.
		_, isDir := w.dirs[path]
		if isDir || w.watched[path] || w.known[path] {
			w.drop(path)
			w.signal()
		}
	}
}

// relist compares a directory with its last listing, for a backend that
// cannot say which entry changed.
func (w *Watcher) relist(dir string) {
	old, ok := w.dirs[dir]
	if !ok {
		return
	}
	// A directory replaced by a link is not listed: it is not a real
	// directory, and a path outside the root is never listed.
	info, err := w.lstat(dir)
	if err != nil || !info.IsDir() {
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			w.gone(dir)
		}
		return
	}
	entries, err := w.readDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			w.gone(dir)
		}
		return
	}
	now := map[string]bool{}
	for _, e := range entries {
		if key, ok := entryKey(e); ok {
			now[key] = true
		}
	}
	changed := false
	for key := range old {
		if !now[key] {
			changed = true
			w.drop(filepath.Join(dir, strings.TrimSuffix(key, "/")))
		}
	}
	for key := range now {
		if old[key] {
			continue
		}
		changed = true
		if strings.HasSuffix(key, "/") {
			w.sync(filepath.Join(dir, strings.TrimSuffix(key, "/")), false)
		}
	}
	w.dirs[dir] = now
	// The files are watched again: one replaced by a rename has a new
	// watch, and a new one gets its first.
	for key := range now {
		if !strings.HasSuffix(key, "/") {
			path := filepath.Join(dir, key)
			w.known[path] = true
			w.watchFile(path)
		}
	}
	if changed {
		w.signal()
	}
}

// entryKey is the listing key of a directory entry, and false for an entry
// the indexer does not see: hidden, a link or another non-regular entry, or
// a file it does not read.
func entryKey(e fs.DirEntry) (string, bool) {
	name := e.Name()
	switch {
	case hidden(name):
		return "", false
	case e.IsDir():
		return name + "/", true
	case e.Type().IsRegular() && supported(name):
		return name, true
	}
	return "", false
}

func (w *Watcher) watchFile(path string) {
	if !w.files {
		return
	}
	if _, ok := w.dirs[filepath.Dir(path)]; !ok {
		return
	}
	if err := w.b.add(path, false); err != nil {
		if w.watched[path] {
			w.b.remove(path)
			delete(w.watched, path)
		}
		if !w.failed[path] {
			w.failed[path] = true
			w.report([]string{path}, err)
		}
		return
	}
	w.watched[path] = true
	delete(w.failed, path)
}

// drop stops watching path and everything below it.
func (w *Watcher) drop(path string) {
	for d := range w.dirs {
		if below(d, path) {
			w.b.remove(d)
			delete(w.dirs, d)
		}
	}
	for f := range w.watched {
		if below(f, path) {
			w.b.remove(f)
			delete(w.watched, f)
		}
	}
	for f := range w.known {
		if below(f, path) {
			delete(w.known, f)
		}
	}
	for f := range w.failed {
		if below(f, path) {
			delete(w.failed, f)
		}
	}
}

// tree is the visible part of a folder: its directories, each with its
// listing when files are watched, and its supported files.
type tree struct {
	dirs  map[string]map[string]bool
	files map[string]bool
}

// walk lists the visible directories and supported files under top, with
// the indexer's rules: hidden entries are skipped, links are not followed,
// and a directory that cannot be read is skipped. Every path inside the root
// is reached through an os.Root of the folder and every component is checked
// with Lstat, so a directory swapped for a link cannot lead outside it.
func (w *Watcher) walk(top string) tree {
	t := tree{dirs: map[string]map[string]bool{}, files: map[string]bool{}}
	listing := func() map[string]bool {
		if w.files {
			return map[string]bool{}
		}
		return nil
	}
	root, err := openTreeRoot(w.root)
	if err != nil {
		return t
	}
	defer root.Close()
	topRel, ok := w.rel(top)
	if !ok {
		return t
	}
	topFS := filepath.ToSlash(topRel)
	fs.WalkDir(root.FS(), topFS, func(p string, d fs.DirEntry, err error) error {
		abs := w.root
		if p != "." {
			abs = filepath.Join(w.root, filepath.FromSlash(p))
		}
		if err != nil {
			if d != nil && d.IsDir() {
				// The directory cannot be read: like the indexer, skip it.
				delete(t.dirs, abs)
				if abs != top {
					if l := t.dirs[filepath.Dir(abs)]; l != nil {
						delete(l, filepath.Base(abs)+"/")
					}
				}
				return fs.SkipDir
			}
			return nil
		}
		if p == topFS {
			if !d.IsDir() {
				return fs.SkipAll
			}
			t.dirs[abs] = listing()
			return nil
		}
		key, ok := entryKey(d)
		if !ok {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if l := t.dirs[filepath.Dir(abs)]; l != nil {
			l[key] = true
		}
		if d.IsDir() {
			t.dirs[abs] = listing()
		} else {
			t.files[abs] = true
		}
		return nil
	})
	return t
}

// sync brings the watches under top in line with the folder. With prune it
// also drops watches under top for what is no longer there; without it, it
// only adds and refreshes. Each path that newly cannot be watched is
// reported in one warning for the pass.
func (w *Watcher) sync(top string, prune bool) {
	t := w.walk(top)
	if prune {
		for d := range w.dirs {
			if _, ok := t.dirs[d]; !ok && below(d, top) {
				w.b.remove(d)
				delete(w.dirs, d)
			}
		}
		for f := range w.watched {
			if !t.files[f] && below(f, top) {
				w.b.remove(f)
				delete(w.watched, f)
			}
		}
		for f := range w.known {
			if !t.files[f] && below(f, top) {
				delete(w.known, f)
			}
		}
		for f := range w.failed {
			if _, ok := t.dirs[f]; !ok && !t.files[f] && below(f, top) {
				delete(w.failed, f)
			}
		}
	}
	for f := range t.files {
		w.known[f] = true
	}
	var failed []string
	var firstErr error
	fail := func(p string, err error) {
		if !w.failed[p] {
			failed = append(failed, p)
			if firstErr == nil {
				firstErr = err
			}
		}
		w.failed[p] = true
	}
	// Parents before children, so a directory whose parent could not be
	// watched is still tried, and the order of warnings is stable.
	dirs := make([]string, 0, len(t.dirs))
	for d := range t.dirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		if err := w.b.add(d, true); err != nil {
			if _, ok := w.dirs[d]; ok {
				w.b.remove(d)
				delete(w.dirs, d)
			}
			fail(d, err)
			continue
		}
		w.dirs[d] = t.dirs[d]
		delete(w.failed, d)
	}
	if w.files {
		files := make([]string, 0, len(t.files))
		for f := range t.files {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			if _, ok := w.dirs[filepath.Dir(f)]; !ok {
				continue
			}
			if err := w.b.add(f, false); err != nil {
				if w.watched[f] {
					w.b.remove(f)
					delete(w.watched, f)
				}
				fail(f, err)
				continue
			}
			w.watched[f] = true
			delete(w.failed, f)
		}
	}
	if len(failed) > 0 {
		w.report(failed, firstErr)
	}
}

// report warns once about paths that cannot be watched.
func (w *Watcher) report(paths []string, err error) {
	what := "1 path"
	if len(paths) != 1 {
		what = fmt.Sprintf("%d paths", len(paths))
	}
	w.warn(fmt.Sprintf("%s cannot be watched, such as %s: %v. Changes there are picked up by the scan every 5 minutes.",
		what, paths[0], unwrapPath(err)))
}

// unwrapPath drops the path from an error that names one, because the
// warning names the path itself.
func unwrapPath(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}
	return err
}
