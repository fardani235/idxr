package tui

import (
	"bytes"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/conversation"
	"idxr/internal/llm/llmtest"
	"idxr/internal/safetext"
)

// panel is the rows of the chat screen under the transcript.
type panel struct {
	transcript []string
	rules      int // rows that are a rule
	filter     string
	field      []string
	hint       string
	status     string
}

// panelOf splits a chat screen at the rule between the transcript and the
// input.
func panelOf(t *testing.T, screen string) panel {
	t.Helper()
	lines := strings.Split(screen, "\n")
	var p panel
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "──") {
			p.rules++
			at = i
		}
	}
	if at < 0 || len(lines)-at < 4 {
		t.Fatalf("no rule above an input, a hint row, and a status line:\n%s", screen)
	}
	p.transcript = lines[:at]
	if n := len(p.transcript); n > 0 && strings.HasPrefix(p.transcript[n-1], panelIndent+"filters: ") {
		p.filter, p.transcript = p.transcript[n-1], p.transcript[:n-1]
	}
	p.field = lines[at+1 : len(lines)-2]
	p.hint, p.status = lines[len(lines)-2], lines[len(lines)-1]
	return p
}

// fieldText is the text the field shows: its rows without the indent and the
// prompt, joined by spaces.
func (p panel) fieldText() string {
	var words []string
	for i, row := range p.field {
		row = strings.TrimPrefix(row, panelIndent)
		if i == 0 {
			row = strings.TrimPrefix(row, inputPrompt)
		}
		words = append(words, strings.Fields(row)...)
	}
	return strings.Join(words, " ")
}

// atEnd reports whether the cursor is after the last character of the field.
func atEnd(a *App) bool {
	lines := strings.Split(a.input.Value(), "\n")
	return a.input.Line() == len(lines)-1 && a.input.Column() == len([]rune(lines[len(lines)-1]))
}

func sentence(words int) string {
	var out []string
	for i := range words {
		out = append(out, fmt.Sprintf("word%d", i))
	}
	return strings.Join(out, " ")
}

// Task 1.1: enter sends the question and empties the field; while an answer
// is being written it does nothing, and the typed text stays.
func TestEnterSendsAndEmptiesTheField(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(80, 24)
	h.untilChat()

	h.keys("enter") // nothing typed: nothing asked
	if h.app.asking || len(h.app.tr.items) != 0 {
		t.Fatal("an empty field asked a question")
	}
	h.typeText("what did we decide about pricing")
	h.keys("enter")
	if !h.app.asking || h.app.current.question != "what did we decide about pricing" {
		t.Fatal("enter did not ask the question")
	}
	if v := h.app.input.Value(); v != "" {
		t.Fatalf("the field holds %q after sending", v)
	}

	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	h.typeText("next")
	h.keys("enter")
	if len(h.app.tr.items) != 1 || h.app.input.Value() != "next" {
		t.Fatalf("enter while an answer is written: %d items, field %q", len(h.app.tr.items), h.app.input.Value())
	}
	if len(h.app.recall.asked) != 1 {
		t.Fatalf("the recall holds %q", h.app.recall.asked)
	}
	h.keys("ctrl+c")
}

// Task 1.1: alt+enter and ctrl+j start a second line, the prompt is drawn
// once, and enter sends the whole question with the break.
func TestLineBreakKeys(t *testing.T) {
	for _, name := range []string{"alt+enter", "ctrl+j"} {
		t.Run(name, func(t *testing.T) {
			w, srv := localWorld(t)
			h := w.start(80, 24)
			h.untilChat()
			before := len(panelOf(t, h.screen()).transcript)

			h.typeText("what did we decide")
			h.keys(name)
			h.typeText("about pricing")
			const want = "what did we decide\nabout pricing"
			if v := h.app.input.Value(); v != want {
				t.Fatalf("the field holds %q", v)
			}
			if h.app.asking || len(h.app.tr.items) != 0 {
				t.Fatal("the line break sent the question")
			}
			p := panelOf(t, h.screen())
			if len(p.field) != 2 || p.field[0] != "  > what did we decide" || p.field[1] != "    about pricing" {
				t.Fatalf("field rows %q", p.field)
			}
			if len(p.transcript) != before-1 {
				t.Fatalf("the transcript has %d rows, had %d", len(p.transcript), before)
			}
			if !atEnd(h.app) {
				t.Fatal("the cursor is not at the end")
			}

			h.keys("enter")
			h.until("the answer", func() bool { return !h.app.asking })
			ex := h.lastExchange()
			if ex.question != want || h.app.input.Value() != "" {
				t.Fatalf("asked %q, field %q", ex.question, h.app.input.Value())
			}
			reqs := srv.Requests()
			if body := reqs[len(reqs)-1].Body; !strings.Contains(body, `Question: what did we decide\nabout pricing`) {
				t.Fatalf("the prompt lacks the question with its break:\n%s", body)
			}
			// The transcript shows the question on its two lines.
			screen := h.screen()
			if !strings.Contains(screen, "▌ what did we decide\n  about pricing\n") {
				t.Fatalf("the transcript does not show the break:\n%s", screen)
			}
			if got := len(panelOf(t, screen).field); got != 1 {
				t.Fatalf("the empty field takes %d rows", got)
			}
		})
	}
}

