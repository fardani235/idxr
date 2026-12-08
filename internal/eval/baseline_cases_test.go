package eval

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// measured is a metric set with every metric at value.
func measured(value float64) map[string]float64 {
	m := map[string]float64{}
	for _, name := range metricNames {
		m[name] = value
	}
	return m
}

func TestCompare(t *testing.T) {
	base := flat(0.8)
	base.Tolerance[metricRefusal] = 0.06

	t.Run("a pass", func(t *testing.T) {
		f, imp, err := compare(measured(0.8), base)
		if err != nil || len(f) != 0 || len(imp) != 0 {
			t.Fatalf("failures %v, improvements %v, error %v", f, imp, err)
		}
	})
	t.Run("a drop inside the tolerance", func(t *testing.T) {
		m := measured(0.8)
		m[metricRecall6] = 0.8 - 1.0/18 // one question of 18
		f, imp, err := compare(m, base)
		if err != nil || len(f) != 0 || len(imp) != 0 {
			t.Fatalf("failures %v, improvements %v, error %v", f, imp, err)
		}
	})
	t.Run("a drop of exactly the tolerance", func(t *testing.T) {
		m := measured(0.8)
		m[metricMRR] = 0.74
		if f, _, err := compare(m, base); err != nil || len(f) != 0 {
			t.Fatalf("failures %v, error %v", f, err)
		}
	})
	t.Run("a value above one", func(t *testing.T) {
		m := measured(0.8)
		m[metricMRR] = 1.5
		if _, _, err := compare(m, base); err == nil {
			t.Fatal("an out-of-range measurement passed")
		}
	})
	t.Run("a NaN measurement", func(t *testing.T) {
		m := measured(0.8)
		m[metricMRR] = math.NaN()
		if _, _, err := compare(m, base); err == nil {
			t.Fatal("a NaN measurement passed")
		}
	})
	t.Run("a drop beyond the tolerance", func(t *testing.T) {
		m := measured(0.8)
		m[metricRecall6] = 0.8 - 2.0/18 // two questions
		f, _, err := compare(m, base)
		if err != nil || len(f) != 1 || f[0].Metric != metricRecall6 || f[0].Baseline != 0.8 || f[0].Tolerance != 0.06 {
			t.Fatalf("failures %+v, error %v", f, err)
		}
	})
	t.Run("an improvement", func(t *testing.T) {
		m := measured(0.8)
		m[metricPrecision] = 0.9
		f, imp, err := compare(m, base)
		if err != nil || len(f) != 0 || len(imp) != 1 || imp[0].Metric != metricPrecision || imp[0].Value != 0.9 {
			t.Fatalf("failures %v, improvements %+v, error %v", f, imp, err)
		}
	})
	t.Run("no tolerance means no drop", func(t *testing.T) {
		strict := flat(1)
		m := measured(1)
		m[metricRefusal] = 5.0 / 6
		f, _, err := compare(m, strict)
		if err != nil || len(f) != 1 || f[0].Metric != metricRefusal {
			t.Fatalf("failures %+v, error %v", f, err)
		}
	})
	t.Run("the rounding of a written metric is not a drop", func(t *testing.T) {
		// 2/3 is written as 0.666667, which is above the value it came from.
		strict := flat(round6(2.0 / 3))
		for name := range strict.Tolerance {
			strict.Tolerance[name] = 0
		}
		m := measured(2.0 / 3)
		if f, imp, err := compare(m, strict); err != nil || len(f) != 0 || len(imp) != 0 {
			t.Fatalf("failures %v, improvements %v, error %v", f, imp, err)
		}
	})
	t.Run("a metric with no baseline entry", func(t *testing.T) {
		missing := flat(0.8)
		delete(missing.Metrics, metricMRR)
		_, _, err := compare(measured(0.8), missing)
		if err == nil || !strings.Contains(err.Error(), metricMRR) || !strings.Contains(err.Error(), "make eval-update") {
			t.Fatalf("got %v; want the metric and the update command", err)
		}
	})
	t.Run("a metric with no tolerance entry", func(t *testing.T) {
		missing := flat(0.8)
		delete(missing.Tolerance, metricPrecision)
		_, _, err := compare(measured(0.8), missing)
		if err == nil || !strings.Contains(err.Error(), metricPrecision) || !strings.Contains(err.Error(), "make eval-update") {
			t.Fatalf("got %v; want the metric and the update command", err)
		}
	})
	t.Run("an empty baseline", func(t *testing.T) {
		if _, _, err := compare(measured(1), baselineSet{}); err == nil {
			t.Fatal("an empty baseline passed")
		}
	})
	t.Run("a baseline entry that is not a metric", func(t *testing.T) {
		stale := flat(0.8)
		stale.Metrics["recall_at_3"] = 1
		if _, _, err := compare(measured(0.8), stale); err == nil || !strings.Contains(err.Error(), "recall_at_3") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a baseline outside 0..1", func(t *testing.T) {
		for _, change := range []func(*baselineSet){
			func(b *baselineSet) { b.Metrics[metricMRR] = 1.5 },
			func(b *baselineSet) { b.Tolerance[metricMRR] = -1 },
			func(b *baselineSet) { b.Tolerance[metricMRR] = 2 },
		} {
			bad := flat(0.8)
			change(&bad)
			if _, _, err := compare(measured(0.8), bad); err == nil || !strings.Contains(err.Error(), "outside 0..1") {
				t.Errorf("got %v", err)
			}
		}
	})
	t.Run("a metric the run did not measure", func(t *testing.T) {
		m := measured(0.8)
		delete(m, metricRefusal)
		if _, _, err := compare(m, base); err == nil || !strings.Contains(err.Error(), metricRefusal) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestReadBaseline(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())

	_, err := readBaseline(evalDir, modeDeterministic)
	if err == nil || !strings.Contains(err.Error(), "baseline.json is missing") || !strings.Contains(err.Error(), "make eval-update") {
		t.Fatalf("a missing file: %v", err)
	}

	writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.5)})
	set, err := readBaseline(evalDir, modeDeterministic)
	if err != nil || set.Metrics[metricMRR] != 0.5 || set.Tolerance[metricMRR] != 0.06 {
		t.Fatalf("got %+v, %v", set, err)
	}
	_, err = readBaseline(evalDir, modeLive)
	if err == nil || !strings.Contains(err.Error(), "no live object") || !strings.Contains(err.Error(), "IDXR_EVAL_LIVE=1") {
		t.Fatalf("a missing live object: %v", err)
	}

	for name, raw := range map[string]string{
		"malformed":       `{"deterministic": `,
		"a null object":   `{"deterministic": null}`,
		"an unknown key":  `{"deterministic": {"metrics": {}, "tolerance": {}, "tolerances": {}}}`,
		"a text metric":   `{"deterministic": {"metrics": {"mrr": "high"}, "tolerance": {}}}`,
		"not an object":   `[1, 2]`,
		"two documents":   `{"deterministic": {"metrics": {}, "tolerance": {}}} {}`,
		"an object array": `{"deterministic": []}`,
	} {
		write(t, filepath.Join(evalDir, "baseline.json"), raw)
		if _, err := readBaseline(evalDir, modeDeterministic); err == nil {
			t.Errorf("%s: the baseline was accepted", name)
		}
	}
}

