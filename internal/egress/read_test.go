package egress

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func record(t *testing.T, l *Log, from, to int) {
	t.Helper()
	for i := from; i <= to; i++ {
		l.View("https://e").Record(KindRerank, "m", i, i*10, "q")
	}
}

func passages(es []Entry) []int {
	var out []int
	for _, e := range es {
		out = append(out, e.Passages)
	}
	return out
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Task 1.3: six entries across the two files: the last five, oldest first.
func TestLastAcrossBothFiles(t *testing.T) {
	dir := t.TempDir()
	l := testLog(t, dir, "w")
	record(t, l, 1, 4)
	if err := os.Rename(Path(dir), filepath.Join(dir, PreviousName)); err != nil {
		t.Fatal(err)
	}
	record(t, l, 5, 6)
	tl, err := Last(dir)
	if err != nil || !tl.Exists || tl.Damaged != 0 {
		t.Fatalf("%+v %v", tl, err)
	}
	if got := passages(tl.Entries); !equal(got, []int{2, 3, 4, 5, 6}) {
		t.Fatalf("got %v", got)
	}
	e := tl.Entries[4]
	if e.Workspace != "w" || e.Kind != KindRerank || e.Tokens != 60 || e.Endpoint != "https://e" || e.Model != "m" ||
		!e.Time.Equal(fixed.UTC().Truncate(time.Second)) || e.Question != HashQuestion("q") {
		t.Fatalf("%+v", e)
	}
	// Five in the current file: the previous one is not needed.
	record(t, l, 7, 9)
	tl, _ = Last(dir)
	if got := passages(tl.Entries); !equal(got, []int{5, 6, 7, 8, 9}) {
		t.Fatalf("got %v", got)
	}
}

// Task 1.3: an absent log and an empty one; the reader creates nothing.
func TestLastAbsentAndEmpty(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	tl, err := Last(dir)
	if err != nil || tl.Exists || len(tl.Entries) != 0 {
		t.Fatalf("%+v %v", tl, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("the reader created the state directory")
	}
	if tl, err := Last(""); err != nil || tl.Exists {
		t.Fatal("no directory, no log")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(dir), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	tl, err = Last(dir)
	if err != nil || !tl.Exists || len(tl.Entries) != 0 || tl.Damaged != 0 {
		t.Fatalf("%+v %v", tl, err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(Path(dir)); info.Mode().Perm() != 0o644 {
			t.Fatal("the reader changed the mode")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, LockName)); !os.IsNotExist(err) {
		t.Fatal("the reader took the lock")
	}
}

// Task 1.3: a damaged line is skipped and counted, and so is a line cut short.
func TestLastDamagedLines(t *testing.T) {
	dir := t.TempDir()
	l := testLog(t, dir, "")
	record(t, l, 1, 2)
	f, err := os.OpenFile(Path(dir), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("not json\n{\"kind\":\"unknown\",\"time\":\"2026-01-01T00:00:00Z\"}\n")
	f.Close()
	record(t, l, 3, 3)
	f, _ = os.OpenFile(Path(dir), os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"time":"2026-12-11T09:30:15Z","kind":"chat","passages":9`)
	f.Close()

	tl, err := Last(dir)
	if err != nil || tl.Damaged != 3 {
		t.Fatalf("%+v %v", tl, err)
	}
	if got := passages(tl.Entries); !equal(got, []int{1, 2, 3}) {
		t.Fatalf("got %v", got)
	}
}

// Task 1.3: a log that exists and cannot be opened is an error.
func TestLastUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads anything")
	}
	dir := t.TempDir()
	record(t, testLog(t, dir, ""), 1, 1)
	if err := os.Chmod(Path(dir), 0o000); err != nil {
		t.Fatal(err)
	}
	tl, err := Last(dir)
	if err == nil || !tl.Exists || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("%+v %v", tl, err)
	}
}

// A file far past the cap is read from its end only.
// A line longer than the window is counted as damaged, not dropped as if the
// file were empty.
func TestLastOversizedLine(t *testing.T) {
	dir := t.TempDir()
	valid := `{"time":"2026-12-11T09:30:15Z","workspace":"w","endpoint":"https://e","model":"m","kind":"chat","passages":7,"tokens":8}` + "\n"
	giant := strings.Repeat("x", int(tailBytes)+100)

	// The window holds only the oversized line.
	if err := os.WriteFile(Path(dir), []byte(valid+giant), 0o600); err != nil {
		t.Fatal(err)
	}
	tl, err := Last(dir)
	if err != nil || !tl.Exists || tl.Bytes == 0 {
		t.Fatalf("%+v %v", tl, err)
	}
	if tl.Damaged != 1 || len(tl.Entries) != 0 {
		t.Fatalf("the oversized line was not counted: %+v", tl)
	}

	// The oversized line ends, and a readable entry follows it.
	if err := os.WriteFile(Path(dir), []byte(giant+"\n"+valid), 0o600); err != nil {
		t.Fatal(err)
	}
	tl, err = Last(dir)
	if err != nil || tl.Damaged != 1 || !equal(passages(tl.Entries), []int{7}) {
		t.Fatalf("%+v %v", tl, err)
	}
}

func TestLastLargeFile(t *testing.T) {
	dir := t.TempDir()
	junk := strings.Repeat(strings.Repeat("x", 1000)+"\n", 3000)
	if err := os.WriteFile(Path(dir), []byte(junk), 0o600); err != nil {
		t.Fatal(err)
	}
	l := testLog(t, dir, "")
	l.maxBytes = 1 << 30
	record(t, l, 1, 6)
	tl, err := Last(dir)
	if err != nil || tl.Damaged != 0 || !equal(passages(tl.Entries), []int{2, 3, 4, 5, 6}) {
		t.Fatalf("%+v %v", tl, err)
	}
}