// Task 1.1: ctrl+g opens the workspace screen from the field, and never
// reaches the widget's select-all; the other keys of the screen keep their
// meaning with text in the field.
func TestFieldKeepsTheScreenKeys(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	h.typeText("half a question")

	h.keys("ctrl+g")
	if h.app.screen != scrWorkspaces {
		t.Fatalf("ctrl+g opened screen %v", h.app.screen)
	}
	h.keys("esc")
	if h.app.screen != scrChat || !h.app.input.Focused() || h.app.input.Value() != "half a question" {
		t.Fatalf("back from workspaces: screen %v, field %q", h.app.screen, h.app.input.Value())
	}
	if h.app.input.HasSelection() {
		t.Fatal("ctrl+g selected the text")
	}
	// Typing after it adds to the text; a selection would have been replaced.
	h.typeText("!")
	if v := h.app.input.Value(); v != "half a question!" {
		t.Fatalf("the field holds %q", v)
	}
	// The editing keys of the widget still work.
	h.keys("ctrl+w")
	if v := h.app.input.Value(); v != "half a " {
		t.Fatalf("after ctrl+w the field holds %q", v)
	}
	h.keys("ctrl+u")
	if v := h.app.input.Value(); v != "" {
		t.Fatalf("after ctrl+u the field holds %q", v)
	}

	h.keys("ctrl+s")
	if h.app.screen != scrSetup {
		t.Fatalf("ctrl+s opened screen %v", h.app.screen)
	}
	h.keys("esc")
	h.keys("ctrl+c")
	h.until("the program to quit", func() bool { return h.quit })
}

// Selection is not offered: no key selects, so no key copies through the
// widget's own clipboard call. ctrl+g is checked last, because it opens the
// workspace screen and the field loses the keyboard.
func TestFieldOffersNoSelection(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	h.typeText("some text here")
	for _, k := range []tea.KeyPressMsg{
		{Code: tea.KeyLeft, Mod: tea.ModShift},
		{Code: tea.KeyLeft, Mod: tea.ModShift | tea.ModCtrl},
		{Code: tea.KeyLeft, Mod: tea.ModShift | tea.ModAlt},
		{Code: tea.KeyUp, Mod: tea.ModShift},
		{Code: 'c', Mod: tea.ModCtrl | tea.ModShift},
	} {
		h.send(k)
		if h.app.screen != scrChat {
			t.Fatalf("%s left the chat: screen %v", k.String(), h.app.screen)
		}
		if h.app.input.HasSelection() {
			t.Fatalf("%s selected text", k.String())
		}
	}
	// ctrl+g is the workspace key, not the widget's select-all.
	h.send(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	if h.app.screen != scrWorkspaces {
		t.Fatalf("ctrl+g: screen %v", h.app.screen)
	}
}

// Task 1.2: a question longer than the width is shown on several rows, no row
// is wider than the terminal, and the cursor is at the end of the text.
func TestFieldWrapsAndGrows(t *testing.T) {
	for _, width := range []int{80, 100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			w, _ := localWorld(t)
			h := w.start(width, 24)
			h.untilChat()
			one := panelOf(t, h.screen())
			if len(one.field) != 1 || one.field[0] != "  > Ask about your notes" {
				t.Fatalf("the empty field: %q", one.field)
			}

			text := sentence(40) // 269 columns
			h.typeText(text)
			screen := h.screen()
			p := panelOf(t, screen)
			rows := (len(text) + width - 7) / (width - 6) // at least this many
			if len(p.field) < rows || len(p.field) > inputMaxRows {
				t.Fatalf("the field takes %d rows, want at least %d:\n%s", len(p.field), rows, screen)
			}
			if got := p.fieldText(); got != text {
				t.Fatalf("the field shows\n%s\nwant\n%s", got, text)
			}
			for i, row := range p.field {
				if !strings.HasPrefix(row, "    ") && !(i == 0 && strings.HasPrefix(row, "  > ")) {
					t.Errorf("field row %d does not start under the text: %q", i, row)
				}
			}
			if strings.Count(screen, "> ") != 1 {
				t.Errorf("the prompt is drawn more than once:\n%s", screen)
			}
			if len(p.transcript) != len(one.transcript)-(len(p.field)-1) {
				t.Errorf("the transcript has %d rows, had %d, the field grew to %d", len(p.transcript), len(one.transcript), len(p.field))
			}
			if n := strings.Count(screen, "\n") + 1; n != 24 {
				t.Errorf("the screen has %d rows", n)
			}
			checkWidth(t, screen, width)
			if !atEnd(h.app) {
				t.Error("the cursor is not at the end of the text")
			}
		})
	}
}

