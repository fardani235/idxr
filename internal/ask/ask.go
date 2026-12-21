// Package ask answers one question over the index: it composes the retrieval
// query, searches, optionally has the model order the candidate passages
// before the section and file caps choose the sources, offers each source's
// section to the prompt, fits the prompt to the model's context
// window, streams the model's answer, and checks the answer's citation
// markers. It also decides
// what a question ends as when there is no passage, no model, no room for a
// passage, a model failure, a cancellation, or an answer that passes the size
// limit.
//
// The prompt set is the citation set. The passages that fit the token budget
// are the ones that are numbered, sent, and reported; a passage the budget
// dropped has no number, so a marker that would name it is an invented one.
// A source may be sent as the whole section its passage sits in; the passage
// is still what is numbered, reported, and cited.
//
// Boundary rule: this package returns data and kinds, never presentation. It
// holds no sentence meant for a screen, no styling, and no terminal type. The
// caller turns an Outcome into words, and escapes anything it shows: Err and
// Text come from a search backend or a model and are not safe to print as
// they are.
//
// The package uses the history it is given. Which earlier exchanges belong in
// a prompt is the caller's choice.
//
// With a Redactor, the passages are scanned for secret values as they are
// copied into a request, and each value is replaced there. Only the copies
// change: the hits this package returns, and so every citation, hold the
// text as the index has it. The question and the history are sent as they
// are.
package ask

import (
	"context"
	"errors"
	"strings"
	"time"

	"idxr/internal/egress"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/locator"
	"idxr/internal/search"
)

// Expander offers the section a passage sits in, for a prompt that shows the
// section in place of the passage. *search.Engine is one.
//
// complete is false when the passage names no section or the section is too
// long to offer whole; the passage is then used. A section is never cut.
type Expander interface {
	Section(ctx context.Context, h search.Hit) (text, locator, heading string, complete bool, err error)
}

// Options are the optional stages of a service.
type Options struct {
	// Rerank has the chat model order the candidate passages against the
	// question, in one bounded call, before the section and file caps choose
	// the sources. It does nothing without a chat model.
	Rerank bool
	// Expander, when set, is asked for the section of each passage.
	Expander Expander
	// Recorder, when set, is told of every request the service sends to the
	// chat model: one line for a question and one for a re-ranking call,
	// each just before it is sent. It is set only when the chat model is not
	// on this machine; the caller decides that, not this package. Only the
	// counts and the hash of the cleaned question reach it.
	Recorder egress.Recorder
	// Redactor, when set, replaces the secret values in the text and the
	// heading of every passage copied into a request to the chat model: the
	// prompt of an answer and the request of a re-ranking call. It is set
	// only when the chat model is not on this machine; the caller decides
	// that, not this package. The copies are redacted before a request is
	// fitted, counted, or recorded, so each of those describes what is sent.
	Redactor Redactor
}

// Redactor replaces secret values in a text. *redact.Redactor is one.
//
// out is text with each value replaced by redact.Placeholder, and marks the
// byte offset in out of each placeholder it wrote, in order. RedactPassage
// is for the text of a passage, which can begin or end inside a value, and
// RedactMarked for a heading, which cannot.
type Redactor interface {
	RedactMarked(text string) (out string, marks []int)
	RedactPassage(text string) (out string, marks []int)
}

// The reasons a re-ranking call did not order the passages, as
// Outcome.RerankNotice and Event.RerankNotice carry them. They are codes: the
// caller turns one into words. No text from the model or the network is in
// them.
const (
	// RerankTimeout: the call did not finish within RerankTimeLimit.
	RerankTimeout = "timeout"
	// RerankFailed: the backend returned an error, or the request did not
	// fit the model's context window and was not sent.
	RerankFailed = "failed"
	// RerankUnreadable: the reply was not an order of the passages.
	RerankUnreadable = "unreadable"
)

// RerankTimeLimit bounds the re-ranking call. It is long because a local
// model that is not loaded yet can take most of it before its first token;
// a call that passes it falls back to the order the search gave, so a
// question is never held up for longer.
const RerankTimeLimit = 2 * time.Minute

