package extract

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const fixtures = "../../testdata/notes"

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func rels(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Rel)
	}
	return out
}

// Task 2.1: the exact file list for the fixture tree.
func TestWalkFixtureTree(t *testing.T) {
	files, err := Walk(context.Background(), openRoot(t, fixtures))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"paper.pdf", "pricing.md", "projects/deploy.md", "projects/meeting.markdown", "scan.pdf", "tiny.md"}
	if got := rels(files); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	for _, f := range files {
		wantKind := KindMarkdown
		if strings.HasSuffix(f.Rel, ".pdf") {
			wantKind = KindPDF
		}
		if f.Kind != wantKind || f.Size <= 0 || f.ModTimeNS <= 0 {
			t.Fatalf("bad entry %+v", f)
		}
	}
}

func TestWalkSelectionRules(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write := func(base, rel string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"a.md", "b.pdf", "c.zip", ".hidden.md", "UPPER.MD", "Paper.PDF", "notes.markdown",
		"sub/deep/x.md", ".git/config.md", ".git/objects/y.md", "sub/.cache/z.md",
		"noext", "x.md.bak", "x.txt", "dir.md/inner.txt", "page.html", "Letter.DOCX", "book.epub",
		"old.doc", "page.htm", "sheet.xlsx", "x.text", "html", ".notes.txt",
	} {
		write(dir, rel)
	}
	write(outside, "secret.md")
	write(outside, "tree/inner.md")
	if runtime.GOOS != "windows" {
		// Links are never followed: not to a file outside the folder, not
		// to a directory outside it, and not to a file inside it.
		for link, target := range map[string]string{
			"link-out.md": filepath.Join(outside, "secret.md"),
			"link-dir":    filepath.Join(outside, "tree"),
			"link-in.md":  filepath.Join(dir, "a.md"),
			"loop":        dir,
		} {
			if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
				t.Fatal(err)
			}
		}
	}
	files, err := Walk(context.Background(), openRoot(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Letter.DOCX", "Paper.PDF", "UPPER.MD", "a.md", "b.pdf", "book.epub", "dir.md/inner.txt",
		"notes.markdown", "page.html", "sub/deep/x.md", "x.txt"}
	if got := rels(files); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	kinds := map[string]Kind{}
	for _, f := range files {
		kinds[f.Rel] = f.Kind
	}
	for rel, kind := range map[string]Kind{
		"a.md": KindMarkdown, "notes.markdown": KindMarkdown, "b.pdf": KindPDF, "x.txt": KindText,
		"page.html": KindHTML, "Letter.DOCX": KindDOCX, "book.epub": KindEPUB,
	} {
		if kinds[rel] != kind {
			t.Errorf("%s is kind %q, want %q", rel, kinds[rel], kind)
		}
	}
}

func TestWalkCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Walk(ctx, openRoot(t, fixtures)); err == nil {
		t.Fatal("cancelled walk returned no error")
	}
}
