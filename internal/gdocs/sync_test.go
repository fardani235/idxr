package gdocs_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"idxr/internal/gdocs"
	"idxr/internal/gdocs/gdocstest"
)

// rig is a workspace folder and a fake Google.
type rig struct {
	t     *testing.T
	root  string
	srv   *gdocstest.Server
	waits []time.Duration
	saved []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &rig{t: t, root: root, srv: gdocstest.New(t)}
}

func (r *rig) opts() gdocs.Options {
	return gdocs.Options{
		Root: r.root, Version: "test", ClientID: gdocstest.ClientID, Account: "person@gmail.com",
		Grant:            gdocs.Grant{ClientSecret: gdocstest.ClientSecret, RefreshToken: gdocstest.RefreshToken},
		Endpoints:        r.srv.Endpoints(),
		Wait:             func(_ context.Context, d time.Duration) error { r.waits = append(r.waits, d); return nil },
		SaveRefreshToken: func(s string) error { r.saved = append(r.saved, s); return nil },
	}
}

func (r *rig) sync() gdocs.Result {
	r.t.Helper()
	res, err := gdocs.Sync(context.Background(), r.opts())
	if err != nil {
		r.t.Fatalf("sync: %v\nproblems: %v", err, res.Problems)
	}
	return res
}

func (r *rig) dir() string { return filepath.Join(r.root, gdocs.Folder) }

// files are the visible entries of the Google Docs folder.
func (r *rig) files() []string {
	entries, _ := os.ReadDir(r.dir())
	out := []string{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (r *rig) read(name string) string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.dir(), name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

func (r *rig) db() *sql.DB {
	r.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(r.dir(), gdocs.StateFile))
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { db.Close() })
	return db
}

func doc(id, name, body string) gdocstest.Doc {
	return gdocstest.Doc{ID: id, Name: name, Modified: "2026-01-02T03:04:05.000Z", Body: body, Parents: []string{"root-id"}}
}

func counts(res gdocs.Result) [5]int {
	return [5]int{res.Listed, res.Exported, res.Unchanged, res.Removed, res.Failed}
}