// rerankLimit is RerankTimeLimit. It is a variable only so a test can make a
// call time out without waiting two minutes; see SetRerankLimitForTest.
var rerankLimit = RerankTimeLimit

// SetRerankLimitForTest replaces the time limit of the re-ranking call for
// the services made after it, and returns a function that restores it. It
// exists so tests in other packages can exercise the timeout; nothing outside
// a test calls it. It is not safe to use from tests that run in parallel.
func SetRerankLimitForTest(d time.Duration) (restore func()) {
	old := rerankLimit
	rerankLimit = d
	return func() { rerankLimit = old }
}

// Searcher retrieves the passages for a query: its text, narrowed by its
// filter. *search.Engine is one.
type Searcher interface {
	SearchQuery(ctx context.Context, q search.Query) (search.Result, error)
}

// Request is one question and the conversation it belongs to.
type Request struct {
	// Question is the question as typed. Its filters are taken out and
	// applied; no model sees them.
	Question string
	// Previous are the questions asked before this one, newest first,
	// whatever they ended as. The first llm.MaxPreviousQuestions of them are
	// joined to the retrieval query, once each, so a follow-up that leaves
	// out its subject still finds the right passages, and so does the
	// follow-up after it. They may differ from the questions in History.
	Previous []string
	// History holds the earlier exchanges that go into the prompt, oldest
	// first, as the caller selected them.
	History []llm.Exchange
}

// EventKind says what an Event carries.
type EventKind int

const (
	// Retrieved carries the search result as the answer uses it. It is
	// emitted once, after a search that succeeded and before any Token.
	Retrieved EventKind = iota + 1
	// Token carries one piece of the answer as it arrives.
	Token
	// Redacted says that a re-ranking request with replaced values is about
	// to be sent. It is emitted at most once, before Retrieved, and only
	// when the request holds at least one replacement, so a caller that
	// stops the question during the call, and so never sees Retrieved, has
	// still been told. Retrieved carries the final number.
	Redacted
)

// Event is one step of answering, passed to the emit callback.
type Event struct {
	Kind EventKind
	// Result is set for Retrieved. When a model is about to answer, its Hits
	// are the passages in the prompt, in prompt order: source n is Hits[n-1].
	// Without a model they are the passages the search returned as sources,
	// capped and at most its TopK. Its Dropped are the passages set aside
	// as near-identical copies of a better-ranked file and under the section
	// and file caps: as the search returned them, or, when a re-ranking call
	// ordered the candidates, the candidates the caps set aside in that
	// order followed by the copies in fused order. They are not moved into
	// Dropped below. Its Candidates are not set; see Candidates.
	Result search.Result
	// Candidates is set for Retrieved: the merged passages before the caps,
	// without the near-identical copies the search set aside, in the order
	// the search fused them and before any re-ranking. They are a stage of
	// the pipeline and not sources: a caller shows Result.Hits. They are
	// here for a caller that measures retrieval.
	Candidates []search.Hit
	// Dropped is set for Retrieved: the lower-ranked passages the search
	// found and the token budget left out of the prompt. They have no number
	// and are not sources of the answer. A passage is here for the budget
	// and for no other reason.
	Dropped []search.Hit
	// Reranked and RerankNotice are set for Retrieved, as in Outcome.
	Reranked     bool
	RerankNotice string
	// Cost is set for Retrieved when a prompt was built: what the prompt
	// costs against the model's context window. Its Context is 0 when no
	// prompt was built.
	Cost  llm.Cost
	Token string // set for Token
	// Redacted is the number of secret values replaced in the requests of
	// this question. For Redacted it is the number in the re-ranking request
	// about to be sent. For Retrieved it is the final number, as in Outcome:
	// that request's and the answer prompt's. It is 0 without a Redactor.
	Redacted int
}

// OutcomeKind says how a question ended.
type OutcomeKind int

const (
	// SearchFailed: the search returned an error. Err is set and no
	// Retrieved event was emitted.
	SearchFailed OutcomeKind = iota + 1
	// NoPassages: nothing reached the relevance floor. The model was not
	// called.
	NoPassages
	// NoModel: passages were found and no chat model is configured.
	NoModel
	// ModelFailed: the model failed before it produced any text. Err is set.
	ModelFailed
	// ModelEmpty: the model finished without producing any text.
	ModelEmpty
	// Answered: there is answer text, complete or partial. Stopped, TooLong,
	// and Err say whether and why it is partial.
	Answered
	// NoRoom: passages were found, and the system rules, the question, and
	// the answer reserve leave no room in the model's context window for even
	// the best one. The model was not called. Cost says what did not fit.
	NoRoom
)

