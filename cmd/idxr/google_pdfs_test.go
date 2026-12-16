package main

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"idxr/internal/gdocs"
	"idxr/internal/gdocs/gdocstest"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

func (d *desk) pdfFolder() string { return filepath.Join(d.notes, gdocs.PDFFolder) }

func (d *desk) pdfFiles() []string {
	entries, _ := os.ReadDir(d.pdfFolder())
	out := []string{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func pdfsOf(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	p, ok := doc["pdfs"].(map[string]any)
	if !ok {
		t.Fatalf("no pdfs object: %v", doc)
	}
	return p
}

// The PDF pass of google sync, its JSON object, its status rows, and
// --no-pdfs.
func TestGoogleSyncCopiesThePDFs(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	srv.Put(gdoc("a", "Alpha", "The alpha text."))
	srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF-1.4 the paper"))
	srv.Put(gdocstest.PDF("q", "Quarterly.pdf", "%PDF-1.4 the quarter"))
	pdfFolder := d.pdfFolder()

	// A dry run of both sources writes neither folder.
	before := tree(t, d.notes)
	r := d.run("google", "sync", "--dry-run", "--json")
	wantStatus(t, r, exitOK)
	doc := googleDoc(t, r.stdout, googleSyncKeys)
	if doc["exported"] != 1.0 || !reflect.DeepEqual(pdfsOf(t, doc), map[string]any{"listed": 2.0, "downloaded": 2.0, "unchanged": 0.0, "removed": 0.0, "failed": 0.0}) {
		t.Fatalf("%v", doc)
	}
	if tree(t, d.notes) != before || srv.Count("/files/p") != 0 {
		t.Fatal("the dry run wrote or downloaded")
	}

	r = d.run("google", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	if doc["ok"] != true || doc["folder"] != d.googleFolder() || doc["listed"] != 1.0 || doc["exported"] != 1.0 ||
		!reflect.DeepEqual(pdfsOf(t, doc), map[string]any{"listed": 2.0, "downloaded": 2.0, "unchanged": 0.0, "removed": 0.0, "failed": 0.0}) {
		t.Fatalf("%v", doc)
	}
	for _, want := range []string{"idxr: syncing " + pdfFolder, "idxr: downloading 1 of 2: Paper.pdf", "idxr: downloading 2 of 2: Quarterly.pdf"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("standard error lacks %q: %s", want, r.stderr)
		}
	}
	files := d.pdfFiles()
	if !reflect.DeepEqual(files, []string{gdocs.PDFFileName("Paper.pdf", "p"), gdocs.PDFFileName("Quarterly.pdf", "q")}) {
		t.Fatalf("files %v", files)
	}
	if data, _ := os.ReadFile(filepath.Join(pdfFolder, files[0])); string(data) != "%PDF-1.4 the paper" {
		t.Fatalf("content %q", data)
	}

	// The status names both sources.
	r = d.run("google", "status")
	wantStatus(t, r, exitOK)
	for _, want := range []string{"documents   1\n", "pdf folder  " + pdfFolder + "\n", "pdfs        2\n", "pdf sync    20", "pdf error   none\n"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("status lacks %q:\n%s", want, r.stdout)
		}
	}
	r = d.run("google", "status", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleStatusKeys)
	pdfs := pdfsOf(t, doc)
	if doc["documents"] != 1.0 || pdfs["count"] != 2.0 || len(pdfs["last_sync"].(string)) != 20 || pdfs["last_error"] != "" {
		t.Fatalf("%v", doc)
	}

	// --no-pdfs leaves the folder, the state, and the files as they are,
	// and the object holds zero counts.
	srv.Remove("q")
	srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF-1.4 changed"))
	srv.Put(gdocstest.PDF("n", "New.pdf", "%PDF-1.4 new"))
	srv.Reset()
	pdfBefore := tree(t, pdfFolder)
	r = d.run("google", "sync", "--no-pdfs", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	if !reflect.DeepEqual(pdfsOf(t, doc), map[string]any{"listed": 0.0, "downloaded": 0.0, "unchanged": 0.0, "removed": 0.0, "failed": 0.0}) ||
		doc["unchanged"] != 1.0 {
		t.Fatalf("%v", doc)
	}
	if tree(t, pdfFolder) != pdfBefore {
		t.Fatal("--no-pdfs changed the PDF folder")
	}
	for _, q := range srv.Requests() {
		if strings.Contains(q.Query.Get("q"), "application/pdf") || q.Query.Get("alt") == "media" {
			t.Fatalf("--no-pdfs listed or downloaded PDFs: %v", q)
		}
	}
	r = d.run("google", "sync", "--no-pdfs")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stdout, "Drive PDFs") || strings.Contains(r.stderr, "Drive PDFs") {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}

	// A sync with the pass: one changed, one new, one removed.
	r = d.run("google", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	if !reflect.DeepEqual(pdfsOf(t, doc), map[string]any{"listed": 2.0, "downloaded": 2.0, "unchanged": 0.0, "removed": 1.0, "failed": 0.0}) {
		t.Fatalf("%v", doc)
	}

	// One PDF that fails is counted, reported, and does not fail the
	// command.
	srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF-1.4 changed again"))
	srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/p" && q.URL.Query().Get("alt") == "media" {
			gdocstest.Error(w, 403, "insufficientFilePermissions", "no")
			return true
		}
		return false
	}
	r = d.run("google", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	problems := doc["problems"].([]any)
	if doc["ok"] != true || pdfsOf(t, doc)["failed"] != 1.0 || len(problems) != 1 || !strings.Contains(problems[0].(string), "Paper.pdf") {
		t.Fatalf("%v", doc)
	}
	r = d.run("google", "status", "--json")
	doc = googleDoc(t, r.stdout, googleStatusKeys)
	if !strings.Contains(pdfsOf(t, doc)["last_error"].(string), "Paper.pdf") || doc["last_error"] != "" {
		t.Fatalf("%v", doc)
	}
}

// A side that cannot run fails the command, and the other side still runs
// and keeps its work.
func TestGoogleSidesAreIndependent(t *testing.T) {
	t.Run("the PDF side fails", func(t *testing.T) {
		d, srv := newGoogleDesk(t)
		d.grant(nil)
		srv.Put(gdoc("a", "Alpha", "one"))
		srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF paper"))
		if err := os.WriteFile(d.pdfFolder(), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := d.run("google", "sync")
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "Drive PDFs is not a folder") || !strings.HasPrefix(r.stdout, "Synced the Google Docs of") {
			t.Fatalf("%q %s", r.stdout, r.stderr)
		}
		if len(d.googleFiles()) != 1 {
			t.Fatal("the Docs work was not kept")
		}
		r = d.run("google", "sync", "--json")
		wantStatus(t, r, exitFailure)
		doc := googleDoc(t, r.stdout, googleSyncKeys)
		if doc["ok"] != false || !strings.Contains(doc["error"].(string), "Drive PDFs is not a folder") || doc["unchanged"] != 1.0 {
			t.Fatalf("%v", doc)
		}
		if data, _ := os.ReadFile(d.pdfFolder()); string(data) != "mine" {
			t.Fatal("the file was changed")
		}
		// --no-pdfs does not look at it.
		wantStatus(t, d.run("google", "sync", "--no-pdfs"), exitOK)
	})
	t.Run("the Docs side fails", func(t *testing.T) {
		d, srv := newGoogleDesk(t)
		d.grant(nil)
		srv.Put(gdoc("a", "Alpha", "one"))
		srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF paper"))
		if err := os.WriteFile(d.googleFolder(), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := d.run("google", "sync")
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "Google Docs is not a folder") || !strings.HasPrefix(r.stdout, "Synced the Drive PDFs of") {
			t.Fatalf("%q %s", r.stdout, r.stderr)
		}
		if len(d.pdfFiles()) != 1 {
			t.Fatal("the PDF work was not kept")
		}
	})
	t.Run("a listing fails on one side", func(t *testing.T) {
		d, srv := newGoogleDesk(t)
		d.grant(nil)
		srv.Put(gdoc("a", "Alpha", "one"))
		srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF paper"))
		srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
			if q.URL.Path == "/drive/v3/files" && strings.Contains(q.URL.Query().Get("q"), "application/pdf") {
				gdocstest.Error(w, 500, "backendError", "busy")
				return true
			}
			return false
		}
		r := d.run("google", "sync")
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The google sync of the Drive PDFs stopped: the Drive listing failed") || len(d.googleFiles()) != 1 {
			t.Fatalf("%q %s", r.stdout, r.stderr)
		}
	})
	t.Run("a refused grant stops both", func(t *testing.T) {
		d, srv := newGoogleDesk(t)
		d.grant(nil)
		srv.Refresh = "revoked"
		r := d.run("google", "sync")
		wantStatus(t, r, exitFailure)
		if strings.Count(r.stderr, "Google refused the stored grant") != 1 || exists(d.pdfFolder()) || exists(d.googleFolder()) {
			t.Fatalf("%s", r.stderr)
		}
	})
}

