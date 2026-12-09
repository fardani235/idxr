package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"idxr/internal/config"
)

// Motion in the chat: the waiting indicator, the fade of the newest answer's
// marker, and the stepped page jump. One ticker drives all three, and it runs
// only while one of them moves: an idle screen schedules nothing.
//
// Every frame is a message. A tick carries the generation it was scheduled
// for; a tick of an older generation is ignored. The generation moves on each
// time a tick is scheduled and each time the motion stops, so a tick that
// was in flight when the answer ended, a question started, or the screen
// changed cannot draw.

// frameTime is the time between two frames: about twelve a second.
const frameTime = 80 * time.Millisecond

// fadeFrames is the number of frames the marker fade draws, the first in the
// accent colour and the last in the marker's normal colour.
const fadeFrames = 4

// pageSteps is the number of frames a page jump takes with full motion.
const pageSteps = 3

type motionLevel int

const (
	motionFull motionLevel = iota
	motionSubtle
	motionOff
)

// levelOf reads the motion level from the configuration.
func levelOf(cfg config.Config) motionLevel {
	switch cfg.Motion() {
	case config.MotionSubtle:
		return motionSubtle
	case config.MotionOff:
		return motionOff
	}
	return motionFull
}

// motionTickMsg is one frame.
type motionTickMsg struct {
	gen   int
	frame int
}

// waitFrames are the frames of the waiting indicator. They are padded to one
// width, so the sentence after them does not move.
var waitFrames = [...]string{"·   ", "··  ", "··· "}

// motion is what is animating.
type motion struct {
	gen   int
	frame int // frames drawn since the program started
	// ticking says a tick of generation gen is scheduled.
	ticking bool
	// level is the level the ticker was started under; a tick that finds
	// another level stops the motion.
	level motionLevel

	// waiting says the waiting indicator moves; wait is its frame.
	waiting bool
	wait    int
	// fadeEx is the exchange whose marker fades, and fade the frame of the
	// fade it is drawn at; nil when no marker fades.
	fadeEx *exchange
	fade   int
	// page is the number of lines a page jump still moves, negative
	// upwards, in steps more ticks.
	page  int
	steps int
}

func (m *motion) moving() bool { return m.waiting || m.fadeEx != nil || m.steps > 0 }

// motionLevel is the level the configuration asks for.
func (a *App) motionLevel() motionLevel { return levelOf(a.cfg) }

// tick schedules the next frame for the current generation.
func (a *App) tick() tea.Cmd {
	msg := motionTickMsg{gen: a.mo.gen, frame: a.mo.frame}
	fn := func(time.Time) tea.Msg { return msg }
	if a.env.Tick != nil {
		return a.env.Tick(frameTime, fn)
	}
	return tea.Tick(frameTime, fn)
}

// schedule starts the ticker when something moves and no tick is scheduled.
func (a *App) schedule() tea.Cmd {
	if a.mo.ticking || !a.mo.moving() {
		return nil
	}
	a.mo.gen++
	a.mo.ticking = true
	a.mo.level = a.motionLevel()
	return a.tick()
}

// stopMotion ends every animation and moves the generation on, so a tick in
// flight is ignored. A page jump that is under way is finished at once: the
// window ends where a direct jump would have put it.
func (a *App) stopMotion() {
	a.finishPage()
	a.mo.waiting, a.mo.wait = false, 0
	a.mo.fadeEx, a.mo.fade = nil, 0
	a.mo.gen++
	a.mo.ticking = false
}

// finishPage moves the rest of a page jump at once.
func (a *App) finishPage() {
	if a.mo.steps > 0 && a.mo.page != 0 {
		a.scroll(a.mo.page)
	}
	a.mo.page, a.mo.steps = 0, 0
}

