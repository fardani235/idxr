package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"idxr/internal/index"
	idxsession "idxr/internal/session"
)

// These tests cover the cache command (cache-management 3.x to 5.x): it runs
// with no configuration, lists and sizes the cache, and removes one entry and
// nothing else.

// indexed runs idxr index for the desk's notes and returns the folder and id.
func (d *desk) indexed() (folder, id string) {
	d.t.Helper()
	d.configure(nil)
	wantStatus(d.t, d.run("index", "--quiet"), exitOK)
	root, err := index.ResolveRoot(d.notes)
	if err != nil {
		d.t.Fatal(err)
	}
	return root, index.CacheID(root)
}

// cacheEntries is the caches of a cache document.
func cacheEntries(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	list, ok := doc["caches"].([]any)
	if !ok {
		t.Fatalf("no caches in %v", doc)
	}
	var out []map[string]any
	for _, v := range list {
		out = append(out, v.(map[string]any))
	}
	return out
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestCacheIsACommand(t *testing.T) {
	if command, rest := dispatch([]string{"cache", "list", "--json"}); command != "cache" || !reflect.DeepEqual(rest, []string{"list", "--json"}) {
		t.Fatalf("dispatch: %q %q", command, rest)
	}
	for _, args := range [][]string{{"./cache"}, {"Cache"}, {"notes", "cache"}} {
		if command, _ := dispatch(args); command != "" {
			t.Fatalf("%q is the command %q", args, command)
		}
	}
	d := newDesk(t)
	for _, args := range [][]string{{"cache", "--help"}, {"cache", "-h"}, {"cache", "list", "--help"}, {"cache", "remove", "x", "--help"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		for _, want := range []string{"idxr cache list", "idxr cache size", "idxr cache remove FOLDER|ID", "-json", "Exit status",
			"held", "(unknown)", "idle", "delete the whole cache directory", "needs no configuration"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%q: the help lacks %q", args, want)
			}
		}
		if strings.Contains(r.stderr, "-workspace") || strings.Contains(r.stderr, "-folder ") || r.stdout != "" {
			t.Errorf("%q: %q %q", args, r.stdout, r.stderr)
		}
	}
	main, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"idxr cache list|size|remove", "./cache", "idxr cache --help"} {
		if !strings.Contains(string(main), want) {
			t.Errorf("the main help lacks %q", want)
		}
	}
}

// The cache needs no configuration and writes none.
func TestCacheWithoutConfiguration(t *testing.T) {
	d := newDesk(t)
	_, id := d.indexed()
	if err := os.RemoveAll(filepath.Dir(d.cfgPath)); err != nil {
		t.Fatal(err)
	}
	d.environ["IDXR_FOLDER"] = "/somewhere/else"
	d.environ["IDXR_WORKSPACE"] = "nope"
	before := tree(t, d.base)
	for _, args := range [][]string{{"cache", "list"}, {"cache", "list", "--json"}, {"cache", "size"}, {"cache", "size", "--json"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stdout, id) && !strings.Contains(args[1], "size") {
			t.Errorf("%q: %q", args, r.stdout)
		}
		if r.stderr != "" {
			t.Errorf("%q: %q", args, r.stderr)
		}
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("listing changed the disk:\n%s\n---\n%s", before, after)
	}
	if _, err := os.Stat(d.cfgPath); !os.IsNotExist(err) {
		t.Fatal("a configuration was written")
	}
}

