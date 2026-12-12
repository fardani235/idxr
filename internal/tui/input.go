package tui

import (
	"slices"
	"strings"

	bkey "charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"idxr/internal/safetext"
)

const (
	// panelIndent is the column the rows under the transcript start at: the
	// filter line, the question field, the hint row, and the status line.
	panelIndent = "  "
	// inputPrompt is drawn once, on the first row of the question field.
	inputPrompt = "> "
	// inputLimit is the longest question, in characters. A line break is one.
	inputLimit = 2000
	// inputMaxRows is how tall the question field grows. Past it the field
	// keeps its height and scrolls inside itself.
	inputMaxRows = 6
	// minTranscriptRows is what a grown field leaves the transcript on a
	// short terminal: the field gives up rows before the transcript has
	// fewer than this.
	minTranscriptRows = 3
	// inputMaxLines is how many rows of text the field holds, shown or not.
	// The widget draws every row on each key, so a question of two thousand
	// line breaks would make the field slow. The bound is above what the
	// character limit fills with text at the narrowest terminal, so it is
	// reached only by line breaks.
	inputMaxLines = 250
	// recallLimit is how many questions of this run the recall keeps.
	recallLimit = 100
)

// newChatInput is the question field: a text area that wraps, with the prompt
// on its first row only. Enter is not bound here; the chat screen sends on it
// before the field sees the key.
func newChatInput(th theme) textarea.Model {
	in := textarea.New()
	in.ShowLineNumbers = false
	in.Placeholder = "Ask about your notes"
	in.CharLimit = inputLimit
	in.MaxWidth = 0
	// The field sizes itself to its wrapped rows, between one and MaxHeight.
	// MaxHeight is set again each frame, from the terminal height.
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = inputMaxRows
	// MaxHeight bounds what is shown and MaxContentHeight what is held.
	// Without the second the widget stops taking line breaks at MaxHeight
	// lines.
	in.MaxContentHeight = inputMaxLines
	in.SetPromptFunc(len(inputPrompt), func(p textarea.PromptInfo) string {
		if p.LineNumber == 0 {
			return inputPrompt
		}
		return ""
	})

	km := textarea.DefaultKeyMap()
	km.InsertNewline = bkey.NewBinding(bkey.WithKeys("alt+enter", "ctrl+j"))
	// The arrows recall earlier questions and the paging keys move the
	// transcript, so inside the field the cursor changes row with ctrl+p and
	// ctrl+n only.
	km.LinePrevious = bkey.NewBinding(bkey.WithKeys("ctrl+p"))
	km.LineNext = bkey.NewBinding(bkey.WithKeys("ctrl+n"))
	none := bkey.NewBinding()
	km.PageUp, km.PageDown = none, none
	// Selection is not offered. ctrl+g is the workspace key, and the widget's
	// copy writes the system clipboard itself, past the clipboard package and
	// its rule that a copy is reported only when it happened.
	km.SelectAll, km.CopySelection = none, none
	km.SelectCharacterForward, km.SelectCharacterBackward = none, none
	km.SelectWordForward, km.SelectWordBackward = none, none
	km.SelectLineUp, km.SelectLineDown = none, none
	in.KeyMap = km

	styleChatInput(&in, th)
	in.Focus()
	return in
}

// styleChatInput gives the field the theme's colours and the input block's
// background. Its rows carry no border or padding, so the field is exactly as
// wide as it is told to be.
func styleChatInput(in *textarea.Model, th theme) {
	st := textarea.DefaultStyles(th.dark)
	bg := th.inputBg
	st.Focused = textarea.StyleState{
		Base:        bg,
		Text:        bg,
		CursorLine:  bg,
		EndOfBuffer: bg,
		Prompt:      th.accent.Background(bg.GetBackground()),
		Placeholder: th.dim.Background(bg.GetBackground()),
	}
	st.Blurred = st.Focused
	st.Blurred.Prompt = th.dim.Background(bg.GetBackground())
	st.Blurred.Placeholder = th.dim.Background(bg.GetBackground())
	in.SetStyles(st)
}

// setRecallValue puts a recalled question back in the field. SetValue inserts
// the text through the content bound, which counts visual rows: a draft that
// fits at a wide terminal can be cut when it is restored at a narrow one. The
// bound guards typing and pasting, not a value the run already holds.
func (a *App) setRecallValue(q string) {
	old := a.input.MaxContentHeight
	a.input.MaxContentHeight = 0
	a.input.SetValue(q)
	a.input.MaxContentHeight = old
}

