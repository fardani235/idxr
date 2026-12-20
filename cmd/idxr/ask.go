package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"idxr/internal/ask"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/export"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/locator"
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

It asks about the active workspace's folder. --workspace NAME, or
IDXR_WORKSPACE, selects another workspace for this run, and --folder, or
IDXR_FOLDER, a folder; neither is saved, and a folder wins over a workspace.
--workspace and --folder together are a usage error.

The prompt is fitted to the chat model's context window: the lowest-ranked
passages are left out when they do not all fit, and only the passages in the
prompt are cited. A line on standard error says what the prompt cost.

At most 2 passages of one section and 3 of one file are sources of an answer.
With search.rerank on (IDXR_RERANK=on for one run, or idxr config set
--rerank on) the chat model orders the candidate passages before those caps
choose the sources; when that call fails, the sources the search chose are
used and a warning says so. A passage is found by meaning only when its
cosine reaches the relevance floor, which follows the embedding model of the
index unless search.min_cosine sets it; idxr doctor names the floor in use.

When the chat model is an API endpoint that is not on this machine, the
text and the heading of each passage are scanned before they are sent, in
the prompt and in a re-ranking request, and each secret value found is
replaced with [redacted]: private-key blocks, JSON Web Tokens, access keys
and API tokens of common shapes, the value of an Authorization header, and
long random-looking values. The prompt is fitted and counted after that, and
the model is told not to guess what was replaced. A warning on standard
error, which --quiet does not hide, and in the warnings of the JSON document,
then names the number of values:
  Secret text was redacted before sending to the model: 2 values replaced
  with [redacted]. Add a safe pattern to redaction.allow to keep it.
The citations, the index, and a stored conversation keep the text as the
files have it. The question, the earlier turns of a conversation, the names
of files, and what a remote embedding model is sent are not scanned. A local
model, and an endpoint at localhost or a loopback address, are sent the
passages as they are. The scan finds common shapes, not every secret, and it
can replace text that only looks like one. redaction.allow in the
configuration file lists regular expressions for values that are safe to
send; see idxr config --help.

