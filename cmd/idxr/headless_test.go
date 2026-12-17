package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/doctor"
	"idxr/internal/extract"
	"idxr/internal/gdocs"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/mail"
	"idxr/internal/pgsource"
	idxsession "idxr/internal/session"
)

// These tests run the commands in the test process, with a temporary folder,
// configuration, and cache, a fake keyring, and a fake local model service.
// The same commands are run as a built binary, with real signals, in
// process_test.go.

// desk is an isolated machine for one test.
type desk struct {
	t       *testing.T
	base    string
	notes   string
	cfgPath string
	cache   string
	environ map[string]string
	secrets *llm.MemorySecrets
	// probes replace what doctor looks at on the machine.
	probes doctor.Probes
	// mailSource and readPassword replace the Gmail connection and the
	// password prompt of the mail command.
	mailSource   func(address, password string) mail.Source
	readPassword func() (string, error)
	// beforeIndex runs just before the indexing run of index and ask.
	beforeIndex func(*idxsession.Session, *index.Indexer)
	// webTransport and webWait replace the guarded transport and the pause
	// of the web command.
	webTransport http.RoundTripper
	webWait      func(time.Duration)
	// vault is the keyring of the google command, by account: it keeps two
	// secrets, and each has an entry of its own. noKeyring makes it a
	// machine without one. google and its fields replace Google.
	vault                map[string]*llm.MemorySecrets
	noKeyring            bool
	googleEndpoints      gdocs.Endpoints
	googleOpen           func(target string) error
	googleConsentTimeout time.Duration
	googleConfirm        func(account string) (bool, error)
	// dbCatalog replaces the PostgreSQL connection of the db command.
	dbCatalog func(s pgsource.Settings, password string) (pgsource.Catalog, error)
	// asked are the keyring accounts the commands looked up, in order.
	asked []string
	// ocr is the OCR fallback of the commands: unavailable unless a test
	// sets fake programs.
	ocr extract.OCRExtractor
}

const (
	pricingNote = "# Pricing\n\nWe decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n"
	gardenNote  = "# Garden\n\nTomatoes need six hours of sun and regular watering through the summer.\n"
)

// newDesk makes a folder with two notes and a PDF that has no text layer.
func newDesk(t *testing.T) *desk {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{
		t:       t,
		base:    base,
		notes:   filepath.Join(base, "home", "notes"),
		cfgPath: filepath.Join(base, "config", "idxr", "config.json"),
		cache:   filepath.Join(base, "cache", "idxr"),
		environ: map[string]string{},
		secrets: &llm.MemorySecrets{},
		vault:   map[string]*llm.MemorySecrets{},
		ocr:     extract.NoOCR(),
	}
	d.write(d.notes, "pricing.md", pricingNote)
	d.write(d.notes, "garden.md", gardenNote)
	scan, err := os.ReadFile("../../testdata/notes/scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	d.write(d.notes, "scan.pdf", string(scan))
	return d
}

func (d *desk) write(dir, name, content string) {
	d.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
}

// setFolder makes folder the configuration's only workspace, active, as the
// setup screen saves it.
func setFolder(cfg *config.Config, folder string) {
	cfg.Workspaces = []config.Workspace{{Name: config.DefaultWorkspace, Folder: folder}}
	cfg.Active = config.DefaultWorkspace
	cfg.Folder = folder
}

// configure writes the configuration file, as the setup screen would.
func (d *desk) configure(fn func(*config.Config)) config.Config {
	d.t.Helper()
	cfg := config.Default()
	setFolder(&cfg, d.notes)
	if fn != nil {
		fn(&cfg)
	}
	if err := config.Save(d.cfgPath, cfg); err != nil {
		d.t.Fatal(err)
	}
	return cfg
}

// localChat points the configuration at a fake local service.
func localChat(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
	}
}

// result is what one run of a command produced.
type result struct {
	status int
	stdout string
	stderr string
}

// invocation is one run of a command; the zero value is a run with a
// terminal on standard input and no interruption.
type invocation struct {
	stdin  io.Reader // nil means a terminal
	ctx    context.Context
	signal int
	// typed is what a person types at the terminal; standard input is then
	// a terminal that holds it.
	typed string
	// terminal replaces typed with a reader, for input that arrives later.
	terminal io.Reader
}

func (d *desk) env(in invocation, stdout, stderr io.Writer) *cmdEnv {
	ctx := in.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	e := &cmdEnv{
		ctx:             ctx,
		signal:          func() int { return in.signal },
		stdin:           in.stdin,
		stdinIsTerminal: in.stdin == nil,
		googleEndpoints: d.googleEndpoints,
		googleOpen:      d.googleOpen,
		googleWait:      func(context.Context, time.Duration) error { return nil },

		googleConsentTimeout: d.googleConsentTimeout,
		googleConfirm:        d.googleConfirm,
		stdout:               stdout,
		stderr:               stderr,
		getenv:               func(k string) string { return d.environ[k] },
		configPath:           d.cfgPath,
		cacheBase:            d.cache,
		stateDir:             filepath.Join(d.base, "state", "idxr"),
		secretsFor:           d.secretsFor,
		probes:               d.probes,
		dataBase:             filepath.Join(d.base, "data"),
		mailSource:           d.mailSource,
		readPassword:         d.readPassword,
		beforeIndex:          d.beforeIndex,
		webTransport:         d.webTransport,
		webWait:              d.webWait,
		dbCatalog:            d.dbCatalog,
		// Pinned unavailable, so the fixtures read the same on a machine
		// with tesseract; OCR tests set fake programs.
		ocr: d.ocr,
	}
	if e.stdin == nil && in.terminal != nil {
		e.stdin = in.terminal
	}
	if e.stdin == nil {
		e.stdin = strings.NewReader(in.typed)
	}
	return e
}

// secretsFor is the desk's keyring. The entries of the google and the db
// commands are kept apart by account; every other account shares one entry,
// as before.
func (d *desk) secretsFor(account string) llm.SecretStore {
	d.asked = append(d.asked, account)
	if !strings.HasPrefix(account, "google-") && !strings.HasPrefix(account, "db:") {
		return d.secrets
	}
	if d.noKeyring {
		return &llm.MemorySecrets{Unavailable: true}
	}
	if d.vault[account] == nil {
		d.vault[account] = &llm.MemorySecrets{}
	}
	return d.vault[account]
}