func TestCacheListAndSize(t *testing.T) {
	d := newDesk(t)
	folder, id := d.indexed()
	damaged := strings.Repeat("d", 32)
	if err := os.MkdirAll(filepath.Join(d.cache, damaged), 0o700); err != nil {
		t.Fatal(err)
	}
	d.write(filepath.Join(d.cache, damaged), "index.sqlite", "not\x1b[31m a database")

	r := d.run("cache", "list")
	wantStatus(t, r, exitOK)
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], id+"  ") || !strings.HasSuffix(lines[0], "  -     "+folder) ||
		!strings.HasPrefix(lines[1], damaged+"  ") || !strings.HasSuffix(lines[1], "(unknown)") {
		t.Fatalf("list:\n%s", r.stdout)
	}

	r = d.run("cache", "list", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if got := keys(doc); !reflect.DeepEqual(got, []string{"action", "caches", "command", "error", "ok", "version"}) {
		t.Fatalf("keys %v", got)
	}
	if doc["command"] != "cache" || doc["action"] != "list" || doc["ok"] != true || doc["error"] != "" || doc["version"] != float64(1) {
		t.Fatalf("%v", doc)
	}
	entries := cacheEntries(t, doc)
	if len(entries) != 2 {
		t.Fatalf("%v", entries)
	}
	var total float64
	for _, e := range entries {
		if got := keys(e); !reflect.DeepEqual(got, []string{"folder", "held", "id", "last_change", "size"}) {
			t.Fatalf("entry keys %v", got)
		}
		total += e["size"].(float64)
	}
	if e := entries[0]; e["id"] != id || e["folder"] != folder || e["held"] != false || e["size"].(float64) <= 0 || e["last_change"] == "" {
		t.Fatalf("%v", e)
	}
	if e := entries[1]; e["id"] != damaged || e["folder"] != "" {
		t.Fatalf("%v", e)
	}

	r = d.run("cache", "size", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["action"] != "size" || doc["total"] != total || doc["count"] != float64(2) || len(cacheEntries(t, doc)) != 2 {
		t.Fatalf("%v", doc)
	}
	r = d.run("cache", "size")
	wantStatus(t, r, exitOK)
	if !strings.HasSuffix(r.stdout, " in 2 entries\n") || !strings.Contains(r.stdout, "(") {
		t.Fatalf("%q", r.stdout)
	}
}

// A missing cache is empty for list and size, and remove names the cause.
func TestCacheMissing(t *testing.T) {
	d := newDesk(t)
	for _, sub := range []string{"list", "size"} {
		r := d.run("cache", sub, "--json")
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if len(cacheEntries(t, doc)) != 0 || doc["ok"] != true {
			t.Fatalf("%v", doc)
		}
	}
	if r := d.run("cache", "list"); r.status != exitOK || r.stdout != "" {
		t.Fatalf("%+v", r)
	}
	r := d.run("cache", "remove", strings.Repeat("0", 32))
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "does not exist") {
		t.Fatalf("%q", r.stderr)
	}
	if _, err := os.Stat(d.cache); !os.IsNotExist(err) {
		t.Fatal("the cache was created")
	}
}

func TestCacheRemoveByFolder(t *testing.T) {
	d := newDesk(t)
	folder, id := d.indexed()
	other := strings.Repeat("e", 32)
	if err := os.MkdirAll(filepath.Join(d.cache, other), 0o700); err != nil {
		t.Fatal(err)
	}
	notes := tree(t, d.notes)
	config, _ := os.ReadFile(d.cfgPath)

	r := d.run("cache", "remove", d.notes)
	wantStatus(t, r, exitOK)
	if want := "Removed " + id + ", "; !strings.HasPrefix(r.stdout, want) || !strings.Contains(r.stdout, folder) || r.stderr != "" {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(d.cache, id)); !os.IsNotExist(err) {
		t.Fatal("still there")
	}
	if _, err := os.Stat(filepath.Join(d.cache, other)); err != nil {
		t.Fatal("the other entry was removed")
	}
	if tree(t, d.notes) != notes {
		t.Fatal("the notes changed")
	}
	if after, _ := os.ReadFile(d.cfgPath); !bytes.Equal(after, config) {
		t.Fatal("the configuration changed")
	}
	// Removed: there is no entry the second time.
	r = d.run("cache", "remove", d.notes, "--json")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["ok"] != false || doc["removed"] != "" || !strings.Contains(doc["error"].(string), "no index in the cache") {
		t.Fatalf("%v", doc)
	}
}

func TestCacheRemoveByIDAndDocument(t *testing.T) {
	d := newDesk(t)
	folder, id := d.indexed()
	r := d.run("cache", "remove", "--json", id)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if got := keys(doc); !reflect.DeepEqual(got, []string{"action", "caches", "command", "error", "ok", "removed", "version"}) {
		t.Fatalf("keys %v", got)
	}
	entries := cacheEntries(t, doc)
	if doc["removed"] != id || doc["ok"] != true || doc["action"] != "remove" || len(entries) != 1 || entries[0]["folder"] != folder {
		t.Fatalf("%v", doc)
	}
	if r.stderr != "" {
		t.Fatalf("%q", r.stderr)
	}
}

// The folder is gone; its index is removed by the path the list shows.
func TestCacheRemoveFolderThatIsGone(t *testing.T) {
	d := newDesk(t)
	folder, id := d.indexed()
	if err := os.RemoveAll(d.notes); err != nil {
		t.Fatal(err)
	}
	r := d.run("cache", "list", "--json")
	doc, _ := document(t, r.stdout)
	if entries := cacheEntries(t, doc); len(entries) != 1 || entries[0]["folder"] != folder {
		t.Fatalf("%v", doc)
	}
	r = d.run("cache", "remove", folder)
	wantStatus(t, r, exitOK)
	if _, err := os.Stat(filepath.Join(d.cache, id)); !os.IsNotExist(err) {
		t.Fatal("still there")
	}
}