// Outcome is how a question ended. Only the fields its Kind names are set.
type Outcome struct {
	Kind OutcomeKind
	// Err is the failure for SearchFailed and ModelFailed, and for Answered
	// the error that ended the stream early. It is nil when Stopped or
	// TooLong is set: the flag is the cause.
	Err error
	// Text is the raw answer as streamed, before citation processing.
	Text string
	// Citations is the checked answer: the text with unsupported markers
	// removed, the cited source numbers, and whether a marker was removed.
	// Source n is the n-th hit of the Retrieved event.
	Citations llm.Citations
	// Cost is what the prompt cost against the model's context window, and
	// how many passages it used and dropped. It is set when a prompt was
	// built: for NoRoom, ModelFailed, ModelEmpty, and Answered. Its Context is
	// 0 otherwise.
	Cost llm.Cost
	// Stopped reports that the caller cancelled the question.
	Stopped bool
	// TooLong reports that the answer was cut off at llm.MaxAnswerBytes.
	TooLong bool
	// Reranked reports that the re-ranking call ran and returned an order,
	// whether or not the order differs from the one the search gave.
	// RerankNotice is why it did not, when it was tried: one of the Rerank
	// codes. Both are zero when re-ranking is off, when there is no chat
	// model, when there were fewer than two passages to order, and when the
	// question ended before the call.
	Reranked     bool
	RerankNotice string
	// Filters is the filter the question applied. It is set for every
	// outcome after the question parsed, and empty for a question without
	// one. A question whose filter does not parse ends as SearchFailed with
	// a *search.FilterError, before any search or model call.
	Filters index.Filter
	// Redacted is the number of secret values replaced in the requests this
	// question made for the chat model: in the re-ranking request, when one
	// was sent, and in the sources of the answer prompt, when one was built
	// with a source in it. A value in both requests counts in each. A source
	// the token budget dropped, a passage a re-ranking request left out, and
	// the part of a passage that request cut off do not count: they were not
	// sent. It is 0 without a Redactor, and whatever the question ended as
	// it says what left: a failure after a request does not clear it.
	Redacted int
}

// Service answers questions with one searcher and one chat model.
type Service struct {
	searcher Searcher
	chat     llm.Chat
	opts     Options
	// rerankLimit bounds the re-ranking call: RerankTimeLimit.
	rerankLimit time.Duration
}

// New returns a service. chat is nil when no chat model is configured; a
// question with passages then ends as NoModel.
func New(searcher Searcher, chat llm.Chat, opts Options) *Service {
	return &Service{searcher: searcher, chat: chat, opts: opts, rerankLimit: rerankLimit}
}

// topK is the most sources a re-ranked order gives. The candidates are at
// most llm.MaxRerankPassages, so it is never more than that.
func (s *Service) topK() int {
	return min(search.DefaultOptions().TopK, llm.MaxRerankPassages)
}

// errNoSearcher is the search error of a service built without a searcher.
var errNoSearcher = errors.New("ask: no searcher")

