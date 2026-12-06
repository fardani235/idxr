package mail

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"modernc.org/sqlite"
)

// The hidden files a sync keeps in the mail folder. The indexer skips hidden
// entries, so it never reads them.
const (
	StateFile   = ".idxr-mail.db"
	damagedFile = ".idxr-mail.db.damaged"
	lockFile    = ".idxr-mail.lock"
)

// stateVersion is the version of the state schema this build writes.
const stateVersion = 2

// ErrBusy says another sync holds the folder.
var ErrBusy = errors.New("another mail sync is running for this folder")

// ErrNoState says no sync has written the folder yet.
var ErrNoState = errors.New("no mail sync has run for this folder")

// NewerStateError refuses a state database written by a newer build.
type NewerStateError struct{ Found int }

func (e *NewerStateError) Error() string {
	return fmt.Sprintf("the mail state has version %d, and this build reads up to version %d; use the newer idxr that wrote it",
		e.Found, stateVersion)
}

const schema = `
CREATE TABLE meta (version INTEGER NOT NULL);
CREATE TABLE mailboxes (
	id           INTEGER PRIMARY KEY CHECK (id = 1),
	address      TEXT    NOT NULL,
	name         TEXT    NOT NULL,
	uid_validity INTEGER NOT NULL,
	since        TEXT    NOT NULL DEFAULT '',
	last_sync    TEXT    NOT NULL DEFAULT '',
	last_error   TEXT    NOT NULL DEFAULT '',
	last_error_at TEXT   NOT NULL DEFAULT ''
);
CREATE TABLE messages (
	uid        INTEGER PRIMARY KEY,
	path       TEXT    NOT NULL,
	hash       TEXT    NOT NULL,
	size       INTEGER NOT NULL DEFAULT 0,
	mtime_ns   INTEGER NOT NULL DEFAULT 0,
	fetched_at TEXT    NOT NULL
);
CREATE TABLE failed (
	uid    INTEGER PRIMARY KEY,
	reason TEXT    NOT NULL,
	at     TEXT    NOT NULL
);
`

// State is the record of what a sync has written to one folder.
type State struct {
	db   *sql.DB
	path string
}

// Record is the mailbox row: which mailbox the folder holds, the date bound,
// and how the last runs ended.
type Record struct {
	Address     string
	Name        string
	UIDValidity uint32
	// Since is the date bound, YYYY-MM-DD, or "".
	Since string
	// LastSync is the end of the last successful run; LastError is the
	// failure of the last run that failed after it, and LastErrorAt its time.
	LastSync    time.Time
	LastError   string
	LastErrorAt time.Time
}