// The status of a damaged or a newer PDF state exits 1, says what to do,
// and changes nothing.
func TestGoogleStatusOfABadPDFState(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF paper"))
	wantStatus(t, d.run("google", "sync"), exitOK)
	state := filepath.Join(d.pdfFolder(), gdocs.PDFStateFile)
	good, _ := os.ReadFile(state)

	if err := os.WriteFile(state, []byte("garbage "+gdocstest.RefreshToken), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, d.pdfFolder())
	r := d.run("google", "status")
	wantStatus(t, r, exitFailure)
	noSecret(t, r)
	if !strings.Contains(r.stderr, "The Drive PDFs state is damaged") || !strings.Contains(r.stderr, "The next idxr google sync moves it aside") {
		t.Fatalf("%s", r.stderr)
	}
	if tree(t, d.pdfFolder()) != before {
		t.Fatal("status changed the folder")
	}
	r = d.run("google", "sync")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "The Drive PDFs state could not be read and was moved to .idxr-drive-pdfs.db.damaged-") ||
		!strings.Contains(r.stdout, "1 PDF file was found and kept") {
		t.Fatalf("%q %s", r.stdout, r.stderr)
	}

	// A newer state.
	os.WriteFile(state, good, 0o600)
	db, err := sql.Open("sqlite", state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = '42' WHERE key = 'version'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before = tree(t, d.pdfFolder())
	r = d.run("google", "status", "--json")
	wantStatus(t, r, exitFailure)
	doc := googleDoc(t, r.stdout, googleStatusKeys)
	if !strings.Contains(doc["error"].(string), "has version 42") || !strings.Contains(doc["error"].(string), "Nothing was changed") {
		t.Fatalf("%v", doc)
	}
	r = d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "Drive PDFs state") || !strings.Contains(r.stderr, "has version 42") {
		t.Fatalf("%s", r.stderr)
	}
	if tree(t, d.pdfFolder()) != before {
		t.Fatal("a newer state was changed")
	}
}

