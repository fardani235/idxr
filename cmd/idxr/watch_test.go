package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/index"
	idxsession "idxr/internal/session"
	"idxr/internal/settings"
	"idxr/internal/watch"
)

// syncBuffer is a buffer a running command writes to while the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fakeSource is a watcher the test drives.
type fakeSource struct {
	changes  chan struct{}
	warnings chan string
	rescans  atomic.Int32
	closed   atomic.Bool
}

func newFakeSource() *fakeSource {
	return &fakeSource{changes: make(chan struct{}, 1), warnings: make(chan string, 8)}
}

func (f *fakeSource) Changes() <-chan struct{} { return f.changes }
func (f *fakeSource) Warnings() <-chan string  { return f.warnings }
func (f *fakeSource) Rescan()                  { f.rescans.Add(1) }
func (f *fakeSource) Close() error             { f.closed.Store(true); return nil }

func (f *fakeSource) change() {
	select {
	case f.changes <- struct{}{}:
	default:
	}
}

// watching replaces the watcher and the schedule for one test. It returns
// the fake, and counts the watchers started.
func watching(t *testing.T, period time.Duration) (*fakeSource, *atomic.Int32) {
	t.Helper()
	src := newFakeSource()
	var started atomic.Int32
	oldStart, oldDebounce, oldPeriod := startWatcher, watchDebounce, watchPeriod
	startWatcher = func(string) (changeSource, error) { started.Add(1); return src, nil }
	watchDebounce, watchPeriod = 20*time.Millisecond, period
	t.Cleanup(func() { startWatcher, watchDebounce, watchPeriod = oldStart, oldDebounce, oldPeriod })
	return src, &started
}

// watchRun is a watch command running in the test process.
type watchRun struct {
	t              *testing.T
	stdout, stderr *syncBuffer
	cancel         context.CancelFunc
	done           chan int
	ended          chan struct{} // closed when the command returned
}

func (d *desk) startWatch(signal int, args ...string) *watchRun {
	d.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &watchRun{t: d.t, stdout: &syncBuffer{}, stderr: &syncBuffer{}, cancel: cancel, done: make(chan int, 1), ended: make(chan struct{})}
	e := d.env(invocation{ctx: ctx, signal: signal}, w.stdout, w.stderr)
	command, rest := dispatch(args)
	if command != "watch" {
		d.t.Fatalf("%q is not a watch command", args)
	}
	go func() {
		w.done <- runCommand(e, command, rest)
		close(w.ended)
	}()
	d.t.Cleanup(func() {
		cancel()
		select {
		case <-w.ended:
		case <-time.After(30 * time.Second):
		}
	})
	return w
}

