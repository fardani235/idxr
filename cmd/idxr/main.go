// Command idxr indexes a local folder of Markdown notes and PDF files and
// answers questions about it, with numbered citations back to the note lines
// or PDF pages: in a terminal chat, or without a terminal through the index
// and ask commands. The doctor command reports what the machine is missing,
// the config command shows, checks, and writes the configuration, the mail
// command brings a Gmail mailbox into a folder of files to index, the
// sessions command manages the stored conversations, the web command keeps
// local copies of web pages in a workspace, the google command keeps local
// copies of the owned Google Docs and Drive PDFs in a workspace, the db
// command keeps a local description of the schema of a PostgreSQL database
// in a workspace, the contents command prints the table of contents of an
// index, the related command prints the notes related to one stored passage,
// the watch command keeps an index up to date while its folder is
// edited, the cache command lists the indexes and removes one, the serve
// command answers a local HTTP API on a loopback address, and the mcp command
// speaks the Model Context Protocol on standard input and output.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"idxr/internal/config"
	"idxr/internal/tui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run())
}

func run() int {
	if command, rest := dispatch(os.Args[1:]); command != "" {
		env, stop := osEnv()
		defer stop()
		return runCommand(env, command, rest)
	}
	flags := flag.NewFlagSet("idxr", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), `idxr indexes a folder of Markdown, PDF, plain text, HTML, DOCX, and EPUB
files and answers questions about it in a terminal chat, with citations.

Usage:
  idxr [flags] [folder]      open the terminal chat
  idxr index [flags] [folder]  update the index and print a summary
  idxr ask [flags] [question]  answer one question and exit
  idxr doctor [flags]          check this machine and print a report
  idxr config [flags]          show and check the settings
  idxr config set [flags]      write the configuration file
  idxr mail setup|sync|status  bring a Gmail mailbox into a folder of files
  idxr workspace list|add|rename|remove|use  keep several named folders
  idxr sessions list|show|export|delete  manage the stored conversations
  idxr web add|remove|sync|status  keep local copies of web pages in a workspace
  idxr google setup|sync|status  keep local copies of your Google Docs and Drive PDFs in a workspace
  idxr db setup|sync|status    keep a local description of a PostgreSQL schema in a workspace
  idxr contents [flags]        print the folders, files, and sections of the index
  idxr related --path FILE [flags]  print the notes related to one stored passage
  idxr watch [flags] [folder]  keep the index up to date while the folder is edited
  idxr cache list|size|remove  see the index cache and remove one index
  idxr serve [flags]           run the local API on a loopback address
  idxr mcp [flags]             run a Model Context Protocol server on standard input and output

With no configuration, idxr opens a setup screen and indexes nothing until
you confirm. A folder given here is offered in that screen. With one, a
folder given here is opened for this run and is not saved. In the chat,
ctrl+g opens the workspace screen, where a workspace is chosen, added,
renamed, or removed. The chat keeps each conversation of a workspace in
sessions.db under the state directory; ctrl+l opens the history screen, where
one is resumed, exported, or deleted. ctrl+o opens the contents screen: the
folders, files, and sections of the index, to browse, open, and ask about.
R on a selected citation, or in its source view, opens the related screen:
the notes of other files nearest to the cited passage.

index, ask, doctor, config, mail, workspace, sessions, web, google, db,
contents, related, watch, cache, serve, and mcp run without a terminal,
except google setup, which needs one, and are commands only as the first
argument; a folder with one of those names is given as ./index, ./ask,
./doctor, ./config, ./mail, ./workspace, ./sessions, ./web, ./google, ./db,
./contents, ./related, ./watch, ./cache, ./serve, or ./mcp. serve and mcp keep running: serve answers a local
HTTP API on a loopback address, with a token, and mcp speaks the Model
Context Protocol on standard input and output; both take --workspace and no
folder. index, ask, web, google sync, google status, db sync, db status,
contents, related, and watch need a saved
configuration: the one the setup screen saves, or one written with idxr
config set or idxr workspace add. doctor and config run without one, cache
reads none and takes no --workspace or --folder, and only config set, mail
setup, google setup, db setup, and workspace change it. contents and related
only read the index: they run no indexing and open no model. web writes the pages it
fetches into the Web folder of the workspace, google the documents it
exports into the Google Docs folder and the PDFs it downloads into the
Drive PDFs folder, and db the description of a database into the Database
folder: the four places idxr writes inside a folder it indexes. db reads the database and never writes to it. The
commands use the active workspace; --workspace NAME or IDXR_WORKSPACE
selects another for a run, and --folder or IDXR_FOLDER gives a folder for a
run, which wins over a workspace; web, google, db, sessions, contents, and
related refuse a folder. Neither is saved. A question can be narrowed with filters,
such as folder:notes, file:"notes/plan.md", or section:"Pricing / Decision";
see idxr ask --help. The commands also read settings from IDXR_ variables;
the terminal chat does not. See idxr index --help, idxr ask --help, idxr
doctor --help, idxr config --help, idxr mail --help, idxr workspace --help,
idxr sessions --help, idxr web --help, idxr
google --help, idxr db --help, idxr contents --help, idxr related --help,
idxr watch --help, idxr cache --help, idxr serve --help, and idxr mcp --help.

Flags:
`)
		flags.PrintDefaults()
	}
	showVersion := flags.Bool("version", false, "print the version and exit")
	setup := flags.Bool("setup", false, "open the setup screen before anything else")
	demo := flags.Bool("render-check", false, "print a static screen to check rendering at this terminal width, and exit")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Println("idxr", version)
		return 0
	}
	if flags.NArg() > 1 {
		fmt.Fprintln(os.Stderr, "idxr: give at most one folder")
		return 2
	}
	if *demo {
		fmt.Print(tui.RenderDemo(columns(), true))
		return 0
	}

	configPath, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "idxr:", err)
		return 1
	}
	app := tui.New(tui.Env{
		ConfigPath: configPath,
		Getenv:     os.Getenv,
		FolderArg:  flags.Arg(0),
		ForceSetup: *setup,
	})
	_, err = tea.NewProgram(app).Run()
	app.Close()
	if err != nil {
		if !term.IsTerminal(os.Stdout.Fd()) || !term.IsTerminal(os.Stdin.Fd()) {
			fmt.Fprintln(os.Stderr, "idxr: this is an interactive program and needs a terminal:", err)
			return 1
		}
		fmt.Fprintln(os.Stderr, "idxr:", err)
		return 1
	}
	return 0
}

// columns is the width to render at: the terminal's, else COLUMNS, else 80.
func columns() int {
	if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 0 {
		return w
	}
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n >= 20 && n <= 1000 {
		return n
	}
	return 80
}