func stateDSN(path string, readOnly bool) string {
	// The database is in the mail folder, where anything can write it. A
	// schema that is not trusted cannot run functions with side effects
	// from a view or a trigger, and check refuses any object this build
	// did not create.
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() +
		"?_pragma=busy_timeout(5000)&_pragma=trusted_schema(0)"
	if readOnly {
		dsn += "&mode=ro"
	} else {
		dsn += "&_pragma=synchronous(FULL)"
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

// openState opens the state in folder, creating it. A database that is
// damaged, or that is not one, is renamed to .idxr-mail.db.damaged and a new
// one is made; rebuilt is then true, and the folder's generated files no
// longer have a record and are to be replaced.
func openState(folder string) (s *State, rebuilt bool, err error) {
	path := filepath.Join(folder, StateFile)
	s, err = openStateFile(path, true)
	if err == nil {
		return s, false, nil
	}
	var newer *NewerStateError
	if errors.As(err, &newer) || !isDamage(err) {
		return nil, false, err
	}
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		os.Remove(path + suffix)
	}
	if err := os.Rename(path, filepath.Join(folder, damagedFile)); err != nil {
		return nil, false, fmt.Errorf("move the damaged mail state aside: %w", err)
	}
	s, err = openStateFile(path, true)
	if err != nil {
		return nil, false, err
	}
	return s, true, nil
}

// damageError marks a state file that is to be replaced.
type damageError struct{ err error }

func (e *damageError) Error() string { return "the mail state is damaged: " + e.err.Error() }
func (e *damageError) Unwrap() error { return e.err }

func isDamage(err error) bool {
	var d *damageError
	return errors.As(err, &d)
}

func openStateFile(path string, create bool) (*State, error) {
	info, err := os.Lstat(path)
	switch {
	case err == nil && !info.Mode().IsRegular():
		return nil, fmt.Errorf("the mail state %s is not a regular file", path)
	case errors.Is(err, os.ErrNotExist) && !create:
		return nil, ErrNoState
	case errors.Is(err, os.ErrNotExist):
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create the mail state: %w", err)
		}
		f.Close()
	case err != nil:
		return nil, err
	}
	db, err := sql.Open("sqlite", stateDSN(path, !create))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &State{db: db, path: path}
	if err := s.check(create); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// check reads the schema version, creating the schema in an empty file. A
// file that SQLite cannot read, or whose schema is not this one, is damage.
func (s *State) check(create bool) error {
	var tables int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
		if damagedDB(err) {
			return &damageError{err}
		}
		return err
	}
	if tables == 0 {
		if !create {
			return &damageError{errors.New("it holds no tables")}
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO meta (version) VALUES (?)`, stateVersion); err != nil {
			return err
		}
		return tx.Commit()
	}
	var version int
	if err := s.db.QueryRow(`SELECT version FROM meta`).Scan(&version); err != nil {
		if damagedDB(err) || strings.Contains(err.Error(), "no such table") || errors.Is(err, sql.ErrNoRows) {
			return &damageError{err}
		}
		return err
	}
	if version > stateVersion {
		return &NewerStateError{Found: version}
	}
	if version < stateVersion {
		if err := migrateState(s.db, version); err != nil {
			return &damageError{err}
		}
	}
	var problem string
	if err := s.db.QueryRow(`PRAGMA quick_check(1)`).Scan(&problem); err != nil {
		if damagedDB(err) {
			return &damageError{err}
		}
		return err
	}
	if problem != "ok" {
		return &damageError{errors.New(problem)}
	}
	return s.checkObjects()
}

// migrateState upgrades an older state in place. Version 2 added the size and
// modification time of message.md, which the sync checks to repair an edited
// or deleted generated file. Rows from version 1 keep 0, 0: their file is
// checked for existence until the message is written again.
func migrateState(db *sql.DB, from int) error {
	if from != 1 {
		return fmt.Errorf("state version %d cannot be upgraded", from)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`ALTER TABLE messages ADD COLUMN size INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE messages ADD COLUMN mtime_ns INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE meta SET version = ?`, stateVersion); err != nil {
		return err
	}
	return tx.Commit()
}

// stateTables are the tables of the schema.
var stateTables = map[string]bool{"meta": true, "mailboxes": true, "messages": true, "failed": true}

// checkObjects refuses a schema with an object this build does not create,
// such as a trigger or a view put there to run during a sync, or without
// one of its tables.
func (s *State) checkObjects() error {
	rows, err := s.db.Query(`SELECT type, name FROM sqlite_master`)
	if err != nil {
		if damagedDB(err) {
			return &damageError{err}
		}
		return err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			return err
		}
		switch {
		case typ == "table" && stateTables[name]:
			seen[name] = true
		case typ == "index" && strings.HasPrefix(name, "sqlite_autoindex_"):
		default:
			return &damageError{fmt.Errorf("it holds a %s named %q that the sync does not create", typ, name)}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(seen) != len(stateTables) {
		return &damageError{errors.New("a table is missing")}
	}
	return nil
}

// Close closes the database.
func (s *State) Close() error { return s.db.Close() }

const timeFormat = time.RFC3339

func parseTime(s string) time.Time {
	t, _ := time.Parse(timeFormat, s)
	return t
}

// Record reads the mailbox row. ok is false before the first sync.
func (s *State) Record(ctx context.Context) (r Record, ok bool, err error) {
	var uv int64
	var last, lastErrAt string
	err = s.db.QueryRowContext(ctx, `SELECT address, name, uid_validity, since, last_sync, last_error, last_error_at
		FROM mailboxes WHERE id = 1`).Scan(&r.Address, &r.Name, &uv, &r.Since, &last, &r.LastError, &lastErrAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	r.UIDValidity = uint32(uv)
	r.LastSync, r.LastErrorAt = parseTime(last), parseTime(lastErrAt)
	return r, true, nil
}

// SetMailbox records which mailbox the folder holds, keeping the bound and
// the times.
func (s *State) SetMailbox(ctx context.Context, address, name string, uidValidity uint32) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO mailboxes (id, address, name, uid_validity) VALUES (1, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET address = excluded.address, name = excluded.name, uid_validity = excluded.uid_validity`,
		address, name, int64(uidValidity))
	return err
}

// SetSince records the date bound; "" clears it.
func (s *State) SetSince(ctx context.Context, since string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE mailboxes SET since = ? WHERE id = 1`, since)
	return err
}

// Succeeded records the end of a successful run and clears the last error.
func (s *State) Succeeded(ctx context.Context, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE mailboxes SET last_sync = ?, last_error = '', last_error_at = '' WHERE id = 1`,
		at.UTC().Format(timeFormat))
	return err
}

