package tui

import (
	"time"

	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"idxr/internal/config"
)

// The real ticker is off in these tests (see newWorld): a frame is drawn by
// sending the tick the program is waiting for, so no assertion depends on a
// clock.

// frame sends the tick the program is waiting for, and reports whether there
// was one.
func (h *harness) frame() bool {
	h.t.Helper()
	if !h.app.mo.ticking {
		return false
	}
	h.send(motionTickMsg{gen: h.app.mo.gen, frame: h.app.mo.frame})
	return true
}

// frames draws frames until nothing moves. An animation that does not end
// fails the test.
func (h *harness) frames() {
	h.t.Helper()
	for i := 0; h.frame(); i++ {
		if i == 50 {
			h.t.Fatalf("the motion does not end: %+v", h.app.mo)
		}
	}
}

// askWatching asks a question and returns as soon as the answer ends, leaving
// the animation for the test to drive. An ordinary ask settles first.
func (h *harness) askWatching(question string) *exchange {
	h.t.Helper()
	h.typeText(question)
	h.keys("enter")
	h.until("the answer to "+question, func() bool { return !h.app.asking })
	return h.app.tr.items[len(h.app.tr.items)-1]
}

// isWaitingHint reports whether a hint row is the waiting line with an
// indicator at its start. On a narrow terminal the sentence may be cut.
func isWaitingHint(hint string) bool {
	for _, f := range waitFrames {
		if rest, ok := strings.CutPrefix(hint, panelIndent+f); ok {
			return rest == waitingLine || rest == waitingShort
		}
	}
	return false
}

// setMotion writes tui.motion into the world's configuration; "" removes
// the section.
func (w *world) setMotion(level string) {
	w.t.Helper()
	cfg, _, err := config.Load(w.cfgPath)
	if err != nil {
		w.t.Fatal(err)
	}
	cfg.TUI = nil
	if level != "" {
		cfg.TUI = &config.TUI{Motion: level}
	}
	if err := config.Save(w.cfgPath, cfg); err != nil {
		w.t.Fatal(err)
	}
}

// waitingChat is a chat at the given level whose answer blocks after two
// tokens, so the waiting line stays.
func waitingChat(t *testing.T, level string, width, height int) (*world, *harness) {
	t.Helper()
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	w.setMotion(level)
	h := w.start(width, height)
	h.untilChat()
	h.typeText("what did we decide about pricing")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	return w, h
}

// motionChat is a chat at the given level with three answers, taller than
// its window.
func motionChat(t *testing.T, level string, width, height int) (*world, *harness) {
	t.Helper()
	w, _ := localWorld(t)
	w.setMotion(level)
	h := w.start(width, height)
	h.untilChat()
	for _, q := range []string{"what did we decide about pricing", "rollback of a deploy", "what did we decide about pricing tiers"} {
		h.ask(q)
		h.frames()
	}
	return w, h
}

// questionLine returns the raw screen line of the newest question with that
// text.
func questionLine(t *testing.T, raw, question string) string {
	t.Helper()
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := lines[i]; strings.HasSuffix(strings.TrimRight(stripANSI(l), " "), markerGlyph+" "+question) {
			return l
		}
	}
	t.Fatalf("no line for %q in:\n%s", question, plain(raw))
	return ""
}

// --- 2.1 the ticker ---

// An idle screen schedules nothing: a resize or a key returns no tick.
func TestMotionIdleSchedulesNothing(t *testing.T) {
	w, h := motionChat(t, config.MotionFull, 80, 24)
	if h.app.mo.ticking || h.app.mo.moving() {
		t.Fatalf("the screen is still and motion runs: %+v", h.app.mo)
	}
	before := w.ticks.Load()
	if _, cmd := h.app.Update(tea.WindowSizeMsg{Width: 90, Height: 30}); cmd != nil {
		t.Fatal("a resize on a still screen returned a command")
	}
	h.typeText("typing")
	h.keys("left", "right", "tab", "j", "k", "esc")
	h.settle()
	if n := w.ticks.Load(); n != before || h.app.mo.ticking {
		t.Fatalf("a still screen scheduled %d frames", n-before)
	}
}

