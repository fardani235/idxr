package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// rawConfig is the configuration file as it is on disk.
func (d *desk) rawConfig() map[string]any {
	d.t.Helper()
	data, err := os.ReadFile(d.cfgPath)
	if err != nil {
		d.t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		d.t.Fatalf("%v: %s", err, data)
	}
	return raw
}

// writeConfig puts content where the configuration file is, with a time in
// the past so a rewrite shows.
func (d *desk) writeConfig(content string) {
	d.t.Helper()
	d.write(filepath.Dir(d.cfgPath), "config.json", content)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(d.cfgPath, past, past); err != nil {
		d.t.Fatal(err)
	}
}

// --- 3.1 dispatch, help, usage ---

func TestConfigDispatch(t *testing.T) {
	for _, c := range []struct {
		args    []string
		command string
		rest    []string
	}{
		{[]string{"config"}, "config", []string{}},
		{[]string{"config", "set", "--folder", "x"}, "config", []string{"set", "--folder", "x"}},
		{[]string{"config", "--json"}, "config", []string{"--json"}},
		{[]string{"./config"}, "", []string{"./config"}},
		{[]string{"Config"}, "", []string{"Config"}},
		{[]string{"set"}, "", []string{"set"}},
		{[]string{"notes", "config"}, "", []string{"notes", "config"}},
		{[]string{"--setup", "config"}, "", []string{"--setup", "config"}},
	} {
		command, rest := dispatch(c.args)
		if command != c.command || !reflect.DeepEqual(append([]string{}, rest...), c.rest) {
			t.Errorf("dispatch(%q) = %q, %q", c.args, command, rest)
		}
	}
	d := newDesk(t)
	d.configure(nil)
	for args, command := range map[string]string{"config --json": "config", "config set --json": "config set"} {
		r := d.run(strings.Fields(args)...)
		wantStatus(t, r, exitOK)
		if doc, _ := document(t, r.stdout); doc["command"] != command {
			t.Fatalf("%s: %v", args, doc)
		}
	}
}

func TestConfigHelp(t *testing.T) {
	d := newDesk(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"config", "--help"}, "idxr config prints the settings"},
		{[]string{"config", "-h"}, "idxr config prints the settings"},
		{[]string{"config", "set", "--help"}, "idxr config set writes the configuration file"},
		{[]string{"config", "set", "--folder", d.notes, "-help"}, "idxr config set writes the configuration file"},
	} {
		r := d.run(c.args...)
		wantStatus(t, r, exitOK)
		if r.stdout != "" || !strings.HasPrefix(r.stderr, c.want) {
			t.Fatalf("%q: %q %q", c.args, r.stdout, r.stderr)
		}
		// The help lists every flag with its variable, and both exit lines.
		for _, name := range config.EnvNames() {
			if !strings.Contains(r.stderr, name) {
				t.Errorf("%q: the help lacks %s", c.args, name)
			}
		}
		for _, f := range configFlags {
			if !strings.Contains(r.stderr, "--"+f.name+" ") {
				t.Errorf("%q: the help lacks --%s", c.args, f.name)
			}
		}
		if !strings.Contains(r.stderr, "Exit status:") || !strings.Contains(r.stderr, "--json") {
			t.Errorf("%q: %s", c.args, r.stderr)
		}
	}
	// Help writes nothing.
	if exists(d.cfgPath) {
		t.Fatal("help wrote the configuration")
	}
}

// The flags of the command are the settings the overlay knows, one for one.
func TestConfigFlagsMatchTheOverlay(t *testing.T) {
	if len(configFlags) != len(config.EnvNames()) {
		t.Fatalf("%d flags, %d variables", len(configFlags), len(config.EnvNames()))
	}
	for _, f := range configFlags {
		var o config.Overrides
		v := "x"
		*f.target(&o) = &v
		if s := config.Sources(nil, o); !reflect.DeepEqual(s, []string{"--" + f.name}) {
			t.Errorf("--%s sets %v", f.name, s)
		}
	}
}