// runWith runs "idxr <args>" the way main does.
func (d *desk) runWith(in invocation, args ...string) result {
	d.t.Helper()
	command, rest := dispatch(args)
	if command == "" {
		d.t.Fatalf("%v is not a command", args)
	}
	var stdout, stderr bytes.Buffer
	status := runCommand(d.env(in, &stdout, &stderr), command, rest)
	return result{status, stdout.String(), stderr.String()}
}

func (d *desk) run(args ...string) result {
	d.t.Helper()
	return d.runWith(invocation{}, args...)
}

// tree lists every path under dir with its mode, size, and time.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && path == dir {
				return nil
			}
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		size := info.Size()
		if info.IsDir() {
			size = 0
		}
		out = append(out, strings.Join([]string{rel, info.Mode().String(), info.ModTime().String(), string(rune('0' + size%10))}, " "))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// keys returns the key set of the one JSON document in out, and the document.
func document(t *testing.T, out string) (map[string]any, []string) {
	t.Helper()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("standard output is not one line holding one document: %q", out)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if dec.More() {
		t.Fatalf("more than one document: %q", out)
	}
	var keys []string
	for k := range doc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return doc, keys
}

func wantStatus(t *testing.T, r result, status int) {
	t.Helper()
	if r.status != status {
		t.Fatalf("status %d, want %d\nstdout: %s\nstderr: %s", r.status, status, r.stdout, r.stderr)
	}
}

// --- 2.1 command line ---

func TestDispatch(t *testing.T) {
	cases := []struct {
		args    []string
		command string
		rest    []string
	}{
		{[]string{"index"}, "index", []string{}},
		{[]string{"index", "--json", "notes"}, "index", []string{"--json", "notes"}},
		{[]string{"ask", "what"}, "ask", []string{"what"}},
		{[]string{"doctor"}, "doctor", []string{}},
		{[]string{"doctor", "--json"}, "doctor", []string{"--json"}},
		// Everything else is the interactive interface, as before.
		{nil, "", nil},
		{[]string{"notes"}, "", []string{"notes"}},
		{[]string{"./index"}, "", []string{"./index"}},
		{[]string{"./ask"}, "", []string{"./ask"}},
		{[]string{"./doctor"}, "", []string{"./doctor"}},
		{[]string{"./config"}, "", []string{"./config"}},
		{[]string{"Doctor"}, "", []string{"Doctor"}},
		{[]string{"notes", "doctor"}, "", []string{"notes", "doctor"}},
		{[]string{"Index"}, "", []string{"Index"}},
		{[]string{"--setup"}, "", []string{"--setup"}},
		{[]string{"--setup", "index"}, "", []string{"--setup", "index"}},
		{[]string{"--version"}, "", []string{"--version"}},
		{[]string{"notes", "ask"}, "", []string{"notes", "ask"}},
	}
	for _, c := range cases {
		command, rest := dispatch(c.args)
		if command != c.command || !reflect.DeepEqual(append([]string{}, rest...), append([]string{}, c.rest...)) {
			t.Errorf("dispatch(%q) = %q, %q", c.args, command, rest)
		}
	}
}

func TestEachCommandReachesItsHandler(t *testing.T) {
	d := newDesk(t)
	// With no configuration each command fails in its own handler: the
	// document names the command.
	for _, name := range []string{"index", "ask"} {
		r := d.run(name, "--json", "x")
		wantStatus(t, r, exitFailure)
		doc, _ := document(t, r.stdout)
		if doc["command"] != name {
			t.Errorf("%s reached %v", name, doc["command"])
		}
	}
}

func TestUsageErrors(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	before := tree(t, d.base)
	cases := [][]string{
		{"index", "--bogus"},
		{"index", "a", "b"},
		{"index", "--folder", "a", "b"},
		{"index", ""},
		{"index", "--json=maybe"},
		{"ask", "--bogus"},
		{"ask", "one", "two"},
		{"index", "--folder", ""},
		{"index", "--folder", "  "},
		{"ask", "--folder", "", "question"},
		{"ask", ""},
		{"ask", "   \t\n"},
		{"ask"}, // standard input is a terminal
		{"ask", "\xff\xfe"},
		{"ask", strings.Repeat("x", maxQuestionChars+1)},
	}
	for _, args := range cases {
		r := d.run(args...)
		if r.status != exitUsage {
			t.Errorf("%q: status %d\n%s", args, r.status, r.stderr)
		}
		if r.stdout != "" {
			t.Errorf("%q: wrote %q to standard output", args, r.stdout)
		}
		if !strings.Contains(r.stderr, "Run idxr "+args[0]+" --help for usage.") {
			t.Errorf("%q: the message does not point at the help: %s", args, r.stderr)
		}
	}
	// A usage error does nothing: no index, no change.
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed the disk:\n%s\n---\n%s", before, after)
	}

	// With --json a usage error is still one document.
	for _, args := range [][]string{{"index", "--json", "--bogus"}, {"ask", "--bogus", "--json"}, {"ask", "--json", ""}, {"ask", "--json", "a", "b"},
		// A flag after the folder or the question is not read as a flag, and
		// the caller who wrote --json there still gets a document.
		{"ask", "question", "--json"}, {"index", "notes", "--json"}, {"ask", "--bogus", "--json=1"}, {"index", "--bogus", "-json=TRUE"},
		{"ask", "--json", "--folder", "", "question"}} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		doc, _ := document(t, r.stdout)
		if doc["error"] == "" || doc["command"] != args[0] {
			t.Errorf("%q: %v", args, doc)
		}
	}
	// --json after -- is part of the question, not a request for a document.
	if r := d.run("ask", "--bogus", "--", "--json"); r.status != exitUsage || r.stdout != "" {
		t.Errorf("status %d, stdout %q", r.status, r.stdout)
	}
	for _, args := range [][]string{{"ask", "--bogus", "--json=false"}, {"ask", "--bogus", "json"}, {"ask", "--bogus", "--jsonx"}} {
		if r := d.run(args...); r.status != exitUsage || r.stdout != "" {
			t.Errorf("%q: status %d, stdout %q", args, r.status, r.stdout)
		}
	}
}

