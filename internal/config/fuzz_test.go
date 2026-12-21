package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// FuzzLoad feeds Load any bytes as the configuration file. It never panics;
// what it accepts has the current version and is valid; a newer version is
// always refused; and a save of what it accepted loads again to the same
// settings.
func FuzzLoad(f *testing.F) {
	for _, seed := range []string{
		`{}`, `{"version": 1}`, `{"version": 0, "folder": "/n"}`, `{"version": 3}`, `{"version": -1}`,
		`{"version": 1, "folder": "/n"}`, `{"version": 1, "folder": 7}`, `{"version": 1, "folder": "/n", "workspaces": [{"name": "w", "folder": "/w"}]}`,
		`{"version": 2, "workspaces": [{"name": "a", "folder": "/a"}, {"name": "B", "folder": "/b"}], "active": "b"}`,
		`{"version": 2, "workspaces": [{"name": "a", "folder": "/a"}, {"name": "A", "folder": "/b"}]}`,
		`{"version": 1.5}`, `{"version": "1"}`, `{"version": null}`, `{"version": 1e999}`, `{"version": 99999999999999999999}`,
		`{"chat": {"backend": "remote"}, "remote": {"url": "https://a.example/v1"}}`,
		`{"chunking": {"max_chars": 900, "overlap": 100}, "x": [1, {"y": 2}]}`, `[]`, `null`, `{"version": 1}{"version": 9}`,
		`{"ocr": {"language": "ind+eng"}}`, `{"ocr": {}}`, `{"ocr": null}`, `{"OCR": {"Language": "script/Latin"}, "ocr": {"x": 1}}`,
		`{"ocr": {"language": "-l"}}`, `{"ocr": {"language": null}}`, `{"ocr": "eng"}`,
		`{"workspaces": [{"name": "w", "folder": "/w", "search": {"mode": "hybrid", "tokenizer": "unicode", "min_cosine": 0, "rerank": "off"}, "ocr": {"language": "ind+eng"}}]}`,
		`{"workspaces": [{"name": "w", "folder": "/w", "Search": {"Mode": "hybrid", "MIN_COSINE": 0.5, "future": [1]}, "OCR": {"Language": "ind", "x": null}}]}`,
		`{"workspaces": [{"name": "w", "folder": "/w", "search": {"mode": "", "Mode": ""}}]}`, `{"workspaces": [{"name": "w", "folder": "/w", "search": {}, "Search": {}}]}`,
		`{"workspaces": [{"name": "w", "folder": "/w", "search": null}]}`, `{"workspaces": [{"name": "w", "folder": "/w", "ocr": {"language": null}}]}`,
		`{"workspaces": [{"name": "w", "folder": "/w", "search": {"embedding_price_per_million": -0.0, "min_cosine": 1e-9, "embedding_backend": "remote", "mode": "hybrid"}}], "remote": {"url": "http://x.example"}}`,
		`{"workspaces": [null, {"name": "w", "folder": "/w", "search": {"x": {"mode": 1}}, "ocr": {}}, 7]}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, exists, err := Load(path)
		if !exists {
			t.Fatal("the file was not found")
		}
		var newer *NewerConfigError
		if errors.As(err, &newer) {
			if newer.Found <= CurrentVersion {
				t.Fatalf("version %d was refused as newer", newer.Found)
			}
			// Nothing replaces a newer file.
			if err := Save(path, Default()); !errors.As(err, &newer) {
				t.Fatalf("a newer file was replaced: %v", err)
			}
			if now, _ := os.ReadFile(path); string(now) != string(data) {
				t.Fatal("a newer file was changed")
			}
			return
		}
		if err != nil {
			return
		}
		if cfg.Version != CurrentVersion {
			t.Fatalf("loaded version %d", cfg.Version)
		}
		if again := cfg; again.Normalize() != nil {
			t.Fatalf("what Load returned is not valid: %+v", cfg)
		}
		if err := Save(path, cfg); err != nil {
			t.Fatalf("what Load accepted cannot be saved: %v", err)
		}
		saved, _, err := Load(path)
		if err != nil {
			t.Fatalf("what Save wrote cannot be loaded: %v", err)
		}
		if saved.Folder != cfg.Folder || !reflect.DeepEqual(saved.Workspaces, cfg.Workspaces) || saved.Active != cfg.Active || saved.Chat != cfg.Chat || saved.Search != cfg.Search || saved.Local != cfg.Local ||
			saved.Remote != cfg.Remote || saved.Credential != cfg.Credential || saved.Version != CurrentVersion ||
			saved.OCRLanguage() != cfg.OCRLanguage() || (saved.OCR == nil) != (cfg.OCR == nil) {
			t.Fatalf("a save changed the settings:\n%+v\n%+v", cfg, saved)
		}
	})
}
