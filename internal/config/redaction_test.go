package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fileWith writes a version 2 configuration file whose redaction member is
// section, or that has none when section is empty, and returns its path.
func fileWith(t *testing.T, section string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "idxr", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	member := ""
	if section != "" {
		member = `, "redaction": ` + section
	}
	if err := os.WriteFile(path, []byte(`{"version": 2`+member+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// rawSection is the redaction member of the file at path, and whether it
// has one.
func rawSection(t *testing.T, path string) (any, bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	v, ok := doc["redaction"]
	return v, ok
}

// 2.1: the shapes that mean no pattern, and what a save writes for each.
func TestRedactionAllowShapesWithoutPatterns(t *testing.T) {
	cases := []struct {
		name, section string
		// set says the configuration holds the section after loading.
		set bool
	}{
		{"absent", ``, false},
		{"null", `null`, false},
		{"empty section", `{}`, true},
		{"null list", `{"allow": null}`, true},
		{"empty list", `{"allow": []}`, true},
		{"a key this build does not know", `{"future": true}`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := fileWith(t, c.section)
			cfg, exists, err := Load(path)
			if err != nil || !exists {
				t.Fatalf("%v", err)
			}
			if len(cfg.RedactionAllow()) != 0 || (cfg.Redaction != nil) != c.set {
				t.Fatalf("section %+v", cfg.Redaction)
			}
			if cfg.Version != CurrentVersion || CurrentVersion != 2 {
				t.Fatalf("version %d: the setting must not move the configuration version", cfg.Version)
			}
			// The list is written as a list, never as null, and an absent
			// section stays absent.
			if c.set && cfg.Redaction.Allow == nil {
				t.Fatal("the list is nil after loading")
			}
			if err := Save(path, cfg); err != nil {
				t.Fatal(err)
			}
			got, ok := rawSection(t, path)
			if c.name == "null" {
				// A null is left as the file has it: it still means no section.
				if !ok || got != nil {
					t.Fatalf("the null was rewritten: %v (%v)", ok, got)
				}
			} else if ok != c.set {
				t.Fatalf("the saved file has a section: %v (%v)", ok, got)
			}
			if c.set {
				if list, isList := got.(map[string]any)["allow"].([]any); !isList || len(list) != 0 {
					t.Fatalf("saved section %v", got)
				}
			}
			if c.name == "a key this build does not know" && got.(map[string]any)["future"] != true {
				t.Fatalf("the unknown key was dropped: %v", got)
			}
			if again, _, err := Load(path); err != nil || !reflect.DeepEqual(again.Redaction, cfg.Redaction) {
				t.Fatalf("%v: %+v", err, again.Redaction)
			}
		})
	}
}

// 2.1: a list of patterns is kept as written, in order.
func TestRedactionAllowKeepsThePatterns(t *testing.T) {
	patterns := []string{`AKIA[A-Z0-9]{9}EXAMPLE`, `(?i)[0-9a-f]{32}`, `a|aa`, `sk-test-\w+`, `é+`}
	data, _ := json.Marshal(map[string]any{"allow": patterns})
	path := fileWith(t, string(data))
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.RedactionAllow(), patterns) {
		t.Fatalf("%q", cfg.RedactionAllow())
	}
}

// 2.1: the limits, at each edge: 256 and 257 bytes, 100 and 101 entries.
func TestRedactionAllowLimits(t *testing.T) {
	load := func(patterns []string) error {
		data, _ := json.Marshal(map[string]any{"allow": patterns})
		_, _, err := Load(fileWith(t, string(data)))
		return err
	}
	repeat := func(p string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = p
		}
		return out
	}
	if err := load([]string{strings.Repeat("a", 256)}); err != nil {
		t.Fatalf("256 bytes: %v", err)
	}
	err := load([]string{strings.Repeat("a", 257)})
	if err == nil || !strings.Contains(err.Error(), "redaction.allow entry 1 is longer than 256 bytes") {
		t.Fatalf("257 bytes: %v", err)
	}
	// The limit is in bytes: 128 two-byte letters fit, and 129 do not.
	if err := load([]string{strings.Repeat("é", 128)}); err != nil {
		t.Fatalf("256 bytes of 128 letters: %v", err)
	}
	if err := load([]string{strings.Repeat("é", 129)}); err == nil || !strings.Contains(err.Error(), "longer than 256 bytes") {
		t.Fatalf("258 bytes of 129 letters: %v", err)
	}
	if err := load(repeat("a", 100)); err != nil {
		t.Fatalf("100 entries: %v", err)
	}
	err = load(repeat("a", 101))
	if err == nil || !strings.Contains(err.Error(), "redaction.allow holds 101 patterns, and the most is 100") {
		t.Fatalf("101 entries: %v", err)
	}
}

