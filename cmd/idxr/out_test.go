package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// ask --out: the answer is also written to a file, in the export form.

const floorQuestion = "what did we decide about the pricing floor"

// The export of the answer "Tiers with a floor [1]." to floorQuestion.
const floorExport = "# what did we decide about the pricing floor\n" +
	"\n" +
	"Tiers with a floor [1].\n" +
	"\n---\n\n## Sources cited\n\n" +
	"- [1] `pricing.md`, lines 1-3, Pricing\n" +
	"  > # Pricing\n" +
	"  >\n" +
	"  > We decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n"

// outDesk is a desk with a chat model that answers with one citation, and
// the working directory outside the folder.
func outDesk(t *testing.T) (*desk, *llmtest.Server) {
	t.Helper()
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	t.Cleanup(srv.Close)
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers ", "with ", "a floor ", "[1].\n"} }
	d.configure(localChat(srv))
	t.Chdir(d.base)
	return d, srv
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAskOutWritesTheAnswerBesideStandardOutput(t *testing.T) {
	d, _ := outDesk(t)
	plainRun := d.run("ask", floorQuestion)
	wantStatus(t, plainRun, exitOK)

	// A relative path, in a directory that does not exist yet.
	r := d.run("ask", "--out", "answers/floor.md", floorQuestion)
	wantStatus(t, r, exitOK)
	if r.stdout != plainRun.stdout || r.stdout != "Tiers with a floor [1].\n\n[1] pricing.md lines 1-3 Pricing\n" {
		t.Fatalf("standard output changed:\n%q", r.stdout)
	}
	path := filepath.Join(d.base, "answers", "floor.md")
	if got := read(t, path); got != floorExport {
		t.Fatalf("the file holds\n%s\nwant\n%s", got, floorExport)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("file mode %o", info.Mode().Perm())
		}
		if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm()&0o077 != 0 {
			t.Errorf("directory mode %o", info.Mode().Perm())
		}
	}
	if !strings.Contains(r.stderr, "idxr: wrote "+path) {
		t.Errorf("standard error does not name the file:\n%s", r.stderr)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("the directory holds %v", entries)
	}

	// --quiet leaves standard error empty, and the file is still written.
	r = d.run("ask", "--quiet", "--out", "quiet.md", floorQuestion)
	wantStatus(t, r, exitOK)
	if r.stderr != "" || read(t, filepath.Join(d.base, "quiet.md")) != floorExport {
		t.Fatalf("standard error %q", r.stderr)
	}
}

func TestAskOutWithJSON(t *testing.T) {
	d, _ := outDesk(t)
	plainRun := d.run("ask", "--json", floorQuestion)
	wantStatus(t, plainRun, exitOK)
	_, plainKeys := document(t, plainRun.stdout)

	r := d.run("ask", "--json", "--out", "floor.md", floorQuestion)
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	// The document is the one a run without --out writes: same keys, and
	// nothing about the file.
	if strings.Join(keys, " ") != strings.Join(plainKeys, " ") {
		t.Fatalf("keys %v, want %v", keys, plainKeys)
	}
	if r.stdout != plainRun.stdout {
		t.Fatalf("the document changed:\n%s\n%s", r.stdout, plainRun.stdout)
	}
	if doc["outcome"] != outcomeAnswered || doc["error"] != "" || doc["answer"] != "Tiers with a floor [1]." {
		t.Fatalf("%v", doc)
	}
	// The Markdown is in the file, not on standard output.
	if got := read(t, filepath.Join(d.base, "floor.md")); got != floorExport {
		t.Fatalf("the file holds\n%s", got)
	}
}

// The model cites nothing: the passages it was given are listed, as on
// standard output.
func TestAskOutListsThePassagesOfAnAnswerThatCitesNone(t *testing.T) {
	d, srv := outDesk(t)
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Twenty dollars."} }
	r := d.run("ask", "--out", "floor.md", floorQuestion)
	wantStatus(t, r, exitOK)
	got := read(t, filepath.Join(d.base, "floor.md"))
	if !strings.Contains(got, "\nTwenty dollars.\n") || !strings.Contains(got, "\n- [1] `pricing.md`, lines 1-3, Pricing\n") {
		t.Fatalf("the file holds\n%s", got)
	}
}

