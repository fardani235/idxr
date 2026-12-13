package gdocs

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSlugAndFileName(t *testing.T) {
	for title, want := range map[string]string{
		"Quarterly Plan":          "quarterly-plan",
		"  --Hello,   World!--  ": "hello-world",
		"Ünïcödé Straße":          "unicode-strasse",
		"日本語":                     "doc",
		"":                        "doc",
		"../..":                   "doc",
		"a/b":                     "a-b",
		strings.Repeat("ab ", 50): strings.TrimSuffix(strings.Repeat("ab-", 20), "-"),
		"CON":                     "con",
	} {
		if got := slug(title); got != want {
			t.Errorf("slug(%q) = %q, want %q", title, got, want)
		}
		if name := fileName(title, "some-id"); !generatedName.MatchString(name) || !strings.HasSuffix(name, "-"+idHash("some-id")+".md") {
			t.Errorf("fileName(%q) = %q", title, name)
		}
	}
	// One title, two documents: two names. One document, one name.
	if fileName("Same", "id-1") == fileName("Same", "id-2") || fileName("Same", "id-1") != fileName("Same", "id-1") {
		t.Error("the name does not follow the document ID")
	}
	for _, bad := range []string{"../x-00000000.md", "x-0000000.md", "X-00000000.md", "x-00000000.MD", ".x-00000000.md", "x-00000000.md/",
		"-00000000.md", "x--y-00000000.md", "x-00000000.md\n", "x\x00-00000000.md"} {
		if generatedName.MatchString(bad) {
			t.Errorf("%q is taken for a generated name", bad)
		}
	}
}

func TestCleanLink(t *testing.T) {
	const id = "abc_DEF-123"
	// A docs.google.com address that is not this document's is not kept.
	for _, other := range []string{"https://docs.google.com/url?q=https://evil.example/", "https://docs.google.com/document/d/another/edit",
		"https://docs.google.com/a/example.com/document/d/abc_DEF-123/edit", "https://docs.google.com/document/d/abc_DEF-1234/edit"} {
		if got := cleanLink(other, id); got != canonicalLink(id) {
			t.Errorf("cleanLink(%q) = %q", other, got)
		}
	}
	for link, want := range map[string]string{
		"https://docs.google.com/document/d/abc_DEF-123/edit?usp=drivesdk": "https://docs.google.com/document/d/abc_DEF-123/edit?usp=drivesdk",
		"":                                    canonicalLink(id),
		"http://docs.google.com/document/d/x": canonicalLink(id),
		"https://docs.google.com.evil.example/document/d/x":       canonicalLink(id),
		"https://evil.example/https://docs.google.com/":           canonicalLink(id),
		"https://docs.google.com/document/d/x/edit\nFolder: /etc": canonicalLink(id),
		"https://docs.google.com/[x](javascript:alert(1))":        canonicalLink(id),
		"https://docs.google.com/a b":                             canonicalLink(id),
		"https://docs.google.com/a&amp;b":                         canonicalLink(id),
		"javascript:alert(1)":                                     canonicalLink(id),
		"https://docs.google.com/" + strings.Repeat("a", 4096):    canonicalLink(id),
	} {
		if got := cleanLink(link, id); got != want {
			t.Errorf("cleanLink(%q) = %q, want %q", link, got, want)
		}
	}
}

func TestCleanBody(t *testing.T) {
	blob := "[image1]: <data:image/png;base64," + strings.Repeat("QUJD", 1000) + ">"
	in := "\xef\xbb\xbf\n\nFirst\r\nSecond\rThird\x00\x1b[2J\x07 \tkept\n\n![][image1]\n\n[site]: https://example.com/data:x\n" + blob +
		"\n   [image2]: data:image/jpeg;base64,AAAA\nnot a definition: [x]: <data:text/plain,hi> tail\n\xff\n\n\n"
	want := "First\nSecond\nThird[2J \tkept\n\n![][image1]\n\n[site]: https://example.com/data:x\nnot a definition: [x]: <data:text/plain,hi> tail\n\uFFFD"
	if got := cleanBody([]byte(in)); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if cleanBody(nil) != "" || cleanBody([]byte("\n\n")) != "" {
		t.Error("an empty export is not empty")
	}
}

func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"  a \n\r\n b\tc\u2028d\u2029e\u0085f\u00a0g  ": "a b c d e f g",
		"x\x00\x1b\u202e\u200by":                        "xy",
		"\xffbad":                                       "bad",
		"":                                              "",
		"   ":                                           "",
	} {
		if got := oneLine(in, 100); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := oneLine(strings.Repeat("é", 500), 200); utf8.RuneCountInString(got) != 200 {
		t.Errorf("%d characters", utf8.RuneCountInString(got))
	}
	if got := oneLine("ab   cd", 3); got != "ab" {
		t.Errorf("%q", got)
	}
}

