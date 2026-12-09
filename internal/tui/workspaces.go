package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/session"
)

// The workspace screen lists the named folders, marks the active one, and
// selects, adds, renames, and removes them. Every change is written as a
// command, and the screen changes only when the write succeeded. The rules
// are session's, the same as idxr workspace's.

// wsMode is what the workspace screen is doing.
type wsMode int

const (
	wsList wsMode = iota
	wsAddName
	wsAddFolder
	wsRename
	wsConfirmRemove
)

// workspaceKey opens the workspace screen. ctrl+w is not used: the text
// input deletes a word with it.
const workspaceKey = "ctrl+g"

type workspaceModel struct {
	// from is the screen esc returns to.
	from   screen
	mode   wsMode
	sel    int
	name   textinput.Model
	folder textinput.Model
	browse *browseModel
	// target is the workspace a rename or a removal is about.
	target  string
	saving  bool
	errText string
}

// wsOp is a change the screen writes.
type wsOp int

const (
	opUse wsOp = iota
	opAdd
	opRename
	opRemove
)

type workspaceSavedMsg struct {
	op  wsOp
	cfg config.Config // the configuration as written
	// name is the workspace the change is about, as it is now stored.
	name string
	err  error
}

// openWorkspaces shows the workspace screen over the current one.
func (a *App) openWorkspaces() tea.Cmd {
	from := a.screen
	a.ws = workspaceModel{from: from, name: newInput("name: letters, digits, '.', '_', '-'", config.MaxWorkspaceName),
		folder: newInput("path to the folder", 4096)}
	if i := a.cfg.FindWorkspace(a.cfg.Active); i >= 0 {
		a.ws.sel = i
	}
	a.screen = scrWorkspaces
	a.input.Blur()
	return nil
}

// closeWorkspaces returns to the screen the workspace screen was opened from.
func (a *App) closeWorkspaces() tea.Cmd {
	a.screen = a.ws.from
	if a.screen == scrChat {
		return a.openChat()
	}
	return nil
}

func (a *App) places() session.Places {
	return session.Places{CacheBase: a.env.CacheBase, ConfigPath: a.env.ConfigPath, StateDir: a.env.StateDir}
}

// writeWorkspaces reads the file, applies change, and writes the result, in a
// command. It reads the file again rather than writing what is in memory, so
// a change made meanwhile by idxr workspace or idxr config set is kept.
func (a *App) writeWorkspaces(op wsOp, change func(config.Config) (config.Config, string, error)) tea.Cmd {
	a.ws.saving, a.ws.errText = true, ""
	path := a.env.ConfigPath
	base := a.cfg
	return func() tea.Msg {
		cfg, exists, err := config.Load(path)
		if err != nil {
			return workspaceSavedMsg{op: op, err: err}
		}
		if !exists {
			// Nothing saved yet: the first run's settings are the start.
			cfg = base
		}
		changed, name, err := change(cfg)
		if err != nil {
			return workspaceSavedMsg{op: op, err: err}
		}
		if err := config.Save(path, changed); err != nil {
			return workspaceSavedMsg{op: op, err: err}
		}
		return workspaceSavedMsg{op: op, cfg: changed, name: name}
	}
}