func wantCounts(t *testing.T, res gdocs.Result, listed, exported, unchanged, removed, failed int) {
	t.Helper()
	if got, want := counts(res), [5]int{listed, exported, unchanged, removed, failed}; got != want {
		t.Fatalf("listed, exported, unchanged, removed, failed = %v, want %v\nproblems: %v", got, want, res.Problems)
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// --- 3.1 the Drive client ---

func TestListingQueryFieldsAndPages(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 5; i++ {
		r.srv.Put(doc(fmt.Sprintf("doc%d", i), fmt.Sprintf("Note %d", i), "body"))
	}
	r.srv.PageSize = 2
	res := r.sync()
	wantCounts(t, res, 5, 5, 0, 0, 0)
	var lists []gdocstest.Request
	for _, q := range r.srv.Requests() {
		if q.Path == "/drive/v3/files" {
			lists = append(lists, q)
		}
	}
	if len(lists) != 3 {
		t.Fatalf("%d listing requests, want 3 pages", len(lists))
	}
	q := lists[0].Query
	if q.Get("q") != "mimeType='application/vnd.google-apps.document' and trashed=false and 'me' in owners" {
		t.Errorf("q = %q", q.Get("q"))
	}
	for _, f := range []string{"nextPageToken", "incompleteSearch", "id", "name", "modifiedTime", "webViewLink", "parents"} {
		if !strings.Contains(q.Get("fields"), f) {
			t.Errorf("fields %q lacks %s", q.Get("fields"), f)
		}
	}
	if q.Get("pageSize") != "1000" || lists[0].Query.Get("pageToken") != "" || lists[1].Query.Get("pageToken") != "2" || lists[2].Query.Get("pageToken") != "4" {
		t.Errorf("paging: %v %v %v", lists[0].Query, lists[1].Query, lists[2].Query)
	}
	// Every Drive request carries the access token, and no request carries
	// the refresh token or the secret outside the token endpoint.
	for _, q := range r.srv.Requests() {
		all := q.Path + "?" + q.Query.Encode() + " " + q.Auth
		if strings.Contains(all, gdocstest.RefreshToken) || strings.Contains(all, gdocstest.ClientSecret) {
			t.Errorf("a secret left the token request: %s", q.Path)
		}
		if strings.HasPrefix(q.Path, "/drive/") && !strings.HasPrefix(q.Auth, "Bearer access-token-") {
			t.Errorf("%s was sent with %q", q.Path, q.Auth)
		}
		if strings.HasSuffix(q.Path, "/export") && q.Query.Get("mimeType") != "text/markdown" {
			t.Errorf("export asked for %q", q.Query.Get("mimeType"))
		}
	}
}

func TestOnlyOwnedGoogleDocsAreCopied(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("mine", "Mine", "my text"))
	shared := doc("theirs", "Theirs", "their text")
	shared.Shared = true
	r.srv.Put(shared)
	sheet := doc("sheet", "Sheet", "cells")
	sheet.Mime = gdocstest.SheetMime
	r.srv.Put(sheet)
	trashed := doc("gone", "Gone", "old")
	trashed.Trashed = true
	r.srv.Put(trashed)
	for _, mime := range []string{"application/vnd.google-apps.presentation", "application/pdf",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document"} {
		d := doc("f"+fmt.Sprint(len(mime)), "Other", "x")
		d.Mime = mime
		r.srv.Put(d)
	}
	// Whether the server honors the query or returns everything, only the
	// owned Google Doc is copied.
	for _, ignore := range []bool{false, true} {
		r.srv.IgnoreQuery = ignore
		res := r.sync()
		if res.Listed != 1 || len(r.files()) != 1 || !strings.HasPrefix(r.files()[0], "mine-") {
			t.Fatalf("ignore=%v: listed %d, files %v", ignore, res.Listed, r.files())
		}
		if n := r.srv.Count("/export"); n != 1 {
			t.Fatalf("ignore=%v: %d exports, want 1", ignore, n)
		}
	}
	var n int
	if err := r.db().QueryRow(`SELECT count(*) FROM docs`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the state holds %d documents (%v)", n, err)
	}
}

func TestFolderPath(t *testing.T) {
	r := newRig(t)
	r.srv.Folders["fa"] = gdocstest.Folder{Name: "Projects", Parents: []string{"root-id"}}
	r.srv.Folders["fb"] = gdocstest.Folder{Name: "Deep", Parents: []string{"fa"}}
	r.srv.Folders["zz"] = gdocstest.Folder{Name: "Later", Parents: []string{"root-id"}}
	r.srv.Folders["team"] = gdocstest.Folder{Name: "Team"}
	rootDoc := doc("d-root", "In root", "x")
	one := doc("d-one", "One parent", "x")
	one.Parents = []string{"fb"}
	several := doc("d-several", "Several parents", "x")
	several.Parents = []string{"zz", "fa"}
	orphan := doc("d-orphan", "No parent", "x")
	orphan.Parents = nil
	elsewhere := doc("d-team", "In a shared folder", "x")
	elsewhere.Parents = []string{"team"}
	hidden := doc("d-hidden", "In a folder that cannot be read", "x")
	hidden.Parents = []string{"nope"}
	for _, d := range []gdocstest.Doc{rootDoc, one, several, orphan, elsewhere, hidden} {
		r.srv.Put(d)
	}
	wantCounts(t, r.sync(), 6, 6, 0, 0, 0)
	want := map[string]string{
		"d-root": "My Drive", "d-one": "My Drive / Projects / Deep", "d-several": "My Drive / Projects",
		"d-orphan": "My Drive", "d-team": "Team", "d-hidden": "My Drive",
	}
	rows, err := r.db().Query(`SELECT id, folder, parent, file FROM docs`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, folder, parent, file string
		if err := rows.Scan(&id, &folder, &parent, &file); err != nil {
			t.Fatal(err)
		}
		if folder != want[id] {
			t.Errorf("%s: folder %q, want %q", id, folder, want[id])
		}
		if id == "d-several" && parent != "fa" {
			t.Errorf("the recorded parent is %q, want the first in sorted order", parent)
		}
		if !strings.Contains(r.read(file), "\n\nFolder: "+want[id]+"\n\n") {
			t.Errorf("%s: the file lacks its folder line:\n%s", id, r.read(file))
		}
		delete(want, id)
	}
	if len(want) != 0 {
		t.Fatalf("not recorded: %v", want)
	}
	// A folder is asked for once a run, however many documents it holds.
	if n := r.srv.Count("/files/fa"); n != 1 {
		t.Errorf("the folder fa was read %d times", n)
	}
}

// --- 5.1 the file form ---

func TestFileForm(t *testing.T) {
	r := newRig(t)
	r.srv.Folders["fa"] = gdocstest.Folder{Name: "Plans", Parents: []string{"root-id"}}
	d := doc("abc123", "Quarterly Plan", "# Heading\n\nThe text of the plan.\n\n![][image1]\n\nSee [the site](https://example.com/a).\n\n"+
		"[image1]: <data:image/png;base64,AAAA"+strings.Repeat("B", 4096)+">\n")
	d.Parents = []string{"fa"}
	r.srv.Put(d)
	wantCounts(t, r.sync(), 1, 1, 0, 0, 0)
	name := gdocs.FileName("Quarterly Plan", "abc123")
	if got := r.files(); !reflect.DeepEqual(got, []string{name}) || !strings.HasPrefix(name, "quarterly-plan-") || !gdocs.GeneratedName.MatchString(name) {
		t.Fatalf("files %v, want [%s]", got, name)
	}
	want := "# Quarterly Plan\n\nDrive: https://docs.google.com/document/d/abc123/edit?usp=drivesdk\n\nFolder: My Drive / Plans\n\n" +
		"# Heading\n\nThe text of the plan.\n\n![][image1]\n\nSee [the site](https://example.com/a).\n"
	if got := r.read(name); got != want {
		t.Fatalf("the file is\n%q\nwant\n%q", got, want)
	}
	// 0600 in a folder created 0700, with the state and the lock hidden
	// beside it, and no temporary file or image left.
	if m := mode(t, r.dir()); m != 0o700 {
		t.Errorf("folder mode %o", m)
	}
	for _, f := range []string{name, gdocs.StateFile, gdocs.LockName} {
		if m := mode(t, filepath.Join(r.dir(), f)); m != 0o600 {
			t.Errorf("%s has mode %o", f, m)
		}
	}
	entries, _ := os.ReadDir(r.dir())
	if len(entries) != 3 {
		t.Errorf("the folder holds %d entries, want the file, the state, and the lock", len(entries))
	}
	// The state uses a rollback journal, not a write-ahead log, and holds
	// its version, the last sync, and the last error.
	header, err := os.ReadFile(filepath.Join(r.dir(), gdocs.StateFile))
	if err != nil || len(header) < 20 || string(header[:15]) != "SQLite format 3" || header[18] != 1 || header[19] != 1 {
		t.Fatalf("the state is not a rollback-journal database (%v)", err)
	}
	meta := map[string]string{}
	rows, err := r.db().Query(`SELECT key, value FROM meta`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		meta[k] = v
	}
	if meta["version"] != fmt.Sprint(gdocs.StateVersion) || len(meta["last_sync_ns"]) < 18 || meta["last_error"] != "" || meta["account"] != "person@gmail.com" || len(meta) != 4 {
		t.Fatalf("meta %v", meta)
	}
}

func TestHeaderValuesCannotForgeALine(t *testing.T) {
	r := newRig(t)
	evil := "Plan\nDrive: https://evil.example/\r\n\n# Forged [click](javascript:alert(1)) <script> ![x](y) \x1b[2J‮"
	r.srv.Folders["fa"] = gdocstest.Folder{Name: "A\n\nFolder: /etc\n[l](http://evil.example)", Parents: []string{"root-id"}}
	d := doc("id1", evil, "body")
	d.Parents = []string{"fa"}
	d.Link = "https://evil.example/[x](javascript:1)\nFolder: forged"
	r.srv.Put(d)
	wantCounts(t, r.sync(), 1, 1, 0, 0, 0)
	text := r.read(r.files()[0])
	lines := strings.Split(text, "\n")
	// The header is exactly: title, blank, Drive, blank, Folder, blank, body.
	if len(lines) != 8 || !strings.HasPrefix(lines[0], "# ") || lines[1] != "" || lines[3] != "" || lines[5] != "" || lines[6] != "body" {
		t.Fatalf("the header has another shape:\n%q", text)
	}
	// The link Drive gave was not a document address, so the one built
	// from the ID is written.
	if lines[2] != "Drive: https://docs.google.com/document/d/id1/edit" {
		t.Errorf("drive line %q", lines[2])
	}
	if !strings.HasPrefix(lines[4], `Folder: My Drive / A Folder\: /etc `) {
		t.Errorf("folder line %q", lines[4])
	}
	for _, line := range []string{strings.TrimPrefix(lines[0], "# "), strings.TrimPrefix(lines[4], "Folder: ")} {
		for _, bad := range []string{"\x1b", "\r", " ", "‮", "[click](", "[l](", "![x](", "<script>"} {
			if strings.Contains(line, bad) {
				t.Errorf("%q holds %q", line, bad)
			}
		}
		// Every bracket, angle, and bang is escaped.
		for i := 0; i < len(line); i++ {
			if strings.IndexByte("[]<>!:@", line[i]) >= 0 && (i == 0 || line[i-1] != '\\') {
				t.Errorf("%q has an unescaped %q at %d", line, line[i], i)
			}
		}
	}
	// The header reads back as the cleaned title.
	title, link, path, ok := gdocs.ParseHeader([]byte(text))
	if !ok || strings.ContainsAny(title, "\n\r") || link != "https://docs.google.com/document/d/id1/edit" || !strings.HasPrefix(path, "My Drive / A Folder") {
		t.Errorf("parsed %q %q %q %v", title, link, path, ok)
	}
}

func TestUnsafeTitlesMakeSafeUniqueNames(t *testing.T) {
	r := newRig(t)
	titles := map[string]string{
		"t1": "../../etc/passwd", "t2": "日本語のメモ", "t3": "", "t4": "a/b\\c:d*e", "t5": "\x00\x1b..", "t6": "日本語のメモ",
		"t7": "Crème Brûlée — straße", "t8": strings.Repeat("long ", 80),
	}
	for id, title := range titles {
		r.srv.Put(doc(id, title, "x"))
	}
	wantCounts(t, r.sync(), 8, 8, 0, 0, 0)
	files := r.files()
	if len(files) != 8 {
		t.Fatalf("%d files for 8 documents: %v", len(files), files)
	}
	for _, f := range files {
		if !gdocs.GeneratedName.MatchString(f) || len(f) > 60+1+8+3 {
			t.Errorf("%q is not a generated name", f)
		}
	}
	for id, want := range map[string]string{"t1": "etc-passwd-", "t2": "doc-", "t3": "doc-", "t4": "a-b-c-d-e-", "t5": "doc-",
		"t6": "doc-", "t7": "creme-brulee-strasse-"} {
		name := gdocs.FileName(titles[id], id)
		if _, err := os.Stat(filepath.Join(r.dir(), name)); err != nil || !strings.HasPrefix(name, want) {
			t.Errorf("%s: the file %q, want one that starts with %q (%v)", id, name, want, err)
		}
	}
	if !strings.HasPrefix(r.read(gdocs.FileName("", "t3")), "# Untitled\n") {
		t.Errorf("a document without a title: %q", r.read(gdocs.FileName("", "t3")))
	}
	// Nothing was written outside the folder.
	entries, _ := os.ReadDir(r.root)
	if len(entries) != 1 || entries[0].Name() != gdocs.Folder {
		t.Fatalf("the workspace holds %v", entries)
	}
}

// --- 6.1 the incremental sync ---

func TestIncrementalSync(t *testing.T) {
	r := newRig(t)
	r.srv.Folders["fa"] = gdocstest.Folder{Name: "Plans", Parents: []string{"root-id"}}
	r.srv.Put(doc("keep", "Keep", "kept text"))
	r.srv.Put(doc("change", "Change", "first text"))
	r.srv.Put(doc("rename", "Old Name", "renamed text"))
	r.srv.Put(doc("move", "Move", "moved text"))
	r.srv.Put(doc("delete", "Delete", "deleted text"))
	r.srv.Put(doc("unown", "Unown", "given away"))
	r.srv.Put(doc("edit", "Edit", "edited text"))
	wantCounts(t, r.sync(), 7, 7, 0, 0, 0)
	keep := gdocs.FileName("Keep", "keep")
	before, _ := os.Stat(filepath.Join(r.dir(), keep))

	// Nothing changed: nothing is exported.
	r.srv.Reset()
	wantCounts(t, r.sync(), 7, 0, 7, 0, 0)
	if n := r.srv.Count("/export"); n != 0 {
		t.Fatalf("%d exports of unchanged documents", n)
	}

	// One of each change.
	r.srv.Lock(func() {
		r.srv.Docs["change"].Modified = "2026-02-02T00:00:00.000Z"
		r.srv.Docs["change"].Body = "second text"
		r.srv.Docs["rename"].Name = "New Name"
		r.srv.Docs["move"].Parents = []string{"fa"}
		r.srv.Docs["unown"].Shared = true
	})
	r.srv.Remove("delete")
	edited := gdocs.FileName("Edit", "edit")
	// The copy is edited by hand, under its header.
	head, _, _ := strings.Cut(r.read(edited), "edited text")
	if err := os.WriteFile(filepath.Join(r.dir(), edited), []byte(head+"scribbled over\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.srv.Reset()
	res := r.sync()
	wantCounts(t, res, 5, 4, 1, 2, 0)
	if n := r.srv.Count("/export"); n != 4 {
		t.Fatalf("%d exports, want 4", n)
	}
	want := []string{gdocs.FileName("Change", "change"), edited, keep, gdocs.FileName("Move", "move"), gdocs.FileName("New Name", "rename")}
	sort.Strings(want)
	if got := r.files(); !reflect.DeepEqual(got, want) {
		t.Fatalf("files %v\nwant  %v", got, want)
	}
	if !strings.Contains(r.read(gdocs.FileName("Change", "change")), "second text") ||
		!strings.Contains(r.read(edited), "edited text") ||
		!strings.Contains(r.read(gdocs.FileName("Move", "move")), "Folder: My Drive / Plans") ||
		!strings.HasPrefix(r.read(gdocs.FileName("New Name", "rename")), "# New Name\n") {
		t.Fatal("a changed file does not hold its new content")
	}
	// The unchanged file was not rewritten.
	after, _ := os.Stat(filepath.Join(r.dir(), keep))
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("the unchanged file was rewritten")
	}
	var n int
	r.db().QueryRow(`SELECT count(*) FROM docs`).Scan(&n)
	if n != 5 || res.Documents != 5 {
		t.Fatalf("%d rows, %d documents", n, res.Documents)
	}
	st, err := gdocs.ReadStatus(context.Background(), r.opts())
	if err != nil || st.Documents != 5 || st.LastSync.IsZero() || st.LastError != "" {
		t.Fatalf("status %+v %v", st, err)
	}
}

func TestAFailedListingRemovesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		arm  func(r *rig)
		err  bool
	}{
		{"the first page fails", func(r *rig) {
			r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
				if q.URL.Path == "/drive/v3/files" {
					gdocstest.Error(w, 500, "backendError", "boom")
					return true
				}
				return false
			}
		}, true},
		{"a later page fails", func(r *rig) {
			r.srv.PageSize = 1
			r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
				if q.URL.Path == "/drive/v3/files" && q.URL.Query().Get("pageToken") != "" {
					gdocstest.Error(w, 403, "insufficientPermissions", "no")
					return true
				}
				return false
			}
		}, true},
		{"the search was not complete", func(r *rig) { r.srv.Incomplete = true }, false},
		{"the page token goes round", func(r *rig) {
			r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
				if q.URL.Path == "/drive/v3/files" {
					fmt.Fprint(w, `{"files":[],"nextPageToken":"again"}`)
					return true
				}
				return false
			}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.srv.Put(doc("a", "Alpha", "one"))
			r.srv.Put(doc("b", "Beta", "two"))
			r.sync()
			files := r.files()
			// Both documents are gone from Drive, and the listing fails.
			r.srv.Remove("a")
			r.srv.Remove("b")
			r.srv.Put(doc("c", "Gamma", "three"))
			r.srv.Put(doc("d", "Delta", "four"))
			tc.arm(r)
			res, err := gdocs.Sync(context.Background(), r.opts())
			if (err != nil) != tc.err {
				t.Fatalf("err = %v", err)
			}
			if res.Removed != 0 {
				t.Fatalf("%d files were removed", res.Removed)
			}
			for _, f := range files {
				if _, err := os.Stat(filepath.Join(r.dir(), f)); err != nil {
					t.Errorf("%s was removed", f)
				}
			}
			var n int
			r.db().QueryRow(`SELECT count(*) FROM docs WHERE id IN ('a', 'b')`).Scan(&n)
			if n != 2 {
				t.Errorf("%d of the two rows are left", n)
			}
			st, _ := gdocs.ReadStatus(context.Background(), r.opts())
			if st.LastError == "" {
				t.Error("the state records no error")
			}
			if !tc.err && !res.Incomplete {
				t.Error("the result does not say the listing was incomplete")
			}
		})
	}
}

