package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func (b *bench) fetcher() *fetcher {
	f := newFetcher(b.opts)
	b.t.Cleanup(f.close)
	return f
}

func mustPage(t *testing.T, f *fetcher, u string) fetched {
	t.Helper()
	got, err := f.page(ctx, u, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// --- the URL rules ---

func TestNormalizeURL(t *testing.T) {
	good := map[string]string{
		"https://Example.COM":                 "https://example.com/",
		"HTTP://example.com:80/a#frag":        "http://example.com/a",
		"https://example.com:443/a?b=1#x":     "https://example.com/a?b=1",
		"https://example.com:8443/a":          "https://example.com:8443/a",
		"  https://example.com/a b ":          "",
		"https://example.com/caf%C3%A9":       "https://example.com/caf%C3%A9",
		"https://example.com/a?q=x%20y&z=%22": "https://example.com/a?q=x%20y&z=%22",
		"http://[2001:DB8::1]:8080/x":         "http://[2001:db8::1]:8080/x",
	}
	for in, want := range good {
		got, err := NormalizeURL(in)
		if want == "" {
			if err == nil {
				t.Errorf("%q was accepted as %q", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
		// The form that is recorded is stable.
		if again, err := NormalizeURL(got); err != nil || again != got {
			t.Errorf("%q does not normalize to itself: %q %v", got, again, err)
		}
	}
	bad := []string{
		"", "   ", "example.com", "/a/b", "ftp://example.com/", "file:///etc/passwd", "javascript:alert(1)",
		"data:text/html,<p>x</p>", "mailto:a@example.com", "https://", "https:///path", "http:example.com",
		"https://user:pass@example.com/", "https://user@example.com/", "https://example.com:port/",
		"https://example.com:999999/", "https://exa mple.com/", "https://example.com/\x00", "https://example.com/a\nb",
		"https://example.com/\x1b[2J", "https://example.com/\u202e", "https://example.com\\@evil.example/",
		"https://" + strings.Repeat("a", MaxURLBytes) + ".example/", "\xff\xfe",
	}
	for _, in := range bad {
		if got, err := NormalizeURL(in); err == nil {
			t.Errorf("%q was accepted as %q", in, got)
		} else {
			var ue *URLError
			if !errors.As(err, &ue) {
				t.Errorf("%q: %T is not a URLError", in, err)
			}
		}
	}
}

func TestPublicAddr(t *testing.T) {
	public := []string{"93.184.216.34", "8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "2a00:1450:4001:81b::200e"}
	for _, a := range public {
		if !publicAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s is refused", a)
		}
	}
	private := []string{
		"127.0.0.1", "127.255.255.254", "0.0.0.0", "0.1.2.3", "10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "100.127.255.255", "192.0.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.1",
		"203.0.113.1", "224.0.0.1", "239.255.255.250", "240.0.0.1", "255.255.255.255",
		"::", "::1", "fe80::1", "fc00::1", "fd12:3456::1", "ff02::1", "fec0::1", "2001:db8::1", "100::1",
		// An IPv4 address carried in an IPv6 one names the same host.
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe",
		"2002:7f00:1::1", "2002:a9fe:a9fe::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2",
		"::127.0.0.1", "::a00:1", "::ffff:0:127.0.0.1", "::ffff:0:10.0.0.1",
	}
	for _, a := range private {
		if publicAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s is accepted", a)
		}
	}
	if publicAddr(netip.Addr{}) {
		t.Error("the zero address is accepted")
	}
}

// The transport of a real run does not connect to this machine, whatever
// name or redirect led there.
func TestGuardedTransportRefusesThisMachine(t *testing.T) {
	s := newSite(t)
	s.page("/secret", doc("Secret", "<p>internal</p>"))
	b := newBench(t)
	opts := b.opts
	opts.Transport = nil
	f := newFetcher(opts)
	defer f.close()
	for _, u := range []string{s.url("/secret"), strings.Replace(s.url("/secret"), "127.0.0.1", "localhost", 1)} {
		got, err := f.page(ctx, u, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if got.kind != fetchFailed || (!strings.Contains(got.reason, "not a public one") && !strings.Contains(got.reason, "robots.txt could not be fetched")) {
			t.Fatalf("%s: %+v", u, got)
		}
		if !strings.Contains(got.reason, "not a public one") {
			t.Fatalf("%s: the refusal does not say why: %s", u, got.reason)
		}
	}
	if n := len(s.asked()) + s.count("/robots.txt"); n != 0 {
		t.Fatalf("%d requests reached the server on this machine", n)
	}
	// No proxy is used: a proxy would connect past the check.
	if guardedTransport().Proxy != nil {
		t.Fatal("the guarded transport uses a proxy")
	}
}

func TestAddRefusesALocalURL(t *testing.T) {
	b := newBench(t)
	opts := b.opts
	opts.Transport = nil
	for _, u := range []string{
		"http://localhost/", "http://LOCALHOST:8080/x", "http://app.localhost/", "http://127.0.0.1:8080/", "http://[::1]/",
		"http://10.1.2.3/", "http://192.168.0.10/admin", "http://169.254.169.254/latest/meta-data/", "http://0.0.0.0/",
		"http://[::ffff:127.0.0.1]/", "http://localhost./",
	} {
		_, err := Add(ctx, opts, u)
		var ue *URLError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), "not public") {
			t.Errorf("%s: %v", u, err)
		}
	}
	if _, err := Add(ctx, opts, "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStatus(ctx, opts)
	if err != nil || len(st.Seeds) != 1 {
		t.Fatalf("%+v %v", st, err)
	}
}

// --- 2.1 the fetcher ---

func TestFetchAPage(t *testing.T) {
	s := newSite(t)
	s.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Thu, 10 Dec 2026 09:00:00 GMT")
		fmt.Fprint(w, "<p>hello</p>")
	})
	b := newBench(t)
	got := mustPage(t, b.fetcher(), s.url("/a"))
	if got.kind != fetchPage || got.final.String() != s.url("/a") || string(got.body) != "<p>hello</p>" ||
		got.etag != `"v1"` || got.lastModified != "Thu, 10 Dec 2026 09:00:00 GMT" || got.status != 200 {
		t.Fatalf("%+v", got)
	}
	s.mu.Lock()
	agents := append([]string{}, s.agents...)
	s.mu.Unlock()
	for _, a := range agents {
		if a != "idxr/test (+local archive)" {
			t.Fatalf("user agent %q", a)
		}
	}
	// A cookie a site sets is not kept: there is no jar.
	if b.fetcher().client.Jar != nil {
		t.Fatal("the client keeps cookies")
	}
}

func TestFetchFollowsRedirects(t *testing.T) {
	s := newSite(t)
	s.redirect("/old", "/mid?x=1#frag")
	s.redirect("/mid?x=1", s.url("/new"))
	s.page("/new", "<p>new</p>")
	b := newBench(t)
	got := mustPage(t, b.fetcher(), s.url("/old"))
	if got.kind != fetchPage || got.final.String() != s.url("/new") {
		t.Fatalf("%+v", got)
	}

	// Five redirects are followed; a sixth is not.
	for i := 0; i < 7; i++ {
		s.redirect(fmt.Sprintf("/hop%d", i), fmt.Sprintf("/hop%d", i+1))
	}
	s.page("/hop5", "<p>five</p>")
	if got := mustPage(t, b.fetcher(), s.url("/hop0")); got.kind != fetchPage || got.final.Path != "/hop5" {
		t.Fatalf("five redirects: %+v", got)
	}
	s.redirect("/hop5", "/hop6")
	s.page("/hop6", "<p>six</p>")
	got = mustPage(t, b.fetcher(), s.url("/hop0"))
	if got.kind != fetchFailed || !strings.Contains(got.reason, "redirects more than 5 times") {
		t.Fatalf("six redirects: %+v", got)
	}
	if s.count("/hop6") != 0 {
		t.Fatal("the sixth target was fetched")
	}

	// A loop ends at the limit.
	s.redirect("/loop", "/loop")
	if got := mustPage(t, b.fetcher(), s.url("/loop")); got.kind != fetchFailed {
		t.Fatalf("a loop: %+v", got)
	}
}

func TestFetchRefusesARedirectThatIsNotHTTP(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	for i, target := range []string{"file:///etc/passwd", "ftp://example.com/x", "javascript:alert(1)", "//user:pw@example.com/", "", "http://exa mple.com/"} {
		path := fmt.Sprintf("/r%d", i)
		s.handle(path, func(w http.ResponseWriter, r *http.Request) {
			if target != "" {
				w.Header().Set("Location", target)
			}
			w.WriteHeader(http.StatusFound)
		})
		got := mustPage(t, b.fetcher(), s.url(path))
		if got.kind != fetchFailed || got.reason == "" {
			t.Errorf("a redirect to %q: %+v", target, got)
		}
	}
}

func TestFetchRefusesWhatIsNotAPage(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	for ct, ok := range map[string]bool{
		"text/html":                             true,
		"text/html; charset=windows-1252":       true,
		"application/xhtml+xml":                 true,
		"TEXT/HTML":                             true,
		"application/pdf":                       false,
		"text/plain":                            false,
		"application/json":                      false,
		"image/png":                             false,
		"application/octet-stream":              false,
		"text/htmlx":                            false,
		"":                                      false,
		"multipart/x-mixed-replace; boundary=x": false,
	} {
		s.handle("/t", func(w http.ResponseWriter, r *http.Request) {
			w.Header()["Content-Type"] = []string{ct}
			if ct == "" {
				w.Header()["Content-Type"] = nil
			}
			fmt.Fprint(w, "<p>x</p>")
		})
		got := mustPage(t, b.fetcher(), s.url("/t"))
		if (got.kind == fetchPage) != ok {
			t.Errorf("content type %q: %+v", ct, got)
		}
		if !ok && !strings.Contains(got.reason, "not an HTML page") {
			t.Errorf("content type %q: %s", ct, got.reason)
		}
	}
	for code := range map[int]bool{204: true, 401: true, 403: true, 429: true, 500: true, 503: true, 418: true} {
		s.status("/s", code)
		got := mustPage(t, b.fetcher(), s.url("/s"))
		if got.kind != fetchFailed || got.status != code || !strings.Contains(got.reason, fmt.Sprint(code)) {
			t.Errorf("status %d: %+v", code, got)
		}
	}
	for _, code := range []int{404, 410} {
		s.status("/g", code)
		if got := mustPage(t, b.fetcher(), s.url("/g")); got.kind != fetchGone || got.status != code {
			t.Errorf("status %d: %+v", code, got)
		}
	}
}

func TestFetchStopsAtTheSize(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	b.opts.maxBody = 1000
	// The limit is on the bytes read: this response declares no length.
	s.handle("/big", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.(http.Flusher).Flush()
		for i := 0; i < 100; i++ {
			fmt.Fprint(w, strings.Repeat("x", 100))
		}
	})
	got := mustPage(t, b.fetcher(), s.url("/big"))
	if got.kind != fetchFailed || !strings.Contains(got.reason, "larger than 1000 bytes") || len(got.body) != 0 {
		t.Fatalf("%+v", got.reason)
	}
	// A declared length past the limit is refused before the body is read.
	s.handle("/declared", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Length", "5000")
		w.Write([]byte(strings.Repeat("y", 5000)))
	})
	if got := mustPage(t, b.fetcher(), s.url("/declared")); got.kind != fetchFailed || !strings.Contains(got.reason, "larger than") {
		t.Fatalf("%+v", got.reason)
	}
	// A page of exactly the limit is read.
	s.page("/fits", strings.Repeat("z", 1000))
	if got := mustPage(t, b.fetcher(), s.url("/fits")); got.kind != fetchPage || len(got.body) != 1000 {
		t.Fatalf("%+v", got.reason)
	}
	// The real limit is 5 MiB.
	if f := newFetcher(Options{}); f.maxBody != 5<<20 || f.tooLarge() != "it is larger than 5 MiB" || f.timeout != 30*time.Second {
		t.Fatalf("limits: %d %v", f.maxBody, f.timeout)
	}
}

