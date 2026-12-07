package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/tokenizer"
)

const indexHelp = `idxr index brings the index of a folder up to date and prints a summary.

Usage:
  idxr index [flags] [folder]

Without a folder it uses the configured one. A folder given here, or with
--folder, is used for this run only. The summary goes to standard output;
progress, warnings, and one line per file that could not be fully indexed go
to standard error. Run idxr --setup in a terminal once before the first use.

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
}

// sizesTimeout bounds measuring the index for the document of a run that did
// not maintain it.
const sizesTimeout = 10 * time.Second

type problemDocument struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// progressEvery is the least time between two progress lines.
const progressEvery = 2 * time.Second

// progressLines returns an indexing progress callback that writes a line to
// standard error now and then, and nothing when quiet.
func (e *cmdEnv) progressLines(quiet bool) func(index.Progress) {
	if quiet {
		return nil
	}
	last := time.Now()
	return func(p index.Progress) {
		if p.Done == 0 || time.Since(last) < progressEvery {
			return
		}
		last = time.Now()
		switch p.Phase {
		case "maintain":
		case "ivf":
			e.say(fmt.Sprintf("placed %d of %d vectors in the approximate index", p.Done, p.Total))
		case "embed":
			e.say(fmt.Sprintf("embedded %d of %d passages", p.Done, p.Total))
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
	doc := indexDocument{Version: documentVersion, Command: "index", Problems: []problemDocument{},
		VectorIndex: index.VectorKindNone}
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
	folder := c.folder
	switch {
	case c.flags.NArg() > 1:
		c.json = c.json || wantsJSON(c.flags.Args())
		return end(exitUsage, c.usage("Give at most one folder, and flags before it"))
	case c.folderGiven() && strings.TrimSpace(folder) == "":
		return end(exitUsage, c.usage("The folder given with --folder is empty"))
	case c.flags.NArg() == 1 && folder != "":
		return end(exitUsage, c.usage("Give the folder once: as the argument or with --folder"))
	case c.flags.NArg() == 1:
		folder = c.flags.Arg(0)
		if strings.TrimSpace(folder) == "" {
			return end(exitUsage, c.usage("The folder is empty"))
		}
	}

	sess, err := e.open(folder, false)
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

	doc.Files, doc.Passages, doc.Total = sum.Files, sum.Chunks, sum.Total
	doc.Indexed, doc.Unchanged, doc.Removed = sum.Indexed, sum.Unchanged, sum.Removed
	doc.Rebuilt = sum.Rebuilt
	doc.Tokenizer, doc.KeywordRebuilt = sum.Tokenizer, sum.KeywordRebuilt
	doc.Maintained, doc.IndexBytes, doc.VectorBytes = sum.Maintained, sum.IndexBytes, sum.VectorBytes
	if sum.VectorIndex != "" {
		doc.VectorIndex = sum.VectorIndex
	}
	doc.VectorIndexBytes, doc.VectorBuildMS = sum.VectorIndexBytes, buildMillis(sum.VectorBuild)
	if c.json && !sum.Maintained {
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
		return end(e.interrupted(), fmt.Sprintf(cancelledText, plural(sum.Indexed, "file", "files")))
	}
	if runErr != nil {
		stopped()
		return end(exitFailure, "Indexing stopped: "+sentence(runErr.Error())+". The previous index is still in use.")
	}

	for _, p := range sum.Problems {
		e.say(p.Path + ": " + p.Reason)
	}
	for _, w := range warnings {
		e.say(w)
	}
	if !c.quiet {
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
	if !c.json {
		if _, err := fmt.Fprintln(e.stdout, indexSummary(sess.RootPath, sum)); err != nil {
			e.say("The summary could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}
