package tui

import (
	"fmt"

	"idxr/internal/safetext"
)

// eventLimit is how many notes the event log keeps.
const eventLimit = 100

// eventPanelRows is the most rows the panel takes: a header and eight note
// lines. It shrinks to the rows its lines need, and so the transcript keeps
// minTranscriptRows.
const eventPanelRows = 9

// eventLog is the tool's events of this run: indexing summaries, settings
// notes, and backend notes. It is memory only, like the recall.
type eventLog struct {
	notes  []note
	unread int
}

// add appends notes, dropping the oldest past eventLimit.
func (l *eventLog) add(notes ...note) {
	if len(notes) == 0 {
		return
	}
	l.notes = append(l.notes, notes...)
	if n := len(l.notes) - eventLimit; n > 0 {
		l.notes = l.notes[n:]
	}
}

// warnUnread reports whether an unread note is a warning.
func (l *eventLog) warnUnread() bool {
	if l.unread <= 0 {
		return false
	}
	start := len(l.notes) - l.unread
	if start < 0 {
		start = 0
	}
	for _, n := range l.notes[start:] {
		if n.level == noteWarn {
			return true
		}
	}
	return false
}

// addEvents adds notes to the log. A note added while the panel is hidden is
// unread; one added while it is open is already in view.
func (a *App) addEvents(notes ...note) {
	if len(notes) == 0 {
		return
	}
	a.events.add(notes...)
	if !a.showEvents {
		a.events.unread += len(notes)
	}
}

// toggleEvents hides or shows the panel. Opening it clears the unread count.
func (a *App) toggleEvents() {
	a.showEvents = !a.showEvents
	if a.showEvents {
		a.events.unread = 0
	}
}

// panelReserve is the rows the question field leaves for the panel.
func (a *App) panelReserve() int {
	if a.showEvents {
		return eventPanelRows
	}
	return 0
}

// eventPanelHeight is the rows the panel takes: none while hidden, and none
// when the terminal has no room above the transcript's minimum.
func (a *App) eventPanelHeight() int {
	if !a.showEvents {
		return 0
	}
	room := a.h - 3 - a.inputRows() - a.filterRows() - minTranscriptRows
	if room < 2 {
		return 0
	}
	want := min(eventPanelRows, len(a.eventLines())+1)
	return min(want, room)
}

// eventPanel is the panel as rows, header first. It is nil while hidden or
// when there is no room.
func (a *App) eventPanel() []string {
	h := a.eventPanelHeight()
	if h == 0 {
		return nil
	}
	header := "events · ctrl+x hide"
	if n := len(a.events.notes); n > 0 {
		header = fmt.Sprintf("events (%d) · ctrl+x hide", n)
	}
	out := []string{a.th.dim.Render(fit(panelIndent+header, a.w))}
	content := h - 1
	if content <= 0 {
		return out
	}
	lines := a.eventLines()
	if len(lines) > content {
		omitted := len(lines) - (content - 1)
		out = append(out, a.th.dim.Render(fit(
			panelIndent+fmt.Sprintf("… %d earlier lines", omitted), a.w)))
		lines = lines[len(lines)-(content-1):]
	}
	return append(out, lines...)
}

// eventLines wraps the log's notes for the panel width.
func (a *App) eventLines() []string {
	inner := a.w - 2*len(panelIndent) - 2
	if inner < 8 {
		inner = 8
	}
	var out []string
	for _, n := range a.events.notes {
		style, sign := a.th.dim, "· "
		if n.level == noteWarn {
			style, sign = a.th.warn, "! "
		}
		for i, l := range wrap(safetext.Line(n.text), inner) {
			if i == 0 {
				out = append(out, panelIndent+style.Render(sign+l))
			} else {
				out = append(out, panelIndent+"  "+style.Render(l))
			}
		}
	}
	return out
}

// eventHint is what the hint row says while the panel is hidden and has
// unread events. It is prepended to the idle hints, so the keys stay in view.
func (a *App) eventHint() string {
	if a.events.unread == 0 {
		return ""
	}
	sign := "· "
	if a.events.warnUnread() {
		sign = "! "
	}
	return sign + plural(a.events.unread, "event", "events") + " · ctrl+x · "
}