// Task 1.2: past the bound the field keeps its height and scrolls inside
// itself, and the transcript keeps its height.
func TestFieldStopsGrowingAtItsBound(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	empty := len(panelOf(t, h.screen()).transcript)

	h.typeText(sentence(70)) // seven rows at 80 columns
	at := panelOf(t, h.screen())
	if len(at.field) != inputMaxRows || len(at.transcript) != empty-(inputMaxRows-1) {
		t.Fatalf("field %d rows, transcript %d rows (was %d)", len(at.field), len(at.transcript), empty)
	}
	h.typeText(" " + sentence(60))
	for range 4 {
		h.keys("ctrl+j")
	}
	h.typeText("the very end")
	screen := h.screen()
	p := panelOf(t, screen)
	if len(p.field) != inputMaxRows || len(p.transcript) != len(at.transcript) {
		t.Fatalf("past the bound: field %d rows, transcript %d rows:\n%s", len(p.field), len(p.transcript), screen)
	}
	// It scrolled inside itself: the end is shown and the start is not.
	if last := p.field[len(p.field)-1]; last != "    the very end" {
		t.Errorf("the last field row is %q", last)
	}
	if strings.Contains(strings.Join(p.field, "\n"), "word0 ") || strings.Contains(screen, "> ") {
		t.Errorf("the start of the text is still shown:\n%s", screen)
	}
	if n := strings.Count(screen, "\n") + 1; n != 24 {
		t.Errorf("the screen has %d rows", n)
	}
	checkWidth(t, screen, 80)
	if !atEnd(h.app) {
		t.Error("the cursor is not at the end of the text")
	}

	// Emptying the field gives the rows back.
	h.keys("enter")
	h.until("the answer", func() bool { return !h.app.asking })
	if p := panelOf(t, h.screen()); len(p.field) != 1 || len(p.transcript) != empty {
		t.Fatalf("after sending: field %d rows, transcript %d rows", len(p.field), len(p.transcript))
	}
}

// Wide characters, characters that join, and a word longer than a row never
// make a row wider than the terminal, at any size the program draws.
func TestFieldNeverWiderThanTheTerminal(t *testing.T) {
	texts := map[string]string{
		"cjk":       strings.Repeat("価格について決めたことは何ですか", 12),
		"emoji":     strings.Repeat("👩‍👩‍👧‍👦🇮🇩👍🏽 ", 40),
		"long word": strings.Repeat("x", 500),
		"combining": strings.Repeat("e\u0301\u0323", 300),
		"spaces":    strings.Repeat(" ", 400) + "x",
		"mixed":     strings.Repeat("price 価格 ", 60) + "\n\n" + strings.Repeat("y", 90),
	}
	for name, text := range texts {
		for _, size := range [][2]int{{40, 10}, {41, 11}, {80, 24}, {120, 40}} {
			t.Run(fmt.Sprintf("%s %dx%d", name, size[0], size[1]), func(t *testing.T) {
				w, _ := localWorld(t)
				h := w.start(size[0], size[1])
				h.untilChat()
				h.send(tea.PasteMsg{Content: text})
				screen := h.screen()
				checkWidth(t, screen, size[0])
				if n := strings.Count(screen, "\n") + 1; n != size[1] {
					t.Fatalf("the screen has %d rows, the terminal %d:\n%s", n, size[1], screen)
				}
				p := panelOf(t, screen)
				if len(p.field) > inputMaxRows || len(p.transcript) < 1 {
					t.Fatalf("field %d rows, transcript %d rows", len(p.field), len(p.transcript))
				}
				if size[1] >= 13 && len(p.transcript) < minTranscriptRows {
					t.Fatalf("the transcript is left %d rows", len(p.transcript))
				}
			})
		}
	}
}

// On a short terminal the field gives up rows so the transcript keeps some.
func TestFieldOnAShortTerminal(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(60, 10)
	h.untilChat()
	h.typeText(sentence(80))
	p := panelOf(t, h.screen())
	if len(p.field) != 4 || len(p.transcript) != minTranscriptRows {
		t.Fatalf("field %d rows, transcript %d rows", len(p.field), len(p.transcript))
	}
	// A resize lays the field out again.
	h.send(tea.WindowSizeMsg{Width: 60, Height: 24})
	if p := panelOf(t, h.screen()); len(p.field) != inputMaxRows {
		t.Fatalf("after the resize the field takes %d rows", len(p.field))
	}
}

// tallChat is a chat whose transcript is taller than its window.
func tallChat(t *testing.T, width, height int) *harness {
	t.Helper()
	w, _ := localWorld(t)
	h := w.start(width, height)
	h.untilChat()
	h.ask("what did we decide about pricing")
	h.ask("rollback of a deploy")
	h.ask("what did we decide about pricing tiers")
	return h
}

// Task 1.3: the transcript yields rows to the field from the bottom, so a
// passage at the top of the window stays at the top while the field grows.
func TestTranscriptKeepsItsTopWhileTheFieldGrows(t *testing.T) {
	h := tallChat(t, 80, 24)
	h.keys("pgup")
	h.frames() // the jump moves in steps
	if h.app.tr.follow {
		t.Fatal("the transcript did not leave the bottom")
	}
	before := panelOf(t, h.screen())
	top := h.app.tr.top
	if strings.TrimSpace(before.transcript[0]) == "" {
		h.keys("pgup")
		h.frames()
		before, top = panelOf(t, h.screen()), h.app.tr.top
	}

	for rows := 2; rows <= inputMaxRows; rows++ {
		h.keys("ctrl+j")
		h.typeText("x")
		p := panelOf(t, h.screen())
		if len(p.field) != rows {
			t.Fatalf("the field takes %d rows, want %d", len(p.field), rows)
		}
		if len(p.transcript) != len(before.transcript)-(rows-1) {
			t.Fatalf("the transcript has %d rows with a field of %d", len(p.transcript), rows)
		}
		if h.app.tr.top != top {
			t.Fatalf("the top of the window moved from %+v to %+v", top, h.app.tr.top)
		}
		strip := func(s string) string { return strings.TrimRight(s, " │█") }
		for i, l := range p.transcript {
			if strip(l) != strip(before.transcript[i]) {
				t.Fatalf("row %d of the transcript changed with a field of %d rows:\n%q\n%q", i, rows, l, before.transcript[i])
			}
		}
	}
	// And the rows come back when the field shrinks.
	h.keys("ctrl+u")
	for h.app.input.Value() != "" {
		h.keys("backspace", "ctrl+u")
	}
	after := panelOf(t, h.screen())
	if strings.Join(after.transcript, "\n") != strings.Join(before.transcript, "\n") {
		t.Fatalf("the transcript did not return:\n%s", h.screen())
	}
}

