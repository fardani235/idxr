package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// The sessions command and ask --session, run in the test process over a
// store the test fills.

var sessionStart = time.Date(2026, 12, 9, 10, 15, 0, 0, time.UTC)

func (d *desk) stateDir() string { return filepath.Join(d.base, "state", "idxr") }

// store opens the desk's session store, creating it.
func (d *desk) store() *conversation.Store {
	d.t.Helper()
	s, err := conversation.Open(d.stateDir())
	if err != nil {
		d.t.Fatal(err)
	}
	d.t.Cleanup(func() { s.Close() })
	return s
}

// seed saves exchanges as one new session of folder and returns its id.
func (d *desk) seed(s *conversation.Store, folder, workspace string, when time.Time, exchanges ...conversation.Exchange) string {
	d.t.Helper()
	id := ""
	for i, ex := range exchanges {
		var err error
		if id, _, err = s.Save(context.Background(), id, folder, workspace, ex, when.Add(time.Duration(i)*time.Minute)); err != nil {
			d.t.Fatal(err)
		}
	}
	return id
}

func pricingExchange() conversation.Exchange {
	return conversation.Exchange{Question: "what did we decide about the pricing floor", Answer: "Tiers with a floor [1].", Body: conversation.Prose,
		Model: "qwen-test", Origin: "local", Cost: conversation.Cost{Prompt: 300, Context: 8192, Answer: 2048, Used: 1},
		Citations: []conversation.Citation{{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Pricing"}}}
}

func storeBytes(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(conversation.Path(dir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

func local(when time.Time) string { return when.Local().Format("2006-01-02 15:04") }

// --- 2.1 the command ---

func TestSessionsIsACommand(t *testing.T) {
	if command, rest := dispatch([]string{"sessions", "list", "--json"}); command != "sessions" || !reflect.DeepEqual(rest, []string{"list", "--json"}) {
		t.Fatalf("dispatch: %q %q", command, rest)
	}
	// A folder with that name is written ./sessions.
	for _, args := range [][]string{{"./sessions"}, {"Sessions"}, {"notes", "sessions"}} {
		if command, _ := dispatch(args); command != "" {
			t.Fatalf("%q is the command %q", args, command)
		}
	}
	d := newDesk(t)
	d.configure(nil)
	r := d.run("sessions", "--help")
	wantStatus(t, r, exitOK)
	for _, want := range []string{"idxr sessions list", "sessions.db", "--all", "--out", "no passage text", "IDXR_FOLDER", "Exit status"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("the help lacks %q", want)
		}
	}
	if r.stdout != "" {
		t.Fatalf("help wrote to standard output: %q", r.stdout)
	}
	// The main help and the ask help name them.
	if !strings.Contains(askHelp, "--session ID") {
		t.Fatal("the ask help does not name --session")
	}
}

func TestSessionsListWithNoStore(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	for _, args := range [][]string{{"sessions", "list"}, {"sessions", "list", "--all"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if r.stdout != "" || r.stderr != "" {
			t.Fatalf("%q wrote %q and %q", args, r.stdout, r.stderr)
		}
	}
	r := d.run("sessions", "list", "--json")
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	if !reflect.DeepEqual(keys, []string{"action", "command", "error", "sessions", "version"}) || doc["command"] != "sessions" ||
		doc["action"] != "list" || doc["error"] != "" || len(doc["sessions"].([]any)) != 0 || doc["version"] != float64(documentVersion) {
		t.Fatalf("document %v", doc)
	}
	// Nothing was created: not the store, and not its directory.
	if exists(filepath.Join(d.base, "state")) {
		t.Fatal("a list created the state directory")
	}
	// An id on a machine with no store is unknown.
	r = d.run("sessions", "show", "20261209T101500-a1b2c3")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, `There is no session "20261209T101500-a1b2c3"`) || exists(filepath.Join(d.base, "state")) {
		t.Fatalf("show: %s", r.stderr)
	}
}

func TestSessionsList(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	s := d.store()
	first := d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	second := d.seed(s, d.notes, "default", sessionStart.Add(time.Hour),
		conversation.Exchange{Question: "tomatoes\nand  sun", Body: conversation.Nothing}, pricingExchange())
	inWork := d.seed(s, work, "work", sessionStart.Add(2*time.Hour), conversation.Exchange{Question: "the spring plan", Answer: "Three milestones.", Body: conversation.Prose})
	s.Close()
	before := storeBytes(t, d.stateDir())

	// Newest first: the id, the time it was last added to, the number of
	// exchanges, and the first question on one line.
	r := d.run("sessions", "list")
	wantStatus(t, r, exitOK)
	want := second + "  " + local(sessionStart.Add(time.Hour+time.Minute)) + "    2  tomatoes and sun\n" +
		first + "  " + local(sessionStart) + "    1  what did we decide about the pricing floor\n"
	if r.stdout != want || r.stderr != "" {
		t.Fatalf("list:\n%q\nwant:\n%q\nstderr: %s", r.stdout, want, r.stderr)
	}
	// Another workspace, by flag and by variable.
	for _, run := range []func() result{
		func() result { return d.run("sessions", "list", "--workspace", "work") },
		func() result { return d.run("sessions", "--workspace=WORK", "list") },
		func() result {
			d.environ["IDXR_WORKSPACE"] = "work"
			defer delete(d.environ, "IDXR_WORKSPACE")
			return d.run("sessions", "list")
		},
	} {
		r := run()
		wantStatus(t, r, exitOK)
		if want := inWork + "  " + local(sessionStart.Add(2*time.Hour)) + "    1  the spring plan\n"; r.stdout != want {
			t.Fatalf("list of work:\n%q\nwant:\n%q", r.stdout, want)
		}
	}
	// Reading wrote nothing into the store, and left nothing beside it.
	if storeBytes(t, d.stateDir()) != before {
		t.Fatal("a list changed the store")
	}

	r = d.run("sessions", "list", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	list := doc["sessions"].([]any)
	if len(list) != 2 {
		t.Fatalf("document %v", doc)
	}
	one := list[0].(map[string]any)
	var keys []string
	for k := range one {
		keys = append(keys, k)
	}
	if len(keys) != 8 || one["id"] != second || one["workspace"] != "default" || one["folder"] != d.notes || one["orphaned"] != false ||
		one["title"] != "tomatoes and sun" || one["exchanges"] != float64(2) || one["created"] != "2026-12-09T11:15:00Z" || one["updated"] != "2026-12-09T11:16:00Z" {
		t.Fatalf("session record %v", one)
	}

	// An unknown workspace is not an empty list.
	r = d.run("sessions", "list", "--workspace", "nowhere")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, `no workspace named "nowhere"`) || r.stdout != "" {
		t.Fatalf("unknown workspace: %s", r.stderr)
	}
}

func TestSessionsOfARemovedWorkspace(t *testing.T) {
	d := newDesk(t)
	work := d.twoWorkspaces()
	s := d.store()
	kept := d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	orphan := d.seed(s, work, "work", sessionStart.Add(time.Hour), conversation.Exchange{Question: "the spring plan", Answer: "Three milestones.", Body: conversation.Prose})
	s.Close()
	wantStatus(t, d.run("workspace", "remove", "work"), exitOK)

	// The workspace's list does not show it; --all does, with the name it
	// was stored with.
	r := d.run("sessions", "list")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stdout, orphan) || !strings.Contains(r.stdout, kept) {
		t.Fatalf("list:\n%s", r.stdout)
	}
	r = d.run("sessions", "list", "--all")
	wantStatus(t, r, exitOK)
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], orphan) || !strings.Contains(lines[0], "work (no workspace: "+work+")  the spring plan") ||
		!strings.HasPrefix(lines[1], kept) || !strings.Contains(lines[1], "  default  what did we decide") {
		t.Fatalf("list --all:\n%s", r.stdout)
	}
	r = d.run("sessions", "list", "--all", "--json")
	doc, _ := document(t, r.stdout)
	if rec := doc["sessions"].([]any)[0].(map[string]any); rec["id"] != orphan || rec["orphaned"] != true || rec["workspace"] != "work" || rec["folder"] != work {
		t.Fatalf("orphaned record %v", rec)
	}

	// show and delete find it by id.
	r = d.run("sessions", "show", orphan)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "workspace work (no workspace names this folder now)") || !strings.Contains(r.stdout, "Three milestones.") {
		t.Fatalf("show:\n%s", r.stdout)
	}
	// An export of it works when its folder is gone too.
	if err := os.RemoveAll(work); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(d.base, "orphan.md")
	wantStatus(t, d.run("sessions", "export", orphan, "--out", out), exitOK)
	if !strings.Contains(read(t, out), "# Conversation in work, ") {
		t.Fatalf("export:\n%s", read(t, out))
	}
	wantStatus(t, d.run("sessions", "delete", orphan), exitOK)
	r = d.run("sessions", "list", "--all")
	if strings.Contains(r.stdout, orphan) {
		t.Fatalf("the deleted session is listed:\n%s", r.stdout)
	}
	// With no workspace at all, a list has nothing to be scoped to, and
	// --all still shows the store.
	wantStatus(t, d.run("workspace", "remove", "default"), exitOK)
	r = d.run("sessions", "list")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "--all") {
		t.Fatalf("no workspace: %s", r.stderr)
	}
	r = d.run("sessions", "list", "--all")
	wantStatus(t, r, exitOK)
	if !strings.HasPrefix(r.stdout, kept) || !strings.Contains(r.stdout, "default (no workspace: ") {
		t.Fatalf("list --all with no workspace:\n%s", r.stdout)
	}
}

