package main

import (
	"fmt"
	"strings"
	"time"

	"idxr/internal/index"
	"idxr/internal/safetext"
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
}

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
		if p.Phase == "embed" {
			e.say(fmt.Sprintf("embedded %d of %d passages", p.Done, p.Total))
		} else {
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

const cancelledText = "Indexing was cancelled. The previous index is still in use, with %s updated before the cancel."

func runIndex(e *cmdEnv, args []string) int {
	c := newFlags("index")
	doc := indexDocument{Version: documentVersion, Command: "index", Problems: []problemDocument{}}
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
	sum, runErr := sess.Indexer(e.progressLines(c.quiet)).Run(e.ctx)

	doc.Files, doc.Passages, doc.Total = sum.Files, sum.Chunks, sum.Total
	doc.Indexed, doc.Unchanged, doc.Removed = sum.Indexed, sum.Unchanged, sum.Removed
	doc.Rebuilt = sum.Rebuilt
	if sess.Rebuilt && doc.Rebuilt == "" {
		doc.Rebuilt = "the index was written by another version"
	}
	for _, p := range sum.Problems {
		doc.Problems = append(doc.Problems, problemDocument{Path: p.Path, Status: p.Status, Reason: p.Reason})
	}

	// Warnings: what a person should know about a run that still finished.
	var warnings []string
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

	if sum.Cancelled || e.ctx.Err() != nil {
		doc.Cancelled = true
		return end(e.interrupted(), fmt.Sprintf(cancelledText, plural(sum.Indexed, "file", "files")))
	}
	if runErr != nil {
		return end(exitFailure, "Indexing stopped: "+sentence(runErr.Error())+". The previous index is still in use.")
	}

	for _, p := range sum.Problems {
		e.say(p.Path + ": " + p.Reason)
	}
	for _, w := range warnings {
		e.say(w)
	}
	if !c.quiet {
		if doc.Rebuilt != "" {
			e.say("every file was re-read because " + doc.Rebuilt)
		}
		if sum.Embedded > 0 {
			e.say(fmt.Sprintf("embedded %s with %s", plural(sum.Embedded, "passage", "passages"), sess.Config.ActiveEmbeddingModel()))
		}
	}
	if !c.json {
		if _, err := fmt.Fprintln(e.stdout, indexSummary(sess.RootPath, sum)); err != nil {
			e.say("The summary could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}