// Failed records the failure of a run. Before the first mailbox row exists
// it makes one, so status can show why the first sync failed.
func (s *State) Failed(ctx context.Context, address, reason string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO mailboxes (id, address, name, uid_validity, last_error, last_error_at)
		VALUES (1, ?, '', 0, ?, ?)
		ON CONFLICT (id) DO UPDATE SET last_error = excluded.last_error, last_error_at = excluded.last_error_at`,
		address, reason, at.UTC().Format(timeFormat))
	return err
}

// UIDs are the UIDs that were written, ascending.
func (s *State) UIDs(ctx context.Context) ([]uint32, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT uid FROM messages ORDER BY uid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint32
	for rows.Next() {
		var u int64
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, uint32(u))
	}
	return out, rows.Err()
}

// Count is the number of messages written.
func (s *State) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM messages`).Scan(&n)
	return n, err
}

// Path is the directory a written UID's files are in.
func (s *State) Path(ctx context.Context, uid uint32) (string, error) {
	var p string
	err := s.db.QueryRowContext(ctx, `SELECT path FROM messages WHERE uid = ?`, int64(uid)).Scan(&p)
	return p, err
}

// Paths lists the directories of every written UID.
func (s *State) Paths(ctx context.Context) (map[uint32]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT uid, path FROM messages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uint32]string{}
	for rows.Next() {
		var u int64
		var p string
		if err := rows.Scan(&u, &p); err != nil {
			return nil, err
		}
		out[uint32(u)] = p
	}
	return out, rows.Err()
}

// MessageRecord is one written message, with the size and modification time
// of its message.md so a later sync can tell that the file was changed or
// removed.
type MessageRecord struct {
	UID     uint32
	Path    string
	Size    int64
	MTimeNS int64
}

// Records lists every written message.
func (s *State) Records(ctx context.Context) ([]MessageRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT uid, path, size, mtime_ns FROM messages ORDER BY uid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MessageRecord
	for rows.Next() {
		var r MessageRecord
		var u int64
		if err := rows.Scan(&u, &r.Path, &r.Size, &r.MTimeNS); err != nil {
			return nil, err
		}
		r.UID = uint32(u)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Written is one message to record.
type Written struct {
	UID     uint32
	Path    string
	Hash    string
	Size    int64
	MTimeNS int64
}

// Commit records a batch in one transaction: the messages written and the
// failures, and it clears the failure of a message that is now written.
func (s *State) Commit(ctx context.Context, written []Written, failed map[uint32]string, at time.Time) error {
	if len(written) == 0 && len(failed) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := at.UTC().Format(timeFormat)
	for _, w := range written {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO messages (uid, path, hash, size, mtime_ns, fetched_at) VALUES (?, ?, ?, ?, ?, ?)`,
			int64(w.UID), w.Path, w.Hash, w.Size, w.MTimeNS, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM failed WHERE uid = ?`, int64(w.UID)); err != nil {
			return err
		}
	}
	uids := make([]uint32, 0, len(failed))
	for u := range failed {
		uids = append(uids, u)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	for _, u := range uids {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO failed (uid, reason, at) VALUES (?, ?, ?)`,
			int64(u), failed[u], now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Forget removes the records of uids, written or failed.
func (s *State) Forget(ctx context.Context, uids []uint32) error {
	if len(uids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range uids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE uid = ?`, int64(u)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM failed WHERE uid = ?`, int64(u)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Reset forgets every message and failure, for a mailbox that was renumbered
// or replaced. The bound is kept: it is the user's choice.
func (s *State) Reset(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM failed`); err != nil {
		return err
	}
	return tx.Commit()
}

// FailedCount is the number of messages recorded as failed.
func (s *State) FailedCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM failed`).Scan(&n)
	return n, err
}

// OpenStateReadOnly opens the state of folder without writing anything and
// without taking the lock. It returns ErrNoState when no sync has made one.
func OpenStateReadOnly(folder string) (*State, error) {
	return openStateFile(filepath.Join(folder, StateFile), false)
}
