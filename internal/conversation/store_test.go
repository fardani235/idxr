package conversation

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var ctx = context.Background()

// at is a fixed start for the times a test writes.
var at = time.Date(2026, 12, 9, 10, 15, 0, 0, time.UTC)

func open1(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state", "idxr")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func prose(q, a string, cites ...Citation) Exchange {
	return Exchange{Question: q, Answer: a, Body: Prose, Model: "qwen-test", Origin: "local",
		Cost: Cost{Prompt: 300, Context: 8192, Answer: 2048, Used: 2, Dropped: 1}, Citations: cites}
}

func save(t *testing.T, s *Store, id, folder string, ex Exchange, when time.Time) (string, int) {
	t.Helper()
	id, seq, err := s.Save(ctx, id, folder, "notes", ex, when)
	if err != nil {
		t.Fatal(err)
	}
	return id, seq
}

func rowCount(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// raw is every byte the store has on disk: the file, its log, and the log's
// index.
func raw(t *testing.T, dir string) []byte {
	t.Helper()
	var all []byte
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		data, err := os.ReadFile(Path(dir) + suffix)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		all = append(all, data...)
	}
	return all
}

// --- 1.1 the file ---

func TestAnExistingStateDirectoryIsUsedAsItIs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are not kept on Windows")
	}
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o755 {
		t.Errorf("the directory's mode was changed to %o", info.Mode().Perm())
	}
	if info, _ := os.Stat(Path(dir)); info.Mode().Perm() != 0o600 {
		t.Errorf("the file has mode %o", info.Mode().Perm())
	}
}

