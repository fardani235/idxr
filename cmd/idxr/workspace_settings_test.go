package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"idxr/internal/config"
)

// These tests cover the search and OCR settings a workspace sets for itself
// through the config and workspace commands (workspace-search-settings 2.1).
// The settings are set by editing the file, so the tests write the workspace
// entries as the JSON text a person would.

// wsEntry is one workspace entry of the file: the name, the folder, and then
// rest, the JSON members that follow, as they are written.
func wsEntry(name, folder, rest string) string {
	entry := `{"name":` + strconv.Quote(name) + `,"folder":` + strconv.Quote(folder)
	if rest != "" {
		entry += "," + rest
	}
	return entry + "}"
}

// setWorkspaces replaces the workspace list of the file with entries, which
// are written as they are given, and makes active the active workspace. The
// file's time is in the past, so a rewrite shows.
func (d *desk) setWorkspaces(active string, entries ...string) {
	d.t.Helper()
	raw := d.rawConfig()
	raw["workspaces"] = json.RawMessage("[" + strings.Join(entries, ",") + "]")
	raw["active"] = active
	d.writeConfig(string(mustJSON(d.t, raw)))
}

// folderFor makes an empty folder next to the notes.
func (d *desk) folderFor(name string) string {
	d.t.Helper()
	dir := filepath.Join(d.base, "home", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		d.t.Fatal(err)
	}
	return dir
}

// configStamp is the content of the configuration file and its time.
func (d *desk) configStamp() string {
	d.t.Helper()
	info, err := os.Stat(d.cfgPath)
	if err != nil {
		d.t.Fatal(err)
	}
	return info.ModTime().String() + "\n" + d.configBytes()
}

func (d *desk) sameStamp(before string) {
	d.t.Helper()
	if now := d.configStamp(); now != before {
		d.t.Fatalf("the configuration file changed:\n%s\n---\n%s", before, now)
	}
}

// rawWorkspace is the entry of the workspace named name in a raw document:
// the file, or the config object of a config document.
func rawWorkspace(t *testing.T, raw map[string]any, name string) map[string]any {
	t.Helper()
	for _, w := range rawWorkspaces(raw) {
		if m, ok := w.(map[string]any); ok && m["name"] == name {
			return m
		}
	}
	t.Fatalf("no workspace %s in %v", name, raw["workspaces"])
	return nil
}

// configOf is the config object of a config document.
func configOf(t *testing.T, r result) map[string]any {
	t.Helper()
	doc, _ := document(t, r.stdout)
	cfg, ok := doc["config"].(map[string]any)
	if !ok {
		t.Fatalf("the document holds no config: %s", r.stdout)
	}
	return cfg
}

// row is the line of the text form that starts with label.
func row(t *testing.T, stdout, label string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, label+" ") {
			return strings.TrimSpace(strings.TrimPrefix(line, label))
		}
	}
	t.Fatalf("no %s row in:\n%s", label, stdout)
	return ""
}

func hasRow(stdout, label string) bool {
	return strings.HasPrefix(stdout, label+" ") || strings.Contains(stdout, "\n"+label+" ")
}

// The overrides of the two workspaces of overrideDesk, as the file holds
// them. The default workspace sets an explicit 0 and "off" over global
// values that are neither.
const (
	defaultOverrides = `"search":{"rerank":"off","min_cosine":0,"embedding_price_per_million":0}`
	workOverrides    = `"search":{"tokenizer":"trigram","embedding_model":"embed-w","min_cosine":0.45},"ocr":{"language":"ind+eng"}`
)

var (
	defaultSearchOverride = map[string]any{"rerank": "off", "min_cosine": 0.0, "embedding_price_per_million": 0.0}
	workSearchOverride    = map[string]any{"tokenizer": "trigram", "embedding_model": "embed-w", "min_cosine": 0.45}
	workOCROverride       = map[string]any{"language": "ind+eng"}
)

// The search rows of overrideDesk: the global settings, and what each
// workspace runs with.
const (
	globalSearchRow  = "hybrid, tokenizer english, embeddings local, model embed-x, embedding price $0.02 per million tokens, re-ranking on, relevance floor 0.3"
	defaultSearchRow = "hybrid, tokenizer english, embeddings local, model embed-x, embedding price not set (0), re-ranking off, relevance floor automatic (0)"
	workSearchRow    = "hybrid, tokenizer trigram, embeddings local, model embed-w, embedding price $0.02 per million tokens, re-ranking on, relevance floor 0.45"
)

// overrideDesk has global search and OCR settings that differ from the
// defaults, and five workspaces: default (active) and work with overrides,
// plain with none, hollow with an empty search object, and blank with only
// empty-string keys. It returns the work folder.
func overrideDesk(t *testing.T) (*desk, string) {
	t.Helper()
	d := newDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "plan.md", "# Plan\n\nThe spring plan names three milestones for the sourdough bakery.\n")
	d.configure(func(c *config.Config) {
		c.Search.Mode, c.Search.EmbeddingModel = config.SearchHybrid, "embed-x"
		c.Search.Rerank, c.Search.MinCosine, c.Search.EmbeddingPricePerMillion = config.RerankOn, 0.3, 0.02
		c.OCR = &config.OCR{Language: "deu"}
	})
	d.setWorkspaces("default",
		wsEntry("default", d.notes, defaultOverrides),
		wsEntry("work", work, workOverrides),
		wsEntry("plain", d.folderFor("plain"), ""),
		wsEntry("hollow", d.folderFor("hollow"), `"search":{},"ocr":{}`),
		wsEntry("blank", d.folderFor("blank"), `"search":{"tokenizer":"","mode":""},"ocr":{"language":""}`),
	)
	return d, work
}

// wantGlobalSearch checks the global search section of overrideDesk in a raw
// document.
func wantGlobalSearch(t *testing.T, search any) {
	t.Helper()
	s, ok := search.(map[string]any)
	if !ok {
		t.Fatalf("search is %v", search)
	}
	if s["mode"] != "hybrid" || s["tokenizer"] != "english" || s["embedding_model"] != "embed-x" || s["rerank"] != "on" ||
		s["min_cosine"] != 0.3 || s["embedding_price_per_million"] != 0.02 {
		t.Fatalf("the search settings are not the global ones: %v", s)
	}
}

