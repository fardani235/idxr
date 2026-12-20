package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/httpapi"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

func TestMain(m *testing.M) {
	llm.StubRetryWaits()
	os.Exit(m.Run())
}

const testToken = "test-token-0123456789abcdefghijklmnopqrstuv"

// syncBuffer is a log that is read while the server writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// served is a running server on a desk.
type served struct {
	t    *testing.T
	desk *apitest.Desk
	svc  *api.Service
	base string // http://127.0.0.1:PORT
	host string // 127.0.0.1:PORT
	port string
	log  *syncBuffer
}

// serve starts the API of a service on a loopback port.
func serve(t *testing.T, d *apitest.Desk, svc *api.Service) *served {
	t.Helper()
	addr, err := httpapi.ResolveListen(context.Background(), httpapi.DefaultListen, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, bound, err := httpapi.Listen(addr)
	if err != nil {
		t.Fatal(err)
	}
	s := &served{t: t, desk: d, svc: svc, base: "http://" + bound.String(), host: bound.String(), port: fmt.Sprint(bound.Port()), log: &syncBuffer{}}
	ctx, cancel := context.WithCancel(context.Background())
	server := httpapi.NewServer(svc, testToken, bound.Port(), s.log).HTTPServer(ctx)
	go server.Serve(l)
	t.Cleanup(func() {
		cancel()
		server.Close()
	})
	return s
}

// start is a desk with a configuration, an index, and a running server.
func start(t *testing.T, fn func(*config.Config)) *served {
	t.Helper()
	d := apitest.New(t)
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	return serve(t, d, svc)
}

// reply is one response.
type reply struct {
	status int
	header http.Header
	body   string
}

// json reads the body as a JSON object.
func (r reply) json(t *testing.T) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(r.body), &v); err != nil {
		t.Fatalf("the body is not a JSON object: %v\n%s", err, r.body)
	}
	return v
}

// code is the code of an error document, and "" for another body.
func (r reply) code() string {
	var doc struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	json.Unmarshal([]byte(r.body), &doc)
	return doc.Error.Code
}

// request is one request with the token, unless edit changes it.
func (s *served) request(method, path, body string, edit func(*http.Request)) reply {
	s.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, s.base+path, rd)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if edit != nil {
		edit(req)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("%s %s: read the body: %v", method, path, err)
	}
	return reply{resp.StatusCode, resp.Header, string(data)}
}

func (s *served) get(path string) reply        { return s.request("GET", path, "", nil) }
func (s *served) post(path, body string) reply { return s.request("POST", path, body, nil) }
func (s *served) delete(path string) reply     { return s.request("DELETE", path, "", nil) }
func (s *served) want(r reply, status int, code string) reply {
	s.t.Helper()
	if r.status != status || r.code() != code {
		s.t.Fatalf("status %d code %q, want %d %q\n%s", r.status, r.code(), status, code, r.body)
	}
	if code != "" {
		// An error is the envelope: code, message, and details as an object.
		body, _ := r.json(s.t)["error"].(map[string]any)
		if _, ok := body["details"].(map[string]any); !ok || len(body) != 3 || body["message"] == "" {
			s.t.Fatalf("the error is not the envelope: %s", r.body)
		}
		if ct := r.header.Get("Content-Type"); ct != "application/json" {
			s.t.Fatalf("an error has the content type %q", ct)
		}
	}
	return r
}

// event is one server-sent event.
type event struct {
	name string
	data map[string]any
	raw  string
}

// events reads a stream to its end.
func readEvents(t *testing.T, r io.Reader) []event {
	t.Helper()
	var out []event
	var cur event
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			cur.raw = strings.TrimPrefix(line, "data: ")
			if err := json.Unmarshal([]byte(cur.raw), &cur.data); err != nil {
				t.Fatalf("event %s: data is not a JSON object: %v\n%s", cur.name, err, cur.raw)
			}
		case line == "":
			if cur.name != "" {
				out = append(out, cur)
			}
			cur = event{}
		default:
			t.Fatalf("a line that is not part of an event: %q", line)
		}
	}
	return out
}

func names(evs []event) string {
	var n []string
	for _, e := range evs {
		n = append(n, e.name)
	}
	return strings.Join(n, " ")
}

// stream posts a request and reads the events of its answer.
func (s *served) stream(method, path, body string) (reply, []event) {
	s.t.Helper()
	r := s.request(method, path, body, nil)
	if !strings.HasPrefix(r.header.Get("Content-Type"), "text/event-stream") {
		return r, nil
	}
	return r, readEvents(s.t, strings.NewReader(r.body))
}

