package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// The scrollbar takes the mouse: a click on the track pages, and a drag of the
// thumb scrolls with the pointer.
func TestScrollbarAcceptsTheMouse(t *testing.T) {
	h := tallChat(t, 80, 24)
	h.screen()
	f := h.app.frame()
	bar := h.app.scrollbarState(f)
	if bar.thumb == 0 || bar.thumb >= f.h {
		t.Fatalf("no scrollbar: %+v with height %d", bar, f.h)
	}
	// The transcript starts at the bottom, so a click above the thumb pages up.
	if bar.pos == 0 {
		t.Fatal("the thumb is at the top; the test needs it lower")
	}
	before := h.app.tr.top
	h.send(tea.MouseClickMsg{X: 79, Y: 0, Button: tea.MouseLeft})
	h.frames()
	if h.app.tr.top == before || h.app.tr.follow {
		t.Fatalf("a track click did not scroll: %+v -> %+v", before, h.app.tr.top)
	}
	if h.app.scrollDrag {
		t.Fatal("a track click started a drag")
	}

	// Return to the bottom, then drag the thumb up.
	h.keys("pgdown", "pgdown", "pgdown", "pgdown")
	h.frames()
	h.screen()
	f = h.app.frame()
	bar = h.app.scrollbarState(f)
	if bar.thumb == 0 {
		t.Fatal("no scrollbar after paging")
	}
	start := h.app.tr.top
	h.send(tea.MouseClickMsg{X: 79, Y: bar.pos, Button: tea.MouseLeft})
	if !h.app.scrollDrag {
		t.Fatal("a click on the thumb did not start a drag")
	}
	h.send(tea.MouseMotionMsg{X: 79, Y: bar.pos - 3, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: 79, Y: bar.pos - 3, Button: tea.MouseLeft})
	if h.app.tr.top == start {
		t.Fatal("dragging the thumb did not scroll")
	}
	if h.app.scrollDrag {
		t.Fatal("the drag did not end")
	}
}
