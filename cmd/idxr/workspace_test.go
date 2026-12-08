package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
)

// twoWorkspaces configures "default" for the notes, active, and "work" for a
// second folder with one note, and returns the work folder.
func (d *desk) twoWorkspaces() string {
	d.t.Helper()
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "plan.md", "# Plan\n\nThe spring plan names three milestones for the sourdough bakery.\n")
	d.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	})
	return work
}

func (d *desk) configBytes() string {
	d.t.Helper()
	data, err := os.ReadFile(d.cfgPath)
	if err != nil && !os.IsNotExist(err) {
		d.t.Fatal(err)
	}
	return string(data)
}

func (d *desk) unchanged(before string) {
	d.t.Helper()
	if now := d.configBytes(); now != before {
		d.t.Fatalf("the configuration changed:\n%s\n---\n%s", before, now)
	}
}

func rawWorkspaces(raw map[string]any) []any {
	ws, _ := raw["workspaces"].([]any)
	return ws
}

// --- 3.1 dispatch and list ---

func TestWorkspaceDispatchAndList(t *testing.T) {
	if c, rest := dispatch([]string{"workspace", "list"}); c != "workspace" || !reflect.DeepEqual(rest, []string{"list"}) {
		t.Fatalf("%q %v", c, rest)
	}
	// A folder named like the command is given as ./workspace.
	if c, _ := dispatch([]string{"./workspace"}); c != "" {
		t.Fatalf("%q", c)
	}

	d := newDesk(t)
	work := d.twoWorkspaces()
	before := tree(t, d.base)
	r := d.run("workspace", "list")
	wantStatus(t, r, exitOK)
	want := "* default  " + d.notes + "\n  work     " + work + "\n"
	if r.stdout != want || r.stderr != "" {
		t.Fatalf("%q", r.stdout)
	}
	r = d.run("workspace", "list", "--json")
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	if strings.Join(keys, " ") != "active command error ok version workspaces" {
		t.Fatalf("keys %v", keys)
	}
	if doc["version"] != 1.0 || doc["command"] != "workspace" || doc["ok"] != true || doc["active"] != "default" || doc["error"] != "" ||
		!reflect.DeepEqual(doc["workspaces"], []any{
			map[string]any{"name": "default", "folder": d.notes}, map[string]any{"name": "work", "folder": work}}) {
		t.Fatalf("%v", doc)
	}
	// list writes nothing.
	if after := tree(t, d.base); after != before {
		t.Fatalf("list wrote something")
	}

	// With no file: an empty list, and still nothing written.
	fresh := newDesk(t)
	r = fresh.run("workspace", "list", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); len(doc["workspaces"].([]any)) != 0 || doc["active"] != "" {
		t.Fatalf("%v", doc)
	}
	if exists(fresh.cfgPath) {
		t.Fatal("list created the file")
	}
}

// --- 3.5 usage errors ---

func TestWorkspaceUsage(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	before := d.configBytes()
	for _, args := range [][]string{
		{"workspace"}, {"workspace", "--json"}, {"workspace", "frobnicate"}, {"workspace", "list", "extra"},
		{"workspace", "add", "only-name"}, {"workspace", "add", "a", "b", "c"}, {"workspace", "rename", "a"},
		{"workspace", "remove"}, {"workspace", "use"}, {"workspace", "use", "a", "b"}, {"workspace", "list", "--bogus"},
		{"workspace", "add", "", d.notes}, {"workspace", "use", "  "}, {"workspace", "list", "--json=maybe"},
	} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		if !strings.Contains(r.stderr, "idxr workspace --help") {
			t.Errorf("%q: %q", args, r.stderr)
		}
	}
	r := d.run("workspace")
	if !strings.Contains(r.stderr, "list, add, rename, remove, or use") {
		t.Fatalf("%q", r.stderr)
	}
	// A usage error with --json still writes one document.
	r = d.run("workspace", "--json")
	doc, _ := document(t, r.stdout)
	if doc["ok"] != false || !strings.Contains(doc["error"].(string), "subcommand") {
		t.Fatalf("%v", doc)
	}
	if r := d.run("workspace", "--help"); r.status != exitOK || !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%+v", r)
	}
	// A hostile subcommand is not echoed raw.
	r = d.run("workspace", "\x1b[2Jx")
	if strings.Contains(r.stderr, "\x1b") {
		t.Fatalf("%q", r.stderr)
	}
	d.unchanged(before)
}

