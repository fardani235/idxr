package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// versioned serves a page with an ETag and answers 304 to a request that
// carries it.
func (s *site) versioned(path, etag, html string) {
	s.handle(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", etag)
		fmt.Fprint(w, html)
	})
}

func link(path, text string) string { return `<a href="` + path + `">` + text + `</a>` }

// start is a seed page that links to the given paths.
func start(paths ...string) string {
	var b strings.Builder
	b.WriteString("<h1>Start</h1><p>The start page.</p><ul>")
	for _, p := range paths {
		b.WriteString("<li>" + link(p, "to "+p) + "</li>")
	}
	b.WriteString("</ul>")
	return doc("Start", b.String())
}

func (b *bench) exec(stmt string, args ...any) {
	b.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(b.web(), StateFile)+"?_pragma=foreign_keys(1)")
	if err != nil {
		b.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(stmt, args...); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) pageOf(u string) (pageRow, bool) {
	b.t.Helper()
	st, err := openStateReadOnly(b.web())
	if err != nil {
		b.t.Fatal(err)
	}
	defer st.Close()
	pages, err := st.pages(ctx)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, p := range pages {
		if p.URL == u {
			return p, true
		}
	}
	return pageRow{}, false
}

// --- 5.1 the sync ---

func TestSyncASeedAndItsLinks(t *testing.T) {
	s := newSite(t)
	other := newSite(t)
	other.page("/x", doc("Other", "<p>other host</p>"))
	s.page("/start", doc("Start", "<h1>Start</h1><p>Text.</p><p>"+link("/a", "a")+" "+link("/b#part", "b")+" "+link("c", "c")+" "+
		link(other.url("/x"), "other")+" "+link("/a", "a again")+"</p>"))
	s.page("/a", doc("Page A", "<p>Page a links to "+link("/deep", "deep")+".</p>"))
	s.page("/b", doc("Page B", "<p>Page b.</p>"))
	s.page("/c", doc("Page C", "<p>Page c.</p>"))
	s.page("/deep", doc("Deep", "<p>deep</p>"))
	s.page("/menu", doc("Menu", "<p>menu</p>"))
	b := newBench(t)
	outsideBefore := tree(t, filepath.Dir(b.root))
	_ = outsideBefore
	if err := os.WriteFile(filepath.Join(b.root, "note.md"), []byte("# Note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noteBefore, _ := os.Stat(filepath.Join(b.root, "note.md"))
	b.add(s.url("/start"))
	var progress []string
	b.opts.Progress = func(p Progress) {
		progress = append(progress, fmt.Sprint(p.Done, " ", strings.TrimPrefix(p.URL, s.srv.URL)))
	}
	res := b.sync()

	// The seed, then its three same-host links in document order; not the
	// other host, not the link of a linked page, not the menu.
	if got := strings.Join(s.asked(), " "); got != "/start /a /b /c" {
		t.Fatalf("asked for %s", got)
	}
	if strings.Join(progress, ", ") != "1 /start, 2 /a, 3 /b, 4 /c" {
		t.Fatalf("progress %v", progress)
	}
	if len(other.asked())+other.count("/robots.txt") != 0 {
		t.Fatal("the other host was asked")
	}
	if res.Fetched != 4 || res.Written != 4 || res.Added != 4 || res.Updated != 0 || res.Unchanged != 0 || res.Removed != 0 ||
		res.Considered != 4 || res.Dropped != 0 || res.Seeds != 1 || res.Pages != 4 || len(res.Problems) != 0 || res.Nothing {
		t.Fatalf("%+v", res)
	}
	files := wantFiles(t, b, 4)
	for i, prefix := range []string{"page-a-", "page-b-", "page-c-", "start-"} {
		if !strings.HasPrefix(files[i], prefix) || !generatedName.MatchString(files[i]) {
			t.Fatalf("files %v", files)
		}
	}
	text := b.read(files[3])
	if !strings.HasPrefix(text, "# Start\n\nSource: "+s.url("/start")+"\n\n# Start\n\nText.\n\n[a]("+s.url("/a")+") [b]("+s.url("/b#part")+")") {
		t.Fatalf("%q", text)
	}
	if strings.Contains(text, "Menu") || strings.Contains(text, "Legal") {
		t.Fatal("the file holds the menu or the footer")
	}
	if runtime.GOOS != "windows" {
		for _, f := range files {
			if info, _ := os.Stat(filepath.Join(b.web(), f)); info.Mode().Perm() != 0o600 {
				t.Fatalf("%s has mode %v", f, info.Mode())
			}
		}
	}
	// One request at a time, with the wait between two to the host.
	if s.peak.Load() != 1 {
		t.Fatalf("%d requests at once", s.peak.Load())
	}
	if len(b.waits) != 4 {
		t.Fatalf("waits %v", b.waits)
	}
	// The only new entries in the workspace are Web and what it holds: the
	// pages and the hidden files.
	top, _ := os.ReadDir(b.root)
	if len(top) != 2 || top[0].Name() != "Web" || top[1].Name() != "note.md" {
		t.Fatalf("the workspace holds %v", top)
	}
	if now, _ := os.Stat(filepath.Join(b.root, "note.md")); !now.ModTime().Equal(noteBefore.ModTime()) {
		t.Fatal("a note outside Web was touched")
	}
	entries, _ := os.ReadDir(b.web())
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") && !generatedName.MatchString(e.Name()) {
			t.Fatalf("Web holds %s", e.Name())
		}
		if strings.HasPrefix(e.Name(), ".") && e.Name() != StateFile && e.Name() != lockName {
			t.Fatalf("Web holds the hidden file %s", e.Name())
		}
	}

	// A second run with nothing changed writes nothing: the files keep
	// their modification times.
	before := tree(t, b.web())
	stateBefore, _ := os.Stat(filepath.Join(b.web(), StateFile))
	_ = stateBefore
	res = b.sync()
	if res.Fetched != 4 || res.Unchanged != 4 || res.Written != 0 || res.Removed != 0 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	for _, f := range files {
		if !strings.Contains(before, f) {
			t.Fatal(f)
		}
	}
	after := tree(t, b.web())
	for _, line := range strings.Split(before, "\n") {
		if !strings.Contains(line, ".idxr-web") && line != "." && !strings.HasPrefix(line, ". ") && !strings.Contains(after, line) {
			t.Fatalf("a page file changed: %s", line)
		}
	}
	st, err := ReadStatus(ctx, b.opts)
	if err != nil || len(st.Seeds) != 1 || st.Seeds[0].Page != s.url("/start") || st.Seeds[0].Error != "" || st.Pages != 4 ||
		st.LastSync.IsZero() || st.LastError != "" || st.Seeds[0].Attempted.IsZero() {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestSyncUnchangedWith304(t *testing.T) {
	s := newSite(t)
	s.versioned("/start", `"s1"`, start("/a"))
	s.versioned("/a", `"a1"`, doc("A", "<p>a</p>"))
	b := newBench(t)
	b.add(s.url("/start"))
	b.sync()
	before := tree(t, b.web())
	s.reset()
	res := b.sync()
	// The seed answered 304: its links are kept and still fetched.
	if got := strings.Join(s.asked(), " "); got != "/start /a" {
		t.Fatalf("asked for %s", got)
	}
	if res.Fetched != 2 || res.Unchanged != 2 || res.Written != 0 || res.Removed != 0 || res.Considered != 2 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	links, _ := b.state().links(ctx)
	if len(links) != 1 || links[0].FinalURL != s.url("/a") {
		t.Fatalf("%+v", links)
	}
	if strings.Count(tree(t, b.web()), ".md ") != 2 || !sameFiles(before, tree(t, b.web())) {
		t.Fatal("a 304 rewrote a file")
	}
	// The page changes: the conditional request gets the new text.
	s.versioned("/a", `"a2"`, doc("A", "<p>a changed</p>"))
	res = b.sync()
	if res.Updated != 1 || res.Unchanged != 1 {
		t.Fatalf("%+v", res)
	}
	p, _ := b.pageOf(s.url("/a"))
	if p.ETag != `"a2"` || !strings.Contains(b.read(p.File), "a changed") {
		t.Fatalf("%+v", p)
	}
}

// sameFiles compares the page files of two trees.
func sameFiles(a, b string) bool {
	pick := func(tree string) string {
		var out []string
		for _, line := range strings.Split(tree, "\n") {
			if strings.Contains(line, ".md ") {
				out = append(out, line)
			}
		}
		return strings.Join(out, "\n")
	}
	return pick(a) == pick(b)
}

// A file that was edited or deleted is written again, even when the site
// would answer 304.
func TestSyncWritesAnEditedOrDeletedFileAgain(t *testing.T) {
	s := newSite(t)
	s.versioned("/a", `"a1"`, doc("A", "<p>the text</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	b.sync()
	name := wantFiles(t, b, 1)[0]
	want := b.read(name)

	if err := os.WriteFile(filepath.Join(b.web(), name), []byte(want+"\nmy own line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := b.sync()
	if res.Updated != 1 || res.Unchanged != 0 || b.read(name) != want {
		t.Fatalf("an edited file: %+v %q", res, b.read(name))
	}
	// The same size and text, but touched: the time differs.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(b.web(), name), later, later); err != nil {
		t.Fatal(err)
	}
	if res := b.sync(); res.Updated != 1 {
		t.Fatalf("a touched file: %+v", res)
	}
	if err := os.Remove(filepath.Join(b.web(), name)); err != nil {
		t.Fatal(err)
	}
	res = b.sync()
	if res.Updated != 1 || b.read(name) != want {
		t.Fatalf("a deleted file: %+v", res)
	}
	if res := b.sync(); res.Unchanged != 1 || res.Written != 0 {
		t.Fatalf("after the repair: %+v", res)
	}
}

func TestSyncFailedLinkIsTriedAgain(t *testing.T) {
	s := newSite(t)
	s.page("/start", start("/a", "/b"))
	s.status("/a", 503)
	s.page("/b", doc("B", "<p>b</p>"))
	b := newBench(t)
	b.add(s.url("/start"))
	res := b.sync()
	if res.Written != 2 || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], s.url("/a")+": the site answered 503") {
		t.Fatalf("%+v", res)
	}
	// The link row is there before its page is.
	links, _ := b.state().links(ctx)
	if len(links) != 2 || links[0].URL != s.url("/a") || links[0].FinalURL != "" || links[0].Status != 503 || links[0].Error == "" ||
		links[1].FinalURL != s.url("/b") {
		t.Fatalf("%+v", links)
	}
	if st, _ := ReadStatus(ctx, b.opts); !strings.Contains(st.LastError, "503") || st.LastSync.IsZero() {
		t.Fatalf("%+v", st)
	}
	s.page("/a", doc("A", "<p>a</p>"))
	res = b.sync()
	if res.Added != 1 || res.Unchanged != 2 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	wantFiles(t, b, 3)
	if st, _ := ReadStatus(ctx, b.opts); st.LastError != "" {
		t.Fatalf("the last error stayed: %q", st.LastError)
	}
}

func TestSyncTwoSeedsOnOneFinalURL(t *testing.T) {
	s := newSite(t)
	s.redirect("/old", "/final")
	s.redirect("/older", "/old")
	s.page("/final", doc("Final", "<p>final</p>"))
	b := newBench(t)
	b.add(s.url("/old"), s.url("/older"), s.url("/final"))
	res := b.sync()
	if res.Pages != 1 || res.Written != 1 || res.Seeds != 3 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	name := wantFiles(t, b, 1)[0]
	if !strings.Contains(b.read(name), "Source: "+s.url("/final")+"\n") || name != fileName("Final", s.url("/final")) {
		t.Fatalf("%s: %q", name, b.read(name))
	}
	seeds, _ := b.state().seeds(ctx)
	for _, seed := range seeds {
		if seed.Page != s.url("/final") {
			t.Fatalf("%+v", seeds)
		}
	}
	// Removing one seed keeps the page for the others.
	if _, err := Remove(ctx, b.opts, s.url("/old")); err != nil {
		t.Fatal(err)
	}
	if res := b.sync(); res.Removed != 0 || res.Pages != 1 {
		t.Fatalf("%+v", res)
	}
}

func TestSyncChangedTextAndTitle(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("First Title", "<p>one</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	b.sync()
	first := wantFiles(t, b, 1)[0]

	s.page("/a", doc("First Title", "<p>two</p>"))
	res := b.sync()
	if res.Updated != 1 || res.Added != 0 || wantFiles(t, b, 1)[0] != first || !strings.Contains(b.read(first), "two") {
		t.Fatalf("%+v", res)
	}
	// A new title renames the file and removes the old one.
	s.page("/a", doc("Second Title", "<p>two</p>"))
	res = b.sync()
	second := wantFiles(t, b, 1)[0]
	if res.Updated != 1 || second == first || !strings.HasPrefix(second, "second-title-") || second[len(second)-11:] != first[len(first)-11:] {
		t.Fatalf("%+v %s %s", res, first, second)
	}
	if !strings.HasPrefix(b.read(second), "# Second Title\n\nSource: ") {
		t.Fatalf("%q", b.read(second))
	}
	if p, ok := b.pageOf(s.url("/a")); !ok || p.File != second || p.Title != "Second Title" {
		t.Fatalf("%+v", p)
	}
	if res := b.sync(); res.Unchanged != 1 || res.Written != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestSyncGonePage(t *testing.T) {
	for _, code := range []int{404, 410} {
		s := newSite(t)
		s.page("/start", start("/a", "/b"))
		s.page("/a", doc("A", "<p>a</p>"))
		s.page("/b", doc("B", "<p>b</p>"))
		b := newBench(t)
		b.add(s.url("/start"))
		b.sync()
		wantFiles(t, b, 3)

		s.status("/a", code)
		res := b.sync()
		if res.Removed != 1 || res.Pages != 2 || !has(res.Problems, fmt.Sprintf("the site answered %d: the page is gone, and its copy was removed", code)) {
			t.Fatalf("%d: %+v", code, res)
		}
		for _, f := range wantFiles(t, b, 2) {
			if strings.HasPrefix(f, "a-") {
				t.Fatalf("the gone page's file stayed: %s", f)
			}
		}
		if _, ok := b.pageOf(s.url("/a")); ok {
			t.Fatal("the gone page's record stayed")
		}
		// A gone seed: its page goes, and the pages it linked to stay,
		// because its rows are kept.
		s.status("/start", code)
		res = b.sync()
		if res.Removed != 1 || res.Pages != 1 || res.Seeds != 1 {
			t.Fatalf("%d, the seed: %+v", code, res)
		}
		if files := wantFiles(t, b, 1); !strings.HasPrefix(files[0], "b-") {
			t.Fatalf("%v", files)
		}
		st, _ := ReadStatus(ctx, b.opts)
		if st.Seeds[0].Page != "" || !strings.Contains(st.Seeds[0].Error, "gone") {
			t.Fatalf("%+v", st.Seeds[0])
		}
	}
}

func TestSyncTemporaryFailureKeepsTheFiles(t *testing.T) {
	failures := map[string]func(s *site, path string){
		"503": func(s *site, p string) { s.status(p, 503) },
		"500": func(s *site, p string) { s.status(p, 500) },
		"429": func(s *site, p string) { s.status(p, 429) },
		"403": func(s *site, p string) { s.status(p, 403) },
		"401": func(s *site, p string) { s.status(p, 401) },
		"not HTML": func(s *site, p string) {
			s.handle(p, func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "application/pdf") })
		},
		"empty":     func(s *site, p string) { s.page(p, "<html><body><script>app()</script></body></html>") },
		"too large": func(s *site, p string) { s.page(p, doc("Big", "<p>"+strings.Repeat("x", 300_000)+"</p>")) },
		"nodes":     func(s *site, p string) { s.page(p, doc("Many", strings.Repeat("<p>x</p>", 3000))) },
		"redirects": func(s *site, p string) { s.redirect(p, p) },
		"timeout": func(s *site, p string) {
			s.handle(p, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
		},
	}
	for name, fail := range failures {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			s.page("/start", start("/a"))
			s.page("/a", doc("A", "<p>a</p>"))
			b := newBench(t)
			b.opts.maxBody, b.opts.maxNodes, b.opts.timeout = 200_000, 2000, 300*time.Millisecond
			b.add(s.url("/start"))
			b.sync()
			before := tree(t, b.web())

			// The linked page fails: its file is kept and the run goes on.
			fail(s, "/a")
			res := b.sync()
			if res.Removed != 0 || res.Written != 0 || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "; its copy is kept") ||
				!strings.HasPrefix(res.Problems[0], s.url("/a")+": ") {
				t.Fatalf("%+v", res)
			}
			if !sameFiles(before, tree(t, b.web())) {
				t.Fatal("a page file changed")
			}
			p, _ := b.pageOf(s.url("/a"))
			if p.Error == "" {
				t.Fatal("the error was not recorded on the page")
			}

			// The seed fails as well: nothing is removed, and the page only
			// it links to stays.
			fail(s, "/start")
			res = b.sync()
			if res.Removed != 0 || res.Written != 0 || len(res.Problems) != 2 || res.Pages != 2 {
				t.Fatalf("%+v", res)
			}
			if !sameFiles(before, tree(t, b.web())) {
				t.Fatal("a page file changed when the seed failed")
			}
			links, _ := b.state().links(ctx)
			if len(links) != 1 || links[0].FinalURL != s.url("/a") {
				t.Fatalf("the failed seed lost its rows: %+v", links)
			}

			// Both come back.
			s.page("/start", start("/a"))
			s.page("/a", doc("A", "<p>a</p>"))
			res = b.sync()
			if len(res.Problems) != 0 || res.Unchanged != 2 || res.Written != 0 {
				t.Fatalf("%+v", res)
			}
			if p, _ := b.pageOf(s.url("/a")); p.Error != "" {
				t.Fatalf("the error stayed: %q", p.Error)
			}
		})
	}
}

func TestSyncDisallowedPageIsKept(t *testing.T) {
	s := newSite(t)
	s.page("/start", start("/docs/a", "/b"))
	s.page("/docs/a", doc("A", "<p>a</p>"))
	s.page("/b", doc("B", "<p>b</p>"))
	b := newBench(t)
	b.add(s.url("/start"))
	b.sync()
	before := tree(t, b.web())
	s.reset()

	s.robots("User-agent: idxr\nDisallow: /docs/\n")
	res := b.sync()
	if s.count("/docs/a") != 0 {
		t.Fatal("a disallowed page was fetched")
	}
	if res.Removed != 0 || res.Pages != 3 || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "robots.txt disallows it; its copy is kept") {
		t.Fatalf("%+v", res)
	}
	if !sameFiles(before, tree(t, b.web())) {
		t.Fatal("a page file changed")
	}

	// robots.txt refuses the host, then fails: nothing is fetched, every
	// page is kept, and the reason is reported once per page.
	for code, reason := range map[int]string{403: "not permission", 500: "skipped for this run"} {
		s.status("/robots.txt", code)
		s.reset()
		res := b.sync()
		if len(s.asked()) != 0 || s.count("/robots.txt") != 1 {
			t.Fatalf("robots %d: asked for %v", code, s.hits)
		}
		if res.Removed != 0 || res.Pages != 3 || res.Fetched != 0 || len(res.Problems) != 3 || !has(res.Problems, reason) {
			t.Fatalf("robots %d: %+v", code, res)
		}
		if !sameFiles(before, tree(t, b.web())) {
			t.Fatalf("robots %d: a page file changed", code)
		}
	}
}

