package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"idxr/internal/api"
	"idxr/internal/config"
	"idxr/internal/httpapi"
	"idxr/internal/mcp"
	idxsession "idxr/internal/session"
)

const serveHelp = `idxr serve runs the local API: an HTTP server on a loopback address, for an
editor, a script, or an agent on this machine.

Usage:
  idxr serve [--listen ADDR] [--workspace NAME] [--token-file PATH]

It stays in the foreground until it is interrupted, and prints one line to
standard error when it is ready: the address it listens on and the path of
the token file. It prints nothing to standard output. After that it writes one
line per request to standard error: the method, the path, the status, the
duration, the workspace, and the byte counts, and never a question, an
answer, a passage, a header, or the token.

--listen takes 127.0.0.1, [::1], or a host name that resolves only to those
two, and a port; port 0, the default, lets the system choose one. Every other
address is refused: 0.0.0.0, [::], 127.0.0.2, a public address. The server
answers a request only when its Host header is 127.0.0.1, localhost, or [::1]
with that port, sends no cross-origin header, and answers no preflight
request, so a page in a browser cannot use it.

Every request but GET /v1/health carries the token:
  Authorization: Bearer TOKEN
The token is in the token file, <state dir>/api.token unless --token-file
names another. The first start creates it: 32 random bytes as base64url,
readable by you alone. A file that exists is used as it is and must be a
regular file only you can read, holding one token with no white space. To
change the token, stop the server, delete the file, and start it again. The
file may not be inside the folder of a workspace.

A request uses the active workspace, or the one named with --workspace or
IDXR_WORKSPACE, and may name another with "workspace". No request takes a
folder, and IDXR_FOLDER is not read.

The token protects the socket and nothing else. A configuration that sends
data off this machine must have been confirmed in the setup screen for the
folder, as for the commands: ask, search, and index start are refused with
403 until idxr --setup was run in a terminal, and no request records that
confirmation. The other requests read local state and are not refused.

The API is under /v1, in JSON:
  GET  /v1/health                    no token: {"status":"ok","api":"1",...}
  GET  /v1/workspaces                the workspaces and the active one: names and folders
  GET  /v1/contents                  the folders, files, and sections of the index
  GET  /v1/models                    the global models; no key value
  GET  /v1/filters                   the filters of a question
  POST /v1/search                    {"question"}: passages, no chat model
  POST /v1/citation                  {"path", locator fields}: one passage
  POST /v1/related                   {"path", locator fields}: the notes related to one passage
  POST /v1/ask                       {"question","session","stream"}: an answer
  POST /v1/estimate                  the embedding estimate of the next run
  GET  /v1/doctor                    the doctor report
  POST /v1/index                     start an index run: 202, or 409
  GET  /v1/index/status              the last run and the active one
  GET  /v1/index/events              the active run as server-sent events
  POST /v1/index/cancel              cancel the active run
  GET  /v1/sessions                  the stored conversations; ?all=true
  GET  /v1/sessions/ID               one conversation; /markdown as Markdown
  DELETE /v1/sessions/ID             delete one
  GET  /v1/bookmarks                 the bookmarks
  POST /v1/bookmarks                 {"session","exchange","citation"}: toggle
  DELETE /v1/bookmarks/S/E/C         remove one
A POST takes "workspace" in its body, a GET ?workspace=NAME. A request runs
with the settings of its workspace: the search and OCR settings that
workspace sets for itself in the configuration file, over the global ones,
and under the environment. What leaves this machine is confirmed for that
workspace's folder with those settings. /v1/models and /v1/workspaces are
global views: the models of the global settings, and names and folders
without any workspace's own settings. ask never
indexes: it answers from the index as it is. With "stream": true it sends
retrieved, token, and done events. An error is
{"error":{"code","message","details"}} with the status of its code:
bad_request 400, unauthorized 401, forbidden_egress 403, not_found and
no_index 404, conflict 409, busy 429, internal 500, model_unavailable 503,
timeout 504. A body is at most 64 KiB, a question 2000 characters, four
questions are answered at once, and one takes at most ten minutes.

It refuses to start when the state directory is inside the folder of a
workspace.

Exit status: 1 it could not start, 2 usage error, 130 or 143 interrupted.

Flags:
`