// a: idxr config shows what the active workspace runs with, and with
// --workspace what that one does, in text and in JSON, and writes nothing.
func TestConfigWorkspaceOverrideShowsEffectiveSettings(t *testing.T) {
	d, work := overrideDesk(t)
	before := d.configStamp()

	// The active workspace: explicit 0 and off replace the global values.
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); got != defaultSearchRow {
		t.Fatalf("search row of the active workspace:\n%s\nwant\n%s", got, defaultSearchRow)
	}
	// It sets no OCR language, so the global one is shown.
	if got := row(t, r.stdout, "ocr"); got != "language deu" {
		t.Fatalf("ocr row %q", got)
	}
	if got := row(t, r.stdout, "folder"); got != d.notes {
		t.Fatalf("folder row %q", got)
	}
	// Every workspace row lists its folder; the row of the active workspace
	// is marked, and the selected one when another is selected.
	for _, want := range []string{
		"default  " + d.notes + "  (active)\n",
		"work     " + work + "\n",
		"plain    " + filepath.Join(d.base, "home", "plain") + "\n",
		"hollow   " + filepath.Join(d.base, "home", "hollow") + "\n",
		"blank    " + filepath.Join(d.base, "home", "blank") + "\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("no workspace row %q in:\n%s", want, r.stdout)
		}
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	cfg := configOf(t, r)
	s := cfg["search"].(map[string]any)
	if s["mode"] != "hybrid" || s["tokenizer"] != "english" || s["embedding_model"] != "embed-x" || s["rerank"] != "off" ||
		s["min_cosine"] != 0.0 || s["embedding_price_per_million"] != 0.0 {
		t.Fatalf("search of the active workspace: %v", s)
	}
	if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "deu"}) || cfg["folder"] != d.notes {
		t.Fatalf("ocr %v, folder %v", cfg["ocr"], cfg["folder"])
	}

	// --workspace: the other workspace's values, over the same global ones.
	r = d.run("config", "--workspace", "work")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); got != workSearchRow {
		t.Fatalf("search row of work:\n%s\nwant\n%s", got, workSearchRow)
	}
	if got := row(t, r.stdout, "ocr"); got != "language ind+eng" {
		t.Fatalf("ocr row %q", got)
	}
	if got := row(t, r.stdout, "folder"); got != work {
		t.Fatalf("folder row %q", got)
	}
	if !strings.Contains(r.stdout, "work     "+work+"  (selected)\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--json", "--workspace", "work")
	wantStatus(t, r, exitOK)
	cfg = configOf(t, r)
	s = cfg["search"].(map[string]any)
	if s["mode"] != "hybrid" || s["tokenizer"] != "trigram" || s["embedding_model"] != "embed-w" || s["rerank"] != "on" ||
		s["min_cosine"] != 0.45 || s["embedding_price_per_million"] != 0.02 {
		t.Fatalf("search of work: %v", s)
	}
	if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "ind+eng"}) || cfg["folder"] != work {
		t.Fatalf("ocr %v, folder %v", cfg["ocr"], cfg["folder"])
	}
	// IDXR_WORKSPACE selects as the flag does.
	d.environ["IDXR_WORKSPACE"] = "work"
	r = d.run("config")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); got != workSearchRow {
		t.Fatalf("with IDXR_WORKSPACE: %s", got)
	}
	delete(d.environ, "IDXR_WORKSPACE")

	// A workspace without settings of its own, with an empty object, or with
	// empty strings only shows the global values.
	for _, name := range []string{"plain", "hollow", "blank"} {
		r = d.run("config", "--workspace", name)
		wantStatus(t, r, exitOK)
		if got := row(t, r.stdout, "search"); got != globalSearchRow {
			t.Fatalf("%s: search row:\n%s\nwant\n%s", name, got, globalSearchRow)
		}
		if got := row(t, r.stdout, "ocr"); got != "language deu" {
			t.Fatalf("%s: ocr row %q", name, got)
		}
		r = d.run("config", "--json", "--workspace", name)
		wantStatus(t, r, exitOK)
		cfg = configOf(t, r)
		wantGlobalSearch(t, cfg["search"])
		if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "deu"}) {
			t.Fatalf("%s: ocr %v", name, cfg["ocr"])
		}
	}
	d.sameStamp(before)
}

// b: a workspace that sets only an OCR language, in a file with no global
// ocr section, shows that language in the ocr row and in the document.
func TestConfigWorkspaceOverrideOCROnly(t *testing.T) {
	d := newDesk(t)
	work := d.folderFor("work")
	d.configure(nil)
	d.setWorkspaces("work", wsEntry("default", d.notes, ""), wsEntry("work", work, `"ocr":{"language":"ind+eng"}`))
	if _, has := fileOCR(t, d.cfgPath); has {
		t.Fatal("the file has a global ocr section")
	}
	before := d.configStamp()

	r := d.run("config")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "ocr"); got != "language ind+eng" {
		t.Fatalf("ocr row %q", got)
	}
	if !strings.Contains(r.stdout, "work     "+work+"  (active)\n") || strings.Contains(r.stdout, "own search settings") {
		t.Fatalf("%s", r.stdout)
	}
	// The search settings are the global ones: the defaults.
	global := config.Default().Search
	if got := row(t, r.stdout, "search"); !strings.HasPrefix(got, global.Mode+", tokenizer "+global.Tokenizer) {
		t.Fatalf("search row %q", got)
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	cfg := configOf(t, r)
	if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "ind+eng"}) {
		t.Fatalf("config.ocr %v", cfg["ocr"])
	}
	w := rawWorkspace(t, cfg, "work")
	if _, has := w["search"]; has || !reflect.DeepEqual(w["ocr"], map[string]any{"language": "ind+eng"}) {
		t.Fatalf("the work entry: %v", w)
	}

	// The other workspace has no language: the default, marked, and no ocr
	// member in the document.
	r = d.run("config", "--workspace", "default")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "ocr"); got != "language eng (default)" {
		t.Fatalf("ocr row of default %q", got)
	}
	r = d.run("config", "--json", "--workspace", "default")
	wantStatus(t, r, exitOK)
	if v, has := ocrOf(t, r.stdout); has {
		t.Fatalf("config.ocr of a workspace without a language: %v", v)
	}
	// A variable and a flag win over the workspace's language.
	d.environ["IDXR_OCR_LANGUAGE"] = "fra"
	r = d.run("config")
	wantStatus(t, r, exitOK)
	if row(t, r.stdout, "ocr") != "language fra" || row(t, r.stdout, "overrides") != "IDXR_OCR_LANGUAGE" {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--ocr-language", "spa")
	wantStatus(t, r, exitOK)
	if row(t, r.stdout, "ocr") != "language spa" || row(t, r.stdout, "overrides") != "--ocr-language" {
		t.Fatalf("%s", r.stdout)
	}
	delete(d.environ, "IDXR_OCR_LANGUAGE")
	d.sameStamp(before)
}

