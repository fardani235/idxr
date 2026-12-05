package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"idxr/internal/index"
	"idxr/internal/safetext"
)

// browseModel is the folder browser panel on the setup screen. It lists the
// directories of one folder, with the two action rows above them.
type browseModel struct {
	dir     string // the current directory, resolved
	entries []browseEntry
	sel     int // index into rows
	off     int // first visible row
	page    int // rows per page, set when the panel is drawn
	err     string
}

// browseEntry is one directory under the current one.
type browseEntry struct {
	name   string
	hidden bool
}

// browseKind tells the action rows from a directory row.
type browseKind int

const (
	browseUse browseKind = iota
	browseParent
	browseDir
)

// browseRow is one selectable line.
type browseRow struct {
	kind   browseKind
	name   string // the label
	path   string // the directory the row opens or chooses
	hidden bool
}

// browseResult is what a key did.
type browseResult int

const (
	browseContinue browseResult = iota
	browseCancel
	browseChoose
)

// newBrowse opens the panel at the folder already in the setup field. A value
// that is empty or not a directory starts at its nearest existing parent, then
// at the home directory, then at the filesystem root.
func newBrowse(field string) *browseModel {
	b := &browseModel{dir: browseStart(field), page: 10}
	b.load()
	return b
}

// browseStart resolves a starting directory for the browser.
func browseStart(field string) string {
	field = strings.TrimSpace(field)
	if field != "" {
		if root, err := index.ResolveRoot(field); err == nil {
			return root
		}
		if abs, err := filepath.Abs(expandHome(field)); err == nil {
			for p := abs; ; p = filepath.Dir(p) {
				if info, err := os.Stat(p); err == nil && info.IsDir() {
					if real, err := filepath.EvalSymlinks(p); err == nil {
						return real
					}
					return p
				}
				parent := filepath.Dir(p)
				if parent == p {
					break
				}
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if real, err := filepath.EvalSymlinks(home); err == nil {
			if info, err := os.Stat(real); err == nil && info.IsDir() {
				return real
			}
		}
	}
	return string(filepath.Separator)
}

// expandHome replaces a leading ~ with the home directory.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// load reads the directories of the current folder. Files are not listed. A
// folder that cannot be read leaves an error and no entries, and the parent
// row still lets the user go back.
func (b *browseModel) load() {
	entries, err := browseDirs(b.dir)
	if err != nil {
		b.entries = nil
		b.err = "Cannot read this folder: " + safetext.Line(err.Error())
		b.sel, b.off = 0, 0
		return
	}
	b.entries = entries
	b.err = ""
	b.sel, b.off = 0, 0
}

// browseDirs lists the directories of one folder.
func browseDirs(dir string) ([]browseEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]browseEntry, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		out = append(out, browseEntry{name: name, hidden: strings.HasPrefix(name, ".")})
	}
	return out, nil
}

// rows lists the selectable lines: choosing the current folder, the parent,
// then the directories in name order.
func (b *browseModel) rows() []browseRow {
	rows := []browseRow{{kind: browseUse, name: "Use this folder", path: b.dir}}
	if parent := filepath.Dir(b.dir); parent != b.dir {
		rows = append(rows, browseRow{kind: browseParent, name: "..", path: parent})
	}
	for _, e := range b.entries {
		rows = append(rows, browseRow{
			kind: browseDir, name: e.name, path: filepath.Join(b.dir, e.name), hidden: e.hidden,
		})
	}
	return rows
}

// update handles one key. It reports whether the panel was closed, and the
// chosen folder when it was.
func (b *browseModel) update(msg tea.Msg) (browseResult, string) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return browseContinue, ""
	}
	switch key.String() {
	case "esc":
		return browseCancel, ""
	case "up":
		b.move(-1)
	case "down":
		b.move(1)
	case "pgup":
		b.move(-max(b.page, 1))
	case "pgdown":
		b.move(max(b.page, 1))
	case "enter":
		return b.enter()
	}
	return browseContinue, ""
}

// enter acts on the selected row.
func (b *browseModel) enter() (browseResult, string) {
	rows := b.rows()
	if len(rows) == 0 {
		return browseContinue, ""
	}
	r := rows[min(b.sel, len(rows)-1)]
	if r.kind == browseUse {
		return browseChoose, b.dir
	}
	b.open(r.path)
	return browseContinue, ""
}

// move changes the selection within the list.
func (b *browseModel) move(d int) {
	if n := len(b.rows()); n > 0 {
		b.sel = clampIndex(b.sel+d, n)
	}
}

// open enters a directory. A symlink is resolved once, so a link back to a
// parent cannot loop. A failure keeps the current directory and says why.
func (b *browseModel) open(dir string) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		b.err = "Cannot open " + safetext.Line(dir) + ": " + safetext.Line(err.Error())
		return
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		b.err = "Not a folder: " + safetext.Line(dir)
		return
	}
	entries, err := browseDirs(real)
	if err != nil {
		b.err = "Cannot read this folder: " + safetext.Line(err.Error())
		return
	}
	b.dir, b.entries, b.err = real, entries, ""
	b.sel, b.off = 0, 0
}