A question can be narrowed with filters, written anywhere in it:
folder:projects/alpha (a path prefix), file:"notes/plan.md" (one file, by its
exact path below the folder, case for case), kind: with one of markdown, md,
pdf, text, txt, html, docx, or epub (md is markdown and txt is text),
heading:pricing (part of the heading path), section:"Pricing / Decision" (one
section, by its whole heading path, case for case; section:"" is the text
before the file's first heading), and after:2026-01-01 or before:2026-02-01
(the file's modification date). Quote a value that holds a space or
punctuation, as a file name with its dot does; inside the quotes,
\" is a quote and \\ a backslash. Quote the whole question for the shell:
  idxr ask 'folder:"My Notes" kind:md what did we decide about pricing'
  idxr ask 'file:"notes/plan.md" section:"Pricing / Decision" what does this say'
The filters are applied to both searches and removed from the question the
model sees; a line on standard error names them. An invalid filter, or
filters with no question, is a usage error.

With --out FILE the answer is also written to FILE as Markdown: the question
as a heading, the answer, and the cited sources with their passages quoted.
Standard output is unchanged: the answer, or the JSON document with --json.
FILE must be outside the indexed folder, because idxr writes nothing there,
and a file that exists is refused unless --force is given; both are checked
before the index is updated or the model is asked. The file is written only
for a whole answer, is readable by you alone, and is replaced in one step. A
leading ~ is your home directory. --out - is refused: the flag does not write
to standard output. When the file cannot be written the answer is still
printed and the status is 1.

With --session ID the question continues a stored conversation of the
workspace: the model is given the conversation's last answered exchanges, as
the terminal chat gives them, the last two stored questions are searched
together with the new one, so a question that names no subject still finds
it, and the finished exchange is added to the conversation,
whatever it ended as. idxr sessions list shows the ids. The id must belong to
the workspace the run uses, and --folder, or IDXR_FOLDER, is refused with it:
a folder given for one run is not a workspace. When the answer is written but
the exchange cannot be saved, the answer is still printed and the status is
1. Without --session, ask writes nothing to the session store.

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
	// Session is the id of the stored conversation the exchange was added
	// to, and "" for a run without --session.
	Session string `json:"session"`

	Warnings []string `json:"warnings"`
	Error    string   `json:"error"`
}

// filtersDocument is the filters of a question in the ask document. The
// dates are YYYY-MM-DD, local calendar dates.
type filtersDocument struct {
	Folder  []string `json:"folder"`
	File    []string `json:"file"`
	Kind    []string `json:"kind"`
	Heading []string `json:"heading"`
	Section []string `json:"section"`
	After   string   `json:"after"`
	Before  string   `json:"before"`
}

// newFiltersDocument describes f. Every list is non-nil, so an empty one is
// written as [] and not as null.
func newFiltersDocument(f index.Filter) filtersDocument {
	list := func(v []string) []string { return append([]string{}, v...) }
	return filtersDocument{Folder: list(f.Folders), File: list(f.Files), Kind: list(f.Kinds), Heading: list(f.Headings),
		Section: list(f.Sections), After: search.FilterDate(f.After), Before: search.FilterDate(f.Before)}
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
	// kind is the kind of the file. It is not part of the document; the
	// text form needs it, because the locator of an HTML file names the
	// heading, which is then not written a second time.
	kind string
}

// citation describes source number n of a search result.
func citation(n int, h search.Hit) citationDocument {
	return citationDocument{Number: n, Path: h.Path, Locator: h.Locator(), FirstLine: h.FirstLine, LastLine: h.LastLine,
		Page: h.Page, Heading: h.HeadingPath, Text: h.Text, kind: h.Kind}
}

// citationLine is one source in the text form:
// [1] notes/pricing.md lines 14-38 Pricing > Floor
// The locator of an HTML file names the heading, which is then not written
// a second time:
// [2] guide.html Guide / Install, characters 1-200
func citationLine(c citationDocument) string {
	line := fmt.Sprintf("[%d] %s %s", c.Number, safetext.Line(c.Path), safetext.Line(c.Locator))
	if heading := locator.Beside(c.kind, c.Heading); heading != "" {
		line += " " + safetext.Line(heading)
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

// outGiven reports whether --out was given, whatever its value: an empty
// value is a mistake to report, not a run without the flag.
func (c *common) outGiven() bool {
	given := false
	c.flags.Visit(func(f *flag.Flag) { given = given || f.Name == "out" })
	return given
}

// outProblem is what is wrong with the --out and --force flags as given,
// before anything is opened, or "" when they can be used.
func outProblem(given bool, out string, force bool) string {
	switch {
	case force && !given:
		return "--force is only used with --out"
	case !given:
		return ""
	case strings.TrimSpace(out) == "":
		return "The file given with --out is empty"
	case out == "-":
		return "--out - is not supported: --out names a file and does not write to standard output"
	case strings.HasSuffix(out, "/") || strings.HasSuffix(out, string(filepath.Separator)):
		return "The path given with --out ends with a separator, which names a directory. Name a file"
	}
	return ""
}

// outRefusal is why the answer cannot be written to a destination.
type outRefusal struct {
	status int
	text   string
}

// resolveOut turns the --out value into the path the answer is written to:
// absolute, with symbolic links resolved in the directory, so the path that
// is checked is the path that is written. The last name is not resolved: a
// symbolic link there is never written through. Without force it is a file
// that exists, and with force the link itself is replaced, so a link planted
// in a shared directory cannot aim the write at another file.
//
// It refuses a destination inside the indexed folder root (a link that
// points into the folder counts as inside), a directory, and a file that
// exists when force is not given. Nothing is created.
func resolveOut(out, root string, force bool) (string, *outRefusal) {
	expanded, err := config.ExpandHome(out)
	if err != nil {
		return "", &outRefusal{exitFailure, sentence(err.Error()) + "."}
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", &outRefusal{exitFailure, "The file given with --out cannot be used: " + err.Error() + "."}
	}
	dest := abs
	if parent := filepath.Dir(abs); parent != abs {
		dest = filepath.Join(index.ResolveExisting(parent), filepath.Base(abs))
	}
	if index.Contains(root, dest) {
		return "", &outRefusal{exitUsage, "The file given with --out, " + dest + ", is inside the folder " + root +
			". idxr writes nothing inside the indexed folder; choose a path outside it."}
	}
	switch info, err := os.Lstat(dest); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", &outRefusal{exitFailure, "The file given with --out cannot be used: " + err.Error() + "."}
	case info.IsDir() || isDir(dest):
		return "", &outRefusal{exitUsage, "The path given with --out, " + dest + ", is a directory. Name a file."}
	case !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0:
		// A device, a pipe, or a socket: --force would replace it with a file.
		return "", &outRefusal{exitUsage, "The path given with --out, " + dest + ", is not a regular file. Name a file."}
	case !force:
		return "", &outRefusal{exitFailure, "The file " + dest + " exists. Give --force to replace it, or choose another path."}
	}
	return dest, nil
}

// isDir reports whether path is a directory, or a link to one.
func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// writeOut writes the answer in the export form to dest. The folder rule is
// asked again here: the index run and the model call took time, and the
// destination must still be outside the folder when the file is created.
func writeOut(dest, root string, force bool, answer export.Answer) error {
	if index.Contains(root, dest) {
		return errors.New("it is now inside the folder " + root)
	}
	// The writer holds the rule against the directory it opens, so a name
	// that changes between this check and the write leads nowhere.
	err := export.WriteOutside(dest, []byte(export.Markdown(answer)), force, root)
	if errors.Is(err, export.ErrInsideFolder) {
		return errors.New("it is now inside the folder " + root)
	}
	return err
}

func runAsk(e *cmdEnv, args []string) int {
	c := newFlags("ask")
	noIndex := c.flags.Bool("no-index", false, "use the index as it is; fail when the folder was never indexed")
	outFile := c.flags.String("out", "", "also write the answer as Markdown, with its sources, to this `file` outside the folder")
	force := c.flags.Bool("force", false, "with --out, replace the file when it exists")
	sessionID := c.flags.String("session", "", "continue the stored conversation with this `id`, and add the exchange to it")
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
	if problem := outProblem(c.outGiven(), *outFile, *force); problem != "" {
		return end(exitUsage, c.usage(problem))
	}
	continues := false
	c.flags.Visit(func(f *flag.Flag) { continues = continues || f.Name == "session" })
	switch {
	case !continues:
	case strings.TrimSpace(*sessionID) == "":
		return end(exitUsage, c.usage("The session id given with --session is empty"))
	case c.folderGiven():
		return end(exitUsage, c.usage("--session is not used with --folder: a folder given for one run is not a workspace, and its conversations are not kept"))
	case strings.TrimSpace(e.env("IDXR_FOLDER")) != "":
		return end(exitUsage, c.usage("--session is not used with IDXR_FOLDER: a folder given for one run is not a workspace, and its conversations are not kept"))
	}
	var raw string
	switch {
	case c.flags.NArg() > 1:
		c.json = c.json || wantsJSON(c.flags.Args())
		return end(exitUsage, c.usage("Give the question as one quoted argument, and flags before it"))
	case c.folderGiven() && strings.TrimSpace(c.folder) == "":
		return end(exitUsage, c.usage("The folder given with --folder is empty"))
	case c.workspaceProblem(c.folder) != "":
		return end(exitUsage, c.usage(c.workspaceProblem(c.folder)))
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

	sess, err := e.open(c.workspace, c.folder, *noIndex)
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

	// The conversation is loaded now that the folder is known, and before the
	// indexing run or the model: a run that cannot add to the conversation it
	// was given reads, embeds, and sends nothing.
	var talk *continued
	if continues {
		var failure string
		if talk, failure = continueSession(e, strings.TrimSpace(*sessionID), sess); failure != "" {
			return end(exitFailure, failure)
		}
		defer talk.store.Close()
		doc.Session = talk.session.ID
	}

	// The destination is checked now that the folder is known, and before
	// the indexing run or the model: a run that cannot keep its answer where
	// it was asked to reads, embeds, and sends nothing.
	dest := ""
	if c.outGiven() {
		var refusal *outRefusal
		if dest, refusal = resolveOut(*outFile, sess.RootPath, *force); refusal != nil {
			if refusal.status == exitUsage {
				return end(exitUsage, c.usage(strings.TrimSuffix(refusal.text, ".")))
			}
			return end(refusal.status, refusal.text)
		}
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
	svc := ask.New(sess.Engine, sess.Chat, ask.Options{Rerank: sess.Config.Reranks(), Expander: sess.Engine,
		Recorder: sess.ChatRecorder(), Redactor: sess.Redactor()})
	req := ask.Request{Question: question}
	// redactionTold says the redaction warning was written. It is written
	// once, with the final number, as soon as that is known: when the
	// passages are reported, which is before the model is asked and so
	// before anything the question can end as.
	redactionTold := false
	tellRedaction := func(replaced int) {
		if why := idxsession.RedactionNote(replaced); why != "" && !redactionTold {
			redactionTold = true
			warn(why)
		}
	}
	if talk != nil {
		req.History, req.Previous = conversation.Conversation(talk.exchanges)
	}
	out := svc.Answer(e.ctx, req, func(ev ask.Event) {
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
		// The sentence holds the number and nothing from a passage. --quiet
		// does not hide it: it says what was, and was not, sent.
		tellRedaction(ev.Redacted)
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
	// And on redaction: a question stopped after a re-ranking request left,
	// and before its passages were reported, has not said so yet.
	tellRedaction(out.Redacted)

	// The exchange is added to the conversation whatever it ended as, as the
	// terminal chat does. A failure to save does not take the answer away:
	// it is reported after it.
	saveFailure := ""
	if talk != nil {
		if err := talk.save(e, question, out, hits, sess); err != nil {
			saveFailure = "The exchange could not be saved to the session " + talk.session.ID + ": " + sentence(err.Error()) + "."
		}
	}
	// A run that fails anyway says so as a warning, before its own failure.
	fail := func(status int, failure string) int {
		if saveFailure != "" {
			warn(saveFailure)
		}
		return end(status, failure)
	}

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
		return fail(e.interrupted(), "Interrupted.")
	}

	switch out.Kind {
	case ask.SearchFailed:
		doc.Outcome = outcomeSearchFailed
		return fail(exitFailure, "The search failed: "+sentence(errText(out.Err))+".")
	case ask.NoPassages:
		if sess.Chat == nil {
			// Without a chat model no question can be answered, whatever
			// the search finds. That is the failure to report.
			doc.Outcome = outcomeNoModel
			return fail(exitFailure, noModelText)
		}
		doc.Outcome = outcomeNoPassages
		return fail(exitNoPassage, "Nothing relevant to that question was found in this folder.")
	case ask.NoRoom:
		// Passages were found and none fits the model's window. Nothing was
		// sent, and no passage is listed: none was in a prompt.
		doc.Outcome = outcomeNoRoom
		return fail(exitNoPassage, noRoomText(out.Cost))
	case ask.NoModel:
		// The passages are a result a script can still use; they are in the
		// document.
		doc.Outcome = outcomeNoModel
		cite(all)
		return fail(exitFailure, noModelText)
	case ask.ModelFailed:
		doc.Outcome = outcomeModelFailed
		cite(all)
		return fail(exitFailure, "The chat model failed: "+safetext.Truncate(sentence(errText(out.Err)), 300)+".")
	case ask.ModelEmpty:
		doc.Outcome = outcomeModelEmpty
		cite(all)
		return fail(exitFailure, "The chat model returned no text.")
	case ask.Answered:
	default:
		return fail(exitFailure, "The question ended in a way this version does not know.")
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
		return fail(exitFailure, "The answer stopped early: "+safetext.Truncate(sentence(out.Err.Error()), 300)+".")
	case out.TooLong:
		doc.Outcome = outcomeTooLong
		warn("The answer was cut off because it passed the size limit.")
	default:
		doc.Outcome = outcomeAnswered
	}

	// The file is written before the answer is printed, and only for a whole
	// answer. A failure does not take the answer away: it is still printed,
	// and reported after it.
	writeFailure := ""
	switch {
	case dest == "":
	case doc.Outcome != outcomeAnswered:
		warn("The answer is not whole, so it was not written to " + dest + ".")
	default:
		answer := export.Answer{Question: question, Answer: doc.Answer}
		for _, n := range cited {
			if n >= 1 && n <= len(hits) {
				answer.Sources = append(answer.Sources, export.FromHit(n, hits[n-1]))
			}
		}
		if err := writeOut(dest, sess.RootPath, *force, answer); err != nil {
			writeFailure = "The answer could not be written to " + dest + ": " + sentence(err.Error()) + "."
		} else if !c.quiet {
			e.say("wrote " + dest)
		}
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
	if failure := strings.TrimSpace(writeFailure + " " + saveFailure); failure != "" {
		return end(exitFailure, failure)
	}
	return end(exitOK, "")
}

// continued is the stored conversation a run of ask adds to.
type continued struct {
	store     *conversation.Store
	session   conversation.Session
	exchanges []conversation.Exchange
	workspace string
}

// continueSession loads the conversation id for the session's folder, or
// says why it cannot be continued. The store is opened only when the machine
// has one: a run that names a conversation creates nothing.
func continueSession(e *cmdEnv, id string, sess *idxsession.Session) (*continued, string) {
	store, err := conversation.OpenExisting(idxsession.StateDir(e.stateDir))
	switch {
	case errors.Is(err, conversation.ErrNoStore):
		return nil, unknownSession(id)
	case err != nil:
		return nil, storeFailure(err)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), 30*time.Second)
	defer cancel()
	session, exchanges, err := store.Get(ctx, id)
	switch {
	case errors.Is(err, conversation.ErrNotFound):
		store.Close()
		return nil, unknownSession(id)
	case err != nil:
		store.Close()
		return nil, storeFailure(err)
	case session.Folder != sess.RootPath:
		store.Close()
		return nil, "The session " + session.ID + " belongs to the workspace " + strconv.Quote(safetext.Truncate(session.Workspace, 80)) +
			", whose folder is " + session.Folder + ", and this run uses " + sess.RootPath +
			". Give --workspace with that workspace's name to continue it."
	}
	name := ""
	if w := sess.Config.SelectedWorkspace(); w != nil {
		name = w.Name
	}
	return &continued{store: store, session: session, exchanges: exchanges, workspace: name}, ""
}

// save adds the finished exchange to the conversation, built from the
// outcome by the rule the terminal chat uses. It is not stopped by the
// interrupt that stopped the answer: a partial answer is stored as partial.
func (t *continued) save(e *cmdEnv, question string, out ask.Outcome, hits []search.Hit, sess *idxsession.Session) error {
	settled := conversation.Settle(out, len(hits))
	f := conversation.Finished{Question: question, Body: settled.Body, Answer: settled.Text, Partial: settled.Partial,
		Cost: out.Cost, Hits: hits, Cited: settled.Cited, At: time.Now()}
	switch out.Kind {
	case ask.NoRoom:
		f.Note = noRoomText(out.Cost)
	case ask.SearchFailed:
		f.Note = "The search failed: " + safetext.Truncate(sentence(errText(out.Err)), 300) + "."
	case ask.NoModel:
		f.Note = "No chat model is configured."
	case ask.ModelFailed:
		f.Note = "The chat model failed: " + safetext.Truncate(sentence(errText(out.Err)), 300) + "."
	case ask.ModelEmpty:
		f.Note = "The chat model returned no text."
	case ask.Answered:
		switch {
		case out.Stopped:
			f.Note = "Stopped. The text is partial."
		case out.TooLong:
			f.Note = "The answer was cut off because it passed the size limit."
		case out.Err != nil:
			f.Note = "The answer stopped early: " + safetext.Truncate(sentence(out.Err.Error()), 300) + "."
		}
	}
	if sess.Chat != nil && (settled.Body == conversation.Prose) {
		f.Model, f.Origin = sess.Chat.Model(), sess.Chat.Origin()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), 30*time.Second)
	defer cancel()
	_, _, err := t.store.Save(ctx, t.session.ID, sess.RootPath, t.workspace, f.Build(), time.Now())
	return err
}

func errText(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}
