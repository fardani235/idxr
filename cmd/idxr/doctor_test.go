package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/doctor"
	"idxr/internal/extract"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// The doctor command, in the test process. The checks themselves are tested
// in internal/doctor; these tests are about the command: its flags, its two
// forms of output, its streams, and its exit status.

// steadyProbes make the machine checks the same on every machine.
func steadyProbes() doctor.Probes {
	return doctor.Probes{
		FindPdftotext:    func() (string, error) { return "/usr/bin/pdftotext", nil },
		PdftotextVersion: func(context.Context, string) (string, error) { return "24.02.0", nil },
		FindTesseract:    func() (string, error) { return "/usr/bin/tesseract", nil },
		FindPdftoppm:     func() (string, error) { return "/usr/bin/pdftoppm", nil },
		TesseractVersion: func(context.Context, string) (string, error) { return "5.3.0", nil },
		PdftoppmVersion:  func(context.Context, string) (string, error) { return "24.02.0", nil },
		FreeBytes:        func(string) (uint64, error) { return 8 << 30, nil },
	}
}

func newDoctorDesk(t *testing.T) *desk {
	d := newDesk(t)
	d.probes = steadyProbes()
	return d
}

func hybridLocal(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	}
}

var (
	doctorKeys      = "checks command error ok version"
	doctorCheckKeys = "detail hint name status"
)

// checks returns the checks of a doctor document by name.
func checks(t *testing.T, doc map[string]any) map[string]map[string]any {
	t.Helper()
	list, ok := doc["checks"].([]any)
	if !ok {
		t.Fatalf("checks is not a list: %v", doc["checks"])
	}
	out := map[string]map[string]any{}
	for _, item := range list {
		if got := mapKeys(item); got != doctorCheckKeys {
			t.Fatalf("check keys %q, want %q", got, doctorCheckKeys)
		}
		c := item.(map[string]any)
		out[c["name"].(string)] = c
	}
	return out
}

// --- 1.3 dispatch, help, usage ---

func TestDoctorReachesItsHandler(t *testing.T) {
	d := newDoctorDesk(t)
	r := d.run("doctor", "--json")
	wantStatus(t, r, exitFailure) // no configuration
	if doc, _ := document(t, r.stdout); doc["command"] != "doctor" {
		t.Fatalf("doctor reached %v", doc["command"])
	}
}

func TestDoctorHelp(t *testing.T) {
	d := newDoctorDesk(t)
	for _, flag := range []string{"-h", "--help"} {
		r := d.run("doctor", flag)
		wantStatus(t, r, exitOK)
		for _, want := range []string{"idxr doctor [flags]", "-json", "-folder", "Exit status:", "changes nothing"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%s: the help lacks %q:\n%s", flag, want, r.stderr)
			}
		}
		// Help goes to standard error, and doctor has no progress to silence.
		if r.stdout != "" || strings.Contains(r.stderr, "-quiet") {
			t.Errorf("%s: stdout %q\n%s", flag, r.stdout, r.stderr)
		}
	}
}

