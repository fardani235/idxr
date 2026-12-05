// Package ask answers one question over the index: it composes the retrieval
// query, searches, fits the prompt to the model's context window, streams the
// model's answer, and checks the answer's citation markers. It also decides
// what a question ends as when there is no passage, no model, no room for a
// passage, a model failure, a cancellation, or an answer that passes the size
// limit.
//
// The prompt set is the citation set. The passages that fit the token budget
// are the ones that are numbered, sent, and reported; a passage the budget
// dropped has no number, so a marker that would name it is an invented one.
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

	"idxr/internal/llm"
	"idxr/internal/search"
)

// Searcher retrieves the passages for a query. *search.Engine is one.
type Searcher interface {
	Search(ctx context.Context, question string) (search.Result, error)
}

// Request is one question and the conversation it belongs to.
type Request struct {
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
	// Without a model they are every passage found.
	Result search.Result
	// Dropped is set for Retrieved: the lower-ranked passages the search
	// found and the token budget left out of the prompt. They have no number
	// and are not sources of the answer.
	Dropped []search.Hit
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
}

// Service answers questions with one searcher and one chat model.
type Service struct {
	searcher Searcher
	chat     llm.Chat
}

// New returns a service. chat is nil when no chat model is configured; a
// question with passages then ends as NoModel.
func New(searcher Searcher, chat llm.Chat) *Service {
	return &Service{searcher: searcher, chat: chat}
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
// checked before the search, before the prompt is fitted, before the stream,
// and on every token, and no event is emitted after it is cancelled.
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
	res, err := s.searcher.Search(ctx, llm.RetrievalQuery(req.Question, req.Previous))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return Interrupted("", 0)
		}
		return Outcome{Kind: SearchFailed, Err: err}
	}
	if err := ctx.Err(); err != nil {
		return ended(err, SearchFailed, 0)
	}
	switch {
	case len(res.Hits) == 0:
		emit(Event{Kind: Retrieved, Result: res})
		return Outcome{Kind: NoPassages}
	case s.chat == nil:
		// No prompt is built, so nothing is dropped: every passage is shown.
		emit(Event{Kind: Retrieved, Result: res})
		return Outcome{Kind: NoModel}
	}

	// The prompt is fitted to the model's window. The passages that fit are
	// the ones the rest of the question knows: they are numbered, sent,
	// reported, and checked against. Learning the window can take a request
	// to the local service, so the context is checked again after it.
	budget := llm.BudgetFor(ctx, s.chat)
	if err := ctx.Err(); err != nil {
		return ended(err, ModelFailed, 0)
	}
	prompt := llm.BuildPrompt(req.History, sources(res.Hits), req.Question, budget)
	n := len(prompt.Sources)
	dropped := res.Hits[n:]
	res.Hits = res.Hits[:n:n]
	emit(Event{Kind: Retrieved, Result: res, Dropped: dropped, Cost: prompt.Cost})
	if n == 0 {
		return Outcome{Kind: NoRoom, Cost: prompt.Cost}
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
	return out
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
func sources(hits []search.Hit) []llm.Source {
	out := make([]llm.Source, len(hits))
	for i, h := range hits {
		out[i] = llm.Source{Number: i + 1, Path: h.Path, Locator: h.Locator(), Heading: h.HeadingPath, Text: h.Text}
	}
	return out
}
