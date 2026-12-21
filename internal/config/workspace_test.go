package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func twoWorkspaces() Config {
	c := Default()
	c.Workspaces = []Workspace{{Name: "notes", Folder: "/notes"}, {Name: "Work", Folder: "/work"}}
	c.Active = "notes"
	return c
}

// Task 1.1: the name rule.
func TestWorkspaceNameRule(t *testing.T) {
	good := []string{"a", "0", "default", "Work.2025", "a_b-c", strings.Repeat("x", 64)}
	bad := []string{"", "-a", ".a", "_a", "a b", "a/b", "a\\b", "ä", "a\x1b[31m", strings.Repeat("x", 65), "~", "a:b"}
	for _, n := range good {
		c := Default()
		c.Workspaces = []Workspace{{Name: n, Folder: "/n"}}
		if err := c.Normalize(); err != nil {
			t.Errorf("%q refused: %v", n, err)
		}
	}
	for _, n := range bad {
		c := Default()
		c.Workspaces = []Workspace{{Name: n, Folder: "/n"}}
		err := c.Normalize()
		if err == nil {
			t.Errorf("%q accepted", n)
			continue
		}
		// The message never carries a raw control character.
		if strings.ContainsAny(err.Error(), "\x1b\x00") {
			t.Errorf("unescaped name in %q", err)
		}
	}
}

// Task 1.1: names are unique ignoring case, folders after cleaning.
func TestWorkspaceUniqueness(t *testing.T) {
	c := Default()
	c.Workspaces = []Workspace{{Name: "notes", Folder: "/a"}, {Name: "NOTES", Folder: "/b"}}
	if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), "differ only in case") {
		t.Fatalf("case duplicate: %v", err)
	}
	for _, other := range []string{"/a/", "/a/.", "/x/../a", "//a"} {
		c := Default()
		c.Workspaces = []Workspace{{Name: "one", Folder: "/a"}, {Name: "two", Folder: other}}
		if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), `"/a"`) {
			t.Errorf("%s: %v", other, err)
		}
	}
	// A cleaned folder is stored cleaned.
	c = Default()
	c.Workspaces = []Workspace{{Name: "one", Folder: "/a/b/../c/"}}
	if err := c.Normalize(); err != nil || c.Workspaces[0].Folder != "/a/c" {
		t.Fatalf("%v %+v", err, c.Workspaces)
	}
}

// Task 1.1: a folder must be absolute; "~" is not expanded. A message quotes
// the folder escaped.
func TestWorkspaceFolderMustBeAbsolute(t *testing.T) {
	for _, f := range []string{"notes", "./notes", "~/notes", "~", "", "  ", "a\nb", "\x1b]0;x\x07/a", "/" + strings.Repeat("a", 5000)} {
		c := Default()
		c.Workspaces = []Workspace{{Name: "w", Folder: f}}
		err := c.Normalize()
		if err == nil {
			t.Errorf("%q accepted", f)
			continue
		}
		if strings.ContainsAny(err.Error(), "\n\x1b\x07") {
			t.Errorf("unescaped folder in %q", err)
		}
	}
}

// Task 1.1: the active fallback and the folder fill.
func TestWorkspaceActiveFallbackAndFill(t *testing.T) {
	c := twoWorkspaces()
	c.Active = "missing"
	if err := c.Normalize(); err != nil || c.Active != "notes" || c.Folder != "/notes" {
		t.Fatalf("%v %q %q", err, c.Active, c.Folder)
	}
	// The stored spelling wins over the spelling of the active name.
	c = twoWorkspaces()
	c.Active = "WORK"
	if err := c.Normalize(); err != nil || c.Active != "Work" || c.Folder != "/work" {
		t.Fatalf("%v %q %q", err, c.Active, c.Folder)
	}
	// An empty list has no active name and no folder.
	c = Default()
	c.Active = "ghost"
	if err := c.Normalize(); err != nil || c.Active != "" || c.Folder != "" || c.Workspaces == nil {
		t.Fatalf("%v %+v", err, c)
	}
}

// Task 1.1: a selection or a folder set before Normalize survives it.
func TestWorkspaceSelectionSurvivesNormalize(t *testing.T) {
	c := twoWorkspaces()
	c.Selected = "work"
	if err := c.Normalize(); err != nil || c.Selected != "Work" || c.Folder != "/work" || c.Active != "notes" {
		t.Fatalf("%v %+v", err, c)
	}
	c = twoWorkspaces()
	c.Folder = "/elsewhere"
	if err := c.Normalize(); err != nil || c.Folder != "/elsewhere" {
		t.Fatalf("%v %q", err, c.Folder)
	}
	c = twoWorkspaces()
	c.Selected = "ghost"
	var unknown *UnknownWorkspaceError
	if err := c.Normalize(); !errors.As(err, &unknown) || unknown.Name != "ghost" {
		t.Fatalf("%v", err)
	}
}

