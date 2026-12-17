package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"idxr/internal/config"
	"idxr/internal/doctor"
	"idxr/internal/extract"
	"idxr/internal/gdocs"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/mail"
	"idxr/internal/pgsource"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
)

// The non-interactive commands. They share one setup with the terminal
// interface (internal/session), write results to standard output and
// everything a person reads to standard error, and end with a status a
// script can test.

// Exit statuses of the non-interactive commands. An interrupted run exits
// with 128 plus the signal number instead.
const (
	exitOK        = 0
	exitFailure   = 1 // configuration, folder, index, backend, egress
	exitUsage     = 2 // unknown flag, missing or empty question, extra argument
	exitNoPassage = 3 // ask found no passage
)

// documentVersion is the "version" of the JSON documents. It moves only for
// a breaking change to their keys.
const documentVersion = 1

// cmdEnv is everything a command takes from outside, so tests can replace
// each part.
type cmdEnv struct {
	// ctx is cancelled when the run is interrupted.
	ctx context.Context
	// signal returns the number of the signal that cancelled ctx, or 0.
	signal func() int

	stdin           io.Reader
	stdinIsTerminal bool
	stdout, stderr  io.Writer

	getenv     func(string) string
	configPath string // empty means the user configuration directory
	cacheBase  string // empty means the user cache directory
	stateDir   string // empty means the user state directory
	secretsFor func(account string) llm.SecretStore
	pdf        extract.PDFExtractor
	// ocr recognizes PDF pages without text; the zero value looks the OCR
	// programs up on PATH.
	ocr extract.OCRExtractor
	// probes replace what the doctor command looks at outside the process;
	// the zero value is the real machine.
	probes doctor.Probes

	// dataBase is the user data directory the default mail folder is under;
	// empty means the real one.
	dataBase string
	// mailSource replaces the Gmail connection; nil means the real one.
	mailSource func(address, password string) mail.Source
	// readPassword reads the app password with echo off; nil means the
	// terminal on standard input.
	readPassword func() (string, error)
	// beforeIndex is a test seam: when set, index and ask call it with the
	// session and the indexer just before the indexing run starts.
	beforeIndex func(*idxsession.Session, *index.Indexer)
	// webTransport replaces the transport of the web command, which
	// connects only to public addresses; nil means that one. webWait
	// replaces the pause between two requests; nil sleeps.
	webTransport http.RoundTripper
	webWait      func(time.Duration)
	// googleEndpoints replace Google's addresses for the google command,
	// and googleTransport its transport; the zero values are Google's.
	// googleWait replaces the pause before a request is sent again,
	// googleOpen the command that opens a browser, and
	// googleConsentTimeout how long setup waits for the consent.
	googleEndpoints      gdocs.Endpoints
	googleTransport      http.RoundTripper
	googleWait           func(context.Context, time.Duration) error
	googleOpen           func(target string) error
	googleConsentTimeout time.Duration
	// googleConfirm replaces the question setup asks before it stores the
	// grant of the account that consented; nil asks in the terminal.
	googleConfirm func(account string) (bool, error)
	// dbCatalog replaces the PostgreSQL connection of the db command; nil
	// means the real one.
	dbCatalog func(s pgsource.Settings, password string) (pgsource.Catalog, error)
}

// indexer is the session's indexer for a command. It writes the embedding
// estimate whatever quiet says, and progress lines unless quiet.
func (e *cmdEnv) indexer(sess *idxsession.Session, quiet bool) *index.Indexer {
	ix := sess.Indexer(e.progressLines(quiet))
	if e.beforeIndex != nil {
		e.beforeIndex(sess, ix)
	}
	return ix
}

// dispatch reports which non-interactive command the arguments name. A
// command is recognised only as the first argument; anything else there,
// including a flag, belongs to the interactive interface, so a folder named
// like a command is given as ./index, ./ask, ./doctor, ./config, ./mail,
// ./workspace, ./sessions, ./web, ./google, ./db, ./contents, ./watch, or
// ./cache.
func dispatch(args []string) (command string, rest []string) {
	if len(args) > 0 {
		switch args[0] {
		case "index", "ask", "doctor", "config", "mail", "workspace", "sessions", "web", "google", "db", "contents", "watch", "cache":
			return args[0], args[1:]
		}
	}
	return "", args
}