func TestHelp(t *testing.T) {
	d := newDesk(t)
	for _, name := range []string{"index", "ask"} {
		for _, flag := range []string{"-h", "--help"} {
			r := d.run(name, flag)
			wantStatus(t, r, exitOK)
			if r.stdout != "" || !strings.Contains(r.stderr, "idxr "+name+" [flags]") || !strings.Contains(r.stderr, "-json") ||
				!strings.Contains(r.stderr, "Exit status:") {
				t.Errorf("%s %s:\n%s", name, flag, r.stderr)
			}
		}
	}
	if r := d.run("ask", "--help"); !strings.Contains(r.stderr, "-no-index") {
		t.Errorf("ask help lacks --no-index:\n%s", r.stderr)
	}
}

// --- 2.2 exit status ---

func TestInterruptedStatus(t *testing.T) {
	for signal, want := range map[int]int{int(syscall.SIGINT): 130, int(syscall.SIGTERM): 143, 0: 130} {
		e := &cmdEnv{signal: func() int { return signal }}
		if got := e.interrupted(); got != want {
			t.Errorf("signal %d: status %d, want %d", signal, got, want)
		}
	}
	if got := (&cmdEnv{}).interrupted(); got != 130 {
		t.Errorf("no signal source: %d", got)
	}
	if exitOK != 0 || exitFailure != 1 || exitUsage != 2 || exitNoPassage != 3 {
		t.Fatal("the exit statuses are a contract")
	}
}

func TestOSEnvCancelsOnASignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself SIGTERM here")
	}
	e, stop := osEnv()
	defer stop()
	if e.ctx.Err() != nil || e.signal() != 0 {
		t.Fatal("cancelled before any signal")
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if err := self.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("SIGTERM did not cancel the context")
	}
	if e.signal() != int(syscall.SIGTERM) || e.interrupted() != 143 {
		t.Fatalf("signal %d, status %d", e.signal(), e.interrupted())
	}
}

// --- 3 index ---

func TestIndexTextForm(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	savedConfig, _ := os.ReadFile(d.cfgPath)
	before := tree(t, d.notes)

	r := d.run("index")
	wantStatus(t, r, exitOK)
	want := "Indexed " + d.notes + ": 2 files with text, 2 passages (3 read, 0 unchanged, 0 removed), 1 problem.\n"
	if r.stdout != want {
		t.Fatalf("standard output:\n%q\nwant:\n%q", r.stdout, want)
	}
	// The PDF is listed with its reason, and progress is on standard error.
	if !strings.Contains(r.stderr, "idxr: scan.pdf: ") || !strings.Contains(r.stderr, "idxr: indexing "+d.notes) {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if _, err := extract.FindPdftotext(); err == nil && !strings.Contains(r.stderr, "scan.pdf: no text layer") {
		t.Errorf("the reason is missing:\n%s", r.stderr)
	}

	// The second run finds nothing to read. A PDF that could not be read at
	// all (no pdftotext) is tried again, as the indexer documents.
	r = d.run("index", "--quiet")
	wantStatus(t, r, exitOK)
	unchanged := "(0 read, 3 unchanged, 0 removed)"
	if _, err := extract.FindPdftotext(); err != nil {
		unchanged = "(1 read, 2 unchanged, 0 removed)"
	}
	if !strings.Contains(r.stdout, "2 files with text, 2 passages "+unchanged) {
		t.Fatalf("second run: %q", r.stdout)
	}
	// --quiet silences progress and keeps the problem.
	if strings.Contains(r.stderr, "indexing") || !strings.Contains(r.stderr, "scan.pdf: ") {
		t.Fatalf("--quiet standard error:\n%s", r.stderr)
	}

	if after := tree(t, d.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(savedConfig) {
		t.Fatal("the configuration file changed")
	}
}

func TestIndexJSON(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	wantKeys := []string{"cancelled", "command", "embedding", "error", "files", "folder", "index_bytes", "indexed", "keyword_rebuilt",
		"maintained", "passages", "problems", "rebuilt", "removed", "tokenizer", "total", "unchanged", "vector_build_ms",
		"vector_bytes", "vector_index", "vector_index_bytes", "version", "warning"}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Fatalf("keys %v\nwant %v", keys, wantKeys)
	}
	for k, want := range map[string]any{
		"version": 1.0, "command": "index", "folder": d.notes, "files": 2.0, "passages": 2.0, "total": 3.0,
		"indexed": 3.0, "unchanged": 0.0, "removed": 0.0, "cancelled": false, "rebuilt": "", "warning": "", "error": "",
		"maintained": false, "vector_bytes": 0.0,
		// Keyword search holds no embeddings: there is no vector index.
		"vector_index": "none", "vector_index_bytes": 0.0, "vector_build_ms": 0.0,
		// The default tokenizer, which a new index is built with.
		"tokenizer": "english", "keyword_rebuilt": false,
		// Keyword search embeds nothing: there is no estimate.
		"embedding": nil,
	} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	problems := doc["problems"].([]any)
	if len(problems) != 1 {
		t.Fatalf("problems: %v", problems)
	}
	p := problems[0].(map[string]any)
	if p["path"] != "scan.pdf" || p["status"] == "" || p["reason"] == "" || len(p) != 3 {
		t.Fatalf("problem: %v", p)
	}
	// Progress and the problem are on standard error, not in the way.
	if !strings.Contains(r.stderr, "indexing") || !strings.Contains(r.stderr, "scan.pdf") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	// With nothing to report, problems is an empty list, never null.
	os.Remove(filepath.Join(d.notes, "scan.pdf"))
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, `"problems":[]`) || !strings.Contains(r.stdout, `"removed":1`) || r.stderr != "" {
		t.Fatalf("stdout %s\nstderr %s", r.stdout, r.stderr)
	}
}