// c: the overrides row names variables and flags only. A workspace's own
// settings are part of the file, and a variable or a flag wins over them.
func TestConfigWorkspaceOverrideIsNotOnTheOverridesRow(t *testing.T) {
	d := newDesk(t)
	work := d.folderFor("work")
	d.configure(nil) // keyword search
	d.setWorkspaces("work", wsEntry("default", d.notes, ""),
		wsEntry("work", work, `"search":{"mode":"hybrid","embedding_model":"embed-w"},"ocr":{"language":"ind"}`))
	before := d.configStamp()

	// Only the active workspace's settings are in effect: no row.
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if hasRow(r.stdout, "overrides") {
		t.Fatalf("an overrides row for a workspace's own settings:\n%s", r.stdout)
	}
	if got := row(t, r.stdout, "search"); !strings.HasPrefix(got, "hybrid, tokenizer english, embeddings local, model embed-w,") {
		t.Fatalf("search row %q", got)
	}
	// A workspace selected by the flag: the row names the flag and nothing
	// about the settings.
	d.setWorkspaces("default", wsEntry("default", d.notes, ""),
		wsEntry("work", work, `"search":{"mode":"hybrid","embedding_model":"embed-w"},"ocr":{"language":"ind"}`))
	before = d.configStamp()
	r = d.run("config", "--workspace", "work")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "overrides"); got != "--workspace" {
		t.Fatalf("overrides row %q", got)
	}
	d.setWorkspaces("work", wsEntry("default", d.notes, ""),
		wsEntry("work", work, `"search":{"mode":"hybrid","embedding_model":"embed-w"},"ocr":{"language":"ind"}`))
	before = d.configStamp()

	// The variable wins over the workspace's mode, and is named.
	d.environ["IDXR_SEARCH"] = "keyword"
	r = d.run("config")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); !strings.HasPrefix(got, "keyword, tokenizer english,") {
		t.Fatalf("with IDXR_SEARCH: %q", got)
	}
	if got := row(t, r.stdout, "overrides"); got != "IDXR_SEARCH" {
		t.Fatalf("overrides row %q", got)
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	cfg := configOf(t, r)
	if got := cfg["search"].(map[string]any)["mode"]; got != "keyword" {
		t.Fatalf("with IDXR_SEARCH the mode is %v", got)
	}
	// The stored override is still shown as it is stored.
	if got := rawWorkspace(t, cfg, "work")["search"]; !reflect.DeepEqual(got, map[string]any{"mode": "hybrid", "embedding_model": "embed-w"}) {
		t.Fatalf("the stored override: %v", got)
	}
	delete(d.environ, "IDXR_SEARCH")

	// The flag does the same.
	r = d.run("config", "--search", "keyword")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); !strings.HasPrefix(got, "keyword, tokenizer english,") {
		t.Fatalf("with --search: %q", got)
	}
	if got := row(t, r.stdout, "overrides"); got != "--search" {
		t.Fatalf("overrides row %q", got)
	}
	r = d.run("config", "--json", "--search", "keyword")
	wantStatus(t, r, exitOK)
	if got := configOf(t, r)["search"].(map[string]any)["mode"]; got != "keyword" {
		t.Fatalf("with --search the mode is %v", got)
	}
	// The flag wins over the variable, which wins over the workspace.
	d.environ["IDXR_SEARCH"] = "hybrid"
	d.environ["IDXR_TOKENIZER"] = "unicode"
	r = d.run("config", "--search", "keyword")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); !strings.HasPrefix(got, "keyword, tokenizer unicode,") {
		t.Fatalf("flag over variable: %q", got)
	}
	if got := row(t, r.stdout, "overrides"); got != "IDXR_TOKENIZER, --search" {
		t.Fatalf("overrides row %q", got)
	}
	d.sameStamp(before)
}

// d: a folder given for the run is not a workspace. With --folder or
// IDXR_FOLDER next to a workspace the global settings are shown, and the
// workspace keeps its own in the list and in the file.
func TestConfigWorkspaceOverrideFolderUsesGlobalSettings(t *testing.T) {
	d, work := overrideDesk(t)
	elsewhere := d.folderFor("elsewhere")
	before := d.configStamp()

	check := func(name string, r result, folder string) {
		t.Helper()
		wantStatus(t, r, exitOK)
		cfg := configOf(t, r)
		if cfg["folder"] != folder {
			t.Fatalf("%s: folder %v, want %s", name, cfg["folder"], folder)
		}
		wantGlobalSearch(t, cfg["search"])
		if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "deu"}) {
			t.Fatalf("%s: ocr %v", name, cfg["ocr"])
		}
		w := rawWorkspace(t, cfg, "work")
		if !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
			t.Fatalf("%s: the stored overrides of work: %v", name, w)
		}
		if w := rawWorkspace(t, cfg, "default"); !reflect.DeepEqual(w["search"], defaultSearchOverride) {
			t.Fatalf("%s: the stored overrides of default: %v", name, w)
		}
	}
	// The folder is another one, and the workspace's own.
	for _, folder := range []string{elsewhere, work} {
		check("--workspace --folder", d.run("config", "--json", "--workspace", "work", "--folder", folder), folder)
		d.environ["IDXR_FOLDER"] = folder
		check("--workspace IDXR_FOLDER", d.run("config", "--json", "--workspace", "work"), folder)
		// With the active workspace, which has settings of its own too.
		check("IDXR_FOLDER", d.run("config", "--json"), folder)
		d.environ["IDXR_WORKSPACE"] = "work"
		check("IDXR_WORKSPACE IDXR_FOLDER", d.run("config", "--json"), folder)
		delete(d.environ, "IDXR_WORKSPACE")
		delete(d.environ, "IDXR_FOLDER")
		check("--folder", d.run("config", "--json", "--folder", folder), folder)

		// The text form.
		r := d.run("config", "--workspace", "work", "--folder", folder)
		wantStatus(t, r, exitOK)
		if row(t, r.stdout, "folder") != folder || row(t, r.stdout, "search") != globalSearchRow || row(t, r.stdout, "ocr") != "language deu" {
			t.Fatalf("%s", r.stdout)
		}
		if got := row(t, r.stdout, "overrides"); got != "--workspace, --folder" {
			t.Fatalf("overrides row %q", got)
		}
	}
	// A variable still wins over the global value of a folder run.
	r := d.run("config", "--json", "--workspace", "work", "--folder", elsewhere, "--tokenizer", "unicode")
	wantStatus(t, r, exitOK)
	if got := configOf(t, r)["search"].(map[string]any)["tokenizer"]; got != "unicode" {
		t.Fatalf("tokenizer %v", got)
	}
	d.sameStamp(before)
	// The file holds the overrides as they were written.
	raw := d.rawConfig()
	if w := rawWorkspace(t, raw, "work"); !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
		t.Fatalf("the file: %v", w)
	}
}

