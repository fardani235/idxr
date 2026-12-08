package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/session"
)

// browseTree makes a folder holding two visible directories, one hidden
// directory, a nested directory, a file, a link to a directory, and a
// dangling link.
func browseTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"alpha", "alpha/nested", "beta", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(filepath.Join(root, "alpha"), filepath.Join(root, "link"))
	_ = os.Symlink(filepath.Join(root, "absent"), filepath.Join(root, "broken"))
	return root
}

func rowIndex(t *testing.T, b *browseModel, name string) int {
	t.Helper()
	for i, r := range b.rows() {
		if r.name == name {
			return i
		}
	}
	t.Fatalf("no row %q in %v", name, b.rows())
	return -1
}

func TestBrowseListsDirectoriesOnly(t *testing.T) {
	root := browseTree(t)
	b := newBrowse(root)

	names := make([]string, 0, len(b.rows()))
	hidden := map[string]bool{}
	for _, r := range b.rows() {
		names = append(names, r.name)
		hidden[r.name] = r.hidden
	}
	want := []string{"Use this folder", "..", ".hidden", "alpha", "beta"}
	if _, err := os.Lstat(filepath.Join(root, "link")); err == nil {
		want = append(want, "link")
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("rows = %v, want %v", names, want)
	}
	if strings.Contains(strings.Join(names, " "), "file.txt") {
		t.Fatal("a file is listed")
	}
	if strings.Contains(strings.Join(names, " "), "broken") {
		t.Fatal("a dangling link is listed")
	}
	if !hidden[".hidden"] {
		t.Fatal("the hidden directory is not marked hidden")
	}
	if hidden["alpha"] {
		t.Fatal("a visible directory is marked hidden")
	}
}

func TestBrowseSanitizesNames(t *testing.T) {
	root := t.TempDir()
	name := "a\nb\tc\x1bd"
	if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
		t.Skipf("the file system refuses the name: %v", err)
	}
	b := newBrowse(root)
	for _, line := range b.render(80, 24, newTheme(true)) {
		if strings.ContainsAny(line, "\n\t") {
			t.Fatalf("a panel line holds a control character: %q", line)
		}
		if width(line) > 80 {
			t.Fatalf("a panel line is %d columns wide", width(line))
		}
	}
	found := false
	for _, r := range b.rows() {
		if r.name == name {
			found = true
		}
	}
	if !found {
		t.Fatal("the directory is not listed")
	}
}

func TestBrowseEntersDirectoriesAndResolvesLinks(t *testing.T) {
	root := browseTree(t)
	alpha, err := filepath.EvalSymlinks(filepath.Join(root, "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	b := newBrowse(root)
	enter := func(name string) {
		b.sel = rowIndex(t, b, name)
		if res, _ := b.update(key("enter")); res != browseContinue {
			t.Fatalf("enter on %q returned %v", name, res)
		}
	}
	up := func() { enter("..") }

	enter("alpha")
	if b.dir != alpha {
		t.Fatalf("dir = %q, want %q", b.dir, alpha)
	}
	up()
	if b.dir != root {
		t.Fatalf("after .., dir = %q, want %q", b.dir, root)
	}

	if _, err := os.Lstat(filepath.Join(root, "link")); err == nil {
		enter("link")
		if b.dir != alpha {
			t.Fatalf("a link was not resolved: dir = %q, want %q", b.dir, alpha)
		}
		up()
		if b.dir != root {
			t.Fatalf("a link looped: dir = %q, want %q", b.dir, root)
		}
	}
}

func TestBrowseChooseAndCancel(t *testing.T) {
	root := browseTree(t)
	b := newBrowse(root)
	res, path := b.update(key("enter")) // the first row chooses the current folder
	if res != browseChoose || path != b.dir {
		t.Fatalf("choose = %v, %q, want choose %q", res, path, b.dir)
	}

	b = newBrowse(root)
	if res, _ := b.update(key("esc")); res != browseCancel {
		t.Fatalf("esc returned %v", res)
	}
}

func TestBrowsePages(t *testing.T) {
	root := browseTree(t)
	for i := 0; i < 40; i++ {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("d%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b := newBrowse(root)
	b.render(80, 24, newTheme(true))
	page := b.page
	if page < 1 {
		t.Fatalf("page = %d", page)
	}
	b.sel = 0
	b.update(key("pgdown"))
	if b.sel != page {
		t.Fatalf("after a page down, sel = %d, want %d", b.sel, page)
	}
	b.update(key("pgup"))
	if b.sel != 0 {
		t.Fatalf("after a page up, sel = %d, want 0", b.sel)
	}
}

func TestBrowseStart(t *testing.T) {
	root := browseTree(t)
	t.Setenv("HOME", root)
	file := filepath.Join(root, "file.txt")
	for _, c := range []struct {
		name, in, want string
	}{
		{"home", "", root},
		{"current", root, root},
		{"file", file, root},
		{"missing", filepath.Join(root, "missing", "deeper"), root},
	} {
		if got := browseStart(c.in); got != c.want {
			t.Errorf("%s: start = %q, want %q", c.name, got, c.want)
		}
	}

	t.Setenv("HOME", "")
	if got := browseStart(""); got != string(filepath.Separator) {
		t.Fatalf("without a home directory, start = %q", got)
	}
	t.Setenv("HOME", filepath.Join(root, "missing-home"))
	if got := browseStart(""); got != string(filepath.Separator) {
		t.Fatalf("with a missing home, start = %q", got)
	}
	t.Setenv("HOME", file)
	if got := browseStart(""); got != string(filepath.Separator) {
		t.Fatalf("with a home that is a file, start = %q", got)
	}
}

func TestBrowseReportsAnUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any folder")
	}
	root := browseTree(t)
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })

	b := newBrowse(root)
	b.sel = rowIndex(t, b, "locked")
	b.update(key("enter"))
	if b.dir != root {
		t.Fatalf("an unreadable folder was entered: %q", b.dir)
	}
	if !strings.Contains(b.err, "Cannot read") {
		t.Fatalf("no error is shown: %q", b.err)
	}
}

