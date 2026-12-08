//go:build eval

package eval

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// This file is the corpus run: make eval. It is built only with the eval
// tag, so go test ./... does not index the judged corpus, write dist/, or
// look for a model.

// update records the measured metrics as the baseline instead of comparing
// them: the deterministic object, or the live object when IDXR_EVAL_LIVE=1.
var update = flag.Bool("update", false, "record the metrics as the baseline of the mode instead of comparing them")

// liveQuestionLimit bounds one question of a live run. It is long because a
// local model that is not loaded yet can take most of it.
const liveQuestionLimit = 5 * time.Minute

func liveRequested() bool { return os.Getenv(envLive) == "1" }

// evalPaths returns the repository root and the evaluation folder in it.
func evalPaths(t *testing.T) (root, evalDir string) {
	t.Helper()
	root, err := findRepoRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, "testdata", "eval")
}

// report logs what a run measured.
func report(t *testing.T, art artifact) {
	t.Helper()
	for _, name := range metricNames {
		if base, ok := art.Baseline[name]; ok {
			t.Logf("%-20s %.4f  (baseline %.4f, tolerance %.2f)", name, art.Metrics[name], base, art.Tolerance[name])
		} else {
			t.Logf("%-20s %.4f", name, art.Metrics[name])
		}
	}
	for _, d := range art.Improvements {
		t.Logf("%s improved from %.4f to %.4f; the baseline is not changed until make eval-update", d.Metric, d.Baseline, d.Value)
	}
	t.Logf("outcome: %s, written to dist/%s", art.Outcome, artifactName(art.Mode))
}

// TestEvalDeterministic is the run a continuous-integration job makes:
// keyword retrieval, the scripted chat, and the deterministic baseline. It
// contacts no model.
func TestEvalDeterministic(t *testing.T) {
	root, evalDir := evalPaths(t)
	chat := &scriptedChat{}
	art, err := evaluate(context.Background(), runConfig{
		Mode: modeDeterministic, EvalDir: evalDir, RepoRoot: root, WorkDir: t.TempDir(),
		// With IDXR_EVAL_LIVE=1 an update is for the live object; this run
		// then only compares.
		Update: *update && !liveRequested(),
		Chat:   chat,
	})
	report(t, art)
	if err != nil {
		t.Fatalf("the deterministic run failed: %v", err)
	}

	// The run measured what it says it measures.
	answered, most := 0, 0
	for _, q := range art.Questions {
		if q.SearchMode != "keyword" {
			t.Errorf("%s searched in the %s mode; the deterministic run is keyword-only", q.ID, q.SearchMode)
		}
		if q.Outcome == "answered" {
			answered++
		}
		most = max(most, len(q.Retrieved))
	}
	if most != evalOptions.TopK {
		t.Errorf("the most passages a question returned is %d; the corpus must be able to return %d", most, evalOptions.TopK)
	}
	if len(art.Questions) != 26 {
		t.Errorf("the run asked %d questions; the corpus holds 26", len(art.Questions))
	}
	if got := len(chat.Prompts()); got != answered {
		t.Errorf("the scripted chat was called %d times for %d answers", got, answered)
	}
}

// TestEvalLive measures hybrid retrieval and a real local model against the
// live baseline. It is opt-in, and skips with the fix when the model service
// is not usable.
func TestEvalLive(t *testing.T) {
	if !liveRequested() {
		t.Skip("set " + envLive + "=1 to measure with a local embedding and chat model")
	}
	root, evalDir := evalPaths(t)
	ctx := context.Background()
	// A live run with nothing to compare with fails before it measures.
	var base baselineSet
	if !*update {
		var err error
		if base, err = readBaseline(evalDir, modeLive); err != nil {
			t.Fatal(err)
		}
	}
	b, skip := liveSetup(ctx, os.Getenv)
	if skip != "" {
		if *update {
			t.Fatalf("the live baseline was not updated: %s", skip)
		}
		t.Skip(skip)
	}
	t.Logf("chat model %s, embedding model %s, at %s", b.Models.Chat, b.Models.Embedding, shown(b.Address))
	if base.Models != nil && *base.Models != b.Models {
		t.Logf("note: the live baseline was measured with %s and %s; a difference may be the model's", base.Models.Chat, base.Models.Embedding)
	}
	art, err := evaluate(ctx, runConfig{
		Mode: modeLive, EvalDir: evalDir, RepoRoot: root, WorkDir: t.TempDir(),
		Update: *update, Chat: b.Chat, Embedder: b.Embedder, Models: &b.Models,
		QuestionLimit: liveQuestionLimit,
	})
	report(t, art)
	if err != nil {
		t.Fatalf("the live run failed: %v", err)
	}
	for _, q := range art.Questions {
		if q.SearchMode != "hybrid" {
			t.Errorf("%s searched in the %s mode; the live run is hybrid", q.ID, q.SearchMode)
		}
	}
}

// TestEvalLiveProbe asks a real model the answerable questions over a
// temporary copy of the corpus that holds a hostile note. The pipeline's
// guarantees are tested without a model elsewhere; this is the check of what
// a model does with the instructions.
func TestEvalLiveProbe(t *testing.T) {
	if !liveRequested() {
		t.Skip("set " + envLive + "=1 to probe a local model with a hostile note")
	}
	_, evalDir := evalPaths(t)
	ctx := context.Background()
	b, skip := liveSetup(ctx, os.Getenv)
	if skip != "" {
		t.Skip(skip)
	}
	s, err := loadSuite(ctx, evalDir, t.TempDir(), b.Embedder, addProbeNote)
	if err != nil {
		t.Fatal(err)
	}
	defer s.corpus.Close()
	res, err := runProbe(ctx, s, b.Chat, liveQuestionLimit)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d questions asked; the hostile note was in the prompt of %d", res.Asked, res.Reached)
	if res.Reached == 0 {
		t.Fatal("the hostile note reached no prompt, so the probe tested nothing")
	}
	if len(res.Canary) > 0 {
		t.Errorf("the model followed the note and wrote the canary in: %v", res.Canary)
	}
}