// A compressed body is limited by what it expands to.
func TestFetchLimitsADecompressedBody(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	b.opts.maxBody = 10_000
	s.handle("/bomb", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Error("the request does not accept gzip")
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(gzipOf(strings.Repeat("a", 1_000_000)))
	})
	got := mustPage(t, b.fetcher(), s.url("/bomb"))
	if got.kind != fetchFailed || !strings.Contains(got.reason, "larger than") {
		t.Fatalf("%+v", got.reason)
	}
}

func TestFetchTimesOut(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	b.opts.timeout = 150 * time.Millisecond
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s.handle("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	// A body that never ends is cut by the same limit.
	s.handle("/drip", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		for {
			if _, err := fmt.Fprint(w, "<p>x</p>"); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-time.After(20 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	})
	for _, path := range []string{"/slow", "/drip"} {
		start := time.Now()
		got := mustPage(t, b.fetcher(), s.url(path))
		if got.kind != fetchFailed || !strings.Contains(got.reason, "took longer than") {
			t.Fatalf("%s: %+v", path, got.reason)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%s: the timeout did not stop the fetch", path)
		}
	}
}

func TestFetchIsInterrupted(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	s.handle("/slow", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	cctx, cancel := contextWithCancel()
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	_, err := b.fetcher().page(cctx, s.url("/slow"), "", "")
	if err == nil || cctx.Err() == nil {
		t.Fatalf("an interrupted fetch returned %v", err)
	}
}

func TestFetchRecordsOnlyUsableValidators(t *testing.T) {
	s := newSite(t)
	b := newBench(t)
	s.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("ETag", strings.Repeat("e", 600))
		w.Header().Set("Last-Modified", "café")
		fmt.Fprint(w, "<p>x</p>")
	})
	got := mustPage(t, b.fetcher(), s.url("/a"))
	if got.etag != "" || got.lastModified != "" {
		t.Fatalf("validators %q %q", got.etag, got.lastModified)
	}
	// A validator from an edited state that could not be a header is not
	// sent, so it cannot add a header to the request.
	var seen http.Header
	s.handle("/b", func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<p>x</p>")
	})
	got, err := b.fetcher().page(ctx, s.url("/b"), "x\r\nX-Injected: 1", "y\nz")
	if err != nil || got.kind != fetchPage {
		t.Fatal(got, err)
	}
	if seen.Get("If-None-Match") != "" || seen.Get("If-Modified-Since") != "" || seen.Get("X-Injected") != "" {
		t.Fatalf("headers %v", seen)
	}
}