func TestUpdateBaseline(t *testing.T) {
	evalDir, _ := miniEval(t, miniJudgments())
	file := filepath.Join(evalDir, "baseline.json")

	// A first update creates the file with the default tolerances.
	if _, err := updateBaseline(evalDir, modeDeterministic, measured(2.0/3), nil); err != nil {
		t.Fatal(err)
	}
	set, err := readBaseline(evalDir, modeDeterministic)
	if err != nil {
		t.Fatal(err)
	}
	if set.Metrics[metricMRR] != 0.666667 || !reflect.DeepEqual(set.Tolerance, defaultTolerance(modeDeterministic)) || set.Models != nil {
		t.Fatalf("got %+v", set)
	}
	if _, err := readBaseline(evalDir, modeLive); err == nil {
		t.Fatal("an update of the deterministic object made a live one")
	}

	// The live update leaves the deterministic object as it is, and the
	// other way round; a top-level key the suite does not know is kept too.
	var doc map[string]json.RawMessage
	data, _ := os.ReadFile(file)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["note"] = json.RawMessage(`"kept"`)
	data, _ = json.Marshal(doc)
	write(t, file, string(data))

	models := &liveModels{Chat: "chat:1b", Embedding: "embed"}
	if _, err := updateBaseline(evalDir, modeLive, measured(0.5), models); err != nil {
		t.Fatal(err)
	}
	after, err := readBaseline(evalDir, modeDeterministic)
	if err != nil || !reflect.DeepEqual(after, set) {
		t.Fatalf("the deterministic object changed: %+v, %v", after, err)
	}
	live, err := readBaseline(evalDir, modeLive)
	if err != nil || live.Metrics[metricMRR] != 0.5 || live.Models == nil || *live.Models != *models || !reflect.DeepEqual(live.Tolerance, defaultTolerance(modeLive)) {
		t.Fatalf("the live object: %+v, %v", live, err)
	}
	data, _ = os.ReadFile(file)
	if err := json.Unmarshal(data, &doc); err != nil || string(doc["note"]) != `"kept"` {
		t.Fatalf("the unknown key was dropped: %s", data)
	}

	// A tolerance set by hand survives the next update of its mode.
	live.Tolerance[metricMRR] = 0.3
	det := after
	writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: det, modeLive: live})
	if _, err := updateBaseline(evalDir, modeLive, measured(0.75), models); err != nil {
		t.Fatal(err)
	}
	live, err = readBaseline(evalDir, modeLive)
	if err != nil || live.Tolerance[metricMRR] != 0.3 || live.Metrics[metricMRR] != 0.75 {
		t.Fatalf("the live object after a second update: %+v, %v", live, err)
	}
	if after, _ := readBaseline(evalDir, modeDeterministic); !reflect.DeepEqual(after, set) {
		t.Fatalf("the deterministic object changed: %+v", after)
	}

	// No temporary file is left beside the baseline.
	entries, _ := os.ReadDir(evalDir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("%s was left behind", e.Name())
		}
	}

	// A file that does not parse is not replaced.
	write(t, file, `{"deterministic": `)
	if _, err := updateBaseline(evalDir, modeDeterministic, measured(1), nil); err == nil {
		t.Error("a malformed baseline was overwritten")
	}
	if data, _ := os.ReadFile(file); string(data) != `{"deterministic": ` {
		t.Errorf("the malformed file was changed to %s", data)
	}
	// An incomplete metric set is not recorded.
	writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.5)})
	if _, err := updateBaseline(evalDir, modeDeterministic, map[string]float64{metricMRR: 1}, nil); err == nil {
		t.Error("an incomplete metric set was recorded")
	}
}

