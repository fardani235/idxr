package main

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"idxr/internal/index"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
	"idxr/internal/tokenizer"
)

const indexHelp = `idxr index brings the index of a folder up to date and prints a summary.

Usage:
  idxr index [flags] [folder]

Without a folder it uses the active workspace's folder; --workspace NAME, or
IDXR_WORKSPACE, selects another workspace. A folder given here, with
--folder, or in IDXR_FOLDER is used for this run only, wins over a
workspace, and is not saved; --workspace together with a folder is a usage
error. The summary goes to standard output;
progress, warnings, and one line per file that could not be fully indexed go
to standard error. A PDF page without a text layer is read by OCR when
tesseract and pdftoppm are installed; a page OCR cannot use is named in its
file's line with the reason. Run idxr --setup in a terminal once before the
first use.

Exit status: 0 the run finished, 1 failure, 2 usage error, 130 or 143
interrupted.

Flags:
`

// indexDocument is the --json output of the index command. Its keys are a
// contract; see documentVersion.
type indexDocument struct {
	Version   int               `json:"version"`
	Command   string            `json:"command"`
	Folder    string            `json:"folder"`
	Files     int               `json:"files"`
	Passages  int               `json:"passages"`
	Total     int               `json:"total"`
	Indexed   int               `json:"indexed"`
	Unchanged int               `json:"unchanged"`
	Removed   int               `json:"removed"`
	Cancelled bool              `json:"cancelled"`
	Rebuilt   string            `json:"rebuilt"`
	Warning   string            `json:"warning"`
	Problems  []problemDocument `json:"problems"`
	Error     string            `json:"error"`
	// The sizes are measured after the run. Maintained says the run was
	// large enough for the index to be analysed and its full-text index
	// optimised afterwards.
	IndexBytes  int64 `json:"index_bytes"`
	VectorBytes int64 `json:"vector_bytes"`
	Maintained  bool  `json:"maintained"`
	// VectorIndex is the vector index a question uses after the run: "none"
	// when the index holds no embeddings, "memory" or "exact" for the exact
	// scans, "ivf" for the approximate index. VectorIndexBytes estimates the
	// memory one question needs with it. VectorBuildMS is how long this run
	// took to build the approximate index, and zero when it built none.
	VectorIndex      string `json:"vector_index"`
	VectorIndexBytes int64  `json:"vector_index_bytes"`
	VectorBuildMS    int64  `json:"vector_build_ms"`
	// Tokenizer is the keyword tokenizer the run was asked for: english,
	// unicode, or trigram. It is "" when the index could not be opened, so
	// no run started. KeywordRebuilt says this run rebuilt the full-text
	// table for a changed tokenizer, from the passages already stored.
	Tokenizer      string `json:"tokenizer"`
	KeywordRebuilt bool   `json:"keyword_rebuilt"`
	// Embedding is the estimate the run made before its first embedding
	// request, or null when no passage lacked a vector. A run that was
	// interrupted or whose backend failed still carries what it set out to
	// embed.
	Embedding *embeddingDocument `json:"embedding"`
}

// embeddingDocument is the embedding estimate in the index document. Every
// figure is an estimate. Seconds is 0 when the time is unknown. CostUSD and
// PricePerMillion are 0 when no cost is shown: the backend is local, or no
// price is set.
type embeddingDocument struct {
	Passages        int     `json:"passages"`
	Tokens          int     `json:"tokens"`
	Seconds         float64 `json:"seconds"`
	CostUSD         float64 `json:"cost_usd"`
	PricePerMillion float64 `json:"price_per_million"`
	Remote          bool    `json:"remote"`
}

// embeddingEstimate is a plan as the document carries it, or nil without a
// plan. The cost is rounded to six decimal places. A cost that applies and
// is smaller than that is written as the smallest value the six places hold,
// not as 0, which means that no cost is shown.
func embeddingEstimate(p *index.EmbedPlan) *embeddingDocument {
	if p == nil {
		return nil
	}
	d := &embeddingDocument{Passages: p.Passages, Tokens: p.Tokens, Seconds: p.Seconds, Remote: p.Remote}
	if p.Priced() {
		d.PricePerMillion = p.PricePerMillion
		d.CostUSD = max(math.Round(p.CostUSD*1e6)/1e6, 0.000001)
	}
	return d
}