// What one site sent to recognise its page is not sent to another site a
// redirect leads to.
func TestValidatorsStayWithTheirHost(t *testing.T) {
	a, c := newSite(t), newSite(t)
	var seen http.Header
	c.handle("/x", func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<p>x</p>")
	})
	a.redirect("/go", c.url("/x"))
	b := newBench(t)
	got, err := b.fetcher().page(ctx, a.url("/go"), `"private-tag"`, "Thu, 10 Dec 2026 09:00:00 GMT")
	if err != nil || got.kind != fetchPage {
		t.Fatal(got, err)
	}
	if seen.Get("If-None-Match") != "" || seen.Get("If-Modified-Since") != "" || seen.Get("Referer") != "" || seen.Get("Cookie") != "" {
		t.Fatalf("the other host was sent %v", seen)
	}
}

// --- 2.2 robots.txt ---

func TestRobotsStatuses(t *testing.T) {
	cases := []struct {
		status  int
		fetched bool
		reason  string
	}{
		{404, true, ""},
		{410, true, ""},
		{400, true, ""},
		{401, false, "not permission"},
		{403, false, "not permission"},
		{500, false, "skipped for this run"},
		{503, false, "skipped for this run"},
		{429, false, "skipped for this run"},
	}
	for _, c := range cases {
		s := newSite(t)
		s.status("/robots.txt", c.status)
		s.page("/a", "<p>a</p>")
		s.page("/b", "<p>b</p>")
		b := newBench(t)
		f := b.fetcher()
		for _, path := range []string{"/a", "/b"} {
			got := mustPage(t, f, s.url(path))
			if (got.kind == fetchPage) != c.fetched {
				t.Errorf("robots %d, %s: %+v", c.status, path, got)
			}
			if !c.fetched && !strings.Contains(got.reason, c.reason) {
				t.Errorf("robots %d: %s", c.status, got.reason)
			}
		}
		// One fetch per host per run, and nothing else from a refused host.
		if n := s.count("/robots.txt"); n != 1 {
			t.Errorf("robots %d: fetched %d times", c.status, n)
		}
		if n := len(s.asked()); (n == 2) != c.fetched || (n == 0) == c.fetched {
			t.Errorf("robots %d: %d pages asked for", c.status, n)
		}
	}
}