func TestIndexFolderOverrideIsNotSaved(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	saved, _ := os.ReadFile(d.cfgPath)
	other := filepath.Join(d.base, "other")
	d.write(other, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")

	for _, args := range [][]string{{"index", "--folder", other}, {"index", other}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if !strings.HasPrefix(r.stdout, "Indexed "+other+": 1 file with text, 1 passage ") {
			t.Fatalf("%q: %s", args, r.stdout)
		}
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("the configuration file changed")
	}
	// The override reaches ask too, and the configured folder was not
	// indexed by any of this.
	r := d.run("ask", "--json", "--no-index", "--folder", other, "sourdough ferment")
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != outcomeNoModel || !strings.Contains(r.stdout, `"path":"bread.md"`) {
		t.Fatalf("%s", r.stdout)
	}
	if r := d.run("ask", "--no-index", "anything"); r.status != exitFailure || !strings.Contains(r.stderr, "No index exists for this folder") {
		t.Fatalf("status %d: %s", r.status, r.stderr)
	}
}

func TestIndexFailures(t *testing.T) {
	d := newDesk(t)
	// No configuration: setup is the only writer, and the message says so.
	r := d.run("index")
	wantStatus(t, r, exitFailure)
	if r.stdout != "" || !strings.Contains(r.stderr, "idxr --setup") {
		t.Fatalf("stdout %q stderr %s", r.stdout, r.stderr)
	}
	if exists(d.cfgPath) || exists(d.cache) {
		t.Fatal("a run without configuration wrote something")
	}
	// A folder that is not there.
	d.configure(nil)
	r = d.run("index", "--json", filepath.Join(d.base, "gone"))
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); !strings.Contains(doc["error"].(string), "Folder does not exist") {
		t.Fatalf("%v", doc)
	}
	// A configuration file that cannot be used.
	d.write(filepath.Dir(d.cfgPath), "config.json", `{"folder": 7}`)
	r = d.run("index")
	wantStatus(t, r, exitFailure)
	if r.stdout != "" || !strings.Contains(r.stderr, "config.json") {
		t.Fatalf("stderr %s", r.stderr)
	}
}

// --- 4 ask ---

func TestAskAnswersWithACitation(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers ", "with ", "a floor ", "[1].\n"} }
	d.configure(localChat(srv))

	// The default run indexes first: the folder was never indexed.
	r := d.run("ask", "what did we decide about the pricing floor")
	wantStatus(t, r, exitOK)
	if want := "Tiers with a floor [1].\n\n[1] pricing.md lines 1-3 Pricing\n"; r.stdout != want {
		t.Fatalf("standard output:\n%q\nwant:\n%q", r.stdout, want)
	}
	for _, want := range []string{"idxr: indexing " + d.notes, "idxr: Indexed " + d.notes + ": 2 files with text", "idxr: asking qwen-test (local) with 1 passage"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("standard error lacks %q:\n%s", want, r.stderr)
		}
	}
	// The prompt held the question and the passage. The one other request
	// asked the local service for the model's context window.
	reqs := chatRequests(srv)
	if len(reqs) != 1 || srv.Count("/api/show") != 1 || !strings.Contains(reqs[0].Body, "what did we decide about the pricing floor") || !strings.Contains(reqs[0].Body, "usage tiers") {
		t.Fatalf("requests: %+v", reqs)
	}

	// --quiet leaves nothing on standard error for a clean answer.
	r = d.run("ask", "--quiet", "pricing floor")
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("--quiet standard error: %s", r.stderr)
	}
}

// chatRequests are the chat requests the fake service received, without the
// lookups of the model's context window.
func chatRequests(srv *llmtest.Server) []llmtest.Request {
	var out []llmtest.Request
	for _, r := range srv.Requests() {
		if r.Path == "/api/chat" || r.Path == "/v1/chat/completions" {
			out = append(out, r)
		}
	}
	return out
}

func TestAskQuestionFromAPipe(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	r := d.runWith(invocation{stdin: strings.NewReader("how much sun do tomatoes need\n")}, "ask", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["question"] != "how much sun do tomatoes need" || doc["outcome"] != outcomeAnswered {
		t.Fatalf("%v", doc)
	}
	if reqs := chatRequests(srv); len(reqs) != 1 || !strings.Contains(reqs[0].Body, "how much sun do tomatoes need") {
		t.Fatalf("requests: %+v", reqs)
	}

	// The argument wins, and standard input is then left alone.
	r = d.runWith(invocation{stdin: strings.NewReader("ignored words")}, "ask", "--json", "pricing floor")
	if doc, _ := document(t, r.stdout); doc["question"] != "pricing floor" {
		t.Fatalf("%v", doc)
	}
	// An empty pipe is an empty question; too much input is refused unread.
	if r := d.runWith(invocation{stdin: strings.NewReader("")}, "ask"); r.status != exitUsage {
		t.Fatalf("empty pipe: status %d", r.status)
	}
	if r := d.runWith(invocation{stdin: io.LimitReader(endless{}, 1<<30)}, "ask"); r.status != exitUsage ||
		!strings.Contains(r.stderr, "Standard input holds more than") {
		t.Fatalf("endless pipe: status %d: %s", r.status, r.stderr)
	}
	// The limit counts the question, not the blank lines around it.
	r = d.runWith(invocation{stdin: strings.NewReader(strings.Repeat("\n", 9000) + "pricing floor\n\n")}, "ask", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["question"] != "pricing floor" {
		t.Fatalf("%v", doc)
	}
	long := strings.Repeat("\U0001F600", maxQuestionChars) // four bytes each
	if r := d.runWith(invocation{stdin: strings.NewReader(long + "\n")}, "ask", "--no-index"); r.status == exitUsage {
		t.Fatalf("a question of exactly %d characters was refused on standard input: %s", maxQuestionChars, r.stderr)
	}
	if r := d.runWith(invocation{stdin: strings.NewReader(long + "x")}, "ask"); r.status != exitUsage ||
		!strings.Contains(r.stderr, "longer than 2000 characters") {
		t.Fatalf("status %d: %s", r.status, r.stderr)
	}
	// A question that starts with a dash goes after --.
	r = d.run("ask", "--json", "--", "--pricing floor")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["question"] != "--pricing floor" {
		t.Fatalf("%v", doc)
	}
}

// endless is input that never ends.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestAskNoIndex(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	// Never indexed: status 1, the reason, and nothing created.
	r := d.run("ask", "--no-index", "pricing floor")
	wantStatus(t, r, exitFailure)
	if r.stdout != "" || !strings.Contains(r.stderr, "No index exists for this folder. Run idxr index first") {
		t.Fatalf("stdout %q stderr %s", r.stdout, r.stderr)
	}
	if exists(d.cache) || len(srv.Requests()) != 0 {
		t.Fatal("--no-index on an unindexed folder created or sent something")
	}

	// Indexed: --no-index answers from the index as it is. A note written
	// since is not seen until the index is updated.
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")
	r = d.run("ask", "--no-index", "pricing floor")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "indexing") {
		t.Fatalf("--no-index indexed:\n%s", r.stderr)
	}
	wantStatus(t, d.run("ask", "--no-index", "sourdough ferment"), exitNoPassage)
	wantStatus(t, d.run("ask", "sourdough ferment"), exitOK)
}

