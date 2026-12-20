package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"idxr/internal/llm"
)

// MetaEmbeddingRate holds the pace of the last successful embedding run, as
// one JSON value: the model, the backend, and passages per second. The model
// and the backend are stored with the rate because a rate belongs to them.
const MetaEmbeddingRate = "embedding_rate"

// minRatePassages is the fewest passages a run must embed for its pace to be
// recorded. Startup and the first request dominate a shorter run, and its
// figure would mislead the next estimate.
const minRatePassages = 8

// maxRateBytes bounds the recorded rate that is read. The value this program
// writes is far smaller; a longer one is not a rate.
const maxRateBytes = 4096

// maxPlanSeconds is the longest time an estimate states: a hundred years. A
// recorded rate that gives more is not a measurement, and the time is then
// unknown.
const maxPlanSeconds = 100 * 365 * 24 * 60 * 60

// EmbedPlan is the estimate of an embedding run, made before the first
// request: what will be sent, and what it is expected to take. Every figure
// is an estimate. A plan is not changed after it is made, so it can be read
// from any goroutine.
type EmbedPlan struct {
	// Passages is the number of passages without a vector.
	Passages int
	// Tokens is the conservative token count of their text; see llm.Estimate.
	Tokens int
	// Seconds is the expected time, from the rate recorded for the same
	// model and backend. 0 means the time is unknown; a known time is never
	// 0. Nothing else says whether it is known.
	Seconds float64
	// CostUSD is Tokens * PricePerMillion / 1,000,000, and 0 when no cost
	// applies.
	CostUSD float64
	// PricePerMillion is the price the cost was computed from, in US dollars
	// per million tokens. It is 0 unless the cost applies: the backend is
	// remote and a price is set. The configured price is not repeated in a
	// plan it does not apply to.
	PricePerMillion float64
	// Remote says the passages are sent to the remote endpoint.
	Remote bool
}

// Priced reports whether the plan states a cost: the backend is remote and a
// price is set.
func (p EmbedPlan) Priced() bool { return p.Remote && p.PricePerMillion > 0 }

// Sentence is the estimate as one sentence for a person. The command line
// and the terminal interface both write this text, so they cannot describe
// one run differently:
//
//	Embedding 1,234 passages: about 456,789 tokens, about 2m 10s, about $0.0091.
//
// A local backend says "no cost", a remote one without a price says nothing
// about the cost, and a time that is not known is "time unknown". The text
// is built from numbers only.
func (p EmbedPlan) Sentence() string {
	noun := "passages"
	if p.Passages == 1 {
		noun = "passage"
	}
	parts := []string{"about " + grouped(int64(p.Tokens)) + " tokens"}
	if p.Seconds > 0 {
		parts = append(parts, "about "+planDuration(p.Seconds))
	} else {
		parts = append(parts, "time unknown")
	}
	switch {
	case !p.Remote:
		parts = append(parts, "no cost")
	case p.Priced():
		parts = append(parts, planCost(p.CostUSD))
	}
	return fmt.Sprintf("Embedding %s %s: %s.", grouped(int64(p.Passages)), noun, strings.Join(parts, ", "))
}

// planCost writes a cost that applies. From one cent it has two decimals,
// below one cent four, and a cost too small for four is named as such, so a
// real cost is never written as $0.00.
func planCost(usd float64) string {
	switch {
	case usd >= 0.01:
		cents := math.Round(usd * 100)
		if !(cents < 1<<62) {
			// Past what the grouping can hold; no price in range reaches
			// it. Written short, not as hundreds of digits.
			return "about $" + strconv.FormatFloat(usd, 'g', 3, 64)
		}
		c := int64(cents)
		return fmt.Sprintf("about $%s.%02d", grouped(c/100), c%100)
	case usd >= 0.0001:
		return "about $" + strconv.FormatFloat(usd, 'f', 4, 64)
	}
	return "less than $0.0001"
}