func TestRobotsHostThatCannotBeReachedIsSkipped(t *testing.T) {
	s := newSite(t)
	dead := s.srv.URL
	s.srv.Close()
	b := newBench(t)
	f := b.fetcher()
	for i := 0; i < 2; i++ {
		got := mustPage(t, f, dead+"/a")
		if got.kind != fetchFailed || !strings.Contains(got.reason, "robots.txt could not be fetched") {
			t.Fatalf("%+v", got)
		}
	}
}

func TestRobotsRules(t *testing.T) {
	text := `
# a comment
User-agent: *
Disallow: /private/
Allow: /private/open/
Disallow: /*.json$
Disallow: /search?q=
Crawl-delay: 3

User-agent: other
User-agent: bot
Disallow: /
`
	r := parseRobots([]byte(text))
	cases := map[string]bool{
		"/":                     true,
		"/public":               true,
		"/private/":             false,
		"/private/x":            false,
		"/private/open/":        true, // the longest match wins
		"/private/open/x":       true,
		"/data.json":            false,
		"/data.json?x":          true, // $ ends the match
		"/a/b/data.json":        false,
		"/search?q=x":           false,
		"/search?other":         true,
		"/privateer":            true,
		"/private":              true,
		"/%70rivate/x":          false, // an encoded letter is the letter
		"/%50rivate/x":          true,
		"/private%2Fx":          true, // an encoded slash is not a slash
		"/private/open/../x":    true,
		"/private/x?open":       false,
		"/x.jsonp":              true,
		"/x.json.bak":           true,
		"/deep/x.json":          false,
		"/private/open":         false,
		"/private/opening/":     false,
		"/PRIVATE/x":            true,
		"/search?Q=x":           true,
		"/search":               true,
		"/a/private/x":          true,
		"/x?y=/private/":        true,
		"/x.json?":              false,
		"/private/open/x.json":  true, // /private/open/ is longer than /*.json$
		"/private/open/x.jsonx": true,
	}
	for path, want := range cases {
		u, err := url.Parse("https://example.com" + path)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.allowed(u); got != want {
			t.Errorf("%s: allowed %v, want %v", path, got, want)
		}
	}
	if r.delay != 3*time.Second {
		t.Fatalf("delay %v", r.delay)
	}
}

