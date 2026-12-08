package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

// realEvalDir is the judged corpus in the repository.
func realEvalDir(t *testing.T) string {
	t.Helper()
	root, err := findRepoRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "testdata", "eval")
}

// TestJudgedCorpus checks the committed corpus and judgments without
// indexing anything: every judged path exists, and the corpus has the shape
// the design gives it.
func TestJudgedCorpus(t *testing.T) {
	evalDir := realEvalDir(t)
	js, err := loadJudgments(evalDir)
	if err != nil {
		t.Fatal(err)
	}
	answerable, unanswerable := 0, 0
	judged := map[string]bool{}
	reserved := strings.ToLower(js.Comment)
	for _, q := range js.Questions {
		if q.Answerable {
			answerable++
			for _, p := range q.Paths {
				judged[p] = true
			}
			continue
		}
		unanswerable++
		// The comment lists the words that keep the question out of the
		// corpus; a question none of whose words is listed was added without
		// it.
		listed := false
		for _, w := range strings.FieldsFunc(strings.ToLower(q.Question), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if len(w) > 4 && strings.Contains(reserved, w) {
				listed = true
			}
		}
		if !listed {
			t.Errorf("%s: no word of the question is in the comment's list of reserved words", q.ID)
		}
	}
	if answerable != 20 || unanswerable != 6 {
		t.Errorf("%d answerable and %d unanswerable questions; want 20 and 6", answerable, unanswerable)
	}

	notes, topics := 0, map[string]bool{}
	err = filepath.WalkDir(filepath.Join(evalDir, "notes"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if filepath.Ext(p) != ".md" {
			t.Errorf("%s is not a Markdown note", p)
		}
		notes++
		topics[filepath.Base(filepath.Dir(p))] = true
		// The notes under wildlife/ are decoys: they exist to outrank the
		// judged handbook and give recall_at_6 room below recall_at_20.
		rel, relErr := filepath.Rel(filepath.Join(evalDir, "notes"), p)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if !judged[rel] && !strings.HasPrefix(rel, "wildlife/") {
			t.Errorf("%s is judged for no question and is not a declared decoy", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if notes != 20 || len(topics) != 7 {
		t.Errorf("%d notes in %d topics; want 20 in 7", notes, len(topics))
	}
}

func TestLoadJudgmentsRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(js *judgments)
		raw    string // replaces the file when set
		want   string
	}{
		"a missing path": {
			change: func(js *judgments) { js.Questions[0].Paths = []string{"drinks/cocoa.md"} },
			want:   "is not a note in the corpus",
		},
		"a duplicate id": {
			change: func(js *judgments) { js.Questions[1].ID = js.Questions[0].ID },
			want:   "used twice",
		},
		"an unanswerable question with a path": {
			change: func(js *judgments) { js.Questions[2].Paths = []string{"bread.md"} },
			want:   "is unanswerable and names the path",
		},
		"an answerable question with no path": {
			change: func(js *judgments) { js.Questions[0].Paths = nil },
			want:   "names no path",
		},
		"a path that leaves the notes": {
			change: func(js *judgments) { js.Questions[0].Paths = []string{"../judgments.json"} },
			want:   "is not a path inside the notes",
		},
		"an absolute path": {
			change: func(js *judgments) { js.Questions[0].Paths = []string{"/etc/hostname"} },
			want:   "is not a path inside the notes",
		},
		"a folder as a path": {
			change: func(js *judgments) { js.Questions[0].Paths = []string{"drinks"} },
			want:   "is not a note in the corpus",
		},
		"a path named twice": {
			change: func(js *judgments) { js.Questions[0].Paths = []string{"bread.md", "bread.md"} },
			want:   "twice",
		},
		"an id with a control sequence": {
			change: func(js *judgments) { js.Questions[0].ID = "tea\x1b[2J" },
			want:   "want lower-case letters",
		},
		"a question with a filter": {
			change: func(js *judgments) { js.Questions[0].Question = "how hot is green tea? folder:drinks" },
			want:   "holds a search filter",
		},
		"an empty question": {
			change: func(js *judgments) { js.Questions[0].Question = " " },
			want:   "the question is empty",
		},
		"no unanswerable question": {
			change: func(js *judgments) { js.Questions = js.Questions[:2] },
			want:   "want at least one of each",
		},
		"a malformed file": {
			raw:  `{"questions": [`,
			want: "judgments.json:",
		},
		"an unknown field": {
			raw:  `{"questions": [], "question": []}`,
			want: "unknown field",
		},
		"text after the document": {
			raw:  `{"questions": []} {"questions": []}`,
			want: "text after the JSON document",
		},
		"no question": {
			raw:  `{"questions": []}`,
			want: "0 questions",
		},
	} {
		t.Run(name, func(t *testing.T) {
			js := miniJudgments()
			if tc.change != nil {
				tc.change(&js)
			}
			evalDir, _ := miniEval(t, js)
			if tc.raw != "" {
				write(t, filepath.Join(evalDir, "judgments.json"), tc.raw)
			}
			_, err := loadJudgments(evalDir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want an error with %q", err, tc.want)
			}
			if strings.ContainsRune(err.Error(), 0x1b) {
				t.Errorf("the error carries a control character: %q", err)
			}
		})
	}
}

func TestLoadJudgmentsAcceptsTheFixture(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	js, err := loadJudgments(evalDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(js.Questions) != 3 {
		t.Fatalf("%d questions", len(js.Questions))
	}
}

// A judged path that is a link is not a note: the walk of the indexer never
// follows one, and a link could name a file outside the corpus.
func TestLoadJudgmentsRefusesALink(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	outside := filepath.Join(t.TempDir(), "outside.md")
	write(t, outside, "# Outside\n\nThis file is not in the corpus.\n")
	if err := os.Symlink(outside, filepath.Join(evalDir, "notes", "link.md")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	js := miniJudgments()
	js.Questions[0].Paths = []string{"link.md"}
	writeJudgments(t, evalDir, js)
	if _, err := loadJudgments(evalDir); err == nil || !strings.Contains(err.Error(), "is not a note in the corpus") {
		t.Fatalf("got %v; want the link refused", err)
	}
}

// An oversized judgments file is refused instead of read.
func TestLoadJudgmentsRefusesAHugeFile(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	write(t, filepath.Join(evalDir, "judgments.json"), `{"comment": "`+strings.Repeat("x", maxJudgmentBytes)+`", "questions": []}`)
	if _, err := loadJudgments(evalDir); err == nil || !strings.Contains(err.Error(), "is larger than") {
		t.Fatalf("got %v; want the file refused for its size", err)
	}
}

func TestLoadSuite(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	work := t.TempDir()
	s, err := loadSuite(context.Background(), evalDir, work, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.corpus.Close()
	// The index and the copy are in the work folder; the judged corpus holds
	// what it held.
	if !strings.HasPrefix(s.corpus.dir, mustResolve(t, work)) {
		t.Errorf("the indexed folder %s is not under the work folder", s.corpus.dir)
	}
	entries, err := os.ReadDir(evalDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "judgments.json notes" {
		t.Errorf("the evaluation folder holds %q after a load", got)
	}
}

func mustResolve(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// The decoy: a note that holds a word which stems to a word of an
// unanswerable question makes keyword search find it, and the loader fails.
// It shows the rule is checked against the index and not against a word list.
func TestLoadSuiteRefusesADecoy(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	decoy := func(notes string) error {
		return os.WriteFile(filepath.Join(notes, "decoy.md"), []byte("# Moons\n\nThe moons differ in their orbits, and the outer ones take longer to go round.\n"), 0o644)
	}
	_, err := loadSuite(context.Background(), evalDir, t.TempDir(), nil, decoy)
	if err == nil {
		t.Fatal("the decoy note was accepted: orbits stems to orbit")
	}
	for _, want := range []string{"ganymede-orbit", "is unanswerable", "decoy.md"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q does not name %q", err, want)
		}
	}
}

// A corpus whose note cannot be copied as a plain file is refused.
func TestLoadSuiteRefusesALinkInTheCorpus(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	outside := filepath.Join(t.TempDir(), "secret.md")
	write(t, outside, "# Secret\n\nThe bread dough recipe that nobody may read.\n")
	if err := os.Symlink(outside, filepath.Join(evalDir, "notes", "link.md")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if _, err := loadSuite(context.Background(), evalDir, t.TempDir(), nil, nil); err == nil || !strings.Contains(err.Error(), "copy the corpus") {
		t.Fatalf("got %v; want the link refused", err)
	}
}

func TestFindRepoRoot(t *testing.T) {
	_, repoRoot := miniEval(t, miniJudgments())
	got, err := findRepoRoot(filepath.Join(repoRoot, "testdata", "eval", "notes", "drinks"))
	if err != nil || got != repoRoot {
		t.Fatalf("got %q, %v; want %q", got, err, repoRoot)
	}
	// From the package folder it is the repository: the folder with go.mod
	// and the judged corpus.
	real, err := findRepoRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", filepath.Join("testdata", "eval", "judgments.json")} {
		if _, err := os.Stat(filepath.Join(real, name)); err != nil {
			t.Errorf("the root %s has no %s", real, name)
		}
	}
	if _, err := findRepoRoot(string(filepath.Separator)); err == nil {
		t.Error("a folder with no go.mod above it has a root")
	}
}