func TestDoctorUsageErrors(t *testing.T) {
	d := newDoctorDesk(t)
	d.configure(nil)
	before := tree(t, d.base)
	for _, args := range [][]string{
		{"doctor", "--bogus"},
		{"doctor", "--quiet"}, // index and ask take it; doctor does not
		{"doctor", "notes"},
		{"doctor", "--folder", d.notes, "extra"},
		{"doctor", "--folder", ""},
		{"doctor", "--folder", "  "},
		{"doctor", "--folder"},
		{"doctor", "--json=maybe"},
		{"doctor", ""},
	} {
		r := d.run(args...)
		if r.status != exitUsage {
			t.Errorf("%q: status %d\n%s", args, r.status, r.stderr)
		}
		if r.stdout != "" {
			t.Errorf("%q: wrote %q to standard output", args, r.stdout)
		}
		if !strings.Contains(r.stderr, "Run idxr doctor --help for usage.") {
			t.Errorf("%q: the message does not point at the help: %s", args, r.stderr)
		}
	}
	// With --json a usage error is still one document, wherever --json is.
	for _, args := range [][]string{
		{"doctor", "--json", "--bogus"}, {"doctor", "--bogus", "--json"}, {"doctor", "--json", "notes"},
		{"doctor", "notes", "--json"}, {"doctor", "--json", "--folder", ""}, {"doctor", "--bogus", "-json=TRUE"},
	} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		doc, keys := document(t, r.stdout)
		if strings.Join(keys, " ") != doctorKeys {
			t.Errorf("%q: keys %v", args, keys)
		}
		if doc["error"] == "" || doc["command"] != "doctor" || doc["ok"] != false || doc["version"] != 1.0 {
			t.Errorf("%q: %v", args, doc)
		}
		// No check ran: an empty list, not null.
		if list, ok := doc["checks"].([]any); !ok || len(list) != 0 {
			t.Errorf("%q: checks %v", args, doc["checks"])
		}
	}
	if r := d.run("doctor", "--bogus", "--json=false"); r.status != exitUsage || r.stdout != "" {
		t.Errorf("status %d, stdout %q", r.status, r.stdout)
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed the disk:\n%s\n---\n%s", before, after)
	}
}

// --- 1.2 and 1.3: the two forms and the status ---

func TestDoctorTextForm(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d := newDoctorDesk(t)
	d.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.LocalModel = "llama3.2" })
	r := d.run("doctor")
	wantStatus(t, r, exitFailure)
	// A failed check is in the report. Standard error is for failures of
	// the command itself, and there is none.
	if r.stderr != "" {
		t.Fatalf("standard error: %q", r.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	want := []string{
		"ok    runtime          idxr " + version + ", ",
		"ok    configuration    " + d.cfgPath,
		"ok    workspaces       1 workspace, default is active",
		"ok    folder           workspace default: " + d.notes + ", 3 supported files",
		"ok    pdftotext        /usr/bin/pdftotext, version 24.02.0",
		"ok    ocr              /usr/bin/tesseract, version 5.3.0; /usr/bin/pdftoppm, version 24.02.0; scanned PDF pages are OCRed",
		"warn  index            this folder has not been indexed yet",
		"      hint             idxr index",
		"ok    disk             8.0 GiB free",
		"fail  local service    " + srv.URL + ", 1 model; llama3.2 is not among them",
		"      hint             ollama pull llama3.2",
		"fail  chat model       llama3.2 is not offered by the local service",
		"      hint             ollama pull llama3.2",
		"skip  embedding model  keyword search is configured",
		"ok    egress log       no request has been recorded; there is no log at " + filepath.Join(d.base, "state", "idxr", "egress.log"),
		"8 ok, 1 warn, 2 fail, 1 skip",
	}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d:\n%s", len(lines), len(want), r.stdout)
	}
	for i, line := range lines {
		if !strings.HasPrefix(line, want[i]) || (i != 0 && line != want[i]) {
			t.Errorf("line %d:\n got %q\nwant %q", i+1, line, want[i])
		}
	}
}