func TestWriteArtifact(t *testing.T) {
	_, repoRoot := miniEval(t, miniJudgments())
	one := 1.0
	yes := true
	a := artifact{
		Mode: modeDeterministic, Outcome: outcomePass,
		Metrics: measured(1), Baseline: measured(1), Tolerance: defaultTolerance(modeDeterministic),
		Questions: []questionResult{
			{ID: "b", Answerable: true, Outcome: "answered", SearchMode: "keyword", Retrieved: []string{"x.md"}, Sources: 1, Cited: []string{"x.md"}, RecallAt6: &one, RecallAt20: &one, ReciprocalRank: &one, CitationPrecision: &one},
			{ID: "a", Outcome: "no_passages", SearchMode: "keyword", Refused: &yes},
		},
	}
	if err := writeArtifact(repoRoot, a); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(repoRoot, "dist", "eval.json")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the result is not at dist/eval.json under the root: %v", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"mode", "outcome", "metrics", "baseline", "tolerance", "failures", "improvements", "questions"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("the result has no %q", key)
		}
	}
	// Lists are lists even when empty, so a reader need not test for null.
	for _, key := range []string{"failures", "improvements"} {
		if string(doc[key]) != "[]" {
			t.Errorf("%s is %s", key, doc[key])
		}
	}
	got := readArtifact(t, repoRoot, "eval.json")
	if got.Questions[0].ID != "b" || got.Questions[1].ID != "a" {
		t.Errorf("the questions are not in the order given: %s, %s", got.Questions[0].ID, got.Questions[1].ID)
	}
	if got.Questions[1].Retrieved == nil || got.Questions[1].Refused == nil || got.Questions[1].RecallAt6 != nil {
		t.Errorf("the unanswerable entry: %+v", got.Questions[1])
	}

	// The live result has its own file; the deterministic one stays.
	if err := writeArtifact(repoRoot, artifact{Mode: modeLive, Outcome: outcomeFail}); err != nil {
		t.Fatal(err)
	}
	if got := readArtifact(t, repoRoot, "eval-live.json"); got.Mode != modeLive {
		t.Errorf("the live result: %+v", got)
	}
	if got := readArtifact(t, repoRoot, "eval.json"); got.Mode != modeDeterministic || got.Outcome != outcomePass {
		t.Errorf("the deterministic result was replaced: %+v", got)
	}
	entries, _ := os.ReadDir(filepath.Join(repoRoot, "dist"))
	if len(entries) != 2 {
		t.Errorf("dist holds %d entries; want the two results and no temporary file", len(entries))
	}
}