// local-api-mcp 1.3, 2.1: the token, the Host check, and what a browser
// page is given.
func TestTokenAndHost(t *testing.T) {
	s := start(t, nil)

	// Health needs no token, and says what it is.
	r := s.request("GET", "/v1/health", "", func(q *http.Request) { q.Header.Del("Authorization") })
	if r.status != 200 || r.body != `{"status":"ok","api":"1","version":"test"}`+"\n" || r.header.Get("Content-Type") != "application/json" {
		t.Fatalf("health: %d %q", r.status, r.body)
	}
	// Everything else does.
	noToken := func(q *http.Request) { q.Header.Del("Authorization") }
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/v1/workspaces", ""}, {"GET", "/v1/models", ""}, {"GET", "/v1/filters", ""}, {"GET", "/v1/doctor", ""},
		{"POST", "/v1/search", `{"question":"pricing"}`}, {"POST", "/v1/ask", `{"question":"pricing"}`},
		{"POST", "/v1/citation", `{"path":"pricing.md","page":0}`}, {"POST", "/v1/estimate", `{}`},
		{"POST", "/v1/index", `{}`}, {"GET", "/v1/index/status", ""}, {"GET", "/v1/index/events", ""}, {"POST", "/v1/index/cancel", `{}`},
		{"GET", "/v1/sessions", ""}, {"GET", "/v1/sessions/20260101T000000-abcdef", ""}, {"GET", "/v1/sessions/20260101T000000-abcdef/markdown", ""},
		{"DELETE", "/v1/sessions/20260101T000000-abcdef", ""}, {"GET", "/v1/bookmarks", ""}, {"POST", "/v1/bookmarks", `{}`},
		{"DELETE", "/v1/bookmarks/20260101T000000-abcdef/1/0", ""}, {"GET", "/v1/nothing", ""}, {"POST", "/v1/health", ""}, {"GET", "/", ""},
	} {
		r := s.want(s.request(c.method, c.path, c.body, noToken), 401, "unauthorized")
		if r.header.Get("WWW-Authenticate") == "" {
			t.Fatalf("%s %s: no WWW-Authenticate header", c.method, c.path)
		}
	}
	wrong := []string{
		"Bearer wrong", "Bearer " + testToken + "x", "Bearer " + testToken[:len(testToken)-1], "Bearer", "Bearer ", testToken,
		"Basic " + testToken, "Token " + testToken, "Bearer " + strings.ToUpper(testToken), "bearer", "Bearer " + testToken + " extra",
	}
	for _, auth := range wrong {
		s.want(s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Header.Set("Authorization", auth) }), 401, "unauthorized")
	}
	// Two Authorization headers are not one token.
	s.want(s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Header.Add("Authorization", "Bearer "+testToken) }), 401, "unauthorized")
	// The token in a query or a cookie is not the token.
	s.want(s.request("GET", "/v1/workspaces?token="+testToken, "", noToken), 401, "unauthorized")
	s.want(s.request("GET", "/v1/workspaces", "", func(q *http.Request) {
		q.Header.Del("Authorization")
		q.Header.Set("Cookie", "token="+testToken)
	}), 401, "unauthorized")
	// The right token, and the scheme in any case.
	if r := s.get("/v1/workspaces"); r.status != 200 {
		t.Fatalf("with the token: %d %s", r.status, r.body)
	}
	if r := s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Header.Set("Authorization", "bearer "+testToken) }); r.status != 200 {
		t.Fatalf("with a lower-case scheme: %d", r.status)
	}

	// The Host check comes first: the three names with the bound port, and
	// nothing else, the health check included.
	for _, host := range []string{"127.0.0.1:" + s.port, "localhost:" + s.port, "LOCALHOST:" + s.port, "[::1]:" + s.port} {
		if r := s.request("GET", "/v1/health", "", func(q *http.Request) { q.Host = host }); r.status != 200 {
			t.Errorf("Host %s: %d", host, r.status)
		}
	}
	for _, host := range []string{
		"attacker.example", "attacker.example:" + s.port, "127.0.0.1", "localhost", "127.0.0.1:1", "localhost:80", "127.0.0.2:" + s.port,
		"127.0.0.1:" + s.port + ".attacker.example", "localhost." + ":" + s.port, "[::1]", "0.0.0.0:" + s.port, "127.0.0.1:" + s.port + "0",
		"x127.0.0.1:" + s.port,
	} {
		for _, path := range []string{"/v1/health", "/v1/workspaces"} {
			r := s.request("GET", path, "", func(q *http.Request) { q.Host = host })
			if r.status != 400 || r.code() != "bad_request" || strings.Contains(r.body, `"workspaces"`) || strings.Contains(r.body, `"status":"ok"`) {
				t.Errorf("Host %s on %s: %d %s", host, path, r.status, r.body)
			}
		}
	}
	// A wrong Host is refused before the token is looked at: the answer
	// does not say whether the token was right.
	a := s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Host = "attacker.example" })
	b := s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Host = "attacker.example"; q.Header.Del("Authorization") })
	if a.status != b.status || a.body != b.body {
		t.Fatalf("a wrong Host answers differently with and without the token: %d %d", a.status, b.status)
	}

	// A browser's preflight is not answered, and no response of any kind
	// carries a cross-origin header.
	pre := func(q *http.Request) {
		q.Header.Del("Authorization")
		q.Header.Set("Origin", "https://attacker.example")
		q.Header.Set("Access-Control-Request-Method", "POST")
		q.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
	}
	replies := []reply{
		s.request("OPTIONS", "/v1/ask", "", pre),
		s.request("OPTIONS", "/v1/health", "", pre),
		s.request("OPTIONS", "/v1/workspaces", "", func(q *http.Request) { pre(q); q.Header.Set("Authorization", "Bearer "+testToken) }),
		s.request("GET", "/v1/health", "", func(q *http.Request) { q.Header.Set("Origin", "https://attacker.example") }),
		s.request("POST", "/v1/search", `{"question":"pricing"}`, func(q *http.Request) { q.Header.Set("Origin", "https://attacker.example") }),
		s.get("/v1/workspaces"),
		s.request("GET", "/v1/workspaces", "", noToken),
		s.get("/v1/nothing"),
	}
	for i, r := range replies {
		if i < 3 && (r.status != 405 || r.code() != "bad_request") {
			t.Errorf("preflight %d: %d %s", i, r.status, r.body)
		}
		for name := range r.header {
			if strings.HasPrefix(strings.ToLower(name), "access-control-") {
				t.Errorf("reply %d carries %s", i, name)
			}
		}
		if r.header.Get("Cache-Control") != "no-store" || r.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("reply %d: headers %v", i, r.header)
		}
	}

	// Paths and methods that are not the API's.
	s.want(s.get("/v1/nothing"), 404, "not_found")
	s.want(s.get("/"), 404, "not_found")
	s.want(s.get("/v2/health"), 404, "not_found")
	s.want(s.get("/v1/health/"), 404, "not_found")
	s.want(s.get("/v1/../v1/workspaces/x"), 404, "not_found")
	for _, c := range []struct{ method, path, allow string }{
		{"GET", "/v1/ask", "POST"}, {"POST", "/v1/workspaces", "GET"}, {"PUT", "/v1/search", "POST"}, {"DELETE", "/v1/index", "POST"},
		{"POST", "/v1/sessions/20260101T000000-abcdef", "GET, DELETE"}, {"PATCH", "/v1/bookmarks", "GET, POST"},
	} {
		r := s.want(s.request(c.method, c.path, "", nil), 405, "bad_request")
		if r.header.Get("Allow") != c.allow {
			t.Errorf("%s %s: Allow %q, want %q", c.method, c.path, r.header.Get("Allow"), c.allow)
		}
	}
}