func TestSessionsShow(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart,
		pricingExchange(),
		conversation.Exchange{Question: "half", Answer: "Half an ans", Body: conversation.Prose, Partial: true, Model: "qwen-test", Origin: "local",
			Note: "Stopped. The text above is partial."},
		conversation.Exchange{Question: "no model", Body: conversation.Passages, Note: "No chat model is configured.",
			Citations: []conversation.Citation{{Number: 1, Path: "garden.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Garden"}, {Number: 2, Path: "scan.pdf", Kind: "pdf", Page: 2}}},
		conversation.Exchange{Question: "kind:x what", Body: conversation.Refused, Note: "The filter kind:x is not known."},
		conversation.Exchange{Question: "small window", Body: conversation.NoRoom},
		conversation.Exchange{Question: "nothing", Body: conversation.Nothing},
	)
	s.Close()
	r := d.run("sessions", "show", id)
	wantStatus(t, r, exitOK)
	want := "session " + id + "\nworkspace default\nfolder " + d.notes + "\ncreated " + local(sessionStart) + ", updated " + local(sessionStart.Add(5*time.Minute)) + ", 6 exchanges\n" +
		"\n1. " + local(sessionStart) + "  qwen-test (local)\n> what did we decide about the pricing floor\n\nTiers with a floor [1].\n\n[1] pricing.md lines 1-3 Pricing\n" +
		"\n2. " + local(sessionStart.Add(time.Minute)) + "  qwen-test (local)  [partial]\n> half\n\nHalf an ans\nnote: Stopped. The text above is partial.\n" +
		"\n3. " + local(sessionStart.Add(2*time.Minute)) + "\n> no model\n\nNo answer was written; the passages found were shown instead.\nnote: No chat model is configured.\n\n[1] garden.md lines 1-3 Garden\n[2] scan.pdf page 2\n" +
		"\n4. " + local(sessionStart.Add(3*time.Minute)) + "\n> kind:x what\n\nThe question was not asked.\nnote: The filter kind:x is not known.\n" +
		"\n5. " + local(sessionStart.Add(4*time.Minute)) + "\n> small window\n\nNo answer was written.\n" +
		"\n6. " + local(sessionStart.Add(5*time.Minute)) + "\n> nothing\n\nNothing relevant to that question was found in this folder.\n"
	if r.stdout != want || r.stderr != "" {
		t.Fatalf("show:\n%s\nwant:\n%s\nstderr: %s", r.stdout, want, r.stderr)
	}

	r = d.run("sessions", "show", "--json", id)
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	if !reflect.DeepEqual(keys, []string{"action", "command", "error", "exchanges", "session", "version"}) || doc["action"] != "show" || doc["error"] != "" {
		t.Fatalf("keys %v", keys)
	}
	if sess := doc["session"].(map[string]any); sess["id"] != id || sess["exchanges"] != float64(6) || sess["orphaned"] != false {
		t.Fatalf("session %v", sess)
	}
	exs := doc["exchanges"].([]any)
	first := exs[0].(map[string]any)
	var got []string
	for k := range first {
		got = append(got, k)
	}
	if len(exs) != 6 || len(got) != 15 || first["number"] != float64(1) || first["body"] != "prose" || first["answer"] != "Tiers with a floor [1]." ||
		first["model"] != "qwen-test" || first["origin"] != "local" || first["partial"] != false || first["prompt_tokens"] != float64(300) ||
		first["context_tokens"] != float64(8192) || first["sources_used"] != float64(1) || first["at"] != "2026-12-09T10:15:00Z" {
		t.Fatalf("first exchange %v", first)
	}
	cite := first["citations"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(cite, map[string]any{"number": float64(1), "path": "pricing.md", "kind": "markdown", "locator": "lines 1-3",
		"first_line": float64(1), "last_line": float64(3), "page": float64(0), "heading": "Pricing"}) {
		t.Fatalf("citation %v", cite)
	}
	// An exchange with no source has an empty list, not null, and a partial
	// one says so.
	if second := exs[1].(map[string]any); second["partial"] != true || len(second["citations"].([]any)) != 0 || second["note"] == "" {
		t.Fatalf("second exchange %v", second)
	}
}