// planDuration writes a time in whole units, the two largest that are not
// zero: 40s, 2m 10s, 1h 2m, 3d 4h. A time under a second is 1s: a known
// time is never written as none.
func planDuration(seconds float64) string {
	if !(seconds < maxPlanSeconds) {
		seconds = maxPlanSeconds
	}
	s := max(int64(math.Round(seconds)), 1)
	two := func(a int64, au string, b int64, bu string) string {
		if b == 0 {
			return fmt.Sprintf("%d%s", a, au)
		}
		return fmt.Sprintf("%d%s %d%s", a, au, b, bu)
	}
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 60*60:
		return two(s/60, "m", s%60, "s")
	}
	m := (s + 30) / 60
	if m < 24*60 {
		return two(m/60, "h", m%60, "m")
	}
	h := (s + 30*60) / (60 * 60)
	return two(h/24, "d", h%24, "h")
}

// grouped writes n with a comma between each three digits.
func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

// PendingText calls fn with the text of every chunk that has no vector, in
// id order: the text an embedding run would send. It holds one text at a
// time, and stops with the context's error when ctx ends, or with the error
// fn returns.
func (s *Store) PendingText(ctx context.Context, fn func(text string) error) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.text FROM chunks c
		LEFT JOIN vectors v ON v.chunk_id = c.id
		WHERE v.chunk_id IS NULL ORDER BY c.id`)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var text string
		if err := rows.Scan(&text); err != nil {
			return err
		}
		if s.pendingStep != nil {
			if err := s.pendingStep(); err != nil {
				return err
			}
		}
		if err := fn(text); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return rows.Err()
}

// pendingCount is the number of chunks without a vector, by the rule
// PendingText and the embedding batches use.
func (s *Store) pendingCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM chunks c
		LEFT JOIN vectors v ON v.chunk_id = c.id
		WHERE v.chunk_id IS NULL`).Scan(&n)
	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return n, err
}

// maxPlanPrice is the largest price a plan computes a cost from, the bound
// the configuration puts on the setting. A larger one is no price: the cost
// stays a number that can be rounded and written.
const maxPlanPrice = 1_000_000

// embedRate is the value stored under MetaEmbeddingRate.
type embedRate struct {
	Model     string  `json:"model"`
	Backend   string  `json:"backend"`
	PerSecond float64 `json:"per_second"`
}

// usable reports whether the rate is a measurement: a finite number of
// passages per second above zero.
func (r embedRate) usable() bool {
	return r.PerSecond > 0 && !math.IsInf(r.PerSecond, 0)
}

