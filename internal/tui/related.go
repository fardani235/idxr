package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/index"
	locate "idxr/internal/locator"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// The related screen: the notes of other files nearest to one cited
// passage. It is read from the open index when the screen opens, by the
// stored vector of the passage or, without one, by its words. Nothing here
// asks a model, embeds anything, writes a file, the index, or a
// conversation, or sends anything anywhere.

// relatedKey opens the related screen from a selected citation of the
// transcript and from the source view of a citation.
const relatedKey = "R"

// relatedNoticeRows is the most rows the notice takes above the list.
const relatedNoticeRows = 3

// relatedModel is the related screen.
type relatedModel struct {
	// gen numbers the lookup the screen waits for; a result of another
	// lookup is dropped.
	gen     int
	loading bool
	errText string

	// from is the screen the key was pressed on: the chat, with a citation
	// of the transcript selected, or the source view of a citation.
	from screen
	// origin is that source view, kept while a related passage is shown in
	// its place, and put back when the screen is left.
	origin *sourceView
	// cited is the citation the screen is about, and number its number.
	cited  search.Hit
	number int
	// workspace is the name the title shows: the workspace's, or the folder
	// of a run that opened a folder for itself.
	workspace string

	// res is what the lookup found, once it has ended without an error.
	res    search.Related
	loaded bool
	sel    int
	offset int
}

type relatedLoadedMsg struct {
	gen int
	res search.Related
	err error
}

// relatedLocator is the locator of a citation: every field its hit holds.
// A citation of this run holds them all, so it names one passage. A
// citation of a stored conversation keeps its place and no character range,
// and one stored before kinds were told apart no kind: the fields it has
// are compared, and a place that several passages share is ambiguous.
func relatedLocator(hit search.Hit, stored bool) index.PassageLocator {
	h := hit.Hit
	l := index.PassageLocator{Path: h.Path, Heading: &h.HeadingPath, FirstLine: &h.FirstLine, LastLine: &h.LastLine, Page: &h.Page}
	if h.Kind != "" {
		l.Kind = &h.Kind
	}
	if !stored {
		l.CharStart, l.CharEnd = &h.CharStart, &h.CharEnd
	}
	return l
}

// openRelated opens the related screen for one citation and looks its
// related notes up in the open index, in a command: the lookup can read
// every stored vector. stored says the hit is the place of a source of a
// stored conversation; from is the screen esc returns to.
func (a *App) openRelated(hit search.Hit, number int, stored bool, from screen) tea.Cmd {
	if a.store == nil || hit.Path == "" {
		return nil
	}
	a.stopRelatedLoad()
	name := a.workspaceName()
	if name == "" {
		name = displayPath(a.rootPath)
	}
	a.rel = relatedModel{gen: a.rel.gen + 1, loading: true, from: from, cited: hit, number: number, workspace: name}
	a.screen = scrRelated
	a.input.Blur()
	ctx, cancel := context.WithCancel(context.Background())
	a.relCancel = cancel
	store, gen := a.store, a.rel.gen
	loc, floor := relatedLocator(hit, stored), a.running().Search.MinCosine
	return func() tea.Msg {
		source, err := store.Passage(ctx, loc)
		if err != nil {
			return relatedLoadedMsg{gen: gen, err: err}
		}
		res, err := search.FindRelated(ctx, store, source, floor)
		return relatedLoadedMsg{gen: gen, res: res, err: err}
	}
}

func (a *App) stopRelatedLoad() {
	if a.relCancel != nil {
		a.relCancel()
		a.relCancel = nil
	}
}

// The sentences of a lookup that found no one passage to start from.
const (
	relatedGoneText = "The index holds no passage at the cited place: the file changed, or was removed, since it was cited. " +
		"Ask the question again to cite it as it is now."
	relatedAmbiguousText = "More than one passage of the index is at the cited place, so there is no one passage to start from. " +
		"A stored conversation keeps the page, the chapter, or the heading of a source and not its character range. " +
		"Ask the question again to cite the passage itself."
)

func (a *App) relatedLoaded(msg relatedLoadedMsg) {
	m := &a.rel
	if msg.gen != m.gen || !m.loading {
		return
	}
	m.loading = false
	a.stopRelatedLoad()
	switch {
	case msg.err == nil:
		m.res, m.loaded = msg.res, true
		m.sel, m.offset = 0, 0
	case errors.Is(msg.err, index.ErrNoPassage):
		m.errText = relatedGoneText
	case errors.Is(msg.err, index.ErrAmbiguousPassage):
		m.errText = relatedAmbiguousText
	default:
		// The cause can quote stored metadata or a passage, so it is not
		// shown: a person checks the index with idxr doctor.
		m.errText = "The index could not be read. Run idxr doctor to check it."
	}
}

