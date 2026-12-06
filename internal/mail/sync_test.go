package mail

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// message is a plain message numbered n, received on day.
func message(n int, subject string) string {
	return fmt.Sprintf("From: a@example.com\nSubject: %s\nMessage-ID: <m%d@example.com>\nDate: Tue, 04 Mar 2025 09:15:00 +0000\n"+
		"Content-Type: text/plain\n\nbody of message %d\n", subject, n, n)
}

type syncDesk struct {
	t      *testing.T
	folder string
	src    *fakeSource
}

func newSyncDesk(t *testing.T, n int) *syncDesk {
	t.Helper()
	d := &syncDesk{t: t, folder: filepath.Join(t.TempDir(), "mail"), src: newFake(t)}
	for i := 1; i <= n; i++ {
		d.src.add(uint32(i), message(i, fmt.Sprintf("Message %d", i)), received.AddDate(0, 0, i))
	}
	return d
}

func (d *syncDesk) opts() Options {
	return Options{Folder: d.folder, Address: "Me@Example.com", Source: d.src,
		Now: func() time.Time { return time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC) }}
}

func (d *syncDesk) sync(mod func(*Options)) (Result, error) {
	d.t.Helper()
	o := d.opts()
	if mod != nil {
		mod(&o)
	}
	return Sync(context.Background(), o)
}

func (d *syncDesk) mustSync(mod func(*Options)) Result {
	d.t.Helper()
	res, err := d.sync(mod)
	if err != nil {
		d.t.Fatalf("sync: %v", err)
	}
	return res
}