// inputRows lays the question field out for the terminal and returns the rows
// it takes: the wrapped rows of its text at the panel width, at most
// inputMaxRows, and fewer on a terminal too short to leave the transcript
// minTranscriptRows.
func (a *App) inputRows() int {
	// The rule, the hint row, and the status line take three rows.
	most := a.h - 3 - a.filterRows() - minTranscriptRows - a.panelReserve()
	most = max(1, min(most, inputMaxRows))
	if a.input.MaxHeight != most {
		a.input.MaxHeight = most
	}
	// The indent on the left and the same margin on the right. Setting the
	// width also sets the height from the wrapped rows.
	a.input.SetWidth(a.w - 2*len(panelIndent))
	return max(1, min(a.input.Height(), most))
}

// inputView is the question field as exactly inputRows rows, each a full-width
// block in the input background.
func (a *App) inputView() []string {
	n := a.inputRows()
	rows := strings.Split(a.input.View(), "\n")
	out := make([]string, n)
	for i := range out {
		row := a.th.inputBg.Render(panelIndent)
		if i < len(rows) {
			row += rows[i]
		}
		if pad := a.w - width(row); pad > 0 {
			row += a.th.inputBg.Render(strings.Repeat(" ", pad))
		}
		out[i] = ansi.Truncate(row, a.w, "")
	}
	return out
}

// updateInput gives a message to the question field. Two rules hold after it,
// however the text arrived (a key, a paste from the terminal, or the
// clipboard):
//
//   - the field holds no character the screen would not draw. Control
//     characters, direction overrides, and invisible tag characters are
//     removed, so the question that is sent is the question that is shown;
//   - a line break counts towards the character limit, which the widget
//     checks for typed and pasted text only.
func (a *App) updateInput(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok && bkey.Matches(k, a.input.KeyMap.InsertNewline) && a.input.Length() >= inputLimit {
		return nil
	}
	// The widget turns a carriage return and a line feed into a line break
	// each, so a pasted Windows line ending would be two.
	if p, ok := msg.(tea.PasteMsg); ok {
		p.Content = strings.ReplaceAll(p.Content, "\r\n", "\n")
		msg = p
	}
	var cmd tea.Cmd
	a.input, cmd = a.input.Update(msg)
	if v := a.input.Value(); safetext.Display(v) != v {
		a.input.SetValue(safetext.Display(v))
	}
	return cmd
}

// recall holds the questions of this run, oldest first, and the place the
// arrows have walked to. It lives in memory only: nothing here is written to
// a file, and a new run starts with none.
type recall struct {
	asked []string
	// at is the index in asked of the question in the field, or -1 when the
	// field holds the draft: the text being typed.
	at    int
	draft string
}

func newRecall() recall { return recall{at: -1} }

// add records a question that was sent and goes back to the draft. A question
// sent twice in a row is kept once, so each press of up shows another text.
func (r *recall) add(q string) {
	r.rest()
	if n := len(r.asked); n > 0 && r.asked[n-1] == q {
		return
	}
	if len(r.asked) >= recallLimit {
		r.asked = slices.Delete(r.asked, 0, len(r.asked)-recallLimit+1)
	}
	r.asked = append(r.asked, q)
}

// rest forgets the place and the draft; the questions stay.
func (r *recall) rest() { r.at, r.draft = -1, "" }

// edited reports whether the field no longer holds the recalled question as
// it was asked. Such text is being typed: it is the draft, and is kept.
func (r *recall) edited(current string) bool {
	return r.at >= 0 && r.asked[r.at] != current
}

// older returns the question before the one in the field, given the field's
// text. The first step saves that text as the draft. ok is false when there is
// no older question, and the field is then left as it is.
func (r *recall) older(current string) (text string, ok bool) {
	if len(r.asked) == 0 {
		return "", false
	}
	if r.at < 0 || r.edited(current) {
		r.draft, r.at = current, len(r.asked)
	}
	if r.at == 0 {
		return "", false
	}
	r.at--
	return r.asked[r.at], true
}

// newer returns the question after the one in the field, and past the newest
// the draft. ok is false when the field already holds the draft.
func (r *recall) newer(current string) (text string, ok bool) {
	if r.at < 0 {
		return "", false
	}
	if r.edited(current) {
		r.rest()
		return "", false
	}
	r.at++
	if r.at < len(r.asked) {
		return r.asked[r.at], true
	}
	text = r.draft
	r.rest()
	return text, true
}