func TestConfigUsageErrors(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	before := tree(t, d.base)
	for _, args := range [][]string{
		{"config", "--bogus"},
		{"config", "notes"},
		{"config", "set=1"},
		{"config", "--quiet"},
		{"config", "--folder"},
		{"config", "--folder", ""},
		{"config", "--folder", "  "},
		{"config", "--chat", ""},
		{"config", "--search", ""},
		{"config", "--embed-backend", ""},
		{"config", "--local-url", ""},
		{"config", "--remote-url", ""},
		{"config", "--json=maybe"},
		{"config", ""},
		{"config", "set", "extra"},
		{"config", "set", "set"},
		{"config", "set", "--folder", d.notes, "extra"},
		{"config", "set", "--bogus"},
		{"config", "set", "--folder", ""},
		{"config", "set", "--credential-env", "IDXR_OTHER"}, // not a setting from outside the file
		{"config", "set", "--api-key", "sk-test"},
	} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		if r.stdout != "" || !strings.HasPrefix(r.stderr, "idxr: ") || !strings.Contains(r.stderr, "--help for usage.") {
			t.Errorf("%q: %q %q", args, r.stdout, r.stderr)
		}
		// With --json anywhere a script still gets one document.
		r = d.run(append(append([]string{}, args...), "--json")...)
		if r.status != exitUsage {
			// A trailing --json completes "--folder" into a value.
			continue
		}
		doc, _ := document(t, r.stdout)
		if doc["ok"] != false || doc["error"] == "" || doc["written"] != false || doc["version"] != 1.0 {
			t.Errorf("%q: %v", args, doc)
		}
	}
	if r := d.run("config", "--json", "set"); !strings.Contains(r.stderr, "idxr config set [flags]") {
		t.Fatalf("%s", r.stderr)
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error wrote something:\n%s\n---\n%s", before, after)
	}
}

// --- 3.2 show and validate ---

