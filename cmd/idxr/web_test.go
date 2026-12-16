package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/web"
)

// webSite is a site on this machine for the web command to fetch.
type webSite struct {
	srv   *httptest.Server
	mu    sync.Mutex
	pages map[string]string
	hits  []string
}

func newWebSite(t *testing.T) *webSite {
	s := &webSite{pages: map[string]string{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits = append(s.hits, r.URL.Path)
		page, ok := s.pages[r.URL.Path]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *webSite) page(path, title, article string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pages[path] = "<html><head><title>" + title + "</title></head><body><nav><a href=\"/menu\">Menu</a></nav><article>" +
		article + "</article></body></html>"
}

func (s *webSite) remove(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pages, path)
}

func (s *webSite) url(path string) string { return s.srv.URL + path }

func (s *webSite) requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.hits)
}

// newWebDesk is a desk whose web command reaches only this machine and
// does not wait between requests.
func newWebDesk(t *testing.T) *desk {
	d := newDesk(t)
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("the tests do not connect to %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	d.webTransport = transport
	d.webWait = func(time.Duration) {}
	return d
}

func (d *desk) webFolder() string { return filepath.Join(d.notes, web.Folder) }

func (d *desk) webFiles() []string {
	entries, _ := os.ReadDir(d.webFolder())
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

var (
	webSharedKeys = []string{"version", "command", "action", "ok", "folder", "problems", "error"}
	webSyncKeys   = append([]string{"fetched", "unchanged", "written", "removed", "considered", "dropped", "dry_run"}, webSharedKeys...)
	webStatusKeys = append([]string{"seeds", "pages", "last_sync", "last_error"}, webSharedKeys...)
	webChangeKeys = append([]string{"seeds", "pages"}, webSharedKeys...)
)

func webDoc(t *testing.T, stdout string, keys []string) map[string]any {
	t.Helper()
	doc, got := document(t, stdout)
	want := append([]string{}, keys...)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v\nwant %v", got, want)
	}
	if doc["version"] != 1.0 || doc["command"] != "web" {
		t.Fatalf("%v", doc)
	}
	if _, ok := doc["problems"].([]any); !ok {
		t.Fatalf("problems is not a list: %v", doc["problems"])
	}
	return doc
}

// --- 6.1 the commands ---

func TestWebDispatchAndHelp(t *testing.T) {
	if c, rest := dispatch([]string{"web", "sync", "--json"}); c != "web" || !reflect.DeepEqual(rest, []string{"sync", "--json"}) {
		t.Fatalf("%q %v", c, rest)
	}
	// A folder with that name is written ./web.
	for _, args := range [][]string{{"./web"}, {"Web"}, {"notes", "web"}, {"--setup", "web"}} {
		if c, _ := dispatch(args); c != "" {
			t.Fatalf("%q is the command %q", args, c)
		}
	}
	d := newWebDesk(t)
	d.configure(nil)
	before := tree(t, d.base)
	for _, args := range [][]string{{"web", "--help"}, {"web", "-h"}, {"web", "help"}, {"web", "sync", "--help"}, {"web", "add", "-h"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if r.stdout != "" {
			t.Fatalf("%q wrote help to standard output", args)
		}
		for _, want := range []string{"idxr web add <url>", "idxr web remove <url>", "idxr web sync", "idxr web status", "--workspace", "--dry-run", "--json",
			".idxr-web.db", "must be added\nagain", "robots.txt", "public addresses", "IDXR_FOLDER", "Exit status:"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%q: the help lacks %q", args, want)
			}
		}
	}
	if after := tree(t, d.base); after != before {
		t.Fatal("help changed the disk")
	}
}

func TestWebUsageErrors(t *testing.T) {
	d := newWebDesk(t)
	d.configure(nil)
	before := tree(t, d.base)
	for _, args := range [][]string{
		{"web"}, {"web", "fetch"}, {"web", "sync", "--bogus"},
		// A folder for one run is not a workspace.
		{"web", "sync", "--folder", d.notes}, {"web", "status", "--folder", "x"}, {"web", "add", "--folder", d.notes, "https://example.com/"},
		// A positional argument.
		{"web", "sync", "extra"}, {"web", "status", "extra"}, {"web", "sync", d.notes},
		{"web", "add"}, {"web", "remove"}, {"web", "add", "https://example.com/a", "https://example.com/b"},
		{"web", "status", "--dry-run"}, {"web", "add", "--dry-run", "https://example.com/"},
		{"web", "sync", "--workspace", ""}, {"web", "sync", "--workspace", "  "},
		// A URL that is not http or https.
		{"web", "add", "ftp://example.com/file"}, {"web", "add", "example.com"}, {"web", "add", "javascript:alert(1)"},
		{"web", "add", "file:///etc/passwd"}, {"web", "add", ""}, {"web", "add", "https://user:pass@example.com/"},
		{"web", "add", "https://exa mple.com/"}, {"web", "add", "https://example.com/\x1b[2J"},
	} {
		r := d.run(args...)
		if r.status != exitUsage {
			t.Errorf("%q: status %d\n%s", args, r.status, r.stderr)
		}
		if r.stdout != "" {
			t.Errorf("%q: wrote %q to standard output", args, r.stdout)
		}
		if !strings.Contains(r.stderr, "Run idxr web --help for usage.") {
			t.Errorf("%q: the message does not point at the help: %s", args, r.stderr)
		}
		if strings.Contains(r.stderr, "\x1b") {
			t.Errorf("%q: an escape reached the terminal: %q", args, r.stderr)
		}
	}
	// Nothing ran: no Web folder, no state, nothing recorded.
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed the disk:\n%s\n---\n%s", before, after)
	}
	// With --json a usage error is one document, wherever --json stands.
	for _, args := range [][]string{{"web", "--json", "fetch"}, {"web", "sync", "--bogus", "--json"}, {"web", "add", "ftp://x/", "--json"},
		{"web", "--json"}, {"web", "sync", "--json", "extra"}} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		doc, _ := document(t, r.stdout)
		if doc["error"] == "" || doc["command"] != "web" || doc["ok"] != false {
			t.Errorf("%q: %v", args, doc)
		}
	}
	// A real run refuses a URL of this machine before anything is recorded.
	d.webTransport = nil
	for _, u := range []string{"http://localhost:8080/", "http://127.0.0.1/", "http://169.254.169.254/latest/", "http://[::1]/", "http://192.168.1.1/"} {
		r := d.run("web", "add", u)
		if r.status != exitUsage || !strings.Contains(r.stderr, "not public") {
			t.Errorf("%s: status %d: %s", u, r.status, r.stderr)
		}
	}
	if exists(d.webFolder()) {
		t.Fatal("a refused URL made the Web folder")
	}
}

