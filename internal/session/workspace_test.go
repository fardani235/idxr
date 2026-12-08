package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"idxr/internal/config"
)

// twoCorpora configures "notes" (active) and "work", each a folder with a
// note, and returns the work folder.
func (w *world) twoCorpora() string {
	w.t.Helper()
	work := filepath.Join(w.base, "work")
	w.write(work, "plan.md", "# Plan\n\nThe work plan names three milestones for the spring.\n")
	w.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	})
	return work
}

func (w *world) fileUnchanged(before []byte) {
	w.t.Helper()
	if now, _ := os.ReadFile(w.cfgPath); string(now) != string(before) {
		w.t.Fatalf("the configuration file changed:\n%s\n%s", before, now)
	}
}

// Task 2.1: the workspace, then the folder, then the active workspace.
func TestOpenSelectsAWorkspace(t *testing.T) {
	w := newWorld(t)
	work := w.twoCorpora()
	before, _ := os.ReadFile(w.cfgPath)

	open := func(opts Options) *Session {
		t.Helper()
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}

	// The active one.
	if s := open(w.options()); s.RootPath != w.notes || s.Config.Active != "default" {
		t.Fatalf("%s %q", s.RootPath, s.Config.Active)
	}
	// The option selects, and the active name stays.
	o := w.options()
	o.Workspace = "WORK"
	if s := open(o); s.RootPath != work || s.Config.Selected != "work" || s.Config.Active != "default" {
		t.Fatalf("%s %+v", s.RootPath, s.Config)
	}
	// The variable selects; the option beats it.
	if s := open(w.optionsWith(map[string]string{"IDXR_WORKSPACE": "work"})); s.RootPath != work {
		t.Fatalf("%s", s.RootPath)
	}
	o = w.optionsWith(map[string]string{"IDXR_WORKSPACE": "work"})
	o.Workspace = "default"
	if s := open(o); s.RootPath != w.notes {
		t.Fatalf("%s", s.RootPath)
	}
	// A folder beats a workspace.
	o = w.optionsWith(map[string]string{"IDXR_WORKSPACE": "work", "IDXR_FOLDER": w.notes})
	if s := open(o); s.RootPath != w.notes {
		t.Fatalf("%s", s.RootPath)
	}
	o = w.options()
	o.Workspace, o.Folder = "default", work
	if s := open(o); s.RootPath != work {
		t.Fatalf("%s", s.RootPath)
	}
	// The terminal path: a configuration passed in, and a workspace named.
	cfg, _, _ := config.Load(w.cfgPath)
	o = w.options()
	o.Config, o.Workspace = &cfg, "work"
	if s := open(o); s.RootPath != work || cfg.Selected != "" {
		t.Fatalf("%s %q", s.RootPath, cfg.Selected)
	}
	// Task 2.3: none of it is saved.
	w.fileUnchanged(before)
}

func TestOpenRefusesAnUnknownWorkspace(t *testing.T) {
	w := newWorld(t)
	w.twoCorpora()
	before, _ := os.ReadFile(w.cfgPath)
	var unknown *config.UnknownWorkspaceError
	o := w.options()
	o.Workspace = "ghost"
	if s, err := Open(o); !errors.As(err, &unknown) || s != nil || unknown.Name != "ghost" {
		t.Fatalf("%v", err)
	}
	if s, err := Open(w.optionsWith(map[string]string{"IDXR_WORKSPACE": "ghost"})); !errors.As(err, &unknown) || s != nil {
		t.Fatalf("%v", err)
	}
	cfg, _, _ := config.Load(w.cfgPath)
	o = w.options()
	o.Config, o.Workspace = &cfg, "ghost"
	if _, err := Open(o); !errors.As(err, &unknown) {
		t.Fatalf("%v", err)
	}
	w.fileUnchanged(before)
	if entries, _ := os.ReadDir(w.cache); len(entries) != 0 {
		t.Fatalf("an index was created: %v", entries)
	}
}

// An empty list with no folder is refused before anything is created; a
// folder for the run is still used.
func TestOpenWithNoWorkspace(t *testing.T) {
	w := newWorld(t)
	if err := config.Save(w.cfgPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(w.cfgPath)
	if s, err := Open(w.options()); !errors.Is(err, ErrNoWorkspace) || s != nil {
		t.Fatalf("%v", err)
	}
	if _, err := os.Stat(w.cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the cache was created: %v", err)
	}
	o := w.options()
	o.Folder = w.notes
	s, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(w.optionsWith(map[string]string{"IDXR_FOLDER": w.notes}))
	if err != nil || s.RootPath != w.notes {
		t.Fatalf("%v", err)
	}
	s.Close()
	w.fileUnchanged(before)
}
