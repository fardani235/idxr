package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
)

func TestCheckMailFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(base, "notes")
	cache := filepath.Join(base, "cache", "idxr")
	configPath := filepath.Join(base, "config", "idxr", "config.json")
	for _, d := range []string{notes, cache, filepath.Dir(configPath)} {
		os.MkdirAll(d, 0o700)
	}
	check := func(folder string, isDefault bool) error {
		return CheckMailFolder(folder, isDefault, []string{notes}, cache, configPath)
	}
	for _, ok := range []string{filepath.Join(base, "mail"), filepath.Join(base, "not", "yet", "there")} {
		if err := check(ok, false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for folder, want := range map[string]string{
		notes:                         "overlaps the indexed folder",
		filepath.Join(notes, "mail"):  "overlaps the indexed folder",
		base:                          "overlaps the indexed folder",
		filepath.Join(cache, "mail"):  "inside idxr's own cache directory",
		filepath.Join(base, "config"): "contains idxr's own configuration directory",
		filepath.Join(base, "config", "idxr", "mail"): "inside idxr's own configuration directory",
		"relative": "not an absolute path",
	} {
		err := check(folder, false)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", folder, err, want)
		}
	}
	// Both folders are named when they overlap.
	if err := check(filepath.Join(notes, "mail"), false); !strings.Contains(err.Error(), notes) {
		t.Errorf("%v", err)
	}
	// The default may sit in the configuration directory, as on macOS.
	if err := check(filepath.Join(base, "config", "idxr", "mail", "a@example.com"), true); err != nil {
		t.Errorf("the default: %v", err)
	}
	// It may not sit in the cache, or in the notes.
	if err := check(filepath.Join(cache, "mail"), true); err == nil {
		t.Error("a default inside the cache was accepted")
	}
	// A link that points into the notes is caught.
	link := filepath.Join(base, "link")
	if err := os.Symlink(notes, link); err == nil {
		if err := check(filepath.Join(link, "mail"), false); err == nil {
			t.Error("a folder reached through a link into the notes was accepted")
		}
	}
	// No indexed folder yet.
	if err := CheckMailFolder(filepath.Join(base, "mail"), false, nil, cache, configPath); err != nil {
		t.Error(err)
	}
}

func TestCheckMailFolderRefusesHomeAndRoot(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for _, folder := range []string{home, filepath.Dir(home), string(filepath.Separator)} {
		if err := CheckMailFolder(folder, false, nil, t.TempDir(), ""); err == nil {
			t.Errorf("%s was accepted", folder)
		}
	}
	if err := CheckMailFolder(filepath.Join(home, "idxr-mail-test-folder"), false, nil, t.TempDir(), ""); err != nil {
		t.Errorf("a folder in the home directory: %v", err)
	}
}

// Task 4.4: every folder is checked, and the first overlap names both.
func TestCheckMailFolderChecksEveryCorpus(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notes, work, run := filepath.Join(base, "notes"), filepath.Join(base, "work"), filepath.Join(base, "run")
	cache := filepath.Join(base, "cache", "idxr")
	cfg := config.Default()
	cfg.Workspaces = []config.Workspace{{Name: "notes", Folder: notes}, {Name: "work", Folder: work}}
	cfg.Folder = run // a folder for one run
	folders := CorpusFolders(cfg)
	if len(folders) != 3 || folders[0] != notes || folders[1] != work || folders[2] != run {
		t.Fatalf("%v", folders)
	}
	for _, inside := range []string{work, run} {
		err := CheckMailFolder(filepath.Join(inside, "mail"), false, folders, cache, "")
		if err == nil || !strings.Contains(err.Error(), inside) || !strings.Contains(err.Error(), filepath.Join(inside, "mail")) {
			t.Errorf("%s: %v", inside, err)
		}
	}
	if err := CheckMailFolder(filepath.Join(base, "mail"), false, folders, cache, ""); err != nil {
		t.Error(err)
	}
	// The folder of the run is not listed twice.
	cfg.Folder = notes
	if f := CorpusFolders(cfg); len(f) != 2 {
		t.Fatalf("%v", f)
	}
}
