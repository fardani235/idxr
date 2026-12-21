package doctor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/session"
)

// These tests run the checks against a temporary folder, configuration, and
// cache. The probes that look at the machine are fakes unless a test is
// about one of them; the model services are the fake service of llmtest.

const (
	pricingNote = "# Pricing\n\nWe decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n"
	gardenNote  = "# Garden\n\nTomatoes need six hours of sun and regular watering through the summer.\n"
	// secretText is in a note and must never be in a request.
	secretText = "twenty dollars"
)

// bench is an isolated machine for one test.
type bench struct {
	t       *testing.T
	base    string
	notes   string
	cfgPath string
	cache   string
	environ map[string]string
	secrets *llm.MemorySecrets
	probes  Probes
	folder  string // the --folder override
}

func newBench(t *testing.T) *bench {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{
		t:       t,
		base:    base,
		notes:   filepath.Join(base, "home", "notes"),
		cfgPath: filepath.Join(base, "config", "idxr", "config.json"),
		cache:   filepath.Join(base, "cache", "idxr"),
		environ: map[string]string{},
		secrets: &llm.MemorySecrets{},
		probes: Probes{
			FindPdftotext:    func() (string, error) { return "/usr/bin/pdftotext", nil },
			PdftotextVersion: func(context.Context, string) (string, error) { return "24.02.0", nil },
			FindTesseract:    func() (string, error) { return "/usr/bin/tesseract", nil },
			FindPdftoppm:     func() (string, error) { return "/usr/bin/pdftoppm", nil },
			TesseractVersion: func(context.Context, string) (string, error) { return "5.3.0", nil },
			PdftoppmVersion:  func(context.Context, string) (string, error) { return "24.02.0", nil },
			FreeBytes:        func(string) (uint64, error) { return 8 << 30, nil },
		},
	}
	b.write(b.notes, "pricing.md", pricingNote)
	b.write(b.notes, "garden.md", gardenNote)
	return b
}

func (b *bench) write(dir, name, content string) {
	b.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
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
func (b *bench) configure(fn func(*config.Config)) config.Config {
	b.t.Helper()
	cfg := config.Default()
	setFolder(&cfg, b.notes)
	if fn != nil {
		fn(&cfg)
	}
	if err := config.Save(b.cfgPath, cfg); err != nil {
		b.t.Fatal(err)
	}
	return cfg
}

// build indexes the folder with cfg, as a person who confirmed the choices
// in the setup screen and let the first run finish.
func (b *bench) build(cfg config.Config) {
	b.t.Helper()
	s, err := session.Open(session.Options{
		ConfigPath: b.cfgPath, CacheBase: b.cache, Config: &cfg, Confirmed: true, OCR: extract.NoOCR(),
		Getenv:     func(k string) string { return b.environ[k] },
		SecretsFor: func(string) llm.SecretStore { return b.secrets },
	})
	if err != nil {
		b.t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Indexer(nil).Run(context.Background()); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) indexFile() string {
	b.t.Helper()
	root, err := index.ResolveRoot(b.notes)
	if err != nil {
		b.t.Fatal(err)
	}
	_, file := index.Location(b.cache, root)
	return file
}

func (b *bench) options() Options {
	return Options{
		Version:    "1.2.3",
		ConfigPath: b.cfgPath,
		CacheBase:  b.cache,
		StateDir:   filepath.Join(b.base, "state", "idxr"),
		Folder:     b.folder,
		Getenv:     func(k string) string { return b.environ[k] },
		SecretsFor: func(string) llm.SecretStore { return b.secrets },
		Probes:     b.probes,
	}
}

func (b *bench) run() Report { return Run(context.Background(), b.options()) }

// tree lists every path under dir with its mode, size, time, and content
// hash, so any write at all shows.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		line := fmt.Sprintf("%s %v %v", rel, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			line += fmt.Sprintf(" %d %x", len(data), sha256.Sum256(data))
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func get(t *testing.T, r Report, name string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("the report has no %s check: %+v", name, r.Checks)
	return Check{}
}

// want checks one check's status and that its detail and hint hold the
// given words.
func want(t *testing.T, r Report, name string, status Status, detail, hint string) Check {
	t.Helper()
	c := get(t, r, name)
	if c.Status != status || !strings.Contains(c.Detail, detail) || !strings.Contains(c.Hint, hint) || (hint == "" && c.Hint != "") {
		t.Fatalf("%s: got %s %q hint %q; want %s with %q and hint %q", name, c.Status, c.Detail, c.Hint, status, detail, hint)
	}
	return c
}

func names(r Report) []string {
	var out []string
	for _, c := range r.Checks {
		out = append(out, c.Name)
	}
	return out
}

var allChecks = []string{CheckRuntime, CheckConfiguration, CheckWorkspaces, CheckFolder, CheckPdftotext, CheckOCR, CheckIndex,
	CheckDisk, CheckLocalService, CheckChatModel, CheckEmbedding, CheckEgress}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not hold here")
	}
}

func localChat(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Local.URL = srv.URL
	}
}

func hybrid(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	}
}

func remoteChat(srv *llmtest.Server) func(*config.Config) {
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = srv.URL + "/v1"
	}
}

// --- 1.1 the report ---

func TestReportOKIsFalseOnlyWhenACheckFails(t *testing.T) {
	cases := []struct {
		statuses []Status
		ok       bool
	}{
		{nil, true},
		{[]Status{OK, OK}, true},
		{[]Status{OK, Warn, Skip}, true},
		{[]Status{Warn, Warn}, true},
		{[]Status{Skip}, true},
		{[]Status{OK, Fail}, false},
		{[]Status{Fail, Warn, Skip, OK}, false},
	}
	for _, c := range cases {
		var r Report
		for i, s := range c.statuses {
			r.Checks = append(r.Checks, Check{Name: fmt.Sprint(i), Status: s})
		}
		if r.OK() != c.ok {
			t.Errorf("%v: OK() = %v", c.statuses, r.OK())
		}
		if (r.Failure() == "") != c.ok {
			t.Errorf("%v: failure %q", c.statuses, r.Failure())
		}
	}
	r := Report{Checks: []Check{{Status: Fail}, {Status: Fail}, {Status: OK}, {Status: Warn}, {Status: Skip}}}
	if r.Failure() != "2 checks failed" || r.Summary() != "1 ok, 1 warn, 2 fail, 1 skip" {
		t.Fatalf("%q %q", r.Failure(), r.Summary())
	}
	if r := (Report{Checks: []Check{{Status: Fail}}}); r.Failure() != "1 check failed" {
		t.Fatalf("%q", r.Failure())
	}
}

// Every probe is a fake: the report is built with no model service, no
// keyring, and no real disk, in the order of the design.
func TestRunBuildsTheReportFromFakes(t *testing.T) {
	b := newBench(t)
	b.configure(func(c *config.Config) {
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen-test"
		c.Search.Mode = config.SearchHybrid
	})
	var asked []string
	b.probes.LocalModels = func(_ context.Context, url string) ([]llm.ModelInfo, error) {
		asked = append(asked, url)
		return []llm.ModelInfo{{Name: "qwen-test:latest", Chat: true}, {Name: "nomic-embed-text:latest", Embedding: true}}, nil
	}
	b.probes.RemoteModels = func(context.Context, *llm.Remote) ([]string, error) {
		t.Error("the remote endpoint was asked by a local configuration")
		return nil, nil
	}
	var sized []string
	b.probes.ChatContext = func(_ context.Context, cfg config.Config, remote *llm.Remote) (int, llm.ContextSource) {
		if remote != nil {
			t.Error("the window of a local model was resolved with a remote endpoint")
		}
		sized = append(sized, cfg.Chat.LocalModel)
		return 40960, llm.ContextFromLocal
	}
	r := b.run()
	if strings.Join(sized, ",") != "qwen-test" {
		t.Fatalf("the context window was resolved for %v", sized)
	}
	want(t, r, CheckChatModel, OK, "qwen-test (local); context window 40,960 tokens, reported by the local service", "")
	if got := names(r); strings.Join(got, ",") != strings.Join(allChecks, ",") {
		t.Fatalf("checks %v", got)
	}
	if !r.OK() || r.Interrupted {
		t.Fatalf("%+v", r)
	}
	want(t, r, CheckRuntime, OK, "idxr 1.2.3, "+runtime.Version()+", "+runtime.GOOS+"/"+runtime.GOARCH, "")
	want(t, r, CheckConfiguration, OK, b.cfgPath, "")
	want(t, r, CheckFolder, OK, b.notes+", 2 supported files", "")
	want(t, r, CheckPdftotext, OK, "/usr/bin/pdftotext, version 24.02.0", "")
	want(t, r, CheckIndex, Warn, "not been indexed", "idxr index")
	want(t, r, CheckDisk, OK, "8.0 GiB free", "")
	want(t, r, CheckLocalService, OK, llm.DefaultLocalURL+", 2 models", "")
	want(t, r, CheckChatModel, OK, "qwen-test (local)", "")
	want(t, r, CheckEmbedding, OK, "nomic-embed-text (local)", "")
	// The model list is asked for once, whatever number of checks use it.
	if len(asked) != 1 || asked[0] != llm.DefaultLocalURL {
		t.Fatalf("model list requests: %v", asked)
	}
}

