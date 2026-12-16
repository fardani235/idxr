package main

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/gdocs/gdocstest"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/pgsource"
	"idxr/internal/pgsource/pgsourcetest"
)

// dbPassword is the password of the fake server. It begins with a space and
// holds characters a URL would escape, so a test that passes proves the
// password is taken as it is.
const dbPassword = " s3cr3t/pa55 w@rd"

var dbConnection = config.DB{Host: "db.example.com", Port: 5432, Database: "App", User: "reader", SSLMode: "prefer"}

// dbDesk is a desk whose db command talks to a fake PostgreSQL server.
type dbDesk struct {
	*desk
	cat *pgsourcetest.Catalog
	// opened are the settings each connection was made with, and passwords
	// what it was made with.
	opened    []pgsource.Settings
	passwords []string
}

// gate is the fake server's login: it lets the right password through to
// the catalog and refuses any other the way the real server does, with the
// password echoed back to prove the commands scrub it.
type gate struct {
	inner    pgsource.Catalog
	password string
}

func (g gate) refused() error {
	return &pgsource.CatalogError{Op: "connect", Auth: true,
		Err: errors.New(`password authentication failed for user "reader" with ` + g.password + ` (SQLSTATE 28P01)`)}
}

func (g gate) Verify(ctx context.Context) error {
	if g.password != dbPassword {
		return g.refused()
	}
	return g.inner.Verify(ctx)
}

func (g gate) Read(ctx context.Context, samples int) (*pgsource.Snapshot, error) {
	if g.password != dbPassword {
		return nil, g.refused()
	}
	return g.inner.Read(ctx, samples)
}

func newDBDesk(t *testing.T) *dbDesk {
	d := &dbDesk{desk: newDesk(t), cat: &pgsourcetest.Catalog{Snapshot: dbShop()}}
	d.dbCatalog = func(s pgsource.Settings, password string) (pgsource.Catalog, error) {
		d.opened = append(d.opened, s)
		d.passwords = append(d.passwords, password)
		return gate{inner: d.cat, password: password}, nil
	}
	return d
}

func dbShop() pgsource.Snapshot {
	return pgsource.Snapshot{
		Relations: []pgsource.Relation{
			{OID: 100, Schema: "public", Name: "customers", Kind: pgsource.RelTable, Comment: "Quokkas are customers of the Rottnest Island shop.",
				Columns:     []pgsource.Column{{Name: "id", Type: "bigint", NotNull: true}, {Name: "name", Type: "text"}},
				Constraints: []pgsource.Constraint{{Name: "customers_pkey", Kind: "p", Definition: "PRIMARY KEY (id)"}}},
			{OID: 101, Schema: "public", Name: "big_orders", Kind: pgsource.RelView, Definition: "SELECT 1;",
				Columns: []pgsource.Column{{Name: "id", Type: "bigint"}}},
		},
		Functions: []pgsource.Function{{OID: 200, Schema: "public", Name: "order_total", ArgTypes: "bigint", Arguments: "cust bigint",
			Returns: "numeric", Language: "sql", Volatility: "s", Definition: "CREATE OR REPLACE FUNCTION public.order_total(cust bigint) ..."}},
		Extensions: []pgsource.Extension{{OID: 400, Name: "pgcrypto", Version: "1.3", Schema: "public"}},
	}
}

var dbFiles = []string{"extensions/pgcrypto.md", "public/functions/order-total-bigint.md", "public/tables/customers.md", "public/views/big-orders.md"}

// connect puts a completed setup on the desk: the connection in the
// configuration and the password in the keyring.
func (d *dbDesk) connect(fn func(*config.Config)) {
	d.t.Helper()
	d.configure(func(c *config.Config) {
		c.DB = dbConnection
		if fn != nil {
			fn(c)
		}
	})
	d.vaultOf(dbConnection).Set(dbPassword)
}

func (d *dbDesk) vaultOf(db config.DB) llm.SecretStore {
	account := config.DBAccount(db)
	if d.vault[account] == nil {
		d.vault[account] = &llm.MemorySecrets{}
	}
	return d.vault[account]
}

func (d *dbDesk) dbFolder() string { return filepath.Join(d.notes, pgsource.Folder) }

// dbFilesIn lists the visible files below dir, by path.
func dbFilesIn(dir string) []string {
	out := []string{}
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		if !strings.HasPrefix(filepath.Base(rel), ".") {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// headless is a run without a terminal.
func (d *dbDesk) headless(args ...string) result {
	d.t.Helper()
	return d.runWith(invocation{stdin: strings.NewReader("")}, args...)
}

var (
	dbSharedKeys = []string{"version", "command", "action", "ok", "folder", "problems", "error"}
	dbSyncKeys   = append([]string{"listed", "written", "unchanged", "removed", "failed", "sampled", "dry_run"}, dbSharedKeys...)
	dbStatusKeys = append([]string{"host", "port", "database", "user", "objects", "last_sync", "last_error"}, dbSharedKeys...)
	dbSetupKeys  = append([]string{"host", "port", "database", "user"}, dbSharedKeys...)
)

func dbDoc(t *testing.T, stdout string, keys []string) map[string]any {
	t.Helper()
	doc, got := document(t, stdout)
	want := append([]string{}, keys...)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v\nwant %v", got, want)
	}
	if doc["version"] != 1.0 || doc["command"] != "db" {
		t.Fatalf("%v", doc)
	}
	if _, ok := doc["problems"].([]any); !ok {
		t.Fatalf("problems is not a list: %v", doc["problems"])
	}
	return doc
}

// noPassword fails when a run showed the password, whole or as a URL
// carries it.
func noPassword(t *testing.T, r result) {
	t.Helper()
	for _, s := range []string{dbPassword, strings.TrimSpace(dbPassword), "s3cr3t", "pa55", "w@rd", "w%40rd"} {
		if strings.Contains(r.stdout, s) || strings.Contains(r.stderr, s) {
			t.Fatalf("the output holds %q:\n%s\n%s", s, r.stdout, r.stderr)
		}
	}
}

// filesHold reports whether any file below dir holds text.
func filesHold(t *testing.T, dir, text string) string {
	t.Helper()
	found := ""
	filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), text) {
			found = path
		}
		return nil
	})
	return found
}

// --- 7.1 the commands ---

func TestDBDispatchAndHelp(t *testing.T) {
	if c, rest := dispatch([]string{"db", "sync", "--json"}); c != "db" || !reflect.DeepEqual(rest, []string{"sync", "--json"}) {
		t.Fatalf("%q %v", c, rest)
	}
	// A folder named db is given as ./db.
	if c, _ := dispatch([]string{"./db"}); c != "" {
		t.Fatalf("./db is the command %q", c)
	}
	d := newDBDesk(t)
	for _, args := range [][]string{{"db", "--help"}, {"db", "help"}, {"db", "sync", "--help"}, {"db", "-h"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if r.stdout != "" {
			t.Fatalf("help on standard output: %s", r.stdout)
		}
		for _, want := range []string{"idxr db setup [flags]", "idxr db sync [flags]", "idxr db status [flags]",
			"db:<user>@<host>:<port>/<database>", "IDXR_DB_PASSWORD", "read-only", "--samples N", "at most 5", "--dry-run", "--workspace name",
			"--db-host host", "IDXR_DB_HOST", "--db-port port", "--db-database name", "--db-user name", "--db-sslmode mode", "--db-folder folder",
			"can hold secrets", "Samples are off by default", "a remote model", "role that can only\nread", "Only sslmode verify-full checks which server answers",
			"Database/<schema>/tables/<name>.md", "Database/extensions/<name>.md", ".idxr-db.db", "256 KiB",
			"idxr index --folder <db.folder>", "ignores IDXR_FOLDER", "opens no index and no model", "status connects to nothing",
			"Exit status: 0 the command completed, also when an object failed", "the database, or the user; 130\nor 143 interrupted"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%v: the help lacks %q", args, want)
			}
		}
	}
	// The help states the limit the code has.
	if pgsource.MaxSamples != 5 || pgsource.MaxBodyBytes != 256<<10 {
		t.Fatal("the help states limits the code does not have")
	}
	if len(d.opened) != 0 {
		t.Fatal("help connected")
	}
}

func TestDBUsageErrors(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	before := tree(t, d.base)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"db"}, "Give a subcommand: setup, sync, or status"},
		{[]string{"db", "remove"}, `Unknown subcommand "remove"`},
		{[]string{"db", "sync", "--folder", d.notes}, "--folder is not used with db"},
		{[]string{"db", "status", "--folder", d.notes}, "--folder is not used with db"},
		{[]string{"db", "setup", "--folder", d.notes}, "--folder is not used with db"},
		{[]string{"db", "sync", d.notes}, "sync takes no argument"},
		{[]string{"db", "status", "extra"}, "status takes no argument"},
		{[]string{"db", "setup", "extra"}, "setup takes no argument"},
		{[]string{"db", "setup", "--workspace", "default"}, "--workspace is not used with setup"},
		{[]string{"db", "setup", "--dry-run"}, "--dry-run is not used with setup"},
		{[]string{"db", "setup", "--samples", "2"}, "--samples is not used with setup"},
		{[]string{"db", "status", "--dry-run"}, "--dry-run is only used with sync"},
		{[]string{"db", "status", "--samples", "2"}, "--samples is only used with sync"},
		{[]string{"db", "sync", "--samples", "-1"}, `"-1" is not one`},
		{[]string{"db", "sync", "--samples", "abc"}, `"abc" is not one`},
		{[]string{"db", "sync", "--samples", ""}, `"" is not one`},
		{[]string{"db", "sync", "--samples", "1.5"}, `"1.5" is not one`},
		{[]string{"db", "sync", "--samples", "+2"}, `"+2" is not one`},
		{[]string{"db", "sync", "--samples", "2 rows"}, "is not one"},
		{[]string{"db", "sync", "--samples"}, "lag needs an argument"},
		{[]string{"db", "sync", "--db-host", "other"}, "--db-host is only used with setup"},
		{[]string{"db", "status", "--db-folder", "/x"}, "--db-folder is only used with setup"},
		{[]string{"db", "sync", "--workspace", ""}, "The workspace given with --workspace is empty"},
		{[]string{"db", "sync", "--nope"}, "lag provided but not defined"},
		{[]string{"db", "setup", "--db-host", ""}, "The value given with --db-host is empty"},
		{[]string{"db", "setup", "--db-port", " "}, "The value given with --db-port is empty"},
		{[]string{"db", "setup", "--password", "x"}, "lag provided but not defined"},
	} {
		r := d.headless(tc.args...)
		if r.status != exitUsage || !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "Run idxr db --help for usage.") || r.stdout != "" {
			t.Errorf("%v: status %d\nstdout: %s\nstderr: %s", tc.args, r.status, r.stdout, r.stderr)
		}
		// With --json the refusal is a document with the shared keys.
		r = d.headless(append([]string{"db", "--json"}, tc.args[1:]...)...)
		if r.status != exitUsage {
			t.Errorf("%v --json: status %d", tc.args, r.status)
			continue
		}
		var keys []string
		switch {
		case len(tc.args) < 2 || tc.args[1] == "remove" || strings.HasPrefix(tc.args[1], "-"):
			keys = dbSharedKeys
		case tc.args[1] == "setup":
			keys = dbSetupKeys
		case tc.args[1] == "status":
			keys = dbStatusKeys
		default:
			keys = dbSyncKeys
		}
		if strings.Contains(tc.want, "lag ") {
			keys = dbSharedKeys // the flags were not all read, so no action is known
		}
		doc := dbDoc(t, r.stdout, keys)
		if doc["ok"] != false || !strings.Contains(doc["error"].(string), "Run idxr db --help") {
			t.Errorf("%v: %v", tc.args, doc)
		}
	}
	// A refusal changed nothing: no folder, no state, no keyring entry, and
	// the configuration as it was. Nothing was connected to.
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed something:\n%s\n---\n%s", before, after)
	}
	if len(d.opened) != 0 {
		t.Fatalf("a usage error connected: %v", d.opened)
	}
	if len(d.vault) != 1 {
		t.Fatalf("the keyring holds %v", d.vault)
	}
}

