package web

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

// maxStateRows is the most rows of one table a run reads, and a text value
// longer than 8192 characters makes the state damaged: a state that was
// filled by something else cannot take the memory of a run.
const maxStateRows = 100_000

// stateVersion is the version of the state schema this build writes.
const stateVersion = 1

// The keys of the meta table.
const (
	metaVersion   = "version"
	metaLastSync  = "last_sync_ns"
	metaLastError = "last_error"
)

// pages.url is the final URL. seeds.page is the final URL of the seed's own
// page, so two seeds whose redirects end at one page share one row and one
// file. links.url is the link as found; links.final_url is filled after its
// fetch, so a link row exists before its page does.
const schema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE seeds (
	url          TEXT PRIMARY KEY,
	added_ns     INTEGER NOT NULL,
	page         TEXT,
	status       INTEGER NOT NULL,
	error        TEXT    NOT NULL,
	attempted_ns INTEGER NOT NULL
);
CREATE TABLE pages (
	url           TEXT PRIMARY KEY,
	file          TEXT    NOT NULL,
	title         TEXT    NOT NULL,
	body_hash     TEXT    NOT NULL,
	etag          TEXT    NOT NULL,
	last_modified TEXT    NOT NULL,
	fetched_ns    INTEGER NOT NULL,
	size          INTEGER NOT NULL,
	mtime_ns      INTEGER NOT NULL,
	status        INTEGER NOT NULL,
	error         TEXT    NOT NULL
);
CREATE TABLE links (
	seed      TEXT    NOT NULL REFERENCES seeds(url) ON DELETE CASCADE,
	url       TEXT    NOT NULL,
	final_url TEXT    NOT NULL,
	status    INTEGER NOT NULL,
	error     TEXT    NOT NULL,
	PRIMARY KEY (seed, url)
);
`

// stateTables are the tables of the schema, with a statement that reads
// every column of each: a table that lacks one is not this schema.
var stateTables = map[string]string{
	"meta":  `SELECT key, value FROM meta LIMIT 0`,
	"seeds": `SELECT url, added_ns, page, status, error, attempted_ns FROM seeds LIMIT 0`,
	"pages": `SELECT url, file, title, body_hash, etag, last_modified, fetched_ns, size, mtime_ns, status, error FROM pages LIMIT 0`,
	"links": `SELECT seed, url, final_url, status, error FROM links LIMIT 0`,
}

// stateTypes count, per table, the rows that hold a value of another type
// than the schema gives the column. SQLite stores any type in any column,
// and a row this build cannot read back would stop every run.
var stateTypes = map[string]string{
	"meta": `SELECT count(*) FROM meta WHERE typeof(key) <> 'text' OR typeof(value) <> 'text'`,
	"seeds": `SELECT count(*) FROM seeds WHERE typeof(url) <> 'text' OR typeof(added_ns) <> 'integer'
		OR typeof(page) NOT IN ('text', 'null') OR typeof(status) <> 'integer' OR typeof(error) <> 'text'
		OR typeof(attempted_ns) <> 'integer'`,
	"pages": `SELECT count(*) FROM pages WHERE typeof(url) <> 'text' OR typeof(file) <> 'text' OR typeof(title) <> 'text'
		OR typeof(body_hash) <> 'text' OR typeof(etag) <> 'text' OR typeof(last_modified) <> 'text'
		OR typeof(fetched_ns) <> 'integer' OR typeof(size) <> 'integer' OR typeof(mtime_ns) <> 'integer'
		OR typeof(status) <> 'integer' OR typeof(error) <> 'text'`,
	"links": `SELECT count(*) FROM links WHERE typeof(seed) <> 'text' OR typeof(url) <> 'text'
		OR typeof(final_url) <> 'text' OR typeof(status) <> 'integer' OR typeof(error) <> 'text'`,
	// A text value longer than any this build writes.
	"meta (length)":  `SELECT count(*) FROM meta WHERE length(key) > 8192 OR length(value) > 8192`,
	"seeds (length)": `SELECT count(*) FROM seeds WHERE length(url) > 8192 OR length(page) > 8192 OR length(error) > 8192`,
	"pages (length)": `SELECT count(*) FROM pages WHERE length(url) > 8192 OR length(file) > 8192 OR length(title) > 8192
		OR length(body_hash) > 8192 OR length(etag) > 8192 OR length(last_modified) > 8192 OR length(error) > 8192`,
	"links (length)": `SELECT count(*) FROM links WHERE length(seed) > 8192 OR length(url) > 8192 OR length(final_url) > 8192
		OR length(error) > 8192`,
}

// state is the record of what the source keeps in one Web folder.
type state struct {
	db   *sql.DB
	path string
}

// seedRow is an added URL.
type seedRow struct {
	URL         string
	AddedNS     int64
	Page        string // the final URL of its page, or ""
	Status      int
	Error       string
	AttemptedNS int64
}

// pageRow is a written page, keyed by its final URL.
type pageRow struct {
	URL          string
	File         string
	Title        string
	BodyHash     string
	ETag         string
	LastModified string
	FetchedNS    int64 // 0 for a file that was adopted and never fetched
	Size         int64
	MTimeNS      int64
	Status       int
	Error        string
}

// linkRow is a link found in a seed's main text.
type linkRow struct {
	Seed     string
	URL      string
	FinalURL string // "" until its page was fetched
	Status   int
	Error    string
}

func stateDSN(path string, readOnly bool) string {
	// The database is in the workspace, where anything can write it. A
	// schema that is not trusted cannot run functions with side effects from
	// a view or a trigger, and check refuses any object this build did not
	// create. The journal is a rollback journal, so a reader needs no
	// shared-memory file beside it.
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() +
		"?_pragma=busy_timeout(5000)&_pragma=trusted_schema(0)&_pragma=foreign_keys(1)"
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

// damageError marks a state file that is to be replaced.
type damageError struct{ err error }

func (e *damageError) Error() string { return "the web state is damaged: " + e.err.Error() }
func (e *damageError) Unwrap() error { return e.err }

func isDamage(err error) bool {
	var d *damageError
	return errors.As(err, &d)
}

// IsDamaged reports whether err says the state file cannot be read as the
// state, which the next writing command repairs by moving it aside.
func IsDamaged(err error) bool { return isDamage(err) }

// openState opens the state in the Web folder dir, creating it. A database
// that is damaged, or that is not one, is renamed to
// .idxr-web.db.damaged-<stamp> and a new one is made. rebuilt is true when
// the state is new: its seed list is empty. moved is the name the damaged
// file was given, or "".
func openState(dir string, now time.Time) (s *state, rebuilt bool, moved string, err error) {
	path := filepath.Join(dir, StateFile)
	_, statErr := os.Lstat(path)
	fresh := errors.Is(statErr, os.ErrNotExist)
	s, err = openStateFile(path, true)
	if err == nil {
		return s, fresh, "", nil
	}
	var newer *NewerStateError
	if errors.As(err, &newer) || !isDamage(err) {
		return nil, false, "", err
	}
	os.Remove(path + "-journal")
	moved = damagedPrefix + now.UTC().Format("20060102T150405Z")
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(dir, moved)); errors.Is(err, os.ErrNotExist) {
			break
		}
		if i > 1000 {
			return nil, false, "", fmt.Errorf("move the damaged web state aside: too many damaged copies in %s", dir)
		}
		moved = damagedPrefix + now.UTC().Format("20060102T150405Z") + "-" + strconv.Itoa(i)
	}
	if err := os.Rename(path, filepath.Join(dir, moved)); err != nil {
		return nil, false, "", fmt.Errorf("move the damaged web state aside: %w", err)
	}
	s, err = openStateFile(path, true)
	if err != nil {
		return nil, false, "", err
	}
	return s, true, moved, nil
}

// openStateReadOnly opens the state without writing anything and without
// taking the lock. It returns ErrNoState when there is none.
func openStateReadOnly(dir string) (*state, error) {
	return openStateFile(filepath.Join(dir, StateFile), false)
}

func openStateFile(path string, create bool) (*state, error) {
	info, err := os.Lstat(path)
	existing := err == nil
	switch {
	case err == nil && !info.Mode().IsRegular():
		return nil, fmt.Errorf("the web state %s is not a regular file", path)
	case errors.Is(err, os.ErrNotExist) && !create:
		return nil, ErrNoState
	case errors.Is(err, os.ErrNotExist):
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("create the web state: %w", err)
		}
		f.Close()
	case err != nil:
		return nil, err
	}
	// SQLite writes its journal beside the database and follows a link
	// there, so a journal that is not a plain file is refused first.
	if j, err := os.Lstat(path + "-journal"); err == nil && !j.Mode().IsRegular() {
		return nil, fmt.Errorf("the web state journal %s-journal is not a regular file", path)
	}
	if err := rollbackFormat(path, existing); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", stateDSN(path, !create))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &state{db: db, path: path}
	if err := s.check(create); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// rollbackFormat refuses a database file whose header says it uses a
// write-ahead log. This build never writes one, and opening one, even to
// read, makes a log and a shared-memory file beside it. A state file that
// already existed and is empty is damage: its seed list cannot be read, and
// the writing path reports it like any other file it has to replace.
func rollbackFormat(path string, existing bool) error {
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var header [20]byte
	n, _ := io.ReadFull(f, header[:])
	if n == 0 {
		if existing {
			return &damageError{errors.New("it is empty")}
		}
		return nil // a new, empty file
	}
	if n < len(header) || header[18] != 1 || header[19] != 1 {
		return &damageError{errors.New("it is not a database with a rollback journal")}
	}
	return nil
}

// check reads the schema version, creating the schema in an empty file. A
// file that SQLite cannot read, or whose schema is not this one, is damage.
func (s *state) check(create bool) error {
	var tables int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table'`).Scan(&tables); err != nil {
		if interruptedDB(err) {
			return fmt.Errorf("%w: %v", ErrInterrupted, err)
		}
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
		if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?)`, metaVersion, strconv.Itoa(stateVersion)); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := s.checkObjects(); err != nil {
		return err
	}
	var text string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, metaVersion).Scan(&text); err != nil {
		if damagedDB(err) || errors.Is(err, sql.ErrNoRows) {
			return &damageError{err}
		}
		return err
	}
	version, err := strconv.Atoi(text)
	if err != nil || version < 1 {
		return &damageError{fmt.Errorf("its version is %q", oneLine(text, 40))}
	}
	if version > stateVersion {
		return &NewerStateError{Path: s.path, Found: version}
	}
	var problem string
	if err := s.db.QueryRow(`PRAGMA quick_check(1)`).Scan(&problem); err != nil {
		if damagedDB(err) {
			return &damageError{err}
		}
		return err
	}
	if problem != "ok" {
		return &damageError{errors.New(oneLine(problem, maxErrorRunes))}
	}
	return nil
}

// checkObjects refuses a schema with an object this build does not create,
// such as a trigger or a view put there to run during a sync, or without one
// of its tables or columns.
func (s *state) checkObjects() error {
	rows, err := s.db.Query(`SELECT type, name FROM sqlite_master`)
	if err != nil {
		if damagedDB(err) {
			return &damageError{err}
		}
		return err
	}
	seen := map[string]bool{}
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			rows.Close()
			return &damageError{err}
		}
		switch {
		case typ == "table" && stateTables[name] != "":
			seen[name] = true
		case typ == "index" && strings.HasPrefix(name, "sqlite_autoindex_"):
		default:
			rows.Close()
			return &damageError{fmt.Errorf("it holds a %s named %q that the web source does not create",
				oneLine(typ, 20), oneLine(name, 60))}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		if damagedDB(err) {
			return &damageError{err}
		}
		return err
	}
	if len(seen) != len(stateTables) {
		return &damageError{errors.New("a table is missing")}
	}
	for _, probe := range stateTables {
		r, err := s.db.Query(probe)
		if err != nil {
			return &damageError{err}
		}
		r.Close()
	}
	for table, query := range stateTypes {
		var bad int
		if err := s.db.QueryRow(query).Scan(&bad); err != nil {
			return &damageError{err}
		}
		if bad > 0 {
			return &damageError{fmt.Errorf("the table %s holds a value this build does not write", table)}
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

// seeds lists the seeds in the order they were added.
func (s *state) seeds(ctx context.Context) ([]seedRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT url, added_ns, page, status, error, attempted_ns FROM seeds ORDER BY added_ns, rowid LIMIT ?`, maxStateRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []seedRow
	for rows.Next() {
		var r seedRow
		var page sql.NullString
		if err := rows.Scan(&r.URL, &r.AddedNS, &page, &r.Status, &r.Error, &r.AttemptedNS); err != nil {
			return nil, err
		}
		r.Page = page.String
		out = append(out, r)
	}
	return out, rows.Err()
}

