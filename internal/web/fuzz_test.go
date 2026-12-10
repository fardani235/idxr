package web

import (
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

// Whatever a site sends, the reader ends, and what it writes is clean text
// whose only links are http or https.
func FuzzExtractPage(f *testing.F) {
	for _, seed := range []string{
		doc("Title", `<h1>Head</h1><p>Text with <a href="/a">a link</a> and <em>em</em>.</p><ul><li>one</li></ul>`),
		`<p>[x](javascript:alert(1)) ![y](data:x) <a href="javascript:alert(1)">z</a></p>`,
		`<table><tr><td>a|b</td></tr></table><pre>code</pre><blockquote>q</blockquote>`,
		"<title>\x1b]0;t\x07</title><p>\x1b[2J&#27;&amp;#27;\u202e</p>",
		`<a href="/a) [x](javascript:1">t</a><img src="x" alt="](javascript:1)">`,
		strings.Repeat("<div>", 600) + "deep",
		`<base href="javascript:1"><a href="x">y</a><a href="//host/p">z</a>`,
		"<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>",
		"\xff\xfe<\x00p\x00>",
		`<ol start="99999999999"><li>x</li></ol><svg><title>t</title></svg><math><mi>x</mi></math>`,
	} {
		f.Add([]byte(seed), "text/html; charset=utf-8")
	}
	page, _ := url.Parse("https://example.com/dir/page")
	f.Fuzz(func(t *testing.T, body []byte, contentType string) {
		if len(body) > 1<<16 {
			return
		}
		ex, reason := extractPage(body, contentType, page, 5000)
		if reason != "" {
			if ex.Body != "" || ex.Title != "" {
				t.Fatalf("a refused page has text: %q", reason)
			}
			return
		}
		if !utf8.ValidString(ex.Body) || !utf8.ValidString(ex.Title) {
			t.Fatal("the output is not valid UTF-8")
		}
		for _, r := range ex.Body {
			if r != '\n' && r != '\t' && droppedRune(r) {
				t.Fatalf("the body holds %U", r)
			}
		}
		if ex.Title == "" || ex.Title != oneLine(ex.Title, MaxTitleRunes) {
			t.Fatalf("the title is not one clean line: %q", ex.Title)
		}
		if strings.TrimSpace(ex.Body) == "" {
			t.Fatal("an empty body was accepted")
		}
		if len(ex.Body) > 8*len(body)+1024 {
			t.Fatalf("the body grew from %d to %d bytes", len(body), len(ex.Body))
		}
		for _, l := range ex.Links {
			u, err := url.Parse(l)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host != "example.com" || u.Fragment != "" || u.User != nil {
				t.Fatalf("a link to follow is %q", l)
			}
			if n, err := NormalizeURL(l); err != nil || n != l {
				t.Fatalf("a link to follow is not normalized: %q", l)
			}
		}
		// Outside code, every link target is http or https.
		if !strings.Contains(ex.Body, "`") {
			for rest := ex.Body; ; {
				i := strings.Index(rest, "](")
				if i < 0 {
					break
				}
				escaped := i > 0 && rest[i-1] == '\\' && (i < 2 || rest[i-2] != '\\')
				target := rest[i+2:]
				if !escaped && !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "http://") {
					t.Fatalf("a link that is not http: %q", rest[max(0, i-20):min(len(rest), i+40)])
				}
				rest = target
			}
		}
		// The page file reads back as what was written.
		name := fileName(ex.Title, page.String())
		if !generatedName.MatchString(name) {
			t.Fatalf("the name %q", name)
		}
		title, u, back, ok := parseHeader(pageContent(ex.Title, page.String(), ex.Body))
		if !ok || title != ex.Title || u != page.String() || back != strings.TrimSuffix(ex.Body, "\n") {
			t.Fatalf("the file does not read back: %v %q %q", ok, title, u)
		}
	})
}

func FuzzNormalizeURL(f *testing.F) {
	for _, seed := range []string{"https://example.com/a?b=c#d", "HTTP://EXAMPLE.com:80", "https://u:p@h/", "javascript:alert(1)",
		"https://example.com/[x](y)", "http://[::1]:80/", "https://example.com/a b", "//x", "https://%65xample.com/", "https://example.com/%zz"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		n, err := NormalizeURL(raw)
		if err != nil {
			return
		}
		u, perr := url.Parse(n)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" || len(n) > MaxURLBytes {
			t.Fatalf("%q normalized to %q", raw, n)
		}
		for i := 0; i < len(n); i++ {
			if !urlByte(n[i]) {
				t.Fatalf("%q holds the byte %q", n, n[i])
			}
		}
		if again, err := NormalizeURL(n); err != nil || again != n {
			t.Fatalf("%q is not stable: %q %v", n, again, err)
		}
		// The Source line of a page with this URL reads back as it.
		if _, got, _, ok := parseHeader(pageContent("T", n, "x")); !ok || got != n {
			t.Fatalf("%q reads back as %q, %v", n, got, ok)
		}
	})
}

func FuzzRobots(f *testing.F) {
	f.Add([]byte("User-agent: *\nDisallow: /a*b$\nAllow: /\nCrawl-delay: 2\n"), "/a/x/b?q=1")
	f.Add([]byte("User-agent: idxr\nDisallow: /%7Euser/*.php$\n"), "/~user/x.php")
	f.Add([]byte("\xef\xbb\xbfUser-agent:*\r\nDisallow:\r\n"), "/")
	f.Fuzz(func(t *testing.T, data []byte, path string) {
		if len(data) > 1<<14 || len(path) > 1<<10 {
			return
		}
		r := parseRobots(data)
		if r.delay < 0 || r.delay > MaxDelay || len(r.rules) > maxRobotsRules {
			t.Fatalf("delay %v, %d rules", r.delay, len(r.rules))
		}
		u, err := url.Parse("https://example.com/" + strings.TrimLeft(path, "/"))
		if err != nil {
			return
		}
		r.allowed(u)
	})
}