// embeddingRate is the recorded pace for model and backend, in passages per
// second, or 0 when there is none: nothing is recorded, the record is for
// another model or backend, or it cannot be read as a rate. The index is a
// file, and what it holds is not trusted to be what this program wrote.
func (s *Store) embeddingRate(model, backend string) float64 {
	// The length is checked in the query, so a value that is too long is
	// never loaded.
	var raw string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ? AND length(CAST(value AS BLOB)) <= ?`,
		MetaEmbeddingRate, maxRateBytes).Scan(&raw)
	if err != nil || raw == "" {
		return 0
	}
	var r embedRate
	if err := json.Unmarshal([]byte(raw), &r); err != nil || !r.usable() {
		return 0
	}
	if r.Model != model || r.Backend != backend {
		return 0
	}
	return r.PerSecond
}

// setEmbeddingRate records the pace of a run. A rate that is not a
// measurement is refused and nothing is written.
func (s *Store) setEmbeddingRate(r embedRate) error {
	if s.rateWriteErr != nil {
		return s.rateWriteErr
	}
	if !r.usable() {
		return errors.New("the measured rate is not a number above zero")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > maxRateBytes {
		return errors.New("the model and backend names are too long to record")
	}
	return s.SetMeta(MetaEmbeddingRate, string(data))
}

// plan estimates the embedding of the pending passages with e, before any is
// sent, and after a change of model discarded the old vectors. The passages
// are counted by the scan that counts their tokens, so the two agree. The
// only errors are an interrupted run and a failure to read the index.
func (ix *Indexer) plan(ctx context.Context, e Embedder) (*EmbedPlan, error) {
	p := &EmbedPlan{Remote: ix.RemoteEmbeddings}
	if err := ix.Store.PendingText(ctx, p.count); err != nil {
		return nil, err
	}
	p.price(ix.Store.embeddingRate(e.Model(), e.Backend()), ix.EmbeddingPricePerMillion)
	return p, nil
}

// count adds one passage and the conservative token count of its text. The
// sum stops at the largest number instead of wrapping around.
func (p *EmbedPlan) count(text string) error {
	p.Passages++
	if n := llm.Estimate(text); n > math.MaxInt-p.Tokens {
		p.Tokens = math.MaxInt
	} else {
		p.Tokens += n
	}
	return nil
}

// price fills the time and the cost of a counted plan: the time from rate,
// in passages per second, when there is one, and the cost from the price per
// million tokens when the passages are sent to a remote backend.
func (p *EmbedPlan) price(rate, pricePerMillion float64) {
	if rate > 0 {
		// A known time is never 0, which means unknown, and it is kept to
		// milliseconds: the figure is an estimate.
		if secs := float64(p.Passages) / rate; secs <= maxPlanSeconds {
			p.Seconds = max(math.Round(secs*1000)/1000, 0.001)
		}
	}
	// A price that is not a number above zero and within the bound is no
	// price. The configuration refuses such a value; the field can be set by
	// any caller.
	if p.Remote && pricePerMillion > 0 && pricePerMillion <= maxPlanPrice {
		if cost := float64(p.Tokens) * pricePerMillion / 1_000_000; !math.IsInf(cost, 0) {
			p.PricePerMillion, p.CostUSD = pricePerMillion, cost
		}
	}
}

// EstimateOptions name the embedding setup an estimate is made for, as the
// configuration has it.
type EstimateOptions struct {
	// Model and Backend are the identity of the configured embedder, as its
	// Model and Backend methods return them. An empty Model means keyword
	// search: nothing is embedded.
	Model, Backend string
	// Remote says the passages would be sent to the remote endpoint, and
	// PricePerMillion is its price in US dollars per million tokens, 0 when
	// none is set. They have the meaning of the Indexer fields.
	Remote          bool
	PricePerMillion float64
}

// Estimate is what the next indexing run would embed, made without a run and
// without an embedder: nothing is sent and nothing is written, so it works on
// a store from OpenReadOnly.
//
// It follows the rule of the run. When the index records another model or
// backend than o names, the run discards every vector first, so every passage
// is counted; otherwise only the passages without a vector are. The time is
// from the rate recorded for o's model and backend, and unknown without one.
// Only passages the index holds now are counted: a file the run would read
// for the first time is not known yet. With no model the estimate is empty.
func (s *Store) Estimate(ctx context.Context, o EstimateOptions) (EmbedPlan, error) {
	p := EmbedPlan{}
	if o.Model == "" {
		return p, nil
	}
	p.Remote = o.Remote
	st, err := s.Embedding()
	if err != nil {
		return EmbedPlan{}, err
	}
	scan := s.PendingText
	if st.Model != o.Model || st.Backend != o.Backend {
		scan = s.allText
	}
	if err := scan(ctx, p.count); err != nil {
		return EmbedPlan{}, err
	}
	p.price(s.embeddingRate(o.Model, o.Backend), o.PricePerMillion)
	return p, nil
}

// allText calls fn with the text of every chunk, in id order: the text an
// embedding run sends after a change of model. It holds one text at a time
// and stops with the context's error when ctx ends, or with the error fn
// returns.
func (s *Store) allText(ctx context.Context, fn func(text string) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT text FROM chunks ORDER BY id`)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var text string
		if err := rows.Scan(&text); err != nil {
			return err
		}
		if err := fn(text); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return rows.Err()
}

// recordRate stores the pace of an embedding run that completed: done
// passages in the time took. A run of fewer than minRatePassages records
// nothing, and neither does a time that is not above zero. A failed write is
// a warning: the run itself is complete.
func (ix *Indexer) recordRate(e Embedder, done int, took time.Duration, sum *Summary) {
	if done < minRatePassages || took <= 0 {
		return
	}
	r := embedRate{Model: e.Model(), Backend: e.Backend(), PerSecond: float64(done) / took.Seconds()}
	if err := ix.Store.setEmbeddingRate(r); err != nil {
		sum.warn("the embedding rate could not be recorded, so the next estimate cannot state a time: " + reasonText(err))
	}
}