// --- 3.2 the failure rules ---

func TestRateLimitsAreBackedOffWithinABound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(w http.ResponseWriter)
		min    time.Duration
	}{
		{"429", func(w http.ResponseWriter) { gdocstest.Error(w, 429, "rateLimitExceeded", "slow down") }, time.Second},
		{"403 with a rate-limit reason", func(w http.ResponseWriter) { gdocstest.Error(w, 403, "userRateLimitExceeded", "slow down") }, time.Second},
		{"403 with Retry-After", func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "7")
			gdocstest.Error(w, 403, "forbidden", "wait")
		}, 7 * time.Second},
		{"503", func(w http.ResponseWriter) { gdocstest.Error(w, 503, "backendError", "busy") }, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.srv.Put(doc("a", "Alpha", "one"))
			fails := 2
			r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
				if strings.HasSuffix(q.URL.Path, "/export") && fails > 0 {
					fails--
					tc.answer(w)
					return true
				}
				return false
			}
			wantCounts(t, r.sync(), 1, 1, 0, 0, 0)
			if len(r.waits) != 2 {
				t.Fatalf("waited %v, want two waits", r.waits)
			}
			for i, w := range r.waits {
				if w < tc.min || w > gdocs.MaxBackoff {
					t.Errorf("wait %d is %s", i, w)
				}
			}
			// A limit that never lifts is given up on after MaxAttempts, and
			// is that document's failure.
			r2 := newRig(t)
			r2.srv.Put(doc("a", "Alpha", "one"))
			r2.srv.Put(doc("b", "Beta", "two"))
			r2.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
				if q.URL.Path == "/drive/v3/files/a/export" {
					w.Header().Set("Retry-After", "100000")
					tc.answer(w)
					return true
				}
				return false
			}
			res := r2.sync()
			wantCounts(t, res, 2, 1, 0, 0, 1)
			if n := r2.srv.Count("/files/a/export"); n != gdocs.MaxAttempts {
				t.Errorf("%d attempts, want %d", n, gdocs.MaxAttempts)
			}
			for _, w := range r2.waits {
				if w > gdocs.MaxBackoff {
					t.Errorf("a wait of %s is over the bound", w)
				}
			}
		})
	}
}