// --- 3.2 add and use ---

func TestWorkspaceAdd(t *testing.T) {
	d := newDesk(t)
	// Adding to an empty list, with no file yet, makes it active.
	r := d.run("workspace", "add", "notes", d.notes)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "It is the active workspace.") {
		t.Fatalf("%q", r.stdout)
	}
	raw := d.rawConfig()
	if raw["active"] != "notes" || len(rawWorkspaces(raw)) != 1 || raw["version"] != 2.0 {
		t.Fatalf("%v", raw)
	}
	if info, _ := os.Stat(d.cfgPath); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}

	// A second one is added after it and is not active. A relative folder
	// is stored resolved.
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "a.md", "# A\n")
	t.Chdir(filepath.Dir(work))
	r = d.run("workspace", "add", "--json", "Work", "work")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["active"] != "notes" || len(doc["workspaces"].([]any)) != 2 ||
		doc["workspaces"].([]any)[1].(map[string]any)["folder"] != work {
		t.Fatalf("%v", doc)
	}

	before := d.configBytes()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"NOTES", filepath.Join(d.base, "home")}, "exists already"},
		{[]string{"other", d.notes}, "is the folder of the workspace notes"},
		{[]string{"other", d.notes + "/"}, "is the folder of the workspace notes"},
		{[]string{"other", filepath.Join(d.base, "gone")}, "older does not exist: " + filepath.Join(d.base, "gone")},
		{[]string{"other", d.base}, "contains idxr's own directory"},
		{[]string{"other", filepath.Join(d.notes, "pricing.md")}, "ot a folder"},
		{[]string{"-bad", d.notes}, "Flag provided but not defined"},
		{[]string{"a b", work}, "is not 1 to 64 characters"},
		{[]string{"x\x1b[2J", work}, "is not 1 to 64 characters"},
	} {
		r := d.run(append([]string{"workspace", "add"}, c.args...)...)
		if r.status == exitOK || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%q: %d %q", c.args, r.status, r.stderr)
		}
		if strings.Contains(r.stderr, "\x1b") {
			t.Errorf("%q: raw escape in %q", c.args, r.stderr)
		}
		d.unchanged(before)
	}
	// A folder reached through a link is the same folder.
	link := filepath.Join(d.base, "link")
	if err := os.Symlink(d.notes, link); err != nil {
		t.Fatal(err)
	}
	if r := d.run("workspace", "add", "linked", link); r.status != exitFailure || !strings.Contains(r.stderr, "workspace notes") {
		t.Fatalf("%+v", r)
	}
	// "--" ends the flags, so a name that starts with "-" reaches the name
	// rule and is refused there, as a refused change.
	if r := d.run("workspace", "add", "--", "-x", work); r.status != exitFailure {
		t.Fatalf("%+v", r)
	}
	d.unchanged(before)
}

// Task 4.4: a workspace folder may not overlap the mail folder.
func TestWorkspaceAddRefusesTheMailFolder(t *testing.T) {
	d := newDesk(t)
	mailDir := filepath.Join(d.base, "mailbox")
	d.configure(func(c *config.Config) { c.Mail = config.Mail{Address: "a@example.com", Folder: mailDir} })
	before := d.configBytes()
	d.write(filepath.Join(mailDir, "x"), "a.md", "# A\n")
	r := d.run("workspace", "add", "mail", mailDir)
	if r.status != exitFailure || !strings.Contains(r.stderr, "overlaps the indexed folder") {
		t.Fatalf("%+v", r)
	}
	d.unchanged(before)
}