func TestAskStatuses(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	check := func(name string, r result, status int, outcome string, stderr string) map[string]any {
		t.Helper()
		if r.status != status {
			t.Fatalf("%s: status %d, want %d\n%s", name, r.status, status, r.stderr)
		}
		if !strings.Contains(r.stderr, stderr) {
			t.Fatalf("%s: standard error lacks %q:\n%s", name, stderr, r.stderr)
		}
		doc, _ := document(t, r.stdout)
		if doc["outcome"] != outcome {
			t.Fatalf("%s: outcome %v, want %s", name, doc["outcome"], outcome)
		}
		// The invariant a script relies on: error is set exactly when the
		// status is not 0.
		if (doc["error"] != "") != (status != 0) {
			t.Fatalf("%s: status %d with error %q", name, status, doc["error"])
		}
		return doc
	}
	// Every case runs twice: the text form must leave standard output empty
	// unless the status is 0, and the document must say what happened.
	both := func(name string, status int, outcome, stderr string, args ...string) map[string]any {
		t.Helper()
		text := d.run(append([]string{"ask"}, args...)...)
		if text.status != status {
			t.Fatalf("%s: text form status %d, want %d\n%s", name, text.status, status, text.stderr)
		}
		if status != 0 && text.stdout != "" {
			t.Fatalf("%s: status %d with standard output %q", name, status, text.stdout)
		}
		if status == 0 && text.stdout == "" {
			t.Fatalf("%s: no answer on standard output", name)
		}
		return check(name, d.run(append([]string{"ask", "--json"}, args...)...), status, outcome, stderr)
	}

	// Answered.
	doc := both("answered", exitOK, outcomeAnswered, "", "pricing floor")
	if doc["model"] != "qwen-test" || doc["mode"] != "keyword" || doc["answer"] != "The notes cover this [1]." {
		t.Fatalf("%v", doc)
	}

	// No passage: its own status, and the model is not called.
	calls := srv.Count("/api/chat")
	both("no passage", exitNoPassage, outcomeNoPassages, "Nothing relevant to that question was found", "quantum chromodynamics")
	if srv.Count("/api/chat") != calls {
		t.Fatal("the model was called with no passage")
	}

	// An invented citation is removed, with a warning, and still succeeds.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"A floor [1]. ", "And a ceiling [9]."} }
	})
	doc = both("unsupported", exitOK, outcomeAnswered, "Unsupported reference", "pricing floor")
	if doc["answer"] != "A floor [1]. And a ceiling." || len(doc["warnings"].([]any)) != 1 {
		t.Fatalf("%v", doc)
	}

	// An answer with no citation lists what the model was given.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"Twenty dollars."} }
	})
	doc = both("uncited", exitOK, outcomeAnswered, "cites no source", "pricing floor")
	if len(doc["citations"].([]any)) != 1 {
		t.Fatalf("%v", doc)
	}

	// Cut off at the size limit: a partial answer, a warning, status 0.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string {
			tokens := []string{"Start [1]. "}
			for i := 0; i < llm.MaxAnswerBytes/1000+10; i++ {
				tokens = append(tokens, strings.Repeat("word ", 200))
			}
			return tokens
		}
	})
	doc = both("cut off", exitOK, outcomeTooLong, "The answer was cut off because it passed the size limit.", "pricing floor")
	if n := len(doc["answer"].(string)); n == 0 || n > llm.MaxAnswerBytes {
		t.Fatalf("answer of %d bytes", n)
	}

	// The model returns no text.
	srv.Set(func(s *llmtest.Server) { s.Answer = func([]llmtest.ChatMessage) []string { return nil } })
	both("empty", exitFailure, outcomeModelEmpty, "The chat model returned no text.", "pricing floor")

	// The model fails before any text: the service is gone.
	srv.Close()
	doc = both("model failure", exitFailure, outcomeModelFailed, "The chat model failed: ", "pricing floor")
	if doc["answer"] != "" || len(doc["citations"].([]any)) != 1 {
		t.Fatalf("%v", doc)
	}

	// No chat model configured: status 1, and the message names setup.
	d.configure(nil)
	doc = both("no model", exitFailure, outcomeNoModel, "No chat model is configured", "pricing floor")
	if !strings.Contains(doc["error"].(string), "idxr --setup") || len(doc["citations"].([]any)) != 1 || doc["model"] != "" {
		t.Fatalf("%v", doc)
	}
	// The same when the search finds nothing: with no model there is no
	// answer to be had, and that is what the status says.
	doc = both("no model, no passage", exitFailure, outcomeNoModel, "idxr --setup", "quantum chromodynamics")
	if len(doc["citations"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
}

// A stream that breaks part way is a failure, and the partial text is kept
// out of standard output.
func TestAskStreamBrokenPartWay(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers with a floor [1]. ", "never sent"} }
	srv.BlockAfter = 1
	d.configure(localChat(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)

	done := make(chan result, 2)
	go func() { done <- d.run("ask", "--no-index", "pricing floor") }()
	go func() { done <- d.run("ask", "--no-index", "--json", "pricing floor") }()
	deadline := time.Now().Add(20 * time.Second)
	for srv.Count("/api/chat") < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the model was never asked")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // let the first token arrive
	srv.CloseClientConnections()
	sawDocument := false
	for i := 0; i < 2; i++ {
		r := <-done
		wantStatus(t, r, exitFailure)
		if r.stdout == "" {
			continue
		}
		sawDocument = true
		doc, _ := document(t, r.stdout)
		if doc["outcome"] != outcomeModelFailed || doc["error"] == "" || doc["answer"] != "Tiers with a floor [1]." {
			t.Fatalf("%v", doc)
		}
	}
	if !sawDocument {
		t.Fatal("the JSON run wrote no document")
	}
}

func TestAskJSON(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	r := d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	wantKeys := []string{"answer", "answer_tokens", "citations", "command", "context_tokens", "error", "filters", "mode", "model", "outcome",
		"prompt_tokens", "question", "rerank_notice", "reranked", "session", "sources_dropped", "sources_used", "version", "warnings"}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Fatalf("keys %v\nwant %v", keys, wantKeys)
	}
	// query-filters 5.1: with no filter, every list is [] and every date "".
	if got := fmt.Sprint(doc["filters"]); got != "map[after: before: file:[] folder:[] heading:[] kind:[] section:[]]" {
		t.Errorf("filters = %s", got)
	}
	if !strings.Contains(r.stdout, `"filters":{"folder":[],"file":[],"kind":[],"heading":[],"section":[],"after":"","before":""}`) {
		t.Errorf("the filters object is not written with empty lists: %s", r.stdout)
	}
	for k, want := range map[string]any{
		"version": 1.0, "command": "ask", "question": "pricing floor", "outcome": "answered", "mode": "keyword",
		"answer": "The notes cover this [1].", "model": "qwen-test", "error": "",
		// Re-ranking is off by default: the two fields are there and empty.
		"reranked": false, "rerank_notice": "",
	} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if w, ok := doc["warnings"].([]any); !ok || len(w) != 0 {
		t.Errorf("warnings: %v", doc["warnings"])
	}
	citations := doc["citations"].([]any)
	if len(citations) != 1 {
		t.Fatalf("citations: %v", citations)
	}
	c := citations[0].(map[string]any)
	var citationKeys []string
	for k := range c {
		citationKeys = append(citationKeys, k)
	}
	sort.Strings(citationKeys)
	if want := []string{"first_line", "heading", "last_line", "locator", "number", "page", "path", "text"}; !reflect.DeepEqual(citationKeys, want) {
		t.Fatalf("citation keys %v\nwant %v", citationKeys, want)
	}
	for k, want := range map[string]any{
		"number": 1.0, "path": "pricing.md", "locator": "lines 1-3", "first_line": 1.0, "last_line": 3.0, "page": 0.0,
		"heading": "Pricing",
	} {
		if c[k] != want {
			t.Errorf("citation %s = %v, want %v", k, c[k], want)
		}
	}
	if !strings.Contains(c["text"].(string), "We decided on usage tiers with a floor.") {
		t.Errorf("citation text: %v", c["text"])
	}

	// A failure is still a document, with error set and a non-zero status.
	r = d.run("ask", "--json", "--folder", filepath.Join(d.base, "gone"), "pricing floor")
	wantStatus(t, r, exitFailure)
	doc, keys = document(t, r.stdout)
	if !reflect.DeepEqual(keys, wantKeys) || doc["error"] == "" || doc["outcome"] != outcomeError || doc["question"] != "pricing floor" {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stdout, `"citations":[]`) || !strings.Contains(r.stdout, `"warnings":[]`) {
		t.Fatalf("empty lists are not lists: %s", r.stdout)
	}
}

// --- 5.1 safety ---

func remoteChat(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = srv.URL + "/v1"
	}
}