// local-api-mcp 1.1, 2.4: what a request body and a query may hold.
func TestRequestRules(t *testing.T) {
	s := start(t, nil)
	chats := 0

	// The body: one JSON object of known fields, at most 64 KiB.
	big := `{"question":"` + strings.Repeat("x", api.MaxBodyBytes) + `"}`
	for _, path := range []string{"/v1/search", "/v1/ask", "/v1/citation", "/v1/estimate", "/v1/index", "/v1/index/cancel", "/v1/bookmarks"} {
		for name, body := range map[string]string{
			"unknown field": `{"question":"pricing","surprise":1}`,
			"folder":        `{"question":"pricing","folder":"/tmp"}`,
			"trailing":      `{"question":"pricing"}{"question":"again"}`,
			"not JSON":      `{"question":`,
			"an array":      `[]`,
			"too large":     big,
			"wrong type":    `{"workspace":7}`,
		} {
			r := s.want(s.post(path, body), 400, "bad_request")
			if name == "folder" && !strings.Contains(r.body, "not a workspace") {
				t.Errorf("%s %s: %s", path, name, r.body)
			}
		}
	}
	// A body that is not sent as JSON is still read as JSON, and refused as
	// what it is.
	s.want(s.request("POST", "/v1/search", "question=pricing", func(q *http.Request) {
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}), 400, "bad_request")
	// A body sent in pieces without a length is bounded too.
	s.want(s.request("POST", "/v1/search", "", func(q *http.Request) {
		q.Body = io.NopCloser(strings.NewReader(big))
		q.ContentLength = -1
	}), 400, "bad_request")
	// The question is bounded as the ask command bounds it.
	for _, q := range []string{``, ` `, strings.Repeat("x", 2001), `\u0000`, `kind:spreadsheet pricing`, `folder:notes`} {
		for _, path := range []string{"/v1/search", "/v1/ask"} {
			s.want(s.post(path, `{"question":"`+q+`"}`), 400, "bad_request")
		}
	}
	r := s.want(s.post("/v1/ask", `{"question":"kind:spreadsheet pricing"}`), 400, "bad_request")
	details := r.json(t)["error"].(map[string]any)["details"].(map[string]any)
	if details["field"] != "kind" || details["value"] != "spreadsheet" || details["reason"] == "" {
		t.Fatalf("filter details: %v", details)
	}
	_ = chats

	// The query: only the parameters a path takes, each once, and never a
	// folder.
	s.want(s.get("/v1/sessions?folder=/tmp"), 400, "bad_request")
	s.want(s.get("/v1/index/status?workspace=default&folder=/tmp"), 400, "bad_request")
	s.want(s.get("/v1/workspaces?folder=/tmp"), 400, "bad_request")
	s.want(s.get("/v1/workspaces?workspace=default"), 400, "bad_request")
	s.want(s.get("/v1/sessions?surprise=1"), 400, "bad_request")
	s.want(s.get("/v1/sessions?workspace=default&workspace=other"), 400, "bad_request")
	s.want(s.get("/v1/sessions?all=yes"), 400, "bad_request")
	s.want(s.get("/v1/sessions?all=true&workspace=default"), 400, "bad_request")
	s.want(s.get("/v1/sessions?%zz"), 400, "bad_request")
	s.want(s.request("POST", "/v1/search?workspace=default", `{"question":"pricing"}`, nil), 400, "bad_request")
	s.want(s.request("POST", "/v1/search?folder=/tmp", `{"question":"pricing"}`, nil), 400, "bad_request")
	// A GET or a DELETE takes no body.
	s.want(s.request("GET", "/v1/workspaces", `{"workspace":"default"}`, nil), 400, "bad_request")
	s.want(s.request("DELETE", "/v1/sessions/20260101T000000-abcdef", `{}`, nil), 400, "bad_request")

	// A workspace, in the body and in the query.
	s.want(s.post("/v1/search", `{"question":"pricing","workspace":"nowhere"}`), 404, "not_found")
	s.want(s.get("/v1/index/status?workspace=nowhere"), 404, "not_found")
	s.want(s.get("/v1/sessions?workspace=nowhere"), 404, "not_found")
	s.want(s.get("/v1/bookmarks?workspace=nowhere"), 404, "not_found")
	s.want(s.get("/v1/doctor?workspace=nowhere"), 404, "not_found")
	if r := s.get("/v1/index/status?workspace=default"); r.status != 200 || r.json(t)["workspace"] != "default" {
		t.Fatalf("status of a named workspace: %d %s", r.status, r.body)
	}
	// An empty body is an object without keys.
	if r := s.request("POST", "/v1/estimate", "", nil); r.status != 200 {
		t.Fatalf("an empty body: %d %s", r.status, r.body)
	}
	// The numbers of a bookmark path are numbers.
	s.want(s.delete("/v1/bookmarks/20260101T000000-abcdef/x/0"), 400, "bad_request")
	s.want(s.delete("/v1/bookmarks/20260101T000000-abcdef/1/-1"), 400, "bad_request")
	s.want(s.delete("/v1/bookmarks/20260101T000000-abcdef/99999999999999999999/0"), 400, "bad_request")
	s.want(s.delete("/v1/bookmarks/20260101T000000-abcdef/1/0"), 404, "not_found")
}