// A tick of an older generation, or one that was not asked for, changes
// nothing.
func TestMotionStaleTickChangesNothing(t *testing.T) {
	_, h := waitingChat(t, config.MotionFull, 80, 24)
	mo, screen := h.app.mo, h.raw()
	for _, msg := range []motionTickMsg{
		{gen: mo.gen - 1, frame: mo.frame},
		{gen: mo.gen + 1, frame: mo.frame},
		{gen: mo.gen, frame: mo.frame + 1},
	} {
		_, cmd := h.app.Update(msg)
		if cmd != nil || h.app.mo != mo || h.raw() != screen {
			t.Fatalf("the stale tick %+v changed the motion: %+v, %+v", msg, mo, h.app.mo)
		}
	}
	h.keys("ctrl+c")
}

// The waiting indicator ends with the answer, and the generation moves on,
// so a tick in flight is ignored. With subtle motion no frame follows the
// end of the answer.
func TestMotionEndsWithTheAnswer(t *testing.T) {
	for _, level := range []string{config.MotionSubtle, config.MotionFull} {
		t.Run(level, func(t *testing.T) {
			w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
			srv.BlockAfter, srv.Release = 2, make(chan struct{})
			w.setMotion(level)
			h := w.start(80, 24)
			h.untilChat()
			h.typeText("what did we decide about pricing")
			h.keys("enter")
			h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
			if !h.app.mo.waiting || !h.app.mo.ticking {
				t.Fatalf("the indicator does not move: %+v", h.app.mo)
			}
			inFlight := motionTickMsg{gen: h.app.mo.gen, frame: h.app.mo.frame}
			close(srv.Release)
			h.until("the answer", func() bool { return !h.app.asking })
			if h.app.mo.waiting {
				t.Fatal("the indicator runs after the answer")
			}
			if _, cmd := h.app.Update(inFlight); cmd != nil {
				t.Fatal("a tick of the answer's indicator scheduled another")
			}
			switch level {
			case config.MotionSubtle:
				if h.app.mo.ticking || h.app.mo.moving() {
					t.Fatalf("a frame follows the end of the answer: %+v", h.app.mo)
				}
			default:
				// The marker of the new answer fades, and then the
				// ticker stops.
				if h.app.mo.fadeEx == nil {
					t.Fatal("the new answer is not marked")
				}
				n := 0
				for h.frame() {
					n++
				}
				if n != fadeFrames-1 || h.app.mo.moving() {
					t.Fatalf("the fade took %d frames: %+v", n, h.app.mo)
				}
			}
			before := w.ticks.Load()
			h.settle()
			if w.ticks.Load() != before {
				t.Fatal("frames were scheduled after the motion ended")
			}
		})
	}
}

// Stopping an answer stops the motion at once: the indicator, and no fade.
func TestMotionStopsWhenTheAnswerIsStopped(t *testing.T) {
	w, h := waitingChat(t, config.MotionFull, 80, 24)
	h.frame()
	h.keys("ctrl+c")
	if h.app.asking || h.app.mo.moving() || h.app.mo.ticking {
		t.Fatalf("after ctrl+c: %+v", h.app.mo)
	}
	before := w.ticks.Load()
	h.settle()
	if w.ticks.Load() != before {
		t.Fatal("frames were scheduled after the answer was stopped")
	}
}

// A new question ends the last answer's fade and starts the indicator.
func TestMotionStopsWhenAQuestionStarts(t *testing.T) {
	_, h := motionChat(t, config.MotionFull, 80, 24)
	h.askWatching("rollback of a deploy")
	if h.app.mo.fadeEx == nil {
		t.Fatal("the answer is not marked")
	}
	old := h.app.mo.fadeEx
	gen := h.app.mo.gen
	_ = h.app.ask("what did we decide about pricing")
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24}) // an update, which brings the motion in step
	if h.app.mo.fadeEx == old || h.app.mo.gen == gen || !h.app.mo.waiting {
		t.Fatalf("after a new question: %+v", h.app.mo)
	}
	h.keys("ctrl+c")
}