// sizesTimeout bounds measuring the index for the document of a run that did
// not maintain it.
const sizesTimeout = 10 * time.Second

type problemDocument struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// progressEvery is the least time between two progress lines. It is a
// variable so a test can shorten it.
var progressEvery = 2 * time.Second

// progressLines returns an indexing progress callback that writes to
// standard error. It always returns a callback, because one line is a result
// and not progress: the embedding estimate, written once, the first time an
// "embed" event carries a plan. That is before the first embedding request
// and before any "embedded ... of ..." line, whatever the time since the
// last line, and quiet does not hide it. Everything else is progress: a line
// now and then, and nothing when quiet.
func (e *cmdEnv) progressLines(quiet bool) func(index.Progress) {
	last := time.Now()
	estimated := false
	return func(p index.Progress) {
		if p.Phase == "embed" && p.Plan != nil && !estimated {
			estimated = true
			e.say(p.Plan.Sentence())
		}
		if quiet || p.Done == 0 || time.Since(last) < progressEvery {
			return
		}
		last = time.Now()
		switch p.Phase {
		case "maintain":
		case "ivf":
			e.say(fmt.Sprintf("placed %d of %d vectors in the approximate index", p.Done, p.Total))
		case "embed":
			e.say(fmt.Sprintf("embedded %d of %d passages", p.Done, p.Total))
		case "ocr":
			e.say(fmt.Sprintf("OCRed %d of %d pages of %s", p.Done, p.Total, safetext.Line(p.Path)))
		default:
			e.say(fmt.Sprintf("read %d of %d files", p.Done, p.Total))
		}
	}
}

// indexSummary is the one-line result of a finished run, in the words of the
// interface summary, with the problem count added.
func indexSummary(folder string, sum index.Summary) string {
	return fmt.Sprintf("Indexed %s: %s with text, %s (%d read, %d unchanged, %d removed), %s.",
		safetext.Line(folder), plural(sum.Files, "file", "files"), plural(sum.Chunks, "passage", "passages"),
		sum.Indexed, sum.Unchanged, sum.Removed, plural(len(sum.Problems), "problem", "problems"))
}

// rebuildWarning discloses a rebuild: why every file was read again, how many
// passages were embedded again, and with what. embeddedWith names the model
// and the backend, and the address when the passages left the machine. It is
// a warning, so --quiet does not hide it and a document carries it. It is ""
// for a run that rebuilt nothing.
func rebuildWarning(sum index.Summary, embeddedWith string) string {
	if sum.Rebuilt == "" {
		return ""
	}
	w := "The index was rebuilt because " + sum.Rebuilt + "."
	if sum.Embedded > 0 {
		verb := "were"
		if sum.Embedded == 1 {
			verb = "was"
		}
		w += fmt.Sprintf(" %s %s embedded with %s.", plural(sum.Embedded, "passage", "passages"), verb, embeddedWith)
	}
	return w
}

// keywordWarning says that the run rebuilt the keyword index for a changed
// tokenizer. Like rebuildWarning it is a result and not progress: --quiet
// does not hide it and a document carries it. It is "" for a run that did
// not. The tokenizer named is one of the three names, never text from a
// setting or an index.
func keywordWarning(sum index.Summary) string {
	t, err := tokenizer.Parse(sum.Tokenizer)
	if !sum.KeywordRebuilt || err != nil {
		return ""
	}
	return "The keyword index was rebuilt for the " + t.String() + " tokenizer."
}

// buildMillis is a build time in whole milliseconds. A build that ran is
// never reported as zero, which means that none ran.
func buildMillis(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return max(d.Milliseconds(), 1)
}

