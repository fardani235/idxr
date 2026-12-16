package gdocs_test

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"idxr/internal/gdocs"
	"idxr/internal/gdocs/gdocstest"
)

// --- helpers of the PDF tests ---

func (r *rig) pdfDir() string { return filepath.Join(r.root, gdocs.PDFFolder) }

// pdfFiles are the visible entries of the Drive PDFs folder.
func (r *rig) pdfFiles() []string {
	entries, _ := os.ReadDir(r.pdfDir())
	out := []string{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// hidden are the hidden entries of the Drive PDFs folder.
func (r *rig) hidden() []string {
	entries, _ := os.ReadDir(r.pdfDir())
	out := []string{}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (r *rig) readPDF(name string) string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.pdfDir(), name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

func (r *rig) syncPDFs() gdocs.PDFResult {
	r.t.Helper()
	res, err := gdocs.SyncPDFs(context.Background(), r.opts())
	if err != nil {
		r.t.Fatalf("sync: %v\nproblems: %v", err, res.Problems)
	}
	return res
}

func (r *rig) pdfDB() *sql.DB {
	r.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(r.pdfDir(), gdocs.PDFStateFile))
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { db.Close() })
	return db
}

func pdfCounts(res gdocs.PDFResult) [5]int {
	return [5]int{res.Listed, res.Downloaded, res.Unchanged, res.Removed, res.Failed}
}

func wantPDFCounts(t *testing.T, res gdocs.PDFResult, listed, downloaded, unchanged, removed, failed int) {
	t.Helper()
	if got, want := pdfCounts(res), [5]int{listed, downloaded, unchanged, removed, failed}; got != want {
		t.Fatalf("listed, downloaded, unchanged, removed, failed = %v, want %v\nproblems: %v", got, want, res.Problems)
	}
}

func pdfName(title, id string) string { return gdocs.PDFFileName(title, id) }

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

const pdfA = "%PDF-1.4 the bytes of alpha"

func hasProblem(res gdocs.PDFResult, parts ...string) bool {
	for _, p := range res.Problems {
		all := true
		for _, part := range parts {
			all = all && strings.Contains(p, part)
		}
		if all {
			return true
		}
	}
	return false
}

// --- 1.1 the listing and the download ---

func TestPDFListingQueryFieldsAndPages(t *testing.T) {
	r := newRig(t)
	r.srv.PageSize = 2
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		r.srv.Put(gdocstest.PDF(id, "File "+id+".pdf", "%PDF "+id))
	}
	res := r.syncPDFs()
	wantPDFCounts(t, res, 5, 5, 0, 0, 0)
	pages := 0
	for _, q := range r.srv.Requests() {
		if q.Path != "/drive/v3/files" {
			continue
		}
		pages++
		if q.Query.Get("q") != gdocs.PDFListQuery || q.Query.Get("fields") != gdocs.PDFListFields {
			t.Fatalf("query %v", q.Query)
		}
	}
	if pages != 3 {
		t.Fatalf("%d listing pages, want 3", pages)
	}
	if gdocs.PDFListQuery != "mimeType='application/pdf' and trashed=false and 'me' in owners" {
		t.Fatalf("query %q", gdocs.PDFListQuery)
	}
	for _, f := range []string{"size", "md5Checksum", "ownedByMe", "trashed", "parents", "mimeType"} {
		if !strings.Contains(gdocs.PDFListFields, f) {
			t.Errorf("the fields lack %s", f)
		}
	}
	// The bytes are written as Drive sent them, through alt=media.
	if got := r.readPDF(pdfName("File a.pdf", "a")); got != "%PDF a" {
		t.Fatalf("content %q", got)
	}
	n := 0
	for _, q := range r.srv.Requests() {
		if q.Path == "/drive/v3/files/a" && q.Query.Get("alt") == "media" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d downloads of a", n)
	}
}

func TestOnlyOwnedPDFsAreCopied(t *testing.T) {
	r := newRig(t)
	// The fake honors no query, as a server that ignored it would; what
	// comes back is still checked.
	r.srv.IgnoreQuery = true
	r.srv.Put(gdocstest.PDF("own", "Mine.pdf", "%PDF mine"))
	shared := gdocstest.PDF("shared", "Theirs.pdf", "%PDF theirs")
	shared.Shared = true
	r.srv.Put(shared)
	trashed := gdocstest.PDF("trash", "Old.pdf", "%PDF old")
	trashed.Trashed = true
	r.srv.Put(trashed)
	r.srv.Put(doc("doc", "A Doc", "text"))
	sheet := gdocstest.PDF("sheet", "Sheet", "x")
	sheet.Mime = gdocstest.SheetMime
	r.srv.Put(sheet)
	word := gdocstest.PDF("word", "Letter.docx", "x")
	word.Mime = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	r.srv.Put(word)
	res := r.syncPDFs()
	wantPDFCounts(t, res, 1, 1, 0, 0, 0)
	if got := r.pdfFiles(); !reflect.DeepEqual(got, []string{pdfName("Mine.pdf", "own")}) {
		t.Fatalf("files %v", got)
	}
	var n int
	r.pdfDB().QueryRow(`SELECT count(*) FROM pdfs WHERE id <> 'own'`).Scan(&n)
	if n != 0 {
		t.Fatal("a skipped file is in the state")
	}
	// And the Docs pass leaves the PDF alone.
	r.srv.IgnoreQuery = false
	resDocs := r.sync()
	if resDocs.Listed != 1 {
		t.Fatalf("the Docs pass listed %d", resDocs.Listed)
	}
}

