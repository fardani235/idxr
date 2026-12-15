package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/contents"
	"idxr/internal/index"
)

// openContents presses ctrl+o in the chat and waits for the tree.
func (h *harness) openContents() {
	h.t.Helper()
	h.keys("ctrl+o")
	h.until("the contents tree", func() bool { return h.app.screen == scrContents && !h.app.cm.loading })
}

// contentsChat is a chat over the fixture notes with no model, on the
// contents screen.
func contentsChat(t *testing.T, width, height int) (*world, *harness) {
	t.Helper()
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(width, height)
	h.untilChat()
	h.openContents()
	return w, h
}

// rowNames are the visible rows, each as its type and name.
func (h *harness) rowNames() []string {
	var out []string
	for _, r := range h.app.cm.rows {
		out = append(out, strings.Repeat("  ", r.depth)+r.node.Name)
	}
	return out
}

func (h *harness) wantRows(want ...string) {
	h.t.Helper()
	got := h.rowNames()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		h.t.Fatalf("rows:\n%s\nwant:\n%s\nscreen:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"), h.screen())
	}
}

// selectRow moves the selection to the row with a name.
func (h *harness) selectRow(name string) {
	h.t.Helper()
	for i, r := range h.app.cm.rows {
		if r.node.Name == name {
			h.app.cm.sel = i
			h.app.cm.reveal(h.app.contentsBody())
			return
		}
	}
	h.t.Fatalf("no row %q among:\n%s", name, strings.Join(h.rowNames(), "\n"))
}

func (h *harness) selectedName() string {
	if n := h.app.cm.selected(); n != nil {
		return n.Name
	}
	return ""
}

// rowY is the screen row of the visible row with a name.
func (h *harness) rowY(name string) int {
	h.t.Helper()
	m := &h.app.cm
	for i, r := range m.rows {
		if r.node.Name == name {
			if y := i - m.offset; y >= 0 && y < h.app.contentsBody() {
				return contentsHead + y
			}
			h.t.Fatalf("the row %q is not on screen", name)
		}
	}
	h.t.Fatalf("no row %q", name)
	return 0
}