func TestCommandsRefuseAnUnconfirmedRemoteConfiguration(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	d.environ[llm.KeyEnvVar] = "sk-test"
	// The file sends questions and passages to an endpoint, and nobody
	// confirmed that in the setup screen: an edited or planted file.
	cfg := d.configure(remoteChat(srv))
	before := tree(t, d.base)

	refused := func(when string, args ...string) {
		t.Helper()
		for _, form := range [][]string{args, append([]string{args[0], "--json"}, args[1:]...)} {
			r := d.run(form...)
			wantStatus(t, r, exitFailure)
			for _, want := range []string{"sends data off this machine", "has not been confirmed here", "idxr --setup", "Nothing has been sent."} {
				if !strings.Contains(r.stderr, want) {
					t.Fatalf("%s %q: the message lacks %q:\n%s", when, form, want, r.stderr)
				}
			}
			if len(form) > len(args) {
				if doc, _ := document(t, r.stdout); !strings.Contains(doc["error"].(string), "idxr --setup") {
					t.Fatalf("%s: %v", when, doc)
				}
			} else if r.stdout != "" {
				t.Fatalf("%s %q: standard output %q", when, form, r.stdout)
			}
		}
		if n := len(srv.Requests()); n != 0 {
			t.Fatalf("%s: %d requests reached the endpoint", when, n)
		}
	}

	refused("no index", "index")
	refused("no index", "ask", "pricing floor")
	refused("no index", "ask", "--no-index", "pricing floor")
	refused("no index", "watch")
	// Nothing at all was written: not in the folder, and no index either.
	if after := tree(t, d.base); after != before {
		t.Fatalf("a refused run wrote something:\n%s\n---\n%s", before, after)
	}

	// The same holds when the folder already has an index from a local
	// configuration.
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	d.configure(remoteChat(srv))
	notes := tree(t, d.notes)
	refused("local index", "index")
	refused("local index", "ask", "pricing floor")
	refused("local index", "ask", "--no-index", "pricing floor")
	refused("local index", "watch")

	// The setup screen confirms. From then on the commands run and reach
	// the endpoint with the key.
	s, err := idxsession.Open(idxsession.Options{ConfigPath: d.cfgPath, CacheBase: d.cache, Config: &cfg, Confirmed: true,
		Getenv: func(k string) string { return d.environ[k] }, SecretsFor: func(string) llm.SecretStore { return d.secrets }})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	r := d.run("ask", "--quiet", "pricing floor")
	wantStatus(t, r, exitOK)
	if !strings.HasPrefix(r.stdout, "The notes cover this [1].\n\n[1] pricing.md ") {
		t.Fatalf("%s", r.stdout)
	}
	if reqs := srv.Requests(); len(reqs) != 1 || reqs[0].Auth != "Bearer sk-test" {
		t.Fatalf("requests: %+v", reqs)
	}

	// The confirmation is for that endpoint and that folder. A file edited
	// to send elsewhere, or a run pointed at another folder, is refused.
	other := llmtest.NewServer()
	defer other.Close()
	d.configure(remoteChat(other))
	r = d.run("ask", "pricing floor")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr --setup") || len(other.Requests()) != 0 {
		t.Fatalf("a changed endpoint was used: %s", r.stderr)
	}
	d.configure(remoteChat(srv))
	elsewhere := filepath.Join(d.base, "elsewhere")
	d.write(elsewhere, "secret.md", "# Secret\n\nThe pricing floor of the other project is forty dollars a month.\n")
	for _, args := range [][]string{{"ask", "--folder", elsewhere, "pricing floor"}, {"index", elsewhere}} {
		r = d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr --setup") || !strings.Contains(r.stderr, elsewhere) {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	if n := len(srv.Requests()); n != 1 {
		t.Fatalf("%d requests after the refusals", n)
	}
	if after := tree(t, d.notes); after != notes {
		t.Fatalf("the folder changed:\n%s\n---\n%s", notes, after)
	}
	if after := tree(t, elsewhere); !strings.Contains(after, "secret.md") || strings.Count(after, "\n") != 1 {
		t.Fatalf("the other folder changed:\n%s", after)
	}
}