func TestPDFRateLimitsAndThe403Split(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	fails := 2
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/a" && q.URL.Query().Get("alt") == "media" && fails > 0 {
			fails--
			w.Header().Set("Retry-After", "3")
			gdocstest.Error(w, 403, "forbidden", "wait")
			return true
		}
		if q.URL.Path == "/drive/v3/files/b" && q.URL.Query().Get("alt") == "media" {
			gdocstest.Error(w, 403, "cannotDownloadAbusiveFile", "This file has been identified as malware")
			return true
		}
		return false
	}
	res := r.syncPDFs()
	wantPDFCounts(t, res, 2, 1, 0, 0, 1)
	if len(r.waits) != 2 || r.waits[0] < 3*time.Second {
		t.Fatalf("waits %v", r.waits)
	}
	for _, w := range r.waits {
		if w > gdocs.MaxBackoff {
			t.Fatalf("a wait of %s is over the bound", w)
		}
	}
	n := 0
	for _, q := range r.srv.Requests() {
		if q.Path == "/drive/v3/files/b" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("a permission 403 was sent %d times", n)
	}
	if !hasProblem(res, "Beta.pdf", "cannotDownloadAbusiveFile") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF(pdfName("Alpha.pdf", "a")) != pdfA {
		t.Fatal("the retried PDF was not written")
	}
}

func TestAPDFOverTheCeiling(t *testing.T) {
	restore := gdocs.SetPDFLimit(64)
	defer restore()
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	r.syncPDFs()
	old := r.readPDF(pdfName("Alpha.pdf", "a"))

	// The listing says it is too large: no download, the old copy stays.
	big := gdocstest.PDF("a", "Alpha.pdf", strings.Repeat("x", 100))
	r.srv.Put(big)
	r.srv.Reset()
	res := r.syncPDFs()
	wantPDFCounts(t, res, 2, 0, 1, 0, 1)
	if !hasProblem(res, "Alpha.pdf", "256 MiB", "old copy was kept") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.srv.Count("/files/a") != 0 {
		t.Fatal("a PDF over the ceiling was downloaded")
	}
	if r.readPDF(pdfName("Alpha.pdf", "a")) != old {
		t.Fatal("the old copy was not kept")
	}

	// The listing says it is small, and the answer is not: the stream is
	// cut, the temporary file goes, and the old copy stays.
	big.Size = "10"
	r.srv.Put(big)
	res = r.syncPDFs()
	wantPDFCounts(t, res, 2, 0, 1, 0, 1)
	if !hasProblem(res, "Alpha.pdf", "256 MiB", "old copy was kept") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF(pdfName("Alpha.pdf", "a")) != old {
		t.Fatal("the old copy was not kept")
	}
	for _, h := range r.hidden() {
		if strings.HasPrefix(h, ".tmp-") {
			t.Fatalf("a temporary file was left: %s", h)
		}
	}
	// A new PDF over the ceiling is reported and the next one written.
	r2 := newRig(t)
	r2.srv.Put(gdocstest.PDF("a", "Huge.pdf", strings.Repeat("x", 100)))
	r2.srv.Put(gdocstest.PDF("b", "Small.pdf", "%PDF small"))
	res = r2.syncPDFs()
	wantPDFCounts(t, res, 2, 1, 0, 0, 1)
	if !hasProblem(res, "Huge.pdf", "256 MiB") || len(r2.pdfFiles()) != 1 {
		t.Fatalf("problems %v files %v", res.Problems, r2.pdfFiles())
	}
}

func TestADownloadHasItsOwnTimeout(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", "%PDF a new version"))
	release := make(chan struct{})
	defer close(release)
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/a" && q.URL.Query().Get("alt") == "media" {
			w.Header().Set("Content-Type", "application/pdf")
			w.Write([]byte("%PDF a n"))
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-time.After(5 * time.Second):
			}
			return true
		}
		return false
	}
	o := r.opts()
	o.DownloadTimeout = 200 * time.Millisecond
	start := time.Now()
	res, err := gdocs.SyncPDFs(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("the download timeout was not applied")
	}
	wantPDFCounts(t, res, 1, 0, 0, 0, 1)
	if !hasProblem(res, "Alpha.pdf", "could not be downloaded", "old copy was kept") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF(pdfName("Alpha.pdf", "a")) != pdfA {
		t.Fatal("the old copy was not kept")
	}
	for _, h := range r.hidden() {
		if strings.HasPrefix(h, ".tmp-") {
			t.Fatalf("a temporary file was left: %s", h)
		}
	}
	if gdocs.PDFTimeout != 15*time.Minute || gdocs.RequestTimeout != 2*time.Minute {
		t.Fatal("the timeouts are not the documented ones")
	}
}

func TestADownloadThatIsNotDrivesBytesIsNotWritten(t *testing.T) {
	r := newRig(t)
	p := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	p.MD5 = md5hex("something else")
	r.srv.Put(p)
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	res := r.syncPDFs()
	wantPDFCounts(t, res, 2, 1, 0, 0, 1)
	if !hasProblem(res, "Alpha.pdf", "do not match") {
		t.Fatalf("problems %v", res.Problems)
	}
	if got := r.pdfFiles(); !reflect.DeepEqual(got, []string{pdfName("Beta.pdf", "b")}) {
		t.Fatalf("files %v", got)
	}
}

// --- 2.1 the folder and the state ---