const mcpHelp = `idxr mcp runs a Model Context Protocol server over standard input and
standard output, for an agent or an editor that starts it.

Usage:
  idxr mcp [--workspace NAME]

It reads one JSON-RPC message per line from standard input and writes its
answers to standard output, which carries protocol messages only; one line
per tool call goes to standard error, with the tool, how it ended, and the
time, and never a question, an answer, or a passage. It runs until standard
input ends or it is interrupted, then cancels the index runs it started.

It offers eighteen tools over the same core as idxr serve: workspaces,
contents, search, ask, citation, related, index_status, index_start,
index_cancel, sessions, session_get, session_delete, bookmarks,
bookmark_toggle, doctor, models, filters, and estimate. Each has an input and an output schema, and
annotations: the tools that only read are marked read-only, session_delete
is marked destructive, and ask, doctor, and, with a remote embedding model,
search and index_start are marked as reaching outside this machine. The mark
belongs to the tool, so search and index_start have it when the global
settings or the own settings of any workspace embed with the API endpoint.
It offers no resources and no prompts.

contents returns the table of contents of the index: its folders, its files,
and the sections of its Markdown files, as idxr contents --json writes them.
A path in it is the value of a file: or a folder: filter of a question.

related returns the notes related to one stored passage, named by its path
and locator fields as citation names it: the best passage of each of at most
six other files, as idxr related --json writes them. It reads the index
only: nothing is embedded and nothing is sent.

A tool uses the active workspace, or the one named with --workspace or
IDXR_WORKSPACE, and may name another with "workspace". No tool takes a
folder, and IDXR_FOLDER is not read. A call runs with the settings of its
workspace: the search and OCR settings that workspace sets for itself in the
configuration file, over the global ones. models and workspaces are global
views: the models of the global settings, and names and folders only.

A configuration that sends data off this machine must have been confirmed in
the setup screen for the folder, as for the commands: ask, search, and
index_start then fail with a tool error that says to run idxr --setup in a
terminal, and no tool records that confirmation.

ask returns the whole answer; pass "session" to continue a stored
conversation, or "new" to start one. index_start returns at once, and sends
progress notifications when the call carries a progress token.

It refuses to start when the state directory is inside the folder of a
workspace.

Exit status: 0 standard input ended, 1 it could not start, 2 usage error,
130 or 143 interrupted.

Flags:
`

// shutdownWait is how long serve waits for the requests it is answering
// once it was told to stop.
const shutdownWait = 5 * time.Second

// serverFlags are the flags serve and mcp share. given reports which were
// on the command line.
type serverFlags struct {
	name      string
	flags     *flag.FlagSet
	workspace string
}

func newServerFlags(name string) *serverFlags {
	f := &serverFlags{name: name, flags: flag.NewFlagSet("idxr "+name, flag.ContinueOnError)}
	f.flags.SetOutput(io.Discard)
	f.flags.StringVar(&f.workspace, "workspace", "", "use the workspace with this `name` when a request names none, instead of the active one")
	return f
}

func (f *serverFlags) usage(problem string) string {
	return problem + ". Run idxr " + f.name + " --help for usage."
}

// parse reads the flags. done is true when the command is over: help was
// written, or the usage error was said; status is then its exit status.
func (f *serverFlags) parse(e *cmdEnv, args []string, help string) (status int, done bool) {
	err := f.flags.Parse(args)
	given := map[string]bool{}
	f.flags.Visit(func(fl *flag.Flag) { given[fl.Name] = true })
	switch {
	case errors.Is(err, flag.ErrHelp):
		f.flags.SetOutput(e.stderr)
		fmt.Fprint(e.stderr, help)
		f.flags.PrintDefaults()
		return exitOK, true
	case err != nil:
		e.say(f.usage(sentence(err.Error())))
		return exitUsage, true
	case f.flags.NArg() > 0:
		e.say(f.usage(f.name + " takes no argument"))
		return exitUsage, true
	case given["workspace"] && strings.TrimSpace(f.workspace) == "":
		e.say(f.usage("The workspace given with --workspace is empty"))
		return exitUsage, true
	}
	return exitOK, false
}

// service is the shared core for a server command, or the sentence that
// refuses to start it: the state directory is inside the folder of a
// workspace, or the workspace the server was started with is not configured.
func (e *cmdEnv) service(workspace string) (*api.Service, string) {
	name := strings.TrimSpace(workspace)
	if name == "" {
		name = strings.TrimSpace(e.env("IDXR_WORKSPACE"))
	}
	svc := api.New(api.Options{
		Version:    version,
		ConfigPath: e.configPath,
		CacheBase:  e.cacheBase,
		StateDir:   e.stateDir,
		Workspace:  name,
		Getenv:     e.getenv,
		SecretsFor: e.secretsFor,
		PDF:        e.pdf,
		OCR:        e.ocr,
		Probes:     e.probes,
	})
	if problem := svc.StateDirProblem(); problem != "" {
		svc.Close()
		return nil, problem
	}
	if fail := svc.CheckWorkspace(); fail != nil {
		svc.Close()
		return nil, strings.Replace(fail.Message, "GET /v1/workspaces lists the workspaces.", "Run idxr workspace list to see the workspaces.", 1)
	}
	return svc, ""
}