// --- 1.2 the text report ---

func TestWriteText(t *testing.T) {
	r := Report{Checks: []Check{
		{CheckRuntime, OK, "idxr 1.2.0, go1.26.11, linux/amd64", ""},
		{CheckPdftotext, Warn, "not installed", "install poppler"},
		{CheckChatModel, Fail, "llama3.2 is not offered by the local service", "ollama pull llama3.2"},
		{CheckEmbedding, Skip, "keyword search is configured", ""},
	}}
	var out bytes.Buffer
	if err := r.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	const text = `ok    runtime          idxr 1.2.0, go1.26.11, linux/amd64
warn  pdftotext        not installed
      hint             install poppler
fail  chat model       llama3.2 is not offered by the local service
      hint             ollama pull llama3.2
skip  embedding model  keyword search is configured
1 ok, 1 warn, 1 fail, 1 skip
`
	if out.String() != text {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), text)
	}

	// An empty report is the summary alone.
	out.Reset()
	Report{}.WriteText(&out)
	if out.String() != "0 ok, 0 warn, 0 fail, 0 skip\n" {
		t.Fatalf("%q", out.String())
	}

	// A write that fails is reported.
	if err := r.WriteText(failingWriter{}); err == nil {
		t.Fatal("a failed write went unreported")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

// What a check quotes can come from a file name, the configuration, or a
// backend. Nothing a terminal acts on reaches the text, and a line break
// cannot forge a line of the report.
func TestTextIsSafeForATerminal(t *testing.T) {
	const hostile = "\x1b[2J\x1b]0;pwned\x07\u009b2J\u202egnp\u202c\r\nok    index  forged\n"
	r := Report{Checks: []Check{
		{"na" + hostile + "me", Status("o" + hostile + "k"), "detail " + hostile, "hint " + hostile},
	}}
	var out bytes.Buffer
	r.WriteText(&out)
	for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\u202c", "\r"} {
		if strings.Contains(out.String(), bad) {
			t.Errorf("the text holds %q:\n%q", bad, out.String())
		}
	}
	if n := strings.Count(out.String(), "\n"); n != 3 {
		t.Fatalf("a check and its hint take %d lines:\n%s", n, out.String())
	}

	// The same through a real run: a folder whose name carries sequences.
	b := newBench(t)
	evil := filepath.Join(b.base, "no\x1b[2Jtes\nfail  folder  forged")
	b.write(evil, "a.md", pricingNote)
	b.folder = evil
	b.configure(nil)
	out.Reset()
	report := b.run()
	want(t, report, CheckFolder, OK, "1 supported file", "")
	report.WriteText(&out)
	if strings.Contains(out.String(), "\x1b") || strings.Count(out.String(), "\n") != len(report.Checks)+2 {
		t.Fatalf("the folder name broke the report:\n%q", out.String())
	}
}

// --- 2.1 runtime, configuration, folder, pdftotext ---

func TestNoConfiguration(t *testing.T) {
	b := newBench(t)
	b.probes.LocalModels = func(context.Context, string) ([]llm.ModelInfo, error) {
		t.Error("the local service was asked with no configuration")
		return nil, nil
	}
	before := tree(t, b.base)
	r := b.run()
	if r.OK() {
		t.Fatal("a machine with no configuration is reported as fine")
	}
	want(t, r, CheckConfiguration, Fail, "there is none at "+b.cfgPath, "idxr --setup")
	for _, name := range []string{CheckFolder, CheckIndex, CheckLocalService, CheckChatModel, CheckEmbedding} {
		want(t, r, name, Skip, "no configuration", "")
	}
	// The checks that need no configuration still run.
	want(t, r, CheckRuntime, OK, "idxr 1.2.3", "")
	want(t, r, CheckPdftotext, OK, "24.02.0", "")
	want(t, r, CheckDisk, OK, "free", "")
	if r.Count(Fail) != 1 || len(r.Checks) != len(allChecks) {
		t.Fatalf("%+v", r.Checks)
	}
	// Not even the configuration or cache directory was created.
	if after := tree(t, b.base); after != before {
		t.Fatalf("doctor wrote something:\n%s\n---\n%s", before, after)
	}

	// A folder named for this run needs no configuration either.
	b.folder = b.notes
	r = b.run()
	want(t, r, CheckFolder, OK, b.notes+", 2 supported files", "")
	want(t, r, CheckIndex, Warn, "not been indexed", "idxr index")
	want(t, r, CheckChatModel, Skip, "no configuration", "")
}

func TestInvalidConfiguration(t *testing.T) {
	b := newBench(t)
	cases := map[string]string{
		"not json":      `{"folder": `,
		"unknown value": `{"folder": "/x", "chat": {"backend": "telepathy"}}`,
		// A file that points the local backend off the machine.
		"remote local": `{"folder": "/x", "local": {"url": "http://example.com:11434"}}`,
		// A file that reaches for another program's secret.
		"foreign secret": `{"folder": "/x", "credential": {"env": "AWS_SECRET_ACCESS_KEY"}}`,
	}
	for name, content := range cases {
		b.write(filepath.Dir(b.cfgPath), "config.json", content)
		r := b.run()
		c := want(t, r, CheckConfiguration, Fail, b.cfgPath, "idxr --setup")
		if r.OK() {
			t.Errorf("%s: reported as fine: %s", name, c.Detail)
		}
		want(t, r, CheckFolder, Skip, "no configuration", "")
		want(t, r, CheckChatModel, Skip, "no configuration", "")
	}
	// A file that cannot be read.
	skipAsRoot(t)
	os.Chmod(b.cfgPath, 0)
	want(t, b.run(), CheckConfiguration, Fail, b.cfgPath, "idxr --setup")
}

// The cause is in the detail however long the path is, and the path is
// there once.
func TestInvalidConfigurationUnderALongPath(t *testing.T) {
	b := newBench(t)
	b.cfgPath = filepath.Join(b.base, strings.Repeat("deep-directory-name/", 12), "config.json")
	b.write(filepath.Dir(b.cfgPath), "config.json", `{"chat": {"backend": "telepathy"}}`)
	c := want(t, b.run(), CheckConfiguration, Fail, `chat.backend "telepathy" is not one of none, local, remote`, "idxr --setup")
	if strings.Count(c.Detail, b.cfgPath) != 1 {
		t.Fatalf("detail %q", c.Detail)
	}
	b.write(filepath.Dir(b.cfgPath), "config.json", `{"folder": `)
	want(t, b.run(), CheckConfiguration, Fail, b.cfgPath+" is not valid JSON", "idxr --setup")
}