func TestPDFFolderStateAndModes(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	if m := mode(t, r.pdfDir()); m != 0o700 {
		t.Fatalf("folder mode %o", m)
	}
	if m := mode(t, filepath.Join(r.pdfDir(), gdocs.PDFStateFile)); m != 0o600 {
		t.Fatalf("state mode %o", m)
	}
	if m := mode(t, filepath.Join(r.pdfDir(), pdfName("Alpha.pdf", "a"))); m != 0o600 {
		t.Fatalf("file mode %o", m)
	}
	if got := r.hidden(); !reflect.DeepEqual(got, []string{gdocs.PDFStateFile, gdocs.PDFLockName}) {
		t.Fatalf("hidden entries %v", got)
	}
	// The Docs folder is not made by the PDF pass.
	if _, err := os.Lstat(r.dir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the PDF pass made the Google Docs folder")
	}
	var version, account string
	db := r.pdfDB()
	db.QueryRow(`SELECT value FROM meta WHERE key = 'version'`).Scan(&version)
	db.QueryRow(`SELECT value FROM meta WHERE key = 'account'`).Scan(&account)
	if version != "1" || account != "person@gmail.com" {
		t.Fatalf("version %q account %q", version, account)
	}
	var id, name, md5sum, folder, file, hash string
	var size int64
	if err := db.QueryRow(`SELECT id, name, md5, size, folder, file, hash FROM pdfs`).Scan(&id, &name, &md5sum, &size, &folder, &file, &hash); err != nil {
		t.Fatal(err)
	}
	if id != "a" || name != "Alpha.pdf" || md5sum != md5hex(pdfA) || size != int64(len(pdfA)) || folder != "My Drive" ||
		file != pdfName("Alpha.pdf", "a") || hash != sha(pdfA) {
		t.Fatalf("row %q %q %q %d %q %q %q", id, name, md5sum, size, folder, file, hash)
	}
	st, err := gdocs.ReadPDFStatus(context.Background(), r.opts())
	if err != nil || st.Documents != 1 || st.LastSync.IsZero() || st.LastError != "" {
		t.Fatalf("status %+v %v", st, err)
	}
}