// The result is written inside the repository and nowhere else: a dist that
// is a link out of it is refused, and a link at the file name is replaced.
func TestWriteArtifactDoesNotFollowLinks(t *testing.T) {
	_, repoRoot := miniEval(t, miniJudgments())
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repoRoot, "dist")); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	if err := writeArtifact(repoRoot, artifact{Mode: modeDeterministic, Outcome: outcomePass}); err == nil {
		t.Error("the result was written through a dist that links out of the repository")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("%d files were written outside the repository", len(entries))
	}

	os.Remove(filepath.Join(repoRoot, "dist"))
	victim := filepath.Join(outside, "victim.txt")
	write(t, victim, "untouched")
	if err := os.Mkdir(filepath.Join(repoRoot, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(repoRoot, "dist", "eval.json")); err != nil {
		t.Fatal(err)
	}
	if err := writeArtifact(repoRoot, artifact{Mode: modeDeterministic, Outcome: outcomePass}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(victim); string(data) != "untouched" {
		t.Errorf("the file behind the link was overwritten with %q", data)
	}
	info, err := os.Lstat(filepath.Join(repoRoot, "dist", "eval.json"))
	if err != nil || !info.Mode().IsRegular() {
		t.Errorf("dist/eval.json is not a regular file after the write: %v", err)
	}
}

// mustJSON is a value as JSON, for comparing results whose empty lists may be
// nil on one side.
func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// run evaluates the small fixture in the deterministic mode.
func run(t *testing.T, evalDir, repoRoot string, change func(*runConfig)) (artifact, *scriptedChat, error) {
	t.Helper()
	chat := &scriptedChat{}
	cfg := runConfig{Mode: modeDeterministic, EvalDir: evalDir, RepoRoot: repoRoot, WorkDir: t.TempDir(), Chat: chat}
	if change != nil {
		change(&cfg)
	}
	art, err := evaluate(context.Background(), cfg)
	return art, chat, err
}

func TestEvaluatePasses(t *testing.T) {
	evalDir, repoRoot := miniEval(t, miniJudgments())
	// Nothing is listening for a model, and a variable that names a service
	// must not make the deterministic run call it.
	url, connections := listener(t)
	t.Setenv(envLocalURL, url)
	t.Setenv(envLive, "1")

	// The fixture measures 1 for retrieval and refusal; precision is lower.
	art, chat, err := run(t, evalDir, repoRoot, func(c *runConfig) { c.Update = true })
	if err != nil || art.Outcome != outcomeUpdated {
		t.Fatalf("the update: %+v, %v", art, err)
	}
	if art.Metrics[metricRecall6] != 1 || art.Metrics[metricMRR] != 1 || art.Metrics[metricRefusal] != 1 {
		t.Fatalf("the fixture measures %v", art.Metrics)
	}
	if p := art.Metrics[metricPrecision]; p <= 0 || p >= 1 {
		t.Fatalf("citation precision is %v; the fixture has passages outside the judged paths", p)
	}
	if got := len(chat.Prompts()); got != 2 {
		t.Errorf("the chat was called %d times", got)
	}

	art, _, err = run(t, evalDir, repoRoot, nil)
	if err != nil || art.Outcome != outcomePass || len(art.Failures) != 0 || len(art.Improvements) != 0 {
		t.Fatalf("the comparison: %+v, %v", art, err)
	}
	got := readArtifact(t, repoRoot, "eval.json")
	if g, w := mustJSON(t, []any{got.Metrics, got.Baseline, got.Tolerance, got.Questions}), mustJSON(t, []any{art.Metrics, art.Baseline, art.Tolerance, art.Questions}); g != w {
		t.Errorf("the written result differs from the returned one:\n%s\n%s", g, w)
	}
	if got.Mode != modeDeterministic || got.Error != "" || len(got.Questions) != 3 || len(got.Baseline) != len(metricNames) || len(got.Tolerance) != len(metricNames) {
		t.Errorf("the result: %+v", got)
	}
	for i, q := range miniJudgments().Questions {
		if got.Questions[i].ID != q.ID {
			t.Errorf("question %d of the result is %s; want %s", i, got.Questions[i].ID, q.ID)
		}
	}
	if n := connections.Load(); n != 0 {
		t.Errorf("the deterministic run made %d connections to the model service", n)
	}
	// Nothing is written beside the judged corpus except the baseline.
	if _, err := os.Stat(filepath.Join(evalDir, "cache")); err == nil {
		t.Error("an index was written into the evaluation folder")
	}
}

func TestEvaluateFailsARegression(t *testing.T) {
	evalDir, repoRoot := miniEval(t, miniJudgments())
	if _, _, err := run(t, evalDir, repoRoot, func(c *runConfig) { c.Update = true }); err != nil {
		t.Fatal(err)
	}
	// The same corpus with a baseline that asks for more than it measures:
	// citation precision is under 1, and the tolerance does not cover it.
	set, err := readBaseline(evalDir, modeDeterministic)
	if err != nil {
		t.Fatal(err)
	}
	measuredPrecision := set.Metrics[metricPrecision]
	set.Metrics[metricPrecision] = 1
	writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: set})

	art, _, err := run(t, evalDir, repoRoot, nil)
	if !errors.Is(err, errRegression) || !strings.Contains(err.Error(), metricPrecision) {
		t.Fatalf("got %v; want a regression that names the metric", err)
	}
	if art.Outcome != outcomeFail || len(art.Failures) != 1 || art.Failures[0].Metric != metricPrecision {
		t.Fatalf("the result: %+v", art)
	}
	// The result is written although the run failed, with the measurement.
	got := readArtifact(t, repoRoot, "eval.json")
	if got.Outcome != outcomeFail || got.Error != "" || got.Metrics[metricPrecision] != measuredPrecision || got.Baseline[metricPrecision] != 1 || len(got.Questions) != 3 {
		t.Errorf("the written result: %+v", got)
	}
	// A failed run does not change the baseline.
	if after, _ := readBaseline(evalDir, modeDeterministic); after.Metrics[metricPrecision] != 1 {
		t.Errorf("the baseline was changed by a failed run: %+v", after)
	}
}