// Task 1.1: a stray folder key in a version 2 file is not read.
func TestLoadIgnoresAStrayFolder(t *testing.T) {
	for _, content := range []string{
		`{"version": 2, "folder": "/stray", "workspaces": [{"name": "w", "folder": "/w"}], "active": "w"}`,
		`{"version": 2, "folder": "/stray", "workspaces": []}`,
	} {
		path := writeFile(t, content)
		cfg, _, err := Load(path)
		if err != nil || cfg.Folder == "/stray" {
			t.Fatalf("%v %+v", err, cfg)
		}
	}
}

// Task 1.2: the migration from every earlier version.
func TestMigrateToWorkspaces(t *testing.T) {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	cases := []struct {
		name, content string
		want          []Workspace
		active        string
	}{
		{"version 0 with a folder", `{"folder": "/notes"}`, []Workspace{{Name: "default", Folder: "/notes"}}, "default"},
		{"version 1 with a folder", `{"version": 1, "folder": "/notes/"}`, []Workspace{{Name: "default", Folder: "/notes"}}, "default"},
		{"version 1 without a folder", `{"version": 1}`, []Workspace{}, ""},
		{"version 1 with a null folder", `{"version": 1, "folder": null}`, []Workspace{}, ""},
		{"version 1 with an empty folder", `{"version": 1, "folder": "  "}`, []Workspace{}, ""},
		{"version 1 with both", `{"version": 1, "folder": "/old", "workspaces": [{"name": "w", "folder": "/w"}], "active": "w"}`,
			[]Workspace{{Name: "w", Folder: "/w"}}, "w"},
		{"version 1 with an empty list", `{"version": 1, "folder": "/old", "workspaces": []}`, []Workspace{{Name: "default", Folder: "/old"}}, "default"},
		{"version 1 from home", `{"version": 1, "folder": "~/notes"}`, []Workspace{{Name: "default", Folder: filepath.Join(home, "notes")}}, "default"},
		{"version 1 relative", `{"version": 1, "folder": "notes"}`, []Workspace{{Name: "default", Folder: filepath.Join(cwd, "notes")}}, "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFile(t, tc.content)
			cfg, _, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.Workspaces, tc.want) || cfg.Active != tc.active {
				t.Fatalf("%+v %q", cfg.Workspaces, cfg.Active)
			}
			// Loading writes nothing.
			if data, _ := os.ReadFile(path); string(data) != tc.content {
				t.Fatalf("Load wrote %s", data)
			}
		})
	}
}

// Task 1.2: a folder that is neither text nor null refuses the file, with the
// value escaped in the message.
func TestMigrateRefusesAFolderThatIsNotText(t *testing.T) {
	for _, v := range []string{`12`, `true`, `["/a"]`, `{"p": "/a"}`, `{"x": "\u001b[2J"}`} {
		content := `{"version": 1, "folder": ` + v + `}`
		path := writeFile(t, content)
		_, _, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), "folder") || !strings.Contains(err.Error(), "version 1") {
			t.Errorf("%s: %v", content, err)
			continue
		}
		if strings.Contains(err.Error(), "\x1b") {
			t.Errorf("unescaped value: %q", err)
		}
	}
}

