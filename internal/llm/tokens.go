package llm

import (
	"context"
	"math"
	"strings"
	"time"
)

// Counter counts the tokens of a text for one model. Everything that sizes a
// prompt goes through it, so a model with a local tokenizer can get an exact
// counter later without the budget changing.
type Counter interface {
	// Count is the number of tokens text costs.
	Count(text string) int
	// Exact reports whether Count is the model's own count. When it is not,
	// the count is an upper estimate, and a place that shows it says so.
	Exact() bool
}

// Estimate is a conservative token count for a model that has no local
// tokenizer: one token for every digit and every ASCII punctuation mark, one
// third for a letter or a space, and one and a half for every other
// character, rounded up, plus one. It is meant to be at or above the model's
// own count for prose: ordinary Latin letters are counted about a third too
// high, and CJK text and emoji higher still.
//
// A run of hexadecimal digits or base64 keeps one token for each digit and
// punctuation mark but a third for each letter, so such a run can still cost
// up to three times what is counted. The README names that limit.
//
// Bytes that are not valid UTF-8 are counted as non-ASCII characters, one for
// each byte.
func Estimate(text string) int {
	// Sixths of a token: a letter is two, a digit or punctuation mark six,
	// any other character nine.
	sixths := 0
	for _, r := range text {
		switch {
		case r >= 0x80:
			sixths += 9
		case r >= '0' && r <= '9':
			sixths += 6
		case r > ' ' && r < 0x7f && !asciiLetter(r):
			sixths += 6
		default:
			sixths += 2
		}
	}
	return (sixths+5)/6 + 1
}