func TestWebAddSyncStatusRemove(t *testing.T) {
	s := newWebSite(t)
	s.page("/guide", "The Guide", `<h1>Guide</h1><p>Read <a href="/part">the part</a>.</p>`)
	s.page("/part", "A Part", `<p>The part mentions quokkas.</p>`)
	d := newWebDesk(t)
	d.configure(nil)
	folder := d.webFolder()

	// Status before anything: zero counts, nothing made.
	before := tree(t, d.base)
	r := d.run("web", "status")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "urls        0\n") || !strings.Contains(r.stdout, "pages       0\n") ||
		!strings.Contains(r.stdout, "never; run idxr web sync") || !strings.Contains(r.stdout, folder) || r.stderr != "" {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}
	r = d.run("web", "status", "--json")
	wantStatus(t, r, exitOK)
	doc := webDoc(t, r.stdout, webStatusKeys)
	if doc["action"] != "status" || doc["ok"] != true || doc["folder"] != folder || doc["pages"] != 0.0 || doc["last_sync"] != "" ||
		doc["last_error"] != "" || doc["error"] != "" || len(doc["seeds"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	// A sync and a dry run with no Web folder make nothing either.
	for _, args := range [][]string{{"web", "sync"}, {"web", "sync", "--dry-run"}, {"web", "sync", "--json"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stderr, "There is no Web folder") || !strings.Contains(r.stderr, "add them again with idxr web add") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("status or a sync of nothing changed the disk:\n%s\n---\n%s", before, after)
	}

	// Add.
	r = d.run("web", "add", s.url("/guide")+"#top")
	wantStatus(t, r, exitOK)
	if r.stdout != "Added "+s.url("/guide")+". 1 URL is in "+folder+". Run idxr web sync to fetch it.\n" || r.stderr != "" {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}
	if s.requests() != 0 {
		t.Fatal("add fetched")
	}
	if len(d.webFiles()) != 0 || !exists(filepath.Join(folder, web.StateFile)) {
		t.Fatal("add wrote a page, or no state")
	}
	// A duplicate is a note, not an error.
	r = d.run("web", "add", "--json", s.url("/guide"))
	wantStatus(t, r, exitOK)
	doc = webDoc(t, r.stdout, webChangeKeys)
	if doc["action"] != "add" || doc["ok"] != true || len(doc["seeds"].([]any)) != 1 || doc["pages"] != 0.0 {
		t.Fatalf("%v", doc)
	}
	r = d.run("web", "add", s.url("/guide"))
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "is already added; nothing changed.") {
		t.Fatalf("%q", r.stdout)
	}

	// A dry run reports and writes nothing.
	os.Remove(filepath.Join(folder, ".idxr-web.lock"))
	before = tree(t, d.base)
	r = d.run("web", "sync", "--dry-run")
	wantStatus(t, r, exitOK)
	if r.stdout != "Dry run for "+folder+": 2 pages would be added, 0 updated, and 0 removed; 2 fetched, 0 unchanged; 2 pages considered, 0 dropped by a cap. Nothing was written.\n" {
		t.Fatalf("%q", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: checking "+folder) {
		t.Fatalf("%q", r.stderr)
	}
	r = d.run("web", "sync", "--dry-run", "--json")
	doc = webDoc(t, r.stdout, webSyncKeys)
	if doc["dry_run"] != true || doc["written"] != 2.0 || doc["fetched"] != 2.0 {
		t.Fatalf("%v", doc)
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a dry run changed the disk:\n%s\n---\n%s", before, after)
	}

	// Sync: the summary on standard output, progress on standard error.
	r = d.run("web", "sync")
	wantStatus(t, r, exitOK)
	if r.stdout != "Synced 1 URL into "+folder+": 2 fetched, 0 unchanged, 2 written, 0 removed; 2 pages considered, 0 dropped by a cap.\n" {
		t.Fatalf("%q", r.stdout)
	}
	for _, want := range []string{"idxr: syncing " + folder, "idxr: fetching 1: " + s.url("/guide"), "idxr: fetching 2: " + s.url("/part")} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("standard error lacks %q:\n%s", want, r.stderr)
		}
	}
	files := d.webFiles()
	if len(files) != 2 || !strings.HasPrefix(files[0], "a-part-") || !strings.HasPrefix(files[1], "the-guide-") {
		t.Fatalf("%v", files)
	}
	text, _ := os.ReadFile(filepath.Join(folder, files[1]))
	if string(text) != "# The Guide\n\nSource: "+s.url("/guide")+"\n\n# Guide\n\nRead [the part]("+s.url("/part")+").\n" {
		t.Fatalf("%q", text)
	}

	// In JSON mode standard output is the document and nothing else.
	r = d.run("web", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = webDoc(t, r.stdout, webSyncKeys)
	for k, want := range map[string]any{"action": "sync", "ok": true, "folder": folder, "fetched": 2.0, "unchanged": 2.0, "written": 0.0,
		"removed": 0.0, "considered": 2.0, "dropped": 0.0, "dry_run": false, "error": ""} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if !strings.Contains(r.stderr, "fetching 1") {
		t.Fatal("progress is not on standard error")
	}

	// Status after the sync.
	r = d.run("web", "status", "--json")
	doc = webDoc(t, r.stdout, webStatusKeys)
	seeds := doc["seeds"].([]any)
	seed := seeds[0].(map[string]any)
	if doc["pages"] != 2.0 || doc["last_sync"] == "" || doc["last_error"] != "" || len(seeds) != 1 ||
		seed["url"] != s.url("/guide") || seed["page"] != s.url("/guide") || seed["error"] != "" || seed["last_fetch"] == "" || len(seed) != 4 {
		t.Fatalf("%v", doc)
	}
	if _, err := time.Parse(time.RFC3339, doc["last_sync"].(string)); err != nil {
		t.Fatal(err)
	}
	r = d.run("web", "status")
	if !strings.Contains(r.stdout, "urls        1\n") || !strings.Contains(r.stdout, "pages       2\n") || !strings.Contains(r.stdout, "  "+s.url("/guide")+"\n") ||
		strings.Contains(r.stdout, "never") || strings.Contains(r.stdout, "last error") {
		t.Fatalf("%q", r.stdout)
	}

	// A page fails: the problem is on standard error, in the document, and
	// in the status; the exit status is 0.
	s.remove("/part")
	r = d.run("web", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = webDoc(t, r.stdout, webSyncKeys)
	problems := doc["problems"].([]any)
	if len(problems) != 1 || !strings.Contains(problems[0].(string), s.url("/part")+": the site answered 404") || doc["removed"] != 1.0 || doc["ok"] != true {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stderr, "idxr: "+s.url("/part")+": the site answered 404") {
		t.Fatalf("%q", r.stderr)
	}
	r = d.run("web", "status", "--json")
	if doc = webDoc(t, r.stdout, webStatusKeys); !strings.Contains(doc["last_error"].(string), "404") {
		t.Fatalf("%v", doc)
	}
	if r = d.run("web", "status"); !strings.Contains(r.stdout, "last error  "+s.url("/part")) {
		t.Fatalf("%q", r.stdout)
	}

	// Remove: a URL that is not on the list is status 1 and names it.
	for _, missing := range []string{s.url("/other"), "not-a-url", "ftp://example.com/x"} {
		r = d.run("web", "remove", missing)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, missing+" is not an added URL") || !strings.Contains(r.stderr, "idxr web status") || r.stdout != "" {
			t.Fatalf("%q: %q", missing, r.stderr)
		}
	}
	r = d.run("web", "remove", "--json", s.url("/other"))
	wantStatus(t, r, exitFailure)
	if doc = webDoc(t, r.stdout, webChangeKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), s.url("/other")) || len(doc["seeds"].([]any)) != 1 {
		t.Fatalf("%v", doc)
	}
	r = d.run("web", "remove", s.url("/guide"))
	wantStatus(t, r, exitOK)
	if r.stdout != "Removed "+s.url("/guide")+". 0 URLs are in "+folder+".\n" || !strings.Contains(r.stderr, "removed by the next idxr web sync") {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}
	if len(d.webFiles()) != 1 {
		t.Fatal("remove touched a page file")
	}
	r = d.run("web", "sync")
	wantStatus(t, r, exitOK)
	if len(d.webFiles()) != 0 || !strings.Contains(r.stdout, "1 removed") {
		t.Fatalf("%q %v", r.stdout, d.webFiles())
	}
}