func TestRedact(t *testing.T) {
	const secret = "1//abc+def/ghi="
	text := "plain " + secret + ", in a query refresh_token=1%2F%2Fabc%2Bdef%2Fghi%3D, in a path /1%2F%2Fabc+def%2Fghi=/x"
	got := redact(text, "", secret)
	if strings.Contains(got, "abc") || strings.Count(got, "[redacted]") != 3 {
		t.Fatalf("%q", got)
	}
	if redact("nothing here", "", "") != "nothing here" {
		t.Error("an empty secret changed the text")
	}
}

// checkHeader is what every document file must satisfy, whatever the title,
// the link, and the folder path were.
func checkHeader(t *testing.T, title, link, path, body string) {
	t.Helper()
	title, path = cleanTitle(title), oneLine(path, MaxPathRunes)
	link = cleanLink(link, "the-id")
	body = cleanBody([]byte(body))
	data := docContent(title, link, path, body)
	if !utf8.Valid(data) {
		t.Fatalf("the file is not UTF-8: %q", data)
	}
	lines := strings.SplitN(string(data), "\n", 7)
	if len(lines) != 7 || !strings.HasPrefix(lines[0], "# ") || lines[1] != "" || !strings.HasPrefix(lines[2], drivePrefix) ||
		lines[3] != "" || !strings.HasPrefix(lines[4], folderPrefix) || lines[5] != "" {
		t.Fatalf("the header has another shape: %q", data)
	}
	if lines[6] != body+"\n" {
		t.Fatalf("the body is %q, want %q", lines[6], body+"\n")
	}
	for _, line := range []string{lines[0][2:], lines[4][len(folderPrefix):]} {
		for i, r := range line {
			if droppedRune(r) || r == '\n' || r == '\r' {
				t.Fatalf("the header line %q holds %U", line, r)
			}
			// Nothing that starts a link, an image, a tag, code, or
			// emphasis is left unescaped.
			if strings.ContainsRune("[]<>`*!&|#~:@", r) && (i == 0 || line[i-1] != '\\') {
				t.Fatalf("the header line %q has an unescaped %q", line, r)
			}
		}
	}
	gotTitle, gotLink, gotPath, ok := parseHeader(data)
	if !ok || gotTitle != shown(title) || gotLink != link || gotPath != path {
		t.Fatalf("read back %q %q %q %v, want %q %q %q", gotTitle, gotLink, gotPath, ok, shown(title), link, path)
	}
}

func TestHeaderRoundTrip(t *testing.T) {
	for _, c := range [][4]string{
		{"Plain", "https://docs.google.com/document/d/the-id/edit", "My Drive", "body"},
		{"", "", "", ""},
		{"a\nDrive: x\n\nFolder: y", "https://evil/\nFolder: z", "My Drive / a\n\n# b", "x\n\ny"},
		{`\[x](y) *b* _c_ a_b <i> & &amp; ! # ~ | ` + "`", "javascript:1", `C:\dir / [l](u)`, "[image]: <data:x>"},
		{"trailing \\", "", "path \\", "\\"},
		{"\\\\[", "", "\\_\\", ""},
		{"# heading", "", "> quote", ""},
		{"Pay at https://evil.example/login now, www.evil.example or WWW.x.example", "", "mail a@evil.example / ftp://x", ""},
		{"\u202egnp.exe", "", "\x1b]0;t\x07", "\x1b[2J"},
	} {
		checkHeader(t, c[0], c[1], c[2], c[3])
	}
}

func FuzzHeader(f *testing.F) {
	f.Add("Title", "https://docs.google.com/document/d/x/edit", "My Drive / A", "body")
	f.Add("a\nb", "x", "c\r\nd", "e\n\nf")
	f.Add(`\[x](y)`, "", `\\`, "[i]: <data:,>")
	f.Fuzz(func(t *testing.T, title, link, path, body string) {
		checkHeader(t, title, link, path, body)
		name := fileName(cleanTitle(title), "the-id")
		if !generatedName.MatchString(name) || len(name) > MaxSlugBytes+13 {
			t.Fatalf("the name %q", name)
		}
	})
}

// A bare address in a title is not one a renderer links.
func TestEscapeBreaksBareAddresses(t *testing.T) {
	const plain = "see https://evil.example/x, www.evil.example, WwW.e.example and a@evil.example; file.md is plain"
	got := escape(plain)
	want := `see https\://evil.example/x, www\.evil.example, WwW\.e.example and a\@evil.example; file.md is plain`
	if got != want {
		t.Fatalf("%q", got)
	}
	if unescape(got) != plain {
		t.Fatalf("%q", unescape(got))
	}
}
