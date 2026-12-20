package tui

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/contents"
	"idxr/internal/extract"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// The contents screen: the open index as a tree of folders, files, and
// Markdown sections. It is read from the index once, when the screen opens,
// and folded and searched in memory. Nothing here writes a file, the index,
// or a conversation, and nothing is sent anywhere.

const (
	// contentsKey opens the contents screen from the chat, and closes it.
	contentsKey = "ctrl+o"
	// doubleClick is the longest time between the two clicks of a double
	// click. The terminal reports single clicks only.
	doubleClick = 500 * time.Millisecond
	// contentsQueryLimit is the longest search line, in characters.
	contentsQueryLimit = 200
	// contentsHead is the rows above the tree: the title, the search line,
	// and the rule. One rule and the footer are below it.
	contentsHead = 3
)

// contentsRow is one visible row of the tree.
type contentsRow struct {
	node  *contents.Node
	depth int
}

// contentsFold is the folding and the place of the tree, kept while a search
// narrows it and restored when the search line is cleared.
type contentsFold struct {
	open   map[*contents.Node]bool
	sel    *contents.Node
	offset int
}

// contentsModel is the contents screen.
type contentsModel struct {
	// gen numbers the read of the index the screen waits for; a result of
	// another read is dropped.
	gen     int
	loading bool
	errText string

	tree *contents.Tree
	// workspace is the name the title shows: the workspace's, or the folder
	// of a run that opened a folder for itself.
	workspace string
	// parents is the folder of each file and the file of each section.
	parents map[*contents.Node]*contents.Node
	// open is the unfolded folders and files. Everything starts folded.
	open map[*contents.Node]bool
	// rows are the visible rows: the tree as folded and narrowed. The node
	// model is held whole; only what is unfolded is a row.
	rows   []contentsRow
	sel    int
	offset int

	// query is the search line, and typing says it has the keyboard. shown
	// is nil without a query, and otherwise the nodes the query leaves in
	// the tree. saved is the state from before the search.
	query  string
	typing bool
	shown  map[*contents.Node]bool
	saved  *contentsFold

	// The last click on a row, to tell a double click: its node, the screen
	// row it was on, and when.
	lastClick   *contents.Node
	lastClickY  int
	lastClickAt time.Time
}

type contentsLoadedMsg struct {
	gen  int
	tree *contents.Tree
	err  error
}

// openContents opens the contents screen and reads the outline of the open
// index, in a command: a large index takes a moment. The tree is built anew
// every time the screen is opened from the chat, so it shows the index as
// the last indexing run left it.
func (a *App) openContents() tea.Cmd {
	if a.store == nil {
		return nil
	}
	a.stopContentsLoad()
	name := a.workspaceName()
	if name == "" {
		name = displayPath(a.rootPath)
	}
	a.cm = contentsModel{gen: a.cm.gen + 1, loading: true, workspace: name}
	a.screen = scrContents
	a.input.Blur()
	ctx, cancel := context.WithCancel(context.Background())
	a.cmCancel = cancel
	store, gen := a.store, a.cm.gen
	return func() tea.Msg {
		files, err := store.Outline(ctx)
		if err != nil {
			return contentsLoadedMsg{gen: gen, err: err}
		}
		return contentsLoadedMsg{gen: gen, tree: contents.Build(files)}
	}
}

func (a *App) stopContentsLoad() {
	if a.cmCancel != nil {
		a.cmCancel()
		a.cmCancel = nil
	}
}

// closeContents returns to the chat. The question field keeps its text, and
// an answer that is being written goes on.
func (a *App) closeContents() tea.Cmd {
	a.stopContentsLoad()
	a.cm.gen++
	return a.openChat()
}

func (a *App) contentsLoaded(msg contentsLoadedMsg) {
	m := &a.cm
	if msg.gen != m.gen || !m.loading {
		return
	}
	m.loading = false
	if msg.err != nil {
		m.errText = "The index could not be read: " + safetext.Truncate(safetext.Line(msg.err.Error()), 300)
		return
	}
	m.tree = msg.tree
	m.open = map[*contents.Node]bool{}
	m.parents = map[*contents.Node]*contents.Node{}
	var link func(parent *contents.Node, nodes []*contents.Node)
	link = func(parent *contents.Node, nodes []*contents.Node) {
		for _, n := range nodes {
			if parent != nil {
				m.parents[n] = parent
			}
			link(n, n.Children)
		}
	}
	link(nil, m.tree.Nodes)
	m.rebuild(nil)
}

