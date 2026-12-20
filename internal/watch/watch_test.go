package watch

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is a backend the test drives: it records the watches and delivers the
// events the test sends.
type fake struct {
	mu      sync.Mutex
	files   bool
	watches map[string]bool
	fail    map[string]error
	adds    int
	ch      chan event
	closed  bool
}

func newFake(files bool) *fake {
	return &fake{files: files, watches: map[string]bool{}, fail: map[string]error{}, ch: make(chan event, 64)}
}

func (f *fake) add(path string, isDir bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adds++
	if err := f.fail[path]; err != nil {
		return &os.PathError{Op: "watch", Path: path, Err: err}
	}
	f.watches[path] = true
	return nil
}

func (f *fake) remove(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.watches, path)
}

func (f *fake) watchesFiles() bool   { return f.files }
func (f *fake) events() <-chan event { return f.ch }
func (f *fake) close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.ch)
	}
	return nil
}

// list is the watched paths relative to root, sorted.
func (f *fake) list(root string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for p := range f.watches {
		rel, _ := filepath.Rel(root, p)
		out = append(out, filepath.ToSlash(rel))
	}
	sort.Strings(out)
	return out
}

func (f *fake) setFail(path string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.fail, path)
	} else {
		f.fail[path] = err
	}
}

// folder makes a temporary folder with files; a name ending in / is a
// directory.
func folder(t *testing.T, entries ...string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		mk(t, root, e)
	}
	return root
}

func mk(t *testing.T, root, e string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(e, "/")))
	if strings.HasSuffix(e, "/") {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("symbolic links need a privilege here:", err)
		}
		t.Fatal(err)
	}
}

// signalled reports and clears a pending change signal.
func signalled(w *Watcher) bool {
	select {
	case <-w.changes:
		return true
	default:
		return false
	}
}

func warnings(w *Watcher) []string {
	var out []string
	for {
		select {
		case s := <-w.warnings:
			out = append(out, s)
		default:
			return out
		}
	}
}

