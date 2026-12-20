package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/export"
	"idxr/internal/index"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
)

const sessionsHelp = `idxr sessions manages the stored conversations: the ones the terminal chat
saves, and the ones idxr ask --session adds to.

Usage:
  idxr sessions list [--all] [--json]                    list the workspace's conversations
  idxr sessions show ID [--json]                         print one conversation
  idxr sessions export ID --out FILE [--force] [--json]  write one as a Markdown file
  idxr sessions delete ID [--json]                       delete one

The conversations are kept in sessions.db under the state directory, readable
by you alone. A conversation holds its questions, its answers, the model that
wrote them, what the prompts cost, and the place of each cited source: the
path, the lines or the page, and the heading. It holds no passage text, no
key, and no password. At most 100 conversations are kept for a workspace and
200 exchanges in a conversation; the oldest is dropped when another is saved.

list shows the active workspace's conversations, newest first: the id, the
time, the number of exchanges, and the first question. --workspace NAME, or
IDXR_WORKSPACE, selects another workspace. A conversation belongs to the
workspace's folder, so a renamed workspace keeps its conversations, and a
removed one leaves them behind: --all lists every conversation in the store,
and marks the ones whose folder no workspace names. show, export, and delete
find an id in any workspace.

export writes the whole answers of the conversation in the form of a saved
answer; a source is its reference line, because the passage is not stored. A
last line names the exchanges left out because they are partial or are not a
written answer. FILE must be outside the folder the conversation is about and
outside every workspace's folder, and a file that exists is refused unless
--force is given. delete removes the conversation with its bookmarks and
nothing else: no exported file and no note. It does not ask, because the id is
explicit.

--folder is refused, and so is IDXR_FOLDER: a folder given for one run is not
a workspace, and its conversations are not kept.

The list and the conversation go to standard output; everything else goes to
standard error. With no store yet, list prints nothing.

Exit status: 0 done, 1 the id is unknown, the store cannot be read, or the
file cannot be written, 2 usage error.

Flags:
`

// sessionsDocument is the --json output of the sessions command. Its keys
// are a contract; see documentVersion. Action is the subcommand, and says
// which of the other keys are present: list has sessions; show has session,
// the record, and exchanges; export has file and session, the id; delete has
// session, the id. A failure carries error.
type sessionsDocument struct {
	Version   int               `json:"version"`
	Command   string            `json:"command"`
	Action    string            `json:"action"`
	Sessions  *[]sessionRecord  `json:"sessions,omitempty"`
	Session   any               `json:"session,omitempty"`
	Exchanges *[]exchangeRecord `json:"exchanges,omitempty"`
	File      string            `json:"file,omitempty"`
	Error     string            `json:"error"`
}

// sessionRecord is one session in a document. The times are RFC 3339, UTC.
type sessionRecord struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Folder    string `json:"folder"`
	// Orphaned says no workspace names the session's folder any more.
	Orphaned  bool   `json:"orphaned"`
	Title     string `json:"title"`
	Created   string `json:"created"`
	Updated   string `json:"updated"`
	Exchanges int    `json:"exchanges"`
}

type exchangeRecord struct {
	Number         int            `json:"number"`
	Question       string         `json:"question"`
	Answer         string         `json:"answer"`
	Body           string         `json:"body"`
	Note           string         `json:"note"`
	Model          string         `json:"model"`
	Origin         string         `json:"origin"`
	Partial        bool           `json:"partial"`
	At             string         `json:"at"`
	PromptTokens   int            `json:"prompt_tokens"`
	ContextTokens  int            `json:"context_tokens"`
	AnswerTokens   int            `json:"answer_tokens"`
	SourcesUsed    int            `json:"sources_used"`
	SourcesDropped int            `json:"sources_dropped"`
	Citations      []sourceRecord `json:"citations"`
}