func TestFolderCheck(t *testing.T) {
	b := newBench(t)
	b.configure(nil)

	// Missing.
	b.folder = filepath.Join(b.base, "gone")
	r := b.run()
	want(t, r, CheckFolder, Fail, "folder does not exist: "+b.folder, "")
	want(t, r, CheckIndex, Skip, "the folder cannot be used", "")
	if r.OK() {
		t.Fatal("a missing folder is not a failure")
	}

	// The configured folder is missing: the hint names the workspace list.
	b.folder = ""
	b.configure(func(c *config.Config) { setFolder(c, filepath.Join(b.base, "gone")) })
	want(t, b.run(), CheckFolder, Fail, "workspace default: folder does not exist", "idxr workspace list")
	b.configure(nil)

	// Not a directory.
	b.folder = filepath.Join(b.notes, "pricing.md")
	want(t, b.run(), CheckFolder, Fail, "not a folder", "")

	// A folder that holds idxr's own cache or configuration.
	b.folder = b.base
	want(t, b.run(), CheckFolder, Fail, "contains idxr's own directory", "")
	b.folder = filepath.Dir(b.cfgPath)
	want(t, b.run(), CheckFolder, Fail, "contains idxr's own directory", "")
	// And one that holds the state directory, where the terminal writes a
	// copied citation and an exported answer.
	if err := os.MkdirAll(filepath.Join(b.base, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.folder = filepath.Join(b.base, "state")
	want(t, b.run(), CheckFolder, Fail, "contains idxr's own directory", "")

	// No supported file: a warning, and the status is still fine.
	empty := filepath.Join(b.base, "empty")
	b.write(empty, "data.csv", "a,b\n")
	b.write(filepath.Join(empty, ".hidden"), "note.md", pricingNote)
	b.folder = empty
	r = b.run()
	want(t, r, CheckFolder, Warn, empty+", no Markdown, PDF, text, HTML, DOCX, or EPUB files", "")
	if !r.OK() {
		t.Fatal("an empty folder is a failure")
	}

	// A folder reached through a link is reported by its real path.
	link := filepath.Join(b.base, "link")
	if err := os.Symlink(b.notes, link); err == nil {
		b.folder = link
		want(t, b.run(), CheckFolder, OK, b.notes+", 2 supported files", "")
	}

	// Unreadable.
	skipAsRoot(t)
	locked := filepath.Join(b.base, "locked")
	b.write(locked, "a.md", pricingNote)
	os.Chmod(locked, 0)
	defer os.Chmod(locked, 0o755)
	b.folder = locked
	r = b.run()
	want(t, r, CheckFolder, Fail, locked+" cannot be read", "")
	want(t, r, CheckIndex, Skip, "the folder cannot be used", "")
}

func TestPdftotextCheck(t *testing.T) {
	b := newBench(t)
	b.configure(nil)

	b.probes.FindPdftotext = func() (string, error) { return "", errors.New("not found") }
	b.probes.PdftotextVersion = func(context.Context, string) (string, error) {
		t.Error("a missing program was run")
		return "", nil
	}
	r := b.run()
	c := want(t, r, CheckPdftotext, Warn, "not installed; PDF files will be reported as unreadable", "poppler")
	if !strings.Contains(c.Detail, "Markdown files are still indexed") {
		t.Fatalf("the detail does not say Markdown still works: %q", c.Detail)
	}
	if !r.OK() {
		t.Fatal("a missing pdftotext is a failure")
	}

	// Installed, but it reports no version.
	b.probes.FindPdftotext = func() (string, error) { return "/opt/bin/pdftotext", nil }
	b.probes.PdftotextVersion = func(_ context.Context, program string) (string, error) {
		if program != "/opt/bin/pdftotext" {
			t.Errorf("ran %q", program)
		}
		return "", nil
	}
	want(t, b.run(), CheckPdftotext, Warn, "/opt/bin/pdftotext did not report a version", "poppler")
	b.probes.PdftotextVersion = func(context.Context, string) (string, error) { return "", errors.New("it could not be run") }
	want(t, b.run(), CheckPdftotext, Warn, "did not report a version: it could not be run", "poppler")

	// The program the commands were given is the one examined.
	b.probes.FindPdftotext = func() (string, error) {
		t.Error("PATH was searched although the program was given")
		return "", nil
	}
	b.probes.PdftotextVersion = func(_ context.Context, program string) (string, error) { return "4.05", nil }
	opts := b.options()
	opts.PDF.Program = "/custom/pdftotext"
	want(t, Run(context.Background(), opts), CheckPdftotext, OK, "/custom/pdftotext, version 4.05", "")
}

func TestParsePdftotextVersion(t *testing.T) {
	cases := map[string]string{
		"pdftotext version 24.02.0\nCopyright 2005-2024 The Poppler Developers - http://poppler.freedesktop.org\nCopyright 1996-2011, 2022 Glyph & Cog, LLC\n": "24.02.0",
		"pdftotext version 4.05 [www.xpdfreader.com]\n":                  "",
		"pdftotext version 0.86.1\r\n":                                   "0.86.1",
		"warning: something\npdftotext version 23.08.0\n":                "23.08.0",
		"pdftotext version 22.12.0-1+b1\n":                               "22.12.0-1+b1",
		"":                                                               "",
		"Usage: pdftotext [options]\n":                                   "",
		"pdftotext version \x1b[2J1.0\n":                                 "",
		"pdftotext version 1.0; rm -rf ~\n":                              "",
		"pdftotext version $(id)\n":                                      "",
		"xpdftotext version 1.0\n":                                       "",
		"pdftotext version " + strings.Repeat("1", 40) + "\n":            "",
		"pdftotext version 1.0\npdftotext version 2.0\n":                 "1.0",
		"version 3.0\n":                                                  "",
		"pdftotext version 21.01.0 extra words that are not a version\n": "",
	}
	for output, version := range cases {
		if got := parsePdftotextVersion(output); got != version {
			t.Errorf("%q: got %q, want %q", output, got, version)
		}
	}
}

// The real probe, against scripts that behave as pdftotext releases do.
func TestPdftotextVersionProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake program is a shell script")
	}
	dir := t.TempDir()
	script := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ctx := context.Background()
	// The version is printed on standard error, and some releases then exit
	// with a failure status.
	for name, body := range map[string]string{
		"stderr":   "echo 'pdftotext version 24.02.0' >&2\necho 'Copyright' >&2\n",
		"status99": "echo 'pdftotext version 24.02.0' >&2\nexit 99\n",
		"stdout":   "echo 'pdftotext version 24.02.0'\n",
		// The arguments are fixed: -v and nothing else.
		"args": "[ \"$#\" = 1 ] && [ \"$1\" = -v ] && echo 'pdftotext version 24.02.0'\n",
		// The environment is not passed on.
		"env": "[ -z \"$IDXR_API_KEY\" ] && [ -z \"$HOME\" ] && echo 'pdftotext version 24.02.0'\n",
	} {
		t.Setenv("IDXR_API_KEY", "sk-secret")
		if v, err := pdftotextVersion(ctx, script(name, body)); err != nil || v != "24.02.0" {
			t.Errorf("%s: %q %v", name, v, err)
		}
	}
	if v, err := pdftotextVersion(ctx, script("silent", "exit 1\n")); err != nil || v != "" {
		t.Errorf("no version: %q %v", v, err)
	}
	// Unbounded output is cut off, not collected.
	if v, err := pdftotextVersion(ctx, script("flood", "yes x | head -c 20000000\necho 'pdftotext version 1.0'\n")); err != nil || v != "" {
		t.Errorf("flood: %q %v", v, err)
	}
	if _, err := pdftotextVersion(ctx, filepath.Join(dir, "absent")); err == nil {
		t.Error("a program that does not exist reported no error")
	}
	// A version that was printed counts, also when the program then hangs,
	// and what the program started does not outlive the probe.
	marker := filepath.Join(dir, "child-survived")
	wrapper := script("wrapper", "echo 'pdftotext version 24.02.0' >&2\n(sleep 2; touch '"+marker+"') &\nsleep 30\n")
	brief, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	v, err := pdftotextVersion(brief, wrapper)
	stop()
	if err != nil || v != "24.02.0" {
		t.Errorf("version then hang: %q %v", v, err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Error("a child of the program outlived the probe")
	}
	// A program that hangs is given up on.
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := pdftotextVersion(short, script("hang", "sleep 30\n")); err == nil || time.Since(start) > 10*time.Second {
		t.Errorf("hang: %v after %s", err, time.Since(start))
	}
}

// --- 2.2 index ---

func TestIndexCheck(t *testing.T) {
	b := newBench(t)
	cfg := b.configure(nil)

	// Never indexed: a warning, and nothing is created.
	before := tree(t, b.base)
	r := b.run()
	want(t, r, CheckIndex, Warn, "not been indexed yet", "idxr index")
	if !r.OK() {
		t.Fatal("an absent index is a failure")
	}
	if after := tree(t, b.base); after != before {
		t.Fatalf("doctor wrote something:\n%s\n---\n%s", before, after)
	}

	// Indexed: ok, with the counts, and nothing on disk changes at all.
	b.build(cfg)
	file := b.indexFile()
	before = tree(t, b.base)
	r = b.run()
	want(t, r, CheckIndex, OK, file+", 2 files, 2 passages", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	if after := tree(t, b.base); after != before {
		t.Fatalf("doctor changed the disk:\n%s\n---\n%s", before, after)
	}

	// An index file that was created and never filled.
	os.Rename(file, file+".keep")
	os.WriteFile(file, nil, 0o600)
	want(t, b.run(), CheckIndex, Warn, "created but never filled", "idxr index")
	os.Remove(file)
	os.Rename(file+".keep", file)

	// Something else where the index file should be.
	os.Rename(file, file+".keep")
	os.Mkdir(file, 0o700)
	r = b.run()
	want(t, r, CheckIndex, Fail, "not a regular file", "")
	os.Remove(file)
	os.Rename(file+".keep", file)
}

func TestIndexOfAnotherSchemaVersion(t *testing.T) {
	b := newBench(t)
	b.build(b.configure(nil))
	file := b.indexFile()
	s, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(index.MetaSchemaVersion, "999"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// A newer build wrote it: no run of this build can use it, and none
	// deletes it, so it is a failure with the two ways out.
	before := tree(t, b.base)
	r := b.run()
	c := want(t, r, CheckIndex, Fail, "was written by a newer build of idxr (schema 999, this build uses 6); this build refuses it and leaves it as it is", "use the newer idxr")
	if r.OK() || !strings.Contains(c.Hint, "remove the index file and run idxr index") {
		t.Fatalf("a newer index: %+v", c)
	}
	// Doctor reports it; it does not rebuild it.
	if after := tree(t, b.base); after != before {
		t.Fatalf("the index was changed:\n%s\n---\n%s", before, after)
	}
}

func TestDamagedIndex(t *testing.T) {
	b := newBench(t)
	// Enough notes that the index has pages to damage.
	for i := 0; i < 40; i++ {
		b.write(b.notes, fmt.Sprintf("note%02d.md", i), fmt.Sprintf("# Note %d\n\n%s\n", i, strings.Repeat(pricingNote, 8)))
	}
	b.build(b.configure(nil))
	file := b.indexFile()
	sound, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	damage := map[string]func([]byte) []byte{
		"not a database": func([]byte) []byte { return []byte("this is not a database, it is someone's file") },
		"overwritten pages": func(d []byte) []byte {
			d = append([]byte(nil), d...)
			for i := 4096; i < len(d); i++ {
				d[i] = 0xff
			}
			return d
		},
		"cut short": func(d []byte) []byte { return append([]byte(nil), d[:len(d)/2]...) },
	}
	for name, change := range damage {
		if err := os.WriteFile(file, change(sound), 0o600); err != nil {
			t.Fatal(err)
		}
		before := tree(t, b.base)
		r := b.run()
		c := get(t, r, CheckIndex)
		if c.Status != Fail || r.OK() {
			t.Fatalf("%s: %s %q", name, c.Status, c.Detail)
		}
		// The detail carries what the integrity check or the open said.
		if !strings.Contains(c.Detail, file) || !(strings.Contains(c.Detail, "is damaged: ") || strings.Contains(c.Detail, "failed the integrity check: ")) {
			t.Fatalf("%s: detail %q", name, c.Detail)
		}
		if !strings.Contains(c.Hint, "idxr index") {
			t.Fatalf("%s: hint %q", name, c.Hint)
		}
		if after := tree(t, b.base); after != before {
			t.Fatalf("%s: doctor changed the disk", name)
		}
	}
}

func TestPendingWriteAheadLog(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10))
	defer srv.Close()
	b := newBench(t)
	b.build(b.configure(remoteChat(srv)))
	file := b.indexFile()
	want(t, b.run(), CheckChatModel, OK, "gpt-test", "")
	asked := len(srv.Requests())

	// A writer that has the index open and has written to it.
	w, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SetMeta("probe", "1"); err != nil {
		t.Fatal(err)
	}
	pending := func(when string) {
		t.Helper()
		before := tree(t, b.base)
		r := b.run()
		want(t, r, CheckIndex, Warn, "has a write-ahead log pending", "idxr index")
		// What the index records is unknown, not absent: the endpoint is
		// not contacted, and the check says why.
		want(t, r, CheckChatModel, Fail, "is recorded in the index, which could not be read; the endpoint was not contacted", "idxr index")
		if len(srv.Requests()) != asked {
			t.Fatalf("%s: the endpoint was contacted", when)
		}
		// Nothing is touched: not the index, not its log, and not the
		// companion file, which SQLite's own read-only mode would write.
		if after := tree(t, b.base); after != before {
			t.Fatalf("%s: doctor touched the index files:\n%s\n---\n%s", when, before, after)
		}
	}
	pending("a live writer")

	// A run that was killed: the log and its companion file stay behind.
	saved := map[string][]byte{}
	for _, suffix := range []string{"-wal", "-shm"} {
		data, err := os.ReadFile(file + suffix)
		if err != nil || len(data) == 0 {
			t.Fatalf("%s: %v", suffix, err)
		}
		saved[suffix] = data
	}
	w.Close()
	for suffix, data := range saved {
		if err := os.WriteFile(file+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pending("a crashed run")

	// The log alone.
	os.Remove(file + "-shm")
	pending("a log without its companion file")
	if r := b.run(); r.Count(Fail) != 1 {
		t.Fatalf("%+v", r.Checks)
	}
}

func TestIntegrityCheckTimeout(t *testing.T) {
	b := newBench(t)
	b.build(b.configure(nil))
	integrityTimeout = time.Nanosecond
	defer func() { integrityTimeout = IntegrityTimeout }()
	r := b.run()
	want(t, r, CheckIndex, Warn, "integrity check did not finish", "")
	if r.Interrupted {
		t.Fatal("a probe's own timeout was reported as an interruption")
	}
}

// --- 2.3 disk ---

func TestDiskCheck(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	cases := []struct {
		free   uint64
		status Status
		detail string
	}{
		{0, Fail, "0 bytes free"},
		{MinFreeBytes - 1, Fail, "1024.0 KiB free"},
		{MinFreeBytes, Warn, "1.0 MiB free"},
		{RecommendedFreeBytes - 1, Warn, "256.0 MiB free"},
		{RecommendedFreeBytes, OK, "256.0 MiB free"},
		{8<<30 + 200<<20, OK, "8.2 GiB free"},
	}
	for _, c := range cases {
		var asked string
		b.probes.FreeBytes = func(dir string) (uint64, error) { asked = dir; return c.free, nil }
		r := b.run()
		got := get(t, r, CheckDisk)
		if got.Status != c.status || !strings.Contains(got.Detail, c.detail) {
			t.Errorf("%d bytes: %s %q", c.free, got.Status, got.Detail)
		}
		if (c.status == OK) != (got.Hint == "") {
			t.Errorf("%d bytes: hint %q", c.free, got.Hint)
		}
		if r.OK() != (c.status != Fail) {
			t.Errorf("%d bytes: OK() = %v", c.free, r.OK())
		}
		// The cache directory does not exist yet: the nearest directory
		// above it that does is the one asked about.
		if asked != b.base {
			t.Errorf("asked about %q, want %q", asked, b.base)
		}
	}
	if MinFreeBytes != 1<<20 || RecommendedFreeBytes != 256<<20 {
		t.Fatal("the thresholds are 1 MiB and 256 MiB")
	}

	// Once the cache exists it is the directory asked about.
	os.MkdirAll(b.cache, 0o700)
	var asked string
	b.probes.FreeBytes = func(dir string) (uint64, error) { asked = dir; return 1 << 40, nil }
	want(t, b.run(), CheckDisk, OK, "1024.0 GiB free", "")
	if asked != b.cache {
		t.Fatalf("asked about %q", asked)
	}

	// A platform that cannot be asked, and a filesystem that does not say.
	b.probes.FreeBytes = func(string) (uint64, error) { return 0, errors.ErrUnsupported }
	r := b.run()
	want(t, r, CheckDisk, Skip, "cannot be read on this platform", "")
	if !r.OK() {
		t.Fatal("a skipped disk check is a failure")
	}
	b.probes.FreeBytes = func(string) (uint64, error) { return 0, errors.New("permission denied") }
	want(t, b.run(), CheckDisk, Skip, "cannot be read: permission denied", "")
}

func TestFreeBytesProbe(t *testing.T) {
	free, err := freeBytes(t.TempDir())
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no disk probe on this platform")
	}
	if err != nil || free == 0 {
		t.Fatalf("free %d: %v", free, err)
	}
	if _, err := freeBytes(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("a missing directory reported free space")
	}
}

func TestExistingAncestor(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "file")
	os.WriteFile(file, nil, 0o600)
	for path, want := range map[string]string{
		base:                                base,
		filepath.Join(base, "a", "b"):       base,
		filepath.Join(file, "below"):        base, // a file is not a directory to ask about
		filepath.Join(base, "a", "..", "c"): base,
	} {
		if got, ok := existingAncestor(path); !ok || got != want {
			t.Errorf("%s: %q %v", path, got, ok)
		}
	}
}

// --- 3.1 the local service ---

func TestLocalServiceCheck(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	b := newBench(t)

	// Everything present.
	b.configure(hybrid(srv))
	r := b.run()
	want(t, r, CheckLocalService, OK, srv.URL+", 2 models", "")
	want(t, r, CheckChatModel, OK, "qwen-test (local)", "")
	want(t, r, CheckEmbedding, OK, "nomic-embed-text (local)", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	// Two requests: one for the model list, which carries nothing, and one
	// for the description of the chat model, which carries its name and
	// nothing else. Neither carries a key.
	reqs := srv.Requests()
	if len(reqs) != 2 || reqs[0].Method != "GET" || reqs[0].Path != "/api/tags" || reqs[0].Body != "" || reqs[0].Auth != "" ||
		reqs[1].Method != "POST" || reqs[1].Path != "/api/show" || reqs[1].Body != `{"model":"qwen-test"}` || reqs[1].Auth != "" {
		t.Fatalf("requests: %+v", reqs)
	}

	// The chat model is missing: a failure, with the command that fixes it.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Chat.LocalModel = "llama3.2" })
	r = b.run()
	want(t, r, CheckLocalService, Fail, "llama3.2 is not among them", "ollama pull llama3.2")
	want(t, r, CheckChatModel, Fail, "llama3.2 is not offered by the local service", "ollama pull llama3.2")
	want(t, r, CheckEmbedding, OK, "nomic-embed-text", "")
	if r.OK() {
		t.Fatal("a missing chat model is not a failure")
	}

	// The embedding model is missing: the service check warns.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "mxbai-embed-large" })
	r = b.run()
	want(t, r, CheckLocalService, Warn, "mxbai-embed-large is not among them", "ollama pull mxbai-embed-large")
	want(t, r, CheckChatModel, OK, "qwen-test", "")

	// Both are missing.
	b.configure(func(c *config.Config) {
		hybrid(srv)(c)
		c.Chat.LocalModel, c.Search.EmbeddingModel = "llama3.2", "mxbai-embed-large"
	})
	want(t, b.run(), CheckLocalService, Fail, "llama3.2 and mxbai-embed-large are not among them",
		"ollama pull llama3.2 && ollama pull mxbai-embed-large")

	// A name is the service's own name. Another tag, a prefix, or another
	// case is another model; only the tag "latest" may be left out.
	for _, name := range []string{"qwen-test:3b", "qwen", "qwen-test-large", "Qwen-Test"} {
		b.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.LocalModel = name })
		want(t, b.run(), CheckChatModel, Fail, name+" is not offered by the local service", "ollama pull "+name)
	}
	b.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.LocalModel = "qwen-test:latest" })
	want(t, b.run(), CheckChatModel, OK, "qwen-test:latest (local)", "")

	// A model of the other kind does not count.
	b.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.LocalModel = "nomic-embed-text" })
	want(t, b.run(), CheckChatModel, Fail, "not as a chat model", "idxr --setup")
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "qwen-test" })
	want(t, b.run(), CheckEmbedding, Fail, "not as an embedding model", "idxr --setup")

	// A configuration that does not use the service does not ask it.
	n := len(srv.Requests())
	b.configure(nil)
	r = b.run()
	want(t, r, CheckLocalService, Skip, "does not use it", "")
	want(t, r, CheckChatModel, OK, "none is configured", "")
	want(t, r, CheckEmbedding, Skip, "keyword search", "")
	if len(srv.Requests()) != n || !r.OK() {
		t.Fatalf("requests %d, ok %v", len(srv.Requests())-n, r.OK())
	}
}