// A damaged entry and an empty one are removed by id; an id with no entry,
// a 32-hex file, and a link are refused.
func TestCacheRemoveRefusals(t *testing.T) {
	d := newDesk(t)
	_, id := d.indexed()
	damaged := strings.Repeat("d", 32)
	d.write(filepath.Join(d.cache, damaged), "index.sqlite", "garbage")
	file := strings.Repeat("f", 32)
	d.write(d.cache, file, "x")
	link := strings.Repeat("c", 32)
	if err := os.Symlink(filepath.Join(d.cache, id), filepath.Join(d.cache, link)); err != nil {
		t.Fatal(err)
	}
	before := tree(t, d.base)
	for _, c := range []struct{ arg, want string }{
		{strings.Repeat("0", 32), "no index in the cache"},
		{file, "not a directory"},
		{link, "not a directory"},
		{filepath.Join(d.base, "never-indexed"), "no index in the cache"},
		{"\x1b[2Jodd", "no index in the cache"},
	} {
		r := d.run("cache", "remove", c.arg)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, c.want) || r.stdout != "" || strings.Contains(r.stderr, "\x1b") {
			t.Errorf("%q: %q", c.arg, r.stderr)
		}
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a refusal changed the disk:\n%s\n---\n%s", before, after)
	}
	r := d.run("cache", "remove", damaged)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "an unknown folder") {
		t.Fatalf("%q", r.stdout)
	}
	// The link was not followed: the entry it pointed at is still there.
	if _, err := os.Stat(filepath.Join(d.cache, id, "index.sqlite")); err != nil {
		t.Fatal(err)
	}
}

// An existing folder wins over an id: a folder named like an id is a folder.
func TestCacheRemoveExistingFolderWinsOverID(t *testing.T) {
	d := newDesk(t)
	_, id := d.indexed()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(d.cache); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(cwd) })
	// Run from the cache directory, the id names the entry's own directory,
	// which exists as a folder, so it is taken as a folder with no index.
	r := d.run("cache", "remove", id)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "taken as a folder") {
		t.Fatalf("%q", r.stderr)
	}
	if _, err := os.Stat(filepath.Join(d.cache, id)); err != nil {
		t.Fatal("removed")
	}
}

// A recorded folder that differs from the one given is refused.
func TestCacheRemoveRecordedFolderDiffers(t *testing.T) {
	d := newDesk(t)
	_, id := d.indexed()
	// Put the index under the id of another folder, as a cache copied from
	// another machine could.
	elsewhere := filepath.Join(d.base, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	otherID := index.CacheID(elsewhere)
	if err := os.Rename(filepath.Join(d.cache, id), filepath.Join(d.cache, otherID)); err != nil {
		t.Fatal(err)
	}
	r := d.run("cache", "remove", elsewhere)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "records the folder") {
		t.Fatalf("%q", r.stderr)
	}
	if _, err := os.Stat(filepath.Join(d.cache, otherID)); err != nil {
		t.Fatal("removed")
	}
	// By its id, no folder is compared.
	wantStatus(t, d.run("cache", "remove", otherID), exitOK)
}

// A read-only cache is listed, and nothing is removed from it.
func TestCacheReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not restrict this user")
	}
	d := newDesk(t)
	_, id := d.indexed()
	if err := os.Chmod(d.cache, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(d.cache, 0o700) })
	before := tree(t, d.cache)
	wantStatus(t, d.run("cache", "list"), exitOK)
	r := d.run("cache", "remove", id, "--json")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["ok"] != false || doc["removed"] != "" || !strings.Contains(doc["error"].(string), "Nothing was removed") {
		t.Fatalf("%v", doc)
	}
	if after := tree(t, d.cache); after != before {
		t.Fatalf("the cache changed:\n%s\n---\n%s", before, after)
	}
}

// Usage errors read and remove nothing; with --json they are a document.
func TestCacheUsageErrors(t *testing.T) {
	d := newDesk(t)
	_, id := d.indexed()
	before := tree(t, d.base)
	for _, args := range [][]string{
		{"cache"},
		{"cache", "bogus"},
		{"cache", "list", "extra"},
		{"cache", "size", "extra"},
		{"cache", "remove"},
		{"cache", "remove", id, id},
		{"cache", "remove", ""},
		{"cache", "remove", "  "},
		{"cache", "list", "--folder", d.notes},
		{"cache", "list", "--workspace", "x"},
		{"cache", "remove", id, "--quiet"},
		{"cache", "list", "--json=maybe"},
	} {
		r := d.run(args...)
		if r.status != exitUsage || r.stdout != "" || !strings.Contains(r.stderr, "Run idxr cache --help for usage.") {
			t.Errorf("%q: %+v", args, r)
		}
		jr := d.run(append(args, "--json")...)
		if args[len(args)-1] == "--json=maybe" {
			continue
		}
		wantStatus(t, jr, exitUsage)
		doc, _ := document(t, jr.stdout)
		if doc["ok"] != false || doc["error"] == "" || doc["command"] != "cache" {
			t.Errorf("%q: %v", args, doc)
		}
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed the disk:\n%s\n---\n%s", before, after)
	}
}