// local-api-mcp 2.1 to 2.3, 4.1: every read and every session change,
// through HTTP.
func TestEndpoints(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	s := start(t, apitest.LocalChat(srv))
	d := s.desk
	// Whatever the requests do, the configuration stays as it is, and the
	// only files in the folder are the notes: the API has no path that
	// writes a setting or writes inside an indexed folder.
	configBefore, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if after, err := os.ReadFile(d.ConfigPath); err != nil || !bytes.Equal(after, configBefore) {
			t.Errorf("a request changed the configuration: %v", err)
		}
		for path := range apitest.Tree(t, d.Notes) {
			if path != "." && !strings.HasSuffix(path, ".md") {
				t.Errorf("%s was written inside the folder", path)
			}
		}
	}()
	for _, path := range []string{"/v1/config", "/v1/setup", "/v1/confirm", "/v1/mail", "/v1/mail/sync", "/v1/eval", "/v1/cache", "/v1/export",
		"/v1/sessions/20260101T000000-abcdef/export", "/v1/egress", "/v1/workspaces/default"} {
		for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
			if r := s.request(method, path, "", nil); r.status != 404 {
				t.Errorf("%s %s is a route: %d", method, path, r.status)
			}
		}
	}

	if r := s.get("/v1/workspaces"); r.status != 200 || r.body != `{"active":"default","default":"default","workspaces":[{"name":"default","folder":"`+d.Notes+`"}]}`+"\n" {
		t.Fatalf("workspaces: %d %s", r.status, r.body)
	}
	if r := s.get("/v1/models"); r.status != 200 ||
		r.body != `{"chat":{"backend":"local","model":"qwen-test","context_tokens":0,"context_source":"unknown","key_present":false},"embedding":null}`+"\n" {
		t.Fatalf("models: %d %s", r.status, r.body)
	}
	if r := s.get("/v1/filters"); r.status != 200 ||
		r.body != `{"filters":["folder","file","kind","heading","section","after","before"],"kinds":["markdown","md","pdf","text","txt","html","docx","epub"]}`+"\n" {
		t.Fatalf("filters: %d %s", r.status, r.body)
	}

	// Search, and the citation of its first hit.
	r := s.post("/v1/search", `{"question":"what is the pricing floor?"}`)
	if r.status != 200 || r.header.Get("Content-Type") != "application/json" {
		t.Fatalf("search: %d %s", r.status, r.body)
	}
	var found api.SearchDocument
	if err := json.Unmarshal([]byte(r.body), &found); err != nil || len(found.Hits) == 0 || found.Mode != "keyword" {
		t.Fatalf("search: %v %s", err, r.body)
	}
	h := found.Hits[0]
	body, _ := json.Marshal(map[string]any{"path": h.Path, "kind": h.Kind, "heading": h.Heading, "first_line": h.FirstLine,
		"last_line": h.LastLine, "page": h.Page, "char_start": h.CharStart, "char_end": h.CharEnd})
	r = s.post("/v1/citation", string(body))
	var passage api.PassageDocument
	if err := json.Unmarshal([]byte(r.body), &passage); r.status != 200 || err != nil || passage != h.PassageDocument {
		t.Fatalf("citation: %d %v %s", r.status, err, r.body)
	}
	s.want(s.post("/v1/citation", `{"path":"pricing.md"}`), 400, "bad_request")
	s.want(s.post("/v1/citation", `{"page":1}`), 400, "bad_request")
	s.want(s.post("/v1/citation", `{"path":"pricing.md","kind":"markdown"}`), 200, "")
	s.want(s.post("/v1/citation", `{"path":"gone.md","first_line":1}`), 404, "not_found")
	d.Write(d.Notes, "two.md", "# One\n\nThe first section of this note is about apples and pears.\n\n# Two\n\nThe second section of this note is about plums.\n")
	d.Index(s.svc, "")
	s.want(s.post("/v1/citation", `{"path":"two.md","kind":"markdown"}`), 400, "bad_request")

	if r := s.post("/v1/estimate", `{}`); r.status != 200 || r.body != `{"passages":0,"tokens":0,"seconds":0,"cost_usd":0,"price_per_million":0,"remote":false}`+"\n" {
		t.Fatalf("estimate: %d %s", r.status, r.body)
	}
	r = s.get("/v1/doctor")
	if doc := r.json(t); r.status != 200 || doc["command"] != "doctor" || doc["version"] != float64(1) || len(doc["checks"].([]any)) == 0 {
		t.Fatalf("doctor: %d %s", r.status, r.body)
	}

	// Ask, one-shot, then in a session.
	r = s.post("/v1/ask", `{"question":"what is the pricing floor?"}`)
	doc := r.json(t)
	if r.status != 200 || doc["outcome"] != "answered" || doc["session"] != "" || doc["session_saved"] != false || doc["version"] != float64(1) ||
		doc["command"] != "ask" || !strings.Contains(doc["answer"].(string), "[1]") {
		t.Fatalf("ask: %d %s", r.status, r.body)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a one-shot ask created the store: %v", err)
	}
	if r := s.get("/v1/sessions"); r.status != 200 || r.body != `{"sessions":[]}`+"\n" {
		t.Fatalf("sessions with no store: %d %s", r.status, r.body)
	}
	s.want(s.get("/v1/sessions/20260101T000000-abcdef"), 404, "not_found")
	s.want(s.get("/v1/sessions/20260101T000000-abcdef/markdown"), 404, "not_found")
	s.want(s.delete("/v1/sessions/20260101T000000-abcdef"), 404, "not_found")
	s.want(s.post("/v1/ask", `{"question":"pricing","session":"20260101T000000-abcdef"}`), 404, "not_found")

	r = s.post("/v1/ask", `{"question":"what is the pricing floor?","session":"new"}`)
	doc = r.json(t)
	id, _ := doc["session"].(string)
	if r.status != 200 || !conversation.ValidID(id) || doc["session_saved"] != true {
		t.Fatalf("ask in a new session: %d %s", r.status, r.body)
	}
	r = s.post("/v1/ask", `{"question":"and when is it paid?","session":"`+id+`"}`)
	if doc = r.json(t); r.status != 200 || doc["session"] != id || doc["session_saved"] != true {
		t.Fatalf("ask in the session: %d %s", r.status, r.body)
	}

	// The session, as a list, a document, and Markdown.
	r = s.get("/v1/sessions")
	list := r.json(t)["sessions"].([]any)
	if r.status != 200 || len(list) != 1 || list[0].(map[string]any)["id"] != id || list[0].(map[string]any)["exchanges"] != float64(2) {
		t.Fatalf("sessions: %d %s", r.status, r.body)
	}
	if r := s.get("/v1/sessions?all=true"); r.status != 200 || len(r.json(t)["sessions"].([]any)) != 1 {
		t.Fatalf("all sessions: %d %s", r.status, r.body)
	}
	r = s.get("/v1/sessions/" + id)
	show := r.json(t)
	exchanges := show["exchanges"].([]any)
	if r.status != 200 || len(exchanges) != 2 || exchanges[1].(map[string]any)["exchange"] != float64(2) || exchanges[1].(map[string]any)["number"] != float64(2) ||
		show["session"].(map[string]any)["id"] != id {
		t.Fatalf("session: %d %s", r.status, r.body)
	}
	r = s.get("/v1/sessions/" + id + "/markdown")
	if r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Type"), "text/markdown") || !strings.Contains(r.body, "what is the pricing floor?") {
		t.Fatalf("markdown: %d %q %s", r.status, r.header.Get("Content-Type"), r.body)
	}

	// Bookmarks: 201 with the bookmark, then 200 with removed.
	r = s.post("/v1/bookmarks", `{"session":"`+id+`","exchange":1}`)
	mark := r.json(t)
	if r.status != 201 || mark["session"] != id || mark["exchange"] != float64(1) || mark["citation"] != float64(0) || mark["question"] != "what is the pricing floor?" {
		t.Fatalf("bookmark added: %d %s", r.status, r.body)
	}
	if _, has := mark["source"]; has {
		t.Fatalf("an answer bookmark has a source: %s", r.body)
	}
	r = s.post("/v1/bookmarks", `{"session":"`+id+`","exchange":1,"citation":1}`)
	if src, _ := r.json(t)["source"].(map[string]any); r.status != 201 || src["path"] != "pricing.md" || src["number"] != float64(1) {
		t.Fatalf("citation bookmark added: %d %s", r.status, r.body)
	}
	if r := s.get("/v1/bookmarks"); r.status != 200 || len(r.json(t)["bookmarks"].([]any)) != 2 {
		t.Fatalf("bookmarks: %d %s", r.status, r.body)
	}
	if r := s.post("/v1/bookmarks", `{"session":"`+id+`","exchange":1}`); r.status != 200 || r.body != `{"removed":true}`+"\n" {
		t.Fatalf("bookmark removed: %d %s", r.status, r.body)
	}
	s.want(s.post("/v1/bookmarks", `{"session":"`+id+`","exchange":9}`), 404, "not_found")
	s.want(s.post("/v1/bookmarks", `{"session":"`+id+`"}`), 400, "bad_request")
	if r := s.delete("/v1/bookmarks/" + id + "/1/1"); r.status != 204 || r.body != "" {
		t.Fatalf("bookmark deleted: %d %q", r.status, r.body)
	}
	s.want(s.delete("/v1/bookmarks/"+id+"/1/1"), 404, "not_found")

	// Delete: 204 and no body, once.
	if r := s.delete("/v1/sessions/" + id); r.status != 204 || r.body != "" {
		t.Fatalf("delete: %d %q", r.status, r.body)
	}
	s.want(s.delete("/v1/sessions/"+id), 404, "not_found")
	s.want(s.get("/v1/sessions/"+id), 404, "not_found")
}