// e: the config document carries the effective settings at the top and each
// workspace's stored settings in the list. An explicit 0 and "off" are kept;
// a workspace that sets nothing has no search and no ocr member.
func TestConfigWorkspaceOverrideJSONDocument(t *testing.T) {
	d, work := overrideDesk(t)
	before := d.configStamp()
	r := d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["ok"] != true || doc["written"] != false || doc["error"] != "" || len(doc["problems"].([]any)) != 0 {
		t.Fatalf("%s", r.stdout)
	}
	cfg := doc["config"].(map[string]any)
	if cfg["version"] != float64(config.CurrentVersion) || cfg["active"] != "default" {
		t.Fatalf("version %v, active %v", cfg["version"], cfg["active"])
	}
	want := []any{
		map[string]any{"name": "default", "folder": d.notes, "search": defaultSearchOverride},
		map[string]any{"name": "work", "folder": work, "search": workSearchOverride, "ocr": workOCROverride},
		map[string]any{"name": "plain", "folder": filepath.Join(d.base, "home", "plain")},
		map[string]any{"name": "hollow", "folder": filepath.Join(d.base, "home", "hollow")},
		map[string]any{"name": "blank", "folder": filepath.Join(d.base, "home", "blank")},
	}
	if got := cfg["workspaces"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("config.workspaces:\n%v\nwant\n%v", got, want)
	}
	// The explicit values are in the text of the document, and nothing null
	// or empty stands for a workspace that sets nothing.
	for _, text := range []string{`"search":{"rerank":"off","embedding_price_per_million":0,"min_cosine":0}`} {
		if !strings.Contains(r.stdout, text) {
			t.Fatalf("no %s in %s", text, r.stdout)
		}
	}
	for _, text := range []string{`"search":{}`, `"ocr":{}`, `"search":null`, `"ocr":null`, `"tokenizer":""`, `"language":""`} {
		if strings.Contains(r.stdout, text) {
			t.Fatalf("%s in %s", text, r.stdout)
		}
	}
	// The stored list is the same whichever workspace is selected, and for a
	// folder run.
	for _, args := range [][]string{{"--workspace", "work"}, {"--workspace", "plain"}, {"--folder", work}} {
		r = d.run(append([]string{"config", "--json"}, args...)...)
		wantStatus(t, r, exitOK)
		if got := configOf(t, r)["workspaces"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("%v: config.workspaces:\n%v", args, got)
		}
	}
	d.sameStamp(before)
}

// f: a workspace setting that is not valid refuses the file, whichever
// workspace the run selects: status 1, a message that names the workspace
// and the setting, no settings, and no problem list.
func TestConfigWorkspaceOverrideInvalid(t *testing.T) {
	long := strings.Repeat("klingon\u001b[2J\r\n\t\u0007", 10<<10/16+1) // over 10 KB, with control characters
	for _, c := range []struct {
		name    string
		rest    string
		setting string
	}{
		{"unknown tokenizer", `"search":{"tokenizer":"klingon"}`, "search.tokenizer"},
		{"unknown mode", `"search":{"mode":"fuzzy"}`, "search.mode"},
		{"unknown backend", `"search":{"embedding_backend":"cloud"}`, "search.embedding_backend"},
		{"unknown rerank", `"search":{"rerank":"maybe"}`, "search.rerank"},
		{"floor out of range", `"search":{"min_cosine":1.5}`, "search.min_cosine"},
		{"negative price", `"search":{"embedding_price_per_million":-1}`, "search.embedding_price_per_million"},
		{"invalid language", `"ocr":{"language":"--tessdata-dir"}`, "ocr.language"},
		{"null search", `"search":null`, "search"},
		{"null ocr", `"ocr":null`, "ocr"},
		{"null key", `"search":{"tokenizer":null}`, "search.tokenizer"},
		{"null language", `"ocr":{"language":null}`, "ocr.language"},
		{"search is a list", `"search":[]`, "search"},
		{"ocr is a string", `"ocr":"ind"`, "ocr"},
		{"number for a string", `"search":{"rerank":1}`, "search.rerank"},
		{"string for a number", `"search":{"min_cosine":"0.4"}`, "search.min_cosine"},
		{"white space only", `"search":{"tokenizer":"  "}`, "search.tokenizer"},
		{"white space language", `"ocr":{"language":" \t"}`, "ocr.language"},
		{"two spellings of a key", `"search":{"tokenizer":"trigram","Tokenizer":"unicode"}`, "search.tokenizer"},
		{"two spellings of a section", `"ocr":{"language":"ind"},"OCR":{"language":"deu"}`, "ocr"},
		{"long value", `"search":{"tokenizer":` + string(mustJSON(t, long)) + `}`, "search.tokenizer"},
		{"long language", `"ocr":{"language":` + string(mustJSON(t, long)) + `}`, "ocr.language"},
		{"long model", `"search":{"embedding_model":` + string(mustJSON(t, long)) + `}`, "search.embedding_model"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t)
			d.configure(nil)
			// The workspace with the mistake is not the active one.
			d.setWorkspaces("good", wsEntry("good", d.notes, `"search":{"tokenizer":"unicode"}`), wsEntry("bad", d.folderFor("bad"), c.rest))
			before := d.configStamp()

			// safe checks a message: one line, bounded, and nothing of a long
			// value or a control character in it.
			safe := func(what, message string) {
				t.Helper()
				if !strings.Contains(message, "workspace bad") || !strings.Contains(message, c.setting) {
					t.Fatalf("%s does not name the workspace and %s: %q", what, c.setting, message)
				}
				if strings.Contains(message, "workspace good") {
					t.Fatalf("%s names the other workspace: %q", what, message)
				}
				if len(message) > 400 {
					t.Fatalf("%s is %d bytes long: %q", what, len(message), message)
				}
				for _, r := range message {
					if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
						t.Fatalf("%s holds the control character %U: %q", what, r, message)
					}
				}
				if strings.Contains(message, strings.Repeat("klingon", 2)) || strings.Count(message, "klingon") > 8 {
					t.Fatalf("%s repeats the value: %q", what, message)
				}
			}
			for _, args := range [][]string{
				{"config", "--json"},
				{"config", "--json", "--workspace", "good"},
				{"config", "--json", "--workspace", "bad"},
				{"config", "--json", "--folder", d.notes},
				{"config", "set", "--json", "--rerank", "on"},
			} {
				r := d.run(args...)
				wantStatus(t, r, exitFailure)
				doc, _ := document(t, r.stdout)
				message, _ := doc["error"].(string)
				if message == "" || doc["ok"] != false || doc["config"] != nil || doc["written"] != false {
					t.Fatalf("%q: %s", args, r.stdout)
				}
				if !strings.Contains(r.stdout, `"config":null`) || !strings.Contains(r.stdout, `"problems":[]`) {
					t.Fatalf("%q: config or problems: %s", args, r.stdout)
				}
				safe("the error of "+strings.Join(args, " "), message)
				// Standard error says the same, on one line.
				if strings.Count(r.stderr, "\n") != 1 {
					t.Fatalf("%q: standard error is not one line: %q", args, r.stderr)
				}
				safe("standard error of "+strings.Join(args, " "), strings.TrimSuffix(r.stderr, "\n"))
			}
			// The text form: nothing on standard output, the message on
			// standard error.
			for _, args := range [][]string{{"config"}, {"config", "--workspace", "good"}, {"config", "set", "--rerank", "on"}} {
				r := d.run(args...)
				wantStatus(t, r, exitFailure)
				if r.stdout != "" || strings.Count(r.stderr, "\n") != 1 {
					t.Fatalf("%q: %q %q", args, r.stdout, r.stderr)
				}
				safe("standard error of "+strings.Join(args, " "), strings.TrimSuffix(r.stderr, "\n"))
			}
			// The workspace command cannot read the file either.
			r := d.run("workspace", "list", "--json")
			wantStatus(t, r, exitFailure)
			doc, _ := document(t, r.stdout)
			message, _ := doc["error"].(string)
			safe("the error of workspace list", message)
			// Nothing was written.
			d.sameStamp(before)
		})
	}
}