// closeRelated returns to the screen the related screen was opened from: the
// transcript, on the citation it was opened for, or the source view of that
// citation as it was left. A lookup that is still running is cancelled, and
// its result is dropped.
func (a *App) closeRelated() tea.Cmd {
	a.stopRelatedLoad()
	a.rel.gen++
	a.rel.loading = false
	if a.rel.from != scrSource {
		a.screen = scrChat
		a.focus = focusTranscript
		return nil
	}
	a.screen = scrSource
	origin := a.rel.origin
	a.rel.origin = nil
	if origin == nil {
		// No related passage took the view's place: it is as it was left.
		return nil
	}
	a.stopSourceLoad()
	a.src = *origin
	if !a.src.loading {
		return nil
	}
	// The file was still being read when a related passage took the view's
	// place, and that read was stopped. It is read again, under a new id so
	// that what the stopped read may still report is dropped.
	a.srcSeq++
	a.src.id = a.srcSeq
	ctx, cancel := context.WithCancel(context.Background())
	a.srcCancel = cancel
	return loadSource(ctx, a.root, a.env.PDF, storeOCR(a.store), a.src)
}

// openRelatedSource opens the source view on the selected related passage.
// It is a passage of the index, with its text, so the file is shown as a
// citation's is: with the passage marked, or as it was indexed when the file
// has changed since. It is not a citation: it has no number, and nothing of
// it is copied or looked up again.
func (a *App) openRelatedSource() tea.Cmd {
	m := &a.rel
	if !m.loaded || m.sel < 0 || m.sel >= len(m.res.Hits) || a.root == nil {
		return nil
	}
	if m.from == scrSource && m.origin == nil {
		kept := a.src
		m.origin = &kept
	}
	a.srcSeq++
	a.src = sourceView{id: a.srcSeq, hit: search.Hit{Hit: m.res.Hits[m.sel]}, loading: true, related: true, from: scrRelated}
	a.screen = scrSource
	a.stopSourceLoad()
	ctx, cancel := context.WithCancel(context.Background())
	a.srcCancel = cancel
	return loadSource(ctx, a.root, a.env.PDF, storeOCR(a.store), a.src)
}

// --- the list ---

// relatedHead is the rows above the list: the title, the cited source, the
// mode and the notice once the lookup has ended, and the rule.
func (a *App) relatedHead() []string {
	m := &a.rel
	th := a.th
	w := a.w
	out := []string{th.title.Render(fit(elideMiddle(" idxr · related · "+safetext.Line(m.workspace), w), w))}

	cited := fmt.Sprintf("related to [%d] ", m.number)
	place := " · " + safetext.Line(shortLocator(m.cited, max(w/3, minHeadingWidth)))
	if heading := strings.TrimSpace(safetext.Line(locate.Beside(m.cited.Kind, m.cited.HeadingPath))); heading != "" {
		place += " · " + elideMiddle(heading, max(w/4, minHeadingWidth))
	}
	room := w - width(panelIndent+cited+place)
	if room < minHeadingWidth {
		// The path is what is kept on a narrow row.
		place, room = "", w-width(panelIndent+cited)
	}
	out = append(out, th.dim.Render(fit(panelIndent+cited+elideMiddle(safetext.Line(m.cited.Path), max(room, 1))+place, w)))
	if m.loaded {
		out = append(out, th.dim.Render(fit(panelIndent+"mode: "+string(m.res.Mode), w)))
		if m.res.Notice != "" {
			lines := wrap(safetext.Line(m.res.Notice), max(w-4, 1))
			if len(lines) > relatedNoticeRows {
				lines = lines[:relatedNoticeRows]
				lines[relatedNoticeRows-1] = elideEnd(lines[relatedNoticeRows-1]+" …", max(w-4, 1))
			}
			for i, l := range lines {
				sign := "! "
				if i > 0 {
					sign = "  "
				}
				out = append(out, fit(" "+th.warn.Render(sign+l), w))
			}
		}
	}
	return append(out, th.dim.Render(strings.Repeat("─", w)))
}

// relatedBody is the number of rows the list has on screen: what the head,
// the rule under the list, and the footer leave.
func (a *App) relatedBody() int { return max(a.h-len(a.relatedHead())-2, 1) }

// reveal moves the window of body rows so that the selected row is in it.
func (m *relatedModel) reveal(body int) {
	if m.sel < m.offset {
		m.offset = m.sel
	}
	if m.sel >= m.offset+body {
		m.offset = m.sel - body + 1
	}
	m.clamp(body)
}

// clamp keeps the window inside the rows.
func (m *relatedModel) clamp(body int) {
	m.offset = max(min(m.offset, len(m.res.Hits)-body), 0)
}

// move moves the selection by n rows and keeps it on screen.
func (m *relatedModel) move(n, body int) {
	m.sel = max(min(m.sel+n, len(m.res.Hits)-1), 0)
	m.reveal(body)
}

// scroll moves the window by n rows. The selection stays where it is, as
// the transcript's does under the wheel.
func (m *relatedModel) scroll(n, body int) {
	m.offset += n
	m.clamp(body)
}