// local-api-mcp 3.2: the events of a streamed answer.
func TestAskStream(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	s := start(t, apitest.LocalChat(srv))

	r, evs := s.stream("POST", "/v1/ask", `{"question":"what is the pricing floor?","stream":true,"session":"new"}`)
	if r.status != 200 || r.header.Get("Content-Type") != "text/event-stream" || len(evs) < 3 {
		t.Fatalf("stream: %d %q %s", r.status, r.header.Get("Content-Type"), r.body)
	}
	if evs[0].name != "retrieved" || evs[len(evs)-1].name != "done" || strings.Count(names(evs), "retrieved") != 1 || strings.Count(names(evs), "done") != 1 {
		t.Fatalf("events: %s", names(evs))
	}
	got := evs[0].data
	hits := got["hits"].([]any)
	if got["mode"] != "keyword" || len(hits) == 0 || hits[0].(map[string]any)["number"] != float64(1) || hits[0].(map[string]any)["path"] != "pricing.md" {
		t.Fatalf("retrieved: %s", evs[0].raw)
	}
	for _, key := range []string{"mode", "notice", "filters", "hits", "dropped", "budget_dropped"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("retrieved has no %s: %s", key, evs[0].raw)
		}
	}
	var answer strings.Builder
	for _, e := range evs[1 : len(evs)-1] {
		if e.name != "token" || len(e.data) != 1 {
			t.Fatalf("event %s: %s", e.name, e.raw)
		}
		answer.WriteString(e.data["text"].(string))
	}
	done := evs[len(evs)-1].data
	if done["outcome"] != "answered" || done["answer"] != strings.TrimSpace(answer.String()) || done["partial"] != false || done["note"] != "" ||
		done["session_saved"] != true || !conversation.ValidID(done["session"].(string)) || len(done["citations"].([]any)) == 0 {
		t.Fatalf("done: %s", evs[len(evs)-1].raw)
	}

	// A completed outcome without tokens.
	r, evs = s.stream("POST", "/v1/ask", `{"question":"zebra quantum chromodynamics","stream":true}`)
	if r.status != 200 || names(evs) != "retrieved done" || evs[1].data["outcome"] != "no_passages" {
		t.Fatalf("no passages: %d %s %s", r.status, names(evs), r.body)
	}

	// An error before the stream starts is a document with its status.
	r, evs = s.stream("POST", "/v1/ask", `{"question":"kind:spreadsheet x","stream":true}`)
	if evs != nil {
		t.Fatalf("an invalid filter started a stream: %s", names(evs))
	}
	s.want(r, 400, "bad_request")
	s.want(s.post("/v1/ask", `{"question":"pricing","stream":true,"workspace":"nowhere"}`), 404, "not_found")
	s.want(s.post("/v1/ask", `{"question":"pricing","stream":"yes"}`), 400, "bad_request")

	// A failure before any token: retrieved, then one error event with the
	// envelope.
	srv.Fail("/api/chat", -1, 500, "")
	r, evs = s.stream("POST", "/v1/ask", `{"question":"what is the pricing floor?","stream":true}`)
	if r.status != 200 || names(evs) != "retrieved error" {
		t.Fatalf("a failure before a token: %d %s", r.status, names(evs))
	}
	if body, _ := evs[1].data["error"].(map[string]any); body["code"] != "model_unavailable" || body["message"] == "" || body["details"] == nil {
		t.Fatalf("the error event: %s", evs[1].raw)
	}
	// Not streamed, the same failure is a 503.
	s.want(s.post("/v1/ask", `{"question":"what is the pricing floor?"}`), 503, "model_unavailable")
	srv.ClearFaults()

	// A failure after tokens: the text stands, and done says partial.
	srv.Set(func(m *llmtest.Server) { m.DropChat, m.DropAfter = -1, 3 })
	r, evs = s.stream("POST", "/v1/ask", `{"question":"what is the pricing floor?","stream":true}`)
	last := evs[len(evs)-1]
	if r.status != 200 || last.name != "done" || last.data["outcome"] != "answered" || last.data["partial"] != true || last.data["note"] == "" ||
		!strings.Contains(names(evs), "token") {
		t.Fatalf("a failure after tokens: %d %s %s", r.status, names(evs), last.raw)
	}
	// Not streamed, it is the partial answer with the failed outcome.
	r = s.post("/v1/ask", `{"question":"what is the pricing floor?"}`)
	if doc := r.json(t); r.status != 200 || doc["outcome"] != "model_failed" || doc["answer"] == "" {
		t.Fatalf("an error after text, not streamed: %d %s", r.status, r.body)
	}
}

