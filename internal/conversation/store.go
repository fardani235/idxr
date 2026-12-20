// Package conversation keeps finished conversations across runs: the
// questions, the answers, and the sources each answer cited, one session per
// conversation, in a SQLite file under the state directory.
//
// It is not internal/session, which is the open folder with its index and
// model clients. A stored conversation is user data, not a cache: the index
// can be deleted and rebuilt, and this file cannot.
//
// The file holds what a person asked and what a model answered, so it is
// private: mode 0600 in a directory created mode 0700, deleted rows are
// overwritten, and nothing in it is a key or a password. Only the place of a
// cited passage is stored (path, kind, lines or page, heading), never its
// text: the note is in the folder and in the index already.
//
// Everything read back from the file is text from outside the program, as a
// note or a model reply is. The callers escape it where they show it.
package conversation

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	sqlite "modernc.org/sqlite" // pure-Go driver, so the binary builds without cgo

	"idxr/internal/locator"
)

// FileName is the store's file under the state directory.
const FileName = "sessions.db"

// Version is the store's PRAGMA user_version. A file with a larger one was
// written by a newer build and is not touched. Version 2 dropped the
// exchanges.estimated column an early build of version 1 wrote and no reader
// uses; a version 1 store is upgraded when it is opened.
const Version = 2

// The bounds of the store. They are constants, not settings.
const (
	// MaxSessions is the most sessions kept for one folder; the one updated
	// longest ago is dropped when another is saved.
	MaxSessions = 100
	// MaxExchanges is the most exchanges kept in one session; the oldest is
	// dropped when another is added.
	MaxExchanges = 200
)

// The most of each field that is stored. Every value is cut to its bound
// before it is written, so one exchange cannot grow the file without limit
// whatever built it.
const (
	maxQuestionBytes = 16 << 10
	maxAnswerBytes   = 1 << 20
	maxNoteBytes     = 4 << 10
	maxNameBytes     = 512
	maxPathBytes     = 4096
	maxHeadingBytes  = 2048
	// MaxCitations is the most cited sources stored for one exchange, and
	// MaxCitationNumber the largest number one of them can have.
	MaxCitations      = 64
	MaxCitationNumber = 4096
)

// ErrNoStore reports that the machine has no session store yet.
var ErrNoStore = errors.New("there is no session store yet")

// ErrNotFound reports that the store holds no session, exchange, or citation
// of that name.
var ErrNotFound = errors.New("no such session")

// ErrGone reports that the session an exchange was to be added to is not in
// the store any more: another run deleted it, or the bound dropped it.
var ErrGone = errors.New("the session is no longer in the store")

// ErrOtherFolder reports that the session belongs to another folder than
// the one the exchange was asked in.
var ErrOtherFolder = errors.New("the session belongs to another folder")

// StoreError reports a file at the store's path that this build does not
// use: one written by a newer build, or one that is not a session store. The
// file is left as it is.
type StoreError struct {
	Path string
	// Newer is the version the file records when it is a newer one, else 0.
	Newer int
}

func (e *StoreError) Error() string {
	if e.Newer > 0 {
		return fmt.Sprintf("the session store %s was written by a newer version of idxr (store version %d, this build knows %d); it was not changed",
			e.Path, e.Newer, Version)
	}
	return fmt.Sprintf("%s is not a session store; it was not changed", e.Path)
}

// Path is the store's file under the state directory dir.
func Path(dir string) string { return filepath.Join(dir, FileName) }

// Store is the open session store.
type Store struct {
	db   *sql.DB
	path string
	// readOnly says the directory cannot be written, so the store was opened
	// with SQLite's immutable flag. A read works; a write reports that the
	// database is read-only.
	readOnly bool
}

