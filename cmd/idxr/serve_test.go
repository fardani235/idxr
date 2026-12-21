package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/llm/llmtest"
)

// listenLine is the one line serve prints when it is ready.
var listenLine = regexp.MustCompile(`(?m)^idxr: Listening on http://(127\.0\.0\.1:[0-9]+|\[::1\]:[0-9]+)\. The token is in (.+)\.$`)

// served is a serve command running in this process.
type served struct {
	t      *testing.T
	d      *desk
	addr   string
	token  string
	path   string
	stdout *syncBuffer
	stderr *syncBuffer
	cancel context.CancelFunc
	status chan int
}

// serve runs "idxr serve <args>" in this process and waits for it to listen.
func (d *desk) serve(args ...string) *served {
	d.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := &served{t: d.t, d: d, stdout: &syncBuffer{}, stderr: &syncBuffer{}, cancel: cancel, status: make(chan int, 1)}
	e := d.env(invocation{ctx: ctx, stdin: strings.NewReader("")}, s.stdout, s.stderr)
	go func() { s.status <- runCommand(e, "serve", args) }()
	d.t.Cleanup(func() {
		cancel()
		select {
		case <-s.status:
		case <-time.After(30 * time.Second):
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		if m := listenLine.FindStringSubmatch(s.stderr.String()); m != nil {
			s.addr, s.path = m[1], m[2]
			break
		}
		select {
		case status := <-s.status:
			d.t.Fatalf("serve exited with %d before it listened:\n%s", status, s.stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			d.t.Fatalf("serve did not listen:\n%s", s.stderr.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		d.t.Fatal(err)
	}
	s.token = string(data)
	return s
}

// stop interrupts the server and returns its exit status.
func (s *served) stop() int {
	s.t.Helper()
	s.cancel()
	select {
	case status := <-s.status:
		s.status <- status
		return status
	case <-time.After(30 * time.Second):
		s.t.Fatal("serve did not stop")
		return -1
	}
}

// call sends one request with the token.
func (s *served) call(method, path, body string) (int, string) {
	s.t.Helper()
	return httpCall(s.t, method, "http://"+s.addr+path, s.token, body)
}

func httpCall(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func object(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("not a JSON object: %v\n%s", err, body)
	}
	return m
}

func TestServeAndMCPDispatchAndHelp(t *testing.T) {
	for _, name := range []string{"serve", "mcp"} {
		if c, rest := dispatch([]string{name, "--workspace", "notes"}); c != name || !reflect.DeepEqual(rest, []string{"--workspace", "notes"}) {
			t.Fatalf("dispatch %s: %q %v", name, c, rest)
		}
		if c, _ := dispatch([]string{"./" + name}); c != "" {
			t.Fatalf("./%s is read as a command", name)
		}
	}
	d := newDesk(t)
	r := d.run("serve", "--help")
	wantStatus(t, r, exitOK)
	if r.stdout != "" {
		t.Fatalf("serve --help wrote to standard output: %q", r.stdout)
	}
	for _, want := range []string{
		"idxr serve [--listen ADDR] [--workspace NAME] [--token-file PATH]", "127.0.0.1, [::1]", "0.0.0.0", "127.0.0.2", "Host header",
		"Authorization: Bearer TOKEN", "api.token", "32 random bytes", "delete the file", "IDXR_FOLDER is not read", "idxr --setup",
		"no request records", "GET  /v1/health", "GET  /v1/contents", "POST /v1/ask", "GET  /v1/index/events", "DELETE /v1/bookmarks/S/E/C", `"stream": true`,
		"retrieved, token, and done", "bad_request 400", "unauthorized 401", "forbidden_egress 403", "not_found and\nno_index 404",
		"conflict 409", "busy 429", "internal 500", "model_unavailable 503", "timeout 504", "64 KiB", "2000 characters", "ten minutes",
		"state directory is inside the folder", "130 or 143", "-listen", "-token-file", "-workspace",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("serve --help lacks %q", want)
		}
	}
	r = d.run("mcp", "--help")
	wantStatus(t, r, exitOK)
	if r.stdout != "" {
		t.Fatalf("mcp --help wrote to standard output: %q", r.stdout)
	}
	for _, want := range []string{
		"idxr mcp [--workspace NAME]", "one JSON-RPC message per line", "protocol messages only", "eighteen tools",
		"workspaces,\ncontents, search, ask, citation, related, index_status, index_start,\nindex_cancel, sessions, session_get, session_delete, bookmarks,\nbookmark_toggle, doctor, models, filters, and estimate",
		"related returns the notes related to one stored passage", "idxr related --json",
		"contents returns the table of contents of the index", "idxr contents --json",
		"read-only", "destructive", "no resources and no prompts", "IDXR_FOLDER is not read", "idxr --setup", "progress token",
		`"new"`, "130 or 143", "-workspace",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("mcp --help lacks %q", want)
		}
	}
	// The usage of the program names both.
	for _, name := range []string{"serve", "mcp"} {
		for _, bad := range [][]string{{name, "extra"}, {name, "--nothing"}, {name, "--folder", d.notes}, {name, "--workspace", ""}, {name, "--json"}} {
			r := d.run(bad...)
			wantStatus(t, r, exitUsage)
			if r.stdout != "" || !strings.Contains(r.stderr, "Run idxr "+name+" --help for usage.") {
				t.Errorf("%v: stdout %q stderr %q", bad, r.stdout, r.stderr)
			}
		}
	}
}

// local-api 1.2: an address that is not one of the two loopback addresses
// is a usage error, and nothing is created or bound.
func TestServeRefusesTheAddress(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	state := filepath.Join(d.base, "state")
	for _, listen := range []string{
		"0.0.0.0:8080", "[::]:8080", ":8080", "127.0.0.2:0", "192.168.1.10:8080", "93.184.216.34:443", "127.0.0.1", "127.0.0.1:x",
		"127.0.0.1:70000", "", "[::1%lo]:0",
	} {
		r := d.run("serve", "--listen", listen)
		wantStatus(t, r, exitUsage)
		if r.stdout != "" || !strings.Contains(r.stderr, "--listen") || strings.Contains(r.stderr, "Listening") {
			t.Errorf("--listen %q: %q", listen, r.stderr)
		}
	}
	// A name that resolves to anything else is refused the same way.
	for name, addrs := range map[string][]string{"elsewhere": {"93.184.216.34"}, "other-loopback": {"127.0.0.2"}, "mixed": {"127.0.0.1", "10.0.0.1"}, "none": {}} {
		var stdout, stderr bytes.Buffer
		e := d.env(invocation{}, &stdout, &stderr)
		e.lookup = func(context.Context, string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, a := range addrs {
				out = append(out, netip.MustParseAddr(a))
			}
			return out, nil
		}
		if status := runCommand(e, "serve", []string{"--listen", "host.example:0"}); status != exitUsage || strings.Contains(stderr.String(), "Listening") {
			t.Errorf("a name that resolves to %s: status %d, %q", name, status, stderr.String())
		}
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("a refused start created the state directory: %v", err)
	}
	// A --token-file with no value is a usage error too.
	r := d.run("serve", "--token-file", "")
	wantStatus(t, r, exitUsage)
}

// local-api 1.2, 1.3: serve listens on a loopback port, prints one line with
// the address and the token path, and nothing to standard output.
func TestServeStartsAndStops(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	s := d.serve()

	if !strings.HasPrefix(s.addr, "127.0.0.1:") || strings.HasSuffix(s.addr, ":0") {
		t.Fatalf("the bound address: %s", s.addr)
	}
	stateDir := filepath.Join(d.base, "state", "idxr")
	if s.path != filepath.Join(stateDir, "api.token") {
		t.Fatalf("the token path: %s", s.path)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(s.token); err != nil || len(raw) != 32 {
		t.Fatalf("the token is not 32 bytes as base64url: %d characters, %v", len(s.token), err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(s.path); info.Mode().Perm() != 0o600 {
			t.Fatalf("the token file has mode %04o", info.Mode().Perm())
		}
		if info, _ := os.Stat(stateDir); info.Mode().Perm() != 0o700 {
			t.Fatalf("the state directory has mode %04o", info.Mode().Perm())
		}
	}
	// One line so far, with the path and never the value.
	if got := s.stderr.String(); strings.Count(got, "\n") != 1 || strings.Contains(got, s.token) {
		t.Fatalf("standard error at start: %q", got)
	}

	// It answers: health without the token, the rest with it.
	if status, body := httpCall(t, "GET", "http://"+s.addr+"/v1/health", "", ""); status != 200 || body != `{"status":"ok","api":"1","version":"`+version+`"}`+"\n" {
		t.Fatalf("health: %d %s", status, body)
	}
	if status, body := httpCall(t, "GET", "http://"+s.addr+"/v1/workspaces", "", ""); status != 401 || object(t, body)["error"].(map[string]any)["code"] != "unauthorized" {
		t.Fatalf("without the token: %d %s", status, body)
	}
	if status, body := s.call("GET", "/v1/workspaces", ""); status != 200 || object(t, body)["active"] != "default" {
		t.Fatalf("workspaces: %d %s", status, body)
	}
	if status, body := s.call("POST", "/v1/search", `{"question":"pricing floor"}`); status != 200 || len(object(t, body)["hits"].([]any)) == 0 {
		t.Fatalf("search: %d %s", status, body)
	}
	if status, body := s.call("GET", "/v1/index/status", ""); status != 200 || object(t, body)["last_indexed_at"] == "" {
		t.Fatalf("status: %d %s", status, body)
	}

	// Interrupted: the status of the signal, and nothing on standard
	// output, ever.
	if status := s.stop(); status != 130 {
		t.Fatalf("exit status %d", status)
	}
	if out := s.stdout.String(); out != "" {
		t.Fatalf("standard output: %q", out)
	}
	if log := s.stderr.String(); strings.Contains(log, s.token) || strings.Contains(log, "pricing") || !strings.Contains(log, "POST /v1/search 200") {
		t.Fatalf("standard error:\n%s", log)
	}
	if _, err := http.Get("http://" + s.addr + "/v1/health"); err == nil {
		t.Fatal("the server still answers after it stopped")
	}

	// The next start reads the same token; rotation is deleting the file.
	s2 := d.serve()
	if s2.token != s.token {
		t.Fatal("a second start replaced the token")
	}
	s2.stop()
	if err := os.Remove(s.path); err != nil {
		t.Fatal(err)
	}
	s3 := d.serve()
	if s3.token == s.token || s3.token == "" {
		t.Fatal("the token was not rotated")
	}
	if status, _ := httpCall(t, "GET", "http://"+s3.addr+"/v1/workspaces", s.token, ""); status != 401 {
		t.Fatalf("the old token was answered with %d", status)
	}
	if status, _ := s3.call("GET", "/v1/workspaces", ""); status != 200 {
		t.Fatalf("the new token was answered with %d", status)
	}
	// A termination signal has its own status.
	var stdout, stderr syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	e := d.env(invocation{ctx: ctx, signal: int(syscall.SIGTERM), stdin: strings.NewReader("")}, &stdout, &stderr)
	s3.stop()
	done := make(chan int, 1)
	go func() { done <- runCommand(e, "serve", []string{"--listen", "127.0.0.1:0"}) }()
	until(t, "serve to listen", func() bool { return listenLine.MatchString(stderr.String()) })
	cancel()
	if status := <-done; status != 143 {
		t.Fatalf("exit status after SIGTERM: %d", status)
	}
}

// A request in flight when the server stops is told the server is stopping,
// not left with a default 200 and an empty body.
func TestServeShutdownAnswersInFlightRequest(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d := newDesk(t)
	d.configure(localChat(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 1 })
	defer close(srv.Release)
	s := d.serve()

	type reply struct {
		status int
		body   string
		err    error
	}
	replyCh := make(chan reply, 1)
	go func() {
		req, err := http.NewRequest("POST", "http://"+s.addr+"/v1/ask", strings.NewReader(`{"question":"what is the pricing floor?"}`))
		if err != nil {
			replyCh <- reply{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer "+s.token)
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			replyCh <- reply{err: err}
			return
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		replyCh <- reply{status: resp.StatusCode, body: string(data)}
	}()
	until(t, "the in-flight chat request", func() bool { return srv.Count("/api/chat") > 0 })

	stopped := make(chan int, 1)
	go func() { stopped <- s.stop() }()
	select {
	case r := <-replyCh:
		if r.err != nil {
			t.Fatalf("the in-flight request: %v", r.err)
		}
		if r.status != 500 {
			t.Fatalf("the in-flight request got %d %q, want 500 internal stopping", r.status, r.body)
		}
		var doc struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(r.body), &doc); err != nil {
			t.Fatalf("the in-flight error document: %v\n%s", err, r.body)
		}
		if doc.Error.Code != "internal" || !strings.Contains(doc.Error.Message, "stopping") {
			t.Fatalf("the in-flight error: %+v", doc.Error)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the in-flight request was not answered")
	}
	if status := <-stopped; status != 130 {
		t.Fatalf("exit status %d", status)
	}
}

// local-api 1.1, 1.3: the flags of serve: the default workspace, another
// token file, and the starts that are refused.
func TestServeFlagsAndRefusals(t *testing.T) {
	d := newDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "budget.md", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	})
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	wantStatus(t, d.run("index", "--quiet", "--workspace", "work"), exitOK)

	// --workspace is the default of a request; a request may name another.
	tokenFile := filepath.Join(d.base, "elsewhere", "my.token")
	s := d.serve("--workspace", "work", "--token-file", tokenFile, "--listen", "[::1]:0")
	if s.path != tokenFile || !strings.HasPrefix(s.addr, "[::1]:") {
		t.Fatalf("token path %s, address %s", s.path, s.addr)
	}
	if _, err := os.Stat(filepath.Join(d.base, "state", "idxr", "api.token")); !os.IsNotExist(err) {
		t.Fatalf("the default token file was created as well: %v", err)
	}
	if status, body := s.call("POST", "/v1/search", `{"question":"budget review"}`); status != 200 || len(object(t, body)["hits"].([]any)) == 0 {
		t.Fatalf("the server's workspace: %d %s", status, body)
	}
	if status, body := s.call("POST", "/v1/search", `{"question":"pricing floor","workspace":"default"}`); status != 200 || len(object(t, body)["hits"].([]any)) == 0 {
		t.Fatalf("a named workspace: %d %s", status, body)
	}
	if status, body := s.call("GET", "/v1/workspaces", ""); status != 200 || object(t, body)["default"] != "work" || object(t, body)["active"] != "default" {
		t.Fatalf("workspaces: %d %s", status, body)
	}
	s.stop()

	// IDXR_WORKSPACE does the same, and IDXR_FOLDER is not read.
	d.environ["IDXR_WORKSPACE"] = "work"
	d.environ["IDXR_FOLDER"] = d.notes
	s = d.serve("--token-file", tokenFile)
	if status, body := s.call("GET", "/v1/index/status", ""); status != 200 || object(t, body)["workspace"] != "work" {
		t.Fatalf("with IDXR_WORKSPACE: %d %s", status, body)
	}
	s.stop()
	delete(d.environ, "IDXR_WORKSPACE")
	delete(d.environ, "IDXR_FOLDER")

	// A workspace that is not configured.
	r := d.run("serve", "--workspace", "nowhere")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "no workspace named") || !strings.Contains(r.stderr, "idxr workspace list") || strings.Contains(r.stderr, "Listening") {
		t.Fatalf("an unknown workspace: %q", r.stderr)
	}

	// A token file inside the folder of a workspace: refused, and nothing is
	// created there.
	before := tree(t, d.notes)
	for _, inside := range []string{filepath.Join(d.notes, "api.token"), filepath.Join(work, "sub", "api.token")} {
		r = d.run("serve", "--token-file", inside)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The token file "+inside+" is inside the folder") || strings.Contains(r.stderr, "Listening") {
			t.Fatalf("a token file inside a folder: %q", r.stderr)
		}
	}
	if after := tree(t, d.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(work, "sub")); !os.IsNotExist(err) {
		t.Fatal("a directory was created inside the folder for the token")
	}

	// A token file that is not usable: the path is named, the value never.
	if runtime.GOOS != "windows" {
		bad := filepath.Join(d.base, "bad.token")
		if err := os.WriteFile(bad, []byte("s3cret-value\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r = d.run("serve", "--token-file", bad)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, bad) || strings.Contains(r.stderr, "s3cret") || strings.Contains(r.stderr, "Listening") {
			t.Fatalf("a token file others can read: %q", r.stderr)
		}
		os.Chmod(bad, 0o600)
		r = d.run("serve", "--token-file", bad)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "white space") || strings.Contains(r.stderr, "s3cret") {
			t.Fatalf("a token file with a newline: %q", r.stderr)
		}
		if data, _ := os.ReadFile(bad); string(data) != "s3cret-value\n" {
			t.Fatal("a refused token file was rewritten")
		}
	}
}

// local-api, mcp-server: both servers refuse to start when the state
// directory is inside the folder of a workspace.
func TestServersRefuseAStateDirectoryInsideAFolder(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) {
		// The folder holds the state directory of this desk.
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "everything", Folder: filepath.Join(d.base, "state")})
	})
	if err := os.MkdirAll(filepath.Join(d.base, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	before := tree(t, filepath.Join(d.base, "state"))
	for _, name := range []string{"serve", "mcp"} {
		r := d.runWith(invocation{stdin: strings.NewReader("")}, name)
		wantStatus(t, r, exitFailure)
		if r.stdout != "" || !strings.Contains(r.stderr, "The state directory") || !strings.Contains(r.stderr, "is inside the folder") ||
			!strings.Contains(r.stderr, "everything") || !strings.Contains(r.stderr, "writes nothing inside an indexed folder") {
			t.Fatalf("%s: stdout %q stderr %q", name, r.stdout, r.stderr)
		}
	}
	if after := tree(t, filepath.Join(d.base, "state")); after != before {
		t.Fatalf("a refused start wrote into the folder:\n%s\n%s", before, after)
	}
}

// A configuration file that exists but cannot be read refuses startup before
// the state-directory and token-path safety checks could be skipped.
func TestServersRefuseAnInvalidConfiguration(t *testing.T) {
	d := newDesk(t)
	raw, err := json.Marshal(map[string]any{
		"version":    2,
		"workspaces": []map[string]string{{"name": "default", "folder": d.notes}},
		"active":     "default",
		"search":     map[string]string{"tokenizer": "nonsense"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(d.cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(d.notes, "api.token")
	before := tree(t, d.notes)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"serve", []string{"--token-file", tokenPath}},
		{"mcp", nil},
	} {
		r := d.runWith(invocation{stdin: strings.NewReader("")}, append([]string{tc.name}, tc.args...)...)
		wantStatus(t, r, exitFailure)
		if r.stdout != "" || !strings.Contains(r.stderr, "configuration cannot be read") || strings.Contains(r.stderr, "Listening") {
			t.Fatalf("%s with an invalid configuration: stdout %q stderr %q", tc.name, r.stdout, r.stderr)
		}
	}
	if after := tree(t, d.notes); after != before {
		t.Fatalf("a refused start wrote inside the folder:\n%s\n%s", before, after)
	}
}

// The documents the API embeds are the commands' documents: every key a
// command writes is a key of the API document, and the API adds only what
// the contract names.
func TestAPIDocumentsHoldTheCommandKeys(t *testing.T) {
	keysOfType := func(v any) []string {
		var out []string
		var walk func(reflect.Type)
		walk = func(typ reflect.Type) {
			for i := 0; i < typ.NumField(); i++ {
				f := typ.Field(i)
				if f.Anonymous {
					walk(f.Type)
					continue
				}
				if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" {
					out = append(out, name)
				}
			}
		}
		walk(reflect.TypeOf(v))
		sort.Strings(out)
		return out
	}
	cases := []struct {
		name     string
		command  any
		api      any
		additive string
	}{
		{"ask", askDocument{}, api.AskDocument{}, "session_saved"},
		{"citation", citationDocument{}, api.CitationDocument{}, "char_end char_start kind"},
		{"filters", filtersDocument{}, api.FiltersDocument{}, ""},
		{"index", indexDocument{}, api.IndexDocument{}, ""},
		{"index done", indexDocument{}, api.IndexDoneDocument{}, "workspace"},
		{"problem", problemDocument{}, api.ProblemDocument{}, ""},
		{"embedding", embeddingDocument{}, api.EmbeddingDocument{}, ""},
		{"contents", contentsDocument{}, api.ContentsDocument{}, ""},
		{"doctor", doctorDocument{}, api.DoctorDocument{}, ""},
		{"doctor check", doctorCheck{}, api.DoctorCheckDocument{}, ""},
		{"session", sessionRecord{}, api.SessionDocument{}, ""},
		{"exchange", exchangeRecord{}, api.ExchangeDocument{}, "exchange"},
		{"source", sourceRecord{}, api.SourceDocument{}, ""},
	}
	for _, c := range cases {
		command, document := keysOfType(c.command), keysOfType(c.api)
		have := map[string]bool{}
		for _, k := range document {
			have[k] = true
		}
		var added []string
		for _, k := range command {
			if !have[k] {
				t.Errorf("%s: the API document lacks the command's key %q", c.name, k)
			}
			delete(have, k)
		}
		for k := range have {
			added = append(added, k)
		}
		sort.Strings(added)
		if got := strings.Join(added, " "); got != c.additive {
			t.Errorf("%s: the API document adds %q, want %q", c.name, got, c.additive)
		}
	}
}

// The same question through idxr ask --json and through POST /v1/ask is the
// same document, key for key and value for value, but for what the API adds.
func TestAskThroughTheAPIIsTheCommandsDocument(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d := newDesk(t)
	d.configure(localChat(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	s := d.serve()
	for _, q := range []string{"what is the pricing floor?", "zebra quantum chromodynamics", "kind:md what is the pricing floor?"} {
		r := d.run("ask", "--json", "--no-index", "--quiet", q)
		command := object(t, r.stdout)
		body, _ := json.Marshal(map[string]string{"question": q})
		status, text := s.call("POST", "/v1/ask", string(body))
		if status != 200 {
			t.Fatalf("%q: %d %s", q, status, text)
		}
		document := object(t, text)
		if document["session_saved"] != false {
			t.Fatalf("%q: session_saved %v", q, document["session_saved"])
		}
		delete(document, "session_saved")
		for _, c := range document["citations"].([]any) {
			cit := c.(map[string]any)
			if cit["kind"] != "markdown" {
				t.Fatalf("%q: citation kind %v", q, cit["kind"])
			}
			for _, added := range []string{"kind", "char_start", "char_end"} {
				delete(cit, added)
			}
		}
		if !reflect.DeepEqual(command, document) {
			a, _ := json.MarshalIndent(command, "", " ")
			b, _ := json.MarshalIndent(document, "", " ")
			t.Fatalf("%q:\ncommand %s\nAPI %s", q, a, b)
		}
	}
	// The index document of a run is the command's too, but for the folder
	// state each run finds.
	status, text := s.call("POST", "/v1/index", `{}`)
	if status != 202 {
		t.Fatalf("index: %d %s", status, text)
	}
	until(t, "the run to end", func() bool {
		_, body := s.call("GET", "/v1/index/status", "")
		return object(t, body)["active"] == false
	})
	command := object(t, d.run("index", "--json", "--quiet").stdout)
	svc := api.New(api.Options{Version: version, ConfigPath: d.cfgPath, CacheBase: d.cache, StateDir: filepath.Join(d.base, "state", "idxr"),
		Getenv: func(k string) string { return d.environ[k] }, SecretsFor: d.secretsFor, OCR: d.ocr})
	defer svc.Close()
	_, sub, fail := svc.StartIndex(context.Background(), api.WorkspaceRequest{}, true)
	if fail != nil {
		t.Fatal(fail)
	}
	<-sub.Done()
	data, _ := json.Marshal(sub.Result())
	document := object(t, string(data))
	if document["workspace"] != "default" {
		t.Fatalf("workspace %v", document["workspace"])
	}
	delete(document, "workspace")
	if !reflect.DeepEqual(command, document) {
		a, _ := json.MarshalIndent(command, "", " ")
		b, _ := json.MarshalIndent(document, "", " ")
		t.Fatalf("the index document:\ncommand %s\nAPI %s", a, b)
	}
}

// --- the binary ---

// proc helpers for a long-running server process.

// waitLine waits for the listen line of a serve process.
func waitListen(t *testing.T, p *proc) (addr, token string) {
	t.Helper()
	var m []string
	until(t, "serve to listen", func() bool {
		m = listenLine.FindStringSubmatch(p.stderr.String())
		return m != nil
	})
	data, err := os.ReadFile(m[2])
	if err != nil {
		t.Fatal(err)
	}
	return m[1], string(data)
}

// local-api 1.2, 5.1: the built binary serves, and an interrupt cancels the
// index run it is running and exits with the status of the signal.
func TestServeProcess(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	for i, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		// A note the index does not hold yet, so the run has a passage to
		// embed and waits on the backend.
		note := filepath.Join(m.notes, "serve"+string(rune('a'+i))+".md")
		if err := os.WriteFile(note, []byte("# Serve\n\nA note added before this run, so that it has a passage to embed.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := tree(t, m.notes)
		p := m.start("", "serve")
		addr, token := waitListen(t, p)
		if strings.Contains(p.stderr.String(), token) {
			t.Fatal("the token was printed")
		}
		status, body := httpCall(t, "GET", "http://"+addr+"/v1/health", "", "")
		if status != 200 || object(t, body)["api"] != "1" {
			t.Fatalf("health: %d %s", status, body)
		}
		// An index run that stays active: the embedding backend waits.
		srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })
		if status, body := httpCall(t, "POST", "http://"+addr+"/v1/index", token, `{}`); status != 202 {
			t.Fatalf("index: %d %s", status, body)
		}
		until(t, "the embed phase", func() bool {
			_, body := httpCall(t, "GET", "http://"+addr+"/v1/index/status", token, "")
			st := object(t, body)
			return st["active"] == true && st["phase"] == "embed"
		})
		p.cmd.Process.Signal(sig)
		r := m.wait(p)
		if r.status != 128+int(sig) {
			t.Fatalf("exit status after %v: %d\n%s", sig, r.status, r.stderr)
		}
		if r.stdout != "" {
			t.Fatalf("standard output: %q", r.stdout)
		}
		srv.Set(func(s *llmtest.Server) { s.BlockEmbed = false })
		// The run was cancelled, not left running or half written: the
		// index is whole, and the next command finishes the work.
		r = m.run("", "index", "--quiet")
		wantStatus(t, r, exitOK)
		if after := tree(t, m.notes); after != before {
			t.Fatalf("serving changed the folder:\n%s\n%s", before, after)
		}
	}
}

// local-api 5.2: the status of a server names the lock another process
// holds while it indexes the same workspace, and the server cannot cancel
// that run.
func TestServeSeesAnotherProcessIndexing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no advisory lock to see")
	}
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	// A first run without embeddings to wait on, so there is an index and a
	// completed time.
	srv.Set(func(s *llmtest.Server) { s.FailEmbed = true })
	wantStatus(t, m.run("", "index", "--quiet"), exitOK)
	srv.Set(func(s *llmtest.Server) { s.FailEmbed = false })

	p := m.start("", "serve")
	addr, token := waitListen(t, p)
	status := func() map[string]any {
		t.Helper()
		code, body := httpCall(t, "GET", "http://"+addr+"/v1/index/status", token, "")
		if code != 200 {
			t.Fatalf("status: %d %s", code, body)
		}
		return object(t, body)
	}
	first := status()
	if first["other_process"] != "" || first["active"] != false || first["last_indexed_at"] == "" {
		t.Fatalf("before: %v", first)
	}

	// Another process indexes the workspace, and waits on the embeddings.
	srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })
	other := m.start("", "index", "--quiet")
	until(t, "the other process to hold the write lock", func() bool { return status()["other_process"] == "write" })
	during := status()
	if during["active"] != false || during["last_indexed_at"] != first["last_indexed_at"] || during["phase"] != "" {
		t.Fatalf("during: %v", during)
	}
	// The run is not this server's: it cannot be cancelled or followed here.
	if code, body := httpCall(t, "POST", "http://"+addr+"/v1/index/cancel", token, `{}`); code != 404 || object(t, body)["error"].(map[string]any)["code"] != "not_found" {
		t.Fatalf("cancel: %d %s", code, body)
	}
	if code, _ := httpCall(t, "GET", "http://"+addr+"/v1/index/events", token, ""); code != 404 {
		t.Fatalf("events: %d", code)
	}
	if status()["other_process"] != "write" {
		t.Fatal("the cancel reached the other process")
	}
	// A request of this server that opens the index meanwhile does not make
	// the status any different, and is not reported as another process.
	if code, body := httpCall(t, "POST", "http://"+addr+"/v1/search", token, `{"question":"pricing"}`); code != 200 {
		t.Fatalf("search during the other run: %d %s", code, body)
	}

	// The other process finishes: no lock, and a later time.
	close(srv.Release)
	wantStatus(t, m.wait(other), exitOK)
	after := status()
	if after["other_process"] != "" || after["active"] != false {
		t.Fatalf("after: %v", after)
	}
	a, _ := time.Parse(time.RFC3339, first["last_indexed_at"].(string))
	b, _ := time.Parse(time.RFC3339, after["last_indexed_at"].(string))
	if b.Before(a) {
		t.Fatalf("the time went back from %v to %v", a, b)
	}
	p.cmd.Process.Signal(syscall.SIGINT)
	if r := m.wait(p); r.status != 130 {
		t.Fatalf("exit status %d", r.status)
	}
}