// runCommand runs one non-interactive command and returns its exit status.
func runCommand(e *cmdEnv, command string, args []string) int {
	switch command {
	case "index":
		return runIndex(e, args)
	case "doctor":
		return runDoctor(e, args)
	case "config":
		return runConfig(e, args)
	case "mail":
		return runMail(e, args)
	case "workspace":
		return runWorkspace(e, args)
	case "sessions":
		return runSessions(e, args)
	case "web":
		return runWeb(e, args)
	case "google":
		return runGoogle(e, args)
	case "db":
		return runDB(e, args)
	case "contents":
		return runContents(e, args)
	case "watch":
		return runWatch(e, args)
	case "cache":
		return runCache(e, args)
	}
	return runAsk(e, args)
}

// osEnv is the real environment. stop releases the signal handler.
func osEnv() (e *cmdEnv, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var got atomic.Int32
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-signals:
			got.Store(int32(signalNumber(s)))
			cancel()
		case <-done:
			return
		}
		// The run is stopping. A second signal means the person will not
		// wait for it.
		select {
		case s := <-signals:
			os.Exit(128 + signalNumber(s))
		case <-done:
		}
	}()
	e = &cmdEnv{
		ctx:             ctx,
		signal:          func() int { return int(got.Load()) },
		stdin:           os.Stdin,
		stdinIsTerminal: term.IsTerminal(os.Stdin.Fd()),
		stdout:          os.Stdout,
		stderr:          os.Stderr,
		getenv:          os.Getenv,
	}
	return e, func() {
		signal.Stop(signals)
		close(done)
		cancel()
	}
}

func signalNumber(s os.Signal) int {
	if n, ok := s.(syscall.Signal); ok {
		return int(n)
	}
	return int(syscall.SIGINT)
}

// interrupted is the exit status of a run that was cancelled: 128 plus the
// signal number, 130 for SIGINT and 143 for SIGTERM.
func (e *cmdEnv) interrupted() int {
	n := 0
	if e.signal != nil {
		n = e.signal()
	}
	if n == 0 {
		n = int(syscall.SIGINT)
	}
	return 128 + n
}

// common are the flags the commands share.
type common struct {
	name      string
	flags     *flag.FlagSet
	folder    string
	workspace string
	json      bool
	quiet     bool
}

// newFlags are the flags of index and ask.
func newFlags(name string) *common {
	c := newReportFlags(name)
	c.flags.BoolVar(&c.quiet, "quiet", false, "do not write progress to standard error; results, warnings, and errors are still written")
	return c
}

// newReportFlags are the flags every command takes: --workspace, --folder,
// and --json.
// doctor takes only these; it has no progress to silence.
func newReportFlags(name string) *common {
	c := &common{name: name, flags: flag.NewFlagSet("idxr "+name, flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard) // errors and help are written here, in one form
	c.flags.StringVar(&c.workspace, "workspace", "", "use the workspace with this `name` for this run instead of the active one; it is not saved")
	c.flags.StringVar(&c.folder, "folder", "", "use this `folder` for this run instead of the configured one; it is not saved")
	c.flags.BoolVar(&c.json, "json", false, "write one JSON document to standard output")
	return c
}

// errHelp reports that help was asked for and written.
var errHelp = errors.New("help")

// parse reads the flags. It returns errHelp after writing the help text, or
// a usage error to report.
func (c *common) parse(e *cmdEnv, args []string, help string) error {
	err := c.flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		c.flags.SetOutput(e.stderr)
		fmt.Fprint(e.stderr, help)
		c.flags.PrintDefaults()
		return errHelp
	}
	if err != nil && !c.json {
		// The flags were not all read. A caller that asked for a document
		// still gets one.
		c.json = wantsJSON(args)
	}
	return err
}

// wantsJSON looks for --json among arguments the flag parser did not read:
// the ones after a flag it rejected, or after the first positional argument.
// It accepts the spellings the parser accepts and stops at "--".
func wantsJSON(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		if name != "json" || !strings.HasPrefix(a, "-") {
			continue
		}
		if !hasValue {
			return true
		}
		if on, err := strconv.ParseBool(value); err == nil && on {
			return true
		}
	}
	return false
}

// folderGiven reports whether --folder was given, whatever its value. An
// empty value is a mistake to report, such as an unset variable in a script,
// not a request for the configured folder.
func (c *common) folderGiven() bool {
	given := false
	c.flags.Visit(func(f *flag.Flag) { given = given || f.Name == "folder" })
	return given
}

