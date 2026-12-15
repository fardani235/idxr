package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"

	"idxr/internal/safetext"
)

// DB is the PostgreSQL database idxr db copies the schema of, and the folder
// the description is written to. The password is not a setting: it is kept in
// the keyring, or given in DBPasswordEnv on each run.
type DB struct {
	// Host is the server: a host name or an address.
	Host string `json:"host"`
	// Port is the server's port. Empty in the file means DefaultDBPort.
	Port int `json:"port"`
	// Database and User are the names as PostgreSQL has them; their case is
	// kept.
	Database string `json:"database"`
	User     string `json:"user"`
	// SSLMode is disable, allow, prefer, require, verify-ca, or verify-full.
	// Empty in the file means DefaultDBSSLMode.
	SSLMode string `json:"sslmode"`
	// Folder is the absolute folder the description is written to. Empty
	// means the Database folder of the selected workspace.
	Folder string `json:"folder"`
}

// DBPasswordEnv is the variable the database password is read from when the
// keyring holds none.
const DBPasswordEnv = "IDXR_DB_PASSWORD"

// The values an empty port and an empty sslmode stand for.
const (
	DefaultDBPort    = 5432
	DefaultDBSSLMode = "prefer"
)

// maxDBHostBytes is the longest host name the domain name system allows.
const maxDBHostBytes = 253

// dbSSLModes are the values of db.sslmode, in the order libpq documents
// them.
var dbSSLModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

