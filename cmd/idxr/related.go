package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"idxr/internal/api"
	"idxr/internal/index"
	"idxr/internal/locator"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

const relatedHelp = `idxr related prints the notes related to one stored passage: the best passage
of each of at most six other files, nearest first.

Usage:
  idxr related --path FILE [locator flags] [flags]

The passage is named as a citation names it: --path is its file, relative to
the workspace folder, with forward slashes, and at least one locator flag
says where in the file it is. The values are the ones a citation of idxr ask
--json, a hit of the API, or a row of idxr contents carries. Exactly one
stored passage must match the path and every flag given; when more than one
does, give more flags.

When the index holds an embedding for the passage, the stored embeddings of
the other files are ranked against it by cosine similarity, under the
relevance floor of the workspace (search.min_cosine, or the floor of the
model the index was embedded with). Nothing is embedded and no model is
asked: the vectors in the index are used as they are, whatever model is
configured now. When there is no usable embedding, the words of the passage
are searched for instead, and a notice says so. No passage of the cited file
is ever listed, a file is listed once, and at most 60 candidates are
examined.

Each line is one related note: its rank in brackets, its path, its locator,
and its section when it has one:

  [1] notes/invoices.md lines 3-5 Invoices / Terms

With --json the result is one document: the cited passage as "source", the
related notes as "related", each with its text and every locator field, the
"mode" ("meaning" or "keyword"), and the "notice".

The command only reads the index. It runs no indexing, so it sees what the
last idxr index made of the folder; it opens no model and sends nothing, so a
remote model that was not confirmed does not stop it; and it writes nothing.
An index that another run is writing, or that an older idxr made, is
reported and left as it is: run idxr index, which finishes or upgrades it.

related uses the active workspace; --workspace NAME or IDXR_WORKSPACE
selects another. It has no --folder and ignores IDXR_FOLDER: a folder given
for one run is not a workspace.

The related notes go to standard output. A notice, the sentence that says no
related note was found, and an error go to standard error; with --json the
notice is in the document and only an error is written there.

Exit status: 0 the lookup ran, also when it found no related note; 1 the
configuration, workspace, folder, or index cannot be used, or no passage
matches; 2 usage error, also when more than one passage matches; 130 or 143
interrupted.

Flags:
  --workspace name  use the workspace with this name for this run
  --path file       the file the passage is in (required)
  --kind kind       the kind of the file: markdown, pdf, text, html, docx, or epub
  --heading path    the heading path of the passage, such as "Pricing / Floor"
  --first-line N    the first line of the passage, or its first paragraph in a Word document
  --last-line N     the last line or paragraph
  --page N          the page of a PDF passage, or the chapter of an EPUB passage
  --char-start N    the first character of the passage in its file
  --char-end N      the character after the last one of the passage
  --json            write one JSON document to standard output
`

// relatedNumbers are the locator flags that take a number, with the field
// of the request each one sets.
var relatedNumbers = []struct {
	flag  string
	field func(*api.CitationRequest) **int
}{
	{"first-line", func(r *api.CitationRequest) **int { return &r.FirstLine }},
	{"last-line", func(r *api.CitationRequest) **int { return &r.LastLine }},
	{"page", func(r *api.CitationRequest) **int { return &r.Page }},
	{"char-start", func(r *api.CitationRequest) **int { return &r.CharStart }},
	{"char-end", func(r *api.CitationRequest) **int { return &r.CharEnd }},
}

