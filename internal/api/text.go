package api

import (
	"fmt"
	"math"
	"strings"
	"time"

	"idxr/internal/ask"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/session"
	"idxr/internal/tokenizer"
)

// The sentences and small document parts the commands and the API both
// write. The commands call these, so one run is described in the same words
// whichever front end reports it.

// Sentence starts text with a capital letter and drops a final full stop.
func Sentence(text string) string {
	text = strings.TrimSuffix(strings.TrimSpace(text), ".")
	if text == "" {
		return text
	}
	if c := text[0]; c >= 'a' && c <= 'z' {
		return string(c-'a'+'A') + text[1:]
	}
	return text
}

// Plural is n with the noun in the form that fits it.
func Plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Grouped writes n with a comma between each three digits.
func Grouped(n int) string {
	s := fmt.Sprint(n)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

// ErrText is the text of err, and "unknown error" for none.
func ErrText(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}

// NoModelText says that no chat model is configured.
const NoModelText = "No chat model is configured, so no answer was written. Run idxr --setup in a terminal to choose one."

// NoPassagesText says that the search found nothing for a question.
const NoPassagesText = "Nothing relevant to that question was found in this folder."

// ModelEmptyText says that the chat model finished without text.
const ModelEmptyText = "The chat model returned no text."

// TooLongText says that an answer was cut off at the size limit.
const TooLongText = "The answer was cut off because it passed the size limit."

// UnsupportedReferenceText and NoCitationText are the two warnings about the
// citation markers of an answer.
const (
	UnsupportedReferenceText = "Unsupported reference: the model cited a source that was not among the passages it was given. That marker was removed."
	NoCitationText           = "This answer cites no source. The passages the model was given are listed instead."
)

// NoRoomText says that the model's context window holds no passage.
func NoRoomText(c llm.Cost) string {
	return fmt.Sprintf("The chat model's context window is too small for the prompt, so no answer was written: "+
		"the window is %s tokens, %s are reserved for the answer, and the rules and the question take about %s, "+
		"which leaves no room for a passage. Set a larger window with idxr config set --context-tokens, or choose another model.",
		Grouped(c.Context), Grouped(c.Answer), Grouped(c.Prompt))
}

// SearchFailedText, ModelFailedText, and StoppedEarlyText turn the error of
// an outcome into a sentence. The error text comes from a backend, so it is
// cut; the model clients have already taken the key out of it.
func SearchFailedText(err error) string {
	return "The search failed: " + safetext.Truncate(Sentence(ErrText(err)), 300) + "."
}

func ModelFailedText(err error) string {
	return "The chat model failed: " + safetext.Truncate(Sentence(ErrText(err)), 300) + "."
}

func StoppedEarlyText(err error) string {
	return "The answer stopped early: " + safetext.Truncate(Sentence(ErrText(err)), 300) + "."
}

// ExchangeNote is why a finished exchange is not a whole answer, as a stored
// conversation keeps it, and "" for a whole one. The terminal chat, ask
// --session, and the API store the same note for the same outcome.
func ExchangeNote(out ask.Outcome) string {
	switch out.Kind {
	case ask.NoRoom:
		return NoRoomText(out.Cost)
	case ask.SearchFailed:
		return SearchFailedText(out.Err)
	case ask.NoModel:
		return "No chat model is configured."
	case ask.ModelFailed:
		return ModelFailedText(out.Err)
	case ask.ModelEmpty:
		return ModelEmptyText
	case ask.Answered:
		switch {
		case out.Stopped:
			return "Stopped. The text is partial."
		case out.TooLong:
			return TooLongText
		case out.Err != nil:
			return StoppedEarlyText(out.Err)
		}
	}
	return ""
}

// NoteText is a session warning as a command or a response shows it.
func NoteText(n session.Note) string {
	if n.Kind == session.RemoteUnusable || n.Kind == session.LocalUnusable {
		return n.Text + " Run idxr --setup in a terminal to change it."
	}
	return n.Text
}

// EgressRefusal is the sentence for a configuration that sends data off the
// machine and was not confirmed for folder. It names the folder and the next
// step, and never the recipient.
func EgressRefusal(folder string) string {
	return session.EgressUnconfirmed + " Run idxr --setup in a terminal to check the choices and confirm them for " +
		folder + ". Nothing has been sent."
}

// RebuildWarning discloses a rebuild: why every file was read again, how many
// passages were embedded again, and with what. embeddedWith names the model
// and the backend, and the address when the passages left the machine. It is
// "" for a run that rebuilt nothing.
func RebuildWarning(sum index.Summary, embeddedWith string) string {
	if sum.Rebuilt == "" {
		return ""
	}
	w := "The index was rebuilt because " + sum.Rebuilt + "."
	if sum.Embedded > 0 {
		verb := "were"
		if sum.Embedded == 1 {
			verb = "was"
		}
		w += fmt.Sprintf(" %s %s embedded with %s.", Plural(sum.Embedded, "passage", "passages"), verb, embeddedWith)
	}
	return w
}

// KeywordWarning says that the run rebuilt the keyword index for a changed
// tokenizer, and is "" for a run that did not. The tokenizer named is one of
// the three names, never text from a setting or an index.
func KeywordWarning(sum index.Summary) string {
	t, err := tokenizer.Parse(sum.Tokenizer)
	if !sum.KeywordRebuilt || err != nil {
		return ""
	}
	return "The keyword index was rebuilt for the " + t.String() + " tokenizer."
}

// BuildMillis is a build time in whole milliseconds. A build that ran is
// never reported as zero, which means that none ran.
func BuildMillis(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return max(d.Milliseconds(), 1)
}

// EmbeddingEstimate is a plan as a document carries it, or nil without a
// plan. The cost is rounded to six decimal places. A cost that applies and
// is smaller than that is written as the smallest value the six places hold,
// not as 0, which means that no cost is shown.
func EmbeddingEstimate(p *index.EmbedPlan) *EmbeddingDocument {
	if p == nil {
		return nil
	}
	d := &EmbeddingDocument{Passages: p.Passages, Tokens: p.Tokens, Seconds: p.Seconds, Remote: p.Remote}
	if p.Priced() {
		d.PricePerMillion = p.PricePerMillion
		d.CostUSD = max(math.Round(p.CostUSD*1e6)/1e6, 0.000001)
	}
	return d
}

// CancelledText and StoppedText say what an indexing run that did not finish
// left behind.
const cancelledText = "Indexing was cancelled. The previous index is still in use, with %s updated before the cancel."

func CancelledText(indexed int) string {
	return fmt.Sprintf(cancelledText, Plural(indexed, "file", "files"))
}

func StoppedText(err error) string {
	return "Indexing stopped: " + Sentence(ErrText(err)) + ". The previous index is still in use."
}
