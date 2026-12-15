package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm"
)

// Task 1.3: a folder named with db.folder is a folder of its own.
func TestCheckDBFolder(t *testing.T) {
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
	state := filepath.Join(base, "state", "idxr")
	os.MkdirAll(state, 0o700)
	check := func(folder string) error { return CheckDBFolder(folder, []string{notes}, cache, configPath, state) }
	// A folder of its own is accepted, and need not exist; nothing is made.
	for _, ok := range []string{filepath.Join(base, "schema"), filepath.Join(base, "not", "yet", "there")} {
		if err := check(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
		if _, err := os.Lstat(ok); !os.IsNotExist(err) {
			t.Errorf("%s was created", ok)
		}
	}
	for folder, want := range map[string]string{
		notes:                            "overlaps the indexed folder",
		filepath.Join(notes, "Database"): "overlaps the indexed folder", // inside
		filepath.Join(notes, "a", "b"):   "overlaps the indexed folder",
		base:                             "overlaps the indexed folder", // containing
		cache:                            "idxr's own cache directory",  // the directory itself
		filepath.Join(cache, "schema"):   "inside idxr's own cache directory",
		filepath.Join(base, "cache"):     "contains idxr's own cache directory",
		filepath.Join(base, "config"):    "contains idxr's own configuration directory",
		filepath.Dir(configPath):         "idxr's own configuration directory",
		filepath.Join(base, "config", "idxr", "schema"): "inside idxr's own configuration directory",
		"relative": "not an absolute path",
	} {
		err := check(folder)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", folder, err, want)
		}
	}
	// Both folders are named when they overlap, in either direction.
	for _, folder := range []string{filepath.Join(notes, "Database"), base} {
		if err := check(folder); !strings.Contains(err.Error(), notes) || !strings.Contains(err.Error(), folder) {
			t.Errorf("%v", err)
		}
	}
	// A link that points into the notes is caught.
	link := filepath.Join(base, "link")
	if err := os.Symlink(notes, link); err == nil {
		if err := check(filepath.Join(link, "schema")); err == nil {
			t.Error("a folder reached through a link into the notes was accepted")
		}
	}
	// No indexed folder yet.
	if err := CheckDBFolder(filepath.Join(base, "schema"), nil, cache, configPath, state); err != nil {
		t.Error(err)
	}
}

func TestCheckDBFolderRefusesHomeAndRoot(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for _, folder := range []string{home, filepath.Dir(home), string(filepath.Separator)} {
		err := CheckDBFolder(folder, nil, t.TempDir(), "", t.TempDir())
		if err == nil || !strings.Contains(err.Error(), folder) {
			t.Errorf("%s: %v", folder, err)
		}
	}
	if err := CheckDBFolder(filepath.Join(home, "idxr-db-test-folder"), nil, t.TempDir(), "", t.TempDir()); err != nil {
		t.Errorf("a folder in the home directory: %v", err)
	}
}

func TestCheckDBFolderChecksEveryCorpus(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notes, work, run := filepath.Join(base, "notes"), filepath.Join(base, "work"), filepath.Join(base, "run")
	p := Places{CacheBase: filepath.Join(base, "cache", "idxr"), StateDir: filepath.Join(base, "state", "idxr"), DataBase: filepath.Join(base, "data")}
	cfg := config.Default()
	cfg.Workspaces = []config.Workspace{{Name: "notes", Folder: notes}, {Name: "work", Folder: work}}
	cfg.Folder = run // a folder for one run
	// An empty db.folder is the default and is not checked.
	if err := CheckConfiguredDBFolder(cfg, p); err != nil {
		t.Fatal(err)
	}
	for _, inside := range []string{notes, work, run} {
		cfg.DB.Folder = filepath.Join(inside, "schema")
		err := CheckConfiguredDBFolder(cfg, p)
		if err == nil || !strings.HasPrefix(err.Error(), "db.folder: ") || !strings.Contains(err.Error(), inside) {
			t.Errorf("%s: %v", inside, err)
		}
	}
	cfg.DB.Folder = filepath.Join(base, "schema")
	if err := CheckConfiguredDBFolder(cfg, p); err != nil {
		t.Error(err)
	}
}

// The db commands ignore IDXR_FOLDER, so the folder of a run does not make
// their db.folder check fail, while a workspace folder still does.
func TestCheckConfiguredDBFolderWithoutRun(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notes, run := filepath.Join(base, "notes"), filepath.Join(base, "run")
	p := Places{CacheBase: filepath.Join(base, "cache", "idxr"), StateDir: filepath.Join(base, "state", "idxr"), DataBase: filepath.Join(base, "data")}
	cfg := config.Default()
	cfg.Workspaces = []config.Workspace{{Name: "notes", Folder: notes}}
	cfg.Folder = run
	cfg.DB.Folder = filepath.Join(run, "schema")
	if err := CheckConfiguredDBFolderWithoutRun(cfg, p); err != nil {
		t.Errorf("the run folder was checked: %v", err)
	}
	if err := CheckConfiguredDBFolder(cfg, p); err == nil || !strings.Contains(err.Error(), run) {
		t.Errorf("the config check no longer names the run folder: %v", err)
	}
	cfg.DB.Folder = filepath.Join(notes, "schema")
	if err := CheckConfiguredDBFolderWithoutRun(cfg, p); err == nil || !strings.Contains(err.Error(), notes) {
		t.Errorf("a workspace folder was not checked: %v", err)
	}
}

