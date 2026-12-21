package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/ask"
	"idxr/internal/conversation"
	"idxr/internal/egress"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
)

// openChat shows the chat screen, moving any waiting notes into the event
// log.
func (a *App) openChat() tea.Cmd {
	a.screen = scrChat
	a.focus = focusInput
	a.refreshCounts()
	if len(a.pending) > 0 {
		a.addEvents(a.pending...)
		a.pending = nil
	}
	return a.input.Focus()
}

// transcriptHeight is the number of lines left for the transcript: the rule,
// the hints, and the status line take three, the question field its rows, and
// the filter line one more while a question carries filters. The transcript
// window is located by its top line, so when the field grows the window is
// cut from the bottom and what is at its top stays there.
func (a *App) transcriptHeight() int {
	if h := a.h - 3 - a.inputRows() - a.filterRows() - a.eventPanelHeight(); h > 1 {
		return h
	}
	return 1
}

// filterRows is the height of the filter line: one row while the question
// carries filters, and none otherwise.
func (a *App) filterRows() int {
	if a.filters.Empty() {
		return 0
	}
	return 1
}

// filterLine names the filters the question applied. The values were typed by
// the user and are escaped before they are shown.
func (a *App) filterLine() string {
	return a.th.dim.Render(fit(panelIndent+"filters: "+safetext.Line(search.FilterText(a.filters)), a.w))
}

// frame is the transcript's drawing area and styling. The width leaves one
// column for the scrollbar.
func (a *App) frame() frame {
	f := frame{w: max(1, a.w-1), h: a.transcriptHeight(), focused: a.focus == focusTranscript, th: a.th, md: a.md}
	if a.mo.fadeEx != nil {
		f.fade, f.fadeStep = a.mo.fadeEx, a.mo.fade
	}
	return f
}

func (a *App) scroll(n int) { a.tr.scroll(n, a.frame()) }

// withScrollbar pads each transcript row to the frame width and appends the
// scrollbar column.
func (a *App) withScrollbar(lines []string, f frame) []string {
	bars := a.scrollbar(f)
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = fit(line, f.w) + bars[i]
	}
	return out
}

// scrollBar is a scrollbar's thumb: its top row and length, both relative to
// the rows it covers. A zero thumb means the text fits.
type scrollBar struct {
	pos   int
	thumb int
}

// scrollbarState is the transcript's thumb. The total height is estimated from
// the visible items, so a very uneven transcript has a rough bar; it is an
// indicator, not a ruler.
func (a *App) scrollbarState(f frame) scrollBar {
	n := len(a.tr.items)
	if n == 0 {
		return scrollBar{}
	}
	a.tr.settle(f)
	visible, lines := 0, 0
	for i := a.tr.top.item; i < n && lines < f.h; i++ {
		lines += a.tr.height(i, f)
		visible++
	}
	if a.tr.top.item == 0 && lines <= f.h {
		return scrollBar{}
	}
	total := n
	if visible > 0 {
		total = n * max(1, lines/visible)
	}
	if total <= f.h {
		return scrollBar{}
	}
	thumb := max(1, f.h*f.h/total)
	if thumb > f.h {
		thumb = f.h
	}
	frac := float64(a.tr.top.item) / float64(n)
	if topH := a.tr.height(a.tr.top.item, f); topH > 0 {
		frac = (float64(a.tr.top.item) + float64(a.tr.top.line)/float64(topH)) / float64(n)
	}
	pos := int(frac * float64(f.h-thumb))
	if pos > f.h-thumb {
		pos = f.h - thumb
	}
	if pos < 0 {
		pos = 0
	}
	return scrollBar{pos, thumb}
}

// scrollbar is the right-hand column of the transcript: a thumb at the
// position of the window, or blank when the transcript fits.
func (a *App) scrollbar(f frame) []string {
	bars := make([]string, f.h)
	b := a.scrollbarState(f)
	for y := range bars {
		switch {
		case b.thumb == 0:
			bars[y] = " "
		case y >= b.pos && y < b.pos+b.thumb:
			bars[y] = a.th.accent.Render("█")
		default:
			bars[y] = a.th.dim.Render("│")
		}
	}
	return bars
}

// wheelLines is how far one turn of the mouse wheel moves a page.
const wheelLines = 3