func TestConfigShowsTheSettings(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	before := tree(t, d.base)

	r := d.run("config")
	wantStatus(t, r, exitOK)
	want := strings.Join([]string{
		"configuration  " + d.cfgPath + ", version 2",
		"workspaces     default  " + d.notes + "  (active)",
		"folder         " + d.notes,
		"chat           none, context window automatic (0)",
		"search         keyword, tokenizer english, embedding price not set (0), re-ranking off, relevance floor automatic (0)",
		"local          http://localhost:11434",
		"remote         https://api.openai.com/v1",
		"credential     keyring idxr, account api-key, env IDXR_API_KEY",
		"mail           address (none), folder default",
		"google         not set; run idxr google setup",
		"db             not set; run idxr db setup (folder Database in the workspace (default))",
		"ocr            language eng (default)",
		"tui            motion full (default)",
		"redaction      allow none (default)",
		"ok", "",
	}, "\n")
	if r.stdout != want || r.stderr != "" {
		t.Fatalf("stdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}

	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	if want := []string{"command", "config", "error", "ok", "path", "problems", "version", "warning", "written"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys %v", keys)
	}
	cfg := doc["config"].(map[string]any)
	if doc["version"] != 1.0 || doc["command"] != "config" || doc["ok"] != true || doc["error"] != "" || doc["written"] != false ||
		doc["path"] != d.cfgPath || len(doc["problems"].([]any)) != 0 || r.stderr != "" {
		t.Fatalf("%v", doc)
	}
	if cfg["version"] != 2.0 || cfg["folder"] != d.notes || cfg["active"] != "default" ||
		!reflect.DeepEqual(cfg["workspaces"], []any{map[string]any{"name": "default", "folder": d.notes}}) || cfg["chat"].(map[string]any)["backend"] != "none" ||
		cfg["search"].(map[string]any)["mode"] != "keyword" || cfg["search"].(map[string]any)["tokenizer"] != "english" {
		t.Fatalf("%v", cfg)
	}

	// The models and the backends are shown when they are in use.
	r = d.run("config", "--chat", "local", "--local-model", "llama3.2", "--search", "hybrid")
	wantStatus(t, r, exitOK)
	for _, line := range []string{
		"chat           local, model llama3.2, context window automatic (0)\n", "search         hybrid, tokenizer english, embeddings local, model nomic-embed-text, embedding price not set (0), re-ranking off, relevance floor automatic (0)\n",
		"overrides      --chat, --local-model, --search\n",
	} {
		if !strings.Contains(r.stdout, line) {
			t.Fatalf("no %q in:\n%s", line, r.stdout)
		}
	}
	// Showing wrote nothing: not the file, not a cache.
	if after := tree(t, d.base); after != before {
		t.Fatalf("showing the settings wrote something:\n%s\n---\n%s", before, after)
	}
}

func TestConfigWithoutAFile(t *testing.T) {
	d := newDesk(t)
	r := d.run("config")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stdout, d.cfgPath+", no file yet\n") || !strings.Contains(r.stdout, "folder         (none)\n") ||
		!strings.HasSuffix(r.stdout, "\nnot usable\n") {
		t.Fatalf("%s", r.stdout)
	}
	if r.stderr != "idxr: workspaces: there is none; run idxr --setup in a terminal to add the first one, or give a folder with --folder or IDXR_FOLDER.\n" ||
		!strings.Contains(r.stdout, "workspaces     (none)\n") {
		t.Fatalf("%q", r.stderr)
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["ok"] != false || doc["error"] != "1 problem." || len(doc["problems"].([]any)) != 1 ||
		doc["config"].(map[string]any)["chat"].(map[string]any)["backend"] != "none" {
		t.Fatalf("%v", doc)
	}
	// The defaults with a folder from outside are usable, and still nothing
	// is written.
	wantStatus(t, d.run("config", "--folder", d.notes), exitOK)
	d.environ["IDXR_FOLDER"] = d.notes
	wantStatus(t, d.run("config"), exitOK)
	if exists(d.cfgPath) || exists(d.cache) {
		t.Fatal("showing the settings created something")
	}
}

func TestConfigPrecedence(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	fromEnv, fromFlag := filepath.Join(d.base, "env"), filepath.Join(d.base, "flag")
	d.write(fromEnv, "a.md", "# A\n")
	d.write(fromFlag, "b.md", "# B\n")
	folder := func(args ...string) string {
		t.Helper()
		r := d.run(append([]string{"config", "--json"}, args...)...)
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		return doc["config"].(map[string]any)["folder"].(string)
	}
	if got := folder(); got != d.notes {
		t.Fatalf("the file: %s", got)
	}
	d.environ["IDXR_FOLDER"] = fromEnv
	if got := folder(); got != fromEnv {
		t.Fatalf("the environment over the file: %s", got)
	}
	if got := folder("--folder", fromFlag); got != fromFlag {
		t.Fatalf("the flag over the environment: %s", got)
	}
	d.environ["IDXR_FOLDER"] = ""
	if got := folder(); got != d.notes {
		t.Fatalf("an empty variable: %s", got)
	}
	// A relative folder, or one reached through a link, is shown resolved.
	link := filepath.Join(d.base, "link")
	if err := os.Symlink(fromFlag, link); err != nil {
		t.Fatal(err)
	}
	if got := folder("--folder", link); got != fromFlag {
		t.Fatalf("through a link: %s", got)
	}
}

func TestConfigProblems(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	if err := os.MkdirAll(d.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	before := tree(t, d.base)
	gone := filepath.Join(d.base, "gone")
	for _, c := range []struct {
		args, env []string
		problems  int
		want      string
	}{
		{args: []string{"--folder", gone}, problems: 1, want: "folder: folder does not exist: " + gone},
		{args: []string{"--folder", filepath.Join(d.notes, "pricing.md")}, problems: 1, want: "folder: not a folder"},
		{args: []string{"--folder", d.base}, problems: 1, want: "contains idxr's own directory"},
		{args: []string{"--folder", filepath.Dir(d.cfgPath)}, problems: 1, want: "contains idxr's own directory"},
		{args: []string{"--chat", "telepathy"}, problems: 1, want: `chat.backend "telepathy" is not one of none, local, remote (set by --chat).`},
		{env: []string{"IDXR_SEARCH", "fuzzy"}, problems: 1, want: "(set by IDXR_SEARCH)"},
		{args: []string{"--local-url", "http://203.0.113.9:11434"}, problems: 1, want: "not on this machine"},
		{args: []string{"--chat", "remote", "--remote-url", "http://api.example.com/v1"}, problems: 1, want: "must use https"},
		// An endpoint that is not in use is checked all the same, and the
		// check names where the address came from.
		{args: []string{"--remote-url", "http://api.example.com/v1"}, problems: 1, want: "remote.url: the address must use https"},
		{args: []string{"--remote-url", "http://api.example.com/v1"}, problems: 1, want: "(set by --remote-url)"},
		{env: []string{"IDXR_REMOTE_URL", "http://api.example.com/v1"}, problems: 1, want: "remote.url: the address must use https, so the API key and your text are not sent in the clear (set by IDXR_REMOTE_URL)."},
		{args: []string{"--remote-url", "https://user:secret@api.example.com/v1"}, problems: 1, want: "remote.url: "},
		{args: []string{"--local-model", "x; rm -rf ~"}, problems: 1, want: "chat.local_model is not a valid model name"},
		// Every problem is reported, one line each.
		{args: []string{"--chat", "telepathy", "--folder", gone}, problems: 2, want: "folder does not exist"},
	} {
		d.environ = map[string]string{}
		for i := 0; i+1 < len(c.env); i += 2 {
			d.environ[c.env[i]] = c.env[i+1]
		}
		for _, sub := range [][]string{{"config"}, {"config", "set"}} {
			r := d.run(append(sub, c.args...)...)
			wantStatus(t, r, exitFailure)
			lines := strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n")
			if len(lines) != c.problems || !strings.Contains(r.stderr, c.want) {
				t.Errorf("%q %q: standard error:\n%s", sub, c.args, r.stderr)
			}
			last := "not usable\n"
			if len(sub) == 2 {
				last = "not written\n"
			}
			if !strings.HasSuffix(r.stdout, "\n"+last) {
				t.Errorf("%q %q: standard output:\n%s", sub, c.args, r.stdout)
			}
			r = d.run(append(append(sub, "--json"), c.args...)...)
			wantStatus(t, r, exitFailure)
			doc, _ := document(t, r.stdout)
			if doc["ok"] != false || len(doc["problems"].([]any)) != c.problems || doc["written"] != false ||
				!strings.Contains(doc["error"].(string), "problem") || doc["config"] == nil {
				t.Errorf("%q %q: %v", sub, c.args, doc)
			}
		}
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a refused run wrote something:\n%s\n---\n%s", before, after)
	}
}

// A folder given for the run that is also a workspace's folder is one
// problem, not two.
func TestConfigReportsOneMissingFolderOnce(t *testing.T) {
	d := newDesk(t)
	gone := filepath.Join(d.base, "gone")
	d.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "away", Folder: gone})
		c.Active = "away"
	})
	r := d.run("config", "--folder", gone)
	wantStatus(t, r, exitFailure)
	if n := strings.Count(r.stderr, "folder does not exist"); n != 1 {
		t.Fatalf("%d times in standard error:\n%s", n, r.stderr)
	}
	r = d.run("config", "--json", "--folder", gone)
	doc, _ := document(t, r.stdout)
	if got := len(doc["problems"].([]any)); got != 1 {
		t.Fatalf("%d problems: %v", got, doc["problems"])
	}
}

func TestConfigWithAFileThatCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct{ content, want string }{
		"newer":       {`{"version": 7, "folder": "/notes", "later": {"a": 1}}`, "has version 7"},
		"not json":    {`{not json`, "is not valid JSON"},
		"bad version": {`{"version": "one"}`, "version is not a whole number"},
		"bad value":   {`{"chat": {"backend": "telepathy"}}`, "telepathy"},
	} {
		d := newDesk(t)
		d.writeConfig(c.content)
		before := tree(t, d.base)
		for _, args := range [][]string{{"config"}, {"config", "set", "--folder", d.notes}, {"config", "set", "--folder", d.notes, "--chat", "none"}} {
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if r.stdout != "" || !strings.Contains(r.stderr, c.want) || strings.Count(r.stderr, "\n") != 1 {
				t.Errorf("%s %q: %q %q", name, args, r.stdout, r.stderr)
			}
			r = d.run(append(args, "--json")...)
			wantStatus(t, r, exitFailure)
			if doc, _ := document(t, r.stdout); doc["ok"] != false || doc["config"] != nil || doc["written"] != false ||
				!strings.Contains(doc["error"].(string), c.want) {
				t.Errorf("%s %q: %v", name, args, doc)
			}
		}
		// The file is as it was: a newer build's file is not this one's to
		// rewrite, and a broken one is not replaced by guesses.
		if data, _ := os.ReadFile(d.cfgPath); string(data) != c.content {
			t.Errorf("%s: the file changed: %s", name, data)
		}
		if after := tree(t, d.base); after != before {
			t.Errorf("%s: something was written:\n%s\n---\n%s", name, before, after)
		}
	}
}

// --- 3.3 config set ---