func TestAPermission403IsNotRetried(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Put(doc("b", "Beta", "two"))
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/a/export" {
			gdocstest.Error(w, 403, "insufficientFilePermissions", "The user does not have sufficient permissions")
			return true
		}
		return false
	}
	res := r.sync()
	wantCounts(t, res, 2, 1, 0, 0, 1)
	if n := r.srv.Count("/files/a/export"); n != 1 || len(r.waits) != 0 {
		t.Fatalf("%d attempts and waits %v: a permission 403 was retried", n, r.waits)
	}
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "Alpha") || !strings.Contains(res.Problems[0], "insufficientFilePermissions") {
		t.Fatalf("problems %v", res.Problems)
	}
	st, _ := gdocs.ReadStatus(context.Background(), r.opts())
	if !strings.Contains(st.LastError, "Alpha") {
		t.Fatalf("the failure is not in the state: %q", st.LastError)
	}
}

func TestADocumentTooLargeKeepsItsOldCopy(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("big", "Big", "small for now"))
	r.srv.Put(doc("b", "Beta", "two"))
	r.sync()
	name := gdocs.FileName("Big", "big")
	old := r.read(name)

	for i, how := range []string{"drive refuses", "the answer is too long"} {
		r.srv.Lock(func() {
			r.srv.Docs["big"].Modified = fmt.Sprintf("2026-03-0%dT00:00:00.000Z", i+1)
			r.srv.Docs["b"].Modified = r.srv.Docs["big"].Modified
			r.srv.Docs["b"].Body = "two, again " + how
			if how == "the answer is too long" {
				r.srv.Docs["big"].Body = strings.Repeat("x", gdocs.MaxExportBytes+1)
				r.srv.Before = nil
			} else {
				r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
					if q.URL.Path == "/drive/v3/files/big/export" {
						gdocstest.Error(w, 403, "exportSizeLimitExceeded", "This file is too large to be exported.")
						return true
					}
					return false
				}
			}
		})
		r.srv.Reset()
		res := r.sync()
		wantCounts(t, res, 2, 1, 0, 0, 1)
		if r.read(name) != old {
			t.Fatalf("%s: the old copy was not kept", how)
		}
		if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "Big") || !strings.Contains(res.Problems[0], "export size ceiling") ||
			!strings.Contains(res.Problems[0], "old copy was kept") {
			t.Fatalf("%s: problems %v", how, res.Problems)
		}
		if n := r.srv.Count("/files/big/export"); n != 1 {
			t.Fatalf("%s: %d attempts", how, n)
		}
		if !strings.Contains(r.read(gdocs.FileName("Beta", "b")), "two, again "+how) {
			t.Fatalf("%s: the other document was not written", how)
		}
		var status int
		var reason string
		r.db().QueryRow(`SELECT status, error FROM docs WHERE id = 'big'`).Scan(&status, &reason)
		if status != 1 || !strings.Contains(reason, "export size ceiling") {
			t.Fatalf("%s: the row records %d %q", how, status, reason)
		}
	}
}

func TestOneFailedDocumentDoesNotStopTheRun(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"a", "b", "c"} {
		r.srv.Put(doc(id, "Doc "+id, "text "+id))
	}
	r.sync()
	r.srv.Lock(func() {
		for _, d := range r.srv.Docs {
			d.Modified, d.Body = "2026-05-05T00:00:00.000Z", d.Body+" v2"
		}
	})
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/b/export" {
			gdocstest.Error(w, 404, "notFound", "File not found")
			return true
		}
		return false
	}
	res := r.sync()
	wantCounts(t, res, 3, 2, 0, 0, 1)
	if !strings.Contains(r.read(gdocs.FileName("Doc b", "b")), "text b\n") || strings.Contains(r.read(gdocs.FileName("Doc b", "b")), "v2") {
		t.Fatal("the failed document's file did not stay")
	}
	if !strings.Contains(r.read(gdocs.FileName("Doc a", "a")), "v2") || !strings.Contains(r.read(gdocs.FileName("Doc c", "c")), "v2") {
		t.Fatal("the other documents were not written")
	}
	var modified, reason string
	r.db().QueryRow(`SELECT modified, error FROM docs WHERE id = 'b'`).Scan(&modified, &reason)
	if modified != "2026-01-02T03:04:05.000Z" || reason == "" {
		t.Fatalf("the row of the failed document: %q %q", modified, reason)
	}
	// The next run tries it again and clears the error.
	r.srv.Before = nil
	res = r.sync()
	wantCounts(t, res, 3, 1, 2, 0, 0)
	st, _ := gdocs.ReadStatus(context.Background(), r.opts())
	if st.LastError != "" || st.Failed != 0 {
		t.Fatalf("status after the repair: %+v", st)
	}
}

func TestAFailedWriteKeepsTheRowAndTheFile(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	// The document is renamed, and a folder is in the way of its new file.
	r.srv.Lock(func() { r.srv.Docs["a"].Name = "Renamed" })
	blocked := gdocs.FileName("Renamed", "a")
	if err := os.Mkdir(filepath.Join(r.dir(), blocked), 0o700); err != nil {
		t.Fatal(err)
	}
	res := r.sync()
	wantCounts(t, res, 1, 0, 0, 0, 1)
	old := gdocs.FileName("Alpha", "a")
	if _, err := os.Stat(filepath.Join(r.dir(), old)); err != nil {
		t.Fatal("the old file is gone")
	}
	var file string
	r.db().QueryRow(`SELECT file FROM docs WHERE id = 'a'`).Scan(&file)
	if file != old {
		t.Fatalf("the row names %q", file)
	}
}

func TestDriveStopsAnsweringStopsTheRun(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 12; i++ {
		r.srv.Put(doc(fmt.Sprintf("d%02d", i), fmt.Sprintf("Doc %d", i), "x"))
	}
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if strings.HasSuffix(q.URL.Path, "/export") {
			gdocstest.Error(w, 500, "backendError", "down")
			return true
		}
		return false
	}
	res, err := gdocs.Sync(context.Background(), r.opts())
	if err == nil || !strings.Contains(err.Error(), "in a row") {
		t.Fatalf("err = %v", err)
	}
	if res.Failed != 5 || r.srv.Count("/export") != 5*gdocs.MaxAttempts {
		t.Fatalf("%d failed, %d export requests", res.Failed, r.srv.Count("/export"))
	}
}