func (h *harness) click(x, y int) {
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// clock gives the program a clock the test moves.
func (h *harness) clock() *time.Time {
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	h.app.now = func() time.Time { return at }
	return &at
}

func (h *harness) untilSource() {
	h.t.Helper()
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
}

// corpus-contents 4.1: the first view. Folders and files are folded, with
// their counts, and the workspace is named.
func TestContentsFirstView(t *testing.T) {
	_, h := contentsChat(t, 80, 24)
	h.wantRows("projects", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	s := h.screen()
	for _, want := range []string{
		"idxr · contents · default · 6 files · 9 sections",
		"> ▸ projects/  2 files, 5 sections",
		"    paper.pdf  3 pages",
		"  ▸ pricing.md  4 sections",
		"    scan.pdf  no text",
		"    tiny.md  no text",
		"/ search paths and headings",
		"enter open · a ask · / search · esc back",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the screen lacks %q:\n%s", want, s)
		}
	}
	checkWidth(t, h.raw(), 80)
	if strings.Count(s, "\n")+1 != 24 {
		t.Fatalf("the screen is %d rows:\n%s", strings.Count(s, "\n")+1, s)
	}
	// Narrow and short terminals keep every row inside the screen.
	for _, size := range [][2]int{{40, 10}, {41, 11}, {60, 12}, {200, 50}} {
		h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		checkWidth(t, h.raw(), size[0])
		if n := strings.Count(h.screen(), "\n") + 1; n != size[1] {
			t.Errorf("%dx%d: the screen is %d rows", size[0], size[1], n)
		}
	}
}

// corpus-contents 4.1, 4.2: folding and the keys of the tree.
func TestContentsKeys(t *testing.T) {
	_, h := contentsChat(t, 80, 24)

	// down and up move over the visible rows and stop at the ends.
	h.keys("up")
	if h.selectedName() != "projects" {
		t.Fatalf("up at the top selected %q", h.selectedName())
	}
	h.keys("down", "down")
	if h.selectedName() != "pricing.md" {
		t.Fatalf("selected %q", h.selectedName())
	}
	h.keys("down", "down", "down", "down")
	if h.selectedName() != "tiny.md" {
		t.Fatalf("down at the bottom selected %q", h.selectedName())
	}
	h.keys("home")
	if h.selectedName() != "projects" {
		t.Fatalf("home selected %q", h.selectedName())
	}

	// right unfolds a folder and the selection stays on it; right again
	// changes nothing.
	h.keys("right")
	h.wantRows("projects", "  deploy.md", "  meeting.markdown", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	if h.selectedName() != "projects" || !strings.Contains(h.screen(), "> ▾ projects/") {
		t.Fatalf("selected %q:\n%s", h.selectedName(), h.screen())
	}
	h.keys("right")
	if len(h.app.cm.rows) != 7 || h.selectedName() != "projects" {
		t.Fatal("right on an unfolded folder changed the tree")
	}
	// A file unfolds to its sections, in file order.
	h.keys("down", "right")
	h.wantRows("projects", "  deploy.md", "    Deploy checklist", "    Deploy checklist / Health check", "    Deploy checklist / Rollback",
		"  meeting.markdown", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	if !strings.Contains(h.screen(), "· Deploy checklist / Health check  lines 5–15") {
		t.Fatalf("%s", h.screen())
	}
	// left on a section goes to its file; left on an unfolded file folds
	// it; left on a folded file goes to its folder; left on a folded folder
	// at the top stays.
	h.keys("down", "down", "left")
	if h.selectedName() != "deploy.md" || len(h.app.cm.rows) != 10 {
		t.Fatalf("left on a section: %q, %d rows", h.selectedName(), len(h.app.cm.rows))
	}
	h.keys("left")
	if h.selectedName() != "deploy.md" || len(h.app.cm.rows) != 7 {
		t.Fatalf("left on an unfolded file: %q, %d rows", h.selectedName(), len(h.app.cm.rows))
	}
	h.keys("left")
	if h.selectedName() != "projects" || len(h.app.cm.rows) != 7 {
		t.Fatalf("left on a folded file: %q, %d rows", h.selectedName(), len(h.app.cm.rows))
	}
	h.keys("left")
	h.wantRows("projects", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	h.keys("left")
	if h.selectedName() != "projects" || len(h.app.cm.rows) != 5 {
		t.Fatal("left on a folded folder at the top moved")
	}

	// enter folds and unfolds a folder, and opens nothing.
	h.keys("enter")
	if len(h.app.cm.rows) != 7 || h.app.screen != scrContents {
		t.Fatalf("enter on a folder: %d rows, screen %v", len(h.app.cm.rows), h.app.screen)
	}
	h.keys("enter")
	if len(h.app.cm.rows) != 5 || h.app.screen != scrContents {
		t.Fatalf("enter on an unfolded folder: %d rows, screen %v", len(h.app.cm.rows), h.app.screen)
	}
	// A file with nothing below it does not unfold.
	h.selectRow("paper.pdf")
	h.keys("right")
	if len(h.app.cm.rows) != 5 {
		t.Fatal("a PDF unfolded")
	}
	// The folding of a folder is kept while it is folded: unfolding the
	// parent shows the file as it was left.
	h.selectRow("projects")
	h.keys("right", "down", "right", "up", "left", "right")
	if len(h.app.cm.rows) != 10 {
		t.Fatalf("the file's folding was lost: %d rows", len(h.app.cm.rows))
	}

	// esc closes to the question field.
	h.keys("esc")
	if h.app.screen != scrChat || h.app.focus != focusInput || !h.app.input.Focused() {
		t.Fatalf("esc: screen %v, focus %v", h.app.screen, h.app.focus)
	}
}

// corpus-contents 4.1: the search line.
func TestContentsSearch(t *testing.T) {
	_, h := contentsChat(t, 80, 24)
	// A fold and a selection to come back to.
	h.keys("right", "down", "down")
	if h.selectedName() != "meeting.markdown" {
		t.Fatalf("selected %q", h.selectedName())
	}
	before := h.rowNames()

	// "/" gives the line the keyboard: letters are text, not commands.
	h.keys("/")
	if !h.app.cm.typing {
		t.Fatal("/ did not focus the search line")
	}
	h.typeText("a")
	if h.app.screen != scrContents || h.app.cm.query != "a" || h.app.input.Value() != "" {
		t.Fatalf("a typed in the line started something: %v %q %q", h.app.screen, h.app.cm.query, h.app.input.Value())
	}
	h.keys("backspace")
	if h.app.cm.query != "" || strings.Join(h.rowNames(), "\n") != strings.Join(before, "\n") {
		t.Fatalf("backspace to nothing: %q\n%s", h.app.cm.query, strings.Join(h.rowNames(), "\n"))
	}

	// A path matches without case, and the folders that hold the file are
	// shown and unfolded.
	h.typeText("DEPLOY.md")
	h.wantRows("projects", "  deploy.md")
	if !strings.Contains(h.screen(), "/ DEPLOY.md▏") {
		t.Fatalf("%s", h.screen())
	}
	// enter keeps the line and gives the tree the keyboard.
	h.keys("enter")
	if h.app.cm.typing || h.app.cm.query != "DEPLOY.md" || h.app.screen != scrContents {
		t.Fatalf("enter in the line: typing %v, query %q", h.app.cm.typing, h.app.cm.query)
	}
	h.wantRows("projects", "  deploy.md")
	// The file that matched by its path unfolds to all its sections.
	h.selectRow("deploy.md")
	h.keys("right")
	h.wantRows("projects", "  deploy.md", "    Deploy checklist", "    Deploy checklist / Health check", "    Deploy checklist / Rollback")

	// A heading matches: only the matching sections, with their file and
	// folders, unfolded.
	h.keys("/", "ctrl+u")
	if !h.app.cm.typing || h.app.cm.query != "" {
		t.Fatal("ctrl+u did not clear the line and keep it focused")
	}
	h.typeText("rollBACK")
	h.wantRows("projects", "  deploy.md", "    Deploy checklist / Rollback")
	h.keys("ctrl+u")
	h.typeText("open questions")
	h.wantRows("pricing.md", "  Pricing / Open questions")
	// A folder name is part of a path: every file below it matches.
	h.keys("ctrl+u")
	h.typeText("projects/")
	h.wantRows("projects", "  deploy.md", "  meeting.markdown")
	// Letters outside A to Z are compared as they are.
	h.keys("ctrl+u")
	h.typeText("PRİCING")
	if len(h.app.cm.rows) != 0 {
		t.Fatalf("a non-ascii letter was folded:\n%s", strings.Join(h.rowNames(), "\n"))
	}

	// Nothing matches: no rows, and the screen says so.
	h.keys("ctrl+u")
	h.typeText("zzz-nothing")
	if len(h.app.cm.rows) != 0 || !strings.Contains(h.screen(), "Nothing matches “zzz-nothing”") {
		t.Fatalf("%s", h.screen())
	}
	// Keys that act on a row do nothing without one.
	h.keys("enter")
	h.keys("a", "right", "left", "down", "up", "enter")
	if h.app.screen != scrContents || h.app.input.Value() != "" {
		t.Fatalf("a key acted on no row: %v", h.app.screen)
	}

	// esc in the line clears it, stays on the screen, and brings the
	// folding and the selection back.
	h.keys("/", "esc")
	if h.app.screen != scrContents || h.app.cm.typing || h.app.cm.query != "" {
		t.Fatalf("esc in the line: screen %v, typing %v, query %q", h.app.screen, h.app.cm.typing, h.app.cm.query)
	}
	if strings.Join(h.rowNames(), "\n") != strings.Join(before, "\n") || h.selectedName() != "meeting.markdown" {
		t.Fatalf("the tree was not restored: selected %q\n%s", h.selectedName(), strings.Join(h.rowNames(), "\n"))
	}
	// A fold made during the search is not kept either.
	h.keys("/")
	h.typeText("pricing")
	h.keys("enter", "left")
	h.keys("/", "ctrl+u", "esc")
	if strings.Join(h.rowNames(), "\n") != strings.Join(before, "\n") {
		t.Fatalf("a fold of the search was kept:\n%s", strings.Join(h.rowNames(), "\n"))
	}

	// A paste goes to the line as one clean line, and the line has a bound.
	h.keys("/")
	h.send(tea.PasteMsg{Content: "roll\x1b[2J\nback"})
	if strings.ContainsAny(h.app.cm.query, "\x1b\n") {
		t.Fatalf("the line holds %q", h.app.cm.query)
	}
	h.keys("ctrl+u")
	h.send(tea.PasteMsg{Content: strings.Repeat("é", 5000)})
	if n := len([]rune(h.app.cm.query)); n != contentsQueryLimit {
		t.Fatalf("the line holds %d characters", n)
	}
	checkWidth(t, h.raw(), 80)
	// A paste with the tree focused is not a command and not a search.
	h.keys("esc")
	h.send(tea.PasteMsg{Content: "a"})
	if h.app.cm.query != "" || h.app.screen != scrContents || h.app.input.Value() != "" {
		t.Fatal("a paste acted on the tree")
	}
	// esc with the tree focused closes the screen, also with a kept line.
	h.keys("/")
	h.typeText("pricing")
	h.keys("enter", "esc")
	if h.app.screen != scrChat {
		t.Fatalf("esc on the tree: %v", h.app.screen)
	}
}

// corpus-contents 4.1: a tree longer than the screen scrolls, shows a
// scrollbar on the right, and takes the wheel and the mouse on the bar.
func TestContentsLongTree(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	for i := 0; i < 60; i++ {
		w.write(fmt.Sprintf("many/note-%02d.md", i), fmt.Sprintf("# Note %d\n\nThis is note number %d with enough letters to pass the minimum.\n", i, i))
	}
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()
	h.typeText("a draft")
	h.openContents()
	body := h.app.contentsBody()
	m := &h.app.cm
	if bar := m.barState(body); bar.thumb != 0 {
		t.Fatalf("a scrollbar for %d rows in %d", len(m.rows), body)
	}
	h.keys("right")
	if len(m.rows) != 66 {
		t.Fatalf("%d rows", len(m.rows))
	}
	bar := m.barState(body)
	if bar.thumb == 0 || bar.pos != 0 {
		t.Fatalf("bar %+v", bar)
	}
	lines := strings.Split(h.screen(), "\n")
	if !strings.HasSuffix(lines[contentsHead], "█") || !strings.HasSuffix(lines[contentsHead+body-1], "│") {
		t.Fatalf("no scrollbar on the right:\n%s", h.screen())
	}
	checkWidth(t, h.raw(), 80)
	if got := strings.Count(h.screen(), "note-"); got != body-1 {
		t.Fatalf("%d file rows on screen, the tree has %d rows of room", got, body)
	}

	// The wheel moves the rows, and the question field keeps its text.
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.offset != wheelLines || h.app.input.Value() != "a draft" || m.sel != 0 {
		t.Fatalf("wheel down: offset %d, selection %d, field %q", m.offset, m.sel, h.app.input.Value())
	}
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.offset != 0 {
		t.Fatalf("wheel up: offset %d", m.offset)
	}
	for i := 0; i < 100; i++ {
		h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	}
	if m.offset != len(m.rows)-body {
		t.Fatalf("the wheel passed the end: offset %d", m.offset)
	}
	if bar := m.barState(body); bar.pos+bar.thumb != body {
		t.Fatalf("the thumb is not at the bottom: %+v", bar)
	}

	// A click on the track above the thumb pages up, below it pages down.
	h.click(79, contentsHead)
	if want := len(m.rows) - body - (body - 1); m.offset != want || h.app.scrollDrag {
		t.Fatalf("a track click: offset %d, want %d", m.offset, want)
	}
	h.click(79, contentsHead+body-1)
	if m.offset != len(m.rows)-body {
		t.Fatalf("a track click below: offset %d", m.offset)
	}
	// A drag of the thumb scrolls with the pointer, and ends on release.
	bar = m.barState(body)
	h.send(tea.MouseClickMsg{X: 79, Y: contentsHead + bar.pos, Button: tea.MouseLeft})
	if !h.app.scrollDrag {
		t.Fatal("a click on the thumb did not start a drag")
	}
	start := m.offset
	h.send(tea.MouseMotionMsg{X: 79, Y: contentsHead + bar.pos - 4, Button: tea.MouseLeft})
	if m.offset >= start {
		t.Fatalf("the drag did not scroll: %d -> %d", start, m.offset)
	}
	h.send(tea.MouseMotionMsg{X: 79, Y: contentsHead - 50, Button: tea.MouseLeft})
	if m.offset != 0 {
		t.Fatalf("a drag past the top: offset %d", m.offset)
	}
	h.send(tea.MouseReleaseMsg{X: 79, Y: contentsHead, Button: tea.MouseLeft})
	if h.app.scrollDrag {
		t.Fatal("the drag did not end")
	}
	h.send(tea.MouseMotionMsg{X: 79, Y: contentsHead + 5, Button: tea.MouseLeft})
	if m.offset != 0 {
		t.Fatal("a motion after the release scrolled")
	}

	// The keys keep the selection on screen.
	h.keys("end")
	if m.sel != len(m.rows)-1 || m.offset != len(m.rows)-body {
		t.Fatalf("end: selection %d, offset %d", m.sel, m.offset)
	}
	h.keys("pgup")
	if m.sel != len(m.rows)-1-(body-1) || m.sel < m.offset {
		t.Fatalf("pgup: selection %d, offset %d", m.sel, m.offset)
	}
	h.keys("home", "pgdown")
	if m.sel != body-1 || m.offset != 0 {
		t.Fatalf("pgdown: selection %d, offset %d", m.sel, m.offset)
	}
	// A smaller window keeps the offset inside the rows.
	h.keys("end")
	h.send(tea.WindowSizeMsg{Width: 80, Height: 60})
	h.screen()
	if m.offset != len(m.rows)-h.app.contentsBody() {
		t.Fatalf("after a resize: offset %d", m.offset)
	}
}

// corpus-contents 4.2: clicks. A folder or file row selects and folds, a
// section row selects, a double click opens, and a click elsewhere does
// nothing.
func TestContentsMouse(t *testing.T) {
	_, h := contentsChat(t, 80, 24)
	now := h.clock()
	m := &h.app.cm
	tick := func(d time.Duration) { *now = now.Add(d) }

	// A click anywhere on a folder row selects and unfolds it.
	h.selectRow("tiny.md")
	h.click(40, h.rowY("projects"))
	if h.selectedName() != "projects" || len(m.rows) != 7 {
		t.Fatalf("a folder click: %q, %d rows", h.selectedName(), len(m.rows))
	}
	// A second click within the interval is the second of a double click:
	// the folder does not fold again, and nothing opens.
	tick(200 * time.Millisecond)
	h.click(2, h.rowY("projects"))
	if len(m.rows) != 7 || h.app.screen != scrContents {
		t.Fatalf("a double click on a folder: %d rows, screen %v", len(m.rows), h.app.screen)
	}
	// A third click starts again: it folds.
	tick(200 * time.Millisecond)
	h.click(2, h.rowY("projects"))
	if len(m.rows) != 5 {
		t.Fatalf("the click after a double click: %d rows", len(m.rows))
	}
	// A slow second click is a single click.
	tick(2 * time.Second)
	h.click(2, h.rowY("projects"))
	if len(m.rows) != 7 {
		t.Fatalf("a slow second click: %d rows", len(m.rows))
	}

	// A file click selects and unfolds it; a section click only selects.
	tick(2 * time.Second)
	h.click(10, h.rowY("deploy.md"))
	if h.selectedName() != "deploy.md" || len(m.rows) != 10 {
		t.Fatalf("a file click: %q, %d rows", h.selectedName(), len(m.rows))
	}
	tick(2 * time.Second)
	h.click(30, h.rowY("Deploy checklist / Rollback"))
	if h.selectedName() != "Deploy checklist / Rollback" || len(m.rows) != 10 || h.app.screen != scrContents {
		t.Fatalf("a section click: %q, %d rows, screen %v", h.selectedName(), len(m.rows), h.app.screen)
	}
	// A click on another row is not the second of a double click.
	tick(100 * time.Millisecond)
	h.click(30, h.rowY("Deploy checklist / Health check"))
	if h.app.screen != scrContents || h.selectedName() != "Deploy checklist / Health check" {
		t.Fatalf("two clicks on two rows opened something: %v", h.app.screen)
	}
	// A double click on a section opens the source at it.
	tick(100 * time.Millisecond)
	h.click(30, h.rowY("Deploy checklist / Health check"))
	h.untilSource()
	if !strings.Contains(h.screen(), "projects/deploy.md · Deploy checklist / Health check · lines 5–15") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("esc")
	if h.app.screen != scrContents || h.selectedName() != "Deploy checklist / Health check" || len(m.rows) != 10 {
		t.Fatalf("back from the source: %v, %q, %d rows", h.app.screen, h.selectedName(), len(m.rows))
	}

	// A double click on a file selects it and opens its first section.
	tick(2 * time.Second)
	h.click(10, h.rowY("pricing.md"))
	tick(100 * time.Millisecond)
	h.click(10, h.rowY("pricing.md"))
	h.untilSource()
	if !strings.Contains(h.screen(), "pricing.md · Pricing · lines 1–4") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("esc")
	if h.selectedName() != "pricing.md" {
		t.Fatalf("selected %q", h.selectedName())
	}
	// A double click on a file with no text says its status and opens
	// nothing.
	tick(2 * time.Second)
	h.click(10, h.rowY("scan.pdf"))
	tick(100 * time.Millisecond)
	h.click(10, h.rowY("scan.pdf"))
	h.settle()
	if h.app.screen != scrContents || !strings.Contains(h.screen(), "scan.pdf has no text to open: the index recorded it as no text") {
		t.Fatalf("%s", h.screen())
	}

	// Clicks that are not on a row or the bar do nothing.
	rows, sel := len(m.rows), m.sel
	tick(2 * time.Second)
	for _, at := range [][2]int{{5, 0}, {5, 1}, {5, 2}, {5, 22}, {5, 23}, {5, contentsHead + rows}, {5, contentsHead + rows + 3},
		{79, contentsHead}, {80, contentsHead}, {-1, contentsHead}, {5, -1}, {5, 400}} {
		h.click(at[0], at[1])
		tick(2 * time.Second)
		if len(m.rows) != rows || m.sel != sel || m.offset != 0 || h.app.screen != scrContents || h.app.scrollDrag {
			t.Fatalf("a click at %v did something: %d rows, selection %d", at, len(m.rows), m.sel)
		}
	}
	// Another button does nothing either.
	h.send(tea.MouseClickMsg{X: 5, Y: h.rowY("projects"), Button: tea.MouseRight})
	h.send(tea.MouseClickMsg{X: 5, Y: h.rowY("projects"), Button: tea.MouseMiddle})
	if len(m.rows) != rows || m.sel != sel {
		t.Fatal("a right or middle click did something")
	}
	// The wheel on a tree that fits moves nothing.
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.offset != 0 {
		t.Fatalf("offset %d", m.offset)
	}
}

// corpus-contents 4.3: a source opened from the tree is the file as it is,
// at the section, and is not a citation.
func TestContentsOpensASource(t *testing.T) {
	w, h := contentsChat(t, 100, 30)

	// enter on a section.
	h.selectRow("pricing.md")
	h.keys("right")
	h.selectRow("Pricing / Floor")
	h.keys("enter")
	h.untilSource()
	s := h.screen()
	if !strings.Contains(s, " pricing.md · Pricing / Floor · lines 11–16") || strings.Contains(s, "citation") {
		t.Fatalf("%s", s)
	}
	if !strings.Contains(s, "e edit · j/k scroll · g section · G end · esc back") || strings.Contains(s, "y copy") {
		t.Fatalf("the footer:\n%s", s)
	}
	doc := h.app.src.doc()
	for _, l := range doc.lines {
		if want := l.num >= 11 && l.num <= 16; l.marked != want {
			t.Fatalf("line %d marked %v", l.num, l.marked)
		}
	}
	if len(doc.banner) != 0 || h.app.src.data.stale {
		t.Fatalf("banner %q", doc.banner)
	}
	// y copies nothing and says nothing; the scroll keys work.
	h.keys("y")
	h.settle()
	if h.app.flash != "" {
		t.Fatalf("y said %q", h.app.flash)
	}
	h.keys("G", "g", "j", "k")
	// esc returns to the tree with the same selection and folding.
	h.keys("esc")
	if h.app.screen != scrContents || h.selectedName() != "Pricing / Floor" || len(h.app.cm.rows) != 9 {
		t.Fatalf("back: %v, %q, %d rows", h.app.screen, h.selectedName(), len(h.app.cm.rows))
	}

	// enter on a Markdown file opens its first section; q returns too.
	h.selectRow("pricing.md")
	h.keys("enter")
	h.untilSource()
	if !strings.Contains(h.screen(), " pricing.md · Pricing · lines 1–4") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("q")
	if h.app.screen != scrContents || h.selectedName() != "pricing.md" {
		t.Fatalf("q: %v, %q", h.app.screen, h.selectedName())
	}

	// enter on a PDF opens page 1 and says the page.
	h.selectRow("paper.pdf")
	h.keys("enter")
	h.untilSource()
	s = h.screen()
	if !strings.Contains(s, " paper.pdf · page 1 of 3") || strings.Contains(s, "citation") || len(h.app.src.doc().lines) == 0 {
		t.Fatalf("%s", s)
	}
	if len(h.app.src.doc().banner) != 0 {
		t.Fatalf("banner %q", h.app.src.doc().banner)
	}
	// A PDF is not opened in an editor.
	h.keys("e")
	if h.app.flash != flashPDF {
		t.Fatalf("flash %q", h.app.flash)
	}
	h.keys("esc")

	// A file whose status is not ok says so and does not open.
	for _, name := range []string{"scan.pdf", "tiny.md"} {
		h.selectRow(name)
		h.keys("enter")
		h.settle()
		if h.app.screen != scrContents || !strings.Contains(h.screen(), name+" has no text to open: the index recorded it as no text") {
			t.Fatalf("%s:\n%s", name, h.screen())
		}
		// The next key clears the line.
		h.keys("up")
		if strings.Contains(h.screen(), "has no text to open") {
			t.Fatal("the status stayed after a key")
		}
	}

	// The file changed since it was indexed: the view shows it as it is,
	// with no notice that a citation is stale.
	w.write("pricing.md", "# Pricing\n\nRewritten after the index was made.\n\n## Decision\n\nA new decision.\n")
	h.selectRow("pricing.md")
	h.keys("enter")
	h.untilSource()
	s = h.screen()
	if !strings.Contains(s, "Rewritten after the index was made.") || strings.Contains(s, "changed since it was indexed") ||
		h.app.src.data.stale || len(h.app.src.doc().banner) != 0 {
		t.Fatalf("%s", s)
	}
	// c and r, the keys of a stale citation, do nothing.
	h.keys("c", "r")
	if h.app.screen != scrSource || h.app.src.current {
		t.Fatal("a stale-citation key acted")
	}
	h.keys("esc")
	// A section whose lines are past the end of the file now says so.
	h.keys("right")
	h.selectRow("Pricing / Open questions")
	h.keys("enter")
	h.untilSource()
	if b := h.app.src.doc().banner; len(b) != 1 || !strings.Contains(b[0], "shorter now than when it was indexed") {
		t.Fatalf("banner %q", b)
	}
	h.keys("esc")
	// The file is gone: the view says so and shows nothing.
	if err := os.Remove(filepath.Join(w.notes, "pricing.md")); err != nil {
		t.Fatal(err)
	}
	h.selectRow("pricing.md")
	h.keys("enter")
	h.untilSource()
	if b := h.app.src.doc().banner; len(b) != 1 || !strings.Contains(b[0], "can no longer be read") || strings.Contains(b[0], "stored conversation") {
		t.Fatalf("banner %q", b)
	}
	h.keys("esc")
	if h.app.screen != scrContents {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// A path in the index cannot lead the source view out of the folder.
func TestContentsSourceStaysInTheFolder(t *testing.T) {
	w, h := contentsChat(t, 80, 24)
	secret := filepath.Join(filepath.Dir(w.home), "secret.md")
	if err := os.WriteFile(secret, []byte("# Secret\n\nzyzzyva-outside-the-folder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(w.notes, "link.md")); err != nil {
		t.Skip(err)
	}
	for _, path := range []string{"../../secret.md", secret, "link.md", "projects/../../../secret.md"} {
		file := &contents.Node{Type: contents.File, Name: "x.md", Path: path, Kind: "markdown", Status: index.StatusOK}
		h.run(h.app.openContentsSource(file))
		h.untilSource()
		if strings.Contains(h.screen(), "zyzzyva") || !strings.Contains(h.screen(), "can no longer be read") {
			t.Fatalf("%q was read:\n%s", path, h.screen())
		}
		h.keys("esc")
	}
}

// corpus-contents 4.4: the scoped question of each kind of row. It is put in
// the field with the cursor at its end, and nothing is sent.
func TestContentsScopedQuestion(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.write("My Notes/v1.2/the \"big\" plan.md", "# The \"big\" one\n\nA note in a folder with a space and a dot in its name.\n\n## back\\slash\n\nA heading that holds a backslash, with enough text to index.\n")
	w.write("projects/alpha/plan.md", "# Plan\n\nIntro text of the plan, long enough to be a passage.\n\n## Pricing / Decision\n\nThe decision was twenty dollars a month for every account.\n")
	w.configure(nil)
	h := w.start(120, 30)
	h.untilChat()
	before := len(h.app.tr.items)

	ask := func(path []string, want string) {
		t.Helper()
		h.openContents()
		for i, name := range path {
			h.selectRow(name)
			if i < len(path)-1 {
				h.keys("right")
			}
		}
		h.keys("a")
		if h.app.screen != scrChat || h.app.focus != focusInput || !h.app.input.Focused() {
			t.Fatalf("%v: screen %v, focus %v", path, h.app.screen, h.app.focus)
		}
		if got := h.app.input.Value(); got != want {
			t.Fatalf("%v:\n got %s\nwant %s", path, got, want)
		}
		// The cursor is after the words: what is typed next is added there.
		h.typeText("!")
		if got := h.app.input.Value(); got != want+"!" {
			t.Fatalf("%v: typing went to %q", path, got)
		}
		h.keys("backspace")
	}
	ask([]string{"projects", "alpha"}, `folder:projects/alpha what is in this folder?`)
	ask([]string{"projects", "alpha", "plan.md"}, `file:"projects/alpha/plan.md" what does this say?`)
	ask([]string{"projects", "alpha", "plan.md", "Plan / Pricing / Decision"},
		`file:"projects/alpha/plan.md" section:"Plan / Pricing / Decision" what does this say?`)
	ask([]string{"paper.pdf"}, `file:"paper.pdf" what does this say?`)
	ask([]string{"My Notes"}, `folder:"My Notes" what is in this folder?`)
	ask([]string{"My Notes", "v1.2"}, `folder:"My Notes/v1.2" what is in this folder?`)
	ask([]string{"My Notes", "v1.2", `the "big" plan.md`}, `file:"My Notes/v1.2/the \"big\" plan.md" what does this say?`)
	ask([]string{"My Notes", "v1.2", `the "big" plan.md`, `The "big" one`},
		`file:"My Notes/v1.2/the \"big\" plan.md" section:"The \"big\" one" what does this say?`)
	ask([]string{"My Notes", "v1.2", `the "big" plan.md`, `The "big" one / back\slash`},
		`file:"My Notes/v1.2/the \"big\" plan.md" section:"The \"big\" one / back\\slash" what does this say?`)

	// Nothing was searched or asked, and the field can be edited.
	h.settle()
	if len(h.app.tr.items) != before || h.app.asking || h.app.current != nil || !h.app.filters.Empty() {
		t.Fatalf("a question was sent: %d items", len(h.app.tr.items))
	}
	// The question that was in the field before is recalled with up.
	if q, ok := h.app.recall.older(h.app.input.Value()); !ok || !strings.HasPrefix(q, `file:"My Notes/v1.2/the \"big\" plan.md" section:"The \"big\" one"`) {
		t.Fatalf("the earlier text is not recalled: %q, %v", q, ok)
	}

	// Sent, the question searches that section and nothing else.
	h.app.input.SetValue("")
	h.openContents()
	h.selectRow("My Notes")
	h.keys("right")
	h.selectRow("v1.2")
	h.keys("right")
	h.selectRow(`the "big" plan.md`)
	h.keys("right")
	h.selectRow(`The "big" one / back\slash`)
	h.keys("a")
	for i := 0; i < len("what does this say?"); i++ {
		h.keys("backspace")
	}
	ex := h.ask("heading backslash")
	if len(ex.hits) != 1 || ex.hits[0].Path != `My Notes/v1.2/the "big" plan.md` || ex.hits[0].HeadingPath != `The "big" one / back\slash` {
		t.Fatalf("hits %+v, notes %+v", ex.hits, ex.notes)
	}
	if got := h.app.filters; len(got.Files) != 1 || len(got.Sections) != 1 {
		t.Fatalf("filters %+v", got)
	}
	if !strings.Contains(h.screen(), `filters: file:"My Notes/v1.2/the \"big\" plan.md" section:"The \"big\" one / back\\slash"`) {
		t.Fatalf("the filter line:\n%s", h.screen())
	}
}

// A name the question field cannot hold exactly is refused: the field keeps
// its text, and the screen says why.
func TestContentsScopedQuestionRefusesAName(t *testing.T) {
	_, h := contentsChat(t, 80, 24)
	h.keys("esc")
	h.typeText("my draft")
	h.openContents()
	long := strings.Repeat("d", 250)
	for _, path := range []string{
		"line\nbreak.md",
		"escape\x1b[2J.md",
		"bidi\u202egnp.md",
		"tab\there.md",
		strings.Repeat(long+"/", 9) + "x.md",
		"", // a folder whose name is only spaces, below
	} {
		file := &contents.Node{Type: contents.File, Name: "x.md", Path: path, Kind: "markdown", Status: index.StatusOK}
		if path == "" {
			// The folder filter refuses a value that is only spaces.
			file = &contents.Node{Type: contents.Folder, Name: " ", Path: " "}
		}
		h.run(h.app.askAbout(file))
		h.settle()
		if h.app.screen != scrContents || h.app.input.Value() != "my draft" {
			t.Fatalf("%q: screen %v, field %q", path, h.app.screen, h.app.input.Value())
		}
		if !strings.Contains(h.app.flash, "cannot be written in the question field") {
			t.Fatalf("%q: flash %q", path, h.app.flash)
		}
		h.app.flash = ""
	}
	// A long path that fits is taken whole.
	fits := strings.Repeat(long+"/", 7) + "x.md"
	file := &contents.Node{Type: contents.File, Name: "x.md", Path: fits, Kind: "markdown", Status: index.StatusOK}
	h.run(h.app.askAbout(file))
	if want := `file:"` + fits + `" what does this say?`; h.app.input.Value() != want || h.app.screen != scrChat {
		t.Fatalf("a long path: %d characters in the field, screen %v", len(h.app.input.Value()), h.app.screen)
	}
}

// corpus-contents 5.1: ctrl+o opens and closes; the field keeps its text and
// the transcript is as it was.
func TestContentsOpensFromTheChat(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(100, 30)
	h.untilChat()
	if !strings.Contains(h.screen(), "ctrl+o contents") {
		t.Fatalf("the hint row does not name the key:\n%s", h.screen())
	}
	h.ask("pricing floor")
	h.keys("ctrl+x", "ctrl+x") // read the events, so the row starts with the keys
	if !strings.Contains(h.screen(), "ctrl+o contents") {
		t.Fatalf("the hint row with an answer does not name the key:\n%s", h.screen())
	}
	items := len(h.app.tr.items)
	chat := h.screen()
	h.typeText("a half-typed question")
	typed := h.screen()

	h.openContents()
	if !strings.Contains(h.screen(), "idxr · contents · default") || h.app.input.Focused() {
		t.Fatalf("%s", h.screen())
	}
	h.keys("esc")
	if h.app.screen != scrChat || h.app.input.Value() != "a half-typed question" || !h.app.input.Focused() || h.screen() != typed {
		t.Fatalf("esc: %v, %q\n%s", h.app.screen, h.app.input.Value(), h.screen())
	}
	// The key closes too, from the tree and from the search line.
	h.openContents()
	h.keys("ctrl+o")
	if h.app.screen != scrChat || h.screen() != typed {
		t.Fatalf("ctrl+o on the tree: %v", h.app.screen)
	}
	h.openContents()
	h.keys("/")
	h.typeText("pric")
	h.keys("ctrl+o")
	if h.app.screen != scrChat || h.app.input.Value() != "a half-typed question" || len(h.app.tr.items) != items {
		t.Fatalf("ctrl+o in the search line: %v, %q", h.app.screen, h.app.input.Value())
	}
	// It opens from the transcript focus as well, and returns to the field.
	for range "a half-typed question" {
		h.keys("backspace")
	}
	if h.screen() != chat {
		t.Fatalf("the chat is not as it was:\n%s", h.screen())
	}
	h.keys("tab")
	if h.app.focus != focusTranscript {
		t.Fatal("tab did not focus the transcript")
	}
	h.openContents()
	h.keys("esc")
	if h.app.screen != scrChat || h.app.focus != focusInput {
		t.Fatalf("from the transcript: %v, %v", h.app.screen, h.app.focus)
	}
	// The tree is folded again each time the screen is opened from the chat.
	h.openContents()
	h.keys("right")
	h.keys("esc")
	h.openContents()
	h.wantRows("projects", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	// ctrl+c quits from the screen.
	h.keys("ctrl+c")
	if !h.quit {
		h.settle()
	}
	if !h.quit {
		t.Fatal("ctrl+c did not quit")
	}
}

// The hint row names the key where it has room, and keeps its other keys in
// view where it has not.
func TestContentsHint(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()
	h.keys("ctrl+x", "ctrl+x") // read the events, so the row starts with the keys
	for width, want := range map[int]string{
		120: "enter ask · ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+r reindex · ctrl+c quit",
		80:  "enter ask · ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+c quit",
		79:  "enter ask · ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+c qu…",
		60:  "enter ask · ctrl+o contents · ctrl+l history · ctrl+g wor…",
	} {
		h.send(tea.WindowSizeMsg{Width: width, Height: 24})
		if !strings.Contains(h.screen(), want) {
			t.Errorf("at %d columns the hint is not %q:\n%s", width, want, h.screen())
		}
		checkWidth(t, h.raw(), width)
	}
}

// corpus-contents 5.1: an answer that is being written goes on while the
// screen is open, and is in the transcript when it closes.
func TestContentsDoesNotStopAnAnswer(t *testing.T) {
	needPdftotext(t)
	w, srv := localWorld(t, "Usage ", "tiers ", "with ", "a floor [1].")
	srv.BlockAfter = 2
	h := w.start(100, 30)
	h.untilChat()
	h.typeText("what did we decide about pricing")
	h.keys("enter")
	h.until("the first tokens", func() bool { return h.app.current != nil && strings.Contains(h.app.current.raw, "tiers") })

	h.openContents()
	if !h.app.asking || h.app.current == nil {
		t.Fatal("opening the screen stopped the answer")
	}
	h.wantRows("projects", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	// The tree is used while the answer waits.
	h.keys("right", "down", "right", "/")
	h.typeText("roll")
	h.keys("enter")
	if !h.app.asking {
		t.Fatal("using the screen stopped the answer")
	}
	// The rest of the answer arrives with the screen open.
	close(srv.Release)
	h.until("the answer to finish", func() bool { return !h.app.asking })
	if h.app.screen != scrContents {
		t.Fatalf("the answer changed the screen to %v", h.app.screen)
	}
	h.keys("esc")
	ex := h.lastExchange()
	if ex.state != stDone || !strings.Contains(ex.text, "Usage tiers with a floor") || ex.partial {
		t.Fatalf("the answer: state %v, partial %v, %q", ex.state, ex.partial, ex.text)
	}
	if !strings.Contains(h.screen(), "Usage tiers with a floor") {
		t.Fatalf("%s", h.screen())
	}
}

// corpus-contents 5.2: the tree is the active workspace's, another
// workspace's after a switch, and the new index's after a re-index.
func TestContentsFollowsTheWorkspaceAndTheIndex(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	work := w.addWork()
	w.configure(w.withWork(work))
	h := w.start(100, 30)
	h.untilChat()
	h.openContents()
	if !strings.Contains(h.screen(), "idxr · contents · default · 6 files") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("esc")

	h.keys("ctrl+g", "down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	h.openContents()
	h.wantRows("plan.md")
	if !strings.Contains(h.screen(), "idxr · contents · work · 1 file · 1 section") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("esc")

	// A new file is not in the tree until the folder is indexed again and
	// the screen is opened again.
	if err := os.WriteFile(filepath.Join(work, "added.md"), []byte("# Added\n\nA note added after the first index, long enough to keep.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.openContents()
	h.wantRows("plan.md")
	h.keys("esc", "ctrl+r")
	h.until("the re-index", func() bool { return h.app.screen == scrChat && !h.app.idxRunning && h.app.files == 2 })
	h.openContents()
	h.wantRows("added.md", "plan.md")
	h.keys("esc")

	// A folder opened for one run has no workspace name: its path is shown.
	w2 := newWorld(t)
	w2.configure(nil)
	w2.env.FolderArg = filepath.Join(w2.home, "notes", "projects")
	h2 := w2.start(100, 30)
	h2.untilChat()
	h2.openContents()
	if !strings.Contains(h2.screen(), "idxr · contents · ~/notes/projects · 2 files") {
		t.Fatalf("%s", h2.screen())
	}
}

// corpus-contents 4.1: an index with no file says so and names idxr index.
func TestContentsOfAnEmptyIndex(t *testing.T) {
	w := newWorld(t)
	empty := filepath.Join(w.home, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	w.configure(func(c *config.Config) { setFolder(c, empty) })
	h := w.start(80, 24)
	h.untilChat()
	h.openContents()
	s := h.screen()
	if !strings.Contains(s, "The index holds no file. Run idxr index") || !strings.Contains(s, "0 files · 0 sections") {
		t.Fatalf("%s", s)
	}
	// No key does anything but close.
	h.keys("down", "right", "enter", "a", "left", "end", "pgdown")
	h.click(5, contentsHead)
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if h.app.screen != scrContents || h.app.input.Value() != "" {
		t.Fatalf("screen %v", h.app.screen)
	}
	h.keys("/")
	h.typeText("x")
	if !strings.Contains(h.screen(), "The index holds no file") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("esc", "esc")
	if h.app.screen != scrChat {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// Names from the index are drawn as text: an escape sequence in a file name
// or a heading does not reach the terminal, and each row stays one row.
func TestContentsNamesAreDrawnAsText(t *testing.T) {
	w := newWorld(t)
	evil := "evil\x1b]0;owned\x07\x1b[2J\x1b[31m.md"
	if err := os.WriteFile(filepath.Join(w.notes, evil), []byte("# Head\x1b[2J\x1b]52;c;AAAA\x07ing\u202e\n\nA note whose name and heading carry escape sequences, long enough.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()
	h.openContents()
	h.selectRow(evil)
	h.keys("right")
	raw := h.raw()
	for _, bad := range []string{"\x1b]", "\x1b[2J", "\x07", "\u202e"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("the screen holds %q", bad)
		}
	}
	if n := strings.Count(h.screen(), "\n") + 1; n != 24 {
		t.Fatalf("%d rows", n)
	}
	checkWidth(t, raw, 80)
	// The source view of it is drawn as text too.
	h.keys("enter")
	h.untilSource()
	raw = h.raw()
	for _, bad := range []string{"\x1b]", "\x1b[2J", "\x07", "\u202e"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("the source view holds %q", bad)
		}
	}
	// The search line is drawn as text as well.
	h.keys("esc", "/")
	h.send(tea.PasteMsg{Content: "\x1b]0;x\x07\x1b[2J"})
	h.typeText("\x1b")
	if raw := h.raw(); strings.Contains(raw, "\x1b]") || strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x07") {
		t.Fatal("the search line wrote an escape sequence")
	}
}

// The screen only reads: no file of the folder, the index, the
// configuration, or the state changes while it is used.
func TestContentsWritesNothing(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()
	h.settle()
	base := filepath.Dir(w.home)
	before := snapshot(t, base)

	h.openContents()
	h.keys("right", "down", "right", "down", "enter")
	h.untilSource()
	h.keys("esc", "/")
	h.typeText("pricing")
	h.keys("enter", "down", "enter")
	h.untilSource()
	h.keys("esc")
	h.selectRow("pricing.md")
	h.keys("a")
	h.openContents()
	h.keys("esc")
	h.settle()

	after := snapshot(t, base)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s was written", path)
		}
	}
}

// A read of the index that fails is said on the screen, and a result that
// arrives after the screen was closed is dropped.
func TestContentsLoadFailureAndLateResult(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()

	// A result of an earlier read does not replace the tree.
	h.openContents()
	gen := h.app.cm.gen
	h.keys("esc")
	h.send(contentsLoadedMsg{gen: gen, tree: contents.Build(nil)})
	if h.app.screen != scrChat {
		t.Fatalf("a late result changed the screen to %v", h.app.screen)
	}
	h.openContents()
	h.send(contentsLoadedMsg{gen: gen, tree: contents.Build(nil)})
	h.wantRows("projects", "paper.pdf", "pricing.md", "scan.pdf", "tiny.md")
	h.keys("esc")

	// A failure is one clean line, and esc still closes.
	h.keys("ctrl+o")
	h.app.cm.loading = true
	h.send(contentsLoadedMsg{gen: h.app.cm.gen, err: fmt.Errorf("disk\x1b[2J\nerror")})
	s := h.screen()
	if !strings.Contains(s, "The index could not be read: disk") || strings.Contains(h.raw(), "\x1b[2J") {
		t.Fatalf("%s", s)
	}
	h.keys("down", "enter", "a", "/")
	if h.app.screen != scrContents || h.app.cm.typing {
		t.Fatalf("a key acted on a failed read: %v", h.app.screen)
	}
	h.keys("esc")
	if h.app.screen != scrChat {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// The search and the row window hold at the size the index allows: a tree
// of a hundred thousand sections is narrowed and drawn without delay worth
// measuring, and only the visible rows are drawn.
func TestContentsLargeTree(t *testing.T) {
	var files []index.OutlineFile
	for i := 0; i < 2000; i++ {
		f := index.OutlineFile{Path: fmt.Sprintf("dir-%02d/sub-%d/note-%04d.md", i%40, i%7, i), Kind: "markdown", Status: index.StatusOK}
		for j := 0; j < 50; j++ {
			f.Sections = append(f.Sections, index.OutlineSection{Heading: fmt.Sprintf("Note %d / Part %d", i, j), FirstLine: j*10 + 1, LastLine: j*10 + 9})
		}
		files = append(files, f)
	}
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()
	h.keys("ctrl+o")
	h.app.cm.loading = true
	h.send(contentsLoadedMsg{gen: h.app.cm.gen, tree: contents.Build(files)})
	m := &h.app.cm
	if m.tree.Sections != 100000 || len(m.rows) != 40 {
		t.Fatalf("%d sections, %d rows", m.tree.Sections, len(m.rows))
	}
	start := time.Now()
	h.keys("/")
	h.typeText("part 4")
	if len(m.rows) < 20000 {
		t.Fatalf("%d rows match", len(m.rows))
	}
	h.screen()
	h.keys("enter", "end", "pgup", "home")
	h.screen()
	h.keys("/", "esc")
	if len(m.rows) != 40 {
		t.Fatalf("%d rows after the search", len(m.rows))
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("searching and drawing took %v", d)
	}
	if n := strings.Count(h.screen(), "\n") + 1; n != 24 {
		t.Fatalf("%d rows on screen", n)
	}
}

func TestContainsFold(t *testing.T) {
	for _, c := range []struct {
		s, q string
		want bool
	}{
		{"Pricing / Decision", "decision", true},
		{"Pricing / Decision", "pricing / d", true},
		{"PRICING", "pricing", true},
		{"pricing", "pricing", true},
		{"pricin", "pricing", false},
		{"", "a", false},
		{"aab", "ab", true},
		{"ÉCOLE", "école", false},
		{"École", "École", true},
		{"a\x00B", "\x00b", true},
		{"xyz", "z", true},
	} {
		if got := containsFold(c.s, foldASCII(c.q)); got != c.want {
			t.Errorf("containsFold(%q, %q) = %v", c.s, c.q, got)
		}
	}
	if foldASCII("ÀBC d") != "Àbc d" || foldASCII("abc") != "abc" {
		t.Error("foldASCII")
	}
}

// A Markdown file the index holds no section for opens at its top, with no
// line marked, no place in the title, and no notice.
func TestContentsOpensAFileWithoutSections(t *testing.T) {
	_, h := contentsChat(t, 80, 24)
	file := &contents.Node{Type: contents.File, Name: "pricing.md", Path: "pricing.md", Kind: "markdown", Status: index.StatusOK}
	h.run(h.app.openContentsSource(file))
	h.untilSource()
	doc := h.app.src.doc()
	if len(doc.banner) != 0 || h.app.src.offset != 0 || len(doc.lines) == 0 {
		t.Fatalf("banner %q, offset %d, %d lines", doc.banner, h.app.src.offset, len(doc.lines))
	}
	for _, l := range doc.lines {
		if l.marked {
			t.Fatalf("line %d is marked", l.num)
		}
	}
	if first := strings.SplitN(h.screen(), "\n", 2)[0]; strings.TrimSpace(first) != "pricing.md" {
		t.Fatalf("title %q", first)
	}
	// A section the index names for a file that is not a file node, or a
	// section with no file, opens nothing.
	h.keys("esc")
	for _, n := range []*contents.Node{
		{Type: contents.Folder, Name: "projects", Path: "projects"},
		{Type: contents.Section, Name: "Orphan", File: "pricing.md", FirstLine: 1, LastLine: 2},
	} {
		if cmd := h.app.openContentsSource(n); cmd != nil || h.app.screen != scrContents {
			t.Fatalf("%s opened something", n.Type)
		}
	}
}

// Whatever is pressed, clicked, typed, and resized on the contents screen,
// the model stays whole: the selection and the window are inside the rows,
// every visible row is in the tree, nothing panics, and the screen is the
// size of the terminal. The sequence is random and repeatable.
func TestContentsRandomInput(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	for i := 0; i < 30; i++ {
		w.write(fmt.Sprintf("deep/a%d/b/c/note-%02d.md", i%4, i), fmt.Sprintf("# Note %d\n\nText of note %d, long enough to index.\n\n## Part\n\nMore text of note %d, long enough to index too.\n", i, i, i))
	}
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()
	now := h.clock()
	keysOf := []string{"up", "down", "left", "right", "enter", "/", "esc", "a", "j", "k", "h", "l", "pgup", "pgdown", "home", "end",
		"backspace", "ctrl+u", "ctrl+o", "p", "r", "space", "tab", "q", "g", "G", "c", "y"}
	seed := uint64(20261215)
	next := func(n int) int {
		seed = seed*6364136223846793005 + 1442695040888963407
		return int((seed >> 33) % uint64(n))
	}
	cols, lines := 80, 24
	for step := 0; step < 6000; step++ {
		switch h.app.screen {
		case scrChat:
			h.app.input.SetValue("")
			h.openContents()
			continue
		case scrSource:
			h.untilSource()
			if next(3) == 0 {
				h.keys(keysOf[next(len(keysOf))])
			} else {
				h.keys("esc")
			}
			continue
		case scrContents:
		default:
			t.Fatalf("step %d: screen %v", step, h.app.screen)
		}
		if h.app.cm.loading {
			h.until("the tree", func() bool { return !h.app.cm.loading })
		}
		switch next(10) {
		case 0, 1, 2, 3, 4:
			h.keys(keysOf[next(len(keysOf))])
		case 5:
			h.click(next(cols+2)-1, next(lines+2)-1)
		case 6:
			*now = now.Add(time.Duration(next(900)) * time.Millisecond)
			y := next(lines)
			h.click(3, y)
			h.click(3, y)
		case 7:
			if next(2) == 0 {
				h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
			} else {
				h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
			}
			h.send(tea.MouseMotionMsg{X: cols - 1, Y: next(lines), Button: tea.MouseLeft})
		case 8:
			cols, lines = 40+next(100), 10+next(40)
			h.send(tea.WindowSizeMsg{Width: cols, Height: lines})
		case 9:
			h.send(tea.MouseClickMsg{X: cols - 1, Y: contentsHead + next(lines), Button: tea.MouseLeft})
			h.send(tea.MouseMotionMsg{X: cols - 1, Y: next(lines + 10), Button: tea.MouseLeft})
			h.send(tea.MouseReleaseMsg{X: cols - 1, Y: 0, Button: tea.MouseLeft})
		}
		if h.quit {
			t.Fatalf("step %d: the program quit", step)
		}
		if h.app.screen != scrContents {
			continue
		}
		m := &h.app.cm
		screen := h.raw()
		body := h.app.contentsBody()
		if len(m.rows) > 0 && (m.sel < 0 || m.sel >= len(m.rows)) {
			t.Fatalf("step %d: selection %d of %d rows", step, m.sel, len(m.rows))
		}
		if m.offset < 0 || (m.offset > 0 && m.offset > len(m.rows)-body) {
			t.Fatalf("step %d: offset %d with %d rows in %d", step, m.offset, len(m.rows), body)
		}
		for _, r := range m.rows {
			if r.node == nil || (r.node.Type != contents.Section && r.depth > 0 && m.parents[r.node] == nil) {
				t.Fatalf("step %d: a row with no place in the tree: %+v", step, r)
			}
			if p := m.parents[r.node]; p != nil && !m.open[p] {
				t.Fatalf("step %d: %q is visible under the folded %q", step, r.node.Name, p.Name)
			}
		}
		if (m.query == "") != (m.shown == nil) || (m.query == "" && m.saved != nil) {
			t.Fatalf("step %d: query %q, shown %v, saved %v", step, m.query, m.shown != nil, m.saved != nil)
		}
		if n := strings.Count(screen, "\n") + 1; n != lines {
			t.Fatalf("step %d: %d rows on a terminal of %d", step, n, lines)
		}
		for i, l := range strings.Split(screen, "\n") {
			if width(l) > cols {
				t.Fatalf("step %d: line %d is %d columns of %d", step, i+1, width(l), cols)
			}
		}
	}
}

// A double click belongs to the row the first click was on. In a scrolled
// tree the first click folds the row, the rows below move up, and another
// row is under the pointer for the second click: the file still opens, and
// a folder is still folded once.
func TestContentsDoubleClickAfterTheRowsMove(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	for i := 0; i < 30; i++ {
		w.write(fmt.Sprintf("zz%02d/note-%02d.md", i, i), fmt.Sprintf("# Note %d\n\nText of note %d, long enough to index.\n\n## Part\n\nMore text of note %d, long enough to index too.\n", i, i, i))
	}
	w.configure(nil)
	h := w.start(80, 17)
	h.untilChat()
	h.openContents()
	now := h.clock()
	m := &h.app.cm
	body := h.app.contentsBody()
	// Unfold the last two folders and their files, and go to the end.
	for _, name := range []string{"zz28", "note-28.md", "zz29", "note-29.md"} {
		h.selectRow(name)
		h.keys("right")
	}
	h.keys("end")
	h.screen()
	if m.offset == 0 || m.offset != len(m.rows)-body {
		t.Fatalf("the tree is not scrolled to its end: offset %d", m.offset)
	}

	// A file: the first click folds it and the rows move; the second opens
	// it, and unfolds or selects nothing else.
	rows := len(m.rows)
	y := h.rowY("note-28.md")
	h.click(10, y)
	h.screen() // the view settles the window, as it does between two clicks
	if len(m.rows) != rows-2 || h.selectedName() != "note-28.md" {
		t.Fatalf("the first click: %d rows, selected %q", len(m.rows), h.selectedName())
	}
	if under := m.rows[m.offset+y-contentsHead].node.Name; under == "note-28.md" {
		t.Fatal("the rows did not move under the pointer; the test needs them to")
	}
	*now = now.Add(150 * time.Millisecond)
	h.click(10, y)
	h.untilSource()
	if !strings.Contains(h.screen(), "zz28/note-28.md · Note 28") {
		t.Fatalf("the double click opened:\n%s", h.screen())
	}
	h.keys("esc")
	if len(m.rows) != rows-2 || h.selectedName() != "note-28.md" {
		t.Fatalf("back: %d rows, selected %q", len(m.rows), h.selectedName())
	}

	// A folder: folded once, and the row that slid under the pointer is
	// left alone.
	*now = now.Add(5 * time.Second)
	h.keys("end")
	h.screen()
	rows = len(m.rows)
	y = h.rowY("zz29")
	h.click(10, y)
	h.screen()
	folded := len(m.rows)
	if folded >= rows || h.selectedName() != "zz29" {
		t.Fatalf("the first click on the folder: %d rows, selected %q", folded, h.selectedName())
	}
	*now = now.Add(150 * time.Millisecond)
	h.click(10, y)
	if len(m.rows) != folded || h.selectedName() != "zz29" || h.app.screen != scrContents {
		t.Fatalf("the second click on the folder: %d rows, selected %q, screen %v", len(m.rows), h.selectedName(), h.app.screen)
	}

	// A key or a turn of the wheel between two clicks ends the pair.
	*now = now.Add(5 * time.Second)
	h.selectRow("zz00")
	h.screen()
	y = h.rowY("zz01")
	h.click(10, y)
	h.keys("down")
	h.click(10, y)
	if h.app.screen != scrContents {
		t.Fatal("two clicks with a key between them opened something")
	}
	*now = now.Add(5 * time.Second)
	h.click(10, y)
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	before := len(m.rows)
	h.click(10, y)
	if len(m.rows) == before {
		t.Fatal("a click after the wheel was taken as the second of a double click")
	}
}

// A kept search line that matches nothing says how to clear it from where
// the keyboard is.
func TestContentsNothingMatchesNamesTheKey(t *testing.T) {
	_, h := contentsChat(t, 80, 24)
	h.keys("/")
	h.typeText("zzz")
	if !strings.Contains(h.screen(), "”. esc clears the search line.") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("enter")
	if !strings.Contains(h.screen(), "”. / and then esc clears the search line.") {
		t.Fatalf("%s", h.screen())
	}
	h.keys("/", "esc")
	if h.app.screen != scrContents || len(h.app.cm.rows) != 5 {
		t.Fatalf("/ and esc: screen %v, %d rows", h.app.screen, len(h.app.cm.rows))
	}
}