func TestDoctorStatusAndJSON(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	d := newDoctorDesk(t)

	// run returns the document, after checking what holds for every run: the
	// key set, and that error is empty exactly when the status is 0.
	run := func(status int, args ...string) (map[string]any, map[string]map[string]any) {
		t.Helper()
		text := d.run(append([]string{"doctor"}, args...)...)
		wantStatus(t, text, status)
		r := d.run(append([]string{"doctor", "--json"}, args...)...)
		wantStatus(t, r, status)
		doc, keys := document(t, r.stdout)
		if strings.Join(keys, " ") != doctorKeys {
			t.Fatalf("keys %v, want %s", keys, doctorKeys)
		}
		if doc["version"] != 1.0 || doc["command"] != "doctor" {
			t.Fatalf("%v", doc)
		}
		if (doc["error"] == "") != (status == 0) || doc["ok"] != (status == 0) {
			t.Fatalf("status %d with ok %v and error %q", status, doc["ok"], doc["error"])
		}
		if r.stderr != "" || text.stderr != "" {
			t.Fatalf("standard error: %q %q", r.stderr, text.stderr)
		}
		return doc, checks(t, doc)
	}

	// No configuration: status 1, and the checks that need none still ran.
	doc, cs := run(exitFailure)
	if doc["error"] != "1 check failed" || len(cs) != 12 {
		t.Fatalf("%v", doc)
	}
	if c := cs["configuration"]; c["status"] != "fail" || !strings.Contains(c["detail"].(string), d.cfgPath) || c["hint"] != "idxr --setup" {
		t.Fatalf("%v", c)
	}
	for _, name := range []string{"workspaces", "folder", "index", "local service", "chat model", "embedding model"} {
		if cs[name]["status"] != "skip" || cs[name]["detail"] != "no configuration" {
			t.Fatalf("%s: %v", name, cs[name])
		}
	}
	for _, name := range []string{"runtime", "pdftotext", "disk"} {
		if cs[name]["status"] != "ok" {
			t.Fatalf("%s: %v", name, cs[name])
		}
	}

	// Optional parts missing: pdftotext and the index. Warnings, status 0.
	d.configure(hybridLocal(srv))
	d.probes.FindPdftotext = func() (string, error) { return "", errors.New("absent") }
	_, cs = run(exitOK)
	if cs["pdftotext"]["status"] != "warn" || cs["index"]["status"] != "warn" {
		t.Fatalf("%v %v", cs["pdftotext"], cs["index"])
	}
	d.probes = steadyProbes()

	// Everything present: every check is ok or skip.
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	before := tree(t, d.base)
	_, cs = run(exitOK)
	for name, c := range cs {
		if c["status"] != "ok" && c["status"] != "skip" {
			t.Fatalf("%s: %v", name, c)
		}
		if c["hint"] != "" {
			t.Fatalf("%s has a hint with nothing to do: %v", name, c)
		}
	}
	// The whole machine is as it was: folder, configuration, and index.
	if after := tree(t, d.base); after != before {
		t.Fatalf("doctor changed the disk:\n%s\n---\n%s", before, after)
	}

	// Low disk: a warning below the recommended level, a failure below the
	// minimum.
	d.probes.FreeBytes = func(string) (uint64, error) { return 100 << 20, nil }
	_, cs = run(exitOK)
	if cs["disk"]["status"] != "warn" {
		t.Fatalf("%v", cs["disk"])
	}
	d.probes.FreeBytes = func(string) (uint64, error) { return 100 << 10, nil }
	doc, cs = run(exitFailure)
	if cs["disk"]["status"] != "fail" || doc["error"] != "1 check failed" {
		t.Fatalf("%v", doc)
	}
	d.probes = steadyProbes()

	// A configured model is missing: status 1, the failed check carries the
	// detail, and two failures are counted.
	d.configure(func(c *config.Config) { hybridLocal(srv)(c); c.Chat.LocalModel = "llama3.2" })
	doc, cs = run(exitFailure)
	if c := cs["chat model"]; c["status"] != "fail" || c["detail"] != "llama3.2 is not offered by the local service" || c["hint"] != "ollama pull llama3.2" {
		t.Fatalf("%v", c)
	}
	if doc["error"] != "2 checks failed" {
		t.Fatalf("%v", doc["error"])
	}

	// --folder examines another folder and saves nothing.
	d.configure(hybridLocal(srv))
	saved, _ := os.ReadFile(d.cfgPath)
	other := filepath.Join(d.base, "other")
	d.write(other, "a.md", pricingNote)
	_, cs = run(exitOK, "--folder", other)
	if !strings.HasPrefix(cs["folder"]["detail"].(string), other+", 1 supported file") || cs["index"]["status"] != "warn" {
		t.Fatalf("%v %v", cs["folder"], cs["index"])
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("the configuration file changed")
	}
	_, cs = run(exitFailure, "--folder", filepath.Join(d.base, "gone"))
	if cs["folder"]["status"] != "fail" {
		t.Fatalf("%v", cs["folder"])
	}
}

