package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"idxr/internal/api"
	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

// local-api, mcp-server 7.1: the README section about the two servers shows
// what the program does: its commands run, its example documents have the
// keys of the real ones, and its tables name the routes, the codes, and the
// tools the servers have.
func TestReadmeLocalAPISection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## The local API and the MCP server\n")
	if !found {
		t.Fatal("the README has no section about the local API and the MCP server")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := func(lang string) []string {
		var out []string
		rest := section
		for {
			_, after, ok := strings.Cut(rest, "```"+lang+"\n")
			if !ok {
				return out
			}
			body, tail, _ := strings.Cut(after, "```")
			out = append(out, strings.TrimSpace(body))
			rest = tail
		}
	}
	sh, js, txt := blocks("sh"), blocks("json"), blocks("text")
	if len(sh) != 4 || sh[0] != "./idxr serve" || sh[3] != "./idxr mcp" || !strings.HasPrefix(sh[1], "curl -s http://127.0.0.1:43210/v1/health") ||
		!strings.Contains(sh[2], "/v1/ask") || !strings.Contains(sh[2], "Authorization: Bearer") {
		t.Fatalf("the commands of the section: %q", sh)
	}
	if len(js) != 5 || len(txt) != 3 {
		t.Fatalf("%d json and %d text examples", len(js), len(txt))
	}

	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	m := newMachine(t, fixtureNotes(t), func(c *config.Config) {
		localChat(srv)(c)
		// A second workspace that is never indexed, for the error example.
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "empty", Folder: c.Workspaces[0].Folder + "/projects"})
	})
	wantStatus(t, m.run("", "index", "--quiet"), exitOK)

	// ./idxr serve: the line it prints has the form of the example.
	if !listenLine.MatchString(txt[0]) {
		t.Errorf("the start line of the README is not the form the program prints: %q", txt[0])
	}
	p := m.start("", "serve")
	addr, token := waitListen(t, p)
	call := func(method, path, body string) (int, string) {
		return httpCall(t, method, "http://"+addr+path, token, body)
	}

	// The health example is the document, key for key.
	status, body := httpCall(t, "GET", "http://"+addr+"/v1/health", "", "")
	if status != 200 || strings.TrimSpace(body) != js[0] {
		t.Errorf("health: README %s, program %s", js[0], body)
	}
	// The ask example has the keys of a real answer, and so do its
	// citations and its filters.
	status, body = call("POST", "/v1/ask", `{"question":"what is the pricing floor?"}`)
	real, shown := object(t, body), object(t, js[1])
	if status != 200 || strings.Join(keysOf(real), " ") != strings.Join(keysOf(shown), " ") {
		t.Errorf("ask keys:\nREADME  %v\nprogram %v", keysOf(shown), keysOf(real))
	}
	realCitation := real["citations"].([]any)[0].(map[string]any)
	shownCitation := shown["citations"].([]any)[0].(map[string]any)
	if strings.Join(keysOf(realCitation), " ") != strings.Join(keysOf(shownCitation), " ") {
		t.Errorf("citation keys:\nREADME  %v\nprogram %v", keysOf(shownCitation), keysOf(realCitation))
	}
	if a, b := keysOf(real["filters"].(map[string]any)), keysOf(shown["filters"].(map[string]any)); strings.Join(a, " ") != strings.Join(b, " ") {
		t.Errorf("filter keys: README %v, program %v", b, a)
	}
	// The error example is the error of a workspace with no index.
	status, body = call("POST", "/v1/search", `{"question":"pricing","workspace":"empty"}`)
	want := strings.Replace(js[2], "default", "empty", -1)
	if status != 404 || strings.TrimSpace(body) != want {
		t.Errorf("the error example:\nREADME  %s\nprogram %s", want, body)
	}

	// Every route of the table exists, and the table has every route.
	route := regexp.MustCompile("(?m)^\\| `(GET|POST|DELETE) (/v1/[^`]*)` \\|")
	rows := route.FindAllStringSubmatch(section, -1)
	if len(rows) != 21 {
		t.Fatalf("the route table has %d rows", len(rows))
	}
	for _, row := range rows {
		method, path := row[1], row[2]
		path = strings.NewReplacer("ID", "20260101T000000-abcdef", "SESSION", "20260101T000000-abcdef", "EXCHANGE", "1", "CITATION", "0").Replace(path)
		body := ""
		if method == "POST" {
			body = "{}"
		}
		status, text := call(method, path, body)
		if status == 405 || (status == 404 && strings.Contains(text, "no such path")) {
			t.Errorf("%s %s is in the README and is not a route: %d %s", method, path, status, text)
		}
		if status == 401 || status >= 500 {
			t.Errorf("%s %s: %d %s", method, path, status, text)
		}
	}
	// The access log example has the form of a real line.
	logLine := regexp.MustCompile(`^idxr: (GET|POST|DELETE) /v1/\S+ [0-9]{3} [0-9.]+(µs|ms|s) workspace=\S+ in=[0-9]+ out=[0-9]+$`)
	if !logLine.MatchString(txt[2]) {
		t.Errorf("the log line of the README: %q", txt[2])
	}
	logged := 0
	for _, line := range strings.Split(p.stderr.String(), "\n") {
		if strings.Contains(line, "/v1/") {
			logged++
			if !logLine.MatchString(line) {
				t.Errorf("a log line of the program does not have the documented form: %q", line)
			}
		}
	}
	if logged < 20 {
		t.Errorf("%d request lines were logged", logged)
	}
	p.cmd.Process.Signal(syscall.SIGINT)
	if r := m.wait(p); r.status != 130 || r.stdout != "" {
		t.Fatalf("serve: status %d, standard output %q", r.status, r.stdout)
	}

	// The codes of the table are the codes of the program, with their
	// statuses.
	code := regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\| ([0-9]{3}) \\|")
	codes := code.FindAllStringSubmatch(section, -1)
	if len(codes) != 10 {
		t.Fatalf("the code table has %d rows", len(codes))
	}
	for _, row := range codes {
		if got := (&api.Error{Code: row[1]}).Status(); row[2] != itoa(got) || (got == 500 && row[1] != "internal") {
			t.Errorf("the README gives %s the status %s; the program %d", row[1], row[2], got)
		}
	}

	// ./idxr mcp: the documented requests get answers with the documented
	// keys.
	c := m.startMCP()
	requests := strings.Split(js[3], "\n")
	answers := strings.Split(js[4], "\n")
	if len(requests) != 2 || len(answers) != 2 {
		t.Fatalf("%d MCP requests and %d answers in the README", len(requests), len(answers))
	}
	for i, line := range requests {
		if _, err := c.in.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
		got, shown := c.read(), object(t, answers[i])
		if strings.Join(keysOf(got), " ") != strings.Join(keysOf(shown), " ") || got["id"] != shown["id"] {
			t.Errorf("MCP answer %d: README %v, program %v", i+1, keysOf(shown), keysOf(got))
		}
		a, b := got["result"].(map[string]any), shown["result"].(map[string]any)
		if strings.Join(keysOf(a), " ") != strings.Join(keysOf(b), " ") {
			t.Errorf("MCP result %d: README %v, program %v", i+1, keysOf(b), keysOf(a))
		}
		if i == 0 {
			if a["protocolVersion"] != b["protocolVersion"] || !jsonEqual(a["serverInfo"], b["serverInfo"]) || !jsonEqual(a["capabilities"], b["capabilities"]) {
				t.Errorf("initialize: README %v, program %v", b, a)
			}
		} else if !jsonEqual(a["structuredContent"], b["structuredContent"]) || a["isError"] != b["isError"] {
			t.Errorf("filters: README %v, program %v", b, a)
		}
	}
	// The tool table names the seventeen tools, and what it says about each
	// is what its annotations say.
	answer, _ := c.call("tools/list", nil)
	tools := map[string]map[string]any{}
	var order []string
	for _, item := range answer["result"].(map[string]any)["tools"].([]any) {
		tool := item.(map[string]any)
		tools[tool["name"].(string)] = tool["annotations"].(map[string]any)
		order = append(order, tool["name"].(string))
	}
	row := regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\| [^|]*\\| ([^|]*)\\| ([^|]*)\\|$")
	var documented []string
	for _, r := range row.FindAllStringSubmatch(section, -1) {
		name, reads, outside := r[1], strings.TrimSpace(r[2]), strings.TrimSpace(r[3])
		ann, ok := tools[name]
		if !ok {
			continue // a row of another table
		}
		documented = append(documented, name)
		if ann["readOnlyHint"] != (reads == "yes") {
			t.Errorf("%s: the README says reads only %q; readOnlyHint is %v", name, reads, ann["readOnlyHint"])
		}
		if ann["destructiveHint"] != strings.Contains(reads, "destructive") {
			t.Errorf("%s: the README says %q; destructiveHint is %v", name, reads, ann["destructiveHint"])
		}
		// The configuration of this machine has no remote embedding model.
		if ann["openWorldHint"] != strings.HasPrefix(outside, "yes") {
			t.Errorf("%s: the README says reaches outside %q; openWorldHint is %v", name, outside, ann["openWorldHint"])
		}
		if ann["idempotentHint"] != (reads == "yes") {
			t.Errorf("%s: idempotentHint is %v", name, ann["idempotentHint"])
		}
	}
	if strings.Join(documented, " ") != strings.Join(order, " ") || len(order) != 17 {
		t.Errorf("the tool table:\nREADME  %v\nprogram %v", documented, order)
	}
	c.in.Close()
	if r := m.wait(c.p); r.status != exitOK {
		t.Fatalf("mcp: status %d\n%s", r.status, r.stderr)
	}

	for _, want := range []string{
		"`--listen ADDR`", "`--workspace NAME`", "`--token-file PATH`", "`127.0.0.1:0` by default", "`0.0.0.0`", "`127.0.0.2`",
		"32 random bytes written as base64url", "mode `0600`", "mode `0700`", "delete the file, and start it again", "`Host`",
		"no cross-origin header", "preflight", "`403\nforbidden_egress`", "idxr --setup", "No\nrequest records that confirmation",
		"`IDXR_FOLDER` is not read", "`\"session\":\"new\"`", "`\"session_saved\":false`", "`budget_dropped`", "`\"partial\":true`",
		"at most every 200 milliseconds", "`other_process`", "`last_indexed_at`", "64 KiB", "1 to 2000 characters", "ten\nminutes",
		"`Retry-After`", "130 or 143", "seventeen tools", "no resources and no prompts", "`readOnlyHint`", "`destructiveHint`",
		"`openWorldHint`", "`idempotentHint`", "`notifications/progress`", "`\"isError\":true`", "three rules",
		"state directory is inside the folder\nof a workspace",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the section lacks %q", want)
		}
	}
	whole := string(readme)
	for _, want := range []string{
		"| The token of the local API | `api.token` in `idxr/` under the user state directory",
		"| The time of the last completed index run | `last-indexed` beside the index",
		"- `idxr serve` listens on `127.0.0.1` or `[::1]` only",
		"[The local API and the MCP server](#the-local-api-and-the-mcp-server)",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("the README lacks %q", want)
		}
	}
}

func itoa(n int) string {
	data, _ := json.Marshal(n)
	return string(data)
}

// jsonEqual reports whether two decoded JSON values are the same.
func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