// files lists the visible files of the folder, as the indexer sees them.
func (d *syncDesk) files() []string {
	d.t.Helper()
	var out []string
	filepath.WalkDir(d.folder, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if strings.HasPrefix(e.Name(), ".") && p != d.folder {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !e.IsDir() {
			rel, _ := filepath.Rel(d.folder, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func (d *syncDesk) recorded() []uint32 {
	d.t.Helper()
	st, err := OpenStateReadOnly(d.folder)
	if err != nil {
		d.t.Fatal(err)
	}
	defer st.Close()
	uids, err := st.UIDs(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	return uids
}

func (d *syncDesk) record() Record {
	d.t.Helper()
	st, err := OpenStateReadOnly(d.folder)
	if err != nil {
		d.t.Fatal(err)
	}
	defer st.Close()
	r, _, err := st.Record(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	return r
}

func fetched(src *fakeSource) []uint32 {
	var out []uint32
	for _, c := range src.metaCalls {
		out = append(out, c...)
	}
	return out
}

func TestFirstSync(t *testing.T) {
	d := newSyncDesk(t, 3)
	res := d.mustSync(nil)
	if res.Fetched != 3 || res.Failed != 0 || res.Removed != 0 || res.Mailbox != "[Gmail]/All Mail" {
		t.Fatalf("%+v", res)
	}
	// Newest first.
	if got := fmt.Sprint(fetched(d.src)); got != "[3 2 1]" {
		t.Fatalf("fetched %s", got)
	}
	files := d.files()
	if len(files) != 3 {
		t.Fatalf("files %v", files)
	}
	for _, f := range files {
		if !strings.HasPrefix(f, "2025/03/2025-03-04-") || !strings.HasSuffix(f, "/message.md") {
			t.Fatalf("file %s", f)
		}
	}
	data, err := os.ReadFile(filepath.Join(d.folder, files[0]))
	if err != nil || !strings.Contains(string(data), "# Message 1\n") {
		t.Fatalf("%v %s", err, data)
	}
	// The folder and its files are private.
	for _, p := range []string{d.folder, filepath.Join(d.folder, files[0]), filepath.Join(d.folder, StateFile)} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s: %v %v", p, err, info.Mode())
		}
	}
	rec := d.record()
	if rec.Address != "me@example.com" || rec.UIDValidity != 7 || rec.LastSync.IsZero() || rec.LastError != "" {
		t.Fatalf("%+v", rec)
	}
}

func TestOnlyMissingMailIsFetched(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.mustSync(nil)
	d.src.metaCalls, d.src.partCalls = nil, nil
	res := d.mustSync(nil)
	if res.Fetched != 0 || len(d.src.metaCalls) != 0 || len(d.src.partCalls) != 0 {
		t.Fatalf("%+v, meta %v, parts %v", res, d.src.metaCalls, d.src.partCalls)
	}
	d.src.add(9, message(9, "New"), received)
	res = d.mustSync(nil)
	if res.Fetched != 1 || fmt.Sprint(fetched(d.src)) != "[9]" {
		t.Fatalf("%+v %v", res, d.src.metaCalls)
	}
}

func TestADeletedMessageIsRemoved(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.mustSync(nil)
	delete(d.src.messages, 2)
	res := d.mustSync(nil)
	if res.Removed != 1 || len(d.files()) != 2 || fmt.Sprint(d.recorded()) != "[1 3]" {
		t.Fatalf("%+v %v %v", res, d.files(), d.recorded())
	}
	for _, f := range d.files() {
		if strings.Contains(f, "-2-") {
			t.Fatalf("message 2 is still there: %v", d.files())
		}
	}
	// A message deleted with its month empties and removes the month.
	d2 := newSyncDesk(t, 0)
	d2.src.add(1, strings.Replace(message(1, "x"), "04 Mar", "04 Feb", 1), received)
	d2.mustSync(nil)
	delete(d2.src.messages, 1)
	d2.mustSync(nil)
	if _, err := os.Stat(filepath.Join(d2.folder, "2025")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the empty year is still there: %v", err)
	}
}

func TestTheMailboxIsReset(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.mustSync(func(o *Options) { o.Since = "2025-03-01" })
	// A file the user put in the folder is not generated and is kept.
	os.WriteFile(filepath.Join(d.folder, "notes.md"), []byte("mine"), 0o600)
	d.src.uidValidity = 8
	delete(d.src.messages, 3)
	d.src.metaCalls = nil
	res := d.mustSync(nil)
	if res.Fetched != 2 || fmt.Sprint(fetched(d.src)) != "[2 1]" || len(res.Warnings) != 1 {
		t.Fatalf("%+v %v", res, d.src.metaCalls)
	}
	if got := d.files(); len(got) != 3 || got[2] != "notes.md" {
		t.Fatalf("files %v", got)
	}
	if rec := d.record(); rec.UIDValidity != 8 || rec.Since != "" {
		t.Fatalf("%+v", rec)
	}
}

// A UIDVALIDITY reset clears the date bound and fetches the whole mailbox,
// including mail the bound had skipped, because the reset deleted every
// generated file.
func TestAResetFetchesMailOutsideTheDateBound(t *testing.T) {
	d := newSyncDesk(t, 3)
	// The messages were received on 5, 6, and 7 March; the bound keeps 2 and 3.
	d.mustSync(func(o *Options) { o.Since = "2025-03-06" })
	if got := len(d.files()); got != 2 {
		t.Fatalf("first sync wrote %d files, want 2", got)
	}
	d.src.uidValidity = 8
	d.src.metaCalls = nil
	res := d.mustSync(nil)
	if res.Fetched != 3 || len(d.files()) != 3 {
		t.Fatalf("reset fetched %d, files %d, want 3 and 3: %+v", res.Fetched, len(d.files()), res)
	}
	if rec := d.record(); rec.Since != "" {
		t.Fatalf("the date bound was kept: %+v", rec)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "date bound was cleared") {
		t.Fatalf("warnings %v", res.Warnings)
	}
}

func TestAnInterruptedSyncResumes(t *testing.T) {
	d := newSyncDesk(t, 120)
	ctx, cancel := context.WithCancel(context.Background())
	d.src.cancel, d.src.cancelAfter = cancel, 70
	o := d.opts()
	res, err := Sync(ctx, o)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	// The first batch was committed, and so was the part of the second
	// written before the cancel.
	got := d.recorded()
	if len(got) != res.Fetched || res.Fetched < 50 || res.Fetched >= 120 {
		t.Fatalf("fetched %d, recorded %d", res.Fetched, len(got))
	}
	if rec := d.record(); rec.LastError != "the sync was interrupted" || !rec.LastSync.IsZero() {
		t.Fatalf("%+v", rec)
	}
	d.src.cancel, d.src.metaCalls = nil, nil
	res2 := d.mustSync(nil)
	if res2.Fetched != 120-res.Fetched || len(d.recorded()) != 120 || len(d.files()) != 120 {
		t.Fatalf("%+v %d", res2, len(d.recorded()))
	}
	for _, u := range fetched(d.src) {
		for _, w := range got {
			if u == w {
				t.Fatalf("message %d was fetched again", u)
			}
		}
	}
	if rec := d.record(); rec.LastError != "" || rec.LastSync.IsZero() {
		t.Fatalf("%+v", rec)
	}
}

func TestACommitBetweenRenameAndRowIsRecovered(t *testing.T) {
	d := newSyncDesk(t, 1)
	d.mustSync(nil)
	// The files are in place but the row is gone, as after a crash between
	// the rename and the commit; a temporary directory is left as well.
	st, _, err := openState(d.folder)
	if err != nil {
		t.Fatal(err)
	}
	st.Forget(context.Background(), []uint32{1})
	st.Close()
	dir := filepath.Dir(filepath.Join(d.folder, d.files()[0]))
	os.MkdirAll(filepath.Join(filepath.Dir(dir), tempPrefix+"x"), 0o700)
	res := d.mustSync(nil)
	if res.Fetched != 1 || len(d.files()) != 1 {
		t.Fatalf("%+v %v", res, d.files())
	}
	entries, _ := os.ReadDir(filepath.Dir(dir))
	if len(entries) != 1 {
		t.Fatalf("left behind: %v", entries)
	}
}

func TestAFailedMessageIsTriedAgain(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.src.messages[2].broken = true
	res := d.mustSync(nil)
	if res.Fetched != 2 || res.Failed != 1 || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "message 2") {
		t.Fatalf("%+v", res)
	}
	st, _ := OpenStateReadOnly(d.folder)
	n, _ := st.FailedCount(context.Background())
	st.Close()
	if n != 1 {
		t.Fatalf("failed rows %d", n)
	}
	d.src.messages[2].broken = false
	d.src.metaCalls = nil
	res = d.mustSync(nil)
	if res.Fetched != 1 || res.Failed != 0 || fmt.Sprint(fetched(d.src)) != "[2]" {
		t.Fatalf("%+v %v", res, d.src.metaCalls)
	}
	st, _ = OpenStateReadOnly(d.folder)
	n, _ = st.FailedCount(context.Background())
	st.Close()
	if n != 0 {
		t.Fatalf("failed rows %d", n)
	}
}

func TestTheNetworkFails(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.src.partErr, d.src.failAfter = &NetworkError{Err: errors.New("connection reset")}, 1
	res, err := d.sync(nil)
	var ne *NetworkError
	if !errors.As(err, &ne) || res.Fetched != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if rec := d.record(); !strings.Contains(rec.LastError, "connection reset") {
		t.Fatalf("%+v", rec)
	}
	d.src.partErr = nil
	d.src.metaCalls = nil
	res = d.mustSync(nil)
	if res.Fetched != 2 || len(d.files()) != 3 {
		t.Fatalf("%+v", res)
	}
}

func TestTheDateBound(t *testing.T) {
	// Messages 1..6 were received on March 5..10.
	d := newSyncDesk(t, 6)
	res := d.mustSync(func(o *Options) { o.Since = "2025-03-08" })
	if res.Fetched != 3 || res.Bound != "2025-03-08" || fmt.Sprint(d.recorded()) != "[4 5 6]" {
		t.Fatalf("%+v %v", res, d.recorded())
	}
	if len(d.src.sinceCalls) != 1 || d.src.sinceCalls[0].Format("2006-01-02") != "2025-03-08" {
		t.Fatalf("since %v", d.src.sinceCalls)
	}
	// The bound is kept. New mail above the highest written UID is fetched
	// even when the server dates it before the bound.
	d.src.add(7, message(7, "late"), received.AddDate(0, 0, -30))
	res = d.mustSync(nil)
	if res.Fetched != 1 || res.Bound != "2025-03-08" || fmt.Sprint(d.recorded()) != "[4 5 6 7]" {
		t.Fatalf("%+v %v", res, d.recorded())
	}
	// --all lifts the bound and fetches the older mail.
	res = d.mustSync(func(o *Options) { o.All = true })
	if res.Fetched != 3 || res.Bound != "" || len(d.recorded()) != 7 {
		t.Fatalf("%+v %v", res, d.recorded())
	}
	if rec := d.record(); rec.Since != "" {
		t.Fatalf("%+v", rec)
	}
	if _, err := d.sync(func(o *Options) { o.Since, o.All = "2025-01-01", true }); err == nil {
		t.Fatal("--since and --all were accepted together")
	}
	if _, err := d.sync(func(o *Options) { o.Since = "2025-1-1" }); err == nil {
		t.Fatal("a malformed date was accepted")
	}
}

func TestDryRun(t *testing.T) {
	d := newSyncDesk(t, 3)
	res := d.mustSync(func(o *Options) { o.DryRun = true })
	if res.Fetched != 3 || res.Removed != 0 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(d.folder); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a dry run created the folder: %v", err)
	}
	if len(d.src.metaCalls) != 0 || len(d.src.partCalls) != 0 {
		t.Fatal("a dry run fetched a message")
	}
	d.mustSync(nil)
	delete(d.src.messages, 1)
	d.src.add(4, message(4, "new"), received)
	before := snapshot(t, d.folder)
	d.src.metaCalls = nil
	res = d.mustSync(func(o *Options) { o.DryRun = true; o.Since = "2026-01-01" })
	if res.Fetched != 1 || res.Removed != 1 || res.Bound != "2026-01-01" || len(d.src.metaCalls) != 0 {
		t.Fatalf("%+v", res)
	}
	if after := snapshot(t, d.folder); after != before {
		t.Fatalf("a dry run changed the folder:\n%s\n%s", before, after)
	}
	if rec := d.record(); rec.Since != "" {
		t.Fatalf("a dry run recorded the bound: %+v", rec)
	}
}

func snapshot(t *testing.T, dir string) string {
	var b strings.Builder
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, _ := e.Info()
		fmt.Fprintf(&b, "%s %d %s\n", p, info.Size(), info.ModTime())
		return nil
	})
	return b.String()
}

func TestALargeSyncAsksFirst(t *testing.T) {
	d := newSyncDesk(t, 0)
	for i := 1; i <= LargeSync+1; i++ {
		d.src.messages[uint32(i)] = &fakeMessage{raw: "x", received: received}
	}
	// Nobody to ask.
	_, err := d.sync(nil)
	var ce *ConsentError
	if !errors.As(err, &ce) || ce.N != LargeSync+1 || len(d.src.metaCalls) != 0 {
		t.Fatalf("%v %d", err, len(d.src.metaCalls))
	}
	// Declined.
	asked := 0
	res := d.mustSync(func(o *Options) { o.Confirm = func(n int) bool { asked = n; return false } })
	if !res.Declined || res.Pending != LargeSync+1 || asked != LargeSync+1 || res.Fetched != 0 || len(d.src.metaCalls) != 0 {
		t.Fatalf("%+v", res)
	}
	if got := d.files(); len(got) != 0 {
		t.Fatalf("files %v", got)
	}
	// A bound that keeps it under the limit does not ask.
	res = d.mustSync(func(o *Options) { o.Since = "2030-01-01" })
	if res.Fetched != 0 || res.Declined {
		t.Fatalf("%+v", res)
	}
	// --yes does not ask.
	d.src.metaCalls = nil
	_, err = d.sync(func(o *Options) {
		o.All, o.Yes = true, true
		o.Confirm = func(int) bool { t.Fatal("asked"); return false }
	})
	if err != nil || len(d.src.metaCalls) == 0 {
		t.Fatalf("%v %d", err, len(d.src.metaCalls))
	}
}

func TestTheFolderCanBeRebuilt(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.mustSync(nil)
	first := d.files()
	if err := os.RemoveAll(d.folder); err != nil {
		t.Fatal(err)
	}
	res := d.mustSync(nil)
	if res.Fetched != 3 || fmt.Sprint(d.files()) != fmt.Sprint(first) {
		t.Fatalf("%+v %v", res, d.files())
	}
}

func TestTheLockRefusesASecondSync(t *testing.T) {
	d := newSyncDesk(t, 1)
	os.MkdirAll(d.folder, 0o700)
	unlock, err := tryLock(filepath.Join(d.folder, lockFile))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.sync(nil)
	unlock()
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v", err)
	}
	if d.src.opened != 0 {
		t.Fatal("the locked sync connected")
	}
	d.mustSync(nil)
}