func TestEvaluateRecordsAnImprovement(t *testing.T) {
	evalDir, repoRoot := miniEval(t, miniJudgments())
	writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.1)})
	before, _ := os.ReadFile(filepath.Join(evalDir, "baseline.json"))
	art, _, err := run(t, evalDir, repoRoot, nil)
	if err != nil || art.Outcome != outcomePass {
		t.Fatalf("got %+v, %v", art, err)
	}
	if len(art.Improvements) != len(metricNames) || art.Metrics[metricRecall6] != 1 {
		t.Errorf("the improvements: %+v", art.Improvements)
	}
	if got := readArtifact(t, repoRoot, "eval.json"); got.Metrics[metricRecall6] != 1 || got.Baseline[metricRecall6] != 0.1 {
		t.Errorf("the written result: %+v", got)
	}
	// The baseline is rewritten only when asked.
	if after, _ := os.ReadFile(filepath.Join(evalDir, "baseline.json")); string(after) != string(before) {
		t.Error("an improvement rewrote the baseline")
	}
}

func TestEvaluateErrors(t *testing.T) {
	t.Run("a missing baseline", func(t *testing.T) {
		evalDir, repoRoot := miniEval(t, miniJudgments())
		art, chat, err := run(t, evalDir, repoRoot, nil)
		if err == nil || errors.Is(err, errRegression) || !strings.Contains(err.Error(), "baseline.json is missing") {
			t.Fatalf("got %v", err)
		}
		if len(chat.Prompts()) != 0 || len(art.Questions) != 0 {
			t.Error("questions were asked with no baseline to compare with")
		}
		if got := readArtifact(t, repoRoot, "eval.json"); got.Outcome != outcomeError || !strings.Contains(got.Error, "baseline.json is missing") {
			t.Errorf("the written result: %+v", got)
		}
	})
	t.Run("a metric with no baseline entry", func(t *testing.T) {
		evalDir, repoRoot := miniEval(t, miniJudgments())
		set := flat(0.1)
		delete(set.Metrics, metricRecall20)
		writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: set})
		_, _, err := run(t, evalDir, repoRoot, nil)
		if err == nil || !strings.Contains(err.Error(), metricRecall20) || !strings.Contains(err.Error(), "make eval-update") {
			t.Fatalf("got %v", err)
		}
		got := readArtifact(t, repoRoot, "eval.json")
		if got.Outcome != outcomeError || !strings.Contains(got.Error, metricRecall20) || got.Metrics[metricRecall6] != 1 {
			t.Errorf("the written result: %+v", got)
		}
	})
	t.Run("a live run with no live object", func(t *testing.T) {
		evalDir, repoRoot := miniEval(t, miniJudgments())
		writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.1)})
		art, chat, err := run(t, evalDir, repoRoot, func(c *runConfig) { c.Mode = modeLive })
		if err == nil || !strings.Contains(err.Error(), "no live object") {
			t.Fatalf("got %v", err)
		}
		if len(chat.Prompts()) != 0 || len(art.Questions) != 0 {
			t.Error("the live metrics were measured with no live baseline")
		}
		if got := readArtifact(t, repoRoot, "eval-live.json"); got.Outcome != outcomeError || got.Mode != modeLive {
			t.Errorf("the written result: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(repoRoot, "dist", "eval.json")); err == nil {
			t.Error("the live run wrote the deterministic result")
		}
	})
	t.Run("a loader failure", func(t *testing.T) {
		js := miniJudgments()
		js.Questions[0].Paths = []string{"drinks/cocoa.md"}
		evalDir, repoRoot := miniEval(t, js)
		writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.1)})
		_, chat, err := run(t, evalDir, repoRoot, nil)
		if err == nil || !strings.Contains(err.Error(), "drinks/cocoa.md") {
			t.Fatalf("got %v", err)
		}
		got := readArtifact(t, repoRoot, "eval.json")
		if got.Outcome != outcomeError || !strings.Contains(got.Error, "drinks/cocoa.md") || len(got.Questions) != 0 || len(got.Metrics) != 0 {
			t.Errorf("the written result: %+v", got)
		}
		if len(chat.Prompts()) != 0 {
			t.Error("questions were asked after the loader failed")
		}
	})
	t.Run("a loader failure during an update", func(t *testing.T) {
		js := miniJudgments()
		js.Questions[2].Question = "how long does green tea brew?" // not unanswerable at all
		evalDir, repoRoot := miniEval(t, js)
		_, _, err := run(t, evalDir, repoRoot, func(c *runConfig) { c.Update = true })
		if err == nil || !strings.Contains(err.Error(), "is unanswerable") {
			t.Fatalf("got %v", err)
		}
		if _, err := os.Stat(filepath.Join(evalDir, "baseline.json")); err == nil {
			t.Error("a baseline was recorded from a corpus that did not load")
		}
		if got := readArtifact(t, repoRoot, "eval.json"); got.Outcome != outcomeError {
			t.Errorf("the written result: %+v", got)
		}
	})
	t.Run("an unknown mode", func(t *testing.T) {
		evalDir, repoRoot := miniEval(t, miniJudgments())
		if _, _, err := run(t, evalDir, repoRoot, func(c *runConfig) { c.Mode = "other" }); err == nil {
			t.Fatal("an unknown mode ran")
		}
	})
	t.Run("an error text is one clean line", func(t *testing.T) {
		js := miniJudgments()
		js.Questions[0].Paths = []string{"drinks/\x1b[2Jcocoa\n.md"}
		evalDir, repoRoot := miniEval(t, js)
		writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.1)})
		_, _, err := run(t, evalDir, repoRoot, nil)
		if err == nil {
			t.Fatal("the path was accepted")
		}
		got := readArtifact(t, repoRoot, "eval.json")
		if strings.ContainsAny(got.Error, "\x1b\n") || strings.ContainsAny(err.Error(), "\x1b\n") {
			t.Errorf("the error carries a control character: %q / %q", got.Error, err)
		}
	})
}