// Task 2.1: the recall type on its own: newest first, the draft restored,
// the cap, a repeat, and text edited after it was recalled.
func TestRecall(t *testing.T) {
	r := newRecall()
	if _, ok := r.older("typing"); ok {
		t.Fatal("an empty recall returned a question")
	}
	if _, ok := r.newer("typing"); ok {
		t.Fatal("an empty recall moved forward")
	}
	r.add("first")
	r.add("second\nline")
	r.add("third")

	var got []string
	cur := "draft"
	for {
		q, ok := r.older(cur)
		if !ok {
			break
		}
		got, cur = append(got, q), q
	}
	if strings.Join(got, "|") != "third|second\nline|first" {
		t.Fatalf("walking back: %q", got)
	}
	got = nil
	for {
		q, ok := r.newer(cur)
		if !ok {
			break
		}
		got, cur = append(got, q), q
	}
	if strings.Join(got, "|") != "second\nline|third|draft" || r.at != -1 || r.draft != "" {
		t.Fatalf("walking forward: %q at %d draft %q", got, r.at, r.draft)
	}

	// A question asked twice in a row is one entry.
	r.add("third")
	if len(r.asked) != 3 {
		t.Fatalf("a repeat was recorded: %q", r.asked)
	}

	// Text edited after a recall is the draft: up starts again from the
	// newest and keeps it, and down has nothing newer.
	q, _ := r.older("")
	if q != "third" {
		t.Fatalf("got %q", q)
	}
	if _, ok := r.newer("third, edited"); ok || r.at != -1 {
		t.Fatal("down replaced edited text")
	}
	r.older("")
	r.older("third")
	if q, ok := r.older("second, edited"); !ok || q != "third" || r.draft != "second, edited" {
		t.Fatalf("up from edited text: %q %v draft %q", q, ok, r.draft)
	}
	if q, ok := r.newer("third"); !ok || q != "second, edited" {
		t.Fatalf("the edited text was not kept: %q %v", q, ok)
	}

	// The cap: the oldest questions go.
	r = newRecall()
	for i := range recallLimit + 25 {
		r.add(fmt.Sprintf("q%d", i))
	}
	if len(r.asked) != recallLimit || r.asked[0] != "q25" || r.asked[recallLimit-1] != fmt.Sprintf("q%d", recallLimit+24) {
		t.Fatalf("%d questions, from %q to %q", len(r.asked), r.asked[0], r.asked[len(r.asked)-1])
	}
	if cap(r.asked) > 2*recallLimit {
		t.Fatalf("the recall holds room for %d questions", cap(r.asked))
	}
}

// Task 2.1: up and down in the field walk the questions asked, newest first,
// keep the text being typed, and recall a line break as it was written.
func TestArrowsRecallQuestions(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()

	// Nothing asked yet: the arrows leave the field alone.
	h.typeText("dra")
	h.keys("up", "down")
	if v := h.app.input.Value(); v != "dra" {
		t.Fatalf("with nothing to recall the field holds %q", v)
	}
	h.keys("ctrl+u")

	h.ask("what did we decide about pricing")
	h.typeText("rollback of")
	h.keys("alt+enter")
	h.typeText("a deploy")
	h.keys("enter")
	h.until("the answer", func() bool { return !h.app.asking })
	h.ask("   fusion constant  ") // stored trimmed

	h.keys("up")
	if v := h.app.input.Value(); v != "fusion constant" {
		t.Fatalf("up once: %q", v)
	}
	if !atEnd(h.app) {
		t.Fatal("the cursor is not at the end of the recalled question")
	}
	h.keys("up")
	if v := h.app.input.Value(); v != "rollback of\na deploy" {
		t.Fatalf("up twice: %q", v)
	}
	if p := panelOf(t, h.screen()); len(p.field) != 2 || p.field[1] != "    a deploy" {
		t.Fatalf("the recalled break is not shown: %q", p.field)
	}
	h.keys("up")
	h.keys("up", "up") // the oldest stays
	if v := h.app.input.Value(); v != "what did we decide about pricing" {
		t.Fatalf("at the oldest: %q", v)
	}
	h.keys("down", "down", "down")
	if v := h.app.input.Value(); v != "" {
		t.Fatalf("past the newest: %q", v)
	}
	h.keys("down")
	if v := h.app.input.Value(); v != "" {
		t.Fatalf("down from the draft: %q", v)
	}
	// The arrows did not move the transcript.
	if !h.app.tr.follow {
		t.Fatal("the arrows scrolled the transcript")
	}

	// The draft is kept, wherever the cursor is in it.
	h.typeText("a draft")
	h.keys("alt+enter")
	h.typeText("on two lines")
	h.keys("ctrl+p", "home")
	h.keys("up")
	if v := h.app.input.Value(); v != "fusion constant" {
		t.Fatalf("up from a draft: %q", v)
	}
	h.keys("down")
	if v := h.app.input.Value(); v != "a draft\non two lines" {
		t.Fatalf("the draft came back as %q", v)
	}

	// A recalled question is sent again, and the walk starts over.
	h.keys("ctrl+u", "backspace", "ctrl+u")
	h.keys("up", "up", "enter")
	h.until("the answer", func() bool { return !h.app.asking })
	if q := h.lastExchange().question; q != "rollback of\na deploy" {
		t.Fatalf("asked %q", q)
	}
	if h.app.recall.at != -1 || len(h.app.recall.asked) != 4 {
		t.Fatalf("after sending: at %d, %q", h.app.recall.at, h.app.recall.asked)
	}
	h.keys("up")
	if v := h.app.input.Value(); v != "rollback of\na deploy" {
		t.Fatalf("up after sending a recalled question: %q", v)
	}
}

