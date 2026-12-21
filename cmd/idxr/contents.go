package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"idxr/internal/contents"
	"idxr/internal/index"
	"idxr/internal/safetext"
)

const contentsHelp = `idxr contents prints the table of contents of a workspace's index: its
folders, its files, and the sections of its Markdown files.

Usage:
  idxr contents [flags]

The tree is read from the index as it is. Folders come first, then files,
each by name; a Markdown file lists its sections in file order, by heading
path, and a PDF is one row with its page count. A file that produced no text
is listed with the reason: no text, unreadable, or too large. A row is
indented two spaces per level and ends with a count in brackets: a folder's
files and sections, a file's sections or pages, a section's lines.

--depth N prints N levels: 1 is the top entries, 2 adds what is in them. The
default is the whole tree. With --json the tree is one document and always
whole; --depth is refused with it.

The command only reads the index. It runs no indexing, so the tree is what
the last idxr index made of the folder; it opens no model and sends nothing,
so a remote model that was not confirmed does not stop it; and it writes
nothing, not even to the index's directory. An index that another run is
writing, or that an older idxr made, is reported and left as it is: run idxr
index, which finishes or upgrades it.

contents uses the active workspace; --workspace NAME or IDXR_WORKSPACE
selects another. It has no --folder and ignores IDXR_FOLDER: a folder given
for one run is not a workspace.

A path printed here is the value of a file: filter, a folder's of a folder:
filter, and a section's heading of a section: filter: idxr ask
'file:"notes/plan.md" section:"Pricing / Decision" what does this say'.

The tree goes to standard output; a warning or an error goes to standard
error.

Exit status: 0 the tree was printed, also when the index holds no file; 1 the
configuration, workspace, folder, or index cannot be used; 2 usage error; 130
or 143 interrupted.

Flags:
  --workspace name  use the workspace with this name for this run
  --depth N         print N levels of the tree; not used with --json
  --json            write one JSON document to standard output
`

// contentsDocument is the --json output of contents, and of a usage error.
// Its keys are a contract; see documentVersion. Nodes is the whole tree: each
// node has "type" and "name", a folder "path", "files", "sections", and
// "children", a file "path", "kind", "status", "pages", and "children", and
// a section "file", "heading", "first_line", "last_line", and "page".
type contentsDocument struct {
	Version   int    `json:"version"`
	Command   string `json:"command"`
	OK        bool   `json:"ok"`
	Workspace string `json:"workspace"`
	Folder    string `json:"folder"`
	Nodes     []any  `json:"nodes"`
	Error     string `json:"error"`
}