// UnmarshalJSON reads the section as the file has it. A port that is absent
// or null is empty; a port that is written must be a whole number from 1 to
// 65535, so a 0 or a text in the file is refused and not read as the default.
func (d *DB) UnmarshalJSON(data []byte) error {
	var raw struct {
		Host     string          `json:"host"`
		Port     json.RawMessage `json:"port"`
		Database string          `json:"database"`
		User     string          `json:"user"`
		SSLMode  string          `json:"sslmode"`
		Folder   string          `json:"folder"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	*d = DB{Host: raw.Host, Database: raw.Database, User: raw.User, SSLMode: raw.SSLMode, Folder: raw.Folder}
	text := string(bytes.TrimSpace(raw.Port))
	if text == "" || text == "null" {
		return nil
	}
	port, err := ParseDBPort(text)
	if err != nil {
		return fmt.Errorf("db.port %w", err)
	}
	d.Port = port
	return nil
}

// ParseDBPort reads a port from text: digits only, from 1 to 65535.
func ParseDBPort(text string) (int, error) {
	bad := fmt.Errorf("%s is not a port: give a whole number from 1 to 65535", strconv.Quote(safetext.Truncate(text, 40)))
	if text == "" || len(text) > 5 {
		return 0, bad
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, bad
		}
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, bad
	}
	return port, nil
}

// Set reports whether the connection is configured. Whether a password can
// be found is not looked at here.
func (d DB) Set() bool { return d.Host != "" && d.Database != "" && d.User != "" }

// Address is the server as it is shown and recorded: the lower-cased host
// and the port.
func (d DB) Address() string {
	return net.JoinHostPort(strings.ToLower(d.Host), strconv.Itoa(d.Port))
}

// Identity names the database the files of a folder were copied from: the
// lower-cased host, the port, and the database name as PostgreSQL has it. A
// quoted database name keeps its case, so two names that differ only in case
// are two databases. The user and the password are not part of it.
func (d DB) Identity() string { return d.Address() + "/" + d.Database }

// DBAccount is the keyring account that holds the password of the
// connection: db:<user>@<host>:<port>/<database>, with the host lower-cased
// and the names as PostgreSQL has them.
//
// Two connections never share an account. A host holds no "@" and no "/",
// and a port is digits, so the name reads back in one way as long as the
// database holds no "@": the last "@" then ends the user. A database name
// that does hold one is written with "%40" for it, and "%25" for a "%", so
// that a configuration cannot be edited to name another server and still
// find this connection's password.
func DBAccount(d DB) string {
	database := d.Database
	if strings.ContainsAny(database, "@%") {
		database = strings.NewReplacer("%", "%25", "@", "%40").Replace(database)
	}
	return "db:" + d.User + "@" + d.Address() + "/" + database
}

// checkDBHost rejects a host that is not one host name or address. The host
// is put in a connection string, a keyring account name, and messages, so it
// holds no space, no separator of a host list, and no path: a socket
// directory is not a host here.
func checkDBHost(s string) error {
	if len(s) > maxDBHostBytes {
		return fmt.Errorf("is longer than %d bytes", maxDBHostBytes)
	}
	if err := checkName(s); err != nil {
		return err
	}
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t' || r == 0xa0:
			return errors.New("holds a space; give one host name or address")
		case r == ',':
			return errors.New("holds a comma; give one host name or address")
		case r == '/' || r == '\\' || r == '@':
			return errors.New("is not a host name or an address; a socket directory or a URL is not accepted")
		}
	}
	return nil
}

// normalize checks the database settings, fills the port and the sslmode,
// and makes a named folder absolute. An empty connection is not set; one
// with only some of host, database, and user is refused, naming the missing
// value. It reads no keyring and connects to nothing.
func (d *DB) normalize() error {
	d.Host = strings.TrimSpace(d.Host)
	d.Database = strings.TrimSpace(d.Database)
	d.User = strings.TrimSpace(d.User)
	d.SSLMode = strings.TrimSpace(d.SSLMode)
	d.Folder = strings.TrimSpace(d.Folder)
	if d.Host != "" {
		if err := checkDBHost(d.Host); err != nil {
			return fmt.Errorf("db.host %s", sentenceTail(err))
		}
	}
	for _, v := range []struct{ key, value string }{{"db.database", d.Database}, {"db.user", d.User}} {
		if err := checkName(v.value); err != nil {
			return fmt.Errorf("%s: %w", v.key, err)
		}
	}
	if d.Port == 0 {
		d.Port = DefaultDBPort
	}
	if d.Port < 1 || d.Port > 65535 {
		return fmt.Errorf("db.port %d is not a port: give a whole number from 1 to 65535", d.Port)
	}
	if d.SSLMode == "" {
		d.SSLMode = DefaultDBSSLMode
	}
	known := false
	for _, mode := range dbSSLModes {
		known = known || d.SSLMode == mode
	}
	if !known {
		return fmt.Errorf("db.sslmode %s is not one of %s", strconv.Quote(safetext.Truncate(d.SSLMode, 40)),
			strings.Join(dbSSLModes, ", "))
	}
	if n := count(d.Host != "", d.Database != "", d.User != ""); n != 0 && n != 3 {
		var missing, given []string
		for _, v := range []struct{ key, value string }{{"db.host", d.Host}, {"db.database", d.Database}, {"db.user", d.User}} {
			if v.value == "" {
				missing = append(missing, v.key)
			} else {
				given = append(given, v.key)
			}
		}
		return fmt.Errorf("%s %s not set, and %s %s; give the host, the database, and the user together, or none of them. "+
			"idxr db setup records them", strings.Join(missing, " and "), isAre(len(missing)), strings.Join(given, " and "), isAre(len(given)))
	}
	if d.Folder == "" {
		return nil
	}
	if err := checkName(d.Folder); err != nil {
		return fmt.Errorf("db.folder: %w", err)
	}
	folder, err := ExpandHome(d.Folder)
	if err != nil {
		return fmt.Errorf("db.folder: %w", err)
	}
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("db.folder %q is not an absolute path; give the full path, or start it with ~/", d.Folder)
	}
	d.Folder = filepath.Clean(folder)
	return nil
}

func count(values ...bool) int {
	n := 0
	for _, v := range values {
		if v {
			n++
		}
	}
	return n
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// setDBPort reads db.port from the text of a flag or a variable.
func setDBPort(cfg *Config, v string) error {
	port, err := ParseDBPort(v)
	if err != nil {
		return err
	}
	cfg.DB.Port = port
	return nil
}