// globalSections are the top-level search and ocr members of the file.
func globalSections(d *desk) map[string]any {
	raw := d.rawConfig()
	return map[string]any{"search": raw["search"], "ocr": raw["ocr"]}
}

// g: config set writes the global settings. With no search or OCR flag or
// variable it leaves the global search and ocr sections as they were, with
// the active workspace and with a selected one, and every workspace keeps
// its own settings.
func TestConfigSetKeepsWorkspaceOverrides(t *testing.T) {
	d, work := overrideDesk(t)
	global := globalSections(d)
	wantGlobalSearch(t, global["search"])
	wantWorkspaces := func(what string) {
		t.Helper()
		raw := d.rawConfig()
		if raw["version"] != 2.0 {
			t.Fatalf("%s: version %v", what, raw["version"])
		}
		if w := rawWorkspace(t, raw, "default"); !reflect.DeepEqual(w["search"], defaultSearchOverride) || w["ocr"] != nil {
			t.Fatalf("%s: the default entry: %v", what, w)
		}
		if w := rawWorkspace(t, raw, "work"); !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
			t.Fatalf("%s: the work entry: %v", what, w)
		}
		// Empty objects and empty-string keys are not written back.
		for _, name := range []string{"plain", "hollow", "blank"} {
			w := rawWorkspace(t, raw, name)
			if _, has := w["search"]; has {
				t.Fatalf("%s: %s has a search member: %v", what, name, w)
			}
			if _, has := w["ocr"]; has {
				t.Fatalf("%s: %s has an ocr member: %v", what, name, w)
			}
		}
		if len(rawWorkspaces(raw)) != 5 {
			t.Fatalf("%s: %d workspaces", what, len(rawWorkspaces(raw)))
		}
	}
	wantGlobal := func(what string, want map[string]any) {
		t.Helper()
		if got := globalSections(d); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: the global sections changed:\n%v\nwant\n%v", what, got, want)
		}
	}
	written := func(r result) map[string]any {
		t.Helper()
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if doc["written"] != true || doc["ok"] != true || doc["warning"] != "" || r.stderr != "" {
			t.Fatalf("%s\n%s", r.stdout, r.stderr)
		}
		return doc["config"].(map[string]any)
	}

	// No setting at all, with the active workspace, which has settings of
	// its own: its 0 and off are not written into the global section.
	cfg := written(d.run("config", "set", "--json"))
	wantGlobal("config set", global)
	wantWorkspaces("config set")
	// The document shows what was written: the global settings.
	wantGlobalSearch(t, cfg["search"])
	if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "deu"}) {
		t.Fatalf("config.ocr %v", cfg["ocr"])
	}
	if w := rawWorkspace(t, cfg, "work"); !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
		t.Fatalf("config.workspaces: %v", w)
	}
	// The text form shows the same.
	r := d.run("config", "set")
	wantStatus(t, r, exitOK)
	if row(t, r.stdout, "search") != globalSearchRow || row(t, r.stdout, "ocr") != "language deu" || !strings.HasSuffix(r.stdout, "\nwritten\n") {
		t.Fatalf("%s", r.stdout)
	}
	wantGlobal("config set, text", global)

	// With a selected workspace, by the flag and by the variable.
	cfg = written(d.run("config", "set", "--json", "--workspace", "work"))
	wantGlobal("config set --workspace work", global)
	wantWorkspaces("config set --workspace work")
	wantGlobalSearch(t, cfg["search"])
	d.environ["IDXR_WORKSPACE"] = "work"
	written(d.run("config", "set", "--json"))
	wantGlobal("config set with IDXR_WORKSPACE", global)
	wantWorkspaces("config set with IDXR_WORKSPACE")
	delete(d.environ, "IDXR_WORKSPACE")

	// A setting that is neither search nor OCR.
	written(d.run("config", "set", "--json", "--context-tokens", "4096"))
	written(d.run("config", "set", "--json", "--workspace", "work", "--local-url", "http://127.0.0.1:11435"))
	wantGlobal("an unrelated setting", global)
	wantWorkspaces("an unrelated setting")
	if raw := d.rawConfig(); raw["chat"].(map[string]any)["context_tokens"] != 4096.0 || raw["local"].(map[string]any)["url"] != "http://127.0.0.1:11435" {
		t.Fatalf("the settings were not written: %v %v", raw["chat"], raw["local"])
	}

	// A search flag with a selected workspace writes the global value only:
	// work sets its own tokenizer, and keeps it.
	written(d.run("config", "set", "--json", "--workspace", "work", "--rerank", "off"))
	want := map[string]any{"search": map[string]any{}, "ocr": global["ocr"]}
	for k, v := range global["search"].(map[string]any) {
		want["search"].(map[string]any)[k] = v
	}
	want["search"].(map[string]any)["rerank"] = "off"
	wantGlobal("--workspace work --rerank off", want)
	wantWorkspaces("--workspace work --rerank off")

	// The folder of a workspace is written; the settings stay where they are.
	moved := d.folderFor("moved")
	written(d.run("config", "set", "--json", "--workspace", "work", "--folder", moved))
	wantGlobal("--workspace work --folder", want)
	raw := d.rawConfig()
	if w := rawWorkspace(t, raw, "work"); w["folder"] != moved || !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
		t.Fatalf("after --workspace work --folder: %v", w)
	}
	d.environ["IDXR_WORKSPACE"], d.environ["IDXR_FOLDER"] = "work", work
	written(d.run("config", "set", "--json"))
	delete(d.environ, "IDXR_WORKSPACE")
	delete(d.environ, "IDXR_FOLDER")
	wantGlobal("IDXR_WORKSPACE and IDXR_FOLDER", want)
	wantWorkspaces("IDXR_WORKSPACE and IDXR_FOLDER")
	if w := rawWorkspace(t, d.rawConfig(), "work"); w["folder"] != work {
		t.Fatalf("after IDXR_WORKSPACE and IDXR_FOLDER: %v", w)
	}
	// --folder alone writes the active workspace's folder.
	written(d.run("config", "set", "--json", "--folder", moved))
	wantGlobal("--folder", want)
	raw = d.rawConfig()
	if w := rawWorkspace(t, raw, "default"); w["folder"] != moved || !reflect.DeepEqual(w["search"], defaultSearchOverride) {
		t.Fatalf("after --folder: %v", w)
	}
	if w := rawWorkspace(t, raw, "work"); !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
		t.Fatalf("after --folder: %v", w)
	}
	if raw["active"] != "default" {
		t.Fatalf("active %v", raw["active"])
	}
	// What is read back is what was there: idxr config shows work's values.
	r = d.run("config", "--workspace", "work")
	wantStatus(t, r, exitOK)
	if got := row(t, r.stdout, "search"); got != strings.Replace(workSearchRow, "re-ranking on", "re-ranking off", 1) {
		t.Fatalf("search row of work after the writes: %s", got)
	}
}