func TestLocalServiceUnreachable(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	address := srv.URL
	srv.Close() // nothing listens there now
	b := newBench(t)

	// Chat is local: answers cannot be written.
	b.configure(hybrid(srv))
	r := b.run()
	want(t, r, CheckLocalService, Fail, address+" is not reachable", "ollama serve")
	want(t, r, CheckChatModel, Fail, "the local service does not answer", "ollama serve")
	want(t, r, CheckEmbedding, Warn, "cannot be checked", "ollama serve")
	if r.OK() {
		t.Fatal("an unreachable chat service is not a failure")
	}

	// Only embeddings are local: keyword search still works.
	b.configure(func(c *config.Config) {
		c.Local.URL = address
		c.Search.Mode = config.SearchHybrid
	})
	r = b.run()
	want(t, r, CheckLocalService, Warn, address+" is not reachable", "ollama serve")
	want(t, r, CheckEmbedding, Warn, "keyword search still works", "ollama serve")
	if !r.OK() {
		t.Fatalf("an unreachable embedding service is a failure: %+v", r.Checks)
	}
}

// A service that accepts the request and never answers is given up on after
// the probe timeout, and that is a finding, not an interruption.
func TestLocalServiceTimeout(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	defer close(srv.Release)
	srv.BlockTags = true
	b := newBench(t)
	b.configure(localChat(srv))
	probeTimeout = 150 * time.Millisecond
	defer func() { probeTimeout = ProbeTimeout }()
	start := time.Now()
	r := b.run()
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the run took %s", elapsed)
	}
	want(t, r, CheckLocalService, Fail, "is not reachable: timed out", "ollama serve")
	if r.Interrupted || len(r.Checks) != len(allChecks) {
		t.Fatalf("%+v", r)
	}
	if ProbeTimeout != 3*time.Second {
		t.Fatal("the probe timeout is three seconds")
	}
}