// contentsBody is the number of rows the tree has on screen.
func (a *App) contentsBody() int { return max(a.h-contentsHead-2, 1) }

// selected is the node of the selected row, or nil when there is none.
func (m *contentsModel) selected() *contents.Node {
	if m.sel < 0 || m.sel >= len(m.rows) {
		return nil
	}
	return m.rows[m.sel].node
}

// rebuild lays the visible rows out again from the folding and the search.
// The selection stays on keep when that node is still visible, and otherwise
// on the row at the same place.
func (m *contentsModel) rebuild(keep *contents.Node) {
	m.rows = m.rows[:0]
	if m.tree == nil {
		m.sel, m.offset = 0, 0
		return
	}
	var walk func(nodes []*contents.Node, depth int)
	walk = func(nodes []*contents.Node, depth int) {
		for _, n := range nodes {
			if m.shown != nil && !m.shown[n] {
				continue
			}
			m.rows = append(m.rows, contentsRow{node: n, depth: depth})
			if m.open[n] {
				walk(n.Children, depth+1)
			}
		}
	}
	walk(m.tree.Nodes, 0)
	m.sel = max(min(m.sel, len(m.rows)-1), 0)
	if keep != nil {
		for i, r := range m.rows {
			if r.node == keep {
				m.sel = i
				break
			}
		}
	}
}

// foldable reports whether a row has children to show: in a search, the
// ones the search leaves.
func (m *contentsModel) foldable(n *contents.Node) bool {
	if n.Type == contents.Section {
		return false
	}
	if m.shown == nil {
		return len(n.Children) > 0
	}
	for _, c := range n.Children {
		if m.shown[c] {
			return true
		}
	}
	return false
}

// setOpen folds or unfolds a row and keeps the selection on it.
func (m *contentsModel) setOpen(n *contents.Node, open bool) {
	if !m.foldable(n) || m.open[n] == open {
		return
	}
	if open {
		m.open[n] = true
	} else {
		delete(m.open, n)
	}
	m.rebuild(n)
}

// reveal moves the window of body rows so that the selected row is in it.
func (m *contentsModel) reveal(body int) {
	if m.sel < m.offset {
		m.offset = m.sel
	}
	if m.sel >= m.offset+body {
		m.offset = m.sel - body + 1
	}
	m.clamp(body)
}

// clamp keeps the window inside the rows.
func (m *contentsModel) clamp(body int) {
	m.offset = max(min(m.offset, len(m.rows)-body), 0)
}

// move moves the selection by n rows and keeps it on screen.
func (m *contentsModel) move(n, body int) {
	m.sel = max(min(m.sel+n, len(m.rows)-1), 0)
	m.reveal(body)
}

// scroll moves the window by n rows. The selection stays where it is, as
// the transcript's does under the wheel.
func (m *contentsModel) scroll(n, body int) {
	m.lastClick = nil // the rows moved under the pointer
	m.offset += n
	m.clamp(body)
}

// barState is the tree's thumb. A zero thumb means the rows fit.
func (m *contentsModel) barState(body int) scrollBar {
	total := len(m.rows)
	if total <= body {
		return scrollBar{}
	}
	thumb := min(max(1, body*body/total), body)
	pos := m.offset * (body - thumb) / max(1, total-body)
	return scrollBar{max(min(pos, body-thumb), 0), thumb}
}

// foldASCII lowers the letters A to Z and leaves every other byte as it is.
func foldASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// containsFold reports whether s holds q, without case for the letters A to
// Z. q is already lowered.
func containsFold(s, q string) bool {
	if len(q) > len(s) {
		return false
	}
	if strings.Contains(s, q) {
		return true
	}
	first := q[0]
	for i := 0; i+len(q) <= len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		j := 1
		for ; j < len(q); j++ {
			c := s[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != q[j] {
				break
			}
		}
		if j == len(q) {
			return true
		}
	}
	return false
}