func TestA401GetsOneNewToken(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	// The first Drive request finds its token revoked.
	revoked := false
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if strings.HasPrefix(q.URL.Path, "/drive/") && !revoked {
			revoked = true
			gdocstest.Error(w, 401, "authError", "Invalid Credentials")
			return true
		}
		return false
	}
	wantCounts(t, r.sync(), 1, 1, 0, 0, 0)
	if n := r.srv.Count("/token"); n != 2 {
		t.Fatalf("%d token requests, want the first and one refresh", n)
	}

	// A token that is refused again after the refresh ends the run, and
	// nothing is retried for ever.
	r2 := newRig(t)
	r2.srv.Put(doc("a", "Alpha", "one"))
	r2.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if strings.HasPrefix(q.URL.Path, "/drive/") {
			gdocstest.Error(w, 401, "authError", "Invalid Credentials")
			return true
		}
		return false
	}
	_, err := gdocs.Sync(context.Background(), r2.opts())
	var grant *gdocs.GrantError
	if !errors.As(err, &grant) {
		t.Fatalf("err = %v", err)
	}
	if n := r2.srv.Count("/token"); n != 2 {
		t.Fatalf("%d token requests", n)
	}
}

// --- 1.2 the grant is never shown ---

func TestARefusedGrantNamesNoSecret(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	files := r.files()
	// Google revoked the refresh token; its endpoint echoes what it got.
	r.srv.Refresh = "another-token"
	res, err := gdocs.Sync(context.Background(), r.opts())
	var grant *gdocs.GrantError
	if !errors.As(err, &grant) || grant.Reason != "invalid_grant" {
		t.Fatalf("err = %v", err)
	}
	all := err.Error() + strings.Join(res.Problems, " ") + strings.Join(res.Notes, " ")
	for _, secret := range []string{gdocstest.RefreshToken, gdocstest.ClientSecret, "access-token"} {
		if strings.Contains(all, secret) {
			t.Fatalf("the message holds %q: %s", secret, all)
		}
	}
	if !reflect.DeepEqual(r.files(), files) || res.Removed != 0 {
		t.Fatal("a refused grant removed a file")
	}

	// A wrong client secret is refused the same way, and is not echoed.
	o := r.opts()
	o.Grant.ClientSecret = "GOCSPX-wrong-SECRET"
	_, err = gdocs.Sync(context.Background(), o)
	if !errors.As(err, &grant) || strings.Contains(err.Error(), "GOCSPX") {
		t.Fatalf("err = %v", err)
	}

	// A token endpoint that fails otherwise, echoing the secrets in its
	// description, is reported without them.
	r.srv.Refresh = gdocstest.RefreshToken
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(500)
			fmt.Fprintf(w, `{"error":"server_error","error_description":"cannot use %s with %s"}`,
				q.PostForm.Get("refresh_token"), q.PostForm.Get("client_secret"))
			return true
		}
		return false
	}
	_, err = gdocs.Sync(context.Background(), r.opts())
	if err == nil || errors.As(err, &grant) || strings.Contains(err.Error(), gdocstest.RefreshToken) || strings.Contains(err.Error(), gdocstest.ClientSecret) ||
		!strings.Contains(err.Error(), "server_error") || !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("err = %v", err)
	}

	// Drive echoing the access token in an error does not put it in a
	// problem either.
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if strings.HasSuffix(q.URL.Path, "/export") {
			gdocstest.Error(w, 400, "badRequest", "bad token "+strings.TrimPrefix(q.Header.Get("Authorization"), "Bearer "))
			return true
		}
		return false
	}
	r.srv.Lock(func() { r.srv.Docs["a"].Modified = "2026-09-09T00:00:00.000Z" })
	res = r.sync()
	if res.Failed != 1 || strings.Contains(strings.Join(res.Problems, " "), "access-token") {
		t.Fatalf("problems %v", res.Problems)
	}
}

func TestSyncWithoutAGrant(t *testing.T) {
	r := newRig(t)
	o := r.opts()
	o.Grant = gdocs.Grant{}
	if _, err := gdocs.Sync(context.Background(), o); !errors.Is(err, gdocs.ErrNoGrant) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(r.dir()); !os.IsNotExist(err) || len(r.srv.Requests()) != 0 {
		t.Fatal("a run without a grant did something")
	}
}

func TestARotatedRefreshTokenIsKept(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"rotated-access","token_type":"Bearer","expires_in":3600,"refresh_token":"1//next-refresh"}`)
			return true
		}
		if strings.HasPrefix(q.URL.Path, "/drive/") && q.Header.Get("Authorization") == "Bearer rotated-access" {
			r.srv.Lock(func() {})
		}
		return false
	}
	// The fake does not know the rotated access token, so the listing is
	// refused; what matters is that the new refresh token was saved first.
	gdocs.Sync(context.Background(), r.opts())
	if !reflect.DeepEqual(r.saved, []string{"1//next-refresh"}) {
		t.Fatalf("saved %v", r.saved)
	}
}

// --- 4.1 the folder and the state ---

func TestTheFolderMustBeARealFolder(t *testing.T) {
	for _, kind := range []string{"link", "file", "dangling link"} {
		t.Run(kind, func(t *testing.T) {
			r := newRig(t)
			r.srv.Put(doc("a", "Alpha", "one"))
			outside := filepath.Join(filepath.Dir(r.root), "outside-"+filepath.Base(r.root))
			switch kind {
			case "link":
				if err := os.Mkdir(outside, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(outside) })
				if err := os.Symlink(outside, r.dir()); err != nil {
					t.Skip(err)
				}
			case "dangling link":
				if err := os.Symlink(outside, r.dir()); err != nil {
					t.Skip(err)
				}
			case "file":
				if err := os.WriteFile(r.dir(), []byte("mine"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, dry := range []bool{true, false} {
				o := r.opts()
				o.DryRun = dry
				_, err := gdocs.Sync(context.Background(), o)
				var notFolder *gdocs.FolderError
				if !errors.As(err, &notFolder) {
					t.Fatalf("dry=%v: err = %v", dry, err)
				}
			}
			if _, err := gdocs.ReadStatus(context.Background(), r.opts()); err == nil {
				t.Error("status read through it")
			}
			// Nothing was asked of Google, and nothing was written through.
			if len(r.srv.Requests()) != 0 {
				t.Errorf("%d requests were made", len(r.srv.Requests()))
			}
			if kind == "link" {
				if entries, _ := os.ReadDir(outside); len(entries) != 0 {
					t.Fatalf("written through the link: %v", entries)
				}
			}
			if kind == "dangling link" {
				if _, err := os.Lstat(outside); !os.IsNotExist(err) {
					t.Fatal("the link's target was created")
				}
			}
			if kind == "file" {
				if data, _ := os.ReadFile(r.dir()); string(data) != "mine" {
					t.Fatal("the file was changed")
				}
			}
		})
	}
}

func TestALinkInsideTheFolderIsNotWrittenThrough(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	if err := os.Mkdir(r.dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(r.root, "victim.md")
	if err := os.WriteFile(victim, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A link sits where the document's file will go.
	if err := os.Symlink(victim, filepath.Join(r.dir(), gdocs.FileName("Alpha", "a"))); err != nil {
		t.Skip(err)
	}
	res := r.sync()
	if data, _ := os.ReadFile(victim); string(data) != "precious" {
		t.Fatalf("the link's target was written: %q", data)
	}
	wantCounts(t, res, 1, 0, 0, 0, 1)
}

func TestANewerStateIsRefused(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	db := r.db()
	if _, err := db.Exec(`UPDATE meta SET value = '99' WHERE key = 'version'`); err != nil {
		t.Fatal(err)
	}
	// A newer build may also have tables this one does not know.
	if _, err := db.Exec(`CREATE TABLE future (x TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before, _ := os.ReadFile(filepath.Join(r.dir(), gdocs.StateFile))
	for _, dry := range []bool{false, true} {
		o := r.opts()
		o.DryRun = dry
		_, err := gdocs.Sync(context.Background(), o)
		var newer *gdocs.NewerStateError
		if !errors.As(err, &newer) || newer.Found != 99 || !strings.Contains(err.Error(), gdocs.StateFile) {
			t.Fatalf("dry=%v: err = %v", dry, err)
		}
	}
	if _, err := gdocs.ReadStatus(context.Background(), r.opts()); err == nil {
		t.Fatal("status read a newer state")
	}
	after, _ := os.ReadFile(filepath.Join(r.dir(), gdocs.StateFile))
	if string(before) != string(after) {
		t.Fatal("the newer state was changed")
	}
	entries, _ := os.ReadDir(r.dir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), gdocs.DamagedPrefix) {
			t.Fatal("the newer state was moved aside")
		}
	}
}