// --- 3.2 the chat model ---

func TestRemoteChatCheck(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10))
	defer srv.Close()
	srv.Key = "sk-right"
	host := strings.TrimPrefix(srv.URL, "http://")
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-right"
	b.build(b.configure(remoteChat(srv)))
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("building the index made %d requests", n)
	}

	// A key from the environment.
	r := b.run()
	want(t, r, CheckChatModel, OK, "gpt-test at "+host+", key from the environment ("+llm.KeyEnvVar+")", "")
	want(t, r, CheckLocalService, Skip, "does not use it", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	// The only request is for the model list. It holds no note text, no
	// question, and no file name.
	reqs := srv.Requests()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].Path != "/v1/models" || reqs[0].Body != "" || reqs[0].Auth != "Bearer sk-right" {
		t.Fatalf("requests: %+v", reqs)
	}
	for _, text := range []string{secretText, "pricing", "garden", "notes"} {
		if strings.Contains(strings.ToLower(reqs[0].Body+reqs[0].Path), text) {
			t.Fatalf("the request holds %q", text)
		}
	}

	// A key from the keyring wins over the environment.
	b.secrets.Value = "sk-right"
	b.environ[llm.KeyEnvVar] = "sk-other"
	want(t, b.run(), CheckChatModel, OK, "key from the keyring", "")

	// A keyring that is not there: the environment is used.
	b.secrets.Value, b.secrets.Unavailable = "", true
	b.environ[llm.KeyEnvVar] = "sk-right"
	want(t, b.run(), CheckChatModel, OK, "key from the environment", "")

	// The endpoint lists models without the configured one: a warning,
	// because a gateway may accept a name it does not list.
	srv.Set(func(s *llmtest.Server) { s.Models = []llmtest.Model{llmtest.ChatModel("other-model", 10)} })
	want(t, b.run(), CheckChatModel, Warn, "is not among the 1 model the endpoint lists; it may still work", "idxr --setup")
	// The endpoint lists no models: the model was not verified.
	srv.Set(func(s *llmtest.Server) { s.Models = nil })
	want(t, b.run(), CheckChatModel, Warn, "lists no models, so it was not verified", "")
	srv.Set(func(s *llmtest.Server) { s.Models = []llmtest.Model{llmtest.ChatModel("gpt-test", 10)} })

	// The endpoint refuses the key.
	b.environ[llm.KeyEnvVar] = "sk-wrong"
	r = b.run()
	want(t, r, CheckChatModel, Fail, host+" did not give its model list (key from the environment ("+llm.KeyEnvVar+")): the backend answered HTTP 401", "idxr --setup")
	if r.OK() {
		t.Fatal("a refused key is not a failure")
	}

	// The endpoint fails.
	b.environ[llm.KeyEnvVar] = "sk-right"
	srv.Set(func(s *llmtest.Server) { s.FailModels = true })
	want(t, b.run(), CheckChatModel, Fail, "the backend answered HTTP 500", "idxr --setup")
	srv.Set(func(s *llmtest.Server) { s.FailModels = false })

	// No model chosen.
	b.build(b.configure(func(c *config.Config) { remoteChat(srv)(c); c.Chat.RemoteModel = "" }))
	want(t, b.run(), CheckChatModel, Fail, "without a model", "idxr --setup")
}