// updateMouseWheel scrolls the page under the wheel. The wheel is not a key:
// it must not reach the input field, where up and down recall an earlier
// question.
func (a *App) updateMouseWheel(msg tea.MouseWheelMsg) tea.Cmd {
	var n int
	switch msg.Button {
	case tea.MouseWheelUp:
		n = -wheelLines
	case tea.MouseWheelDown:
		n = wheelLines
	default:
		return nil
	}
	switch a.screen {
	case scrChat:
		a.scroll(n)
	case scrSource:
		a.src.scroll(n)
	case scrContents:
		a.cm.scroll(n, a.contentsBody())
	case scrRelated:
		a.rel.scroll(n, a.relatedBody())
	}
	return nil
}

// mouseClick starts a scrollbar drag on the thumb, or moves a page when the
// track above or below it is clicked. A click elsewhere is ignored, except
// on the contents screen, where a click on a row selects and folds it, and
// on the related screen, where it selects the row.
func (a *App) mouseClick(msg tea.MouseClickMsg) tea.Cmd {
	if msg.Button != tea.MouseLeft {
		return nil
	}
	switch a.screen {
	case scrChat:
		f := a.frame()
		if msg.X != a.w-1 || msg.Y < 0 || msg.Y >= f.h {
			return nil
		}
		bar := a.scrollbarState(f)
		if bar.thumb == 0 {
			return nil
		}
		if msg.Y >= bar.pos && msg.Y < bar.pos+bar.thumb {
			a.scrollDrag, a.scrollDragY, a.scrollDragScreen = true, msg.Y, scrChat
			return nil
		}
		page := a.transcriptHeight() - 2
		if page < 1 {
			page = 1
		}
		if msg.Y < bar.pos {
			a.pageJump(-page)
		} else {
			a.pageJump(page)
		}
	case scrSource:
		top := a.src.bodyTop(a.w)
		body := a.src.bodyHeight(a.w, a.h)
		if msg.X != a.w-1 || msg.Y < top || msg.Y >= top+body {
			return nil
		}
		y := msg.Y - top
		bar := a.src.barState(body)
		if bar.thumb == 0 {
			return nil
		}
		if y >= bar.pos && y < bar.pos+bar.thumb {
			a.scrollDrag, a.scrollDragY, a.scrollDragScreen = true, msg.Y, scrSource
			return nil
		}
		page := a.h - 6
		if page < 1 {
			page = 1
		}
		if y < bar.pos {
			a.src.scroll(-page)
		} else {
			a.src.scroll(page)
		}
	case scrContents:
		return a.contentsClick(msg)
	case scrRelated:
		a.relatedClick(msg)
	}
	return nil
}

// mouseMotion drags the scrollbar thumb by the rows the pointer moved.
func (a *App) mouseMotion(msg tea.MouseMotionMsg) tea.Cmd {
	if !a.scrollDrag || a.screen != a.scrollDragScreen {
		a.scrollDrag = false
		return nil
	}
	delta := msg.Y - a.scrollDragY
	if delta == 0 {
		return nil
	}
	a.scrollDragY = msg.Y
	switch a.screen {
	case scrChat:
		a.scroll(delta)
	case scrSource:
		a.src.scroll(delta)
	case scrContents:
		a.contentsDrag(delta)
	case scrRelated:
		a.relatedDrag(delta)
	}
	return nil
}

// reveal brings item i into view. A page jump under way is finished first,
// so its remaining steps cannot move the window off what was revealed.
func (a *App) reveal(i int) {
	a.finishPage()
	a.tr.reveal(i, a.frame())
}