// A change of level stops the running motion at its next frame.
func TestMotionStopsWhenTheLevelChanges(t *testing.T) {
	_, h := waitingChat(t, config.MotionFull, 80, 24)
	h.app.cfg.TUI = &config.TUI{Motion: config.MotionOff}
	h.frame()
	if h.app.mo.moving() || h.app.mo.ticking {
		t.Fatalf("the motion runs at another level: %+v", h.app.mo)
	}
	if p := panelOf(t, h.screen()); p.hint != panelIndent+waitingLine {
		t.Fatalf("hint row %q", p.hint)
	}
	h.keys("ctrl+c")
}

// --- 2.2 colour ---

// A terminal without colour loses the fade, not the indicator.
func TestMotionWithoutColour(t *testing.T) {
	for _, p := range []colorprofile.Profile{colorprofile.ASCII, colorprofile.NoTTY} {
		t.Run(p.String(), func(t *testing.T) {
			w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
			srv.BlockAfter, srv.Release = 2, make(chan struct{})
			h := w.start(80, 24)
			h.untilChat()
			h.send(tea.ColorProfileMsg{Profile: p})
			if !h.app.noColor {
				t.Fatal("the profile was not recorded")
			}
			h.typeText("what did we decide about pricing")
			h.keys("enter")
			h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
			first := panelOf(t, h.screen()).hint
			h.frame()
			if second := panelOf(t, h.screen()).hint; second == first || !isWaitingHint(second) {
				t.Fatalf("the indicator does not move: %q, %q", first, second)
			}
			close(srv.Release)
			h.until("the answer", func() bool { return !h.app.asking })
			if h.app.mo.fadeEx != nil || h.app.mo.ticking {
				t.Fatalf("the marker fades without colour: %+v", h.app.mo)
			}
			line := questionLine(t, h.raw(), "what did we decide about pricing")
			if !strings.HasPrefix(line, h.app.th.marker.Render(markerGlyph)) {
				t.Fatalf("the marker is not normal: %q", line)
			}
		})
	}
	// A colour profile ends a fade that is under way, and one with colour
	// keeps the fade.
	_, h := motionChat(t, config.MotionFull, 80, 24)
	h.send(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
	h.askWatching("rollback of a deploy")
	if h.app.noColor || h.app.mo.fadeEx == nil {
		t.Fatal("a colour terminal lost the fade")
	}
	h.send(tea.ColorProfileMsg{Profile: colorprofile.ASCII})
	if h.app.mo.fadeEx != nil || h.app.mo.ticking {
		t.Fatalf("the fade continues without colour: %+v", h.app.mo)
	}
}

// --- 3.1 the waiting indicator ---

func TestWaitingIndicatorFrames(t *testing.T) {
	for _, level := range []string{"", config.MotionFull, config.MotionSubtle} {
		t.Run("level "+level, func(t *testing.T) {
			_, h := waitingChat(t, level, 80, 24)
			for i := 0; i < 2*len(waitFrames); i++ {
				want := panelIndent + waitFrames[i%len(waitFrames)] + waitingLine
				if p := panelOf(t, h.screen()); p.hint != want {
					t.Fatalf("frame %d: %q, want %q", i, p.hint, want)
				}
				if !h.frame() {
					t.Fatalf("frame %d: no next frame is scheduled", i)
				}
			}
			h.keys("ctrl+c")
		})
	}
}

// With motion off the waiting line is the sentence alone, the same on every
// frame, and nothing is scheduled.
func TestWaitingLineStillWithMotionOff(t *testing.T) {
	w, h := waitingChat(t, config.MotionOff, 80, 24)
	if h.app.mo.ticking || h.app.mo.moving() || w.ticks.Load() != 0 {
		t.Fatalf("motion runs with off: %+v, %d frames", h.app.mo, w.ticks.Load())
	}
	screen := h.raw()
	if p := panelOf(t, h.screen()); p.hint != panelIndent+waitingLine {
		t.Fatalf("hint row %q", p.hint)
	}
	h.send(motionTickMsg{gen: h.app.mo.gen, frame: h.app.mo.frame})
	if h.raw() != screen {
		t.Fatal("a frame changed the screen with motion off")
	}
	h.keys("ctrl+c")
}

// At 40 columns the row is one row, no wider than the terminal, and the
// indicator is visible in every frame.
func TestWaitingIndicatorOnANarrowTerminal(t *testing.T) {
	_, h := waitingChat(t, config.MotionFull, 40, 12)
	for i := range waitFrames {
		screen := h.screen()
		checkWidth(t, screen, 40)
		if n := strings.Count(screen, "\n") + 1; n != 12 {
			t.Fatalf("frame %d: %d lines", i, n)
		}
		p := panelOf(t, screen)
		if !strings.HasPrefix(p.hint, panelIndent+strings.TrimRight(waitFrames[i], " ")) || !isWaitingHint(p.hint) {
			t.Fatalf("frame %d: %q", i, p.hint)
		}
		h.frame()
	}
	h.keys("ctrl+c")
}

// --- 4.1 the marker ---

func TestMarkerFades(t *testing.T) {
	_, h := motionChat(t, config.MotionFull, 80, 40)
	h.askWatching("rollback of a deploy")
	ex := h.app.mo.fadeEx
	if ex == nil || ex != h.app.tr.items[len(h.app.tr.items)-1] {
		t.Fatal("the newest answer is not the one marked")
	}
	f := h.app.frame()
	f.fade = nil
	count := len(ex.lines(f.w, true, f.focused, f.th, f.md))
	text := h.screen()
	var marks []string
	firstScreen := h.raw()
	for {
		raw := h.raw()
		line := questionLine(t, raw, "rollback of a deploy")
		marks = append(marks, line)
		if plain(raw) != text {
			t.Fatalf("frame %d changed the text of the screen:\n%s\n---\n%s", len(marks), plain(raw), text)
		}
		if n := len(ex.lines(f.w, true, f.focused, f.th, f.md)); n != count {
			t.Fatalf("frame %d: the exchange takes %d lines, not %d", len(marks), n, count)
		}
		if !h.frame() {
			break
		}
	}
	if len(marks) != fadeFrames {
		t.Fatalf("%d frames", len(marks))
	}
	th := h.app.th
	if !strings.HasPrefix(marks[0], th.fade[0].Render(markerGlyph)) {
		t.Fatalf("the first frame is not the accent: %q", marks[0])
	}
	if !strings.HasPrefix(marks[len(marks)-1], th.marker.Render(markerGlyph)) {
		t.Fatalf("the last frame is not the normal colour: %q", marks[len(marks)-1])
	}
	if th.fade[0].Render(markerGlyph) != th.accent.Render(markerGlyph) ||
		th.fade[fadeFrames-1].Render(markerGlyph) != th.marker.Render(markerGlyph) ||
		th.marker.Render(markerGlyph) == th.accent.Render(markerGlyph) {
		t.Fatal("the fade does not run from the accent to the marker's colour")
	}
	// The last frame is the still frame.
	still := h.raw()
	h.app.stopMotion()
	if h.raw() != still {
		t.Fatal("the last frame differs from the still screen")
	}
	// Only the newest marker fades: the older ones are normal throughout.
	if l := questionLine(t, firstScreen, "what did we decide about pricing tiers"); !strings.HasPrefix(l, th.marker.Render(markerGlyph)) {
		t.Fatalf("an older marker fades: %q", l)
	}
	// The cached lines keep the normal marker.
	if !strings.HasPrefix(ex.cache.lines[0], th.marker.Render(markerGlyph)) {
		t.Fatalf("the cache holds a faded marker: %q", ex.cache.lines[0])
	}
}

// With subtle or off motion the marker is normal on its first frame.
func TestMarkerDoesNotFadeBelowFull(t *testing.T) {
	for _, level := range []string{config.MotionSubtle, config.MotionOff} {
		t.Run(level, func(t *testing.T) {
			_, h := motionChat(t, level, 80, 40)
			h.ask("rollback of a deploy")
			if h.app.mo.fadeEx != nil || h.app.mo.ticking {
				t.Fatalf("%+v", h.app.mo)
			}
			line := questionLine(t, h.raw(), "rollback of a deploy")
			if !strings.HasPrefix(line, h.app.th.marker.Render(markerGlyph)) {
				t.Fatalf("%q", line)
			}
		})
	}
}

// fadedLine changes nothing it does not recognise.
func TestFadedLineKeepsOtherLines(t *testing.T) {
	th := newTheme(true)
	for _, l := range []string{"", "plain", th.accent.Render("x"), th.marker.Render("x")} {
		if got := fadedLine(l, 0, th); got != l {
			t.Errorf("%q became %q", l, got)
		}
	}
	line := th.marker.Render(markerGlyph) + " " + th.title.Render("q")
	for _, step := range []int{-1, fadeFrames} {
		if got := fadedLine(line, step, th); got != line {
			t.Errorf("step %d: %q", step, got)
		}
	}
	if got := fadedLine(line, 0, th); got != th.fade[0].Render(markerGlyph)+" "+th.title.Render("q") {
		t.Errorf("%q", got)
	}
}

// --- 5.1 the page jump ---

func TestPageJumpMovesInSteps(t *testing.T) {
	_, h := motionChat(t, config.MotionFull, 80, 24)
	h.screen()
	start := h.app.tr.top
	h.keys("pgup")
	if h.app.tr.top != start || !h.app.mo.ticking {
		t.Fatal("the jump did not wait for its first frame")
	}
	var seen []anchor
	for h.frame() {
		seen = append(seen, h.app.tr.top)
	}
	if len(seen) != pageSteps {
		t.Fatalf("%d steps: %v", len(seen), seen)
	}
	final := seen[len(seen)-1]
	if seen[0] == start || seen[0] == final {
		t.Fatalf("no intermediate position: %v from %v", seen, start)
	}

	// The same jumps made directly end at the same place: one, two in a
	// row, and down to the bottom again.
	_, off := motionChat(t, config.MotionOff, 80, 24)
	off.screen()
	if off.app.tr.top != start {
		t.Fatalf("the two transcripts differ: %v %v", off.app.tr.top, start)
	}
	off.keys("pgup")
	if off.app.mo.ticking || off.app.tr.top != final {
		t.Fatalf("direct %v, animated %v", off.app.tr.top, final)
	}
	h.keys("pgup")
	h.frame()
	h.keys("pgup") // a new jump finishes the one under way
	h.frames()
	off.keys("pgup", "pgup")
	// The transcripts are compared, not the whole screens: the status line
	// names each world's folder.
	if a, b := panelOf(t, h.screen()).transcript, panelOf(t, off.screen()).transcript; h.app.tr.top != off.app.tr.top ||
		strings.Join(a, "\n") != strings.Join(b, "\n") {
		t.Fatalf("two jumps: animated %v, direct %v", h.app.tr.top, off.app.tr.top)
	}
	for range 6 {
		h.keys("pgdown")
		h.frames()
		off.keys("pgdown")
		if h.app.tr.top != off.app.tr.top || h.app.tr.follow != off.app.tr.follow {
			t.Fatalf("down: animated %v %v, direct %v %v", h.app.tr.top, h.app.tr.follow, off.app.tr.top, off.app.tr.follow)
		}
	}
	if !h.app.tr.follow {
		t.Fatal("paging down did not reach the bottom")
	}
}

// A key that reveals an answer during a jump finishes the jump first, so the
// remaining steps cannot scroll the revealed answer away.
func TestPageJumpThenReveal(t *testing.T) {
	_, h := motionChat(t, config.MotionFull, 80, 24)
	_, off := motionChat(t, config.MotionOff, 80, 24)
	for _, x := range []*harness{h, off} {
		x.screen()
		x.keys("pgup", "tab")
		x.frames()
	}
	if h.app.tr.top != off.app.tr.top || h.app.tr.selected != off.app.tr.selected {
		t.Fatalf("animated %v, direct %v", h.app.tr.top, off.app.tr.top)
	}
	h.keys("pgup", "[")
	h.frames()
	off.keys("pgup", "[")
	if h.app.tr.top != off.app.tr.top {
		t.Fatalf("[: animated %v, direct %v", h.app.tr.top, off.app.tr.top)
	}
}

// With subtle motion the jump is direct.
func TestPageJumpIsDirectWithSubtle(t *testing.T) {
	_, h := motionChat(t, config.MotionSubtle, 80, 24)
	h.screen()
	start := h.app.tr.top
	h.keys("pgup")
	if h.app.tr.top == start || h.app.mo.ticking {
		t.Fatalf("the jump was not direct: %v", h.app.mo)
	}
}

// --- 6.1 screen changes ---

// Opening the source view during an animation stops it: the jump ends where
// it was going, and the frame that was due draws nothing there.
func TestMotionStopsWhenTheSourceViewOpens(t *testing.T) {
	_, h := motionChat(t, config.MotionFull, 80, 24)
	h.keys("tab")
	h.screen()
	h.keys("pgup")
	due := motionTickMsg{gen: h.app.mo.gen, frame: h.app.mo.frame}
	h.keys("enter")
	if h.app.screen != scrSource {
		t.Fatal("the source view did not open")
	}
	if h.app.mo.moving() || h.app.mo.ticking || h.app.mo.gen == due.gen {
		t.Fatalf("the motion runs on the source view: %+v", h.app.mo)
	}
	h.settle()
	view := h.raw()
	if _, cmd := h.app.Update(due); cmd != nil || h.raw() != view {
		t.Fatal("a frame was drawn on the source view")
	}
	// Back in the chat, nothing moves until something starts.
	h.keys("esc")
	if h.app.screen != scrChat || h.app.mo.ticking {
		t.Fatalf("%v %+v", h.app.screen, h.app.mo)
	}
}

// Opening the workspaces, which stops the answer, and quitting stop the
// motion as well.
func TestMotionStopsOnOtherScreens(t *testing.T) {
	_, h := waitingChat(t, config.MotionFull, 80, 24)
	due := motionTickMsg{gen: h.app.mo.gen, frame: h.app.mo.frame}
	h.keys(workspaceKey)
	if h.app.screen != scrWorkspaces {
		t.Fatalf("screen %v", h.app.screen)
	}
	if h.app.mo.moving() || h.app.mo.ticking {
		t.Fatalf("the motion runs on the workspaces screen: %+v", h.app.mo)
	}
	if _, cmd := h.app.Update(due); cmd != nil {
		t.Fatal("a frame was scheduled on the workspaces screen")
	}

	_, h = motionChat(t, config.MotionFull, 80, 24)
	h.askWatching("rollback of a deploy")
	if !h.app.mo.ticking {
		t.Fatal("the marker does not fade")
	}
	h.keys("ctrl+c")
	h.settle()
	if !h.quit || h.app.mo.moving() || h.app.mo.ticking {
		t.Fatalf("after quit: %v %+v", h.quit, h.app.mo)
	}

	// The settings screen and indexing: a fade under way stops.
	for _, k := range []string{"ctrl+s", "ctrl+r"} {
		_, h = motionChat(t, config.MotionFull, 80, 24)
		h.askWatching("rollback of a deploy")
		h.keys(k)
		if h.app.screen == scrChat || h.app.mo.moving() || h.app.mo.ticking {
			t.Fatalf("%s: screen %v, %+v", k, h.app.screen, h.app.mo)
		}
	}
}

// --- 6.2 every frame within the panel ---

func TestMotionFramesStayInThePanel(t *testing.T) {
	for _, width := range []int{40, 80, 100} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			const height = 20
			check := func(h *harness, what string) {
				t.Helper()
				screen := h.screen()
				checkWidth(t, screen, width)
				if n := strings.Count(screen, "\n") + 1; n != height {
					t.Fatalf("%s: %d lines, not %d", what, n, height)
				}
			}
			_, h := waitingChat(t, config.MotionFull, width, height)
			for i := range 4 {
				check(h, fmt.Sprintf("waiting frame %d", i))
				h.frame()
			}
			h.keys("ctrl+c")

			_, h = motionChat(t, config.MotionFull, width, height)
			h.askWatching("rollback of a deploy")
			for i := 0; ; i++ {
				check(h, fmt.Sprintf("fade frame %d", i))
				if !h.frame() {
					break
				}
			}
			h.keys("pgup")
			for i := 0; ; i++ {
				check(h, fmt.Sprintf("page frame %d", i))
				if !h.frame() {
					break
				}
			}
		})
	}
}