func TestSyncRemovesAPageNoSeedKeeps(t *testing.T) {
	s := newSite(t)
	s.page("/one", start("/shared", "/only-one"))
	s.page("/two", start("/shared", "/only-two"))
	for _, p := range []string{"/shared", "/only-one", "/only-two"} {
		s.page(p, doc("Page "+p, "<p>"+p+"</p>"))
	}
	b := newBench(t)
	b.add(s.url("/one"), s.url("/two"))
	if res := b.sync(); res.Pages != 5 || res.Considered != 6 || res.Fetched != 5 {
		// The two seeds have one title, Start, and two URLs: two files.
		// The shared page is asked for once.
		t.Fatalf("%+v", res)
	}
	wantFiles(t, b, 5)
	if s.count("/shared") != 1 {
		t.Fatalf("the shared page was asked for %d times", s.count("/shared"))
	}

	// The first seed stops linking to a page: the page goes.
	s.page("/one", start("/shared"))
	res := b.sync()
	if res.Removed != 1 || res.Pages != 4 {
		t.Fatalf("%+v", res)
	}
	if _, ok := b.pageOf(s.url("/only-one")); ok {
		t.Fatal("the page no seed links to stayed")
	}

	// A seed is removed: its page and the linked page only it kept go; the
	// page the other seed links to stays.
	ch, err := Remove(ctx, b.opts, s.url("/two"))
	if err != nil || len(ch.Seeds) != 1 || ch.Pages != 4 || !has(ch.Notes, "next idxr web sync") {
		t.Fatalf("%+v %v", ch, err)
	}
	wantFiles(t, b, 4) // a remove touches no file
	res = b.sync()
	if res.Removed != 2 || res.Pages != 2 || res.Seeds != 1 {
		t.Fatalf("%+v", res)
	}
	for _, u := range []string{s.url("/one"), s.url("/shared")} {
		if _, ok := b.pageOf(u); !ok {
			t.Fatalf("%s was removed", u)
		}
	}
	wantFiles(t, b, 2)

	// The last seed is removed: the next sync removes what is left.
	if _, err := Remove(ctx, b.opts, s.url("/one")); err != nil {
		t.Fatal(err)
	}
	res = b.sync()
	if res.Removed != 2 || res.Pages != 0 || !res.Nothing {
		t.Fatalf("%+v", res)
	}
	wantFiles(t, b, 0)
}