// waitFor waits until standard error holds want n times.
func (w *watchRun) waitFor(want string, n int) {
	w.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for strings.Count(w.stderr.String(), want) < n {
		select {
		case status := <-w.done:
			w.done <- status
			w.t.Fatalf("watch ended with %d while waiting for %q\nstdout: %s\nstderr: %s", status, want, w.stdout, w.stderr)
		default:
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("timed out waiting for %d of %q\nstdout: %s\nstderr: %s", n, want, w.stdout, w.stderr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// stop cancels the run, as a signal does, and returns its result.
func (w *watchRun) stop() result {
	w.t.Helper()
	w.cancel()
	return w.wait()
}

func (w *watchRun) wait() result {
	w.t.Helper()
	select {
	case status := <-w.done:
		return result{status, w.stdout.String(), w.stderr.String()}
	case <-time.After(30 * time.Second):
		w.t.Fatalf("watch did not stop\nstdout: %s\nstderr: %s", w.stdout, w.stderr)
		return result{}
	}
}

// events parses the JSON lines of standard output.
func events(t *testing.T, out string) []map[string]any {
	t.Helper()
	var list []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" {
			t.Fatalf("an empty line in %q", out)
		}
		var ev map[string]any
		dec := json.NewDecoder(strings.NewReader(line))
		if err := dec.Decode(&ev); err != nil || dec.More() {
			t.Fatalf("not one JSON object on a line: %q (%v)", line, err)
		}
		if ev["version"] != 1.0 || ev["command"] != "watch" {
			t.Fatalf("event %v", ev)
		}
		list = append(list, ev)
	}
	return list
}

func eventNames(list []map[string]any) []string {
	var names []string
	for _, ev := range list {
		names = append(names, ev["event"].(string))
	}
	return names
}

func keysOf(m map[string]any) []string {
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestWatchDispatchAndHelp(t *testing.T) {
	if c, rest := dispatch([]string{"watch", "--json"}); c != "watch" || !reflect.DeepEqual(rest, []string{"--json"}) {
		t.Fatalf("dispatch: %q %q", c, rest)
	}
	if c, _ := dispatch([]string{"./watch"}); c != "" {
		t.Fatal("./watch is a folder")
	}
	d := newDesk(t)
	for _, flag := range []string{"-h", "--help"} {
		r := d.run("watch", flag)
		wantStatus(t, r, exitOK)
		for _, want := range []string{"idxr watch [flags] [folder]", "-json", "-quiet", "-workspace", "-folder", "Exit status:",
			"every 5 minutes", "idxr cache remove", "write lock", "half a second"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%s: help lacks %q:\n%s", flag, want, r.stderr)
			}
		}
		if r.stdout != "" {
			t.Errorf("help on standard output: %q", r.stdout)
		}
	}
}

func TestWatchUsageErrors(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	_, started := watching(t, time.Hour)
	before := tree(t, d.base)
	for _, args := range [][]string{
		{"watch", "--bogus"},
		{"watch", "a", "b"},
		{"watch", "--folder", "a", "b"},
		{"watch", "--folder", "a", "--", "b"},
		{"watch", ""},
		{"watch", "--folder", ""},
		{"watch", "--folder", "  "},
		{"watch", "--workspace", "default", d.notes},
		{"watch", "--workspace", "default", "--folder", d.notes},
		{"watch", "--workspace", ""},
	} {
		r := d.run(args...)
		if r.status != exitUsage || r.stdout != "" || !strings.Contains(r.stderr, "Run idxr watch --help for usage.") {
			t.Errorf("%q: status %d stdout %q stderr %s", args, r.status, r.stdout, r.stderr)
		}
		// With --json, the error is one event.
		r = d.run(append([]string{"watch", "--json"}, args[1:]...)...)
		wantStatus(t, r, exitUsage)
		list := events(t, r.stdout)
		if len(list) != 1 || list[0]["event"] != "error" || list[0]["error"] == "" {
			t.Errorf("%q: %v", args, list)
		} else if got := keysOf(list[0]); !reflect.DeepEqual(got, []string{"command", "error", "event", "folder", "version"}) {
			t.Errorf("keys %v", got)
		}
	}
	// --json after the folder still asks for the event.
	r := d.run("watch", "a", "b", "--json")
	wantStatus(t, r, exitUsage)
	if list := events(t, r.stdout); list[0]["event"] != "error" {
		t.Fatalf("%v", list)
	}
	if started.Load() != 0 {
		t.Fatal("a usage error started a watcher")
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed the disk:\n%s\n---\n%s", before, after)
	}
}

func TestWatchRefusesBeforeWatching(t *testing.T) {
	_, started := watching(t, time.Hour)

	// No configuration.
	d := newDesk(t)
	r := d.run("watch", "--json")
	wantStatus(t, r, exitFailure)
	if list := events(t, r.stdout); len(list) != 1 || list[0]["event"] != "error" ||
		!strings.Contains(list[0]["error"].(string), "idxr --setup") {
		t.Fatalf("%v", list)
	}
	if exists(d.cfgPath) || exists(d.cache) {
		t.Fatal("a refused watch wrote something")
	}

	// No workspace.
	d.configure(func(c *config.Config) { c.Workspaces, c.Active, c.Folder = nil, "", "" })
	r = d.run("watch")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "holds no workspace") || r.stdout != "" {
		t.Fatalf("%s", r.stderr)
	}

	// An unknown workspace, by flag and by variable.
	d.configure(nil)
	r = d.run("watch", "--workspace", "ghost")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%s", r.stderr)
	}
	d.environ["IDXR_WORKSPACE"] = "ghost"
	r = d.run("watch")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%s", r.stderr)
	}
	delete(d.environ, "IDXR_WORKSPACE")

	// A folder that is missing, a file, or holds idxr's own directories.
	file := filepath.Join(d.notes, "pricing.md")
	for _, folder := range []string{filepath.Join(d.base, "gone"), file, d.base} {
		r = d.run("watch", "--json", folder)
		wantStatus(t, r, exitFailure)
		if list := events(t, r.stdout); list[0]["event"] != "error" || list[0]["error"] == "" {
			t.Fatalf("%s: %v", folder, list)
		}
	}

	// An unconfirmed remote configuration is refused in
	// TestCommandsRefuseAnUnconfirmedRemoteConfiguration, with the others.
	if started.Load() != 0 {
		t.Fatal("a refused watch started a watcher")
	}
}