// workspaceSaved takes the result of a write. On success the list in memory
// follows the file; a selection opens the workspace's folder.
func (a *App) workspaceSaved(msg workspaceSavedMsg) tea.Cmd {
	a.ws.saving = false
	if msg.err != nil {
		a.ws.errText = safetext.Line(msg.err.Error())
		return nil
	}
	wasOpen := a.cfg.ActiveWorkspace()
	openName, oldActive, oldFolder := "", "", ""
	if wasOpen != nil {
		oldActive, oldFolder = wasOpen.Name, wasOpen.Folder
		if a.env.FolderArg == "" {
			openName = wasOpen.Name
		}
	}
	a.cfg.Workspaces, a.cfg.Active = msg.cfg.Workspaces, msg.cfg.Active
	openOneRun := a.env.FolderArg != ""
	willSwitch := msg.op == opUse ||
		(msg.op == opRemove && openName != "" && strings.EqualFold(openName, msg.name) && a.cfg.ActiveWorkspace() != nil)
	if !willSwitch {
		// The open folder stays open. It is still a workspace's folder only
		// when the list as written says so: a removed workspace's chat stops
		// saving, and a renamed one saves under its new name.
		a.openName = a.liveWorkspace()
	}
	switch {
	case !openOneRun || willSwitch:
		a.cfg.Folder = ""
		if w := a.cfg.ActiveWorkspace(); w != nil {
			a.cfg.Folder = w.Folder
		}
	case a.rootPath != "":
		// A folder given for the run is open and stays open: the settings
		// describe that folder, not the active workspace it replaced.
		a.cfg.Folder = a.rootPath
	}
	if a.ws.from == scrSetup {
		// The setup screen edits the active workspace; it starts from the list
		// as written. When the active workspace is now another one, or has
		// another folder, the folder field shows that workspace's folder:
		// otherwise a save would write the old field into the new workspace.
		a.setup.base.Workspaces, a.setup.base.Active = a.cfg.Workspaces, a.cfg.Active
		a.setup.base.Folder = a.cfg.Folder
		if !strings.EqualFold(oldActive, a.cfg.Active) || oldFolder != a.cfg.Folder {
			a.setup.folder.SetValue(a.cfg.Folder)
		}
	}
	a.ws.mode = wsList
	if i := a.cfg.FindWorkspace(msg.name); i >= 0 {
		a.ws.sel = i
	} else if a.ws.sel >= len(a.cfg.Workspaces) {
		a.ws.sel = max(0, len(a.cfg.Workspaces)-1)
	}
	switch {
	case msg.op == opUse:
		return a.switchCorpus()
	case msg.op == opRemove && openName != "" && strings.EqualFold(openName, msg.name) && a.cfg.ActiveWorkspace() != nil:
		// The open workspace was removed: its folder and index stay, and the
		// workspace that is active now is opened.
		return a.switchCorpus()
	}
	return nil
}

// switchCorpus opens the active workspace's folder in place of the open one.
// An answer being written is stopped, and the transcript, the filters, the
// question being typed, and the current answer are cleared: their citations
// belong to the old folder.
func (a *App) switchCorpus() tea.Cmd {
	if a.idxRunning {
		// The screens that open this one are not shown while an indexing run
		// is live; the store it writes is not closed under it.
		return nil
	}
	if a.asking {
		a.stop()
	}
	// A confirmation of what leaves the machine is for the folder the setup
	// screen showed. It does not carry over to another folder.
	a.egressConfirmed = false
	a.tr, a.conv = newTranscript(), nil
	a.filters = index.Filter{}
	a.current = nil
	a.input.SetValue("")
	// The questions stay for the run; the place in them does not.
	a.recall.rest()
	a.pending = nil
	// A folder given on the command line was for that run; a choice made here
	// replaces it.
	a.env.FolderArg = ""
	a.configured = true
	a.closeIndex()
	return a.startIndexing()
}

