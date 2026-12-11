package doctor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/egress"
)

func (b *bench) stateDir() string { return filepath.Join(b.base, "state", "idxr") }

// writeEntries records n requests, numbered by their passages, from w.
func writeEntries(t *testing.T, dir, w string, from, to int) {
	t.Helper()
	log := egress.New(dir, w)
	for i := from; i <= to; i++ {
		kind := []string{egress.KindChat, egress.KindRerank, egress.KindEmbed}[i%3]
		q := "secret question " + strings.Repeat("x", i)
		if kind == egress.KindEmbed {
			q = ""
		}
		log.View("https://api.example.com/v1").Record(kind, "gpt-test", i, 100*i, q)
	}
}

// Task 5.1: six entries across the two files: the last five, oldest first,
// with the time, workspace, endpoint, model, kind, and counts, and no hash.
func TestEgressCheckShowsTheLastFive(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	dir := b.stateDir()
	writeEntries(t, dir, "notes", 1, 4)
	if err := os.Rename(egress.Path(dir), filepath.Join(dir, egress.PreviousName)); err != nil {
		t.Fatal(err)
	}
	writeEntries(t, dir, "", 5, 6)
	r := b.run()
	c := want(t, r, CheckEgress, OK, "the last 5 requests, oldest first, in "+egress.Path(dir)+": ", "")
	for _, s := range []string{
		"workspace notes, rerank to https://api.example.com/v1 with gpt-test, 4 candidates, about 400 tokens",
		"no workspace, chat to https://api.example.com/v1 with gpt-test, 6 sources, about 600 tokens",
		"workspace notes, embed to https://api.example.com/v1 with gpt-test, 2 texts, about 200 tokens",
		"workspace notes, chat to https://api.example.com/v1 with gpt-test, 3 sources, about 300 tokens",
		" UTC, ",
	} {
		if !strings.Contains(c.Detail, s) {
			t.Fatalf("detail %q lacks %q", c.Detail, s)
		}
	}
	// Oldest first: 2 comes before 6, and 1 is not shown.
	if i2, i6 := strings.Index(c.Detail, "2 texts"), strings.Index(c.Detail, "6 sources"); i2 < 0 || i6 < i2 {
		t.Fatalf("order: %q", c.Detail)
	}
	if strings.Contains(c.Detail, "1 candidate,") || strings.Contains(c.Detail, "secret") {
		t.Fatalf("detail %q", c.Detail)
	}
	for _, e := range []int{1, 2, 3, 4, 5, 6} {
		h := egress.HashQuestion("secret question " + strings.Repeat("x", e))
		if strings.Contains(c.Detail, h) || strings.Contains(c.Detail, h[:16]) {
			t.Fatal("the report shows a question hash")
		}
	}
	if !r.OK() {
		t.Fatal("the report failed")
	}
	// The text report carries it on one line.
	var out bytes.Buffer
	if err := r.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ok    egress log       the last 5 requests") {
		t.Fatalf("text:\n%s", out.String())
	}
}

// Task 5.1: the absent log and the empty one; neither fails, and the read
// creates nothing.
func TestEgressCheckAbsentAndEmpty(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	dir := b.stateDir()
	r := b.run()
	want(t, r, CheckEgress, OK, "no request has been recorded; there is no log at "+egress.Path(dir), "")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("the doctor created the state directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(egress.Path(dir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want(t, b.run(), CheckEgress, OK, "no request has been recorded; the log at "+egress.Path(dir)+" is empty", "")
	if _, err := os.Stat(filepath.Join(dir, egress.LockName)); !os.IsNotExist(err) {
		t.Fatal("the doctor took the lock")
	}
}

// Task 5.1: a damaged line is counted, the readable entries are shown, and
// the check does not fail.
func TestEgressCheckDamagedLine(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	dir := b.stateDir()
	writeEntries(t, dir, "notes", 1, 1)
	f, err := os.OpenFile(egress.Path(dir), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("{broken\n")
	f.Close()
	writeEntries(t, dir, "notes", 2, 2)
	want(t, b.run(), CheckEgress, OK, "the last 2 requests", "")
	want(t, b.run(), CheckEgress, OK, "; 1 unreadable line skipped", "")

	if err := os.WriteFile(egress.Path(dir), []byte("x\ny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want(t, b.run(), CheckEgress, OK, "no readable entry in "+egress.Path(dir)+"; 2 unreadable lines skipped", "")
}

// Task 5.1: a log that exists and cannot be opened is a warning with the
// reason, and the report still passes.
func TestEgressCheckUnreadable(t *testing.T) {
	skipAsRoot(t)
	b := newBench(t)
	b.configure(nil)
	dir := b.stateDir()
	writeEntries(t, dir, "notes", 1, 1)
	if err := os.Chmod(egress.Path(dir), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(egress.Path(dir), 0o600) })
	r := b.run()
	want(t, r, CheckEgress, Warn, egress.Path(dir)+" cannot be read: ", "regular file")
	if !strings.Contains(get(t, r, CheckEgress).Detail, "permission denied") || !r.OK() {
		t.Fatalf("%+v", get(t, r, CheckEgress))
	}
	// The mode is left as it was.
	if info, _ := os.Stat(egress.Path(dir)); info.Mode().Perm() != 0 {
		t.Fatal("the doctor changed the mode")
	}
}

// The check runs without a configuration: the log is about the machine.
func TestEgressCheckWithoutConfiguration(t *testing.T) {
	b := newBench(t)
	writeEntries(t, b.stateDir(), "", 1, 1)
	want(t, b.run(), CheckEgress, OK, "the last request, in ", "")
}

// The check runs without a state directory to keep a log in.
func TestEgressCheckNoStateDirectory(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	t.Setenv("HOME", "")
	t.Setenv("XDG_STATE_HOME", "relative")
	opts := b.options()
	opts.StateDir = ""
	want(t, Run(context.Background(), opts), CheckEgress, OK,
		"no request is recorded: there is no state directory", "")
}

// A log whose newest line is longer than the reader's window is not empty.
func TestEgressCheckOversizedLine(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	dir := b.stateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(egress.Path(dir), []byte(strings.Repeat("x", 200<<10)), 0o600); err != nil {
		t.Fatal(err)
	}
	want(t, b.run(), CheckEgress, OK,
		"no readable entry in "+egress.Path(dir)+"; 1 unreadable line skipped", "")
}

// Values from the file cannot reach the terminal as control sequences.
func TestEgressCheckCleansTheFile(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	dir := b.stateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"time":"2026-12-11T09:30:15Z","workspace":"\u001b[31mred","endpoint":"https://e\n","model":"m\u0007","kind":"chat","passages":1,"tokens":2}` + "\n"
	if err := os.WriteFile(egress.Path(dir), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	c := get(t, b.run(), CheckEgress)
	if strings.ContainsAny(c.Detail, "\x1b\n\a") {
		t.Fatalf("detail %q", c.Detail)
	}
}

// Large counts are grouped as the other checks group them.
func TestEgressEntryForm(t *testing.T) {
	e := egress.Entry{Kind: egress.KindChat, Endpoint: "https://e", Model: "m", Passages: 1, Tokens: 4210}
	if got := egressEntry(e); !strings.HasSuffix(got, "chat to https://e with m, 1 source, about 4,210 tokens") || !strings.Contains(got, "no workspace") {
		t.Fatal(got)
	}
	e.Tokens = 1
	if got := egressEntry(e); !strings.HasSuffix(got, "about 1 token") {
		t.Fatal(got)
	}
}