// g: config set --workspace work --tokenizer trigram, while work sets
// another search key: the global tokenizer changes and nothing else.
func TestConfigSetWorkspaceOverrideWritesTheGlobalTokenizer(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		env  map[string]string
	}{
		{"flag", []string{"config", "set", "--json", "--workspace", "work", "--tokenizer", "trigram"}, nil},
		{"variable", []string{"config", "set", "--json", "--workspace", "work"}, map[string]string{"IDXR_TOKENIZER": "trigram"}},
		{"active", []string{"config", "set", "--json", "--tokenizer", "trigram"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t)
			work := d.folderFor("work")
			d.configure(func(cfg *config.Config) { cfg.Search.MinCosine = 0.3 })
			const rest = `"search":{"rerank":"on","min_cosine":0,"tokenizer":"unicode"},"ocr":{"language":"ind"}`
			active := "default"
			if c.name == "active" {
				active = "work"
			}
			d.setWorkspaces(active, wsEntry("default", d.notes, ""), wsEntry("work", work, rest))
			before := d.rawConfig()
			for k, v := range c.env {
				d.environ[k] = v
			}
			r := d.run(c.args...)
			wantStatus(t, r, exitOK)
			doc, _ := document(t, r.stdout)
			if doc["written"] != true || doc["warning"] != "" {
				t.Fatalf("%s", r.stdout)
			}
			after := d.rawConfig()
			// Only the global tokenizer differs.
			if after["search"].(map[string]any)["tokenizer"] != "trigram" {
				t.Fatalf("the global tokenizer: %v", after["search"])
			}
			before["search"].(map[string]any)["tokenizer"] = "trigram"
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("more than the global tokenizer changed:\n%v\nwant\n%v", after, before)
			}
			w := rawWorkspace(t, after, "work")
			if !reflect.DeepEqual(w["search"], map[string]any{"rerank": "on", "min_cosine": 0.0, "tokenizer": "unicode"}) ||
				!reflect.DeepEqual(w["ocr"], map[string]any{"language": "ind"}) {
				t.Fatalf("the work entry: %v", w)
			}
			// The document shows the global settings that were written, not
			// the workspace's.
			s := doc["config"].(map[string]any)["search"].(map[string]any)
			if s["tokenizer"] != "trigram" || s["rerank"] != "off" || s["min_cosine"] != 0.3 {
				t.Fatalf("config.search of the document: %v", s)
			}
			for k := range c.env {
				delete(d.environ, k)
			}
			// work still runs with its own tokenizer.
			r = d.run("config", "--json", "--workspace", "work")
			wantStatus(t, r, exitOK)
			s = configOf(t, r)["search"].(map[string]any)
			if s["tokenizer"] != "unicode" || s["rerank"] != "on" || s["min_cosine"] != 0.0 {
				t.Fatalf("work runs with %v", s)
			}
			// And default with the global one.
			r = d.run("config", "--json", "--workspace", "default")
			wantStatus(t, r, exitOK)
			if s = configOf(t, r)["search"].(map[string]any); s["tokenizer"] != "trigram" || s["min_cosine"] != 0.3 {
				t.Fatalf("default runs with %v", s)
			}
		})
	}
}

// g: what a save does to the spelling of a workspace's settings. A key this
// build does not know keeps its spelling; a known key in another letter case
// is written in lower case, once; an empty string and an empty object are
// not written; the version stays 2.
func TestConfigSetWorkspaceOverrideSpelling(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	d.setWorkspaces("default",
		wsEntry("default", d.notes, `"Search":{"Tokenizer":"unicode","FutureKey":{"Deep":1},"MIN_COSINE":0,"mode":""},"OCR":{"Language":"ind","Engine":"v9"},"Color":"teal"`),
		wsEntry("hollow", d.folderFor("hollow"), `"search":{},"ocr":{}`),
		wsEntry("blank", d.folderFor("blank"), `"search":{"tokenizer":"","rerank":""},"ocr":{"language":""}`),
		wsEntry("future", d.folderFor("future"), `"search":{"FutureKey":true,"tokenizer":""},"ocr":{"Engine":"v9"}`),
	)
	// The file is read with its spellings.
	r := d.run("config", "--json")
	wantStatus(t, r, exitOK)
	cfg := configOf(t, r)
	if s := cfg["search"].(map[string]any); s["tokenizer"] != "unicode" || s["min_cosine"] != 0.0 {
		t.Fatalf("effective search: %v", s)
	}
	if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "ind"}) {
		t.Fatalf("effective ocr: %v", cfg["ocr"])
	}
	// The document holds the settings this build knows, in its own spelling.
	if w := rawWorkspace(t, cfg, "default"); !reflect.DeepEqual(w["search"], map[string]any{"tokenizer": "unicode", "min_cosine": 0.0}) ||
		!reflect.DeepEqual(w["ocr"], map[string]any{"language": "ind"}) {
		t.Fatalf("the default entry of the document: %v", w)
	}

	for _, args := range [][]string{{"config", "set", "--context-tokens", "4096"}, {"config", "set"}, {"workspace", "use", "blank"}, {"workspace", "use", "default"}} {
		wantStatus(t, d.run(args...), exitOK)
		raw := d.rawConfig()
		if raw["version"] != 2.0 {
			t.Fatalf("%q: version %v", args, raw["version"])
		}
		w := rawWorkspace(t, raw, "default")
		want := map[string]any{
			"name": "default", "folder": d.notes, "Color": "teal",
			"search": map[string]any{"tokenizer": "unicode", "FutureKey": map[string]any{"Deep": 1.0}, "min_cosine": 0.0},
			"ocr":    map[string]any{"language": "ind", "Engine": "v9"},
		}
		if !reflect.DeepEqual(w, want) {
			t.Fatalf("%q: the default entry:\n%v\nwant\n%v", args, w, want)
		}
		for _, name := range []string{"hollow", "blank"} {
			if w := rawWorkspace(t, raw, name); len(w) != 2 {
				t.Fatalf("%q: the %s entry: %v", args, name, w)
			}
		}
		// Keys this build does not know keep an object that sets nothing
		// else.
		if w := rawWorkspace(t, raw, "future"); !reflect.DeepEqual(w["search"], map[string]any{"FutureKey": true}) ||
			!reflect.DeepEqual(w["ocr"], map[string]any{"Engine": "v9"}) {
			t.Fatalf("%q: the future entry: %v", args, w)
		}
		// No second spelling is left in the text of the file.
		text := d.configBytes()
		for _, gone := range []string{`"Tokenizer"`, `"MIN_COSINE"`, `"Language"`, `"Search"`, `"OCR"`, `"mode": ""`, `"tokenizer": ""`, `"language": ""`} {
			if strings.Contains(text, gone) {
				t.Fatalf("%q: the file still holds %s:\n%s", args, gone, text)
			}
		}
		// The saved file is read as the first one was.
		r = d.run("config", "--json", "--workspace", "default")
		wantStatus(t, r, exitOK)
		cfg = configOf(t, r)
		if s := cfg["search"].(map[string]any); s["tokenizer"] != "unicode" || s["min_cosine"] != 0.0 {
			t.Fatalf("%q: effective search after the save: %v", args, s)
		}
		if !reflect.DeepEqual(cfg["ocr"], map[string]any{"language": "ind"}) {
			t.Fatalf("%q: effective ocr after the save: %v", args, cfg["ocr"])
		}
	}
}

