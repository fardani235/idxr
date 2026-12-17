package search_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/search"
	"idxr/internal/settings"
)

// calibrationDir is the calibration corpus: notes in English, Indonesian,
// and Chinese under notes/, and questions.json with one case per note.
const calibrationDir = "../../testdata/calibration"

// calibrationCase is one note of the corpus with its questions.
type calibrationCase struct {
	Language string `json:"language"`
	// Note is the note the paraphrase means, relative to notes/.
	Note string `json:"note"`
	// Paraphrase asks for what the note says and shares no word with it.
	Paraphrase string `json:"paraphrase"`
	// Unrelated asks about nothing in the corpus, in the note's language.
	Unrelated string `json:"unrelated"`
	// Cross, when set, asks for the note in English. It is measured and
	// reported; the floor is not held to it.
	Cross string `json:"cross"`
}

func calibrationCases(t *testing.T) []calibrationCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(calibrationDir, "questions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Version int               `json:"version"`
		Cases   []calibrationCase `json:"cases"`
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		t.Fatalf("questions.json: %v", err)
	}
	if file.Version != 1 || len(file.Cases) == 0 {
		t.Fatalf("questions.json: version %d, %d cases", file.Version, len(file.Cases))
	}
	return file.Cases
}

// calibrationIndex indexes the corpus into a new store, embedding it with
// emb when it is not nil, and returns the store and the passages by note.
func calibrationIndex(t *testing.T, emb index.Embedder) (*index.Store, map[string][]index.Hit) {
	t.Helper()
	ctx := context.Background()
	rootPath, err := index.ResolveRoot(filepath.Join(calibrationDir, "notes"))
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(t.TempDir(), rootPath)
	store, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ix := &index.Indexer{Store: store, Root: root, RootPath: rootPath, Settings: settings.Default(), Embedder: emb, OCR: extract.NoOCR()}
	sum, err := ix.Run(ctx)
	if err != nil || sum.EmbedError != "" || len(sum.Problems) != 0 {
		t.Fatalf("index: %v %q %+v", err, sum.EmbedError, sum.Problems)
	}
	passages := map[string][]index.Hit{}
	for id := int64(1); id <= 10_000; id++ {
		hits, err := store.HitsByID(ctx, []int64{id})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 {
			if id > int64(sum.Chunks)+64 {
				break
			}
			continue
		}
		passages[hits[0].Path] = append(passages[hits[0].Path], hits[0])
	}
	return store, passages
}

var hanRun = regexp.MustCompile(`\p{Han}+`)