func prepared(t *testing.T, root string, b *fake) *Watcher {
	t.Helper()
	w, err := prepare(root, b)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestInitialWatchesFollowTheWalk(t *testing.T) {
	root := folder(t, "a.md", "sub/b.pdf", "sub/deep/c.markdown", ".git/HEAD", ".hidden/x.md", "sub/.cache/", "other.csv")
	outside := folder(t, "outside/x.md")
	symlink(t, filepath.Join(outside, "outside"), filepath.Join(root, "linked"))
	b := newFake(false)
	w := prepared(t, root, b)
	if got, want := b.list(root), []string{".", "sub", "sub/deep"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("watches %v, want %v", got, want)
	}
	if ws := warnings(w); len(ws) != 0 {
		t.Fatalf("warnings: %v", ws)
	}

	// A backend that watches files also watches each supported file, and
	// nothing hidden, linked, or unsupported.
	bf := newFake(true)
	prepared(t, root, bf)
	if got, want := bf.list(root), []string{".", "a.md", "sub", "sub/b.pdf", "sub/deep", "sub/deep/c.markdown"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("watches %v, want %v", got, want)
	}
}

func TestStartFailsWhenTheRootCannotBeWatched(t *testing.T) {
	root := folder(t, "a.md")
	b := newFake(false)
	b.setFail(root, errors.New("no watches left"))
	if _, err := start(root, b); err == nil || !strings.Contains(err.Error(), "no watches left") {
		t.Fatalf("err %v", err)
	}
	if !b.closed {
		t.Fatal("the backend was left open")
	}
	file := mk(t, root, "f.md")
	if _, err := start(file, newFake(false)); err == nil {
		t.Fatal("a file was watched as the folder")
	}
}

func TestFileEventsSchedule(t *testing.T) {
	root := folder(t, "a.md", "sub/")
	b := newFake(false)
	w := prepared(t, root, b)
	signalled(w)

	for _, c := range []struct {
		what string
		ev   event
		want bool
	}{
		{"modify a note", event{path: filepath.Join(root, "a.md"), op: opChange}, true},
		{"create a pdf", event{path: mk(t, root, "sub/n.PDF"), op: opChange}, true},
		{"remove a note", event{path: filepath.Join(root, "gone.md"), op: opRemove}, true},
		{"rename away", event{path: filepath.Join(root, "old.markdown"), op: opRemove}, true},
		{"a vanished note", event{path: filepath.Join(root, "vanished.md"), op: opChange}, true},
		{"a text file", event{path: mk(t, root, "plain.txt"), op: opChange}, true},
		{"an html page", event{path: mk(t, root, "page.HTML"), op: opChange}, true},
		{"a word document", event{path: mk(t, root, "sub/letter.docx"), op: opChange}, true},
		{"a book removed", event{path: filepath.Join(root, "book.epub"), op: opRemove}, true},
		{"an unsupported file", event{path: mk(t, root, "notes.csv"), op: opChange}, false},
		{"an unsupported removal", event{path: filepath.Join(root, "x.tmp"), op: opRemove}, false},
		{"a hidden file", event{path: mk(t, root, ".a.md.swp"), op: opChange}, false},
		{"a hidden note", event{path: mk(t, root, ".draft.md"), op: opChange}, false},
		{"a hidden removal", event{path: filepath.Join(root, ".draft.md"), op: opRemove}, false},
		{"outside the root", event{path: filepath.Join(filepath.Dir(root), "x.md"), op: opChange}, false},
		{"the root itself", event{path: root, op: opChange}, false},
	} {
		w.handle(c.ev)
		if got := signalled(w); got != c.want {
			t.Errorf("%s: signalled %v, want %v", c.what, got, c.want)
		}
	}
}

// A regular file the indexer read, replaced by a link in one rename, is a
// change for a backend that watches files as well as one that does not.
func TestAFileReplacedByALinkSchedulesForEveryBackend(t *testing.T) {
	for _, files := range []bool{false, true} {
		name := "directory events only"
		if files {
			name = "file events"
		}
		t.Run(name, func(t *testing.T) {
			root := folder(t, "a.md")
			outside := folder(t, "secret.md")
			b := newFake(files)
			w := prepared(t, root, b)
			signalled(w)

			note := filepath.Join(root, "a.md")
			if err := os.Remove(note); err != nil {
				t.Fatal(err)
			}
			symlink(t, filepath.Join(outside, "secret.md"), note)
			w.handle(event{path: note, op: opChange})
			if !signalled(w) {
				t.Fatal("replacing a known file with a link did not schedule a run")
			}
			if b.watches[note] || w.watched[note] || w.known[note] {
				t.Fatalf("the link is still tracked: watches=%v watched=%v known=%v", b.list(root), w.watched, w.known)
			}

			// A link created at a name no supported file held is not a change.
			link := filepath.Join(root, "b.md")
			symlink(t, filepath.Join(outside, "secret.md"), link)
			w.handle(event{path: link, op: opChange})
			if signalled(w) {
				t.Fatal("a new link scheduled a run")
			}
		})
	}
}

func TestPathChecksStayInsideTheRoot(t *testing.T) {
	root := folder(t, "a.md")
	outside := folder(t, "secret.md")
	link := filepath.Join(root, "outside")
	symlink(t, outside, link)
	b := newFake(false)
	w := prepared(t, root, b)
	if info, err := w.lstat(filepath.Join(link, "secret.md")); err == nil {
		t.Fatalf("lstat followed a link outside the root: %v", info)
	}
	if _, err := w.readDir(link); err == nil {
		t.Fatal("readDir followed a link outside the root")
	}
	w.sync(root, true)
	for p := range b.watches {
		if strings.Contains(p, "outside") {
			t.Fatalf("a link outside the root was watched: %s", p)
		}
	}
}

func TestLinksAreNotFollowed(t *testing.T) {
	root := folder(t, "a.md", "real/")
	outside := folder(t, "x.md", "dir/y.md")
	b := newFake(true)
	w := prepared(t, root, b)
	signalled(w)
	before := b.list(root)

	symlink(t, filepath.Join(outside, "x.md"), filepath.Join(root, "link.md"))
	symlink(t, filepath.Join(outside, "dir"), filepath.Join(root, "linkdir"))
	w.handle(event{path: filepath.Join(root, "link.md"), op: opChange})
	w.handle(event{path: filepath.Join(root, "linkdir"), op: opChange, dir: true})
	if signalled(w) {
		t.Fatal("a link scheduled a run")
	}
	if after := b.list(root); !reflect.DeepEqual(after, before) {
		t.Fatalf("a link was watched: %v", after)
	}

	// A watched directory replaced by a link is dropped, and that is a
	// change.
	if err := os.Remove(filepath.Join(root, "real")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(outside, "dir"), filepath.Join(root, "real"))
	w.handle(event{path: filepath.Join(root, "real"), op: opChange})
	if !signalled(w) {
		t.Fatal("the replaced directory did not schedule a run")
	}
	for _, p := range b.list(root) {
		if strings.HasPrefix(p, "real") || strings.HasPrefix(p, "link") {
			t.Fatalf("still watched: %v", b.list(root))
		}
	}
}

func TestDirectoryCreatedRemovedAndRenamed(t *testing.T) {
	root := folder(t, "a.md", "old/inner/n.md")
	b := newFake(false)
	w := prepared(t, root, b)
	signalled(w)

	// A directory with a file already in it: watched with its subtree, and
	// a run is scheduled for the file written before the watch existed.
	mk(t, root, "new/deeper/f.md")
	w.handle(event{path: filepath.Join(root, "new"), op: opChange, dir: true})
	if !signalled(w) {
		t.Fatal("a new directory did not schedule a run")
	}
	if got, want := b.list(root), []string{".", "new", "new/deeper", "old", "old/inner"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after create: %v", got)
	}

	// Renamed: the old path and its subtree are dropped, the new watched.
	if err := os.Rename(filepath.Join(root, "old"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	w.handle(event{path: filepath.Join(root, "old"), op: opRemove, dir: true})
	w.handle(event{path: filepath.Join(root, "moved"), op: opChange, dir: true})
	w.handle(event{path: filepath.Join(root, "old"), op: opGone, dir: true}) // the late self event
	if !signalled(w) {
		t.Fatal("a rename did not schedule a run")
	}
	if got, want := b.list(root), []string{".", "moved", "moved/inner", "new", "new/deeper"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after rename: %v", got)
	}

	// Removed, as the parent reports it without the directory flag.
	if err := os.RemoveAll(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	w.handle(event{path: filepath.Join(root, "new"), op: opRemove})
	if !signalled(w) {
		t.Fatal("a removed directory did not schedule a run")
	}
	if got, want := b.list(root), []string{".", "moved", "moved/inner"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("after remove: %v", got)
	}

	// A hidden directory is neither watched nor a change; renaming a
	// visible one to a hidden name drops it.
	mk(t, root, ".trash/x.md")
	w.handle(event{path: filepath.Join(root, ".trash"), op: opChange, dir: true})
	if signalled(w) || len(b.list(root)) != 3 {
		t.Fatalf("a hidden directory: %v", b.list(root))
	}
	if err := os.Rename(filepath.Join(root, "moved"), filepath.Join(root, ".moved")); err != nil {
		t.Fatal(err)
	}
	w.handle(event{path: filepath.Join(root, "moved"), op: opRemove, dir: true})
	if !signalled(w) || !reflect.DeepEqual(b.list(root), []string{"."}) {
		t.Fatalf("after hiding: %v", b.list(root))
	}

	// A sibling whose name starts like a watched one is not dropped with it.
	mk(t, root, "ab/")
	mk(t, root, "abc/")
	w.handle(event{path: filepath.Join(root, "ab"), op: opChange})
	w.handle(event{path: filepath.Join(root, "abc"), op: opChange})
	w.handle(event{path: filepath.Join(root, "ab"), op: opRemove, dir: true})
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "abc"}) {
		t.Fatalf("prefix sibling: %v", got)
	}
}

func TestRootRemoved(t *testing.T) {
	parent := folder(t, "notes/sub/a.md")
	root := filepath.Join(parent, "notes")
	b := newFake(false)
	w := prepared(t, root, b)
	signalled(w)
	if err := os.Rename(root, filepath.Join(parent, "moved")); err != nil {
		t.Fatal(err)
	}
	w.handle(event{path: root, op: opGone, dir: true})
	if !signalled(w) || len(b.list(root)) != 0 {
		t.Fatalf("watches %v", b.list(root))
	}
	if ws := warnings(w); len(ws) != 1 || !strings.Contains(ws[0], "was removed or moved") {
		t.Fatalf("warnings %v", ws)
	}
	// The next full walk watches it again.
	if err := os.Rename(filepath.Join(parent, "moved"), root); err != nil {
		t.Fatal(err)
	}
	w.sync(w.root, true)
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "sub"}) {
		t.Fatalf("after the walk: %v", got)
	}
}