// Task 2.2: the paging keys move the transcript while the field is focused
// and leave the field as it is; with the transcript focused the arrows move
// the selected citation and recall nothing.
func TestKeyRoutingIsUnchanged(t *testing.T) {
	h := tallChat(t, 80, 24)
	h.typeText("typing")
	h.screen() // a frame is drawn, which places the window
	top := h.app.tr.top

	h.keys("pgup")
	h.frames()
	up := h.app.tr.top
	if up == top || h.app.tr.follow {
		t.Fatal("pgup did not move the transcript")
	}
	if v := h.app.input.Value(); v != "typing" || !atEnd(h.app) || h.app.focus != focusInput {
		t.Fatalf("pgup changed the field: %q", v)
	}
	h.keys("pgdown", "pgdown", "pgdown", "pgdown")
	h.frames()
	if !h.app.tr.follow {
		t.Fatal("pgdown did not reach the bottom")
	}
	if v := h.app.input.Value(); v != "typing" || h.app.recall.at != -1 {
		t.Fatalf("paging changed the field: %q", v)
	}

	// The transcript focus keeps its keys.
	h.keys("tab")
	ex := h.app.tr.selectedExchange()
	if h.app.focus != focusTranscript || ex == nil || len(ex.cited) < 2 {
		t.Fatalf("focus %v, cited %v", h.app.focus, ex)
	}
	h.keys("down")
	if ex.selCit != 1 {
		t.Fatalf("down selected citation %d", ex.selCit)
	}
	h.keys("up")
	if ex.selCit != 0 {
		t.Fatalf("up selected citation %d", ex.selCit)
	}
	h.keys("j", "k", "pgup", "pgdown")
	sel := h.app.tr.selected
	h.keys("[")
	if h.app.tr.selected == sel {
		t.Fatal("[ did not step to the answer before")
	}
	if v := h.app.input.Value(); v != "typing" || h.app.recall.at != -1 {
		t.Fatalf("keys of the transcript reached the field: %q, recall at %d", v, h.app.recall.at)
	}
	h.keys("esc")
	if h.app.focus != focusInput || !h.app.input.Focused() {
		t.Fatal("esc did not return to the field")
	}
}

// The mouse wheel scrolls the page. It is not a key, so it must not reach the
// input field, where up and down recall an earlier question.
func TestMouseWheelScrollsTheTranscript(t *testing.T) {
	h := tallChat(t, 80, 24)
	if got := h.app.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Fatalf("mouse mode %v, want cell motion", got)
	}
	h.typeText("a draft")
	h.screen()
	top := h.app.tr.top

	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if h.app.tr.follow || h.app.tr.top == top {
		t.Fatalf("wheel up did not scroll: follow %v, top %v -> %v", h.app.tr.follow, top, h.app.tr.top)
	}
	if v := h.app.input.Value(); v != "a draft" || h.app.recall.at != -1 {
		t.Fatalf("wheel up changed the field: %q, recall at %d", v, h.app.recall.at)
	}

	for i := 0; i < 100 && !h.app.tr.follow; i++ {
		h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	}
	if !h.app.tr.follow {
		t.Fatal("wheel down did not reach the bottom")
	}
	if v := h.app.input.Value(); v != "a draft" || h.app.recall.at != -1 {
		t.Fatalf("wheel down changed the field: %q, recall at %d", v, h.app.recall.at)
	}
}