func TestADamagedStateIsRebuilt(t *testing.T) {
	d := newSyncDesk(t, 2)
	d.mustSync(nil)
	if err := os.WriteFile(filepath.Join(d.folder, StateFile), []byte("this is not a database, it is long enough to be read as one"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := d.mustSync(nil)
	if res.Fetched != 2 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "damaged") {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(d.folder, damagedFile)); err != nil {
		t.Fatal(err)
	}
	if len(d.files()) != 2 || len(d.recorded()) != 2 {
		t.Fatalf("%v %v", d.files(), d.recorded())
	}
}

func TestTheStateSurvivesAReopen(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.mustSync(nil)
	st, rebuilt, err := openState(d.folder)
	if err != nil || rebuilt {
		t.Fatal(err, rebuilt)
	}
	uids, _ := st.UIDs(context.Background())
	st.Close()
	if fmt.Sprint(uids) != "[1 2 3]" {
		t.Fatalf("%v", uids)
	}
}

func TestANewerStateIsRefused(t *testing.T) {
	d := newSyncDesk(t, 1)
	d.mustSync(nil)
	db, err := sql.Open("sqlite", stateDSN(filepath.Join(d.folder, StateFile), false))
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`UPDATE meta SET version = 99`)
	db.Close()
	_, err = d.sync(nil)
	var ne *NewerStateError
	if !errors.As(err, &ne) {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.folder, damagedFile)); err == nil {
		t.Fatal("a newer state was set aside as damaged")
	}
}

