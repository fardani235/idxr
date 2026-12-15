package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Task 1.1: the connection values are checked, and the defaults are filled.
func TestDBSettingsAreChecked(t *testing.T) {
	// An absent section and an empty connection are accepted as not set, with
	// the port and the sslmode filled.
	c := base()
	if err := c.Normalize(); err != nil || c.DB.Set() || c.DB.Port != 5432 || c.DB.SSLMode != "prefer" {
		t.Fatalf("%v %+v", err, c.DB)
	}
	c = base()
	c.DB = DB{Host: " db.example.com ", Database: " App ", User: " Reader "}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if !c.DB.Set() || c.DB != (DB{Host: "db.example.com", Port: 5432, Database: "App", User: "Reader", SSLMode: "prefer"}) {
		t.Fatalf("%+v", c.DB)
	}
	for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"} {
		c = base()
		c.DB = DB{Host: "h", Database: "d", User: "u", SSLMode: mode, Port: 65535}
		if err := c.Normalize(); err != nil {
			t.Errorf("%s: %v", mode, err)
		}
	}
	// A literal address of either family is a host.
	for _, host := range []string{"127.0.0.1", "::1", "2001:db8::1", "db-1.internal_net"} {
		c = base()
		c.DB = DB{Host: host, Database: "d", User: "u"}
		if err := c.Normalize(); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}

	bad := []struct {
		db   DB
		want []string
	}{
		// A partial connection names the missing value.
		{DB{Host: "h"}, []string{"db.database and db.user are not set", "db.host is", "idxr db setup"}},
		{DB{Database: "d"}, []string{"db.host and db.user are not set", "db.database is"}},
		{DB{User: "u"}, []string{"db.host and db.database are not set", "db.user is"}},
		{DB{Host: "h", Database: "d"}, []string{"db.user is not set", "db.host and db.database are"}},
		{DB{Host: "h", User: "u"}, []string{"db.database is not set"}},
		{DB{Database: "d", User: "u"}, []string{"db.host is not set"}},
		// A port outside the range.
		{DB{Host: "h", Database: "d", User: "u", Port: -1}, []string{"db.port -1", "1 to 65535"}},
		{DB{Host: "h", Database: "d", User: "u", Port: 65536}, []string{"db.port 65536", "1 to 65535"}},
		// An sslmode that is not one of the six.
		{DB{Host: "h", Database: "d", User: "u", SSLMode: "verify"}, []string{`db.sslmode "verify"`, "verify-full"}},
		{DB{Host: "h", Database: "d", User: "u", SSLMode: "Require"}, []string{"db.sslmode"}},
		// A name with a line break or a control character.
		{DB{Host: "h\nx", Database: "d", User: "u"}, []string{"db.host", "control character"}},
		{DB{Host: "h", Database: "d\x1b[2J", User: "u"}, []string{"db.database", "control character"}},
		{DB{Host: "h", Database: "d", User: "u\r\nx"}, []string{"db.user", "control character"}},
		{DB{Host: "h", Database: "d", User: "u\u0085x"}, []string{"db.user", "control character"}},
		// A host that is a list, a path, a URL, or two words.
		{DB{Host: "a,b", Database: "d", User: "u"}, []string{"db.host", "comma"}},
		{DB{Host: "/var/run/postgresql", Database: "d", User: "u"}, []string{"db.host", "socket directory"}},
		{DB{Host: "postgres://u:p@h/d", Database: "d", User: "u"}, []string{"db.host", "URL"}},
		{DB{Host: "a b", Database: "d", User: "u"}, []string{"db.host", "space"}},
		{DB{Host: strings.Repeat("a", 254), Database: "d", User: "u"}, []string{"db.host", "253"}},
		{DB{Host: "h", Database: strings.Repeat("d", 257), User: "u"}, []string{"db.database", "256"}},
		// A folder that is not absolute, or holds a control character.
		{DB{Folder: "schema"}, []string{"db.folder", "absolute"}},
		{DB{Folder: "/a\nb"}, []string{"db.folder", "control character"}},
	}
	for _, tc := range bad {
		c := base()
		c.DB = tc.db
		err := c.Normalize()
		if err == nil {
			t.Errorf("%+v was accepted", tc.db)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%+v: %q lacks %q", tc.db, err, want)
			}
		}
	}
}