// An endpoint on this machine needs no key; one anywhere else does, and a
// missing key is a failure that is found without contacting it.
func TestRemoteChatWithoutAKey(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10))
	defer srv.Close()
	b := newBench(t)
	b.build(b.configure(remoteChat(srv)))
	want(t, b.run(), CheckChatModel, OK, "no key, as the endpoint is on this machine", "")

	asked := 0
	b.probes.RemoteModels = func(context.Context, *llm.Remote) ([]string, error) {
		asked++
		return []string{"gpt-test"}, nil
	}
	away := func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = "https://api.example.com/v1"
	}
	// The confirmation is there, the key is not.
	b.environ[llm.KeyEnvVar] = "sk-for-setup"
	b.build(b.configure(away))
	delete(b.environ, llm.KeyEnvVar)
	r := b.run()
	want(t, r, CheckChatModel, Fail, "there is no API key for api.example.com, in the keyring or in "+llm.KeyEnvVar, "idxr --setup, or set "+llm.KeyEnvVar)
	if asked != 0 || r.OK() {
		t.Fatalf("asked %d times, ok %v", asked, r.OK())
	}
	// A key that cannot be sent as a header is a failure too, and is not shown.
	b.environ[llm.KeyEnvVar] = "sk bad\u00e9SECRET"
	c := want(t, b.run(), CheckChatModel, Fail, "API key", "idxr --setup")
	if strings.Contains(c.Detail, "SECRET") || asked != 0 {
		t.Fatalf("%q, asked %d", c.Detail, asked)
	}
	// With a usable key the endpoint is asked.
	b.environ[llm.KeyEnvVar] = "sk-fine"
	want(t, b.run(), CheckChatModel, OK, "gpt-test at api.example.com, key from the environment", "")
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
}

// A configuration that sends data off the machine counts only when the setup
// screen recorded, next to this folder's index, that a person agreed to it.
// A file that was edited, copied in, or planted has no such record: doctor
// must not send that file's endpoint the API key.
func TestUnconfirmedRemoteEndpointIsNotContacted(t *testing.T) {
	srv := llmtest.NewServer()
	defer srv.Close()
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-SECRET"
	b.secrets.Value = "sk-SECRET-keyring"
	host := strings.TrimPrefix(srv.URL, "http://")

	refused := func(when string) {
		t.Helper()
		before := tree(t, b.base)
		r := b.run()
		for _, name := range []string{CheckChatModel, CheckEmbedding} {
			c := get(t, r, name)
			if name == CheckEmbedding && c.Status == Skip {
				continue
			}
			if c.Status != Fail || !strings.Contains(c.Detail, "has not been confirmed") || !strings.Contains(c.Detail, host) ||
				!strings.Contains(c.Detail, "was not contacted") || c.Hint != "idxr --setup" {
				t.Fatalf("%s: %s: %s %q hint %q", when, name, c.Status, c.Detail, c.Hint)
			}
		}
		if r.OK() {
			t.Fatalf("%s: reported as fine", when)
		}
		if n := len(srv.Requests()); n != 0 {
			t.Fatalf("%s: %d requests reached the endpoint: %+v", when, n, srv.Requests())
		}
		var out bytes.Buffer
		r.WriteText(&out)
		if strings.Contains(out.String(), "SECRET") {
			t.Fatalf("%s: the report holds the key", when)
		}
		// And doctor does not record a confirmation itself.
		if after := tree(t, b.base); after != before {
			t.Fatalf("%s: doctor wrote something", when)
		}
	}

	// No index at all.
	b.configure(remoteChat(srv))
	refused("no index")

	// An index built with a local configuration, and the file then edited.
	b.build(b.configure(nil))
	b.configure(remoteChat(srv))
	refused("local index")

	// Remote embeddings as well as chat.
	b.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	})
	refused("remote embeddings")

	// Confirmed for one endpoint, and the file then pointed at another.
	other := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10))
	defer other.Close()
	b.build(b.configure(remoteChat(other)))
	if n := len(other.Requests()); n != 0 {
		t.Fatalf("%d requests while building", n)
	}
	want(t, b.run(), CheckChatModel, OK, "gpt-test", "")
	b.configure(remoteChat(srv))
	refused("another endpoint")

	// Confirmed for chat only, and embeddings then moved to the endpoint.
	b.build(b.configure(remoteChat(srv)))
	srv.Set(func(s *llmtest.Server) {})
	n := len(srv.Requests())
	b.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	})
	r := b.run()
	want(t, r, CheckChatModel, Fail, "has not been confirmed", "idxr --setup")
	if len(srv.Requests()) != n {
		t.Fatal("the endpoint was contacted for a use that was not confirmed")
	}

	// Another folder has no confirmation of its own.
	b.build(b.configure(remoteChat(srv)))
	elsewhere := filepath.Join(b.base, "elsewhere")
	b.write(elsewhere, "a.md", pricingNote)
	b.folder = elsewhere
	n = len(srv.Requests())
	want(t, b.run(), CheckChatModel, Fail, "has not been confirmed", "idxr --setup")
	if len(srv.Requests()) != n {
		t.Fatal("the endpoint was contacted for a folder it was not confirmed for")
	}
}

// The key is never in the report, even when the endpoint quotes it back.
func TestKeyIsNotInTheReport(t *testing.T) {
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-the-right-key"
	srv.EchoAuth = true
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-wrong-SECRET-value"
	b.build(b.configure(remoteChat(srv)))
	r := b.run()
	c := want(t, r, CheckChatModel, Fail, "Incorrect API key provided: [API key removed]", "idxr --setup")
	for _, check := range r.Checks {
		if strings.Contains(check.Detail+check.Hint, "SECRET") {
			t.Fatalf("%s holds the key: %q", check.Name, c.Detail)
		}
	}
}

// A keyring that never answers does not hold the report up.
func TestKeyringThatHangs(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10))
	defer srv.Close()
	srv.Key = "sk-right"
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-right"
	b.build(b.configure(remoteChat(srv)))
	release := make(chan struct{})
	defer close(release)
	opts := b.options()
	opts.SecretsFor = func(string) llm.SecretStore { return hangingSecrets{release} }
	probeTimeout = 100 * time.Millisecond
	defer func() { probeTimeout = ProbeTimeout }()
	start := time.Now()
	r := Run(context.Background(), opts)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the run took %s", elapsed)
	}
	want(t, r, CheckChatModel, OK, "key from the environment", "")
}

type hangingSecrets struct{ release chan struct{} }

func (h hangingSecrets) Get() (string, error) { <-h.release; return "", llm.ErrNoKeyring }
func (hangingSecrets) Set(string) error       { return llm.ErrNoKeyring }
func (hangingSecrets) Delete() error          { return llm.ErrNoKeyring }

// --- 3.3 the embedding model ---

