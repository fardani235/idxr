package conversation

import (
	"errors"
	"strings"
	"time"

	"idxr/internal/ask"
	"idxr/internal/llm"
	"idxr/internal/search"
)

// Settled is what a finished question is, whoever asked it: the terminal
// chat and ask --session both read an outcome through Settle, so one
// conversation holds the same record whichever of them added to it.
type Settled struct {
	Body Body
	// Text is the answer of a prose exchange, with its markers checked.
	Text string
	// Partial says the answer was stopped, cut off at the size limit, or
	// ended by a stream error.
	Partial bool
	// Cited are the source numbers the exchange lists: the ones the answer
	// cites, or every source when it cites none or when the passages are
	// shown in place of an answer.
	Cited []int
	// Refused is the filter error of a refused question, else nil.
	Refused *search.FilterError
}

// Settle reads how a question ended. sources is how many passages the
// question was shown with: the ones in the prompt, or every passage found
// when no model answered.
func Settle(out ask.Outcome, sources int) Settled {
	all := func() []int {
		n := make([]int, sources)
		for i := range n {
			n[i] = i + 1
		}
		return n
	}
	switch out.Kind {
	case ask.NoRoom:
		return Settled{Body: NoRoom}
	case ask.SearchFailed:
		// A refused filter is the person's to fix, not a failed search:
		// nothing was searched.
		var ferr *search.FilterError
		if errors.As(out.Err, &ferr) {
			return Settled{Body: Refused, Refused: ferr}
		}
		return Settled{Body: Nothing}
	case ask.NoModel, ask.ModelFailed, ask.ModelEmpty:
		return Settled{Body: Passages, Cited: all()}
	case ask.Answered:
		s := Settled{Body: Prose, Text: out.Citations.Text, Cited: out.Citations.Cited,
			Partial: out.Stopped || out.TooLong || out.Err != nil}
		if len(s.Cited) == 0 && sources > 0 {
			s.Cited = all()
		}
		return s
	}
	return Settled{Body: Nothing}
}

// Finished is a finished exchange as its asker holds it.
type Finished struct {
	Question string
	Body     Body
	// Answer is the answer text; it is kept for prose only.
	Answer string
	// Note is why the exchange is not a whole answer, or "".
	Note string
	// Model and Origin name what wrote the answer; both are empty when no
	// model did.
	Model, Origin string
	Partial       bool
	Cost          llm.Cost
	// Hits are the passages the exchange was shown with: citation n is
	// Hits[n-1]. Cited are the numbers it lists.
	Hits  []search.Hit
	Cited []int
	At    time.Time
}

// Build is the stored exchange of a finished one: the question, the
// answer when a model wrote one, the body kind, the note, the model and its
// origin, the partial flag, the prompt cost, and the place of each cited
// source. The passage text is not copied, and neither is a passage that is
// not cited.
func (f Finished) Build() Exchange {
	e := Exchange{Question: f.Question, Body: f.Body, Note: f.Note, Model: f.Model, Origin: f.Origin,
		Partial: f.Partial, At: f.At}
	if f.Body == Prose {
		e.Answer = f.Answer
	}
	if f.Cost.Context > 0 {
		e.Cost = Cost{Prompt: f.Cost.Prompt, Context: f.Cost.Context, Answer: f.Cost.Answer, Used: f.Cost.Used, Dropped: f.Cost.Dropped}
	}
	for _, n := range f.Cited {
		if n < 1 || n > len(f.Hits) {
			continue
		}
		h := f.Hits[n-1]
		e.Citations = append(e.Citations, Citation{Number: n, Path: h.Path, Kind: h.Kind,
			FirstLine: h.FirstLine, LastLine: h.LastLine, Page: h.Page, Heading: h.HeadingPath})
	}
	return e.bounded()
}

// Hit is the citation as a search hit with no passage text, for the code
// that shows and opens a source.
func (c Citation) Hit() search.Hit {
	var h search.Hit
	h.Path, h.Kind, h.FirstLine, h.LastLine, h.Page, h.HeadingPath = c.Path, c.Kind, c.FirstLine, c.LastLine, c.Page, c.Heading
	return h
}

// LLMCost is the stored cost as the prompt cost it was taken from. The
// counts are marked as estimates: what they were measured with is not
// stored.
func (c Cost) LLMCost() llm.Cost {
	return llm.Cost{Prompt: c.Prompt, Context: c.Context, Answer: c.Answer, Used: c.Used, Dropped: c.Dropped, Estimated: c.Context > 0}
}

// HistoryTurns is how many of the last finished exchanges are offered to a
// prompt.
const HistoryTurns = 8

// NothingAnswer is what a question that found nothing contributes to a
// prompt as its answer.
const NothingAnswer = "The notes do not cover that."

// Turn is what a finished exchange contributes to the prompt of a later
// question: its question and answer for prose, the fixed sentence for a
// question that found nothing, and nothing for the other bodies.
func Turn(body Body, question, answer string) (llm.Exchange, bool) {
	switch body {
	case Prose:
		return llm.Exchange{Question: question, Answer: answer}, true
	case Nothing:
		return llm.Exchange{Question: question, Answer: NothingAnswer}, true
	}
	return llm.Exchange{}, false
}

// Conversation is what the stored exchanges, oldest first, give the next
// question: the turns of the last HistoryTurns of them, and for retrieval
// the last llm.MaxPreviousQuestions questions asked, newest first, whatever
// they ended as. A stored question that is empty is not one.
func Conversation(exs []Exchange) (history []llm.Exchange, previous []string) {
	if len(exs) == 0 {
		return nil, nil
	}
	for i := len(exs) - 1; i >= 0 && len(previous) < llm.MaxPreviousQuestions; i-- {
		if q := strings.TrimSpace(exs[i].Question); q != "" {
			previous = append(previous, q)
		}
	}
	recent := exs
	if len(recent) > HistoryTurns {
		recent = recent[len(recent)-HistoryTurns:]
	}
	for _, e := range recent {
		if turn, ok := Turn(e.Body, e.Question, e.Answer); ok {
			history = append(history, turn)
		}
	}
	return history, previous
}