// local-api-mcp 3.2: closing the connection of a streamed answer stops it;
// no token is sent after that, and the partial answer is stored only with a
// session.
func TestAskStreamClosed(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	s := start(t, apitest.LocalChat(srv))
	srv.Set(func(m *llmtest.Server) { m.BlockAfter = 2 })
	defer close(srv.Release)

	closeAfterTokens := func(body string) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "POST", s.base+"/v1/ask", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testToken)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		// Read up to the second token, then go away.
		rd := bufio.NewReader(resp.Body)
		tokens := 0
		for tokens < 2 {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("the stream ended after %d tokens: %v", tokens, err)
			}
			if strings.HasPrefix(line, "event: token") {
				tokens++
			}
		}
		cancel()
	}
	chats := srv.Count("/api/chat")
	closeAfterTokens(`{"question":"what is the pricing floor?","stream":true}`)
	// The request ends on the server: its line is in the log, with the
	// status of a caller that went away or of the stream that had started.
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(s.log.String(), "POST /v1/ask") {
		if time.Now().After(deadline) {
			t.Fatal("the server did not end the request of a caller that went away")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if srv.Count("/api/chat") != chats+1 {
		t.Fatalf("%d chat requests", srv.Count("/api/chat")-chats)
	}
	if _, err := os.Stat(conversation.Path(s.desk.State)); !os.IsNotExist(err) {
		t.Fatalf("a closed stream without a session was stored: %v", err)
	}

	// With a session, the partial exchange is stored.
	closeAfterTokens(`{"question":"what is the pricing floor?","stream":true,"session":"new"}`)
	deadline = time.Now().Add(10 * time.Second)
	for {
		r := s.get("/v1/sessions")
		if list, _ := r.json(t)["sessions"].([]any); len(list) == 1 {
			id := list[0].(map[string]any)["id"].(string)
			ex := s.get("/v1/sessions/" + id).json(t)["exchanges"].([]any)[0].(map[string]any)
			if ex["partial"] != true || ex["answer"] == "" {
				t.Fatalf("the stored exchange is not partial: %v", ex)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the partial exchange of a closed stream with a session was not stored")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// local-api-mcp 3.3: a fifth question is refused with 429 and Retry-After.
func TestBusy(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	s := start(t, apitest.LocalChat(srv))
	s.svc.SetAskLimitsForTest(100*time.Millisecond, time.Minute)
	hold := make(chan struct{})
	var held sync.WaitGroup
	held.Add(api.MaxConcurrentAsks)
	s.svc.SetAskingForTest(func() {
		held.Done()
		<-hold
	})
	var wg sync.WaitGroup
	for i := 0; i < api.MaxConcurrentAsks; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := s.post("/v1/ask", `{"question":"what is the pricing floor?"}`); r.status != 200 {
				t.Errorf("a held question: %d %s", r.status, r.body)
			}
		}()
	}
	held.Wait()
	s.svc.SetAskingForTest(nil)
	r := s.want(s.post("/v1/ask", `{"question":"what is the pricing floor?"}`), 429, "busy")
	if r.header.Get("Retry-After") != "1" {
		t.Fatalf("Retry-After %q", r.header.Get("Retry-After"))
	}
	// A streamed question is refused the same way, as a document.
	r = s.want(s.post("/v1/ask", `{"question":"what is the pricing floor?","stream":true}`), 429, "busy")
	if r.header.Get("Retry-After") != "1" {
		t.Fatalf("Retry-After %q", r.header.Get("Retry-After"))
	}
	// Reads go on.
	if r := s.post("/v1/search", `{"question":"pricing floor"}`); r.status != 200 {
		t.Fatalf("a search while busy: %d", r.status)
	}
	close(hold)
	wg.Wait()
}

// local-api-mcp 5.1: an index run through HTTP: start, status, events,
// conflict, and cancel.
func TestIndexEndpoints(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(apitest.HybridLocal(srv))
	svc := d.Service()
	s := serve(t, d, svc)

	s.want(s.get("/v1/index/status"), 404, "no_index")
	s.want(s.get("/v1/index/events"), 404, "not_found")
	s.want(s.post("/v1/index/cancel", `{}`), 404, "not_found")

	// A whole run: 202, then the events to done.
	r := s.post("/v1/index", `{}`)
	doc := r.json(t)
	if r.status != 202 || doc["workspace"] != "default" || !strings.HasSuffix(doc["started"].(string), "Z") || len(doc) != 2 {
		t.Fatalf("start: %d %s", r.status, r.body)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if st := s.get("/v1/index/status"); st.status == 200 && st.json(t)["active"] == false {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the run did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := s.get("/v1/index/status").json(t)
	if st["last_indexed_at"] == "" || st["other_process"] != "" || st["plan"] != nil || st["workspace"] != "default" {
		t.Fatalf("status after the run: %v", st)
	}

	// A run that stays active: the embedding backend does not answer.
	d.Write(d.Notes, "more.md", "# More\n\nAnother note, so that the next run has a passage to embed.\n")
	srv.Set(func(m *llmtest.Server) { m.BlockEmbed = true })
	released := false
	defer func() {
		if !released {
			close(srv.Release)
		}
	}()
	if r := s.post("/v1/index", `{"workspace":"default"}`); r.status != 202 {
		t.Fatalf("start: %d %s", r.status, r.body)
	}
	deadline = time.Now().Add(30 * time.Second)
	for {
		st := s.get("/v1/index/status").json(t)
		if st["active"] == true && st["phase"] == "embed" {
			if plan, _ := st["plan"].(map[string]any); plan == nil || plan["passages"] == float64(0) || plan["remote"] != false {
				t.Fatalf("the plan of the active run: %v", st)
			}
			if st["other_process"] != "" {
				t.Fatalf("the server's own run is reported as another process: %v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run did not reach the embed phase: %v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.want(s.post("/v1/index", `{}`), 409, "conflict")

	// The events: a client that closes its stream does not stop the run.
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", s.base+"/v1/index/events", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %v %v", resp, err)
	}
	rd := bufio.NewReader(resp.Body)
	first, _ := rd.ReadString('\n')
	data, _ := rd.ReadString('\n')
	if first != "event: progress\n" || !strings.Contains(data, `"phase":"embed"`) || !strings.Contains(data, `"plan":{`) {
		t.Fatalf("the first event: %q %q", first, data)
	}
	cancel()
	resp.Body.Close()
	time.Sleep(50 * time.Millisecond)
	if st := s.get("/v1/index/status").json(t); st["active"] != true {
		t.Fatalf("closing the events stopped the run: %v", st)
	}

	// Cancel: 202, and the stream of another client ends with done.
	events := make(chan []event, 1)
	go func() {
		_, evs := s.stream("GET", "/v1/index/events?workspace=default", "")
		events <- evs
	}()
	time.Sleep(100 * time.Millisecond)
	if r := s.post("/v1/index/cancel", `{}`); r.status != 202 || r.body != `{"workspace":"default","cancelled":true}`+"\n" {
		t.Fatalf("cancel: %d %s", r.status, r.body)
	}
	select {
	case evs := <-events:
		last := evs[len(evs)-1]
		if last.name != "done" || last.data["cancelled"] != true || last.data["workspace"] != "default" || last.data["command"] != "index" ||
			last.data["version"] != float64(1) || !strings.HasPrefix(names(evs), "progress") {
			t.Fatalf("the events of a cancelled run: %s %s", names(evs), last.raw)
		}
		for _, e := range evs[:len(evs)-1] {
			if e.name != "progress" {
				t.Fatalf("event %s", e.name)
			}
			for _, key := range []string{"phase", "done", "total", "path", "plan"} {
				if _, ok := e.data[key]; !ok {
					t.Fatalf("a progress event has no %s: %s", key, e.raw)
				}
			}
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the events of a cancelled run did not end")
	}
	s.want(s.post("/v1/index/cancel", `{}`), 404, "not_found")
	s.want(s.get("/v1/index/events"), 404, "not_found")
	released = true
	close(srv.Release)
}

// local-api-mcp 1.3: the access log holds the method, the path, the status,
// the duration, the workspace, and the byte counts, and nothing a request or
// a response said.
func TestAccessLog(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	s := start(t, apitest.LocalChat(srv))
	const marker = "zanzibar"
	s.desk.Write(s.desk.Notes, "secret.md", "# Secret\n\nThe "+marker+" passage holds text that must never reach a log line.\n")
	s.desk.Index(s.svc, "")

	s.post("/v1/ask", `{"question":"what does the `+marker+` passage hold?","session":"new"}`)
	s.post("/v1/search", `{"question":"`+marker+` passage"}`)
	s.post("/v1/citation", `{"path":"secret.md","heading":"Secret"}`)
	s.post("/v1/ask", `{"question":"`+marker+`","workspace":"`+marker+`"}`)
	s.post("/v1/search", `{"question":"`+marker+`","folder":"/`+marker+`"}`)
	s.post("/v1/search", `{"`+marker+`":1}`)
	s.get("/v1/sessions?workspace=" + marker)
	s.get("/v1/sessions?" + marker + "=1")
	s.get("/v1/index/status?workspace=default")
	s.post("/v1/index/cancel", `{}`)
	s.get("/v1/index/events?workspace=" + marker)
	s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Header.Set("Authorization", "Bearer wrong-"+marker) })
	s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Host = marker + ".example" })
	s.request("GET", "/v1/workspaces", "", func(q *http.Request) { q.Header.Set("X-"+marker, marker) })
	s.get("/v1/health")
	// A request line cannot be sent with raw control characters through the
	// client; a raw connection can try.
	conn, err := net.Dial("tcp", s.host)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "GET /v1/%s\x1b[2J HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n\r\n", "x", s.host, testToken)
	io.Copy(io.Discard, io.LimitReader(conn, 4096))
	conn.Close()

	log := s.log.String()
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) < 13 {
		t.Fatalf("%d log lines:\n%s", len(lines), log)
	}
	for _, forbidden := range []string{marker, testToken, "Bearer", "Authorization", "twenty dollars", "pricing floor", "passage", "\x1b"} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 8 || fields[0] != "idxr:" || !strings.HasPrefix(fields[2], "/") || !strings.HasPrefix(fields[5], "workspace=") ||
			!strings.HasPrefix(fields[6], "in=") || !strings.HasPrefix(fields[7], "out=") {
			t.Fatalf("log line %q", line)
		}
	}
	for _, want := range []string{
		"POST /v1/ask 200 ", "workspace=default in=", "POST /v1/search 200 ", "POST /v1/citation 200 ", "POST /v1/ask 404 ",
		"POST /v1/search 400 ", "GET /v1/sessions 404 ", "GET /v1/sessions 400 ", "GET /v1/index/status 200 ", "GET /v1/workspaces 401 ",
		"GET /v1/workspaces 400 ", "GET /v1/health 200 ", "workspace=- in=0 out=", "POST /v1/index/cancel 404 ", "GET /v1/index/events 404 ",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %q:\n%s", want, log)
		}
	}
	// A request that failed for a workspace the configuration holds still
	// names it; one for a name it does not hold names none.
	for _, line := range lines {
		if strings.Contains(line, "POST /v1/index/cancel 404") && !strings.Contains(line, "workspace=default ") {
			t.Fatalf("cancel line %q", line)
		}
		if strings.Contains(line, "GET /v1/index/events 404") && !strings.Contains(line, "workspace=- ") {
			t.Fatalf("events line %q", line)
		}
	}
	// The byte counts are the body read and the response written.
	for _, line := range lines {
		if strings.Contains(line, "GET /v1/health 200") && !strings.HasSuffix(line, fmt.Sprintf("in=0 out=%d", len(`{"status":"ok","api":"1","version":"test"}`)+1)) {
			t.Fatalf("health line %q", line)
		}
	}
}