const schema = `
CREATE TABLE IF NOT EXISTS sessions(
  id         TEXT PRIMARY KEY,
  folder     TEXT NOT NULL,
  workspace  TEXT NOT NULL,
  created_ns INTEGER NOT NULL,
  updated_ns INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_folder ON sessions(folder, updated_ns);

CREATE TABLE IF NOT EXISTS exchanges(
  session         TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  seq             INTEGER NOT NULL,
  question        TEXT NOT NULL,
  answer          TEXT NOT NULL,
  body            TEXT NOT NULL,
  note            TEXT NOT NULL,
  model           TEXT NOT NULL,
  origin          TEXT NOT NULL,
  partial         INTEGER NOT NULL,
  at_ns           INTEGER NOT NULL,
  prompt_tokens   INTEGER NOT NULL,
  context_tokens  INTEGER NOT NULL,
  answer_tokens   INTEGER NOT NULL,
  sources_used    INTEGER NOT NULL,
  sources_dropped INTEGER NOT NULL,
  PRIMARY KEY(session, seq)
);

CREATE TABLE IF NOT EXISTS citations(
  session    TEXT NOT NULL,
  seq        INTEGER NOT NULL,
  number     INTEGER NOT NULL,
  path       TEXT NOT NULL,
  kind       TEXT NOT NULL,
  first_line INTEGER NOT NULL,
  last_line  INTEGER NOT NULL,
  page       INTEGER NOT NULL,
  heading    TEXT NOT NULL,
  PRIMARY KEY(session, seq, number),
  FOREIGN KEY(session, seq) REFERENCES exchanges(session, seq) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS bookmarks(
  session  TEXT NOT NULL,
  seq      INTEGER NOT NULL,
  citation INTEGER NOT NULL,
  at_ns    INTEGER NOT NULL,
  PRIMARY KEY(session, seq, citation),
  FOREIGN KEY(session, seq) REFERENCES exchanges(session, seq) ON DELETE CASCADE
);
`

// sqliteHeader starts every SQLite database file.
const sqliteHeader = "SQLite format 3\x00"

// Open opens the store under the state directory dir, creating the file and
// a missing directory: the directory mode 0700, the file mode 0600. An
// existing directory is used as it is.
//
// A file that is not a session store, or one of a newer version, returns a
// *StoreError and is not written. A path that is not a regular file, such as
// a symbolic link, is refused: the store is never opened through a link.
func Open(dir string) (*Store, error) { return open(dir, true) }

// OpenExisting opens the store only when the machine has one. It creates
// nothing: with no file, or with a file no store was ever written to, it
// returns ErrNoStore.
func OpenExisting(dir string) (*Store, error) { return open(dir, false) }

func open(dir string, create bool) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("this machine has no user state directory; set XDG_STATE_HOME")
	}
	path := Path(dir)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !create {
			return nil, ErrNoStore
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create the state directory: %w", err)
		}
		// Exclusive: a name that appeared meanwhile, a link included, is not
		// followed. Another run that created the store first is fine.
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		switch {
		case err == nil:
			// The mode asked for is cut by the umask but never widened; say
			// it again in case the file system ignored it.
			cerr := f.Chmod(0o600)
			f.Close()
			if cerr != nil {
				return nil, fmt.Errorf("create the session store: %w", cerr)
			}
		case !errors.Is(err, fs.ErrExist):
			return nil, fmt.Errorf("create the session store: %w", err)
		}
		if info, err = os.Lstat(path); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("the session store path %s is not a regular file", path)
	}
	if info.Size() == 0 && !create {
		return nil, ErrNoStore
	}
	if info.Size() > 0 {
		// Looked at before SQLite is given the file: a file of another kind
		// is reported from its first bytes, and nothing is written to it.
		ok, version, err := readHeader(path)
		if err != nil {
			return nil, fmt.Errorf("read the session store: %w", err)
		}
		if !ok {
			return nil, &StoreError{Path: path}
		}
		// A newer store is reported from its header as well: SQLite makes
		// the files of the log beside a database it only reads.
		if version > Version {
			return nil, &StoreError{Path: path, Newer: version}
		}
	}

	// Every connection gets the pragmas: they are per connection, not per
	// file. A transaction takes the write lock when it begins, so a save
	// waits for another run instead of failing half way.
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() +
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: the saves, the list, and the screen share it in turn.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path}
	if err := s.prepare(create); err != nil {
		db.Close()
		// A store in a directory that cannot be written, such as a restored
		// backup or a read-only mount, cannot make the shared-memory file a
		// write-ahead log needs for a read either. It is opened immutable:
		// no writer can run where the directory is read-only, so the file and
		// its log are the whole truth.
		if !create && isReadOnly(err) {
			ro, rerr := openReadOnly(path)
			if rerr == nil {
				return ro, nil
			}
		}
		return nil, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		// A store that was copied or restored with a wider mode is made
		// private again, with the log SQLite made beside it in that mode.
		// It is this build's store: prepare has read it.
		for _, suffix := range []string{"", "-wal", "-shm"} {
			os.Chmod(path+suffix, 0o600)
		}
	}
	return s, nil
}