func TestDBFolderIsMadeAbsolute(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := base()
	c.DB.Folder = "~/db-schema"
	if err := c.Normalize(); err != nil || c.DB.Folder != filepath.Join(home, "db-schema") {
		t.Fatalf("%v %q", err, c.DB.Folder)
	}
	c = base()
	c.DB.Folder = filepath.Join(home, "a", "..", "schema") + string(filepath.Separator)
	if err := c.Normalize(); err != nil || c.DB.Folder != filepath.Join(home, "schema") {
		t.Fatalf("%v %q", err, c.DB.Folder)
	}
	// A folder that does not exist is accepted: the first sync creates it.
	if _, err := os.Lstat(c.DB.Folder); !os.IsNotExist(err) {
		t.Fatalf("the folder was created: %v", err)
	}
}

func TestDBSettingsAreSavedAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := base()
	c.DB = DB{Host: "DB.Example.com", Database: "App", User: "reader", Folder: "/schema"}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`"host": "DB.Example.com"`, `"port": 5432`, `"database": "App"`, `"user": "reader"`,
		`"sslmode": "prefer"`, `"folder": "/schema"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the file lacks %s:\n%s", want, data)
		}
	}
	// The section has no key for a password.
	if strings.Contains(strings.ToLower(string(data)), "password") {
		t.Fatalf("the file names a password:\n%s", data)
	}
	got, _, err := Load(path)
	if err != nil || got.DB != (DB{Host: "DB.Example.com", Port: 5432, Database: "App", User: "reader", SSLMode: "prefer", Folder: "/schema"}) {
		t.Fatalf("%v %+v", err, got.DB)
	}
	// A file without the section reads as not set, and a save keeps a key of
	// the section this build does not know.
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"version": 2, "workspaces": []}`)
	if got, _, err := Load(path); err != nil || got.DB.Set() || got.DB.Port != 5432 || got.DB.SSLMode != "prefer" {
		t.Fatalf("%v %+v", err, got.DB)
	}
	write(`{"version": 2, "workspaces": [], "db": {"host": "h", "database": "d", "user": "u", "port": null, "later": true}}`)
	got, _, err = Load(path)
	if err != nil || got.DB.Port != 5432 {
		t.Fatalf("%v %+v", err, got.DB)
	}
	if err := Save(path, got); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"later": true`) {
		t.Fatalf("the unknown key was dropped:\n%s", data)
	}
	// A port in the file that is 0, out of range, or not a number is refused
	// and names the port; it is not read as the default.
	for _, port := range []string{`0`, `65536`, `-5`, `"5432"`, `5432.5`, `1e3`, `true`, `[5432]`} {
		write(`{"version": 2, "workspaces": [], "db": {"host": "h", "database": "d", "user": "u", "port": ` + port + `}}`)
		if _, _, err := Load(path); err == nil || !strings.Contains(err.Error(), "db.port") || !strings.Contains(err.Error(), "1 to 65535") {
			t.Errorf("port %s: %v", port, err)
		}
	}
	write(`{"version": 2, "workspaces": [], "db": "h"}`)
	if _, _, err := Load(path); err == nil || !strings.Contains(err.Error(), "db") {
		t.Errorf("a section that is not an object: %v", err)
	}
}

func TestDBSettingsFromTheEnvironmentAndFlags(t *testing.T) {
	// A bad port names the port and what set it.
	for _, port := range []string{"0", "65536", "-1", "abc", "5432x", " ", "+5432", "054321"} {
		if strings.TrimSpace(port) == "" {
			continue // an empty variable is unset
		}
		_, err := Apply(base(), env(map[string]string{"IDXR_DB_PORT": port}), Overrides{})
		if err == nil || !strings.Contains(err.Error(), "db.port") || !strings.Contains(err.Error(), "set by IDXR_DB_PORT") {
			t.Errorf("IDXR_DB_PORT=%q: %v", port, err)
		}
		_, err = Apply(base(), nil, Overrides{DBPort: str(port)})
		if err == nil || !strings.Contains(err.Error(), "db.port") || !strings.Contains(err.Error(), "set by --db-port") {
			t.Errorf("--db-port %q: %v", port, err)
		}
	}
	// A flag wins over a variable that cannot be read.
	got, err := Apply(base(), env(map[string]string{"IDXR_DB_PORT": "abc"}), Overrides{DBPort: str("6000")})
	if err != nil || got.DB.Port != 6000 {
		t.Fatalf("%v %+v", err, got.DB)
	}
	// A bad sslmode and a partial connection name what set them.
	_, err = Apply(base(), env(map[string]string{"IDXR_DB_SSLMODE": "on"}), Overrides{})
	if err == nil || !strings.Contains(err.Error(), "db.sslmode") || !strings.Contains(err.Error(), "set by IDXR_DB_SSLMODE") {
		t.Fatalf("%v", err)
	}
	_, err = Apply(base(), nil, Overrides{DBHost: str("h")})
	if err == nil || !strings.Contains(err.Error(), "db.database and db.user are not set") {
		t.Fatalf("%v", err)
	}
	// Three empty flags clear the connection.
	with := base()
	with.DB = DB{Host: "h", Database: "d", User: "u"}
	got, err = Apply(with, nil, Overrides{DBHost: str(""), DBDatabase: str(""), DBUser: str("")})
	if err != nil || got.DB.Set() {
		t.Fatalf("%v %+v", err, got.DB)
	}
}

// Task 1.2: the keyring entry and the identity of the connection.
func TestDBKeyringAccountAndIdentity(t *testing.T) {
	d := DB{Host: "DB.Example.COM", Port: 5433, Database: "App", User: "Reader"}
	if got := DBAccount(d); got != "db:Reader@db.example.com:5433/App" {
		t.Fatalf("%q", got)
	}
	if got := d.Identity(); got != "db.example.com:5433/App" {
		t.Fatalf("%q", got)
	}
	// The host case does not matter; the case of the names does.
	lower := d
	lower.Host = "db.example.com"
	if DBAccount(lower) != DBAccount(d) || lower.Identity() != d.Identity() {
		t.Fatal("the host case changed the entry")
	}
	other := d
	other.Database = "app"
	if other.Identity() == d.Identity() || DBAccount(other) == DBAccount(d) {
		t.Fatal("the database case did not change the entry")
	}
	other = d
	other.User = "reader"
	if DBAccount(other) == DBAccount(d) || other.Identity() != d.Identity() {
		t.Fatal("the user is part of the entry and not of the identity")
	}
	if got := (DB{Host: "::1", Port: 5432, Database: "d", User: "u"}).Identity(); got != "[::1]:5432/d" {
		t.Fatalf("%q", got)
	}
	// A user of the form name@server, as some hosted servers have, is kept.
	if got := DBAccount(DB{Host: "h", Port: 5432, Database: "d", User: "reader@myserver"}); got != "db:reader@myserver@h:5432/d" {
		t.Fatalf("%q", got)
	}
	// No two connections share an entry: a name cannot be chosen so that
	// another server finds this connection's password.
	a := DB{Host: "h", Port: 1, Database: "x@g:2/y", User: "a"}
	b := DB{Host: "g", Port: 2, Database: "y", User: "a@h:1/x"}
	if DBAccount(a) == DBAccount(b) {
		t.Fatalf("two connections share the entry %q", DBAccount(a))
	}
	if got := DBAccount(a); got != "db:a@h:1/x%40g:2/y" {
		t.Fatalf("%q", got)
	}
	if DBAccount(DB{Host: "h", Port: 1, Database: "x%40g", User: "a"}) == DBAccount(DB{Host: "h", Port: 1, Database: "x@g", User: "a"}) {
		t.Fatal("an escaped name and a plain one share an entry")
	}
}