// contentWords are the words of a text as the corpus compares them: lower
// case words of letters and digits, and for Chinese, which writes no spaces,
// every pair of neighbouring characters.
func contentWords(text string) map[string]bool {
	out := map[string]bool{}
	for _, run := range hanRun.FindAllString(text, -1) {
		r := []rune(run)
		for i := 0; i+1 < len(r); i++ {
			out[string(r[i:i+2])] = true
		}
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(hanRun.ReplaceAllString(text, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out[w] = true
	}
	return out
}

// conversation-aware-retrieval 2.1: the corpus is what the calibration says
// it is. Every note is indexed as at least one passage with body text, every
// paraphrase shares no word with its note, and the three languages are there.
func TestCalibrationCorpus(t *testing.T) {
	cases := calibrationCases(t)
	_, passages := calibrationIndex(t, nil)

	perLanguage := map[string]int{}
	seenNote, seenQuestion := map[string]bool{}, map[string]bool{}
	for _, c := range cases {
		perLanguage[c.Language]++
		if seenNote[c.Note] {
			t.Errorf("%s has two cases", c.Note)
		}
		seenNote[c.Note] = true
		if !strings.HasPrefix(c.Note, c.Language+"/") {
			t.Errorf("%s is not under %s/", c.Note, c.Language)
		}
		for _, q := range []string{c.Paraphrase, c.Unrelated} {
			if strings.TrimSpace(q) == "" || seenQuestion[q] {
				t.Errorf("%s: the question %q is empty or used twice", c.Note, q)
			}
			seenQuestion[q] = true
		}
		data, err := os.ReadFile(filepath.Join(calibrationDir, "notes", filepath.FromSlash(c.Note)))
		if err != nil {
			t.Errorf("%s: %v", c.Note, err)
			continue
		}
		// At least one passage, and none that is only a heading.
		got := passages[c.Note]
		if len(got) == 0 {
			t.Errorf("%s is not indexed as a passage", c.Note)
		}
		for _, p := range got {
			body := 0
			for _, line := range strings.Split(p.Text, "\n") {
				if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
					body += len([]rune(line))
				}
			}
			if body < 20 {
				t.Errorf("%s lines %d-%d is a heading-only passage: %q", c.Note, p.FirstLine, p.LastLine, p.Text)
			}
		}
		// The paraphrase shares no word with the note it means, so no
		// keyword search can find it: only its meaning can.
		note := contentWords(string(data))
		for w := range contentWords(c.Paraphrase) {
			if note[w] {
				t.Errorf("%s: the paraphrase %q shares %q with the note", c.Note, c.Paraphrase, w)
			}
		}
		if c.Cross != "" {
			for w := range contentWords(c.Cross) {
				if note[w] {
					t.Errorf("%s: the cross-language question %q shares %q with the note", c.Note, c.Cross, w)
				}
			}
		}
	}
	for _, language := range []string{"en", "id", "zh"} {
		if perLanguage[language] < 3 {
			t.Errorf("%d cases in %s", perLanguage[language], language)
		}
	}
	if len(perLanguage) != 3 {
		t.Errorf("languages %v", perLanguage)
	}
	// Every note of the corpus has a case, so none is there unmeasured.
	for note := range passages {
		if !seenNote[note] {
			t.Errorf("%s has no case in questions.json", note)
		}
	}
}

// marginProblems are the calibrated models whose floor, by floorFor, is not
// between the recorded scores with the margin.
func marginProblems(floorFor func(string) float32) []string {
	var out []string
	for _, c := range search.Calibrations {
		floor := floorFor(c.Model)
		switch {
		case floor < c.HighestUnrelated+search.CalibrationMargin:
			out = append(out, fmt.Sprintf("%s: the floor %.2f is within %.2f of the highest unrelated score %.4f",
				c.Model, floor, search.CalibrationMargin, c.HighestUnrelated))
		case floor > c.LowestParaphrase-search.CalibrationMargin:
			out = append(out, fmt.Sprintf("%s: the floor %.2f is within %.2f of the lowest paraphrase %.4f, or above it",
				c.Model, floor, search.CalibrationMargin, c.LowestParaphrase))
		}
	}
	return out
}

// conversation-aware-retrieval 2.3: the table of floors is pinned to the
// recorded measurements. A floor that is moved out of its margins fails
// here, without a model.
func TestFloorsSitInsideTheRecordedMargins(t *testing.T) {
	if len(search.Calibrations) == 0 {
		t.Fatal("no calibration is recorded")
	}
	for _, p := range marginProblems(search.FloorFor) {
		t.Error(p)
	}
	date := regexp.MustCompile(`^20[0-9]{2}-[01][0-9]-[0-3][0-9]$`)
	for _, c := range search.Calibrations {
		if !date.MatchString(c.Date) {
			t.Errorf("%s: the date %q", c.Model, c.Date)
		}
		if _, known := search.KnownFloor(c.Model); !known {
			t.Errorf("%s is recorded and has no floor in the table", c.Model)
		}
		if !(c.HighestUnrelated < c.LowestParaphrase) {
			t.Errorf("%s: the scores %.4f and %.4f do not separate", c.Model, c.HighestUnrelated, c.LowestParaphrase)
		}
		// The scores cover every language of the corpus, or the record says
		// what they leave out.
		if len(c.Languages) == 0 || (len(c.Languages) < 3) != (c.Limit != "") {
			t.Errorf("%s: languages %v with the limit %q", c.Model, c.Languages, c.Limit)
		}
		if got, ok := search.CalibrationFor(c.Model); !ok || got.Model != c.Model {
			t.Errorf("%s is not the record of its own family", c.Model)
		}
	}
	// Every model family in the table rests on a measurement, under each of
	// its names and with a tag.
	for _, prefix := range search.KnownFloorPrefixes() {
		for _, model := range []string{prefix, prefix + ":latest", strings.ToUpper(prefix) + "-8B"} {
			if _, ok := search.CalibrationFor(model); !ok {
				t.Errorf("the floor of %s rests on no recorded measurement", model)
			}
		}
	}
	if _, ok := search.CalibrationFor("some-other-model"); ok {
		t.Error("an unknown model has a recorded measurement")
	}

	// The check does check: the floor that was right for nomic-embed-text
	// is outside the margins of the qwen3 models.
	restore := search.WithFloorForTest("qwen", 0.50)
	problems := marginProblems(search.FloorFor)
	restore()
	if len(problems) == 0 {
		t.Error("a qwen3 floor of 0.50 passes the margin check")
	}
	for _, p := range problems {
		if !strings.Contains(strings.ToLower(p), "qwen3-embedding") {
			t.Errorf("an unrelated model failed with the qwen3 floor moved: %s", p)
		}
	}
	// And one below the unrelated scores is refused as well.
	restore = search.WithFloorForTest("nomic-embed-text", 0.05)
	problems = marginProblems(search.FloorFor)
	restore()
	if len(problems) == 0 {
		t.Error("a nomic-embed-text floor of 0.05 passes the margin check")
	}
	if len(marginProblems(search.FloorFor)) != 0 {
		t.Error("the table was not restored")
	}
}