// sourceRecord is one cited source of a stored exchange. It has no text: the
// passage is not stored.
type sourceRecord struct {
	Number    int    `json:"number"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Locator   string `json:"locator"`
	FirstLine int    `json:"first_line"`
	LastLine  int    `json:"last_line"`
	Page      int    `json:"page"`
	Heading   string `json:"heading"`
}

const stamp = "2006-01-02 15:04"

func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// titleRunes is how much of the first question a list shows.
const titleRunes = 72

func newSessionRecord(s conversation.Session, orphaned bool) sessionRecord {
	return sessionRecord{ID: s.ID, Workspace: s.Workspace, Folder: s.Folder, Orphaned: orphaned,
		Title: s.Title(titleRunes), Created: utc(s.Created), Updated: utc(s.Updated), Exchanges: s.Exchanges}
}

func newExchangeRecord(n int, e conversation.Exchange) exchangeRecord {
	r := exchangeRecord{Number: n, Question: e.Question, Answer: e.Answer, Body: string(e.Body), Note: e.Note,
		Model: e.Model, Origin: e.Origin, Partial: e.Partial, At: utc(e.At),
		PromptTokens: e.Cost.Prompt, ContextTokens: e.Cost.Context, AnswerTokens: e.Cost.Answer,
		SourcesUsed: e.Cost.Used, SourcesDropped: e.Cost.Dropped, Citations: []sourceRecord{}}
	for _, c := range e.Citations {
		r.Citations = append(r.Citations, sourceRecord{Number: c.Number, Path: c.Path, Kind: c.Kind, Locator: c.Locator(),
			FirstLine: c.FirstLine, LastLine: c.LastLine, Page: c.Page, Heading: c.Heading})
	}
	return r
}

// interleaved parses flags that may come before, between, and after the
// positional arguments, and returns the positional ones. "--" ends the
// flags: everything after it is positional.
func interleaved(flags *flag.FlagSet, args []string) ([]string, error) {
	var tail []string
	for i, a := range args {
		if a == "--" {
			args, tail = args[:i], args[i+1:]
			break
		}
	}
	var positional []string
	for {
		if err := flags.Parse(args); err != nil {
			return positional, err
		}
		rest := flags.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
	return append(positional, tail...), nil
}

// sessionsArity is how many arguments each subcommand takes after its name.
var sessionsArity = map[string]int{"list": 0, "show": 1, "export": 1, "delete": 1}

// folderKey is the folder a workspace's sessions are stored under: where the
// folder really is, as the session that indexes it resolves it. A folder
// that is not there now is compared by its name.
func folderKey(folder string) string {
	if root, err := index.ResolveRoot(folder); err == nil {
		return root
	}
	if abs, err := filepath.Abs(folder); err == nil {
		return abs
	}
	return filepath.Clean(folder)
}

// storeFailure turns a store error into a sentence.
func storeFailure(err error) string {
	return "The session store cannot be used: " + sentence(err.Error()) + "."
}

// unknownSession is the refusal of an id the store does not hold. The id is
// an argument, so it is quoted and cut before it is shown.
func unknownSession(id string) string {
	return "There is no session " + strconv.Quote(safetext.Truncate(id, 40)) + ". Run idxr sessions list to see the sessions; --all shows every workspace's."
}

func runSessions(e *cmdEnv, args []string) int {
	c := newReportFlags("sessions")
	all := c.flags.Bool("all", false, "with list, show every session in the store, of every workspace and of none")
	outFile := c.flags.String("out", "", "with export, the `file` to write, outside the folder")
	force := c.flags.Bool("force", false, "with export, replace the file when it exists")
	doc := sessionsDocument{Version: documentVersion, Command: "sessions"}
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
	usage := func(problem string) int { return end(exitUsage, c.usage(problem)) }

	positional, err := interleaved(c.flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		c.flags.SetOutput(e.stderr)
		fmt.Fprint(e.stderr, sessionsHelp)
		c.flags.PrintDefaults()
		return exitOK
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return usage(sentence(err.Error()))
	}
	if len(positional) == 0 {
		return usage("Give a subcommand: list, show, export, or delete")
	}
	sub := positional[0]
	want, known := sessionsArity[sub]
	if !known {
		return usage("Unknown subcommand " + strconv.Quote(safetext.Truncate(sub, 40)) + "; give list, show, export, or delete")
	}
	doc.Action = sub
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case given["folder"]:
		return usage("--folder is not used with sessions: a folder given for one run is not a workspace, and its conversations are not kept. Give --workspace")
	case strings.TrimSpace(e.env("IDXR_FOLDER")) != "":
		return usage("IDXR_FOLDER is set, and a folder given for one run is not a workspace: its conversations are not kept. Unset it for this command")
	case c.workspaceProblem("") != "":
		return usage(c.workspaceProblem(""))
	case len(positional)-1 != want && sub == "list":
		return usage("list takes no argument")
	case len(positional)-1 != want:
		return usage("Give one session id: idxr sessions " + sub + " ID")
	case given["all"] && sub != "list":
		return usage("--all is only used with list")
	case (given["out"] || given["force"]) && sub != "export":
		return usage("--out and --force are only used with export")
	case sub == "export" && !given["out"]:
		return usage("Give the file to write: idxr sessions export ID --out FILE")
	}
	if sub == "export" {
		if problem := outProblem(true, *outFile, *force); problem != "" {
			return usage(problem)
		}
	}

	// The workspaces: the selected one scopes a list, and all of them say
	// which sessions are orphaned and where an export may not be written.
	path := e.configPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return end(exitFailure, sentence(err.Error())+".")
		}
		path = p
	}
	cfg, _, err := config.Load(path)
	if err != nil {
		return end(exitFailure, sentence(err.Error())+".")
	}
	name := strings.TrimSpace(c.workspace)
	if name == "" {
		name = strings.TrimSpace(e.env("IDXR_WORKSPACE"))
	}
	if name != "" {
		if err := cfg.Select(name); err != nil {
			var unknown *config.UnknownWorkspaceError
			if errors.As(err, &unknown) {
				return end(exitFailure, workspaceListHint(unknown))
			}
			return end(exitFailure, sentence(err.Error())+".")
		}
	}
	named := map[string]bool{}
	for _, w := range cfg.Workspaces {
		named[folderKey(w.Folder)] = true
	}

	dir := idxsession.StateDir(e.stateDir)
	// idxr writes nothing inside a folder it indexes, and opening the store
	// makes files beside it.
	for _, w := range cfg.Workspaces {
		if root := folderKey(w.Folder); dir != "" && index.Contains(root, dir) {
			return end(exitFailure, "The state directory "+dir+" is inside the folder "+root+" of the workspace "+w.Name+
				", and idxr writes nothing inside an indexed folder. Move it with XDG_STATE_HOME.")
		}
	}
	store, err := conversation.OpenExisting(dir)
	switch {
	case errors.Is(err, conversation.ErrNoStore) && sub == "list":
		// A machine with no store has no session: an empty list.
		if c.json {
			doc.Sessions = &[]sessionRecord{}
		}
		return end(exitOK, "")
	case errors.Is(err, conversation.ErrNoStore):
		return end(exitFailure, unknownSession(positional[1]))
	case err != nil:
		return end(exitFailure, storeFailure(err))
	}
	defer store.Close()
	// A read or a delete is short; it is not left half done by an interrupt,
	// and a store another run holds is waited for, not forever.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), 30*time.Second)
	defer cancel()
	if e.ctx.Err() != nil {
		return end(e.interrupted(), interruptedText)
	}

	if sub == "list" {
		var list []conversation.Session
		if *all {
			list, err = store.ListAll(ctx)
		} else {
			w := cfg.SelectedWorkspace()
			if w == nil {
				return end(exitFailure, "The configuration holds no workspace, so there is none to list the sessions of. "+
					"Run idxr sessions list --all to see every session in the store.")
			}
			list, err = store.List(ctx, folderKey(w.Folder))
		}
		if err != nil {
			return end(exitFailure, storeFailure(err))
		}
		records := []sessionRecord{}
		for _, s := range list {
			records = append(records, newSessionRecord(s, !named[s.Folder]))
		}
		doc.Sessions = &records
		if !c.json {
			if _, err := io.WriteString(e.stdout, sessionsList(list, named, *all)); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return end(exitOK, "")
	}

	id := positional[1]
	sess, exchanges, err := store.Get(ctx, id)
	switch {
	case errors.Is(err, conversation.ErrNotFound):
		return end(exitFailure, unknownSession(id))
	case err != nil:
		return end(exitFailure, storeFailure(err))
	}

	switch sub {
	case "show":
		records := []exchangeRecord{}
		for i, ex := range exchanges {
			records = append(records, newExchangeRecord(i+1, ex))
		}
		doc.Session, doc.Exchanges = newSessionRecord(sess, !named[sess.Folder]), &records
		if !c.json {
			if _, err := io.WriteString(e.stdout, sessionText(sess, exchanges, !named[sess.Folder])); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return end(exitOK, "")

	case "delete":
		switch err := store.Delete(ctx, id); {
		case errors.Is(err, conversation.ErrNotFound):
			return end(exitFailure, unknownSession(id))
		case err != nil:
			return end(exitFailure, storeFailure(err))
		}
		doc.Session = sess.ID
		e.say("Deleted the session " + sess.ID + " with its " + plural(len(exchanges), "exchange", "exchanges") +
			". No exported file and no note was removed.")
		return end(exitOK, "")
	}

	// export. The file is kept out of the folder the conversation is about,
	// which is the rule of every export, and out of every workspace's
	// folder: idxr writes nothing inside a folder it indexes.
	doc.Session = sess.ID
	dest, refusal := resolveOut(*outFile, sess.Folder, *force)
	switch {
	case refusal == nil:
	case refusal.status == exitUsage && index.Contains(sess.Folder, index.ResolveExisting(mustAbs(*outFile))):
		// A file that cannot be written, not a mistake in the command line.
		return end(exitFailure, refusal.text)
	case refusal.status == exitUsage:
		return usage(strings.TrimSuffix(refusal.text, "."))
	default:
		return end(refusal.status, refusal.text)
	}
	for _, w := range cfg.Workspaces {
		if root := folderKey(w.Folder); index.Contains(root, dest) {
			return end(exitFailure, "The file given with --out, "+dest+", is inside the folder "+root+
				" of the workspace "+w.Name+". idxr writes nothing inside an indexed folder; choose a path outside it.")
		}
	}
	// The writer holds the rule against the directory it opens. A folder
	// that is not there any more, which is what a removed workspace can
	// leave, has nothing to be inside of.
	keepOut := sess.Folder
	if _, err := os.Stat(keepOut); errors.Is(err, os.ErrNotExist) {
		keepOut = ""
	}
	data := []byte(conversation.Markdown(sess, exchanges, time.Local))
	if err := export.WriteOutside(dest, data, *force, keepOut); err != nil {
		if errors.Is(err, export.ErrInsideFolder) {
			err = errors.New("it is inside the folder " + sess.Folder)
		}
		return end(exitFailure, "The conversation could not be written to "+dest+": "+sentence(err.Error())+".")
	}
	doc.File = dest
	whole := 0
	for _, ex := range exchanges {
		if ex.Whole() {
			whole++
		}
	}
	e.say(fmt.Sprintf("Wrote %s: %d of %s.", dest, whole, plural(len(exchanges), "exchange", "exchanges")))
	return end(exitOK, "")
}

// mustAbs is the --out value as resolveOut reads it: the home directory
// expanded and the path made absolute. A value it cannot read is returned as
// it is; resolveOut has refused it already.
func mustAbs(out string) string {
	expanded, err := config.ExpandHome(out)
	if err != nil {
		return out
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return expanded
	}
	return abs
}

// env reads one environment variable, or "" when the run has none.
func (e *cmdEnv) env(name string) string {
	if e.getenv == nil {
		return ""
	}
	return e.getenv(name)
}

// sessionsList is the text of list: one session per line, newest first, with
// the id, the local time it was last added to, the number of exchanges, and
// the first question. With all, the workspace name comes before the
// question, and a session whose folder no workspace names is marked.
func sessionsList(list []conversation.Session, named map[string]bool, all bool) string {
	var b strings.Builder
	for _, s := range list {
		fmt.Fprintf(&b, "%s  %s  %3d  ", safetext.Line(s.ID), s.Updated.Local().Format(stamp), s.Exchanges)
		if all {
			name := safetext.Line(s.Workspace)
			if !named[s.Folder] {
				name += " (no workspace: " + safetext.Line(s.Folder) + ")"
			}
			b.WriteString(name + "  ")
		}
		b.WriteString(safetext.Line(s.Title(titleRunes)))
		b.WriteString("\n")
	}
	return b.String()
}

// sessionText is the text of show: the session, then each exchange with its
// question, its answer or the sentence for what it ended as, its note, and
// its sources. Everything in it was stored from a question, a model, or a
// file name, and is cleaned of what a terminal would act on.
func sessionText(s conversation.Session, exchanges []conversation.Exchange, orphaned bool) string {
	var b strings.Builder
	workspace := safetext.Line(s.Workspace)
	if orphaned {
		workspace += " (no workspace names this folder now)"
	}
	fmt.Fprintf(&b, "session %s\nworkspace %s\nfolder %s\ncreated %s, updated %s, %s\n", s.ID, workspace, safetext.Line(s.Folder),
		s.Created.Local().Format(stamp), s.Updated.Local().Format(stamp), plural(len(exchanges), "exchange", "exchanges"))
	for i, ex := range exchanges {
		fmt.Fprintf(&b, "\n%d. %s", i+1, ex.At.Local().Format(stamp))
		if ex.Model != "" {
			fmt.Fprintf(&b, "  %s (%s)", safetext.Line(ex.Model), safetext.Line(ex.Origin))
		}
		if ex.Partial {
			b.WriteString("  [partial]")
		}
		b.WriteString("\n> " + strings.ReplaceAll(strings.TrimSpace(safetext.Display(ex.Question)), "\n", "\n> ") + "\n\n")
		if text := strings.TrimSpace(safetext.Display(ex.Answer)); ex.Body == conversation.Prose && text != "" {
			b.WriteString(text + "\n")
		} else if ex.Body == conversation.Prose {
			b.WriteString("(no answer text)\n")
		} else {
			b.WriteString(ex.Body.Sentence() + "\n")
		}
		if ex.Note != "" {
			b.WriteString("note: " + safetext.Line(ex.Note) + "\n")
		}
		for j, c := range ex.Citations {
			if j == 0 {
				b.WriteString("\n")
			}
			b.WriteString(citationLine(citationDocument{Number: c.Number, Path: c.Path, Locator: c.Locator(), Heading: c.Heading, kind: c.Kind}) + "\n")
		}
	}
	return b.String()
}
