package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"idxr/internal/config"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
)

const workspaceHelp = `idxr workspace keeps a list of named folders, each a corpus to index and ask
about, and the active one that the commands and the terminal chat use.

Usage:
  idxr workspace list [--json]                 show the workspaces; * marks the active one
  idxr workspace add NAME FOLDER [--json]      add a workspace; the first one added is active
  idxr workspace rename OLD NEW [--json]       rename a workspace
  idxr workspace remove NAME [--json]          remove a workspace from the list
  idxr workspace use NAME [--json]             make a workspace the active one

A name is 1 to 64 letters, digits, '.', '_', or '-', starting with a letter
or a digit, and is compared ignoring case. A folder is used by one workspace
only, and must exist and not hold idxr's own cache, configuration, or state
directory.

The index is kept for the folder, not for the name: rename changes only the
name, and remove takes the workspace off the list and deletes nothing, so
adding the folder again finds its index. A run selects another workspace with
--workspace NAME or IDXR_WORKSPACE without changing the active one.

A workspace may set search and OCR settings of its own, as "search" and "ocr"
objects in its entry of the configuration file; see idxr config --help. They
are edited in the file: no subcommand here sets them. rename keeps them,
remove drops them with the entry, add starts without any, and --json lists
them with each workspace, as the list is after the command.

Each change reads the configuration file, changes the list, and writes the
file once, atomically, keeping keys this build does not know. Two changes
made at the same moment can lose one: the last write wins. list writes
nothing.

Exit status: 0 done, 1 the change cannot be made, 2 usage error.
`

// workspaceDocument is the --json output of the workspace command. Its keys
// are a contract; see documentVersion.
type workspaceDocument struct {
	Version    int                `json:"version"`
	Command    string             `json:"command"`
	OK         bool               `json:"ok"`
	Workspaces []config.Workspace `json:"workspaces"`
	Active     string             `json:"active"`
	Error      string             `json:"error"`
}

// workspaceArity is how many arguments each subcommand takes.
var workspaceArity = map[string]int{"list": 0, "add": 2, "rename": 2, "remove": 1, "use": 1}