// locatorNumber reads the value of a locator flag: digits and nothing else,
// so no sign, no space, and no number too large to be a place in a file.
func locatorNumber(text string) (int, bool) {
	if text == "" || len(text) > 9 || strings.Trim(text, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	return n, err == nil
}

// relatedLocatorFlags names the locator flags in a usage error.
const relatedLocatorFlags = "--kind, --heading, --first-line, --last-line, --page, --char-start, or --char-end"

// relatedUsage is the usage error of a locator the API's rules refuse, in
// the words of the flags.
func relatedUsage(req api.CitationRequest, fail *api.Error) string {
	field, _ := fail.Details["field"].(string)
	switch {
	case field == "path" && req.Path == "":
		return "Give the file the passage is in with --path, as a citation names it"
	case field == "path":
		return "The path given with --path is not one the index can hold"
	case field == "locator":
		return "Give at least one locator flag with --path: " + relatedLocatorFlags
	case field == "heading":
		return "The heading given with --heading is longer than any the index holds"
	case field == "kind":
		return "--kind must be " + search.KindsText
	}
	return strings.TrimSuffix(fail.Message, ".")
}

// relatedLine is one related note in the text form, as a citation of ask is
// written: [1] notes/pricing.md lines 14-38 Pricing / Floor. The locator of
// an HTML file names the heading, which is then not written a second time.
// The path and the heading come from the index, so each is one clean line.
func relatedLine(r api.RelatedEntryDocument) string {
	line := fmt.Sprintf("[%d] %s %s", r.Number, safetext.Line(r.Path), safetext.Line(r.Locator))
	if heading := locator.Beside(r.Kind, r.Heading); heading != "" {
		line += " " + safetext.Line(heading)
	}
	return line
}

// runRelated prints the notes related to one stored passage of the selected
// workspace's index. Like contents it opens no session: it resolves the
// workspace's folder, opens the index read-only, and reads it, so it takes
// no lock, opens no model, applies no egress rule, and writes nothing.
func runRelated(e *cmdEnv, args []string) int {
	c := &common{name: "related", flags: flag.NewFlagSet("idxr related", flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	var (
		req     api.CitationRequest
		kind    string
		heading string
		numbers = make([]string, len(relatedNumbers))
	)
	c.flags.StringVar(&c.workspace, "workspace", "", "")
	c.flags.StringVar(&c.folder, "folder", "", "")
	c.flags.BoolVar(&c.json, "json", false, "")
	c.flags.StringVar(&req.Path, "path", "", "")
	c.flags.StringVar(&kind, "kind", "", "")
	c.flags.StringVar(&heading, "heading", "", "")
	for i, n := range relatedNumbers {
		c.flags.StringVar(&numbers[i], n.flag, "", "")
	}

	workspace := ""
	// fail ends a run that found nothing to print: the sentence goes to
	// standard error, and a caller that asked for a document gets the
	// failure document.
	fail := func(code int, failure string) int {
		e.say(failure)
		if c.json {
			if err := e.writeDocument(api.FailedRelatedDocument(workspace, failure)); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return code
	}
	usage := func(problem string) int { return fail(exitUsage, c.usage(problem)) }

	positional, err := interleaved(c.flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(e.stderr, relatedHelp)
		return exitOK
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return usage(sentence(err.Error()))
	}
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case given["folder"]:
		return usage("--folder is not used with related: a folder given for one run is not a workspace. Give --workspace")
	case len(positional) > 0:
		return usage("related takes no argument; the passage is named with --path and the locator flags")
	case c.workspaceProblem("") != "":
		return usage(c.workspaceProblem(""))
	}
	// A flag that was given is a field of the locator, whatever its value:
	// an empty heading names the text before a file's first heading.
	if given["kind"] {
		req.Kind = &kind
	}
	if given["heading"] {
		req.Heading = &heading
	}
	for i, n := range relatedNumbers {
		if !given[n.flag] {
			continue
		}
		v, ok := locatorNumber(numbers[i])
		if !ok {
			return usage("--" + n.flag + " takes a whole number that is not negative, as in --" + n.flag + " 5")
		}
		*n.field(&req) = &v
	}
	loc, refused := req.Locator()
	if refused != nil {
		return usage(relatedUsage(req, refused))
	}

	cfg, _, root, failure := e.workspaceRoot(strings.TrimSpace(c.workspace))
	if failure != "" {
		return fail(exitFailure, failure)
	}
	if ws := cfg.SelectedWorkspace(); ws != nil {
		workspace = ws.Name
	}
	interrupted := func() int {
		return fail(e.interrupted(), "The command was interrupted. Nothing was printed and nothing was changed.")
	}

	store, failure := openIndexReadOnly(e, root, "related")
	if failure != "" {
		return fail(exitFailure, failure)
	}
	defer store.Close()
	source, err := store.Passage(e.ctx, loc)
	switch {
	case e.ctx.Err() != nil:
		return interrupted()
	case store.Changed():
		// Whatever the lookup said, it said it of an index in the middle of
		// a write.
		return fail(exitFailure, writtenMeanwhile(root, "related"))
	case err == nil:
	case errors.Is(err, index.ErrNoPassage):
		return fail(exitFailure, "The index of "+root+" holds no passage at that path and locator. "+
			"Run idxr contents to see the files and sections it holds, or idxr index when the folder has changed.")
	case errors.Is(err, index.ErrAmbiguousPassage):
		return usage("More than one passage matches. Give more locator flags: " + relatedLocatorFlags)
	default:
		return fail(exitFailure, unreadIndex(store, root, "related", err))
	}
	res, err := search.FindRelated(e.ctx, store, source, cfg.Search.MinCosine)
	switch {
	case e.ctx.Err() != nil:
		return interrupted()
	case err != nil:
		return fail(exitFailure, unreadIndex(store, root, "related", err))
	case store.Changed():
		return fail(exitFailure, writtenMeanwhile(root, "related"))
	}

	doc := api.NewRelatedDocument(workspace, res)
	if c.json {
		if err := e.writeDocument(doc); err != nil {
			e.say("The result could not be written: " + err.Error())
			return exitFailure
		}
		return exitOK
	}
	if doc.Notice != "" {
		e.say(doc.Notice)
	}
	if len(doc.Related) == 0 {
		// No row at all. Say why standard output is empty, where a person
		// reads it.
		e.say(api.NoRelatedText)
		return exitOK
	}
	var out strings.Builder
	for _, r := range doc.Related {
		out.WriteString(relatedLine(r) + "\n")
	}
	if _, err := io.WriteString(e.stdout, out.String()); err != nil {
		e.say("The result could not be written: " + err.Error())
		return exitFailure
	}
	return exitOK
}