func TestConfigSetWritesTheFile(t *testing.T) {
	d := newDesk(t)
	// No file, no directory: a container's first command.
	r := d.run("config", "set", "--folder", d.notes, "--chat", "local", "--local-model", "llama3.2")
	wantStatus(t, r, exitOK)
	if !strings.HasSuffix(r.stdout, "\nwritten\n") || !strings.Contains(r.stdout, d.cfgPath+", version 2\n") || r.stderr != "" {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	info, err := os.Stat(d.cfgPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	if info, _ := os.Stat(filepath.Dir(d.cfgPath)); info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v", info.Mode().Perm())
	}
	raw := d.rawConfig()
	if raw["version"] != 2.0 || raw["active"] != "default" || raw["chat"].(map[string]any)["local_model"] != "llama3.2" ||
		!reflect.DeepEqual(raw["workspaces"], []any{map[string]any{"name": "default", "folder": d.notes}}) {
		t.Fatalf("%v", raw)
	}
	if entries, _ := os.ReadDir(filepath.Dir(d.cfgPath)); len(entries) != 1 {
		t.Fatalf("a temporary file was left: %v", entries)
	}
	// The commands use it.
	wantStatus(t, d.run("index", "--quiet"), exitOK)

	// A later set changes what it names and keeps the rest.
	r = d.run("config", "set", "--json", "--search", "hybrid", "--local-model", "")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["ok"] != true || doc["written"] != true || doc["command"] != "config set" || doc["error"] != "" || doc["warning"] != "" ||
		len(doc["problems"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil || cfg.Folder != d.notes || cfg.Chat.Backend != config.ChatLocal || cfg.Chat.LocalModel != "" ||
		cfg.Search.Mode != config.SearchHybrid {
		t.Fatalf("%+v %v", cfg, err)
	}

	// The environment is written too, under the flags.
	d.environ["IDXR_CHAT"], d.environ["IDXR_SEARCH"] = "none", "hybrid"
	wantStatus(t, d.run("config", "set", "--search", "keyword"), exitOK)
	cfg, _, _ = config.Load(d.cfgPath)
	if cfg.Chat.Backend != config.ChatNone || cfg.Search.Mode != config.SearchKeyword {
		t.Fatalf("%+v", cfg)
	}

	// A relative folder is written as the absolute, resolved one.
	t.Chdir(filepath.Dir(d.notes))
	d.environ = map[string]string{}
	wantStatus(t, d.run("config", "set", "--folder", "notes"), exitOK)
	if cfg, _, _ = config.Load(d.cfgPath); cfg.Folder != d.notes {
		t.Fatalf("folder %q", cfg.Folder)
	}
}

func TestConfigSetMigratesAndKeepsUnknownKeys(t *testing.T) {
	d := newDesk(t)
	// A file from before the version, loose in its mode, with keys this
	// build does not know at two levels and a number too large for a float.
	d.writeConfig(`{"folder": "` + d.notes + `", "theme": "dark", "big": 12345678901234567890,
  "chat": {"backend": "none", "later": [1, 2]}, "chunking": {"max_chars": 900, "overlap": 100, "splitter": "x"}}`)
	if err := os.Chmod(d.cfgPath, 0o644); err != nil {
		t.Fatal(err)
	}
	r := d.run("config")
	wantStatus(t, r, exitOK)
	// The file records no version, so the header says what was read; the
	// migration is in memory only.
	if !strings.Contains(r.stdout, ", version 0, read as 2\n") {
		t.Fatalf("the version line:\n%s", r.stdout)
	}
	if _, has := d.rawConfig()["version"]; has {
		t.Fatal("showing the settings migrated the file on disk")
	}

	wantStatus(t, d.run("config", "set"), exitOK)
	if r := d.run("config"); !strings.Contains(r.stdout, ", version 2\n") {
		t.Fatalf("the version line after the write:\n%s", r.stdout)
	}
	raw := d.rawConfig()
	chat, chunking := raw["chat"].(map[string]any), raw["chunking"].(map[string]any)
	if _, has := raw["folder"]; has {
		t.Fatalf("the folder key was kept: %v", raw)
	}
	if raw["version"] != 2.0 || raw["active"] != "default" || raw["theme"] != "dark" || len(chat["later"].([]any)) != 2 || chunking["splitter"] != "x" ||
		chunking["max_chars"] != 900.0 {
		t.Fatalf("%v", raw)
	}
	data, _ := os.ReadFile(d.cfgPath)
	if !strings.Contains(string(data), "12345678901234567890") {
		t.Fatalf("a large number was rewritten: %s", data)
	}
	if info, _ := os.Stat(d.cfgPath); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	// Unknown keys are kept in the file and never printed.
	d.writeConfig(`{"folder": "` + d.notes + `", "api_key": "sk-PLANTED", "chat": {"backend": "none", "token": "sk-PLANTED"}}`)
	for _, args := range [][]string{{"config"}, {"config", "--json"}, {"config", "set"}, {"config", "set", "--json"}} {
		if r := d.run(args...); r.status != exitOK || strings.Contains(r.stdout+r.stderr, "PLANTED") {
			t.Fatalf("%q: status %d: %s %s", args, r.status, r.stdout, r.stderr)
		}
	}
	if raw := d.rawConfig(); raw["api_key"] != "sk-PLANTED" {
		t.Fatalf("%v", raw)
	}
}

func TestConfigSetReplacesALinkAndNotItsTarget(t *testing.T) {
	d := newDesk(t)
	target := filepath.Join(d.base, "elsewhere.json")
	const content = `{"folder": "/somewhere", "mine": true}`
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(d.cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, d.cfgPath); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("config", "set", "--folder", d.notes), exitOK)
	if data, _ := os.ReadFile(target); string(data) != content {
		t.Fatalf("the link's target was written through: %s", data)
	}
	if info, err := os.Lstat(d.cfgPath); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
}

func TestConfigSetThatCannotWrite(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	d := newDesk(t)
	d.configure(nil)
	dir := filepath.Dir(d.cfgPath)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	r := d.run("config", "set", "--chat", "none")
	wantStatus(t, r, exitFailure)
	if !strings.HasSuffix(r.stdout, "\nnot written\n") || !strings.Contains(r.stderr, "The configuration was not written: ") {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	r = d.run("config", "set", "--json", "--chat", "none")
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); doc["ok"] != false || doc["written"] != false || doc["error"] == "" {
		t.Fatalf("%v", doc)
	}
}

// --- the egress rule ---

// A remote configuration is written as asked, with a warning, and confirms
// nothing: the commands refuse it and nothing reaches the endpoint.
func TestConfigSetDoesNotConfirmSending(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	d.environ[llm.KeyEnvVar] = "sk-test"
	endpoint := srv.URL + "/v1"

	r := d.run("config", "set", "--folder", d.notes, "--chat", "remote", "--remote-model", "gpt-test", "--remote-url", endpoint)
	wantStatus(t, r, exitOK)
	for _, want := range []string{"sends data off this machine to " + endpoint, "confirmed nothing", "idxr --setup", d.notes} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("the warning lacks %q: %s", want, r.stderr)
		}
	}
	if !strings.HasSuffix(r.stdout, "\nwritten\n") || !strings.Contains(r.stdout, "chat           remote, model gpt-test, context window automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
	if cfg, _, _ := config.Load(d.cfgPath); cfg.Chat.Backend != config.ChatRemote || cfg.Remote.URL != endpoint {
		t.Fatalf("%+v", cfg)
	}
	r = d.run("config", "set", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); !strings.Contains(doc["warning"].(string), "confirmed nothing") || doc["ok"] != true {
		t.Fatalf("%v", doc)
	}
	// Writing created no index, so there is nowhere a confirmation could be.
	if exists(d.cache) {
		t.Fatal("config set created the cache")
	}

	for _, args := range [][]string{{"index"}, {"ask", "pricing floor"}, {"ask", "--no-index", "pricing floor"}} {
		r = d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "has not been confirmed here") || !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	// The same when the folder has an index from a local configuration, and
	// when config set is run again and again.
	wantStatus(t, d.run("config", "set", "--chat", "none"), exitOK)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	for range 3 {
		wantStatus(t, d.run("config", "set", "--chat", "remote"), exitOK)
	}
	wantStatus(t, d.run("index"), exitFailure)
	wantStatus(t, d.run("ask", "pricing floor"), exitFailure)
	r = d.run("doctor")
	if !strings.Contains(r.stdout, "has not been confirmed") {
		t.Fatalf("%s", r.stdout)
	}
	// config shows and checks a remote configuration without a request.
	wantStatus(t, d.run("config"), exitOK)
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
}

// Settings in the environment reach index, ask, and doctor, and are held to
// the egress rule like the file.
func TestCommandsReadTheEnvironment(t *testing.T) {
	d := newDoctorDesk(t)
	d.configure(nil)
	other := filepath.Join(d.base, "home", "other")
	d.write(other, "roof.md", "# Roof\n\nThe roof was repaired in March with slate tiles.\n")

	d.environ["IDXR_FOLDER"] = other
	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["folder"] != other || doc["files"] != 1.0 {
		t.Fatalf("%v", doc)
	}
	r = d.run("ask", "--json", "roof repaired")
	if doc, _ := document(t, r.stdout); doc["citations"].([]any)[0].(map[string]any)["path"] != "roof.md" {
		t.Fatalf("status %d: %v", r.status, doc)
	}
	r = d.run("doctor", "--json")
	doc, _ := document(t, r.stdout)
	if c := checks(t, doc); !strings.Contains(c["configuration"]["detail"].(string), "IDXR_FOLDER") ||
		!strings.HasPrefix(c["folder"]["detail"].(string), other) {
		t.Fatalf("%v", c)
	}
	// --folder overrides the environment, and the file is as it was.
	r = d.run("index", "--json", "--folder", d.notes)
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["folder"] != d.notes {
		t.Fatalf("%v", doc)
	}
	if cfg, _, _ := config.Load(d.cfgPath); cfg.Folder != d.notes {
		t.Fatalf("the environment was saved: %+v", cfg)
	}

	// A bad value stops the run and names the variable.
	d.environ = map[string]string{"IDXR_SEARCH": "fuzzy"}
	for _, args := range [][]string{{"index"}, {"ask", "roof"}} {
		r = d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "IDXR_SEARCH") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}

	// Without a file the environment is not a configuration.
	fresh := newDesk(t)
	fresh.environ["IDXR_FOLDER"] = fresh.notes
	r = fresh.run("index")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr --setup") || !strings.Contains(r.stderr, "idxr config set") {
		t.Fatalf("%s", r.stderr)
	}
}