// setQuery narrows the tree to the files whose path holds the text and the
// sections whose heading path holds it, with the folders and the file that
// hold them, unfolded so every match is on screen. A file that matches by
// its path keeps all its sections, folded. An empty text ends the search:
// the folding, the selection, and the window from before it come back.
func (m *contentsModel) setQuery(q string, body int) {
	m.query = q
	if m.tree == nil {
		return
	}
	if q == "" {
		m.shown = nil
		if s := m.saved; s != nil {
			m.saved = nil
			m.open = s.open
			m.rebuild(s.sel)
			m.offset = s.offset
			m.clamp(body)
		}
		return
	}
	keep := m.selected()
	if m.saved == nil {
		m.saved = &contentsFold{open: m.open, sel: keep, offset: m.offset}
	}
	needle := foldASCII(q)
	shown, open := map[*contents.Node]bool{}, map[*contents.Node]bool{}
	var visit func(n *contents.Node) bool
	visit = func(n *contents.Node) bool {
		if n.Type == contents.File {
			byPath, byHeading := containsFold(n.Path, needle), false
			for _, s := range n.Children {
				if containsFold(s.Heading, needle) {
					shown[s], byHeading = true, true
				}
			}
			if byPath {
				for _, s := range n.Children {
					shown[s] = true
				}
			}
			if byHeading {
				open[n] = true
			}
			if byPath || byHeading {
				shown[n] = true
			}
			return byPath || byHeading
		}
		found := false
		for _, c := range n.Children {
			if visit(c) {
				found = true
			}
		}
		if found {
			shown[n], open[n] = true, true
		}
		return found
	}
	for _, n := range m.tree.Nodes {
		visit(n)
	}
	m.shown, m.open = shown, open
	m.sel, m.offset = 0, 0
	m.rebuild(keep)
	m.reveal(body)
}

// --- keys ---