func TestSessionsDelete(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart, pricingExchange(), pricingExchange())
	keep := d.seed(s, d.notes, "default", sessionStart.Add(time.Hour), pricingExchange())
	if _, err := s.ToggleBookmark(context.Background(), id, 1, 1, sessionStart); err != nil {
		t.Fatal(err)
	}
	// An exported file and the notes are not the session's to remove.
	exported := filepath.Join(d.stateDir(), "exports", "session-20261209-101500.md")
	d.write(filepath.Dir(exported), filepath.Base(exported), "an export\n")
	notes := tree(t, d.notes)

	r := d.run("sessions", "delete", id)
	wantStatus(t, r, exitOK)
	if r.stdout != "" || !strings.Contains(r.stderr, "Deleted the session "+id+" with its 2 exchanges") {
		t.Fatalf("delete: %q, %s", r.stdout, r.stderr)
	}
	if _, _, err := s.Get(context.Background(), id); !errors.Is(err, conversation.ErrNotFound) {
		t.Fatalf("the session is still there: %v", err)
	}
	if marks, err := s.Bookmarks(context.Background(), d.notes); err != nil || len(marks) != 0 {
		t.Fatalf("bookmarks %v, %v", marks, err)
	}
	if _, _, err := s.Get(context.Background(), keep); err != nil {
		t.Fatalf("the other session went too: %v", err)
	}
	if read(t, exported) != "an export\n" || tree(t, d.notes) != notes {
		t.Fatal("a delete removed a file")
	}
	// A second delete is an unknown id.
	r = d.run("sessions", "delete", "--json", id)
	wantStatus(t, r, exitFailure)
	doc, keys := document(t, r.stdout)
	if !reflect.DeepEqual(keys, []string{"action", "command", "error", "version"}) || !strings.Contains(doc["error"].(string), id) {
		t.Fatalf("document %v", doc)
	}
	r = d.run("sessions", "delete", "--json", keep)
	wantStatus(t, r, exitOK)
	doc, keys = document(t, r.stdout)
	if !reflect.DeepEqual(keys, []string{"action", "command", "error", "session", "version"}) || doc["session"] != keep || doc["action"] != "delete" || doc["error"] != "" {
		t.Fatalf("document %v", doc)
	}
}

func TestSessionsUnknownID(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	before := storeBytes(t, d.stateDir())
	out := filepath.Join(d.base, "never.md")
	for _, id := range []string{"20200101T000000-ffffff", "nonsense", "' OR 1=1 --", "../../etc/passwd", "20261209T101500-A1B2C3"} {
		for _, args := range [][]string{{"sessions", "show", id}, {"sessions", "delete", id}, {"sessions", "export", "--out", out, id}} {
			if strings.HasPrefix(id, "'") || strings.HasPrefix(id, "..") {
				args = append(args[:len(args)-1], "--", id)
			}
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "There is no session") || !strings.Contains(r.stderr, strings.Trim(id, "'")[:5]) || r.stdout != "" {
				t.Fatalf("%q: %s", args, r.stderr)
			}
		}
	}
	if storeBytes(t, d.stateDir()) != before || exists(out) {
		t.Fatal("an unknown id changed something")
	}
	// An id that would drive a terminal is shown escaped, and cut.
	r := d.run("sessions", "show", "--", "\x1b]0;owned\x07\x1b[2J"+strings.Repeat("x", 500))
	wantStatus(t, r, exitFailure)
	if strings.ContainsAny(r.stderr, "\x1b\x07") || len(r.stderr) > 400 {
		t.Fatalf("the id reached the terminal: %q", r.stderr)
	}
}