func (a *App) updateWorkspaces(msg tea.Msg) tea.Cmd {
	ws := &a.ws
	if ws.browse != nil {
		if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "ctrl+c" {
			return tea.Quit
		}
		result, path := ws.browse.update(msg)
		switch result {
		case browseChoose:
			old := ws.folder.Value()
			ws.folder.SetValue(path)
			if ws.folder.Value() != path {
				ws.folder.SetValue(old)
				ws.browse.err = "This folder's name has characters the field cannot show. Choose another folder."
				return nil
			}
			ws.browse = nil
		case browseCancel:
			ws.browse = nil
		}
		return nil
	}
	key, isKey := msg.(tea.KeyPressMsg)
	if !isKey {
		return a.updateWorkspaceInput(msg)
	}
	if key.String() == "ctrl+c" {
		a.stop() // an answer being written is kept as partial
		return tea.Quit
	}
	if ws.saving {
		return nil
	}
	switch ws.mode {
	case wsList:
		return a.workspaceListKey(key)
	case wsConfirmRemove:
		switch key.String() {
		case "y":
			target := ws.target
			return a.writeWorkspaces(opRemove, func(c config.Config) (config.Config, string, error) {
				out, removed, err := session.RemoveWorkspace(c, target)
				return out, removed.Name, err
			})
		default:
			ws.mode, ws.errText = wsList, ""
		}
		return nil
	}
	// A field is open: the name, the folder, or the new name.
	switch key.String() {
	case "esc":
		ws.mode, ws.errText = wsList, ""
		ws.name.Blur()
		ws.folder.Blur()
		return nil
	case "ctrl+o":
		if ws.mode == wsAddFolder {
			ws.browse = newBrowse(ws.folder.Value())
		}
		return nil
	case "enter":
		return a.workspaceFieldDone()
	}
	return a.updateWorkspaceInput(msg)
}

func (a *App) updateWorkspaceInput(msg tea.Msg) tea.Cmd {
	ws := &a.ws
	var cmd tea.Cmd
	switch ws.mode {
	case wsAddName, wsRename:
		ws.name, cmd = ws.name.Update(msg)
	case wsAddFolder:
		ws.folder, cmd = ws.folder.Update(msg)
	}
	return cmd
}

func (a *App) workspaceListKey(key tea.KeyPressMsg) tea.Cmd {
	ws := &a.ws
	n := len(a.cfg.Workspaces)
	switch key.String() {
	case "esc", workspaceKey:
		return a.closeWorkspaces()
	case "up", "k":
		if ws.sel > 0 {
			ws.sel--
		}
	case "down", "j":
		if ws.sel < n-1 {
			ws.sel++
		}
	case "a":
		ws.mode, ws.errText = wsAddName, ""
		ws.name.SetValue("")
		ws.folder.SetValue("")
		ws.folder.Blur()
		return ws.name.Focus()
	case "r":
		if n == 0 {
			return nil
		}
		ws.mode, ws.errText, ws.target = wsRename, "", a.cfg.Workspaces[ws.sel].Name
		ws.name.SetValue(ws.target)
		ws.name.CursorEnd()
		return ws.name.Focus()
	case "d":
		if n == 0 {
			return nil
		}
		ws.mode, ws.errText, ws.target = wsConfirmRemove, "", a.cfg.Workspaces[ws.sel].Name
	case "enter":
		if n == 0 {
			return nil
		}
		name := a.cfg.Workspaces[ws.sel].Name
		if strings.EqualFold(name, a.cfg.Active) && a.env.FolderArg == "" && a.store != nil {
			// The open workspace: nothing to write, nothing to clear.
			return a.closeWorkspaces()
		}
		places := a.places()
		return a.writeWorkspaces(opUse, func(c config.Config) (config.Config, string, error) {
			out, err := session.UseWorkspace(c, name, places)
			return out, name, err
		})
	}
	return nil
}

