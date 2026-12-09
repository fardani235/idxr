package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// chat-motion 1.1: tui.motion accepts full, subtle, and off, reads an absent
// value as full without writing one, and refuses anything else by name.
func TestMotionSetting(t *testing.T) {
	dir := t.TempDir()
	load := func(t *testing.T, content string) (Config, error) {
		t.Helper()
		p := filepath.Join(dir, "config.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := Load(p)
		return cfg, err
	}

	for _, v := range []string{MotionFull, MotionSubtle, MotionOff} {
		cfg, err := load(t, `{"tui": {"motion": "`+v+`"}}`)
		if err != nil || cfg.TUI == nil || cfg.TUI.Motion != v || cfg.Motion() != v {
			t.Errorf("%s: %+v %v", v, cfg.TUI, err)
		}
	}
	for name, content := range map[string]string{
		"absent":        `{}`,
		"null section":  `{"tui": null}`,
		"empty section": `{"tui": {}}`,
		"empty value":   `{"tui": {"motion": ""}}`,
	} {
		cfg, err := load(t, content)
		if err != nil || cfg.Motion() != MotionFull {
			t.Errorf("%s: %q %v", name, cfg.Motion(), err)
		}
	}
	if cfg, _ := load(t, `{}`); cfg.TUI != nil {
		t.Errorf("an absent section was filled: %+v", cfg.TUI)
	}

	for name, content := range map[string]string{
		"unknown":       `{"tui": {"motion": "fast"}}`,
		"capitalised":   `{"tui": {"motion": "Full"}}`,
		"padded":        `{"tui": {"motion": " off"}}`,
		"not a string":  `{"tui": {"motion": 1}}`,
		"not an object": `{"tui": "off"}`,
	} {
		if _, err := load(t, content); err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), "tui") {
			t.Errorf("%s: the problem does not name the setting: %v", name, err)
		}
	}
	// The refused value is quoted and shortened, so a control character or a
	// long value in the file cannot reach a terminal as it is.
	_, err := load(t, `{"tui": {"motion": "\u001b[2J`+strings.Repeat("x", 200)+`"}}`)
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) || len(err.Error()) > 300 ||
		!strings.Contains(err.Error(), "tui.motion") {
		t.Errorf("%v", err)
	}

	// A value Normalize was never given the chance to refuse does not turn
	// motion on.
	if c := (Config{TUI: &TUI{Motion: "fast"}}); c.Motion() != MotionOff {
		t.Errorf("%q", c.Motion())
	}
}

// chat-motion 1.1: a save keeps the section out of a file that has none, and
// keeps it, with keys this build does not know, in a file that has one.
func TestMotionSave(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	cfg := Default()
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if strings.Contains(string(data), `"tui"`) {
		t.Fatalf("an absent section was written:\n%s", data)
	}

	os.WriteFile(p, []byte(`{"version": 2, "tui": {"motion": "subtle", "future": 1}}`), 0o600)
	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Chat.ContextTokens = 4096 // something else changes and is saved
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(p)
	if !strings.Contains(string(data), `"motion": "subtle"`) || !strings.Contains(string(data), `"future": 1`) {
		t.Fatalf("the section was not kept:\n%s", data)
	}
	if again, _, err := Load(p); err != nil || again.Motion() != MotionSubtle {
		t.Fatalf("%v %v", again.TUI, err)
	}

	// An empty value saved over a set one resets it: the section is merged
	// key by key, and an omitted key would keep the old value.
	cfg.TUI = &TUI{}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if again, _, err := Load(p); err != nil || again.Motion() != MotionFull {
		t.Fatalf("%v %v", again.TUI, err)
	}

	// The section was removed in memory: the file loses it.
	cfg.TUI = nil
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if data, _ = os.ReadFile(p); strings.Contains(string(data), `"tui"`) {
		t.Fatalf("%s", data)
	}

	// A refused value is not written.
	cfg.TUI = &TUI{Motion: "fast"}
	if err := Save(p, cfg); err == nil || !strings.Contains(err.Error(), "tui.motion") {
		t.Fatalf("%v", err)
	}
	if v := CurrentVersion; v != 2 {
		t.Fatalf("the version moved to %d; a new key with a default does not move it", v)
	}
}