func TestEmbeddingCheck(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"),
		llmtest.EmbedModel("mxbai-embed-large:latest"))
	defer srv.Close()
	b := newBench(t)

	// Keyword search: nothing to check.
	want(t, func() Report { b.configure(localChat(srv)); return b.run() }(), CheckEmbedding, Skip, "keyword search is configured", "")

	// Hybrid, not indexed yet.
	cfg := b.configure(hybrid(srv))
	want(t, b.run(), CheckEmbedding, OK, "nomic-embed-text (local); there is no index to compare it with", "")

	// Indexed and embedded.
	b.build(cfg)
	embeds := srv.Count("/api/embed")
	if embeds == 0 {
		t.Fatal("the index was built without embeddings")
	}
	r := b.run()
	want(t, r, CheckEmbedding, OK, "nomic-embed-text (local), every passage in the index is embedded with it", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	// Doctor embeds nothing and asks no question: no note text is sent.
	if srv.Count("/api/embed") != embeds || srv.Count("/api/chat") != 0 {
		t.Fatal("doctor sent text to the model service")
	}

	// The configured model changed: a warning that names the fix.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "mxbai-embed-large" })
	r = b.run()
	c := want(t, r, CheckEmbedding, Warn, "the index was embedded with nomic-embed-text", "idxr index")
	if !strings.Contains(c.Detail, "mxbai-embed-large") || !r.OK() {
		t.Fatalf("%q ok=%v", c.Detail, r.OK())
	}

	// The model is gone from the service: hybrid search is configured and
	// cannot run as configured.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "bge-m3" })
	r = b.run()
	want(t, r, CheckEmbedding, Fail, "bge-m3 is not offered by the local service", "ollama pull bge-m3")
	if r.OK() {
		t.Fatal("a missing embedding model is not a failure")
	}

	// The index is marked stale.
	b.configure(hybrid(srv))
	s, err := index.Open(b.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	s.MarkStale("the chunk settings changed")
	s.Close()
	want(t, b.run(), CheckEmbedding, Warn, "the index is out of date: the chunk settings changed", "idxr index")
	s, _ = index.Open(b.indexFile())
	s.MarkStale("")
	s.Close()
	want(t, b.run(), CheckEmbedding, OK, "every passage", "")
}

// The last embedding run failed: the index has passages and no vectors.
func TestEmbeddingCheckAfterAFailedRun(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	srv.FailEmbed = true
	b := newBench(t)
	b.build(b.configure(hybrid(srv)))
	r := b.run()
	want(t, r, CheckIndex, OK, "2 files, 2 passages", "")
	want(t, r, CheckEmbedding, Warn, "the index holds no embeddings yet", "idxr index")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
}

// An index that exists but cannot be read is not "no index": the embedding
// check says the comparison could not run.
func TestEmbeddingCheckWithAnUnreadableIndex(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	b := newBench(t)
	b.build(b.configure(hybrid(srv)))
	file := b.indexFile()
	if err := os.WriteFile(file, []byte("this is not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := b.run()
	want(t, r, CheckIndex, Fail, "is damaged", "idxr index")
	want(t, r, CheckEmbedding, Skip, "the index could not be read", "")
	if r.OK() {
		t.Fatal("a damaged index is not a failure")
	}
}

func TestRemoteEmbeddingCheck(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	srv.Key = "sk-right"
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-right"
	remote := func(c *config.Config) {
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
		c.Remote.URL = srv.URL + "/v1"
	}
	b.build(b.configure(remote))
	built := len(srv.Requests())
	r := b.run()
	want(t, r, CheckEmbedding, OK, "embed-test at ", "")
	want(t, r, CheckChatModel, OK, "none is configured", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	// One request, the model list, although chat and embeddings share it.
	reqs := srv.Requests()[built:]
	if len(reqs) != 1 || reqs[0].Path != "/v1/models" || reqs[0].Body != "" {
		t.Fatalf("requests: %+v", reqs)
	}

	// Chat and embeddings on the endpoint: still one request.
	both := func(c *config.Config) { remote(c); remoteChat(srv)(c) }
	b.build(b.configure(both))
	built = len(srv.Requests())
	r = b.run()
	want(t, r, CheckChatModel, OK, "gpt-test", "")
	want(t, r, CheckEmbedding, OK, "embed-test", "")
	if reqs := srv.Requests()[built:]; len(reqs) != 1 {
		t.Fatalf("requests: %+v", reqs)
	}

	// No key: both fail, and nothing is sent.
	delete(b.environ, llm.KeyEnvVar)
	srv.Set(func(s *llmtest.Server) { s.Key = "" })
	b.configure(func(c *config.Config) { both(c); c.Remote.URL = "https://api.example.com/v1" })
	b.probes.RemoteModels = func(context.Context, *llm.Remote) ([]string, error) {
		t.Error("the endpoint was contacted")
		return nil, nil
	}
	r = b.run()
	want(t, r, CheckEmbedding, Fail, "has not been confirmed", "idxr --setup")
	want(t, r, CheckChatModel, Fail, "has not been confirmed", "idxr --setup")
}

// A redirect is refused: the request, with its key, does not follow the
// endpoint to another host.
func TestRemoteRedirectIsNotFollowed(t *testing.T) {
	elsewhere := llmtest.NewServer()
	defer elsewhere.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/v1/models", http.StatusFound)
	}))
	defer redirect.Close()
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-SECRET"
	b.build(b.configure(func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = redirect.URL + "/v1"
	}))
	c := want(t, b.run(), CheckChatModel, Fail, "redirect", "idxr --setup")
	if n := len(elsewhere.Requests()); n != 0 || strings.Contains(c.Detail, "SECRET") {
		t.Fatalf("%d requests followed the redirect: %q", n, c.Detail)
	}
}

// An endpoint that quotes the key back with JSON escapes, far enough into a
// long message that the message is cut inside it, leaves no part of the key
// in the report.
func TestEscapedAndCutKeyIsNotInTheReport(t *testing.T) {
	key := "sk-proj-" + strings.Repeat("ABCDEFGHIJKLMNOPQRSTUVWXYZ", 4)
	var escaped strings.Builder
	for _, r := range key {
		fmt.Fprintf(&escaped, "\\u%04x", r)
	}
	for _, filler := range []int{0, 120, 180, 195} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `{"error":{"message":"%s%s"}}`, strings.Repeat("x", filler), escaped.String())
		}))
		b := newBench(t)
		b.environ[llm.KeyEnvVar] = key
		b.build(b.configure(func(c *config.Config) {
			c.Chat.Backend = config.ChatRemote
			c.Chat.RemoteModel = "gpt-test"
			c.Remote.URL = srv.URL + "/v1"
		}))
		c := want(t, b.run(), CheckChatModel, Fail, "HTTP 401", "idxr --setup")
		srv.Close()
		for n := 8; n <= len(key); n++ {
			if strings.Contains(c.Detail, key[:n]) {
				t.Fatalf("filler %d: the detail holds %d characters of the key: %q", filler, n, c.Detail)
			}
		}
	}
}

// --- interruption ---

func TestInterruptedRunReportsWhatFinished(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	defer close(srv.Release)
	srv.BlockTags = true
	b := newBench(t)
	b.configure(localChat(srv))

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for srv.Count("/api/tags") == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	r := Run(ctx, b.options())
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the probe was not cancelled: %s", elapsed)
	}
	if !r.Interrupted {
		t.Fatal("the report does not say it was interrupted")
	}
	// The checks before the local service finished; the one that was
	// waiting, and the ones after it, are not in the report.
	if got := strings.Join(names(r), ","); got != strings.Join(allChecks[:8], ",") {
		t.Fatalf("checks: %s", got)
	}

	// A run that starts cancelled reports nothing.
	r = Run(ctx, b.options())
	if !r.Interrupted || len(r.Checks) != 0 {
		t.Fatalf("%+v", r)
	}
}