func TestSessionsUsage(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	before := storeBytes(t, d.stateDir())
	out := filepath.Join(d.base, "o.md")
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"no subcommand":      {[]string{"sessions"}, "Give a subcommand"},
		"only a flag":        {[]string{"sessions", "--all"}, "Give a subcommand"},
		"unknown subcommand": {[]string{"sessions", "purge"}, `Unknown subcommand "purge"`},
		"unknown flag":       {[]string{"sessions", "list", "--everything"}, "flag provided but not defined"},
		"list with an id":    {[]string{"sessions", "list", id}, "list takes no argument"},
		"show without an id": {[]string{"sessions", "show"}, "Give one session id"},
		"show with two":      {[]string{"sessions", "show", id, id}, "Give one session id"},
		"delete without":     {[]string{"sessions", "delete"}, "Give one session id"},
		"all with show":      {[]string{"sessions", "show", "--all", id}, "--all is only used with list"},
		"all with delete":    {[]string{"sessions", "delete", id, "--all"}, "--all is only used with list"},
		"out with show":      {[]string{"sessions", "show", id, "--out", out}, "only used with export"},
		"force with delete":  {[]string{"sessions", "delete", id, "--force"}, "only used with export"},
		"export without out": {[]string{"sessions", "export", id}, "--out FILE"},
		"export empty out":   {[]string{"sessions", "export", id, "--out", ""}, "is empty"},
		"export to a dash":   {[]string{"sessions", "export", id, "--out", "-"}, "--out - is not supported"},
		"export a directory": {[]string{"sessions", "export", id, "--out", d.base + "/"}, "names a directory"},
		"folder":             {[]string{"sessions", "list", "--folder", d.notes}, "--folder is not used with sessions"},
		"folder with show":   {[]string{"sessions", "show", id, "--folder=" + d.notes}, "--folder is not used with sessions"},
		"folder with delete": {[]string{"sessions", "--folder", d.notes, "delete", id}, "--folder is not used with sessions"},
		"empty workspace":    {[]string{"sessions", "list", "--workspace", ""}, "--workspace is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			r := d.run(c.args...)
			wantStatus(t, r, exitUsage)
			if !strings.Contains(strings.ToLower(r.stderr), strings.ToLower(c.want)) || !strings.Contains(r.stderr, "idxr sessions --help") || r.stdout != "" {
				t.Fatalf("stderr %q", r.stderr)
			}
			// With --json a usage error is still one document.
			r = d.run(append(c.args, "--json")...)
			wantStatus(t, r, exitUsage)
			if doc, _ := document(t, r.stdout); doc["command"] != "sessions" || doc["error"] == "" {
				t.Fatalf("document %v", doc)
			}
		})
	}
	// A folder given through the environment is a folder for one run too.
	d.environ["IDXR_FOLDER"] = d.notes
	for _, args := range [][]string{{"sessions", "list"}, {"sessions", "show", id}, {"sessions", "delete", id}, {"sessions", "export", id, "--out", out}} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		if !strings.Contains(r.stderr, "IDXR_FOLDER is set") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	delete(d.environ, "IDXR_FOLDER")
	// Nothing ran: the session is still there and no file was written.
	if storeBytes(t, d.stateDir()) != before || exists(out) {
		t.Fatal("a usage error changed something")
	}
}

func TestSessionsWithAStoreThatCannotBeRead(t *testing.T) {
	for name, make := range map[string]func(d *desk){
		"not a database": func(d *desk) { d.write(d.stateDir(), conversation.FileName, "these are notes, not a database\n") },
		"a newer store": func(d *desk) {
			s := d.store()
			d.seed(s, d.notes, "default", sessionStart, pricingExchange())
			s.Close()
			data := []byte(storeBytes(d.t, d.stateDir()))
			// user_version is the big-endian word at offset 60 of the header.
			copy(data[60:64], []byte{0, 0, 0, 9})
			if err := os.WriteFile(conversation.Path(d.stateDir()), data, 0o600); err != nil {
				d.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
			defer srv.Close()
			d.configure(localChat(srv))
			make(d)
			before := tree(t, d.stateDir())
			for _, args := range [][]string{{"sessions", "list"}, {"sessions", "list", "--all"}, {"sessions", "show", "20261209T101500-a1b2c3"},
				{"sessions", "delete", "20261209T101500-a1b2c3"}, {"ask", "--session", "20261209T101500-a1b2c3", "pricing floor"}} {
				r := d.run(args...)
				wantStatus(t, r, exitFailure)
				if !strings.Contains(r.stderr, "The session store cannot be used") || !strings.Contains(r.stderr, "was not changed") || r.stdout != "" {
					t.Fatalf("%q: %s", args, r.stderr)
				}
			}
			if after := tree(t, d.stateDir()); after != before {
				t.Fatalf("the store was written:\n%s\nwas:\n%s", after, before)
			}
			if len(chatRequests(srv)) != 0 {
				t.Fatal("the model was asked")
			}
		})
	}
}

// idxr writes nothing inside a folder it indexes: a state directory that
// lies inside a workspace's folder is refused before the store is opened.
func TestSessionsRefuseAStateDirectoryInsideAFolder(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	inside := filepath.Join(d.notes, "state", "idxr")
	s, err := conversation.Open(inside)
	if err != nil {
		t.Fatal(err)
	}
	id := d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	before := tree(t, d.notes)
	for _, args := range [][]string{{"sessions", "list"}, {"sessions", "list", "--all"}, {"sessions", "show", id}, {"sessions", "delete", id}} {
		var stdout, stderr bytes.Buffer
		e := d.env(invocation{}, &stdout, &stderr)
		e.stateDir = inside
		status := runCommand(e, "sessions", args[1:])
		if status != exitFailure || !strings.Contains(stderr.String(), "is inside the folder") || stdout.Len() != 0 {
			t.Fatalf("%q: status %d: %s", args, status, stderr.String())
		}
	}
	if tree(t, d.notes) != before {
		t.Fatal("something was written inside the folder")
	}
}