// The mail folder and db.folder are folders of their own relative to each
// other, whichever is inside the other.
func TestMailAndDBFoldersDoNotOverlap(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mail, db := filepath.Join(base, "mail"), filepath.Join(base, "schema")
	if err := CheckMailAndDBFolders(mail, db); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{mail, mail}, {mail, filepath.Join(mail, "schema")}, {filepath.Join(db, "mail"), db}} {
		err := CheckMailAndDBFolders(pair[0], pair[1])
		if err == nil || !strings.Contains(err.Error(), pair[0]) || !strings.Contains(err.Error(), pair[1]) {
			t.Errorf("%v: %v", pair, err)
		}
	}
	// A folder that is not set overlaps nothing.
	if CheckMailAndDBFolders("", db) != nil || CheckMailAndDBFolders(mail, "") != nil {
		t.Fatal("an empty folder overlapped")
	}

	p := Places{CacheBase: filepath.Join(base, "cache", "idxr"), StateDir: filepath.Join(base, "state", "idxr"), DataBase: filepath.Join(base, "data")}
	cfg := config.Default()
	cfg.Mail.Address = "a@example.com"
	// The default mail folder is compared as well.
	def, _, err := cfg.MailFolder(p.DataBase)
	if err != nil {
		t.Fatal(err)
	}
	if got := ConfiguredMailFolder(cfg, p.DataBase); got != def {
		t.Fatalf("%q", got)
	}
	for _, folder := range []string{def, filepath.Join(def, "schema"), filepath.Dir(def)} {
		cfg.DB.Folder = folder
		if err := CheckConfiguredDBFolder(cfg, p); err == nil || !strings.Contains(err.Error(), "mail folder") {
			t.Errorf("%s: %v", folder, err)
		}
	}
	cfg.Mail = config.Mail{}
	if got := ConfiguredMailFolder(cfg, p.DataBase); got != "" {
		t.Fatalf("mail is not set up, and its folder is %q", got)
	}
}

// Task 7.3: a workspace whose folder overlaps a set db.folder is refused
// when it is added, in both directions.
func TestAddWorkspaceRefusesAnOverlapWithTheDBFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	schema := filepath.Join(base, "out", "schema")
	p := Places{CacheBase: filepath.Join(base, "cache", "idxr"), ConfigPath: filepath.Join(base, "config", "idxr", "config.json"),
		StateDir: filepath.Join(base, "state", "idxr"), DataBase: filepath.Join(base, "data")}
	for _, d := range []string{schema, filepath.Join(schema, "inner"), filepath.Join(base, "notes")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.DB = config.DB{Host: "h", Database: "d", User: "u", Folder: schema}
	for _, folder := range []string{schema, filepath.Join(schema, "inner"), filepath.Join(base, "out")} {
		_, err := AddWorkspace(cfg, "w", folder, p)
		if err == nil || !strings.HasPrefix(err.Error(), "db.folder: ") || !strings.Contains(err.Error(), schema) {
			t.Errorf("%s: %v", folder, err)
		}
	}
	got, err := AddWorkspace(cfg, "w", filepath.Join(base, "notes"), p)
	if err != nil || len(got.Workspaces) != 1 {
		t.Fatalf("%v %+v", err, got.Workspaces)
	}
	// A db.folder that overlaps the mail folder is found here as well.
	cfg.Mail = config.Mail{Address: "a@example.com", Folder: filepath.Join(schema, "mail")}
	if _, err := AddWorkspace(cfg, "w", filepath.Join(base, "notes"), p); err == nil || !strings.Contains(err.Error(), "overlaps the mail folder") {
		t.Errorf("%v", err)
	}
	cfg.Mail = config.Mail{}
	// Without db.folder the default is inside the workspace, and any folder
	// can be added.
	cfg.DB.Folder = ""
	if _, err := AddWorkspace(cfg, "w", schema, p); err != nil {
		t.Fatal(err)
	}
}

func TestDBSecretsAreNamedAfterTheConnection(t *testing.T) {
	var asked []string
	store := &llm.MemorySecrets{}
	db := config.DB{Host: "DB.example.com", Port: 5432, Database: "App", User: "reader"}
	got := DBSecrets(db, func(account string) llm.SecretStore {
		asked = append(asked, account)
		return store
	})
	if got != llm.SecretStore(store) || len(asked) != 1 || asked[0] != "db:reader@db.example.com:5432/App" {
		t.Fatalf("%v", asked)
	}
}