// Answer runs the pipeline for one question and returns how it ended. It
// calls emit, on the calling goroutine, with one Retrieved event once the
// search has succeeded and the prompt is fitted, and then with one Token
// event per piece of answer text. Before Retrieved it calls emit with one
// Redacted event when a re-ranking request with replaced values is about to
// be sent. emit may be nil.
//
// Answer blocks until the question is finished. The caller owns the goroutine
// and any buffering. Cancelling ctx stops the question: the context is
// checked before the search, before and after the re-ranking call, while the
// sections are read, before the prompt is fitted, before the stream, and on
// every token, and no event is emitted after it is cancelled.
func (s *Service) Answer(ctx context.Context, req Request, emit func(Event)) Outcome {
	if emit == nil {
		emit = func(Event) {}
	}
	if err := ctx.Err(); err != nil {
		return ended(err, SearchFailed, 0)
	}
	if s.searcher == nil {
		return Outcome{Kind: SearchFailed, Err: errNoSearcher}
	}
	// The filters come out of the question before anything else happens: an
	// invalid one stops here, and no search, model, or prompt sees one. The
	// earlier question and the history are cleaned the same way, best
	// effort: one that does not parse is used as typed, and only the current
	// question's filter applies.
	question, filter, err := search.Parse(req.Question)
	if err != nil {
		return Outcome{Kind: SearchFailed, Err: err}
	}
	previous := make([]string, 0, llm.MaxPreviousQuestions)
	for _, p := range req.Previous {
		if len(previous) == llm.MaxPreviousQuestions {
			break
		}
		if p = strings.TrimSpace(search.CleanQuestion(p)); p != "" {
			previous = append(previous, p)
		}
	}
	history := cleanHistory(req.History)
	// filtered adds the filter to an outcome, whatever it ends as.
	filtered := func(out Outcome) Outcome {
		out.Filters = filter
		return out
	}

	res, err := s.searcher.SearchQuery(ctx, search.Query{Text: llm.RetrievalQuery(question, previous...), Filter: filter})
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return filtered(Interrupted("", 0))
		}
		return filtered(Outcome{Kind: SearchFailed, Err: err})
	}
	if err := ctx.Err(); err != nil {
		return filtered(ended(err, SearchFailed, 0))
	}
	res.Filters = filter
	// The candidates are what a re-ranking call orders. They are a stage of
	// this pipeline: the result that leaves here holds the sources and what
	// was set aside, and the candidates travel beside it.
	candidates := res.Candidates
	res.Candidates = nil
	fused := candidates
	switch {
	case len(res.Hits) == 0:
		emit(Event{Kind: Retrieved, Result: res, Candidates: fused})
		return filtered(Outcome{Kind: NoPassages})
	case s.chat == nil:
		// No prompt is built, so the budget drops nothing: the sources the
		// search chose, capped, are shown.
		emit(Event{Kind: Retrieved, Result: res, Candidates: fused})
		return filtered(Outcome{Kind: NoModel})
	}

	// The prompt is fitted to the model's window. The passages that fit are
	// the ones the rest of the question knows: they are numbered, sent,
	// reported, and checked against. Learning the window can take a request
	// to the local service, so the context is checked again after it.
	budget := llm.BudgetFor(ctx, s.chat)
	if err := ctx.Err(); err != nil {
		return filtered(ended(err, ModelFailed, 0))
	}

	// The optional order from the model, over the candidates: the merged
	// passages before the caps. The caps then apply to the model's order, so
	// a passage the fused order would have capped can be a source, and the
	// sources are the first passages that pass the caps, in that order. When
	// the call does not return an order, the sources stay the ones the
	// search chose: the fused order, capped.
	var reranked bool
	var notice string
	// redacted counts the values replaced in the requests made so far. told
	// adds it to an outcome that ends the question before the re-ranking
	// call's result is known.
	redacted := 0
	told := func(out Outcome) Outcome {
		out.Redacted = redacted
		return filtered(out)
	}
	if s.opts.Rerank {
		// A searcher that names no candidates has chosen its sources
		// already: they are ordered as they are, and no cap is applied a
		// second time.
		capped := len(candidates) > 0
		if !capped {
			candidates = res.Hits
		} else {
			candidates = withSources(candidates, res.Hits)
		}
		var ordered []search.Hit
		ordered, reranked, notice, redacted = s.rerank(ctx, question, candidates, budget, emit)
		if err := ctx.Err(); err != nil {
			return told(ended(err, ModelFailed, 0))
		}
		switch {
		case reranked && capped:
			// The candidates hold no duplicate copy, so the caps drop none:
			// the copies the search set aside stay dropped, after what the
			// caps drop in the model's order, in their fused order.
			kept, dropped := search.Cap(ordered)
			n := min(len(kept), s.topK())
			res.Hits = kept[:n:n]
			res.Dropped = append(dropped[:len(dropped):len(dropped)], res.Duplicates...)
		case reranked:
			res.Hits = ordered
		}
	}
	// Every outcome from here on says what the re-ranking call did, and how
	// many values were replaced in what was sent.
	done := func(out Outcome) Outcome {
		out.Reranked, out.RerankNotice = reranked, notice
		return told(out)
	}

	offered, replaced, err := s.sources(ctx, res.Hits)
	if err != nil {
		return done(ended(err, ModelFailed, 0))
	}
	// The prompt is fitted with the redacted copies, so its count, and what
	// fits, are those of the request that is sent.
	prompt := llm.BuildPrompt(history, offered, question, budget)
	n := len(prompt.Sources)
	// Only the sources in the prompt are sent: a replacement in one the
	// budget dropped is not counted.
	for _, c := range replaced[:n] {
		redacted += c
	}
	dropped := res.Hits[n:]
	res.Hits = res.Hits[:n:n]
	emit(Event{Kind: Retrieved, Result: res, Candidates: fused, Dropped: dropped, Cost: prompt.Cost, Reranked: reranked, RerankNotice: notice, Redacted: redacted})
	if n == 0 {
		return done(Outcome{Kind: NoRoom, Cost: prompt.Cost})
	}
	// The question leaves the machine now: it is recorded once, whatever
	// retries the backend makes inside Stream. The context is checked again
	// first, so a question stopped after the result was announced sends
	// nothing and writes nothing.
	if err := ctx.Err(); err != nil {
		return done(ended(err, ModelFailed, 0))
	}
	if r := s.opts.Recorder; r != nil {
		r.Record(egress.KindChat, s.chat.Model(), n, prompt.Cost.Prompt, question)
	}

	// The backends enforce the answer size limit themselves. It is enforced
	// here as well, so the text this package accumulates is bounded whatever
	// the Chat implementation does.
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var text strings.Builder
	over := false
	err = s.chat.Stream(streamCtx, prompt.Messages, func(tok string) {
		if over || ctx.Err() != nil {
			return
		}
		if text.Len()+len(tok) > llm.MaxAnswerBytes {
			over = true
			cancel()
			return
		}
		text.WriteString(tok)
		emit(Event{Kind: Token, Token: tok})
	})
	switch {
	case over:
		err = llm.ErrAnswerTooLong
	case err == nil && ctx.Err() != nil:
		// Tokens were dropped after the cancellation, so the text may be
		// partial even though the stream reported a clean end.
		err = ctx.Err()
	}
	out := conclude(text.String(), n, err)
	out.Cost = prompt.Cost
	return done(out)
}