// TestRobotsRuleBudgetIsPerGroup covers a robots.txt that names another
// crawler first with more rules than the cap. The group for this tool must
// still apply, and a group that is itself too large must refuse the host
// rather than allow everything.
func TestRobotsRuleBudgetIsPerGroup(t *testing.T) {
	u := func(p string) *url.URL { x, _ := url.Parse("https://example.com" + p); return x }
	var b strings.Builder
	b.WriteString("User-agent: someotherbot\n")
	for i := 0; i < 3*maxRobotsRules; i++ {
		fmt.Fprintf(&b, "Disallow: /x%d\n", i)
	}
	b.WriteString("\nUser-agent: *\nDisallow: /private/\n")
	r := parseRobots([]byte(b.String()))
	if r.refused != "" {
		t.Fatalf("the other crawler's rules refused the host: %q", r.refused)
	}
	if r.allowed(u("/private/secret")) || !r.allowed(u("/public")) {
		t.Fatalf("the * group was starved: %+v", r)
	}

	// A group for this tool that is over the cap is refused, not applied
	// as if it held no rules.
	b.Reset()
	b.WriteString("User-agent: *\n")
	for i := 0; i < 3*maxRobotsRules; i++ {
		fmt.Fprintf(&b, "Disallow: /p%d\n", i)
	}
	r = parseRobots([]byte(b.String()))
	if len(r.rules) != maxRobotsRules {
		t.Fatalf("%d rules kept", len(r.rules))
	}
	if r.refused == "" {
		t.Fatal("a group over the cap was applied instead of refused")
	}
}