// isReadOnly reports whether err is SQLite refusing a write because the file
// or its directory cannot be written.
func isReadOnly(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		code := se.Code() & 0xff
		return code == 8 || code == 14 // SQLITE_READONLY, SQLITE_CANTOPEN
	}
	return strings.Contains(err.Error(), "readonly")
}

// openReadOnly opens a store in a directory that cannot be written. The
// immutable flag tells SQLite not to look for or make a write-ahead log; no
// writer can run where the directory is read-only, so the file is the truth.
func openReadOnly(path string) (*Store, error) {
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() +
		"?_pragma=busy_timeout(5000)&mode=ro&immutable=1"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path, readOnly: true}
	if err := s.prepare(false); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// readHeader reads the start of the file at path: whether it is a SQLite
// database, and the user version its header records. The version in the
// header can be behind the one in the log; prepare reads it again through
// SQLite.
func readHeader(path string) (ok bool, version int, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return false, 0, err
	}
	defer f.Close()
	// The user version is the big-endian word at offset 60.
	head := make([]byte, 64)
	if _, err := io.ReadFull(f, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, 0, nil
		}
		return false, 0, err
	}
	if !bytes.HasPrefix(head, []byte(sqliteHeader)) {
		return false, 0, nil
	}
	return true, int(binary.BigEndian.Uint32(head[60:64]) & 0x7fffffff), nil
}

// The SQLite result codes that mean the file is not a usable database.
const (
	sqliteCorrupt = 11
	sqliteNotADB  = 26
)

func damaged(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code() & 0xff
	return code == sqliteCorrupt || code == sqliteNotADB
}

// migrate brings a version 1 store to Version. An early build of version 1
// wrote an exchanges.estimated column that nothing reads now; another run
// that upgraded first is seen inside the transaction and left alone.
func (s *Store) migrate() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("upgrade the session store: %w", err)
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("upgrade the session store: %w", err)
	}
	if version >= Version {
		return tx.Commit()
	}
	if err := dropEstimated(tx); err != nil {
		return fmt.Errorf("upgrade the session store: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, Version)); err != nil {
		return fmt.Errorf("upgrade the session store: %w", err)
	}
	return tx.Commit()
}

// dropEstimated removes the exchanges.estimated column when it is there.
func dropEstimated(tx *sql.Tx) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM pragma_table_info('exchanges') WHERE name = 'estimated'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	_, err := tx.Exec(`ALTER TABLE exchanges DROP COLUMN estimated`)
	return err
}

// prepare reads what the file is before anything is written to it, and
// creates the schema in an empty one.
func (s *Store) prepare(create bool) error {
	fail := func(err error) error {
		if damaged(err) {
			return &StoreError{Path: s.path}
		}
		return fmt.Errorf("read the session store %s: %w", s.path, err)
	}
	var version, tables, sessions int
	// One statement, so the three values are one snapshot: another run that
	// creates the store between two reads must not look like a foreign file.
	const state = `SELECT
		(SELECT user_version FROM pragma_user_version),
		(SELECT count(*) FROM sqlite_master WHERE type = 'table'),
		(SELECT coalesce(sum(name = 'sessions'), 0) FROM sqlite_master WHERE type = 'table')`
	if err := s.db.QueryRow(state).Scan(&version, &tables, &sessions); err != nil {
		return fail(err)
	}
	switch {
	case version > Version:
		return &StoreError{Path: s.path, Newer: version}
	case version == Version && sessions == 1:
		return nil
	case version == 1 && sessions == 1:
		if s.readOnly {
			// Reads name the columns they need and the extra column does not
			// stop them; an upgrade would write.
			return nil
		}
		return s.migrate()
	case version == 0 && tables == 0:
		if !create {
			return ErrNoStore
		}
	case version == 0 && sessions == 1:
		// Another run is creating the store: its schema transaction decides,
		// and this one uses what it made.
		if !create {
			return ErrNoStore
		}
	default:
		// A database of something else, or a store cut short.
		return &StoreError{Path: s.path}
	}

	// A new file, or an empty one that was there. It is made private before
	// anything is written to it.
	if err := os.Chmod(s.path, 0o600); err != nil {
		return fmt.Errorf("create the session store: %w", err)
	}
	// The journal mode is set first, outside a transaction, and the schema
	// and the version in one: another run that got here first is seen inside
	// it, and nothing is created twice.
	if _, err := s.db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		return fmt.Errorf("create the session store: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("create the session store: %w", err)
	}
	defer tx.Rollback()
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fail(err)
	}
	if version == 1 {
		// Another run created a version 1 store between the reads above; it
		// is upgraded here too.
		if err := dropEstimated(tx); err != nil {
			return fmt.Errorf("create the session store: %w", err)
		}
	}
	switch {
	case version > Version:
		return &StoreError{Path: s.path, Newer: version}
	case version >= Version:
		return nil
	}
	if _, err := tx.Exec(schema); err != nil {
		return fmt.Errorf("create the session store: %w", err)
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, Version)); err != nil {
		return fmt.Errorf("create the session store: %w", err)
	}
	return tx.Commit()
}