// A row that idxr did not write, with an id that is not an id, is not
// listed: its id is not text to print.
func TestSessionsListSkipsAForeignRow(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	good := d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	db, err := sql.Open("sqlite", conversation.Path(d.stateDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sessions VALUES(?, ?, 'w', 1, 9223372036854775807)`, "evil\x1b[31m\x1b]0;title\x07id", d.notes); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for _, args := range [][]string{{"sessions", "list"}, {"sessions", "list", "--all"}, {"sessions", "list", "--json"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.ContainsAny(r.stdout, "\x1b\x07") || strings.Contains(r.stdout, "evil") || !strings.Contains(r.stdout, good) {
			t.Fatalf("%q: %q", args, r.stdout)
		}
	}
}

// What the store holds is text from outside: a question, a model's words, a
// file name. None of it reaches the terminal as it is.
func TestSessionsOutputIsSafeForATerminal(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	const esc = "\x1b]0;owned\x07\x1b[2J\x1b[31m"
	id := d.seed(s, d.notes, "default"+esc, sessionStart, conversation.Exchange{
		Question: "a question" + esc + "\r\nwith a second line‮", Answer: "An answer" + esc + ".\r\nNext\x00 line.", Body: conversation.Prose,
		Model: "model" + esc, Origin: "origin" + esc, Note: "note" + esc + "\nmore",
		Citations: []conversation.Citation{{Number: 1, Path: "path" + esc + "\n[2] forged.md.md", FirstLine: 1, LastLine: 2, Heading: "heading" + esc + "\nx"}}})
	s.Close()
	wantStatus(t, d.run("workspace", "remove", "default"), exitOK) // the folder is shown too
	for _, args := range [][]string{{"sessions", "list", "--all"}, {"sessions", "show", id}, {"sessions", "delete", id}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		for _, out := range []string{r.stdout, r.stderr} {
			if strings.ContainsAny(out, "\x1b\x07\r\x00‮") {
				t.Fatalf("%q wrote a control character: %q", args, out)
			}
		}
		if args[1] == "show" {
			// A forged source line cannot start a line of its own.
			for _, line := range strings.Split(r.stdout, "\n") {
				if strings.HasPrefix(line, "[2]") {
					t.Fatalf("a forged source line: %q", line)
				}
			}
		}
	}
	// The JSON form holds the text as stored, with the characters escaped.
	id = d.seed(d.store(), d.notes, "default", sessionStart, conversation.Exchange{Question: "q" + esc, Answer: "a" + esc, Body: conversation.Prose})
	r := d.run("sessions", "show", "--json", id)
	wantStatus(t, r, exitOK)
	if strings.ContainsAny(r.stdout, "\x1b\x07") {
		t.Fatalf("the document holds a raw escape: %q", r.stdout)
	}
	doc, _ := document(t, r.stdout)
	if q := doc["exchanges"].([]any)[0].(map[string]any)["question"]; q != "q"+esc {
		t.Fatalf("the question read back as %q", q)
	}
}

// --- 2.2 export ---

func exportDesk(t *testing.T) (*desk, string) {
	t.Helper()
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart,
		pricingExchange(),
		conversation.Exchange{Question: "half", Answer: "PARTIAL-ANSWER", Body: conversation.Prose, Partial: true},
		conversation.Exchange{Question: "no model", Body: conversation.Passages, Citations: []conversation.Citation{{Number: 1, Path: "garden.md", FirstLine: 1, LastLine: 3}}},
		conversation.Exchange{Question: "and the garden", Answer: "Six hours of sun [2].", Body: conversation.Prose,
			Citations: []conversation.Citation{{Number: 2, Path: "garden.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Garden"}}},
	)
	s.Close()
	t.Chdir(d.base)
	return d, id
}

func exportedFile(when time.Time) string {
	return "# Conversation in default, " + local(when) + "\n\n" +
		"# what did we decide about the pricing floor\n\nTiers with a floor [1].\n\n---\n\n## Sources cited\n\n- [1] `pricing.md`, lines 1-3, Pricing\n\n" +
		"# and the garden\n\nSix hours of sun [2].\n\n---\n\n## Sources cited\n\n- [2] `garden.md`, lines 1-3, Garden\n\n" +
		"---\n\nLeft out of 4: exchanges 2 (partial), 3 (passages, no written answer). Only a whole answer written by a model is exported.\n"
}

func TestSessionsExport(t *testing.T) {
	d, id := exportDesk(t)
	before := storeBytes(t, d.stateDir())
	// A relative path, in a directory that does not exist yet, with the
	// flags after the id.
	r := d.run("sessions", "export", id, "--out", "out/talk.md")
	wantStatus(t, r, exitOK)
	dest := filepath.Join(d.base, "out", "talk.md")
	if got, want := read(t, dest), exportedFile(sessionStart); got != want {
		t.Fatalf("exported file:\n%s\nwant:\n%s", got, want)
	}
	if r.stdout != "" || !strings.Contains(r.stderr, "Wrote "+dest+": 2 of 4 exchanges.") {
		t.Fatalf("stdout %q stderr %q", r.stdout, r.stderr)
	}
	if runtime.GOOS != "windows" {
		if m := permOf(t, dest); m != 0o600 {
			t.Fatalf("the file has mode %o", m)
		}
		if m := permOf(t, filepath.Dir(dest)); m != 0o700 {
			t.Fatalf("the new directory has mode %o", m)
		}
	}
	// The partial answer is not in the file; a source has no quote.
	if got := read(t, dest); strings.Contains(got, "PARTIAL-ANSWER") || strings.Contains(got, "\n  >") || strings.Contains(got, "# half") {
		t.Fatalf("the file holds what it should not:\n%s", got)
	}
	// The store is only read.
	if storeBytes(t, d.stateDir()) != before {
		t.Fatal("an export changed the store")
	}

	r = d.run("sessions", "export", "--json", "--out", filepath.Join(d.base, "second.md"), id)
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	if !reflect.DeepEqual(keys, []string{"action", "command", "error", "file", "session", "version"}) ||
		doc["file"] != filepath.Join(d.base, "second.md") || doc["session"] != id || doc["action"] != "export" || doc["error"] != "" {
		t.Fatalf("document %v", doc)
	}
}

func permOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestSessionsExportRefusesAnExistingFile(t *testing.T) {
	d, id := exportDesk(t)
	dest := filepath.Join(d.base, "talk.md")
	d.write(d.base, "talk.md", "mine\n")
	r := d.run("sessions", "export", id, "--out", dest)
	wantStatus(t, r, exitFailure)
	if read(t, dest) != "mine\n" || !strings.Contains(r.stderr, "exists") || !strings.Contains(r.stderr, "--force") {
		t.Fatalf("the file is %q; %s", read(t, dest), r.stderr)
	}
	r = d.run("sessions", "export", "--json", id, "--out", dest)
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); doc["error"] == "" || doc["file"] != nil || read(t, dest) != "mine\n" {
		t.Fatalf("document %v", doc)
	}
	r = d.run("sessions", "export", id, "--out", dest, "--force")
	wantStatus(t, r, exitOK)
	if read(t, dest) != exportedFile(sessionStart) {
		t.Fatalf("--force wrote:\n%s", read(t, dest))
	}
}

func TestSessionsExportRefusesADestinationInsideAFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	d, id := exportDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "plan.md", "# Plan\n\nThe spring plan names three milestones for the sourdough bakery.\n")
	d.configure(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	})
	// A link outside the folder that leads into it.
	link := filepath.Join(d.base, "door")
	if err := os.Symlink(d.notes, link); err != nil {
		t.Fatal(err)
	}
	notes, workTree := tree(t, d.notes), tree(t, work)
	for name, dest := range map[string]string{
		"in the folder":           filepath.Join(d.notes, "talk.md"),
		"in a new directory":      filepath.Join(d.notes, "exports", "deep", "talk.md"),
		"through a link":          filepath.Join(link, "talk.md"),
		"with dots":               filepath.Join(d.base, "x", "..", "home", "notes", "talk.md"),
		"another workspace":       filepath.Join(work, "talk.md"),
		"over a note, with force": filepath.Join(d.notes, "pricing.md"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, extra := range [][]string{nil, {"--force"}} {
				r := d.run(append([]string{"sessions", "export", id, "--out", dest}, extra...)...)
				wantStatus(t, r, exitFailure)
				if !strings.Contains(r.stderr, "inside the folder") || !strings.Contains(r.stderr, "writes nothing inside") {
					t.Fatalf("stderr %s", r.stderr)
				}
			}
			if tree(t, d.notes) != notes || tree(t, work) != workTree {
				t.Fatal("something was written inside a folder")
			}
		})
	}
	if read(t, filepath.Join(d.notes, "pricing.md")) != pricingNote {
		t.Fatal("a note was replaced")
	}
}

func TestSessionsExportNeverWritesThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	d, id := exportDesk(t)
	target := filepath.Join(d.base, "precious.txt")
	d.write(d.base, "precious.txt", "keep me\n")
	link := filepath.Join(d.base, "talk.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("sessions", "export", id, "--out", link), exitFailure)
	if read(t, target) != "keep me\n" {
		t.Fatal("the link's target was written")
	}
	// With --force the link is replaced, not followed.
	wantStatus(t, d.run("sessions", "export", id, "--out", link, "--force"), exitOK)
	if read(t, target) != "keep me\n" {
		t.Fatal("--force wrote through the link")
	}
	if info, err := os.Lstat(link); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the destination is %v, %v", info, err)
	}
	// A dangling link is not written through either.
	dangling := filepath.Join(d.base, "dangling.md")
	nowhere := filepath.Join(d.base, "created-through-a-link")
	if err := os.Symlink(nowhere, dangling); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("sessions", "export", id, "--out", dangling), exitFailure)
	if exists(nowhere) {
		t.Fatal("a file was created through a dangling link")
	}
}

// --- 3.1 ask --session ---

// talkDesk is a desk with a chat model that answers with one citation, an
// index, and one stored conversation about the pricing floor.
func talkDesk(t *testing.T) (*desk, *llmtest.Server, string) {
	t.Helper()
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	t.Cleanup(srv.Close)
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Because of ", "the minimum [1].\n"} }
	d.configure(localChat(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	return d, srv, id
}

func (d *desk) exchanges(id string) []conversation.Exchange {
	d.t.Helper()
	s := d.store()
	defer s.Close()
	_, exs, err := s.Get(context.Background(), id)
	if err != nil {
		d.t.Fatal(err)
	}
	return exs
}

func TestAskContinuesASession(t *testing.T) {
	d, srv, id := talkDesk(t)
	r := d.run("ask", "--no-index", "--session", id, "and what is the minimum each account pays")
	wantStatus(t, r, exitOK)
	if want := "Because of the minimum [1].\n\n[1] pricing.md lines 1-3 Pricing\n"; r.stdout != want {
		t.Fatalf("standard output %q", r.stdout)
	}
	// The model was given the stored exchange as the conversation so far.
	reqs := chatRequests(srv)
	if len(reqs) != 1 || !strings.Contains(reqs[0].Body, "what did we decide about the pricing floor") || !strings.Contains(reqs[0].Body, "Tiers with a floor [1].") {
		t.Fatalf("requests %+v", reqs)
	}
	// The new exchange is appended to that session, as the terminal stores
	// one: the answer, the model and its origin, the cost, and the place of
	// the cited source.
	exs := d.exchanges(id)
	if len(exs) != 2 {
		t.Fatalf("%d exchanges", len(exs))
	}
	got := exs[1]
	if got.Seq != 2 || got.Question != "and what is the minimum each account pays" || got.Answer != "Because of the minimum [1].\n" || got.Body != conversation.Prose ||
		got.Model != "qwen-test" || got.Origin != "local" || got.Partial || got.Cost.Context == 0 || got.Cost.Used != 1 || got.Note != "" || got.At.IsZero() {
		t.Fatalf("stored exchange %+v", got)
	}
	if want := []conversation.Citation{{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Pricing"}}; !reflect.DeepEqual(got.Citations, want) {
		t.Fatalf("stored citations %+v", got.Citations)
	}
	// The passage itself is not in the store.
	if raw := storeBytes(t, d.stateDir()); strings.Contains(raw, "Every account pays a minimum") {
		t.Fatal("the store holds the passage text")
	}

	// A third question sees both, and the document names the session.
	r = d.run("ask", "--no-index", "--json", "--session", id, "pricing floor again")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["session"] != id || doc["error"] != "" {
		t.Fatalf("document %v", doc)
	}
	reqs = chatRequests(srv)
	if last := reqs[len(reqs)-1].Body; !strings.Contains(last, "and what is the minimum each account pays") || !strings.Contains(last, "Because of the minimum [1].") {
		t.Fatalf("the third prompt lacks the second exchange: %s", last)
	}
	if n := len(d.exchanges(id)); n != 3 {
		t.Fatalf("%d exchanges", n)
	}
}

// A follow-up that names no subject is searched with the last two stored
// questions, so it finds the passages the conversation is about, and the
// follow-up after it still does.
func TestAskFollowUpWithoutASubject(t *testing.T) {
	d, srv, id := talkDesk(t)
	// On its own the question finds nothing.
	r := d.run("ask", "--no-index", "--json", "why exactly")
	wantStatus(t, r, exitNoPassage)
	// In the conversation it finds the pricing note.
	r = d.run("ask", "--no-index", "--json", "--session", id, "why exactly")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	cites := doc["citations"].([]any)
	if len(cites) != 1 || cites[0].(map[string]any)["path"] != "pricing.md" {
		t.Fatalf("citations %v", cites)
	}
	// sourceFiles are the files of the sources in the last prompt.
	sourceFiles := func() string {
		reqs := chatRequests(srv)
		found := map[string]bool{}
		for _, m := range regexp.MustCompile(`source number=\\?"[0-9]+\\?" file=\\?"([^"\\]+)`).FindAllStringSubmatch(reqs[len(reqs)-1].Body, -1) {
			found[m[1]] = true
		}
		var out []string
		for f := range found {
			out = append(out, f)
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	// The last two stored questions are used, whatever they ended as: a
	// second follow-up still finds the note the conversation began with,
	// next to the one the last question was about.
	s := d.store()
	refused := d.seed(s, d.notes, "default", sessionStart.Add(time.Hour), pricingExchange(), conversation.Exchange{Question: "tomatoes and sun", Body: conversation.Refused})
	// And only the last two: after two questions about something else the
	// first one no longer reaches the search.
	moved := d.seed(s, d.notes, "default", sessionStart.Add(2*time.Hour), pricingExchange(),
		conversation.Exchange{Question: "tomatoes and sun", Body: conversation.Refused},
		conversation.Exchange{Question: "why exactly", Body: conversation.Refused})
	s.Close()
	r = d.run("ask", "--no-index", "--json", "--session", refused, "why exactly")
	wantStatus(t, r, exitOK)
	if got := sourceFiles(); got != "garden.md pricing.md" {
		t.Fatalf("the previous questions were not the last two stored: %q", got)
	}
	r = d.run("ask", "--no-index", "--json", "--session", moved, "and how so")
	wantStatus(t, r, exitOK)
	if got := sourceFiles(); got != "garden.md" {
		t.Fatalf("a question older than the last two reached the search: %q", got)
	}
}

func TestAskWithoutSessionWritesNothing(t *testing.T) {
	d, _, _ := talkDesk(t)
	before := tree(t, d.stateDir())
	for _, args := range [][]string{{"ask", "--no-index", "pricing floor"}, {"ask", "--no-index", "--json", "pricing floor"}, {"ask", "--no-index", "tomatoes"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if args[2] == "--json" {
			if doc, _ := document(t, r.stdout); doc["session"] != "" {
				t.Fatalf("session %v", doc["session"])
			}
		}
	}
	if after := tree(t, d.stateDir()); after != before {
		t.Fatalf("the store changed:\n%s\nwas:\n%s", after, before)
	}
	// And on a machine with no store, none is made.
	fresh := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	fresh.configure(localChat(srv))
	wantStatus(t, fresh.run("ask", "pricing floor"), exitOK)
	if exists(filepath.Join(fresh.base, "state")) {
		t.Fatal("ask created the state directory")
	}
}

func TestAskSessionRefusals(t *testing.T) {
	d, srv, id := talkDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "plan.md", "# Plan\n\nThe spring plan names three milestones for the sourdough bakery.\n")
	d.configure(func(c *config.Config) {
		localChat(srv)(c)
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "work", Folder: work})
	})
	before := storeBytes(t, d.stateDir())
	asked := len(chatRequests(srv))

	for name, c := range map[string]struct {
		args   []string
		status int
		want   string
	}{
		"another workspace": {[]string{"ask", "--workspace", "work", "--session", id, "the plan"}, exitFailure,
			`belongs to the workspace "default", whose folder is ` + d.notes},
		"unknown id":       {[]string{"ask", "--session", "20200101T000000-ffffff", "pricing"}, exitFailure, `There is no session "20200101T000000-ffffff"`},
		"malformed id":     {[]string{"ask", "--session", "nope", "pricing"}, exitFailure, `There is no session "nope"`},
		"empty id":         {[]string{"ask", "--session", "", "pricing"}, exitUsage, "--session is empty"},
		"folder":           {[]string{"ask", "--folder", d.notes, "--session", id, "pricing"}, exitUsage, "--session is not used with --folder"},
		"folder and space": {[]string{"ask", "--session", id, "--folder", work, "pricing"}, exitUsage, "--session is not used with --folder"},
	} {
		t.Run(name, func(t *testing.T) {
			r := d.run(c.args...)
			wantStatus(t, r, c.status)
			// Refused before the folder is read: no indexing run started.
			if !strings.Contains(r.stderr, c.want) || r.stdout != "" || strings.Contains(r.stderr, "indexing ") {
				t.Fatalf("stderr %s", r.stderr)
			}
			r = d.run(append([]string{c.args[0], "--json"}, c.args[1:]...)...)
			wantStatus(t, r, c.status)
			if doc, _ := document(t, r.stdout); doc["error"] == "" || doc["answer"] != "" {
				t.Fatalf("document %v", doc)
			}
		})
	}
	d.environ["IDXR_FOLDER"] = d.notes
	r := d.run("ask", "--session", id, "pricing")
	wantStatus(t, r, exitUsage)
	if !strings.Contains(r.stderr, "--session is not used with IDXR_FOLDER") {
		t.Fatalf("stderr %s", r.stderr)
	}
	delete(d.environ, "IDXR_FOLDER")

	// Every refusal came before the index was updated or the model asked,
	// and none wrote to the store.
	if storeBytes(t, d.stateDir()) != before || len(chatRequests(srv)) != asked {
		t.Fatal("a refused run changed the store or asked the model")
	}
	// An escape sequence in the id does not reach the terminal.
	r = d.run("ask", "--session", "\x1b[2J\x1b]0;x\x07", "pricing")
	wantStatus(t, r, exitFailure)
	if strings.ContainsAny(r.stderr, "\x1b\x07") {
		t.Fatalf("stderr %q", r.stderr)
	}
}

// When the answer is written and the exchange cannot be saved, the answer is
// still printed, the cause is named, and the status is 1.
func TestAskSaveFailureKeepsTheAnswer(t *testing.T) {
	d, _, id := talkDesk(t)
	// The session is deleted by another run after this one loaded it.
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) {
		s, err := conversation.Open(d.stateDir())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.Delete(context.Background(), id); err != nil && !errors.Is(err, conversation.ErrNotFound) {
			t.Fatal(err)
		}
	}
	r := d.run("ask", "--session", id, "pricing floor")
	wantStatus(t, r, exitFailure)
	if want := "Because of the minimum [1].\n\n[1] pricing.md lines 1-3 Pricing\n"; r.stdout != want {
		t.Fatalf("the answer was not printed: %q", r.stdout)
	}
	if want := "The exchange could not be saved to the session " + id + ": The session is no longer in the store."; !strings.Contains(r.stderr, want) {
		t.Fatalf("stderr %s", r.stderr)
	}

	// With --json the document holds the answer and the cause.
	s := d.store()
	id = d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	r = d.run("ask", "--json", "--session", id, "pricing floor")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != outcomeAnswered || doc["answer"] != "Because of the minimum [1]." || doc["session"] != id ||
		!strings.Contains(doc["error"].(string), "could not be saved") || !strings.Contains(doc["error"].(string), "no longer in the store") {
		t.Fatalf("document %v", doc)
	}
	// Together with a file that cannot be written, both causes are named.
	d.beforeIndex = nil
	s = d.store()
	id = d.seed(s, d.notes, "default", sessionStart, pricingExchange())
	s.Close()
	out := filepath.Join(d.base, "answer.md")
	r = d.run("ask", "--session", id, "--out", out, "pricing floor")
	wantStatus(t, r, exitOK)
	if !strings.Contains(read(t, out), "Because of the minimum [1].") || len(d.exchanges(id)) != 2 {
		t.Fatal("--out and --session together did not do both")
	}
}

// Every outcome of the answer service is stored, as the terminal stores it.
func TestAskSessionStoresEveryOutcome(t *testing.T) {
	d, srv, id := talkDesk(t)

	// Nothing found.
	r := d.run("ask", "--no-index", "--session", id, "kind:pdf zeppelin maintenance schedule")
	wantStatus(t, r, exitNoPassage)
	// The model writes nothing.
	srv.Set(func(s *llmtest.Server) { s.Answer = func([]llmtest.ChatMessage) []string { return nil } })
	r = d.run("ask", "--no-index", "--json", "--session", id, "tomatoes and sun")
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeModelEmpty || doc["session"] != id {
		t.Fatalf("document %v", doc)
	}
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"Six hours [1].\n"} }
	})
	// A whole answer.
	wantStatus(t, d.run("ask", "--no-index", "--session", id, "tomatoes and sun"), exitOK)

	exs := d.exchanges(id)
	if len(exs) != 4 {
		t.Fatalf("%d exchanges", len(exs))
	}
	if e := exs[1]; e.Body != conversation.Nothing || e.Answer != "" || len(e.Citations) != 0 || e.Question != "kind:pdf zeppelin maintenance schedule" {
		t.Fatalf("nothing found: %+v", e)
	}
	// The passages are the ones of the question and of the two before it.
	if e := exs[2]; e.Body != conversation.Passages || e.Answer != "" || e.Model != "" || len(e.Citations) != 2 ||
		e.Citations[0].Path != "pricing.md" || e.Citations[1].Path != "garden.md" ||
		e.Note != "The chat model returned no text." {
		t.Fatalf("model empty: %+v", e)
	}
	if e := exs[3]; e.Body != conversation.Prose || !e.Whole() {
		t.Fatalf("answered: %+v", e)
	}
	// An invalid filter is a usage error before the store is opened.
	before := storeBytes(t, d.stateDir())
	r = d.run("ask", "--no-index", "--session", id, "kind:spreadsheet what")
	wantStatus(t, r, exitUsage)
	if storeBytes(t, d.stateDir()) != before {
		t.Fatal("a refused filter was stored")
	}
}

// An interrupted answer is stored as partial: the interrupt that stopped the
// answer does not stop the save.
func TestAskSessionStoresAnInterruptedAnswerAsPartial(t *testing.T) {
	d, srv, id := talkDesk(t)
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers with a floor [1]. ", "never sent"} }
	srv.BlockAfter = 1
	ctx, cancel := context.WithCancel(context.Background())
	calls := srv.Count("/api/chat")
	done := make(chan result, 1)
	go func() {
		done <- d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGINT)}, "ask", "--no-index", "--json", "--session", id, "pricing floor")
	}()
	deadline := time.Now().Add(20 * time.Second)
	for srv.Count("/api/chat") == calls {
		if time.Now().After(deadline) {
			t.Fatal("the model was never asked")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // let the first token arrive
	cancel()
	r := <-done
	wantStatus(t, r, 130)
	exs := d.exchanges(id)
	if len(exs) != 2 || !exs[1].Partial || exs[1].Body != conversation.Prose || exs[1].Answer != "Tiers with a floor [1]. " || exs[1].Whole() ||
		len(exs[1].Citations) != 1 {
		t.Fatalf("stored %+v", exs)
	}
}

// The store never holds the API key, whatever the endpoint sends back.
func TestAskSessionStoresNoKey(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-the-right-key"
	srv.EchoAuth = true
	const key = "sk-wrong-SECRET-value"
	d.environ[llm.KeyEnvVar] = key
	cfg := d.configure(remoteChat(srv))
	s, err := idxsession.Open(idxsession.Options{ConfigPath: d.cfgPath, CacheBase: d.cache, Config: &cfg, Confirmed: true})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	store := d.store()
	id := d.seed(store, d.notes, "default", sessionStart, pricingExchange())
	store.Close()

	// The endpoint refuses the key and quotes it in its reply; the failure
	// is stored as the exchange's note.
	r := d.run("ask", "--no-index", "--json", "--session", id, "pricing floor")
	wantStatus(t, r, exitFailure)
	exs := d.exchanges(id)
	if len(exs) != 2 || !strings.Contains(exs[1].Note, "[API key removed]") {
		t.Fatalf("stored %+v", exs)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(conversation.Path(d.stateDir()) + suffix)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("SECRET")) || bytes.Contains(data, []byte(key)) {
			t.Fatalf("the store%s holds the key", suffix)
		}
	}
}