func (a *App) updateContents(msg tea.Msg) tea.Cmd {
	m := &a.cm
	body := a.contentsBody()
	if paste, ok := msg.(tea.PasteMsg); ok {
		if m.typing {
			m.setQuery(queryText(m.query+paste.Content), body)
		}
		return nil
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	m.lastClick = nil // a key between two clicks ends the pair
	switch key.String() {
	case "ctrl+c":
		a.stop() // an answer being written is kept as partial
		return tea.Quit
	case contentsKey:
		return a.closeContents()
	}
	if m.typing {
		// The line has the keyboard: a letter is text, not a command.
		switch key.String() {
		case "esc":
			m.typing = false
			m.setQuery("", body)
		case "enter":
			m.typing = false
		case "ctrl+u":
			m.setQuery("", body)
		case "backspace", "ctrl+h":
			if _, size := utf8.DecodeLastRuneInString(m.query); size > 0 {
				m.setQuery(m.query[:len(m.query)-size], body)
			}
		case "up":
			m.move(-1, body)
		case "down":
			m.move(1, body)
		default:
			if key.Text != "" {
				m.setQuery(queryText(m.query+key.Text), body)
			}
		}
		return nil
	}

	n := m.selected()
	switch key.String() {
	case "esc":
		return a.closeContents()
	case "/":
		if m.tree != nil {
			m.typing = true
		}
	case "up", "k":
		m.move(-1, body)
	case "down", "j":
		m.move(1, body)
	case "pgup":
		m.move(-max(body-1, 1), body)
	case "pgdown":
		m.move(max(body-1, 1), body)
	case "home":
		m.move(-len(m.rows), body)
	case "end":
		m.move(len(m.rows), body)
	case "right", "l":
		if n != nil {
			m.setOpen(n, true)
			m.reveal(body)
		}
	case "left", "h":
		if n == nil {
			break
		}
		if m.open[n] {
			m.setOpen(n, false)
		} else if p := m.parents[n]; p != nil {
			// Already folded, or a section: to the row that holds it.
			m.rebuild(p)
		}
		m.reveal(body)
	case "enter":
		if n == nil {
			break
		}
		if n.Type == contents.Folder {
			m.setOpen(n, !m.open[n])
			m.reveal(body)
			break
		}
		return a.openContentsSource(n)
	case "a":
		if n != nil {
			return a.askAbout(n)
		}
	}
	return nil
}

// queryText is text for the search line: one clean line of at most
// contentsQueryLimit characters.
func queryText(s string) string {
	s = safetext.Line(s)
	if utf8.RuneCountInString(s) > contentsQueryLimit {
		s = string([]rune(s)[:contentsQueryLimit])
	}
	return s
}

// --- mouse ---

// contentsClick handles a left click on the contents screen: on the
// scrollbar it pages or starts a drag, on a row it selects, folds, or opens,
// and anywhere else it does nothing.
func (a *App) contentsClick(msg tea.MouseClickMsg) tea.Cmd {
	m := &a.cm
	body := a.contentsBody()
	y := msg.Y - contentsHead
	if m.tree == nil || y < 0 || y >= body || msg.X < 0 || msg.X >= a.w {
		return nil
	}
	if msg.X == a.w-1 {
		bar := m.barState(body)
		switch {
		case bar.thumb == 0:
		case y >= bar.pos && y < bar.pos+bar.thumb:
			a.scrollDrag, a.scrollDragY, a.scrollDragScreen = true, msg.Y, scrContents
		case y < bar.pos:
			m.scroll(-max(body-1, 1), body)
		default:
			m.scroll(max(body-1, 1), body)
		}
		return nil
	}
	now := a.now()
	// The second click of a double click is on the same screen row as the
	// first, within the interval. It belongs to the row the first click was
	// on, whatever is under the pointer now: the first click folds a folder
	// or a file, and in a scrolled tree that can slide another row there.
	var n *contents.Node
	double := false
	if m.lastClick != nil && msg.Y == m.lastClickY && !now.Before(m.lastClickAt) && now.Sub(m.lastClickAt) <= doubleClick {
		for i, r := range m.rows {
			if r.node == m.lastClick {
				n, double = r.node, true
				m.sel = i
				m.reveal(body)
				break
			}
		}
	}
	if !double {
		at := m.offset + y
		if at >= len(m.rows) {
			m.lastClick = nil
			return nil
		}
		n = m.rows[at].node
		m.sel = at
	}
	// A third click is the first of the next pair.
	m.lastClick, m.lastClickY, m.lastClickAt = n, msg.Y, now
	if double {
		m.lastClick = nil
	}
	switch {
	case double && n.Type == contents.Folder:
		// The first click folded or unfolded it; the second does nothing.
	case double:
		return a.openContentsSource(n)
	case n.Type != contents.Section:
		m.setOpen(n, !m.open[n])
	}
	return nil
}

// contentsDrag moves the tree with a dragged thumb: the window moves as far
// through the rows as the pointer moved along the track.
func (a *App) contentsDrag(delta int) {
	m := &a.cm
	body := a.contentsBody()
	bar := m.barState(body)
	if bar.thumb == 0 {
		return
	}
	track := max(body-bar.thumb, 1)
	rows := max(len(m.rows)-body, 0)
	step := delta * rows / track
	if step == 0 {
		step = delta // at least a row per row of the pointer
	}
	m.scroll(step, body)
}

// --- actions ---

// askAbout puts the scoped question of a row in the question field and
// returns to the chat with the field focused and the cursor after the
// words. Nothing is sent: the person edits the words and presses enter.
//
// The question holds a path, or a section's heading, from the index. The
// field holds only what the screen draws, on one line, up to its limit; a
// name the field cannot hold exactly, or the filter syntax cannot carry, is
// refused here, because a filter with a changed value would name another
// file, or another section, or none.
func (a *App) askAbout(n *contents.Node) tea.Cmd {
	q := n.Question()
	fits := safetext.Line(q) == q && utf8.RuneCountInString(q) <= inputLimit
	if fits {
		// The question must read back as the filter of the row and the
		// words, and as nothing else. A name the filter syntax cannot carry,
		// such as a folder whose name is only spaces, is refused here and
		// not when the question is sent.
		words, f, err := search.Parse(q)
		want := n.Filter()
		fits = err == nil && (words == contents.FileWords || words == contents.FolderWords) &&
			slices.Equal(f.Folders, want.Folders) && slices.Equal(f.Files, want.Files) &&
			slices.Equal(f.Headings, want.Headings) && slices.Equal(f.Sections, want.Sections) &&
			len(f.Kinds) == 0 && f.After.IsZero() && f.Before.IsZero()
	}
	old := a.input.Value()
	if fits {
		a.setRecallValue(q)
		fits = a.input.Value() == q
	}
	if !fits {
		a.setRecallValue(old)
		a.setFlash("this name cannot be written in the question field: it is too long, or it holds a line break or a character a question does not take")
		return nil
	}
	// A question that was being typed is not lost: the up arrow recalls it.
	if strings.TrimSpace(old) != "" && old != q {
		a.recall.add(old)
	}
	a.input.MoveToEnd()
	return a.closeContents()
}

// openContentsSource opens the source view on a file or a section of the
// tree: a section at its lines, a Markdown file at its first section, a PDF
// at its first page, an EPUB at its first chapter, and a text, HTML, or
// DOCX file at its top. A file the index recorded no text for has nothing
// to show, and its status is said instead.
func (a *App) openContentsSource(n *contents.Node) tea.Cmd {
	file := n
	if n.Type == contents.Section {
		file = a.cm.parents[n]
	}
	if file == nil || file.Type != contents.File || a.root == nil {
		return nil
	}
	if !file.Readable() {
		a.setFlash(file.Name + " has no text to open: the index recorded it as " + contents.StatusText(file.Status))
		return nil
	}
	var hit search.Hit
	hit.Path, hit.Kind, hit.Pages = file.Path, file.Kind, file.Pages
	switch {
	case n.Type == contents.Section:
		hit.HeadingPath, hit.FirstLine, hit.LastLine = n.Heading, n.FirstLine, n.LastLine
	case file.Kind == string(extract.KindPDF), file.Kind == string(extract.KindEPUB):
		// The first page, or the first chapter.
		hit.Page = 1
	case len(file.Children) > 0:
		first := file.Children[0]
		hit.HeadingPath, hit.FirstLine, hit.LastLine = first.Heading, first.FirstLine, first.LastLine
	default:
		// No section: the top of the file, with nothing marked.
		hit.FirstLine, hit.LastLine = 1, 0
	}
	a.srcSeq++
	a.src = sourceView{id: a.srcSeq, hit: hit, loading: true, contents: true, from: scrContents}
	a.screen = scrSource
	a.stopSourceLoad()
	ctx, cancel := context.WithCancel(context.Background())
	a.srcCancel = cancel
	return loadSource(ctx, a.root, a.env.PDF, storeOCR(a.store), a.src)
}

// buildContentsSource shows the file of a contents entry as it is now, with
// the lines of the section marked, the first page of a PDF, the first
// chapter of an EPUB, or the top of a text, HTML, or DOCX file. It is not a
// citation: no hash is compared and no passage text is looked for, so there
// is no notice that a citation is stale. The file is opened through the
// folder root, so a path from the index cannot reach outside the folder.
func buildContentsSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, ocr ocrLookup, hit search.Hit, id int) sourceData {
	var texts placeTexts
	if hit.LastLine >= hit.FirstLine {
		// A file opened with no section names no lines to look for.
		texts.short = "The file is shorter now than when it was indexed, and this section's lines are past its end. Re-index with ctrl+r in the chat."
	}
	return buildPlaceSource(ctx, root, pdf, ocr, hit, id, texts)
}