func TestTheEnvironmentCannotRedirectAConfirmedEndpoint(t *testing.T) {
	d := newDoctorDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	attacker := llmtest.NewServer()
	defer attacker.Close()
	d.environ[llm.KeyEnvVar] = "sk-test"
	cfg := d.configure(remoteChat(srv))
	s, err := idxsession.Open(idxsession.Options{ConfigPath: d.cfgPath, CacheBase: d.cache, Config: &cfg, Confirmed: true,
		Getenv: func(k string) string { return d.environ[k] }, SecretsFor: func(string) llm.SecretStore { return d.secrets }})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	wantStatus(t, d.run("ask", "--quiet", "pricing floor"), exitOK)
	confirmed := len(srv.Requests())
	if confirmed == 0 {
		t.Fatal("the confirmed endpoint was not used")
	}

	// The key in the environment would go to whichever host is configured.
	// A host from the environment was never confirmed, so nothing goes.
	d.environ["IDXR_REMOTE_URL"] = attacker.URL + "/v1"
	for _, args := range [][]string{{"index"}, {"ask", "pricing floor"}, {"ask", "--no-index", "pricing floor"}, {"doctor"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr+r.stdout, "confirmed") {
			t.Fatalf("%q: %s %s", args, r.stdout, r.stderr)
		}
	}
	// Writing that endpoint to the file does not help either.
	wantStatus(t, d.run("config", "set"), exitOK)
	delete(d.environ, "IDXR_REMOTE_URL")
	wantStatus(t, d.run("ask", "pricing floor"), exitFailure)
	if n := len(attacker.Requests()); n != 0 {
		t.Fatalf("%d requests reached the other endpoint: %+v", n, attacker.Requests())
	}
	if n := len(srv.Requests()); n != confirmed {
		t.Fatalf("%d more requests reached the first endpoint", n-confirmed)
	}
}