// pages lists the pages in the order they were first written.
func (s *state) pages(ctx context.Context) ([]pageRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT url, file, title, body_hash, etag, last_modified, fetched_ns, size, mtime_ns, status, error
		FROM pages ORDER BY rowid LIMIT ?`, maxStateRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pageRow
	for rows.Next() {
		var r pageRow
		if err := rows.Scan(&r.URL, &r.File, &r.Title, &r.BodyHash, &r.ETag, &r.LastModified, &r.FetchedNS, &r.Size, &r.MTimeNS,
			&r.Status, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// links lists every link row, in seed order and then the order found.
func (s *state) links(ctx context.Context) ([]linkRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seed, url, final_url, status, error FROM links ORDER BY rowid LIMIT ?`, maxStateRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []linkRow
	for rows.Next() {
		var r linkRow
		if err := rows.Scan(&r.Seed, &r.URL, &r.FinalURL, &r.Status, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *state) countSeeds(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM seeds`).Scan(&n)
	return n, err
}

func (s *state) countPages(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pages`).Scan(&n)
	return n, err
}

// addSeed records a seed. added is false when it was one already. A page
// already written under that URL becomes the seed's page, so the seed keeps
// it from the first moment.
func (s *state) addSeed(ctx context.Context, u string, at time.Time) (added bool, err error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO seeds (url, added_ns, page, status, error, attempted_ns)
		VALUES (?, ?, (SELECT url FROM pages WHERE url = ?), 0, '', 0)
		ON CONFLICT (url) DO NOTHING`, u, at.UnixNano(), u)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// removeSeed removes a seed and, through the foreign key, its links.
func (s *state) removeSeed(ctx context.Context, u string) (removed bool, err error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM seeds WHERE url = ?`, u)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// putSeed records how a seed's last fetch ended.
func (s *state) putSeed(ctx context.Context, r seedRow) error {
	return putSeed(ctx, s.db, r)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func putSeed(ctx context.Context, db execer, r seedRow) error {
	var page any
	if r.Page != "" {
		page = r.Page
	}
	_, err := db.ExecContext(ctx, `UPDATE seeds SET page = ?, status = ?, error = ?, attempted_ns = ? WHERE url = ?`,
		page, r.Status, r.Error, r.AttemptedNS, r.URL)
	return err
}

// putPage records a page, keeping its place in the order.
func (s *state) putPage(ctx context.Context, r pageRow) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pages (url, file, title, body_hash, etag, last_modified, fetched_ns, size, mtime_ns, status, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (url) DO UPDATE SET file = excluded.file, title = excluded.title, body_hash = excluded.body_hash,
			etag = excluded.etag, last_modified = excluded.last_modified, fetched_ns = excluded.fetched_ns,
			size = excluded.size, mtime_ns = excluded.mtime_ns, status = excluded.status, error = excluded.error`,
		r.URL, r.File, r.Title, r.BodyHash, r.ETag, r.LastModified, r.FetchedNS, r.Size, r.MTimeNS, r.Status, r.Error)
	return err
}

// deletePage forgets a page and clears every pointer to it, in one
// transaction.
func (s *state) deletePage(ctx context.Context, u string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM pages WHERE url = ?`, u); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE seeds SET page = NULL WHERE page = ?`, u); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE links SET final_url = '' WHERE final_url = ?`, u); err != nil {
		return err
	}
	return tx.Commit()
}