func TestWatchTextRun(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	savedConfig, _ := os.ReadFile(d.cfgPath)
	src, started := watching(t, time.Hour)

	w := d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed "+d.notes+": 2 files with text, 2 passages (3 read, ", 1)
	if !strings.Contains(w.stderr.String(), "idxr: watching "+d.notes+"; press ctrl+c to stop") {
		t.Fatalf("no start line:\n%s", w.stderr)
	}
	if !strings.Contains(w.stderr.String(), "idxr: scan.pdf: ") {
		t.Fatalf("the problem is not listed:\n%s", w.stderr)
	}

	// A change: a debounced run reads only the new file.
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight.\n")
	src.change()
	w.waitFor("idxr: Indexed "+d.notes+": 3 files with text, 3 passages (1 read, ", 1)

	// A removal: the file loses its passages.
	os.Remove(filepath.Join(d.notes, "bread.md"))
	src.change()
	w.waitFor(", 1 removed)", 1)

	r := w.stop()
	wantStatus(t, r, 130)
	if r.stdout != "" {
		t.Fatalf("text mode wrote to standard output: %q", r.stdout)
	}
	if !strings.HasSuffix(r.stderr, "idxr: Stopped watching "+d.notes+".\n") {
		t.Fatalf("no stop line:\n%s", r.stderr)
	}
	if started.Load() != 1 || !src.closed.Load() {
		t.Fatal("the watcher was not started once and closed")
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(savedConfig) {
		t.Fatal("the configuration file changed")
	}
	// The index answers a question without another run.
	r = d.run("ask", "--json", "--no-index", "sourdough")
	if doc, _ := document(t, r.stdout); strings.Contains(r.stdout, "bread.md") || doc["error"] == nil {
		t.Fatalf("%s", r.stdout)
	}
}

func TestWatchSelectsWorkspaceAndFolder(t *testing.T) {
	type choice struct {
		name string
		env  string
		val  func(work, other string) string
		args func(work, other string) []string
		want func(work, other, notes string) string
	}
	choices := []choice{
		{name: "flag workspace", args: func(work, other string) []string { return []string{"watch", "--workspace", "work"} },
			want: func(work, other, notes string) string { return work }},
		{name: "environment workspace", env: "IDXR_WORKSPACE", val: func(work, other string) string { return "work" },
			args: func(work, other string) []string { return []string{"watch"} },
			want: func(work, other, notes string) string { return work }},
		{name: "flag folder", args: func(work, other string) []string { return []string{"watch", "--folder", other} },
			want: func(work, other, notes string) string { return other }},
		{name: "environment folder", env: "IDXR_FOLDER", val: func(work, other string) string { return other },
			args: func(work, other string) []string { return []string{"watch"} },
			want: func(work, other, notes string) string { return other }},
		{name: "positional folder", args: func(work, other string) []string { return []string{"watch", other} },
			want: func(work, other, notes string) string { return other }},
	}
	for _, c := range choices {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t)
			work := filepath.Join(d.base, "home", "work")
			d.write(work, "w.md", "# Work\n\nWombats live in burrows.\n")
			d.configure(func(cfg *config.Config) {
				cfg.Workspaces = append(cfg.Workspaces, config.Workspace{Name: "work", Folder: work})
			})
			other := filepath.Join(d.base, "home", "other")
			d.write(other, "o.md", "# Other\n\nQuokkas live on Rottnest Island.\n")
			if c.env != "" {
				d.environ[c.env] = c.val(work, other)
			}
			src := newFakeSource()
			roots := make(chan string, 1)
			oldStart, oldDebounce, oldPeriod := startWatcher, watchDebounce, watchPeriod
			startWatcher = func(root string) (changeSource, error) { roots <- root; return src, nil }
			watchDebounce, watchPeriod = 20*time.Millisecond, time.Hour
			t.Cleanup(func() { startWatcher, watchDebounce, watchPeriod = oldStart, oldDebounce, oldPeriod })
			saved, err := os.ReadFile(d.cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			w := d.startWatch(int(syscall.SIGINT), c.args(work, other)...)
			w.waitFor("idxr: Indexed ", 1)
			r := w.stop()
			wantStatus(t, r, 130)
			if got, want := <-roots, c.want(work, other, d.notes); got != want {
				t.Fatalf("watched %s, want %s", got, want)
			}
			now, _ := os.ReadFile(d.cfgPath)
			if string(now) != string(saved) {
				t.Fatal("the configuration file changed")
			}
		})
	}
}

