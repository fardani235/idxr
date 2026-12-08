package doctor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
)

func workspaceChecks(r Report) []Check {
	var out []Check
	for _, c := range r.Checks {
		if c.Name == CheckWorkspace {
			out = append(out, c)
		}
	}
	return out
}

// Task 4.2: the report names the examined workspace, and a missing folder of
// another workspace is a skip that names it.
func TestReportNamesTheWorkspace(t *testing.T) {
	b := newBench(t)
	work := filepath.Join(b.base, "work")
	b.write(work, "plan.md", "# Plan\n\nMilestones.\n")
	gone := filepath.Join(b.base, "gone")
	b.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces,
			config.Workspace{Name: "work", Folder: work}, config.Workspace{Name: "away", Folder: gone})
	})
	before, _ := os.ReadFile(b.cfgPath)

	r := b.run()
	want(t, r, CheckWorkspaces, OK, "3 workspaces, default is active", "")
	want(t, r, CheckFolder, OK, "workspace default: "+b.notes+", 2 supported files", "")
	skips := workspaceChecks(r)
	if len(skips) != 1 || skips[0].Status != Skip || !strings.Contains(skips[0].Detail, "away: "+gone+" does not exist") {
		t.Fatalf("%+v", skips)
	}
	// The order: the workspaces, the skips, then the folder.
	if got := strings.Join(names(r)[:5], ","); got != "runtime,configuration,workspaces,workspace,folder" {
		t.Fatalf("%s", got)
	}
	if !r.OK() {
		t.Fatalf("a missing folder of another workspace failed the report: %+v", r)
	}

	// The option selects; the variable selects; the option wins.
	o := b.options()
	o.Workspace = "WORK"
	r = Run(t.Context(), o)
	want(t, r, CheckWorkspaces, OK, "default is active, work is examined", "")
	want(t, r, CheckFolder, OK, "workspace work: "+work+", 1 supported file", "")
	b.environ["IDXR_WORKSPACE"] = "work"
	want(t, b.run(), CheckFolder, OK, "workspace work: ", "")
	o = b.options()
	o.Workspace = "default"
	want(t, Run(t.Context(), o), CheckFolder, OK, "workspace default: ", "")

	// The examined workspace's folder missing is a fail naming both.
	b.environ["IDXR_WORKSPACE"] = "away"
	r = b.run()
	want(t, r, CheckFolder, Fail, "workspace away: folder does not exist: "+gone, "idxr workspace list")
	c := get(t, r, CheckFolder)
	if !strings.Contains(c.Hint, "IDXR_WORKSPACE") || !strings.Contains(c.Hint, "IDXR_FOLDER") {
		t.Fatalf("hint %q", c.Hint)
	}
	if len(workspaceChecks(r)) != 0 {
		t.Fatalf("the examined workspace was reported as a skip too: %+v", workspaceChecks(r))
	}
	if r.OK() {
		t.Fatal("a missing examined folder passed")
	}

	// A folder for the run wins, and no workspace is named.
	b.environ["IDXR_FOLDER"] = work
	r = b.run()
	if c := get(t, r, CheckFolder); c.Status != OK || strings.Contains(c.Detail, "workspace") {
		t.Fatalf("%+v", c)
	}
	delete(b.environ, "IDXR_FOLDER")

	// An unknown name fails the folder check with the list hint; the
	// configuration check still passes.
	b.environ["IDXR_WORKSPACE"] = "ghost\x1b[2J"
	r = b.run()
	want(t, r, CheckConfiguration, OK, b.cfgPath, "")
	want(t, r, CheckFolder, Fail, "no workspace named", "idxr workspace list")
	if c := get(t, r, CheckFolder); strings.Contains(c.Detail, "\x1b") {
		t.Fatalf("unescaped: %q", c.Detail)
	}
	want(t, r, CheckIndex, Skip, "the workspace does not exist", "")
	delete(b.environ, "IDXR_WORKSPACE")

	// The same unknown name with a folder for the run is still a failure:
	// index and ask refuse it, so the report must not say the machine is fine.
	b.environ["IDXR_WORKSPACE"] = "ghost"
	b.environ["IDXR_FOLDER"] = b.notes
	r = b.run()
	want(t, r, CheckFolder, Fail, "no workspace named", "idxr workspace list")
	if r.OK() {
		t.Fatal("an unknown workspace passed when a folder was given")
	}
	delete(b.environ, "IDXR_WORKSPACE")
	delete(b.environ, "IDXR_FOLDER")

	// The doctor writes nothing.
	if now, _ := os.ReadFile(b.cfgPath); string(now) != string(before) {
		t.Fatal("the configuration changed")
	}
	if _, err := os.Stat(b.cache); err == nil {
		entries, _ := os.ReadDir(b.cache)
		if len(entries) != 0 {
			t.Fatalf("the cache was written: %v", entries)
		}
	}
}

// Task 4.3: an empty list fails with the setup hint.
func TestReportWithNoWorkspace(t *testing.T) {
	b := newBench(t)
	if err := config.Save(b.cfgPath, config.Default()); err != nil {
		t.Fatal(err)
	}
	r := b.run()
	want(t, r, CheckWorkspaces, Skip, "holds no workspace", "")
	want(t, r, CheckFolder, Fail, "holds no workspace", "idxr --setup")
	if r.OK() {
		t.Fatal("an empty list passed")
	}
	// A folder given for the run is examined.
	b.folder = b.notes
	want(t, b.run(), CheckFolder, OK, b.notes, "")
}