// Path is the store's file.
func (s *Store) Path() string { return s.path }

// Close releases the store.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Session is one stored conversation.
type Session struct {
	// ID is YYYYMMDDTHHMMSS-xxxxxx: the UTC second it was created and six
	// random hexadecimal digits.
	ID string
	// Folder is the resolved folder the conversation is about. It is the
	// key: a workspace is its folder, so a rename keeps its sessions.
	Folder string
	// Workspace is the name the workspace had when the session was last
	// saved. It is a label.
	Workspace string
	Created   time.Time
	Updated   time.Time
	// First is the question of the oldest exchange the session still holds.
	First string
	// Exchanges is how many exchanges the session holds.
	Exchanges int
}

// Title is the first question on one line, cut to max runes. The text is as
// stored: the caller escapes it for where it is shown.
func (s Session) Title(max int) string {
	title := strings.Join(strings.Fields(s.First), " ")
	if title == "" {
		return "(no question)"
	}
	if r := []rune(title); len(r) > max && max > 1 {
		title = string(r[:max-1]) + "…"
	}
	return title
}

// Body says what an exchange showed in place of, or as, its answer.
type Body string

const (
	// Prose is an answer a model wrote.
	Prose Body = "prose"
	// Passages is the ranked passages, shown when no model wrote an answer.
	Passages Body = "passages"
	// Nothing is a question nothing was found for, or whose search failed.
	Nothing Body = "nothing"
	// NoRoom is a question whose passages did not fit the model's window.
	NoRoom Body = "no_room"
	// Refused is a question whose filters were refused; nothing was searched.
	Refused Body = "refused"
)

// Valid reports whether b is a body this build knows.
func (b Body) Valid() bool {
	switch b {
	case Prose, Passages, Nothing, NoRoom, Refused:
		return true
	}
	return false
}

// Sentence is what an exchange shows when its body is not an answer: the
// fixed sentence for the kind, and "" for prose.
func (b Body) Sentence() string {
	switch b {
	case Prose:
		return ""
	case Passages:
		return "No answer was written; the passages found were shown instead."
	case NoRoom:
		return "No answer was written."
	case Refused:
		return "The question was not asked."
	}
	return "Nothing relevant to that question was found in this folder."
}

// Cost is what the prompt of an exchange cost; Context is 0 when no prompt
// was built.
type Cost struct {
	Prompt, Context, Answer int
	Used, Dropped           int
}

// Citation is the place of one cited source. The passage text is not kept.
type Citation struct {
	// Number is the citation number the answer used.
	Number    int
	Path      string
	Kind      string
	FirstLine int
	LastLine  int
	Page      int
	Heading   string
}

// Place is the place of the source in the fields a locator is written
// from. A stored citation keeps no character range, so the locator of an
// HTML, DOCX, or EPUB source names its heading, paragraph, or chapter alone.
func (c Citation) Place() locator.Place {
	return locator.Place{Kind: c.Kind, Heading: c.Heading, FirstLine: c.FirstLine, LastLine: c.LastLine, Page: c.Page}
}

// Locator is the place in the file, as the index writes it for the kind of
// the file: "lines 14-38", "line 3", "page 3", "Guide / Install",
// "paragraph 7", or "chapter 3". A citation stored before kinds were told
// apart is a page when it has one and lines otherwise.
func (c Citation) Locator() string { return c.Place().String() }