func TestDBBeforeSetup(t *testing.T) {
	d := newDBDesk(t)
	// No configuration at all: both steps are named.
	for _, sub := range []string{"sync", "status"} {
		r := d.run("db", sub)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr --setup") || !strings.Contains(r.stderr, "idxr db setup") {
			t.Fatalf("%s", r.stderr)
		}
	}
	// A configuration without the connection.
	d.configure(nil)
	for _, sub := range []string{"sync", "status"} {
		r := d.run("db", sub, "--json")
		wantStatus(t, r, exitFailure)
		keys := dbSyncKeys
		if sub == "status" {
			keys = dbStatusKeys
		}
		doc := dbDoc(t, r.stdout, keys)
		if doc["ok"] != false || !strings.Contains(doc["error"].(string), "Run idxr db setup first") {
			t.Fatalf("%v", doc)
		}
	}
	// The connection is stored, as idxr config set stores it, and no
	// password can be found: sync names the setup. Status needs none.
	d.configure(func(c *config.Config) { c.DB = dbConnection })
	r := d.run("db", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "There is no password for reader at db.example.com:5432/App in the keyring or in IDXR_DB_PASSWORD") ||
		!strings.Contains(r.stderr, "Run idxr db setup") {
		t.Fatalf("%s", r.stderr)
	}
	wantStatus(t, d.run("db", "status"), exitOK)
	// A machine without a keyring says the same.
	d.noKeyring = true
	r = d.run("db", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "Run idxr db setup") {
		t.Fatalf("%s", r.stderr)
	}
	d.noKeyring = false
	// A workspace that does not exist, and an empty workspace list.
	r = d.run("db", "sync", "--workspace", "nope")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%s", r.stderr)
	}
	d.environ["IDXR_WORKSPACE"] = "nope"
	r = d.run("db", "status")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr workspace list") {
		t.Fatalf("%s", r.stderr)
	}
	delete(d.environ, "IDXR_WORKSPACE")
	d.configure(func(c *config.Config) {
		c.Workspaces, c.Active, c.Folder = nil, "", ""
		c.DB = dbConnection
	})
	for _, sub := range []string{"sync", "status"} {
		r = d.run("db", sub)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The configuration holds no workspace") || !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("%s", r.stderr)
		}
	}
	// None of this connected or created anything in the notes.
	if len(d.opened) != 0 || exists(d.dbFolder()) {
		t.Fatalf("connected %v, folder %v", d.opened, exists(d.dbFolder()))
	}
}

// --- 3.1, 3.2 setup ---

func TestDBSetupWithoutATerminal(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	r := d.headless("db", "setup", "--db-host", "DB.Example.com", "--db-database", "App", "--db-user", "reader")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	// The warning is on standard error, the summary on standard output.
	for _, want := range []string{"Function bodies, column defaults, and comments", "can contain secrets", "sampled rows of your tables are copied into the indexed\n    folder",
		"a remote model", "Samples are off by default: no rows are copied unless --samples is given", "read-only transaction",
		"A read-only database role is recommended", "never in the configuration file"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("the warning lacks %q:\n%s", want, r.stderr)
		}
	}
	if strings.Contains(r.stdout, "Function bodies") {
		t.Fatal("the warning is on standard output")
	}
	if r.stdout != "The database db.example.com:5432/App is set up for the user reader. The files go to the Database folder of the workspace. "+
		"The password is in the keyring. Run idxr db sync next.\n" {
		t.Fatalf("%q", r.stdout)
	}
	// The connection was verified with the values and the password as
	// given, and only then written.
	if len(d.opened) != 1 || d.opened[0] != (pgsource.Settings{Host: "DB.Example.com", Port: 5432, Database: "App", User: "reader", SSLMode: "prefer"}) ||
		d.passwords[0] != dbPassword || d.cat.Verified != 1 || d.cat.Reads != 0 {
		t.Fatalf("%v verified %d read %d", d.opened, d.cat.Verified, d.cat.Reads)
	}
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil || cfg.DB != (config.DB{Host: "DB.Example.com", Port: 5432, Database: "App", User: "reader", SSLMode: "prefer"}) {
		t.Fatalf("%v %+v", err, cfg.DB)
	}
	// The password is in the keyring under the connection's entry, with the
	// host lower-cased, and not in the file.
	if got := d.vaultValues(); !reflect.DeepEqual(got, map[string]string{"db:reader@db.example.com:5432/App": dbPassword}) {
		t.Fatalf("keyring %v", got)
	}
	data, _ := os.ReadFile(d.cfgPath)
	if strings.Contains(string(data), "s3cr3t") || strings.Contains(strings.ToLower(string(data)), "password") {
		t.Fatalf("the file holds the password:\n%s", data)
	}
	if runtimeMode(t, d.cfgPath) != 0o600 {
		t.Fatalf("the file has mode %o", runtimeMode(t, d.cfgPath))
	}
	// The server is not this machine and is not verified: setup says so.
	if !strings.Contains(r.stderr, "sslmode prefer does not check that the server is DB.Example.com") || !strings.Contains(r.stderr, "verify-full") {
		t.Fatalf("%s", r.stderr)
	}
	// Setup made no folder; the next sync does.
	if exists(d.dbFolder()) {
		t.Fatal("setup created the folder")
	}
	wantStatus(t, d.headless("db", "sync"), exitOK)

	// The JSON document, with every value from the variables.
	d2 := newDBDesk(t)
	d2.configure(nil)
	for k, v := range map[string]string{"IDXR_DB_HOST": "127.0.0.1", "IDXR_DB_PORT": "6543", "IDXR_DB_DATABASE": "App", "IDXR_DB_USER": "reader",
		"IDXR_DB_SSLMODE": "require", "IDXR_DB_PASSWORD": dbPassword} {
		d2.environ[k] = v
	}
	r = d2.headless("db", "setup", "--json")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	doc := dbDoc(t, r.stdout, dbSetupKeys)
	if doc["action"] != "setup" || doc["ok"] != true || doc["host"] != "127.0.0.1" || doc["port"] != 6543.0 || doc["database"] != "App" ||
		doc["user"] != "reader" || doc["folder"] != filepath.Join(d2.notes, "Database") || doc["error"] != "" {
		t.Fatalf("%v", doc)
	}
	// This machine needs no warning about the server.
	if strings.Contains(r.stderr, "does not check that the server") {
		t.Fatalf("%s", r.stderr)
	}
	cfg, _, _ = config.Load(d2.cfgPath)
	if cfg.DB != (config.DB{Host: "127.0.0.1", Port: 6543, Database: "App", User: "reader", SSLMode: "require"}) {
		t.Fatalf("%+v", cfg.DB)
	}
}

// Setup records a folder of its own, checked like every other place it is
// set, and names it; nothing is created before the first sync.
func TestDBSetupWithAFolderOfItsOwn(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	out := filepath.Join(d.base, "generated", "schema")
	r := d.headless("db", "setup", "--db-host", "localhost", "--db-database", "App", "--db-user", "reader", "--db-folder", out, "--json")
	wantStatus(t, r, exitOK)
	if doc := dbDoc(t, r.stdout, dbSetupKeys); doc["folder"] != out || doc["ok"] != true {
		t.Fatalf("%v", doc)
	}
	if cfg, _, _ := config.Load(d.cfgPath); cfg.DB.Folder != out {
		t.Fatalf("%+v", cfg.DB)
	}
	if exists(filepath.Join(d.base, "generated")) {
		t.Fatal("setup created the folder")
	}
	r = d.headless("db", "setup")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "The files go to "+out+".") {
		t.Fatalf("%s", r.stdout)
	}
	// An empty --db-folder goes back to the workspace.
	wantStatus(t, d.headless("db", "setup", "--db-folder", ""), exitOK)
	if cfg, _, _ := config.Load(d.cfgPath); cfg.DB.Folder != "" {
		t.Fatalf("%+v", cfg.DB)
	}
	// Setup with no configuration file at all writes one, and the commands
	// then name the workspace that is missing.
	d2 := newDBDesk(t)
	d2.environ["IDXR_DB_PASSWORD"] = dbPassword
	r = d2.headless("db", "setup", "--db-host", "localhost", "--db-database", "App", "--db-user", "reader", "--json")
	wantStatus(t, r, exitOK)
	if doc := dbDoc(t, r.stdout, dbSetupKeys); doc["folder"] != "" {
		t.Fatalf("%v", doc)
	}
	r = d2.headless("db", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The configuration holds no workspace") {
		t.Fatalf("%s", r.stderr)
	}
}

func runtimeMode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 == 0 {
		return 0o600
	}
	return info.Mode().Perm()
}

func TestDBSetupIsMissingAValue(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	before, _ := os.ReadFile(d.cfgPath)
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"db", "setup"}, []string{"--db-host", "IDXR_DB_HOST"}},
		{[]string{"db", "setup", "--db-host", "h"}, []string{"--db-database", "IDXR_DB_DATABASE"}},
		{[]string{"db", "setup", "--db-host", "h", "--db-database", "d"}, []string{"--db-user", "IDXR_DB_USER"}},
	} {
		r := d.headless(tc.args...)
		wantStatus(t, r, exitUsage)
		for _, want := range tc.want {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%v: %s", tc.args, r.stderr)
			}
		}
	}
	// A value that cannot be a setting is refused with what gave it, and
	// nothing is written.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"db", "setup", "--db-host", "h", "--db-database", "d", "--db-user", "u", "--db-port", "70000"}, "db.port"},
		{[]string{"db", "setup", "--db-host", "h", "--db-database", "d", "--db-user", "u", "--db-sslmode", "on"}, "db.sslmode"},
		{[]string{"db", "setup", "--db-host", "a,b", "--db-database", "d", "--db-user", "u"}, "db.host"},
		{[]string{"db", "setup", "--db-host", "h", "--db-database", "d", "--db-user", "u", "--db-folder", "relative"}, "db.folder"},
		{[]string{"db", "setup", "--db-host", "h", "--db-database", "d", "--db-user", "u", "--db-folder", filepath.Join(d.notes, "schema")}, "overlaps the indexed folder"},
		{[]string{"db", "setup", "--db-host", "h", "--db-database", "d", "--db-user", "u", "--db-folder", d.cache}, "idxr's own cache directory"},
	} {
		r := d.headless(tc.args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "Nothing was written") {
			t.Errorf("%v: %s", tc.args, r.stderr)
		}
	}
	after, _ := os.ReadFile(d.cfgPath)
	if string(after) != string(before) || len(d.vaultValues()) != 0 || len(d.opened) != 0 {
		t.Fatalf("a refused setup stored something: %v %v", d.vaultValues(), d.opened)
	}
}

