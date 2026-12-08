package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"idxr/internal/ask"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/search"
	idxsession "idxr/internal/session"
)

const askHelp = `idxr ask answers one question about the folder, with numbered citations.

Usage:
  idxr ask [flags] [question]
  echo "question" | idxr ask [flags]

The question is one argument, so quote it. With no argument it is read from
standard input, which must not be a terminal. Put -- before a question that
starts with a dash. The index is brought up to date first unless --no-index
is given. The answer and its citations go to standard output, and only when
the status is 0; progress and warnings go to standard error. Run idxr --setup
in a terminal once before the first use.

The prompt is fitted to the chat model's context window: the lowest-ranked
passages are left out when they do not all fit, and only the passages in the
prompt are cited. A line on standard error says what the prompt cost.

At most 2 passages of one section and 3 of one file are sources of an answer.
With search.rerank on (IDXR_RERANK=on for one run, or idxr config set
--rerank on) the chat model orders the passages before it answers; when that
call fails, the order of the search is used and a warning says so.

A question can be narrowed with filters, written anywhere in it:
folder:projects/alpha (a path prefix), kind:md or kind:pdf, heading:pricing
(part of the heading path), and after:2026-01-01 or before:2026-02-01 (the
file's modification date). Quote a value that holds a space, and quote the
whole question for the shell:
  idxr ask 'folder:"My Notes" kind:md what did we decide about pricing'
The filters are applied to both searches and removed from the question the
model sees; a line on standard error names them. An invalid filter, or
filters with no question, is a usage error.

Exit status: 0 answered, 1 failure, 2 usage error, 3 no passage found or no
room for one in the model's context window, 130 or 143 interrupted.

Flags:
`

// Limits on a question. The interactive input takes 2000 characters; the
// same holds here, counted after the surrounding space is trimmed. Standard
// input is read up to a bound so a mistaken pipe cannot fill memory.
const (
	maxQuestionChars = 2000
	maxStdinBytes    = 64 << 10
)

// Outcomes of the ask command, as written in the JSON document.
const (
	outcomeAnswered     = "answered"
	outcomeTooLong      = "too_long"
	outcomeNoPassages   = "no_passages"
	outcomeNoRoom       = "no_room"
	outcomeNoModel      = "no_model"
	outcomeModelFailed  = "model_failed"
	outcomeModelEmpty   = "model_empty"
	outcomeSearchFailed = "search_failed"
	outcomeInterrupted  = "interrupted"
	// outcomeError: the command failed before the question was asked.
	outcomeError = "error"
)

// askDocument is the --json output of the ask command. Its keys are a
// contract; see documentVersion.
type askDocument struct {
	Version   int                `json:"version"`
	Command   string             `json:"command"`
	Question  string             `json:"question"`
	Outcome   string             `json:"outcome"`
	Mode      string             `json:"mode"`
	Answer    string             `json:"answer"`
	Model     string             `json:"model"`
	Citations []citationDocument `json:"citations"`
	// The prompt cost. The token counts are upper estimates: no model has a
	// local tokenizer in this build. They are 0 when no prompt was built.
	PromptTokens   int `json:"prompt_tokens"`
	ContextTokens  int `json:"context_tokens"`
	AnswerTokens   int `json:"answer_tokens"`
	SourcesUsed    int `json:"sources_used"`
	SourcesDropped int `json:"sources_dropped"`
	// Reranked says the re-ranking call ran and returned an order, whether
	// or not it changed the order. RerankNotice is why it did not, when it
	// was tried: "timeout", "failed", or "unreadable", and "" otherwise.
	// Both are present whether re-ranking is on or off.
	Reranked     bool   `json:"reranked"`
	RerankNotice string `json:"rerank_notice"`
	// Filters are the filters the question applied, as applied: kind:md is
	// "markdown". The lists are [] and the dates "" when not set.
	Filters filtersDocument `json:"filters"`

	Warnings []string `json:"warnings"`
	Error    string   `json:"error"`
}

// filtersDocument is the filters of a question in the ask document. The
// dates are YYYY-MM-DD, local calendar dates.
type filtersDocument struct {
	Folder  []string `json:"folder"`
	Kind    []string `json:"kind"`
	Heading []string `json:"heading"`
	After   string   `json:"after"`
	Before  string   `json:"before"`
}

