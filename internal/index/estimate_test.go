package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// --- 3.4: the sentence ---

func TestEmbedPlanSentence(t *testing.T) {
	for _, c := range []struct {
		name string
		plan EmbedPlan
		want string
	}{
		{"remote with a price and a rate",
			EmbedPlan{Passages: 1234, Tokens: 456789, Seconds: 130, CostUSD: 0.00913578, PricePerMillion: 0.02, Remote: true},
			"Embedding 1,234 passages: about 456,789 tokens, about 2m 10s, about $0.0091."},
		{"local says no cost",
			EmbedPlan{Passages: 1234, Tokens: 456789, Seconds: 130},
			"Embedding 1,234 passages: about 456,789 tokens, about 2m 10s, no cost."},
		{"remote without a price names no cost",
			EmbedPlan{Passages: 1234, Tokens: 456789, Seconds: 130, Remote: true},
			"Embedding 1,234 passages: about 456,789 tokens, about 2m 10s."},
		{"no rate",
			EmbedPlan{Passages: 1234, Tokens: 456789, CostUSD: 0.00913578, PricePerMillion: 0.02, Remote: true},
			"Embedding 1,234 passages: about 456,789 tokens, time unknown, about $0.0091."},
		{"no rate and no price",
			EmbedPlan{Passages: 48210, Tokens: 9655400, Remote: true},
			"Embedding 48,210 passages: about 9,655,400 tokens, time unknown."},
		{"local, nothing known",
			EmbedPlan{Passages: 2, Tokens: 61},
			"Embedding 2 passages: about 61 tokens, time unknown, no cost."},
		{"one passage",
			EmbedPlan{Passages: 1, Tokens: 12},
			"Embedding 1 passage: about 12 tokens, time unknown, no cost."},
		{"the README example",
			EmbedPlan{Passages: 48210, Tokens: 9655400, Seconds: 5040, CostUSD: 0.193108, PricePerMillion: 0.02, Remote: true},
			"Embedding 48,210 passages: about 9,655,400 tokens, about 1h 24m, about $0.19."},
		// A price that is set while the backend is local is not a cost.
		{"local ignores a price",
			EmbedPlan{Passages: 3, Tokens: 90, CostUSD: 5, PricePerMillion: 0.02},
			"Embedding 3 passages: about 90 tokens, time unknown, no cost."},
		// A cost that applies and came out as nothing is still not "$0.00".
		{"a cost too small to hold",
			EmbedPlan{Passages: 3, Tokens: 90, PricePerMillion: 5e-324, Remote: true},
			"Embedding 3 passages: about 90 tokens, time unknown, less than $0.0001."},
	} {
		if got := c.plan.Sentence(); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// The sentence is one line of printable ASCII whatever the numbers are.
	for _, p := range []EmbedPlan{
		{Passages: math.MaxInt, Tokens: math.MaxInt, Seconds: math.MaxFloat64, CostUSD: math.MaxFloat64, PricePerMillion: 1, Remote: true},
		{Passages: -1, Tokens: -1, Seconds: math.Inf(1), CostUSD: math.Inf(1), PricePerMillion: 1, Remote: true},
		{Passages: 1, Tokens: 1, Seconds: math.NaN(), CostUSD: math.NaN(), PricePerMillion: math.NaN(), Remote: true},
	} {
		s := p.Sentence()
		if len(s) == 0 || len(s) > 400 {
			t.Errorf("%+v: %d bytes", p, len(s))
		}
		for _, r := range s {
			if r < ' ' || r > '~' {
				t.Errorf("%+v: %q holds %q", p, s, r)
			}
		}
	}
}

func TestPlanCostFormats(t *testing.T) {
	for _, c := range []struct {
		usd  float64
		want string
	}{
		// From one cent: two decimals.
		{0.01, "about $0.01"},
		{0.19, "about $0.19"},
		{0.193108, "about $0.19"},
		{0.196, "about $0.20"},
		{0.999, "about $1.00"},
		{12.345678, "about $12.35"},
		{1234.5, "about $1,234.50"},
		{1234567.891, "about $1,234,567.89"},
		// Below one cent: four.
		{0.0099, "about $0.0099"},
		{0.009136, "about $0.0091"},
		{0.0001, "about $0.0001"},
		{0.00015, "about $0.0001"},
		{0.00016, "about $0.0002"},
		// Smaller and not nothing.
		{0.00009999, "less than $0.0001"},
		{0.000001, "less than $0.0001"},
		{5e-324, "less than $0.0001"},
		{0, "less than $0.0001"},
	} {
		if got := planCost(c.usd); got != c.want {
			t.Errorf("%v: %q, want %q", c.usd, got, c.want)
		}
	}
	// No cost that applies is ever written as nothing.
	for _, usd := range []float64{1e-12, 0.00004, 0.004, 0.0049, 0.005} {
		if got := planCost(usd); got == "about $0.00" || got == "about $0.0000" {
			t.Errorf("%v is written as %q", usd, got)
		}
	}
}

func TestPlanDurationFormats(t *testing.T) {
	for _, c := range []struct {
		seconds float64
		want    string
	}{
		{0.001, "1s"}, // a known time is never none
		{0.4, "1s"},
		{1, "1s"},
		{40, "40s"},
		{59.4, "59s"},
		{59.6, "1m"},
		{60, "1m"},
		{130, "2m 10s"},
		{3599, "59m 59s"},
		{3600, "1h"},
		{3720, "1h 2m"},
		{3749, "1h 2m"},
		{5040, "1h 24m"},
		{86399, "1d"}, // rounds to 24 hours
		{86400, "1d"},
		{100000, "1d 4h"},
		{273600, "3d 4h"},
		{maxPlanSeconds, "36500d"},
		{math.MaxFloat64, "36500d"},
		{math.Inf(1), "36500d"},
		{math.NaN(), "36500d"},
	} {
		if got := planDuration(c.seconds); got != c.want {
			t.Errorf("%v: %q, want %q", c.seconds, got, c.want)
		}
	}
}

// --- 2.1: the pending text ---

// pendingTexts is what PendingText visits.
func pendingTexts(t *testing.T, s *Store) []string {
	t.Helper()
	var out []string
	if err := s.PendingText(context.Background(), func(text string) error {
		out = append(out, text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// tokensOf is the conservative count of texts, as the estimate sums it.
func tokensOf(texts []string) int {
	n := 0
	for _, text := range texts {
		n += llm.Estimate(text)
	}
	return n
}

func TestPendingText(t *testing.T) {
	ix, _ := manyNotes(t, 40, note)
	// The backend takes one batch and then fails: 32 chunks have a vector.
	ix.Embedder = &llmtest.Embedder{FailAfter: 1}
	sum := mustRun(t, ix)
	if sum.Embedded != 32 || sum.EmbedError == "" {
		t.Fatalf("%+v", sum)
	}

	// Only the chunks without a vector, in id order.
	rows, err := ix.Store.db.Query(`SELECT c.id, c.text, EXISTS(SELECT 1 FROM vectors v WHERE v.chunk_id = c.id) FROM chunks c ORDER BY c.id`)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for rows.Next() {
		var id int64
		var text string
		var has bool
		if err := rows.Scan(&id, &text, &has); err != nil {
			t.Fatal(err)
		}
		if !has {
			want = append(want, text)
		}
	}
	rows.Close()
	got := pendingTexts(t, ix.Store)
	if len(got) != 8 || strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("visited %d texts, want %d:\n%q\n%q", len(got), len(want), got, want)
	}
	// They are the texts the next batch would send, in the same order.
	_, next, err := ix.pending(context.Background(), maxEmbedBatch)
	if err != nil || strings.Join(next, "\x00") != strings.Join(got, "\x00") {
		t.Fatalf("the next batch differs: %v", err)
	}

	// A cancelled context stops the scan where it is.
	ctx, cancel := context.WithCancel(context.Background())
	visited := 0
	err = ix.Store.PendingText(ctx, func(string) error {
		visited++
		if visited == 3 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || visited != 3 {
		t.Fatalf("visited %d, %v", visited, err)
	}
	// One that is already over visits nothing.
	visited = 0
	if err := ix.Store.PendingText(ctx, func(string) error { visited++; return nil }); !errors.Is(err, context.Canceled) || visited != 0 {
		t.Fatalf("visited %d, %v", visited, err)
	}
	// An error from the visitor ends the scan and is returned.
	stop := errors.New("enough")
	visited = 0
	if err := ix.Store.PendingText(context.Background(), func(string) error { visited++; return stop }); !errors.Is(err, stop) || visited != 1 {
		t.Fatalf("visited %d, %v", visited, err)
	}
	// The scan leaves the index usable: the next statement runs.
	if c := countRows(t, ix.Store); c.Chunks != 40 || c.Vectors != 32 {
		t.Fatalf("%+v", c)
	}

	// With every chunk embedded there is nothing to visit.
	ix.Embedder = &llmtest.Embedder{}
	if sum := mustRun(t, ix); sum.Embedded != 8 {
		t.Fatalf("%+v", sum)
	}
	if got := pendingTexts(t, ix.Store); len(got) != 0 {
		t.Fatalf("visited %d texts of a complete index", len(got))
	}
}

// --- 2.3: the rate record ---

func storedRate(t *testing.T, s *Store) (embedRate, string) {
	t.Helper()
	raw, err := s.Meta(MetaEmbeddingRate)
	if err != nil {
		t.Fatal(err)
	}
	var r embedRate
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
	}
	return r, raw
}

func TestEmbeddingRateRecord(t *testing.T) {
	ix := newIndexer(t, t.TempDir())
	s := ix.Store
	if got := s.embeddingRate("m", "local"); got != 0 {
		t.Fatalf("a new index has the rate %v", got)
	}
	// Round trip, in the form the design names.
	if err := s.setEmbeddingRate(embedRate{Model: "nomic-embed-text", Backend: "local", PerSecond: 9.5}); err != nil {
		t.Fatal(err)
	}
	if _, raw := storedRate(t, s); raw != `{"model":"nomic-embed-text","backend":"local","per_second":9.5}` {
		t.Fatalf("stored %s", raw)
	}
	if got := s.embeddingRate("nomic-embed-text", "local"); got != 9.5 {
		t.Fatalf("read %v", got)
	}
	// Used only when both the model and the backend match.
	for _, other := range [][2]string{
		{"other-model", "local"}, {"nomic-embed-text", "remote api.example.com"}, {"", ""},
		{"nomic-embed-text ", "local"}, {"NOMIC-EMBED-TEXT", "local"},
	} {
		if got := s.embeddingRate(other[0], other[1]); got != 0 {
			t.Errorf("%q: the rate %v of another model or backend was used", other, got)
		}
	}

	// A value that is not a rate is ignored, whatever it is. The index is a
	// file; nothing in it is trusted to be what this program wrote.
	for _, raw := range []string{
		"{", "null", "[]", `"fast"`, "9.5", "true",
		`{"model":"m","backend":"b"}`,
		`{"model":"m","backend":"b","per_second":0}`,
		`{"model":"m","backend":"b","per_second":-3}`,
		`{"model":"m","backend":"b","per_second":"9.5"}`,
		`{"model":"m","backend":"b","per_second":1e999}`,
		`{"model":"m","backend":"b","per_second":NaN}`,
		`{"model":"m","backend":"b","per_second":Infinity}`,
		`{"model":7,"backend":"b","per_second":9.5}`,
		`{"model":"m","backend":"b","per_second":9.5}` + strings.Repeat(" ", maxRateBytes),
		"\x00\xff\x1b[2J",
	} {
		if err := s.SetMeta(MetaEmbeddingRate, raw); err != nil {
			t.Fatal(err)
		}
		if got := s.embeddingRate("m", "b"); got != 0 {
			t.Errorf("%.60q was read as the rate %v", raw, got)
		}
	}
	// Unknown keys are not a reason to refuse it: a later build may add one.
	if err := s.SetMeta(MetaEmbeddingRate, `{"model":"m","backend":"b","per_second":2,"batches":7}`); err != nil {
		t.Fatal(err)
	}
	if got := s.embeddingRate("m", "b"); got != 2 {
		t.Fatalf("read %v", got)
	}

	// A rate that is not a measurement is not written.
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := s.setEmbeddingRate(embedRate{Model: "m", Backend: "b", PerSecond: bad}); err == nil {
			t.Errorf("the rate %v was recorded", bad)
		}
	}
	if err := s.setEmbeddingRate(embedRate{Model: strings.Repeat("m", maxRateBytes), Backend: "b", PerSecond: 1}); err == nil {
		t.Error("a name longer than the record was written")
	}
	if got := s.embeddingRate("m", "b"); got != 2 {
		t.Fatalf("a refused write changed the record: %v", got)
	}
}

// --- 2.2, 2.3: the indexer ---

// slowEmbedder takes a moment for each call, so a run has a pace to measure.
type slowEmbedder struct {
	llmtest.Embedder
	wait time.Duration
}

func (e *slowEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	time.Sleep(e.wait)
	return e.Embedder.Embed(ctx, texts)
}

// embedEvents collects the "embed" progress events of a run.
func embedEvents(ix *Indexer) *[]Progress {
	var seen []Progress
	ix.OnProgress = func(p Progress) {
		if p.Phase == "embed" {
			seen = append(seen, p)
		} else if p.Plan != nil {
			panic("a " + p.Phase + " event carries an embedding plan")
		}
	}
	return &seen
}

func TestEmbedPlanForANewCorpusAResumeAndAModelChange(t *testing.T) {
	ix, dir := manyNotes(t, 40, note)
	embedder := &slowEmbedder{wait: 5 * time.Millisecond}
	ix.Embedder = embedder
	// A price is set, and the backend is local: no cost applies.
	ix.EmbeddingPricePerMillion = 0.02

	// The first event comes before the first request, with the whole plan.
	var callsAtFirst, tokensAtFirst int
	var seen []Progress
	ix.OnProgress = func(p Progress) {
		if p.Phase != "embed" {
			return
		}
		if len(seen) == 0 {
			callsAtFirst, _ = embedder.Counts()
			tokensAtFirst = tokensOf(pendingTexts(t, ix.Store))
		}
		seen = append(seen, p)
	}
	sum := mustRun(t, ix)
	if sum.Embedded != 40 || sum.EmbedError != "" || sum.Warning != "" {
		t.Fatalf("%+v", sum)
	}
	plan := sum.EmbedPlan
	if plan == nil {
		t.Fatal("the run has no plan")
	}
	if want := (EmbedPlan{Passages: 40, Tokens: tokensAtFirst}); *plan != want || tokensAtFirst < 40 {
		t.Fatalf("plan %+v, want %+v", *plan, want)
	}
	if got := plan.Sentence(); got != fmt.Sprintf("Embedding 40 passages: about %s tokens, time unknown, no cost.", grouped(int64(tokensAtFirst))) {
		t.Fatalf("%q", got)
	}
	if len(seen) != 3 || seen[0].Done != 0 || seen[0].Total != 40 || callsAtFirst != 0 {
		t.Fatalf("%d events, first %+v after %d requests", len(seen), seen[0], callsAtFirst)
	}
	for i, p := range seen {
		if p.Plan != plan || p.Total != plan.Passages {
			t.Fatalf("event %d carries %+v", i, p)
		}
	}
	if last := seen[len(seen)-1]; last.Done != 40 {
		t.Fatalf("last event %+v", last)
	}

	// The run recorded its pace, with the model and the backend. Two
	// requests of 5 ms each are in it, so it is not above 40 in 10 ms.
	rate, raw := storedRate(t, ix.Store)
	if rate.Model != "fake-embed" || rate.Backend != "fake" || !(rate.PerSecond > 0) || rate.PerSecond > 4000 {
		t.Fatalf("recorded %s", raw)
	}

	// Nothing to embed: no plan, on the summary or on the event, and the
	// recorded rate is as it was.
	events := embedEvents(ix)
	sum = mustRun(t, ix)
	if sum.EmbedPlan != nil || sum.Embedded != 0 || len(*events) != 1 || (*events)[0].Plan != nil || (*events)[0].Total != 0 {
		t.Fatalf("plan %+v, events %+v", sum.EmbedPlan, *events)
	}
	if _, again := storedRate(t, ix.Store); again != raw {
		t.Fatalf("a run that embedded nothing changed the rate: %s", again)
	}

	// Ten more notes: the estimate counts them only, and now states a time
	// from the recorded rate.
	for i := 100; i < 110; i++ {
		write(t, dir, fmt.Sprintf("more-%d.md", i), note(i))
	}
	if err := ix.Store.setEmbeddingRate(embedRate{Model: "fake-embed", Backend: "fake", PerSecond: 4}); err != nil {
		t.Fatal(err)
	}
	events = embedEvents(ix)
	sum = mustRun(t, ix)
	plan = sum.EmbedPlan
	if plan == nil || plan.Passages != 10 || plan.Seconds != 2.5 || plan.CostUSD != 0 || plan.PricePerMillion != 0 || plan.Remote {
		t.Fatalf("plan %+v", plan)
	}
	if !strings.Contains(plan.Sentence(), "Embedding 10 passages: ") || !strings.HasSuffix(plan.Sentence(), ", about 3s, no cost.") {
		t.Fatalf("%q", plan.Sentence())
	}
	if (*events)[0].Plan != plan || (*events)[0].Done != 0 || (*events)[0].Total != 10 {
		t.Fatalf("first event %+v", (*events)[0])
	}
	// The run replaced the rate with the one it measured.
	if rate, raw = storedRate(t, ix.Store); rate.PerSecond == 4 || !(rate.PerSecond > 0) {
		t.Fatalf("recorded %s", raw)
	}

	// The model changes. The old vectors are discarded first, so the
	// estimate counts the whole corpus; and the rate on record is of the
	// other model, so the time is unknown.
	other := &slowEmbedder{Embedder: llmtest.Embedder{Name: "other-embed"}, wait: time.Millisecond}
	ix.Embedder = other
	var vectorsAtFirst int
	var rateAtFirst embedRate
	seen = nil
	ix.OnProgress = func(p Progress) {
		if p.Phase != "embed" {
			return
		}
		if len(seen) == 0 {
			vectorsAtFirst = countRows(t, ix.Store).Vectors
			rateAtFirst, _ = storedRate(t, ix.Store)
			tokensAtFirst = tokensOf(pendingTexts(t, ix.Store))
		}
		seen = append(seen, p)
	}
	sum = mustRun(t, ix)
	plan = sum.EmbedPlan
	if plan == nil || plan.Passages != 50 || plan.Tokens != tokensAtFirst || plan.Seconds != 0 || sum.Embedded != 50 {
		t.Fatalf("plan %+v, embedded %d", plan, sum.Embedded)
	}
	if vectorsAtFirst != 0 || rateAtFirst.Model != "fake-embed" {
		t.Fatalf("at the estimate: %d vectors, rate of %q", vectorsAtFirst, rateAtFirst.Model)
	}
	if !strings.Contains(plan.Sentence(), "time unknown") {
		t.Fatalf("%q", plan.Sentence())
	}
	// Now the new model has run once, and the next estimate has a time.
	if rate, raw = storedRate(t, ix.Store); rate.Model != "other-embed" || !(rate.PerSecond > 0) {
		t.Fatalf("recorded %s", raw)
	}
	write(t, dir, "last.md", note(999))
	if sum = mustRun(t, ix); sum.EmbedPlan == nil || sum.EmbedPlan.Passages != 1 || !(sum.EmbedPlan.Seconds > 0) {
		t.Fatalf("plan %+v", sum.EmbedPlan)
	}
	// A run of one passage is too short to measure: the rate stays.
	if _, again := storedRate(t, ix.Store); again != raw {
		t.Fatalf("a short run replaced the rate: %s", again)
	}
}

// A run that stops part way keeps what it stored, and the next run estimates
// and sends only the rest. Neither the failed run nor a short one replaces
// the recorded rate; the resumed run of at least 8 passages does.
func TestEmbedPlanAndRateAcrossAFailedRun(t *testing.T) {
	ix, _ := manyNotes(t, 40, note)
	before := embedRate{Model: "fake-embed", Backend: "fake", PerSecond: 0.5}
	if err := ix.Store.setEmbeddingRate(before); err != nil {
		t.Fatal(err)
	}
	_, beforeRaw := storedRate(t, ix.Store)

	// The first batch fails: nothing is embedded, the plan was still made.
	ix.Embedder = &llmtest.Embedder{FailAfter: -1}
	sum := mustRun(t, ix)
	if sum.Embedded != 0 || sum.EmbedError == "" || sum.EmbedPlan == nil || sum.EmbedPlan.Passages != 40 || sum.EmbedPlan.Seconds != 80 {
		t.Fatalf("%+v, plan %+v", sum, sum.EmbedPlan)
	}
	if _, raw := storedRate(t, ix.Store); raw != beforeRaw {
		t.Fatalf("a failed run replaced the rate: %s", raw)
	}

	// The backend takes one batch and fails: 32 are stored.
	ix.Embedder = &llmtest.Embedder{FailAfter: 1}
	sum = mustRun(t, ix)
	if sum.Embedded != 32 || sum.EmbedError == "" || sum.EmbedPlan.Passages != 40 {
		t.Fatalf("%+v, plan %+v", sum, sum.EmbedPlan)
	}
	if _, raw := storedRate(t, ix.Store); raw != beforeRaw {
		t.Fatalf("a run whose backend failed part way replaced the rate: %s", raw)
	}

	// The resumed run counts the rest, and only the rest is sent.
	rest := tokensOf(pendingTexts(t, ix.Store))
	embedder := &slowEmbedder{wait: 2 * time.Millisecond}
	ix.Embedder = embedder
	sum = mustRun(t, ix)
	if sum.Embedded != 8 || sum.EmbedError != "" {
		t.Fatalf("%+v", sum)
	}
	if want := (EmbedPlan{Passages: 8, Tokens: rest, Seconds: 16}); *sum.EmbedPlan != want {
		t.Fatalf("plan %+v, want %+v", *sum.EmbedPlan, want)
	}
	if calls, texts := embedder.Counts(); calls != 1 || texts != 8 {
		t.Fatalf("%d requests with %d texts", calls, texts)
	}
	// Eight passages are enough to record the pace of this run.
	rate, raw := storedRate(t, ix.Store)
	if raw == beforeRaw || rate.Model != "fake-embed" || !(rate.PerSecond > 0) || rate.PerSecond > 8/0.002 {
		t.Fatalf("recorded %s", raw)
	}
}

func TestShortRunRecordsNoRate(t *testing.T) {
	ix, _ := manyNotes(t, minRatePassages-1, note)
	ix.Embedder = &slowEmbedder{wait: time.Millisecond}
	sum := mustRun(t, ix)
	if sum.Embedded != minRatePassages-1 || sum.EmbedPlan == nil || sum.Warning != "" {
		t.Fatalf("%+v", sum)
	}
	if _, raw := storedRate(t, ix.Store); raw != "" {
		t.Fatalf("a run of %d passages recorded %s", sum.Embedded, raw)
	}
	// One more passage, in a run of its own, is as short.
	ix2, _ := manyNotes(t, minRatePassages, note)
	ix2.Embedder = &slowEmbedder{wait: time.Millisecond}
	if sum := mustRun(t, ix2); sum.Embedded != minRatePassages {
		t.Fatalf("%+v", sum)
	}
	if rate, raw := storedRate(t, ix2.Store); !(rate.PerSecond > 0) {
		t.Fatalf("a run of %d passages recorded %q", minRatePassages, raw)
	}
}

func TestInterruptedRunKeepsTheRateAndThePlan(t *testing.T) {
	ix, _ := manyNotes(t, 70, note)
	ix.Embedder = &llmtest.Embedder{}
	before := embedRate{Model: "fake-embed", Backend: "fake", PerSecond: 7}
	if err := ix.Store.setEmbeddingRate(before); err != nil {
		t.Fatal(err)
	}
	_, beforeRaw := storedRate(t, ix.Store)

	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "embed" && p.Done >= 32 {
			cancel()
		}
	}
	sum, err := ix.Run(ctx)
	if !errors.Is(err, context.Canceled) || !sum.Cancelled || sum.Embedded != 32 {
		t.Fatalf("%v, %+v", err, sum)
	}
	// What the run set out to do is still on the summary.
	if sum.EmbedPlan == nil || sum.EmbedPlan.Passages != 70 || sum.EmbedPlan.Seconds != 10 {
		t.Fatalf("plan %+v", sum.EmbedPlan)
	}
	if _, raw := storedRate(t, ix.Store); raw != beforeRaw {
		t.Fatalf("an interrupted run replaced the rate: %s", raw)
	}
	// The next run counts what remains.
	ix.OnProgress = nil
	if sum := mustRun(t, ix); sum.EmbedPlan == nil || sum.EmbedPlan.Passages != 38 || sum.Embedded != 38 {
		t.Fatalf("%+v, plan %+v", sum, sum.EmbedPlan)
	}

	// An interruption before the estimate is made sends nothing.
	ix3, _ := manyNotes(t, 20, note)
	embedder := &llmtest.Embedder{}
	ix3.Embedder = embedder
	ctx, cancel = context.WithCancel(context.Background())
	ix3.OnProgress = func(p Progress) {
		if p.Phase == "files" && p.Done == p.Total && p.Total > 0 {
			cancel()
		}
	}
	sum, err = ix3.Run(ctx)
	if calls, _ := embedder.Counts(); !errors.Is(err, context.Canceled) || !sum.Cancelled || calls != 0 || sum.EmbedPlan != nil {
		t.Fatalf("%v, %d requests, %+v", err, calls, sum)
	}
}

// An interruption during the token scan leaves no plan and sends nothing.
func TestInterruptedWhileEstimating(t *testing.T) {
	ix, _ := manyNotes(t, 20, note)
	embedder := &llmtest.Embedder{}
	ix.Embedder = embedder
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ix.Store.pendingStep = func() error {
		cancel()
		return nil
	}
	sum, err := ix.Run(ctx)
	if calls, _ := embedder.Counts(); !errors.Is(err, context.Canceled) || !sum.Cancelled || calls != 0 || sum.EmbedPlan != nil {
		t.Fatalf("%v, %d requests, %+v", err, calls, sum)
	}
}

// A rate that cannot be written is a warning. The run is complete.
func TestFailedRateWriteIsAWarning(t *testing.T) {
	ix, _ := manyNotes(t, 12, note)
	ix.Embedder = &slowEmbedder{wait: time.Millisecond}
	ix.Store.rateWriteErr = errors.New("database or disk is full\x1b[2J")
	sum, err := ix.Run(context.Background())
	if err != nil || sum.Cancelled || sum.EmbedError != "" || sum.Embedded != 12 {
		t.Fatalf("%v, %+v", err, sum)
	}
	if !strings.Contains(sum.Warning, "the embedding rate could not be recorded") || !strings.Contains(sum.Warning, "disk is full") ||
		strings.ContainsRune(sum.Warning, 0x1b) {
		t.Fatalf("warning %q", sum.Warning)
	}
	if c := countRows(t, ix.Store); c.Vectors != 12 {
		t.Fatalf("%+v", c)
	}
	if _, raw := storedRate(t, ix.Store); raw != "" {
		t.Fatalf("recorded %s", raw)
	}
	// The next run has nothing to embed and nothing to warn about.
	if sum := mustRun(t, ix); sum.Warning != "" || sum.EmbedPlan != nil {
		t.Fatalf("%+v", sum)
	}
	// A run too short to record does not try, and so does not warn.
	short, _ := manyNotes(t, 3, note)
	short.Store.rateWriteErr = errors.New("no")
	if sum := mustRun(t, short); sum.Warning != "" || sum.Embedded != 3 {
		t.Fatalf("%+v", sum)
	}
}

// The cost applies to a remote backend with a price, and to nothing else.
func TestEmbedPlanCost(t *testing.T) {
	plan := func(remote bool, price float64) (EmbedPlan, int) {
		t.Helper()
		ix, _ := manyNotes(t, 9, note)
		ix.RemoteEmbeddings, ix.EmbeddingPricePerMillion = remote, price
		// A remote backend is named with its host: the word alone is never
		// its name, so the plan cannot take the rule from it.
		if remote {
			ix.Embedder = &llmtest.Embedder{Kind: "remote api.example.com"}
		} else {
			ix.Embedder = &llmtest.Embedder{Kind: "local"}
		}
		var tokens int
		ix.OnProgress = func(p Progress) {
			if p.Phase == "embed" && p.Done == 0 {
				tokens = tokensOf(pendingTexts(t, ix.Store))
			}
		}
		sum := mustRun(t, ix)
		if sum.EmbedPlan == nil || sum.EmbedPlan.Passages != 9 || sum.EmbedPlan.Tokens != tokens || tokens == 0 {
			t.Fatalf("plan %+v, %d tokens", sum.EmbedPlan, tokens)
		}
		return *sum.EmbedPlan, tokens
	}

	// Remote with a price: tokens * price / 1,000,000.
	p, tokens := plan(true, 0.02)
	if want := float64(tokens) * 0.02 / 1_000_000; !p.Remote || p.PricePerMillion != 0.02 || p.CostUSD != want || !p.Priced() {
		t.Fatalf("%+v, want the cost %v", p, want)
	}
	if !strings.Contains(p.Sentence(), "$") || strings.Contains(p.Sentence(), "no cost") {
		t.Fatalf("%q", p.Sentence())
	}
	// Remote without a price: remote, and no cost or price.
	p, _ = plan(true, 0)
	if !p.Remote || p.PricePerMillion != 0 || p.CostUSD != 0 || p.Priced() {
		t.Fatalf("%+v", p)
	}
	if s := p.Sentence(); strings.Contains(s, "$") || strings.Contains(s, "cost") {
		t.Fatalf("%q", s)
	}
	// Local with the same price: the price is not repeated, so no reader
	// can compute a cost the sentence says does not exist.
	p, _ = plan(false, 0.02)
	if p.Remote || p.PricePerMillion != 0 || p.CostUSD != 0 || p.Priced() {
		t.Fatalf("%+v", p)
	}
	if !strings.HasSuffix(p.Sentence(), ", no cost.") {
		t.Fatalf("%q", p.Sentence())
	}
	// A price that is not a number above zero is no price, wherever the
	// indexer got it from.
	for _, bad := range []float64{-0.02, math.NaN(), math.Inf(1), math.Inf(-1), maxPlanPrice + 1, 1e306, math.MaxFloat64} {
		if p, _ = plan(true, bad); p.PricePerMillion != 0 || p.CostUSD != 0 {
			t.Errorf("price %v: %+v", bad, p)
		}
	}
	// The largest accepted price still states a cost that can be written; a
	// price above the bound is refused above.
	p, _ = plan(true, maxPlanPrice)
	if !p.Priced() || math.IsInf(p.CostUSD, 0) || math.IsNaN(p.CostUSD) {
		t.Fatalf("%+v", p)
	}
	if _, err := json.Marshal(p); err != nil {
		t.Fatal(err)
	}
}

// What the index records as a rate is not trusted: a value that is not a
// rate, or one that gives a time no run could take, leaves the time unknown
// and the run as it would have been.
func TestEmbedPlanWithAHostileRate(t *testing.T) {
	for _, raw := range []string{
		"{", "\x1b]0;owned\x07",
		`{"model":"fake-embed","backend":"fake","per_second":-1}`,
		`{"model":"fake-embed","backend":"fake","per_second":1e-300}`,
		`{"model":"fake-embed","backend":"fake","per_second":5e-324}`,
		`{"model":"fake-embed","backend":"fake","per_second":1e999}`,
	} {
		ix, _ := manyNotes(t, 9, note)
		if err := ix.Store.SetMeta(MetaEmbeddingRate, raw); err != nil {
			t.Fatal(err)
		}
		ix.Embedder = &slowEmbedder{wait: time.Millisecond}
		sum := mustRun(t, ix)
		p := sum.EmbedPlan
		if p == nil || p.Seconds != 0 || sum.Embedded != 9 || sum.EmbedError != "" || sum.Warning != "" {
			t.Fatalf("%.50q: plan %+v, %+v", raw, p, sum)
		}
		if _, err := json.Marshal(p); err != nil {
			t.Fatalf("%.50q: %v", raw, err)
		}
		if !strings.Contains(p.Sentence(), "time unknown") {
			t.Fatalf("%.50q: %q", raw, p.Sentence())
		}
		// The completed run replaces it with a real one.
		if rate, stored := storedRate(t, ix.Store); !rate.usable() || rate.Model != "fake-embed" {
			t.Fatalf("%.50q was not replaced: %s", raw, stored)
		}
	}
	// A very fast rate gives a very short time, which is still known.
	ix, _ := manyNotes(t, 9, note)
	if err := ix.Store.setEmbeddingRate(embedRate{Model: "fake-embed", Backend: "fake", PerSecond: 1e300}); err != nil {
		t.Fatal(err)
	}
	ix.Embedder = &llmtest.Embedder{}
	if p := mustRun(t, ix).EmbedPlan; p == nil || p.Seconds != 0.001 || !strings.Contains(p.Sentence(), "about 1s") {
		t.Fatalf("plan %+v", p)
	}
}

// The estimate changes nothing that is stored: no schema version, no table,
// and only the one meta key.
func TestEstimateAddsOnlyAMetaKey(t *testing.T) {
	ix, _ := manyNotes(t, 10, note)
	ix.Embedder = &slowEmbedder{wait: time.Millisecond}
	mustRun(t, ix)
	if v, err := ix.Store.Meta(MetaSchemaVersion); err != nil || v != currentVersion() {
		t.Fatalf("schema version %q, %v", v, err)
	}
	if _, raw := storedRate(t, ix.Store); raw == "" {
		t.Fatal("no rate was recorded")
	}
	// Reopening the index reads the rate back.
	if got := ix.Store.embeddingRate("fake-embed", "fake"); !(got > 0) {
		t.Fatalf("read %v", got)
	}
}

// A damaged index can hold vectors whose chunk is gone. The difference of
// the two table sizes is then too small, or negative, while passages are
// still sent. The estimate counts what the batches will fetch, so nothing is
// sent that it did not name.
func TestEmbedPlanCountsWhatIsSentInADamagedIndex(t *testing.T) {
	for _, orphans := range []int{9, 10, 25} {
		ix, _ := manyNotes(t, 10, note)
		ix.Embedder = nil
		mustRun(t, ix) // ten chunks, no vectors
		embedder := &llmtest.Embedder{}
		ix.Embedder = embedder
		// The model on record is the embedder's, so the run discards nothing.
		for _, kv := range [][2]string{{MetaEmbeddingModel, embedder.Model()}, {MetaEmbeddingBackend, embedder.Backend()}, {MetaEmbeddingDims, "256"}} {
			if err := ix.Store.SetMeta(kv[0], kv[1]); err != nil {
				t.Fatal(err)
			}
		}
		ctx := context.Background()
		conn, err := ix.Store.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < orphans; i++ {
			if _, err := conn.ExecContext(ctx, `INSERT INTO vectors(chunk_id, dims, scale, blob) VALUES (?, 256, 1, ?)`,
				1_000_000+i, make([]byte, 256)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if st, err := ix.Store.Embedding(); err != nil || st.Chunks-st.Vectors != 10-orphans {
			t.Fatalf("%+v, %v", st, err)
		}

		want := tokensOf(pendingTexts(t, ix.Store))
		events := embedEvents(ix)
		sum, err := ix.Run(ctx)
		if err != nil || sum.Embedded != 10 {
			t.Fatalf("%d orphans: %v, %+v", orphans, err, sum)
		}
		if p := sum.EmbedPlan; p == nil || p.Passages != 10 || p.Tokens != want {
			t.Fatalf("%d orphans: plan %+v, want 10 passages of %d tokens", orphans, p, want)
		}
		for i, p := range *events {
			if p.Plan != sum.EmbedPlan || p.Total != 10 || p.Done > p.Total {
				t.Fatalf("%d orphans: event %d is %+v", orphans, i, p)
			}
		}
		if _, texts := embedder.Counts(); texts != 10 {
			t.Fatalf("%d orphans: %d texts sent", orphans, texts)
		}
	}
}

// A recorded rate that is too long is not loaded at all.
func TestOversizedRateIsNotRead(t *testing.T) {
	ix := newIndexer(t, t.TempDir())
	long := `{"model":"m","backend":"b","per_second":2,"pad":"` + strings.Repeat("x", 1<<20) + `"}`
	if err := ix.Store.SetMeta(MetaEmbeddingRate, long); err != nil {
		t.Fatal(err)
	}
	if got := ix.Store.embeddingRate("m", "b"); got != 0 {
		t.Fatalf("read %v", got)
	}
	// Exactly at the bound it is read: multi-byte text counts in bytes.
	pad := maxRateBytes - len(`{"model":"m","backend":"b","per_second":2,"pad":""}`)
	if err := ix.Store.SetMeta(MetaEmbeddingRate, `{"model":"m","backend":"b","per_second":2,"pad":"`+strings.Repeat("x", pad)+`"}`); err != nil {
		t.Fatal(err)
	}
	if got := ix.Store.embeddingRate("m", "b"); got != 2 {
		t.Fatalf("at the bound: %v", got)
	}
	if err := ix.Store.SetMeta(MetaEmbeddingRate, `{"model":"m","backend":"b","per_second":2,"pad":"`+strings.Repeat("é", pad/2+1)+`"}`); err != nil {
		t.Fatal(err)
	}
	if got := ix.Store.embeddingRate("m", "b"); got != 0 {
		t.Fatalf("past the bound in bytes: %v", got)
	}
}
