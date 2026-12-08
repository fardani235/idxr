package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"idxr/internal/index"
	"idxr/internal/llm"
)

// The outcomes of a run, as the result file names them.
const (
	outcomePass    = "pass"
	outcomeFail    = "fail"
	outcomeUpdated = "updated"
	outcomeError   = "error"
)

// compareSlack absorbs the rounding of a written metric. A metric is written
// with six decimals, so a value can sit half a millionth under its own
// baseline; that is not a drop.
const compareSlack = 1e-6

// updateHint is the command an error names when the baseline has no entry to
// compare with.
const updateHint = "run make eval-update (with IDXR_EVAL_LIVE=1 for the live baseline)"

// liveModels names the models of a live run.
type liveModels struct {
	Chat      string `json:"chat"`
	Embedding string `json:"embedding"`
}

// baselineSet is the baseline of one mode: each metric and how far it may
// drop. Models is set for the live mode: the models it was measured with.
type baselineSet struct {
	Metrics   map[string]float64 `json:"metrics"`
	Tolerance map[string]float64 `json:"tolerance"`
	Models    *liveModels        `json:"models,omitempty"`
}

// defaultTolerance is the tolerance a first update writes. With 20 answerable
// questions one question moves a metric by 0.05, so 0.06 lets one question
// move and fails two; refusal has no room, because an unanswerable question
// that finds evidence is a broken judgment or a broken search. The live mode
// is less repeatable and gets twice the room, and one refusal in six.
func defaultTolerance(mode string) map[string]float64 {
	if mode == modeLive {
		return map[string]float64{metricRecall6: 0.12, metricRecall20: 0.12, metricMRR: 0.12, metricPrecision: 0.12, metricRefusal: 0.17}
	}
	return map[string]float64{metricRecall6: 0.06, metricRecall20: 0.06, metricMRR: 0.06, metricPrecision: 0.06, metricRefusal: 0}
}