func TestThePDFFolderMustBeARealFolder(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, r.pdfDir()); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{false, true} {
		o := r.opts()
		o.DryRun = dry
		_, err := gdocs.SyncPDFs(context.Background(), o)
		var fe *gdocs.FolderError
		if !errors.As(err, &fe) {
			t.Fatalf("dry=%v: err = %v", dry, err)
		}
	}
	if _, err := gdocs.ReadPDFStatus(context.Background(), r.opts()); err == nil {
		t.Fatal("status read through a link")
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatal("a run wrote through the link")
	}
	os.Remove(r.pdfDir())
	if err := os.WriteFile(r.pdfDir(), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := gdocs.SyncPDFs(context.Background(), r.opts())
	var fe *gdocs.FolderError
	if !errors.As(err, &fe) {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(r.pdfDir()); string(data) != "mine" {
		t.Fatal("the file was changed")
	}
}

func TestANewerPDFStateIsRefused(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	db := r.pdfDB()
	if _, err := db.Exec(`UPDATE meta SET value = '99' WHERE key = 'version'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE future (x TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	path := filepath.Join(r.pdfDir(), gdocs.PDFStateFile)
	before, _ := os.ReadFile(path)
	for _, dry := range []bool{false, true} {
		o := r.opts()
		o.DryRun = dry
		_, err := gdocs.SyncPDFs(context.Background(), o)
		var newer *gdocs.NewerStateError
		if !errors.As(err, &newer) || newer.Found != 99 || !strings.Contains(err.Error(), gdocs.PDFStateFile) ||
			!strings.Contains(err.Error(), "Drive PDFs state") {
			t.Fatalf("dry=%v: err = %v", dry, err)
		}
	}
	_, err := gdocs.ReadPDFStatus(context.Background(), r.opts())
	var newer *gdocs.NewerStateError
	if !errors.As(err, &newer) {
		t.Fatalf("status: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("the newer state was changed")
	}
}

func TestADamagedPDFStateIsMovedAside(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	path := filepath.Join(r.pdfDir(), gdocs.PDFStateFile)
	if err := os.WriteFile(path, []byte("not a database at all, just text that is long enough"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Status reports it and changes nothing.
	_, err := gdocs.ReadPDFStatus(context.Background(), r.opts())
	if !gdocs.IsDamaged(err) || !strings.Contains(err.Error(), "Drive PDFs state is damaged") {
		t.Fatalf("status: %v", err)
	}
	// A dry run says what a sync would do, and changes nothing.
	o := r.opts()
	o.DryRun = true
	res, err := gdocs.SyncPDFs(context.Background(), o)
	if err != nil || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "cannot be read") {
		t.Fatalf("dry run: %v %v", err, res.Notes)
	}
	// The sync moves it aside, adopts the matching file, and removes nothing.
	res = r.syncPDFs()
	wantPDFCounts(t, res, 1, 0, 1, 0, 0)
	if !res.Rebuilt || res.Adopted != 1 || !hasProblem(res, "moved to "+gdocs.PDFDamagedPrefix) {
		t.Fatalf("%+v", res)
	}
	moved := 0
	for _, h := range r.hidden() {
		if strings.HasPrefix(h, gdocs.PDFDamagedPrefix) {
			moved++
		}
	}
	if moved != 1 {
		t.Fatalf("hidden %v", r.hidden())
	}
	// The damaged copy is the tool's own, not a stranger.
	wantPDFCounts(t, r.syncPDFs(), 1, 0, 1, 0, 0)
}

func TestASecondPDFWriterFails(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	unlock, err := gdocs.TryLock(filepath.Join(r.pdfDir(), gdocs.PDFLockName))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, err = gdocs.SyncPDFs(context.Background(), r.opts())
	if !errors.Is(err, gdocs.ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	// The Docs lock is another lock: the Docs pass is not blocked.
	r.srv.Put(doc("d", "Doc", "text"))
	r.sync()
}

// --- 2.2 names ---

func TestPDFNames(t *testing.T) {
	for _, tc := range []struct{ title, prefix string }{
		{"Report.pdf", "report-"},
		{"Report.PDF", "report-"},
		{"Q3 / Plan: final\x00.pdf", "q3-plan-final-"},
		{"../../etc/passwd", "etc-passwd-"},
		{"日本語.pdf", "doc-"},
		{"", "doc-"},
		{".pdf", "doc-"},
		{"Ça va.pdf", "ca-va-"},
	} {
		name := pdfName(tc.title, "id1")
		if !strings.HasPrefix(name, tc.prefix) || !gdocs.PDFGeneratedName.MatchString(name) || strings.ContainsAny(name, "/\\\x00") {
			t.Errorf("%q: name %q", tc.title, name)
		}
	}
	if pdfName("Same.pdf", "id1") == pdfName("Same.pdf", "id2") {
		t.Fatal("two PDFs with one title have one name")
	}
	if gdocs.PDFGeneratedName.MatchString(gdocs.FileName("Report", "id1")) || gdocs.GeneratedName.MatchString(pdfName("Report", "id1")) {
		t.Fatal("a Docs name and a PDF name are confused")
	}
	// Two PDFs with one unsafe title are both written.
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "../x.pdf", "%PDF one"))
	r.srv.Put(gdocstest.PDF("b", "../x.pdf", "%PDF two"))
	wantPDFCounts(t, r.syncPDFs(), 2, 2, 0, 0, 0)
	if len(r.pdfFiles()) != 2 {
		t.Fatalf("files %v", r.pdfFiles())
	}
	if _, err := os.Lstat(filepath.Join(r.root, "x.pdf")); err == nil {
		t.Fatal("a title escaped the folder")
	}
}

func TestAnEditedPDFStateRowIsDropped(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	outside := filepath.Join(r.root, "precious.txt")
	os.WriteFile(outside, []byte("keep"), 0o600)
	inside := filepath.Join(r.pdfDir(), "notes.pdf")
	os.WriteFile(inside, []byte("mine"), 0o600)
	db := r.pdfDB()
	for _, file := range []string{"../precious.txt", "notes.pdf"} {
		if _, err := db.Exec(`INSERT INTO pdfs (id, name, modified, md5, size, parent, folder, file, hash, synced_ns, status, error)
			VALUES (?, 'x', '', '', 0, '', '', ?, '', 0, 0, '')`, "gone"+filepath.Base(file), file); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	res := r.syncPDFs()
	if !hasProblem(res, "did not write") {
		t.Fatalf("problems %v", res.Problems)
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep" {
		t.Fatal("a file outside was touched")
	}
	if data, _ := os.ReadFile(inside); string(data) != "mine" {
		t.Fatal("a user file was touched")
	}
	var n int
	r.pdfDB().QueryRow(`SELECT count(*) FROM pdfs`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d rows", n)
	}
}

func TestAUserPDFIsLeftAndNamedOnce(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	os.WriteFile(filepath.Join(r.pdfDir(), "mine.pdf"), []byte("mine"), 0o600)
	// A file of the generated form that no row records.
	ghost := pdfName("Ghost.pdf", "zz")
	os.WriteFile(filepath.Join(r.pdfDir(), ghost), []byte("ghost"), 0o600)
	res := r.syncPDFs()
	wantPDFCounts(t, res, 1, 0, 1, 0, 0)
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "mine.pdf") || !strings.Contains(res.Problems[0], ghost) ||
		!strings.Contains(res.Problems[0], "Drive PDFs") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF("mine.pdf") != "mine" || r.readPDF(ghost) != "ghost" {
		t.Fatal("a user file was changed")
	}
}

// --- 3.1 the incremental sync ---

func TestIncrementalPDFSync(t *testing.T) {
	r := newRig(t)
	r.srv.Folders["p"] = gdocstest.Folder{Name: "Papers", Parents: []string{"root-id"}}
	r.srv.Folders["q"] = gdocstest.Folder{Name: "Archive", Parents: []string{"root-id"}}
	a := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	a.Parents = []string{"p"}
	r.srv.Put(a)
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	res := r.syncPDFs()
	wantPDFCounts(t, res, 2, 2, 0, 0, 0)
	if res.Added != 2 {
		t.Fatalf("%+v", res)
	}
	alpha := pdfName("Alpha.pdf", "a")
	folderOf := func(id string) string {
		var f string
		r.pdfDB().QueryRow(`SELECT folder FROM pdfs WHERE id = ?`, id).Scan(&f)
		return f
	}
	if folderOf("a") != "My Drive / Papers" {
		t.Fatalf("folder %q", folderOf("a"))
	}

	// Unchanged: nothing is downloaded.
	r.srv.Reset()
	wantPDFCounts(t, r.syncPDFs(), 2, 0, 2, 0, 0)
	if r.srv.Count("/files/a")+r.srv.Count("/files/b") != 0 {
		t.Fatal("an unchanged PDF was downloaded")
	}
	info, _ := os.Stat(filepath.Join(r.pdfDir(), alpha))

	// Moved: the state records the path, the file is left.
	a.Parents = []string{"q"}
	r.srv.Put(a)
	r.srv.Reset()
	wantPDFCounts(t, r.syncPDFs(), 2, 0, 2, 0, 0)
	if folderOf("a") != "My Drive / Archive" || r.srv.Count("/files/a") != 0 {
		t.Fatalf("folder %q", folderOf("a"))
	}
	if after, _ := os.Stat(filepath.Join(r.pdfDir(), alpha)); !after.ModTime().Equal(info.ModTime()) {
		t.Fatal("a moved PDF's file was rewritten")
	}

	// Renamed: the file follows the title, the bytes are not downloaded.
	a.Name = "Alpha v2.pdf"
	r.srv.Put(a)
	r.srv.Reset()
	res = r.syncPDFs()
	wantPDFCounts(t, res, 2, 0, 2, 0, 0)
	alpha2 := pdfName("Alpha v2.pdf", "a")
	if res.Renamed != 1 || r.srv.Count("/files/a") != 0 || r.readPDF(alpha2) != pdfA {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Lstat(filepath.Join(r.pdfDir(), alpha)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the old name is still there")
	}

	// Changed: the bytes are downloaded and replace the file.
	a.Body = "%PDF alpha, edited"
	r.srv.Put(a)
	res = r.syncPDFs()
	wantPDFCounts(t, res, 2, 1, 1, 0, 0)
	if res.Updated != 1 || r.readPDF(alpha2) != a.Body {
		t.Fatalf("%+v", res)
	}

	// Changed and renamed at once: the new name is written, the old removed.
	a.Body, a.Name = "%PDF alpha three", "Alpha 3.pdf"
	r.srv.Put(a)
	wantPDFCounts(t, r.syncPDFs(), 2, 1, 1, 0, 0)
	alpha3 := pdfName("Alpha 3.pdf", "a")
	if got := r.pdfFiles(); !reflect.DeepEqual(got, sorted(alpha3, pdfName("Beta.pdf", "b"))) || r.readPDF(alpha3) != a.Body {
		t.Fatalf("files %v", got)
	}

	// Missing: the file is downloaded again.
	os.Remove(filepath.Join(r.pdfDir(), alpha3))
	wantPDFCounts(t, r.syncPDFs(), 2, 1, 1, 0, 0)
	if r.readPDF(alpha3) != a.Body {
		t.Fatal("a missing file was not written again")
	}
}

func sorted(names ...string) []string {
	sort.Strings(names)
	return names
}

func TestALocallyChangedPDFIsNotOverwritten(t *testing.T) {
	r := newRig(t)
	a := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	r.srv.Put(a)
	r.syncPDFs()
	name := pdfName("Alpha.pdf", "a")
	path := filepath.Join(r.pdfDir(), name)
	os.WriteFile(path, []byte("my annotations"), 0o600)
	a.Body = "%PDF new in Drive"
	r.srv.Put(a)
	for i := 0; i < 2; i++ {
		res := r.syncPDFs()
		wantPDFCounts(t, res, 1, 0, 0, 0, 1)
		if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], name) || !strings.Contains(res.Problems[0], "changed here") {
			t.Fatalf("run %d: problems %v", i, res.Problems)
		}
		if r.readPDF(name) != "my annotations" {
			t.Fatal("a changed file was overwritten")
		}
	}
	var status int
	var reason string
	r.pdfDB().QueryRow(`SELECT status, error FROM pdfs WHERE id = 'a'`).Scan(&status, &reason)
	if status == 0 || !strings.Contains(reason, "changed here") {
		t.Fatalf("row %d %q", status, reason)
	}
	st, _ := gdocs.ReadPDFStatus(context.Background(), r.opts())
	if st.Failed != 1 || !strings.Contains(st.LastError, "changed here") {
		t.Fatalf("status %+v", st)
	}
	// Moved away: the PDF is downloaded again.
	os.Rename(path, filepath.Join(r.root, "kept.pdf"))
	wantPDFCounts(t, r.syncPDFs(), 1, 1, 0, 0, 0)
	if r.readPDF(name) != a.Body {
		t.Fatal("the PDF was not downloaded after the file was moved away")
	}
	// Gone from Drive while changed: left, named, its row dropped.
	os.WriteFile(path, []byte("edited again"), 0o600)
	r.srv.Remove("a")
	res := r.syncPDFs()
	wantPDFCounts(t, res, 0, 0, 0, 0, 0)
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], name) || !strings.Contains(res.Problems[0], "gone from Drive") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF(name) != "edited again" {
		t.Fatal("a changed file was removed")
	}
	var n int
	r.pdfDB().QueryRow(`SELECT count(*) FROM pdfs`).Scan(&n)
	if n != 0 {
		t.Fatal("the row was kept")
	}
	// From then on it is a stranger, named once.
	res = r.syncPDFs()
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "not written by this tool") {
		t.Fatalf("problems %v", res.Problems)
	}
}

func TestAFailedPDFKeepsItsFileAndRow(t *testing.T) {
	r := newRig(t)
	a := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	r.srv.Put(a)
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	r.syncPDFs()
	a.Body = "%PDF changed"
	r.srv.Put(a)
	r.srv.Put(gdocstest.PDF("c", "Gamma.pdf", "%PDF gamma"))
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/a" && q.URL.Query().Get("alt") == "media" {
			gdocstest.Error(w, 404, "notFound", "File not found")
			return true
		}
		return false
	}
	res := r.syncPDFs()
	wantPDFCounts(t, res, 3, 1, 1, 0, 1)
	if r.readPDF(pdfName("Alpha.pdf", "a")) != pdfA || r.readPDF(pdfName("Gamma.pdf", "c")) != "%PDF gamma" {
		t.Fatal("the old copy was not kept, or the next PDF was not written")
	}
	var hash string
	r.pdfDB().QueryRow(`SELECT hash FROM pdfs WHERE id = 'a'`).Scan(&hash)
	if hash != sha(pdfA) {
		t.Fatal("the row of a failed PDF was changed")
	}
	// The next run without the failure brings it up to date.
	r.srv.Before = nil
	wantPDFCounts(t, r.syncPDFs(), 3, 1, 2, 0, 0)
}

func TestAFailedPDFWrite(t *testing.T) {
	r := newRig(t)
	a := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	r.srv.Put(a)
	r.syncPDFs()
	// Renamed and changed; while it downloads, a folder takes its new name,
	// so the download cannot be put in place.
	a.Name, a.Body = "Renamed.pdf", "%PDF changed"
	r.srv.Put(a)
	blocked := filepath.Join(r.pdfDir(), pdfName("Renamed.pdf", "a"))
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Query().Get("alt") == "media" {
			os.MkdirAll(filepath.Join(blocked, "inside"), 0o700)
		}
		return false
	}
	res := r.syncPDFs()
	wantPDFCounts(t, res, 1, 0, 0, 0, 1)
	if !hasProblem(res, "could not be written", "old copy was kept") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF(pdfName("Alpha.pdf", "a")) != pdfA {
		t.Fatal("the old copy was not kept")
	}
	var file, hash string
	r.pdfDB().QueryRow(`SELECT file, hash FROM pdfs WHERE id = 'a'`).Scan(&file, &hash)
	if file != pdfName("Alpha.pdf", "a") || hash != sha(pdfA) {
		t.Fatalf("the row names %q", file)
	}
	for _, h := range r.hidden() {
		if strings.HasPrefix(h, ".tmp-") {
			t.Fatalf("a temporary file was left: %s", h)
		}
	}
}

func TestDriveStopsAnsweringStopsThePDFRun(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		r.srv.Put(gdocstest.PDF(id, id+".pdf", "%PDF "+id))
	}
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Query().Get("alt") == "media" {
			gdocstest.Error(w, 503, "backendError", "busy")
			return true
		}
		return false
	}
	res, err := gdocs.SyncPDFs(context.Background(), r.opts())
	if err == nil || !strings.Contains(err.Error(), "5 PDFs in a row") || res.Failed != 5 {
		t.Fatalf("%v %+v", err, res)
	}
	st, _ := gdocs.ReadPDFStatus(context.Background(), r.opts())
	if !st.LastSync.IsZero() || !strings.Contains(st.LastError, "stopped") {
		t.Fatalf("status %+v", st)
	}
}

func TestALostPDFStateAdoptsOnlyMatchingFiles(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	r.srv.Put(gdocstest.PDF("c", "Gamma.pdf", "%PDF gamma"))
	r.syncPDFs()
	beta := pdfName("Beta.pdf", "b")
	gamma := pdfName("Gamma.pdf", "c")
	os.WriteFile(filepath.Join(r.pdfDir(), beta), []byte("not beta"), 0o600)
	os.Remove(filepath.Join(r.pdfDir(), gdocs.PDFStateFile))
	// Gamma is gone from Drive: with no state, its file is not removed.
	r.srv.Remove("c")
	r.srv.Reset()
	res := r.syncPDFs()
	wantPDFCounts(t, res, 2, 0, 1, 0, 1)
	if res.Adopted != 1 || r.srv.Count("/files/a") != 0 {
		t.Fatalf("%+v", res)
	}
	if !hasProblem(res, "Beta.pdf", beta) || !hasProblem(res, gamma, "not written by this tool") {
		t.Fatalf("problems %v", res.Problems)
	}
	if r.readPDF(beta) != "not beta" || r.readPDF(gamma) != "%PDF gamma" {
		t.Fatal("a file was overwritten or removed after a lost state")
	}
	// The beta file is named once: in its failure, and not as a stranger.
	n := 0
	for _, p := range res.Problems {
		if strings.Contains(p, beta) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("problems %v", res.Problems)
	}
}

// --- 3.2 removals ---

func TestPDFRemovalsNeedACompleteListing(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	r.syncPDFs()
	alpha := pdfName("Alpha.pdf", "a")
	r.srv.Remove("a")

	// A partial listing removes nothing.
	r.srv.Incomplete = true
	res := r.syncPDFs()
	if res.Removed != 0 || !res.Incomplete || r.readPDF(alpha) != pdfA {
		t.Fatalf("%+v", res)
	}
	r.srv.Incomplete = false

	// A failed listing, on its second page, removes nothing.
	r.srv.PageSize = 1
	r.srv.Put(gdocstest.PDF("c", "Gamma.pdf", "%PDF gamma"))
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files" && q.URL.Query().Get("pageToken") != "" {
			gdocstest.Error(w, 400, "badRequest", "no")
			return true
		}
		return false
	}
	_, err := gdocs.SyncPDFs(context.Background(), r.opts())
	if err == nil || !strings.Contains(err.Error(), "listing failed") || r.readPDF(alpha) != pdfA {
		t.Fatalf("err = %v", err)
	}
	r.srv.Before = nil

	// A complete listing removes the file and the row.
	res = r.syncPDFs()
	if res.Removed != 1 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Lstat(filepath.Join(r.pdfDir(), alpha)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the file of a deleted PDF is still there")
	}
	// A trashed PDF is gone too.
	b := gdocstest.PDF("b", "Beta.pdf", "%PDF beta")
	b.Trashed = true
	r.srv.Put(b)
	if res := r.syncPDFs(); res.Removed != 1 {
		t.Fatalf("%+v", res)
	}
}

// --- 3.3 the account ---

func TestAnotherAccountChangesNoPDF(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.syncPDFs()
	files := r.pdfFiles()
	lock := filepath.Join(r.pdfDir(), gdocs.PDFLockName)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	r.srv.Remove("a")
	r.srv.Email = "other@gmail.com"
	for _, dry := range []bool{true, false} {
		o := r.opts()
		o.Account, o.DryRun = "other@gmail.com", dry
		res, err := gdocs.SyncPDFs(context.Background(), o)
		var wrong *gdocs.AccountError
		if !errors.As(err, &wrong) || !wrong.InState || wrong.Found != "person@gmail.com" || res.Removed != 0 ||
			!strings.Contains(err.Error(), "PDFs in this folder") || !strings.Contains(err.Error(), "other@gmail.com") {
			t.Fatalf("dry=%v: %v %+v", dry, err, res)
		}
	}
	for _, dry := range []bool{true, false} {
		o := r.opts()
		o.DryRun = dry
		_, err := gdocs.SyncPDFs(context.Background(), o)
		var wrong *gdocs.AccountError
		if !errors.As(err, &wrong) || wrong.InState || wrong.Found != "other@gmail.com" {
			t.Fatalf("dry=%v: %v", dry, err)
		}
	}
	if _, err := os.Lstat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused run left a lock file: %v", err)
	}
	if !reflect.DeepEqual(r.pdfFiles(), files) {
		t.Fatalf("files %v", r.pdfFiles())
	}
	// A refused grant on a workspace with no PDF folder makes none.
	r2 := newRig(t)
	r2.srv.Email = "other@gmail.com"
	if _, err := gdocs.SyncPDFs(context.Background(), r2.opts()); err == nil {
		t.Fatal("a grant of another account was used")
	}
	if _, err := os.Lstat(r2.pdfDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused run made the folder")
	}
	// The account's case does not matter.
	r.srv.Email = "Person@Gmail.com"
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	wantPDFCounts(t, r.syncPDFs(), 1, 0, 1, 0, 0)
}

// --- the dry run ---

func TestThePDFDryRunWritesNothing(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	o := r.opts()
	o.DryRun = true
	res, err := gdocs.SyncPDFs(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	wantPDFCounts(t, res, 1, 1, 0, 0, 0)
	if _, err := os.Lstat(r.pdfDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a dry run made the folder")
	}
	if r.srv.Count("/files/a") != 0 {
		t.Fatal("a dry run downloaded a PDF")
	}
	r.syncPDFs()
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	a := gdocstest.PDF("a", "Alpha.pdf", "%PDF changed")
	r.srv.Put(a)
	before := snapshot(t, r.pdfDir())
	res, err = gdocs.SyncPDFs(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 || res.Updated != 1 || res.Downloaded != 2 {
		t.Fatalf("%+v", res)
	}
	r.srv.Remove("a")
	r.srv.Remove("b")
	if res, _ = gdocs.SyncPDFs(context.Background(), o); res.Removed != 1 || len(res.Problems) != 0 {
		t.Fatalf("%+v", res)
	}
	if after := snapshot(t, r.pdfDir()); !reflect.DeepEqual(before, after) {
		t.Fatalf("a dry run changed the folder:\n%v\n%v", before, after)
	}
}

// snapshot is every entry of dir with its size and modification time.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = info.ModTime().String() + " " + string(rune(info.Size()))
	}
	return out
}

func TestAnInterruptedPDFSyncIsRecorded(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Query().Get("alt") == "media" {
			cancel()
		}
		return false
	}
	_, err := gdocs.SyncPDFs(ctx, r.opts())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	st, _ := gdocs.ReadPDFStatus(context.Background(), r.opts())
	if st.LastError != "The last sync was interrupted." {
		t.Fatalf("status %+v", st)
	}
	for _, h := range r.hidden() {
		if strings.HasPrefix(h, ".tmp-") {
			t.Fatalf("a temporary file was left: %s", h)
		}
	}
}

// --- review fixes ---

func TestAFileThatAppearsDuringTheDownloadIsNotOverwritten(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	name := pdfName("Alpha.pdf", "a")
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Query().Get("alt") == "media" {
			os.WriteFile(filepath.Join(r.pdfDir(), name), []byte("mine, saved meanwhile"), 0o600)
		}
		return false
	}
	res := r.syncPDFs()
	wantPDFCounts(t, res, 1, 0, 0, 0, 1)
	if r.readPDF(name) != "mine, saved meanwhile" || !hasProblem(res, "appeared at that name while the PDF downloaded") {
		t.Fatalf("problems %v", res.Problems)
	}
	if n := strings.Count(strings.Join(res.Problems, "\n"), name); n != 1 {
		t.Fatalf("named %d times: %v", n, res.Problems)
	}
	for _, h := range r.hidden() {
		if strings.HasPrefix(h, ".tmp-") {
			t.Fatalf("a temporary file was left: %s", h)
		}
	}
}

func TestAFileEditedDuringTheDownloadIsNotOverwritten(t *testing.T) {
	r := newRig(t)
	a := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	r.srv.Put(a)
	r.syncPDFs()
	name := pdfName("Alpha.pdf", "a")
	a.Body = "%PDF new in Drive"
	r.srv.Put(a)
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Query().Get("alt") == "media" {
			os.WriteFile(filepath.Join(r.pdfDir(), name), []byte("edited meanwhile"), 0o600)
		}
		return false
	}
	res := r.syncPDFs()
	wantPDFCounts(t, res, 1, 0, 0, 0, 1)
	if r.readPDF(name) != "edited meanwhile" || !hasProblem(res, "changed while the PDF downloaded") {
		t.Fatalf("problems %v", res.Problems)
	}
	// The old file of a renamed PDF that was edited meanwhile is kept too.
	r2 := newRig(t)
	b := gdocstest.PDF("b", "Beta.pdf", "%PDF beta")
	r2.srv.Put(b)
	r2.syncPDFs()
	old := pdfName("Beta.pdf", "b")
	b.Name, b.Body = "Beta 2.pdf", "%PDF beta two"
	r2.srv.Put(b)
	r2.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Query().Get("alt") == "media" {
			os.WriteFile(filepath.Join(r2.pdfDir(), old), []byte("edited meanwhile"), 0o600)
		}
		return false
	}
	res = r2.syncPDFs()
	if r2.readPDF(old) != "edited meanwhile" || r2.readPDF(pdfName("Beta 2.pdf", "b")) != b.Body || !hasProblem(res, old, "changed here") {
		t.Fatalf("problems %v", res.Problems)
	}

	// An old file whose bytes cannot be measured is left and named rather
	// than removed without checking its hash.
	r3 := newRig(t)
	c := gdocstest.PDF("c", "Gamma.pdf", "%PDF gamma")
	r3.srv.Put(c)
	r3.syncPDFs()
	old = pdfName("Gamma.pdf", "c")
	newName := pdfName("Delta.pdf", "c")
	outside := filepath.Join(r3.root, "outside.pdf")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Name, c.Body = "Delta.pdf", "%PDF delta"
	r3.srv.Put(c)
	swapped := false
	r3.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/c" && q.URL.Query().Get("alt") == "media" && !swapped {
			swapped = true
			if err := os.Remove(filepath.Join(r3.pdfDir(), old)); err != nil {
				t.Errorf("remove old: %v", err)
			}
			if err := os.Symlink(outside, filepath.Join(r3.pdfDir(), old)); err != nil {
				t.Errorf("link old: %v", err)
			}
		}
		return false
	}
	res = r3.syncPDFs()
	wantPDFCounts(t, res, 1, 1, 0, 0, 0)
	if !hasProblem(res, old, "could not be checked", "left alone") {
		t.Fatalf("problems %v", res.Problems)
	}
	info, err := os.Lstat(filepath.Join(r3.pdfDir(), old))
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the old file was removed or replaced: %v %v", info, err)
	}
	if got := r3.readPDF(newName); got != c.Body {
		t.Fatalf("new file holds %q", got)
	}
}

func TestAFileWrittenWithoutItsRecordIsTakenBack(t *testing.T) {
	// A run stopped between the file and its record: the file holds the
	// new bytes and the row the old hash.
	r := newRig(t)
	a := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	r.srv.Put(a)
	r.syncPDFs()
	a.Body = "%PDF the new bytes"
	r.srv.Put(a)
	name := pdfName("Alpha.pdf", "a")
	os.WriteFile(filepath.Join(r.pdfDir(), name), []byte(a.Body), 0o600)
	r.srv.Reset()
	res := r.syncPDFs()
	wantPDFCounts(t, res, 1, 0, 1, 0, 0)
	if res.Adopted != 1 || r.srv.Count("/files/a") != 0 {
		t.Fatalf("%+v", res)
	}
	var hash, md5sum string
	var size int64
	r.pdfDB().QueryRow(`SELECT hash, md5, size FROM pdfs WHERE id = 'a'`).Scan(&hash, &md5sum, &size)
	if hash != sha(a.Body) || md5sum != md5hex(a.Body) || size != int64(len(a.Body)) {
		t.Fatalf("the record was not taken from the file: %q %q %d", hash, md5sum, size)
	}
	wantPDFCounts(t, r.syncPDFs(), 1, 0, 1, 0, 0)
}

func TestAPDFWithoutAnMD5IsNotDownloaded(t *testing.T) {
	r := newRig(t)
	p := gdocstest.PDF("a", "Alpha.pdf", pdfA)
	p.NoChecksum = true
	r.srv.Put(p)
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	res := r.syncPDFs()
	wantPDFCounts(t, res, 2, 1, 0, 0, 1)
	if !hasProblem(res, "Alpha.pdf", "no MD5") || r.srv.Count("/files/a") != 0 {
		t.Fatalf("problems %v", res.Problems)
	}
}

func TestTheDownloadTimeoutCoversTheRetries(t *testing.T) {
	r := newRig(t)
	r.srv.Put(gdocstest.PDF("a", "Alpha.pdf", pdfA))
	r.srv.Put(gdocstest.PDF("b", "Beta.pdf", "%PDF beta"))
	r.srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/a" && q.URL.Query().Get("alt") == "media" {
			time.Sleep(150 * time.Millisecond)
			gdocstest.Error(w, 503, "backendError", "busy")
			return true
		}
		return false
	}
	o := r.opts()
	o.DownloadTimeout = 400 * time.Millisecond
	res, err := gdocs.SyncPDFs(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	wantPDFCounts(t, res, 2, 1, 0, 0, 1)
	if !hasProblem(res, "Alpha.pdf", "did not finish within") {
		t.Fatalf("problems %v", res.Problems)
	}
	if n := r.srv.Count("/files/a"); n >= gdocs.MaxAttempts {
		t.Fatalf("%d attempts: the timeout did not cover the retries", n)
	}
}