// Task 1.2: unknown keys survive the migration, and a save leaves no folder
// key, over a file and to a new path.
func TestSaveAfterMigrationDropsTheFolderKey(t *testing.T) {
	path := writeFile(t, `{"version": 1, "folder": "/notes", "theme": "dark", "chat": {"later": 1}}`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw := readMap(t, path)
	if _, ok := raw["folder"]; ok || raw["version"] != 2.0 || raw["theme"] != "dark" || raw["active"] != "default" {
		t.Fatalf("%v", raw)
	}
	if raw["chat"].(map[string]any)["later"] != 1.0 {
		t.Fatalf("%v", raw)
	}
	ws := raw["workspaces"].([]any)
	if len(ws) != 1 || ws[0].(map[string]any)["folder"] != "/notes" {
		t.Fatalf("%v", raw)
	}

	fresh := filepath.Join(t.TempDir(), "config.json")
	c := Default()
	c.Folder = "/run-only"
	if err := Save(fresh, c); err != nil {
		t.Fatal(err)
	}
	raw = readMap(t, fresh)
	if _, ok := raw["folder"]; ok || raw["version"] != 2.0 {
		t.Fatalf("%v", raw)
	}
	if ws, ok := raw["workspaces"].([]any); !ok || len(ws) != 0 {
		t.Fatalf("an empty list is written as []: %v", raw)
	}
	// The selection of a run is never written either.
	c = twoWorkspaces()
	c.Selected = "Work"
	if err := Save(fresh, c); err != nil {
		t.Fatal(err)
	}
	raw = readMap(t, fresh)
	if raw["active"] != "notes" {
		t.Fatalf("%v", raw)
	}
	for k := range raw {
		if k == "selected" || k == "Selected" || k == "folder" {
			t.Fatalf("%s written: %v", k, raw)
		}
	}
}

// Task 1.4: the workspace variable and flag, and their order with the folder.
func TestApplySelectsAWorkspace(t *testing.T) {
	c := twoWorkspaces()
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	got, err := Apply(c, env(map[string]string{"IDXR_WORKSPACE": "work"}), Overrides{})
	if err != nil || got.Selected != "Work" || got.Folder != "/work" || got.Active != "notes" {
		t.Fatalf("variable: %v %+v", err, got)
	}
	// The flag beats the variable.
	got, err = Apply(c, env(map[string]string{"IDXR_WORKSPACE": "work"}), Overrides{Workspace: str("notes")})
	if err != nil || got.Selected != "notes" || got.Folder != "/notes" {
		t.Fatalf("flag: %v %+v", err, got)
	}
	// A folder wins over a workspace, from the environment or a flag.
	got, err = Apply(c, env(map[string]string{"IDXR_WORKSPACE": "work", "IDXR_FOLDER": "/one-run"}), Overrides{})
	if err != nil || got.Selected != "Work" || got.Folder != "/one-run" {
		t.Fatalf("folder over workspace: %v %+v", err, got)
	}
	got, err = Apply(c, nil, Overrides{Workspace: str("work"), Folder: str("/flag")})
	if err != nil || got.Folder != "/flag" {
		t.Fatalf("%v %+v", err, got)
	}
	// An unknown name is a typed error that carries the name.
	_, err = Apply(c, env(map[string]string{"IDXR_WORKSPACE": "ghost"}), Overrides{})
	var unknown *UnknownWorkspaceError
	if !errors.As(err, &unknown) || unknown.Name != "ghost" {
		t.Fatalf("%v", err)
	}
	// Apply does not change the input's list or active name.
	if !reflect.DeepEqual(c, func() Config { x := twoWorkspaces(); x.Normalize(); return x }()) {
		t.Fatalf("input changed: %+v", c)
	}
	if s := Sources(env(map[string]string{"IDXR_WORKSPACE": "work"}), Overrides{}); !reflect.DeepEqual(s, []string{"IDXR_WORKSPACE"}) {
		t.Fatalf("%v", s)
	}
}

func TestUnknownWorkspaceErrorEscapesTheName(t *testing.T) {
	msg := (&UnknownWorkspaceError{Name: "a\x1b[2J" + strings.Repeat("x", 500)}).Error()
	if strings.Contains(msg, "\x1b") || len(msg) > 200 {
		t.Fatalf("%q", msg)
	}
}

// A folder may hold a control character, as the file system allows; it is
// stored as it is and cleaned where it is shown.
func TestWorkspaceFolderMayHoldAControlCharacter(t *testing.T) {
	c := Default()
	c.Workspaces = []Workspace{{Name: "w", Folder: "/n\x1b[2J"}}
	if err := c.Normalize(); err != nil || c.Folder != "/n\x1b[2J" {
		t.Fatalf("%v %q", err, c.Folder)
	}
}

// Keys this build does not know inside a workspace entry survive a write,
// also across a rename.
func TestSaveKeepsUnknownKeysInAWorkspace(t *testing.T) {
	path := writeFile(t, `{"version": 2, "workspaces": [{"name": "w", "folder": "/w", "color": "red"}, {"name": "x", "folder": "/x", "pin": true}], "active": "w"}`)
	cfg, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Workspaces[0].Name = "renamed"
	cfg.Active = "renamed"
	cfg.Workspaces = append(cfg.Workspaces, Workspace{Name: "new", Folder: "/n"})
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	ws := readMap(t, path)["workspaces"].([]any)
	if len(ws) != 3 || ws[0].(map[string]any)["color"] != "red" || ws[0].(map[string]any)["name"] != "renamed" ||
		ws[1].(map[string]any)["pin"] != true || len(ws[2].(map[string]any)) != 2 {
		t.Fatalf("%v", ws)
	}
}