func TestDBSetupOnATerminal(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	asked := 0
	d.readPassword = func() (string, error) { asked++; return dbPassword + "\r\n", nil }
	// The three values are asked for, then the password, unseen.
	r := d.runWith(invocation{typed: "db.example.com\nApp\nreader\n"}, "db", "setup")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	for _, want := range []string{"PostgreSQL host: ", "Database: ", "User: ", "Password for reader at db.example.com:5432/App (not shown): "} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("the prompts lack %q:\n%s", want, r.stderr)
		}
	}
	if asked != 1 || d.passwords[0] != dbPassword {
		t.Fatalf("asked %d times, connected with %q", asked, d.passwords)
	}
	if got := d.vaultValues(); got["db:reader@db.example.com:5432/App"] != dbPassword {
		t.Fatalf("keyring %v", got)
	}
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.DB != dbConnection {
		t.Fatalf("%+v", cfg.DB)
	}
	// A second setup asks for nothing it has, and Enter keeps the password
	// that is set.
	d.readPassword = func() (string, error) { return "\n", nil }
	r = d.runWith(invocation{typed: ""}, "db", "setup", "--db-sslmode", "verify-full")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "PostgreSQL host: ") || !strings.Contains(r.stderr, "press Enter to keep the one that is set") {
		t.Fatalf("%s", r.stderr)
	}
	if d.passwords[1] != dbPassword {
		t.Fatalf("connected with %q", d.passwords[1])
	}
	cfg, _, _ = config.Load(d.cfgPath)
	if cfg.DB.SSLMode != "verify-full" {
		t.Fatalf("%+v", cfg.DB)
	}
	// verify-full needs no warning about the server.
	if strings.Contains(r.stderr, "does not check that the server") {
		t.Fatalf("%s", r.stderr)
	}
	// No answer to a prompt is a usage error, and no password a failure.
	d3 := newDBDesk(t)
	d3.configure(nil)
	r = d3.runWith(invocation{typed: "\n"}, "db", "setup")
	wantStatus(t, r, exitUsage)
	if !strings.Contains(r.stderr, "No host was given") {
		t.Fatalf("%s", r.stderr)
	}
	d3.readPassword = func() (string, error) { return "", nil }
	r = d3.runWith(invocation{typed: "h\nd\nu\n"}, "db", "setup")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "No password was given. Nothing was written.") || len(d3.opened) != 0 {
		t.Fatalf("%s", r.stderr)
	}
	d3.readPassword = func() (string, error) { return "", errors.New("the terminal went away") }
	r = d3.runWith(invocation{typed: "h\nd\nu\n"}, "db", "setup")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The password could not be read") {
		t.Fatalf("%s", r.stderr)
	}
	if cfg, _, _ := config.Load(d3.cfgPath); cfg.DB.Set() || len(d3.vaultValues()) != 0 {
		t.Fatal("a failed setup stored something")
	}
}

func TestDBSetupThatStoresNothing(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	before, _ := os.ReadFile(d.cfgPath)
	args := []string{"db", "setup", "--db-host", "db.example.com", "--db-database", "App", "--db-user", "reader"}
	unchanged := func(what string) {
		t.Helper()
		after, _ := os.ReadFile(d.cfgPath)
		if string(after) != string(before) || len(d.vaultValues()) != 0 {
			t.Fatalf("%s stored something: %v\n%s", what, d.vaultValues(), after)
		}
	}
	// The server refuses the password: status 1, the failure named without
	// the password, and nothing written.
	d.environ["IDXR_DB_PASSWORD"] = "wrong " + dbPassword
	r := d.headless(args...)
	wantStatus(t, r, exitFailure)
	noPassword(t, r)
	if !strings.Contains(r.stderr, "The server at db.example.com:5432 refused the user reader or the password") ||
		!strings.Contains(r.stderr, "[redacted]") || !strings.Contains(r.stderr, "Nothing was written") {
		t.Fatalf("%s", r.stderr)
	}
	unchanged("a refused password")
	r = d.headless(append(args, "--json")...)
	wantStatus(t, r, exitFailure)
	noPassword(t, r)
	if doc := dbDoc(t, r.stdout, dbSetupKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "refused the user reader") {
		t.Fatalf("%v", doc)
	}
	unchanged("a refused password with --json")

	// The server asks for the password in the clear over a connection that
	// is not verified: it is refused, and the message says what to change.
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	d.cat.VerifyErr = &pgsource.CatalogError{Op: "connect", Cleartext: true, Err: errors.New("the server asked for the password in the clear")}
	r = d.headless(args...)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "asked for the password in the clear, and sslmode prefer does not check which server answers") ||
		!strings.Contains(r.stderr, "--db-sslmode verify-full") || !strings.Contains(r.stderr, "Nothing was written") {
		t.Fatalf("%s", r.stderr)
	}
	unchanged("a cleartext request")

	// The server cannot be reached.
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	d.cat.VerifyErr = &pgsource.CatalogError{Op: "connect", Err: errors.New("dial tcp 203.0.113.1:5432: connect: connection refused")}
	r = d.headless(args...)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The connection to db.example.com:5432/App could not be verified") || !strings.Contains(r.stderr, "connection refused") {
		t.Fatalf("%s", r.stderr)
	}
	unchanged("an unreachable server")
	d.cat.VerifyErr = nil

	// No keyring and no variable: setup says where the password can come
	// from, before it connects.
	d.noKeyring = true
	delete(d.environ, "IDXR_DB_PASSWORD")
	opened := len(d.opened)
	for _, in := range []invocation{{stdin: strings.NewReader("")}, {}} {
		r = d.runWith(in, args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "There is no keyring on this machine") || !strings.Contains(r.stderr, "operating system keyring or from IDXR_DB_PASSWORD") ||
			!strings.Contains(r.stderr, "Nothing was written") {
			t.Fatalf("%s", r.stderr)
		}
	}
	// A keyring, no variable, no terminal, and nothing kept from before.
	d.noKeyring = false
	r = d.headless(args...)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "There is no terminal to ask for the database password in") || !strings.Contains(r.stderr, "IDXR_DB_PASSWORD") {
		t.Fatalf("%s", r.stderr)
	}
	if len(d.opened) != opened {
		t.Fatal("setup connected without a password")
	}
	unchanged("a setup without a password")

	// Interrupted while it connects.
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = d.runWith(invocation{stdin: strings.NewReader(""), ctx: ctx, signal: 15}, args...)
	wantStatus(t, r, 143)
	unchanged("an interrupted setup")
}

func TestDBSetupWithoutAKeyring(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	d.noKeyring = true
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	r := d.headless("db", "setup", "--db-host", "localhost", "--db-database", "App", "--db-user", "reader")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	if !strings.Contains(r.stdout, "No keyring is available, so no password was stored: set IDXR_DB_PASSWORD for every sync.") {
		t.Fatalf("%s", r.stdout)
	}
	if len(d.vaultValues()) != 0 {
		t.Fatalf("stored %v", d.vaultValues())
	}
	cfg, _, _ := config.Load(d.cfgPath)
	if !cfg.DB.Set() || cfg.DB.Host != "localhost" {
		t.Fatalf("%+v", cfg.DB)
	}
	// Every sync reads the variable.
	r = d.headless("db", "sync")
	wantStatus(t, r, exitOK)
	if d.passwords[len(d.passwords)-1] != dbPassword {
		t.Fatalf("%q", d.passwords)
	}
	delete(d.environ, "IDXR_DB_PASSWORD")
	r = d.headless("db", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "Run idxr db setup") {
		t.Fatalf("%s", r.stderr)
	}
}

// The keyring is used first by a sync; the variable serves when it is
// empty.
func TestDBPasswordComesFromTheKeyringFirst(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	d.environ["IDXR_DB_PASSWORD"] = "from the environment"
	wantStatus(t, d.headless("db", "sync"), exitOK)
	if d.passwords[0] != dbPassword {
		t.Fatalf("the variable won over the keyring: %q", d.passwords)
	}
	d.vaultOf(dbConnection).Delete()
	r := d.headless("db", "sync")
	wantStatus(t, r, exitFailure)
	if d.passwords[1] != "from the environment" || !strings.Contains(r.stderr, "refused the user reader or the password") ||
		!strings.Contains(r.stderr, "Run idxr db setup") {
		t.Fatalf("%q %s", d.passwords, r.stderr)
	}
	if strings.Contains(r.stderr+r.stdout, "from the environment") {
		t.Fatalf("the output holds the password: %s", r.stderr)
	}
}

// A setup uses the keyring password before IDXR_DB_PASSWORD, with or without
// a terminal, and Enter on a terminal keeps the keyring password.
func TestDBSetupUsesTheKeyringFirst(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	d.environ["IDXR_DB_PASSWORD"] = "from the environment"
	r := d.headless("db", "setup")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	if d.passwords[len(d.passwords)-1] != dbPassword {
		t.Fatalf("the variable won over the keyring in setup: %q", d.passwords)
	}
	if got := d.vaultValues(); !reflect.DeepEqual(got, map[string]string{"db:reader@db.example.com:5432/App": dbPassword}) {
		t.Fatalf("keyring %v", got)
	}
	d.readPassword = func() (string, error) { return "\n", nil }
	r = d.runWith(invocation{typed: ""}, "db", "setup", "--db-sslmode", "require")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	if d.passwords[len(d.passwords)-1] != dbPassword {
		t.Fatalf("Enter on a terminal did not keep the keyring password: %q", d.passwords)
	}
}

