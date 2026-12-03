package tui

import (
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// oneLine joins a wrapped screen so a note can be matched whole.
func oneLine(screen string) string { return strings.Join(strings.Fields(screen), " ") }

// index-migrations-and-maintenance 2.1, 2.2: after a rebuild the note names
// the reason, how many passages were embedded again, and with what, and the
// maintenance that followed reports the sizes.
func TestRebuiltIndexIsDisclosed(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Search.Mode = config.SearchHybrid
	})
	h := w.start(120, 60)
	h.untilChat()
	first := oneLine(h.screen())
	if !strings.Contains(first, "Embedded 12 passages with nomic-embed-text.") || strings.Contains(first, "rebuilt") ||
		strings.Contains(first, "tidied") {
		t.Fatalf("an ordinary first run:\n%s", h.screen())
	}

	// The index is left as another build would have written it.
	if err := h.app.sess.Store.SetMeta(index.MetaSchemaVersion, "0"); err != nil {
		t.Fatal(err)
	}
	embeds := srv.Count("/api/embed")
	h.keys("ctrl+r")
	h.until("the rebuild to finish", func() bool {
		return h.app.screen == scrChat && strings.Contains(h.screen(), "rebuilt")
	})
	screen := oneLine(h.screen())
	want := "The index was rebuilt because this build has no upgrade from schema version 0 to 1. " +
		"12 passages were embedded with nomic-embed-text (local)."
	if !strings.Contains(screen, want) {
		t.Fatalf("the note is missing:\n%s", h.screen())
	}
	if !strings.Contains(screen, "The index was tidied: index ") || !strings.Contains(screen, ", vectors ") {
		t.Fatalf("the sizes are missing:\n%s", h.screen())
	}
	if srv.Count("/api/embed") == embeds {
		t.Fatal("the rebuild did not embed again")
	}
	// The old, fixed sentences are gone.
	for _, old := range []string{"written by another version", "Every file was re-read"} {
		if strings.Contains(screen, old) {
			t.Fatalf("the screen still says %q:\n%s", old, h.screen())
		}
	}
	// A local address is not an egress and is not shown.
	if strings.Contains(screen, strings.TrimPrefix(srv.URL, "http://")) {
		t.Fatalf("the local address is on the screen:\n%s", h.screen())
	}
}

// The notes are built from the summary; what they quote is cleaned of
// everything a terminal acts on.
func TestRebuildNoteIsSafeForATerminal(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	h := w.start(120, 60)
	h.untilChat()
	h.app.idxRun++
	h.app.idxCancel = func() {}
	h.send(indexDoneMsg{run: h.app.idxRun, embeddedWith: "model\x1b[2J (remote evil\x07.example, at https://evil.example/v1)",
		sum: index.Summary{Rebuilt: "a reason\x1b]0;owned\x07 from the index\nand a second line", Embedded: 1,
			Maintained: true, IndexBytes: 12_897_484, VectorBytes: 2048}})
	raw := h.raw()
	for _, bad := range []string{"\x1b[2J", "\x1b]0;", "\x07"} {
		if strings.Contains(raw, bad) {
			t.Fatalf("%q reached the terminal", bad)
		}
	}
	screen := oneLine(h.screen())
	for _, want := range []string{"The index was rebuilt because a reason", "1 passage was embedded with model",
		"at https://evil.example/v1).", "The index was tidied: index 12.3 MiB, vectors 2.0 KiB."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("the screen lacks %q:\n%s", want, h.screen())
		}
	}
}

// While the index is tidied the screen says so, without a count of nothing.
func TestIndexingViewWhileTidying(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	h := w.start(100, 30)
	h.untilChat()
	h.app.idxProgress = index.Progress{Phase: "maintain"}
	view := plain(h.app.indexingView())
	if !strings.Contains(view, "Tidying the index") || strings.Contains(view, "0/0") {
		t.Fatalf("the view:\n%s", view)
	}
}