// asciiLetter reports whether r is an ASCII letter.
func asciiLetter(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// estimator is the Counter of every model in this build.
type estimator struct{}

func (estimator) Count(text string) int { return Estimate(text) }
func (estimator) Exact() bool           { return false }

// CounterFor returns the counter for a chat model. No model has a local
// tokenizer in this build, so it is the estimate for every name.
func CounterFor(model string) Counter { return estimator{} }

// Budget is what a prompt is sized to: the model's context window and the
// part of it kept free for the answer. The request options and the prompt
// builder use the same one.
type Budget struct {
	// Context is the model's context window, in tokens.
	Context int
	// Answer is the reserve: the tokens kept for the answer, and the limit
	// the backend is asked to stop the answer at.
	Answer int
}

// Limits on the context window and the answer reserve.
const (
	// FallbackContextTokens is the window used when nothing is known about
	// the model.
	FallbackContextTokens = 8192
	// MaxContextTokens is the largest window accepted from the setting, and
	// the cap on what the local service reports. It is generous; it exists
	// to catch a misplaced value.
	MaxContextTokens = 1_000_000

	minAnswerTokens = 512
	maxAnswerTokens = 4096
)

// answerReserve is the part of a window kept for the answer: a quarter of
// it, never below 512 tokens and never above 4096.
func answerReserve(window int) int {
	return min(max(window/4, minAnswerTokens), maxAnswerTokens)
}

// NewBudget is the budget for a context window.
func NewBudget(window int) Budget {
	return Budget{Context: window, Answer: answerReserve(window)}
}

// ContextSource says where a context window came from.
type ContextSource string

const (
	// ContextFromSetting: chat.context_tokens is set.
	ContextFromSetting ContextSource = "setting"
	// ContextFromLocal: the local service reported the model's window.
	ContextFromLocal ContextSource = "local service"
	// ContextFromTable: the model is in the table of known remote models.
	ContextFromTable ContextSource = "known model"
	// ContextFallback: nothing is known, and FallbackContextTokens is used.
	ContextFallback ContextSource = "fallback"
)

// knownContexts are the windows of common API models, by the start of the
// model name. The longest matching start wins. The table is a convenience:
// it is small on purpose, and chat.context_tokens is the reliable way to
// size an unlisted model. A model with a window above MaxContextTokens is
// listed at that bound. An older member of a family with a smaller window has
// its own, longer entry, so a prompt is never sized above what a listed model
// holds.
var knownContexts = []struct {
	prefix string
	tokens int
}{
	{"gpt-4o", 128_000},
	{"gpt-4.1", MaxContextTokens},
	{"gpt-4-turbo", 128_000},
	{"gpt-4", 8192},
	{"gpt-3.5-turbo", 16_385},
	{"gpt-3.5-turbo-0613", 4096},
	{"gpt-3.5-turbo-instruct", 4096},
	{"claude-", 200_000},
	{"claude-2", 100_000},
	{"claude-instant", 100_000},
}

// knownContext looks a remote model up in the table.
func knownContext(model string) (int, bool) {
	model = strings.ToLower(strings.TrimSpace(model))
	best, tokens := -1, 0
	for _, k := range knownContexts {
		if strings.HasPrefix(model, k.prefix) && len(k.prefix) > best {
			best, tokens = len(k.prefix), k.tokens
		}
	}
	return tokens, best >= 0
}

// KnownContext is the context window the table of known remote models gives
// for model, and whether the table knows it. It contacts nothing.
func KnownContext(model string) (int, bool) { return knownContext(model) }

// contextLookupTimeout bounds the one request that asks the local service
// for a model's window. The service answers it from the model's file without
// loading the model, so a service that takes longer is not answering.
var contextLookupTimeout = 5 * time.Second

// ContextLookupBound is the time the tool gives a local service to report a
// model's window. A question and the doctor use the same bound.
func ContextLookupBound() time.Duration { return contextLookupTimeout }

// contextReporter is a chat whose backend can be asked for the window.
type contextReporter interface {
	// reportedContext is the window the backend reports, or false when it
	// reports none or cannot be asked.
	reportedContext(ctx context.Context) (int, bool)
}

// Context resolves the context window of a chat model and says where the
// number came from. configured is chat.context_tokens. The order is:
//
//  1. configured, when it is positive: an explicit number wins, for a local
//     model and for a remote one.
//  2. What the local service reports for the model.
//  3. The table of known remote models.
//  4. FallbackContextTokens.
//
// The local service is asked once for a chat; the answer, or the lack of
// one, is kept for the run. A local model the service says nothing about
// gets the fallback and not the table: the table names API models, and a
// local model that happens to share the start of a name is another model.
//
// Context never fails. When ctx ends during the lookup the fallback is
// returned, and the lookup is made again the next time.
func Context(ctx context.Context, chat Chat, configured int) (int, ContextSource) {
	if configured > 0 {
		return min(configured, MaxContextTokens), ContextFromSetting
	}
	if chat == nil {
		return FallbackContextTokens, ContextFallback
	}
	if r, ok := chat.(contextReporter); ok {
		if n, ok := r.reportedContext(ctx); ok {
			return n, ContextFromLocal
		}
		return FallbackContextTokens, ContextFallback
	}
	if n, ok := knownContext(chat.Model()); ok {
		return n, ContextFromTable
	}
	return FallbackContextTokens, ContextFallback
}

// budgeter is a chat that can resolve its budget under a context, so the
// lookup behind it can be interrupted.
type budgeter interface {
	budget(ctx context.Context) Budget
}

// BudgetFor is chat.Budget() resolved under ctx: when the budget needs a
// lookup that has not been made yet, cancelling ctx ends the lookup. A nil
// chat gets the fallback budget, as Context gives it the fallback window.
func BudgetFor(ctx context.Context, chat Chat) Budget {
	if chat == nil {
		return NewBudget(FallbackContextTokens)
	}
	if b, ok := chat.(budgeter); ok {
		return b.budget(ctx)
	}
	return chat.Budget()
}

// EstimateTexts is the sum of Estimate over texts, stopping at the largest
// int instead of wrapping around.
func EstimateTexts(texts []string) int {
	total := 0
	for _, t := range texts {
		n := Estimate(t)
		if n > math.MaxInt-total {
			return math.MaxInt
		}
		total += n
	}
	return total
}