// A file that is there with a wider mode, empty or a store that was copied
// in, is made private when it is opened, with the log beside it.
func TestAWiderModeIsMadePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are not kept on Windows")
	}
	dir := t.TempDir()
	if err := os.WriteFile(Path(dir), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(Path(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	save(t, s, "", "/notes", prose("q", "a"), at)
	s.Close()
	if info, _ := os.Stat(Path(dir)); info.Mode().Perm() != 0o600 {
		t.Fatalf("an empty file became a store of mode %o", info.Mode().Perm())
	}
	if err := os.Chmod(Path(dir), 0o664); err != nil {
		t.Fatal(err)
	}
	r, err := OpenExisting(dir)
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	if info, _ := os.Stat(Path(dir)); info.Mode().Perm() != 0o600 {
		t.Fatalf("the store was left with mode %o", info.Mode().Perm())
	}
	// The log SQLite makes beside a wide file takes its mode; it is made
	// private too, before anything is written through it.
	if err := os.Chmod(Path(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	save(t, s, "", "/notes", prose("WIDE-MARKER", "a"), at)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(Path(dir) + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("sessions.db%s has mode %o", suffix, info.Mode().Perm())
		}
	}
}

// A row whose id is not an id was not written by idxr: it is not listed, so
// its id is never printed, and it cannot be opened.
func TestARowWithAForeignIDIsNotListed(t *testing.T) {
	s, _ := open1(t)
	good, _ := save(t, s, "", "/notes", prose("q", "a"), at)
	const evil = "evil\x1b[31m\x1b]0;title\x07id"
	if _, err := s.db.Exec(`INSERT INTO sessions VALUES(?, '/notes', 'w', 1, 9223372036854775807)`, evil); err != nil {
		t.Fatal(err)
	}
	for _, list := range []func() ([]Session, error){func() ([]Session, error) { return s.List(ctx, "/notes") }, func() ([]Session, error) { return s.ListAll(ctx) }} {
		got, err := list()
		if err != nil || len(got) != 1 || got[0].ID != good {
			t.Fatalf("list %+v, %v", got, err)
		}
	}
	if _, _, err := s.Get(ctx, evil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
}

func TestPragmas(t *testing.T) {
	s, _ := open1(t)
	for pragma, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1", "secure_delete": "1",
		"user_version": fmt.Sprint(Version), "busy_timeout": "5000"} {
		var got string
		if err := s.db.QueryRow(`PRAGMA ` + pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s is %s, want %s", pragma, got, want)
		}
	}
}

// The columns are a list a reviewer can read: nothing in the store is a key
// or a password, and a column that could hold one does not appear unnoticed.
func TestTheSchemaHoldsNoSecret(t *testing.T) {
	s, _ := open1(t)
	rows, err := s.db.Query(`SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type = 'table' ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		got[table] = append(got[table], column)
		for _, word := range []string{"key", "password", "secret", "credential", "passage"} {
			if strings.Contains(column, word) || column == "text" {
				t.Errorf("%s.%s looks like a secret or a passage text", table, column)
			}
		}
	}
	want := map[string][]string{
		"sessions": {"created_ns", "folder", "id", "updated_ns", "workspace"},
		"exchanges": {"answer", "answer_tokens", "at_ns", "body", "context_tokens", "model", "note", "origin", "partial",
			"prompt_tokens", "question", "seq", "session", "sources_dropped", "sources_used"},
		"citations": {"first_line", "heading", "kind", "last_line", "number", "page", "path", "seq", "session"},
		"bookmarks": {"at_ns", "citation", "seq", "session"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("columns:\n%v\nwant:\n%v", got, want)
	}
}

func TestASecondOpenKeepsTheStore(t *testing.T) {
	s, dir := open1(t)
	id, _ := save(t, s, "", "/notes", prose("what was decided", "Tiers [1].", Citation{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 5, LastLine: 10, Heading: "Pricing / Decision"}), at)
	s.Close()

	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	list, err := again.List(ctx, "/notes")
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].Exchanges != 1 || list[0].First != "what was decided" {
		t.Fatalf("list %+v, %v", list, err)
	}
	// Two handles at once, as the chat and a command are.
	third, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	if _, seq := save(t, third, id, "/notes", prose("and then", "More."), at.Add(time.Minute)); seq != 2 {
		t.Fatalf("seq %d", seq)
	}
	if _, exs, err := again.Get(ctx, id); err != nil || len(exs) != 2 {
		t.Fatalf("the first handle sees %d exchanges, %v", len(exs), err)
	}
}

// unchanged fails when opening the store at dir changes a byte of what is
// there, or adds a file.
func unchanged(t *testing.T, dir string, try func() error) error {
	t.Helper()
	list := func() map[string]string {
		out := map[string]string{}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Type().IsRegular() {
				data, err := os.ReadFile(filepath.Join(dir, e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				out[e.Name()] = string(data)
			} else {
				out[e.Name()] = e.Type().String()
			}
		}
		return out
	}
	before := list()
	err := try()
	if after := list(); !reflect.DeepEqual(before, after) {
		t.Errorf("the directory was changed: %d entries before, %d after", len(before), len(after))
	}
	return err
}

func TestANewerStoreIsReportedAndNotWritten(t *testing.T) {
	s, dir := open1(t)
	id, _ := save(t, s, "", "/notes", prose("q", "a"), at)
	if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, Version+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for _, opener := range []func(string) (*Store, error){Open, OpenExisting} {
		err := unchanged(t, dir, func() error {
			st, err := opener(dir)
			if st != nil {
				st.Close()
			}
			return err
		})
		var serr *StoreError
		if !errors.As(err, &serr) || serr.Newer != Version+1 || !strings.Contains(err.Error(), "newer version") || !strings.Contains(err.Error(), "not changed") {
			t.Fatalf("error %v", err)
		}
	}
	// The data is still what it was.
	db, err := sql.Open("sqlite", Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRow(`SELECT id FROM sessions`).Scan(&got); err != nil || got != id {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestAFileThatIsNotAStoreIsReportedAndNotWritten(t *testing.T) {
	other := func(t *testing.T, dir string) {
		db, err := sql.Open("sqlite", Path(dir))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE things(id INTEGER); INSERT INTO things VALUES(1)`); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	cases := map[string]func(t *testing.T, dir string){
		"text": func(t *testing.T, dir string) {
			if err := os.WriteFile(Path(dir), []byte("these are my notes, not a database\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"short": func(t *testing.T, dir string) {
			if err := os.WriteFile(Path(dir), []byte("SQLite"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"header only": func(t *testing.T, dir string) {
			if err := os.WriteFile(Path(dir), append([]byte(sqliteHeader), bytes.Repeat([]byte{0x00}, 4096)...), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"another database": other,
		"a store cut short": func(t *testing.T, dir string) {
			other(t, dir)
			db, _ := sql.Open("sqlite", Path(dir))
			if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
				t.Fatal(err)
			}
			db.Close()
		},
	}
	for name, make := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			make(t, dir)
			for _, opener := range []func(string) (*Store, error){Open, OpenExisting} {
				err := unchanged(t, dir, func() error {
					st, err := opener(dir)
					if st != nil {
						st.Close()
					}
					return err
				})
				var serr *StoreError
				if !errors.As(err, &serr) || serr.Newer != 0 || !strings.Contains(err.Error(), "is not a session store") {
					t.Fatalf("error %v", err)
				}
			}
		})
	}
}

func TestOpenExistingCreatesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state", "idxr")
	if _, err := OpenExisting(dir); !errors.Is(err, ErrNoStore) {
		t.Fatalf("error %v", err)
	}
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the state directory was created")
	}
	// A file that was created and never written to is no store either, and
	// stays as it is.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(dir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := unchanged(t, dir, func() error { _, err := OpenExisting(dir); return err })
	if !errors.Is(err, ErrNoStore) {
		t.Fatalf("error %v", err)
	}
	// Open finishes what was started.
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(""); err == nil {
		t.Fatal("a machine with no state directory opened a store")
	}
}

// --- 1.2 the records ---

func TestRoundTrip(t *testing.T) {
	s, _ := open1(t)
	first := Exchange{Question: "what did we decide\nabout pricing", Answer: "Usage tiers with a floor [1][3].", Body: Prose,
		Note: "", Model: "qwen-test", Origin: "local", At: at,
		Cost: Cost{Prompt: 665, Context: 8192, Answer: 2048, Used: 4, Dropped: 2},
		Citations: []Citation{
			{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 5, LastLine: 10, Heading: "Pricing / Decision"},
			{Number: 3, Path: "paper.pdf", Kind: "pdf", Page: 3},
		}}
	id, seq := save(t, s, "", "/home/me/notes", first, at)
	if !ValidID(id) || seq != 1 || !strings.HasPrefix(id, "20261209T101500-") {
		t.Fatalf("id %q seq %d", id, seq)
	}
	second := Exchange{Question: "and the rollback", Body: Passages, Note: "The chat model failed (timeout).", Partial: false,
		Citations: []Citation{{Number: 1, Path: "deploy.md", Kind: "markdown", FirstLine: 7, LastLine: 7}}}
	if _, seq := save(t, s, id, "/home/me/notes", second, at.Add(time.Hour)); seq != 2 {
		t.Fatalf("seq %d", seq)
	}
	third := Exchange{Question: "stopped", Answer: "Half an", Body: Prose, Partial: true, Note: "Stopped. The text above is partial."}
	save(t, s, id, "/home/me/notes", third, at.Add(2*time.Hour))

	sess, exs, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Folder != "/home/me/notes" || sess.Workspace != "notes" || !sess.Created.Equal(at) || !sess.Updated.Equal(at.Add(2*time.Hour)) ||
		sess.Exchanges != 3 || sess.First != first.Question {
		t.Fatalf("session %+v", sess)
	}
	if sess.Title(80) != "what did we decide about pricing" || sess.Title(10) != "what did …" {
		t.Fatalf("title %q, %q", sess.Title(80), sess.Title(10))
	}
	first.Seq = 1
	if !exs[0].At.Equal(at) {
		t.Fatalf("time %v", exs[0].At)
	}
	exs[0].At = first.At
	if !reflect.DeepEqual(exs[0], first) {
		t.Fatalf("first exchange:\n%+v\nwant:\n%+v", exs[0], first)
	}
	if exs[1].Body != Passages || exs[1].Answer != "" || exs[1].Note != second.Note || exs[1].Model != "" ||
		len(exs[1].Citations) != 1 || exs[1].Citations[0].Locator() != "line 7" || !exs[1].At.Equal(at.Add(time.Hour)) {
		t.Fatalf("second exchange %+v", exs[1])
	}
	if !exs[2].Partial || exs[2].Answer != "Half an" || exs[2].Whole() || !exs[0].Whole() || exs[1].Whole() {
		t.Fatalf("third exchange %+v", exs[2])
	}
	if got := []string{exs[0].Citations[0].Locator(), exs[0].Citations[1].Locator()}; !reflect.DeepEqual(got, []string{"lines 5-10", "page 3"}) {
		t.Fatalf("locators %q", got)
	}

	// The list is scoped to the folder, newest first; the other folder is
	// in the whole list only.
	other, _ := save(t, s, "", "/home/me/work", prose("work question", "a"), at.Add(3*time.Hour))
	older, _ := save(t, s, "", "/home/me/notes", prose("older", "a"), at.Add(-time.Hour))
	list, err := s.List(ctx, "/home/me/notes")
	if err != nil || len(list) != 2 || list[0].ID != id || list[1].ID != older {
		t.Fatalf("list %+v, %v", list, err)
	}
	all, err := s.ListAll(ctx)
	if err != nil || len(all) != 3 || all[0].ID != other {
		t.Fatalf("all %+v, %v", all, err)
	}
	if found, err := s.Find(ctx, other); err != nil || found.Folder != "/home/me/work" {
		t.Fatalf("find %+v, %v", found, err)
	}
	if list, err := s.List(ctx, "/nowhere"); err != nil || len(list) != 0 {
		t.Fatalf("list of another folder %+v, %v", list, err)
	}
}

func TestUnknownAndMalformedIDs(t *testing.T) {
	s, _ := open1(t)
	id, _ := save(t, s, "", "/notes", prose("q", "a"), at)
	for _, bad := range []string{"", "20261209T101500-zzzzzz", "20261209T101500-abcdef", "x", id + " ", "' OR 1=1 --", strings.Repeat("9", 4096),
		"20261209T101500-ABCDEF", "../../etc/passwd"} {
		if _, _, err := s.Get(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q): %v", bad, err)
		}
		if _, err := s.Find(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Find(%q): %v", bad, err)
		}
		if err := s.Delete(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q): %v", bad, err)
		}
		if _, err := s.ToggleBookmark(ctx, bad, 1, 0, at); !errors.Is(err, ErrNotFound) {
			t.Errorf("ToggleBookmark(%q): %v", bad, err)
		}
		if bad != "" {
			if _, _, err := s.Save(ctx, bad, "/notes", "notes", prose("q", "a"), at); !errors.Is(err, ErrGone) {
				t.Errorf("Save(%q): %v", bad, err)
			}
		}
	}
	if n := rowCount(t, s, "sessions"); n != 1 {
		t.Fatalf("%d sessions", n)
	}
}

func TestSaveRefusesAGoneSessionAndAnotherFolder(t *testing.T) {
	s, _ := open1(t)
	id, _ := save(t, s, "", "/notes", prose("q", "a"), at)
	if _, _, err := s.Save(ctx, id, "/work", "work", prose("q2", "a2"), at); !errors.Is(err, ErrOtherFolder) {
		t.Fatalf("another folder: %v", err)
	}
	if _, _, err := s.Save(ctx, "", " ", "x", prose("q", "a"), at); err == nil {
		t.Fatal("saved with no folder")
	}
	if err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Save(ctx, id, "/notes", "notes", prose("q2", "a2"), at); !errors.Is(err, ErrGone) {
		t.Fatalf("a deleted session: %v", err)
	}
	if n := rowCount(t, s, "exchanges") + rowCount(t, s, "sessions"); n != 0 {
		t.Fatalf("%d rows were written", n)
	}
}

func TestARenameKeepsTheSessionAndUpdatesTheLabel(t *testing.T) {
	s, _ := open1(t)
	id, _ := save(t, s, "", "/notes", prose("q", "a"), at)
	if _, _, err := s.Save(ctx, id, "/notes", "renamed", prose("q2", "a2"), at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx, "/notes")
	if len(list) != 1 || list[0].Workspace != "renamed" || list[0].Exchanges != 2 {
		t.Fatalf("list %+v", list)
	}
}

func TestDeleteCascades(t *testing.T) {
	s, _ := open1(t)
	cite := Citation{Number: 1, Path: "a.md", Kind: "markdown", FirstLine: 1, LastLine: 2}
	id, _ := save(t, s, "", "/notes", prose("q", "a [1]", cite), at)
	save(t, s, id, "/notes", prose("q2", "a2 [1]", cite), at)
	keep, _ := save(t, s, "", "/notes", prose("kept", "a [1]", cite), at)
	for _, b := range [][2]int{{1, 0}, {1, 1}, {2, 1}} {
		if on, err := s.ToggleBookmark(ctx, id, b[0], b[1], at); err != nil || !on {
			t.Fatal(on, err)
		}
	}
	if on, err := s.ToggleBookmark(ctx, keep, 1, 0, at); err != nil || !on {
		t.Fatal(on, err)
	}
	if err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	got := []int{rowCount(t, s, "sessions"), rowCount(t, s, "exchanges"), rowCount(t, s, "citations"), rowCount(t, s, "bookmarks")}
	if !reflect.DeepEqual(got, []int{1, 1, 1, 1}) {
		t.Fatalf("rows left %v", got)
	}
	if err := s.Delete(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second delete: %v", err)
	}
	if _, _, err := s.Get(ctx, keep); err != nil {
		t.Fatal(err)
	}
}

func TestTheSessionBound(t *testing.T) {
	s, _ := open1(t)
	var ids []string
	for i := 0; i < MaxSessions; i++ {
		id, _ := save(t, s, "", "/notes", prose(fmt.Sprintf("question %d", i), "a", Citation{Number: 1, Path: "a.md"}), at.Add(time.Duration(i)*time.Minute))
		ids = append(ids, id)
	}
	if _, err := s.ToggleBookmark(ctx, ids[0], 1, 1, at); err != nil {
		t.Fatal(err)
	}
	other, _ := save(t, s, "", "/work", prose("another folder", "a"), at.Add(-time.Hour))
	// Adding to an old session makes it the newest, so it is not the one
	// dropped.
	save(t, s, ids[1], "/notes", prose("again", "a"), at.Add(200*time.Minute))

	newest, _ := save(t, s, "", "/notes", prose("one more", "a"), at.Add(300*time.Minute))
	list, err := s.List(ctx, "/notes")
	if err != nil || len(list) != MaxSessions {
		t.Fatalf("%d sessions, %v", len(list), err)
	}
	if list[0].ID != newest || list[1].ID != ids[1] {
		t.Fatalf("the newest are %s and %s", list[0].ID, list[1].ID)
	}
	if _, err := s.Find(ctx, ids[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the oldest session is still there: %v", err)
	}
	if _, err := s.Find(ctx, ids[2]); err != nil {
		t.Fatalf("the second oldest was dropped: %v", err)
	}
	if _, err := s.Find(ctx, other); err != nil {
		t.Fatalf("a session of another folder was dropped: %v", err)
	}
	// Its exchanges, citations, and bookmarks went with it.
	var orphans int
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM exchanges WHERE session = ?) + (SELECT count(*) FROM citations WHERE session = ?) +
		(SELECT count(*) FROM bookmarks WHERE session = ?)`, ids[0], ids[0], ids[0]).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("%d rows of the dropped session are left, %v", orphans, err)
	}
	// A clock that went back does not make the session just saved the one
	// that is dropped.
	back, _ := save(t, s, "", "/notes", prose("from the past", "a"), at.Add(-24*time.Hour))
	if _, err := s.Find(ctx, back); err != nil {
		t.Fatalf("the session just saved was dropped: %v", err)
	}
	if list, _ := s.List(ctx, "/notes"); len(list) != MaxSessions {
		t.Fatalf("%d sessions", len(list))
	}
}

func TestTheExchangeBound(t *testing.T) {
	s, _ := open1(t)
	id := ""
	for i := 1; i <= MaxExchanges; i++ {
		id, _ = save(t, s, id, "/notes", prose(fmt.Sprintf("question %d", i), "a", Citation{Number: 1, Path: "a.md"}), at.Add(time.Duration(i)*time.Second))
	}
	if _, err := s.ToggleBookmark(ctx, id, 1, 0, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ToggleBookmark(ctx, id, 2, 1, at); err != nil {
		t.Fatal(err)
	}
	_, seq := save(t, s, id, "/notes", prose("one more", "a"), at.Add(time.Hour))
	if seq != MaxExchanges+1 {
		t.Fatalf("seq %d", seq)
	}
	sess, exs, err := s.Get(ctx, id)
	if err != nil || len(exs) != MaxExchanges || sess.Exchanges != MaxExchanges {
		t.Fatalf("%d exchanges, %v", len(exs), err)
	}
	if exs[0].Seq != 2 || exs[0].Question != "question 2" || exs[len(exs)-1].Question != "one more" || sess.First != "question 2" {
		t.Fatalf("first %d %q, last %q, title %q", exs[0].Seq, exs[0].Question, exs[len(exs)-1].Question, sess.First)
	}
	// The dropped exchange took its citation and its bookmark; the bookmark
	// of the next one still points at it.
	marks, err := s.Bookmarks(ctx, "/notes")
	if err != nil || len(marks) != 1 || marks[0].Seq != 2 || marks[0].Citation != 1 || marks[0].Question != "question 2" {
		t.Fatalf("bookmarks %+v, %v", marks, err)
	}
	if n := rowCount(t, s, "citations"); n != MaxExchanges-1 {
		t.Fatalf("%d citations", n)
	}
}

// --- what is stored is bounded, whatever built it ---

func TestFieldsAreCutToTheirBounds(t *testing.T) {
	s, _ := open1(t)
	var cites []Citation
	for i := 1; i <= MaxCitations+20; i++ {
		cites = append(cites, Citation{Number: i, Path: strings.Repeat("p", maxPathBytes+100), Heading: strings.Repeat("é", maxHeadingBytes)})
	}
	cites = append(cites, Citation{Number: 1, Path: "again"}, Citation{Number: 0, Path: "zero"}, Citation{Number: -4}, Citation{Number: MaxCitationNumber + 1})
	ex := Exchange{Question: strings.Repeat("q", maxQuestionBytes+1), Answer: strings.Repeat("語", maxAnswerBytes), Body: Prose,
		Note: "bad \xff\xfe utf8 and a \x00 nul" + strings.Repeat("n", maxNoteBytes), Model: strings.Repeat("m", 4096), Origin: "o",
		Cost: Cost{Prompt: -5, Context: 1 << 62, Answer: 3}, Citations: cites}
	id, _ := save(t, s, "", "/notes", ex, at)
	_, exs, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	got := exs[0]
	switch {
	case len(got.Question) != maxQuestionBytes, len(got.Answer) > maxAnswerBytes, len(got.Answer) < maxAnswerBytes-3,
		len(got.Note) != maxNoteBytes, len(got.Model) != maxNameBytes:
		t.Fatalf("lengths %d %d %d %d", len(got.Question), len(got.Answer), len(got.Note), len(got.Model))
	case !strings.HasPrefix(got.Note, "bad � utf8 and a  nul"):
		t.Fatalf("note %q", got.Note[:40])
	case !strings.HasSuffix(got.Answer, "語"):
		t.Fatal("the answer was cut inside a character")
	case got.Cost.Prompt != 0 || got.Cost.Context != 1<<40:
		t.Fatalf("cost %+v", got.Cost)
	case len(got.Citations) != MaxCitations || got.Citations[0].Path != strings.Repeat("p", maxPathBytes) || len(got.Citations[0].Heading) > maxHeadingBytes:
		t.Fatalf("%d citations", len(got.Citations))
	}
	// A body this build does not know, and an answer under a body that has
	// none, are not kept as they are.
	odd, _ := save(t, s, "", "/notes", Exchange{Question: "q", Answer: "should go", Body: "nonsense"}, at)
	if _, exs, _ := s.Get(ctx, odd); exs[0].Body != Nothing || exs[0].Answer != "" {
		t.Fatalf("exchange %+v", exs[0])
	}
}

// A store that something else wrote into is read with the same bounds: a
// citation number the size of memory, or a body this build does not know,
// does not reach the caller.
func TestAnEditedStoreIsReadWithinBounds(t *testing.T) {
	s, _ := open1(t)
	id, _ := save(t, s, "", "/notes", prose("q", "a"), at)
	if _, err := s.db.Exec(`INSERT INTO citations VALUES(?, 1, 2000000000, 'huge.md', 'markdown', 1, 2, 0, ''), (?, 1, -3, 'neg.md', '', 0, 0, 0, ''),
		(?, 1, 7, 'ok.md', 'markdown', -9, 4, 0, '')`, id, id, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE exchanges SET body = 'weird', prompt_tokens = -1 WHERE session = ?`, id); err != nil {
		t.Fatal(err)
	}
	_, exs, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e := exs[0]
	if e.Body != Nothing || e.Answer != "" || e.Cost.Prompt != 0 || len(e.Citations) != 1 || e.Citations[0].Number != 7 || e.Citations[0].FirstLine != 0 {
		t.Fatalf("exchange %+v", e)
	}
}

// --- a deleted answer is gone from the file ---

func TestADeletedAnswerIsNotLeftInTheFile(t *testing.T) {
	s, dir := open1(t)
	const secretAnswer, secretQuestion, secretPath = "ZEBRA-ANSWER-MARKER", "ZEBRA-QUESTION-MARKER", "zebra-path-marker.md"
	// Larger than a page, so it has overflow pages of its own.
	answer := strings.Repeat(secretAnswer+" ", 2000)
	keep, _ := save(t, s, "", "/notes", prose("kept question", "kept answer"), at)
	id, _ := save(t, s, "", "/notes", prose(secretQuestion, answer, Citation{Number: 1, Path: secretPath, Heading: "ZEBRA-HEADING"}), at)
	save(t, s, id, "/notes", prose(secretQuestion+" again", answer), at)
	if _, err := s.ToggleBookmark(ctx, id, 1, 1, at); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw(t, dir), []byte(secretAnswer)) {
		t.Fatal("the answer is not in the store before the delete; the test proves nothing")
	}
	if err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		data := raw(t, dir)
		for _, marker := range []string{secretAnswer, secretQuestion, secretPath, "ZEBRA-HEADING"} {
			if bytes.Contains(data, []byte(marker)) {
				t.Errorf("%s: the store still holds %s", when, marker)
			}
		}
	}
	// With the store still open, and after it is closed.
	check("open")
	if _, _, err := s.Get(ctx, keep); err != nil {
		t.Fatal(err)
	}
	s.Close()
	check("closed")
}