func TestBrowseRenderFitsTheTerminal(t *testing.T) {
	root := browseTree(t)
	b := newBrowse(root)
	th := newTheme(true)

	for _, h := range []int{10, 24} {
		box := b.render(80, h, th)
		wantH := min(h-2, 24)
		if len(box) != wantH {
			t.Fatalf("height %d draws %d lines, want %d", h, len(box), wantH)
		}
		for _, line := range box {
			if width(line) > 80 {
				t.Fatalf("height %d draws a line %d columns wide", h, width(line))
			}
		}
		text := plain(strings.Join(box, "\n"))
		for _, want := range []string{"Choose a folder", "Use this folder", ".hidden", "esc cancel", "pgup/pgdn"} {
			if !strings.Contains(text, want) {
				t.Fatalf("height %d lacks %q:\n%s", h, want, text)
			}
		}
	}

	b.sel = 1 // the parent row: the footer then says "enter open"
	if text := plain(strings.Join(b.render(80, 24, th), "\n")); !strings.Contains(text, "enter open") {
		t.Fatalf("the parent row does not offer enter open:\n%s", text)
	}

	var base []string
	for i := 0; i < 20; i++ {
		base = append(base, strings.Repeat(" ", 80))
	}
	out := b.overlay(strings.Join(base, "\n"), 80, 20, th)
	lines := strings.Split(out, "\n")
	if len(lines) != 20 {
		t.Fatalf("the overlay has %d lines, want 20", len(lines))
	}
	for _, line := range lines {
		if width(line) > 80 {
			t.Fatalf("the overlay draws a line %d columns wide", width(line))
		}
	}
	if !strings.Contains(plain(out), "Choose a folder") {
		t.Fatal("the overlay does not hold the panel")
	}
}

// A long path keeps its last segments and starts with a mark.
func TestElideLeft(t *testing.T) {
	long := "/home/you/.local/share/idxr/mail/alice"
	got := elideLeft(long, 20)
	if width(got) > 20 {
		t.Fatalf("elideLeft = %q, %d columns wide", got, width(got))
	}
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "alice") {
		t.Fatalf("elideLeft = %q, want a mark and the last segment", got)
	}
	if elideLeft("short", 20) != "short" {
		t.Fatal("a short path was changed")
	}
}

// The browser only fills the folder field; the setup screen's own checks still
// decide whether that folder can be used, and confirming a bad one does not
// start indexing.
func TestChosenFolderKeepsTheSetupChecks(t *testing.T) {
	w := newWorld(t)
	w.write("a.md", "# A\n\nText.\n")
	if err := os.MkdirAll(w.cache, 0o755); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Dir(w.cfgPath)
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := newSetup(config.Default(), true, "")
	s.det = Detection{Done: true}
	s.check = func(folder string) error {
		_, err := session.CheckFolder(folder, w.cache, w.cfgPath, w.env.StateDir)
		return err
	}
	for _, c := range []struct{ name, folder, want string }{
		{"empty", "", "Enter the folder"},
		{"missing", filepath.Join(w.home, "absent"), "does not exist"},
		{"file", filepath.Join(w.notes, "a.md"), "not a folder"},
		{"cache", w.cache, w.cache},
		{"config", configDir, configDir},
	} {
		s.folder.SetValue(c.folder)
		got := strings.Join(s.problems(), " ")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: problems = %q, want %q", c.name, got, c.want)
		}
		s.row = rowConfirm
		if confirm, _ := s.update(key("enter")); confirm {
			t.Errorf("%s: a bad folder was confirmed, which starts indexing", c.name)
		}
		s.row = rowFolder
	}
}