func TestAStoredPathCannotRemoveAnythingElse(t *testing.T) {
	d := newSyncDesk(t, 2)
	d.mustSync(nil)
	victim := filepath.Join(filepath.Dir(d.folder), "victim")
	os.MkdirAll(victim, 0o700)
	os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("x"), 0o600)
	db, err := sql.Open("sqlite", stateDSN(filepath.Join(d.folder, StateFile), false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE messages SET path = '../victim' WHERE uid = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	delete(d.src.messages, 1)
	res := d.mustSync(nil)
	if _, err := os.Stat(filepath.Join(victim, "keep.txt")); err != nil {
		t.Fatalf("a file outside the folder was removed: %v", err)
	}
	if len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "not one the sync writes") {
		t.Fatalf("%+v", res)
	}
}

func TestASymlinkInTheFolderIsNotFollowed(t *testing.T) {
	d := newSyncDesk(t, 1)
	outside := filepath.Join(filepath.Dir(d.folder), "outside")
	os.MkdirAll(outside, 0o700)
	os.MkdirAll(d.folder, 0o700)
	// The year directory is a link out of the folder.
	if err := os.Symlink(outside, filepath.Join(d.folder, "2025")); err != nil {
		t.Skip(err)
	}
	_, err := d.sync(nil)
	if err == nil {
		t.Fatal("the sync wrote through a link")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatalf("written outside the folder: %v", entries)
	}
}

