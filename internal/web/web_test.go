package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// site is a web site on this machine. A real run refuses to connect to it,
// so the tests give the sync a transport without the address check.
type site struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	hits     []string
	agents   []string

	active, peak atomic.Int32
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{t: t, handlers: map[string]http.HandlerFunc{}}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n := s.active.Add(1); n > s.peak.Load() {
			s.peak.Store(n)
		}
		defer s.active.Add(-1)
		key := r.URL.Path
		if r.URL.RawQuery != "" {
			key += "?" + r.URL.RawQuery
		}
		s.mu.Lock()
		s.hits = append(s.hits, key)
		s.agents = append(s.agents, r.UserAgent())
		h := s.handlers[key]
		s.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *site) url(path string) string { return s.srv.URL + path }

func (s *site) handle(path string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[path] = h
}

func (s *site) drop(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.handlers, path)
}

// page serves an HTML document at path.
func (s *site) page(path, doc string) {
	s.handle(path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, doc)
	})
}

func (s *site) status(path string, code int) {
	s.handle(path, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) })
}

func (s *site) redirect(path, to string) {
	s.handle(path, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusFound) })
}

func (s *site) robots(text string) {
	s.handle("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, text)
	})
}

// count is the number of requests for path so far.
func (s *site) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, h := range s.hits {
		if h == path {
			n++
		}
	}
	return n
}

// asked lists the paths requested so far, without robots.txt.
func (s *site) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, h := range s.hits {
		if h != "/robots.txt" {
			out = append(out, h)
		}
	}
	return out
}

func (s *site) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hits, s.agents = nil, nil
}

// doc is a page with a title and an article.
func doc(title, article string) string {
	return "<!doctype html><html><head><title>" + title + "</title></head><body>" +
		"<nav><a href=\"/menu\">Menu</a></nav><article>" + article + "</article>" +
		"<footer><a href=\"/legal\">Legal</a></footer></body></html>"
}

// bench is a workspace folder and the options of its runs.
type bench struct {
	t     *testing.T
	root  string
	waits []time.Duration
	clock time.Time
	opts  Options
}

func newBench(t *testing.T) *bench {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, root: root, clock: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
	// The tests reach only this machine: a URL of a real site fails at once.
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("the tests do not connect to %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	b.opts = Options{
		Root:      root,
		Version:   "test",
		Transport: transport,
		Wait:      func(d time.Duration) { b.waits = append(b.waits, d) },
		Now: func() time.Time {
			b.clock = b.clock.Add(time.Second)
			return b.clock
		},
	}
	return b
}

func (b *bench) web() string { return filepath.Join(b.root, Folder) }

func (b *bench) add(urls ...string) {
	b.t.Helper()
	for _, u := range urls {
		if _, err := Add(context.Background(), b.opts, u); err != nil {
			b.t.Fatalf("add %s: %v", u, err)
		}
	}
}

func (b *bench) sync() Result {
	b.t.Helper()
	res, err := Sync(context.Background(), b.opts)
	if err != nil {
		b.t.Fatalf("sync: %v", err)
	}
	return res
}

func (b *bench) dry() Result {
	b.t.Helper()
	opts := b.opts
	opts.DryRun = true
	res, err := Sync(context.Background(), opts)
	if err != nil {
		b.t.Fatalf("dry run: %v", err)
	}
	return res
}

// files lists the page files in Web: the entries that are not hidden.
func (b *bench) files() []string {
	b.t.Helper()
	entries, err := os.ReadDir(b.web())
	if err != nil && !os.IsNotExist(err) {
		b.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (b *bench) read(name string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.web(), name))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

// state opens the state as a run would, for a test to look inside.
func (b *bench) state() *state {
	b.t.Helper()
	st, err := openStateReadOnly(b.web())
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { st.Close() })
	return st
}

// tree lists every path under dir with its mode, size, and time.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		size := info.Size()
		if info.IsDir() {
			size = 0
		}
		out = append(out, fmt.Sprintf("%s %s %d %d", rel, info.Mode(), size, info.ModTime().UnixNano()))
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func has(lines []string, part string) bool {
	for _, l := range lines {
		if strings.Contains(l, part) {
			return true
		}
	}
	return false
}

func wantFiles(t *testing.T, b *bench, n int) []string {
	t.Helper()
	files := b.files()
	if len(files) != n {
		t.Fatalf("%d page files, want %d: %v", len(files), n, files)
	}
	return files
}

func gzipOf(text string) []byte {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Write([]byte(text))
	z.Close()
	return buf.Bytes()
}

func contextWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