func TestCommandsRefuseAFolderThatHoldsTheCacheOrConfiguration(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	if err := os.MkdirAll(d.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	before := tree(t, d.base)
	if err := os.MkdirAll(filepath.Join(d.base, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{d.base, filepath.Join(d.base, "cache"), filepath.Dir(d.cfgPath), filepath.Join(d.base, "state")} {
		for _, args := range [][]string{
			{"index", folder}, {"index", "--folder", folder}, {"index", "--json", folder},
			{"ask", "--folder", folder, "pricing floor"}, {"ask", "--json", "--folder", folder, "pricing floor"},
		} {
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "The folder "+folder+" contains idxr's own directory") {
				t.Fatalf("%q does not name the folder:\n%s", args, r.stderr)
			}
			if args[1] == "--json" {
				if doc, _ := document(t, r.stdout); doc["error"] == "" {
					t.Fatalf("%q: %v", args, doc)
				}
			} else if r.stdout != "" {
				t.Fatalf("%q: standard output %q", args, r.stdout)
			}
		}
	}
	// The configured folder is refused the same way.
	d.configure(func(c *config.Config) { setFolder(c, d.base) })
	before = tree(t, d.base)
	wantStatus(t, d.run("index"), exitFailure)
	wantStatus(t, d.run("ask", "pricing floor"), exitFailure)
	if after := tree(t, d.base); after != before {
		t.Fatalf("a refused folder was written to:\n%s\n---\n%s", before, after)
	}
}

func TestCommandsWriteNothingInsideTheFolder(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	d.configure(func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
	})
	saved, _ := os.ReadFile(d.cfgPath)
	before := tree(t, d.notes)
	// The commands are run from inside the folder, as a script might.
	t.Chdir(d.notes)
	for _, args := range [][]string{
		{"index"}, {"index", "--json"}, {"index", "."}, {"ask", "pricing floor"}, {"ask", "--json", "tomatoes and sun"},
		{"ask", "--no-index", "quantum chromodynamics"},
	} {
		if r := d.run(args...); r.status != exitOK && r.status != exitNoPassage {
			t.Fatalf("%q: status %d\n%s", args, r.status, r.stderr)
		}
	}
	if after := tree(t, d.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("the configuration file changed")
	}
	if srv.Count("/api/embed") == 0 {
		t.Fatal("the hybrid run never embedded")
	}
}

// Text from a note, a file name, a model, or a backend error cannot drive
// the terminal of whoever runs the command.
func TestOutputIsSafeForATerminal(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	const (
		clear = "\x1b[2J"             // clears the screen
		title = "\x1b]0;pwned\x07"    // sets the window title
		paste = "\x1b]52;c;QQ==\x07"  // writes the clipboard
		c1    = "\u009b2J"            // the same clear, as a C1 control
		bidi  = "\u202egnp.exe\u202c" // displays in another order
	)
	srv.Answer = func([]llmtest.ChatMessage) []string {
		return []string{"Twenty " + clear + title, paste + c1 + bidi + "\r dollars [1]."}
	}
	d.configure(localChat(srv))
	// A note whose heading and text carry sequences, and a file whose name
	// does and which cannot be indexed.
	d.write(d.notes, "pricing.md", "# Pricing "+clear+title+"\n\nThe floor "+paste+c1+" is twenty dollars a month for every account.\n")
	d.write(d.notes, "evil"+clear+c1+bidi+"\nname.md", "x\n")

	raw := func(s string) string {
		for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\u202c", "\r", "\x7f"} {
			if strings.Contains(s, bad) {
				return bad
			}
		}
		return ""
	}
	for _, args := range [][]string{
		{"index"}, {"index", "--json"}, {"ask", "floor dollars"}, {"ask", "--json", "floor dollars"},
		{"ask", "--json", "floor " + clear + c1 + bidi + " dollars"},
		{"index", "--folder", filepath.Join(d.base, "gone"+clear+c1)},
		{"index", "--json", "--folder", filepath.Join(d.base, "gone"+clear+c1)},
		{"ask", "--bogus" + clear + c1},
	} {
		r := d.run(args...)
		if bad := raw(r.stdout); bad != "" {
			t.Errorf("%q: standard output holds %q:\n%q", args, bad, r.stdout)
		}
		if bad := raw(r.stderr); bad != "" {
			t.Errorf("%q: standard error holds %q:\n%q", args, bad, r.stderr)
		}
		// One message, one line: a file name cannot forge a second line.
		for _, line := range strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n") {
			if line != "" && !strings.HasPrefix(line, "idxr: ") {
				t.Errorf("%q: a line of standard error is not idxr's own: %q", args, line)
			}
		}
	}

	// The document still carries the text exactly: a parser reads back what
	// the model wrote and what the file is called.
	r := d.run("ask", "--json", "--no-index", "floor dollars")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if want := "Twenty " + clear + title + paste + c1 + bidi + "\r dollars [1]."; doc["answer"] != want {
		t.Fatalf("answer %q\nwant   %q", doc["answer"], want)
	}
	if c := doc["citations"].([]any)[0].(map[string]any); !strings.Contains(c["heading"].(string), clear+title) {
		t.Fatalf("heading %q", c["heading"])
	}
	r = d.run("index", "--json")
	doc, _ = document(t, r.stdout)
	found := false
	for _, p := range doc["problems"].([]any) {
		if p.(map[string]any)["path"] == "evil"+clear+c1+bidi+"\nname.md" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the file name is not in the document as it is on disk: %s", r.stdout)
	}
	// The question is cleaned before it goes anywhere.
	r = d.run("ask", "--json", "--no-index", "floor "+clear+c1+bidi+" dollars")
	if doc, _ := document(t, r.stdout); raw(doc["question"].(string)) != "" {
		t.Fatalf("question %q", doc["question"])
	}
}