func TestWebFailures(t *testing.T) {
	// No configuration.
	d := newWebDesk(t)
	for _, args := range [][]string{{"web", "status"}, {"web", "sync"}, {"web", "add", "https://example.com/"}, {"web", "remove", "https://example.com/"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "There is no configuration yet") || !strings.Contains(r.stderr, "idxr --setup") || r.stdout != "" {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	r := d.run("web", "status", "--json")
	wantStatus(t, r, exitFailure)
	if doc := webDoc(t, r.stdout, webStatusKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "idxr --setup") || doc["folder"] != "" {
		t.Fatalf("%v", doc)
	}
	if exists(d.webFolder()) {
		t.Fatal("a run with no configuration made the Web folder")
	}

	// No workspace.
	d.configure(func(c *config.Config) { c.Workspaces, c.Active, c.Folder = nil, "", "" })
	for _, args := range [][]string{{"web", "status"}, {"web", "sync"}, {"web", "add", "https://example.com/"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The configuration holds no workspace") || !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	// IDXR_FOLDER does not make one: a folder for one run is not a workspace.
	d.environ["IDXR_FOLDER"] = d.notes
	r = d.run("web", "add", "https://example.com/")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "holds no workspace") || exists(d.webFolder()) {
		t.Fatalf("%s", r.stderr)
	}
	delete(d.environ, "IDXR_FOLDER")

	// An unknown workspace.
	d.configure(nil)
	for _, in := range []func() result{
		func() result { return d.run("web", "status", "--workspace", "nosuch") },
		func() result { return d.run("web", "add", "--workspace", "nosuch", "https://example.com/") },
		func() result {
			d.environ["IDXR_WORKSPACE"] = "nosuch"
			defer delete(d.environ, "IDXR_WORKSPACE")
			return d.run("web", "sync")
		},
	} {
		r := in()
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, `no workspace named "nosuch"`) || !strings.Contains(r.stderr, "idxr workspace list") {
			t.Fatalf("%s", r.stderr)
		}
	}

	// A folder that is gone, and one that holds idxr's own directory.
	d.configure(func(c *config.Config) { setFolder(c, filepath.Join(d.base, "missing")) })
	r = d.run("web", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "does not exist") {
		t.Fatalf("%s", r.stderr)
	}
	d.configure(func(c *config.Config) { setFolder(c, d.base) })
	r = d.run("web", "add", "https://example.com/")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "contains idxr's own directory") || exists(filepath.Join(d.base, web.Folder)) {
		t.Fatalf("%s", r.stderr)
	}

	// A state of a newer build is refused, named, and not changed.
	d.configure(nil)
	wantStatus(t, d.run("web", "add", "https://example.com/"), exitOK)
	statePath := filepath.Join(d.webFolder(), web.StateFile)
	setStateVersion(t, statePath, "7")
	saved, _ := os.ReadFile(statePath)
	for _, args := range [][]string{{"web", "sync"}, {"web", "status"}, {"web", "add", "https://example.com/b"}, {"web", "remove", "https://example.com/"}, {"web", "sync", "--dry-run"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "has version 7") || !strings.Contains(r.stderr, web.StateFile) || !strings.Contains(r.stderr, "newer idxr") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	if now, _ := os.ReadFile(statePath); string(now) != string(saved) {
		t.Fatal("a newer state was changed")
	}

	// A damaged state: status says so and changes nothing; the next sync
	// moves it aside and says the URLs must be added again.
	if err := os.WriteFile(statePath, []byte("this file is not a database, it is a line of text instead"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, d.notes)
	r = d.run("web", "status")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "web state is damaged") || !strings.Contains(r.stderr, "must then be added again") || tree(t, d.notes) != before {
		t.Fatalf("%s", r.stderr)
	}
	r = d.run("web", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc := webDoc(t, r.stdout, webSyncKeys)
	problems := fmt.Sprint(doc["problems"])
	if !strings.Contains(problems, "moved to .idxr-web.db.damaged-") || !strings.Contains(problems, "add them again with idxr web add") {
		t.Fatalf("%v", doc)
	}
	if r = d.run("web", "status", "--json"); len(webDoc(t, r.stdout, webStatusKeys)["seeds"].([]any)) != 0 {
		t.Fatal("the new state has seeds")
	}
}

func setStateVersion(t *testing.T, path, version string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE meta SET value = ? WHERE key = 'version'`, version); err != nil {
		t.Fatal(err)
	}
}

// A state file that is gone is reported by the next add, in the text form and
// in the JSON problem list: the new state hides the loss from every later run.
func TestWebAddReportsALostState(t *testing.T) {
	d := newWebDesk(t)
	d.configure(nil)
	r := d.run("web", "add", "https://example.com/a")
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("a first add reported %q", r.stderr)
	}
	statePath := filepath.Join(d.webFolder(), web.StateFile)

	// The state is gone and the folder remains: the next add says so.
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	r = d.run("web", "add", "https://example.com/b")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "Any URLs added before are gone") || !strings.Contains(r.stderr, "add them again with idxr web add") {
		t.Fatalf("%q", r.stderr)
	}
	if !strings.HasPrefix(r.stdout, "Added https://example.com/b. 1 URL is in ") {
		t.Fatalf("%q", r.stdout)
	}

	// The same report is a problem in the JSON document.
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	r = d.run("web", "add", "--json", "https://example.com/c")
	wantStatus(t, r, exitOK)
	doc := webDoc(t, r.stdout, webChangeKeys)
	if problems := fmt.Sprint(doc["problems"]); !strings.Contains(problems, "Any URLs added before are gone") {
		t.Fatalf("%v", doc)
	}
	if len(doc["seeds"].([]any)) != 1 || doc["seeds"].([]any)[0].(map[string]any)["url"] != "https://example.com/c" {
		t.Fatalf("%v", doc)
	}
}

func TestWebSecondWriterIsRefused(t *testing.T) {
	d := newWebDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("web", "add", "https://example.com/"), exitOK)
	unlock := holdWebLock(t, filepath.Join(d.webFolder(), ".idxr-web.lock"))
	if unlock == nil {
		t.Skip("no advisory lock on this system")
	}
	for _, args := range [][]string{{"web", "add", "https://example.com/b"}, {"web", "remove", "https://example.com/"}, {"web", "sync"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "Another web command is writing this folder") || r.stdout != "" {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	r := d.run("web", "sync", "--json")
	wantStatus(t, r, exitFailure)
	if doc := webDoc(t, r.stdout, webSyncKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "Another web command is writing") {
		t.Fatalf("%v", doc)
	}
	// Status takes no lock.
	wantStatus(t, d.run("web", "status"), exitOK)
	unlock()
	wantStatus(t, d.run("web", "add", "https://example.com/b"), exitOK)
}

// web sends no note to a model, so a remote model that nobody confirmed does
// not stop it, and it opens no index and no model.
func TestWebRunsWithAnUnconfirmedRemoteModel(t *testing.T) {
	s := newWebSite(t)
	s.page("/a", "A", "<p>a</p>")
	d := newWebDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	d.environ[llm.KeyEnvVar] = "sk-test"
	d.configure(remoteChat(srv))
	// The other commands refuse this configuration.
	if r := d.run("index"); r.status != exitFailure || !strings.Contains(r.stderr, "has not been confirmed here") {
		t.Fatalf("index: %d %s", r.status, r.stderr)
	}
	cacheBefore := tree(t, d.cache)
	savedConfig, _ := os.ReadFile(d.cfgPath)
	for _, args := range [][]string{{"web", "add", s.url("/a")}, {"web", "sync", "--dry-run"}, {"web", "sync"}, {"web", "status"}, {"web", "remove", s.url("/a")}, {"web", "sync"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.Contains(r.stderr, "has not been confirmed") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	// No index was created or changed, no model was asked, and the
	// configuration is as it was.
	if after := tree(t, d.cache); after != cacheBefore || exists(d.cache) {
		t.Fatalf("the cache changed:\n%s", after)
	}
	if exists(filepath.Join(d.base, "state")) {
		t.Fatal("the state directory was made")
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests went to the model", n)
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(savedConfig) {
		t.Fatal("the configuration file changed")
	}
	if strings.Contains(strings.Join(func() []string { s.mu.Lock(); defer s.mu.Unlock(); return s.hits }(), " "), "sk-test") {
		t.Fatal("the key went to the site")
	}
}

func TestWebUsesTheSelectedWorkspace(t *testing.T) {
	s := newWebSite(t)
	s.page("/a", "A", "<p>a</p>")
	d := newWebDesk(t)
	second := filepath.Join(d.base, "home", "second")
	other := filepath.Join(d.base, "home", "other")
	for _, dir := range []string{second, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "second", Folder: second})
	})
	// IDXR_FOLDER is ignored: the pages go to the workspace's folder.
	d.environ["IDXR_FOLDER"] = other
	wantStatus(t, d.run("web", "add", "--workspace", "second", s.url("/a")), exitOK)
	d.environ["IDXR_WORKSPACE"] = "second"
	r := d.run("web", "sync")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, filepath.Join(second, "Web")) {
		t.Fatalf("%q", r.stdout)
	}
	entries, _ := os.ReadDir(filepath.Join(second, "Web"))
	if len(entries) < 2 {
		t.Fatalf("the selected workspace holds %v", entries)
	}
	if exists(filepath.Join(other, "Web")) || exists(d.webFolder()) {
		t.Fatal("the pages went to another folder")
	}
	// The flag wins over the variable; the active workspace has no list.
	r = d.run("web", "status", "--workspace", config.DefaultWorkspace)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "urls        0") {
		t.Fatalf("%q", r.stdout)
	}
	// The selection is not saved.
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.Active != config.DefaultWorkspace {
		t.Fatalf("active %q", cfg.Active)
	}
}

func TestWebInterrupted(t *testing.T) {
	s := newWebSite(t)
	s.page("/a", "A", "<p>a</p>")
	d := newWebDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("web", "add", s.url("/a")), exitOK)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for signal, status := range map[int]int{2: 130, 15: 143} {
		r := d.runWith(invocation{ctx: ctx, signal: signal}, "web", "sync", "--json")
		wantStatus(t, r, status)
		doc := webDoc(t, r.stdout, webSyncKeys)
		if doc["ok"] != false || !strings.Contains(doc["error"].(string), "interrupted") {
			t.Fatalf("%v", doc)
		}
	}
}

// Text from a site cannot drive the terminal of whoever runs the command.
func TestWebOutputIsSafeForATerminal(t *testing.T) {
	s := newWebSite(t)
	evil := "\x1b]0;owned\x07\x1b[2J\u202e"
	s.mu.Lock()
	s.pages["/a"] = "<html><head><title>T" + evil + "</title></head><body><article><p>text" + evil + "</p><a href=\"/b" + "\x1b[31m" + "\">x</a></article></body></html>"
	s.mu.Unlock()
	d := newWebDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("web", "add", s.url("/a")), exitOK)
	// A redirect whose target carries an escape, reported as a problem.
	s.srv.Config.Handler = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/r" {
				w.Header().Set("Location", "ftp://x/\x1b[2J")
				w.WriteHeader(http.StatusFound)
				return
			}
			if r.URL.Path == "/type" {
				w.Header().Set("Content-Type", "application/x-evil\x1b[2J; a=b")
				return
			}
			next.ServeHTTP(w, r)
		})
	}(s.srv.Config.Handler)
	wantStatus(t, d.run("web", "add", s.url("/r")), exitOK)
	wantStatus(t, d.run("web", "add", s.url("/type")), exitOK)
	for _, args := range [][]string{{"web", "sync"}, {"web", "sync", "--json"}, {"web", "status"}, {"web", "status", "--json"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		for name, out := range map[string]string{"stdout": r.stdout, "stderr": r.stderr} {
			for _, bad := range []string{"\x1b", "\x07", "\u202e"} {
				if strings.Contains(out, bad) {
					t.Errorf("%q: %s holds %q: %q", args, name, bad, out)
				}
			}
		}
	}
	// The file holds none of it either.
	for _, f := range d.webFiles() {
		data, _ := os.ReadFile(filepath.Join(d.webFolder(), f))
		for _, bad := range []string{"\x1b", "\x07", "\u202e"} {
			if strings.Contains(string(data), bad) {
				t.Errorf("%s holds %q", f, bad)
			}
		}
	}
}

// --- 6.2 indexing the workspace ---

func TestIndexReadsThePagesAndSkipsTheState(t *testing.T) {
	s := newWebSite(t)
	s.page("/guide", "The Guide", `<p>Quokkas live on Rottnest Island. See <a href="/part">the part</a>.</p>`)
	s.page("/part", "A Part", `<p>Wombats dig long burrows with their strong claws, and sleep in them through the day.</p>`)
	d := newWebDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"On Rottnest Island ", "[1].\n"} }
	d.configure(localChat(srv))
	os.Remove(filepath.Join(d.notes, "scan.pdf"))
	wantStatus(t, d.run("web", "add", s.url("/guide")), exitOK)
	wantStatus(t, d.run("web", "sync"), exitOK)
	// A journal and a damaged copy, as an interrupted or repaired run
	// leaves them, and a temporary file.
	for _, name := range []string{".idxr-web.db-journal", ".idxr-web.db.damaged-20261210T090000Z", ".tmp-0123456789abcdef"} {
		if err := os.WriteFile(filepath.Join(d.webFolder(), name), []byte("# Hidden\n\nnot a note\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hidden, _ := os.ReadDir(d.webFolder())
	if len(hidden) != 7 { // two pages, the state, the lock, and the three above
		t.Fatalf("Web holds %v", hidden)
	}
	webBefore := tree(t, d.webFolder())

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	// The two notes of the desk and the two pages; nothing hidden.
	if doc["total"] != 4.0 || doc["files"] != 4.0 || doc["indexed"] != 4.0 || len(doc["problems"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	_, file := index.Location(d.cache, d.notes)
	store, err := index.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	files, err := store.Files()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
		if strings.Contains(p, ".idxr-web") || strings.Contains(p, ".tmp-") || strings.Contains(filepath.Base(p), ".idxr") || strings.HasPrefix(filepath.Base(p), ".") {
			t.Errorf("the index holds %s", p)
		}
	}
	sort.Strings(paths)
	if len(paths) != 4 || !strings.HasPrefix(paths[0], "Web/a-part-") || !strings.HasPrefix(paths[1], "Web/the-guide-") {
		t.Fatalf("indexed %v", paths)
	}
	// Indexing writes nothing in Web.
	if after := tree(t, d.webFolder()); after != webBefore {
		t.Fatalf("indexing changed Web:\n%s\n---\n%s", webBefore, after)
	}
	// A question finds the page.
	r = d.run("ask", "where do quokkas live")
	if r.status != exitOK {
		t.Fatalf("ask: %d %s", r.status, r.stderr)
	}
	if !strings.HasPrefix(r.stdout, "On Rottnest Island [1].\n\n[1] Web/the-guide-") {
		t.Fatalf("the answer does not cite the page: %s", r.stdout)
	}
}

// The web section of the README is held to the program: the documents it
// shows have the keys the program writes, and it says what the help says.
func TestReadmeWebSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Web pages\n")
	if !found {
		t.Fatal("the README has no web section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	shown := map[string]bool{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, `{"version"`) {
			continue
		}
		doc, keys := document(t, line+"\n")
		action, _ := doc["action"].(string)
		want := map[string][]string{"sync": webSyncKeys, "status": webStatusKeys, "add": webChangeKeys}[action]
		if want == nil {
			t.Fatalf("the README shows a document of the action %q", action)
		}
		sorted := append([]string{}, want...)
		sort.Strings(sorted)
		if !reflect.DeepEqual(keys, sorted) {
			t.Errorf("%s: README %v\nprogram %v", action, keys, sorted)
		}
		if seeds, ok := doc["seeds"].([]any); ok && len(seeds) > 0 {
			if got := mapKeys(seeds[0]); got != mapKeys(map[string]any{"url": "", "page": "", "last_fetch": "", "error": ""}) {
				t.Errorf("%s: seed keys %s", action, got)
			}
		}
		shown[action] = true
	}
	if len(shown) != 3 {
		t.Fatalf("the README shows the documents of %v", shown)
	}
	for _, want := range []string{
		"idxr web add", "idxr web sync", "idxr web status", "web remove <url>", "--dry-run", "--workspace NAME", "IDXR_FOLDER",
		".idxr-web.db", "must be added again", "one level deep", "the same host", "robots.txt", "Crawl-delay", "one second",
		"Public addresses only", "No JavaScript runs", "5 MiB", "30 seconds", "200,000 nodes", "50 links", "200 pages",
		"Source: https://example.com/guide", "`cafe-…`", "`page-…`", "404 or 410", "writes no file, no record, no\nfolder, and no lock",
		"`idxr web\n--help`",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the web section lacks %q", want)
		}
	}
	// The promises that idxr writes nothing inside the folder name the
	// exception where they are made.
	if strings.Contains(string(readme), "idxr never writes inside the folder it indexes") ||
		strings.Contains(string(readme), "because idxr writes nothing\n  there") ||
		strings.Contains(string(readme), "The commands write nothing inside the\nfolder") {
		t.Error("the README still promises that nothing is written inside the folder")
	}
	for _, want := range []string{"The `Web` folder, the `Google Docs`\nfolder, the `Drive PDFs` folder, and the `Database` folder are the four\nplaces idxr writes inside a folder it indexes", "`idxr web sync` connects to the sites of the URLs you added"} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("the README lacks %q", want)
		}
	}
}
