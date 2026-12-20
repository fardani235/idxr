package tui

import (
	"fmt"
	"strings"
	"time"

	"idxr/internal/conversation"
	"idxr/internal/llm"
	locate "idxr/internal/locator"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

type exState int

const (
	stRetrieving exState = iota // searching the index
	stStreaming                 // the model is writing
	stDone
)

type bodyMode int

const (
	bodyProse    bodyMode = iota // an answer written by a model
	bodyPassages                 // ranked passages, no model
	bodyNothing                  // nothing reached the relevance floor
	bodyNoRoom                   // passages were found and none fits the model's window
	bodyRefused                  // the question's filters were refused; nothing was searched
)

type noteLevel int

const (
	noteInfo noteLevel = iota
	noteWarn
)

type note struct {
	level noteLevel
	text  string
}

// exchange is one item of the transcript: a question with its answer, or a
// notice from the tool itself (the indexing summary, a settings change).
type exchange struct {
	notice   bool
	question string
	state    exState
	body     bodyMode
	raw      string // text streamed so far
	text     string // finished answer with its citation markers checked
	// partial says the answer is not whole: it was stopped, cut off at the
	// size limit, or ended by a stream error. A partial answer is shown and
	// never exported.
	partial bool
	// hits are the chunks retrieved for the question, in prompt order:
	// citation n is hits[n-1].
	hits []search.Hit
	// cost is what the prompt cost; its Context is 0 when no prompt was built.
	cost  llm.Cost
	cited []int // the citation numbers listed in the rail
	notes []note
	// redacted is the number of secret values the redaction note on this
	// exchange names, and 0 when it has none.
	redacted int
	// model and origin identify what produced the answer; both are empty
	// for search results.
	model  string
	origin string
	selCit int // index into cited of the selected citation

	// why is the note that says why the exchange is not a whole answer: the
	// refused filter, the window that was too small, the model's failure,
	// the stop. It is the one note a stored conversation keeps.
	why string
	// at is when the exchange finished.
	at time.Time
	// stored says the exchange was read from a stored conversation: its
	// hits hold the place of each source and no passage text.
	stored bool
	// conv is the stored conversation the exchange belongs to and seq its
	// number there; seq is 0 until the exchange has been saved.
	conv *convTarget
	seq  int

	version int
	cache   exCache
}

type exCache struct {
	valid    bool
	width    int
	selected bool
	focused  bool
	selCit   int
	version  int
	dark     bool
	lines    []string
}

// touch marks the exchange as changed so its cached lines are rebuilt.
func (ex *exchange) touch() { ex.version++ }

// answered reports whether the exchange is a finished answer.
func (ex *exchange) answered() bool { return !ex.notice && ex.state == stDone }

// source describes what produced the answer, for the status line.
func (ex *exchange) source() string {
	switch {
	case ex.model != "":
		return fmt.Sprintf("%s (%s)", safetext.Line(ex.model), safetext.Line(ex.origin))
	case ex.body == bodyNothing:
		return "no result"
	case ex.body == bodyNoRoom:
		return "no answer"
	case ex.body == bodyRefused:
		return "not asked"
	default:
		return "search results, no model"
	}
}

// locator is the chunk's place in its file as the screen shows it: the
// index's locator, with an en dash in a line range.
func locator(h search.Hit) string { return h.DisplayLocator() }

// shortLocator is locator within room columns. Only a locator that names a
// heading, as an HTML file's does, can be longer: its heading is shortened
// in the middle, and the character range after it is kept whole. Every
// other locator is returned as it is.
func shortLocator(h search.Hit, room int) string {
	loc := locator(h)
	if width(loc) <= room || !locate.NamesHeading(h.Kind) {
		return loc
	}
	label := locate.Place{Kind: h.Kind, Heading: h.HeadingPath}.String()
	rest, ok := strings.CutPrefix(loc, label)
	if !ok {
		return elideMiddle(loc, max(room, 1))
	}
	return elideMiddle(label, max(room-width(rest), minHeadingWidth)) + rest
}

// lines renders the exchange at width w. selected says this is the selected
// answer, which shows its full citation rail; focused says the transcript has
// the keyboard, which shows the citation cursor.
func (ex *exchange) lines(w int, selected, focused bool, th theme, md *markdown) []string {
	c := &ex.cache
	if c.valid && c.width == w && c.selected == selected && c.focused == focused &&
		c.selCit == ex.selCit && c.version == ex.version && c.dark == th.dark {
		return c.lines
	}
	lines := ex.render(w, selected, focused, th, md)
	*c = exCache{valid: true, width: w, selected: selected, focused: focused,
		selCit: ex.selCit, version: ex.version, dark: th.dark, lines: lines}
	return lines
}

func (ex *exchange) render(w int, selected, focused bool, th theme, md *markdown) []string {
	inner := w - 2
	if inner < 8 {
		inner = 8
	}
	var out []string
	if ex.notice {
		for _, n := range ex.notes {
			style := th.dim
			if n.level == noteWarn {
				style = th.warn
			}
			// A note that starts indented keeps its indent when it wraps.
			// Notes can quote file names, model names, and backend errors,
			// so they are cleaned here, whatever built them.
			full := safetext.Line(n.text)
			text := strings.TrimLeft(full, " ")
			pad := strings.Repeat(" ", len(full)-len(text))
			for i, l := range wrap(text, inner-len(pad)-2) {
				hang := pad
				if i > 0 && pad != "" {
					hang += "  "
				}
				out = append(out, "  "+hang+style.Render(l))
			}
		}
		return append(out, "")
	}

	// A question keeps the line breaks it was written with, and it is one
	// full-width block in the question background.
	qbg := th.questionBg
	qtitle := th.title.Background(qbg.GetBackground())
	for i, l := range wrap(safetext.Display(ex.question), inner) {
		prefix := qbg.Render("  ")
		if i == 0 {
			prefix = th.marker.Render(markerGlyph) + qbg.Render(" ")
		}
		line := prefix + qtitle.Render(l)
		if pad := w - width(line); pad > 0 {
			line += qbg.Render(strings.Repeat(" ", pad))
		}
		out = append(out, line)
	}
	out = append(out, "")

	switch {
	case ex.state == stRetrieving:
		out = append(out, "  "+th.dim.Render("Searching the index…"))
	case ex.state == stStreaming && ex.raw == "":
		out = append(out, "  "+th.dim.Render("Waiting for "+safetext.Line(ex.model)+"…"))
	case ex.state == stStreaming:
		// Plain text while tokens arrive; rendered once at completion.
		out = append(out, indent(wrap(safetext.Display(ex.raw), inner), "  ")...)
	case ex.body == bodyProse:
		out = append(out, indent(md.render(ex.text, inner), "  ")...)
	case ex.body == bodyPassages && ex.stored:
		// The passages are not stored; their places are in the rail.
		out = append(out, indent(wrap(conversation.Passages.Sentence(), inner), "  ")...)
	case ex.body == bodyPassages:
		out = append(out, ex.passages(inner, th)...)
	case ex.body == bodyNoRoom:
		out = append(out, "  No answer was written.")
	case ex.body == bodyRefused:
		out = append(out, "  The question was not asked.")
	default:
		out = append(out, "  Nothing relevant to that question was found in this folder.")
	}

	for _, n := range ex.notes {
		style, sign := th.dim, "· "
		if n.level == noteWarn {
			style, sign = th.warn, "! "
		}
		for i, l := range wrap(safetext.Line(n.text), inner-2) {
			if i == 0 {
				out = append(out, "  "+style.Render(sign+l))
			} else {
				out = append(out, "    "+style.Render(l))
			}
		}
	}
	if ex.state == stDone {
		out = append(out, ex.rail(w, selected, focused, th)...)
	}
	return append(out, "")
}

// passages renders the ranked list shown when no model writes an answer: the
// start of each passage under its citation number.
func (ex *exchange) passages(inner int, th theme) []string {
	const maxLines = 3
	var out []string
	for i, h := range ex.hits {
		label := fmt.Sprintf("[%d] ", i+1)
		text := strings.Join(strings.Fields(safetext.Display(h.Text)), " ")
		lines := wrap(text, inner-len(label))
		if len(lines) > maxLines {
			lines = lines[:maxLines]
			last := lines[maxLines-1]
			if room := inner - len(label) - 2; width(last) > room {
				last = elideEnd(last, room)
			}
			lines[maxLines-1] = strings.TrimRight(last, " ") + " …"
		}
		for j, l := range lines {
			if j == 0 {
				out = append(out, "  "+th.accent.Render(label)+l)
			} else {
				out = append(out, "  "+strings.Repeat(" ", len(label))+l)
			}
		}
	}
	return out
}

// rail lists the citations of an answer. The selected answer shows one line
// per citation with its number, path, and locator; every other answer shows
// a single line with the count. A path that does not fit is shortened in the
// middle, so the number and the locator stay visible at any width.
func (ex *exchange) rail(w int, selected, focused bool, th theme) []string {
	if len(ex.cited) == 0 {
		return nil
	}
	if !selected {
		return []string{"", "  " + th.dim.Render("▪ "+plural(len(ex.cited), "source", "sources"))}
	}
	out := []string{"", "  " + th.dim.Render("Sources")}
	for i, n := range ex.cited {
		if n < 1 || n > len(ex.hits) {
			continue
		}
		h := ex.hits[n-1]
		num := fmt.Sprintf("[%d]", n)
		// A locator that names a heading takes at most half the row, so the
		// path keeps the other half.
		loc := shortLocator(h, max(w/2-4, minHeadingWidth))
		// two for the margin, two for the cursor, a space after the number,
		// two between path and locator
		room := w - 2 - 2 - len(num) - 1 - 2 - width(loc)
		path := elideMiddle(safetext.Line(h.Path), room)
		cursor := "  "
		line := num + " " + path + "  " + th.dim.Render(loc)
		if focused && i == ex.selCit {
			cursor = th.cursor.Render("▸ ")
			line = th.cursor.Render(num+" "+path) + "  " + th.dim.Render(loc)
		}
		out = append(out, "  "+cursor+line)
	}
	return out
}

// anchor is a position in the transcript: a line inside an item.
type anchor struct {
	item int
	line int
}

// transcript is the scrollable history of exchanges.
//
// The window is located by the item and line at its top, not by a line count
// from the start. Drawing, scrolling, and following therefore render only the
// items near the window: a long history costs nothing until it is scrolled
// to, and a resize re-renders a screenful, not every answer.
type transcript struct {
	items    []*exchange
	selected int    // index of the selected answer, or -1
	top      anchor // first visible line
	follow   bool   // stay at the bottom as text arrives
}

func newTranscript() transcript { return transcript{selected: -1, follow: true} }

// frame is the geometry and styling one draw or scroll works with.
type frame struct {
	w, h    int
	focused bool
	th      theme
	md      *markdown
	// fade is the exchange whose marker is fading, drawn at fadeStep of
	// th.fade; nil when no marker fades.
	fade     *exchange
	fadeStep int
}

// markerGlyph is drawn beside each question.
const markerGlyph = "▌"

// fadedLine redraws the first line of a question with its marker at a step
// of the fade. Only the marker's colour changes: the rest of the line, and so
// the wrapping and the number of lines, are the cached ones.
func fadedLine(line string, step int, th theme) string {
	rest, ok := strings.CutPrefix(line, th.marker.Render(markerGlyph))
	if !ok || step < 0 || step >= len(th.fade) {
		return line
	}
	return th.fade[step].Render(markerGlyph) + rest
}

func (t *transcript) lines(i int, f frame) []string {
	return t.items[i].lines(f.w, i == t.selected, f.focused, f.th, f.md)
}

func (t *transcript) height(i int, f frame) int { return len(t.lines(i, f)) }

// bottom is the anchor of the window that ends at the end of the transcript.
func (t *transcript) bottom(f frame) anchor {
	need := f.h
	for i := len(t.items) - 1; i >= 0; i-- {
		n := t.height(i, f)
		if n >= need {
			return anchor{i, n - need}
		}
		need -= n
	}
	return anchor{}
}

// up moves an anchor n lines towards the start.
func (t *transcript) up(a anchor, n int, f frame) anchor {
	for n > 0 {
		if a.line >= n {
			a.line -= n
			return a
		}
		n -= a.line
		a.line = 0
		if a.item == 0 {
			return a
		}
		a.item--
		a.line = t.height(a.item, f)
	}
	return a
}

// down moves an anchor n lines towards the end.
func (t *transcript) down(a anchor, n int, f frame) anchor {
	for n > 0 {
		rest := t.height(a.item, f) - a.line
		if n < rest {
			a.line += n
			return a
		}
		n -= rest
		if a.item == len(t.items)-1 {
			a.line = t.height(a.item, f)
			return a
		}
		a.item++
		a.line = 0
	}
	return a
}

// below counts the lines from an anchor to the end, stopping at limit.
func (t *transcript) below(a anchor, limit int, f frame) int {
	n := -a.line
	for i := a.item; i < len(t.items) && n < limit; i++ {
		n += t.height(i, f)
	}
	return n
}

// indexOf returns the position of ex in the transcript, or -1.
func (t *transcript) indexOf(ex *exchange) int {
	for i, item := range t.items {
		if item == ex {
			return i
		}
	}
	return -1
}

// showsFirstLine reports whether the first line of item i is inside the
// window. The marker of a question is that first line; a tall answer that
// follows the bottom has it above the window.
func (t *transcript) showsFirstLine(i int, f frame) bool {
	if i < 0 || i >= len(t.items) {
		return false
	}
	t.settle(f)
	if t.top.item < i {
		return true
	}
	return t.top.item == i && t.top.line == 0
}

// atEdge reports whether a scroll by n lines cannot move the window: it is
// already at the top going up, or following the bottom going down.
func (t *transcript) atEdge(n int) bool {
	if n > 0 {
		return t.follow
	}
	return t.top.item == 0 && t.top.line == 0
}

// settle makes the top anchor valid. A window that reaches the end of the
// transcript is pinned there and follows new text.
func (t *transcript) settle(f frame) {
	if len(t.items) == 0 {
		t.top, t.follow = anchor{}, true
		return
	}
	if t.top.item >= len(t.items) {
		t.top = anchor{len(t.items) - 1, 0}
	}
	if t.top.item < 0 {
		t.top = anchor{}
	}
	if n := t.height(t.top.item, f); t.top.line > n {
		t.top.line = n
	}
	if t.follow || t.below(t.top, f.h+1, f) <= f.h {
		t.top, t.follow = t.bottom(f), true
	}
}

// view returns exactly f.h lines: the window of the transcript at the top
// anchor. When following, the window is pinned to the bottom.
func (t *transcript) view(f frame) []string {
	t.settle(f)
	out := make([]string, 0, f.h)
	for i := t.top.item; i < len(t.items) && len(out) < f.h; i++ {
		lines := t.lines(i, f)
		if f.fade != nil && t.items[i] == f.fade && !f.fade.notice && len(lines) > 0 {
			// A copy: the cached lines keep the normal marker.
			lines = append([]string{fadedLine(lines[0], f.fadeStep, f.th)}, lines[1:]...)
		}
		if i == t.top.item {
			lines = lines[t.top.line:]
		}
		if room := f.h - len(out); len(lines) > room {
			lines = lines[:room]
		}
		out = append(out, lines...)
	}
	for len(out) < f.h {
		out = append(out, "")
	}
	return out
}

// scroll moves the window by n lines. Scrolling up stops following; reaching
// the bottom resumes it.
func (t *transcript) scroll(n int, f frame) {
	t.settle(f)
	if len(t.items) == 0 {
		return
	}
	t.follow = false
	if n < 0 {
		t.top = t.up(t.top, -n, f)
	} else {
		t.top = t.down(t.top, n, f)
	}
	t.settle(f)
}

// reveal scrolls so that item i is in view. An item taller than the window
// is shown from its end, where the citation rail is.
func (t *transcript) reveal(i int, f frame) {
	if i < 0 || i >= len(t.items) {
		return
	}
	t.settle(f)
	t.follow = false
	h := t.height(i, f)
	switch {
	case h >= f.h:
		t.top = anchor{i, h - f.h}
	case i < t.top.item || (i == t.top.item && t.top.line > 0):
		t.top = anchor{i, 0}
	default:
		// Lines from the top of the window to the end of item i.
		n := -t.top.line
		for j := t.top.item; j <= i && n <= f.h; j++ {
			n += t.height(j, f)
		}
		if n > f.h {
			t.top = t.up(anchor{i, h}, f.h, f)
		}
	}
	t.settle(f)
}

// selectedExchange returns the selected answer, or nil.
func (t *transcript) selectedExchange() *exchange {
	if t.selected < 0 || t.selected >= len(t.items) {
		return nil
	}
	return t.items[t.selected]
}

// step moves the selection to the next or previous finished answer.
func (t *transcript) step(dir int) bool {
	for i := t.selected + dir; i >= 0 && i < len(t.items); i += dir {
		if t.items[i].answered() {
			t.selected = i
			return true
		}
	}
	return false
}

// history returns the questions and answers of the finished exchanges, oldest
// first, for the prompt.
func (t *transcript) lastAnswered(n int) []*exchange {
	var out []*exchange
	for i := len(t.items) - 1; i >= 0 && len(out) < n; i-- {
		if t.items[i].answered() {
			out = append([]*exchange{t.items[i]}, out...)
		}
	}
	return out
}