// snapshot is every file under dir with its size and time of change.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = fmt.Sprintf("%d %s", info.Size(), info.ModTime())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Task 2.2: the recall writes no file, no file holds a draft, and a second
// start of the tool recalls no question from the first. A question that was
// asked is kept in the stored conversation, and nowhere else: that is the
// session store's to hold, not the recall's.
func TestRecallIsMemoryOnly(t *testing.T) {
	w, _ := localWorld(t)
	base := filepath.Dir(w.home) // the home, configuration, cache, and state directories
	h := w.start(80, 24)
	h.untilChat()
	const marker, draft = "zyzzyva-recall-marker", "quokka-draft-marker"
	first := h.ask("pricing " + marker)
	second := h.ask("rollback of a deploy")
	h.saved(first)
	h.saved(second) // the two answers are saved before the files are looked at

	before := snapshot(t, base)
	h.typeText("a draft " + draft)
	h.keys("up", "up", "up", "down", "down", "down", "up")
	h.settle()
	after := snapshot(t, base)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed while the recall was walked", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s was written while the recall was walked", path)
		}
	}
	h.app.Close()

	// No file on the machine holds the draft, and only the session store
	// holds the question that was asked.
	stored := false
	for path := range snapshot(t, base) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(draft)) {
			t.Errorf("%s holds the draft", path)
		}
		if !bytes.Contains(data, []byte(marker)) {
			continue
		}
		if !strings.HasPrefix(filepath.Base(path), conversation.FileName) {
			t.Errorf("%s holds a question", path)
		}
		stored = true
	}
	if !stored {
		t.Error("the session store does not hold the question that was asked")
	}

	// A second start: the same configuration, index, and state.
	h2 := w.start(80, 24)
	h2.untilChat()
	if len(h2.app.recall.asked) != 0 {
		t.Fatalf("the second start recalls %q", h2.app.recall.asked)
	}
	h2.keys("up", "up")
	if v := h2.app.input.Value(); v != "" {
		t.Fatalf("the second start recalled %q", v)
	}
	if strings.Contains(h2.screen(), marker) {
		t.Fatal("the second start shows a question of the first")
	}
}

// Switching workspace keeps the questions asked and forgets the place in the
// recall.
func TestRecallPlaceIsForgottenWithTheField(t *testing.T) {
	w := newWorld(t)
	work := w.addWork()
	w.configure(w.withWork(work))
	h := w.start(100, 30)
	h.untilChat()
	h.ask("pricing floor")
	h.keys("ctrl+g", "down", "enter")
	h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
	if got := h.app.recall.asked; len(got) != 1 || got[0] != "pricing floor" {
		t.Fatalf("asked %q", got)
	}
	if h.app.recall.at != -1 || h.app.input.Value() != "" {
		t.Fatalf("the recall place survived: at %d, value %q", h.app.recall.at, h.app.input.Value())
	}
}

// A draft that fits at a wide terminal is restored exactly after the terminal
// narrows: the content bound guards typing and pasting, not a recall.
func TestRecallRestoresALongDraftAfterTheTerminalNarrows(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 30)
	h.untilChat()
	h.ask("q")
	h.screen()

	var b strings.Builder
	for range 227 {
		b.WriteString("b\n")
	}
	for i := range 23 {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strings.Repeat("a", 60))
	}
	draft := b.String()
	h.send(tea.PasteMsg{Content: draft})
	if got := h.app.input.Value(); got != draft {
		t.Fatalf("the paste was cut at 80 columns: %d of %d runes", len([]rune(got)), len([]rune(draft)))
	}
	h.send(tea.WindowSizeMsg{Width: 40, Height: 24})
	h.screen()
	h.keys("up")
	if got := h.app.input.Value(); got != "q" {
		t.Fatalf("up: %q", got)
	}
	h.keys("down")
	if got := h.app.input.Value(); got != draft {
		t.Fatalf("the restore cut the draft: %d of %d runes", len([]rune(got)), len([]rune(draft)))
	}
}

// Task 3.1: while an answer is being written the row under the input says so
// and names ctrl+c; ctrl+c stops the answer without quitting, and the line
// clears.
func TestWaitingLine(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(80, 24)
	h.untilChat()
	if strings.Contains(h.screen(), waitingLine) {
		t.Fatal("the waiting line is shown before a question")
	}

	h.typeText("what did we decide about pricing")
	h.keys("enter")
	// From the moment the question is sent, through the search.
	if p := panelOf(t, h.screen()); !isWaitingHint(p.hint) {
		t.Fatalf("hint row %q", p.hint)
	}
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	p := panelOf(t, h.screen())
	if !isWaitingHint(p.hint) || !strings.Contains(p.hint, "ctrl+c") {
		t.Fatalf("hint row %q", p.hint)
	}
	// It is the row under the input, and it stays while text is typed.
	h.typeText("next")
	if p := panelOf(t, h.screen()); !isWaitingHint(p.hint) || p.field[0] != "  > next" {
		t.Fatalf("while typing: field %q hint %q", p.field, p.hint)
	}

	h.keys("ctrl+c")
	if h.quit {
		t.Fatal("ctrl+c quit instead of stopping the answer")
	}
	if h.app.asking || h.app.focus != focusInput || !h.app.input.Focused() {
		t.Fatalf("after ctrl+c: asking=%v focus=%v", h.app.asking, h.app.focus)
	}
	h.settle()
	screen := h.screen()
	if strings.Contains(screen, waitingLine) {
		t.Fatalf("the waiting line did not clear:\n%s", screen)
	}
	if !strings.Contains(screen, "Stopped. The text above is partial.") || strings.Contains(screen, "never") {
		t.Fatalf("the answer was not stopped:\n%s", screen)
	}
	if v := h.app.input.Value(); v != "next" {
		t.Fatalf("the field holds %q", v)
	}

	// An answer that finishes on its own clears it too.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 0 })
	h.keys("ctrl+u")
	h.ask("rollback of a deploy")
	if strings.Contains(h.screen(), waitingLine) {
		t.Fatal("the waiting line is shown after the answer")
	}
	checkWidth(t, h.screen(), 80)
}