// barState is the list's thumb. A zero thumb means the rows fit.
func (m *relatedModel) barState(body int) scrollBar {
	total := len(m.res.Hits)
	if !m.loaded || total <= body {
		return scrollBar{}
	}
	thumb := min(max(1, body*body/total), body)
	pos := m.offset * (body - thumb) / max(1, total-body)
	return scrollBar{max(min(pos, body-thumb), 0), thumb}
}

// --- keys ---

func (a *App) updateRelated(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	m := &a.rel
	body := a.relatedBody()
	switch key.String() {
	case "ctrl+c":
		a.stop() // an answer being written is kept as partial
		return tea.Quit
	case "esc":
		return a.closeRelated()
	case "up", "k":
		m.move(-1, body)
	case "down", "j":
		m.move(1, body)
	case "pgup":
		m.move(-max(body-1, 1), body)
	case "pgdown":
		m.move(max(body-1, 1), body)
	case "home":
		m.move(-len(m.res.Hits), body)
	case "end":
		m.move(len(m.res.Hits), body)
	case "enter":
		return a.openRelatedSource()
	}
	return nil
}

// --- mouse ---

// relatedClick handles a left click on the related screen: on the scrollbar
// it pages or starts a drag, and on a row it selects it.
func (a *App) relatedClick(msg tea.MouseClickMsg) {
	m := &a.rel
	body := a.relatedBody()
	y := msg.Y - len(a.relatedHead())
	if !m.loaded || y < 0 || y >= body || msg.X < 0 || msg.X >= a.w {
		return
	}
	if msg.X == a.w-1 {
		bar := m.barState(body)
		switch {
		case bar.thumb == 0:
		case y >= bar.pos && y < bar.pos+bar.thumb:
			a.scrollDrag, a.scrollDragY, a.scrollDragScreen = true, msg.Y, scrRelated
		case y < bar.pos:
			m.scroll(-max(body-1, 1), body)
		default:
			m.scroll(max(body-1, 1), body)
		}
		return
	}
	if at := m.offset + y; at < len(m.res.Hits) {
		m.sel = at
	}
}

// relatedDrag moves the list with a dragged thumb: the window moves as far
// through the rows as the pointer moved along the track.
func (a *App) relatedDrag(delta int) {
	m := &a.rel
	body := a.relatedBody()
	bar := m.barState(body)
	if bar.thumb == 0 {
		return
	}
	track := max(body-bar.thumb, 1)
	rows := max(len(m.res.Hits)-body, 0)
	step := delta * rows / track
	if step == 0 {
		step = delta // at least a row per row of the pointer
	}
	m.scroll(step, body)
}

// --- view ---

func (a *App) relatedView() string {
	m := &a.rel
	th := a.th
	w := a.w
	out := a.relatedHead()
	body := max(a.h-len(out)-2, 1)
	bodyW := max(1, w-1)
	m.clamp(body)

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
	case len(m.res.Hits) == 0:
		say(th.dim.Render, "No related notes were found.")
	}
	if len(lines) > body {
		lines = lines[:body]
	}
	bar := scrollBar{}
	if len(lines) == 0 {
		bar = m.barState(body)
		for i := m.offset; i < len(m.res.Hits) && len(lines) < body; i++ {
			lines = append(lines, a.relatedRowView(i, m.res.Hits[i], i == m.sel, bodyW))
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

	footer := " ↑/↓ move · pgup/pgdn page · enter open · esc back"
	switch {
	case m.loading:
		footer = " esc cancel"
	case m.errText != "" || len(m.res.Hits) == 0:
		footer = " esc back"
	}
	if a.flash != "" {
		out = append(out, th.accent.Render(flashLine(a.flash, w)))
	} else {
		out = append(out, th.dim.Render(fit(footer, w)))
	}
	return strings.Join(out, "\n")
}

// relatedRowView draws one related note at w columns: the selection mark,
// its rank, its path, and its section and locator. The path and the heading
// come from the index and are shown as one clean line each. The place keeps
// its room; the path is what is shortened, and on a row too narrow for both
// the section is left out before the locator is.
func (a *App) relatedRowView(i int, h index.Hit, selected bool, w int) string {
	th := a.th
	lead := "  "
	if selected {
		lead = "> "
	}
	left := lead + fmt.Sprintf("%d  ", i+1)
	loc := safetext.Line(shortLocator(search.Hit{Hit: h}, max(w/3, minHeadingWidth)))
	place := loc
	if heading := strings.TrimSpace(safetext.Line(locate.Beside(h.Kind, h.HeadingPath))); heading != "" {
		place = elideMiddle(heading, max(w/3, minHeadingWidth)) + " · " + loc
	}
	const minPath = 8
	room := w - width(left) - width(place) - 2
	if room < minPath {
		place, room = loc, w-width(left)-width(loc)-2
	}
	if room < minPath {
		place, room = "", w-width(left)
	}
	left += elideMiddle(safetext.Line(h.Path), max(room, 1))
	if selected {
		left = th.cursor.Render(left)
	}
	if place == "" {
		return left
	}
	return left + "  " + th.dim.Render(place)
}