func (a *App) updateChat(msg tea.Msg) tea.Cmd {
	key, isKey := msg.(tea.KeyPressMsg)
	if !isKey {
		if a.focus == focusInput {
			return a.updateInput(msg)
		}
		return nil
	}
	page := a.transcriptHeight() - 2
	if page < 1 {
		page = 1
	}
	// Keys that mean the same in both focus states.
	switch key.String() {
	case "ctrl+c":
		if a.asking {
			a.stop()
			return nil
		}
		a.stopMotion()
		return tea.Quit
	case "pgup":
		a.pageJump(-page)
		return nil
	case "pgdown":
		a.pageJump(page)
		return nil
	case "ctrl+s":
		if !a.asking {
			return a.openSetup(false, "")
		}
		return nil
	case "ctrl+x":
		a.toggleEvents()
		return nil
	case workspaceKey:
		// Open while an answer is written too: choosing a workspace stops it.
		return a.openWorkspaces()
	case historyKey:
		// Open while an answer is written too: resuming a conversation, or
		// starting a new one, stops it.
		return a.openHistory()
	case contentsKey:
		// Open while an answer is written too, and that answer goes on: the
		// screen only reads the index.
		return a.openContents()
	case "ctrl+r":
		if !a.asking {
			return a.startIndexing()
		}
		return nil
	}

	if a.focus == focusTranscript {
		ex := a.tr.selectedExchange()
		switch key.String() {
		case "esc":
			a.focus = focusInput
			return a.input.Focus()
		case "j", "down":
			if ex != nil && ex.selCit < len(ex.cited)-1 {
				ex.selCit++
				a.reveal(a.tr.selected)
			}
		case "k", "up":
			if ex != nil && ex.selCit > 0 {
				ex.selCit--
				a.reveal(a.tr.selected)
			}
		case "[":
			if a.tr.step(-1) {
				a.reveal(a.tr.selected)
			}
		case "]":
			if a.tr.step(1) {
				a.reveal(a.tr.selected)
			}
		case "enter", "tab":
			return a.openSource()
		case "y":
			// With no citation selected there is nothing to copy, and
			// nothing is said.
			if ex != nil && len(ex.cited) > 0 && ex.selCit < len(ex.cited) {
				if n := ex.cited[ex.selCit]; n >= 1 && n <= len(ex.hits) {
					return a.copyCitation(n, ex.hits[n-1])
				}
			}
		case "w":
			return a.exportAnswer()
		case "b":
			// The selected citation; with none there is nothing to bookmark.
			if ex != nil && len(ex.cited) > 0 && ex.selCit < len(ex.cited) {
				return a.bookmark(ex, ex.cited[ex.selCit])
			}
		case "B":
			if ex != nil {
				return a.bookmark(ex, 0)
			}
		case relatedKey:
			// The selected citation; with none there is nothing to relate,
			// and nothing is said.
			if ex != nil && len(ex.cited) > 0 && ex.selCit < len(ex.cited) {
				if n := ex.cited[ex.selCit]; n >= 1 && n <= len(ex.hits) {
					return a.openRelated(ex.hits[n-1], n, ex.stored, scrChat)
				}
			}
		}
		return nil
	}

	switch key.String() {
	case "esc":
		if a.asking {
			a.stop()
		}
		return nil
	case "tab":
		if a.tr.selectedExchange() != nil {
			a.focus = focusTranscript
			a.input.Blur()
			a.reveal(a.tr.selected)
		}
		return nil
	case "up":
		// The arrows recall this run's questions wherever the cursor is in
		// the field; the paging keys move the transcript.
		if q, ok := a.recall.older(a.input.Value()); ok {
			a.setRecallValue(q)
		}
		return nil
	case "down":
		if q, ok := a.recall.newer(a.input.Value()); ok {
			a.setRecallValue(q)
		}
		return nil
	case "enter":
		// Enter sends, and is never given to the field: a line break is
		// alt+enter or ctrl+j.
		if a.asking {
			return nil
		}
		q := strings.TrimSpace(a.input.Value())
		if q == "" {
			return nil
		}
		a.input.Reset()
		a.recall.add(q)
		return a.ask(q)
	}
	return a.updateInput(msg)
}

// streamEvent is one step of answering a question, sent from the goroutine
// that searches and calls the model.
type streamEvent struct {
	retrieved *ask.Event
	token     string
	outcome   *ask.Outcome
	// redacted is above 0 for the event that says a re-ranking request with
	// that many replaced values is leaving.
	redacted int
}

type streamMsg struct {
	gen    int
	events []streamEvent
	closed bool
}

// replaced is the number of redacted values the event reports, whatever
// kind of event it is, and 0 for one that reports none.
func (ev streamEvent) replaced() int {
	switch {
	case ev.retrieved != nil:
		return ev.retrieved.Redacted
	case ev.outcome != nil:
		return ev.outcome.Redacted
	}
	return ev.redacted
}

// waitStream returns the events that are ready, so a burst of tokens is one
// update instead of many.
func waitStream(ch chan streamEvent, gen int) tea.Cmd {
	return func() tea.Msg {
		msg := streamMsg{gen: gen}
		ev, ok := <-ch
		if !ok {
			msg.closed = true
			return msg
		}
		msg.events = append(msg.events, ev)
		for len(msg.events) < 256 {
			select {
			case ev, ok := <-ch:
				if !ok {
					msg.closed = true
					return msg
				}
				msg.events = append(msg.events, ev)
			default:
				return msg
			}
		}
		return msg
	}
}