// A list while an index run writes shows the entry held, and a removal then
// is refused and leaves the run's index alone.
func TestCacheWhileAWriterRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	d := newDesk(t)
	folder, id := d.indexed()
	d.write(d.notes, "more.md", "# More\n\nAnother note so the run has work.\n")

	var listed, removed result
	var once sync.Once
	d.beforeIndex = func(_ *idxsession.Session, ix *index.Indexer) {
		next := ix.OnProgress
		// Progress is reported from inside the run, under the write lock.
		ix.OnProgress = func(p index.Progress) {
			once.Do(func() {
				listed = d.run("cache", "list", "--json")
				removed = d.run("cache", "remove", d.notes)
			})
			if next != nil {
				next(p)
			}
		}
	}
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	if listed.stdout == "" {
		t.Fatal("the run reported no progress; the test proves nothing")
	}
	wantStatus(t, listed, exitOK)
	doc, _ := document(t, listed.stdout)
	entries := cacheEntries(t, doc)
	if len(entries) != 1 || entries[0]["id"] != id || entries[0]["held"] != true {
		t.Fatalf("%v", doc)
	}
	// The folder is read, or unknown while the write is under way.
	if f := entries[0]["folder"]; f != folder && f != "" {
		t.Fatalf("folder %v", f)
	}
	wantStatus(t, removed, exitFailure)
	if !strings.Contains(removed.stderr, "A run holds the index") {
		t.Fatalf("%q", removed.stderr)
	}
	if _, err := os.Stat(filepath.Join(d.cache, id, "index.sqlite")); err != nil {
		t.Fatal(err)
	}
}

// The known limit: a session that has the index open and holds no lock is
// not seen, and the entry is removed. The run that had it open then fails
// and says so; it does not write anywhere else.
func TestCacheRemoveUnderAnOpenIdleSession(t *testing.T) {
	d := newDesk(t)
	_, id := d.indexed()
	d.write(d.notes, "more.md", "# More\n\nAnother note so the run has work.\n")
	var removed result
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) {
		// The index is open here, and no lock is held yet.
		removed = d.run("cache", "remove", id)
	}
	notes := tree(t, d.notes)
	r := d.run("index", "--quiet")
	wantStatus(t, removed, exitOK)
	// Its write lock cannot be made in the removed directory.
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "Indexing stopped") {
		t.Fatalf("%q", r.stderr)
	}
	if _, err := os.Stat(filepath.Join(d.cache, id)); !os.IsNotExist(err) {
		t.Fatal("the entry came back")
	}
	if tree(t, d.notes) != notes {
		t.Fatal("the notes changed")
	}
}

// The built binary runs cache with no configuration and no config directory.
func TestCacheProcessWithoutConfiguration(t *testing.T) {
	m := newMachine(t, func(dir string) {
		os.WriteFile(filepath.Join(dir, "a.md"), []byte("# A\n\nSome text to index here.\n"), 0o644)
	}, nil)
	run := func(args ...string) (string, string, int) {
		cmd := exec.Command(m.bin, args...)
		cmd.Env, cmd.Dir = m.env, m.base
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return stdout.String(), stderr.String(), code
	}
	if _, stderr, code := run("index", "--quiet"); code != 0 {
		t.Fatalf("index: %d %s", code, stderr)
	}
	if err := os.RemoveAll(filepath.Join(m.base, "config")); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := run("cache", "list")
	if code != 0 || !strings.Contains(stdout, m.notes) || stderr != "" {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}
	stdout, stderr, code = run("cache", "remove", "home/notes")
	if code != 0 || !strings.HasPrefix(stdout, "Removed ") {
		t.Fatalf("%d %q %q", code, stdout, stderr)
	}
	if stdout, _, _ := run("cache", "size"); stdout != "0 B (0 bytes) in 0 entries\n" {
		t.Fatalf("%q", stdout)
	}
	if _, err := os.Stat(filepath.Join(m.base, "config")); !os.IsNotExist(err) {
		t.Fatal("a configuration directory was made")
	}
}
