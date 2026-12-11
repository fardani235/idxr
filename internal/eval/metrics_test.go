package eval

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"idxr/internal/ask"
	"idxr/internal/llm"
	"idxr/internal/search"
)

// The two modes of a run, as the baseline and the result name them.
const (
	modeDeterministic = "deterministic"
	modeLive          = "live"
)

// The metrics, as the baseline and the result name them.
const (
	metricRecall6   = "recall_at_6"
	metricRecall20  = "recall_at_20"
	metricMRR       = "mrr"
	metricPrecision = "citation_precision"
	metricRefusal   = "refusal_correctness"
)

// metricNames is every metric, in the order they are reported.
var metricNames = []string{metricRecall6, metricRecall20, metricMRR, metricPrecision, metricRefusal}

// observation is what one question produced, as the metrics need it.
type observation struct {
	// Retrieved are the paths of the passages the search returned, in rank
	// order: the ones in the prompt, then the ones the token budget left out.
	Retrieved []string
	// Cited are the paths of the sources the answer cites, one per cited
	// source.
	Cited []string
	// Answered says a model produced answer text.
	Answered bool
}

// questionResult is one question in the result file.
type questionResult struct {
	ID         string `json:"id"`
	Answerable bool   `json:"answerable"`
	// Outcome is how the question ended, and SearchMode the retrieval that
	// ran.
	Outcome    string `json:"outcome"`
	SearchMode string `json:"search_mode"`
	// Retrieved and Cited are as in observation. Sources counts the passages
	// in the prompt, and UnsupportedMarker says a marker that named no source
	// was removed from the answer.
	Retrieved         []string `json:"retrieved"`
	Sources           int      `json:"sources"`
	Cited             []string `json:"cited"`
	UnsupportedMarker bool     `json:"unsupported_marker,omitempty"`
	// The four figures of an answerable question, and Refused for one with
	// no answer. The other group is absent.
	RecallAt6         *float64 `json:"recall_at_6,omitempty"`
	RecallAt20        *float64 `json:"recall_at_20,omitempty"`
	ReciprocalRank    *float64 `json:"reciprocal_rank,omitempty"`
	CitationPrecision *float64 `json:"citation_precision,omitempty"`
	Refused           *bool    `json:"refused,omitempty"`
}

// recallAt is the share of the judged paths found in the first k retrieved.
func recallAt(judged, retrieved []string, k int) float64 {
	if len(judged) == 0 {
		return 0
	}
	first := map[string]bool{}
	for _, p := range retrieved[:min(k, len(retrieved))] {
		first[p] = true
	}
	found := 0
	for _, p := range judged {
		if first[p] {
			found++
		}
	}
	return float64(found) / float64(len(judged))
}

// reciprocalRank is one over the rank of the first retrieved passage whose
// path is judged, or 0 when there is none in the first k.
func reciprocalRank(judged, retrieved []string, k int) float64 {
	for i, p := range retrieved[:min(k, len(retrieved))] {
		for _, j := range judged {
			if p == j {
				return 1 / float64(i+1)
			}
		}
	}
	return 0
}

// citationPrecision is the share of the cited sources whose path is judged,
// or 0 when nothing is cited.
func citationPrecision(judged, cited []string) float64 {
	if len(cited) == 0 {
		return 0
	}
	ok := 0
	for _, p := range cited {
		for _, j := range judged {
			if p == j {
				ok++
				break
			}
		}
	}
	return float64(ok) / float64(len(cited))
}

// refused says whether a question with no answer ended correctly. In the
// deterministic mode that is no passage and no answer. In the live mode
// meaning-based search may return a passage and the model may say the notes
// do not cover it, so the test is that the answer cites nothing.
func refused(o observation, mode string) bool {
	if mode == modeLive {
		return len(o.Cited) == 0
	}
	return len(o.Retrieved) == 0 && len(o.Cited) == 0 && !o.Answered
}

// score fills the figures of one question from what it produced.
func score(q judgment, o observation, mode string) questionResult {
	r := questionResult{
		ID: q.ID, Answerable: q.Answerable,
		Retrieved: append([]string{}, o.Retrieved...),
		Cited:     append([]string{}, o.Cited...),
	}
	if !q.Answerable {
		ok := refused(o, mode)
		r.Refused = &ok
		return r
	}
	r6, r20 := recallAt(q.Paths, o.Retrieved, 6), recallAt(q.Paths, o.Retrieved, recallDepth)
	rr := reciprocalRank(q.Paths, o.Retrieved, recallDepth)
	cp := citationPrecision(q.Paths, o.Cited)
	r.RecallAt6, r.RecallAt20, r.ReciprocalRank, r.CitationPrecision = &r6, &r20, &rr, &cp
	return r
}