func TestADamagedStateIsMovedAside(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, r *rig)
	}{
		{"not a database", func(t *testing.T, r *rig) {
			os.WriteFile(filepath.Join(r.dir(), gdocs.StateFile), []byte("this is not a database, it is "+gdocstest.RefreshToken), 0o600)
		}},
		{"empty", func(t *testing.T, r *rig) { os.WriteFile(filepath.Join(r.dir(), gdocs.StateFile), nil, 0o600) }},
		{"a trigger", func(t *testing.T, r *rig) {
			db := r.db()
			if _, err := db.Exec(`CREATE TRIGGER evil AFTER INSERT ON docs BEGIN DELETE FROM docs; END`); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}},
		{"a value of another type", func(t *testing.T, r *rig) {
			db := r.db()
			if _, err := db.Exec(`UPDATE docs SET file = x'00ff'`); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}},
		{"no version", func(t *testing.T, r *rig) {
			db := r.db()
			if _, err := db.Exec(`DELETE FROM meta`); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.srv.Put(doc("a", "Alpha", "one"))
			r.srv.Put(doc("b", "Beta", "two"))
			r.sync()
			files := r.files()
			r.srv.Remove("b") // gone from Drive, but the state that knew it is lost
			tc.damage(t, r)

			// Status and a dry run say so and change nothing.
			if _, err := gdocs.ReadStatus(context.Background(), r.opts()); !gdocs.IsDamaged(err) {
				t.Fatalf("status: %v", err)
			}
			o := r.opts()
			o.DryRun = true
			if res, err := gdocs.Sync(context.Background(), o); err != nil || len(res.Notes) == 0 || res.Removed != 0 {
				t.Fatalf("dry run: %v %+v", err, res)
			}

			res := r.sync()
			moved := ""
			entries, _ := os.ReadDir(r.dir())
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), gdocs.DamagedPrefix) {
					moved = e.Name()
				}
			}
			if moved == "" || !res.Rebuilt {
				t.Fatalf("the damaged state was not moved aside: %v", entries)
			}
			found := false
			for _, p := range res.Problems {
				found = found || strings.Contains(p, moved)
				if strings.Contains(p, gdocstest.RefreshToken) || strings.Contains(p, gdocstest.ClientSecret) {
					t.Fatalf("a problem holds a secret: %s", p)
				}
			}
			if !found {
				t.Fatalf("the move was not reported: %v", res.Problems)
			}
			// No file was removed: Alpha was taken back, and Beta's file,
			// which no state records now, was left and named.
			if !reflect.DeepEqual(r.files(), files) || res.Removed != 0 {
				t.Fatalf("files %v, removed %d", r.files(), res.Removed)
			}
			if res.Adopted != 1 || res.Unchanged != 1 || res.Exported != 0 {
				t.Fatalf("adopted %d, unchanged %d, exported %d", res.Adopted, res.Unchanged, res.Exported)
			}
			if !strings.Contains(strings.Join(res.Problems, "\n"), gdocs.FileName("Beta", "b")) {
				t.Fatalf("the unrecorded file was not named: %v", res.Problems)
			}
			// The next run finds a healthy state.
			wantCounts(t, r.sync(), 1, 0, 1, 0, 0)
		})
	}
}