func TestWorkspaceUse(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	r := d.run("workspace", "use", "WORK")
	wantStatus(t, r, exitOK)
	if raw := d.rawConfig(); raw["active"] != "work" {
		t.Fatalf("%v", raw)
	}
	// The commands now use it.
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["folder"] != work {
		t.Fatalf("%v", doc)
	}

	before := d.configBytes()
	r = d.run("workspace", "use", "ghost")
	if r.status != exitFailure || !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%+v", r)
	}
	// A workspace whose folder is missing is refused, and the folder named.
	if err := os.RemoveAll(d.notes); err != nil {
		t.Fatal(err)
	}
	r = d.run("workspace", "use", "default", "--json")
	if r.status != exitFailure || !strings.Contains(r.stderr, d.notes) {
		t.Fatalf("%+v", r)
	}
	if doc, _ := document(t, r.stdout); doc["active"] != "work" || doc["ok"] != false {
		t.Fatalf("%v", doc)
	}
	d.unchanged(before)
}

// --- 3.3 remove ---

func TestWorkspaceRemove(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	indexBefore := tree(t, d.cache)
	notesBefore := tree(t, d.notes)

	// Removing the active one makes the first remaining one active.
	r := d.run("workspace", "remove", "default")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "are kept") || !strings.Contains(r.stdout, "now work") {
		t.Fatalf("%q", r.stdout)
	}
	raw := d.rawConfig()
	if raw["active"] != "work" || len(rawWorkspaces(raw)) != 1 {
		t.Fatalf("%v", raw)
	}
	// Nothing on disk is deleted: not the folder, not the index.
	if tree(t, d.notes) != notesBefore || tree(t, d.cache) != indexBefore {
		t.Fatal("remove changed a folder or the cache")
	}

	// Adding the folder again finds its index: nothing is read again.
	wantStatus(t, d.run("workspace", "add", "notes", d.notes), exitOK)
	r = d.run("index", "--json", "--quiet", "--workspace", "notes")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["indexed"] != 0.0 || doc["unchanged"] == 0.0 {
		t.Fatalf("the index was not reused: %v", doc)
	}

	// Removing the last leaves an empty list; index and ask then refuse.
	wantStatus(t, d.run("workspace", "remove", "notes"), exitOK)
	r = d.run("workspace", "remove", "work", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); len(doc["workspaces"].([]any)) != 0 || doc["active"] != "" {
		t.Fatalf("%v", doc)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatal("the folder was deleted")
	}
	for _, args := range [][]string{{"index"}, {"ask", "pricing floor"}} {
		r := d.run(args...)
		if r.status != exitFailure || !strings.Contains(r.stderr, "holds no workspace") || !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("%q: %+v", args, r)
		}
	}
	// A folder for the run still works.
	wantStatus(t, d.run("index", "--quiet", "--folder", d.notes), exitOK)

	r = d.run("workspace", "remove", "ghost")
	if r.status != exitFailure || !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%+v", r)
	}
}

// --- 3.4 rename ---