// A damaged index is a failure whose detail carries the integrity result.
func TestDoctorDamagedIndex(t *testing.T) {
	d := newDoctorDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	entries, err := os.ReadDir(d.cache)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%v %v", entries, err)
	}
	file := filepath.Join(d.cache, entries[0].Name(), "index.sqlite")
	if err := os.WriteFile(file, []byte("not a database any more, just some bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := d.run("doctor", "--json")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	c := checks(t, doc)["index"]
	if c["status"] != "fail" || !strings.Contains(c["detail"].(string), "is damaged: file is not a database") {
		t.Fatalf("%v", c)
	}
	if now, _ := os.ReadFile(file); string(now) != "not a database any more, just some bytes" {
		t.Fatal("doctor repaired or replaced the index")
	}
}

// --- interruption: 130 and 143 by signal ---

func TestDoctorInterrupted(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	defer close(srv.Release)
	srv.BlockTags = true
	d := newDoctorDesk(t)
	d.configure(localChat(srv))

	for _, c := range []struct {
		signal syscall.Signal
		status int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}} {
		for _, form := range [][]string{{"doctor"}, {"doctor", "--json"}} {
			ctx, cancel := context.WithCancel(context.Background())
			calls := srv.Count("/api/tags")
			go func() {
				// The signal arrives while the model service probe waits.
				for srv.Count("/api/tags") == calls {
					time.Sleep(5 * time.Millisecond)
				}
				cancel()
			}()
			start := time.Now()
			r := d.runWith(invocation{ctx: ctx, signal: int(c.signal)}, form...)
			cancel()
			wantStatus(t, r, c.status)
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("%v: the probe was not cancelled: %s", c.signal, elapsed)
			}
			if strings.TrimSpace(r.stderr) != "idxr: Interrupted." {
				t.Fatalf("%v %q: standard error %q", c.signal, form, r.stderr)
			}
			// The checks that finished are reported; the one that waited is not.
			if len(form) == 1 {
				if !strings.Contains(r.stdout, "ok    disk ") || strings.Contains(r.stdout, "local service") ||
					!strings.HasSuffix(r.stdout, "7 ok, 1 warn, 0 fail, 0 skip\n") {
					t.Fatalf("%v: report:\n%s", c.signal, r.stdout)
				}
				continue
			}
			doc, keys := document(t, r.stdout)
			cs := checks(t, doc)
			if strings.Join(keys, " ") != doctorKeys || doc["ok"] != false || doc["error"] != "Interrupted." || len(cs) != 8 {
				t.Fatalf("%v: %v", c.signal, doc)
			}
			if _, reported := cs["local service"]; reported {
				t.Fatalf("%v: the interrupted check is in the report", c.signal)
			}
		}
	}
}

// --- streams and safety ---

type closedPipe struct{}