// readBaselineFile reads baseline.json as its top-level objects.
func readBaselineFile(evalDir string) (map[string]json.RawMessage, error) {
	dir, err := os.OpenRoot(evalDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	data, err := readLimited(dir, "baseline.json", maxBaselineBytes)
	if err != nil {
		return nil, err
	}
	var file map[string]json.RawMessage
	if err := decodeStrict(data, &file); err != nil {
		return nil, fmt.Errorf("baseline.json: %w", err)
	}
	return file, nil
}

// readBaseline returns the baseline of mode. A missing file and a file
// without an object for the mode are errors: a run with nothing to compare
// with has not passed.
func readBaseline(evalDir, mode string) (baselineSet, error) {
	var set baselineSet
	file, err := readBaselineFile(evalDir)
	if errors.Is(err, fs.ErrNotExist) {
		return set, fmt.Errorf("baseline.json is missing; %s", updateHint)
	}
	if err != nil {
		return set, err
	}
	raw, ok := file[mode]
	if !ok || string(raw) == "null" {
		return set, fmt.Errorf("baseline.json has no %s object; %s", mode, updateHint)
	}
	if err := decodeStrict(raw, &set); err != nil {
		return set, fmt.Errorf("baseline.json: %s: %w", mode, err)
	}
	return set, nil
}

// metricDelta is one metric that moved against its baseline.
type metricDelta struct {
	Metric    string  `json:"metric"`
	Value     float64 `json:"value"`
	Baseline  float64 `json:"baseline"`
	Tolerance float64 `json:"tolerance"`
}

// compare checks every metric against the baseline: one that dropped beyond
// its tolerance is a failure, and one above the baseline an improvement. A
// metric with no baseline or no tolerance is an error that names it, as is a
// value outside 0..1 and a baseline entry for a metric that does not exist.
func compare(metrics map[string]float64, b baselineSet) (failures, improvements []metricDelta, err error) {
	known := map[string]bool{}
	for _, name := range metricNames {
		known[name] = true
		value, ok := metrics[name]
		if !ok {
			return nil, nil, fmt.Errorf("the run did not measure %s", name)
		}
		base, ok := b.Metrics[name]
		if !ok {
			return nil, nil, fmt.Errorf("the metric %s has no baseline entry; %s", name, updateHint)
		}
		tol, ok := b.Tolerance[name]
		if !ok {
			return nil, nil, fmt.Errorf("the metric %s has no tolerance entry; %s", name, updateHint)
		}
		if base < 0 || base > 1 || tol < 0 || tol > 1 {
			return nil, nil, fmt.Errorf("the baseline of %s is outside 0..1: %v with tolerance %v", name, base, tol)
		}
		if math.IsNaN(value) || value < 0 || value > 1 {
			return nil, nil, fmt.Errorf("the measured %s is outside 0..1: %v", name, value)
		}
		d := metricDelta{Metric: name, Value: value, Baseline: base, Tolerance: tol}
		switch {
		case value < base-tol-compareSlack:
			failures = append(failures, d)
		case value > base+compareSlack:
			improvements = append(improvements, d)
		}
	}
	for _, m := range []map[string]float64{b.Metrics, b.Tolerance} {
		names := make([]string, 0, len(m))
		for name := range m {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if !known[name] {
				return nil, nil, fmt.Errorf("the baseline names %q, which is not a metric; %s", shown(name), updateHint)
			}
		}
	}
	return failures, improvements, nil
}

// updateBaseline records metrics as the baseline of mode. It reads the whole
// file, replaces the object of that mode and no other, and writes the whole
// file; a file that does not exist yet is created. The tolerances the mode
// already has are kept, so a hand-set tolerance survives an update.
func updateBaseline(evalDir, mode string, metrics map[string]float64, models *liveModels) (baselineSet, error) {
	set := baselineSet{Metrics: map[string]float64{}, Tolerance: defaultTolerance(mode), Models: models}
	file, err := readBaselineFile(evalDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		file = map[string]json.RawMessage{}
	case err != nil:
		return set, err
	}
	if raw, ok := file[mode]; ok {
		var old baselineSet
		if err := decodeStrict(raw, &old); err == nil {
			for _, name := range metricNames {
				if tol, ok := old.Tolerance[name]; ok && tol >= 0 && tol <= 1 {
					set.Tolerance[name] = tol
				}
			}
		}
	}
	for _, name := range metricNames {
		value, ok := metrics[name]
		if !ok {
			return set, fmt.Errorf("the run did not measure %s", name)
		}
		set.Metrics[name] = round6(value)
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return set, err
	}
	file[mode] = raw
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return set, err
	}
	dir, err := os.OpenRoot(evalDir)
	if err != nil {
		return set, err
	}
	defer dir.Close()
	return set, writeFileAtomic(dir, "baseline.json", append(data, '\n'))
}

// artifact is the result file of one run.
type artifact struct {
	Mode string `json:"mode"`
	// Outcome is pass, fail, updated, or error; Error is set for error.
	Outcome string `json:"outcome"`
	Error   string `json:"error,omitempty"`
	// Metrics are what the run measured. Baseline and Tolerance are what it
	// was compared with, or what an update recorded.
	Metrics   map[string]float64 `json:"metrics"`
	Baseline  map[string]float64 `json:"baseline"`
	Tolerance map[string]float64 `json:"tolerance"`
	// Failures are the metrics that dropped beyond their tolerance, and
	// Improvements the ones above their baseline.
	Failures     []metricDelta `json:"failures"`
	Improvements []metricDelta `json:"improvements"`
	// Models are the models of a live run.
	Models *liveModels `json:"models,omitempty"`
	// Questions holds one entry per question, in judgments order.
	Questions []questionResult `json:"questions"`
}

// artifactName is the result file of a mode, under dist/ at the repository
// root. The live run has its own file, so asking for it never replaces the
// deterministic result.
func artifactName(mode string) string {
	if mode == modeLive {
		return "eval-live.json"
	}
	return "eval.json"
}