// watch-mode 2.5: a second signal ends the process at once while the clean
// stop is still waiting.
func TestSecondSignalEndsTheProcessAtOnce(t *testing.T) {
	if os.Getenv("IDXR_SECOND_SIGNAL_HELPER") == "1" {
		_, stop := osEnv()
		defer stop()
		fmt.Fprintln(os.Stdout, "ready")
		select {} // a run that ignores the first cancellation
	}
	if runtime.GOOS == "windows" {
		t.Skip("these tests send POSIX signals")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSecondSignalEndsTheProcessAtOnce$")
	cmd.Env = append(os.Environ(), "IDXR_SECOND_SIGNAL_HELPER=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
		}
	}()
	ready := make(chan error, 1)
	go func() { _, err := bufio.NewReader(stdout).ReadString('\n'); ready <- err }()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatalf("helper did not start: %v\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("helper did not print ready")
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-wait:
		t.Fatalf("the process ended on the first signal: %v\n%s", err, stderr.String())
	case <-time.After(200 * time.Millisecond):
	}
	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-wait:
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 130 {
			t.Fatalf("exit after the second signal: %v, want status 130\n%s", err, stderr.String())
		}
		if waited := time.Since(start); waited > 5*time.Second {
			t.Fatalf("the second signal took %s", waited)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second signal did not end the process at once")
	}
}

func TestWatchReopensAReplacedFolder(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, time.Hour)
	w := d.startWatch(int(syscall.SIGINT), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)

	moved := d.notes + "-old"
	if err := os.Rename(d.notes, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.notes, 0o755); err != nil {
		t.Fatal(err)
	}
	d.write(d.notes, "new.md", "# New\n\nKoalas sleep in eucalyptus trees for most of the day.\n")
	src.change()
	w.waitFor("idxr: Indexed ", 2)
	r := w.stop()
	wantStatus(t, r, 130)
	list := events(t, r.stdout)
	if got := eventNames(list); !reflect.DeepEqual(got, []string{"ready", "run", "run", "stopped"}) {
		t.Fatalf("events %v", got)
	}
	if list[2]["files"] != 1.0 || list[2]["error"] != "" {
		t.Fatalf("run after replacement %v", list[2])
	}
	// The new folder's file is indexed and the moved folder's files are gone.
	r = d.run("contents", "--json")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "new.md") || strings.Contains(r.stdout, "pricing.md") || strings.Contains(r.stdout, "garden.md") {
		t.Fatalf("contents after replacement: %s", r.stdout)
	}
}

func TestWatchJSONStream(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, time.Hour)

	w := d.startWatch(int(syscall.SIGTERM), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)
	src.change()
	w.waitFor("idxr: Indexed ", 2)
	r := w.stop()
	wantStatus(t, r, 143)

	list := events(t, r.stdout)
	if got := eventNames(list); !reflect.DeepEqual(got, []string{"ready", "run", "run", "stopped"}) {
		t.Fatalf("events %v", got)
	}
	if list[0]["folder"] != d.notes || list[0]["error"] != "" || list[3]["folder"] != d.notes {
		t.Fatalf("ready %v, stopped %v", list[0], list[3])
	}
	// A run event is the index document with the event name.
	idx := d.run("index", "--json", "--quiet")
	doc, indexKeys := document(t, idx.stdout)
	want := append(append([]string{}, indexKeys...), "event")
	sort.Strings(want)
	if got := keysOf(list[1]); !reflect.DeepEqual(got, want) {
		t.Fatalf("run keys %v\nwant %v", got, want)
	}
	run := list[2]
	if run["command"] != "watch" || run["event"] != "run" || run["error"] != "" || run["cancelled"] != false ||
		run["folder"] != d.notes || run["files"] != doc["files"] || run["unchanged"] != 3.0 && run["unchanged"] != 2.0 {
		t.Fatalf("run %v", run)
	}
	// Diagnostics stay on standard error.
	if !strings.Contains(r.stderr, "scan.pdf") || !strings.Contains(r.stderr, "watching") {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
}