// ask starts answering a question. The pipeline itself is the ask package;
// this builds its request from the transcript, runs it in a goroutine, and
// forwards its events and its outcome into the stream channel.
func (a *App) ask(question string) tea.Cmd {
	if a.engine == nil {
		return nil
	}
	// The questions before this one, newest first, for retrieval: the last
	// two that are questions, whatever they ended as. A notice is not one.
	var previous []string
	for i := len(a.tr.items) - 1; i >= 0 && len(previous) < llm.MaxPreviousQuestions; i-- {
		if !a.tr.items[i].notice {
			previous = append(previous, a.tr.items[i].question)
		}
	}
	var history []llm.Exchange
	for _, ex := range a.tr.lastAnswered(8) {
		switch ex.body {
		case bodyProse:
			history = append(history, llm.Exchange{Question: ex.question, Answer: ex.text})
		case bodyNothing:
			history = append(history, llm.Exchange{Question: ex.question, Answer: "The notes do not cover that."})
		}
	}

	// What moved for the last question stops: a page jump ends where it was
	// going, and the marker of the last answer is drawn normal.
	a.stopMotion()
	// The filter line belongs to one question: it is cleared here and set
	// again from the search result, so a refused question shows none.
	a.filters = index.Filter{}
	ex := &exchange{question: question, state: stRetrieving}
	a.tr.items = append(a.tr.items, ex)
	a.tr.follow = true
	a.current, a.asking = ex, true
	a.gen++
	gen := a.gen
	ctx, cancel := context.WithCancel(context.Background())
	a.cancelAsk = cancel
	ch := make(chan streamEvent, 64)
	a.stream = ch
	svc := ask.New(a.engine, a.be.chat, ask.Options{Rerank: a.reranks(), Expander: a.engine,
		Recorder: a.chatRecorder(), Redactor: a.redactor()})
	req := ask.Request{Question: question, Previous: previous, History: history}

	go func() {
		defer close(ch)
		send := func(ev streamEvent) {
			// The channel is tried first, so an event that has room is
			// never lost to a stop that arrives as it is sent.
			select {
			case ch <- ev:
				return
			default:
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
			}
		}
		out := svc.Answer(ctx, req, func(ev ask.Event) {
			switch ev.Kind {
			case ask.Retrieved:
				send(streamEvent{retrieved: &ev})
			case ask.Token:
				send(streamEvent{token: ev.Token})
			case ask.Redacted:
				send(streamEvent{redacted: ev.Redacted})
			}
		})
		send(streamEvent{outcome: &out})
	}()
	return waitStream(ch, gen)
}

// chatRecorder is the session's recorder for the chat requests that leave
// the machine, or nil. The chat client and the recorder come from the same
// session, so a local chat never has one.
func (a *App) chatRecorder() egress.Recorder {
	if a.sess == nil {
		return nil
	}
	return a.sess.ChatRecorder()
}

// redactor is the session's redactor for the passages sent to the chat
// model, or nil. The chat client and the redactor come from the same
// session, so a chat that leaves the machine always has one and a local
// chat never does.
func (a *App) redactor() ask.Redactor {
	if a.sess == nil {
		return nil
	}
	return a.sess.Redactor()
}

// reranks reports whether re-ranking is turned on in the configuration the
// session was opened with.
func (a *App) reranks() bool {
	return a.running().Reranks()
}

func (a *App) onStream(msg streamMsg) tea.Cmd {
	if msg.gen != a.gen || a.current == nil {
		// A stopped or replaced question. What a stopped one had sent is
		// still said: its events were on their way when it was stopped.
		if a.stopped != nil && msg.gen == a.stoppedGen {
			for _, ev := range msg.events {
				a.noteRedaction(a.stopped, ev.replaced())
			}
		}
		return nil
	}
	ex := a.current
	for _, ev := range msg.events {
		switch {
		case ev.retrieved != nil:
			a.onRetrieved(ex, *ev.retrieved)
		case ev.outcome != nil:
			// The outcome has the last word on redaction, for a question
			// that ended before its passages were reported.
			a.noteRedaction(ex, ev.outcome.Redacted)
			a.conclude(ex, *ev.outcome)
			// A finished answer is marked. One the user stopped is not:
			// stop concludes it without passing here.
			a.startFade(ex)
		case ev.redacted > 0:
			// A re-ranking request with replaced values is leaving. The
			// note is added now: a question stopped during the call keeps it.
			a.noteRedaction(ex, ev.redacted)
		default:
			ex.raw += ev.token
			ex.touch()
		}
	}
	if msg.closed || !a.asking {
		return nil
	}
	return waitStream(a.stream, a.gen)
}