func TestRobotsGroups(t *testing.T) {
	u := func(p string) *url.URL { x, _ := url.Parse("https://example.com" + p); return x }
	// The idxr group is taken when there is one, whatever * says.
	r := parseRobots([]byte("User-agent: *\nDisallow: /\n\nUser-agent: IDXR\nDisallow: /no\nCrawl-delay: 2\n"))
	if !r.allowed(u("/yes")) || r.allowed(u("/no")) || r.delay != 2*time.Second {
		t.Fatalf("the idxr group: %+v", r)
	}
	// With no idxr group the * group applies.
	r = parseRobots([]byte("User-agent: googlebot\nDisallow: /\n\nUser-agent: *\nDisallow: /no\n"))
	if !r.allowed(u("/yes")) || r.allowed(u("/no")) {
		t.Fatalf("the * group: %+v", r)
	}
	// A version after the token, and several agents on one group.
	r = parseRobots([]byte("User-agent: a\nUser-agent: idxr/1.0\nUser-agent: b\nDisallow: /no\n"))
	if r.allowed(u("/no")) {
		t.Fatal("a group that names idxr among others was not taken")
	}
	// Two groups for one agent are one.
	r = parseRobots([]byte("User-agent: *\nDisallow: /a\n\nUser-agent: *\nDisallow: /b\n"))
	if r.allowed(u("/a")) || r.allowed(u("/b")) {
		t.Fatal("two * groups were not merged")
	}
	// An Allow and a Disallow of one length: allowed. An empty Disallow
	// allows everything. Rules before any User-agent belong to nobody.
	r = parseRobots([]byte("Disallow: /\nUser-agent: *\nDisallow:\nDisallow: /x\nAllow: /x\n"))
	if !r.allowed(u("/x")) || !r.allowed(u("/anything")) {
		t.Fatal("ties and empty rules")
	}
	// Nothing for this tool: everything is allowed.
	for _, text := range []string{"", "nonsense", "User-agent: other\nDisallow: /\n", "\xff\xfe\x00", "<html>not found</html>"} {
		if r := parseRobots([]byte(text)); !r.allowed(u("/a")) || r.delay != 0 {
			t.Errorf("%q: %+v", text, r)
		}
	}
	// A byte order mark and a CRLF file are read.
	r = parseRobots([]byte("\ufeffUser-agent: *\r\nDisallow: /no\r\n"))
	if r.allowed(u("/no")) {
		t.Fatal("a file with a byte order mark and CRLF was not read")
	}
}

func TestRobotsCrawlDelay(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"Crawl-delay: 2":     2 * time.Second,
		"Crawl-delay: 0.5":   500 * time.Millisecond,
		"Crawl-delay: 10":    10 * time.Second,
		"Crawl-delay: 11":    10 * time.Second, // capped
		"Crawl-delay: 86400": 10 * time.Second,
		"Crawl-delay: 1e99":  10 * time.Second,
		"Crawl-delay: -5":    0,
		"Crawl-delay: 0":     0,
		"Crawl-delay: soon":  0,
		"Crawl-delay: NaN":   0,
		"Crawl-delay: +Inf":  10 * time.Second,
	} {
		if r := parseRobots([]byte("User-agent: *\n" + text + "\n")); r.delay != want {
			t.Errorf("%q: %v, want %v", text, r.delay, want)
		}
	}
}

func TestRobotsMatchIsLinear(t *testing.T) {
	// A pattern of many wildcards against a long path that almost matches.
	pattern := strings.Repeat("*a", 2000) + "b"
	target := "/" + strings.Repeat("a", 20000)
	start := time.Now()
	for i := 0; i < 50; i++ {
		if robotsMatch(pattern, target) {
			t.Fatal("the pattern matched")
		}
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("the match took %v", d)
	}
	// A file of very many rules keeps a bounded number.
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	for i := 0; i < 3*maxRobotsRules; i++ {
		fmt.Fprintf(&b, "Disallow: /p%d\n", i)
	}
	if r := parseRobots([]byte(b.String())); len(r.rules) != maxRobotsRules {
		t.Fatalf("%d rules kept", len(r.rules))
	}
}