// A late or misattributed gone event for a directory that is there drops
// the old watch and watches the directory again.
func TestGoneForADirectoryThatIsThere(t *testing.T) {
	root := folder(t, "a/b/x.md")
	b := newFake(false)
	w := prepared(t, root, b)
	signalled(w)
	before := b.adds
	w.handle(event{path: filepath.Join(root, "a"), op: opGone, dir: true})
	if !signalled(w) {
		t.Fatal("no run")
	}
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "a", "a/b"}) || b.adds-before != 2 {
		t.Fatalf("watches %v after %d adds", got, b.adds-before)
	}
	if ws := warnings(w); len(ws) != 0 {
		t.Fatalf("warnings %v", ws)
	}
	// The root too: no warning while it is there.
	w.handle(event{path: root, op: opGone, dir: true})
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "a", "a/b"}) || len(warnings(w)) != 0 {
		t.Fatalf("watches %v", got)
	}
}

func TestOverflowWarnsOnceAndWalksAgain(t *testing.T) {
	root := folder(t, "a.md")
	b := newFake(false)
	w := prepared(t, root, b)
	signalled(w)
	mk(t, root, "missed/x.md") // created while events were lost
	w.handle(event{op: opOverflow})
	w.handle(event{op: opOverflow})
	if !signalled(w) {
		t.Fatal("an overflow did not schedule a run")
	}
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "missed"}) {
		t.Fatalf("the walk did not find the missed directory: %v", got)
	}
	if ws := warnings(w); len(ws) != 1 || !strings.Contains(ws[0], "queue of file events was full") {
		t.Fatalf("warnings %v", ws)
	}
}