func TestSyncCaps(t *testing.T) {
	s := newSite(t)
	var paths []string
	for i := 0; i < 60; i++ {
		p := fmt.Sprintf("/p%02d", i)
		paths = append(paths, p)
		s.page(p, doc("P"+p, "<p>"+p+"</p>"))
	}
	s.page("/start", start(paths...))
	b := newBench(t)
	b.add(s.url("/start"))
	res := b.sync()
	if res.Considered != 61 || res.Dropped != 10 || res.Fetched != 51 || res.Pages != 51 ||
		!has(res.Problems, "10 links were past the first 50 not followed") {
		t.Fatalf("%+v", res)
	}
	// The first fifty, in document order.
	if s.count("/p49") != 1 || s.count("/p50") != 0 {
		t.Fatal("the cap did not take the first fifty links")
	}
	links, _ := b.state().links(ctx)
	if len(links) != MaxLinksPerSeed {
		t.Fatalf("%d link rows", len(links))
	}

	// Five seeds of fifty links each are 255 pages: the run stops at 200.
	s2 := newSite(t)
	b2 := newBench(t)
	for i := 0; i < 5; i++ {
		var paths []string
		for j := 0; j < 50; j++ {
			p := fmt.Sprintf("/s%d/p%02d", i, j)
			paths = append(paths, p)
			s2.page(p, doc("P"+p, "<p>"+p+"</p>"))
		}
		seed := fmt.Sprintf("/s%d", i)
		s2.page(seed, start(paths...))
		b2.add(s2.url(seed))
	}
	res = b2.sync()
	if got := len(s2.asked()); got != MaxPagesPerRun {
		t.Fatalf("%d pages asked for", got)
	}
	if res.Fetched != 200 || res.Considered != 255 || res.Dropped != 55 || res.Pages != 200 ||
		!has(res.Problems, "The run reached 200 pages; 55 pages were not fetched.") {
		t.Fatalf("%+v", res)
	}
	// Every seed was fetched before any link.
	for i, got := range s2.asked()[:5] {
		if got != fmt.Sprintf("/s%d", i) {
			t.Fatalf("the seeds were not first: %v", s2.asked()[:6])
		}
	}
	if s2.peak.Load() != 1 {
		t.Fatalf("%d requests at once", s2.peak.Load())
	}
}