// A key never appears in what the commands write, even when the endpoint
// quotes it back in an error.
func TestKeyIsNotPrinted(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-the-right-key"
	srv.EchoAuth = true
	d.environ[llm.KeyEnvVar] = "sk-wrong-SECRET-value"
	cfg := d.configure(remoteChat(srv))
	s, err := idxsession.Open(idxsession.Options{ConfigPath: d.cfgPath, CacheBase: d.cache, Config: &cfg, Confirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	for _, args := range [][]string{{"ask", "pricing floor"}, {"ask", "--json", "pricing floor"}, {"index", "--json"}} {
		r := d.run(args...)
		if strings.Contains(r.stdout+r.stderr, "SECRET") {
			t.Fatalf("%q printed the key:\n%s\n%s", args, r.stdout, r.stderr)
		}
	}
	r := d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != outcomeModelFailed {
		t.Fatalf("%v", doc)
	}
	// The endpoint did quote the key: the message shows where it was.
	if want := "Incorrect API key provided: [API key removed]"; !strings.Contains(doc["error"].(string), want) || !strings.Contains(r.stderr, want) {
		t.Fatalf("the echoed key was not replaced:\n%s\n%s", r.stdout, r.stderr)
	}
}

// --- 5.2 interruption, in process ---

func TestIndexInterrupted(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGINT)}, "index")
	wantStatus(t, r, 130)
	if r.stdout != "" || !strings.Contains(r.stderr, "Indexing was cancelled. The previous index is still in use") {
		t.Fatalf("stdout %q\nstderr %s", r.stdout, r.stderr)
	}
	r = d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGTERM)}, "index", "--json")
	wantStatus(t, r, 143)
	doc, _ := document(t, r.stdout)
	if doc["cancelled"] != true || doc["error"] == "" || doc["files"] != 2.0 {
		t.Fatalf("%v", doc)
	}
	// The previous index still answers, and a later run finishes the work.
	r = d.run("ask", "--json", "--no-index", "pricing floor")
	if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeNoModel || len(doc["citations"].([]any)) != 1 {
		t.Fatalf("%v", doc)
	}
	r = d.run("index")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "3 files with text") {
		t.Fatalf("%s", r.stdout)
	}
}

func TestAskInterrupted(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers with a floor [1]. ", "never sent"} }
	srv.BlockAfter = 1
	d.configure(localChat(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)

	for _, form := range [][]string{{"ask", "--no-index", "pricing floor"}, {"ask", "--no-index", "--json", "pricing floor"}} {
		ctx, cancel := context.WithCancel(context.Background())
		calls := srv.Count("/api/chat")
		done := make(chan result, 1)
		go func() { done <- d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGINT)}, form...) }()
		deadline := time.Now().Add(20 * time.Second)
		for srv.Count("/api/chat") == calls {
			if time.Now().After(deadline) {
				t.Fatal("the model was never asked")
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond) // let the first token arrive
		cancel()
		r := <-done
		wantStatus(t, r, 130)
		if !strings.Contains(r.stderr, "Interrupted.") {
			t.Fatalf("%q: %s", form, r.stderr)
		}
		if form[2] != "--json" {
			if r.stdout != "" {
				t.Fatalf("a partial answer was printed: %q", r.stdout)
			}
			continue
		}
		doc, _ := document(t, r.stdout)
		if doc["outcome"] != outcomeInterrupted || doc["answer"] != "Tiers with a floor [1]. " || doc["error"] == "" ||
			len(doc["citations"].([]any)) != 1 {
			t.Fatalf("%v", doc)
		}
	}

	// Interrupted while the question is still being read from a pipe that
	// never closes: the command does not hang.
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	defer writer.Close()
	done := make(chan result, 1)
	go func() {
		done <- d.runWith(invocation{ctx: ctx, stdin: reader, signal: int(syscall.SIGTERM)}, "ask", "--json")
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case r := <-done:
		wantStatus(t, r, 143)
		if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeInterrupted {
			t.Fatalf("%v", doc)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the command waited on standard input after the interruption")
	}
}

// An embedding backend that fails is a warning: the run finishes with
// keyword search, in both commands.
func TestEmbeddingFailureIsAWarning(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	srv.FailEmbed = true
	d.configure(func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
	})
	r := d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if emb, ok := doc["embedding"].(map[string]any); !ok || emb["passages"].(float64) == 0 {
		t.Fatalf("the document lacks the estimate it set out to embed: %v", doc["embedding"])
	}
	if !strings.Contains(doc["warning"].(string), "Keyword search only for now") || !strings.Contains(r.stderr, "Keyword search only for now") {
		t.Fatalf("%v\n%s", doc, r.stderr)
	}
	r = d.run("ask", "--json", "--quiet", "pricing floor")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["mode"] != "keyword" || len(doc["warnings"].([]any)) == 0 {
		t.Fatalf("%v", doc)
	}
}