// A PDF folder copied from another account names its own folder.
func TestGoogleRefusesAnotherAccountsPDFs(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	srv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF paper"))
	wantStatus(t, d.run("google", "sync"), exitOK)
	files := d.pdfFiles()
	os.RemoveAll(d.googleFolder())
	srv.Email = "other@gmail.com"
	srv.Remove("p")
	wantStatus(t, d.setup(), exitOK)
	r := d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The PDFs in this folder were copied from person@gmail.com, and the configured account is other@gmail.com") ||
		!strings.Contains(r.stderr, "Move the Drive PDFs folder away") {
		t.Fatalf("%s", r.stderr)
	}
	if !reflect.DeepEqual(d.pdfFiles(), files) {
		t.Fatalf("files %v", d.pdfFiles())
	}
}

// The indexer reads a PDF of Drive PDFs page by page, skips the hidden
// state, and an answer cites it in place.
func TestIndexReadsTheDrivePDFs(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is not installed")
	}
	d, gsrv := newGoogleDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Fewer than fifty thousand passages ", "[1].\n"} }
	d.grant(localChat(srv))
	os.Remove(filepath.Join(d.notes, "scan.pdf"))
	paper, err := os.ReadFile("../../testdata/notes/paper.pdf")
	if err != nil {
		t.Fatal(err)
	}
	p := gdocstest.PDF("paper", "Retrieval Notes.pdf", string(paper))
	gsrv.Put(p)
	wantStatus(t, d.run("google", "sync"), exitOK)
	for _, name := range []string{gdocs.PDFStateFile + "-journal", ".idxr-drive-pdfs.db.damaged-20261210T090000Z", ".tmp-0123456789abcdef"} {
		if err := os.WriteFile(filepath.Join(d.pdfFolder(), name), paper, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, d.pdfFolder())

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["files"] != 3.0 || len(doc["problems"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	_, file := index.Location(d.cache, d.notes)
	store, err := index.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	files, err := store.Files()
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.ToSlash(filepath.Join(gdocs.PDFFolder, gdocs.PDFFileName("Retrieval Notes.pdf", "paper")))
	found := false
	for path := range files {
		if strings.Contains(path, ".idxr-drive-pdfs") || strings.Contains(path, ".tmp-") {
			t.Errorf("the index holds %s", path)
		}
		found = found || path == want
	}
	if !found {
		t.Fatalf("%s is not indexed: %v", want, files)
	}
	if after := tree(t, d.pdfFolder()); after != before {
		t.Fatal("indexing changed Drive PDFs")
	}
	r = d.runWith(invocation{ctx: context.Background()}, "ask", "when is a corpus small")
	if r.status != exitOK {
		t.Fatalf("ask: %d %s", r.status, r.stderr)
	}
	if !strings.Contains(r.stdout, "[1] "+want) {
		t.Fatalf("the answer does not cite the PDF: %s", r.stdout)
	}
}