func TestSyncAPageFailsAndTheRunGoesOn(t *testing.T) {
	s := newSite(t)
	s.handle("/pdf", func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "application/pdf") })
	s.page("/good", doc("Good", "<p>good</p>"))
	b := newBench(t)
	b.add(s.url("/pdf"), s.url("/missing"), "https://unreachable.invalid/x", s.url("/good"))
	res := b.sync()
	if res.Written != 1 || res.Pages != 1 || len(res.Problems) != 3 {
		t.Fatalf("%+v", res)
	}
	for _, want := range []string{"not an HTML page (application/pdf)", "the site answered 404: the page is gone", "unreachable.invalid/x: "} {
		if !has(res.Problems, want) {
			t.Errorf("no problem says %q: %v", want, res.Problems)
		}
	}
	st, _ := ReadStatus(ctx, b.opts)
	if !strings.HasPrefix(st.LastError, "3 pages had a problem; the first: ") || st.Seeds[0].Error == "" || st.Seeds[3].Error != "" {
		t.Fatalf("%+v", st)
	}
}

func TestSyncInterrupted(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("A", "<p>a</p>"))
	s.handle("/slow", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	b := newBench(t)
	b.add(s.url("/a"), s.url("/slow"))
	cctx, cancel := contextWithCancel()
	go func() {
		for s.count("/slow") == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	res, err := Sync(cctx, b.opts)
	if err == nil || cctx.Err() == nil {
		t.Fatalf("an interrupted sync returned %v", err)
	}
	if res.Written != 1 {
		t.Fatalf("%+v", res)
	}
	st, _ := ReadStatus(ctx, b.opts)
	if st.LastError != "The last sync was interrupted." || !st.LastSync.IsZero() {
		t.Fatalf("%+v", st)
	}
	// The page that was written is recorded, and the next run goes on.
	s.page("/slow", doc("Slow", "<p>slow</p>"))
	res = b.sync()
	if res.Unchanged != 1 || res.Added != 1 {
		t.Fatalf("%+v", res)
	}
}

// --- 4.2 ownership of files ---

func TestSyncLeavesAUserFileAlone(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("A", "<p>a</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	mine := map[string]string{
		"my-note.md":             "# My note\n\nMine.\n",
		"todo-0a1b2c3d.md":       "A name of the generated form, with no header.\n",
		"copy-11111111.md":       "# Copy\n\nSource: " + s.url("/elsewhere") + "\n\nA header whose name does not agree.\n",
		"picture.png":            "png",
		".my-hidden":             "hidden",
		"Start-0a1b2c3d.md":      "upper case",
		"readme.txt":             "text",
		"start-0a1b2c3d.md.orig": "orig",
	}
	for name, text := range mine {
		if err := os.WriteFile(filepath.Join(b.web(), name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(b.web(), "folder-0a1b2c3d.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := map[string]os.FileInfo{}
	for name := range mine {
		before[name], _ = os.Stat(filepath.Join(b.web(), name))
	}
	for i := 0; i < 2; i++ {
		res := b.sync()
		if res.Removed != 0 || res.Adopted != 0 {
			t.Fatalf("%+v", res)
		}
		// Named once, in one line; a hidden file is not named.
		n := 0
		for _, p := range res.Problems {
			if strings.Contains(p, "left alone") {
				n++
				for name := range mine {
					if (strings.Count(p, name) == 1) == strings.HasPrefix(name, ".") && name != "start-0a1b2c3d.md.orig" {
						t.Errorf("%s in %q", name, p)
					}
				}
				if !strings.Contains(p, "8 entries") || !strings.Contains(p, "folder-0a1b2c3d.md") {
					t.Errorf("%q", p)
				}
			}
		}
		if n != 1 {
			t.Fatalf("named %d times: %v", n, res.Problems)
		}
		// It is not the last error: no page failed.
		if st, _ := ReadStatus(ctx, b.opts); st.LastError != "" {
			t.Fatalf("last error %q", st.LastError)
		}
	}
	for name, text := range mine {
		now, err := os.Stat(filepath.Join(b.web(), name))
		if err != nil || !now.ModTime().Equal(before[name].ModTime()) || b.read(name) != text {
			t.Errorf("%s was touched", name)
		}
	}
	// Removing the seed removes its page and nothing of the user's.
	if _, err := Remove(ctx, b.opts, s.url("/a")); err != nil {
		t.Fatal(err)
	}
	if res := b.sync(); res.Removed != 1 {
		t.Fatalf("%+v", res)
	}
	if got := len(b.files()); got != len(mine) { // the hidden one is not listed, the folder is
		t.Fatalf("%d entries left: %v", got, b.files())
	}
}

func TestSyncDoesNotOverwriteATakenName(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("Taken", "<p>the page</p>"))
	s.page("/b", doc("Other", "<p>other</p>"))
	name := fileName("Taken", s.url("/a"))
	for label, text := range map[string]string{
		"no header":          "My own file that happens to have this name.\n",
		"another URL":        "# Taken\n\nSource: " + s.url("/b") + "\n\nA page of another URL.\n",
		"a header, bad name": "# Something Else\n\nSource: " + s.url("/a") + "\n\nThe title does not give this name.\n",
	} {
		t.Run(label, func(t *testing.T) {
			b := newBench(t)
			b.add(s.url("/a"))
			if err := os.WriteFile(filepath.Join(b.web(), name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				res := b.sync()
				if res.Written != 0 || res.Pages != 0 || !has(res.Problems, s.url("/a")+": a file named "+name+" is in Web and this state did not write it, so it was not overwritten") {
					t.Fatalf("%+v", res)
				}
				if b.read(name) != text {
					t.Fatal("the file was overwritten")
				}
			}
			// Out of the way, the page is written.
			if err := os.Rename(filepath.Join(b.web(), name), filepath.Join(b.root, "moved.md")); err != nil {
				t.Fatal(err)
			}
			if res := b.sync(); res.Added != 1 {
				t.Fatalf("%+v", res)
			}
		})
	}
	// A page that takes a new name, by a new title, does not overwrite a
	// file that is there either, and keeps its old file.
	b := newBench(t)
	s.page("/c", doc("Before", "<p>c</p>"))
	b.add(s.url("/c"))
	b.sync()
	old := wantFiles(t, b, 1)[0]
	next := fileName("After", s.url("/c"))
	if err := os.WriteFile(filepath.Join(b.web(), next), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.page("/c", doc("After", "<p>c</p>"))
	res := b.sync()
	if res.Written != 0 || b.read(next) != "mine\n" || !strings.Contains(b.read(old), "# Before") || !has(res.Problems, "its copy is kept") {
		t.Fatalf("%+v", res)
	}
}

func TestSyncAdoptsAfterALostState(t *testing.T) {
	s := newSite(t)
	s.page("/one", start("/a"))
	s.page("/a", doc("A", "<p>a</p>"))
	s.page("/two", doc("Two", "<p>two</p>"))
	b := newBench(t)
	b.add(s.url("/one"), s.url("/two"))
	b.sync()
	files := wantFiles(t, b, 3)
	if err := os.WriteFile(filepath.Join(b.web(), "my-note.md"), []byte("# Mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, b.web())

	// The state is lost. The run makes a new one, adopts the page files
	// whose header and name agree, removes none, and says the list is gone.
	if err := os.Remove(filepath.Join(b.web(), StateFile)); err != nil {
		t.Fatal(err)
	}
	s.reset()
	res := b.sync()
	if !res.Rebuilt || res.Adopted != 3 || res.Removed != 0 || res.Pages != 3 || res.Seeds != 0 || !res.Nothing ||
		!has(res.Notes, "add them again with idxr web add") || !has(res.Problems, "my-note.md") {
		t.Fatalf("%+v", res)
	}
	if len(s.hits) != 0 {
		t.Fatalf("a run with no seed fetched %v", s.hits)
	}
	if !sameFiles(before, tree(t, b.web())) {
		t.Fatal("adopting changed a file")
	}
	// The run after that still removes none: this state never fetched them.
	if res := b.sync(); res.Removed != 0 || res.Pages != 3 || res.Rebuilt {
		t.Fatalf("%+v", res)
	}
	wantFiles(t, b, 4)

	// One URL is added again. Its pages are found as they are and not
	// rewritten; the page of the URL that was not added again stays.
	b.add(s.url("/one"))
	res = b.sync()
	if res.Unchanged != 2 || res.Written != 0 || res.Removed != 0 || res.Pages != 3 || len(res.Problems) != 1 {
		t.Fatalf("%+v", res)
	}
	if !sameFiles(before, tree(t, b.web())) {
		t.Fatal("an adopted page was rewritten")
	}
	// From here those two are pages of this state: removing the seed
	// removes them, and the adopted one that was never fetched stays.
	if _, err := Remove(ctx, b.opts, s.url("/one")); err != nil {
		t.Fatal(err)
	}
	res = b.sync()
	if res.Removed != 2 || res.Pages != 1 {
		t.Fatalf("%+v", res)
	}
	left := wantFiles(t, b, 2)
	if left[0] != "my-note.md" || left[1] != fileName("Two", s.url("/two")) {
		t.Fatalf("%v of %v", left, files)
	}
	// The person deletes it; its record goes with the next run.
	if err := os.Remove(filepath.Join(b.web(), left[1])); err != nil {
		t.Fatal(err)
	}
	if res := b.sync(); res.Pages != 0 || res.Removed != 0 {
		t.Fatalf("%+v", res)
	}
}

// A state edited by hand cannot make a run remove or overwrite a file the
// tool did not write, or reach outside Web.
func TestSyncWithAHostileState(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("A", "<p>a</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	b.sync()
	outside := filepath.Join(b.root, "outside.md")
	note := filepath.Join(b.web(), "my-note.md")
	for _, p := range []string{outside, note} {
		if err := os.WriteFile(p, []byte("keep me\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rows := []struct{ url, file string }{
		{"https://evil.example/1", "../outside.md"},
		{"https://evil.example/2", outside},
		{"https://evil.example/3", "my-note.md"},
		{"https://evil.example/4", ".idxr-web.db"},
		{"https://evil.example/5", "sub/../../outside.md"},
		{"file:///etc/passwd", "passwd-0a1b2c3d.md"},
		{"https://evil.example/7", wantFiles(t, b, 2)[0]}, // the name of a recorded page
	}
	for _, r := range rows {
		b.exec(`INSERT INTO pages (url, file, title, body_hash, etag, last_modified, fetched_ns, size, mtime_ns, status, error)
			VALUES (?, ?, 'x', 'x', '', '', 1, 0, 0, 200, '')`, r.url, r.file)
	}
	// Seeds and links no add would have recorded.
	b.exec(`INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns) VALUES ('file:///etc/passwd', 1, NULL, 0, '', 0)`)
	b.exec(`INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns) VALUES ('javascript:alert(1)', 2, 'https://evil.example/1', 0, '', 0)`)
	b.exec(`INSERT INTO links (seed, url, final_url, status, error) VALUES (?, 'ftp://example.com/x', '', 0, '')`, s.url("/a"))
	b.exec(`UPDATE pages SET etag = ?, last_modified = ? WHERE url = ?`, "x\r\nX-Injected: 1", "y\r\nHost: evil.example", s.url("/a"))

	res := b.sync()
	for _, p := range []string{outside, note} {
		if data, err := os.ReadFile(p); err != nil || string(data) != "keep me\n" {
			t.Fatalf("%s was touched: %q %v", p, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(b.web(), StateFile)); err != nil {
		t.Fatal("the state was removed")
	}
	if res.Removed != 0 || res.Pages != 1 {
		t.Fatalf("%+v", res)
	}
	if n := strings.Count(strings.Join(res.Problems, "\n"), "the record was dropped and no file was touched"); n != 7 {
		t.Fatalf("%d records dropped: %v", n, res.Problems)
	}
	for _, want := range []string{"file:///etc/passwd: the URL must start with http:// or https://", "javascript:alert(1): "} {
		if !has(res.Problems, want) {
			t.Errorf("no problem says %q: %v", want, res.Problems)
		}
	}
	if _, ok := b.pageOf(s.url("/a")); !ok {
		t.Fatal("the real page was dropped")
	}
	pages, _ := b.state().pages(ctx)
	if len(pages) != 1 {
		t.Fatalf("%+v", pages)
	}
}

func TestSyncRefusesALinkedWebFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	b := newBench(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, b.web()); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(ctx, b.opts, "https://example.com/"); err == nil || !strings.Contains(err.Error(), "is not a folder") {
		t.Fatalf("add into a linked Web: %v", err)
	}
	if _, err := Sync(ctx, b.opts); err == nil {
		t.Fatal("sync into a linked Web")
	}
	if _, err := ReadStatus(ctx, b.opts); err == nil {
		t.Fatal("status of a linked Web")
	}
	if _, err := Remove(ctx, b.opts, "https://example.com/"); err == nil || errors.As(err, new(*NotSeedError)) {
		t.Fatalf("remove from a linked Web: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("the link's target was written: %v", entries)
	}
	// A file named Web is refused as well.
	os.Remove(b.web())
	if err := os.WriteFile(b.web(), []byte("a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(ctx, b.opts, "https://example.com/"); err == nil {
		t.Fatal("add with a file named Web")
	}
}

func TestSyncLeavesALinkedPageFileAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	s := newSite(t)
	s.page("/a", doc("A", "<p>a</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	b.sync()
	name := wantFiles(t, b, 1)[0]
	outside := filepath.Join(b.root, "outside.md")
	// The file outside even has the header of the page.
	content := b.read(name)
	if err := os.WriteFile(outside, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// The page file is swapped for a link to a file outside Web. A sync
	// neither writes through it nor replaces it: it is not the file the
	// state wrote.
	os.Remove(filepath.Join(b.web(), name))
	if err := os.Symlink(outside, filepath.Join(b.web(), name)); err != nil {
		t.Fatal(err)
	}
	s.page("/a", doc("A", "<p>a changed</p>"))
	res := b.sync()
	if res.Written != 0 || !has(res.Problems, "so it was left alone") {
		t.Fatalf("%+v", res)
	}
	// The page is gone: the record is dropped and the link stays.
	s.status("/a", 404)
	res = b.sync()
	if res.Removed != 0 || res.Pages != 0 || !has(res.Problems, "its record was dropped") {
		t.Fatalf("%+v", res)
	}
	if data, _ := os.ReadFile(outside); string(data) != content {
		t.Fatal("the file outside Web was touched")
	}
	if info, err := os.Lstat(filepath.Join(b.web(), name)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced or removed")
	}
}

// A record alone does not make a file the tool's to remove or overwrite:
// the file has to carry the header of that page. A note of the person's
// own can have a name of the generated form.
func TestSyncATamperedRecordCannotTakeAUserFile(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("A", "<p>a</p>"))
	s.page("/meeting", doc("Meeting", "<p>the page</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	b.sync()
	notes := map[string]string{
		"meeting-20240115.md": "# Meeting\n\nMy notes of the meeting.\n",
		"budget-deadbeef.md":  "# Budget\n\nSource: https://other.example/budget\n\nA page file of another URL.\n",
	}
	for name, text := range notes {
		if err := os.WriteFile(filepath.Join(b.web(), name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Records that claim them: one no seed keeps, so the removal pass would
	// take it, and one for a URL that is a seed, so a write would replace it.
	b.exec(`INSERT INTO pages VALUES ('https://x.example/', 'meeting-20240115.md', 'Meeting', 'h', '', '', 1, 1, 1, 200, '')`)
	b.exec(`INSERT INTO pages VALUES (?, 'budget-deadbeef.md', 'Budget', 'h', '', '', 1, 1, 1, 200, '')`, s.url("/meeting"))
	b.add(s.url("/meeting"))
	for i := 0; i < 2; i++ {
		res := b.sync()
		if res.Removed != 0 {
			t.Fatalf("%+v", res)
		}
		for name, text := range notes {
			if b.read(name) != text {
				t.Fatalf("%s was changed or removed: %+v", name, res)
			}
		}
		if i == 0 && (!has(res.Problems, "meeting-20240115.md of https://x.example/ is not the page file") || !has(res.Problems, "its record was dropped")) {
			t.Fatalf("%+v", res)
		}
	}
	// The same on a dry run, and for a page that is gone.
	b.exec(`INSERT INTO pages VALUES ('https://y.example/', 'meeting-20240115.md', 'Meeting', 'h', '', '', 1, 1, 1, 200, '')`)
	if res := b.dry(); res.Removed != 0 {
		t.Fatalf("%+v", res)
	}
	for name, text := range notes {
		if b.read(name) != text {
			t.Fatalf("%s was changed or removed", name)
		}
	}
}

// A page cannot choose where its file goes.
func TestSyncHostileTitlesStayInWeb(t *testing.T) {
	s := newSite(t)
	titles := []string{"../../../escape", `..\..\escape`, "/etc/cron.d/job", ".hidden", "CON", "a\x00b", strings.Repeat("../", 200), "-rf", "~/x", "$(id)", "`id`", "x\ny"}
	b := newBench(t)
	for i, title := range titles {
		p := fmt.Sprintf("/t%d", i)
		s.page(p, "<html><head><title>"+strings.ReplaceAll(title, "\x00", "&#0;")+"</title></head><body><article><p>x</p></article></body></html>")
		b.add(s.url(p))
	}
	before, _ := os.ReadDir(filepath.Dir(b.root))
	res := b.sync()
	if res.Written != len(titles) || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	for _, f := range wantFiles(t, b, len(titles)) {
		if !generatedName.MatchString(f) {
			t.Errorf("%q", f)
		}
	}
	top, _ := os.ReadDir(b.root)
	after, _ := os.ReadDir(filepath.Dir(b.root))
	if len(top) != 1 || len(after) != len(before) {
		t.Fatalf("a file was written outside Web: %v %v", top, after)
	}
}

// --- 5.2 the dry run, and status ---

func TestDryRunWritesNothing(t *testing.T) {
	s := newSite(t)
	s.page("/start", start("/a", "/b"))
	s.page("/a", doc("A", "<p>a</p>"))
	s.page("/b", doc("B", "<p>b</p>"))

	// No Web folder: nothing is made.
	b := newBench(t)
	before := tree(t, b.root)
	res := b.dry()
	if !res.Nothing || !has(res.Notes, "There is no Web folder") || tree(t, b.root) != before {
		t.Fatalf("%+v", res)
	}
	if st, err := ReadStatus(ctx, b.opts); err != nil || len(st.Seeds) != 0 || st.Pages != 0 || !st.LastSync.IsZero() || tree(t, b.root) != before {
		t.Fatalf("status made something: %+v %v", st, err)
	}
	if _, err := Remove(ctx, b.opts, s.url("/start")); !errors.As(err, new(*NotSeedError)) || tree(t, b.root) != before {
		t.Fatalf("a remove with no folder: %v", err)
	}
	// A Web folder of the person's own, with no state.
	if err := os.Mkdir(b.web(), 0o755); err != nil {
		t.Fatal(err)
	}
	before = tree(t, b.root)
	if res := b.dry(); !res.Nothing || !has(res.Notes, "holds no state") || tree(t, b.root) != before {
		t.Fatalf("%+v", res)
	}
	if _, err := ReadStatus(ctx, b.opts); err != nil || tree(t, b.root) != before {
		t.Fatal("status made something in a Web folder with no state")
	}
	os.Remove(b.web())

	// An added seed: the dry run fetches and reports, and writes no file,
	// no row, and no lock.
	b.add(s.url("/start"))
	os.Remove(filepath.Join(b.web(), lockName))
	before = tree(t, b.root)
	res = b.dry()
	if res.Fetched != 3 || res.Added != 3 || res.Written != 3 || res.Updated != 0 || res.Removed != 0 || res.Considered != 3 || res.Pages != 3 {
		t.Fatalf("%+v", res)
	}
	if after := tree(t, b.root); after != before {
		t.Fatalf("a dry run changed the disk:\n%s\n---\n%s", before, after)
	}
	if st, _ := ReadStatus(ctx, b.opts); st.Pages != 0 || !st.LastSync.IsZero() || !st.Seeds[0].Attempted.IsZero() {
		t.Fatalf("a dry run wrote a row: %+v", st)
	}

	// After a real sync, a changed page, a gone page, and a dropped link
	// are reported and nothing is touched.
	b.sync()
	s.page("/a", doc("A", "<p>a changed</p>"))
	s.page("/start", start("/a", "/c"))
	s.page("/c", doc("C", "<p>c</p>"))
	os.Remove(filepath.Join(b.web(), lockName))
	before = tree(t, b.root)
	res = b.dry()
	if res.Added != 1 || res.Updated != 2 || res.Removed != 1 || res.Unchanged != 0 || res.Written != 3 {
		t.Fatalf("%+v", res)
	}
	if after := tree(t, b.root); after != before {
		t.Fatalf("a dry run changed the disk:\n%s\n---\n%s", before, after)
	}
	// The real run then does what the dry run said.
	real := b.sync()
	if real.Added != res.Added || real.Updated != res.Updated || real.Removed != res.Removed {
		t.Fatalf("dry %+v\nreal %+v", res, real)
	}

	// A damaged state: the dry run says what a sync would do and moves
	// nothing.
	if err := os.WriteFile(filepath.Join(b.web(), StateFile), []byte("not a database any more, just text in its place here"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(b.web(), lockName))
	before = tree(t, b.root)
	res = b.dry()
	if !res.Nothing || !has(res.Notes, "would move it aside") || tree(t, b.root) != before {
		t.Fatalf("%+v", res)
	}
	if _, err := ReadStatus(ctx, b.opts); !IsDamaged(err) || tree(t, b.root) != before {
		t.Fatalf("status of a damaged state: %v", err)
	}
}

func TestSyncAfterTheFolderIsDeleted(t *testing.T) {
	s := newSite(t)
	s.page("/a", doc("A", "<p>a</p>"))
	b := newBench(t)
	b.add(s.url("/a"))
	b.sync()
	if err := os.RemoveAll(b.web()); err != nil {
		t.Fatal(err)
	}
	s.reset()
	res := b.sync()
	if !res.Nothing || !has(res.Notes, "its added URLs went with it: add them again with idxr web add") || len(s.hits) != 0 {
		t.Fatalf("%+v %v", res, s.hits)
	}
	if _, err := os.Lstat(b.web()); err == nil {
		t.Fatal("the sync made the folder again")
	}
}

func TestAddAndRemove(t *testing.T) {
	b := newBench(t)
	ch, err := Add(ctx, b.opts, "HTTPS://Example.com/a#part")
	if err != nil || ch.URL != "https://example.com/a" || ch.Duplicate || len(ch.Seeds) != 1 {
		t.Fatalf("%+v %v", ch, err)
	}
	// The same URL in another spelling is the same seed.
	ch, err = Add(ctx, b.opts, "https://example.com:443/a")
	if err != nil || !ch.Duplicate || len(ch.Seeds) != 1 {
		t.Fatalf("%+v %v", ch, err)
	}
	for _, bad := range []string{"ftp://example.com/", "example.com", "", "javascript:alert(1)", "https://u:p@example.com/"} {
		if _, err := Add(ctx, b.opts, bad); !errors.As(err, new(*URLError)) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if st, _ := ReadStatus(ctx, b.opts); len(st.Seeds) != 1 {
		t.Fatalf("%+v", st)
	}
	for _, missing := range []string{"https://example.com/other", "not a url", "ftp://example.com/a"} {
		var ns *NotSeedError
		if _, err := Remove(ctx, b.opts, missing); !errors.As(err, &ns) || ns.URL == "" {
			t.Errorf("%q: %v", missing, err)
		}
	}
	ch, err = Remove(ctx, b.opts, "https://EXAMPLE.com/a#x")
	if err != nil || len(ch.Seeds) != 0 || ch.URL != "https://example.com/a" {
		t.Fatalf("%+v %v", ch, err)
	}
	// The list is bounded.
	b.exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns)
		SELECT 'https://example.com/' || i, i, NULL, 0, '', 0 FROM n`, MaxSeeds-1)
	if _, err := Add(ctx, b.opts, "https://example.com/one-more"); err == nil || !strings.Contains(err.Error(), "1000 URLs") {
		t.Fatalf("a full list: %v", err)
	}
	if ch, err := Add(ctx, b.opts, "https://example.com/5"); err != nil || !ch.Duplicate {
		t.Fatalf("a duplicate in a full list: %+v %v", ch, err)
	}
}

// A state file that is gone while its folder remains is reported by `add`,
// before the new state hides the loss: a later sync sees a healthy state and
// cannot report it.
func TestAddReportsALostState(t *testing.T) {
	b := newBench(t)
	b.add("https://example.com/a")
	if err := os.Remove(filepath.Join(b.web(), StateFile)); err != nil {
		t.Fatal(err)
	}
	ch, err := Add(ctx, b.opts, "https://example.com/b")
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Problems) != 1 || !strings.Contains(ch.Problems[0], "Any URLs added before are gone") ||
		!strings.Contains(ch.Problems[0], "add them again with idxr web add") {
		t.Fatalf("problems %v", ch.Problems)
	}
	if len(ch.Seeds) != 1 || ch.Seeds[0].URL != "https://example.com/b" {
		t.Fatalf("seeds %v", ch.Seeds)
	}
}

// A first add makes the folder and the state, and reports no loss: there was
// no folder to hold an earlier state.
func TestAddToANewFolderReportsNoLoss(t *testing.T) {
	b := newBench(t)
	ch, err := Add(ctx, b.opts, "https://example.com/a")
	if err != nil || len(ch.Problems) != 0 {
		t.Fatalf("%+v %v", ch, err)
	}
}

// A URL that is kept as a link becomes a seed, and its page is then kept
// by it.
func TestAddALinkedPageAsASeed(t *testing.T) {
	s := newSite(t)
	s.page("/start", start("/a"))
	s.page("/a", doc("A", "<p>a</p>"))
	b := newBench(t)
	b.add(s.url("/start"))
	b.sync()
	ch, err := Add(ctx, b.opts, s.url("/a"))
	if err != nil || ch.Duplicate || len(ch.Seeds) != 2 || ch.Seeds[1].Page != s.url("/a") {
		t.Fatalf("%+v %v", ch, err)
	}
	if _, err := Remove(ctx, b.opts, s.url("/start")); err != nil {
		t.Fatal(err)
	}
	res := b.sync()
	if res.Removed != 1 || res.Pages != 1 {
		t.Fatalf("%+v", res)
	}
	if _, ok := b.pageOf(s.url("/a")); !ok {
		t.Fatal("the page that became a seed was removed")
	}
}

// A page that redirects to this machine is not followed there: the check is
// on the address the connection is opened to. The test lets the first site
// through and holds every other address to the real rule.
func TestSyncRefusesARedirectToThisMachine(t *testing.T) {
	public := newSite(t)
	internal := newSite(t)
	internal.page("/admin", doc("Admin", "<p>internal secret</p>"))
	public.page("/a", doc("A", "<p>a</p>"))
	b := newBench(t)
	allowed := strings.TrimPrefix(public.srv.URL, "http://")
	dialer := &net.Dialer{Control: func(network, address string, c syscall.RawConn) error {
		if address == allowed {
			return nil
		}
		return guardDial(network, address, c)
	}}
	transport := &http.Transport{DialContext: dialer.DialContext}
	t.Cleanup(transport.CloseIdleConnections)
	b.opts.Transport = transport
	b.add(public.url("/a"))
	b.sync()
	before := tree(t, b.web())

	for _, target := range []string{
		internal.url("/admin"),
		strings.Replace(internal.url("/admin"), "127.0.0.1", "localhost", 1),
		strings.Replace(internal.url("/admin"), "127.0.0.1", "[::ffff:127.0.0.1]", 1),
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://[fd00::1]/",
		"http://0.0.0.0:" + strings.Split(allowed, ":")[1] + "/a",
	} {
		public.redirect("/a", target)
		res := b.sync()
		if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "is not a public one") || !strings.Contains(res.Problems[0], "its copy is kept") {
			t.Fatalf("a redirect to %s: %+v", target, res)
		}
		if res.Written != 0 || res.Removed != 0 || !sameFiles(before, tree(t, b.web())) {
			t.Fatalf("a redirect to %s changed a file: %+v", target, res)
		}
	}
	if n := len(internal.asked()) + internal.count("/robots.txt"); n != 0 {
		t.Fatalf("%d requests reached the internal server: %v", n, internal.hits)
	}
	for _, f := range b.files() {
		if strings.Contains(b.read(f), "secret") {
			t.Fatal("the internal page was written")
		}
	}
}

func TestGuardDial(t *testing.T) {
	for address, ok := range map[string]bool{
		"93.184.216.34:443": true, "[2606:4700:4700::1111]:443": true,
		"127.0.0.1:80": false, "[::1]:80": false, "10.0.0.1:80": false, "192.168.1.1:8080": false, "169.254.169.254:80": false,
		"[fe80::1%eth0]:80": false, "[::ffff:10.0.0.1]:80": false, "0.0.0.0:80": false, "localhost:80": false, "": false, "example.com:80": false,
	} {
		err := guardDial("tcp", address, nil)
		if (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
		var np *notPublicError
		if err != nil && !errors.As(err, &np) {
			t.Errorf("%q: %T", address, err)
		}
	}
}

// A URL whose path would read as a Markdown link is fetched, recorded, and
// written so that it is not one, and the file is still found after the
// state is lost.
func TestSyncAURLThatLooksLikeALink(t *testing.T) {
	s := newSite(t)
	odd := "/[x](javascript:alert(1))"
	s.page("/start", start(odd))
	s.page(odd, doc("Odd", "<p>odd page</p>"))
	b := newBench(t)
	b.add(s.url("/start"))
	res := b.sync()
	if res.Written != 2 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	name := fileName("Odd", s.url(odd))
	text := b.read(name)
	if !strings.Contains(text, "\nSource: "+s.srv.URL+`/\[x\](javascript:alert(1))`+"\n") {
		t.Fatalf("%q", text)
	}
	for _, f := range b.files() {
		for _, line := range strings.Split(b.read(f), "\n") {
			if i := strings.Index(line, "](javascript:"); i > 0 && line[i-1] != '\\' {
				t.Fatalf("%s holds a script link: %q", f, line)
			}
		}
	}
	if p, ok := b.pageOf(s.url(odd)); !ok || p.File != name {
		t.Fatalf("%+v", p)
	}
	if err := os.Remove(filepath.Join(b.web(), StateFile)); err != nil {
		t.Fatal(err)
	}
	if res := b.sync(); res.Adopted != 2 || len(res.Problems) != 0 {
		t.Fatalf("after the state was lost: %+v", res)
	}
	b.add(s.url("/start"))
	if res := b.sync(); res.Unchanged != 2 || res.Written != 0 {
		t.Fatalf("after the URL was added again: %+v", res)
	}
}