// runContents prints the table of contents of the selected workspace's
// index. It does not open a session: a session opens the index for writing,
// takes its lock, builds the model clients, and applies the egress rule.
// This resolves the workspace's folder, opens the index read-only, and reads
// its outline, so it takes no lock, opens no model, and writes nothing.
func runContents(e *cmdEnv, args []string) int {
	c := &common{name: "contents", flags: flag.NewFlagSet("idxr contents", flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	var depthText string
	c.flags.StringVar(&c.workspace, "workspace", "", "")
	c.flags.StringVar(&c.folder, "folder", "", "")
	c.flags.BoolVar(&c.json, "json", false, "")
	c.flags.StringVar(&depthText, "depth", "", "")

	doc := contentsDocument{Version: documentVersion, Command: "contents", Nodes: []any{}}
	end := func(code int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			doc.OK, doc.Error = failure == "" && code == exitOK, failure
			if !doc.OK {
				// A failure carries no part of a tree.
				doc.Nodes = []any{}
			}
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return code
	}
	usage := func(problem string) int { return end(exitUsage, c.usage(problem)) }

	positional, err := interleaved(c.flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(e.stderr, contentsHelp)
		return exitOK
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return usage(sentence(err.Error()))
	}
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	depth := 0
	switch {
	case given["folder"]:
		return usage("--folder is not used with contents: a folder given for one run is not a workspace. Give --workspace")
	case len(positional) > 0:
		return usage("contents takes no argument; it prints the index of a workspace, chosen with --workspace")
	case c.workspaceProblem("") != "":
		return usage(c.workspaceProblem(""))
	case given["depth"]:
		// A positive number, and nothing else: no sign, no space.
		n, perr := strconv.Atoi(depthText)
		if perr != nil || n < 1 || strings.TrimLeft(depthText, "0123456789") != "" {
			return usage("--depth takes a positive number of levels, as in --depth 2")
		}
		if c.json {
			return usage("--depth is not used with --json: the document always holds the whole tree")
		}
		depth = n
	}

	cfg, _, root, failure := e.sourceRoot(strings.TrimSpace(c.workspace))
	if failure != "" {
		return end(exitFailure, failure)
	}
	doc.Folder = root
	name := ""
	if ws := cfg.SelectedWorkspace(); ws != nil {
		name = ws.Name
	}
	doc.Workspace = name

	tree, failure := readContents(e, root)
	switch {
	case failure != "" && e.ctx.Err() != nil:
		return end(e.interrupted(), "The command was interrupted. Nothing was printed and nothing was changed.")
	case failure != "":
		return end(exitFailure, failure)
	}
	doc.Nodes = tree.Document()
	if c.json {
		return end(exitOK, "")
	}
	if tree.Files == 0 {
		// The tree of an index with no file is no row at all. Say why
		// standard output is empty, where a person reads it.
		e.say("The index of " + root + " holds no file. Run idxr index after putting Markdown, PDF, text, HTML, DOCX, or EPUB files in the folder.")
		return exitOK
	}
	if err := tree.WriteText(e.stdout, depth); err != nil {
		e.say("The result could not be written: " + err.Error())
		return exitFailure
	}
	return exitOK
}

// readContents reads the outline of the index of the folder root, without
// writing: the index is opened as an immutable file. failure is a sentence
// that names what is wrong and the next step, and "" when the tree was read.
func readContents(e *cmdEnv, root string) (tree *contents.Tree, failure string) {
	store, failure := openIndexReadOnly(e, root, "contents")
	if failure != "" {
		return nil, failure
	}
	defer store.Close()
	files, err := store.Outline(e.ctx)
	if err != nil {
		return nil, unreadIndex(store, root, "contents", err)
	}
	return contents.Build(files), ""
}

// rebuildIndexHint is the next step for an index that cannot be read.
const rebuildIndexHint = "Remove it with idxr cache remove, then run idxr index to make a new one."

// openIndexReadOnly opens the index of the folder root for a command that
// only reads it: as an immutable file, so nothing is written, no lock is
// taken, and nothing is created or upgraded. command is the command that
// reads, for the sentence that says to run it again. failure is a sentence
// that names what is wrong and the next step, and "" when the index is
// open; the caller closes it.
func openIndexReadOnly(e *cmdEnv, root, command string) (store *index.Store, failure string) {
	cacheBase, err := index.CacheBase(e.cacheBase)
	if err != nil {
		return nil, sentence(err.Error()) + "."
	}
	_, file := index.Location(cacheBase, root)
	const noIndex = "There is no index of %s yet. Run idxr index to make one."
	info, err := os.Lstat(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, fmt.Sprintf(noIndex, root)
	case err != nil:
		return nil, "The index of " + root + " cannot be read. Run idxr doctor to check it."
	case !info.Mode().IsRegular():
		return nil, "The index of " + root + " is not a regular file and was left as it is."
	case info.Size() == 0:
		// Created and never filled: not an index.
		return nil, fmt.Sprintf(noIndex, root)
	}

	store, err = index.OpenReadOnly(file)
	var (
		schema *index.SchemaError
		newer  *index.NewerSchemaError
		broken *index.DamagedError
	)
	switch {
	case errors.Is(err, index.ErrPendingWAL):
		return nil, "The index of " + root + " has a write-ahead log pending: another run has the index open, or an indexing run was interrupted. " +
			"It was left as it is. Wait for the other run, or run idxr index to finish it."
	case errors.As(err, &newer):
		return nil, fmt.Sprintf("The index of %s was written by a newer build of idxr (schema %s, this build uses %d). It was left as it is. "+
			"Use the newer idxr, or remove the index with idxr cache remove and run idxr index.",
			root, schemaNumber(newer.Found), newer.Build)
	case errors.As(err, &schema):
		next := "Run idxr index, which rebuilds it."
		if schema.Plan != nil && !schema.Plan.Destructive {
			next = "Run idxr index, which upgrades it in place."
		}
		return nil, fmt.Sprintf("The index of %s was written by another version of idxr (schema %s, this build uses %s). It was left as it is. %s",
			root, schemaNumber(schema.Found), index.SchemaVersion, next)
	case errors.As(err, &broken):
		return nil, "The index of " + root + " is damaged: " + safetext.Truncate(safetext.Line(broken.Reason), 200) + ". " + rebuildIndexHint
	case err != nil:
		return nil, "The index of " + root + " cannot be read. Run idxr doctor to check it."
	}
	// The first indexing run records the folder. Without it the file is an
	// index that was only ever created.
	recorded, err := store.Meta(index.MetaRootPath)
	switch {
	case err != nil:
		failure = unreadIndex(store, root, command, err)
	case recorded == "":
		failure = fmt.Sprintf(noIndex, root)
	}
	if failure != "" {
		store.Close()
		return nil, failure
	}
	return store, ""
}

// schemaNumber is a schema version for a message: a short number as it is,
// "none" when absent, and "unknown" for anything else, because the stored
// value can hold any text and is not shown.
func schemaNumber(found string) string {
	switch {
	case found == "":
		return "none"
	case len(found) > 20 || strings.Trim(found, "0123456789") != "":
		return "unknown"
	}
	return found
}

// writtenMeanwhile says that the index was written while command read it.
func writtenMeanwhile(root, command string) string {
	return "The index of " + root + " was written by another run while it was read. Run idxr " + command + " again."
}

// unreadIndex reports a read of an index opened read-only that failed. An
// immutable read takes no lock, so an index another run wrote meanwhile is
// not known to be damaged.
func unreadIndex(store *index.Store, root, command string, err error) string {
	if store.Changed() {
		return writtenMeanwhile(root, command)
	}
	// The cause can quote stored metadata or a passage, so it is not put in
	// the message: a person checks the index with idxr doctor.
	return "The index of " + root + " cannot be read. Run idxr doctor to check it. " + rebuildIndexHint
}