func TestDBSetupForAnotherConnection(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	old := config.DBAccount(dbConnection)
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	// A failed setup for another connection keeps the earlier one, in the
	// file and in the keyring.
	d.cat.VerifyErr = &pgsource.CatalogError{Op: "connect", Err: errors.New("no route to host")}
	wantStatus(t, d.headless("db", "setup", "--db-host", "other.example.com"), exitFailure)
	if cfg, _, _ := config.Load(d.cfgPath); cfg.DB != dbConnection {
		t.Fatalf("%+v", cfg.DB)
	}
	if got := d.vaultValues(); !reflect.DeepEqual(got, map[string]string{old: dbPassword}) {
		t.Fatalf("%v", got)
	}
	// A completed one stores the new entry and removes the previous one.
	d.cat.VerifyErr = nil
	wantStatus(t, d.headless("db", "setup", "--db-host", "other.example.com", "--db-user", "auditor"), exitOK)
	if got := d.vaultValues(); !reflect.DeepEqual(got, map[string]string{"db:auditor@other.example.com:5432/App": dbPassword}) {
		t.Fatalf("%v", got)
	}
	if cfg, _, _ := config.Load(d.cfgPath); cfg.DB.Host != "other.example.com" || cfg.DB.User != "auditor" || cfg.DB.Database != "App" {
		t.Fatalf("%+v", cfg.DB)
	}
	// The same connection again keeps its entry.
	wantStatus(t, d.headless("db", "setup", "--db-sslmode", "require"), exitOK)
	if got := d.vaultValues(); len(got) != 1 || got["db:auditor@other.example.com:5432/App"] != dbPassword {
		t.Fatalf("%v", got)
	}
	// A configuration that cannot be written stores nothing in the
	// keyring: the file is a directory.
	d2 := newDBDesk(t)
	d2.environ["IDXR_DB_PASSWORD"] = dbPassword
	if err := os.MkdirAll(filepath.Join(filepath.Dir(d2.cfgPath)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d2.cfgPath, []byte(`{"version": 99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := d2.headless("db", "setup", "--db-host", "h", "--db-database", "d", "--db-user", "u")
	wantStatus(t, r, exitFailure)
	if len(d2.vaultValues()) != 0 || !strings.Contains(r.stderr, "Nothing was written") {
		t.Fatalf("%v %s", d2.vaultValues(), r.stderr)
	}
}

// --- 7.1 sync and status ---

func TestDBSyncAndStatus(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	folder := d.dbFolder()

	// Status before the first sync: zero counts, nothing created, and no
	// connection or keyring read.
	d.asked = nil
	r := d.run("db", "status")
	wantStatus(t, r, exitOK)
	if r.stdout != "host        db.example.com\nport        5432\ndatabase    App\nuser        reader\nfolder      "+folder+
		" (default)\nobjects     0\nlast sync   never; run idxr db sync\nlast error  none\n" {
		t.Fatalf("%q", r.stdout)
	}
	if exists(folder) || len(d.opened) != 0 || len(d.asked) != 0 {
		t.Fatalf("status created %v, connected %v, or read the keyring %v", exists(folder), d.opened, d.asked)
	}
	r = d.run("db", "status", "--json")
	wantStatus(t, r, exitOK)
	doc := dbDoc(t, r.stdout, dbStatusKeys)
	if doc["action"] != "status" || doc["ok"] != true || doc["host"] != "db.example.com" || doc["port"] != 5432.0 || doc["database"] != "App" ||
		doc["user"] != "reader" || doc["objects"] != 0.0 || doc["last_sync"] != "" || doc["last_error"] != "" || doc["folder"] != folder {
		t.Fatalf("%v", doc)
	}

	// A dry run on a workspace with no folder creates none.
	r = d.run("db", "sync", "--dry-run")
	wantStatus(t, r, exitOK)
	if r.stdout != "Dry run for db.example.com:5432/App into "+folder+": 4 objects would be added, 0 updated, and 0 removed; "+
		"4 listed, 0 unchanged, 0 failed. Nothing was written.\n" {
		t.Fatalf("%q", r.stdout)
	}
	if exists(folder) {
		t.Fatal("the dry run created the folder")
	}

	// The sync: the summary on standard output, progress on standard error.
	r = d.run("db", "sync")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	if r.stdout != "Synced the schema of db.example.com:5432/App into "+folder+": 4 listed, 4 written, 0 unchanged, 0 removed, 0 failed.\n" {
		t.Fatalf("%q", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: syncing db.example.com:5432/App into "+folder) {
		t.Fatalf("%s", r.stderr)
	}
	if got := dbFilesIn(folder); !reflect.DeepEqual(got, dbFiles) {
		t.Fatalf("%v", got)
	}
	if !strings.HasPrefix(readFile(t, filepath.Join(folder, "public", "tables", "customers.md")),
		"# customers\n\nKind: table\nSchema: public\nDatabase: App\nObject: table public.customers\n") {
		t.Fatal("the file does not name its object")
	}
	// The connection was made with the configured values and the keyring's
	// password, and the password is in no file.
	if got := d.opened[len(d.opened)-1]; got != (pgsource.Settings{Host: "db.example.com", Port: 5432, Database: "App", User: "reader", SSLMode: "prefer"}) {
		t.Fatalf("%+v", got)
	}
	if found := filesHold(t, d.base, "s3cr3t"); found != "" {
		t.Fatalf("%s holds the password", found)
	}

	// The JSON document, and an unchanged second run.
	r = d.run("db", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = dbDoc(t, r.stdout, dbSyncKeys)
	if doc["action"] != "sync" || doc["ok"] != true || doc["listed"] != 4.0 || doc["written"] != 0.0 || doc["unchanged"] != 4.0 ||
		doc["removed"] != 0.0 || doc["failed"] != 0.0 || doc["sampled"] != 0.0 || doc["dry_run"] != false || doc["folder"] != folder {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stderr, "syncing ") {
		t.Fatal("progress is not on standard error in JSON mode")
	}

	// Status after a sync names the connection, the count, and the time.
	r = d.run("db", "status", "--json")
	wantStatus(t, r, exitOK)
	doc = dbDoc(t, r.stdout, dbStatusKeys)
	if doc["objects"] != 4.0 || doc["last_error"] != "" || len(doc["last_sync"].(string)) != len("2026-12-15T09:00:00Z") {
		t.Fatalf("%v", doc)
	}
	r = d.run("db", "status")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "objects     4\n") || strings.Contains(r.stdout, "never") || !strings.Contains(r.stdout, "last error  none\n") {
		t.Fatalf("%s", r.stdout)
	}

	// A failed object does not fail the command: the status is 0, the
	// problem is on standard error and in the document, and status shows
	// the error afterwards.
	d.cat.Snapshot.Relations[1].Definition = ""
	d.cat.Snapshot.Extensions = nil
	r = d.run("db", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = dbDoc(t, r.stdout, dbSyncKeys)
	if doc["ok"] != true || doc["failed"] != 1.0 || doc["removed"] != 1.0 || doc["listed"] != 3.0 || len(doc["problems"].([]any)) != 1 ||
		!strings.Contains(doc["problems"].([]any)[0].(string), "view public.big_orders") {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stderr, "idxr: view public.big_orders: it could not be rendered") {
		t.Fatalf("%s", r.stderr)
	}
	r = d.run("db", "status")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "objects     3\n") || !strings.Contains(r.stdout, "last error  view public.big_orders: it could not be rendered") {
		t.Fatalf("%s", r.stdout)
	}
	// A dry run on a workspace with the folder changes nothing in it.
	d.cat.Snapshot = dbShop()
	before := tree(t, folder)
	r = d.run("db", "sync", "--dry-run", "--json")
	wantStatus(t, r, exitOK)
	doc = dbDoc(t, r.stdout, dbSyncKeys)
	// The extension is back and would be added; the view's old copy is what
	// the catalog gives again.
	if doc["dry_run"] != true || doc["written"] != 1.0 || doc["unchanged"] != 3.0 || doc["removed"] != 0.0 {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stderr, "idxr: checking ") {
		t.Fatalf("%s", r.stderr)
	}
	if tree(t, folder) != before {
		t.Fatal("the dry run changed the folder")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// --- 6.3 samples through the command ---

func TestDBSamples(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	d.cat.Snapshot.Relations = append(d.cat.Snapshot.Relations,
		pgsource.Relation{OID: 102, Schema: "public", Name: "secret", Kind: pgsource.RelTable, Columns: []pgsource.Column{{Name: "token", Type: "text"}}},
		pgsource.Relation{OID: 103, Schema: "public", Name: "zebra", Kind: pgsource.RelTable, Columns: []pgsource.Column{{Name: "n", Type: "integer"}}})
	d.cat.Rows = map[string][][]string{
		"public.customers": {{"1", "Ann"}, {"2", "Bob"}, {"3", "Cy"}, {"4", "Di"}, {"5", "Ed"}, {"6", "Flo"}, {"7", "Gus"}},
		"public.zebra":     {{"42"}},
	}
	d.cat.Unreadable = map[string]string{"public.secret": "permission denied for table secret (SQLSTATE 42501)"}
	customers := filepath.Join(d.dbFolder(), "public", "tables", "customers.md")

	// Off by default, and with --samples 0.
	for _, args := range [][]string{{"db", "sync"}, {"db", "sync", "--samples", "0"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.Contains(r.stdout, "sampled") || d.cat.Samples[len(d.cat.Samples)-1] != 0 {
			t.Fatalf("%v: %s %v", args, r.stdout, d.cat.Samples)
		}
		if found := filesHold(t, d.dbFolder(), "Sample rows"); found != "" {
			t.Fatalf("%v: %s holds sample rows", args, found)
		}
	}
	// --samples 2: up to two rows of every table, the skipped table
	// reported, the table after it still sampled, and no rows for a view.
	r := d.run("db", "sync", "--samples", "2")
	wantStatus(t, r, exitOK)
	if d.cat.Samples[len(d.cat.Samples)-1] != 2 || !strings.HasSuffix(r.stdout, "0 failed, 2 tables sampled.\n") {
		t.Fatalf("%s %v", r.stdout, d.cat.Samples)
	}
	if !strings.Contains(r.stderr, "idxr: table public.secret: its rows could not be sampled (permission denied for table secret (SQLSTATE 42501))") {
		t.Fatalf("%s", r.stderr)
	}
	text := readFile(t, customers)
	if !strings.Contains(text, "## Sample rows (2 rows read from public.customers, ordered by the primary key)") || !strings.Contains(text, "| 2 | Bob |") ||
		strings.Contains(text, "Cy") {
		t.Fatalf("%s", text)
	}
	if !strings.Contains(readFile(t, filepath.Join(d.dbFolder(), "public", "tables", "zebra.md")), "| 42 |") {
		t.Fatal("the table after the refused one was not sampled")
	}
	if strings.Contains(readFile(t, filepath.Join(d.dbFolder(), "public", "tables", "secret.md")), "Sample rows") ||
		strings.Contains(readFile(t, filepath.Join(d.dbFolder(), "public", "views", "big-orders.md")), "Sample rows") {
		t.Fatal("a table that cannot be read, or a view, holds rows")
	}
	// A value above the limit is capped, and the summary says so.
	for _, n := range []string{"10", "6", "99999999999999999999999"} {
		r = d.run("db", "sync", "--samples", n, "--json")
		wantStatus(t, r, exitOK)
		doc := dbDoc(t, r.stdout, dbSyncKeys)
		if d.cat.Samples[len(d.cat.Samples)-1] != 5 || doc["sampled"] != 2.0 {
			t.Fatalf("--samples %s: asked for %d, %v", n, d.cat.Samples[len(d.cat.Samples)-1], doc)
		}
		if !strings.Contains(r.stderr, "is above the limit; at most 5 rows of a table are copied") {
			t.Fatalf("%s", r.stderr)
		}
	}
	r = d.run("db", "sync", "--samples", "10")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "--samples was above the limit, so at most 5 rows of a table were copied.") {
		t.Fatalf("%s", r.stdout)
	}
	if text := readFile(t, customers); !strings.Contains(text, "(5 rows read") || !strings.Contains(text, "| 5 | Ed |") || strings.Contains(text, "Flo") {
		t.Fatalf("%s", text)
	}
	r = d.run("db", "sync", "--samples", "5")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stdout+r.stderr, "above the limit") {
		t.Fatalf("5 is the limit, not above it: %s", r.stdout)
	}
	// A count that is not valid runs no sync.
	reads := d.cat.Reads
	for _, bad := range []string{"-1", "abc"} {
		wantStatus(t, d.run("db", "sync", "--samples", bad), exitUsage)
	}
	if d.cat.Reads != reads {
		t.Fatal("a sync ran for a count that is not valid")
	}
}

func TestParseSamples(t *testing.T) {
	for text, want := range map[string][3]any{
		"0": {0, false, true}, "1": {1, false, true}, "5": {5, false, true}, " 3 ": {3, false, true}, "05": {5, false, true},
		"6": {5, true, true}, "100": {5, true, true}, "18446744073709551616": {5, true, true},
		"": {0, false, false}, "-1": {0, false, false}, "-0": {0, false, false}, "+1": {0, false, false}, "1.0": {0, false, false},
		"abc": {0, false, false}, "1e1": {0, false, false}, "0x2": {0, false, false}, "２": {0, false, false}, "1 2": {0, false, false},
	} {
		n, capped, ok := parseSamples(text)
		if n != want[0] || capped != want[1] || ok != want[2] {
			t.Errorf("parseSamples(%q) = %d, %v, %v", text, n, capped, ok)
		}
	}
}

func TestDBFailures(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	wantStatus(t, d.run("db", "sync"), exitOK)
	folder := d.dbFolder()
	state := filepath.Join(folder, pgsource.StateFile)

	// The catalog cannot be read: status 1, and no file is removed.
	d.cat.Snapshot = pgsource.Snapshot{}
	d.cat.ReadErr = &pgsource.CatalogError{Op: "read the tables and views", Err: errors.New("server closed the connection (SQLSTATE 08006) " + dbPassword)}
	r := d.run("db", "sync", "--json")
	wantStatus(t, r, exitFailure)
	noPassword(t, r)
	doc := dbDoc(t, r.stdout, dbSyncKeys)
	if doc["ok"] != false || doc["removed"] != 0.0 || !strings.Contains(doc["error"].(string), "The database db.example.com:5432/App could not be read") ||
		!strings.Contains(doc["error"].(string), "No file was changed or removed") {
		t.Fatalf("%v", doc)
	}
	if got := dbFilesIn(folder); !reflect.DeepEqual(got, dbFiles) {
		t.Fatalf("%v", got)
	}
	// The state does not hold the password either, and status shows the
	// failure.
	if data, _ := os.ReadFile(state); strings.Contains(string(data), "s3cr3t") {
		t.Fatal("the state holds the password")
	}
	r = d.run("db", "status")
	wantStatus(t, r, exitOK)
	noPassword(t, r)
	if !strings.Contains(r.stdout, "last error  The last sync stopped") {
		t.Fatalf("%s", r.stdout)
	}
	d.cat.ReadErr = nil
	d.cat.Snapshot = dbShop()

	// Interrupted while reading the catalog: 130, and nothing is removed.
	ctx, cancel := context.WithCancel(context.Background())
	d.cat.OnRead = func(context.Context) { cancel() }
	d.cat.Snapshot.Extensions = nil
	r = d.runWith(invocation{ctx: ctx, signal: 2}, "db", "sync")
	wantStatus(t, r, 130)
	if !strings.Contains(r.stderr, "The db sync was interrupted") || len(dbFilesIn(folder)) != 4 {
		t.Fatalf("%s %v", r.stderr, dbFilesIn(folder))
	}
	d.cat.OnRead = nil
	d.cat.Snapshot = dbShop()

	// Another run holds the lock.
	if unlock := holdWebLock(t, filepath.Join(folder, ".idxr-db.lock")); unlock != nil {
		r = d.run("db", "sync", "--json")
		unlock()
		wantStatus(t, r, exitFailure)
		if doc := dbDoc(t, r.stdout, dbSyncKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "Another db sync is writing this folder") {
			t.Fatalf("%v", doc)
		}
	}

	// A folder that is a file.
	d2 := newDBDesk(t)
	d2.connect(nil)
	os.WriteFile(d2.dbFolder(), []byte("x"), 0o600)
	for _, sub := range []string{"sync", "status"} {
		r = d2.run("db", sub)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "is not a folder") {
			t.Fatalf("%s: %s", sub, r.stderr)
		}
	}

	// A damaged state: status fails without changing anything and names the
	// next sync; the sync repairs it and removes nothing.
	if err := os.WriteFile(state, []byte("this is not a database at all, only some text"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, folder)
	r = d.run("db", "status", "--json")
	wantStatus(t, r, exitFailure)
	doc = dbDoc(t, r.stdout, dbStatusKeys)
	if !strings.Contains(doc["error"].(string), "The db state is damaged") || !strings.Contains(doc["error"].(string), "The next idxr db sync moves it aside") {
		t.Fatalf("%v", doc)
	}
	if tree(t, folder) != before {
		t.Fatal("status changed a damaged state")
	}
	r = d.run("db", "sync")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "could not be read and was moved to .idxr-db.db.damaged-") || !strings.Contains(r.stdout, "4 object files were found and kept") {
		t.Fatalf("%s\n%s", r.stderr, r.stdout)
	}

	// A state from a newer build: both commands fail and leave it alone.
	db, err := sql.Open("sqlite", state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = '7' WHERE key = 'version'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before = tree(t, folder)
	for _, sub := range []string{"status", "sync"} {
		r = d.run("db", sub)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "has version 7") || !strings.Contains(r.stderr, "use the newer idxr") || !strings.Contains(r.stderr, "Nothing was changed") {
			t.Fatalf("%s: %s", sub, r.stderr)
		}
	}
	if tree(t, folder) != before {
		t.Fatal("a newer state was changed")
	}
}

// --- 4.3 the folder belongs to one database ---

func TestDBRefusesAnotherDatabase(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	wantStatus(t, d.run("db", "sync"), exitOK)
	folder := d.dbFolder()
	os.Remove(filepath.Join(folder, ".idxr-db.lock"))

	// Only the case of the host differs: the same database.
	other := dbConnection
	other.Host = "DB.EXAMPLE.COM"
	d.configure(func(c *config.Config) { c.DB = other })
	r := d.run("db", "sync")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "4 unchanged") {
		t.Fatalf("%s", r.stdout)
	}
	os.Remove(filepath.Join(folder, ".idxr-db.lock"))

	// The database differs only in letter case, the host, or the port:
	// another database. Nothing is changed, both are named, no lock is
	// made, and the server is not connected to.
	d.cat.Snapshot = pgsource.Snapshot{}
	for _, change := range []func(*config.DB){
		func(db *config.DB) { db.Database = "app" },
		func(db *config.DB) { db.Host = "other.example.com" },
		func(db *config.DB) { db.Port = 5433 },
	} {
		other = dbConnection
		change(&other)
		d.configure(func(c *config.Config) { c.DB = other })
		d.vaultOf(other).Set(dbPassword)
		before, opened := tree(t, folder), len(d.opened)
		r = d.run("db", "sync", "--json")
		wantStatus(t, r, exitFailure)
		doc := dbDoc(t, r.stdout, dbSyncKeys)
		text := doc["error"].(string)
		if !strings.Contains(text, "were copied from db.example.com:5432/App") || !strings.Contains(text, "the configured database is "+other.Identity()) ||
			!strings.Contains(text, "nothing was changed") {
			t.Fatalf("%s", text)
		}
		if tree(t, folder) != before {
			t.Fatalf("a refused sync changed the folder:\n%s\n---\n%s", before, tree(t, folder))
		}
		if exists(filepath.Join(folder, ".idxr-db.lock")) {
			t.Fatal("a refused sync made a lock file")
		}
		if len(d.opened) != opened+1 || d.cat.Reads != 2 {
			t.Fatalf("opened %d, read %d", len(d.opened)-opened, d.cat.Reads)
		}
		// Status says so too, and still shows what the folder holds.
		r = d.run("db", "status")
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stderr, "were copied from db.example.com:5432/App") || !strings.Contains(r.stdout, "objects     4\n") {
			t.Fatalf("%s\n%s", r.stderr, r.stdout)
		}
	}
	if got := dbFilesIn(folder); !reflect.DeepEqual(got, dbFiles) {
		t.Fatalf("%v", got)
	}
}

// --- 7.1 no index, no model, no egress refusal ---

func TestDBRunsWithAnUnconfirmedRemoteModel(t *testing.T) {
	d := newDBDesk(t)
	d.connect(func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-x"
		c.Remote.URL = "https://api.example.com/v1"
	})
	// The same workspace refuses index: the remote model was not confirmed.
	wantStatus(t, d.run("index"), exitFailure)
	for _, args := range [][]string{{"db", "sync"}, {"db", "status"}, {"db", "sync", "--dry-run"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
	}
	// No index was created or changed, and the cache is as it was.
	dir, file := index.Location(d.cache, d.notes)
	if exists(file) || exists(dir) || exists(d.cache) {
		t.Fatalf("an index was created at %s", dir)
	}
	// The only new entry in the workspace is the managed folder.
	entries, _ := os.ReadDir(d.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"Database", "garden.md", "pricing.md", "scan.pdf"}) {
		t.Fatalf("the folder holds %v", names)
	}
}

func TestDBUsesTheSelectedWorkspace(t *testing.T) {
	d := newDBDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "w.md", "# Work\n")
	elsewhere := filepath.Join(d.base, "home", "elsewhere")
	d.write(elsewhere, "e.md", "# Elsewhere\n")
	d.connect(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	})
	// IDXR_FOLDER is ignored: a folder for one run is not a workspace.
	d.environ["IDXR_FOLDER"] = elsewhere
	wantStatus(t, d.run("db", "sync"), exitOK)
	if !exists(filepath.Join(d.notes, "Database")) || exists(filepath.Join(elsewhere, "Database")) {
		t.Fatal("IDXR_FOLDER chose the folder")
	}
	r := d.run("db", "sync", "--workspace", "work", "--json")
	wantStatus(t, r, exitOK)
	if doc := dbDoc(t, r.stdout, dbSyncKeys); doc["folder"] != filepath.Join(work, "Database") || doc["written"] != 4.0 {
		t.Fatalf("%v", doc)
	}
	d.environ["IDXR_WORKSPACE"] = "work"
	r = d.run("db", "status", "--json")
	wantStatus(t, r, exitOK)
	if doc := dbDoc(t, r.stdout, dbStatusKeys); doc["folder"] != filepath.Join(work, "Database") || doc["objects"] != 4.0 {
		t.Fatalf("%v", doc)
	}
	if exists(filepath.Join(elsewhere, "Database")) {
		t.Fatal("the folder of the run was written to")
	}
	// The run changed no setting.
	if cfg, _, _ := config.Load(d.cfgPath); cfg.Active != config.DefaultWorkspace {
		t.Fatalf("active %q", cfg.Active)
	}
}

// --- D1 a folder outside the workspace ---

func TestDBWritesToAFolderOfItsOwn(t *testing.T) {
	d := newDBDesk(t)
	out := filepath.Join(d.base, "generated", "schema")
	d.connect(func(c *config.Config) { c.DB.Folder = out })
	r := d.run("db", "status")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "folder      "+out+"\n") || exists(filepath.Join(d.base, "generated")) {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("db", "sync", "--json")
	wantStatus(t, r, exitOK)
	if doc := dbDoc(t, r.stdout, dbSyncKeys); doc["folder"] != out || doc["written"] != 4.0 {
		t.Fatalf("%v", doc)
	}
	// The files and the hidden state are there, and the workspace gained
	// nothing.
	if got := dbFilesIn(out); !reflect.DeepEqual(got, dbFiles) || !exists(filepath.Join(out, ".idxr-db.db")) {
		t.Fatalf("%v", got)
	}
	if exists(d.dbFolder()) {
		t.Fatal("the workspace gained a Database folder")
	}
	// It is not indexed with the workspace; it can be indexed for a run.
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["total"] != 3.0 {
		t.Fatalf("%v", doc)
	}
	r = d.run("index", "--folder", out, "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["total"] != 4.0 || doc["indexed"] != 4.0 {
		t.Fatalf("%v", doc)
	}
	// A folder that overlaps a corpus is refused by sync and status, and
	// the problem names both folders.
	bad := filepath.Join(d.notes, "schema")
	d.configure(func(c *config.Config) {
		c.DB = dbConnection
		c.DB.Folder = bad
	})
	for _, sub := range []string{"sync", "status"} {
		r = d.run("db", sub)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "db.folder: the database folder "+bad+" overlaps the indexed folder "+d.notes) {
			t.Fatalf("%s: %s", sub, r.stderr)
		}
	}
	if exists(bad) {
		t.Fatal("a refused folder was created")
	}
}

// The db commands ignore IDXR_FOLDER, so a run folder that overlaps db.folder
// does not refuse them; a workspace folder that overlaps it still does.
func TestDBIgnoresTheRunFolderForDBFolder(t *testing.T) {
	d := newDBDesk(t)
	run := filepath.Join(d.base, "home", "run")
	d.write(run, "r.md", "# Run\n")
	out := filepath.Join(run, "schema")
	d.environ["IDXR_FOLDER"] = run
	d.connect(func(c *config.Config) { c.DB.Folder = out })

	r := d.run("db", "sync")
	wantStatus(t, r, exitOK)
	if !exists(filepath.Join(out, ".idxr-db.db")) || len(dbFilesIn(out)) != 4 {
		t.Fatalf("the db.folder was not written: %v", dbFilesIn(out))
	}
	wantStatus(t, d.run("db", "status"), exitOK)
	// Setup ignores IDXR_FOLDER as well.
	r = d.headless("db", "setup")
	wantStatus(t, r, exitOK)
	if cfg, _, _ := config.Load(d.cfgPath); cfg.DB.Folder != out {
		t.Fatalf("setup changed db.folder: %+v", cfg.DB.Folder)
	}
}

// --- 7.2 the indexer reads the Markdown and skips the hidden files ---

func TestIndexReadsTheDatabaseAndSkipsTheState(t *testing.T) {
	d := newDBDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"They shop on Rottnest Island ", "[1].\n"} }
	d.connect(localChat(srv))
	os.Remove(filepath.Join(d.notes, "scan.pdf"))
	wantStatus(t, d.run("db", "sync"), exitOK)
	folder := d.dbFolder()
	// A journal and a damaged copy, as an interrupted or repaired run
	// leaves them, and temporary files at every level.
	hidden := []string{".idxr-db.db-journal", ".idxr-db.db.damaged-20261215T090000Z", ".tmp-0123456789abcdef",
		"public/.tmp-0123456789abcdef", "public/tables/.tmp-0123456789abcdef", "extensions/.tmp-0123456789abcdef"}
	for _, name := range hidden {
		if err := os.WriteFile(filepath.Join(folder, filepath.FromSlash(name)), []byte("# Hidden\n\nnot a note about quokkas\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".idxr-db.db", ".idxr-db.lock"} {
		if !exists(filepath.Join(folder, name)) {
			t.Fatalf("%s is missing", name)
		}
	}
	before := tree(t, folder)

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	// The two notes of the desk and the four objects; nothing hidden.
	if doc["total"] != 6.0 || doc["files"] != 6.0 || doc["indexed"] != 6.0 || len(doc["problems"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	_, file := index.Location(d.cache, d.notes)
	store, err := index.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	files, err := store.Files()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for p := range files {
		paths = append(paths, filepath.ToSlash(p))
		if strings.Contains(p, ".idxr-db") || strings.Contains(p, ".tmp-") || strings.HasPrefix(filepath.Base(p), ".") {
			t.Errorf("the index holds %s", p)
		}
	}
	sort.Strings(paths)
	if !reflect.DeepEqual(paths, []string{"Database/extensions/pgcrypto.md", "Database/public/functions/order-total-bigint.md",
		"Database/public/tables/customers.md", "Database/public/views/big-orders.md", "garden.md", "pricing.md"}) {
		t.Fatalf("indexed %v", paths)
	}
	// Indexing writes nothing in the folder.
	if after := tree(t, folder); after != before {
		t.Fatalf("indexing changed the folder:\n%s\n---\n%s", before, after)
	}
	// A question cites the table beside a note.
	r = d.run("ask", "where do quokkas shop")
	if r.status != exitOK {
		t.Fatalf("ask: %d %s", r.status, r.stderr)
	}
	if !strings.HasPrefix(r.stdout, "They shop on Rottnest Island [1].\n\n[1] Database/public/tables/customers.md") {
		t.Fatalf("the answer does not cite the table: %s", r.stdout)
	}
	// The next sync removes the temporary files and leaves the rest.
	wantStatus(t, d.run("db", "sync"), exitOK)
	for _, name := range hidden[2:] {
		if exists(filepath.Join(folder, filepath.FromSlash(name))) {
			t.Errorf("%s was left", name)
		}
	}
}

// --- 7.3 the managed folders ---

func TestAFolderWithThreeManagedFoldersIsAccepted(t *testing.T) {
	s := newWebSite(t)
	s.page("/a", "A", "<p>Some words about a page.</p>")
	g, gsrv := newGoogleDesk(t)
	d := &dbDesk{desk: g, cat: &pgsourcetest.Catalog{Snapshot: dbShop()}}
	d.dbCatalog = func(pgsource.Settings, string) (pgsource.Catalog, error) { return d.cat, nil }
	transportOf := newWebDesk(t)
	d.webTransport, d.webWait = transportOf.webTransport, transportOf.webWait
	d.grant(func(c *config.Config) { c.DB = dbConnection })
	d.vaultOf(dbConnection).Set(dbPassword)
	gsrv.Put(gdoc("a", "Alpha", "one"))
	wantStatus(t, d.run("web", "add", s.url("/a")), exitOK)
	wantStatus(t, d.run("web", "sync"), exitOK)
	wantStatus(t, d.run("google", "sync", "--no-pdfs"), exitOK)
	wantStatus(t, d.run("db", "sync"), exitOK)
	// The indexed folder gained Web, Google Docs, Database, and nothing
	// else.
	entries, _ := os.ReadDir(d.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"Database", "Google Docs", "Web", "garden.md", "pricing.md", "scan.pdf"}) {
		t.Fatalf("the folder holds %v", names)
	}
	for _, args := range [][]string{{"config"}, {"index"}, {"web", "status"}, {"google", "status"}, {"db", "status"}} {
		wantStatus(t, d.run(args...), exitOK)
	}
	// The PDF pass adds Drive PDFs, and nothing else.
	gsrv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF-1.4 a paper"))
	wantStatus(t, d.run("google", "sync"), exitOK)
	names = nil
	entries, _ = os.ReadDir(d.notes)
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"Database", "Drive PDFs", "Google Docs", "Web", "garden.md", "pricing.md", "scan.pdf"}) {
		t.Fatalf("the folder holds %v", names)
	}
	// Each source left the others' folders alone.
	for _, args := range [][]string{{"web", "sync"}, {"google", "sync"}, {"db", "sync"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.Contains(r.stderr, "left alone") {
			t.Fatalf("%v: %s", args, r.stderr)
		}
	}
}

// --- 1.1 the configuration ---

func TestConfigShowsAndWritesTheDBSettings(t *testing.T) {
	d := newDBDesk(t)
	d.configure(nil)
	// Not set: config says so and names the setup.
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "db             not set; run idxr db setup (folder Database in the workspace (default))\n") {
		t.Fatalf("%s", r.stdout)
	}
	// config set writes the connection, with the defaults filled.
	r = d.run("config", "set", "--db-host", "localhost", "--db-database", "app", "--db-user", "app")
	wantStatus(t, r, exitOK)
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil || cfg.DB != (config.DB{Host: "localhost", Port: 5432, Database: "app", User: "app", SSLMode: "prefer"}) {
		t.Fatalf("%v %+v", err, cfg.DB)
	}
	r = d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "db             host localhost, port 5432, database app, user app, sslmode prefer, folder Database in the workspace (default)\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	got := doc["config"].(map[string]any)["db"].(map[string]any)
	if !reflect.DeepEqual(got, map[string]any{"host": "localhost", "port": 5432.0, "database": "app", "user": "app", "sslmode": "prefer", "folder": ""}) {
		t.Fatalf("%v", got)
	}
	// Writing the connection does not complete the setup: sync still names
	// it.
	r = d.run("db", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "Run idxr db setup") || !strings.Contains(r.stderr, "does not complete the setup") {
		t.Fatalf("%s", r.stderr)
	}
	// Showing, checking, and writing the settings read no keyring and
	// connect to nothing.
	d.asked, d.opened = nil, nil
	wantStatus(t, d.run("config"), exitOK)
	wantStatus(t, d.run("config", "set", "--db-port", "6543", "--db-sslmode", "verify-full", "--db-folder", filepath.Join(d.base, "schema")), exitOK)
	wantStatus(t, d.run("config", "--db-host", "other.example.com"), exitOK)
	for _, account := range d.asked {
		if strings.HasPrefix(account, "db:") {
			t.Fatalf("the keyring was read for %s", account)
		}
	}
	if len(d.opened) != 0 || d.cat.Verified != 0 {
		t.Fatalf("config connected: %v", d.opened)
	}
	cfg, _, _ = config.Load(d.cfgPath)
	if cfg.DB.Port != 6543 || cfg.DB.SSLMode != "verify-full" || cfg.DB.Folder != filepath.Join(d.base, "schema") {
		t.Fatalf("%+v", cfg.DB)
	}
	// The variables and the flags are named as the sources.
	d.environ["IDXR_DB_PORT"] = "7000"
	r = d.run("config", "--db-sslmode", "require")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "port 7000") || !strings.Contains(r.stdout, "sslmode require") || !strings.Contains(r.stdout, "IDXR_DB_PORT, --db-sslmode") {
		t.Fatalf("%s", r.stdout)
	}
	delete(d.environ, "IDXR_DB_PORT")

	// What cannot be a setting is a problem that names it, and is not
	// written.
	before, _ := os.ReadFile(d.cfgPath)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--db-port", "0"}, "db.port"},
		{[]string{"--db-port", "65536"}, "db.port"},
		{[]string{"--db-port", "abc"}, "db.port"},
		{[]string{"--db-sslmode", "sometimes"}, "db.sslmode"},
		{[]string{"--db-host", "a\nb"}, "db.host"},
		{[]string{"--db-user", "x\x1b[2J"}, "db.user"},
		{[]string{"--db-database", ""}, "db.database is not set"},
		{[]string{"--db-host", "", "--db-user", ""}, "db.host and db.user are not set"},
		{[]string{"--db-folder", "relative/path"}, "db.folder"},
	} {
		for _, set := range []bool{false, true} {
			args := append([]string{"config"}, tc.args...)
			if set {
				args = append([]string{"config", "set"}, tc.args...)
			}
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, tc.want) {
				t.Errorf("%v: %s", args, r.stderr)
			}
		}
	}
	if after, _ := os.ReadFile(d.cfgPath); string(after) != string(before) {
		t.Fatal("a refused value was written")
	}
	// An empty port or sslmode is a mistake to report, not the default.
	for _, flag := range []string{"--db-port", "--db-sslmode"} {
		r := d.run("config", "set", flag, "")
		wantStatus(t, r, exitUsage)
	}
	// Three empty flags clear the connection, and an empty folder selects
	// the default.
	wantStatus(t, d.run("config", "set", "--db-host", "", "--db-database", "", "--db-user", "", "--db-folder", ""), exitOK)
	if cfg, _, _ := config.Load(d.cfgPath); cfg.DB.Set() || cfg.DB.Folder != "" {
		t.Fatalf("%+v", cfg.DB)
	}
}

// --- 1.3 the folder rule, where the settings are checked ---

func TestConfigChecksTheDBFolder(t *testing.T) {
	d := newDBDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "w.md", "# Work\n")
	d.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
		c.DB = dbConnection
	})
	home, _ := os.UserHomeDir()
	for folder, want := range map[string]string{
		d.notes:                                          "overlaps the indexed folder " + d.notes,
		filepath.Join(d.notes, "Database"):               "overlaps the indexed folder " + d.notes,
		filepath.Join(work, "deep", "below"):             "overlaps the indexed folder " + work,
		filepath.Join(d.base, "home"):                    "overlaps the indexed folder",
		d.cache:                                          "idxr's own cache directory",
		filepath.Join(d.cache, "x"):                      "is inside idxr's own cache directory",
		filepath.Dir(d.cache):                            "contains idxr's own cache directory",
		filepath.Dir(d.cfgPath):                          "idxr's own configuration directory",
		filepath.Join(d.base, "config"):                  "contains idxr's own configuration directory",
		filepath.Join(d.base, "state", "idxr", "schema"): "is inside idxr's own state directory",
		filepath.Join(d.base, "state"):                   "contains idxr's own state directory",
		string(filepath.Separator):                       "is the root of a file system",
		home:                                             "is the home directory or holds it",
	} {
		if folder == "" {
			continue
		}
		for _, args := range [][]string{{"config", "--db-folder", folder}, {"config", "set", "--db-folder", folder}} {
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "db.folder: the database folder "+folder) || !strings.Contains(r.stderr, want) {
				t.Errorf("%v: %s", args, r.stderr)
			}
		}
	}
	// The folder of a run is checked as well.
	run := filepath.Join(d.base, "home", "run")
	d.write(run, "r.md", "# Run\n")
	r := d.run("config", "--folder", run, "--db-folder", filepath.Join(run, "schema"))
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "overlaps the indexed folder "+run) {
		t.Fatalf("%s", r.stderr)
	}
	// A folder of its own is accepted, need not exist, and is not created.
	out := filepath.Join(d.base, "generated", "schema")
	wantStatus(t, d.run("config", "set", "--db-folder", out), exitOK)
	if exists(filepath.Join(d.base, "generated")) {
		t.Fatal("config set created the folder")
	}
	r = d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, ", folder "+out+"\n") {
		t.Fatalf("%s", r.stdout)
	}

	// A workspace that overlaps it is refused when it is added, in both
	// directions.
	os.MkdirAll(filepath.Join(out, "inner"), 0o700)
	for _, folder := range []string{out, filepath.Join(out, "inner"), filepath.Join(d.base, "generated")} {
		r = d.run("workspace", "add", "gen", folder)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "db.folder") || !strings.Contains(r.stderr, out) {
			t.Fatalf("%s: %s", folder, r.stderr)
		}
	}
	if cfg, _, _ := config.Load(d.cfgPath); len(cfg.Workspaces) != 2 {
		t.Fatalf("%+v", cfg.Workspaces)
	}

	// The mail folder and db.folder may not hold each other, whichever is
	// set last and wherever either is checked.
	mail := filepath.Join(d.base, "mailbox")
	wantStatus(t, d.run("config", "set", "--mail-address", "a@example.com", "--mail-folder", mail), exitOK)
	for _, folder := range []string{mail, filepath.Join(mail, "schema"), d.base + string(filepath.Separator) + "mailbox" + string(filepath.Separator)} {
		for _, args := range [][]string{{"config", "--db-folder", folder}, {"config", "set", "--db-folder", folder}} {
			r = d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "db.folder: the database folder") || !strings.Contains(r.stderr, "overlaps the mail folder "+mail) {
				t.Errorf("%v: %s", args, r.stderr)
			}
		}
	}
	for _, folder := range []string{out, filepath.Join(out, "mail"), filepath.Join(d.base, "generated")} {
		r = d.run("config", "set", "--mail-folder", folder)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "overlaps the mail folder "+folder) || !strings.Contains(r.stderr, out) {
			t.Errorf("mail folder %s: %s", folder, r.stderr)
		}
	}
	// The commands of both sources check it too, when the file was edited
	// by hand.
	cfg, _, _ := config.Load(d.cfgPath)
	cfg.Mail.Folder = filepath.Join(out, "mail")
	raw := readFile(t, d.cfgPath)
	if err := os.WriteFile(d.cfgPath, []byte(strings.Replace(raw, jsonString(mail), jsonString(cfg.Mail.Folder), 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	d.vaultOf(dbConnection).Set(dbPassword)
	for _, args := range [][]string{{"db", "sync"}, {"db", "status"}, {"mail", "status"}, {"config"}} {
		r = d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "overlaps the mail folder "+cfg.Mail.Folder) {
			t.Errorf("%v: %s", args, r.stderr)
		}
	}
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	r = d.headless("db", "setup")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "overlaps the mail folder") || len(d.opened) != 0 {
		t.Fatalf("%s", r.stderr)
	}
	if exists(out + string(filepath.Separator) + ".idxr-db.db") {
		t.Fatal("a refused run wrote the state")
	}
}

func jsonString(s string) string {
	return strings.ReplaceAll(s, `\`, `\\`)
}

// --- the password is never shown ---

func TestDBNeverShowsThePassword(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	// A server that echoes the password wherever it can: in a refusal of a
	// sample, in an error of the read, and in what it returns as text.
	d.cat.Snapshot.Relations[0].Comment = "the comment holds " + dbPassword
	d.cat.Snapshot.Relations[0].Columns[1].Default = "'" + dbPassword + "'"
	d.cat.Snapshot.Functions[0].Definition = "CREATE OR REPLACE FUNCTION public.order_total(cust bigint) ... '" + dbPassword + "'"
	d.cat.Snapshot.Relations = append(d.cat.Snapshot.Relations, pgsource.Relation{OID: 102, Schema: "public", Name: "leaks", Kind: pgsource.RelTable,
		Columns: []pgsource.Column{{Name: "secret", Type: "text"}}})
	d.cat.Rows = map[string][][]string{"public.leaks": {{dbPassword}}}
	d.cat.Unreadable = map[string]string{"public.customers": "denied; you sent " + dbPassword}
	runs := []result{
		d.run("db", "sync", "--samples", "1"),
		d.run("db", "sync", "--samples", "1", "--json"),
		d.run("db", "status"),
		d.run("db", "status", "--json"),
		d.run("db", "sync", "--dry-run", "--samples", "1"),
	}
	d.cat.ReadErr = errors.New("the server said: " + dbPassword)
	runs = append(runs, d.run("db", "sync"), d.run("db", "sync", "--json"), d.run("db", "status"), d.run("db", "status", "--json"))
	d.cat.ReadErr, d.cat.VerifyErr = nil, errors.New("handshake failed after "+dbPassword)
	runs = append(runs, d.run("db", "sync"), d.run("db", "sync", "--json"))
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	runs = append(runs, d.headless("db", "setup"), d.headless("db", "setup", "--json"), d.run("config"), d.run("config", "--json"))
	for i, r := range runs {
		noPassword(t, r)
		if r.stdout == "" && r.stderr == "" {
			t.Errorf("run %d wrote nothing", i)
		}
	}
	if !strings.Contains(runs[0].stderr, "[redacted]") || !strings.Contains(runs[5].stderr, "[redacted]") {
		t.Fatalf("%s\n%s", runs[0].stderr, runs[5].stderr)
	}
	// Not in the configuration, the state, or a generated file.
	if found := filesHold(t, d.base, strings.TrimSpace(dbPassword)); found != "" {
		t.Fatalf("%s holds the password", found)
	}
}

// What the database returns is cleaned before a terminal sees it.
func TestDBOutputIsSafeForATerminal(t *testing.T) {
	d := newDBDesk(t)
	d.connect(nil)
	evil := "x\x1b[2J\x1b]0;owned\x07\nidxr: forged line\r"
	d.cat.Snapshot.Relations = append(d.cat.Snapshot.Relations, pgsource.Relation{OID: 500, Schema: "pub" + evil, Name: "view" + evil, Kind: pgsource.RelView})
	d.cat.Unreadable = map[string]string{"public.customers": "denied" + evil}
	r := d.run("db", "sync", "--samples", "1")
	wantStatus(t, r, exitOK)
	for _, out := range []string{r.stdout, r.stderr} {
		if strings.ContainsAny(out, "\x1b\x07\r") {
			t.Fatalf("the output holds a control character: %q", out)
		}
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if strings.HasPrefix(line, "idxr: forged line") {
				t.Fatalf("a forged line: %q", out)
			}
		}
	}
	r = d.run("db", "sync", "--samples", "1", "--json")
	wantStatus(t, r, exitOK)
	if strings.ContainsAny(r.stdout, "\x1b\x07\r") || strings.Count(r.stdout, "\n") != 1 {
		t.Fatalf("%q", r.stdout)
	}
	dbDoc(t, r.stdout, dbSyncKeys)
	// The generated files hold no control character either.
	filepath.WalkDir(d.dbFolder(), func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			return nil
		}
		if strings.ContainsAny(readFile(t, path), "\x1b\x07\r\x00") {
			t.Errorf("%s holds a control character", path)
		}
		return nil
	})
}

// --- 2.1 the real client is the default ---

// Without the test's catalog the command builds the real client, which
// fails to connect and says so without the password.
func TestDBUsesTheRealClientByDefault(t *testing.T) {
	d := newDBDesk(t)
	d.dbCatalog = nil
	d.configure(func(c *config.Config) {
		c.DB = config.DB{Host: "127.0.0.1", Port: 1, Database: "app", User: "reader", SSLMode: "disable"}
	})
	d.vaultOf(config.DB{Host: "127.0.0.1", Port: 1, Database: "app", User: "reader"}).Set(dbPassword)
	r := d.run("db", "sync")
	wantStatus(t, r, exitFailure)
	noPassword(t, r)
	if !strings.Contains(r.stderr, "The database 127.0.0.1:1/app could not be read (connect:") || exists(d.dbFolder()) {
		t.Fatalf("%s", r.stderr)
	}
}

// --- 8.1 the documentation ---

// The PostgreSQL section of the README is held to the program: its commands
// run as written, and its examples are what the program prints.
func TestReadmeDBSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## PostgreSQL\n")
	if !found {
		t.Fatal("the README has no PostgreSQL section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, want := range []string{
		// setup and the password source
		"`db:<user>@<host>:<port>/<database>`", "`IDXR_DB_PASSWORD`", "never\nwritten to the configuration file", "exits 2 naming the flag",
		"With neither, setup refuses and names both places", "`db sync` then exits 1 and names `idxr db setup`",
		// the read-only transaction and the role advice
		"read-only, repeatable-read\ntransaction", "never writes to it", "A read-only database role is recommended",
		// the warnings
		"**Function bodies, column defaults, and comments are copied as they are.**", "They can contain secrets",
		"**Sampled rows are copied into the indexed folder.**", "a remote\n  model that answers a question can be sent them",
		"**Samples are off by default.** No rows are copied unless `--samples` is\n  given",
		// the folder and the state
		"`Database` folder inside the workspace's folder", "`.idxr-db.db`", "`.idxr-db.lock`", "`.idxr-db.db.damaged-<time>`", "mode `0700`", "mode `0600`",
		"`idxr index` skips hidden entries",
		// the outside folder
		"**not indexed\nwith any workspace**", "`idxr index --folder <db.folder>`", "the first sync\ncreates it", "it may not be the mail folder",
		// the layout and the file form
		"<schema>/tables/<name>.md", "<schema>/views/<name>.md", "<schema>/functions/<name>.md", "<schema>/types/<name>.md", "extensions/<name>.md",
		"    Kind: table\n    Schema: public\n    Database: app\n    Object: table public.orders", "`functions/order-total-integer-text.md`", "at most 100 bytes",
		"`object` when\nnothing usable remains", "`function public.order_total(integer, text)`", "`pg_get_functiondef`", "`BEGIN ATOMIC ... END`",
		// incremental sync and removals
		"**An object that did not change** is not written again", "**An object that fails**", "**A renamed or moved object**",
		"only after every catalog query completed", "whose `Object` line still names the recorded\nobject", "When the state is lost, nothing is removed",
		// samples, the dry run, the limits, and the commands
		"N is a whole number from 0 to 5", "A number above 5 is read as 5", "ordered by the primary key, by `ctid`", "`(5 bytes)`", "cut at 80 characters",
		"Views and materialized views are never sampled", "It creates no folder, no state, no lock, and\nno file", "over 256 KiB", "PostgreSQL 12 or newer",
		"child partitions", "foreign tables, sequences", "`idxr db --help`", "ignores `IDXR_FOLDER`", "not connect, does not read the password",
		"`verify-full`",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the PostgreSQL section lacks %q", want)
		}
	}
	whole := string(readme)
	for _, want := range []string{
		"idxr runs no database service of its\nown", "see [PostgreSQL](#postgresql)",
		"The four places it writes inside a workspace", "Three commands are the exception to both rules",
		"An eighth, `idxr db`,", "| The description of a PostgreSQL schema | `Database` inside the workspace's folder",
		"| The record of the copied objects | `.idxr-db.db`", "| Database password | the operating system keyring, account `db:<user>@<host>:<port>/<database>`, or `IDXR_DB_PASSWORD`",
		"`IDXR_DB_HOST` | `--db-host` | `db.host`", "`IDXR_DB_PORT` | `--db-port` | `db.port`", "`IDXR_DB_DATABASE` | `--db-database` | `db.database`",
		"`IDXR_DB_USER` | `--db-user` | `db.user`", "`IDXR_DB_SSLMODE` | `--db-sslmode` | `db.sslmode`", "`IDXR_DB_FOLDER` | `--db-folder` | `db.folder`",
		"`idxr db setup` and `idxr db sync` connect to the configured PostgreSQL\nserver and to nothing else",
		"- `idxr db` treats what the database returns, and its own state file, as\n  untrusted",
		"**Only the configured database password is redacted.**",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("the README lacks %q", want)
		}
	}
	if strings.Contains(whole, "no database service, and no upload") || strings.Contains(whole, "the two places idxr writes") ||
		strings.Contains(whole, "one of the two commands that write") {
		t.Error("the README still makes a claim the db command ended")
	}

	// The fenced blocks of the section, by the language of the fence.
	fenced := map[string][]string{}
	lang, body, open := "", []string(nil), false
	for _, line := range strings.Split(section, "\n") {
		switch {
		case !open && strings.HasPrefix(line, "```"):
			lang, body, open = strings.TrimPrefix(line, "```"), nil, true
		case open && line == "```":
			fenced[lang] = append(fenced[lang], strings.Join(body, "\n"))
			open = false
		case open:
			body = append(body, line)
		}
	}
	if open {
		t.Fatal("a fence of the section is left open")
	}
	blocks := func(lang string) []string { return fenced[lang] }

	// Every command of the section runs as written.
	d := newDBDesk(t)
	d.configure(nil)
	d.environ["IDXR_DB_PASSWORD"] = dbPassword
	os.Remove(filepath.Join(d.notes, "scan.pdf"))
	var commands []string
	for _, block := range blocks("sh") {
		commands = append(commands, strings.Split(block, "\n")...)
	}
	want := []string{
		"./idxr db setup --db-host db.example.com --db-database app --db-user reader", "./idxr db sync", "./idxr index",
		"./idxr db sync --samples 2", "./idxr db sync --dry-run", "./idxr db status", "./idxr db sync --json",
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("the commands of the section are %q", commands)
	}
	outputs := map[string]result{}
	for _, command := range commands {
		r := d.headless(strings.Fields(command)[1:]...)
		wantStatus(t, r, exitOK)
		noPassword(t, r)
		outputs[command] = r
	}

	// The examples are the lines the program writes, for the numbers the
	// README shows.
	const target, folder = "db.example.com:5432/app", "/home/you/notes/Database"
	examples := blocks("")
	if len(examples) != 5 || !strings.HasPrefix(examples[1], "Database/\n  extensions/<name>.md\n") {
		t.Fatalf("found %d output examples", len(examples))
	}
	first := strings.Split(examples[0], "\n")
	if len(first) != 2 || first[0]+"\n" != outputs[commands[0]].stdout {
		t.Errorf("README shows\n%s\nsetup writes\n%s", first[0], outputs[commands[0]].stdout)
	}
	if got := dbSummary(target, folder, pgsource.Result{Listed: 42, Written: 42}, false, 0, false); first[1] != got {
		t.Errorf("README shows\n%s\nthe program writes\n%s", first[1], got)
	}
	if got := dbSummary(target, folder, pgsource.Result{Listed: 42, Written: 9, Unchanged: 33, Sampled: 9}, false, 2, false); examples[2] != got {
		t.Errorf("README shows\n%s\nthe program writes\n%s", examples[2], got)
	}
	if got := dbSummary(target, folder, pgsource.Result{Listed: 44, Added: 2, Updated: 1, Removed: 1, Unchanged: 41}, true, 0, false); examples[3] != got {
		t.Errorf("README shows\n%s\nthe program writes\n%s", examples[3], got)
	}
	// The status example has the lines of the program, label for label.
	shown := strings.Split(examples[4], "\n")
	real := strings.Split(strings.TrimSpace(outputs["./idxr db status"].stdout), "\n")
	if len(shown) != len(real) {
		t.Fatalf("README shows %d status lines, the program writes %d:\n%s", len(shown), len(real), outputs["./idxr db status"].stdout)
	}
	for i := range real {
		if shown[i][:12] != real[i][:12] {
			t.Errorf("status line %d: README %q, program %q", i+1, shown[i], real[i])
		}
	}
	for _, line := range []string{"host        db.example.com", "port        5432", "database    app", "user        reader"} {
		if !strings.Contains(outputs["./idxr db status"].stdout, line+"\n") || !strings.Contains(examples[4], line+"\n") {
			t.Errorf("the status lacks %q", line)
		}
	}
	// The JSON example has the keys the program writes.
	jsons := blocks("json")
	if len(jsons) != 1 {
		t.Fatalf("found %d JSON examples", len(jsons))
	}
	shownDoc := dbDoc(t, jsons[0]+"\n", dbSyncKeys)
	realDoc := dbDoc(t, outputs["./idxr db sync --json"].stdout, dbSyncKeys)
	for k, v := range shownDoc {
		if reflect.TypeOf(v) != reflect.TypeOf(realDoc[k]) {
			t.Errorf("the key %s is a %T in the README and a %T in the program", k, v, realDoc[k])
		}
	}
	// The file example is what the program writes for that table. It is
	// indented, so that its headings are not headings of the README.
	_, rest, ok := strings.Cut(section, "\n    # orders\n")
	if !ok {
		t.Fatal("the section has no file example")
	}
	rest, _, _ = strings.Cut(rest, "\n\n`Kind` is")
	var lines []string
	for _, line := range strings.Split("    # orders\n"+rest, "\n") {
		if line != "" && !strings.HasPrefix(line, "    ") {
			t.Fatalf("a line of the file example is not indented: %q", line)
		}
		lines = append(lines, strings.TrimPrefix(line, "    "))
	}
	example := strings.Join(lines, "\n")
	d2 := newDBDesk(t)
	d2.connect(func(c *config.Config) { c.DB.Database = "app" })
	d2.vaultOf(config.DB{Host: dbConnection.Host, Port: 5432, Database: "app", User: "reader"}).Set(dbPassword)
	d2.cat.Snapshot = pgsource.Snapshot{Relations: []pgsource.Relation{{OID: 1, Schema: "public", Name: "orders", Kind: pgsource.RelTable,
		Comment: "Orders placed by customers.",
		Columns: []pgsource.Column{{Name: "id", Type: "bigint", NotNull: true, Identity: "always"},
			{Name: "customer_id", Type: "bigint", NotNull: true, Comment: "Who ordered"}, {Name: "total", Type: "numeric(10,2)", Default: "0"}},
		Constraints: []pgsource.Constraint{{Name: "orders_pkey", Kind: "p", Definition: "PRIMARY KEY (id)"}},
		Indexes:     []pgsource.Index{{Name: "orders_pkey", Definition: "CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id)"}}}}}
	wantStatus(t, d2.run("db", "sync"), exitOK)
	if got := readFile(t, filepath.Join(d2.dbFolder(), "public", "tables", "orders.md")); got != example+"\n" {
		t.Errorf("README shows\n%s\nthe program writes\n%s", example, got)
	}
}

// The usage text of idxr, and the help of the other source commands, name
// the command and the four places.
func TestHelpNamesTheDBCommand(t *testing.T) {
	if !strings.Contains(webHelp, "one of the four places") || !strings.Contains(webHelp, "the Database folder of idxr db") {
		t.Error("the web help does not name the Database folder")
	}
	if !strings.Contains(googleHelp, "two of the four\nplaces") || !strings.Contains(googleHelp, "the Database folder of idxr db") {
		t.Error("the google help does not name the Database folder")
	}
	for _, want := range []string{"--db-host host", "IDXR_DB_HOST", "--db-port port", "IDXR_DB_PORT", "--db-database name", "IDXR_DB_DATABASE",
		"--db-user name", "IDXR_DB_USER", "--db-sslmode mode", "IDXR_DB_SSLMODE", "--db-folder folder", "IDXR_DB_FOLDER", "IDXR_DB_PASSWORD",
		"does not complete that setup"} {
		if !strings.Contains(configFlagsHelp, want) {
			t.Errorf("the config help lacks %q", want)
		}
	}
	if strings.Contains(dbHelp+dbWarning, "\t") {
		t.Error("the help holds a tab")
	}
	for i, line := range strings.Split(dbHelp+dbWarning, "\n") {
		if len(line) > 110 {
			t.Errorf("help line %d is %d characters long", i+1, len(line))
		}
	}
}
