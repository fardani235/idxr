package web

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// --- 4.1 the page files ---

func TestSlug(t *testing.T) {
	for title, want := range map[string]string{
		"Pricing":                       "pricing",
		"Café":                          "cafe",
		"CAFÉ au lait":                  "cafe-au-lait",
		"Ångström & Søren – Straße":     "angstrom-soren-strasse",
		"Łódź, Þór, Œuvre, Đà Nẵng":     "lodz-thor-oeuvre-da-nang",
		"  Hello,   World!  ":           "hello-world",
		"日本語のタイトル":                      "page",
		"Привет мир":                    "page",
		"🎉🎉":                            "page",
		"":                              "page",
		"---":                           "page",
		"日本語 2026 guide":                "2026-guide",
		"../../etc/passwd":              "etc-passwd",
		`..\..\windows\system32`:        "windows-system32",
		"a/b\\c:d*e?f\"g<h>i|j":         "a-b-c-d-e-f-g-h-i-j",
		"CON":                           "con",
		"name.with.dots.md":             "name-with-dots-md",
		"x\x00y\nz":                     "x-y-z",
		"e\u0301":                       "e",  // a letter and a combining accent
		"ﬁne ①":                         "ne", // a ligature is not an accent
		strings.Repeat("word ", 40):     strings.TrimSuffix(strings.Repeat("word-", 12), "-"),
		strings.Repeat("a", 59) + " bc": strings.Repeat("a", 59),
		strings.Repeat("é", 100):        strings.Repeat("e", 60),
	} {
		got := slug(title)
		if got != want {
			t.Errorf("slug(%q) = %q, want %q", title, got, want)
		}
		if len(got) > MaxSlugBytes || !regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`).MatchString(got) {
			t.Errorf("slug(%q) = %q is not a slug", title, got)
		}
	}
}

func TestFileName(t *testing.T) {
	a := fileName("Pricing", "https://example.com/a")
	b := fileName("Pricing", "https://example.com/b")
	if a == b {
		t.Fatal("two final URLs with one title have one name")
	}
	for _, name := range []string{a, b, fileName("Café", "https://example.com/c"), fileName("日本語", "https://example.com/d"),
		fileName("../../../etc/cron.d/x", "https://example.com/e"), fileName(strings.Repeat("x", 500), "https://example.com/f")} {
		if !generatedName.MatchString(name) || strings.ContainsAny(name, `/\`) || len(name) > MaxSlugBytes+12 {
			t.Errorf("%q is not a generated name", name)
		}
	}
	if !regexp.MustCompile(`^pricing-[0-9a-f]{8}\.md$`).MatchString(a) {
		t.Fatal(a)
	}
	if got := fileName("Café", "https://example.com/c"); !regexp.MustCompile(`^cafe-[0-9a-f]{8}\.md$`).MatchString(got) {
		t.Fatal(got)
	}
	if got := fileName("日本語", "https://example.com/d"); !regexp.MustCompile(`^page-[0-9a-f]{8}\.md$`).MatchString(got) {
		t.Fatal(got)
	}
	// The hash is of the URL, so a title change keeps it.
	if fileName("One", "https://example.com/a")[3:] != fileName("Two", "https://example.com/a")[3:] {
		t.Fatal("the hash moved with the title")
	}
	// Names that are not generated.
	for _, name := range []string{"note.md", "pricing.md", "pricing-0a1b2c3.md", "pricing-0A1B2C3D.md", "Pricing-0a1b2c3d.md",
		"-0a1b2c3d.md", "pricing-0a1b2c3d.MD", "pricing-0a1b2c3d.md.bak", "../pricing-0a1b2c3d.md", "a/pricing-0a1b2c3d.md",
		".pricing-0a1b2c3d.md", "pricing--0a1b2c3d.md", "pricing-0a1b2c3d.md\n", "0a1b2c3d.md", ""} {
		if generatedName.MatchString(name) {
			t.Errorf("%q is taken for a generated name", name)
		}
	}
}

func TestPageContentAndHeader(t *testing.T) {
	u := "https://example.com/pricing"
	data := pageContent("Pricing", u, "The plans.\n\n- one")
	if string(data) != "# Pricing\n\nSource: https://example.com/pricing\n\nThe plans.\n\n- one\n" {
		t.Fatalf("%q", data)
	}
	title, got, body, ok := parseHeader(data)
	if !ok || title != "Pricing" || got != u || body != "The plans.\n\n- one" {
		t.Fatalf("%q %q %q %v", title, got, body, ok)
	}
	// A title with characters Markdown acts on reads back as itself.
	odd := `C:\dir *bold* [x](y) <b> a_b _c_ &amp;`
	title, _, _, ok = parseHeader(pageContent(odd, u, "x"))
	if !ok || title != odd {
		t.Fatalf("%q %v", title, ok)
	}
	if strings.Contains(string(pageContent(odd, u, "x")[:40]), "[x](y)") {
		t.Fatal("the title is written as Markdown")
	}
	// A URL whose path would read as a link is written as text, and reads
	// back as the URL exactly.
	for _, hostile := range []string{
		"https://example.com/[x](javascript:alert(1))",
		"https://example.com/a?b=[1]&c=*&copy;=1&amp;x",
		"https://example.com/wiki/Go_(language)",
		"https://example.com/_next/__init__/*bold*",
		"http://[2001:db8::1]:8080/x",
	} {
		data := pageContent("T", hostile, "x")
		line := strings.Split(string(data), "\n")[2]
		if regexp.MustCompile(`(^|[^\\])\[[^\]]*\]\(`).MatchString(line) || regexp.MustCompile(`[^\\]&[a-z]+;`).MatchString(line) {
			t.Errorf("the Source line of %s reads as Markdown: %q", hostile, line)
		}
		if _, got, _, ok := parseHeader(data); !ok || got != hostile {
			t.Errorf("%s reads back as %q, %v", hostile, got, ok)
		}
	}
	for name, text := range map[string]string{
		"a note":          "# My note\n\nSome text.\n",
		"unescaped URL":   "# T\n\nSource: https://example.com/[x](javascript:alert(1))\n\nbody\n",
		"odd escapes":     "# T\n\nSource: https://example.com/\\a\n\nbody\n",
		"no source":       "# Title\n\nSourceless: https://example.com/\n\nbody\n",
		"not http":        "# Title\n\nSource: file:///etc/passwd\n\nbody\n",
		"not normalized":  "# Title\n\nSource: https://EXAMPLE.com/a#x\n\nbody\n",
		"credentials":     "# Title\n\nSource: https://u:p@example.com/\n\nbody\n",
		"no blank line":   "# Title\nSource: https://example.com/\n\nbody\n",
		"two title lines": "# Title\nmore\n\nSource: https://example.com/\n\nbody\n",
		"no title":        "# \n\nSource: https://example.com/\n\nbody\n",
		"second level":    "## Title\n\nSource: https://example.com/\n\nbody\n",
		"no body":         "# Title\n\nSource: https://example.com/\n",
		"empty":           "",
		"binary":          "\x00\x01\x02",
		"long title":      "# " + strings.Repeat("t", 300) + "\n\nSource: https://example.com/\n\nbody\n",
	} {
		if _, _, _, ok := parseHeader([]byte(text)); ok {
			t.Errorf("%s was read as a page file", name)
		}
	}
}

func TestFolderWritesOnlyGeneratedNames(t *testing.T) {
	dir := t.TempDir()
	f, err := openFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	outside := filepath.Join(filepath.Dir(dir), "outside.md")
	for _, name := range []string{"note.md", "../outside.md", outside, "sub/page-0a1b2c3d.md", ".idxr-web.db", "", "page-0a1b2c3d.md/x"} {
		if err := f.write(name, []byte("x")); err == nil {
			t.Errorf("wrote %q", name)
		}
		if err := f.remove(name); err == nil {
			t.Errorf("removed %q", name)
		}
	}
	if _, err := os.Lstat(outside); err == nil {
		t.Fatal("a file was written outside the folder")
	}
	name := "page-0a1b2c3d.md"
	if err := f.write(name, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(dir, name)); info.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", info.Mode())
		}
	}
	// A replacement goes through a temporary file and leaves none.
	if err := f.write(name, []byte("two")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, name)); string(data) != "two" {
		t.Fatalf("%q", data)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("a temporary file was left: %v", entries)
	}
	// A folder with a generated name is not removed.
	if err := os.Mkdir(filepath.Join(dir, "dir-0a1b2c3d.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.remove("dir-0a1b2c3d.md"); err == nil {
		t.Fatal("a folder was removed")
	}
	if err := f.remove("gone-0a1b2c3d.md"); err != nil {
		t.Fatalf("removing a file that is gone: %v", err)
	}
	if err := f.remove(name); err != nil {
		t.Fatal(err)
	}
}

func TestCleanTempsRemovesOnlyItsOwn(t *testing.T) {
	dir := t.TempDir()
	keep := []string{".tmp-notes", ".tmp-0123456789abcde", ".tmp-0123456789abcdef0", ".tmp-0123456789ABCDEF", "tmp-0123456789abcdef", ".hidden"}
	for _, name := range append([]string{".tmp-0123456789abcdef", ".tmp-fedcba9876543210"}, keep...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A folder with the name of a temporary file is not the tool's.
	if err := os.Mkdir(filepath.Join(dir, ".tmp-aaaaaaaaaaaaaaaa"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := openFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.cleanTemps(); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != len(keep)+1 {
		t.Fatalf("left %v", names)
	}
	for _, gone := range []string{".tmp-0123456789abcdef", ".tmp-fedcba9876543210"} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("%s was left", gone)
		}
	}
}

func TestFolderDoesNotFollowLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("# Secret\n\nSource: https://example.com/\n\nsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := fileName("Secret", "https://example.com/")
	if err := os.Symlink(outside, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	f, err := openFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.read(name); err == nil {
		t.Fatal("a link was read")
	}
	if _, _, err := f.stat(name); err == nil {
		t.Fatal("a link was taken for a page file")
	}
	// Removing the name removes the link, not what it points at.
	if err := f.remove(name); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(outside); err != nil || !strings.Contains(string(data), "secret") {
		t.Fatalf("the file outside the folder was touched: %v", err)
	}
	// Writing the name replaces a link, and the target stays as it was.
	if err := os.Symlink(outside, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if err := f.write(name, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(outside); !strings.Contains(string(data), "secret") {
		t.Fatal("the write went through the link")
	}
	if info, _ := os.Lstat(filepath.Join(dir, name)); !info.Mode().IsRegular() {
		t.Fatal("the page file is still a link")
	}
}