// newFiltersDocument describes f. Every list is non-nil, so an empty one is
// written as [] and not as null.
func newFiltersDocument(f index.Filter) filtersDocument {
	list := func(v []string) []string { return append([]string{}, v...) }
	return filtersDocument{Folder: list(f.Folders), Kind: list(f.Kinds), Heading: list(f.Headings),
		After: search.FilterDate(f.After), Before: search.FilterDate(f.Before)}
}

// filtersLine names the filters a question applied, for standard error.
func filtersLine(f index.Filter) string { return "Filters: " + search.FilterText(f) + "." }

type citationDocument struct {
	Number    int    `json:"number"`
	Path      string `json:"path"`
	Locator   string `json:"locator"`
	FirstLine int    `json:"first_line"`
	LastLine  int    `json:"last_line"`
	Page      int    `json:"page"`
	Heading   string `json:"heading"`
	Text      string `json:"text"`
}

// citation describes source number n of a search result.
func citation(n int, h search.Hit) citationDocument {
	return citationDocument{Number: n, Path: h.Path, Locator: h.Locator(), FirstLine: h.FirstLine, LastLine: h.LastLine,
		Page: h.Page, Heading: h.HeadingPath, Text: h.Text}
}

// citationLine is one source in the text form:
// [1] notes/pricing.md lines 14-38 Pricing > Floor
func citationLine(c citationDocument) string {
	line := fmt.Sprintf("[%d] %s %s", c.Number, safetext.Line(c.Path), c.Locator)
	if c.Heading != "" {
		line += " " + safetext.Line(c.Heading)
	}
	return line
}

// costLine says what a prompt cost: its size against the model's window, the
// answer reserve, and how many of the passages found are in it. A count that
// is an estimate is named as one.
func costLine(c llm.Cost) string {
	about := ""
	if c.Estimated {
		about = "about "
	}
	return fmt.Sprintf("Prompt: %s%s of %s tokens; answer reserve %s; sources %d of %d.",
		about, grouped(c.Prompt), grouped(c.Context), grouped(c.Answer), c.Used, c.Used+c.Dropped)
}

// grouped writes n with a comma between each three digits.
func grouped(n int) string {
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

// noRoomText says that the model's context window holds no passage.
func noRoomText(c llm.Cost) string {
	return fmt.Sprintf("The chat model's context window is too small for the prompt, so no answer was written: "+
		"the window is %s tokens, %s are reserved for the answer, and the rules and the question take about %s, "+
		"which leaves no room for a passage. Set a larger window with idxr config set --context-tokens, or choose another model.",
		grouped(c.Context), grouped(c.Answer), grouped(c.Prompt))
}

const noModelText = "No chat model is configured, so no answer was written. Run idxr --setup in a terminal to choose one."

var errQuestionTooLong = fmt.Errorf("The question is longer than %d characters", maxQuestionChars)

// readQuestion reads the question from standard input. It gives up when the
// run is interrupted, so a pipe that never closes does not hold the command.
func (e *cmdEnv) readQuestion() (string, error) {
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(e.stdin, maxStdinBytes+1))
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return "", fmt.Errorf("The question could not be read from standard input: %v", r.err)
		}
		if len(r.data) > maxStdinBytes {
			return "", fmt.Errorf("Standard input holds more than %d bytes, which is not a question", maxStdinBytes)
		}
		return string(r.data), nil
	case <-e.ctx.Done():
		return "", e.ctx.Err()
	}
}

// cleanQuestion checks a question and removes what is not text: control
// characters and invisible direction marks. The result is what is searched
// for, sent to the model, and echoed.
func cleanQuestion(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("The question is not valid UTF-8 text")
	}
	q := strings.TrimSpace(safetext.Display(raw))
	switch {
	case q == "":
		return "", errors.New("The question is empty")
	case utf8.RuneCountInString(q) > maxQuestionChars:
		return "", errQuestionTooLong
	}
	return q, nil
}