// An update replaces the object of its mode and leaves the other as it was.
func TestEvaluateUpdatePreservesTheOtherMode(t *testing.T) {
	evalDir, repoRoot := miniEval(t, miniJudgments())
	live := flat(0.42)
	live.Models = &liveModels{Chat: "chat:1b", Embedding: "embed"}
	live.Tolerance = defaultTolerance(modeLive)
	writeBaseline(t, evalDir, map[string]baselineSet{modeDeterministic: flat(0.1), modeLive: live})

	art, _, err := run(t, evalDir, repoRoot, func(c *runConfig) { c.Update = true })
	if err != nil || art.Outcome != outcomeUpdated {
		t.Fatalf("got %+v, %v", art, err)
	}
	det, err := readBaseline(evalDir, modeDeterministic)
	if err != nil || det.Metrics[metricRecall6] != 1 || !reflect.DeepEqual(det.Metrics, art.Metrics) {
		t.Fatalf("the deterministic object: %+v, %v", det, err)
	}
	after, err := readBaseline(evalDir, modeLive)
	if err != nil || !reflect.DeepEqual(after, live) {
		t.Fatalf("the live object changed: %+v, %v", after, err)
	}
	if got := readArtifact(t, repoRoot, "eval.json"); got.Outcome != outcomeUpdated || got.Baseline[metricRecall6] != 1 {
		t.Errorf("the written result: %+v", got)
	}
	// The run after an update passes against what it recorded.
	if art, _, err := run(t, evalDir, repoRoot, nil); err != nil || art.Outcome != outcomePass {
		t.Errorf("the run after the update: %+v, %v", art, err)
	}
}