func runWorkspace(e *cmdEnv, args []string) int {
	doc := workspaceDocument{Version: documentVersion, Command: "workspace", Workspaces: []config.Workspace{}}
	positional, asJSON, help, bad := workspaceArgs(args)
	end := func(status int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if asJSON {
			doc.OK = status == exitOK
			doc.Error = failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}
	usage := func(problem string) int {
		return end(exitUsage, problem+". Run idxr workspace --help for usage.")
	}
	switch {
	case help:
		fmt.Fprint(e.stderr, workspaceHelp)
		return exitOK
	case bad != "":
		return usage("Flag provided but not defined: " + strconv.Quote(safetext.Truncate(bad, 40)))
	case len(positional) == 0:
		return usage("Give a subcommand: list, add, rename, remove, or use")
	}
	sub := positional[0]
	want, known := workspaceArity[sub]
	switch {
	case !known:
		return usage("Unknown subcommand " + strconv.Quote(safetext.Truncate(sub, 40)) + "; give list, add, rename, remove, or use")
	case len(positional)-1 != want:
		return usage(workspaceUsage(sub))
	}
	for _, a := range positional[1:] {
		if strings.TrimSpace(a) == "" {
			return usage("An argument is empty; " + workspaceUsage(sub))
		}
	}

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
		// A file that cannot be read is not replaced: what it holds is
		// unknown, and a newer build's file is not this one's to rewrite.
		return end(exitFailure, sentence(err.Error())+".")
	}
	show := func(c config.Config) {
		doc.Workspaces = append([]config.Workspace{}, c.Workspaces...)
		doc.Active = c.Active
	}
	show(cfg)
	places := idxsession.Places{CacheBase: e.cacheBase, ConfigPath: path, StateDir: e.stateDir, DataBase: e.dataBase}

	var changed config.Config
	var done string
	switch sub {
	case "list":
		if !asJSON {
			if _, err := io.WriteString(e.stdout, workspaceList(cfg)); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return end(exitOK, "")
	case "add":
		changed, err = idxsession.AddWorkspace(cfg, positional[1], positional[2], places)
		if err == nil {
			w := changed.Workspaces[changed.FindWorkspace(positional[1])]
			done = "Added the workspace " + w.Name + " for " + w.Folder + "."
			if changed.Active == w.Name {
				done += " It is the active workspace."
			}
		}
	case "rename":
		changed, err = idxsession.RenameWorkspace(cfg, positional[1], positional[2])
		if err == nil {
			done = "Renamed the workspace to " + positional[2] + "; its folder and index are unchanged."
		}
	case "remove":
		var removed config.Workspace
		changed, removed, err = idxsession.RemoveWorkspace(cfg, positional[1])
		if err == nil {
			done = "Removed the workspace " + removed.Name + ". Its folder " + removed.Folder + " and its index are kept."
			if changed.Active != cfg.Active && changed.Active != "" {
				done += " The active workspace is now " + changed.Active + "."
			} else if len(changed.Workspaces) == 0 {
				done += " There is no workspace left; add one with idxr workspace add."
			}
		}
	case "use":
		changed, err = idxsession.UseWorkspace(cfg, positional[1], places)
		if err == nil {
			done = "The active workspace is now " + changed.Active + "."
		}
	}
	if err != nil {
		return end(exitFailure, workspaceFailure(err))
	}
	if e.ctx.Err() != nil {
		return end(e.interrupted(), interruptedText)
	}
	if err := config.Save(path, changed); err != nil {
		return end(exitFailure, "The configuration was not written: "+sentence(err.Error())+".")
	}
	show(changed)
	if !asJSON {
		if _, err := io.WriteString(e.stdout, safetext.Line(done)+"\n"); err != nil {
			e.say("The result could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

// workspaceArgs splits the arguments into the positional ones and --json.
// Flags may come before or after the positional arguments; "--" ends them,
// so a folder that starts with "-" can be given after it. bad is the first
// flag that is not known.
func workspaceArgs(args []string) (positional []string, asJSON, help bool, bad string) {
	for i, a := range args {
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional = append(positional, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		switch name {
		case "json":
			on := true
			if hasValue {
				v, err := strconv.ParseBool(value)
				if err != nil {
					if bad == "" {
						bad = a
					}
					continue
				}
				on = v
			}
			asJSON = on
		case "h", "help":
			help = true
		default:
			if bad == "" {
				bad = a
			}
		}
	}
	return positional, asJSON, help, bad
}

func workspaceUsage(sub string) string {
	switch sub {
	case "add":
		return "Give a name and a folder: idxr workspace add NAME FOLDER"
	case "rename":
		return "Give the old and the new name: idxr workspace rename OLD NEW"
	case "remove":
		return "Give one name: idxr workspace remove NAME"
	case "use":
		return "Give one name: idxr workspace use NAME"
	}
	return "list takes no argument"
}

// workspaceList is the text of list: one workspace per line, the active one
// marked with *, the name and then the folder.
func workspaceList(cfg config.Config) string {
	if len(cfg.Workspaces) == 0 {
		return "no workspace yet; add one with idxr workspace add NAME FOLDER, or run idxr --setup in a terminal\n"
	}
	width := 0
	for _, w := range cfg.Workspaces {
		width = max(width, len(w.Name))
	}
	var b strings.Builder
	for _, w := range cfg.Workspaces {
		mark := " "
		if w.Name == cfg.Active {
			mark = "*"
		}
		fmt.Fprintf(&b, "%s %-*s  %s\n", mark, width, w.Name, safetext.Line(w.Folder))
	}
	return b.String()
}

// workspaceFailure turns a refused change into a sentence.
func workspaceFailure(err error) string {
	var unknown *config.UnknownWorkspaceError
	if errors.As(err, &unknown) {
		return workspaceListHint(unknown)
	}
	return sentence(err.Error()) + "."
}