// withSources is the candidates followed by the sources the search chose
// that are not among them, in the search's order. A search draws its sources
// from more passages than it returns as candidates: when one long file fills
// the candidates, the caps reach past them for the passages of other files.
// Those stay behind the candidates, where the call leaves what it does not
// order, so a re-ranked question never has fewer files to draw on than the
// search gave it. Neither slice is changed.
func withSources(candidates, sources []search.Hit) []search.Hit {
	seen := make(map[int64]bool, len(candidates))
	for _, h := range candidates {
		seen[h.ChunkID] = true
	}
	out := candidates[:len(candidates):len(candidates)]
	for _, h := range sources {
		if !seen[h.ChunkID] {
			out = append(out, h)
		}
	}
	return out
}

// cleanHistory is history with the filters taken out of each question, so a
// filter typed in an earlier turn never reaches the model. A question that
// does not parse is kept as typed. The caller's slice is not changed.
func cleanHistory(history []llm.Exchange) []llm.Exchange {
	if len(history) == 0 {
		return history
	}
	out := make([]llm.Exchange, len(history))
	for i, ex := range history {
		out[i] = llm.Exchange{Question: search.CleanQuestion(ex.Question), Answer: ex.Answer}
	}
	return out
}

// rerank asks the chat model, once, to order hits against the question, and
// returns them in that order. When the call fails, passes the time limit, or
// returns something that is not an order of exactly these passages, hits come
// back as they were with the reason as a code. Fewer than two passages have
// no order to find, and no call is made.
//
// Only the first llm.MaxRerankPassages are ordered, and of those only as many
// as fit the model's window with the rules, the question, and room for the
// reply; any beyond them stay behind, in place. When fewer than two fit, no
// call is made, and that is reported as failed: a request that does not fit
// is never sent, because a backend that cut it would order what it kept. The
// reply is read up to llm.MaxRankingBytes and no further, whatever the
// backend sends. An ended ctx returns hits unchanged; the caller checks ctx.
//
// With a redactor, each passage is redacted whole before the request cuts
// it, so a value that crosses the cut is replaced whole and no part of it is
// sent. redacted is the number of values replaced in the request that was
// sent: 0 when none was. It is reported through emit, just before the
// request leaves, when it is above 0. The hits are not changed.
func (s *Service) rerank(ctx context.Context, question string, hits []search.Hit, budget llm.Budget, emit func(Event)) (out []search.Hit, ran bool, notice string, redacted int) {
	n := min(len(hits), llm.MaxRerankPassages)
	if n < 2 {
		return hits, false, "", 0
	}
	passages := make([]llm.RerankPassage, n)
	// replaced[i] is the number of replacements passage i shows in a request.
	replaced := make([]int, n)
	for i, h := range hits[:n] {
		p := llm.RerankPassage{Heading: h.HeadingPath, Text: h.Text}
		if s.opts.Redactor != nil {
			var shown int
			p.Heading, shown = shownOf(s.opts.Redactor.RedactMarked(p.Heading))
			replaced[i] = shown
			p.Text, shown = shownOf(s.opts.Redactor.RedactPassage(p.Text))
			replaced[i] += shown
		}
		passages[i] = p
	}
	// The request for the first n passages grows with n, so the passages
	// that fit are a prefix: the best of the fused order.
	var messages []llm.Message
	for ; n >= 2; n-- {
		if messages = llm.RerankMessages(question, passages[:n]); llm.RerankFits(messages, budget) {
			break
		}
	}
	if n < 2 {
		return hits, false, RerankFailed, 0
	}
	// A stopped question sends nothing and writes nothing; the caller checks
	// the context and reports the stop.
	if err := ctx.Err(); err != nil {
		return hits, false, "", 0
	}
	// The request leaves now, with the first n passages. What it replaced is
	// counted from here on, whatever the call returns.
	for _, c := range replaced[:n] {
		redacted += c
	}
	if redacted > 0 {
		emit(Event{Kind: Redacted, Redacted: redacted})
	}
	if r := s.opts.Recorder; r != nil {
		r.Record(egress.KindRerank, s.chat.Model(), n, llm.RerankTokens(messages), question)
	}
	callCtx, cancel := context.WithTimeout(ctx, s.rerankLimit)
	defer cancel()
	var reply strings.Builder
	over := false
	err := s.chat.Stream(callCtx, messages, func(tok string) {
		if over || callCtx.Err() != nil {
			return
		}
		if reply.Len()+len(tok) > llm.MaxRankingBytes {
			over = true
			cancel()
			return
		}
		reply.WriteString(tok)
	})
	switch {
	case ctx.Err() != nil:
		// The question was stopped or ran out of time, not the call.
		return hits, false, "", redacted
	case over:
		return hits, false, RerankUnreadable, redacted
	case err != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded):
		return hits, false, RerankTimeout, redacted
	case err != nil:
		return hits, false, RerankFailed, redacted
	}
	order, ok := llm.ParseRanking(reply.String(), n)
	if !ok {
		// A reply that was cut off by the limit is a timeout, not a bad reply.
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return hits, false, RerankTimeout, redacted
		}
		return hits, false, RerankUnreadable, redacted
	}
	out = make([]search.Hit, 0, len(hits))
	for _, i := range order {
		out = append(out, hits[i])
	}
	return append(out, hits[n:]...), true, "", redacted
}