func runServe(e *cmdEnv, args []string) int {
	f := newServerFlags("serve")
	listen := f.flags.String("listen", httpapi.DefaultListen, "listen on this loopback `address`: 127.0.0.1 or [::1] and a port, 0 for a free one")
	tokenFile := f.flags.String("token-file", "", "keep the token in this `file` instead of api.token under the state directory")
	if status, done := f.parse(e, args, serveHelp); done {
		return status
	}
	tokenGiven := false
	f.flags.Visit(func(fl *flag.Flag) { tokenGiven = tokenGiven || fl.Name == "token-file" })
	if tokenGiven && strings.TrimSpace(*tokenFile) == "" {
		e.say(f.usage("The file given with --token-file is empty"))
		return exitUsage
	}
	// The address is checked before anything is opened or created: a
	// refused address starts nothing.
	addr, err := httpapi.ResolveListen(e.ctx, *listen, e.lookup)
	if err != nil {
		e.say(f.usage("--listen: " + sentence(err.Error())))
		return exitUsage
	}

	svc, problem := e.service(f.workspace)
	if problem != "" {
		e.say(problem)
		return exitFailure
	}
	defer svc.Close()

	path := *tokenFile
	if !tokenGiven {
		if dir := idxsession.StateDir(e.stateDir); dir != "" {
			path = filepath.Join(dir, httpapi.TokenFileName)
		}
	} else if path, err = config.ExpandHome(path); err != nil {
		e.say(sentence(err.Error()) + ".")
		return exitFailure
	}
	if path, err = httpapi.ResolveTokenPath(path); err != nil {
		e.say(sentence(err.Error()) + ".")
		return exitFailure
	}
	token, _, err := httpapi.LoadToken(path, svc.InsideWorkspace)
	if err != nil {
		e.say(sentence(err.Error()) + ".")
		return exitFailure
	}

	listener, bound, err := httpapi.Listen(addr)
	if err != nil {
		e.say("The server could not listen on " + addr.String() + ": " + sentence(err.Error()) + ".")
		return exitFailure
	}
	// The requests live on a context of their own, so they can be ended
	// before the server is asked to stop.
	requests, endRequests := context.WithCancel(context.Background())
	defer endRequests()
	server := httpapi.NewServer(svc, token, bound.Port(), e.stderr).HTTPServer(requests)
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	e.say("Listening on http://" + bound.String() + ". The token is in " + path + ".")

	select {
	case err := <-failed:
		e.say("The server stopped: " + sentence(err.Error()) + ".")
		return exitFailure
	case <-e.ctx.Done():
	}
	// Stop: no new request is accepted, the ones being answered are ended
	// and given a moment to finish, then the index runs are cancelled and
	// the store is closed. The service is marked stopping first, so an
	// in-flight request is told the server stopped rather than treated as a
	// caller that went away.
	svc.BeginShutdown()
	endRequests()
	wait, cancel := context.WithTimeout(context.Background(), shutdownWait)
	if err := server.Shutdown(wait); err != nil {
		server.Close()
	}
	cancel()
	if err := <-failed; err != nil && !errors.Is(err, http.ErrServerClosed) {
		e.say("The server stopped: " + sentence(err.Error()) + ".")
	}
	svc.Close()
	return e.interrupted()
}

func runMCP(e *cmdEnv, args []string) int {
	f := newServerFlags("mcp")
	if status, done := f.parse(e, args, mcpHelp); done {
		return status
	}
	svc, problem := e.service(f.workspace)
	if problem != "" {
		e.say(problem)
		return exitFailure
	}
	defer svc.Close()
	err := mcp.Serve(e.ctx, svc, version, e.stdin, e.stdout, e.stderr)
	// The index runs the session started are cancelled, and the store is
	// closed, before the status is decided.
	svc.Close()
	switch {
	case e.ctx.Err() != nil:
		return e.interrupted()
	case err != nil:
		e.say("Standard input could not be read: " + sentence(err.Error()) + ".")
		return exitFailure
	}
	return exitOK
}
