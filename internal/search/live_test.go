package search_test

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/search"
	"idxr/internal/session"
	"idxr/internal/settings"
)

// The live check of the relevance floor. It replaces the earlier check over
// testdata/notes, which held every model to one fixed floor with English
// questions only: the corpus is now the calibration corpus in
// testdata/calibration, in three languages, and the floor is the one
// search.FloorFor gives the model that is measured.

// measurement is what one model scores on the calibration corpus, or on the
// cases of some of its languages.
type measurement struct {
	lowestParaphrase, highestUnrelated float32
	lowestCross                        float32 // 2 when no cross question was measured
	missed                             int     // paraphrases whose note was not the best passage
}

func newMeasurement() *measurement {
	return &measurement{lowestParaphrase: 2, highestUnrelated: -2, lowestCross: 2}
}

// measure indexes the calibration corpus with emb and scores every question
// against it, embedding each question through embed. It returns the result
// per language; "" is the whole corpus.
func measure(t *testing.T, emb index.Embedder, embed func(context.Context, string) ([]float32, error), verbose bool) map[string]*measurement {
	t.Helper()
	ctx := context.Background()
	cases := calibrationCases(t)
	store, _ := calibrationIndex(t, emb)
	st, err := store.Embedding()
	if err != nil || st.Vectors != st.Chunks || st.Vectors == 0 {
		t.Fatalf("embedding state %+v: %v", st, err)
	}
	set, err := store.Vectors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// scores are the cosines of a question to every passage, by note, best
	// first.
	type scored struct {
		path  string
		score float32
	}
	scores := func(question string) []scored {
		v, err := embed(ctx, question)
		if err != nil {
			t.Fatal(err)
		}
		top, err := set.TopK(ctx, v, set.Len(), -1)
		if err != nil || len(top) == 0 {
			t.Fatalf("scan: %v", err)
		}
		ids := make([]int64, len(top))
		for i, s := range top {
			ids[i] = s.ID
		}
		hits, err := store.HitsByID(ctx, ids)
		if err != nil || len(hits) != len(top) {
			t.Fatalf("hits: %v", err)
		}
		out := make([]scored, len(top))
		for i := range top {
			out[i] = scored{hits[i].Path, top[i].Score}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
		return out
	}
	of := func(all []scored, note string) float32 {
		for _, s := range all {
			if s.path == note {
				return s.score
			}
		}
		t.Fatalf("%s has no passage", note)
		return 0
	}
	out := map[string]*measurement{"": newMeasurement()}
	for _, c := range cases {
		if out[c.Language] == nil {
			out[c.Language] = newMeasurement()
		}
		all := scores(c.Paraphrase)
		p := of(all, c.Note)
		u := scores(c.Unrelated)[0]
		line := fmt.Sprintf("%s  paraphrase %.4f (best %-18s %.4f)  unrelated %.4f (%s)", c.Language, p, all[0].path, all[0].score, u.score, u.path)
		x := float32(2)
		if c.Cross != "" {
			x = of(scores(c.Cross), c.Note)
			line += fmt.Sprintf("  cross %.4f", x)
		}
		for _, m := range []*measurement{out[""], out[c.Language]} {
			if all[0].path != c.Note {
				m.missed++
			}
			m.lowestParaphrase = min(m.lowestParaphrase, p)
			m.highestUnrelated = max(m.highestUnrelated, u.score)
			m.lowestCross = min(m.lowestCross, x)
		}
		if verbose {
			t.Logf("%-18s %s", c.Note, line)
		}
	}
	return out
}

// calibrate measures one model and holds its floor to the result, over the
// languages its record says the floor separates. A language outside them is
// measured and reported, and must be one the record names a limit for.
func calibrate(t *testing.T, emb index.Embedder) {
	t.Helper()
	model := emb.Model()
	asSearch := func(ctx context.Context, q string) ([]float32, error) { return search.EmbedQuestion(ctx, emb, q) }
	all := measure(t, emb, asSearch, true)
	floor := search.FloorFor(model)
	record, recorded := search.CalibrationFor(model)
	for _, language := range []string{"en", "id", "zh", ""} {
		m, name := all[language], language
		if name == "" {
			name = "all"
		}
		t.Logf("%s, %s: lowest paraphrase %.4f, highest unrelated %.4f, lowest cross-language %.4f, %d paraphrases whose note was not the best passage",
			model, name, m.lowestParaphrase, m.highestUnrelated, m.lowestCross, m.missed)
	}
	t.Logf("%s: floor %.2f (recorded: %v)", model, floor, recorded)
	if !recorded {
		t.Logf("%s has no calibrated floor; the default is reported, not checked", model)
		return
	}
	// The scores of the languages the record covers.
	covered, inScope := newMeasurement(), map[string]bool{}
	for _, language := range record.Languages {
		inScope[language] = true
		m := all[language]
		covered.lowestParaphrase = min(covered.lowestParaphrase, m.lowestParaphrase)
		covered.highestUnrelated = max(covered.highestUnrelated, m.highestUnrelated)
	}
	if floor < covered.highestUnrelated+search.CalibrationMargin {
		t.Errorf("%s: the floor %.2f is not %.2f above the highest unrelated score %.4f of %v", model, floor, search.CalibrationMargin, covered.highestUnrelated, record.Languages)
	}
	if floor > covered.lowestParaphrase-search.CalibrationMargin {
		t.Errorf("%s: the floor %.2f is not %.2f below the lowest paraphrase %.4f of %v", model, floor, search.CalibrationMargin, covered.lowestParaphrase, record.Languages)
	}
	// The record is what was measured: a model that moved is recorded again.
	const drift = 0.03
	if d := covered.lowestParaphrase - record.LowestParaphrase; d > drift || d < -drift {
		t.Errorf("%s: the lowest paraphrase is %.4f and the record says %.4f", model, covered.lowestParaphrase, record.LowestParaphrase)
	}
	// In the languages the floor separates, a paraphrase finds its own note
	// first.
	for _, language := range record.Languages {
		if all[language].missed != 0 {
			t.Errorf("%s: %d paraphrases in %s whose note was not the best passage", model, all[language].missed, language)
		}
	}
	if d := covered.highestUnrelated - record.HighestUnrelated; d > drift || d < -drift {
		t.Errorf("%s: the highest unrelated score is %.4f and the record says %.4f", model, covered.highestUnrelated, record.HighestUnrelated)
	}
	for _, language := range []string{"en", "id", "zh"} {
		if inScope[language] {
			continue
		}
		m := all[language]
		separated := floor >= m.highestUnrelated+search.CalibrationMargin && floor <= m.lowestParaphrase-search.CalibrationMargin
		if record.Limit == "" {
			t.Errorf("%s: %s is outside the record and no limit is recorded", model, language)
		}
		t.Logf("%s: %s is a recorded limit (the floor separates it now: %v): %s", model, language, separated, record.Limit)
	}
}

// TestLiveCalibration measures the embedding models that are configured on
// the calibration corpus and checks that the floor of each sits between its
// lowest paraphrase and its highest unrelated score, with the margin. It is
// the one live check of the floor, and it uses search.FloorFor for the model
// it measures, as a question does.
//
// It is opt-in and skips what is not configured:
//
//   - IDXR_LIVE_OLLAMA=1 measures the embedding models of the local service
//     that have a floor in the table, and the default embedding model.
//   - IDXR_LIVE_REMOTE=1 measures the embedding model of the API endpoint in
//     the configuration file (IDXR_LIVE_CONFIG, or the default file), with
//     the key from the keyring or the environment, as idxr resolves it. Only
//     the calibration corpus and its questions are sent.
func TestLiveCalibration(t *testing.T) {
	ran := false
	if os.Getenv("IDXR_LIVE_OLLAMA") == "1" {
		local, err := llm.NewLocal(os.Getenv("IDXR_LOCAL_URL"))
		if err != nil {
			t.Fatal(err)
		}
		models, err := local.Models(context.Background())
		if err != nil {
			t.Fatalf("the service did not answer: %v", err)
		}
		for _, m := range models {
			_, known := search.KnownFloor(m.Name)
			if !m.Embedding || !(known || llm.SameModel(m.Name, settings.DefaultEmbeddingModel)) {
				continue
			}
			ran = true
			t.Run("local/"+m.Name, func(t *testing.T) { calibrate(t, local.Embedder(m.Name)) })
		}
	}
	if os.Getenv("IDXR_LIVE_REMOTE") == "1" {
		path := os.Getenv("IDXR_LIVE_CONFIG")
		if path == "" {
			var err error
			if path, err = config.DefaultPath(); err != nil {
				t.Fatal(err)
			}
		}
		cfg, exists, err := config.Load(path)
		switch {
		case err != nil:
			t.Fatal(err)
		case !exists || cfg.Search.RemoteEmbeddingModel == "":
			t.Log("no API embedding model is configured in " + path)
		default:
			key, _ := llm.ResolveKey(session.Secrets(cfg, nil), os.Getenv, cfg.Credential.Env)
			if key == "" {
				t.Log("the API key is not in the keyring or the environment")
				break
			}
			remote, err := llm.NewRemote(cfg.Remote.URL, key)
			if err != nil {
				t.Fatal(err)
			}
			ran = true
			model := cfg.Search.RemoteEmbeddingModel
			t.Run("remote/"+model, func(t *testing.T) { calibrate(t, remote.Embedder(model)) })
		}
	}
	if !ran {
		t.Skip("set IDXR_LIVE_OLLAMA=1 or IDXR_LIVE_REMOTE=1, with an embedding model configured, to calibrate against a real model")
	}
}
