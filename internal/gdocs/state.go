package gdocs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// maxStateRows is the most rows a run reads, and a text value longer than
// 8192 characters makes the state damaged: a state that was filled by
// something else cannot take the memory of a run.
const maxStateRows = MaxDocuments

// stateVersion is the version of the state schema this build writes.
const stateVersion = 1

// The keys of the meta table.
const (
	metaVersion   = "version"
	metaLastSync  = "last_sync_ns"
	metaLastError = "last_error"
	// metaAccount is the Google account the documents were copied from.
	metaAccount = "account"
)

// The values of docs.status.
const (
	statusOK     = 0
	statusFailed = 1
)

// docs holds one row per document that has a file. modified is Drive's
// modified time as text, parent the ID of the parent the folder path was
// built from, folder that path, and hash the SHA-256 of the file as it was
// written.
const schema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE docs (
	id        TEXT PRIMARY KEY,
	name      TEXT    NOT NULL,
	modified  TEXT    NOT NULL,
	parent    TEXT    NOT NULL,
	folder    TEXT    NOT NULL,
	file      TEXT    NOT NULL,
	hash      TEXT    NOT NULL,
	link      TEXT    NOT NULL,
	synced_ns INTEGER NOT NULL,
	status    INTEGER NOT NULL,
	error     TEXT    NOT NULL
);
`

// stateTables are the tables of the schema, with a statement that reads
// every column of each: a table that lacks one is not this schema.
var stateTables = map[string]string{
	"meta": `SELECT key, value FROM meta LIMIT 0`,
	"docs": `SELECT id, name, modified, parent, folder, file, hash, link, synced_ns, status, error FROM docs LIMIT 0`,
}

// stateTypes count, per table, the rows that hold a value of another type
// than the schema gives the column. SQLite stores any type in any column,
// and a row this build cannot read back would stop every run.
var stateTypes = map[string]string{
	"meta": `SELECT count(*) FROM meta WHERE typeof(key) <> 'text' OR typeof(value) <> 'text'`,
	"docs": `SELECT count(*) FROM docs WHERE typeof(id) <> 'text' OR typeof(name) <> 'text' OR typeof(modified) <> 'text'
		OR typeof(parent) <> 'text' OR typeof(folder) <> 'text' OR typeof(file) <> 'text' OR typeof(hash) <> 'text'
		OR typeof(link) <> 'text'
		OR typeof(synced_ns) <> 'integer' OR typeof(status) <> 'integer' OR typeof(error) <> 'text'`,
	// A text value longer than any this build writes.
	"meta (length)": `SELECT count(*) FROM meta WHERE length(key) > 8192 OR length(value) > 8192`,
	"docs (length)": `SELECT count(*) FROM docs WHERE length(id) > 8192 OR length(name) > 8192 OR length(modified) > 8192
		OR length(parent) > 8192 OR length(folder) > 8192 OR length(file) > 8192 OR length(hash) > 8192
		OR length(link) > 8192 OR length(error) > 8192`,
}

// tableDDLOf is the statement that creates each table of a schema, as
// SQLite records it, with its white space folded.
func tableDDLOf(schema string) map[string]string {
	out := map[string]string{}
	for _, stmt := range strings.Split(schema, ";") {
		fields := strings.Fields(stmt)
		if len(fields) > 2 {
			out[fields[2]] = strings.Join(fields, " ")
		}
	}
	return out
}

// stateKind is one of the two states the source keeps: the Google Docs
// state and the Drive PDFs state. They share every rule and differ in the
// file, the schema, and the name a message gives them.
type stateKind struct {
	// file is the name of the database, and damaged the prefix of a
	// damaged copy moved aside.
	file, damaged string
	// label names the state in a message, such as "google state".
	label string
	// version is the schema version this build writes.
	version int
	schema  string
	tables  map[string]string
	types   map[string]string
	ddl     map[string]string
}

// docsState is the state of the Google Docs folder.
var docsState = &stateKind{
	file: StateFile, damaged: damagedPrefix, label: "google state", version: stateVersion,
	schema: schema, tables: stateTables, types: stateTypes, ddl: tableDDLOf(schema),
}

// state is the record of what the source keeps in one managed folder.
type state struct {
	db   *sql.DB
	path string
	kind *stateKind
}

// docRow is a written document, keyed by its Drive ID.
type docRow struct {
	ID       string
	Name     string // the title as it was written
	Modified string
	Parent   string
	Folder   string
	File     string
	Hash     string
	Link     string
	SyncedNS int64
	Status   int
	Error    string
}

func stateDSN(path string, readOnly bool) string {
	// The database is in the workspace, where anything can write it. A
	// schema that is not trusted cannot run functions with side effects from
	// a view or a trigger, and check refuses any object this build did not
	// create. The journal is a rollback journal, so a reader needs no
	// shared-memory file beside it.
	// A path with a drive letter gets a leading slash: without one SQLite
	// reads "C:" as the authority of the URI and refuses it.
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	dsn := (&url.URL{Scheme: "file", Path: slashed}).String() +
		"?_pragma=busy_timeout(5000)&_pragma=trusted_schema(0)"
	if readOnly {
		dsn += "&mode=ro"
	} else {
		dsn += "&_pragma=journal_mode(DELETE)&_pragma=synchronous(FULL)"
	}
	return dsn
}

func damagedDB(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code() & 0xff
	return code == 11 || code == 26 // SQLITE_CORRUPT, SQLITE_NOTADB
}

// interruptedDB reports whether err is SQLite refusing a read because a hot
// journal has to be rolled back first. A run that was killed inside a
// transaction leaves one, and only a writing open repairs it.
func interruptedDB(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code()
	return code == 776 || // SQLITE_READONLY | (SQLITE_READONLY_ROLLBACK << 8)
		(code&0xff == 8 && code>>8 == 3) // the same, when only the pieces are given
}

// damageError marks a state file that is to be replaced. label names the
// state; empty is the Google Docs state.
type damageError struct {
	err   error
	label string
}

func (e *damageError) Error() string {
	label := e.label
	if label == "" {
		label = docsState.label
	}
	return "the " + label + " is damaged: " + e.err.Error()
}
func (e *damageError) Unwrap() error { return e.err }

func isDamage(err error) bool {
	var d *damageError
	return errors.As(err, &d)
}

// IsDamaged reports whether err says the state file cannot be read as the
// state, which the next sync repairs by moving it aside.
func IsDamaged(err error) bool { return isDamage(err) }

// openState opens the state in the Google Docs folder dir, creating it. A
// database that is damaged, or that is not one, is renamed to
// .idxr-google.db.damaged-<stamp> and a new one is made. rebuilt is true
// when the state is new. moved is the name the damaged file was given, or
// "".
func openState(dir string, now time.Time) (s *state, rebuilt bool, moved string, err error) {
	return openStateOf(docsState, dir, now)
}

// openStateOf opens the state of kind k in the folder dir, as openState
// does for the Google Docs state.
func openStateOf(k *stateKind, dir string, now time.Time) (s *state, rebuilt bool, moved string, err error) {
	path := filepath.Join(dir, k.file)
	_, statErr := os.Lstat(path)
	fresh := errors.Is(statErr, os.ErrNotExist)
	s, err = openStateFile(k, path, true)
	if err == nil {
		return s, fresh, "", nil
	}
	var newer *NewerStateError
	if errors.As(err, &newer) || !isDamage(err) {
		return nil, false, "", err
	}
	os.Remove(path + "-journal")
	moved = k.damaged + now.UTC().Format("20060102T150405Z")
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(dir, moved)); errors.Is(err, os.ErrNotExist) {
			break
		}
		if i > 1000 {
			return nil, false, "", fmt.Errorf("move the damaged %s aside: too many damaged copies in %s", k.label, dir)
		}
		moved = k.damaged + now.UTC().Format("20060102T150405Z") + "-" + strconv.Itoa(i)
	}
	if err := os.Rename(path, filepath.Join(dir, moved)); err != nil {
		return nil, false, "", fmt.Errorf("move the damaged %s aside: %w", k.label, err)
	}
	s, err = openStateFile(k, path, true)
	if err != nil {
		return nil, false, "", err
	}
	return s, true, moved, nil
}

// openStateReadOnly opens the state without writing anything and without
// taking the lock. It returns errNoState when there is none.
func openStateReadOnly(dir string) (*state, error) {
	return openStateReadOnlyOf(docsState, dir)
}

// openStateReadOnlyOf opens the state of kind k as openStateReadOnly does.
func openStateReadOnlyOf(k *stateKind, dir string) (*state, error) {
	return openStateFile(k, filepath.Join(dir, k.file), false)
}

func openStateFile(k *stateKind, path string, create bool) (*state, error) {
	info, err := os.Lstat(path)
	existing := err == nil
	switch {
	case err == nil && !info.Mode().IsRegular():
		return nil, fmt.Errorf("the %s %s is not a regular file", k.label, path)
	case errors.Is(err, os.ErrNotExist) && !create:
		return nil, errNoState
	case errors.Is(err, os.ErrNotExist):
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create the %s: %w", k.label, err)
		}
		f.Close()
	case err != nil:
		return nil, err
	}
	// SQLite writes its journal beside the database and follows a link
	// there, so a journal that is not a plain file is refused first.
	if j, err := os.Lstat(path + "-journal"); err == nil && !j.Mode().IsRegular() {
		return nil, fmt.Errorf("the %s journal %s-journal is not a regular file", k.label, path)
	}
	if err := rollbackFormat(k, path, existing); err != nil {
		return nil, err
	}
	if create {
		// A state made by an earlier run with a wider mode is narrowed: it
		// names every document of the account.
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", stateDSN(path, !create))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &state{db: db, path: path, kind: k}
	if err := s.check(create); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// rollbackFormat refuses a database file whose header says it uses a
// write-ahead log. This build never writes one, and opening one, even to
// read, makes a log and a shared-memory file beside it. A state file that
// already existed and is empty is damage.
func rollbackFormat(k *stateKind, path string, existing bool) error {
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [20]byte
	n, _ := io.ReadFull(f, header[:])
	if n == 0 {
		if existing {
			return &damageError{errors.New("it is empty"), k.label}
		}
		return nil // a new, empty file
	}
	if n < len(header) || header[18] != 1 || header[19] != 1 {
		return &damageError{errors.New("it is not a database with a rollback journal"), k.label}
	}
	return nil
}

// check reads the schema version, creating the schema in an empty file. A
// file that SQLite cannot read, or whose schema is not this one, is damage.
// The version is read before the schema is compared, so a state of a newer
// build, whose tables this build does not know, is refused and not replaced.
func (s *state) check(create bool) error {
	var tables int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
		if interruptedDB(err) {
			return fmt.Errorf("%w: %v", ErrInterrupted, err)
		}
		if damagedDB(err) {
			return &damageError{err, s.kind.label}
		}
		return err
	}
	if tables == 0 {
		if !create {
			return &damageError{errors.New("it holds no tables"), s.kind.label}
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(s.kind.schema); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`, metaVersion, strconv.Itoa(s.kind.version)); err != nil {
			return err
		}
		return tx.Commit()
	}
	if version, ok := s.version(); ok && version > s.kind.version {
		return &NewerStateError{Path: s.path, Found: version, Supported: s.kind.version, Label: s.kind.label}
	}
	if err := s.checkObjects(); err != nil {
		return err
	}
	if _, ok := s.version(); !ok {
		return &damageError{errors.New("it records no version"), s.kind.label}
	}
	var problem string
	if err := s.db.QueryRow(`PRAGMA quick_check(1)`).Scan(&problem); err != nil {
		if damagedDB(err) {
			return &damageError{err, s.kind.label}
		}
		return err
	}
	if problem != "ok" {
		return &damageError{errors.New(oneLine(problem, maxErrorRunes)), s.kind.label}
	}
	return nil
}