func TestADroppedExchangeIsNotLeftInTheFile(t *testing.T) {
	s, dir := open1(t)
	const marker = "OKAPI-DROPPED-MARKER"
	id, _ := save(t, s, "", "/notes", prose(marker, strings.Repeat(marker+" ", 1500)), at)
	for i := 0; i < MaxExchanges; i++ {
		save(t, s, id, "/notes", prose("filler", "filler"), at)
	}
	if bytes.Contains(raw(t, dir), []byte(marker)) {
		t.Fatal("the dropped exchange is still in the store")
	}
}

// --- bookmarks ---

func TestBookmarks(t *testing.T) {
	s, _ := open1(t)
	cites := []Citation{{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 5, LastLine: 10, Heading: "Pricing"}, {Number: 2, Path: "paper.pdf", Kind: "pdf", Page: 3}}
	id, _ := save(t, s, "", "/notes", prose("what was decided", "First line.\nSecond line [1][2].", cites...), at)
	other, _ := save(t, s, "", "/work", prose("work", "w"), at)

	on, err := s.ToggleBookmark(ctx, id, 1, 2, at.Add(time.Second))
	if err != nil || !on {
		t.Fatal(on, err)
	}
	if on, err = s.ToggleBookmark(ctx, id, 1, 0, at.Add(2*time.Second)); err != nil || !on {
		t.Fatal(on, err)
	}
	if _, err := s.ToggleBookmark(ctx, other, 1, 0, at); err != nil {
		t.Fatal(err)
	}
	marks, err := s.Bookmarks(ctx, "/notes")
	if err != nil || len(marks) != 2 {
		t.Fatalf("%+v, %v", marks, err)
	}
	// Newest first: the answer, then the source.
	if m := marks[0]; m.Citation != 0 || m.Session != id || m.Seq != 1 || m.Question != "what was decided" || !strings.HasPrefix(m.Answer, "First line.") || m.Body != Prose {
		t.Fatalf("answer bookmark %+v", m)
	}
	if m := marks[1]; m.Citation != 2 || m.Source.Path != "paper.pdf" || m.Source.Locator() != "page 3" || m.Source.Number != 2 || m.Question != "what was decided" {
		t.Fatalf("source bookmark %+v", m)
	}
	// The bookmark is a pointer: its row holds no text.
	var cols int
	if err := s.db.QueryRow(`SELECT count(*) FROM pragma_table_info('bookmarks') WHERE type = 'TEXT' AND name <> 'session'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("%d text columns, %v", cols, err)
	}

	// A second press removes it, and the exchange is unchanged.
	if on, err = s.ToggleBookmark(ctx, id, 1, 2, at); err != nil || on {
		t.Fatal(on, err)
	}
	if err := s.RemoveBookmark(ctx, id, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveBookmark(ctx, id, 1, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second removal: %v", err)
	}
	if marks, _ := s.Bookmarks(ctx, "/notes"); len(marks) != 0 {
		t.Fatalf("%+v", marks)
	}
	if _, exs, err := s.Get(ctx, id); err != nil || len(exs) != 1 || len(exs[0].Citations) != 2 {
		t.Fatalf("the exchange changed: %+v, %v", exs, err)
	}
	// What is not there cannot be bookmarked.
	for _, c := range [][2]int{{9, 0}, {1, 9}, {0, 0}, {1, -1}} {
		if _, err := s.ToggleBookmark(ctx, id, c[0], c[1], at); !errors.Is(err, ErrNotFound) {
			t.Errorf("bookmark %v: %v", c, err)
		}
	}
}

// --- two runs at once ---

func TestConcurrentSavesFromTwoHandles(t *testing.T) {
	s, dir := open1(t)
	id, _ := save(t, s, "", "/notes", prose("first", "a"), at)
	second, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	const each = 25
	var wg sync.WaitGroup
	errs := make(chan error, 4*each)
	seqs := make(chan int, 4*each)
	for w, st := range []*Store{s, second, s, second} {
		wg.Add(1)
		go func(w int, st *Store) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				_, seq, err := st.Save(ctx, id, "/notes", "notes", prose(fmt.Sprintf("w%d q%d", w, i), "a", Citation{Number: 1, Path: "a.md"}), at)
				if err != nil {
					errs <- err
					return
				}
				seqs <- seq
			}
		}(w, st)
	}
	wg.Wait()
	close(errs)
	close(seqs)
	for err := range errs {
		t.Fatal(err)
	}
	var got []int
	for seq := range seqs {
		got = append(got, seq)
	}
	sort.Ints(got)
	for i, seq := range got {
		if seq != i+2 {
			t.Fatalf("the numbers are not 2..%d without a gap or a repeat: %v", 4*each+1, got)
		}
	}
	if _, exs, err := s.Get(ctx, id); err != nil || len(exs) != 4*each+1 {
		t.Fatalf("%d exchanges, %v", len(exs), err)
	}
}

func TestNewIDsAreSortableAndDistinct(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := NewID(at)
		if err != nil || !ValidID(id) {
			t.Fatal(id, err)
		}
		seen[id] = true
	}
	if len(seen) < 190 {
		t.Fatalf("only %d distinct ids of 200", len(seen))
	}
	early, _ := NewID(at)
	late, _ := NewID(at.Add(time.Second))
	if !(early < late) {
		t.Fatalf("%s is not before %s", early, late)
	}
	// The id is in UTC whatever the zone of the time.
	zoned, _ := NewID(at.In(time.FixedZone("x", 7*3600)))
	if !strings.HasPrefix(zoned, "20261209T101500-") {
		t.Fatalf("id %s", zoned)
	}
}

// A store written by an early build of version 1 is upgraded when it is
// opened, with or without the exchanges.estimated column that build wrote.
func TestAVersion1StoreIsUpgraded(t *testing.T) {
	for _, estimated := range []bool{false, true} {
		name := "without the old column"
		if estimated {
			name = "with the old column"
		}
		t.Run(name, func(t *testing.T) {
			s, dir := open1(t)
			id, _ := save(t, s, "", "/notes", prose("first", "a"), at)
			if estimated {
				if _, err := s.db.Exec(`ALTER TABLE exchanges ADD COLUMN estimated INTEGER NOT NULL DEFAULT 0`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.db.Exec(`PRAGMA user_version = 1`); err != nil {
				t.Fatal(err)
			}
			s.Close()

			st, err := OpenExisting(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			var version int
			if err := st.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != Version {
				t.Fatalf("version %d, %v", version, err)
			}
			var n int
			if err := st.db.QueryRow(`SELECT count(*) FROM pragma_table_info('exchanges') WHERE name = 'estimated'`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("%d estimated columns, %v", n, err)
			}
			save(t, st, id, "/notes", prose("second", "b"), at.Add(time.Minute))
			list, err := st.List(ctx, "/notes")
			if err != nil || len(list) != 1 || list[0].Exchanges != 2 {
				t.Fatalf("%+v, %v", list, err)
			}
		})
	}
}