func TestWorkspaceRename(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	r := d.run("workspace", "rename", "default", "notes")
	wantStatus(t, r, exitOK)
	raw := d.rawConfig()
	if raw["active"] != "notes" || rawWorkspaces(raw)[0].(map[string]any)["name"] != "notes" ||
		rawWorkspaces(raw)[0].(map[string]any)["folder"] != d.notes {
		t.Fatalf("%v", raw)
	}
	// A case-only rename keeps it active.
	wantStatus(t, d.run("workspace", "rename", "notes", "Notes"), exitOK)
	if raw := d.rawConfig(); raw["active"] != "Notes" {
		t.Fatalf("%v", raw)
	}
	// Renaming another does not change the active one.
	wantStatus(t, d.run("workspace", "rename", "work", "job"), exitOK)
	if raw := d.rawConfig(); raw["active"] != "Notes" || rawWorkspaces(raw)[1].(map[string]any)["folder"] != work {
		t.Fatalf("%v", raw)
	}

	before := d.configBytes()
	for _, c := range []struct{ old, new, want string }{
		{"job", "NOTES", "named Notes exists already"},
		{"ghost", "x", "idxr workspace list"},
		{"job", "no/slash", "is not 1 to"},
	} {
		r := d.run("workspace", "rename", c.old, c.new)
		if r.status != exitFailure || !strings.Contains(r.stderr, c.want) {
			t.Errorf("%v: %+v", c, r)
		}
	}
	d.unchanged(before)

	// A save that fails leaves the old name.
	if os.Geteuid() != 0 {
		dir := filepath.Dir(d.cfgPath)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		r = d.run("workspace", "rename", "job", "work")
		os.Chmod(dir, 0o700)
		if r.status != exitFailure || !strings.Contains(r.stderr, "was not written") {
			t.Fatalf("%+v", r)
		}
		d.unchanged(before)
	}
}

// A file this build cannot read is not replaced.
func TestWorkspaceRefusesANewerFile(t *testing.T) {
	d := newDesk(t)
	d.writeConfig(`{"version": 9, "workspaces": []}`)
	before := d.configBytes()
	r := d.run("workspace", "add", "notes", d.notes)
	if r.status != exitFailure || !strings.Contains(r.stderr, "version 9") {
		t.Fatalf("%+v", r)
	}
	d.unchanged(before)
}

// --- 4.1 every entry point selects a workspace ---

func TestRunsSelectAWorkspace(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	before := d.configBytes()
	folderOf := func(args ...string) string {
		t.Helper()
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		return doc["folder"].(string)
	}
	if got := folderOf("index", "--json", "--quiet"); got != d.notes {
		t.Fatalf("active: %s", got)
	}
	if got := folderOf("index", "--json", "--quiet", "--workspace", "work"); got != work {
		t.Fatalf("flag: %s", got)
	}
	d.environ["IDXR_WORKSPACE"] = "work"
	if got := folderOf("index", "--json", "--quiet"); got != work {
		t.Fatalf("variable: %s", got)
	}
	if got := folderOf("index", "--json", "--quiet", "--workspace", "default"); got != d.notes {
		t.Fatalf("the flag beats the variable: %s", got)
	}
	// IDXR_FOLDER wins for a run, also over IDXR_WORKSPACE.
	d.environ["IDXR_FOLDER"] = d.notes
	if got := folderOf("index", "--json", "--quiet"); got != d.notes {
		t.Fatalf("folder over workspace: %s", got)
	}
	d.environ = map[string]string{}

	// ask and doctor select as well. With no chat model ask has no answer
	// to write, and it says which folder it used.
	r := d.run("ask", "--workspace", "work", "spring milestones")
	if !strings.Contains(r.stderr, "Indexed "+work+":") {
		t.Fatalf("%+v", r)
	}
	r = d.run("doctor", "--json", "--workspace", "work")
	if doc, _ := document(t, r.stdout); !strings.Contains(checks(t, doc)["folder"]["detail"].(string), "workspace work: "+work) {
		t.Fatalf("%v", doc)
	}
	// config shows it, with the active one still marked.
	r = d.run("config", "--workspace", "work")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "default  "+d.notes+"  (active)\n") || !strings.Contains(r.stdout, "work     "+work+"  (selected)\n") ||
		!strings.Contains(r.stdout, "folder         "+work+"\n") || !strings.Contains(r.stdout, "overrides      --workspace\n") {
		t.Fatalf("%s", r.stdout)
	}
	// None of it is saved.
	d.unchanged(before)
}