func TestAskOutUsageErrors(t *testing.T) {
	d, srv := outDesk(t)
	before := tree(t, d.base)
	for _, args := range [][]string{
		{"ask", "--force", floorQuestion},
		{"ask", "--out", "", floorQuestion},
		{"ask", "--out=", floorQuestion},
		{"ask", "--out", "  ", floorQuestion},
		{"ask", "--out", "-", floorQuestion},
		{"ask", "--out", "-", "--force", floorQuestion},
		{"ask", "--out", "answers/", floorQuestion},
		{"ask", "--out", "answers/new/", "--force", floorQuestion},
		{"ask", "--out"},
	} {
		r := d.run(args...)
		if r.status != exitUsage || r.stdout != "" {
			t.Errorf("%q: status %d, standard output %q\n%s", args, r.status, r.stdout, r.stderr)
		}
		if !strings.Contains(r.stderr, "Run idxr ask --help for usage.") {
			t.Errorf("%q: the message does not point at the help: %s", args, r.stderr)
		}
	}
	// With --json a usage error is still one document.
	r := d.run("ask", "--json", "--force", floorQuestion)
	wantStatus(t, r, exitUsage)
	if doc, _ := document(t, r.stdout); doc["error"] == "" || doc["outcome"] != outcomeError {
		t.Fatalf("%v", doc)
	}
	// Nothing was opened, indexed, asked, or written: not even a file
	// named "-".
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed the disk:\n%s\n---\n%s", before, after)
	}
	if srv.Count("/api/chat") != 0 {
		t.Fatal("the model was asked")
	}
}

// refusedEarly runs ask and checks that it was refused before the indexing
// run and before the model: nothing was indexed, embedded, or asked.
func refusedEarly(t *testing.T, d *desk, srv *llmtest.Server, status int, want string, args ...string) result {
	t.Helper()
	chats := srv.Count("/api/chat")
	indexed := false
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) { indexed = true }
	defer func() { d.beforeIndex = nil }()
	r := d.run(append([]string{"ask"}, args...)...)
	if r.status != status {
		t.Fatalf("%q: status %d, want %d\n%s", args, r.status, status, r.stderr)
	}
	if !strings.Contains(r.stderr, want) {
		t.Fatalf("%q: standard error lacks %q:\n%s", args, want, r.stderr)
	}
	if indexed || strings.Contains(r.stderr, "indexing ") || srv.Count("/api/chat") != chats {
		t.Fatalf("%q: the run went on to index or ask:\n%s", args, r.stderr)
	}
	if strings.Contains(strings.Join(args, " "), "--json") {
		if doc, _ := document(t, r.stdout); doc["error"] == "" || doc["outcome"] != outcomeError {
			t.Fatalf("%q: %v", args, doc)
		}
	} else if r.stdout != "" {
		t.Fatalf("%q: standard output %q", args, r.stdout)
	}
	return r
}