// 2.1: a wrong shape or value is refused, the message names redaction.allow,
// and nothing from the file is quoted in it.
func TestRedactionAllowRefusals(t *testing.T) {
	const marker = "SECRETPATTERN"
	cases := []struct{ name, section, want string }{
		{"a string", `"` + marker + `"`, "redaction is not an object; it holds the list redaction.allow"},
		{"a number", `7`, "redaction.allow"},
		{"true", `true`, "redaction.allow"},
		{"a list", `["` + marker + `"]`, "redaction.allow"},
		{"allow is a string", `{"allow": "` + marker + `"}`, "redaction.allow is not a list of regular expressions"},
		{"allow is a number", `{"allow": 7}`, "redaction.allow is not a list"},
		{"allow is an object", `{"allow": {"` + marker + `": 1}}`, "redaction.allow is not a list"},
		{"allow is false", `{"allow": false}`, "redaction.allow is not a list"},
		{"an entry is a number", `{"allow": ["` + marker + `", 7]}`, "redaction.allow entry 2 is not a string"},
		{"an entry is null", `{"allow": [null]}`, "redaction.allow entry 1 is not a string"},
		{"an entry is true", `{"allow": [true]}`, "redaction.allow entry 1 is not a string"},
		{"an entry is a list", `{"allow": [["` + marker + `"]]}`, "redaction.allow entry 1 is not a string"},
		{"an entry is an object", `{"allow": [{"` + marker + `": 1}]}`, "redaction.allow entry 1 is not a string"},
		{"an empty entry", `{"allow": [""]}`, "redaction.allow entry 1 is empty"},
		{"an unclosed group", `{"allow": ["a", "` + marker + `("]}`, "redaction.allow entry 2 is not a valid regular expression: missing closing )"},
		{"a look-ahead", `{"allow": ["(?=` + marker + `)"]}`, "redaction.allow entry 1 is not a valid regular expression"},
		{"a back-reference", `{"allow": ["(` + marker + `)\\1"]}`, "redaction.allow entry 1 is not a valid regular expression"},
		{"a group that closes the wrapper", `{"allow": ["` + marker + `)|(?:x"]}`, "redaction.allow entry 1 is not a valid regular expression"},
		{"a repeat too large", `{"allow": ["(` + marker + `{1000}){1000}"]}`, "redaction.allow entry 1 is not a valid regular expression"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := fileWith(t, c.section)
			before, _ := os.ReadFile(path)
			_, exists, err := Load(path)
			if err == nil || !exists {
				t.Fatal("the file was accepted")
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "redaction.allow") {
				t.Fatalf("error %q does not say %q", err, c.want)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatalf("the error quotes the file: %q", err)
			}
			if after, _ := os.ReadFile(path); string(after) != string(before) {
				t.Fatal("the file changed")
			}
		})
	}
}