func TestWorkspaceAndFolderAreNotMixed(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	before := d.configBytes()
	for _, args := range [][]string{
		{"index", "--workspace", "work", "--folder", work},
		{"index", "--workspace", "work", work},
		{"ask", "--workspace", "work", "--folder", work, "question"},
		{"doctor", "--workspace", "work", "--folder", work},
		{"index", "--workspace", ""}, {"ask", "--workspace", " ", "q"}, {"doctor", "--workspace", ""},
		{"index", "--json", "--workspace", "work", work},
	} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		if wantsJSON(args) {
			document(t, r.stdout)
		}
	}
	if exists(d.cache) {
		t.Fatal("a refused run created the cache")
	}
	// config accepts both, and shows the folder for the run.
	r := d.run("config", "--json", "--workspace", "work", "--folder", d.notes)
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["config"].(map[string]any)["folder"] != d.notes {
		t.Fatalf("%v", doc)
	}
	// IDXR_WORKSPACE with --folder is allowed: the folder wins.
	d.environ["IDXR_WORKSPACE"] = "work"
	r = d.run("index", "--json", "--quiet", "--folder", d.notes)
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["folder"] != d.notes {
		t.Fatalf("%v", doc)
	}
	d.unchanged(before)
}

// Task 2.2: an unknown name names the list command, with status 1.
func TestAnUnknownWorkspace(t *testing.T) {
	d := newDesk(t)
	d.twoWorkspaces()
	before := d.configBytes()
	for _, args := range [][]string{
		{"index", "--workspace", "ghost"}, {"ask", "--workspace", "ghost", "q"}, {"config", "--workspace", "ghost"},
	} {
		r := d.run(args...)
		if r.status != exitFailure || !strings.Contains(r.stderr, `no workspace named "ghost"`) ||
			!strings.Contains(r.stderr, "idxr workspace list") {
			t.Errorf("%q: %+v", args, r)
		}
	}
	r := d.run("doctor", "--workspace", "ghost")
	if r.status != exitFailure || !strings.Contains(r.stdout, "idxr workspace list") {
		t.Fatalf("%+v", r)
	}
	d.environ["IDXR_WORKSPACE"] = "ghost\x1b]0;pwned\x07"
	for _, args := range [][]string{{"index"}, {"config"}, {"mail", "status"}} {
		r := d.run(args...)
		if r.status != exitFailure || !strings.Contains(r.stderr, "idxr workspace list") || strings.ContainsAny(r.stderr+r.stdout, "\x1b\x07") {
			t.Errorf("%q: %+v", args, r)
		}
	}
	d.unchanged(before)
	if exists(d.cache) {
		t.Fatal("an unknown workspace created the cache")
	}
}

// --- 1.5 config set writes a workspace ---

func TestConfigSetWritesTheSelectedWorkspace(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	moved := filepath.Join(d.base, "home", "moved")
	d.write(moved, "m.md", "# M\n")

	// The active one's folder changes, its name stays.
	wantStatus(t, d.run("config", "set", "--folder", moved), exitOK)
	raw := d.rawConfig()
	ws := rawWorkspaces(raw)
	if raw["active"] != "default" || ws[0].(map[string]any)["folder"] != moved || ws[0].(map[string]any)["name"] != "default" ||
		ws[1].(map[string]any)["folder"] != work {
		t.Fatalf("%v", raw)
	}
	if _, has := raw["folder"]; has {
		t.Fatalf("a folder key was written: %v", raw)
	}

	// --workspace names the entry; the active one stays.
	other := filepath.Join(d.base, "home", "other")
	d.write(other, "o.md", "# O\n")
	wantStatus(t, d.run("config", "set", "--workspace", "work", "--folder", other), exitOK)
	raw = d.rawConfig()
	if raw["active"] != "default" || rawWorkspaces(raw)[1].(map[string]any)["folder"] != other {
		t.Fatalf("%v", raw)
	}

	// The environment is a write input: IDXR_WORKSPACE selects, IDXR_FOLDER
	// is written.
	d.environ["IDXR_WORKSPACE"], d.environ["IDXR_FOLDER"] = "work", work
	wantStatus(t, d.run("config", "set"), exitOK)
	raw = d.rawConfig()
	if raw["active"] != "default" || rawWorkspaces(raw)[1].(map[string]any)["folder"] != work {
		t.Fatalf("%v", raw)
	}
	d.environ = map[string]string{}

	// A folder another workspace names is refused, and nothing is written.
	before := d.configBytes()
	r := d.run("config", "set", "--folder", work)
	if r.status != exitFailure || !strings.Contains(r.stderr, work) {
		t.Fatalf("%+v", r)
	}
	// The cache directory is refused as before.
	r = d.run("config", "set", "--folder", d.base)
	if r.status != exitFailure || !strings.Contains(r.stderr, "contains idxr's own directory") {
		t.Fatalf("%+v", r)
	}
	// An unknown workspace is refused.
	if r := d.run("config", "set", "--workspace", "ghost", "--folder", moved); r.status != exitFailure {
		t.Fatalf("%+v", r)
	}
	d.unchanged(before)

	// Another workspace's folder missing does not stop a write; config
	// reports it.
	if err := os.RemoveAll(work); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("config", "set", "--chat", "none"), exitOK)
	r = d.run("config")
	if r.status != exitFailure || !strings.Contains(r.stderr, "workspace work: folder does not exist") {
		t.Fatalf("%+v", r)
	}
}