// workspaceGiven reports whether --workspace was given, whatever its value.
func (c *common) workspaceGiven() bool {
	given := false
	c.flags.Visit(func(f *flag.Flag) { given = given || f.Name == "workspace" })
	return given
}

// workspaceProblem is the usage error of --workspace, or "". folder is the
// folder the run was given as --folder or as an argument. Both at once are
// refused: each is an explicit choice, and one would silently win.
func (c *common) workspaceProblem(folder string) string {
	switch {
	case !c.workspaceGiven():
		return ""
	case strings.TrimSpace(c.workspace) == "":
		return "The workspace given with --workspace is empty"
	case folder != "":
		return "Give a workspace or a folder, not both"
	}
	return ""
}

// usage is the text of a usage error: what is wrong and where the help is.
func (c *common) usage(problem string) string {
	return problem + ". Run idxr " + c.name + " --help for usage."
}

// say writes one line for a person to standard error. The text can quote a
// file name, a configuration value, or a backend's reply, so it is cleaned
// of everything a terminal would act on and kept on one line.
func (e *cmdEnv) say(text string) {
	fmt.Fprintln(e.stderr, "idxr: "+safetext.Line(text))
}

// writeDocument writes v as one JSON document on one line of standard
// output. Characters a terminal acts on are written as escapes, which a
// parser reads back unchanged.
func (e *cmdEnv) writeDocument(v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := e.stdout.Write(safetext.JSON(buf.Bytes()))
	return err
}

// open opens the shared session for a command.
func (e *cmdEnv) open(workspace, folder string, mustExist bool) (*idxsession.Session, error) {
	return idxsession.Open(idxsession.Options{
		ConfigPath: e.configPath,
		CacheBase:  e.cacheBase,
		StateDir:   e.stateDir,
		Workspace:  strings.TrimSpace(workspace),
		Folder:     folder,
		Getenv:     e.getenv,
		SecretsFor: e.secretsFor,
		PDF:        e.pdf,
		OCR:        e.ocr,
		Context:    e.ctx,
		MustExist:  mustExist,
	})
}

// openFailure turns a session error into a sentence. Every refusal names
// what to do next, and the egress refusal names the setup screen.
func openFailure(err error) string {
	var refused *idxsession.EgressError
	var unknown *config.UnknownWorkspaceError
	switch {
	case errors.As(err, &unknown):
		return workspaceListHint(unknown)
	case errors.Is(err, idxsession.ErrNoWorkspace):
		return noWorkspaceText
	case errors.Is(err, idxsession.ErrNoConfig):
		return "There is no configuration yet. Run idxr --setup in a terminal once, or write one with idxr config set; the commands use what is saved."
	case errors.As(err, &refused):
		return idxsession.EgressUnconfirmed + " Run idxr --setup in a terminal to check the choices and confirm them for " +
			refused.Folder + ". Nothing has been sent."
	case errors.Is(err, idxsession.ErrNoIndex):
		return sentence(err.Error()) + ". Run idxr index first, or run ask without --no-index."
	}
	return sentence(err.Error()) + "."
}

// noWorkspaceText is the refusal of a run with an empty workspace list and
// no folder.
const noWorkspaceText = "The configuration holds no workspace. Run idxr --setup in a terminal to add the first one, " +
	"or add one with idxr workspace add NAME FOLDER; --folder or IDXR_FOLDER gives a folder for one run."

// workspaceListHint is the refusal of a workspace name the configuration does
// not hold. The name is quoted and escaped by the error.
func workspaceListHint(err *config.UnknownWorkspaceError) string {
	return sentence(err.Error()) + ". Run idxr workspace list to see the workspaces."
}

// noteText is a session warning as a command shows it.
func noteText(n idxsession.Note) string {
	if n.Kind == idxsession.RemoteUnusable || n.Kind == idxsession.LocalUnusable {
		return n.Text + " Run idxr --setup in a terminal to change it."
	}
	return n.Text
}

// sentence starts text with a capital letter and drops a final full stop.
func sentence(text string) string {
	text = strings.TrimSuffix(strings.TrimSpace(text), ".")
	if text == "" {
		return text
	}
	if c := text[0]; c >= 'a' && c <= 'z' {
		return string(c-'a'+'A') + text[1:]
	}
	return text
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