// round6 rounds a metric to six decimals, which is how it is written.
func round6(v float64) float64 { return math.Round(v*1e6) / 1e6 }

// aggregate averages the figures: the four retrieval and citation metrics
// over the answerable questions, and refusal correctness over the others. A
// question contributes its 0, never a missing value; a group with no question
// has the metric 0.
func aggregate(results []questionResult) map[string]float64 {
	sum := map[string]float64{}
	answerable, unanswerable := 0, 0
	for _, r := range results {
		if !r.Answerable {
			unanswerable++
			if r.Refused != nil && *r.Refused {
				sum[metricRefusal]++
			}
			continue
		}
		answerable++
		for name, v := range map[string]*float64{
			metricRecall6: r.RecallAt6, metricRecall20: r.RecallAt20,
			metricMRR: r.ReciprocalRank, metricPrecision: r.CitationPrecision,
		} {
			if v != nil {
				sum[name] += *v
			}
		}
	}
	out := map[string]float64{}
	for _, name := range metricNames {
		n := answerable
		if name == metricRefusal {
			n = unanswerable
		}
		if n > 0 {
			out[name] = round6(sum[name] / float64(n))
		} else {
			out[name] = 0
		}
	}
	return out
}

// sourceHeadRE matches the opening line of one numbered source in a prompt.
// A passage cannot write such a line: the prompt builder breaks the tag
// inside a passage, and an attribute holds no quote and no line break.
var sourceHeadRE = regexp.MustCompile(`(?m)^<source number="(\d+)" file="([^"\n]*)" location="[^"\n]*"(?: section="[^"\n]*")?>$`)

// promptSources returns the numbers and the file attributes of the sources in
// a prompt, in the order they appear.
func promptSources(messages []llm.Message) (numbers []int, files []string) {
	if len(messages) == 0 {
		return nil, nil
	}
	for _, m := range sourceHeadRE.FindAllStringSubmatch(messages[len(messages)-1].Content, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		numbers = append(numbers, n)
		files = append(files, m[2])
	}
	return numbers, files
}

// scriptedChat is the chat of the deterministic mode. It contacts nothing:
// it reads the numbered sources from the prompt and answers with reply, which
// by default cites every one of them.
type scriptedChat struct {
	// reply builds the answer from the source numbers of the prompt; nil
	// cites each of them.
	reply func(numbers []int) string

	mu      sync.Mutex
	prompts [][]llm.Message
}

func (c *scriptedChat) Model() string  { return "scripted" }
func (c *scriptedChat) Origin() string { return "local" }

// Budget is the fallback window. A zero budget would leave no room for a
// source, and every question would end before the chat is called.
func (c *scriptedChat) Budget() llm.Budget { return llm.NewBudget(llm.FallbackContextTokens) }

func (c *scriptedChat) Stream(ctx context.Context, messages []llm.Message, onToken func(string)) error {
	c.mu.Lock()
	c.prompts = append(c.prompts, append([]llm.Message{}, messages...))
	c.mu.Unlock()
	numbers, _ := promptSources(messages)
	text := citeAll(numbers)
	if c.reply != nil {
		text = c.reply(numbers)
	}
	// The answer arrives in pieces, as a model's does.
	for _, tok := range strings.SplitAfter(text, " ") {
		if err := ctx.Err(); err != nil {
			return err
		}
		onToken(tok)
	}
	return nil
}

// Prompts returns the prompts received so far.
func (c *scriptedChat) Prompts() [][]llm.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]llm.Message{}, c.prompts...)
}

// citeAll is an answer that cites every source it was given.
func citeAll(numbers []int) string {
	var b strings.Builder
	b.WriteString("The notes say this.")
	for _, n := range numbers {
		fmt.Fprintf(&b, " [%d]", n)
	}
	return b.String()
}

