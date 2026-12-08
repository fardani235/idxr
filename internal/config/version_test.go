package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "idxr", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readMap(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	return raw
}

func TestEveryVersionHasAMigration(t *testing.T) {
	if len(migrations) != CurrentVersion {
		t.Fatalf("%d migrations for version %d", len(migrations), CurrentVersion)
	}
	if Default().Version != CurrentVersion {
		t.Fatalf("the defaults have version %d", Default().Version)
	}
}

// Task 1.1: a file without a version loads, and Load does not write.
func TestLoadMigratesAFileWithoutAVersion(t *testing.T) {
	const old = `{"folder": "/notes", "chat": {"backend": "local", "local_model": "llama3.2", "later": 1}, "theme": "dark"}`
	path := writeFile(t, old)
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{old, strings.Replace(old, "{", `{"version": 0, `, 1)} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, past, past)
		cfg, exists, err := Load(path)
		if err != nil || !exists {
			t.Fatalf("load: %v %v", exists, err)
		}
		if cfg.Version != CurrentVersion || cfg.Folder != "/notes" || cfg.Chat.LocalModel != "llama3.2" {
			t.Fatalf("loaded %+v", cfg)
		}
		// Reading migrates in memory only.
		data, _ := os.ReadFile(path)
		info, _ := os.Stat(path)
		if string(data) != content || !info.ModTime().Equal(past) {
			t.Fatalf("Load changed the file: %s, %v", data, info.ModTime())
		}
	}

	// Task 1.2: the next save records the version and keeps the unknown keys.
	cfg, _, _ := Load(path)
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := readMap(t, path)
	if raw["version"] != float64(CurrentVersion) || raw["theme"] != "dark" || raw["chat"].(map[string]any)["later"] != 1.0 {
		t.Fatalf("saved %v", raw)
	}
}

func TestLoadRefusesANewerFile(t *testing.T) {
	const newer = `{"version": 7, "folder": "/notes", "chat": {"backend": "telepathy"}}`
	path := writeFile(t, newer)
	_, exists, err := Load(path)
	var refused *NewerConfigError
	if !errors.As(err, &refused) || !exists {
		t.Fatalf("got %v, %v", exists, err)
	}
	if refused.Found != 7 || refused.Supported != CurrentVersion || refused.Path != path {
		t.Fatalf("%+v", refused)
	}
	// The refusal names both versions, and comes before any value is judged.
	if msg := err.Error(); !strings.Contains(msg, "version 7") || !strings.Contains(msg, "version 2") || strings.Contains(msg, "telepathy") {
		t.Fatalf("%s", msg)
	}
}

func TestLoadRefusesAVersionThatIsNotAWholeNumber(t *testing.T) {
	for _, v := range []string{`1.5`, `1.0`, `1e0`, `"1"`, `-1`, `null`, `true`, `[1]`, `{}`, `99999999999999999999999`} {
		path := writeFile(t, `{"version": `+v+`, "folder": "/notes"}`)
		_, _, err := Load(path)
		var newer *NewerConfigError
		if err == nil || errors.As(err, &newer) || !strings.Contains(err.Error(), "version is not a whole number") {
			t.Errorf("version %s: %v", v, err)
		}
	}
}

// A save never turns a newer build's file into this build's.
func TestSaveRefusesToReplaceANewerFile(t *testing.T) {
	const newer = `{"version": 3, "folder": "/notes", "renamed_key": "x"}`
	path := writeFile(t, newer)
	cfg := Default()
	cfg.Folder = "/other"
	err := Save(path, cfg)
	var refused *NewerConfigError
	if !errors.As(err, &refused) || refused.Found != 3 {
		t.Fatalf("got %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != newer {
		t.Fatalf("the file changed: %s", data)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("a temporary file was left: %v", entries)
	}
}

func TestSaveAlwaysRecordsTheCurrentVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	// A configuration built in memory, with no version, is saved with one.
	if err := Save(path, Config{Folder: "/notes"}); err != nil {
		t.Fatal(err)
	}
	if raw := readMap(t, path); raw["version"] != float64(CurrentVersion) {
		t.Fatalf("saved %v", raw)
	}
	// A version this build does not write is not a valid configuration.
	c := Default()
	c.Version = CurrentVersion + 1
	if err := c.Normalize(); err == nil {
		t.Fatal("a configuration of another version was accepted")
	}
}

// An older build reads the version as a key it does not know and keeps it.
func TestVersionSurvivesAnOlderBuild(t *testing.T) {
	path := writeFile(t, `{"version": 1, "folder": "/notes"}`)
	raw, err := readRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	// What an older build knows: every key but the version.
	type oldConfig struct {
		Folder string `json:"folder"`
	}
	known, _ := json.Marshal(oldConfig{Folder: "/moved"})
	var knownMap map[string]any
	json.Unmarshal(known, &knownMap)
	if merged := merge(raw, knownMap); merged["version"] != json.Number("1") || merged["folder"] != "/moved" {
		t.Fatalf("%v", merged)
	}
}

// A file that is the JSON null holds no setting. It is read as the defaults,
// as it was before the version, and a save over it writes a whole file.
func TestLoadReadsANullDocumentAsEmpty(t *testing.T) {
	path := writeFile(t, "null\n")
	cfg, exists, err := Load(path)
	if err != nil || !exists || !reflect.DeepEqual(cfg, Default()) {
		t.Fatalf("%+v %v %v", cfg, exists, err)
	}
	cfg.Workspaces = []Workspace{{Name: "notes", Folder: "/notes"}}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if raw := readMap(t, path); raw["version"] != float64(CurrentVersion) || raw["active"] != "notes" {
		t.Fatalf("%v", raw)
	}
}