// --- mcp ---

// mcpProc is an mcp process and the pipes to it.
type mcpProc struct {
	t     *testing.T
	p     *proc
	in    io.WriteCloser
	lines chan string
	next  int
}

// startMCP runs the binary's mcp command with pipes on standard input and
// output.
func (m *machine) startMCP(args ...string) *mcpProc {
	m.t.Helper()
	p := &proc{cmd: exec.Command(m.bin, append([]string{"mcp"}, args...)...)}
	p.cmd.Env, p.cmd.Dir = m.env, m.base
	in, err := p.cmd.StdinPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	p.cmd.Stderr = &p.stderr
	if err := p.cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { p.cmd.Process.Kill() })
	c := &mcpProc{t: m.t, p: p, in: in, lines: make(chan string, 256)}
	go func() {
		defer close(c.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			// Kept for the purity check, and handed on.
			p.stdout.Write([]byte(sc.Text() + "\n"))
			c.lines <- sc.Text()
		}
	}()
	return c
}

// call sends a request and returns its answer; notifications that arrive
// first are returned with it.
func (c *mcpProc) call(method string, params any) (answer map[string]any, notes []map[string]any) {
	c.t.Helper()
	c.next++
	msg := map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method}
	if params != nil {
		msg["params"] = params
	}
	data, _ := json.Marshal(msg)
	if _, err := c.in.Write(append(data, '\n')); err != nil {
		c.t.Fatal(err)
	}
	for {
		m := c.read()
		if _, isNote := m["method"]; isNote {
			notes = append(notes, m)
			continue
		}
		if m["id"] != float64(c.next) {
			c.t.Fatalf("answer to %d: %v", c.next, m)
		}
		return m, notes
	}
}