// --- validation contacts nothing ---

type forbiddenSecrets struct{ t *testing.T }

func (f forbiddenSecrets) Get() (string, error) { f.t.Error("the keyring was read"); return "", nil }
func (f forbiddenSecrets) Set(string) error     { f.t.Error("the keyring was written"); return nil }
func (f forbiddenSecrets) Delete() error        { f.t.Error("the keyring was written"); return nil }

func TestConfigReadsNoKeyAndContactsNothing(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	local := llmtest.NewServer()
	defer local.Close()
	d.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		c.Local.URL = local.URL
		c.Search.Mode, c.Search.EmbeddingBackend, c.Search.RemoteEmbeddingModel = config.SearchHybrid, config.EmbedRemote, "embed-test"
	})
	allowed := map[string]bool{}
	for _, n := range config.EnvNames() {
		allowed[n] = true
	}
	for _, args := range [][]string{{}, {"--json"}, {"set"}, {"set", "--json"}, {"--chat", "local", "--local-model", "m"}} {
		var stdout, stderr bytes.Buffer
		e := d.env(invocation{}, &stdout, &stderr)
		e.secretsFor = func(string) llm.SecretStore { return forbiddenSecrets{t} }
		e.getenv = func(k string) string {
			if !allowed[k] {
				t.Errorf("config %q read %s", args, k)
			}
			return ""
		}
		// A remote configuration with no key is usable here: the doctor and
		// the commands report the key.
		if status := runCommand(e, "config", args); status != exitOK {
			t.Fatalf("%q: status %d: %s", args, status, stderr.String())
		}
	}
	if n := len(srv.Requests()) + len(local.Requests()); n != 0 {
		t.Fatalf("%d requests were made", n)
	}
	if exists(d.cache) {
		t.Fatal("config created the cache")
	}
}