// DisplayLocator is Locator with an en dash in a range of lines.
func (c Citation) DisplayLocator() string { return c.Place().Display() }

// Exchange is one question with what it ended as.
type Exchange struct {
	// Seq numbers the exchange in its session, from 1. It is assigned by
	// Save and never reused, so a bookmark keeps pointing at its exchange
	// when older ones are dropped.
	Seq      int
	Question string
	// Answer is the answer text of a prose exchange, and "" otherwise.
	Answer string
	Body   Body
	// Note is why the exchange is not a whole answer, when it is not: the
	// refused filter, the window that was too small, the model's failure.
	Note   string
	Model  string
	Origin string
	// Partial says the answer was stopped, cut off, or broken part way.
	Partial   bool
	At        time.Time
	Cost      Cost
	Citations []Citation
}

// Whole reports whether the exchange is a finished answer a model wrote: the
// only kind that is exported as an answer.
func (e Exchange) Whole() bool {
	return e.Body == Prose && !e.Partial && strings.TrimSpace(e.Answer) != ""
}

// idPattern is the form of a session id.
var idPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}-[0-9a-f]{6}$`)

// ValidID reports whether id has the form of a session id. Nothing else is
// looked up, so a mistyped argument never reaches the store.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// NewID is an id for a session created at now.
func NewID(now time.Time) (string, error) {
	var nonce [3]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return now.UTC().Format("20060102T150405") + "-" + hex.EncodeToString(nonce[:]), nil
}

// cut returns s as valid UTF-8 of at most max bytes, without a NUL, cut at a
// character boundary.
func cut(s string, max int) string {
	s = strings.ToValidUTF8(s, "�")
	if strings.ContainsRune(s, 0) {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// count keeps a stored number in a sane range.
func count(n int) int {
	const most = 1 << 40
	switch {
	case n < 0:
		return 0
	case n > most:
		return most
	}
	return n
}

// bounded is the exchange as it is stored: every field within its bound.
func (e Exchange) bounded() Exchange {
	e.Question = cut(e.Question, maxQuestionBytes)
	e.Answer = cut(e.Answer, maxAnswerBytes)
	e.Note = cut(e.Note, maxNoteBytes)
	e.Model = cut(e.Model, maxNameBytes)
	e.Origin = cut(e.Origin, maxNameBytes)
	if !e.Body.Valid() {
		e.Body = Nothing
	}
	if e.Body != Prose {
		e.Answer = ""
	}
	e.Cost = Cost{Prompt: count(e.Cost.Prompt), Context: count(e.Cost.Context), Answer: count(e.Cost.Answer),
		Used: count(e.Cost.Used), Dropped: count(e.Cost.Dropped)}
	var cites []Citation
	seen := map[int]bool{}
	for _, c := range e.Citations {
		if len(cites) == MaxCitations {
			break
		}
		if c.Number < 1 || c.Number > MaxCitationNumber || seen[c.Number] {
			continue
		}
		seen[c.Number] = true
		cites = append(cites, Citation{Number: c.Number, Path: cut(c.Path, maxPathBytes), Kind: cut(c.Kind, maxNameBytes),
			FirstLine: count(c.FirstLine), LastLine: count(c.LastLine), Page: count(c.Page), Heading: cut(c.Heading, maxHeadingBytes)})
	}
	e.Citations = cites
	return e
}

// Save adds ex to the session id of folder and returns the id and the
// exchange's number. With an empty id it creates the session first. The
// workspace name is stored as the session's label, so a renamed workspace
// shows its new name after the next save.
//
// A session that is not in the store returns ErrGone, and one of another
// folder ErrOtherFolder; nothing is written for either. After the exchange
// is in, the bounds are applied: the oldest exchanges of the session past
// MaxExchanges and the folder's sessions past MaxSessions, the one updated
// longest ago first, are deleted with their citations and bookmarks. It is
// one transaction.
func (s *Store) Save(ctx context.Context, id, folder, workspace string, ex Exchange, now time.Time) (string, int, error) {
	if strings.TrimSpace(folder) == "" {
		return "", 0, errors.New("a conversation is saved for a workspace, and there is none")
	}
	if id != "" && !ValidID(id) {
		return "", 0, ErrGone
	}
	ex = ex.bounded()
	workspace = cut(workspace, maxNameBytes)
	if ex.At.IsZero() {
		ex.At = now
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()

	if id == "" {
		for try := 0; ; try++ {
			if id, err = NewID(now); err != nil {
				return "", 0, err
			}
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sessions(id, folder, workspace, created_ns, updated_ns) VALUES(?, ?, ?, ?, ?)`,
				id, folder, workspace, now.UnixNano(), now.UnixNano())
			if err != nil {
				return "", 0, err
			}
			if n, _ := res.RowsAffected(); n == 1 {
				break
			}
			if try == 8 {
				return "", 0, errors.New("no free session id")
			}
		}
	} else {
		var stored string
		switch err := tx.QueryRowContext(ctx, `SELECT folder FROM sessions WHERE id = ?`, id).Scan(&stored); {
		case errors.Is(err, sql.ErrNoRows):
			return "", 0, ErrGone
		case err != nil:
			return "", 0, err
		case stored != folder:
			return "", 0, ErrOtherFolder
		}
		// updated_ns never goes back, so a clock that did cannot make the
		// session being written the oldest one.
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET workspace = ?, updated_ns = max(updated_ns, ?) WHERE id = ?`,
			workspace, now.UnixNano(), id); err != nil {
			return "", 0, err
		}
	}

	var seq int
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(seq), 0) + 1 FROM exchanges WHERE session = ?`, id).Scan(&seq); err != nil {
		return "", 0, err
	}
	partial := 0
	if ex.Partial {
		partial = 1
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO exchanges(session, seq, question, answer, body, note, model, origin, partial, at_ns,
		prompt_tokens, context_tokens, answer_tokens, sources_used, sources_dropped) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, seq, ex.Question, ex.Answer, string(ex.Body), ex.Note, ex.Model, ex.Origin, partial, ex.At.UnixNano(),
		ex.Cost.Prompt, ex.Cost.Context, ex.Cost.Answer, ex.Cost.Used, ex.Cost.Dropped); err != nil {
		return "", 0, err
	}
	for _, c := range ex.Citations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO citations(session, seq, number, path, kind, first_line, last_line, page, heading)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, seq, c.Number, c.Path, c.Kind, c.FirstLine, c.LastLine, c.Page, c.Heading); err != nil {
			return "", 0, err
		}
	}

	// The bounds. The cascade removes the citations and the bookmarks.
	if _, err := tx.ExecContext(ctx, `DELETE FROM exchanges WHERE session = ? AND seq NOT IN
		(SELECT seq FROM exchanges WHERE session = ? ORDER BY seq DESC LIMIT ?)`, id, id, MaxExchanges); err != nil {
		return "", 0, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE folder = ? AND id <> ? AND id NOT IN
		(SELECT id FROM sessions WHERE folder = ? ORDER BY (id = ?) DESC, updated_ns DESC, id DESC LIMIT ?)`,
		folder, id, folder, id, MaxSessions)
	if err != nil {
		return "", 0, err
	}
	dropped, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	if dropped > 0 || seq > MaxExchanges {
		s.forget(ctx)
	}
	return id, seq, nil
}

// forget moves what the log still holds into the file and empties the log.
// secure_delete overwrites a deleted row in the file; the log can hold an
// older copy of its page until it is checkpointed, so a delete is followed by
// this. It is best effort: a reader in another run can hold the log, and the
// next checkpoint then does it.
func (s *Store) forget(ctx context.Context) {
	s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
}

const sessionColumns = `s.id, s.folder, s.workspace, s.created_ns, s.updated_ns,
	(SELECT count(*) FROM exchanges e WHERE e.session = s.id),
	coalesce((SELECT substr(e.question, 1, 400) FROM exchanges e WHERE e.session = s.id ORDER BY e.seq LIMIT 1), '')`

func scanSession(row interface{ Scan(...any) error }) (Session, error) {
	var s Session
	var created, updated int64
	if err := row.Scan(&s.ID, &s.Folder, &s.Workspace, &created, &updated, &s.Exchanges, &s.First); err != nil {
		return Session{}, err
	}
	s.Created, s.Updated = time.Unix(0, created), time.Unix(0, updated)
	s.Folder, s.Workspace, s.First = cut(s.Folder, maxPathBytes), cut(s.Workspace, maxNameBytes), cut(s.First, maxQuestionBytes)
	if s.Exchanges < 0 {
		s.Exchanges = 0
	}
	return s, nil
}

func (s *Store) sessions(ctx context.Context, where string, args ...any) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions s `+where+` ORDER BY s.updated_ns DESC, s.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		// A row whose id is not an id was not written by idxr. It cannot be
		// named to show or delete it, and its id is not text to print.
		if !ValidID(sess.ID) {
			continue
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// List returns the sessions of folder, the one updated last first.
func (s *Store) List(ctx context.Context, folder string) ([]Session, error) {
	return s.sessions(ctx, `WHERE s.folder = ?`, folder)
}

// ListAll returns every session in the store, the one updated last first.
func (s *Store) ListAll(ctx context.Context) ([]Session, error) {
	return s.sessions(ctx, ``)
}

// Find returns the session id without its exchanges, or ErrNotFound.
func (s *Store) Find(ctx context.Context, id string) (Session, error) {
	if !ValidID(id) {
		return Session{}, ErrNotFound
	}
	sess, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions s WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sess, err
}

// Get returns the session id and its exchanges, oldest first, each with its
// citations in number order. An id the store does not hold is ErrNotFound.
func (s *Store) Get(ctx context.Context, id string) (Session, []Exchange, error) {
	if !ValidID(id) {
		return Session{}, nil, ErrNotFound
	}
	// One read transaction, so the session and its rows are of one moment.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Session{}, nil, err
	}
	defer tx.Rollback()
	sess, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions s WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, nil, ErrNotFound
	}
	if err != nil {
		return Session{}, nil, err
	}
	// The values are cut in the query as well, by characters, so a file
	// something else wrote into is not read whole before it is bounded.
	rows, err := tx.QueryContext(ctx, `SELECT seq, substr(question, 1, ?), substr(answer, 1, ?), substr(body, 1, 32), substr(note, 1, ?),
		substr(model, 1, ?), substr(origin, 1, ?), partial, at_ns,
		prompt_tokens, context_tokens, answer_tokens, sources_used, sources_dropped
		FROM exchanges WHERE session = ? ORDER BY seq DESC LIMIT ?`,
		maxQuestionBytes, maxAnswerBytes, maxNoteBytes, maxNameBytes, maxNameBytes, id, MaxExchanges)
	if err != nil {
		return Session{}, nil, err
	}
	var exs []Exchange
	at := map[int]int{}
	for rows.Next() {
		var e Exchange
		var body string
		var partial int
		var ns int64
		if err := rows.Scan(&e.Seq, &e.Question, &e.Answer, &body, &e.Note, &e.Model, &e.Origin, &partial, &ns,
			&e.Cost.Prompt, &e.Cost.Context, &e.Cost.Answer, &e.Cost.Used, &e.Cost.Dropped); err != nil {
			rows.Close()
			return Session{}, nil, err
		}
		e.Body, e.Partial, e.At = Body(body), partial != 0, time.Unix(0, ns)
		// What is read is held to the same bounds as what is written: the
		// file can have been edited by something else.
		seq := e.Seq
		e = e.bounded()
		e.Seq = seq
		exs = append(exs, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Session{}, nil, err
	}
	// Oldest first.
	for i, j := 0, len(exs)-1; i < j; i, j = i+1, j-1 {
		exs[i], exs[j] = exs[j], exs[i]
	}
	for i, e := range exs {
		at[e.Seq] = i
	}
	crows, err := tx.QueryContext(ctx, `SELECT seq, number, substr(path, 1, ?), substr(kind, 1, ?), first_line, last_line, page, substr(heading, 1, ?)
		FROM citations WHERE session = ? AND number BETWEEN 1 AND ? ORDER BY seq DESC, number LIMIT ?`,
		maxPathBytes, maxNameBytes, maxHeadingBytes, id, MaxCitationNumber, MaxExchanges*MaxCitations)
	if err != nil {
		return Session{}, nil, err
	}
	defer crows.Close()
	for crows.Next() {
		var seq int
		var c Citation
		if err := crows.Scan(&seq, &c.Number, &c.Path, &c.Kind, &c.FirstLine, &c.LastLine, &c.Page, &c.Heading); err != nil {
			return Session{}, nil, err
		}
		if i, ok := at[seq]; ok {
			exs[i].Citations = append(exs[i].Citations, c)
		}
	}
	if err := crows.Err(); err != nil {
		return Session{}, nil, err
	}
	for i := range exs {
		seq := exs[i].Seq
		exs[i] = exs[i].bounded()
		exs[i].Seq = seq
	}
	return sess, exs, nil
}

// Delete removes the session id with its exchanges, citations, and
// bookmarks, and nothing else: no exported file and no note. An id the store
// does not hold is ErrNotFound.
func (s *Store) Delete(ctx context.Context, id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.forget(ctx)
	return nil
}

// Bookmark points at an answer or at one cited source of an exchange. It
// holds no text of its own: what is shown with it is read from the exchange.
type Bookmark struct {
	Session string
	Seq     int
	// Citation is 0 for a bookmarked answer, and the citation number
	// otherwise.
	Citation int
	At       time.Time
	// Question is the exchange's question, and Answer the start of its
	// answer; both are read from the exchange.
	Question string
	Answer   string
	Body     Body
	// Source is the cited source, set when Citation is not 0.
	Source Citation
}

// ToggleBookmark makes the bookmark when there is none and removes it when
// there is one, and reports whether it is now set. citation is 0 for the
// answer. An exchange or a citation the store does not hold is ErrNotFound.
func (s *Store) ToggleBookmark(ctx context.Context, id string, seq, citation int, now time.Time) (bool, error) {
	if !ValidID(id) || seq < 1 || citation < 0 {
		return false, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var n int
	if citation == 0 {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM exchanges WHERE session = ? AND seq = ?`, id, seq).Scan(&n)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM citations WHERE session = ? AND seq = ? AND number = ?`, id, seq, citation).Scan(&n)
	}
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, ErrNotFound
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM bookmarks WHERE session = ? AND seq = ? AND citation = ?`, id, seq, citation)
	if err != nil {
		return false, err
	}
	set := false
	if removed, _ := res.RowsAffected(); removed == 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO bookmarks(session, seq, citation, at_ns) VALUES(?, ?, ?, ?)`,
			id, seq, citation, now.UnixNano()); err != nil {
			return false, err
		}
		set = true
	}
	return set, tx.Commit()
}

// RemoveBookmark removes one bookmark. The exchange it pointed at is not
// changed. A bookmark that is not there is ErrNotFound.
func (s *Store) RemoveBookmark(ctx context.Context, id string, seq, citation int) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM bookmarks WHERE session = ? AND seq = ? AND citation = ?`, id, seq, citation)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MaxBookmarksListed is the most bookmarks one list returns.
const MaxBookmarksListed = 1000