// A request that is refused without its body being read is answered, and
// its connection is not held for a body that never comes: not for a caller
// without the token, and not for one with a Host that is not the server's.
func TestUnreadBodyDoesNotHoldTheConnection(t *testing.T) {
	s := start(t, nil)
	for name, head := range map[string]string{
		"no token":       "POST /v1/ask HTTP/1.1\r\nHost: " + s.host + "\r\nContent-Length: 1000\r\n\r\n",
		"a wrong Host":   "POST /v1/ask HTTP/1.1\r\nHost: attacker.example\r\nContent-Length: 1000\r\n\r\n",
		"a GET":          "GET /v1/workspaces HTTP/1.1\r\nHost: " + s.host + "\r\nAuthorization: Bearer " + testToken + "\r\nContent-Length: 1000\r\n\r\n",
		"a wrong path":   "POST /v1/nothing HTTP/1.1\r\nHost: " + s.host + "\r\nAuthorization: Bearer " + testToken + "\r\nContent-Length: 1000\r\n\r\n",
		"chunked":        "POST /v1/ask HTTP/1.1\r\nHost: " + s.host + "\r\nTransfer-Encoding: chunked\r\n\r\n",
		"a partial body": "POST /v1/search HTTP/1.1\r\nHost: " + s.host + "\r\nAuthorization: Bearer " + testToken + "\r\nContent-Length: 1000\r\n\r\n{\"question\":",
	} {
		conn, err := net.Dial("tcp", s.host)
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		if _, err := io.WriteString(conn, head); err != nil {
			t.Fatal(err)
		}
		// The body never comes. The server answers, or ends the connection,
		// within the time a body is given, not never.
		conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		data, err := io.ReadAll(conn)
		conn.Close()
		took := time.Since(started)
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			t.Errorf("%s: the connection was still held after %v", name, took)
			continue
		}
		if name != "a partial body" && took > 10*time.Second {
			t.Errorf("%s: answered after %v", name, took)
		}
		if name != "a partial body" && !strings.HasPrefix(string(data), "HTTP/1.1 4") {
			t.Errorf("%s: %q", name, data)
		}
	}
}