func TestWatchQuiet(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	old := progressEvery
	progressEvery = 0
	t.Cleanup(func() { progressEvery = old })
	watching(t, time.Hour)

	w := d.startWatch(int(syscall.SIGINT), "watch", "--quiet")
	w.waitFor("idxr: Indexed ", 1)
	r := w.stop()
	wantStatus(t, r, 130)
	if strings.Contains(r.stderr, "idxr: watching") || strings.Contains(r.stderr, "read 1 of") {
		t.Fatalf("--quiet wrote the start line or progress:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "scan.pdf") || !strings.Contains(r.stderr, "Stopped watching") {
		t.Fatalf("--quiet hid a result:\n%s", r.stderr)
	}

	// Without it, progress is written.
	w = d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed ", 1)
	r = w.stop()
	if !strings.Contains(r.stderr, "idxr: read ") {
		t.Fatalf("no progress:\n%s", r.stderr)
	}
}

func TestWatchFailedRunContinues(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, time.Hour)
	var runs atomic.Int32
	d.beforeIndex = func(_ *idxsession.Session, ix *index.Indexer) {
		if runs.Add(1) == 2 {
			ix.Settings = settings.Settings{} // invalid: the run fails
		}
	}
	w := d.startWatch(int(syscall.SIGINT), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)
	src.change()
	w.waitFor("idxr: Indexing stopped: ", 1)
	src.change()
	w.waitFor("idxr: Indexed ", 2)
	r := w.stop()
	wantStatus(t, r, 130)
	list := events(t, r.stdout)
	if got := eventNames(list); !reflect.DeepEqual(got, []string{"ready", "run", "run", "run", "stopped"}) {
		t.Fatalf("events %v", got)
	}
	if list[2]["error"] == "" || list[2]["cancelled"] != false || list[3]["error"] != "" {
		t.Fatalf("runs %v\n%v", list[2], list[3])
	}
}

func TestWatchStopDuringARun(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, time.Hour)
	var runs atomic.Int32
	var w *watchRun
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) {
		if runs.Add(1) == 2 {
			// The signal arrives as the run starts; a change queued now
			// must not start another run.
			src.change()
			w.cancel()
		}
	}
	w = d.startWatch(int(syscall.SIGINT), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")
	src.change()
	r := w.wait()
	wantStatus(t, r, 130)
	list := events(t, r.stdout)
	if got := eventNames(list); !reflect.DeepEqual(got, []string{"ready", "run", "run", "stopped"}) {
		t.Fatalf("events %v", got)
	}
	if list[2]["cancelled"] != true || list[2]["error"] == "" {
		t.Fatalf("cancelled run %v", list[2])
	}
	if !strings.Contains(r.stderr, "Indexing was cancelled. The previous index is still in use") {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
	if runs.Load() != 2 {
		t.Fatalf("%d runs", runs.Load())
	}
	// The previous index still answers.
	r = d.run("ask", "--json", "--no-index", "pricing floor")
	if !strings.Contains(r.stdout, `"path":"pricing.md"`) {
		t.Fatalf("%s", r.stdout)
	}
}

func TestWatchStopWhileIdle(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	watching(t, time.Hour)
	var runs atomic.Int32
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) { runs.Add(1) }
	w := d.startWatch(int(syscall.SIGTERM), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)
	// An idle watch holds no lock: another index runs and finishes. Its run
	// is not one of the watch's.
	d.beforeIndex = nil
	done := make(chan result, 1)
	go func() { done <- d.run("index", "--quiet") }()
	select {
	case r := <-done:
		wantStatus(t, r, exitOK)
	case <-time.After(20 * time.Second):
		t.Fatal("index waited for an idle watch")
	}
	r := w.stop()
	wantStatus(t, r, 143)
	if got := eventNames(events(t, r.stdout)); !reflect.DeepEqual(got, []string{"ready", "run", "stopped"}) {
		t.Fatalf("events %v", got)
	}
	if runs.Load() != 1 {
		t.Fatalf("%d runs", runs.Load())
	}
}