// render draws the panel as a box of w columns and at most h lines.
func (b *browseModel) render(w, h int, th theme) []string {
	pw := min(w-4, 76)
	if pw < 30 {
		pw = max(w-2, 20)
	}
	ph := min(h-2, 24)
	if ph < 8 {
		ph = 8
	}
	listH := ph - 5 // border, path, error-or-blank, rows, footer, border
	if listH < 1 {
		listH = 1
	}
	rows := b.rows()
	if b.sel >= len(rows) {
		b.sel = max(len(rows)-1, 0)
	}
	if b.sel < b.off {
		b.off = b.sel
	}
	if b.sel >= b.off+listH {
		b.off = b.sel - listH + 1
	}
	b.off = min(max(b.off, 0), max(len(rows)-listH, 0))
	b.page = listH
	inner := pw - 4 // the two border columns and one space on each side

	lines := make([]string, 0, ph)
	title := "Choose a folder"
	if fill := pw - 4 - width(title); fill < 3 {
		title = elideEnd(title, max(pw-8, 0))
	}
	fill := max(pw-4-width(title), 1)
	lines = append(lines, th.dim.Render("┌ ")+th.title.Render(title)+th.dim.Render(" "+strings.Repeat("─", fill)+"┐"))

	path := elideLeft(displayPath(b.dir), inner)
	lines = append(lines, th.dim.Render("│ ")+th.accent.Render(fit(path, inner))+th.dim.Render(" │"))

	errText := ""
	if b.err != "" {
		errText = b.err
	}
	lines = append(lines, th.dim.Render("│ ")+fitError(errText, inner, th)+th.dim.Render(" │"))

	for i := 0; i < listH; i++ {
		at := b.off + i
		if at >= len(rows) {
			lines = append(lines, th.dim.Render("│ ")+strings.Repeat(" ", inner)+th.dim.Render(" │"))
			continue
		}
		lines = append(lines, th.dim.Render("│ ")+b.rowLine(rows[at], at == b.sel, inner, th)+th.dim.Render(" │"))
	}

	hint := "enter open · pgup/pgdn page · esc cancel"
	if len(rows) > 0 && rows[b.sel].kind == browseUse {
		hint = "enter choose · pgup/pgdn page · esc cancel"
	}
	if len(rows) > listH {
		hint = fmt.Sprintf("%s  %d/%d", hint, b.sel+1, len(rows))
	}
	lines = append(lines, th.dim.Render("│ ")+th.dim.Render(fit(hint, inner))+th.dim.Render(" │"))
	lines = append(lines, th.dim.Render("└"+strings.Repeat("─", pw-2)+"┘"))
	return lines
}

// rowLine draws one row, selected or not, clipped and padded to inner.
func (b *browseModel) rowLine(r browseRow, selected bool, inner int, th theme) string {
	mark := "  "
	if selected {
		mark = "> "
	}
	text := mark + safetext.Line(r.name)
	var line string
	switch {
	case selected:
		line = th.cursor.Render(text)
	case r.kind == browseDir && r.hidden:
		line = th.dim.Render(text)
	default:
		line = text
	}
	return fit(line, inner)
}

// fitError draws the error line, or a blank line when there is no error.
func fitError(text string, w int, th theme) string {
	if text == "" {
		return strings.Repeat(" ", w)
	}
	return th.warn.Render(fit(text, w))
}

// elideLeft shortens s from the left, keeping its last columns, so the last
// parts of a path stay visible.
func elideLeft(s string, max int) string {
	if max <= 0 {
		return ""
	}
	total := width(s)
	if total <= max {
		return s
	}
	if max <= 1 {
		return "…"
	}
	return "…" + ansi.TruncateLeft(s, total-(max-1), "")
}

// overlay draws the panel over the setup screen, centered, without changing
// the width of any line.
func (b *browseModel) overlay(base string, w, h int, th theme) string {
	lines := strings.Split(base, "\n")
	box := b.render(w, h, th)
	if len(box) == 0 {
		return base
	}
	pw := width(box[0])
	x := max((w-pw)/2, 0)
	y := max((h-len(box))/2, 0)
	for i, line := range box {
		at := y + i
		if at >= len(lines) {
			break
		}
		left := ansi.Truncate(lines[at], x, "")
		if pad := x - width(left); pad > 0 {
			left += strings.Repeat(" ", pad)
		}
		right := ansi.TruncateLeft(lines[at], x+pw, "")
		out := left + line + right
		if pad := w - width(out); pad > 0 {
			out += strings.Repeat(" ", pad)
		}
		lines[at] = out
	}
	return strings.Join(lines, "\n")
}