// h: the warning of config set is about what it wrote, the global settings.
// A workspace that turns on embeddings from the API endpoint does not make a
// write of local global settings warn, and is not written into them.
func TestConfigSetWorkspaceOverrideRemoteWarning(t *testing.T) {
	const remote = `"search":{"mode":"hybrid","embedding_backend":"remote","remote_embedding_model":"embed-test"}`
	for _, active := range []string{"default", "work"} {
		d := newDesk(t)
		work := d.folderFor("work")
		d.configure(func(c *config.Config) { c.Remote.URL = "https://api.example.com/v1" })
		d.setWorkspaces(active, wsEntry("default", d.notes, ""), wsEntry("work", work, remote))
		global := globalSections(d)

		// The workspace does send text off the machine when it runs.
		r := d.run("config", "--json", "--workspace", "work")
		wantStatus(t, r, exitOK)
		if s := configOf(t, r)["search"].(map[string]any); s["mode"] != "hybrid" || s["embedding_backend"] != "remote" {
			t.Fatalf("active %s: work runs with %v", active, s)
		}

		for _, args := range [][]string{
			{"config", "set", "--json", "--context-tokens", "4096"},
			{"config", "set", "--json", "--workspace", "work", "--context-tokens", "8192"},
			{"config", "set", "--json", "--workspace", "work"},
			{"config", "set", "--json"},
		} {
			r := d.run(args...)
			wantStatus(t, r, exitOK)
			doc, _ := document(t, r.stdout)
			if doc["written"] != true || doc["warning"] != "" || r.stderr != "" {
				t.Fatalf("active %s, %q: warning %q, standard error %q", active, args, doc["warning"], r.stderr)
			}
			s := doc["config"].(map[string]any)["search"].(map[string]any)
			if s["mode"] != "keyword" || s["embedding_backend"] != "local" || s["remote_embedding_model"] != "" {
				t.Fatalf("active %s, %q: the document's search: %v", active, args, s)
			}
			if got := globalSections(d); !reflect.DeepEqual(got, global) {
				t.Fatalf("active %s, %q: the global sections changed:\n%v\nwant\n%v", active, args, got, global)
			}
			if w := rawWorkspace(t, d.rawConfig(), "work"); !reflect.DeepEqual(w["search"],
				map[string]any{"mode": "hybrid", "embedding_backend": "remote", "remote_embedding_model": "embed-test"}) {
				t.Fatalf("active %s, %q: the work entry: %v", active, args, w)
			}
		}
		// The text form says nothing on standard error either.
		r = d.run("config", "set", "--workspace", "work", "--context-tokens", "2048")
		wantStatus(t, r, exitOK)
		if r.stderr != "" || !strings.HasSuffix(r.stdout, "\nwritten\n") || !strings.HasPrefix(row(t, r.stdout, "search"), "keyword,") {
			t.Fatalf("active %s: %q\n%s", active, r.stderr, r.stdout)
		}

		// A global setting that does send is still warned about.
		r = d.run("config", "set", "--json", "--search", "hybrid", "--embed-backend", "remote", "--remote-embed-model", "embed-test")
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if w, _ := doc["warning"].(string); !strings.Contains(w, "sends data off this machine") {
			t.Fatalf("active %s: a remote global setting was written without a warning: %s", active, r.stdout)
		}
	}
}