func (c *mcpProc) read() map[string]any {
	c.t.Helper()
	select {
	case line, ok := <-c.lines:
		if !ok {
			c.t.Fatalf("the server closed its output\n%s", c.p.stderr.String())
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil || m["jsonrpc"] != "2.0" {
			c.t.Fatalf("standard output holds a line that is not a protocol message: %q", line)
		}
		return m
	case <-time.After(60 * time.Second):
		c.t.Fatalf("the server did not answer\n%s", c.p.stderr.String())
		return nil
	}
}

func (c *mcpProc) tool(name string, args, meta any) (result map[string]any, notes []map[string]any) {
	c.t.Helper()
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	if meta != nil {
		params["_meta"] = meta
	}
	answer, notes := c.call("tools/call", params)
	result, ok := answer["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("%s: %v", name, answer)
	}
	return result, notes
}

// mcp-server 6.1, 6.3: the built binary speaks the protocol over pipes:
// initialize, tools/list, tool calls with structured content, and progress
// notifications; standard output holds protocol messages only.
func TestMCPProcess(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	before := tree(t, m.notes)
	c := m.startMCP()

	answer, _ := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	res := answer["result"].(map[string]any)
	info := res["serverInfo"].(map[string]any)
	caps := res["capabilities"].(map[string]any)
	if info["name"] != "idxr" || info["version"] != "dev" || res["protocolVersion"] != "2025-06-18" || len(caps) != 1 || caps["tools"] == nil ||
		!strings.Contains(res["instructions"].(string), "workspace") {
		t.Fatalf("initialize: %v", res)
	}
	c.in.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"))

	answer, _ = c.call("tools/list", nil)
	tools := answer["result"].(map[string]any)["tools"].([]any)
	var names []string
	for _, item := range tools {
		tool := item.(map[string]any)
		names = append(names, tool["name"].(string))
		if tool["inputSchema"] == nil || tool["outputSchema"] == nil || tool["description"] == "" || tool["annotations"] == nil {
			t.Fatalf("tool %v", tool)
		}
	}
	if got := strings.Join(names, " "); got != "workspaces contents search ask citation related index_status index_start index_cancel sessions session_get "+
		"session_delete bookmarks bookmark_toggle doctor models filters estimate" {
		t.Fatalf("tools: %s", got)
	}

	// No index yet: a tool error, not a protocol error.
	result, _ := c.tool("ask", map[string]any{"question": "what is the pricing floor?"}, nil)
	if result["isError"] != true || !strings.Contains(result["content"].([]any)[0].(map[string]any)["text"].(string), "no index") {
		t.Fatalf("ask with no index: %v", result)
	}
	// index_start with a progress token: it returns at once, and the
	// notifications end with phase done.
	result, notes := c.tool("index_start", nil, map[string]any{"progressToken": "run"})
	if result["isError"] != false || result["structuredContent"].(map[string]any)["workspace"] != "default" {
		t.Fatalf("index_start: %v", result)
	}
	done := false
	for !done {
		for _, n := range notes {
			params := n["params"].(map[string]any)
			if n["method"] != "notifications/progress" || params["progressToken"] != "run" {
				t.Fatalf("notification %v", n)
			}
			var message map[string]any
			if err := json.Unmarshal([]byte(params["message"].(string)), &message); err != nil {
				t.Fatalf("message %v: %v", params["message"], err)
			}
			if message["phase"] == "done" {
				if message["cancelled"] != false {
					t.Fatalf("the last notification: %v", message)
				}
				done = true
			}
		}
		if !done {
			notes = []map[string]any{c.read()}
		}
	}
	result, _ = c.tool("index_status", nil, nil)
	if st := result["structuredContent"].(map[string]any); st["active"] != false || st["last_indexed_at"] == "" {
		t.Fatalf("index_status: %v", st)
	}

	// search and ask: the data, and the text a person reads.
	result, _ = c.tool("search", map[string]any{"question": "what is the pricing floor?"}, nil)
	found := result["structuredContent"].(map[string]any)
	if result["isError"] != false || found["mode"] != "hybrid" || len(found["hits"].([]any)) == 0 ||
		!strings.Contains(result["content"].([]any)[0].(map[string]any)["text"].(string), "[1] ") {
		t.Fatalf("search: %v", result)
	}
	result, notes = c.tool("ask", map[string]any{"question": "what is the pricing floor?", "session": "new"}, map[string]any{"progressToken": "ask"})
	doc := result["structuredContent"].(map[string]any)
	if result["isError"] != false || doc["outcome"] != "answered" || doc["session_saved"] != true || !conversation.ValidID(doc["session"].(string)) ||
		len(doc["citations"].([]any)) == 0 || len(notes) != 0 {
		t.Fatalf("ask: %v, %d notifications", result, len(notes))
	}
	result, _ = c.tool("session_get", map[string]any{"id": doc["session"]}, nil)
	if exchanges := result["structuredContent"].(map[string]any)["exchanges"].([]any); len(exchanges) != 1 {
		t.Fatalf("session_get: %v", result)
	}
	// Protocol errors for what is not a tool or a method.
	answer, _ = c.call("tools/call", map[string]any{"name": "nothing"})
	if e, _ := answer["error"].(map[string]any); e == nil || e["code"] != float64(-32602) {
		t.Fatalf("an unknown tool: %v", answer)
	}
	answer, _ = c.call("resources/list", nil)
	if e, _ := answer["error"].(map[string]any); e == nil || e["code"] != float64(-32601) {
		t.Fatalf("an unknown method: %v", answer)
	}

	// The input ends: the process exits with 0.
	c.in.Close()
	r := m.wait(c.p)
	if r.status != exitOK {
		t.Fatalf("exit status %d\n%s", r.status, r.stderr)
	}
	// Standard output held protocol messages only; the log is on standard
	// error and holds no question or answer.
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg["jsonrpc"] != "2.0" {
			t.Fatalf("a line of standard output is not a protocol message: %q", line)
		}
	}
	if !strings.Contains(r.stderr, "idxr: mcp ask ok ") || strings.Contains(r.stderr, "pricing") || strings.Contains(r.stderr, "twenty") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if after := tree(t, m.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n%s", before, after)
	}
}