func (closedPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestDoctorReportThatCannotBeWritten(t *testing.T) {
	d := newDoctorDesk(t)
	d.configure(nil)
	for _, form := range [][]string{{}, {"--json"}} {
		var stderr bytes.Buffer
		status := runCommand(d.env(invocation{}, closedPipe{}, &stderr), "doctor", form)
		if status != exitFailure || !strings.Contains(stderr.String(), "The report could not be written") {
			t.Fatalf("%q: status %d: %s", form, status, stderr.String())
		}
	}
}

// What the report quotes can come from a folder name or from the
// configuration file. Nothing a terminal acts on reaches either form.
func TestDoctorOutputIsSafeForATerminal(t *testing.T) {
	const (
		clear = "\x1b[2J"
		title = "\x1b]0;pwned\x07"
		c1    = "\u009b2J"
		bidi  = "\u202egnp.exe\u202c"
	)
	d := newDoctorDesk(t)
	evil := filepath.Join(d.base, "no"+clear+title+c1+bidi+"\ntes")
	d.write(evil, "a.md", pricingNote)
	d.configure(func(c *config.Config) { setFolder(c, evil) })
	raw := func(s string) string {
		for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\u202c", "\r", "\x7f"} {
			if strings.Contains(s, bad) {
				return bad
			}
		}
		return ""
	}

	r := d.run("doctor")
	wantStatus(t, r, exitOK)
	if bad := raw(r.stdout + r.stderr); bad != "" {
		t.Fatalf("the text form holds %q:\n%q", bad, r.stdout)
	}
	// The line break in the name did not make a line of its own.
	if n := strings.Count(r.stdout, "\n"); n != 12+1+1 { // twelve checks, the index hint, the summary
		t.Fatalf("%d lines:\n%s", n, r.stdout)
	}

	r = d.run("doctor", "--json")
	wantStatus(t, r, exitOK)
	if bad := raw(r.stdout); bad != "" {
		t.Fatalf("the document holds a raw %q:\n%q", bad, r.stdout)
	}
	// A parser reads the name back unchanged.
	doc, _ := document(t, r.stdout)
	if detail := checks(t, doc)["folder"]["detail"].(string); !strings.HasPrefix(detail, "workspace default: "+evil+", ") {
		t.Fatalf("folder detail %q", detail)
	}

	// A configuration that cannot be read as written: the error quotes the
	// file, and is still clean.
	d.write(filepath.Dir(d.cfgPath), "config.json", `{"folder": "/x", "chat": {"backend": "`+clear+`\u001b]0;x\u0007"}}`)
	r = d.run("doctor")
	wantStatus(t, r, exitFailure)
	if bad := raw(r.stdout + r.stderr); bad != "" {
		t.Fatalf("the configuration error holds %q:\n%q", bad, r.stdout)
	}
}

// The rule the commands hold to holds here: a configuration that sends data
// off the machine and was not confirmed in the setup screen is not acted on.
// For doctor that means the endpoint is not contacted, so the API key is not
// sent to an address from an edited or planted file.
func TestDoctorDoesNotContactAnUnconfirmedEndpoint(t *testing.T) {
	d := newDoctorDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-SECRET"
	d.environ[llm.KeyEnvVar] = "sk-SECRET"
	cfg := d.configure(remoteChat(srv))
	before := tree(t, d.base)

	for _, form := range [][]string{{"doctor"}, {"doctor", "--json"}} {
		r := d.run(form...)
		wantStatus(t, r, exitFailure)
		for _, want := range []string{"has not been confirmed in the setup screen", "was not contacted", "idxr --setup"} {
			if !strings.Contains(r.stdout, want) {
				t.Fatalf("%q: the report lacks %q:\n%s", form, want, r.stdout)
			}
		}
		if strings.Contains(r.stdout+r.stderr, "SECRET") {
			t.Fatalf("%q printed the key", form)
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint", n)
	}
	if after := tree(t, d.base); after != before {
		t.Fatal("doctor wrote something")
	}

	// Confirmed in the setup screen: the endpoint is asked for its model
	// list, once, and for nothing else.
	s, err := idxsession.Open(idxsession.Options{ConfigPath: d.cfgPath, CacheBase: d.cache, Config: &cfg, Confirmed: true, OCR: extract.NoOCR()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Indexer(nil).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Close()
	r := d.run("doctor", "--json")
	wantStatus(t, r, exitOK)
	reqs := srv.Requests()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].Path != "/v1/models" || reqs[0].Body != "" {
		t.Fatalf("requests: %+v", reqs)
	}
	if strings.Contains(r.stdout+r.stderr, "SECRET") {
		t.Fatal("the report holds the key")
	}
}