func TestAnAddressChangeResets(t *testing.T) {
	d := newSyncDesk(t, 2)
	d.mustSync(nil)
	d.src.metaCalls = nil
	res := d.mustSync(func(o *Options) { o.Address = "other@example.com" })
	if res.Fetched != 2 || len(d.files()) != 2 {
		t.Fatalf("%+v", res)
	}
	if rec := d.record(); rec.Address != "other@example.com" {
		t.Fatalf("%+v", rec)
	}
}

func TestAuthFailureIsRecorded(t *testing.T) {
	d := newSyncDesk(t, 1)
	d.mustSync(nil)
	d.src.openErr = &AuthError{Text: "Invalid credentials"}
	_, err := d.sync(nil)
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("err %v", err)
	}
	rec := d.record()
	if rec.LastSync.IsZero() || !strings.Contains(rec.LastError, "refused") {
		t.Fatalf("%+v", rec)
	}
}

// A generated file that the user edited is written again on the next sync,
// so the folder stays the copy the documentation promises.
func TestAnEditedMessageIsFetchedAgain(t *testing.T) {
	d := newSyncDesk(t, 1)
	d.mustSync(nil)
	files := d.files()
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	path := filepath.Join(d.folder, files[0])
	if err := os.WriteFile(path, []byte("# edited\n\nthis is not the sync's text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := d.mustSync(nil)
	if res.Fetched != 1 {
		t.Fatalf("fetched %d, want 1: %+v", res.Fetched, res)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "this is not the sync's text") {
		t.Fatal("the edit survived the next sync")
	}
}

// A generated file that the user removed is written again on the next sync.
func TestADeletedMessageFileIsFetchedAgain(t *testing.T) {
	d := newSyncDesk(t, 1)
	d.mustSync(nil)
	files := d.files()
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	if err := os.RemoveAll(filepath.Dir(filepath.Join(d.folder, files[0]))); err != nil {
		t.Fatal(err)
	}
	res := d.mustSync(nil)
	if res.Fetched != 1 {
		t.Fatalf("fetched %d, want 1: %+v", res.Fetched, res)
	}
	if got := d.files(); len(got) != 1 {
		t.Fatalf("files after the repair: %v", got)
	}
}

// A state written before the file times were recorded is upgraded in place,
// not rebuilt.
func TestStateVersion1IsUpgraded(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, StateFile)
	db, err := sql.Open("sqlite", stateDSN(path, false))
	if err != nil {
		t.Fatal(err)
	}
	v1 := strings.Replace(schema,
		",\n\tsize       INTEGER NOT NULL DEFAULT 0,\n\tmtime_ns   INTEGER NOT NULL DEFAULT 0", "", 1)
	if v1 == schema {
		t.Fatal("the version 1 schema was not derived")
	}
	if _, err := db.Exec(v1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO meta (version) VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := openStateFile(path, true)
	if err != nil {
		t.Fatalf("open a version 1 state: %v", err)
	}
	defer s.Close()
	var version int
	if err := s.db.QueryRow(`SELECT version FROM meta`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != stateVersion {
		t.Fatalf("version = %d, want %d", version, stateVersion)
	}
	if _, err := s.Records(context.Background()); err != nil {
		t.Fatalf("read the upgraded messages: %v", err)
	}
}

// One message whose structure the server's answer cannot be parsed for is
// isolated and recorded as failed; the rest of the batch is written and the
// run finishes.
func TestABadStructureDoesNotStopTheSync(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.src.metaErr = map[uint32]error{2: &ResponseError{Text: `in response-data: in body-type-mpart: imapwire: expected '(', got "N"`}}
	res := d.mustSync(nil)
	if res.Fetched != 2 || res.Failed != 1 {
		t.Fatalf("fetched %d, failed %d: %+v", res.Fetched, res.Failed, res)
	}
	if got := len(d.files()); got != 2 {
		t.Fatalf("files = %d, want 2", got)
	}
	if !strings.Contains(strings.Join(res.Problems, " "), "message 2") {
		t.Fatalf("the bad message is not reported: %v", res.Problems)
	}
	st, err := OpenStateReadOnly(d.folder)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n, err := st.FailedCount(context.Background()); err != nil || n != 1 {
		t.Fatalf("failed count = %d, %v", n, err)
	}
	// The next run tries the message again and still finishes.
	res = d.mustSync(nil)
	if res.Fetched != 0 || res.Failed != 1 {
		t.Fatalf("second run: fetched %d, failed %d", res.Fetched, res.Failed)
	}
}

// A network failure is not isolated: it stops the run, and the next run
// resumes.
func TestANetworkErrorStopsTheSync(t *testing.T) {
	d := newSyncDesk(t, 2)
	d.src.metaErr = map[uint32]error{2: &NetworkError{Err: errors.New("connection reset")}}
	_, err := d.sync(nil)
	var ne *NetworkError
	if !errors.As(err, &ne) {
		t.Fatalf("err %T %v", err, err)
	}
}
