package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"idxr/internal/config"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
	"idxr/internal/web"
)

const webHelp = `idxr web keeps readable local copies of web pages in a workspace, as
Markdown files that idxr indexes and cites like any note.

Usage:
  idxr web add <url> [flags]     add a page to the list
  idxr web remove <url> [flags]  take a page off the list
  idxr web sync [flags]          fetch the pages and update the files
  idxr web status [flags]        show the list and the last sync

The pages go to the Web folder inside the workspace's folder, one Markdown
file per page: the title, a Source line with the final URL, and the main
text. A hidden state database in that folder, .idxr-web.db, holds the list
of added URLs and what was written. The list lives only there: deleting the
Web folder, or losing the state, loses the list, and the URLs must be added
again; an add after a lost state says so. This is one of the four places
idxr writes inside a folder it indexes; the others are the Google Docs and
Drive PDFs folders of idxr google and the Database folder of idxr db.

A sync fetches each added URL and, one level deep, the links in its main
text that stay on the same host: at most 50 links per URL and 200 pages per
run. It reads robots.txt, makes one request at a time, waits one second
between two requests to a host (or the site's Crawl-delay, up to ten
seconds), and connects only to public addresses, never to this machine or
the local network. A page is static HTML of at most 5 MiB; no JavaScript is
run, and no cookie or login is used.

A page that did not change is not rewritten. A page that answers 404 or 410
is removed, and so is a page that no added URL keeps any more. A page that
fails for now keeps its file, and the run goes on. Only files this command
wrote are ever replaced or removed; any other file in Web is left alone and
named. Run idxr index after a sync to search the pages.

web uses the active workspace; --workspace NAME or IDXR_WORKSPACE selects
another. It has no --folder and ignores IDXR_FOLDER: a folder given for one
run is not a workspace. It opens no index and no model, so a remote model
that was not confirmed does not stop it.

The summary goes to standard output; progress and one line per problem go
to standard error.

Exit status: 0 the command completed, also when a page failed; 1 the
configuration, workspace, folder, state, or lock cannot be used, or the URL
to remove is not on the list; 2 usage error, such as a URL that is not http
or https; 130 or 143 interrupted.

Flags:
  --workspace name  use the workspace with this name for this run
  --dry-run         with sync: fetch and report what would change; write nothing
  --json            write one JSON document to standard output
`

// webSeed is one added URL in the JSON documents.
type webSeed struct {
	URL       string `json:"url"`
	Page      string `json:"page"`
	LastFetch string `json:"last_fetch"`
	Error     string `json:"error"`
}

// webDocument is the --json output of web add, remove, and status, and of a
// usage error. Its keys are a contract; see documentVersion.
type webDocument struct {
	Version  int       `json:"version"`
	Command  string    `json:"command"`
	Action   string    `json:"action"`
	OK       bool      `json:"ok"`
	Folder   string    `json:"folder"`
	Seeds    []webSeed `json:"seeds"`
	Pages    int       `json:"pages"`
	Problems []string  `json:"problems"`
	Error    string    `json:"error"`
}

// webStatusDocument is the --json output of web status.
type webStatusDocument struct {
	Version   int       `json:"version"`
	Command   string    `json:"command"`
	Action    string    `json:"action"`
	OK        bool      `json:"ok"`
	Folder    string    `json:"folder"`
	Seeds     []webSeed `json:"seeds"`
	Pages     int       `json:"pages"`
	LastSync  string    `json:"last_sync"`
	LastError string    `json:"last_error"`
	Problems  []string  `json:"problems"`
	Error     string    `json:"error"`
}

// webSyncDocument is the --json output of web sync.
type webSyncDocument struct {
	Version    int      `json:"version"`
	Command    string   `json:"command"`
	Action     string   `json:"action"`
	OK         bool     `json:"ok"`
	Folder     string   `json:"folder"`
	Fetched    int      `json:"fetched"`
	Unchanged  int      `json:"unchanged"`
	Written    int      `json:"written"`
	Removed    int      `json:"removed"`
	Considered int      `json:"considered"`
	Dropped    int      `json:"dropped"`
	DryRun     bool     `json:"dry_run"`
	Problems   []string `json:"problems"`
	Error      string   `json:"error"`
}

// webArity is how many arguments each subcommand takes after its name.
var webArity = map[string]int{"add": 1, "remove": 1, "sync": 0, "status": 0}

