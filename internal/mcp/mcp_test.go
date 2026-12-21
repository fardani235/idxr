package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/mcp"
)

func TestMain(m *testing.M) {
	llm.StubRetryWaits()
	os.Exit(m.Run())
}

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

// client is the other end of an MCP session.
type client struct {
	t     *testing.T
	in    io.WriteCloser
	msgs  chan map[string]any
	ended chan error
	log   *syncBuffer
	next  int

	mu    sync.Mutex
	notes []map[string]any
	// every line the server wrote, as it wrote it
	lines []string
}

// connect starts a session with a service over a pair of pipes.
func connect(t *testing.T, svc *api.Service) *client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &client{t: t, in: inW, msgs: make(chan map[string]any, 256), ended: make(chan error, 1), log: &syncBuffer{}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		err := mcp.Serve(ctx, svc, "test", inR, outW, c.log)
		outW.Close()
		c.ended <- err
	}()
	go func() {
		defer close(c.msgs)
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			line := sc.Text()
			c.mu.Lock()
			c.lines = append(c.lines, line)
			c.mu.Unlock()
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Errorf("standard output holds a line that is not JSON: %q", line)
				continue
			}
			c.msgs <- m
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		cancel()
	})
	return c
}

// raw writes one line as it is.
func (c *client) raw(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatalf("write to the server: %v", err)
	}
}

// read returns the next message that is not a notification; notifications
// are kept aside.
func (c *client) read() map[string]any {
	c.t.Helper()
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatal("the server closed its output")
			}
			if _, isNote := m["method"]; isNote {
				c.mu.Lock()
				c.notes = append(c.notes, m)
				c.mu.Unlock()
				continue
			}
			return m
		case <-time.After(60 * time.Second):
			c.t.Fatal("the server did not answer")
		}
	}
}

// request sends a request and returns its answer.
func (c *client) request(method string, params any) map[string]any {
	c.t.Helper()
	c.next++
	id := c.next
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	data, _ := json.Marshal(msg)
	c.raw(string(data))
	m := c.read()
	if m["id"] != float64(id) || m["jsonrpc"] != "2.0" {
		c.t.Fatalf("answer to request %d: %v", id, m)
	}
	return m
}

// result is the result of a request that must succeed.
func (c *client) result(method string, params any) map[string]any {
	c.t.Helper()
	m := c.request(method, params)
	res, ok := m["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("%s: %v", method, m)
	}
	return res
}

// protocolError is the code of a request that must fail as a protocol error.
func (c *client) protocolError(method string, params any) float64 {
	c.t.Helper()
	m := c.request(method, params)
	e, ok := m["error"].(map[string]any)
	if !ok || m["result"] != nil || e["message"] == "" {
		c.t.Fatalf("%s: not a protocol error: %v", method, m)
	}
	return e["code"].(float64)
}

// called is the result of one tool call.
type called struct {
	isError    bool
	text       string
	structured map[string]any
	raw        map[string]any
}

func (c *client) tool(name string, args any) called {
	c.t.Helper()
	return c.toolWith(name, args, nil)
}

func (c *client) toolWith(name string, args any, meta any) called {
	c.t.Helper()
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	if meta != nil {
		params["_meta"] = meta
	}
	res := c.result("tools/call", params)
	content, _ := res["content"].([]any)
	if len(content) != 1 {
		c.t.Fatalf("%s: content %v", name, res)
	}
	item := content[0].(map[string]any)
	if item["type"] != "text" {
		c.t.Fatalf("%s: content %v", name, item)
	}
	out := called{raw: res, text: item["text"].(string)}
	out.isError, _ = res["isError"].(bool)
	out.structured, _ = res["structuredContent"].(map[string]any)
	if out.isError && out.structured != nil {
		c.t.Fatalf("%s: a tool error carries structured content: %v", name, res)
	}
	if !out.isError && out.structured == nil {
		c.t.Fatalf("%s: a result carries no structured content: %v", name, res)
	}
	return out
}

// ok is a tool call that must succeed.
func (c *client) ok(name string, args any) called {
	c.t.Helper()
	r := c.tool(name, args)
	if r.isError {
		c.t.Fatalf("%s failed: %s", name, r.text)
	}
	return r
}

// fails is a tool call that must be a tool error whose text holds say.
func (c *client) fails(name string, args any, say string) called {
	c.t.Helper()
	r := c.tool(name, args)
	if !r.isError || !strings.Contains(r.text, say) {
		c.t.Fatalf("%s: error %v, text %q, want an error with %q", name, r.isError, r.text, say)
	}
	return r
}

// notifications are the notifications received so far for a method.
func (c *client) notifications(method string) []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []map[string]any
	for _, n := range c.notes {
		if n["method"] == method {
			out = append(out, n["params"].(map[string]any))
		}
	}
	return out
}