// shownOf takes one redacted text of a passage for a re-ranking request, and
// counts the replacements the request shows: the ones that start before the
// request cuts the text. A placeholder that starts there is shown whole.
func shownOf(out string, marks []int) (string, int) {
	shown := 0
	cut := llm.RerankShown(out)
	for _, m := range marks {
		if m < cut {
			shown++
		}
	}
	return out, shown
}

// Interrupted is the outcome of a question the caller stopped after text had
// streamed: the answer so far, checked against sources numbered 1 to n. A
// caller that stops a question and does not wait for Answer to return uses it
// to settle the text it already holds.
func Interrupted(text string, n int) Outcome {
	return conclude(text, n, context.Canceled)
}

// ended is the outcome when ctx ended before a phase began. A cancellation is
// a stopped question; any other end, such as a deadline, is that phase's
// failure.
func ended(err error, phase OutcomeKind, n int) Outcome {
	if errors.Is(err, context.Canceled) {
		return Interrupted("", n)
	}
	return Outcome{Kind: phase, Err: err}
}

// conclude decides what a finished stream is: text is what arrived, n is the
// number of sources that were in the prompt, and err is how the stream ended.
func conclude(text string, n int, err error) Outcome {
	stopped := errors.Is(err, context.Canceled)
	if strings.TrimSpace(text) == "" && !stopped {
		if err != nil {
			return Outcome{Kind: ModelFailed, Err: err}
		}
		return Outcome{Kind: ModelEmpty}
	}
	out := Outcome{Kind: Answered, Text: text, Citations: llm.ProcessCitations(text, n)}
	switch {
	case stopped:
		out.Stopped = true
	case errors.Is(err, llm.ErrAnswerTooLong):
		out.TooLong = true
	case err != nil:
		out.Err = err
	}
	return out
}