// version reads the recorded schema version. ok is false when there is
// none that can be read as a version.
func (s *state) version() (version int, ok bool) {
	var text string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ? AND typeof(value) = 'text' AND length(value) <= 20`,
		metaVersion).Scan(&text); err != nil {
		return 0, false
	}
	version, err := strconv.Atoi(text)
	if err != nil || version < 1 {
		return 0, false
	}
	return version, true
}

// checkObjects refuses a schema with an object this build does not create,
// such as a trigger or a view put there to run during a sync, or without one
// of its tables or columns.
func (s *state) checkObjects() error {
	rows, err := s.db.Query(`SELECT type, name, coalesce(sql, '') FROM sqlite_master`)
	if err != nil {
		if damagedDB(err) {
			return &damageError{err, s.kind.label}
		}
		return err
	}
	seen := map[string]bool{}
	for rows.Next() {
		var typ, name, ddl string
		if err := rows.Scan(&typ, &name, &ddl); err != nil {
			rows.Close()
			return &damageError{err, s.kind.label}
		}
		switch {
		case typ == "table" && s.kind.tables[name] != "":
			// The table is the one this build creates, statement for
			// statement: one with the same columns and no primary key, or
			// without a rowid, would fail every run and never be replaced.
			if strings.Join(strings.Fields(ddl), " ") != s.kind.ddl[name] {
				rows.Close()
				return &damageError{fmt.Errorf("the table %s is not the one this build creates for the %s", name, s.kind.label), s.kind.label}
			}
			seen[name] = true
		case typ == "index" && strings.HasPrefix(name, "sqlite_autoindex_"):
		default:
			rows.Close()
			return &damageError{fmt.Errorf("it holds a %s named %q that this build does not create for the %s",
				oneLine(typ, 20), oneLine(name, 60), s.kind.label), s.kind.label}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		if damagedDB(err) {
			return &damageError{err, s.kind.label}
		}
		return err
	}
	if len(seen) != len(s.kind.tables) {
		return &damageError{errors.New("a table is missing"), s.kind.label}
	}
	for _, probe := range s.kind.tables {
		r, err := s.db.Query(probe)
		if err != nil {
			return &damageError{err, s.kind.label}
		}
		r.Close()
	}
	for table, query := range s.kind.types {
		var bad int
		if err := s.db.QueryRow(query).Scan(&bad); err != nil {
			return &damageError{err, s.kind.label}
		}
		if bad > 0 {
			return &damageError{fmt.Errorf("the table %s holds a value this build does not write", table), s.kind.label}
		}
	}
	return nil
}

func (s *state) Close() error { return s.db.Close() }

func (s *state) meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *state) setMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// lastSync is the end of the last completed sync, or zero.
func (s *state) lastSync(ctx context.Context) (time.Time, error) {
	v, err := s.meta(ctx, metaLastSync)
	if err != nil || v == "" {
		return time.Time{}, err
	}
	ns, err := strconv.ParseInt(v, 10, 64)
	if err != nil || ns <= 0 {
		return time.Time{}, nil
	}
	return time.Unix(0, ns), nil
}

// finish records how a sync ended.
func (s *state) finish(ctx context.Context, at time.Time, completed bool, lastError string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const upsert = `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`
	if completed {
		if _, err := tx.ExecContext(ctx, upsert, metaLastSync, strconv.FormatInt(at.UnixNano(), 10)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, upsert, metaLastError, lastError); err != nil {
		return err
	}
	return tx.Commit()
}

// docs lists the documents in the order they were first written.
func (s *state) docs(ctx context.Context) ([]docRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, modified, parent, folder, file, hash, link, synced_ns, status, error
		FROM docs ORDER BY rowid LIMIT ?`, maxStateRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []docRow
	for rows.Next() {
		var r docRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Modified, &r.Parent, &r.Folder, &r.File, &r.Hash, &r.Link,
			&r.SyncedNS, &r.Status, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// counts are the number of documents, and of those whose last export
// failed.
func (s *state) counts(ctx context.Context) (docs, failed int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(status <> 0), 0) FROM docs`).Scan(&docs, &failed)
	return docs, failed, err
}

// putDoc records a document, keeping its place in the order.
func (s *state) putDoc(ctx context.Context, r docRow) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO docs (id, name, modified, parent, folder, file, hash, link, synced_ns, status, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, modified = excluded.modified, parent = excluded.parent,
			folder = excluded.folder, file = excluded.file, hash = excluded.hash, link = excluded.link,
			synced_ns = excluded.synced_ns, status = excluded.status, error = excluded.error`,
		r.ID, r.Name, r.Modified, r.Parent, r.Folder, r.File, r.Hash, r.Link, r.SyncedNS, r.Status, r.Error)
	return err
}

// deleteDoc forgets a document.
func (s *state) deleteDoc(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM docs WHERE id = ?`, id)
	return err
}