// workspaceFieldDone moves on from a field: the name leads to the folder, and
// the folder or the new name writes the change.
func (a *App) workspaceFieldDone() tea.Cmd {
	ws := &a.ws
	name := strings.TrimSpace(ws.name.Value())
	switch ws.mode {
	case wsAddName:
		if err := config.CheckWorkspaceName(name); err != nil {
			ws.errText = safetext.Line(err.Error())
			return nil
		}
		if i := a.cfg.FindWorkspace(name); i >= 0 {
			ws.errText = "A workspace named " + a.cfg.Workspaces[i].Name + " exists already."
			return nil
		}
		ws.mode, ws.errText = wsAddFolder, ""
		ws.name.Blur()
		return ws.folder.Focus()
	case wsAddFolder:
		folder := strings.TrimSpace(ws.folder.Value())
		if folder == "" {
			ws.errText = "Give the folder, or press ctrl+o to browse."
			return nil
		}
		places := a.places()
		return a.writeWorkspaces(opAdd, func(c config.Config) (config.Config, string, error) {
			out, err := session.AddWorkspace(c, name, folder, places)
			return out, name, err
		})
	case wsRename:
		old := ws.target
		return a.writeWorkspaces(opRename, func(c config.Config) (config.Config, string, error) {
			out, err := session.RenameWorkspace(c, old, name)
			return out, name, err
		})
	}
	return nil
}

func (a *App) workspacesView() string {
	ws := &a.ws
	th := a.th
	inner := a.w - 4
	head := []string{th.title.Render("idxr · workspaces"), ""}
	var rows []string
	if len(a.cfg.Workspaces) == 0 {
		rows = append(rows, indent(wrap("There is no workspace yet. Press a to add one.", inner), "  ")...)
	}
	width := 0
	for _, w := range a.cfg.Workspaces {
		width = max(width, len(w.Name))
	}
	for i, w := range a.cfg.Workspaces {
		mark := "  "
		if w.Name == a.cfg.Active {
			mark = "* "
		}
		line := fmt.Sprintf("%s%-*s  %s", mark, width, w.Name, displayPath(w.Folder))
		line = fit(safetext.Line(line), inner)
		if i == ws.sel && ws.mode == wsList {
			rows = append(rows, th.cursor.Render("▸ ")+line)
		} else {
			rows = append(rows, "  "+line)
		}
	}
	var tail []string
	tail = append(tail, "")
	if a.env.FolderArg != "" && a.rootPath != "" {
		tail = append(tail, indent(wrap("Open for this run: "+safetext.Line(displayPath(a.rootPath))+", which is not saved.", inner), "  ")...)
		tail = append(tail, "")
	}
	switch ws.mode {
	case wsAddName:
		tail = append(tail, "  Name:   "+ws.name.View())
	case wsAddFolder:
		tail = append(tail, "  Name:   "+safetext.Line(strings.TrimSpace(ws.name.Value())), "  Folder: "+ws.folder.View(),
			th.dim.Render("    ctrl+o opens a folder browser."))
	case wsRename:
		tail = append(tail, "  Rename "+ws.target+" to: "+ws.name.View())
	case wsConfirmRemove:
		tail = append(tail, indent(wrap("Remove the workspace "+ws.target+"? Its folder and its index are kept. y remove · any other key cancel", inner), "  ")...)
	}
	if ws.saving {
		tail = append(tail, "  "+th.dim.Render("Saving…"))
	}
	if ws.errText != "" {
		for _, l := range wrap(ws.errText, inner) {
			tail = append(tail, "  "+th.fail.Render(l))
		}
	}
	help := " ↑/↓ move · enter open · a add · r rename · d remove · esc back"
	if ws.mode == wsAddName || ws.mode == wsAddFolder || ws.mode == wsRename {
		help = " enter next · esc cancel"
	}
	// Window the list so the selected row stays visible. The form, the
	// confirmation, and the error below it are reserved first and never cut.
	body := a.h - 1 - len(head) - len(tail)
	if body < 1 {
		body = 1
	}
	start := 0
	if ws.sel >= body {
		start = ws.sel - body + 1
	}
	if start > len(rows)-body {
		start = len(rows) - body
	}
	if start < 0 {
		start = 0
	}
	end := min(len(rows), start+body)
	out := append([]string{}, head...)
	out = append(out, rows[start:end]...)
	out = append(out, tail...)
	for len(out) < a.h-1 {
		out = append(out, "")
	}
	out = append(out, th.dim.Render(fit(help, a.w)))
	return strings.Join(out, "\n")
}