// i: every workspace document lists the workspaces after the command, each
// with the settings it stores. rename keeps them, remove drops them, add
// starts without, and there is no subcommand that edits them.
func TestWorkspaceSettingsInTheWorkspaceDocuments(t *testing.T) {
	d, work := overrideDesk(t)
	listed := func(r result) (map[string]map[string]any, []string) {
		t.Helper()
		doc, _ := document(t, r.stdout)
		if doc["ok"] != true || doc["error"] != "" || doc["command"] != "workspace" {
			t.Fatalf("%s", r.stdout)
		}
		out := map[string]map[string]any{}
		var names []string
		for _, w := range doc["workspaces"].([]any) {
			m := w.(map[string]any)
			out[m["name"].(string)] = m
			names = append(names, m["name"].(string))
		}
		return out, names
	}
	plain := func(name, folder string) map[string]any { return map[string]any{"name": name, "folder": folder} }
	home := func(name string) string { return filepath.Join(d.base, "home", name) }
	wantDefault := map[string]any{"name": "default", "folder": d.notes, "search": defaultSearchOverride}
	wantWork := func(name string) map[string]any {
		return map[string]any{"name": name, "folder": work, "search": workSearchOverride, "ocr": workOCROverride}
	}
	// noEmpty: nothing null or empty stands for a workspace that sets
	// nothing, and the explicit values are in the text.
	noEmpty := func(r result) {
		t.Helper()
		for _, text := range []string{`"search":{}`, `"ocr":{}`, `"search":null`, `"ocr":null`, `"tokenizer":""`, `"language":""`} {
			if strings.Contains(r.stdout, text) {
				t.Fatalf("%s in %s", text, r.stdout)
			}
		}
		for _, text := range []string{`"search":{"rerank":"off","embedding_price_per_million":0,"min_cosine":0}`} {
			if !strings.Contains(r.stdout, text) {
				t.Fatalf("no %s in %s", text, r.stdout)
			}
		}
	}

	// list writes nothing.
	before := d.configStamp()
	r := d.run("workspace", "list", "--json")
	wantStatus(t, r, exitOK)
	ws, names := listed(r)
	if !reflect.DeepEqual(names, []string{"default", "work", "plain", "hollow", "blank"}) {
		t.Fatalf("names %v", names)
	}
	if !reflect.DeepEqual(ws["default"], wantDefault) || !reflect.DeepEqual(ws["work"], wantWork("work")) {
		t.Fatalf("list: %s", r.stdout)
	}
	for _, name := range []string{"plain", "hollow", "blank"} {
		if !reflect.DeepEqual(ws[name], plain(name, home(name))) {
			t.Fatalf("list: the %s entry: %v", name, ws[name])
		}
	}
	noEmpty(r)
	d.sameStamp(before)

	// use: the list is the same, with the settings.
	r = d.run("workspace", "use", "work", "--json")
	wantStatus(t, r, exitOK)
	ws, _ = listed(r)
	if doc, _ := document(t, r.stdout); doc["active"] != "work" {
		t.Fatalf("use: %s", r.stdout)
	}
	if !reflect.DeepEqual(ws["default"], wantDefault) || !reflect.DeepEqual(ws["work"], wantWork("work")) || len(ws) != 5 {
		t.Fatalf("use: %s", r.stdout)
	}
	noEmpty(r)
	raw := d.rawConfig()
	if w := rawWorkspace(t, raw, "work"); raw["active"] != "work" || !reflect.DeepEqual(w["search"], workSearchOverride) || !reflect.DeepEqual(w["ocr"], workOCROverride) {
		t.Fatalf("use: the file: %v", w)
	}
	if w := rawWorkspace(t, raw, "default"); !reflect.DeepEqual(w["search"], defaultSearchOverride) {
		t.Fatalf("use: the file: %v", w)
	}

	// rename: the settings go with the workspace, in the document and in
	// the file.
	r = d.run("workspace", "rename", "work", "legal", "--json")
	wantStatus(t, r, exitOK)
	ws, names = listed(r)
	if !reflect.DeepEqual(names, []string{"default", "legal", "plain", "hollow", "blank"}) ||
		!reflect.DeepEqual(ws["legal"], wantWork("legal")) || !reflect.DeepEqual(ws["default"], wantDefault) {
		t.Fatalf("rename: %s", r.stdout)
	}
	noEmpty(r)
	raw = d.rawConfig()
	if w := rawWorkspace(t, raw, "legal"); !reflect.DeepEqual(w, wantWork("legal")) || raw["active"] != "legal" {
		t.Fatalf("rename: the file: %v, active %v", w, raw["active"])
	}
	// The renamed workspace runs with its settings.
	r = d.run("config", "--workspace", "legal")
	wantStatus(t, r, exitOK)
	if row(t, r.stdout, "search") != workSearchRow || row(t, r.stdout, "ocr") != "language ind+eng" {
		t.Fatalf("after the rename:\n%s", r.stdout)
	}

	// add: the new workspace has no settings of its own; the others keep
	// theirs.
	fresh := d.folderFor("fresh")
	r = d.run("workspace", "add", "fresh", fresh, "--json")
	wantStatus(t, r, exitOK)
	ws, names = listed(r)
	if !reflect.DeepEqual(names, []string{"default", "legal", "plain", "hollow", "blank", "fresh"}) ||
		!reflect.DeepEqual(ws["fresh"], plain("fresh", fresh)) || !reflect.DeepEqual(ws["legal"], wantWork("legal")) ||
		!reflect.DeepEqual(ws["default"], wantDefault) {
		t.Fatalf("add: %s", r.stdout)
	}
	noEmpty(r)
	if w := rawWorkspace(t, d.rawConfig(), "fresh"); !reflect.DeepEqual(w, plain("fresh", fresh)) {
		t.Fatalf("add: the file: %v", w)
	}
	r = d.run("config", "--workspace", "fresh")
	wantStatus(t, r, exitOK)
	if row(t, r.stdout, "search") != globalSearchRow || row(t, r.stdout, "ocr") != "language deu" {
		t.Fatalf("the new workspace:\n%s", r.stdout)
	}

	// remove: the workspace and its settings are gone from the document and
	// from the file.
	r = d.run("workspace", "remove", "legal", "--json")
	wantStatus(t, r, exitOK)
	ws, names = listed(r)
	if !reflect.DeepEqual(names, []string{"default", "plain", "hollow", "blank", "fresh"}) || !reflect.DeepEqual(ws["default"], wantDefault) {
		t.Fatalf("remove: %s", r.stdout)
	}
	for _, gone := range []string{"legal", "ind+eng", "trigram", "embed-w", `"ocr"`} {
		if strings.Contains(r.stdout, gone) {
			t.Fatalf("remove: the document still holds %s: %s", gone, r.stdout)
		}
	}
	text := d.configBytes()
	for _, gone := range []string{"legal", "ind+eng", "trigram", "embed-w"} {
		if strings.Contains(text, gone) {
			t.Fatalf("remove: the file still holds %s:\n%s", gone, text)
		}
	}
	// The global sections are as they were through all of it.
	wantGlobalSearch(t, d.rawConfig()["search"])
	if got, _ := fileOCR(t, d.cfgPath); !reflect.DeepEqual(got, map[string]any{"language": "deu"}) {
		t.Fatalf("the global ocr section: %v", got)
	}
	// The folder added again starts without settings.
	r = d.run("workspace", "add", "work", work, "--json")
	wantStatus(t, r, exitOK)
	ws, _ = listed(r)
	if !reflect.DeepEqual(ws["work"], plain("work", work)) {
		t.Fatalf("add after remove: %s", r.stdout)
	}

	// A failed change lists the workspaces as they are, with their settings.
	r = d.run("workspace", "use", "ghost", "--json")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	found := false
	for _, w := range doc["workspaces"].([]any) {
		found = found || reflect.DeepEqual(w, wantDefault)
	}
	if !found {
		t.Fatalf("a failed change: %s", r.stdout)
	}

	// The settings are edited in the file: there is no subcommand for them.
	before = d.configStamp()
	for _, args := range [][]string{
		{"workspace", "settings"}, {"workspace", "settings", "default"}, {"workspace", "set", "default", "--tokenizer", "trigram"},
		{"workspace", "search", "default"}, {"workspace", "ocr", "default", "ind"}, {"workspace", "settings", "--json"},
		{"workspace", "use", "default", "--tokenizer", "trigram"}, {"workspace", "add", "x", fresh, "--ocr-language", "ind"},
	} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		if wantsJSON(args) {
			if doc, _ := document(t, r.stdout); doc["ok"] != false || doc["error"] == "" {
				t.Fatalf("%q: %s", args, r.stdout)
			}
		}
	}
	d.sameStamp(before)
}

// The text form of workspace list names the workspaces and their folders as
// before; the settings do not change it.
func TestWorkspaceSettingsListText(t *testing.T) {
	d, work := overrideDesk(t)
	before := d.configStamp()
	r := d.run("workspace", "list")
	wantStatus(t, r, exitOK)
	want := "* default  " + d.notes + "\n" +
		"  work     " + work + "\n" +
		"  plain    " + filepath.Join(d.base, "home", "plain") + "\n" +
		"  hollow   " + filepath.Join(d.base, "home", "hollow") + "\n" +
		"  blank    " + filepath.Join(d.base, "home", "blank") + "\n"
	if r.stdout != want || r.stderr != "" {
		t.Fatalf("%q\nwant\n%q\n%q", r.stdout, want, r.stderr)
	}
	d.sameStamp(before)
}
