// Package ask answers one question over the index: it composes the retrieval
// query, searches, optionally has the model order the passages, offers each
// passage's section to the prompt, fits the prompt to the model's context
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
package ask

import (
	"context"
	"errors"
	"strings"
	"time"

	"idxr/internal/index"
	"idxr/internal/llm"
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
	// Rerank has the chat model order the retrieved passages against the
	// question, in one bounded call, before the prompt is built. It does
	// nothing without a chat model.
	Rerank bool
	// Expander, when set, is asked for the section of each passage.
	Expander Expander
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
	// Previous is the question asked just before this one, whatever it ended
	// as. It is joined to the retrieval query so a follow-up that leaves out
	// its subject still finds the right passages. It may differ from the last
	// question in History.
	Previous string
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
)

// Event is one step of answering, passed to the emit callback.
type Event struct {
	Kind EventKind
	// Result is set for Retrieved. When a model is about to answer, its Hits
	// are the passages in the prompt, in prompt order: source n is Hits[n-1].
	// Without a model they are every passage found. Its Dropped are the
	// passages the search set aside under its section and file caps, as the
	// search returned them; they are not moved into Dropped below.
	Result search.Result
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

// errNoSearcher is the search error of a service built without a searcher.
var errNoSearcher = errors.New("ask: no searcher")

// Answer runs the pipeline for one question and returns how it ended. It
// calls emit, on the calling goroutine, with one Retrieved event once the
// search has succeeded and the prompt is fitted, and then with one Token
// event per piece of answer text. emit may be nil.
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
	previous := search.CleanQuestion(req.Previous)
	history := cleanHistory(req.History)
	// filtered adds the filter to an outcome, whatever it ends as.
	filtered := func(out Outcome) Outcome {
		out.Filters = filter
		return out
	}

	res, err := s.searcher.SearchQuery(ctx, search.Query{Text: llm.RetrievalQuery(question, previous), Filter: filter})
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
	switch {
	case len(res.Hits) == 0:
		emit(Event{Kind: Retrieved, Result: res})
		return filtered(Outcome{Kind: NoPassages})
	case s.chat == nil:
		// No prompt is built, so nothing is dropped: every passage is shown.
		emit(Event{Kind: Retrieved, Result: res})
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

	// The optional order from the model, over what the search returned. It
	// changes which passages come first, and so which fit; it adds none.
	var reranked bool
	var notice string
	if s.opts.Rerank {
		res.Hits, reranked, notice = s.rerank(ctx, question, res.Hits, budget)
		if err := ctx.Err(); err != nil {
			return filtered(ended(err, ModelFailed, 0))
		}
	}
	// Every outcome from here on says what the re-ranking call did.
	done := func(out Outcome) Outcome {
		out.Reranked, out.RerankNotice = reranked, notice
		return filtered(out)
	}

	offered, err := s.sources(ctx, res.Hits)
	if err != nil {
		return done(ended(err, ModelFailed, 0))
	}
	prompt := llm.BuildPrompt(history, offered, question, budget)
	n := len(prompt.Sources)
	dropped := res.Hits[n:]
	res.Hits = res.Hits[:n:n]
	emit(Event{Kind: Retrieved, Result: res, Dropped: dropped, Cost: prompt.Cost, Reranked: reranked, RerankNotice: notice})
	if n == 0 {
		return done(Outcome{Kind: NoRoom, Cost: prompt.Cost})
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
// Only the first llm.MaxRerankPassages are ordered; any beyond them stay
// behind, in place. The reply is read up to llm.MaxRankingBytes and no
// further, whatever the backend sends. A request that does not fit the
// model's window is not sent, and is reported as failed: a backend that cut
// it would order what it kept. An ended ctx returns hits unchanged; the
// caller checks ctx.
func (s *Service) rerank(ctx context.Context, question string, hits []search.Hit, budget llm.Budget) (out []search.Hit, ran bool, notice string) {
	n := min(len(hits), llm.MaxRerankPassages)
	if n < 2 {
		return hits, false, ""
	}
	passages := make([]llm.RerankPassage, n)
	for i, h := range hits[:n] {
		passages[i] = llm.RerankPassage{Heading: h.HeadingPath, Text: h.Text}
	}
	messages := llm.RerankMessages(question, passages)
	if !llm.RerankFits(messages, budget) {
		return hits, false, RerankFailed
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
		return hits, false, ""
	case over:
		return hits, false, RerankUnreadable
	case err != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded):
		return hits, false, RerankTimeout
	case err != nil:
		return hits, false, RerankFailed
	}
	order, ok := llm.ParseRanking(reply.String(), n)
	if !ok {
		// A reply that was cut off by the limit is a timeout, not a bad reply.
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return hits, false, RerankTimeout
		}
		return hits, false, RerankUnreadable
	}
	out = make([]search.Hit, 0, len(hits))
	for _, i := range order {
		out = append(out, hits[i])
	}
	return append(out, hits[n:]...), true, ""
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
// The only error is an ended ctx.
func (s *Service) sources(ctx context.Context, hits []search.Hit) ([]llm.Source, error) {
	out := make([]llm.Source, len(hits))
	offered := map[int64]bool{} // the sections already in the prompt
	for i, h := range hits {
		src := llm.Source{Number: i + 1, Path: h.Path, Locator: h.Locator(), Heading: h.HeadingPath, Text: h.Text}
		if s.opts.Expander != nil && !(h.HasSection() && offered[h.SectionID]) {
			text, locator, heading, complete, err := s.opts.Expander.Section(ctx, h)
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			if err == nil && complete && text != "" && locator != "" {
				src.Text, src.Locator, src.Heading = text, locator, heading
				if h.HasSection() {
					offered[h.SectionID] = true
				}
			}
		}
		out[i] = src
	}
	return out, nil
}