// Bookmarks returns the bookmarks of folder's sessions, the newest first, at
// most MaxBookmarksListed of them.
func (s *Store) Bookmarks(ctx context.Context, folder string) ([]Bookmark, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.session, b.seq, b.citation, b.at_ns, substr(e.question, 1, 400), substr(e.answer, 1, 400), e.body,
		coalesce(c.path, ''), coalesce(c.kind, ''), coalesce(c.first_line, 0), coalesce(c.last_line, 0), coalesce(c.page, 0), coalesce(c.heading, '')
		FROM bookmarks b
		JOIN sessions s ON s.id = b.session
		JOIN exchanges e ON e.session = b.session AND e.seq = b.seq
		LEFT JOIN citations c ON c.session = b.session AND c.seq = b.seq AND c.number = b.citation
		WHERE s.folder = ? ORDER BY b.at_ns DESC, b.session DESC, b.seq DESC, b.citation LIMIT ?`, folder, MaxBookmarksListed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bookmark
	for rows.Next() {
		var b Bookmark
		var ns int64
		var body string
		if err := rows.Scan(&b.Session, &b.Seq, &b.Citation, &ns, &b.Question, &b.Answer, &body,
			&b.Source.Path, &b.Source.Kind, &b.Source.FirstLine, &b.Source.LastLine, &b.Source.Page, &b.Source.Heading); err != nil {
			return nil, err
		}
		b.At, b.Body, b.Source.Number = time.Unix(0, ns), Body(body), b.Citation
		b.Question, b.Answer = cut(b.Question, maxQuestionBytes), cut(b.Answer, maxQuestionBytes)
		b.Source.Path, b.Source.Heading = cut(b.Source.Path, maxPathBytes), cut(b.Source.Heading, maxHeadingBytes)
		out = append(out, b)
	}
	return out, rows.Err()
}