// vectorIndexLine says which vector index answers after a run that embedded
// or reorganised something, and "" otherwise: an exact scan of a small
// corpus that nothing changed is not news.
func vectorIndexLine(sum index.Summary) string {
	var what string
	switch sum.VectorIndex {
	case index.VectorKindMemory:
		what = "exact scan in memory"
	case index.VectorKindExact:
		what = "exact scan from disk"
	case index.VectorKindIVF:
		what = fmt.Sprintf("approximate index of %s", plural(sum.VectorLists, "list", "lists"))
	default:
		return ""
	}
	switch {
	case sum.VectorBuild > 0:
		what += ", built in " + sum.VectorBuild.Round(time.Millisecond).String()
	case sum.VectorAssigned > 0:
		what += fmt.Sprintf(", %s added", plural(sum.VectorAssigned, "vector", "vectors"))
	case sum.Embedded == 0:
		return ""
	}
	return fmt.Sprintf("vector index: %s, about %s of memory a question", what, index.FormatBytes(sum.VectorIndexBytes))
}

const cancelledText = "Indexing was cancelled. The previous index is still in use, with %s updated before the cancel."

func runIndex(e *cmdEnv, args []string) int {
	c := newFlags("index")
	doc := newIndexDocument("index")
	// end reports a failure, if any, writes the document, and returns status.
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

	switch err := c.parse(e, args, indexHelp); {
	case err == errHelp:
		return exitOK
	case err != nil:
		return end(exitUsage, c.usage(sentence(err.Error())))
	}
	folder, problem := c.runFolder()
	if problem != "" {
		return end(exitUsage, c.usage(problem))
	}

	sess, err := e.open(c.workspace, folder, false)
	if err != nil {
		if e.ctx.Err() != nil {
			doc.Cancelled = true
			return end(e.interrupted(), fmt.Sprintf(cancelledText, plural(0, "file", "files")))
		}
		return end(exitFailure, openFailure(err))
	}
	defer sess.Close()
	doc.Folder = sess.RootPath

	if !c.quiet {
		e.say("indexing " + sess.RootPath)
	}
	sum, runErr := e.indexer(sess, c.quiet).Run(e.ctx)
	if status, failure := e.reportIndexRun(sess, sum, runErr, c.json, c.quiet, &doc); status != exitOK {
		return end(status, failure)
	}
	if !c.json {
		if _, err := fmt.Fprintln(e.stdout, indexSummary(sess.RootPath, sum)); err != nil {
			e.say("The summary could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

// runFolder is the folder a command that takes one positional folder, index
// and watch, is given for the run: the argument or --folder, or "" for the
// workspace's. problem is the usage error, or "". A --json written after the
// folder still asks for a document.
func (c *common) runFolder() (folder, problem string) {
	folder = c.folder
	switch {
	case c.flags.NArg() > 1:
		c.json = c.json || wantsJSON(c.flags.Args())
		return "", "Give at most one folder, and flags before it"
	case c.folderGiven() && strings.TrimSpace(folder) == "":
		return "", "The folder given with --folder is empty"
	case c.flags.NArg() == 1 && folder != "":
		return "", "Give the folder once: as the argument or with --folder"
	case c.flags.NArg() == 1:
		folder = c.flags.Arg(0)
		if strings.TrimSpace(folder) == "" {
			return "", "The folder is empty"
		}
	}
	return folder, c.workspaceProblem(folder)
}

// newIndexDocument is the document of an indexing run before it starts.
func newIndexDocument(command string) indexDocument {
	return indexDocument{Version: documentVersion, Command: command, Problems: []problemDocument{},
		VectorIndex: index.VectorKindNone}
}

// reportIndexRun fills doc with the result of a run and writes what a person
// reads about it to standard error: on success the problems, the warnings,
// and the sizes; on a stop what the run did before it stopped. It returns
// exitOK, or the status and the sentence of a failure, which the caller
// reports. The summary line is the caller's: index writes it to standard
// output, watch to standard error. index and watch share it, so a watch run
// event carries what an index document carries.
func (e *cmdEnv) reportIndexRun(sess *idxsession.Session, sum index.Summary, runErr error, json, quiet bool, doc *indexDocument) (int, string) {
	doc.Files, doc.Passages, doc.Total = sum.Files, sum.Chunks, sum.Total
	doc.Indexed, doc.Unchanged, doc.Removed = sum.Indexed, sum.Unchanged, sum.Removed
	doc.Rebuilt = sum.Rebuilt
	doc.Tokenizer, doc.KeywordRebuilt = sum.Tokenizer, sum.KeywordRebuilt
	doc.Embedding = embeddingEstimate(sum.EmbedPlan)
	doc.Maintained, doc.IndexBytes, doc.VectorBytes = sum.Maintained, sum.IndexBytes, sum.VectorBytes
	if sum.VectorIndex != "" {
		doc.VectorIndex = sum.VectorIndex
	}
	doc.VectorIndexBytes, doc.VectorBuildMS = sum.VectorIndexBytes, buildMillis(sum.VectorBuild)
	if json && !sum.Maintained {
		// The document carries the sizes of every run. A run too small to
		// maintain the index did not measure it, and a run that was
		// interrupted has a context that is over.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), sizesTimeout)
		if ib, vb, err := sess.Store.Sizes(ctx); err == nil {
			doc.IndexBytes, doc.VectorBytes = ib, vb
		}
		cancel()
	}
	for _, p := range sum.Problems {
		doc.Problems = append(doc.Problems, problemDocument{Path: p.Path, Status: p.Status, Reason: p.Reason})
	}

	// Warnings: what a person should know about a run that still finished.
	var warnings []string
	if w := rebuildWarning(sum, sess.EmbeddedWith()); w != "" {
		warnings = append(warnings, w)
	}
	if w := keywordWarning(sum); w != "" {
		warnings = append(warnings, w)
	}
	if sum.EmbedError != "" {
		warnings = append(warnings, "Keyword search only for now: "+sum.EmbedError+".")
	}
	if sum.Warning != "" {
		warnings = append(warnings, sentence(sum.Warning)+".")
	}
	for _, n := range sess.Notes {
		warnings = append(warnings, noteText(n))
	}
	doc.Warning = strings.Join(warnings, " ")

	// A run that stopped part way still says that it rebuilt the index and
	// what it embedded before it stopped: those passages were sent. It also
	// says that the keyword index was rebuilt: that happens before any file
	// is read, and it is not undone by the stop.
	stopped := func() {
		if w := rebuildWarning(sum, sess.EmbeddedWith()); w != "" {
			e.say(w)
		}
		if w := keywordWarning(sum); w != "" {
			e.say(w)
		}
	}
	if sum.Cancelled || e.ctx.Err() != nil {
		doc.Cancelled = true
		stopped()
		return e.interrupted(), fmt.Sprintf(cancelledText, plural(sum.Indexed, "file", "files"))
	}
	if runErr != nil {
		stopped()
		return exitFailure, "Indexing stopped: " + sentence(runErr.Error()) + ". The previous index is still in use."
	}

	for _, p := range sum.Problems {
		e.say(p.Path + ": " + p.Reason)
	}
	for _, w := range warnings {
		e.say(w)
	}
	if !quiet {
		if sum.Rebuilt == "" && sum.Embedded > 0 {
			e.say(fmt.Sprintf("embedded %s with %s", plural(sum.Embedded, "passage", "passages"), sess.EmbeddedWith()))
		}
	}
	// The sizes are a result, not progress: --quiet does not hide them, as it
	// does not hide the rebuild warning.
	if sum.Maintained {
		e.say(fmt.Sprintf("index %s, vectors %s", index.FormatBytes(sum.IndexBytes), index.FormatBytes(sum.VectorBytes)))
	}
	// So is the vector index: which one answers, and what a question costs.
	if line := vectorIndexLine(sum); line != "" {
		e.say(line)
	}
	return exitOK, ""
}