// The waiting line is cut to a narrow terminal like the other rows.
func TestWaitingLineOnANarrowTerminal(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(40, 12)
	h.untilChat()
	h.typeText("what did we decide about pricing")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	screen := h.screen()
	checkWidth(t, screen, 40)
	if p := panelOf(t, screen); !isWaitingHint(p.hint) || !strings.Contains(p.hint, "ctrl+c stops it") {
		t.Fatalf("hint row %q", p.hint)
	}
	h.keys("ctrl+c")
}

// Task 3.2: the filter line, the field, the hint row, and the status line
// start at the same column, no row is wider than the terminal, and one rule
// separates the transcript from the input.
func TestPanelRowsAreAligned(t *testing.T) {
	for _, width := range []int{40, 80, 100, 137} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			w, _ := localWorld(t)
			h := w.start(width, 30)
			h.untilChat()
			check := func(what string, filter bool) {
				t.Helper()
				screen := h.screen()
				checkWidth(t, screen, width)
				p := panelOf(t, screen)
				if p.rules != 1 {
					t.Errorf("%s: %d rules", what, p.rules)
				}
				rows := map[string]string{"field": p.field[0], "hint": p.hint, "status": p.status}
				if filter {
					rows["filter"] = p.filter
					if p.filter == "" {
						t.Errorf("%s: no filter line above the rule:\n%s", what, screen)
					}
				} else if p.filter != "" {
					t.Errorf("%s: a filter line: %q", what, p.filter)
				}
				for name, row := range rows {
					if !strings.HasPrefix(row, panelIndent) || strings.HasPrefix(row, panelIndent+" ") {
						t.Errorf("%s: the %s row does not start at column %d: %q", what, name, len(panelIndent), row)
					}
				}
				// Rows of the field below the first hang under its text.
				for _, row := range p.field[1:] {
					if row != "" && !strings.HasPrefix(row, panelIndent+"  ") {
						t.Errorf("%s: a field row starts left of the text: %q", what, row)
					}
				}
				if n := strings.Count(screen, "\n") + 1; n != 30 {
					t.Errorf("%s: the screen has %d rows", what, n)
				}
			}
			check("empty", false)
			h.ask("what did we decide about pricing")
			check("an answer", false)
			h.ask("kind:md what did we decide about pricing")
			check("a filter", true)
			h.typeText(sentence(8))
			h.keys("ctrl+j")
			h.typeText("a second line")
			check("a question on several rows", true)
			h.keys("tab")
			check("the transcript focused", true)
			h.keys("y")
			h.until("the copy", func() bool { return h.app.flash != "" })
			check("a flash", true)
		})
	}
}