func runAsk(e *cmdEnv, args []string) int {
	c := newFlags("ask")
	noIndex := c.flags.Bool("no-index", false, "use the index as it is; fail when the folder was never indexed")
	doc := askDocument{Version: documentVersion, Command: "ask", Outcome: outcomeError,
		Citations: []citationDocument{}, Warnings: []string{}, Filters: newFiltersDocument(index.Filter{})}
	// warn reports something a person should know that is not a failure.
	warn := func(text string) {
		e.say(text)
		doc.Warnings = append(doc.Warnings, text)
	}
	// end reports a failure, if any, writes the document, and returns status.
	// Text output is written by the caller, and only for status 0.
	end := func(status int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			doc.Error = failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}

	switch err := c.parse(e, args, askHelp); {
	case err == errHelp:
		return exitOK
	case err != nil:
		return end(exitUsage, c.usage(sentence(err.Error())))
	}
	var raw string
	switch {
	case c.flags.NArg() > 1:
		c.json = c.json || wantsJSON(c.flags.Args())
		return end(exitUsage, c.usage("Give the question as one quoted argument, and flags before it"))
	case c.folderGiven() && strings.TrimSpace(c.folder) == "":
		return end(exitUsage, c.usage("The folder given with --folder is empty"))
	case c.flags.NArg() == 1:
		raw = c.flags.Arg(0)
	case e.stdinIsTerminal:
		return end(exitUsage, c.usage("Give a question as an argument, or write it to standard input"))
	default:
		var err error
		if raw, err = e.readQuestion(); err != nil {
			if e.ctx.Err() != nil {
				doc.Outcome = outcomeInterrupted
				return end(e.interrupted(), "Interrupted.")
			}
			return end(exitUsage, c.usage(err.Error()))
		}
	}
	question, err := cleanQuestion(raw)
	if err != nil {
		return end(exitUsage, c.usage(err.Error()))
	}
	doc.Question = question
	// The filters are read before the index is opened: an invalid one, or
	// filters with no question, stops here, before an indexing run that can
	// embed and before any search or model call.
	_, filter, err := search.Parse(question)
	if err != nil {
		return end(exitUsage, c.usage(err.Error()))
	}
	doc.Filters = newFiltersDocument(filter)

	sess, err := e.open(c.folder, *noIndex)
	if err != nil {
		if e.ctx.Err() != nil {
			doc.Outcome = outcomeInterrupted
			return end(e.interrupted(), "Interrupted.")
		}
		return end(exitFailure, openFailure(err))
	}
	defer sess.Close()
	for _, n := range sess.Notes {
		warn(noteText(n))
	}

	if !*noIndex {
		if !c.quiet {
			e.say("indexing " + sess.RootPath)
		}
		sum, runErr := e.indexer(sess, c.quiet).Run(e.ctx)
		// ask indexes first, so it can be the run that rebuilds. It says so
		// however the run ended: what was embedded before a cancel was sent.
		if w := rebuildWarning(sum, sess.EmbeddedWith()); w != "" {
			warn(w)
		}
		// The same holds for the keyword index: this is a run that can
		// rebuild it for a changed tokenizer.
		if w := keywordWarning(sum); w != "" {
			warn(w)
		}
		switch {
		case sum.Cancelled || e.ctx.Err() != nil:
			doc.Outcome = outcomeInterrupted
			return end(e.interrupted(), fmt.Sprintf(cancelledText, plural(sum.Indexed, "file", "files")))
		case runErr != nil:
			// As in the interface: the question is still answered from the
			// index as it was.
			warn("Indexing stopped: " + sentence(runErr.Error()) + ". The previous index is still in use.")
		default:
			if !c.quiet {
				e.say(indexSummary(sess.RootPath, sum))
			}
			if sum.EmbedError != "" {
				warn("Keyword search only for now: " + sum.EmbedError + ".")
			}
			if sum.Warning != "" {
				warn(sentence(sum.Warning) + ".")
			}
		}
	}

	// hits are the passages in the prompt, or every passage found when there
	// is no model. A passage the token budget dropped is not among them, so
	// it is never numbered or listed.
	var hits []search.Hit
	svc := ask.New(sess.Engine, sess.Chat, ask.Options{Rerank: sess.Config.Reranks(), Expander: sess.Engine})
	out := svc.Answer(e.ctx, ask.Request{Question: question}, func(ev ask.Event) {
		if ev.Kind != ask.Retrieved {
			return // the answer is written whole, and only when it succeeded
		}
		hits = ev.Result.Hits
		doc.Mode = string(ev.Result.Mode)
		// The filters are part of the request, so the line is written
		// whatever the question ends as, and --quiet does not hide it.
		if f := ev.Result.Filters; !f.Empty() {
			doc.Filters = newFiltersDocument(f)
			e.say(filtersLine(f))
		}
		if ev.Result.Notice != "" {
			warn(ev.Result.Notice)
		}
		// The document carries the code; the warning is the sentence for it.
		// Neither holds text from the model.
		doc.Reranked, doc.RerankNotice = ev.Reranked, idxsession.RerankCode(ev.RerankNotice)
		if why := idxsession.RerankNote(ev.RerankNotice); why != "" {
			warn(why)
		}
		if cost := ev.Cost; cost.Context > 0 {
			doc.PromptTokens, doc.ContextTokens, doc.AnswerTokens = cost.Prompt, cost.Context, cost.Answer
			doc.SourcesUsed, doc.SourcesDropped = cost.Used, cost.Dropped
		}
		if len(hits) > 0 && sess.Chat != nil {
			doc.Model = sess.Chat.Model()
			if !c.quiet {
				e.say(fmt.Sprintf("asking %s (%s) with %s", sess.Chat.Model(), sess.Chat.Origin(), plural(len(hits), "passage", "passages")))
				e.say(costLine(ev.Cost))
			}
		}
	})

	// The outcome is the last word on the re-ranking call: a question that
	// ended before its passages were reported still says what the call did.
	doc.Reranked, doc.RerankNotice = out.Reranked, idxsession.RerankCode(out.RerankNotice)

	// cite fills the document's citations with the given source numbers.
	cite := func(numbers []int) {
		for _, n := range numbers {
			if n >= 1 && n <= len(hits) {
				doc.Citations = append(doc.Citations, citation(n, hits[n-1]))
			}
		}
	}
	all := make([]int, len(hits))
	for i := range all {
		all[i] = i + 1
	}

	if out.Stopped || e.ctx.Err() != nil {
		// The partial answer is in the document only; it is never printed.
		doc.Outcome = outcomeInterrupted
		doc.Answer = out.Citations.Text
		cite(out.Citations.Cited)
		return end(e.interrupted(), "Interrupted.")
	}

	switch out.Kind {
	case ask.SearchFailed:
		doc.Outcome = outcomeSearchFailed
		return end(exitFailure, "The search failed: "+sentence(errText(out.Err))+".")
	case ask.NoPassages:
		if sess.Chat == nil {
			// Without a chat model no question can be answered, whatever
			// the search finds. That is the failure to report.
			doc.Outcome = outcomeNoModel
			return end(exitFailure, noModelText)
		}
		doc.Outcome = outcomeNoPassages
		return end(exitNoPassage, "Nothing relevant to that question was found in this folder.")
	case ask.NoRoom:
		// Passages were found and none fits the model's window. Nothing was
		// sent, and no passage is listed: none was in a prompt.
		doc.Outcome = outcomeNoRoom
		return end(exitNoPassage, noRoomText(out.Cost))
	case ask.NoModel:
		// The passages are a result a script can still use; they are in the
		// document.
		doc.Outcome = outcomeNoModel
		cite(all)
		return end(exitFailure, noModelText)
	case ask.ModelFailed:
		doc.Outcome = outcomeModelFailed
		cite(all)
		return end(exitFailure, "The chat model failed: "+safetext.Truncate(sentence(errText(out.Err)), 300)+".")
	case ask.ModelEmpty:
		doc.Outcome = outcomeModelEmpty
		cite(all)
		return end(exitFailure, "The chat model returned no text.")
	case ask.Answered:
	default:
		return end(exitFailure, "The question ended in a way this version does not know.")
	}

	doc.Answer = strings.TrimSpace(out.Citations.Text)
	cited := out.Citations.Cited
	if out.Citations.Unsupported {
		warn("Unsupported reference: the model cited a source that was not among the passages it was given. That marker was removed.")
	}
	if len(cited) == 0 {
		cited = all
		warn("This answer cites no source. The passages the model was given are listed instead.")
	}
	cite(cited)
	switch {
	case out.Err != nil:
		// The stream broke part way. An incomplete answer is not a result:
		// it is kept in the document and not printed.
		doc.Outcome = outcomeModelFailed
		return end(exitFailure, "The answer stopped early: "+safetext.Truncate(sentence(out.Err.Error()), 300)+".")
	case out.TooLong:
		doc.Outcome = outcomeTooLong
		warn("The answer was cut off because it passed the size limit.")
	default:
		doc.Outcome = outcomeAnswered
	}

	if !c.json {
		var b strings.Builder
		b.WriteString(safetext.Display(doc.Answer))
		b.WriteString("\n")
		for i, cit := range doc.Citations {
			if i == 0 {
				b.WriteString("\n")
			}
			b.WriteString(citationLine(cit))
			b.WriteString("\n")
		}
		if _, err := io.WriteString(e.stdout, b.String()); err != nil {
			e.say("The answer could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

func errText(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}