// writeArtifact writes the result under repoRoot/dist. The write goes through
// an os.Root on the repository, so a dist that is a link to somewhere else is
// refused, and a link at the file name is replaced, not followed.
func writeArtifact(repoRoot string, a artifact) error {
	// Empty lists and maps are written as such, not as null.
	if a.Metrics == nil {
		a.Metrics = map[string]float64{}
	}
	if a.Baseline == nil {
		a.Baseline = map[string]float64{}
	}
	if a.Tolerance == nil {
		a.Tolerance = map[string]float64{}
	}
	if a.Failures == nil {
		a.Failures = []metricDelta{}
	}
	if a.Improvements == nil {
		a.Improvements = []metricDelta{}
	}
	if a.Questions == nil {
		a.Questions = []questionResult{}
	}
	for i := range a.Questions {
		if a.Questions[i].Retrieved == nil {
			a.Questions[i].Retrieved = []string{}
		}
		if a.Questions[i].Cited == nil {
			a.Questions[i].Cited = []string{}
		}
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll("dist", 0o755); err != nil {
		return fmt.Errorf("write the result: %w", err)
	}
	if err := writeFileAtomic(root, filepath.Join("dist", artifactName(a.Mode)), append(data, '\n')); err != nil {
		return fmt.Errorf("write the result: %w", err)
	}
	return nil
}

// runConfig is one evaluation run.
type runConfig struct {
	Mode string
	// EvalDir holds notes/, judgments.json, and baseline.json. RepoRoot is
	// where dist/ is written, and WorkDir a temporary folder for the copy of
	// the notes and its index.
	EvalDir, RepoRoot, WorkDir string
	// Update records the metrics as the baseline of Mode instead of
	// comparing them.
	Update bool
	// Chat answers the questions. Embedder is nil for keyword-only
	// retrieval. Models names the two for a live run.
	Chat     llm.Chat
	Embedder index.Embedder
	Models   *liveModels
	// QuestionLimit bounds one question; zero is one minute.
	QuestionLimit time.Duration
}

// errRegression is the error of a run whose metric dropped beyond its
// tolerance.
var errRegression = errors.New("a metric dropped beyond its tolerance")

// evaluate runs the suite once: it reads the baseline, loads the corpus,
// asks every question, compares or records the metrics, and writes the
// result. The result is written whatever happens after the mode is known: a
// failed comparison and an error before any measurement still leave a file
// that says what happened. A baseline that is missing fails the run before
// anything is measured.
func evaluate(ctx context.Context, cfg runConfig) (art artifact, err error) {
	art = artifact{Mode: cfg.Mode, Models: cfg.Models}
	defer func() {
		if err != nil && !errors.Is(err, errRegression) {
			art.Outcome, art.Error = outcomeError, shown(err.Error())
		}
		if werr := writeArtifact(cfg.RepoRoot, art); werr != nil {
			err = errors.Join(err, werr)
		}
	}()
	if cfg.Mode != modeDeterministic && cfg.Mode != modeLive {
		return art, fmt.Errorf("unknown mode %q", shown(cfg.Mode))
	}
	limit := cfg.QuestionLimit
	if limit <= 0 {
		limit = time.Minute
	}

	var base baselineSet
	if !cfg.Update {
		if base, err = readBaseline(cfg.EvalDir, cfg.Mode); err != nil {
			return art, err
		}
		art.Baseline, art.Tolerance = base.Metrics, base.Tolerance
	}

	s, err := loadSuite(ctx, cfg.EvalDir, cfg.WorkDir, cfg.Embedder, nil)
	if err != nil {
		return art, err
	}
	defer s.corpus.Close()
	art.Questions, err = runQuestions(ctx, s, cfg.Chat, cfg.Mode, limit)
	if err != nil {
		return art, err
	}
	art.Metrics = aggregate(art.Questions)

	if cfg.Update {
		if base, err = updateBaseline(cfg.EvalDir, cfg.Mode, art.Metrics, cfg.Models); err != nil {
			return art, err
		}
		art.Baseline, art.Tolerance, art.Outcome = base.Metrics, base.Tolerance, outcomeUpdated
		return art, nil
	}
	art.Failures, art.Improvements, err = compare(art.Metrics, base)
	if err != nil {
		return art, err
	}
	if len(art.Failures) > 0 {
		art.Outcome = outcomeFail
		return art, fmt.Errorf("%w: %s", errRegression, describe(art.Failures))
	}
	art.Outcome = outcomePass
	return art, nil
}

// describe lists the moved metrics for a message.
func describe(deltas []metricDelta) string {
	text := ""
	for i, d := range deltas {
		if i > 0 {
			text += "; "
		}
		text += fmt.Sprintf("%s is %.4f, the baseline is %.4f with a tolerance of %.2f", d.Metric, d.Value, d.Baseline, d.Tolerance)
	}
	return text
}