// mcp-server 6.1: an interrupt while an index run is active cancels the run
// and exits with the status of the signal; a conflict is a tool error.
func TestMCPProcessInterrupted(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	for i, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		// A note the index does not hold yet, so the run has a passage to
		// embed and waits on the backend.
		note := filepath.Join(m.notes, "mcp"+string(rune('a'+i))+".md")
		if err := os.WriteFile(note, []byte("# MCP\n\nA note added before this run, so that it has a passage to embed.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })
		c := m.startMCP("--workspace", "default")
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18"})
		result, _ := c.tool("index_start", nil, map[string]any{"progressToken": 7})
		if result["isError"] != false {
			t.Fatalf("index_start: %v", result)
		}
		// Wait for the run to reach the embeddings, then start another.
		until(t, "the embed phase", func() bool {
			result, _ = c.tool("index_status", nil, nil)
			st, _ := result["structuredContent"].(map[string]any)
			return st["active"] == true && st["phase"] == "embed"
		})
		result, _ = c.tool("index_start", nil, nil)
		if text := result["content"].([]any)[0].(map[string]any)["text"].(string); result["isError"] != true || !strings.Contains(text, "already active") {
			t.Fatalf("a second start: %v", result)
		}
		c.p.cmd.Process.Signal(sig)
		r := m.wait(c.p)
		if r.status != 128+int(sig) {
			t.Fatalf("exit status after %v: %d\n%s", sig, r.status, r.stderr)
		}
		srv.Set(func(s *llmtest.Server) { s.BlockEmbed = false })
		// The run was cancelled and the index is whole.
		wantStatus(t, m.run("", "index", "--quiet"), exitOK)
	}
	// A state directory inside a workspace folder: the process does not
	// start, and writes nothing to standard output.
	m2 := newMachine(t, fixtureNotes(t), nil)
	m2.env = append(m2.env, "XDG_STATE_HOME="+m2.notes)
	r := m2.run("", "mcp")
	if r.status != exitFailure || r.stdout != "" || !strings.Contains(r.stderr, "The state directory") {
		t.Fatalf("a state directory inside the folder: %d %q %q", r.status, r.stdout, r.stderr)
	}
	r = m2.run("", "serve")
	if r.status != exitFailure || r.stdout != "" || !strings.Contains(r.stderr, "The state directory") || strings.Contains(r.stderr, "Listening") {
		t.Fatalf("serve with a state directory inside the folder: %d %q %q", r.status, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(m2.notes, "idxr")); !os.IsNotExist(err) {
		t.Fatalf("the state directory was created inside the folder: %v", err)
	}
}