func TestAskOutRefusesAnExistingFile(t *testing.T) {
	d, srv := outDesk(t)
	path := filepath.Join(d.base, "floor.md")
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--out", "floor.md", floorQuestion},
		{"--json", "--out", path, floorQuestion},
	} {
		refusedEarly(t, d, srv, exitFailure, "The file "+path+" exists. Give --force to replace it", args...)
		if got := read(t, path); got != "mine\n" {
			t.Fatalf("the file was changed to %q", got)
		}
	}

	// The same with an index that is used as it is.
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	refusedEarly(t, d, srv, exitFailure, "The file "+path+" exists.", "--no-index", "--out", path, floorQuestion)
	if got := read(t, path); got != "mine\n" {
		t.Fatalf("the file was changed to %q", got)
	}

	// --force replaces it, after the answer.
	r := d.run("ask", "--out", "floor.md", "--force", floorQuestion)
	wantStatus(t, r, exitOK)
	if got := read(t, path); got != floorExport {
		t.Fatalf("the file holds\n%s", got)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("file mode %o after a replace", info.Mode().Perm())
		}
	}
	// --force with nothing there simply writes.
	wantStatus(t, d.run("ask", "--force", "--out", "new.md", floorQuestion), exitOK)
	if got := read(t, filepath.Join(d.base, "new.md")); got != floorExport {
		t.Fatalf("the file holds\n%s", got)
	}

	// A directory is not a file to write, with or without --force.
	if err := os.Mkdir(filepath.Join(d.base, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	refusedEarly(t, d, srv, exitUsage, "is a directory", "--out", "dir", floorQuestion)
	refusedEarly(t, d, srv, exitUsage, "is a directory", "--force", "--out", "dir", floorQuestion)
}

// idxr writes nothing inside the indexed folder, however the path is
// spelled.
func TestAskOutRefusesADestinationInsideTheFolder(t *testing.T) {
	d, srv := outDesk(t)
	other := filepath.Join(d.base, "other")
	if err := os.MkdirAll(filepath.Join(d.notes, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	before := tree(t, d.notes)

	paths := []string{
		filepath.Join(d.notes, "answer.md"),
		filepath.Join(d.notes, "sub", "deep", "answer.md"),
		filepath.Join("home", "notes", "answer.md"),              // relative to the working directory
		filepath.Join(other, "..", "home", "notes", "answer.md"), // through ..
		filepath.Join(d.notes, "pricing.md"),                     // an indexed note
		d.notes,                                                  // the folder itself
	}
	// A directory outside that is a link into the folder, a file outside
	// that is a link to a note, and the folder under a second name.
	if err := os.Symlink(d.notes, filepath.Join(other, "into")); err == nil {
		paths = append(paths, filepath.Join(other, "into", "answer.md"), filepath.Join(other, "into", "sub", "new", "answer.md"))
		if err := os.Symlink(filepath.Join(d.notes, "garden.md"), filepath.Join(other, "garden-link.md")); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, filepath.Join(other, "garden-link.md"))
	}
	for _, path := range paths {
		for _, flags := range [][]string{nil, {"--force"}, {"--json"}, {"--no-index", "--force"}} {
			args := append(append([]string{}, flags...), "--out", path, floorQuestion)
			r := refusedEarly(t, d, srv, exitUsage, "is inside the folder "+d.notes, args...)
			if !strings.Contains(r.stderr, "Run idxr ask --help for usage.") {
				t.Fatalf("%q: %s", args, r.stderr)
			}
		}
	}
	if after := tree(t, d.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}
	if got := read(t, filepath.Join(d.notes, "garden.md")); got != gardenNote {
		t.Fatal("a note was written through a link")
	}

	// From inside the folder, a bare file name is inside it.
	t.Chdir(d.notes)
	refusedEarly(t, d, srv, exitUsage, "is inside the folder "+d.notes, "--out", "answer.md", floorQuestion)
	// And a path that leaves it is accepted.
	wantStatus(t, d.run("ask", "--out", filepath.Join("..", "..", "from-inside.md"), floorQuestion), exitOK)
	if got := read(t, filepath.Join(d.base, "from-inside.md")); got != floorExport {
		t.Fatalf("the file holds\n%s", got)
	}
	if after := tree(t, d.notes); after != before {
		t.Fatalf("the folder changed:\n%s\n---\n%s", before, after)
	}

	// The folder given with --folder is the one that counts.
	t.Chdir(d.base)
	elsewhere := filepath.Join(d.base, "elsewhere")
	d.write(elsewhere, "pricing.md", pricingNote)
	refusedEarly(t, d, srv, exitUsage, "is inside the folder "+elsewhere,
		"--folder", elsewhere, "--out", filepath.Join(elsewhere, "answer.md"), floorQuestion)
}

// A dangling link at the destination is never written through: it is an
// existing file without --force, and replaced as a link with it.
func TestAskOutNeverWritesThroughADanglingLink(t *testing.T) {
	d, srv := outDesk(t)
	link := filepath.Join(d.base, "floor.md")
	target := filepath.Join(d.notes, "planted.md")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symbolic links here")
	}
	refusedEarly(t, d, srv, exitFailure, "exists", "--out", link, floorQuestion)
	wantStatus(t, d.run("ask", "--force", "--out", link, floorQuestion), exitOK)
	if exists(target) {
		t.Fatal("a file was created inside the folder through the link")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink != 0 || read(t, link) != floorExport {
		t.Fatalf("the link was not replaced by the file: %v", err)
	}
}

// A link at the destination is not written through, wherever it points:
// with --force the link is replaced and its target is left as it was.
func TestAskOutForceReplacesALinkAndNotItsTarget(t *testing.T) {
	d, srv := outDesk(t)
	target := filepath.Join(d.base, "precious.txt")
	if err := os.WriteFile(target, []byte("precious\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(d.base, "floor.md")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symbolic links here")
	}
	refusedEarly(t, d, srv, exitFailure, "The file "+link+" exists.", "--out", link, floorQuestion)
	wantStatus(t, d.run("ask", "--force", "--out", link, floorQuestion), exitOK)
	if got := read(t, target); got != "precious\n" {
		t.Fatalf("the target of the link was replaced: %q", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink != 0 || read(t, link) != floorExport {
		t.Fatalf("the link was not replaced by the file: %v", err)
	}

	// A link to a directory is a directory, not a file to replace.
	dir := filepath.Join(d.base, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(d.base, "dir-link")); err != nil {
		t.Fatal(err)
	}
	refusedEarly(t, d, srv, exitUsage, "is a directory", "--force", "--out", filepath.Join(d.base, "dir-link"), floorQuestion)
	if info, _ := os.Lstat(filepath.Join(d.base, "dir-link")); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link to a directory was replaced")
	}

	// A pipe or a device is not a file to replace: as root, --force on
	// /dev/null would put a regular file in its place.
	pipe := filepath.Join(d.base, "pipe")
	if err := makePipe(pipe); err == nil {
		refusedEarly(t, d, srv, exitUsage, "is not a regular file", "--force", "--out", pipe, floorQuestion)
		refusedEarly(t, d, srv, exitUsage, "is not a regular file", "--out", pipe, floorQuestion)
		if info, _ := os.Lstat(pipe); info.Mode()&os.ModeNamedPipe == 0 {
			t.Fatal("the pipe was replaced")
		}
	}
	if runtime.GOOS != "windows" {
		refusedEarly(t, d, srv, exitUsage, "is not a regular file", "--force", "--out", os.DevNull, floorQuestion)
	}

	// The directory part is still resolved: a link to a directory outside
	// the folder is a way to name that directory.
	wantStatus(t, d.run("ask", "--out", filepath.Join(d.base, "dir-link", "floor.md"), floorQuestion), exitOK)
	if got := read(t, filepath.Join(dir, "floor.md")); got != floorExport {
		t.Fatalf("the file holds\n%s", got)
	}
}

// A destination that moves into the folder while the question is answered
// is not written.
func TestAskOutChecksTheFolderAgainBeforeWriting(t *testing.T) {
	d, _ := outDesk(t)
	out := filepath.Join(d.base, "out")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(d.notes, "sub")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) {
		// After the check: the directory becomes a link into the folder.
		if err := os.Remove(out); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(inside, out); err != nil {
			t.Skip("no symbolic links here")
		}
	}
	for _, flags := range [][]string{nil, {"--force"}} {
		os.Remove(out)
		if err := os.Mkdir(out, 0o755); err != nil {
			t.Fatal(err)
		}
		r := d.run(append(append([]string{"ask"}, flags...), "--out", filepath.Join(out, "floor.md"), floorQuestion)...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The answer could not be written to") || !strings.Contains(r.stderr, "inside the folder") {
			t.Fatalf("standard error:\n%s", r.stderr)
		}
		// The answer is still printed.
		if r.stdout != "Tiers with a floor [1].\n\n[1] pricing.md lines 1-3 Pricing\n" {
			t.Fatalf("standard output %q", r.stdout)
		}
		if entries, _ := os.ReadDir(inside); len(entries) != 0 {
			t.Fatalf("something was written inside the folder: %v", entries)
		}
	}
}

// A write failure does not take the answer away: it is printed, the
// document carries the error, and the status is 1.
func TestAskOutWriteFailureKeepsTheAnswer(t *testing.T) {
	d, _ := outDesk(t)
	path := filepath.Join(d.base, "floor.md")
	// Another program creates the file after the check and before the
	// write. Without --force it is not replaced.
	d.beforeIndex = func(*idxsession.Session, *index.Indexer) {
		if err := os.WriteFile(path, []byte("theirs\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	r := d.run("ask", "--out", path, floorQuestion)
	wantStatus(t, r, exitFailure)
	if r.stdout != "Tiers with a floor [1].\n\n[1] pricing.md lines 1-3 Pricing\n" {
		t.Fatalf("the answer was not printed: %q", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: The answer could not be written to "+path+": The file exists.") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if got := read(t, path); got != "theirs\n" {
		t.Fatalf("the other program's file was replaced: %q", got)
	}

	os.Remove(path)
	r = d.run("ask", "--json", "--out", path, floorQuestion)
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != outcomeAnswered || doc["answer"] != "Tiers with a floor [1]." || len(doc["citations"].([]any)) != 1 ||
		!strings.Contains(doc["error"].(string), "could not be written to "+path) {
		t.Fatalf("%v", doc)
	}
	if got := read(t, path); got != "theirs\n" {
		t.Fatalf("the other program's file was replaced: %q", got)
	}
	d.beforeIndex = nil

	// A directory that cannot be written to.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	locked := filepath.Join(d.base, "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o700)
	for _, flags := range [][]string{nil, {"--force"}} {
		r = d.run(append(append([]string{"ask"}, flags...), "--out", filepath.Join(locked, "floor.md"), floorQuestion)...)
		wantStatus(t, r, exitFailure)
		if r.stdout == "" || !strings.Contains(r.stderr, "The answer could not be written to") {
			t.Fatalf("stdout %q\nstderr %s", r.stdout, r.stderr)
		}
		if entries, _ := os.ReadDir(locked); len(entries) != 0 {
			t.Fatalf("the directory holds %v", entries)
		}
	}
}

// A question that ends without a whole answer writes no file and keeps its
// status.
func TestAskOutWritesNoFileWithoutAnAnswer(t *testing.T) {
	d, srv := outDesk(t)
	path := filepath.Join(d.base, "floor.md")
	old := filepath.Join(d.base, "old.md")
	if err := os.WriteFile(old, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check := func(name string, status int, question string) {
		t.Helper()
		for _, flags := range [][]string{nil, {"--json"}} {
			r := d.run(append(append([]string{"ask"}, flags...), "--out", path, question)...)
			if r.status != status {
				t.Fatalf("%s: status %d, want %d\n%s", name, r.status, status, r.stderr)
			}
			if exists(path) {
				t.Fatalf("%s: a file was written: %q", name, read(t, path))
			}
			// --force does not empty or remove the old file either.
			r = d.run(append(append([]string{"ask"}, flags...), "--force", "--out", old, question)...)
			if r.status != status || read(t, old) != "old\n" {
				t.Fatalf("%s: status %d, the old file holds %q", name, r.status, read(t, old))
			}
		}
		if entries, _ := os.ReadDir(d.base); len(entries) > 6 {
			t.Fatalf("%s: files were left behind: %v", name, entries)
		}
	}

	check("no passage", exitNoPassage, "quantum chromodynamics")

	// Cut off at the size limit: status 0 and the answer on standard
	// output, as without --out, but a partial answer is not saved.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string {
			tokens := []string{"Start [1]. "}
			for i := 0; i < llm.MaxAnswerBytes/1000+10; i++ {
				tokens = append(tokens, strings.Repeat("word ", 200))
			}
			return tokens
		}
	})
	check("cut off", exitOK, floorQuestion)
	r := d.run("ask", "--out", path, floorQuestion)
	if !strings.Contains(r.stderr, "The answer is not whole, so it was not written to "+path) || !strings.HasPrefix(r.stdout, "Start [1].") {
		t.Fatalf("stdout %.40q\nstderr %s", r.stdout, r.stderr)
	}

	srv.Set(func(s *llmtest.Server) { s.Answer = func([]llmtest.ChatMessage) []string { return nil } })
	check("empty", exitFailure, floorQuestion)

	srv.Close()
	check("model failure", exitFailure, floorQuestion)

	d.configure(nil)
	check("no model", exitFailure, floorQuestion)
}

func TestAskOutExpandsTheHomeDirectory(t *testing.T) {
	d, _ := outDesk(t)
	home := filepath.Join(d.base, "home")
	t.Setenv("HOME", home)
	r := d.run("ask", "--out", "~/answers/floor.md", floorQuestion)
	wantStatus(t, r, exitOK)
	if got := read(t, filepath.Join(home, "answers", "floor.md")); got != floorExport {
		t.Fatalf("the file holds\n%s", got)
	}
	if exists(filepath.Join(d.base, "~")) {
		t.Fatal("a directory named ~ was created")
	}
	// ~ that leads into the folder is refused like any other path.
	r = d.run("ask", "--out", "~/notes/floor.md", floorQuestion)
	wantStatus(t, r, exitUsage)
	if !strings.Contains(r.stderr, "is inside the folder "+d.notes) {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

// What a note, a file name, or a model writes cannot drive the terminal of
// whoever later prints the file.
func TestAskOutFileIsSafeForATerminal(t *testing.T) {
	d, srv := outDesk(t)
	const hostile = "\x1b[2J\x1b]0;owned\x07\x1b]52;c;cm0gLXJmIH4=\x07\u009b31m\r\x08\u202egnp.exe\u202c"
	d.write(d.notes, "ev\x1b[31mil.md", "# Evil"+hostile+"\n\nThe pricing floor "+hostile+" is twenty dollars.\n")
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"The floor " + hostile + " [1] [2]."} }
	r := d.run("ask", "--out", "floor.md", "pricing floor"+" evil")
	wantStatus(t, r, exitOK)
	got := read(t, filepath.Join(d.base, "floor.md"))
	if !strings.Contains(got, "il.md`") {
		t.Fatalf("the hostile note is not among the sources:\n%q", got)
	}
	for _, r := range got {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			t.Fatalf("control character %U in the file:\n%q", r, got)
		}
	}
}

func TestAskHelpNamesOut(t *testing.T) {
	d := newDesk(t)
	r := d.run("ask", "--help")
	wantStatus(t, r, exitOK)
	for _, want := range []string{"-out file", "-force", "--out FILE", "outside the indexed folder", "--out - is refused",
		"leading ~", "--json", "the status is 1"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("the help lacks %q:\n%s", want, r.stderr)
		}
	}
	// index does not take the flags.
	if r := d.run("index", "--out", "x.md"); r.status != exitUsage {
		t.Errorf("index --out: status %d", r.status)
	}
}

// The unit under the command: what is wrong with the flags as given.
func TestOutProblem(t *testing.T) {
	for _, c := range []struct {
		given bool
		out   string
		force bool
		bad   bool
	}{
		{false, "", false, false},
		{false, "", true, true},
		{true, "", false, true},
		{true, " \t", false, true},
		{true, "-", false, true},
		{true, "-", true, true},
		{true, "a.md", false, false},
		{true, "a.md", true, false},
		{true, "./-", false, false},
		{true, "--", false, false},
	} {
		if got := outProblem(c.given, c.out, c.force); (got != "") != c.bad {
			t.Errorf("outProblem(%v, %q, %v) = %q", c.given, c.out, c.force, got)
		}
	}
}