// 2.1: Normalize checks a configuration built in memory the same way, and
// Save writes nothing for one that is invalid.
func TestRedactionAllowInMemory(t *testing.T) {
	cfg := Default()
	cfg.Redaction = &Redaction{}
	if err := cfg.Normalize(); err != nil || cfg.Redaction.Allow == nil || len(cfg.Redaction.Allow) != 0 {
		t.Fatalf("%v %+v", err, cfg.Redaction)
	}
	bad := Default()
	bad.Redaction = &Redaction{Allow: []string{"ok", "SECRETPATTERN["}}
	err := bad.Normalize()
	if err == nil || !strings.Contains(err.Error(), "redaction.allow entry 2") || strings.Contains(err.Error(), "SECRETPATTERN") {
		t.Fatalf("%v", err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, bad); err == nil {
		t.Fatal("an invalid allowlist was saved")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a file was written")
	}
	// The effective list of a configuration without the section.
	if got := Default().RedactionAllow(); got != nil {
		t.Fatalf("%q", got)
	}
}

// 2.1: a save keeps the section, with a key in it this build does not know,
// whatever else it writes; the environment and the overrides cannot set it.
func TestRedactionAllowSurvivesASave(t *testing.T) {
	path := fileWith(t, `{"allow": ["AKIA[A-Z0-9]{9}EXAMPLE", "b+"], "future": {"x": 1}}`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	rerank := "on"
	changed, err := Apply(cfg, func(name string) string {
		if strings.Contains(strings.ToLower(name), "redact") {
			return "x" // no such variable is read
		}
		return ""
	}, Overrides{Rerank: &rerank})
	if err != nil {
		t.Fatal(err)
	}
	if !changed.Reranks() || !reflect.DeepEqual(changed.RedactionAllow(), []string{"AKIA[A-Z0-9]{9}EXAMPLE", "b+"}) {
		t.Fatalf("%+v", changed.Redaction)
	}
	if err := Save(path, changed); err != nil {
		t.Fatal(err)
	}
	got, ok := rawSection(t, path)
	want := map[string]any{"allow": []any{"AKIA[A-Z0-9]{9}EXAMPLE", "b+"}, "future": map[string]any{"x": 1.0}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("saved section %v", got)
	}
	for _, name := range EnvNames() {
		if strings.Contains(strings.ToLower(name), "redact") {
			t.Fatalf("a variable sets the allowlist: %s", name)
		}
	}
}

// The key is read whatever its letter case, as every other key of the file
// is, so a list written as "Allow" is not passed over in silence.
func TestRedactionAllowKeyCase(t *testing.T) {
	for _, section := range []string{`{"Allow": ["a+"]}`, `{"ALLOW": ["a+"]}`} {
		cfg, _, err := Load(fileWith(t, section))
		if err != nil || !reflect.DeepEqual(cfg.RedactionAllow(), []string{"a+"}) {
			t.Fatalf("%s: %v %q", section, err, cfg.RedactionAllow())
		}
	}
	// The key as this build writes it comes first.
	cfg, _, err := Load(fileWith(t, `{"Allow": ["old"], "allow": ["new"]}`))
	if err != nil || !reflect.DeepEqual(cfg.RedactionAllow(), []string{"new"}) {
		t.Fatalf("%v %q", err, cfg.RedactionAllow())
	}
	// A wrong shape under another case is refused like the plain one.
	if _, _, err := Load(fileWith(t, `{"Allow": "SECRETPATTERN"}`)); err == nil || !strings.Contains(err.Error(), "redaction.allow is not a list") ||
		strings.Contains(err.Error(), "SECRETPATTERN") {
		t.Fatalf("%v", err)
	}
	// A pattern that is valid on its own is accepted as it is.
	if _, _, err := Load(fileWith(t, `{"allow": ["\\Qabc"]}`)); err != nil {
		t.Fatal(err)
	}
}

// A save from a configuration that holds no section, as a program that read
// the file before the list was written by hand has, leaves the list in the
// file.
func TestSaveWithoutTheSectionKeepsTheFileSection(t *testing.T) {
	path := fileWith(t, `{"allow": ["AKIA[A-Z0-9]{9}EXAMPLE"]}`)
	stale := Default()
	setWorkspace := t.TempDir()
	stale.Workspaces = []Workspace{{Name: DefaultWorkspace, Folder: setWorkspace}}
	stale.Active = DefaultWorkspace
	if err := Save(path, stale); err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Load(path)
	if err != nil || !reflect.DeepEqual(cfg.RedactionAllow(), []string{"AKIA[A-Z0-9]{9}EXAMPLE"}) || cfg.Active != DefaultWorkspace {
		t.Fatalf("%v %+v", err, cfg.Redaction)
	}
}