func allCitations(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

// onRetrieved records the search result. Its hits are the passages in the
// prompt, so a passage the token budget dropped is never numbered, listed in
// the rail, or opened. When a model is about to answer, the exchange shows as
// streaming; every other case is settled by the outcome that follows.
func (a *App) onRetrieved(ex *exchange, ev ask.Event) {
	res := ev.Result
	ex.touch()
	a.mode = res.Mode
	a.filters = res.Filters
	if res.Notice != "" {
		ex.notes = append(ex.notes, note{noteWarn, res.Notice})
	}
	// A re-ranking call that fell back: the sentence is built from the code,
	// so nothing the model or the network wrote is shown.
	if why := session.RerankNote(ev.RerankNotice); why != "" {
		ex.notes = append(ex.notes, note{noteWarn, why})
	}
	// The final number of values replaced in what is sent. The note is on
	// the exchange from here, so an answer the user stops still shows it.
	a.noteRedaction(ex, ev.Redacted)
	ex.hits, ex.cost = res.Hits, ev.Cost
	if len(res.Hits) > 0 && a.be.chat != nil {
		ex.state = stStreaming
		ex.model, ex.origin = a.be.chat.Model(), a.be.chat.Origin()
	}
}

// noteRedaction puts the redaction note on an exchange: the sentence for the
// number of secret values replaced in what was sent to the model. There is
// one such note on an exchange: a later, larger number replaces the text of
// the note that is there, and a number that is not larger changes nothing.
// The sentence holds the number and nothing from a passage.
func (a *App) noteRedaction(ex *exchange, replaced int) {
	if replaced <= ex.redacted {
		return
	}
	text := session.RedactionNote(replaced)
	if old := session.RedactionNote(ex.redacted); old != "" {
		for i := range ex.notes {
			if ex.notes[i].text == old {
				ex.notes[i].text = text
				ex.redacted = replaced
				ex.touch()
				return
			}
		}
	}
	ex.redacted = replaced
	ex.notes = append(ex.notes, note{noteWarn, text})
	ex.touch()
}

// showPassages turns an exchange into the ranked list of cited passages.
func (a *App) showPassages(ex *exchange, why string, level noteLevel) {
	ex.body = bodyPassages
	ex.model, ex.origin = "", ""
	ex.cited = allCitations(len(ex.hits))
	ex.why = why
	ex.notes = append(ex.notes, note{level, why})
}

// conclude ends a question: it maps the pipeline's outcome to the body and
// the notes of the exchange. For an answer, the plain streamed text is
// replaced by the rendered answer, whose citation markers were checked
// against the chunks that were in the prompt.
func (a *App) conclude(ex *exchange, out ask.Outcome) {
	ex.touch()
	if out.Cost.Context > 0 {
		ex.cost = out.Cost
	}
	// What the exchange is comes from the rule ask --session uses too, so
	// a conversation holds the same record whichever of them added to it.
	// The notes are the screen's.
	st := conversation.Settle(out, len(ex.hits))
	ex.body, ex.partial = bodyOf(st.Body), st.Partial
	// warn adds the note that says why the exchange is not a whole answer.
	warn := func(text string) {
		ex.why = text
		ex.notes = append(ex.notes, note{noteWarn, text})
	}
	switch out.Kind {
	case ask.NoRoom:
		warn(noRoomNote(ex.cost))
	case ask.SearchFailed:
		// A refused filter is the user's to fix, not a failed search or an
		// empty one: nothing was searched, its message names the filter, and
		// the value in it is escaped. It is not part of the conversation the
		// model is given.
		if st.Refused != nil {
			warn(safetext.Line(st.Refused.Error()))
			break
		}
		warn("The search failed: " + safetext.Line(cause(out.Err)))
	case ask.NoPassages:
		// Nothing reached the relevance floor: say so and cite nothing.
	case ask.NoModel:
		a.showPassages(ex, noModelNote, noteInfo)
	case ask.ModelFailed:
		a.showPassages(ex, "The chat model failed ("+safetext.Truncate(safetext.Line(cause(out.Err)), 160)+"). Showing search results instead.", noteWarn)
	case ask.ModelEmpty:
		a.showPassages(ex, "The chat model returned no text. Showing search results instead.", noteWarn)
	case ask.Answered:
		ex.text, ex.cited = st.Text, st.Cited
		switch {
		case out.Stopped:
			warn("Stopped. The text above is partial.")
		case out.TooLong:
			warn("The answer was cut off because it passed the size limit.")
		case out.Err != nil:
			warn("The answer stopped early: " + safetext.Truncate(safetext.Line(out.Err.Error()), 160))
		}
		if out.Citations.Unsupported {
			ex.notes = append(ex.notes, note{noteWarn, "Unsupported reference: the model cited a source that was not among the passages it was given. That marker was removed."})
		}
		if len(out.Citations.Cited) == 0 && len(ex.hits) > 0 {
			ex.notes = append(ex.notes, note{noteInfo, "This answer cites no source. The passages the model was given are listed below."})
		}
	}
	// What the prompt cost, whenever a prompt was sent: after the answer and
	// its other notes, and above the rail.
	if ex.cost.Context > 0 && ex.cost.Used > 0 {
		ex.notes = append(ex.notes, note{noteInfo, costNote(ex.cost)})
	}
	a.settle(ex)
	// Every finished exchange is kept, whatever it ended as.
	a.queueSave(ex)
}

// noModelNote is the note of passages shown because no model is configured.
const noModelNote = "No chat model is configured. Showing search results instead of a written answer."

// costNote says what a prompt cost: its size against the model's window, the
// answer reserve, and how many of the passages found are in it. A count that
// is an estimate is named as one.
func costNote(c llm.Cost) string {
	about := ""
	if c.Estimated {
		about = "about "
	}
	return fmt.Sprintf("Prompt: %s%s of %s tokens; answer reserve %s; sources %d of %d.",
		about, grouped(c.Prompt), grouped(c.Context), grouped(c.Answer), c.Used, c.Used+c.Dropped)
}

// noRoomNote says that the model's window holds no passage.
func noRoomNote(c llm.Cost) string {
	return fmt.Sprintf("The chat model's context window is too small for the prompt, so no answer was written: "+
		"the window is %s tokens, %s are reserved for the answer, and the rules and the question take about %s. "+
		"Set a larger window with idxr config set --context-tokens, or choose another model with ctrl+s.",
		grouped(c.Context), grouped(c.Answer), grouped(c.Prompt))
}

// grouped writes n with a comma between each three digits.
func grouped(n int) string {
	s := itoa(n)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

// cause is the message of err, and empty for a nil error.
func cause(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// settle marks the exchange finished and selects it.
func (a *App) settle(ex *exchange) {
	ex.state = stDone
	ex.selCit = 0
	ex.touch()
	a.asking, a.current = false, nil
	if a.cancelAsk != nil {
		a.cancelAsk()
		a.cancelAsk = nil
	}
	for i, item := range a.tr.items {
		if item == ex {
			a.tr.selected = i
		}
	}
}

// stop cancels generation. The text already shown stays in the transcript and
// the input takes the next question.
func (a *App) stop() {
	if !a.asking || a.current == nil {
		return
	}
	ex := a.current
	a.cancelAsk()
	// The events the question sent and the screen has not handled yet are
	// dropped, except for what they say was redacted: a request that left
	// is reported even when the stop came right behind it. The ones still
	// in the channel are read here; one already taken from it arrives as a
	// message of the stopped question and is read in onStream.
	for more := a.stream != nil; more; {
		select {
		case ev, ok := <-a.stream:
			if more = ok; ok {
				a.noteRedaction(ex, ev.replaced())
			}
		default:
			more = false
		}
	}
	a.stopped, a.stoppedGen = ex, a.gen
	a.gen++ // events still in flight belong to a stopped question
	a.conclude(ex, ask.Interrupted(ex.raw, len(ex.hits)))
	a.focus = focusInput
	a.input.Focus()
}

// --- source view ---

func (a *App) openSource() tea.Cmd {
	ex := a.tr.selectedExchange()
	if ex == nil || len(ex.cited) == 0 || ex.selCit >= len(ex.cited) || a.root == nil {
		return nil
	}
	n := ex.cited[ex.selCit]
	if n < 1 || n > len(ex.hits) {
		return nil
	}
	return a.showSource(ex.hits[n-1], n, ex.stored, scrChat)
}

// showSource opens the source view on one citation. stored says the hit is
// the place of a source of a stored conversation, with no passage text; from
// is the screen esc returns to.
func (a *App) showSource(hit search.Hit, n int, stored bool, from screen) tea.Cmd {
	if a.root == nil {
		return nil
	}
	a.srcSeq++
	a.src = sourceView{id: a.srcSeq, hit: hit, number: n, loading: true, stored: stored, from: from}
	a.screen = scrSource
	// Leaving the view, or opening another citation, stops a page
	// extraction that is still running.
	a.stopSourceLoad()
	ctx, cancel := context.WithCancel(context.Background())
	a.srcCancel = cancel
	return loadSource(ctx, a.root, a.env.PDF, storeOCR(a.store), a.src)
}

func (a *App) stopSourceLoad() {
	if a.srcCancel != nil {
		a.srcCancel()
		a.srcCancel = nil
	}
}

func (a *App) updateSource(msg tea.Msg) tea.Cmd {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	page := a.h - 6
	if page < 1 {
		page = 1
	}
	switch key.String() {
	case "esc", "q":
		// Back to the transcript, on the same citation, or to the history
		// screen when the view was opened from a bookmark there, or to the
		// contents screen when it was opened from the tree, or to the
		// related screen when it was opened from a row there.
		a.stopSourceLoad()
		if a.src.from == scrRelated {
			// The list is as it was left: the same rows and selection.
			a.screen = scrRelated
			return nil
		}
		if a.src.from == scrHistory {
			a.screen = scrHistory
			return nil
		}
		if a.src.from == scrContents {
			// The tree is as it was left: the same folding and selection.
			a.screen = scrContents
			return nil
		}
		a.screen = scrChat
		a.focus = focusTranscript
	case "ctrl+c":
		a.stop() // an answer being written is kept as partial
		return tea.Quit
	case "j", "down":
		a.src.scroll(1)
	case "k", "up":
		a.src.scroll(-1)
	case "pgdown", "space", "ctrl+d":
		a.src.scroll(page)
	case "pgup", "ctrl+u":
		a.src.scroll(-page)
	case "g", "home":
		a.src.toMark(a.w, a.h)
	case "G", "end":
		a.src.scroll(len(a.src.doc().lines))
	case "c":
		if a.src.data.stale && a.src.data.current != nil {
			a.src.current = !a.src.current
			a.src.toMark(a.w, a.h)
		}
	case "e":
		return a.editSource()
	case "y":
		// An entry of the contents screen, and a related passage, is not a
		// citation to copy.
		if a.src.contents || a.src.related {
			return nil
		}
		return a.copyCitation(a.src.number, a.src.hit)
	case relatedKey:
		// The notes related to the citation on screen. What the contents
		// screen or a related row opened is not a citation, and has none.
		if a.src.contents || a.src.related {
			return nil
		}
		return a.openRelated(a.src.hit, a.src.number, a.src.stored, scrSource)
	case "r":
		if a.src.data.stale && !a.asking {
			a.stopSourceLoad()
			return a.startIndexing()
		}
	}
	return nil
}

// --- chat view ---

func (a *App) modeLabel() string {
	if a.mode == search.ModeHybrid {
		return "keyword + meaning"
	}
	return "keyword"
}

// answerSource names what produced the selected answer; before any answer it
// names what would.
func (a *App) answerSource() string {
	if ex := a.tr.selectedExchange(); ex != nil {
		return ex.source()
	}
	if a.be.chat != nil {
		return fmt.Sprintf("%s (%s)", safetext.Line(a.be.chat.Model()), safetext.Line(a.be.chat.Origin()))
	}
	return "no chat model"
}

// statusLine shows the folder, the file and chunk counts, the search mode,
// and the model behind the selected answer. When the terminal is narrow the
// folder is shortened first and then dropped; the counts, the mode, and the
// model identity stay.
func (a *App) statusLine() string {
	rest := fmt.Sprintf("%s · %s · %s", plural(a.files, "file", "files"), plural(a.chunks, "passage", "passages"), a.modeLabel())
	right := a.answerSource() + " "
	const minFolder = 8
	left := panelIndent + rest
	if room := a.w - width(panelIndent+" · "+rest) - width(right) - 2; room >= minFolder {
		left = panelIndent + elideMiddle(displayPath(a.rootPath), room) + " · " + rest
	}
	gap := a.w - width(left) - width(right)
	if gap < 2 {
		return a.th.status.Render(fit(left+"  "+right, a.w))
	}
	return a.th.status.Render(left + strings.Repeat(" ", gap) + right)
}

func (a *App) hints() string {
	switch {
	case a.asking:
		// ctrl+c is the key named: it stops the answer whichever part of the
		// screen has the keyboard, and esc does so only from the field.
		// The indicator is never cut; when the row cannot hold it and the
		// whole sentence, a shorter one keeps the key that stops in view.
		ind := a.waitIndicator()
		if width(panelIndent+ind+waitingLine) > a.w {
			return ind + waitingShort
		}
		return ind + waitingLine
	case a.focus == focusTranscript:
		// The related key is named where the row has room for it.
		return a.roomiest(
			"j/k source · [/] answer · y copy · w export · b/B mark · R related · enter open · esc back",
			"j/k source · [/] answer · y copy · w export · b/B mark · enter open · esc back")
	case a.tr.selectedExchange() != nil:
		// ctrl+r and ctrl+c are left out here for room; the hint with no
		// answer names them. The contents key is named where the row has
		// room for it.
		return a.roomiest(
			"tab sources · pgup/pgdn · ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+s settings",
			"tab sources · pgup/pgdn · ctrl+l history · ctrl+g workspaces · ctrl+s settings")
	}
	// Before any answer the contents screen is the map of what can be asked,
	// so its key comes second, where a narrow row still shows it. ctrl+s is
	// left out for room, and the hint with an answer names it; ctrl+r is
	// named where the row has room for it, and the contents screen names it
	// for an index with no file.
	return a.roomiest(
		"enter ask · ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+r reindex · ctrl+c quit",
		"enter ask · ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+c quit")
}

// roomiest is the first of the hints that fits the row, after the count of
// unread events when the row starts with it, and the last when none does.
func (a *App) roomiest(hints ...string) string {
	lead := panelIndent + a.hintLead()
	for _, h := range hints {
		if width(lead+h) <= a.w {
			return h
		}
	}
	return hints[len(hints)-1]
}

// hintLead is what the hint row says before the keys: the count of unread
// events while their panel is hidden, and nothing otherwise.
func (a *App) hintLead() string {
	if !a.showEvents && a.events.unread > 0 && !a.asking && a.focus == focusInput {
		return a.eventHint()
	}
	return ""
}

// waitingLine is what the row under the input says while an answer is being
// written. With motion on, a moving indicator goes before it; at the start,
// so a narrow row cuts the sentence and not the indicator.
const waitingLine = "An answer is being written; ctrl+c stops it."

// waitingShort is the waiting line on a row too narrow for waitingLine.
const waitingShort = "Answering; ctrl+c stops it."

// hintRow is the row under the input: the keys, the waiting line while an
// answer is being written, or the flash while there is one. The flash is the
// result of a copy or an export the user has just asked for, and lasts until
// the next key.
func (a *App) hintRow() string {
	if a.flash != "" {
		return a.th.accent.Render(fit(panelIndent+elideMiddle(a.flash, a.w-2*len(panelIndent)), a.w))
	}
	return a.th.dim.Render(fit(panelIndent+a.hintLead()+a.hints(), a.w))
}

func (a *App) chatView() string {
	f := a.frame()
	lines := a.tr.view(f)
	lines = a.withScrollbar(lines, f)
	rule := strings.Repeat("─", a.w)
	if !a.tr.follow {
		label := " ↓ more "
		rule = strings.Repeat("─", a.w-width(label)-2) + label + "──"
	}
	if a.filterRows() > 0 {
		lines = append(lines, a.filterLine())
	}
	if p := a.eventPanel(); p != nil {
		lines = append(lines, p...)
	}
	out := append(lines, a.th.dim.Render(rule))
	out = append(out, a.inputView()...)
	out = append(out, a.hintRow(), a.statusLine())
	return strings.Join(out, "\n")
}

// RenderDemo draws a static screen with a heading, a fenced Go block, and a
// paragraph. It exists to check the rendering stack at a given width.
func RenderDemo(w int, dark bool) string {
	th := newTheme(dark)
	md := &markdown{dark: dark}
	doc := "# Rendering check\n\n" +
		"```go\nfunc healthz(w http.ResponseWriter, r *http.Request) {\n\tw.WriteHeader(http.StatusOK)\n\tfmt.Fprintln(w, \"ok\")\n}\n```\n\n" +
		"This paragraph is long enough to wrap at eighty columns, so the layout can be checked at more than one terminal width without any line running past the edge [1].\n"
	out := []string{th.title.Render(fit(" idxr · rendering check at "+itoa(w)+" columns", w)), th.dim.Render(strings.Repeat("─", w))}
	out = append(out, indent(md.render(doc, w-2), "  ")...)
	out = append(out, th.dim.Render(strings.Repeat("─", w)), th.status.Render(fit(" ~/notes · 4 files · 14 passages · keyword", w)))
	return strings.Join(out, "\n") + "\n"
}
