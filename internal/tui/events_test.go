package tui

import (
	"strings"
	"testing"
)

// event-panel 1.3: a re-index fills the event panel, not the transcript. The
// panel is hidden by default, ctrl+x shows it, and the hint row says how many
// events are unread.
func TestEventPanelHoldsReindexNotes(t *testing.T) {
	h := tallChat(t, 100, 40)
	for _, item := range h.app.tr.items {
		if item.notice && len(item.notes) > 0 && strings.Contains(item.notes[0].text, "Indexed ") {
			t.Fatal("the transcript holds an indexing notice")
		}
	}
	if strings.Contains(h.screen(), "Indexed ") {
		t.Fatalf("the summary is on the screen while the panel is hidden:\n%s", h.screen())
	}
	if !strings.Contains(h.eventNotes(), "Indexed ") {
		t.Fatalf("the event log lacks the index summary:\n%s", h.eventNotes())
	}
	if h.app.showEvents {
		t.Fatal("the panel starts shown")
	}
	if !strings.Contains(h.screen(), "events · ctrl+x") {
		t.Fatalf("the hint row does not name the unread events:\n%s", h.screen())
	}

	h.keys("ctrl+x")
	if !h.app.showEvents {
		t.Fatal("ctrl+x did not show the panel")
	}
	if s := h.screen(); !strings.Contains(s, "Indexed ") || !strings.Contains(s, "events (") {
		t.Fatalf("the panel does not show the summary:\n%s", s)
	}
	h.keys("ctrl+x")
	if h.app.showEvents {
		t.Fatal("ctrl+x did not hide the panel")
	}

	// A manual re-index adds to the log and leaves the transcript alone.
	before := len(h.app.tr.items)
	h.keys("ctrl+r")
	h.until("the re-index", func() bool {
		return h.app.screen == scrChat && !h.app.idxRunning
	})
	if len(h.app.tr.items) != before {
		t.Fatalf("the re-index changed the transcript: %d -> %d", before, len(h.app.tr.items))
	}
	if n := strings.Count(h.eventNotes(), "Indexed "); n < 2 {
		t.Fatalf("the re-index is not in the event log:\n%s", h.eventNotes())
	}
}
