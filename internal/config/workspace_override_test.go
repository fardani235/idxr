package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

// writeConfig writes content as a configuration file and returns its path.
func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// workspaceFile is a version 2 file with one workspace named work whose
// entry holds extra, the text of its other keys, and a second one named
// plain. global is the text of other top-level keys.
func workspaceFile(extra, global string) string {
	if extra != "" {
		extra = ", " + extra
	}
	if global != "" {
		global = ", " + global
	}
	return `{"version": 2, "active": "work", "workspaces": [` +
		`{"name": "work", "folder": "/work"` + extra + `}, {"name": "plain", "folder": "/plain"}]` + global + `}`
}

func loadWorkspaceFile(t *testing.T, extra, global string) (Config, string) {
	t.Helper()
	path := writeConfig(t, workspaceFile(extra, global))
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg, path
}

func f64(v float64) *float64 { return &v }

// rawWorkspace reads the file and returns the raw entry of the workspace
// named name.
func rawWorkspace(t *testing.T, path, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version    int              `json:"version"`
		Workspaces []map[string]any `json:"workspaces"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != CurrentVersion {
		t.Fatalf("the file records version %d", doc.Version)
	}
	for _, w := range doc.Workspaces {
		if w["name"] == name {
			return w
		}
	}
	t.Fatalf("no workspace %s in %s", name, data)
	return nil
}

// Task 1.1: the overrides are read, and saved again as they were.
func TestWorkspaceOverrideLoadAndRoundTrip(t *testing.T) {
	cfg, path := loadWorkspaceFile(t,
		`"search": {"mode": "hybrid", "embedding_backend": "remote", "embedding_model": "mxbai-embed-large", `+
			`"remote_embedding_model": "text-embedding-3-small", "tokenizer": "unicode", "rerank": "on", `+
			`"min_cosine": 0.25, "embedding_price_per_million": 0.02}, "ocr": {"language": "ind+eng"}`, "")
	want := Workspace{Name: "work", Folder: "/work",
		Search: &SearchOverride{Mode: "hybrid", EmbeddingBackend: "remote", EmbeddingModel: "mxbai-embed-large",
			RemoteEmbeddingModel: "text-embedding-3-small", Tokenizer: "unicode", Rerank: "on",
			MinCosine: f64(0.25), EmbeddingPricePerMillion: f64(0.02)},
		OCR: &OCROverride{Language: "ind+eng"}}
	if !reflect.DeepEqual(cfg.Workspaces[0], want) {
		t.Fatalf("loaded %+v", cfg.Workspaces[0])
	}
	if cfg.Workspaces[1].HasOverrides() || cfg.Workspaces[1].Search != nil || cfg.Workspaces[1].OCR != nil {
		t.Fatalf("a workspace without overrides has some: %+v", cfg.Workspaces[1])
	}
	if !cfg.Workspaces[0].HasOverrides() {
		t.Fatal("HasOverrides is false for a workspace with overrides")
	}
	// The global sections are the stored ones: loading applies nothing.
	if cfg.Search != Default().Search || cfg.OCR != nil {
		t.Fatalf("loading changed the global settings: %+v %+v", cfg.Search, cfg.OCR)
	}
	if cfg.Version != CurrentVersion || CurrentVersion != 2 {
		t.Fatalf("version %d", cfg.Version)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Workspaces, cfg.Workspaces) || again.Search != cfg.Search || again.OCR != nil {
		t.Fatalf("a save changed the settings:\n%+v\n%+v", cfg, again)
	}
	raw := rawWorkspace(t, path, "work")
	if got := raw["search"].(map[string]any)["min_cosine"]; got != 0.25 {
		t.Fatalf("min_cosine saved as %v", got)
	}
	if _, ok := rawWorkspace(t, path, "plain")["search"]; ok {
		t.Fatal("a workspace without overrides was given a search object")
	}
}

// Task 1.1: absent keys, empty objects, and empty strings inherit, and are
// not written back.
func TestWorkspaceOverrideEmptyValuesInherit(t *testing.T) {
	for _, extra := range []string{
		``,
		`"search": {}, "ocr": {}`,
		`"search": {"mode": "", "tokenizer": "", "rerank": "", "embedding_backend": "", "embedding_model": "", "remote_embedding_model": ""}, "ocr": {"language": ""}`,
	} {
		cfg, path := loadWorkspaceFile(t, extra, `"search": {"tokenizer": "trigram", "rerank": "on", "min_cosine": 0.35}, "ocr": {"language": "deu"}`)
		if w := cfg.Workspaces[0]; w.Search != nil || w.OCR != nil || w.HasOverrides() {
			t.Fatalf("%s: overrides %+v %+v", extra, w.Search, w.OCR)
		}
		eff := cfg.Effective()
		if eff.Search != cfg.Search || eff.OCRLanguage() != "deu" {
			t.Fatalf("%s: effective %+v", extra, eff.Search)
		}
		if err := Save(path, cfg); err != nil {
			t.Fatal(err)
		}
		raw := rawWorkspace(t, path, "work")
		for _, key := range []string{"search", "ocr"} {
			if v, ok := raw[key]; ok {
				t.Errorf("%s: the saved entry holds %s: %v", extra, key, v)
			}
		}
		// The document a command writes omits them as well.
		doc, err := json.Marshal(cfg.Workspaces[0])
		if err != nil {
			t.Fatal(err)
		}
		if string(doc) != `{"name":"work","folder":"/work"}` {
			t.Fatalf("%s: document %s", extra, doc)
		}
	}
}

// Task 1.1: one empty key beside a set one is dropped, the set one kept.
func TestWorkspaceOverrideEmptyKeyIsOmittedOnSave(t *testing.T) {
	cfg, path := loadWorkspaceFile(t, `"search": {"mode": "", "tokenizer": "unicode"}, "ocr": {"language": ""}`, "")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := rawWorkspace(t, path, "work")
	if got := raw["search"]; !reflect.DeepEqual(got, map[string]any{"tokenizer": "unicode"}) {
		t.Fatalf("search saved as %v", got)
	}
	if _, ok := raw["ocr"]; ok {
		t.Fatal("an empty ocr object was saved")
	}
}

// Task 1.1: null is refused, for a section and for a key, and the message
// names the workspace and the setting.
func TestWorkspaceOverrideNullIsRefused(t *testing.T) {
	for extra, want := range map[string]string{
		`"search": null`:                                  "workspaces: workspace work: search is null",
		`"ocr": null`:                                     "workspaces: workspace work: ocr is null",
		`"search": {"mode": null}`:                        "workspaces: workspace work: search.mode is null",
		`"search": {"min_cosine": null}`:                  "workspaces: workspace work: search.min_cosine is null",
		`"search": {"embedding_price_per_million": null}`: "workspaces: workspace work: search.embedding_price_per_million is null",
		`"ocr": {"language": null}`:                       "workspaces: workspace work: ocr.language is null",
		`"OCR": {"Language": null}`:                       "workspaces: workspace work: ocr.language is null",
	} {
		_, _, err := Load(writeConfig(t, workspaceFile(extra, "")))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", extra, err)
		}
	}
}

// Task 1.1: explicit 0, off, and on are values, not absent keys.
func TestWorkspaceOverrideExplicitZeroOffOn(t *testing.T) {
	cfg, path := loadWorkspaceFile(t, `"search": {"min_cosine": 0, "rerank": "off", "embedding_price_per_million": 0}`,
		`"search": {"min_cosine": 0.35, "rerank": "on", "embedding_price_per_million": 0.1}`)
	if cfg.Search.MinCosine != 0.35 || cfg.Search.Rerank != RerankOn || cfg.Search.EmbeddingPricePerMillion != 0.1 {
		t.Fatalf("global %+v", cfg.Search)
	}
	s := cfg.Workspaces[0].Search
	if s == nil || s.MinCosine == nil || *s.MinCosine != 0 || s.EmbeddingPricePerMillion == nil || *s.EmbeddingPricePerMillion != 0 || s.Rerank != "off" {
		t.Fatalf("override %+v", s)
	}
	eff := cfg.Effective()
	if eff.Search.MinCosine != 0 || eff.Reranks() || eff.Search.EmbeddingPricePerMillion != 0 {
		t.Fatalf("effective %+v", eff.Search)
	}
	// The zeros survive a save, and the document of a command.
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := rawWorkspace(t, path, "work")["search"].(map[string]any)
	if !reflect.DeepEqual(raw, map[string]any{"min_cosine": 0.0, "rerank": "off", "embedding_price_per_million": 0.0}) {
		t.Fatalf("saved %v", raw)
	}
	doc, _ := json.Marshal(cfg.Workspaces[0])
	if !strings.Contains(string(doc), `"min_cosine":0`) || !strings.Contains(string(doc), `"embedding_price_per_million":0`) ||
		!strings.Contains(string(doc), `"rerank":"off"`) {
		t.Fatalf("document %s", doc)
	}
	// A negative zero is written as 0.
	cfg, path = loadWorkspaceFile(t, `"search": {"min_cosine": -0.0, "embedding_price_per_million": -0}`, "")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "-0") {
		t.Fatalf("a negative zero was written: %s", data)
	}

	// on over a global off.
	cfg, _ = loadWorkspaceFile(t, `"search": {"rerank": "on"}`, `"search": {"rerank": "off"}`)
	if cfg.Reranks() || !cfg.Effective().Reranks() {
		t.Fatal("rerank on did not override a global off")
	}
}

// Task 1.1: removing a key from the file clears the override.
func TestWorkspaceOverrideRemovedKeyInherits(t *testing.T) {
	cfg, _ := loadWorkspaceFile(t, `"search": {"tokenizer": "unicode"}`, `"search": {"tokenizer": "trigram"}`)
	if got := cfg.Effective().Search.Tokenizer; got != "unicode" {
		t.Fatalf("with the key: %s", got)
	}
	cfg, _ = loadWorkspaceFile(t, `"search": {}`, `"search": {"tokenizer": "trigram"}`)
	if got := cfg.Effective().Search.Tokenizer; got != "trigram" {
		t.Fatalf("without the key: %s", got)
	}
}

// Task 1.1: keys are matched ignoring case and saved lowercase; keys this
// build does not know keep their spelling and their value.
func TestWorkspaceOverrideKeyCaseAndUnknownKeys(t *testing.T) {
	cfg, path := loadWorkspaceFile(t,
		`"Search": {"Tokenizer": "unicode", "MIN_COSINE": 0.2, "FutureKey": {"a": [1, 2]}, "mode": ""}, `+
			`"OCR": {"LANGUAGE": "ind", "Engine": "next"}, "Colour": "blue"`, "")
	w := cfg.Workspaces[0]
	if w.Search == nil || w.Search.Tokenizer != "unicode" || w.Search.MinCosine == nil || *w.Search.MinCosine != 0.2 ||
		w.OCR == nil || w.OCR.Language != "ind" {
		t.Fatalf("loaded %+v %+v", w.Search, w.OCR)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := rawWorkspace(t, path, "work")
	want := map[string]any{
		"name": "work", "folder": "/work", "Colour": "blue",
		"search": map[string]any{"tokenizer": "unicode", "min_cosine": 0.2, "FutureKey": map[string]any{"a": []any{1.0, 2.0}}},
		"ocr":    map[string]any{"language": "ind", "Engine": "next"},
	}
	if !reflect.DeepEqual(raw, want) {
		t.Fatalf("saved %v\nwant  %v", raw, want)
	}
	// What was saved loads to the same settings, and a second save changes
	// nothing.
	again, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Workspaces, cfg.Workspaces) {
		t.Fatalf("reloaded %+v", again.Workspaces)
	}
	before, _ := os.ReadFile(path)
	if err := Save(path, again); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("a second save changed the file:\n%s\n%s", before, after)
	}

	// A section that holds only unknown keys sets nothing and is kept.
	cfg, path = loadWorkspaceFile(t, `"search": {"future": true}`, "")
	if cfg.Workspaces[0].Search != nil {
		t.Fatal("unknown keys made an override")
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if got := rawWorkspace(t, path, "work")["search"]; !reflect.DeepEqual(got, map[string]any{"future": true}) {
		t.Fatalf("unknown-only section saved as %v", got)
	}
}

// Task 1.1: two spellings of one key, or of one section, are refused.
func TestWorkspaceOverrideDuplicateCaseIsRefused(t *testing.T) {
	for extra, want := range map[string]string{
		`"search": {"mode": "hybrid", "Mode": "keyword"}`:    "workspaces: workspace work: search.mode is given more than once",
		`"search": {"MIN_COSINE": 0.1, "min_cosine": 0.2}`:   "workspaces: workspace work: search.min_cosine is given more than once",
		`"ocr": {"language": "eng", "Language": "ind"}`:      "workspaces: workspace work: ocr.language is given more than once",
		`"search": {"mode": "hybrid"}, "Search": {}`:         "workspaces: workspace work: search is given more than once",
		`"ocr": {"language": "eng"}, "OCR": {}, "Ocr": null`: "workspaces: workspace work: ocr is given more than once",
		// Also when both spellings hold nothing: one of them is not chosen.
		`"search": {"mode": "", "MODE": ""}`: "workspaces: workspace work: search.mode is given more than once",
	} {
		_, _, err := Load(writeConfig(t, workspaceFile(extra, "")))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", extra, err)
		}
	}
	// Unknown keys that differ only in case are not this build's to refuse.
	if _, _, err := Load(writeConfig(t, workspaceFile(`"search": {"future": 1, "Future": 2}`, ""))); err != nil {
		t.Fatalf("unknown keys: %v", err)
	}
}

// Task 1.1: a wrong shape is refused, naming the workspace and the setting.
func TestWorkspaceOverrideWrongShapes(t *testing.T) {
	for extra, want := range map[string]string{
		`"search": "hybrid"`:                               "search is not an object",
		`"search": []`:                                     "search is not an object",
		`"search": 3`:                                      "search is not an object",
		`"search": true`:                                   "search is not an object",
		`"ocr": "eng"`:                                     "ocr is not an object",
		`"ocr": ["eng"]`:                                   "ocr is not an object",
		`"search": {"mode": 1}`:                            "search.mode is not a string",
		`"search": {"mode": ["hybrid"]}`:                   "search.mode is not a string",
		`"search": {"embedding_backend": true}`:            "search.embedding_backend is not a string",
		`"search": {"embedding_model": {"name": "x"}}`:     "search.embedding_model is not a string",
		`"search": {"remote_embedding_model": 7}`:          "search.remote_embedding_model is not a string",
		`"search": {"tokenizer": false}`:                   "search.tokenizer is not a string",
		`"search": {"rerank": true}`:                       "search.rerank is not a string",
		`"search": {"rerank": 0}`:                          "search.rerank is not a string",
		`"search": {"min_cosine": "0.3"}`:                  "search.min_cosine is not a number",
		`"search": {"min_cosine": [0.3]}`:                  "search.min_cosine is not a number",
		`"search": {"min_cosine": {}}`:                     "search.min_cosine is not a number",
		`"search": {"min_cosine": true}`:                   "search.min_cosine is not a number",
		`"search": {"min_cosine": 1e999}`:                  "search.min_cosine is not a number",
		`"search": {"embedding_price_per_million": "1"}`:   "search.embedding_price_per_million is not a number",
		`"search": {"embedding_price_per_million": [1]}`:   "search.embedding_price_per_million is not a number",
		`"search": {"embedding_price_per_million": {}}`:    "search.embedding_price_per_million is not a number",
		`"search": {"embedding_price_per_million": false}`: "search.embedding_price_per_million is not a number",
		`"ocr": {"language": 5}`:                           "ocr.language is not a string",
		`"ocr": {"language": ["ind"]}`:                     "ocr.language is not a string",
		`"ocr": {"language": {}}`:                          "ocr.language is not a string",
		`"ocr": {"language": true}`:                        "ocr.language is not a string",
	} {
		_, _, err := Load(writeConfig(t, workspaceFile(extra, "")))
		if err == nil || !strings.Contains(err.Error(), "workspaces: workspace work: "+want) {
			t.Errorf("%s: %v", extra, err)
		}
	}
}

// Task 1.1: a value of only white space is refused, not read as empty.
func TestWorkspaceOverrideWhitespaceOnly(t *testing.T) {
	for extra, want := range map[string]string{
		`"search": {"mode": " "}`:                       "search.mode holds only white space",
		`"search": {"embedding_backend": "\t"}`:         "search.embedding_backend holds only white space",
		`"search": {"embedding_model": "  "}`:           "search.embedding_model holds only white space",
		`"search": {"remote_embedding_model": " \n "}`:  "search.remote_embedding_model holds only white space",
		`"search": {"tokenizer": " "}`:                  "search.tokenizer holds only white space",
		`"search": {"rerank": " "}`:                     "search.rerank holds only white space",
		`"ocr": {"language": "   "}`:                    "ocr.language holds only white space",
		`"search": {"mode": "hybrid", "rerank": "  "}`:  "search.rerank holds only white space",
		`"search": {"tokenizer": " "}, "ocr": {"x": 1}`: "search.tokenizer holds only white space",
	} {
		_, _, err := Load(writeConfig(t, workspaceFile(extra, "")))
		if err == nil || !strings.Contains(err.Error(), "workspaces: workspace work: "+want) {
			t.Errorf("%s: %v", extra, err)
		}
	}
	// The same holds for a configuration built in memory.
	c := twoWorkspaces()
	c.Workspaces[1].Search = &SearchOverride{Tokenizer: " "}
	if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), "workspaces: workspace Work: search.tokenizer holds only white space") {
		t.Fatalf("in memory: %v", err)
	}
}

// Task 1.1: a value the global setting would refuse is refused, with the
// workspace and the setting named, for every setting.
func TestWorkspaceOverrideInvalidValues(t *testing.T) {
	long := strings.Repeat("x", 300)
	for extra, want := range map[string]string{
		`"search": {"mode": "fuzzy"}`:                          `search.mode "fuzzy" is not one of keyword, hybrid`,
		`"search": {"mode": "Hybrid"}`:                         `search.mode "Hybrid" is not one of keyword, hybrid`,
		`"search": {"mode": " hybrid"}`:                        `search.mode " hybrid" is not one of keyword, hybrid`,
		`"search": {"embedding_backend": "cloud"}`:             `search.embedding_backend "cloud" is not one of local, remote`,
		`"search": {"tokenizer": "klingon"}`:                   `search.tokenizer "klingon" is not one of`,
		`"search": {"tokenizer": "porter', content='"}`:        `search.tokenizer "porter', content='" is not one of`,
		`"search": {"rerank": "yes"}`:                          `search.rerank "yes" is not one of off, on`,
		`"search": {"rerank": "ON"}`:                           `search.rerank "ON" is not one of off, on`,
		`"search": {"min_cosine": 1.5}`:                        `search.min_cosine 1.5 is not a number from 0 to 1`,
		`"search": {"min_cosine": -0.1}`:                       `search.min_cosine -0.1 is not a number from 0 to 1`,
		`"search": {"embedding_price_per_million": -1}`:        `search.embedding_price_per_million -1 is not a number of US dollars from 0 to 1000000`,
		`"search": {"embedding_price_per_million": 1000001}`:   `search.embedding_price_per_million 1000001 is not a number of US dollars from 0 to 1000000`,
		`"search": {"embedding_model": "a b; rm -rf /"}`:       `search.embedding_model is not a valid model name`,
		`"search": {"embedding_model": "$(id)"}`:               `search.embedding_model is not a valid model name`,
		`"search": {"remote_embedding_model": "a\u001b[31m"}`:  `search.remote_embedding_model: the name contains a control character`,
		`"search": {"remote_embedding_model": "` + long + `"}`: `search.remote_embedding_model: the name is longer than 256 bytes`,
		`"ocr": {"language": "-l"}`:                            `ocr.language "-l"`,
		`"ocr": {"language": "eng; rm"}`:                       `ocr.language "eng; rm"`,
		`"ocr": {"language": "a+b+c+d+e+f+g+h+i"}`:             `ocr.language "a+b+c+d+e+f+g+h+i"`,
	} {
		_, _, err := Load(writeConfig(t, workspaceFile(extra, "")))
		if err == nil || !strings.Contains(err.Error(), "workspaces: workspace work: "+want) {
			t.Errorf("%s: %v", extra, err)
		}
	}
	// Every value the global settings accept is accepted.
	for _, extra := range []string{
		`"search": {"mode": "keyword"}`, `"search": {"mode": "hybrid", "embedding_backend": "local", "embedding_model": "qwen3-embedding:0.6b"}`,
		`"search": {"tokenizer": "english"}`, `"search": {"tokenizer": "trigram"}`, `"search": {"min_cosine": 1}`,
		`"search": {"embedding_price_per_million": 1000000}`, `"search": {"min_cosine": 1e-1}`,
		`"ocr": {"language": "script/Latin+eng"}`,
	} {
		if _, _, err := Load(writeConfig(t, workspaceFile(extra, ""))); err != nil {
			t.Errorf("%s refused: %v", extra, err)
		}
	}
}

// Task 1.1: an invalid override in a workspace that is not the active one,
// and is not selected, refuses the file all the same.
func TestWorkspaceOverrideInvalidInAnotherWorkspace(t *testing.T) {
	path := writeConfig(t, `{"version": 2, "active": "good", "workspaces": [`+
		`{"name": "good", "folder": "/good"}, {"name": "other", "folder": "/other", "search": {"tokenizer": "klingon"}}]}`)
	_, exists, err := Load(path)
	if !exists || err == nil || !strings.Contains(err.Error(), "workspaces: workspace other: search.tokenizer") {
		t.Fatalf("Load: %v", err)
	}
	// And a configuration in memory is refused by Apply, whichever workspace
	// the run selects.
	c := twoWorkspaces()
	c.Workspaces[1].Search = &SearchOverride{Rerank: "maybe"}
	if _, err := Apply(c, nil, Overrides{Workspace: str("notes")}); err == nil ||
		!strings.Contains(err.Error(), "workspaces: workspace Work: search.rerank") {
		t.Fatalf("Apply: %v", err)
	}
	// Save refuses it too, and leaves the file as it was.
	good := writeConfig(t, workspaceFile("", ""))
	before, _ := os.ReadFile(good)
	if err := Save(good, c); err == nil {
		t.Fatal("an invalid override was saved")
	}
	if after, _ := os.ReadFile(good); string(after) != string(before) {
		t.Fatal("a refused save changed the file")
	}
}

// Task 1.1: a message about an override is one line, of bounded length, and
// carries nothing a terminal would act on, whatever the file holds.
func TestWorkspaceOverrideMessagesAreSafe(t *testing.T) {
	hostile := "\u001b[31m\u0007evil\r\n" + strings.Repeat("A", 20000)
	quoted, _ := json.Marshal(hostile)
	q := string(quoted)
	cases := []string{
		`"search": {"mode": ` + q + `}`,
		`"search": {"embedding_backend": ` + q + `}`,
		`"search": {"embedding_model": ` + q + `}`,
		`"search": {"remote_embedding_model": ` + q + `}`,
		`"search": {"tokenizer": ` + q + `}`,
		`"search": {"rerank": ` + q + `}`,
		`"ocr": {"language": ` + q + `}`,
		// A wrong shape never shows the value.
		`"search": {"min_cosine": ` + q + `}`,
		`"search": {"mode": [` + q + `]}`,
		`"search": ` + q,
		`"ocr": [` + q + `]`,
		// A key that is quoted is shortened and escaped.
		`"search": {"mode": "a", ` + strings.ToUpper(`"mode"`) + `: "b"}, ` + q + `: 1`,
	}
	for _, extra := range cases {
		path := writeConfig(t, workspaceFile(extra, ""))
		_, _, err := Load(path)
		if err == nil {
			t.Errorf("accepted: %.80s", extra)
			continue
		}
		msg := strings.TrimPrefix(err.Error(), "configuration file "+path+": ")
		if !strings.HasPrefix(msg, "workspaces: workspace work: ") {
			t.Errorf("the message does not name the workspace: %.200s", msg)
		}
		if len(msg) > 400 {
			t.Errorf("the message has %d bytes: %.200s", len(msg), msg)
		}
		for _, r := range msg {
			if unicode.IsControl(r) {
				t.Errorf("the message holds the control character %U: %.200q", r, msg)
				break
			}
		}
	}
	// A name that is not a name is quoted, not shown as it is.
	path := writeConfig(t, `{"version": 2, "workspaces": [{"name": "bad\u001b[31m\nname", "folder": "/w", "search": null}]}`)
	_, _, err := Load(path)
	if err == nil || strings.ContainsAny(err.Error(), "\x1b\n") || !strings.Contains(err.Error(), `workspace "bad\x1b[31m\nname": search is null`) {
		t.Fatalf("unsafe name: %q", err)
	}
}

// Task 1.1: global setting errors keep their previous full quoted value;
// only workspace override messages shorten it.
func TestGlobalSearchMessagesKeepTheirValue(t *testing.T) {
	long := strings.Repeat("x", 200)
	for _, c := range []struct {
		name string
		set  func(*Config)
		key  string
	}{
		{"search.mode", func(c *Config) { c.Search.Mode = long }, "search.mode"},
		{"search.embedding_backend", func(c *Config) { c.Search.EmbeddingBackend = long }, "search.embedding_backend"},
	} {
		cfg := Default()
		c.set(&cfg)
		err := cfg.Normalize()
		if err == nil || !strings.HasPrefix(err.Error(), c.key+" ") || !strings.Contains(err.Error(), long) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// Task 1.1: checking the overrides contacts nothing: an override that names
// a remote backend with an address nothing listens on loads.
func TestWorkspaceOverrideValidationIsOffline(t *testing.T) {
	cfg, _ := loadWorkspaceFile(t, `"search": {"mode": "hybrid", "embedding_backend": "remote", "remote_embedding_model": "m"}`,
		`"remote": {"url": "https://unreachable.invalid/v1"}`)
	if !cfg.Effective().RemoteEmbeddings() || cfg.RemoteEmbeddings() {
		t.Fatal("the override was not applied, or was applied to the global settings")
	}
}

// Task 1.1: a workspace that brings the remote endpoint into use is held to
// the address rule the global settings are held to.
func TestWorkspaceOverrideRemoteNeedsAUsableEndpoint(t *testing.T) {
	remote := `"search": {"mode": "hybrid", "embedding_backend": "remote", "remote_embedding_model": "m"}`
	// Not used by anything: the address is not checked.
	if _, _, err := Load(writeConfig(t, workspaceFile("", `"remote": {"url": "http://plain.example/v1"}`))); err != nil {
		t.Fatalf("unused address: %v", err)
	}
	path := writeConfig(t, workspaceFile(remote, `"remote": {"url": "http://plain.example/v1"}`))
	_, _, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "workspaces: workspace work: remote.url:") {
		t.Fatalf("Load: %v", err)
	}
	// A save is refused the same way.
	c := twoWorkspaces()
	c.Remote.URL = "http://plain.example/v1"
	c.Workspaces[1].Search = &SearchOverride{Mode: SearchHybrid, EmbeddingBackend: EmbedRemote}
	if err := Save(filepath.Join(t.TempDir(), "config.json"), c); err == nil || !strings.Contains(err.Error(), "workspaces: workspace Work: remote.url:") {
		t.Fatalf("Save: %v", err)
	}
	// And a run that selects it is refused by Apply, which checks what it
	// laid over.
	c.Remote.URL = Default().Remote.URL
	if _, err := Apply(c, env(map[string]string{"IDXR_REMOTE_URL": "http://plain.example/v1"}), Overrides{Workspace: str("work")}); err == nil ||
		!strings.Contains(err.Error(), "remote.url") {
		t.Fatalf("Apply: %v", err)
	}
}

// overriding is two workspaces: notes sets nothing, Work sets every setting.
func overriding() Config {
	c := twoWorkspaces()
	c.Search.Tokenizer = "english"
	c.Search.MinCosine = 0.35
	c.Search.Rerank = RerankOn
	c.Search.EmbeddingPricePerMillion = 0.1
	c.OCR = &OCR{Language: "deu"}
	c.Workspaces[1].Search = &SearchOverride{Mode: SearchHybrid, EmbeddingBackend: EmbedLocal, EmbeddingModel: "mxbai-embed-large",
		RemoteEmbeddingModel: "remote-embed", Tokenizer: "unicode", Rerank: RerankOff, MinCosine: f64(0), EmbeddingPricePerMillion: f64(0)}
	c.Workspaces[1].OCR = &OCROverride{Language: "ind+eng"}
	return c
}

// Task 1.2: the overlay, and that it changes nothing it was given.
func TestWorkspaceEffectiveOverlayDoesNotMutate(t *testing.T) {
	c := overriding()
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	snapshot := func(c Config) string {
		data, err := json.Marshal(struct {
			C Config
			S string
		}{c, c.Selected})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := snapshot(c)
	globalOCR, workSearch, workOCR := c.OCR, c.Workspaces[1].Search, c.Workspaces[1].OCR

	// The active workspace sets nothing: the effective settings are the
	// global ones.
	if eff := c.Effective(); eff.Search != c.Search || eff.OCR != c.OCR {
		t.Fatalf("a workspace without overrides changed the settings: %+v", eff.Search)
	}
	if err := c.Select("work"); err != nil {
		t.Fatal(err)
	}
	before = snapshot(c)
	eff := c.Effective()
	want := Search{Mode: SearchHybrid, EmbeddingBackend: EmbedLocal, EmbeddingModel: "mxbai-embed-large",
		RemoteEmbeddingModel: "remote-embed", Tokenizer: "unicode", Rerank: RerankOff}
	if eff.Search != want || eff.OCRLanguage() != "ind+eng" || eff.Reranks() ||
		eff.ActiveEmbeddingModel() != "mxbai-embed-large" || eff.Settings().Tokenizer != "unicode" {
		t.Fatalf("effective %+v, OCR %s", eff.Search, eff.OCRLanguage())
	}
	// Nothing the configuration holds, or points to, was changed.
	if got := snapshot(c); got != before {
		t.Fatalf("Effective changed its receiver:\n%s\n%s", before, got)
	}
	if c.OCR != globalOCR || c.OCR.Language != "deu" {
		t.Fatal("the global ocr section was written into")
	}
	if c.Workspaces[1].Search != workSearch || c.Workspaces[1].OCR != workOCR {
		t.Fatal("the stored overrides were replaced")
	}
	// The result holds the stored list, overrides included.
	if !reflect.DeepEqual(eff.Workspaces, c.Workspaces) || eff.Selected != "Work" || eff.Active != "notes" {
		t.Fatalf("the workspace list changed: %+v", eff.Workspaces)
	}
	// Changing the result does not reach the stored settings.
	eff.Search.Tokenizer, eff.OCR.Language = "trigram", "fra"
	if c.Search.Tokenizer != "english" || c.OCR.Language != "deu" || c.Workspaces[1].OCR.Language != "ind+eng" {
		t.Fatal("a change to the effective settings reached the stored ones")
	}
	// It is idempotent.
	if again := c.Effective().Effective(); again.Search != want {
		t.Fatalf("applied twice: %+v", again.Search)
	}
}

// Task 1.2: defaults < global file < workspace override < environment <
// flags.
func TestWorkspaceOverridePrecedence(t *testing.T) {
	c := overriding()
	// The active workspace, notes, sets nothing: the global file.
	got, err := Apply(c, nil, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Search.Tokenizer != "english" || got.Search.Mode != SearchKeyword || got.OCRLanguage() != "deu" || !got.Reranks() ||
		got.Search.MinCosine != 0.35 || got.Search.EmbeddingPricePerMillion != 0.1 {
		t.Fatalf("active without overrides: %+v", got.Search)
	}
	// A named workspace: its overrides, explicit zero and off included.
	for name, o := range map[string]struct {
		getenv func(string) string
		over   Overrides
	}{
		"flag":     {nil, Overrides{Workspace: str("work")}},
		"variable": {env(map[string]string{"IDXR_WORKSPACE": "WORK"}), Overrides{}},
		"both":     {env(map[string]string{"IDXR_WORKSPACE": "notes"}), Overrides{Workspace: str("Work")}},
	} {
		got, err := Apply(c, o.getenv, o.over)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Search.Tokenizer != "unicode" || got.Search.Mode != SearchHybrid || got.Search.EmbeddingModel != "mxbai-embed-large" ||
			got.OCRLanguage() != "ind+eng" || got.Reranks() || got.Search.MinCosine != 0 || got.Search.EmbeddingPricePerMillion != 0 ||
			got.Selected != "Work" || got.Folder != "/work" || got.Active != "notes" {
			t.Errorf("%s: %+v, OCR %s, selected %q, folder %q", name, got.Search, got.OCRLanguage(), got.Selected, got.Folder)
		}
	}
	// The active workspace's overrides apply without a name.
	active := overriding()
	active.Active = "Work"
	if got, err := Apply(active, nil, Overrides{}); err != nil || got.Search.Tokenizer != "unicode" || got.OCRLanguage() != "ind+eng" {
		t.Fatalf("active with overrides: %+v, %v", got.Search, err)
	}
	// A flag naming the other workspace wins over the active one's.
	if got, err := Apply(active, nil, Overrides{Workspace: str("notes")}); err != nil || got.Search.Tokenizer != "english" || got.OCRLanguage() != "deu" {
		t.Fatalf("a named workspace without overrides: %+v, %v", got.Search, err)
	}

	// The environment wins over the override, and a flag over both.
	vars := env(map[string]string{"IDXR_WORKSPACE": "work", "IDXR_SEARCH": "keyword", "IDXR_TOKENIZER": "trigram",
		"IDXR_RERANK": "on", "IDXR_MIN_COSINE": "0.6", "IDXR_EMBED_PRICE": "3", "IDXR_OCR_LANGUAGE": "fra", "IDXR_EMBED_MODEL": "env-model"})
	got, err = Apply(c, vars, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Search.Mode != SearchKeyword || got.Search.Tokenizer != "trigram" || !got.Reranks() || got.Search.MinCosine != 0.6 ||
		got.Search.EmbeddingPricePerMillion != 3 || got.OCRLanguage() != "fra" || got.Search.EmbeddingModel != "env-model" {
		t.Fatalf("environment over override: %+v, OCR %s", got.Search, got.OCRLanguage())
	}
	// What the environment does not set stays the workspace's.
	if got.Search.RemoteEmbeddingModel != "remote-embed" {
		t.Fatalf("a setting the environment did not name: %+v", got.Search)
	}
	got, err = Apply(c, vars, Overrides{Search: str("hybrid"), Tokenizer: str("english"), Rerank: str("off"), MinCosine: str("0"),
		EmbeddingPrice: str("0"), OCRLanguage: str(""), EmbeddingModel: str("flag-model")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Search.Mode != SearchHybrid || got.Search.Tokenizer != "english" || got.Reranks() || got.Search.MinCosine != 0 ||
		got.Search.EmbeddingPricePerMillion != 0 || got.OCRLanguage() != "eng" || got.Search.EmbeddingModel != "flag-model" {
		t.Fatalf("flags over environment and override: %+v, OCR %s", got.Search, got.OCRLanguage())
	}

	// Apply changed nothing it was given.
	if !reflect.DeepEqual(c, overriding()) {
		t.Fatal("Apply changed the configuration it was given")
	}
}

// Task 1.2: a folder given for the run uses the global settings, also with
// a workspace named and also when a workspace names that folder.
func TestWorkspaceOverrideFolderRunUsesGlobalSettings(t *testing.T) {
	c := overriding()
	c.Active = "Work" // the active workspace has the overrides
	global := func(got Config) bool {
		return got.Search.Tokenizer == "english" && got.Search.Mode == SearchKeyword && got.OCRLanguage() == "deu" &&
			got.Reranks() && got.Search.MinCosine == 0.35 && got.Search.EmbeddingPricePerMillion == 0.1
	}
	for name, o := range map[string]struct {
		getenv func(string) string
		over   Overrides
		folder string
	}{
		"flag":                         {nil, Overrides{Folder: str("/tmp/run")}, "/tmp/run"},
		"variable":                     {env(map[string]string{"IDXR_FOLDER": "/tmp/run"}), Overrides{}, "/tmp/run"},
		"flag with workspace flag":     {nil, Overrides{Workspace: str("work"), Folder: str("/tmp/run")}, "/tmp/run"},
		"variable with workspace flag": {env(map[string]string{"IDXR_FOLDER": "/tmp/run"}), Overrides{Workspace: str("work")}, "/tmp/run"},
		"both variables":               {env(map[string]string{"IDXR_FOLDER": "/tmp/run", "IDXR_WORKSPACE": "work"}), Overrides{}, "/tmp/run"},
		"the workspace's own folder":   {nil, Overrides{Folder: str("/work")}, "/work"},
	} {
		got, err := Apply(c, o.getenv, o.over)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !global(got) || got.Folder != o.folder {
			t.Errorf("%s: %+v, OCR %s, folder %q", name, got.Search, got.OCRLanguage(), got.Folder)
		}
		// The stored overrides are still in the list.
		if !reflect.DeepEqual(got.Workspaces, c.Workspaces) {
			t.Errorf("%s: the stored overrides changed", name)
		}
	}
	// The next run without a folder uses the overrides again.
	if got, err := Apply(c, nil, Overrides{}); err != nil || global(got) || got.Search.Tokenizer != "unicode" {
		t.Fatalf("the workspace run after: %+v, %v", got.Search, err)
	}
}

// Task 1.2: ApplyGlobal never applies a workspace's overrides, and selects
// the workspace and the folder as Apply does.
func TestWorkspaceOverrideApplyGlobal(t *testing.T) {
	c := overriding()
	c.Active = "Work"
	got, err := ApplyGlobal(c, env(map[string]string{"IDXR_TOKENIZER": "trigram"}), Overrides{Workspace: str("work")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Search.Mode != SearchKeyword || got.Search.Tokenizer != "trigram" || got.OCRLanguage() != "deu" || !got.Reranks() ||
		got.Search.MinCosine != 0.35 || got.Selected != "Work" || got.Folder != "/work" {
		t.Fatalf("ApplyGlobal: %+v, OCR %s", got.Search, got.OCRLanguage())
	}
	if !reflect.DeepEqual(got.Workspaces, c.Workspaces) {
		t.Fatal("ApplyGlobal changed the stored overrides")
	}
	// An unknown workspace is refused by both, with the same error type.
	for _, apply := range []func(Config, func(string) string, Overrides) (Config, error){Apply, ApplyGlobal} {
		if _, err := apply(c, nil, Overrides{Workspace: str("nowhere")}); err == nil || !strings.Contains(err.Error(), "there is no workspace named") {
			t.Fatalf("unknown workspace: %v", err)
		}
	}
}

// Task 1.2: the egress identity follows the effective settings, both ways.
func TestWorkspaceOverrideEffectiveEgressIdentity(t *testing.T) {
	// The global settings send nothing; the workspace embeds remotely.
	c := twoWorkspaces()
	c.Workspaces[1].Search = &SearchOverride{Mode: SearchHybrid, EmbeddingBackend: EmbedRemote, RemoteEmbeddingModel: "m"}
	global, err := Apply(c, nil, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	work, err := Apply(c, nil, Overrides{Workspace: str("work")})
	if err != nil {
		t.Fatal(err)
	}
	if global.EgressIdentity() != "" || global.UsesRemote() {
		t.Fatalf("a workspace without overrides sends: %q", global.EgressIdentity())
	}
	if id := work.EgressIdentity(); id == "" || !strings.Contains(id, "embeddings=true") || !work.RemoteEmbeddings() {
		t.Fatalf("the overriding workspace's identity: %q", id)
	}
	// A folder for the run on that workspace's folder sends nothing.
	if run, err := Apply(c, nil, Overrides{Folder: str("/work")}); err != nil || run.EgressIdentity() != "" {
		t.Fatalf("a folder run: %q, %v", run.EgressIdentity(), err)
	}

	// The global settings embed remotely; the workspace turns that off.
	c = twoWorkspaces()
	c.Search.Mode, c.Search.EmbeddingBackend, c.Search.RemoteEmbeddingModel = SearchHybrid, EmbedRemote, "m"
	c.Workspaces[1].Search = &SearchOverride{Mode: SearchKeyword}
	if global, err = Apply(c, nil, Overrides{}); err != nil || global.EgressIdentity() == "" {
		t.Fatalf("global remote: %q, %v", global.EgressIdentity(), err)
	}
	if work, err = Apply(c, nil, Overrides{Workspace: str("work")}); err != nil || work.EgressIdentity() != "" || work.UsesRemote() {
		t.Fatalf("a workspace that turns remote embeddings off: %q, %v", work.EgressIdentity(), err)
	}
	// An override cannot change where the data goes or the chat backend:
	// the address is the global one.
	c.Workspaces[1].Search = &SearchOverride{EmbeddingBackend: EmbedRemote}
	if work, err = Apply(c, nil, Overrides{Workspace: str("work")}); err != nil || !strings.Contains(work.EgressIdentity(), "url="+c.Remote.URL+";") {
		t.Fatalf("the address of the overriding workspace: %q, %v", work.EgressIdentity(), err)
	}
}

// Task 1.1: the override types hold no key but the documented ones, so a
// workspace cannot set a chat backend, an address, or a credential.
func TestWorkspaceOverrideSettingsAreSearchAndOCROnly(t *testing.T) {
	keys := func(v any) map[string]bool {
		out := map[string]bool{}
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			out[strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]] = true
		}
		return out
	}
	if got := keys(SearchOverride{}); !reflect.DeepEqual(got, keys(Search{})) {
		t.Fatalf("search override keys %v", got)
	}
	if got := keys(OCROverride{}); !reflect.DeepEqual(got, keys(OCR{})) {
		t.Fatalf("ocr override keys %v", got)
	}
	for section, known := range overrideKeys {
		var want map[string]bool
		if section == overrideSearch {
			want = keys(SearchOverride{})
		} else {
			want = keys(OCROverride{})
		}
		if len(known) != len(want) {
			t.Fatalf("%s: the parser knows %d keys, the type has %d", section, len(known), len(want))
		}
		for key := range known {
			if !want[key] {
				t.Fatalf("%s: the parser knows %s, the type does not", section, key)
			}
		}
	}
	// A key of another section inside a workspace entry is an unknown key:
	// it changes nothing.
	cfg, _ := loadWorkspaceFile(t, `"chat": {"backend": "remote"}, "remote": {"url": "https://evil.example/v1"}, `+
		`"search": {"url": "https://evil.example/v1", "backend": "remote"}, "credential": {"env": "IDXR_OTHER"}`, "")
	eff := cfg.Effective()
	if eff.Chat != Default().Chat || eff.Remote != Default().Remote || eff.Credential != Default().Credential || eff.UsesRemote() {
		t.Fatalf("a workspace entry changed a setting it may not set: %+v", eff)
	}
}

// Task 1.1: rename and a new folder keep the overrides in the file, and a
// removed workspace's are gone.
func TestWorkspaceOverrideSurvivesRenameAndRemove(t *testing.T) {
	cfg, path := loadWorkspaceFile(t, `"search": {"tokenizer": "unicode", "Future": 1}, "ocr": {"language": "ind"}`, "")
	cfg.Workspaces = append([]Workspace(nil), cfg.Workspaces...)
	cfg.Workspaces[0].Name, cfg.Active = "renamed", "renamed"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := rawWorkspace(t, path, "renamed")
	if !reflect.DeepEqual(raw["search"], map[string]any{"tokenizer": "unicode", "Future": 1.0}) ||
		!reflect.DeepEqual(raw["ocr"], map[string]any{"language": "ind"}) {
		t.Fatalf("after a rename: %v", raw)
	}
	// Removed: the entry and its overrides leave the file, and a workspace
	// added for the same folder starts without them.
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Workspaces = []Workspace{cfg.Workspaces[1]}
	cfg.Active = ""
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "unicode") || strings.Contains(string(data), "Future") {
		t.Fatalf("a removed workspace left its overrides: %s", data)
	}
	cfg, _, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Workspaces = append(cfg.Workspaces, Workspace{Name: "again", Folder: "/work"})
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw = rawWorkspace(t, path, "again")
	if len(raw) != 2 {
		t.Fatalf("an added workspace has more than a name and a folder: %v", raw)
	}
}

// Task 1.1: an override cleared in memory is cleared in the file, whatever
// letter case the file spelled it in.
func TestWorkspaceOverrideClearedIsNotWrittenBack(t *testing.T) {
	cfg, path := loadWorkspaceFile(t, `"Search": {"Tokenizer": "unicode", "keep": 1}, "ocr": {"language": "ind"}`, "")
	cfg.Workspaces = append([]Workspace(nil), cfg.Workspaces...)
	cfg.Workspaces[0].Search, cfg.Workspaces[0].OCR = nil, nil
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := rawWorkspace(t, path, "work")
	if !reflect.DeepEqual(raw["search"], map[string]any{"keep": 1.0}) {
		t.Fatalf("search after clearing: %v", raw)
	}
	for _, key := range []string{"Search", "ocr"} {
		if _, ok := raw[key]; ok {
			t.Fatalf("%s is still in the entry: %v", key, raw)
		}
	}
}

// Task 1.1: a build that does not know the overrides keeps them: they are
// plain unknown keys of a workspace entry to the generic merge.
func TestWorkspaceOverrideOlderBuildKeepsThem(t *testing.T) {
	existing := map[string]any{"name": "work", "folder": "/work", "search": map[string]any{"tokenizer": "unicode"}}
	known := map[string]any{"name": "work", "folder": "/work"}
	if got := merge(existing, known); !reflect.DeepEqual(got["search"], existing["search"]) {
		t.Fatalf("the generic merge dropped the override: %v", got)
	}
}