// putLink records a link row: when it is found, and after its fetch.
func (s *state) putLink(ctx context.Context, r linkRow) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO links (seed, url, final_url, status, error) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (seed, url) DO UPDATE SET final_url = excluded.final_url, status = excluded.status, error = excluded.error`,
		r.Seed, r.URL, r.FinalURL, r.Status, r.Error)
	return err
}

// replaceLinks replaces a seed's link rows and records the seed's fetch, in
// one transaction. It is called only after the seed's fetch, extraction, and
// page write succeeded.
func (s *state) replaceLinks(ctx context.Context, seed seedRow, links []linkRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM links WHERE seed = ?`, seed.URL); err != nil {
		return err
	}
	for _, l := range links {
		if _, err := tx.ExecContext(ctx, `INSERT INTO links (seed, url, final_url, status, error) VALUES (?, ?, ?, ?, ?)`,
			seed.URL, l.URL, l.FinalURL, l.Status, l.Error); err != nil {
			return err
		}
	}
	if err := putSeed(ctx, tx, seed); err != nil {
		return err
	}
	return tx.Commit()
}

// unkept names the pages that no seed and no link keeps: the ones a removal
// pass would take.
func (s *state) unkept(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT url FROM pages
		WHERE url NOT IN (SELECT page FROM seeds WHERE page IS NOT NULL)
		  AND url NOT IN (SELECT final_url FROM links WHERE final_url <> '')
		ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