func TestConfigSetCreatesTheFirstWorkspace(t *testing.T) {
	d := newDesk(t)
	if err := config.Save(d.cfgPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	// An empty list is a problem that names the setup screen.
	r := d.run("config", "--json")
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); !strings.Contains(doc["problems"].([]any)[0].(string), "idxr --setup") {
		t.Fatalf("%v", doc)
	}
	wantStatus(t, d.run("config", "set", "--folder", d.notes), exitOK)
	raw := d.rawConfig()
	if raw["active"] != "default" || !reflect.DeepEqual(rawWorkspaces(raw), []any{map[string]any{"name": "default", "folder": d.notes}}) {
		t.Fatalf("%v", raw)
	}
}

// --- 4.4 the mail folder against every workspace ---

func TestMailFolderAgainstEveryWorkspace(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	inWork := filepath.Join(work, "mail")
	r := d.run("config", "--mail-address", "a@example.com", "--mail-folder", inWork)
	if r.status != exitFailure || !strings.Contains(r.stderr, "overlaps the indexed folder "+work) {
		t.Fatalf("%+v", r)
	}
	for _, sub := range []string{"setup", "sync", "status"} {
		d.environ = map[string]string{"IDXR_MAIL_ADDRESS": "a@example.com", "IDXR_MAIL_FOLDER": inWork}
		r := d.run("mail", sub)
		if r.status == exitOK || !strings.Contains(r.stderr, "overlaps the indexed folder "+work) {
			t.Fatalf("%s: %+v", sub, r)
		}
	}
	// A folder for the run counts too.
	run := filepath.Join(d.base, "home", "run")
	d.write(run, "r.md", "# R\n")
	d.environ = map[string]string{"IDXR_FOLDER": run}
	r = d.run("config", "--mail-address", "a@example.com", "--mail-folder", filepath.Join(run, "mail"))
	if r.status != exitFailure || !strings.Contains(r.stderr, "overlaps the indexed folder "+run) {
		t.Fatalf("%+v", r)
	}
}

// A folder reached through a symbolic link is another workspace's folder.
func TestConfigSetRefusesALinkToAnotherWorkspace(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	link := filepath.Join(d.base, "link")
	if err := os.Symlink(work, link); err != nil {
		t.Fatal(err)
	}
	// The stored folder is the link; the folder given is the target.
	cfg, _, _ := config.Load(d.cfgPath)
	cfg.Workspaces[1].Folder = link
	if err := config.Save(d.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	before := d.configBytes()
	r := d.run("config", "set", "--folder", work)
	if r.status != exitFailure || !strings.Contains(r.stderr, "workspace work already") {
		t.Fatalf("%+v", r)
	}
	d.unchanged(before)
}