func TestASecondWriterFails(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	unlock, err := gdocs.TryLock(filepath.Join(r.dir(), gdocs.LockName))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := gdocs.Sync(context.Background(), r.opts()); !errors.Is(err, gdocs.ErrBusy) {
		t.Skipf("no advisory lock on this system: %v", err)
	}
	// Status and a dry run take no lock.
	if _, err := gdocs.ReadStatus(context.Background(), r.opts()); err != nil {
		t.Fatal(err)
	}
	o := r.opts()
	o.DryRun = true
	if _, err := gdocs.Sync(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

// --- 4.2 names, strangers, and adoption ---

func TestAUserFileIsLeftAndReportedOnce(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	if err := os.Mkdir(r.dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	// A note of the person's own, one that is hidden, and one that happens
	// to have the name the document's file would get.
	os.WriteFile(filepath.Join(r.dir(), "my note.md"), []byte("mine\n"), 0o600)
	os.WriteFile(filepath.Join(r.dir(), ".notes.md"), []byte("hidden mine\n"), 0o600)
	clash := gdocs.FileName("Alpha", "a")
	os.WriteFile(filepath.Join(r.dir(), clash), []byte("# Alpha\n\nalso mine\n"), 0o600)
	res := r.sync()
	wantCounts(t, res, 1, 0, 0, 0, 1)
	if r.read("my note.md") != "mine\n" || r.read(".notes.md") != "hidden mine\n" || r.read(clash) != "# Alpha\n\nalso mine\n" {
		t.Fatal("a user file was changed")
	}
	for _, name := range []string{"my note.md", ".notes.md", clash} {
		named := 0
		for _, p := range res.Problems {
			if strings.Contains(p, name) {
				named++
			}
		}
		if named != 1 {
			t.Fatalf("%s is named %d times: %v", name, named, res.Problems)
		}
	}
	if !strings.Contains(strings.Join(res.Problems, "\n"), "did not write") {
		t.Fatalf("problems %v", res.Problems)
	}
}

// A dry run that would remove a document must not also call its file a
// stranger: the run accounted for it, and it says one thing about it.
func TestADryRunNamesNoRemovedFileAsAStranger(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	file := gdocs.FileName("Alpha", "a")
	r.srv.Remove("a")
	o := r.opts()
	o.DryRun = true
	res, err := gdocs.Sync(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 {
		t.Fatalf("removed %d: %+v", res.Removed, res)
	}
	for _, p := range res.Problems {
		if strings.Contains(p, file) {
			t.Fatalf("a file the dry run would remove is named as a stranger: %v", res.Problems)
		}
	}
}

// A renamed document whose old file was edited keeps that file and names it
// once, not again as a stranger.
func TestAnOldFileLeftOnARenameIsNamedOnce(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	old := gdocs.FileName("Alpha", "a")
	if err := os.WriteFile(filepath.Join(r.dir(), old), []byte("edited by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.srv.Lock(func() { r.srv.Docs["a"].Name = "Beta" })
	res := r.sync()
	named := 0
	for _, p := range res.Problems {
		if strings.Contains(p, old) {
			named++
		}
	}
	if named != 1 {
		t.Fatalf("the old file is named %d times: %v", named, res.Problems)
	}
	if data, err := os.ReadFile(filepath.Join(r.dir(), old)); err != nil || string(data) != "edited by hand\n" {
		t.Fatalf("the edited old file was touched: %q %v", data, err)
	}
}

func TestALostStateRemovesNothingAndReusesItsFiles(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Put(doc("b", "Beta", "two"))
	r.srv.Put(doc("c", "Gamma", "three"))
	r.sync()
	files := r.files()
	infos := map[string]time.Time{}
	for _, f := range files {
		info, _ := os.Stat(filepath.Join(r.dir(), f))
		infos[f] = info.ModTime()
	}
	if err := os.Remove(filepath.Join(r.dir(), gdocs.StateFile)); err != nil {
		t.Fatal(err)
	}
	// Beta is gone from Drive and Gamma changed while the state was lost.
	r.srv.Remove("b")
	r.srv.Lock(func() { r.srv.Docs["c"].Body = "three, changed" })
	res := r.sync()
	if res.Removed != 0 || !reflect.DeepEqual(r.files(), files) {
		t.Fatalf("removed %d; files %v", res.Removed, r.files())
	}
	if res.Adopted != 2 || res.Unchanged != 1 || res.Exported != 1 || res.Updated != 1 || res.Added != 0 {
		t.Fatalf("%+v", res)
	}
	// The matching file was reused, not rewritten.
	alpha := gdocs.FileName("Alpha", "a")
	if info, _ := os.Stat(filepath.Join(r.dir(), alpha)); !info.ModTime().Equal(infos[alpha]) {
		t.Error("the adopted file was rewritten")
	}
	if !strings.Contains(r.read(gdocs.FileName("Gamma", "c")), "three, changed") {
		t.Error("the changed document was not written")
	}
	if !strings.Contains(strings.Join(res.Problems, "\n"), gdocs.FileName("Beta", "b")) {
		t.Errorf("the file of the lost document was not named: %v", res.Problems)
	}
	// A file with a generated name whose header names another document is
	// not adopted.
	r.srv.Put(doc("d", "Delta", "four"))
	forged := gdocs.FileName("Delta", "d")
	os.WriteFile(filepath.Join(r.dir(), forged), gdocs.DocContent("Delta", "https://docs.google.com/document/d/other/edit", "My Drive", "not it"), 0o600)
	res = r.sync()
	if res.Failed != 1 || !strings.Contains(r.read(forged), "not it") {
		t.Fatalf("a file of another document was taken: %+v", res)
	}
}

func TestAnEditedStateRowIsDropped(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	victim := filepath.Join(r.root, "victim.md")
	os.WriteFile(victim, []byte("precious"), 0o600)
	inside := filepath.Join(r.dir(), "notes-0a1b2c3d.md")
	os.WriteFile(inside, []byte("a note with a generated-looking name"), 0o600)
	db := r.db()
	for _, row := range [][2]string{
		{"gone1", "../victim.md"}, {"gone2", "/etc/passwd"}, {"gone3", "notes-0a1b2c3d.md"}, {"gone4", ".idxr-google.db"},
		{"../x", "x-00000000.md"}, {"gone5", gdocs.FileName("Alpha", "a")},
	} {
		if _, err := db.Exec(`INSERT INTO docs (id, name, modified, parent, folder, file, hash, link, synced_ns, status, error)
			VALUES (?, 'Notes', '', '', '', ?, '', '', 0, 0, '')`, row[0], row[1]); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	// None of the forged rows is in the listing, so each would be a
	// removal if it were believed.
	res := r.sync()
	if res.Removed != 0 {
		t.Fatalf("%d files were removed for forged rows", res.Removed)
	}
	if data, _ := os.ReadFile(victim); string(data) != "precious" {
		t.Fatal("a file outside the folder was touched")
	}
	if _, err := os.Stat(inside); err != nil {
		t.Fatal("a file the state did not write was removed")
	}
	if _, err := os.Stat(filepath.Join(r.dir(), gdocs.FileName("Alpha", "a"))); err != nil {
		t.Fatal("the real document's file was removed")
	}
	dropped := 0
	for _, p := range res.Problems {
		if strings.Contains(p, "record was dropped and no file was touched") {
			dropped++
		}
	}
	var n int
	r.db().QueryRow(`SELECT count(*) FROM docs`).Scan(&n)
	if dropped != 6 || n != 1 {
		t.Fatalf("%d rows dropped, %d left: %v", dropped, n, res.Problems)
	}
}

// --- 6.2 the dry run ---

func TestDryRunWritesNothing(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Put(doc("b", "Beta", "two"))
	o := r.opts()
	o.DryRun = true
	// No folder yet: everything would be added, and no folder is made.
	res, err := gdocs.Sync(context.Background(), o)
	if err != nil || res.Added != 2 || res.Exported != 2 || res.Listed != 2 {
		t.Fatalf("%v %+v", err, res)
	}
	if entries, _ := os.ReadDir(r.root); len(entries) != 0 {
		t.Fatalf("the dry run made %v", entries)
	}
	if n := r.srv.Count("/export"); n != 0 {
		t.Fatalf("the dry run exported %d documents", n)
	}

	r.sync()
	snapshot := func() string {
		var b strings.Builder
		entries, _ := os.ReadDir(r.dir())
		for _, e := range entries {
			info, _ := e.Info()
			data, _ := os.ReadFile(filepath.Join(r.dir(), e.Name()))
			fmt.Fprintf(&b, "%s %s %d %s %x\n", e.Name(), info.Mode(), info.Size(), info.ModTime(), data)
		}
		return b.String()
	}
	// One addition, one update, one removal, one unchanged.
	r.srv.Put(doc("c", "Gamma", "three"))
	r.srv.Lock(func() { r.srv.Docs["a"].Modified = "2026-08-08T00:00:00.000Z" })
	r.srv.Remove("b")
	r.srv.Put(doc("d", "Delta", "four"))
	r.sync()
	r.srv.Remove("d")
	r.srv.Put(doc("e", "Epsilon", "five"))
	r.srv.Lock(func() { r.srv.Docs["a"].Modified = "2026-08-09T00:00:00.000Z" })
	before := snapshot()
	res, err = gdocs.Sync(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Updated != 1 || res.Removed != 1 || res.Unchanged != 1 || res.Listed != 3 || res.Failed != 0 {
		t.Fatalf("%+v", res)
	}
	if after := snapshot(); after != before {
		t.Fatalf("the dry run changed the folder:\n%s\n%s", before, after)
	}
}

func TestSyncInterrupted(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"a", "b", "c"} {
		r.srv.Put(doc(id, "Doc "+id, "text"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/b/export" {
			cancel()
		}
		return false
	}
	res, err := gdocs.Sync(ctx, r.opts())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v (%+v)", err, res)
	}
	st, _ := gdocs.ReadStatus(context.Background(), r.opts())
	if st.LastError != "The last sync was interrupted." || !st.LastSync.IsZero() {
		t.Fatalf("%+v", st)
	}
	// The next run goes on: no temporary file is left, and the rest is
	// written.
	r.srv.Before = nil
	res = r.sync()
	if res.Listed != 3 || len(r.files()) != 3 {
		t.Fatalf("%+v %v", res, r.files())
	}
	entries, _ := os.ReadDir(r.dir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("a temporary file is left: %s", e.Name())
		}
	}
}

// --- review: a record is not enough to replace or remove a file ---

// The state can be edited, and a name of the generated form can be a file
// of the person's own. A file is replaced or removed only while its header
// still names the document.
func TestAFileThatIsNotTheDocumentsIsLeft(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Put(doc("b", "Beta", "two"))
	r.sync()
	// A note of the person's own with a generated-looking name, and a row
	// forged for it: self-consistent, as an attacker who can hash would
	// make it.
	mine := gdocs.FileName("Meeting notes", "ghost")
	os.WriteFile(filepath.Join(r.dir(), mine), []byte("# Meeting notes\n\nmy own words\n"), 0o600)
	db := r.db()
	if _, err := db.Exec(`INSERT INTO docs (id, name, modified, parent, folder, file, hash, link, synced_ns, status, error)
		VALUES ('ghost', 'Meeting notes', '', '', '', ?, '', '', 0, 0, '')`, mine); err != nil {
		t.Fatal(err)
	}
	db.Close()
	// The files of both real documents lose their header; one document is
	// then deleted, the other changed.
	alpha, beta := gdocs.FileName("Alpha", "a"), gdocs.FileName("Beta", "b")
	os.WriteFile(filepath.Join(r.dir(), alpha), []byte("all mine now\n"), 0o600)
	os.WriteFile(filepath.Join(r.dir(), beta), []byte("all mine too\n"), 0o600)
	r.srv.Remove("a")
	r.srv.Lock(func() { r.srv.Docs["b"].Modified = "2026-07-07T00:00:00.000Z" })

	for _, dry := range []bool{true, false} {
		o := r.opts()
		o.DryRun = dry
		res, err := gdocs.Sync(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if res.Removed != 0 || res.Exported != 0 || res.Failed != 1 || res.Listed != 1 {
			t.Fatalf("dry=%v: %+v", dry, res)
		}
		for name, want := range map[string]string{mine: "# Meeting notes\n\nmy own words\n", alpha: "all mine now\n", beta: "all mine too\n"} {
			if got := r.read(name); got != want {
				t.Fatalf("dry=%v: %s was changed: %q", dry, name, got)
			}
		}
		all := strings.Join(res.Problems, "\n")
		for _, name := range []string{mine, alpha, beta} {
			if !strings.Contains(all, name) {
				t.Errorf("dry=%v: %s is not named: %s", dry, name, all)
			}
		}
	}
	var n int
	r.db().QueryRow(`SELECT count(*) FROM docs WHERE id IN ('ghost', 'a')`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d of the two records are left", n)
	}
}

// --- review: a 200 that is not a file list is not an empty listing ---

func TestAnAnswerThatIsNotAListingRemovesNothing(t *testing.T) {
	for _, body := range []string{`{}`, `{"files":null}`, `null`, `[]`, `{"files":"none"}`, `{"kind":"drive#fileList"}`, ``} {
		r := newRig(t)
		r.srv.Put(doc("a", "Alpha", "one"))
		r.srv.Put(doc("b", "Beta", "two"))
		r.sync()
		files := r.files()
		r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
			if q.URL.Path == "/drive/v3/files" {
				fmt.Fprint(w, body)
				return true
			}
			return false
		}
		res, err := gdocs.Sync(context.Background(), r.opts())
		if err == nil || res.Removed != 0 || !reflect.DeepEqual(r.files(), files) {
			t.Fatalf("%q: err %v, removed %d, files %v", body, err, res.Removed, r.files())
		}
	}
	// A real empty listing is one: the account has no document left.
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.sync()
	r.srv.Remove("a")
	wantCounts(t, r.sync(), 0, 0, 0, 1, 0)
}

// --- review: the state and the grant belong to one account ---

func TestAnotherAccountChangesNothing(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Put(doc("b", "Beta", "two"))
	r.sync()
	files := r.files()
	// A folder copied from another account has the state but not the lock.
	// The refusal must not leave a hidden file either.
	lock := filepath.Join(r.dir(), gdocs.LockName)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	// The same workspace, configured for another account that has a grant
	// and no such documents.
	r.srv.Remove("a")
	r.srv.Remove("b")
	r.srv.Email = "other@gmail.com"
	for _, dry := range []bool{true, false} {
		o := r.opts()
		o.Account, o.DryRun = "other@gmail.com", dry
		res, err := gdocs.Sync(context.Background(), o)
		var wrong *gdocs.AccountError
		if !errors.As(err, &wrong) || !wrong.InState || wrong.Found != "person@gmail.com" || res.Removed != 0 {
			t.Fatalf("dry=%v: %v %+v", dry, err, res)
		}
	}
	// The grant in the keyring is another account's than the configured one.
	for _, dry := range []bool{true, false} {
		o := r.opts()
		o.DryRun = dry
		res, err := gdocs.Sync(context.Background(), o)
		var wrong *gdocs.AccountError
		if !errors.As(err, &wrong) || wrong.InState || wrong.Found != "other@gmail.com" || res.Removed != 0 {
			t.Fatalf("dry=%v: %v %+v", dry, err, res)
		}
	}
	if _, err := os.Lstat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused run left a lock file: %v", err)
	}
	if !reflect.DeepEqual(r.files(), files) {
		t.Fatalf("files %v", r.files())
	}
	// The account's case does not matter.
	r.srv.Email = "Person@Gmail.com"
	r.srv.Put(doc("a", "Alpha", "one"))
	r.srv.Put(doc("b", "Beta", "two"))
	wantCounts(t, r.sync(), 2, 0, 2, 0, 0)
}

// --- review: a table that only looks like the schema is damage ---

func TestATableWithoutItsKeyIsDamage(t *testing.T) {
	for _, ddl := range []string{
		`CREATE TABLE docs (id TEXT, name TEXT NOT NULL, modified TEXT NOT NULL, parent TEXT NOT NULL, folder TEXT NOT NULL, file TEXT NOT NULL,
			hash TEXT NOT NULL, link TEXT NOT NULL, synced_ns INTEGER NOT NULL, status INTEGER NOT NULL, error TEXT NOT NULL)`,
		`CREATE TABLE docs (id TEXT PRIMARY KEY, name TEXT NOT NULL, modified TEXT NOT NULL, parent TEXT NOT NULL, folder TEXT NOT NULL, file TEXT NOT NULL,
			hash TEXT NOT NULL, link TEXT NOT NULL, synced_ns INTEGER NOT NULL, status INTEGER NOT NULL, error TEXT NOT NULL) WITHOUT ROWID`,
	} {
		r := newRig(t)
		r.srv.Put(doc("a", "Alpha", "one"))
		r.sync()
		db := r.db()
		if _, err := db.Exec(`DROP TABLE docs; ` + ddl); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if _, err := gdocs.ReadStatus(context.Background(), r.opts()); !gdocs.IsDamaged(err) {
			t.Fatalf("status: %v", err)
		}
		res := r.sync()
		if !res.Rebuilt || res.Removed != 0 || len(r.files()) != 1 {
			t.Fatalf("%+v", res)
		}
		wantCounts(t, r.sync(), 1, 0, 1, 0, 0)
	}
}

// --- review: a secret is scrubbed before a message is cut ---

func TestASecretCutByTheLengthLimitIsNotShown(t *testing.T) {
	r := newRig(t)
	r.srv.Put(doc("a", "Alpha", "one"))
	for pad := 150; pad < 215; pad += 3 {
		pad := pad
		r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
			if q.URL.Path == "/token" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(500)
				fmt.Fprintf(w, `{"error":"server_error","error_description":"%s %s %s"}`, strings.Repeat("x", pad),
					q.PostForm.Get("client_secret"), q.PostForm.Get("refresh_token"))
				return true
			}
			return false
		}
		_, err := gdocs.Sync(context.Background(), r.opts())
		if err == nil || strings.Contains(err.Error(), "GOCSPX") || strings.Contains(err.Error(), "1//") {
			t.Fatalf("pad %d: %v", pad, err)
		}
	}
	// The same for Drive quoting the access token in a long message.
	for pad := 150; pad < 215; pad += 3 {
		pad := pad
		r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
			if strings.HasSuffix(q.URL.Path, "/export") {
				gdocstest.Error(w, 400, "badRequest", strings.Repeat("x", pad)+" "+strings.TrimPrefix(q.Header.Get("Authorization"), "Bearer "))
				return true
			}
			return false
		}
		res := r.sync()
		if res.Failed != 1 || strings.Contains(strings.Join(res.Problems, " "), "access-") {
			t.Fatalf("pad %d: %v", pad, res.Problems)
		}
		st, _ := gdocs.ReadStatus(context.Background(), r.opts())
		if strings.Contains(st.LastError, "access-") {
			t.Fatalf("pad %d: the state holds %q", pad, st.LastError)
		}
	}
}