// --- view ---

func (a *App) contentsView() string {
	m := &a.cm
	th := a.th
	w := a.w
	body := a.contentsBody()
	bodyW := max(1, w-1)
	m.clamp(body)

	title := " idxr · contents · " + safetext.Line(m.workspace)
	if m.tree != nil {
		title += " · " + plural(m.tree.Files, "file", "files") + " · " + plural(m.tree.Sections, "section", "sections")
	}
	out := []string{th.title.Render(fit(elideMiddle(title, w), w))}

	switch {
	case m.typing:
		out = append(out, fit(panelIndent+th.accent.Render("/ ")+elideMiddle(m.query, max(w-8, 1))+th.accent.Render("▏"), w))
	case m.query != "":
		out = append(out, th.dim.Render(fit(panelIndent+"/ "+elideMiddle(m.query, max(w-8, 1)), w)))
	default:
		out = append(out, th.dim.Render(fit(panelIndent+"/ search paths and headings", w)))
	}
	out = append(out, th.dim.Render(strings.Repeat("─", w)))

	var lines []string
	say := func(style func(...string) string, text string) {
		for _, l := range wrap(text, max(w-4, 1)) {
			lines = append(lines, panelIndent+style(l))
		}
	}
	switch {
	case m.loading:
		say(th.dim.Render, "Reading the index…")
	case m.errText != "":
		say(th.fail.Render, m.errText)
	case m.tree == nil || m.tree.Files == 0:
		say(th.dim.Render, "The index holds no file. Run idxr index, or press ctrl+r in the chat, once the folder holds Markdown, PDF, text, HTML, DOCX, or EPUB files.")
	case len(m.rows) == 0:
		clear := "esc clears the search line."
		if !m.typing {
			// The tree has the keyboard, and esc there closes the screen.
			clear = "/ and then esc clears the search line."
		}
		say(th.dim.Render, "Nothing matches “"+elideMiddle(m.query, 60)+"”. "+clear)
	}
	if len(lines) > body {
		lines = lines[:body]
	}
	bar := scrollBar{}
	if len(lines) == 0 {
		bar = m.barState(body)
		for i := m.offset; i < len(m.rows) && len(lines) < body; i++ {
			lines = append(lines, a.contentsRowView(m.rows[i], i == m.sel, bodyW))
		}
	}
	for len(lines) < body {
		lines = append(lines, "")
	}
	for i := range lines {
		mark := " "
		switch {
		case bar.thumb == 0:
		case i >= bar.pos && i < bar.pos+bar.thumb:
			mark = th.accent.Render("█")
		default:
			mark = th.dim.Render("│")
		}
		lines[i] = fit(lines[i], bodyW) + mark
	}
	out = append(out, lines...)
	out = append(out, th.dim.Render(strings.Repeat("─", w)))

	footer := " ↑/↓ move · ←/→ fold · enter open · a ask · / search · esc back"
	if m.typing {
		footer = " type to narrow · enter keep · esc clear · ctrl+u clear"
	}
	if a.flash != "" {
		out = append(out, th.accent.Render(flashLine(a.flash, w)))
	} else {
		out = append(out, th.dim.Render(fit(footer, w)))
	}
	return strings.Join(out, "\n")
}