// The real ticker, in the real program: the waiting indicator moves on its
// own while an answer is written, and the ticker stops with the answer.
func TestProgramWaitingIndicatorMoves(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	w.env.Tick = nil // the real ticker
	pr := w.run(80, 24)
	pr.wait("Ask about your notes")
	pr.send("what did we decide about pricing", "\r")
	pr.wait("Usage tiers")

	seen := map[string]bool{}
	deadline := time.Now().Add(10 * time.Second)
	for len(seen) < len(waitFrames) && time.Now().Before(deadline) {
		for _, l := range strings.Split(pr.screen(), "\n") {
			for _, f := range waitFrames {
				if strings.HasPrefix(l, panelIndent+f+waitingLine) {
					seen[f] = true
				}
			}
		}
	}
	if len(seen) != len(waitFrames) {
		t.Fatalf("the indicator showed %d of %d frames", len(seen), len(waitFrames))
	}
	pr.send("\x03") // ctrl+c stops the answer
	s := pr.wait("Stopped. The text above is partial.")
	if strings.Contains(s, waitingLine) {
		t.Fatalf("the waiting line stayed:\n%s", s)
	}
	pr.send("\x03")
	pr.exit()
}

// A tall answer that follows the bottom has its marker above the window: no
// fade is drawn and no frame is scheduled.
func TestATallAnswerAboveTheWindowDoesNotFade(t *testing.T) {
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = fmt.Sprintf("Line %d of the answer [1].\n", i)
	}
	w, _ := localWorld(t, lines...)
	w.setMotion(config.MotionFull)
	h := w.start(80, 24)
	h.untilChat()
	h.askWatching("what did we decide about pricing")
	if h.app.mo.fadeEx != nil || h.app.mo.ticking {
		t.Fatalf("the fade started above the window: %+v", h.app.mo)
	}
}