func TestWatchWithoutANativeWatcher(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	watching(t, 150*time.Millisecond)
	startWatcher = func(string) (changeSource, error) { return nil, watch.ErrUnsupported }
	w := d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed ", 1)
	if !strings.Contains(w.stderr.String(), "This system does not report file changes to idxr. The folder is scanned for changes every 150ms instead.") {
		t.Fatalf("no warning:\n%s", w.stderr)
	}
	// The periodic scan picks up a change nothing reported.
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")
	w.waitFor("3 files with text", 1)
	wantStatus(t, w.stop(), 130)

	// A watcher that fails to start is a warning too.
	startWatcher = func(string) (changeSource, error) { return nil, errors.New("the system limit is reached") }
	w = d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed ", 1)
	r := w.stop()
	if !strings.Contains(r.stderr, "The system limit is reached. The folder is scanned for changes every 150ms instead.") {
		t.Fatalf("no warning:\n%s", r.stderr)
	}
}

func TestWatchPeriodicRunRescansAndShowsWarnings(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, 100*time.Millisecond)
	src.warnings <- "1 path cannot be watched, such as /x\x1b[31m: denied."
	w := d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed ", 3)
	r := w.stop()
	if src.rescans.Load() < 1 {
		t.Fatal("the watcher was not asked to walk again after a periodic run")
	}
	if !strings.Contains(r.stderr, "idxr: 1 path cannot be watched, such as /x") || strings.Contains(r.stderr, "\x1b") {
		t.Fatalf("the warning is missing or not escaped:\n%q", r.stderr)
	}
}

// The reason for a rebuild is reported by the run that rebuilt, not by every
// later run of the same watch.
func TestWatchReportsARebuildOnce(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	cacheBase, err := index.CacheBase(d.cache)
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(cacheBase, d.notes)
	s, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(index.MetaSchemaVersion, "0"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	src, _ := watching(t, time.Hour)
	w := d.startWatch(int(syscall.SIGINT), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)
	src.change()
	w.waitFor("idxr: Indexed ", 2)
	r := w.stop()
	list := events(t, r.stdout)
	if list[1]["rebuilt"] == "" || list[2]["rebuilt"] != "" {
		t.Fatalf("rebuilt: %q then %q", list[1]["rebuilt"], list[2]["rebuilt"])
	}
	if strings.Count(r.stderr, "The index was rebuilt because") != 1 {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
}

// failingWriter fails every write, like a pipe whose reader has gone.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestWatchStopsWhenTheStreamCannotBeWritten(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	watching(t, time.Hour)
	stderr := &syncBuffer{}
	e := d.env(invocation{}, failingWriter{}, stderr)
	done := make(chan int, 1)
	go func() { done <- runCommand(e, "watch", []string{"--json"}) }()
	select {
	case status := <-done:
		if status != exitFailure || !strings.Contains(stderr.String(), "could not be written: broken pipe") {
			t.Fatalf("status %d\n%s", status, stderr)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("watch went on with nobody reading")
	}
}

// The real watcher of this system, when it has one.
func TestWatchNativeChange(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	oldDebounce := watchDebounce
	watchDebounce = 20 * time.Millisecond
	t.Cleanup(func() { watchDebounce = oldDebounce })
	if w, err := watch.Start(d.notes); err != nil {
		t.Skip("no native watcher:", err)
	} else {
		w.Close()
	}
	w := d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed ", 1)
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")
	w.waitFor("3 files with text", 1)
	d.write(filepath.Join(d.notes, ".hidden"), "x.md", "# Hidden\n")
	time.Sleep(300 * time.Millisecond)
	r := w.stop()
	wantStatus(t, r, 130)
	if n := strings.Count(r.stderr, "idxr: Indexed "); n != 2 {
		t.Fatalf("%d runs:\n%s", n, r.stderr)
	}
	// Nothing was written inside the folder but the test's own files.
	for _, name := range []string{".idxr", "write.lock"} {
		if exists(filepath.Join(d.notes, name)) {
			t.Fatalf("%s was written inside the folder", name)
		}
	}
}