// drain reads messages until cond holds, keeping notifications.
func (c *client) drain(what string, cond func() bool) {
	c.t.Helper()
	deadline := time.After(60 * time.Second)
	for !cond() {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatalf("the server closed its output while waiting for %s", what)
			}
			if _, isNote := m["method"]; !isNote {
				c.t.Fatalf("an answer nobody asked for: %v", m)
			}
			c.mu.Lock()
			c.notes = append(c.notes, m)
			c.mu.Unlock()
		case <-time.After(5 * time.Millisecond):
			// Nothing arrived; the condition may hold all the same.
		case <-deadline:
			c.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// session is a desk with a configuration, an index, and an MCP session.
func session(t *testing.T, fn func(*config.Config)) (*apitest.Desk, *api.Service, *client) {
	t.Helper()
	d := apitest.New(t)
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)
	c.result("initialize", map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	c.raw(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return d, svc, c
}

var toolNames = []string{
	"workspaces", "contents", "search", "ask", "citation", "related", "index_status", "index_start", "index_cancel", "sessions", "session_get",
	"session_delete", "bookmarks", "bookmark_toggle", "doctor", "models", "filters", "estimate",
}

// mcp-server 6.1: the handshake names the server, the versions, the tools
// capability and nothing else, and the three rules.
func TestInitialize(t *testing.T) {
	c := connect(t, apitest.New(t).Service())
	res := c.result("initialize", map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	info := res["serverInfo"].(map[string]any)
	if info["name"] != "idxr" || info["version"] != "test" || res["protocolVersion"] != mcp.ProtocolVersion {
		t.Fatalf("initialize: %v", res)
	}
	caps := res["capabilities"].(map[string]any)
	if _, ok := caps["tools"].(map[string]any); !ok || len(caps) != 1 {
		t.Fatalf("capabilities: %v", caps)
	}
	for _, absent := range []string{"resources", "prompts", "logging", "completions"} {
		if _, has := caps[absent]; has {
			t.Fatalf("the server advertises %s", absent)
		}
	}
	instructions, _ := res["instructions"].(string)
	for _, rule := range []string{"workspace", "active workspace", "session", "nothing is stored", "citation", "do not guess a line"} {
		if !strings.Contains(instructions, rule) {
			t.Fatalf("the instructions do not say %q: %s", rule, instructions)
		}
	}
	// An older version the server knows is agreed to; one it does not know
	// is answered with its own.
	if res := c.result("initialize", map[string]any{"protocolVersion": "2024-11-05"}); res["protocolVersion"] != "2024-11-05" {
		t.Fatalf("an older version: %v", res["protocolVersion"])
	}
	if res := c.result("initialize", map[string]any{"protocolVersion": "1999-01-01"}); res["protocolVersion"] != mcp.ProtocolVersion {
		t.Fatalf("an unknown version: %v", res["protocolVersion"])
	}
	if code := c.protocolError("initialize", nil); code != -32602 {
		t.Fatalf("initialize without parameters: %v", code)
	}
	if res := c.result("ping", nil); len(res) != 0 {
		t.Fatalf("ping: %v", res)
	}
	// The methods of capabilities the server does not have are not methods.
	for _, method := range []string{"resources/list", "resources/read", "prompts/list", "prompts/get", "completion/complete", "logging/setLevel", "nothing", ""} {
		if code := c.protocolError(method, map[string]any{}); code != -32601 {
			t.Fatalf("%q: code %v", method, code)
		}
	}
}

// mcp-server 6.2: the eighteen tools, each with its schemas, its inputs, and
// its annotations.
func TestToolCatalog(t *testing.T) {
	srv := llmtest.NewServer(llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(nil)
	c := connect(t, d.Service())
	list := func() map[string]map[string]any {
		t.Helper()
		res := c.result("tools/list", nil)
		out := map[string]map[string]any{}
		var order []string
		for _, item := range res["tools"].([]any) {
			tool := item.(map[string]any)
			out[tool["name"].(string)] = tool
			order = append(order, tool["name"].(string))
		}
		if strings.Join(order, " ") != strings.Join(toolNames, " ") {
			t.Fatalf("tools:\n got %v\nwant %v", order, toolNames)
		}
		return out
	}
	tools := list()
	if len(tools) != 18 {
		t.Fatalf("%d tools", len(tools))
	}
	// No tool writes the configuration, syncs mail, runs the evaluation,
	// maintains the cache, or opens the setup screen.
	for name := range tools {
		for _, never := range []string{"config", "mail", "eval", "cache", "setup", "confirm", "web", "google", "db", "export"} {
			if strings.Contains(name, never) {
				t.Errorf("the tool %s is one the server must not have", name)
			}
		}
	}

	workspaceScoped := map[string]bool{"contents": true, "search": true, "ask": true, "citation": true, "related": true, "index_status": true, "index_start": true,
		"index_cancel": true, "sessions": true, "bookmarks": true, "doctor": true, "estimate": true}
	required := map[string]string{"search": "question", "ask": "question", "citation": "path", "related": "path", "session_get": "id", "session_delete": "id",
		"bookmark_toggle": "exchange session"}
	readOnly := map[string]bool{"workspaces": true, "contents": true, "search": true, "citation": true, "related": true, "index_status": true, "sessions": true,
		"session_get": true, "bookmarks": true, "doctor": true, "models": true, "filters": true, "estimate": true}
	for name, tool := range tools {
		if len(tool["description"].(string)) < 20 {
			t.Errorf("%s: description %q", name, tool["description"])
		}
		in, _ := tool["inputSchema"].(map[string]any)
		out, _ := tool["outputSchema"].(map[string]any)
		if in["type"] != "object" || out["type"] != "object" || in["additionalProperties"] != false {
			t.Errorf("%s: schemas %v %v", name, in, out)
			continue
		}
		if props, _ := out["properties"].(map[string]any); len(props) == 0 {
			t.Errorf("%s: the output schema names no property", name)
		}
		props, _ := in["properties"].(map[string]any)
		if _, has := props["workspace"]; has != workspaceScoped[name] {
			t.Errorf("%s: workspace input %v, want %v", name, has, workspaceScoped[name])
		}
		if _, has := props["folder"]; has {
			t.Errorf("%s takes a folder", name)
		}
		var req []string
		for _, r := range in["required"].([]any) {
			req = append(req, r.(string))
		}
		sort.Strings(req)
		if strings.Join(req, " ") != required[name] {
			t.Errorf("%s: required %v, want %q", name, req, required[name])
		}
		for _, r := range req {
			if _, has := props[r]; !has {
				t.Errorf("%s requires %s, which is not a property", name, r)
			}
		}
		ann, _ := tool["annotations"].(map[string]any)
		if len(ann) != 4 {
			t.Errorf("%s: annotations %v", name, ann)
			continue
		}
		if ann["readOnlyHint"] != readOnly[name] {
			t.Errorf("%s: readOnlyHint %v", name, ann["readOnlyHint"])
		}
		if ann["destructiveHint"] != (name == "session_delete") {
			t.Errorf("%s: destructiveHint %v", name, ann["destructiveHint"])
		}
		// With a local configuration, only ask and doctor reach outside.
		if ann["openWorldHint"] != (name == "ask" || name == "doctor") {
			t.Errorf("%s: openWorldHint %v", name, ann["openWorldHint"])
		}
		if readOnly[name] && ann["idempotentHint"] != true {
			t.Errorf("%s: a read is not idempotent", name)
		}
	}
	for _, name := range []string{"ask", "session_delete", "index_start", "index_cancel", "bookmark_toggle"} {
		if ann := tools[name]["annotations"].(map[string]any); ann["idempotentHint"] != false || ann["readOnlyHint"] != false {
			t.Errorf("%s: %v", name, ann)
		}
	}
	// The optional inputs of the tools that have them.
	for name, want := range map[string]string{
		"ask": "question session workspace", "citation": "char_end char_start first_line heading kind last_line page path workspace",
		"sessions": "all workspace", "bookmark_toggle": "citation exchange session", "workspaces": "", "models": "", "filters": "", "contents": "workspace",
	} {
		props := tools[name]["inputSchema"].(map[string]any)["properties"].(map[string]any)
		var got []string
		for k := range props {
			got = append(got, k)
		}
		sort.Strings(got)
		if strings.Join(got, " ") != want {
			t.Errorf("%s: inputs %v, want %q", name, got, want)
		}
	}

	// With remote embeddings, search and index_start reach outside too.
	d.Configure(apitest.HybridRemote(srv))
	tools = list()
	for name, tool := range tools {
		want := name == "ask" || name == "doctor" || name == "search" || name == "index_start"
		if got := tool["annotations"].(map[string]any)["openWorldHint"]; got != want {
			t.Errorf("with remote embeddings, %s: openWorldHint %v", name, got)
		}
	}
	// Remote chat alone does not make search or index_start reach outside.
	d.Configure(apitest.RemoteChat(srv))
	tools = list()
	for _, name := range []string{"search", "index_start"} {
		if tools[name]["annotations"].(map[string]any)["openWorldHint"] != false {
			t.Errorf("with remote chat only, %s is open-world", name)
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("listing the tools contacted the endpoint %d times", n)
	}
}

// mcp-server 6.4: what is wrong with a message is a protocol error; what is
// wrong with the arguments of a known tool is a tool error.
func TestProtocolAndToolErrors(t *testing.T) {
	d, _, c := session(t, nil)

	// Messages that are not requests.
	for line, code := range map[string]float64{
		`{"jsonrpc":"2.0","id":1,"method":`:          -32700,
		`not json`:                                   -32700,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`: -32600,
		`"ping"`: -32600,
		`{"jsonrpc":"1.0","id":7,"method":"ping"}`:                                                   -32600,
		`{"id":7,"method":"ping"}`:                                                                   -32600,
		`{"jsonrpc":"2.0","id":7}`:                                                                   -32600,
		`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`:                                             -32600,
		`{"jsonrpc":"2.0","id":true,"method":"ping"}`:                                                -32600,
		`{"jsonrpc":"2.0","id":7,"method":7}`:                                                        -32600,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call"}`:                                             -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":7}`:                                  -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"arguments":{}}}`:                   -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":7}}`:                         -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"nothing"}}`:                 -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"ASK","arguments":{}}}`:      -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"filters","arguments":[]}}`:  -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"filters","arguments":"x"}}`: -32602,
		`{"jsonrpc":"2.0","id":7,"method":"tools/list","params":[]}`:                                 -32602,
		`{"jsonrpc":"2.0","id":"x","method":"nothing/here"}`:                                         -32601,
	} {
		c.raw(line)
		m := c.read()
		e, _ := m["error"].(map[string]any)
		if e == nil || e["code"] != code || m["result"] != nil || m["jsonrpc"] != "2.0" {
			t.Errorf("%s:\n got %v, want code %v", line, m, code)
		}
		if _, has := m["id"]; !has {
			t.Errorf("%s: the answer has no id: %v", line, m)
		}
	}
	// A message longer than the server reads is refused, and the session
	// goes on.
	c.raw(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("y", 1<<20) + `"}}`)
	if e, _ := c.read()["error"].(map[string]any); e == nil || e["code"] != float64(-32600) {
		t.Fatalf("a long message: %v", e)
	}
	// A notification is never answered, whatever it is; an empty line and an
	// answer to nothing are not messages.
	c.raw(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	c.raw(`{"jsonrpc":"2.0","method":"nothing/here","params":{}}`)
	c.raw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":999}}`)
	c.raw(`{"jsonrpc":"1.0","method":"notifications/cancelled","params":{"requestId":999}}`)
	c.raw(`{"jsonrpc":"2.0"}`)
	c.raw(``)
	c.raw(`{"jsonrpc":"2.0","id":5,"result":{}}`)
	if res := c.result("ping", nil); len(res) != 0 {
		t.Fatalf("ping after the notifications: %v", res)
	}

	// Arguments that a known tool does not take: a tool error that names
	// the field, and nothing is done.
	before := apitest.Tree(t, d.Base)
	for _, tc := range []struct {
		tool string
		args any
		say  string
	}{
		{"search", map[string]any{}, "question"},
		{"search", map[string]any{"question": ""}, "question"},
		{"search", map[string]any{"question": strings.Repeat("x", 2001)}, "question"},
		{"search", map[string]any{"question": "q", "surprise": 1}, "surprise"},
		{"search", map[string]any{"question": "q", "folder": "/tmp"}, "folder"},
		{"search", map[string]any{"question": 7}, "question"},
		{"search", map[string]any{"question": "kind:spreadsheet q"}, "kind"},
		{"ask", map[string]any{"workspace": "default"}, "question"},
		{"ask", map[string]any{"question": "q", "stream": true}, "stream"},
		{"ask", map[string]any{"question": "q", "folder": d.Notes}, "folder"},
		{"citation", map[string]any{"page": 1}, "path"},
		{"citation", map[string]any{"path": "pricing.md"}, "locator"},
		{"citation", map[string]any{"path": "pricing.md", "page": -1}, "page"},
		{"citation", map[string]any{"path": "pricing.md", "page": "one"}, "page"},
		{"session_get", map[string]any{}, "id"},
		{"session_get", map[string]any{"id": "x", "workspace": "default"}, "workspace"},
		{"session_delete", map[string]any{"id": ""}, "id"},
		{"bookmark_toggle", map[string]any{"session": "20260101T000000-abcdef"}, "exchange"},
		{"bookmark_toggle", map[string]any{"exchange": 1}, "session"},
		{"bookmark_toggle", map[string]any{"session": "20260101T000000-abcdef", "exchange": 1, "citation": -2}, "citation"},
		{"bookmark_toggle", map[string]any{"session": "20260101T000000-abcdef", "exchange": 1, "workspace": "default"}, "workspace"},
		{"sessions", map[string]any{"all": "yes"}, "all"},
		{"sessions", map[string]any{"all": true, "workspace": "default"}, "all"},
		{"workspaces", map[string]any{"workspace": "default"}, "workspace"},
		{"models", map[string]any{"x": 1}, "x"},
		{"filters", map[string]any{"folder": "/"}, "folder"},
		{"index_start", map[string]any{"folder": d.Notes}, "folder"},
		{"index_status", map[string]any{"workspace": 7}, "workspace"},
		{"doctor", map[string]any{"folder": d.Notes}, "folder"},
		{"estimate", map[string]any{"workspace": "default", "model": "x"}, "model"},
		{"contents", map[string]any{"folder": d.Notes}, "folder"},
		{"contents", map[string]any{"workspace": "default", "depth": 1}, "depth"},
		{"contents", map[string]any{"workspace": 7}, "workspace"},
	} {
		c.fails(tc.tool, tc.args, tc.say)
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a refused call changed something:\n%v\n%v", before, after)
	}
	// What does not exist is a tool error too.
	c.fails("search", map[string]any{"question": "q", "workspace": "nowhere"}, "no workspace named")
	c.fails("session_get", map[string]any{"id": "20260101T000000-abcdef"}, "no session")
	c.fails("session_delete", map[string]any{"id": "20260101T000000-abcdef"}, "no session")
	c.fails("citation", map[string]any{"path": "gone.md", "page": 1}, "no passage")
	c.fails("index_cancel", nil, "No index run")
	c.fails("bookmark_toggle", map[string]any{"session": "20260101T000000-abcdef", "exchange": 1}, "no such")
	c.fails("ask", map[string]any{"question": "q", "session": "20260101T000000-abcdef"}, "no session")
	// Arguments may be absent or null for a tool that needs none.
	c.raw(`{"jsonrpc":"2.0","id":"n","method":"tools/call","params":{"name":"filters","arguments":null}}`)
	if res, _ := c.read()["result"].(map[string]any); res == nil || res["isError"] != false {
		t.Fatalf("null arguments: %v", res)
	}
}

// mcp-server 6.3: every tool, over the shared core.
func TestTools(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d, svc, c := session(t, apitest.LocalChat(srv))
	// Whatever the tools do, the configuration and the folder stay as they
	// are: no tool writes a setting, and none writes inside the folder.
	configBefore, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	folderBefore := apitest.Tree(t, d.Notes)
	defer func() {
		if after, err := os.ReadFile(d.ConfigPath); err != nil || !bytes.Equal(after, configBefore) {
			t.Errorf("a tool changed the configuration: %v", err)
		}
		if after := apitest.Tree(t, d.Notes); fmt.Sprint(after) != fmt.Sprint(folderBefore) {
			t.Errorf("a tool wrote inside the folder:\n%v\n%v", folderBefore, after)
		}
	}()

	// workspaces, models, filters.
	r := c.ok("workspaces", nil)
	if r.structured["active"] != "default" || len(r.structured["workspaces"].([]any)) != 1 {
		t.Fatalf("workspaces: %v", r.structured)
	}
	r = c.ok("models", map[string]any{})
	if chat, _ := r.structured["chat"].(map[string]any); chat["model"] != "qwen-test" || chat["context_source"] != "unknown" || r.structured["embedding"] != nil {
		t.Fatalf("models: %v", r.structured)
	}
	r = c.ok("filters", nil)
	if len(r.structured["filters"].([]any)) != 7 || len(r.structured["kinds"].([]any)) != 8 {
		t.Fatalf("filters: %v", r.structured)
	}
	// The text of a result that is its data is that data.
	var again map[string]any
	if err := json.Unmarshal([]byte(r.text), &again); err != nil || fmt.Sprint(again) != fmt.Sprint(r.structured) {
		t.Fatalf("the text of filters is not its data: %q", r.text)
	}

	// search: the data, and the passages as a person reads them.
	chats := srv.Count("/api/chat")
	r = c.ok("search", map[string]any{"question": "what is the pricing floor?"})
	hits := r.structured["hits"].([]any)
	hit := hits[0].(map[string]any)
	if r.structured["mode"] != "keyword" || hit["number"] != float64(1) || hit["path"] != "pricing.md" || hit["kind"] != "markdown" ||
		!strings.Contains(r.text, "[1] pricing.md lines 1-3 Pricing") || !strings.Contains(r.text, "twenty dollars") {
		t.Fatalf("search: %v\n%s", r.structured, r.text)
	}
	for _, key := range []string{"mode", "notice", "filters", "hits", "dropped"} {
		if _, ok := r.structured[key]; !ok {
			t.Fatalf("search has no %s", key)
		}
	}
	if srv.Count("/api/chat") != chats {
		t.Fatal("search asked the chat model")
	}
	// The same search through the core is the same document.
	direct, _, fail := svc.Search(context.Background(), api.SearchRequest{Question: "what is the pricing floor?"})
	want, _ := json.Marshal(direct)
	var wantMap map[string]any
	json.Unmarshal(want, &wantMap)
	if fail != nil || fmt.Sprint(wantMap) != fmt.Sprint(r.structured) {
		t.Fatalf("search through MCP differs from the core:\n%v\n%v", r.structured, wantMap)
	}

	// citation: by the fields of the hit.
	r = c.ok("citation", map[string]any{"path": hit["path"], "kind": hit["kind"], "heading": hit["heading"],
		"first_line": hit["first_line"], "last_line": hit["last_line"], "char_start": hit["char_start"], "char_end": hit["char_end"]})
	if r.structured["text"] != hit["text"] || r.structured["locator"] != hit["locator"] || !strings.Contains(r.text, "twenty dollars") {
		t.Fatalf("citation: %v", r.structured)
	}

	// ask: one-shot, then a new session, then continued.
	r = c.ok("ask", map[string]any{"question": "what is the pricing floor?"})
	if r.structured["outcome"] != "answered" || r.structured["session"] != "" || r.structured["session_saved"] != false ||
		!strings.Contains(r.text, "[1]") || !strings.Contains(r.text, "[1] pricing.md lines 1-3 Pricing") {
		t.Fatalf("ask: %v\n%s", r.structured, r.text)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a one-shot ask created the store: %v", err)
	}
	if n := len(c.notifications("notifications/progress")) + len(c.notifications("notifications/message")); n != 0 {
		t.Fatalf("ask sent %d notifications", n)
	}
	r = c.ok("ask", map[string]any{"question": "what is the pricing floor?", "session": "new"})
	id, _ := r.structured["session"].(string)
	if !conversation.ValidID(id) || r.structured["session_saved"] != true || !strings.Contains(r.text, "Session "+id+" (saved)") {
		t.Fatalf("ask in a new session: %v\n%s", r.structured, r.text)
	}
	r = c.ok("ask", map[string]any{"question": "and when is it paid?", "session": id, "workspace": "default"})
	if r.structured["session"] != id || r.structured["session_saved"] != true || r.structured["outcome"] != "answered" {
		t.Fatalf("ask in the session: %v", r.structured)
	}
	// The outcomes that are not answers are results, with the outcome.
	r = c.ok("ask", map[string]any{"question": "zebra quantum chromodynamics"})
	if r.structured["outcome"] != "no_passages" || !strings.Contains(r.text, "Nothing relevant") {
		t.Fatalf("no passages: %v\n%s", r.structured, r.text)
	}
	srv.Set(func(m *llmtest.Server) { m.DropChat, m.DropAfter = -1, 3 })
	r = c.ok("ask", map[string]any{"question": "what is the pricing floor?"})
	if r.structured["outcome"] != "model_failed" || r.structured["answer"] == "" {
		t.Fatalf("an error after text: %v", r.structured)
	}
	srv.Set(func(m *llmtest.Server) { m.DropChat, m.DropAfter = 0, 0 })
	// A model that fails before text is a tool error that names the cause.
	srv.Fail("/api/chat", -1, 500, "")
	c.fails("ask", map[string]any{"question": "what is the pricing floor?"}, "The chat model failed")
	srv.ClearFaults()

	// sessions, session_get, bookmarks.
	r = c.ok("sessions", nil)
	list := r.structured["sessions"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != id || list[0].(map[string]any)["exchanges"] != float64(2) {
		t.Fatalf("sessions: %v", r.structured)
	}
	if r = c.ok("sessions", map[string]any{"all": true}); len(r.structured["sessions"].([]any)) != 1 {
		t.Fatalf("all sessions: %v", r.structured)
	}
	r = c.ok("session_get", map[string]any{"id": id})
	exchanges := r.structured["exchanges"].([]any)
	if len(exchanges) != 2 || exchanges[1].(map[string]any)["exchange"] != float64(2) || r.structured["session"].(map[string]any)["id"] != id {
		t.Fatalf("session_get: %v", r.structured)
	}
	r = c.ok("bookmark_toggle", map[string]any{"session": id, "exchange": 2})
	if mark, _ := r.structured["bookmark"].(map[string]any); r.structured["added"] != true || r.structured["removed"] != false ||
		mark["exchange"] != float64(2) || mark["question"] != "and when is it paid?" {
		t.Fatalf("bookmark added: %v", r.structured)
	}
	if r = c.ok("bookmarks", nil); len(r.structured["bookmarks"].([]any)) != 1 {
		t.Fatalf("bookmarks: %v", r.structured)
	}
	r = c.ok("bookmark_toggle", map[string]any{"session": id, "exchange": 2, "citation": 0})
	if _, has := r.structured["bookmark"]; r.structured["added"] != false || r.structured["removed"] != true || has {
		t.Fatalf("bookmark removed: %v", r.structured)
	}

	// doctor and estimate.
	r = c.ok("doctor", nil)
	if checks := r.structured["checks"].([]any); len(checks) == 0 || checks[0].(map[string]any)["name"] == "" || r.structured["command"] != "doctor" {
		t.Fatalf("doctor: %v", r.structured)
	}
	r = c.ok("estimate", map[string]any{"workspace": "default"})
	if r.structured["passages"] != float64(0) || r.structured["remote"] != false || r.structured["cost_usd"] != float64(0) {
		t.Fatalf("estimate: %v", r.structured)
	}

	// session_delete removes the conversation, and no file or note.
	notes := apitest.Tree(t, d.Notes)
	r = c.ok("session_delete", map[string]any{"id": id})
	if r.structured["session"] != id || r.structured["deleted"] != true {
		t.Fatalf("session_delete: %v", r.structured)
	}
	c.fails("session_get", map[string]any{"id": id}, "no session")
	if fmt.Sprint(apitest.Tree(t, d.Notes)) != fmt.Sprint(notes) {
		t.Fatal("deleting a session changed the folder")
	}

	// Standard output held protocol messages and nothing else, and the log
	// holds the tools and no question, answer, or passage.
	c.mu.Lock()
	lines := append([]string(nil), c.lines...)
	c.mu.Unlock()
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil || m["jsonrpc"] != "2.0" {
			t.Fatalf("a line of standard output is not a protocol message: %q", line)
		}
	}
	log := c.log.String()
	if !strings.Contains(log, "idxr: mcp ask ok ") || !strings.Contains(log, "idxr: mcp ask model_unavailable ") || !strings.Contains(log, "idxr: mcp search ok ") {
		t.Fatalf("the log:\n%s", log)
	}
	for _, forbidden := range []string{"pricing", "twenty dollars", "paid", "zebra", id} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
}

// mcp-server: a workspace is the one named, the one the server was started
// with, or the active one; doctor and the reads that need no configuration
// work without one.
func TestWorkspacesAndNoConfiguration(t *testing.T) {
	d := apitest.New(t)
	c := connect(t, d.Service())
	r := c.ok("workspaces", nil)
	if r.structured["active"] != "" || len(r.structured["workspaces"].([]any)) != 0 {
		t.Fatalf("workspaces: %v", r.structured)
	}
	if r = c.ok("models", nil); r.structured["chat"] != nil || r.structured["embedding"] != nil {
		t.Fatalf("models: %v", r.structured)
	}
	if r = c.ok("doctor", nil); r.structured["ok"] != false || len(r.structured["checks"].([]any)) == 0 {
		t.Fatalf("doctor: %v", r.structured)
	}
	c.fails("search", map[string]any{"question": "pricing"}, "no configuration")
	c.fails("index_status", nil, "no configuration")

	// A server started with a workspace uses it; a call may name another.
	_, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(addWork)
	opts := d.Options()
	opts.Workspace = "work"
	svc := api.New(opts)
	defer svc.Close()
	d.Index(svc, "")
	d.Index(svc, "default")
	c = connect(t, svc)
	if r = c.ok("search", map[string]any{"question": "budget review"}); len(r.structured["hits"].([]any)) == 0 {
		t.Fatalf("the server's workspace: %v", r.structured)
	}
	if r = c.ok("search", map[string]any{"question": "pricing floor"}); len(r.structured["hits"].([]any)) != 0 {
		t.Fatal("the default workspace of the server was not used")
	}
	if r = c.ok("search", map[string]any{"question": "pricing floor", "workspace": "default"}); len(r.structured["hits"].([]any)) == 0 {
		t.Fatalf("a named workspace: %v", r.structured)
	}
	if r = c.ok("index_status", nil); r.structured["workspace"] != "work" {
		t.Fatalf("index_status: %v", r.structured)
	}
	if r = c.ok("workspaces", nil); r.structured["default"] != "work" || r.structured["active"] != "default" {
		t.Fatalf("workspaces: %v", r.structured)
	}
}

// mcp-server 6.3, 6.4: an unconfirmed remote configuration is a tool error
// with the setup sentence, for the three tools that could send; nothing is
// sent, nothing is recorded, and the error holds no secret.
func TestEgressRefusal(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	d.Configure(func(c *config.Config) { apitest.RemoteChat(srv)(c); apitest.HybridRemote(srv)(c) })
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	c := connect(t, svc)

	before := apitest.Tree(t, d.Base)
	for _, tc := range []struct {
		tool string
		args any
	}{
		{"ask", map[string]any{"question": "what is the pricing floor?"}},
		{"ask", map[string]any{"question": "what is the pricing floor?", "session": "new"}},
		{"search", map[string]any{"question": "what is the pricing floor?"}},
		{"index_start", nil},
	} {
		r := c.fails(tc.tool, tc.args, "Run idxr --setup in a terminal")
		if !strings.Contains(r.text, "Nothing has been sent") || !strings.Contains(r.text, d.Notes) {
			t.Fatalf("%s: %s", tc.tool, r.text)
		}
		for _, secret := range []string{"sk-secret", srv.URL, "twenty dollars"} {
			if strings.Contains(r.text, secret) {
				t.Fatalf("%s: the error holds %q: %s", tc.tool, secret, r.text)
			}
		}
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a refused call changed something:\n%v\n%v", before, after)
	}
	// The local reads are not refused, and doctor reports.
	c.ok("citation", map[string]any{"path": "pricing.md", "heading": "Pricing"})
	c.ok("estimate", nil)
	c.ok("contents", nil)
	c.ok("index_status", nil)
	c.ok("sessions", nil)
	c.ok("bookmarks", nil)
	r := c.ok("models", nil)
	if strings.Contains(r.text, "sk-secret") || r.structured["embedding"].(map[string]any)["key_present"] != true {
		t.Fatalf("models: %s", r.text)
	}
	if r = c.ok("doctor", nil); r.structured["ok"] != false || strings.Contains(r.text, "sk-secret") {
		t.Fatalf("doctor: %s", r.text)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	c.fails("index_status", map[string]any{"workspace": "nowhere"}, "no workspace named")
}

// mcp-server 6.3: index_start returns at once, and with a progress token
// the run is followed by notifications that end with phase done.
func TestIndexProgress(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(apitest.HybridLocal(srv))
	svc := d.Service()
	c := connect(t, svc)

	message := func(n map[string]any) map[string]any {
		t.Helper()
		var m map[string]any
		text, _ := n["message"].(string)
		if err := json.Unmarshal([]byte(text), &m); err != nil || strings.Contains(text, "\n") || strings.Contains(text, ": ") {
			t.Fatalf("the message is not compact JSON: %q", text)
		}
		return m
	}
	final := func(token any) map[string]any {
		t.Helper()
		var last map[string]any
		c.drain("the last progress notification", func() bool {
			for _, n := range c.notifications("notifications/progress") {
				if n["progressToken"] == token && message(n)["phase"] == "done" {
					last = n
					return true
				}
			}
			return false
		})
		return last
	}

	c.fails("index_status", nil, "no index")
	// A whole run.
	r := c.toolWith("index_start", nil, map[string]any{"progressToken": "run-1"})
	if r.isError || r.structured["workspace"] != "default" || !strings.HasSuffix(r.structured["started"].(string), "Z") {
		t.Fatalf("index_start: %v %s", r.structured, r.text)
	}
	last := final("run-1")
	if m := message(last); m["cancelled"] != false || len(m) != 2 {
		t.Fatalf("the last notification: %v", last)
	}
	notes := c.notifications("notifications/progress")
	phases := map[string]bool{}
	for i, n := range notes {
		m := message(n)
		phase, _ := m["phase"].(string)
		phases[phase] = true
		if n["progressToken"] != "run-1" {
			t.Fatalf("notification %d has the token %v", i, n["progressToken"])
		}
		if _, ok := n["progress"].(float64); !ok {
			t.Fatalf("notification %d has no progress: %v", i, n)
		}
		if _, ok := n["total"].(float64); !ok {
			t.Fatalf("notification %d has no total: %v", i, n)
		}
		if phase == "done" && i != len(notes)-1 {
			t.Fatalf("a notification followed the last one: %v", notes[i+1:])
		}
		if phase == "embed" {
			plan, _ := m["plan"].(map[string]any)
			if plan == nil || plan["passages"] == float64(0) || n["total"] != plan["passages"] {
				t.Fatalf("an embed notification: %v", n)
			}
		} else if _, has := m["plan"]; has {
			t.Fatalf("a %s notification carries a plan: %v", phase, n)
		}
	}
	if !phases["files"] || !phases["embed"] || !phases["done"] {
		t.Fatalf("phases: %v", phases)
	}
	// The last one carries the last counts.
	if last["progress"] != notes[len(notes)-2]["progress"] || last["total"] != notes[len(notes)-2]["total"] {
		t.Fatalf("the last notification %v does not carry the counts of %v", last, notes[len(notes)-2])
	}
	r = c.ok("index_status", nil)
	if r.structured["active"] != false || r.structured["last_indexed_at"] == "" || r.structured["other_process"] != "" {
		t.Fatalf("index_status after the run: %v", r.structured)
	}

	// Without a token there is no notification.
	count := len(c.notifications("notifications/progress"))
	c.ok("index_start", nil)
	c.drain("the run to end", func() bool {
		st, fail := svc.IndexStatus(api.WorkspaceRequest{})
		return fail == nil && !st.Active
	})
	if n := len(c.notifications("notifications/progress")); n != count {
		t.Fatalf("a call without a progress token sent %d notifications", n-count)
	}

	// A run that stays active: status, a conflict, and a cancel whose last
	// notification says so.
	d.Write(d.Notes, "more.md", "# More\n\nAnother note, so that the next run has a passage to embed.\n")
	srv.Set(func(m *llmtest.Server) { m.BlockEmbed = true })
	defer close(srv.Release)
	c.toolWith("index_start", map[string]any{"workspace": "default"}, map[string]any{"progressToken": 42})
	c.drain("the embed phase", func() bool {
		st, fail := svc.IndexStatus(api.WorkspaceRequest{})
		return fail == nil && st.Active && st.Phase == "embed"
	})
	r = c.ok("index_status", nil)
	if r.structured["active"] != true || r.structured["phase"] != "embed" || r.structured["plan"] == nil || r.structured["total"] == float64(0) {
		t.Fatalf("index_status of an active run: %v", r.structured)
	}
	started := r.structured["last_indexed_at"]
	c.fails("index_start", nil, "already active")
	if st, _ := svc.IndexStatus(api.WorkspaceRequest{}); !st.Active {
		t.Fatal("the conflict stopped the run")
	}
	r = c.ok("index_cancel", nil)
	if r.structured["workspace"] != "default" || r.structured["cancelled"] != true {
		t.Fatalf("index_cancel: %v", r.structured)
	}
	last = final(float64(42))
	if m := message(last); m["cancelled"] != true {
		t.Fatalf("the last notification of a cancelled run: %v", last)
	}
	count = len(c.notifications("notifications/progress"))
	r = c.ok("index_status", nil)
	if r.structured["active"] != false || r.structured["last_indexed_at"] != started {
		t.Fatalf("index_status after the cancel: %v", r.structured)
	}
	c.fails("index_cancel", nil, "No index run")
	time.Sleep(50 * time.Millisecond)
	c.ok("filters", nil)
	if n := len(c.notifications("notifications/progress")); n != count {
		t.Fatalf("%d notifications followed the last one of a cancelled run", n-count)
	}
}

// mcp-server 6.1: when the input ends or the session is stopped, the calls
// that are running stop, and closing the service cancels the index run.
func TestShutdown(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(apitest.HybridLocal(srv))
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)

	// A cancelled notification stops a call; it is not answered.
	srv.Set(func(m *llmtest.Server) { m.BlockAfter = 2 })
	defer close(srv.Release)
	chats := srv.Count("/api/chat")
	c.raw(`{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"ask","arguments":{"question":"what is the pricing floor?"}}}`)
	for srv.Count("/api/chat") == chats {
		time.Sleep(time.Millisecond)
	}
	// The session answers other requests meanwhile.
	if res := c.result("ping", nil); len(res) != 0 {
		t.Fatalf("ping during a call: %v", res)
	}
	// A second call with the id of one that is running is refused: the two
	// could not be told apart.
	c.raw(`{"jsonrpc":"2.0","id":"slow","method":"tools/call","params":{"name":"filters"}}`)
	if m := c.read(); m["id"] != "slow" || m["error"] == nil || m["error"].(map[string]any)["code"] != float64(-32600) {
		t.Fatalf("a call with an id in use: %v", m)
	}
	c.raw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"slow","reason":"test"}}`)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(c.log.String(), "mcp ask cancelled") {
		if time.Now().After(deadline) {
			t.Fatalf("the call was not cancelled:\n%s", c.log.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if res := c.result("ping", nil); len(res) != 0 {
		t.Fatalf("ping after a cancel: %v", res)
	}

	// An index run is active when the input ends.
	d.Write(d.Notes, "more.md", "# More\n\nAnother note, so that the next run has a passage to embed.\n")
	srv.Set(func(m *llmtest.Server) { m.BlockAfter = 0; m.BlockEmbed = true })
	c.toolWith("index_start", nil, map[string]any{"progressToken": "p"})
	c.drain("the embed phase", func() bool {
		st, fail := svc.IndexStatus(api.WorkspaceRequest{})
		return fail == nil && st.Active && st.Phase == "embed"
	})
	c.in.Close()
	select {
	case err := <-c.ended:
		if err != nil {
			t.Fatalf("the session ended with %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the session did not end when its input did")
	}
	// The run is the service's: closing it, as the command does, cancels it.
	if st, _ := svc.IndexStatus(api.WorkspaceRequest{}); !st.Active {
		t.Fatal("the run ended with the session, before the service was closed")
	}
	svc.Close()
	if st, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail != nil || st.Active {
		t.Fatalf("the run after the service was closed: %+v %v", st, fail)
	}
}

// A client that writes its requests and closes the pipe is answered: the
// end of the input does not stop a call that was read.
func TestPipedRequestsAreAnswered(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(apitest.LocalChat(srv))
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)
	c.raw(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	c.raw(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search","arguments":{"question":"pricing floor"}}}`)
	c.raw(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ask","arguments":{"question":"what is the pricing floor?"}}}`)
	c.in.Close()
	got := map[float64]map[string]any{}
	for len(got) < 3 {
		m := c.read()
		got[m["id"].(float64)] = m
	}
	for id := float64(2); id <= 3; id++ {
		res, _ := got[id]["result"].(map[string]any)
		if res == nil || res["isError"] != false || res["structuredContent"] == nil {
			t.Fatalf("request %v after the input ended: %v", id, got[id])
		}
	}
	select {
	case err := <-c.ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the session did not end")
	}
}
