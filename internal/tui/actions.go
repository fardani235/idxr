package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/clipboard"
	"idxr/internal/export"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
)

// What the terminal does with a citation or an answer besides showing it:
// open the cited file in an editor, copy the citation, and export the answer.
// Each reports through the flash, one line that stays until the next key.

// The directories under the state directory.
const (
	citationsDir = "citations" // a citation that could not go to a clipboard
	exportsDir   = "exports"   // an exported answer
)

// The flash texts that say why nothing was done.
const (
	flashNoAnswer = "there is no answer to export"
	flashNoEditor = "set $EDITOR or $VISUAL to open the file in an editor"
	flashPDF      = "a PDF page cannot be opened in a line editor"
	flashCopied   = "copied"
	flashAsking   = "an answer is being written; wait for it or stop it before opening the editor"
)

// setFlash shows one line in the hint row, or the footer of the source view,
// until the next key. The text can quote a path or an error, so it is kept
// to one clean line.
func (a *App) setFlash(text string) {
	a.flash = safetext.Truncate(safetext.Line(text), 400)
}

// flashLine is the flash as a row of w columns. A text that does not fit is
// shortened in the middle, so the file name at the end of a path stays.
func flashLine(flash string, w int) string {
	return fit(" "+elideMiddle(flash, w-2), w)
}

// stateDir is the directory sub under the state directory, checked to lie
// outside the indexed folder root. The session refuses a folder that holds
// the state directory; this is asked again at the time of writing, with
// symbolic links resolved, so a link placed there later cannot lead a file
// into the folder.
func stateDir(override, root, sub string) (string, error) {
	base := session.StateDir(override)
	if base == "" {
		return "", errors.New("this machine has no user state directory; set XDG_STATE_HOME")
	}
	dir := filepath.Join(base, sub)
	if root != "" && index.Contains(root, dir) {
		return "", fmt.Errorf("%s is inside the indexed folder, and idxr writes nothing there", dir)
	}
	return dir, nil
}

// --- the editor ---

// editorDoneMsg reports that the editor exited. id is the source view it
// was opened from.
type editorDoneMsg struct {
	id  int
	err error
}

// editorArgs is the editor command for a file and a line: the value of
// $EDITOR, or of $VISUAL when that is empty, split at white space so that
// "vim -u NONE" keeps its arguments, then +line and the path. No shell is
// involved, so nothing in the value or the path is expanded or run; a value
// with quotes is not unquoted. It is nil when neither variable is set.
func editorArgs(getenv func(string) string, path string, line int) []string {
	if getenv == nil {
		return nil
	}
	fields := strings.Fields(getenv("EDITOR"))
	if len(fields) == 0 {
		fields = strings.Fields(getenv("VISUAL"))
	}
	if len(fields) == 0 {
		return nil
	}
	if line < 1 {
		line = 1
	}
	return append(fields, fmt.Sprintf("+%d", line), path)
}

// editorArgsTop is the editor command for a file that is opened at its top:
// the editor and the path, with no line. It is for a file whose citation
// names no line of the file: a paragraph or a chapter number is not one.
func editorArgsTop(getenv func(string) string, path string) []string {
	args := editorArgs(getenv, path, 1)
	if args == nil {
		return nil
	}
	// Drop the +line before the path.
	return append(args[:len(args)-2:len(args)-2], path)
}

// editSource opens the file of the citation in the source view at its cited
// line, or at its top when the citation names no line of the file. The interface is suspended while the editor runs and resumes when it
// exits. Everything that stops it is said in the view, which stays open.
func (a *App) editSource() tea.Cmd {
	hit := a.src.hit
	if a.asking {
		// The editor takes the terminal, and with it the key that stops an
		// answer that is still being written.
		a.setFlash(flashAsking)
		return nil
	}
	kind := sourceKind(hit)
	if kind == extract.KindPDF {
		a.setFlash(flashPDF)
		return nil
	}
	// The path comes from the index. It is looked up through the folder
	// root, which refuses a path that leaves the folder, before it is given
	// to the editor as an absolute path; an absolute path cannot be read as
	// an option either.
	rel := filepath.FromSlash(hit.Path)
	if a.root == nil || a.rootPath == "" || !filepath.IsAbs(a.rootPath) {
		a.setFlash("the file cannot be opened: no folder is open")
		return nil
	}
	if !sourceFileExists(a.root, rel) {
		a.setFlash("the file is gone: " + hit.Path)
		return nil
	}
	var args []string
	switch kind {
	case extract.KindMarkdown, extract.KindText:
		args = editorArgs(a.env.Getenv, filepath.Join(a.rootPath, rel), hit.FirstLine)
	default:
		// HTML, DOCX, EPUB: the locator names no line of the file.
		args = editorArgsTop(a.env.Getenv, filepath.Join(a.rootPath, rel))
	}
	if args == nil {
		a.setFlash(flashNoEditor)
		return nil
	}
	cmd := exec.Command(args[0], args[1:]...)
	if cmd.Err != nil {
		// The error of the lookup repeats the name and the variable; the
		// name is what a person needs.
		a.setFlash("the editor could not be started: " + args[0])
		return nil
	}
	id := a.src.id
	return a.execEditor(cmd, func(err error) tea.Msg { return editorDoneMsg{id: id, err: err} })
}