// What reaches the field is cleaned, however it arrives: nothing the screen
// would not draw is kept, so the question sent is the question shown.
func TestFieldHoldsOnlyWhatIsShown(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()

	const hostile = "a\x1b]0;title\x07b\x1b[2Jc\u202ed\u2066e\U000E0041f\ufeffg\x00h\u200fi\x9bj\r\nk\tl\u2028m"
	clean := func(what string) {
		t.Helper()
		v := h.app.input.Value()
		if safetext.Display(v) != v {
			t.Errorf("%s: the field holds text the screen would not draw: %q", what, v)
		}
		for _, r := range v {
			if (r < 0x20 && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				t.Errorf("%s: the field holds the control character %U: %q", what, r, v)
			}
		}
		raw := h.raw()
		for _, bad := range []string{"\x1b]", "\x1b[2J", "\x07", "\u202e", "\u2066", "\U000E0041", "\r"} {
			if strings.Contains(raw, bad) {
				t.Errorf("%s: the screen carries %q", what, bad)
			}
		}
		if n := strings.Count(raw, "\n") + 1; n != 24 {
			t.Errorf("%s: the screen has %d rows", what, n)
		}
		checkWidth(t, h.screen(), 80)
	}

	h.send(tea.PasteMsg{Content: hostile})
	clean("a paste")
	if v := h.app.input.Value(); v != "a]0;titleb[2Jcdefghij\nk    l\nm" {
		t.Errorf("the paste became %q", v)
	}
	h.keys("ctrl+u", "backspace", "ctrl+u", "backspace", "ctrl+u")

	// The same text as key presses, one character each.
	for _, r := range hostile {
		h.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	clean("typed")
	h.send(tea.KeyPressMsg{Code: 'x', Text: hostile})
	clean("a key with text")

	// It is sent, recalled, and shown as the field held it.
	q := strings.TrimSpace(h.app.input.Value())
	h.keys("enter")
	h.until("the answer", func() bool { return !h.app.asking })
	if got := h.lastExchange().question; got != q {
		t.Errorf("asked %q, the field held %q", got, q)
	}
	h.keys("up")
	if v := h.app.input.Value(); v != q {
		t.Errorf("recalled %q, asked %q", v, q)
	}
	clean("recalled")
}

// The character limit holds for every way text gets in, and a line break is a
// character: the field cannot be grown without bound.
func TestFieldLimit(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()

	h.send(tea.PasteMsg{Content: strings.Repeat("abcd ", 5000)})
	if n := h.app.input.Length(); n != inputLimit {
		t.Fatalf("after a long paste the field holds %d characters", n)
	}
	for range 50 {
		h.keys("ctrl+j", "alt+enter")
	}
	h.typeText("more")
	h.send(tea.PasteMsg{Content: "\n\n\nmore\n"})
	if n := h.app.input.Length(); n != inputLimit {
		t.Fatalf("past the limit the field holds %d characters", n)
	}

	// Line breaks alone stop at the row bound, and are not a question.
	h.app.input.Reset()
	for range inputMaxLines + 100 {
		h.keys("ctrl+j")
	}
	if n := h.app.input.LineCount(); n != inputMaxLines {
		t.Fatalf("the field holds %d lines", n)
	}
	screen := h.screen()
	if n := strings.Count(screen, "\n") + 1; n != 24 {
		t.Fatalf("the screen has %d rows", n)
	}
	if p := panelOf(t, screen); len(p.field) != inputMaxRows {
		t.Fatalf("the field takes %d rows", len(p.field))
	}
	h.keys("enter")
	if h.app.asking || len(h.app.recall.asked) != 0 {
		t.Fatal("line breaks alone were sent as a question")
	}

	// A paste of many lines is cut to the limit, lines included.
	h.app.input.Reset()
	h.send(tea.PasteMsg{Content: strings.Repeat("x\n", 20000)})
	if n, lines := h.app.input.Length(), h.app.input.LineCount(); n > inputLimit || lines != inputMaxLines {
		t.Fatalf("a paste of lines left %d characters on %d lines", n, lines)
	}
	h.keys("enter")
	h.until("the answer", func() bool { return !h.app.asking })
	for _, q := range h.app.recall.asked {
		if n := len([]rune(q)); n > inputLimit {
			t.Fatalf("the recall holds a question of %d characters", n)
		}
	}
}

// Random keys, pastes, and resizes never break the panel: the screen has the
// terminal's rows, no row is wider than it, the field holds only what the
// screen draws and no more than its limits, and the recall stays bounded.
func TestFieldSurvivesRandomInput(t *testing.T) {
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	h.ask("what did we decide about pricing")

	rng := rand.New(rand.NewPCG(7, 11))
	names := []string{"up", "down", "left", "right", "home", "end", "backspace", "pgup", "pgdown",
		"alt+enter", "ctrl+j", "ctrl+p", "ctrl+n", "ctrl+w", "ctrl+u", "ctrl+k", "ctrl+a", "ctrl+e", "ctrl+d", "ctrl+t",
		"alt+b", "alt+f", "alt+d", "alt+c", "alt+u", "alt+l", "alt+backspace", "space", "esc", "enter"}
	pieces := []string{"pricing ", "価格", "👩‍👩‍👧‍👦", "e\u0301", "\x1b[2J", "\u202e", "\r\n", "\n", "\t", "\u2028", "\x00", "\x9b31m",
		strings.Repeat("z", 90), `folder:"a`, "\U000E0041", "\xff", strings.Repeat("q\n", 8)}
	w0, h0 := 80, 24
	for i := range 250 {
		switch n := rng.IntN(100); {
		case n < 55:
			h.send(key(names[rng.IntN(len(names))]))
		case n < 80:
			p := pieces[rng.IntN(len(pieces))]
			h.send(tea.KeyPressMsg{Code: []rune(p)[0], Text: p})
		case n < 95:
			var b strings.Builder
			for range rng.IntN(6) + 1 {
				b.WriteString(pieces[rng.IntN(len(pieces))])
			}
			h.send(tea.PasteMsg{Content: b.String()})
		default:
			w0, h0 = 40+rng.IntN(100), 10+rng.IntN(40)
			h.send(tea.WindowSizeMsg{Width: w0, Height: h0})
		}
		if h.app.screen != scrChat {
			t.Fatalf("step %d left the chat for screen %v", i, h.app.screen)
		}
		v := h.app.input.Value()
		if safetext.Display(v) != v || strings.ContainsAny(v, "\x1b\r\t\x00") {
			t.Fatalf("step %d: the field holds %q", i, v)
		}
		if n := h.app.input.Length(); n > inputLimit {
			t.Fatalf("step %d: the field holds %d characters", i, n)
		}
		if n := len(h.app.recall.asked); n > recallLimit {
			t.Fatalf("step %d: the recall holds %d questions", i, n)
		}
		if i%7 != 0 {
			continue
		}
		raw := h.raw()
		screen := plain(raw)
		if n := strings.Count(screen, "\n") + 1; n != h0 {
			t.Fatalf("step %d: %d rows on a terminal of %d:\n%s", i, n, h0, screen)
		}
		for _, l := range strings.Split(screen, "\n") {
			if width(l) > w0 {
				t.Fatalf("step %d: a row of %d columns on a terminal of %d: %q", i, width(l), w0, l)
			}
		}
		if strings.ContainsAny(strings.ReplaceAll(raw, "\x1b[", ""), "\x1b\r\x00\u202e") {
			t.Fatalf("step %d: the screen carries a control character", i)
		}
		p := panelOf(t, screen)
		if p.rules != 1 || len(p.field) < 1 || len(p.field) > inputMaxRows || len(p.transcript) < 1 {
			t.Fatalf("step %d: %d rules, field %d rows, transcript %d rows:\n%s", i, p.rules, len(p.field), len(p.transcript), screen)
		}
	}
	// The answers in flight end. The field is emptied first: every key left
	// a cursor blink queued, and each is cheap on an empty field.
	h.app.input.Reset()
	h.until("the last answer", func() bool { return !h.app.asking })
}