// syncMotion runs after every update. It stops the motion outside the chat,
// keeps the waiting indicator in step with the answer, and starts or stops
// the ticker.
func (a *App) syncMotion() tea.Cmd {
	if a.screen != scrChat {
		if a.mo.moving() || a.mo.ticking {
			a.stopMotion()
		}
		return nil
	}
	want := a.asking && a.motionLevel() != motionOff
	switch {
	case want && !a.mo.waiting:
		a.mo.waiting, a.mo.wait = true, 0
	case !want && a.mo.waiting:
		// The answer ended or was stopped: the indicator's tick in flight
		// is made stale, and a fade that starts now gets a ticker of its
		// own.
		a.mo.waiting, a.mo.wait = false, 0
		a.mo.gen++
		a.mo.ticking = false
	}
	if a.mo.ticking && !a.mo.moving() {
		// Nothing moves any more: the scheduled tick is made stale.
		a.mo.gen++
		a.mo.ticking = false
	}
	return a.schedule()
}

// onTick draws the next frame and schedules another while anything moves.
func (a *App) onTick(msg motionTickMsg) tea.Cmd {
	if msg.gen != a.mo.gen || msg.frame != a.mo.frame || !a.mo.ticking {
		return nil // stale
	}
	a.mo.ticking = false
	if a.screen != scrChat || a.motionLevel() != a.mo.level {
		a.stopMotion()
		return nil
	}
	a.mo.frame++
	if a.mo.waiting {
		a.mo.wait = (a.mo.wait + 1) % len(waitFrames)
	}
	if a.mo.fadeEx != nil {
		a.mo.fade++
		if a.mo.fade >= fadeFrames-1 {
			// The last frame is the normal colour, which is how the
			// marker is drawn when nothing fades.
			a.mo.fadeEx, a.mo.fade = nil, 0
		} else if !a.tr.showsFirstLine(a.tr.indexOf(a.mo.fadeEx), a.frame()) {
			// The reader scrolled the marker out of the window: stop, so
			// the frames do not redraw a screen that cannot change.
			a.mo.fadeEx, a.mo.fade = nil, 0
		}
	}
	if a.mo.steps > 0 {
		step := a.mo.page / a.mo.steps
		if a.mo.steps == 1 {
			step = a.mo.page // the last step is exact
		}
		a.mo.page -= step
		a.mo.steps--
		if step != 0 {
			a.scroll(step)
		}
	}
	return a.schedule()
}

// pageJump moves the transcript by n lines: in steps with full motion, and at
// once otherwise. A jump that is under way is finished first, so the window
// ends where the same jumps made directly would put it.
func (a *App) pageJump(n int) {
	a.finishPage()
	if a.motionLevel() != motionFull || a.tr.atEdge(n) {
		a.scroll(n)
		return
	}
	a.mo.page, a.mo.steps = n, pageSteps
}

// startFade marks the newest answer: its marker is drawn in the accent
// colour and returns to its normal colour over the next frames. It is not
// started below full motion, on a terminal without colour, for a notice, or
// when the marker is above the window: an animation that cannot be seen
// would only repaint the same screen.
func (a *App) startFade(ex *exchange) {
	if a.motionLevel() != motionFull || a.noColor || ex == nil || ex.notice || ex.body == bodyNoRoom {
		return
	}
	if !a.tr.showsFirstLine(a.tr.indexOf(ex), a.frame()) {
		return
	}
	a.mo.fadeEx, a.mo.fade = ex, 0
}

// colorProfile records whether the terminal shows colour. Without colour the
// marker fade is not drawn, and a fade under way ends at once.
func (a *App) colorProfile(p colorprofile.Profile) {
	a.noColor = p == colorprofile.ASCII || p == colorprofile.NoTTY
	if a.noColor {
		a.mo.fadeEx, a.mo.fade = nil, 0
	}
}

// waitIndicator is the text at the start of the waiting line: a frame of the
// indicator, or nothing with motion off.
func (a *App) waitIndicator() string {
	if a.motionLevel() == motionOff {
		return ""
	}
	return waitFrames[a.mo.wait%len(waitFrames)]
}