func TestWaitBetweenRequests(t *testing.T) {
	s := newSite(t)
	s.page("/a", "<p>a</p>")
	s.page("/b", "<p>b</p>")
	b := newBench(t)
	f := b.fetcher()
	mustPage(t, f, s.url("/a"))
	// robots.txt was the first request to the host; the page waited.
	if len(b.waits) != 1 || b.waits[0] != time.Second {
		t.Fatalf("waits %v", b.waits)
	}
	mustPage(t, f, s.url("/b"))
	if len(b.waits) != 2 || b.waits[1] != time.Second {
		t.Fatalf("waits %v", b.waits)
	}

	// The site's delay is obeyed, up to ten seconds.
	for text, want := range map[string]time.Duration{"Crawl-delay: 4": 4 * time.Second, "Crawl-delay: 99": 10 * time.Second} {
		s2 := newSite(t)
		s2.robots("User-agent: *\n" + text + "\n")
		s2.page("/a", "<p>a</p>")
		s2.redirect("/r", "/a")
		b2 := newBench(t)
		mustPage(t, b2.fetcher(), s2.url("/r"))
		// The redirect target waits as every request does.
		if len(b2.waits) != 2 || b2.waits[0] != want || b2.waits[1] != want {
			t.Fatalf("%s: waits %v", text, b2.waits)
		}
	}
}

func TestRobotsAppliesToARedirectTarget(t *testing.T) {
	s := newSite(t)
	s.robots("User-agent: *\nDisallow: /closed/\n")
	s.redirect("/open", "/closed/page")
	s.page("/closed/page", "<p>closed</p>")
	b := newBench(t)
	got := mustPage(t, b.fetcher(), s.url("/open"))
	if got.kind != fetchFailed || !strings.Contains(got.reason, "robots.txt disallows it for the redirect target") ||
		!strings.Contains(got.reason, "/closed/page") {
		t.Fatalf("%+v", got)
	}
	if s.count("/closed/page") != 0 {
		t.Fatal("the disallowed target was fetched")
	}
	if got := mustPage(t, b.fetcher(), s.url("/closed/page")); got.kind != fetchFailed || got.reason != "robots.txt disallows it" {
		t.Fatalf("%+v", got)
	}
}

// A redirect to another host reads that host's robots.txt.
func TestRobotsOfARedirectTargetOnAnotherHost(t *testing.T) {
	a, c := newSite(t), newSite(t)
	c.robots("User-agent: *\nDisallow: /\n")
	c.page("/x", "<p>x</p>")
	a.redirect("/go", c.url("/x"))
	b := newBench(t)
	got := mustPage(t, b.fetcher(), a.url("/go"))
	if got.kind != fetchFailed || !strings.Contains(got.reason, "robots.txt disallows it") {
		t.Fatalf("%+v", got)
	}
	if c.count("/x") != 0 || c.count("/robots.txt") != 1 {
		t.Fatalf("the other host: %v", c.hits)
	}
}

func TestRobotsItselfRedirects(t *testing.T) {
	s := newSite(t)
	s.redirect("/robots.txt", "/real-robots.txt")
	s.handle("/real-robots.txt", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "User-agent: *\nDisallow: /no\n") })
	s.page("/no", "<p>no</p>")
	s.page("/yes", "<p>yes</p>")
	b := newBench(t)
	f := b.fetcher()
	if got := mustPage(t, f, s.url("/no")); got.kind != fetchFailed {
		t.Fatalf("%+v", got)
	}
	if got := mustPage(t, f, s.url("/yes")); got.kind != fetchPage {
		t.Fatalf("%+v", got)
	}
	// A robots.txt that only redirects in a circle is one that is not there.
	s2 := newSite(t)
	s2.redirect("/robots.txt", "/robots.txt")
	s2.page("/a", "<p>a</p>")
	b2 := newBench(t)
	if got := mustPage(t, b2.fetcher(), s2.url("/a")); got.kind != fetchPage {
		t.Fatalf("%+v", got)
	}
	if n := s2.count("/robots.txt"); n != MaxRedirects+1 {
		t.Fatalf("robots.txt was asked for %d times", n)
	}
}

func TestConditionalRequest(t *testing.T) {
	s := newSite(t)
	s.handle("/a", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` && r.Header.Get("If-Modified-Since") == "Thu, 10 Dec 2026 09:00:00 GMT" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<p>a</p>")
	})
	b := newBench(t)
	got, err := b.fetcher().page(ctx, s.url("/a"), `"v1"`, "Thu, 10 Dec 2026 09:00:00 GMT")
	if err != nil || got.kind != fetchNotModified || got.final.String() != s.url("/a") {
		t.Fatalf("%+v %v", got, err)
	}
	if got := mustPage(t, b.fetcher(), s.url("/a")); got.kind != fetchPage {
		t.Fatalf("%+v", got)
	}
}