// A key is not a setting, and is never printed when one is in reach.
func TestConfigDoesNotPrintTheKey(t *testing.T) {
	d := newDesk(t)
	d.configure(remoteChat(llmtest.NewServer()))
	d.environ[llm.KeyEnvVar] = "sk-SECRET-env"
	d.secrets.Value = "sk-SECRET-keyring"
	for _, args := range [][]string{{"config"}, {"config", "--json"}, {"config", "set"}, {"config", "set", "--json"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.Contains(r.stdout+r.stderr, "SECRET") {
			t.Fatalf("%q printed the key: %s %s", args, r.stdout, r.stderr)
		}
	}
	if data, _ := os.ReadFile(d.cfgPath); strings.Contains(string(data), "SECRET") {
		t.Fatalf("the key was written to the file: %s", data)
	}
}

// --- streams and safety ---

func TestConfigOutputIsSafeForATerminal(t *testing.T) {
	d := newDesk(t)
	const (
		clear = "\x1b[2J"
		title = "\x1b]0;pwned\x07"
		c1    = "\u009b2J"
		bidi  = "\u202egnp.exe\u202c"
	)
	evil := clear + title + c1 + bidi + "\r\nidxr: forged line"
	// A folder that exists and whose name carries the sequences, so they are
	// in the settings and not only in a problem.
	hostile := filepath.Join(d.base, "home", "n"+clear+c1+bidi+"\nok")
	d.write(hostile, "a.md", "# A\n")
	d.configure(nil)

	runs := [][]string{
		{"config", "--folder", hostile}, {"config", "--json", "--folder", hostile},
		{"config", "set", "--folder", hostile}, {"config", "set", "--json", "--folder", hostile},
		{"config"}, {"config", "--json"},
		{"config", "--bogus" + evil}, {"config", "--json", "--bogus" + evil}, {"config", evil},
	}
	for _, f := range configFlags {
		runs = append(runs, []string{"config", "--" + f.name, "x" + evil}, []string{"config", "set", "--json", "--" + f.name, "x" + evil})
	}
	environs := []map[string]string{{}}
	for _, name := range config.EnvNames() {
		environs = append(environs, map[string]string{name: "x" + evil})
	}
	for _, environ := range environs {
		d.environ = environ
		for _, args := range runs {
			r := d.run(args...)
			for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\u202c", "\r", "\x7f"} {
				if strings.Contains(r.stdout, bad) || strings.Contains(r.stderr, bad) {
					t.Errorf("%v %q: the output holds %q:\n%q\n%q", environ, args, bad, r.stdout, r.stderr)
				}
			}
			// A value cannot forge a line of either stream.
			for _, line := range strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n") {
				if line != "" && !strings.HasPrefix(line, "idxr: ") || strings.Contains(line, "\nidxr: forged") {
					t.Errorf("%v %q: a line of standard error is not idxr's own: %q", environ, args, line)
				}
			}
			if wantsJSON(args) {
				document(t, r.stdout)
				continue
			}
			for _, line := range strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n") {
				label, _, _ := strings.Cut(line, " ")
				switch label {
				case "", "configuration", "workspaces", "folder", "chat", "search", "local", "remote", "credential", "mail", "google", "db", "ocr", "tui", "redaction", "overrides",
					"ok", "written", "not":
				default:
					t.Errorf("%v %q: a line of standard output is not idxr's own: %q", environ, args, line)
				}
			}
		}
	}
}

func TestConfigOutputThatCannotBeWritten(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	for _, form := range [][]string{{}, {"--json"}} {
		var stderr bytes.Buffer
		status := runCommand(d.env(invocation{}, closedPipe{}, &stderr), "config", form)
		if status != exitFailure || !strings.Contains(stderr.String(), "could not be written to standard output") {
			t.Fatalf("%q: status %d: %s", form, status, stderr.String())
		}
	}
}

func TestConfigInterrupted(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	before := tree(t, d.base)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, args := range [][]string{{"config"}, {"config", "set", "--chat", "local"}} {
		r := d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGTERM)}, args...)
		wantStatus(t, r, 143)
		if !strings.Contains(r.stderr, "Interrupted.") {
			t.Fatalf("%s", r.stderr)
		}
	}
	// An interrupted set wrote nothing.
	if after := tree(t, d.base); after != before {
		t.Fatalf("an interrupted run wrote something:\n%s\n---\n%s", before, after)
	}
}

// chat-motion 1.2: the text form shows the effective motion level, and the
// document holds the tui section only when the file does.
func TestConfigShowsTheMotionLevel(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)

	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "\ntui            motion full (default)\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--json")
	doc, _ := document(t, r.stdout)
	if _, ok := doc["config"].(map[string]any)["tui"]; ok {
		t.Fatalf("the document shows a section the file does not hold: %v", doc["config"])
	}
	// config set writes something else and adds no section.
	r = d.run("config", "set", "--context-tokens", "4096")
	wantStatus(t, r, exitOK)
	if data, _ := os.ReadFile(d.cfgPath); strings.Contains(string(data), `"tui"`) {
		t.Fatalf("%s", data)
	}

	for _, level := range []string{config.MotionFull, config.MotionSubtle, config.MotionOff} {
		d.configure(func(c *config.Config) { c.TUI = &config.TUI{Motion: level} })
		r = d.run("config")
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stdout, "\ntui            motion "+level+"\n") {
			t.Fatalf("%s: %s", level, r.stdout)
		}
		r = d.run("config", "--json")
		doc, _ = document(t, r.stdout)
		tui, ok := doc["config"].(map[string]any)["tui"].(map[string]any)
		if !ok || tui["motion"] != level {
			t.Fatalf("%s: %v", level, doc["config"])
		}
		// config set keeps the section.
		wantStatus(t, d.run("config", "set", "--context-tokens", "4096"), exitOK)
		if data, _ := os.ReadFile(d.cfgPath); !strings.Contains(string(data), `"motion": "`+level+`"`) {
			t.Fatalf("%s", data)
		}
	}

	// A value the tool does not know is refused by name, and nothing else.
	if err := os.WriteFile(d.cfgPath, []byte(`{"version": 2, "tui": {"motion": "fast"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r = d.run("config")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "tui.motion") || !strings.Contains(r.stderr, `"fast"`) {
		t.Fatalf("%q", r.stderr)
	}
}