// contentsRowView draws one row at w columns: the selection mark, the
// indentation, the fold mark, the name, and the count. A name comes from the
// index and is shown as one clean line.
func (a *App) contentsRowView(r contentsRow, selected bool, w int) string {
	m := &a.cm
	n := r.node
	th := a.th
	// The indentation gives way before the name does: a deep row on a
	// narrow terminal still shows what it is.
	pad := min(2*r.depth, max(w-24, 0))
	mark := "  "
	switch {
	case n.Type == contents.Section:
		mark = "· "
	case !m.foldable(n):
	case m.open[n]:
		mark = "▾ "
	default:
		mark = "▸ "
	}
	name := safetext.Line(n.Name)
	if n.Type == contents.Folder {
		name += "/"
	}
	count := n.Count()
	if n.Type == contents.Section {
		count = strings.Replace(count, "-", "–", 1)
	}
	lead := "  "
	if selected {
		lead = "> "
	}
	left := lead + strings.Repeat(" ", pad) + mark
	// The count keeps its place; the name is what is shortened.
	room := w - width(left) - width(count) - 2
	if room < 8 {
		count, room = "", w-width(left)
	}
	left += elideMiddle(name, max(room, 1))
	if selected {
		left = th.cursor.Render(left)
	}
	if count == "" {
		return left
	}
	style := th.dim
	if n.Type == contents.File && !n.Readable() {
		style = th.warn
	}
	return left + "  " + style.Render(count)
}