func TestDirectoryThatCannotBeWatchedWarnsOnce(t *testing.T) {
	root := folder(t, "a.md", "ok/", "bad/x.md", "bad2/")
	b := newFake(false)
	b.setFail(filepath.Join(root, "bad"), errors.New("no watches left"))
	b.setFail(filepath.Join(root, "bad2"), errors.New("no watches left"))
	w := prepared(t, root, b)
	ws := warnings(w)
	if len(ws) != 1 || !strings.Contains(ws[0], "2 paths cannot be watched, such as "+filepath.Join(root, "bad")+": no watches left.") {
		t.Fatalf("warnings %v", ws)
	}
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "ok"}) {
		t.Fatalf("watches %v", got)
	}
	// Walking again does not repeat the warning while it still fails.
	w.sync(w.root, true)
	w.handle(event{path: filepath.Join(root, "bad"), op: opChange, dir: true})
	if ws := warnings(w); len(ws) != 0 {
		t.Fatalf("repeated: %v", ws)
	}
	// It is still a change: the scan covers it.
	if !signalled(w) {
		t.Fatal("no run for a directory that is not watched")
	}
	// Once it can be watched it is, and a later failure warns again.
	b.setFail(filepath.Join(root, "bad"), nil)
	w.sync(w.root, true)
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "bad", "ok"}) {
		t.Fatalf("watches %v", got)
	}
	b.setFail(filepath.Join(root, "bad"), errors.New("again"))
	w.sync(w.root, true)
	if ws := warnings(w); len(ws) != 1 || !strings.Contains(ws[0], "1 path cannot be watched") {
		t.Fatalf("warnings %v", ws)
	}
	// Removing an unwatched directory still schedules a run.
	if err := os.RemoveAll(filepath.Join(root, "bad2")); err != nil {
		t.Fatal(err)
	}
	w.handle(event{path: filepath.Join(root, "bad2"), op: opRemove})
	if !signalled(w) {
		t.Fatal("removing an unwatched directory did not schedule a run")
	}
}

func TestUnreadableDirectoryIsSkipped(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not stop this user from reading")
	}
	root := folder(t, "a.md", "locked/x.md")
	locked := filepath.Join(root, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	b := newFake(false)
	w := prepared(t, root, b)
	if got := b.list(root); !reflect.DeepEqual(got, []string{"."}) {
		t.Fatalf("watches %v", got)
	}
	if ws := warnings(w); len(ws) != 0 {
		t.Fatalf("the indexer skips it silently, so does the watcher: %v", ws)
	}
}

func TestRescanReconciles(t *testing.T) {
	root := folder(t, "a/", "b/c/")
	b := newFake(false)
	w := prepared(t, root, b)
	// Changes made while no event arrived.
	os.RemoveAll(filepath.Join(root, "b"))
	mk(t, root, "d/e/f.md")
	mk(t, root, ".h/")
	w.sync(w.root, true)
	if got := b.list(root); !reflect.DeepEqual(got, []string{".", "a", "d", "d/e"}) {
		t.Fatalf("watches %v", got)
	}
	// The walk refreshes every watch, so a directory put back at a path
	// that was watched gets a watch on the new one.
	before := b.adds
	w.sync(w.root, true)
	if b.adds-before != 4 {
		t.Fatalf("refreshed %d watches", b.adds-before)
	}
}