// A page jump the window cannot take moves directly and schedules nothing.
func TestPageJumpAtAnEdgeSchedulesNothing(t *testing.T) {
	w, h := motionChat(t, config.MotionFull, 80, 24)
	for range 40 {
		h.keys("pgup")
		h.frames()
	}
	before := w.ticks.Load()
	h.keys("pgup")
	if got := w.ticks.Load(); got != before || h.app.mo.ticking {
		t.Fatalf("a jump at the top scheduled %d frames", got-before)
	}
	for range 40 {
		h.keys("pgdown")
		h.frames()
	}
	before = w.ticks.Load()
	h.keys("pgdown")
	if got := w.ticks.Load(); got != before || h.app.mo.ticking {
		t.Fatalf("a jump at the bottom scheduled %d frames", got-before)
	}
}

// An ordinary ask leaves the model still, so a screen read after it is the
// settled one and not a fade frame.
func TestAskLeavesTheScreenStill(t *testing.T) {
	_, h := motionChat(t, config.MotionFull, 80, 40)
	h.ask("rollback of a deploy")
	if h.app.mo.moving() || h.app.mo.ticking {
		t.Fatalf("after ask: %+v", h.app.mo)
	}
	line := questionLine(t, h.raw(), "rollback of a deploy")
	if !strings.HasPrefix(line, h.app.th.marker.Render(markerGlyph)) {
		t.Fatalf("the marker is not normal: %q", line)
	}
}