func webSeeds(list []web.SeedStatus) []webSeed {
	out := make([]webSeed, 0, len(list))
	for _, s := range list {
		row := webSeed{URL: s.URL, Page: s.Page, Error: s.Error}
		if !s.Attempted.IsZero() {
			row.LastFetch = s.Attempted.UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	return out
}

func runWeb(e *cmdEnv, args []string) int {
	c := &common{name: "web", flags: flag.NewFlagSet("idxr web", flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	var dryRun bool
	c.flags.StringVar(&c.workspace, "workspace", "", "")
	c.flags.StringVar(&c.folder, "folder", "", "")
	c.flags.BoolVar(&c.json, "json", false, "")
	c.flags.BoolVar(&dryRun, "dry-run", false, "")

	// The three documents share their first keys; write fills whichever
	// one the action has.
	doc := webDocument{Version: documentVersion, Command: "web", Seeds: []webSeed{}, Problems: []string{}}
	status := webStatusDocument{Version: documentVersion, Command: "web", Action: "status", Seeds: []webSeed{}, Problems: []string{}}
	sync := webSyncDocument{Version: documentVersion, Command: "web", Action: "sync", Problems: []string{}}
	end := func(code int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			ok := failure == "" && code == exitOK
			var v any
			switch doc.Action {
			case "sync":
				sync.OK, sync.Error, sync.Folder, sync.Problems = ok, failure, doc.Folder, doc.Problems
				v = sync
			case "status":
				status.OK, status.Error, status.Folder, status.Problems = ok, failure, doc.Folder, doc.Problems
				status.Seeds, status.Pages = doc.Seeds, doc.Pages
				v = status
			default:
				doc.OK, doc.Error = ok, failure
				v = doc
			}
			if err := e.writeDocument(v); err != nil {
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
		fmt.Fprint(e.stderr, webHelp)
		return exitOK
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return usage(sentence(err.Error()))
	}
	if len(positional) == 0 {
		return usage("Give a subcommand: add, remove, sync, or status")
	}
	sub := positional[0]
	if sub == "help" {
		fmt.Fprint(e.stderr, webHelp)
		return exitOK
	}
	want, known := webArity[sub]
	if !known {
		return usage("Unknown subcommand " + strconv.Quote(safetext.Truncate(sub, 40)) + "; give add, remove, sync, or status")
	}
	doc.Action = sub
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case given["folder"]:
		return usage("--folder is not used with web: a folder given for one run is not a workspace and has no Web folder. Give --workspace")
	case c.workspaceProblem("") != "":
		return usage(c.workspaceProblem(""))
	case given["dry-run"] && sub != "sync":
		return usage("--dry-run is only used with sync")
	case len(positional)-1 != want && want == 0:
		return usage(sub + " takes no argument")
	case len(positional)-1 != want:
		return usage("Give one URL: idxr web " + sub + " <url>")
	}
	target := ""
	if want == 1 {
		// The URL is checked before anything is read or written.
		target, err = web.NormalizeURL(positional[1])
		var bad *web.URLError
		switch {
		case errors.As(err, &bad) && sub == "add":
			return usage("That is not a URL to add: " + bad.Reason)
		case err != nil:
			// A remove of something that is not a URL names it as it was
			// given: it is not on the list.
			target = positional[1]
		}
	}

	root, failure := e.webRoot(strings.TrimSpace(c.workspace))
	if failure != "" {
		return end(exitFailure, failure)
	}
	folder := filepath.Join(root, web.Folder)
	doc.Folder = folder
	opts := web.Options{Root: root, Version: version, DryRun: dryRun, Transport: e.webTransport, Wait: e.webWait}
	problems := func(lines []string) {
		for _, p := range lines {
			doc.Problems = append(doc.Problems, p)
			e.say(p)
		}
	}
	notes := func(lines []string) {
		for _, n := range lines {
			e.say(n)
		}
	}
	text := func(s string) int {
		if !c.json {
			if _, err := io.WriteString(e.stdout, s); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return end(exitOK, "")
	}

	switch sub {
	case "add":
		ch, err := web.Add(e.ctx, opts, target)
		problems(ch.Problems)
		doc.Seeds, doc.Pages = webSeeds(ch.Seeds), ch.Pages
		var bad *web.URLError
		switch {
		case errors.As(err, &bad):
			return usage("That is not a URL to add: " + bad.Reason)
		case err != nil:
			return end(exitFailure, webFailure(err))
		}
		notes(ch.Notes)
		if ch.Duplicate {
			return text(fmt.Sprintf("%s is already added; nothing changed.\n", safetext.Line(ch.URL)))
		}
		return text(fmt.Sprintf("Added %s. %s in %s. Run idxr web sync to fetch it.\n",
			safetext.Line(ch.URL), plural(len(ch.Seeds), "URL is", "URLs are"), safetext.Line(folder)))

	case "remove":
		ch, err := web.Remove(e.ctx, opts, target)
		problems(ch.Problems)
		doc.Seeds, doc.Pages = webSeeds(ch.Seeds), ch.Pages
		var missing *web.NotSeedError
		switch {
		case errors.As(err, &missing):
			return end(exitFailure, missing.URL+" is not an added URL. Run idxr web status to see the list.")
		case err != nil:
			return end(exitFailure, webFailure(err))
		}
		notes(ch.Notes)
		return text(fmt.Sprintf("Removed %s. %s in %s.\n",
			safetext.Line(ch.URL), plural(len(ch.Seeds), "URL is", "URLs are"), safetext.Line(folder)))

	case "status":
		st, err := web.ReadStatus(e.ctx, opts)
		if err != nil {
			if web.IsDamaged(err) {
				return end(exitFailure, sentence(err.Error())+". The next idxr web add or sync moves it aside and makes a new one; its added URLs must then be added again.")
			}
			return end(exitFailure, webFailure(err))
		}
		doc.Seeds, doc.Pages = webSeeds(st.Seeds), st.Pages
		status.LastError = st.LastError
		last := "never; run idxr web sync"
		if !st.LastSync.IsZero() {
			status.LastSync = st.LastSync.UTC().Format(time.RFC3339)
			last = st.LastSync.Local().Format("2006-01-02 15:04:05 -0700")
		}
		var b strings.Builder
		rows := [][2]string{{"folder", folder}, {"urls", fmt.Sprint(len(st.Seeds))}, {"pages", fmt.Sprint(st.Pages)}, {"last sync", last}}
		if st.LastError != "" {
			rows = append(rows, [2]string{"last error", st.LastError})
		}
		for _, r := range rows {
			fmt.Fprintf(&b, "%-10s  %s\n", r[0], safetext.Line(r[1]))
		}
		for _, s := range st.Seeds {
			line := s.URL
			switch {
			case s.Error != "":
				line += "  (" + s.Error + ")"
			case s.Attempted.IsZero():
				line += "  (not fetched yet)"
			case s.Page != "" && s.Page != s.URL:
				line += "  -> " + s.Page
			}
			fmt.Fprintf(&b, "  %s\n", safetext.Line(line))
		}
		return text(b.String())
	}

	// sync
	sync.DryRun = dryRun
	verb := "syncing "
	if dryRun {
		verb = "checking "
	}
	e.say(verb + folder)
	opts.Progress = func(p web.Progress) {
		e.say(fmt.Sprintf("fetching %d: %s", p.Done, p.URL))
	}
	res, err := web.Sync(e.ctx, opts)
	sync.Fetched, sync.Unchanged, sync.Written, sync.Removed = res.Fetched, res.Unchanged, res.Written, res.Removed
	sync.Considered, sync.Dropped = res.Considered, res.Dropped
	problems(res.Problems)
	notes(res.Notes)
	if err != nil {
		if e.ctx.Err() != nil {
			return end(e.interrupted(), "The web sync was interrupted. "+
				plural(res.Written, "page was", "pages were")+" written before it stopped; the next run goes on.")
		}
		return end(exitFailure, webFailure(err))
	}
	return text(webSummary(folder, res, dryRun) + "\n")
}

// webRoot resolves the folder of the workspace a web command works on.
func (e *cmdEnv) webRoot(workspace string) (root, failure string) {
	_, _, root, failure = e.sourceRoot(workspace)
	return root, failure
}

// sourceRoot loads the configuration, lays the workspace selection over it,
// and resolves the workspace's folder, for a command that works on a
// workspace and sends no note to a model: a source command, web or google,
// and contents. It opens no index and builds no model client, and it does
// not apply the egress rule. A folder given for one run with IDXR_FOLDER is
// not used.
func (e *cmdEnv) sourceRoot(workspace string) (cfg config.Config, path, root, failure string) {
	return e.sourceRootFor(workspace, openFailure(idxsession.ErrNoConfig))
}

// sourceRootFor is sourceRoot with the sentence to use when there is no
// configuration file. The google commands name their own setup step in it.
func (e *cmdEnv) sourceRootFor(workspace, noConfig string) (cfg config.Config, path, root, failure string) {
	return e.rootWith(e.getenv, workspace, noConfig)
}

// workspaceRoot is sourceRoot for a command that reads a workspace and takes
// no folder: IDXR_FOLDER is not read at all. sourceRoot ignores the folder
// the variable names but, because a folder for one run is not a workspace,
// also leaves out the workspace's own settings while it is set; a command
// that runs with those settings, such as the relevance floor of related,
// must not lose them to a variable it ignores. --workspace and
// IDXR_WORKSPACE select the workspace as they do everywhere.
func (e *cmdEnv) workspaceRoot(workspace string) (cfg config.Config, path, root, failure string) {
	getenv := func(key string) string {
		if key == "IDXR_FOLDER" || e.getenv == nil {
			return ""
		}
		return e.getenv(key)
	}
	return e.rootWith(getenv, workspace, openFailure(idxsession.ErrNoConfig))
}

// rootWith resolves the workspace of a run with the environment getenv.
func (e *cmdEnv) rootWith(getenv func(string) string, workspace, noConfig string) (cfg config.Config, path, root, failure string) {
	path = e.configPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return cfg, "", "", sentence(err.Error()) + "."
		}
		path = p
	}
	file, exists, err := config.Load(path)
	if err != nil {
		return cfg, path, "", sentence(err.Error()) + "."
	}
	if !exists {
		return cfg, path, "", noConfig
	}
	var over config.Overrides
	if workspace != "" {
		over.Workspace = &workspace
	}
	cfg, err = config.Apply(file, getenv, over)
	if err != nil {
		return cfg, path, "", keyed(err)
	}
	ws := cfg.SelectedWorkspace()
	if ws == nil || strings.TrimSpace(ws.Folder) == "" {
		return cfg, path, "", "The configuration holds no workspace. Run idxr --setup in a terminal to add the first one, " +
			"or add one with idxr workspace add NAME FOLDER."
	}
	root, err = idxsession.CheckFolder(ws.Folder, e.cacheBase, path, e.stateDir)
	if err != nil {
		return cfg, path, "", sentence(err.Error()) + "."
	}
	return cfg, path, root, ""
}

// webFailure turns a web error into a sentence that names what to do.
func webFailure(err error) string {
	var newer *web.NewerStateError
	switch {
	case errors.Is(err, web.ErrBusy):
		return "Another web command is writing this folder. Wait for it to finish."
	case errors.Is(err, web.ErrInterrupted):
		return "The last web run was interrupted before it finished. Run idxr web sync to repair the state."
	case errors.Is(err, web.ErrListFull):
		return sentence(err.Error()) + "."
	case errors.As(err, &newer):
		return sentence(err.Error()) + ". Nothing was changed."
	case web.IsDamaged(err):
		return sentence(err.Error()) + ". Run idxr web sync to move it aside and make a new one; " +
			"URLs that were added before must be added again with idxr web add."
	}
	return "The web folder cannot be used: " + strings.TrimSuffix(strings.TrimSpace(err.Error()), ".") + "."
}

// webSummary is the one-line result of a sync.
func webSummary(folder string, res web.Result, dryRun bool) string {
	folder = safetext.Line(folder)
	caps := fmt.Sprintf("%s considered, %d dropped by a cap", plural(res.Considered, "page", "pages"), res.Dropped)
	switch {
	case dryRun && res.Nothing && res.Removed == 0:
		return "Dry run for " + folder + ": there is nothing to sync. Nothing was written."
	case dryRun:
		return fmt.Sprintf("Dry run for %s: %s would be added, %d updated, and %d removed; %d fetched, %d unchanged; %s. Nothing was written.",
			folder, plural(res.Added, "page", "pages"), res.Updated, res.Removed, res.Fetched, res.Unchanged, caps)
	case res.Nothing && res.Removed == 0 && res.Adopted == 0:
		return "Nothing to sync in " + folder + "."
	}
	adopted := ""
	if res.Adopted > 0 {
		adopted = " " + plural(res.Adopted, "page file was", "page files were") + " found and kept."
	}
	return fmt.Sprintf("Synced %s into %s: %d fetched, %d unchanged, %d written, %d removed; %s.%s",
		plural(res.Seeds, "URL", "URLs"), folder, res.Fetched, res.Unchanged, res.Written, res.Removed, caps, adopted)
}