// A backend that sees only that a directory changed: the directory is
// listed again, and only a visible supported entry is a change.
func TestRelistForDirectoryOnlyEvents(t *testing.T) {
	root := folder(t, "a.md", "sub/")
	b := newFake(true)
	w := prepared(t, root, b)
	signalled(w)

	mk(t, root, ".a.md.swp")
	mk(t, root, "notes.csv")
	w.handle(event{path: root, op: opRescan, dir: true})
	if signalled(w) {
		t.Fatal("a hidden or unsupported entry scheduled a run")
	}

	mk(t, root, "b.md")
	mk(t, root, "new/c.pdf")
	w.handle(event{path: root, op: opRescan, dir: true})
	if !signalled(w) {
		t.Fatal("a new note did not schedule a run")
	}
	if got, want := b.list(root), []string{".", "a.md", "b.md", "new", "new/c.pdf", "sub"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("watches %v, want %v", got, want)
	}

	os.Remove(filepath.Join(root, "a.md"))
	os.RemoveAll(filepath.Join(root, "sub"))
	w.handle(event{path: root, op: opRescan, dir: true})
	if !signalled(w) {
		t.Fatal("a removal did not schedule a run")
	}
	if got, want := b.list(root), []string{".", "b.md", "new", "new/c.pdf"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("watches %v, want %v", got, want)
	}

	// A file saved by renaming another over it: the old watch reports a
	// removal, and the new file is watched.
	b.remove(filepath.Join(root, "b.md"))
	w.handle(event{path: filepath.Join(root, "b.md"), op: opRemove})
	if !signalled(w) || !b.watches[filepath.Join(root, "b.md")] {
		t.Fatalf("the replaced file: %v", b.list(root))
	}

	// A file written in place.
	w.handle(event{path: filepath.Join(root, "b.md"), op: opChange})
	if !signalled(w) {
		t.Fatal("a write did not schedule a run")
	}

	// A directory replaced by a link when listed is dropped, not followed.
	outside := folder(t, "secret/x.md")
	mk(t, root, "swap/")
	w.handle(event{path: root, op: opRescan, dir: true})
	signalled(w)
	os.Remove(filepath.Join(root, "swap"))
	symlink(t, outside, filepath.Join(root, "swap"))
	w.handle(event{path: filepath.Join(root, "swap"), op: opRescan, dir: true})
	if !signalled(w) {
		t.Fatal("the replaced directory did not schedule a run")
	}
	for p := range b.watches {
		if strings.Contains(p, "secret") || strings.HasSuffix(p, "swap") {
			t.Fatalf("followed the link: %v", b.list(root))
		}
	}

	// A directory that is gone when listed.
	os.RemoveAll(filepath.Join(root, "new"))
	w.handle(event{path: filepath.Join(root, "new"), op: opRescan, dir: true})
	if !signalled(w) {
		t.Fatal("a vanished directory did not schedule a run")
	}
}

func TestLoopDeliversAndCloses(t *testing.T) {
	root := folder(t, "a.md")
	b := newFake(false)
	w, err := start(root, b)
	if err != nil {
		t.Fatal(err)
	}
	b.ch <- event{path: filepath.Join(root, "a.md"), op: opChange}
	select {
	case <-w.Changes():
	case <-time.After(5 * time.Second):
		t.Fatal("no change")
	}
	mk(t, root, "later/")
	w.Rescan()
	w.Rescan() // folded into the first
	deadline := time.Now().Add(5 * time.Second)
	for !reflect.DeepEqual(b.list(root), []string{".", "later"}) {
		if time.Now().After(deadline) {
			t.Fatalf("the rescan did not run: %v", b.list(root))
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.ch <- event{op: opError, err: errors.New("broken")}
	select {
	case s := <-w.Warnings():
		if !strings.Contains(s, "no longer watched: broken") {
			t.Fatalf("warning %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no warning")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil || !b.closed {
		t.Fatal("close twice")
	}
	var nilWatcher *Watcher
	if nilWatcher.Close() != nil {
		t.Fatal("nil close")
	}
}

// Warnings beyond the buffer are dropped rather than blocking the watcher.
func TestWarningsDoNotBlock(t *testing.T) {
	root := folder(t)
	w := prepared(t, root, newFake(false))
	for range warningBuffer * 2 {
		w.warn("x")
	}
	if n := len(warnings(w)); n != warningBuffer {
		t.Fatalf("%d warnings", n)
	}
}