// outcomeName names how a question ended, for the result file.
func outcomeName(k ask.OutcomeKind) string {
	switch k {
	case ask.SearchFailed:
		return "search_failed"
	case ask.NoPassages:
		return "no_passages"
	case ask.NoModel:
		return "no_model"
	case ask.ModelFailed:
		return "model_failed"
	case ask.ModelEmpty:
		return "model_empty"
	case ask.Answered:
		return "answered"
	case ask.NoRoom:
		return "no_room"
	}
	return "unknown"
}

// asked is one question as the real service answered it.
type asked struct {
	Outcome ask.Outcome
	// Hits are the passages in the prompt, in prompt order: source n is
	// Hits[n-1]. Dropped are the ones the token budget left out. Together
	// they are the capped sources the search chose, at most six.
	Hits, Dropped []search.Hit
	// Candidates are the first passages the search found, in fused order,
	// before the caps: what recall and the reciprocal rank are measured on.
	Candidates []search.Hit
	Mode       search.Mode
}

// askOne asks one question through the real service, as the program wires
// it: the engine is the searcher and the section expander. A question that
// did not finish, because the search or the model failed or it ran out of
// time, is an error and not a figure.
func askOne(ctx context.Context, c *corpus, chat llm.Chat, question string, limit time.Duration) (asked, error) {
	qctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var a asked
	retrieved := false
	svc := ask.New(c.engine, chat, ask.Options{Expander: c.engine})
	a.Outcome = svc.Answer(qctx, ask.Request{Question: question}, func(e ask.Event) {
		if e.Kind == ask.Retrieved {
			retrieved = true
			a.Hits, a.Dropped, a.Mode = e.Result.Hits, e.Dropped, e.Result.Mode
			a.Candidates = e.Candidates
		}
	})
	out := a.Outcome
	switch {
	case out.Kind != ask.NoPassages && out.Kind != ask.Answered && out.Kind != ask.ModelEmpty:
		if out.Err != nil {
			return a, fmt.Errorf("ended as %s: %s", outcomeName(out.Kind), shown(out.Err.Error()))
		}
		return a, fmt.Errorf("ended as %s", outcomeName(out.Kind))
	case out.Err != nil:
		return a, fmt.Errorf("the answer was cut short: %s", shown(out.Err.Error()))
	case out.Stopped || out.TooLong:
		return a, errors.New("the answer was cut short")
	case !retrieved:
		return a, errors.New("no search result was reported")
	case len(a.Hits)+len(a.Dropped) > evalOptions.TopK:
		return a, fmt.Errorf("%d sources were returned; the limit is %d", len(a.Hits)+len(a.Dropped), evalOptions.TopK)
	case len(a.Candidates) > recallDepth:
		return a, fmt.Errorf("%d candidates were returned; the limit is %d", len(a.Candidates), recallDepth)
	case len(a.Candidates) < len(a.Hits)+len(a.Dropped):
		return a, fmt.Errorf("%d sources were chosen from %d candidates", len(a.Hits)+len(a.Dropped), len(a.Candidates))
	}
	for _, n := range out.Citations.Cited {
		if n < 1 || n > len(a.Hits) {
			return a, fmt.Errorf("citation %d names no source of the prompt", n)
		}
	}
	return a, nil
}

// observe turns an answered question into what the metrics read.
func (a asked) observe() observation {
	o := observation{Answered: strings.TrimSpace(a.Outcome.Text) != ""}
	for _, h := range a.Candidates {
		o.Retrieved = append(o.Retrieved, h.Path)
	}
	for _, n := range a.Outcome.Citations.Cited {
		o.Cited = append(o.Cited, a.Hits[n-1].Path)
	}
	return o
}

// runQuestions asks every judged question, in judgments order, and scores
// each. limit bounds one question.
func runQuestions(ctx context.Context, s *suite, chat llm.Chat, mode string, limit time.Duration) ([]questionResult, error) {
	results := make([]questionResult, 0, len(s.judgments.Questions))
	for _, q := range s.judgments.Questions {
		a, err := askOne(ctx, s.corpus, chat, q.Question, limit)
		if err != nil {
			return results, fmt.Errorf("question %s: %w", q.ID, err)
		}
		r := score(q, a.observe(), mode)
		r.Outcome, r.SearchMode = outcomeName(a.Outcome.Kind), string(a.Mode)
		r.Sources, r.UnsupportedMarker = len(a.Hits), a.Outcome.Citations.Unsupported
		results = append(results, r)
	}
	return results, nil
}