// sourceFileExists reports whether rel names a regular file inside the folder
// root. A path that would leave the folder is not looked at.
func sourceFileExists(root *os.Root, rel string) bool {
	if !filepath.IsLocal(rel) {
		return false
	}
	info, err := root.Stat(rel)
	return err == nil && info.Mode().IsRegular()
}

// editorDone resumes after the editor. The file may have been changed, so
// the citation is read again: a changed file is then marked as stale instead
// of being shown as if it were still the indexed text.
func (a *App) editorDone(msg editorDoneMsg) tea.Cmd {
	if msg.err != nil {
		a.setFlash("the editor failed: " + msg.err.Error())
	}
	if a.screen != scrSource || msg.id != a.src.id || a.root == nil {
		return nil
	}
	a.stopSourceLoad()
	ctx, cancel := context.WithCancel(context.Background())
	a.srcCancel = cancel
	return loadSource(ctx, a.root, a.env.PDF, storeOCR(a.store), a.src)
}

// --- copy ---

// copyDoneMsg is the result of copying a citation.
type copyDoneMsg struct {
	res clipboard.Result
	err error
}

// copyCitation copies citation n in the export form. The clipboard command
// runs in the returned command, not in Update, so one that waits for its
// timeout does not hold the screen.
func (a *App) copyCitation(n int, hit search.Hit) tea.Cmd {
	override, root, now := a.env.StateDir, a.rootPath, a.now()
	return func() tea.Msg {
		text := export.Citation(export.FromHit(n, hit))
		// A fallback directory that cannot be used does not stop a
		// clipboard command from being tried.
		dir, dirErr := stateDir(override, root, citationsDir)
		res, err := clipboard.CopyOutside(context.Background(), text, dir, root, now)
		if err != nil && dirErr != nil {
			err = dirErr
		}
		return copyDoneMsg{res: res, err: err}
	}
}

// copied says what the copy did. Nothing is called copied unless a
// clipboard command took the text.
func (a *App) copied(msg copyDoneMsg) {
	switch {
	case msg.err != nil:
		a.setFlash("the citation could not be copied or saved: " + msg.err.Error())
	case msg.res.Method == clipboard.File:
		a.setFlash("clipboard unavailable; wrote " + displayPath(msg.res.Path))
	default:
		a.setFlash(flashCopied)
	}
}

// --- export ---

// exportDoneMsg is the result of exporting an answer.
type exportDoneMsg struct {
	path string
	err  error
}

// exportable reports whether the exchange is a finished, whole answer that a
// model wrote. Passages, a refusal, a question with no result, a notice, and
// an answer that was stopped, cut off, or broken are not.
func (ex *exchange) exportable() bool {
	return ex != nil && !ex.notice && ex.state == stDone && ex.body == bodyProse &&
		!ex.partial && strings.TrimSpace(ex.text) != ""
}

// exportAnswer writes the selected answer, with its question and the sources
// it lists, to a new file under the state directory. It never replaces a
// file.
func (a *App) exportAnswer() tea.Cmd {
	ex := a.tr.selectedExchange()
	if !ex.exportable() {
		a.setFlash(flashNoAnswer)
		return nil
	}
	answer := export.Answer{Question: ex.question, Answer: ex.text}
	for _, n := range ex.cited {
		if n >= 1 && n <= len(ex.hits) {
			answer.Sources = append(answer.Sources, export.FromHit(n, ex.hits[n-1]))
		}
	}
	override, root, now := a.env.StateDir, a.rootPath, a.now()
	return func() tea.Msg {
		// Built here and not in Update: the form is checked by parsing it,
		// which takes a moment for a very long answer.
		data := []byte(export.Markdown(answer))
		dir, err := stateDir(override, root, exportsDir)
		if err != nil {
			return exportDoneMsg{err: err}
		}
		path, err := export.WriteNew(dir, "answer", now, data, root)
		return exportDoneMsg{path: path, err: err}
	}
}

func (a *App) exported(msg exportDoneMsg) {
	if msg.err != nil {
		a.setFlash("the answer could not be exported: " + msg.err.Error())
		return
	}
	a.setFlash("exported " + displayPath(msg.path))
}

// systemClock is the default clock.
func systemClock() time.Time { return time.Now() }