// index-migrations-and-maintenance 1.3, 2.2: for an index of an older
// schema the doctor says what the next run does, upgrade or rebuild, with
// the reason and what a rebuild embeds again. It reads the plan and writes
// nothing.
func TestOlderIndexSaysWhatComesNext(t *testing.T) {
	t.Cleanup(index.SetMigrationsForTest(1, nil)) // the tests pretend later versions from version 1
	setVersion := func(b *bench, version string) {
		t.Helper()
		s, err := index.Open(b.indexFile())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.SetMeta(index.MetaSchemaVersion, version); err != nil {
			t.Fatal(err)
		}
	}
	unchanged := func(b *bench, before string) {
		t.Helper()
		if after := tree(t, b.base); after != before {
			t.Fatalf("the doctor changed something:\n%s\n---\n%s", before, after)
		}
	}

	t.Run("upgrade", func(t *testing.T) {
		b := newBench(t)
		b.build(b.configure(nil))
		ran := false
		t.Cleanup(index.SetMigrationsForTest(2, []index.Step{{To: 2, Apply: func(context.Context, *sql.Tx) error {
			ran = true
			return nil
		}}}))
		before := tree(t, b.base)
		r := b.run()
		want(t, r, CheckIndex, Warn, "was written by another version (schema 1, this build uses 2); the next run upgrades this index in place and keeps its passages", "idxr index")
		if !r.OK() || ran {
			t.Fatalf("report ok %v, step ran %v", r.OK(), ran)
		}
		unchanged(b, before)
	})

	t.Run("rebuild, keyword search", func(t *testing.T) {
		b := newBench(t)
		b.build(b.configure(nil))
		t.Cleanup(index.SetMigrationsForTest(2, []index.Step{{To: 2, Destructive: true}}))
		before := tree(t, b.base)
		r := b.run()
		c := want(t, r, CheckIndex, Warn, "the next run rebuilds this index because the change to schema version 2 cannot keep the stored passages", "idxr index")
		if !r.OK() || strings.Contains(c.Detail, "embed") {
			t.Fatalf("check: %+v", c)
		}
		unchanged(b, before)
	})

	t.Run("rebuild, local embeddings", func(t *testing.T) {
		b := newBench(t)
		srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
		defer srv.Close()
		b.build(b.configure(hybrid(srv)))
		setVersion(b, "0")
		before := tree(t, b.base)
		embeds := srv.Count("/api/embed")
		r := b.run()
		want(t, r, CheckIndex, Warn, "(schema 0, this build uses 1); the next run rebuilds this index because this build has no upgrade from schema version 0 to 1, and embeds every passage again with nomic-embed-text (local)", "idxr index")
		if srv.Count("/api/embed") != embeds {
			t.Fatal("the doctor embedded something")
		}
		unchanged(b, before)
	})

	t.Run("rebuild, remote embeddings", func(t *testing.T) {
		b := newBench(t)
		srv := llmtest.NewServer()
		defer srv.Close()
		srv.Key = "sk-doctor-SECRET"
		b.environ[llm.KeyEnvVar] = srv.Key
		b.build(b.configure(func(c *config.Config) {
			c.Remote.URL = srv.URL + "/v1"
			c.Search.Mode = config.SearchHybrid
			c.Search.EmbeddingBackend = config.EmbedRemote
			c.Search.RemoteEmbeddingModel = "embed-test"
		}))
		setVersion(b, "0")
		before, sent := tree(t, b.base), len(srv.Requests())
		r := b.run()
		host := strings.TrimPrefix(srv.URL, "http://")
		c := want(t, r, CheckIndex, Warn, "and sends every passage to "+host+" again to embed it with embed-test, once that is confirmed again in the setup screen", "idxr index")
		if strings.Contains(c.Detail, "SECRET") || strings.Contains(c.Detail, secretText) {
			t.Fatalf("the detail carries a secret: %s", c.Detail)
		}
		// The index could not be read, so the endpoint is not contacted.
		if n := len(srv.Requests()); n != sent {
			t.Fatalf("%d requests reached the endpoint", n-sent)
		}
		unchanged(b, before)
	})

	t.Run("a version that is not a number", func(t *testing.T) {
		b := newBench(t)
		b.build(b.configure(nil))
		setVersion(b, "\x1b[2Jv9; rm -rf")
		r := b.run()
		c := want(t, r, CheckIndex, Warn, "the next run rebuilds this index because it records no schema version this build can read", "idxr index")
		if strings.Contains(c.Detail, "\x1b") {
			t.Fatalf("an escape sequence is in the report: %q", c.Detail)
		}
	})
}

// --- conversation-aware-retrieval 1.4: the relevance floor in the embedding check ---

func TestEmbeddingCheckNamesTheFloor(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"),
		llmtest.EmbedModel("mxbai-embed-large:latest"))
	defer srv.Close()
	b := newBench(t)

	// Keyword search has no floor to name.
	b.configure(localChat(srv))
	if c := get(t, b.run(), CheckEmbedding); strings.Contains(c.Detail, "relevance floor") {
		t.Fatalf("keyword search names a floor: %q", c.Detail)
	}

	// Not indexed yet: the floor of the configured model, from the table.
	cfg := b.configure(hybrid(srv))
	want(t, b.run(), CheckEmbedding, OK,
		"there is no index to compare it with; relevance floor 0.50 for nomic-embed-text, the configured model: from the model table", "")

	// Indexed: the floor of the model the index records.
	b.build(cfg)
	want(t, b.run(), CheckEmbedding, OK,
		"every passage in the index is embedded with it; relevance floor 0.50 for nomic-embed-text, the model of the index: from the model table", "")

	// An embedding run that failed: the model is recorded and there are no
	// vectors. The check warns, and it must not name a floor no question uses.
	db, err := sql.Open("sqlite", "file:"+b.indexFile()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM vectors`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	c := want(t, b.run(), CheckEmbedding, Warn, "holds no embeddings yet", "idxr index")
	if strings.Contains(c.Detail, "relevance floor") {
		t.Fatalf("%q", c.Detail)
	}
	b.build(cfg)

	// The setting overrides it, and the check says so.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.MinCosine = 0.355 })
	c = want(t, b.run(), CheckEmbedding, OK, "relevance floor 0.355 for nomic-embed-text, the model of the index: set by search.min_cosine", "")
	if strings.Contains(c.Detail, "model table") || strings.Contains(c.Detail, "default") {
		t.Fatalf("%q", c.Detail)
	}

	// The configured model differs from the index's: the check is a warning
	// that names both, and no floor is named because no question runs with it.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "mxbai-embed-large" })
	c = want(t, b.run(), CheckEmbedding, Warn, "the index was embedded with nomic-embed-text", "idxr index")
	if !strings.Contains(c.Detail, "the configured model is mxbai-embed-large") || strings.Contains(c.Detail, "relevance floor") {
		t.Fatalf("%q", c.Detail)
	}

	// The TUI's embedding-settings change: the index is stale and its vectors
	// are another model's. The check warns, and no floor is named.
	s, err := index.Open(b.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkStale("the embedding settings changed to mxbai-embed-large"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	c = want(t, b.run(), CheckEmbedding, Warn, "the index is out of date", "idxr index")
	if strings.Contains(c.Detail, "relevance floor") {
		t.Fatalf("%q", c.Detail)
	}

	// A failed check of a model has no floor to name either.
	b.configure(func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "bge-m3" })
	c = want(t, b.run(), CheckEmbedding, Fail, "bge-m3 is not offered by the local service", "ollama pull bge-m3")
	if strings.Contains(c.Detail, "relevance floor") {
		t.Fatalf("%q", c.Detail)
	}
}

// An index from a model this build does not know uses the default, and the
// check says the model is not known.
func TestEmbeddingCheckFloorOfAnUnknownModel(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("mxbai-embed-large:latest"))
	defer srv.Close()
	b := newBench(t)
	unknown := func(c *config.Config) { hybrid(srv)(c); c.Search.EmbeddingModel = "mxbai-embed-large" }
	cfg := b.configure(unknown)
	want(t, b.run(), CheckEmbedding, OK,
		"relevance floor 0.40 for mxbai-embed-large, the configured model: the default, because this build does not know the model", "")
	b.build(cfg)
	r := b.run()
	want(t, r, CheckEmbedding, OK,
		"relevance floor 0.40 for mxbai-embed-large, the model of the index: the default, because this build does not know the model", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
}

// The model name of the floor is read from the index file, which another
// program can have written. It reaches the report as one clean, short line.
func TestEmbeddingCheckFloorCleansTheRecordedModel(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	b := newBench(t)
	cfg := b.configure(hybrid(srv))
	b.build(cfg)
	s, err := index.Open(b.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hostile := "nomic-embed-text\x1b[2J\nfail  folder  planted line " + strings.Repeat("x", 4000)
	if err := s.SetMeta(index.MetaEmbeddingModel, hostile); err != nil {
		t.Fatal(err)
	}
	d := &run{cfg: &cfg, store: s}
	_, floor, found := strings.Cut(d.floorDetail(), "; relevance floor ")
	if !found {
		t.Fatalf("no floor in %q", d.floorDetail())
	}
	if strings.ContainsAny(floor, "\x1b\n\r") || len(floor) > 300 {
		t.Fatalf("the floor text is not one clean, short line: %q", floor)
	}
	// The name still starts as a known model's does, so the table applies.
	if !strings.HasPrefix(floor, "0.50 for nomic-embed-text") || !strings.HasSuffix(floor, "from the model table") {
		t.Fatalf("%q", floor)
	}
}

// A remote endpoint that does not list the model: the check warns that the
// model is unverified, and still names the floor its vectors are scored with.
func TestEmbeddingCheckFloorWithAnUnverifiedRemoteListing(t *testing.T) {
	srv := llmtest.NewServer() // no models listed
	srv.Key = "sk-doctor-test"
	defer srv.Close()
	b := newBench(t)
	b.environ[llm.KeyEnvVar] = srv.Key
	cfg := b.configure(func(c *config.Config) {
		c.Remote.URL = srv.URL + "/v1"
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingBackend = config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	})
	b.build(cfg)
	c := get(t, b.run(), CheckEmbedding)
	if c.Status != Warn || !strings.Contains(c.Detail, "the endpoint lists no models") {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(c.Detail, "relevance floor 0.40 for embed-test") {
		t.Fatalf("no floor: %q", c.Detail)
	}
}