// sources offers the retrieved chunks to the prompt, in rank order. The
// prompt keeps the first ones that fit and numbers them: citation n in the
// answer is hits[n-1], and nothing else is shown to the model.
//
// A passage whose section the expander returns complete is offered as that
// section: its text, where it sits in the file, and its heading. Any other is
// offered as the passage: one that names no section, one whose section is
// over the cap, and one whose section could not be read. A failed read is
// not a failed question. The hits are not changed either way, so what is
// numbered and cited is still the passage.
//
// A section is offered once. The search returns up to two passages of one
// section, and both would otherwise carry the same text: the model would
// read it twice under two numbers, and the budget would pay for it twice.
// The higher-ranked of the two is offered as the section and the other as
// its own passage.
//
// With a redactor, the text and the heading of each offered source are
// redacted here, after the section was chosen and before the prompt is
// fitted. replaced[i] is the number of values replaced in source i. The path
// and the locator are what a citation names and are not changed, except
// that a locator which names the heading names the redacted one.
// A heading the locator names is not given a second time.
//
// The only error is an ended ctx.
func (s *Service) sources(ctx context.Context, hits []search.Hit) (out []llm.Source, replaced []int, err error) {
	out = make([]llm.Source, len(hits))
	replaced = make([]int, len(hits))
	offered := map[int64]bool{} // the sections already in the prompt
	for i, h := range hits {
		src := llm.Source{Number: i + 1, Path: h.Path, Locator: h.Locator(), Heading: h.HeadingPath, Text: h.Text}
		// The heading the locator was written with, for a kind whose
		// locator names it.
		named := h.HeadingPath
		if s.opts.Expander != nil && !(h.HasSection() && offered[h.SectionID]) {
			text, loc, heading, complete, err := s.opts.Expander.Section(ctx, h)
			if cerr := ctx.Err(); cerr != nil {
				return nil, nil, cerr
			}
			if err == nil && complete && text != "" && loc != "" {
				src.Text, src.Locator, src.Heading = text, loc, heading
				named = heading
				if h.HasSection() {
					offered[h.SectionID] = true
				}
			}
		}
		if s.opts.Redactor != nil {
			var marks []int
			if locator.NamesHeading(h.Kind) {
				// The locator of an HTML source names its heading, and the
				// locator is sent. The heading is redacted as the locator
				// writes it, so a value redacted in the heading is not sent
				// in the locator.
				src.Locator = locator.RedactHeading(h.Kind, src.Locator, named, func(label string) string {
					label, marks = s.opts.Redactor.RedactMarked(label)
					return label
				})
			} else {
				src.Heading, marks = s.opts.Redactor.RedactMarked(src.Heading)
			}
			replaced[i] = len(marks)
			src.Text, marks = s.opts.Redactor.RedactPassage(src.Text)
			replaced[i] += len(marks)
		}
		// A heading the locator already names is not given a second time.
		src.Heading = locator.Beside(h.Kind, src.Heading)
		out[i] = src
	}
	return out, replaced, nil
}
