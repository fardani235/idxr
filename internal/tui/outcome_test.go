package tui

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/search"
)

// The adapter maps each pipeline outcome to a body and to notes. The wording
// is the terminal's and is pinned here, one case per row of the outcome
// table, so a change in the pipeline cannot move a sentence on the screen.
func TestOutcomeMapsToBodyAndNotes(t *testing.T) {
	const (
		noModel     = "No chat model is configured. Showing search results instead of a written answer."
		stopped     = "Stopped. The text above is partial."
		tooLong     = "The answer was cut off because it passed the size limit."
		unsupported = "Unsupported reference: the model cited a source that was not among the passages it was given. That marker was removed."
		citesNone   = "This answer cites no source. The passages the model was given are listed below."
		empty       = "The chat model returned no text. Showing search results instead."
	)
	answered := func(text string, mod func(*ask.Outcome)) ask.Outcome {
		out := ask.Outcome{Kind: ask.Answered, Text: text, Citations: llm.ProcessCitations(text, 2)}
		if mod != nil {
			mod(&out)
		}
		return out
	}
	cases := []struct {
		name  string
		hits  int
		out   ask.Outcome
		body  bodyMode
		text  string
		cited []int
		notes []note
	}{
		{"search failed", 0, ask.Outcome{Kind: ask.SearchFailed, Err: errors.New("database is locked")},
			bodyNothing, "", nil, []note{{noteWarn, "The search failed: database is locked"}}},
		{"no passages", 0, ask.Outcome{Kind: ask.NoPassages},
			bodyNothing, "", nil, nil},
		{"no model", 2, ask.Outcome{Kind: ask.NoModel},
			bodyPassages, "", []int{1, 2}, []note{{noteInfo, noModel}}},
		{"model failed", 2, ask.Outcome{Kind: ask.ModelFailed, Err: errors.New("connection refused")},
			bodyPassages, "", []int{1, 2}, []note{{noteWarn, "The chat model failed (connection refused). Showing search results instead."}}},
		{"model empty", 2, ask.Outcome{Kind: ask.ModelEmpty},
			bodyPassages, "", []int{1, 2}, []note{{noteWarn, empty}}},
		{"answered", 2, answered("Tiers [2].", nil),
			bodyProse, "Tiers [2].", []int{2}, nil},
		{"stopped", 2, answered("Tiers [1]", func(o *ask.Outcome) { o.Stopped = true }),
			bodyProse, "Tiers [1]", []int{1}, []note{{noteWarn, stopped}}},
		{"too long", 2, answered("Tiers [1]", func(o *ask.Outcome) { o.TooLong = true }),
			bodyProse, "Tiers [1]", []int{1}, []note{{noteWarn, tooLong}}},
		{"stream error with text", 2, answered("Tiers [1]", func(o *ask.Outcome) { o.Err = errors.New("the connection closed") }),
			bodyProse, "Tiers [1]", []int{1}, []note{{noteWarn, "The answer stopped early: the connection closed"}}},
		{"unsupported marker", 2, answered("Tiers [1]. More [9].", nil),
			bodyProse, "Tiers [1]. More.", []int{1}, []note{{noteWarn, unsupported}}},
		{"cites nothing", 2, answered("The notes do not cover that.", nil),
			bodyProse, "The notes do not cover that.", []int{1, 2}, []note{{noteInfo, citesNone}}},
		{"stopped, unsupported, cites nothing", 2, answered("Half [7]", func(o *ask.Outcome) { o.Stopped = true }),
			bodyProse, "Half", []int{1, 2}, []note{{noteWarn, stopped}, {noteWarn, unsupported}, {noteInfo, citesNone}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := longTranscript(1)
			ex := &exchange{question: "q", state: stStreaming, model: "m", origin: "local"}
			for i := 0; i < c.hits; i++ {
				ex.hits = append(ex.hits, search.Hit{Hit: index.Hit{Path: "a.md", FirstLine: 1, LastLine: 2}})
			}
			a.tr.items = append(a.tr.items, ex)
			a.current, a.asking = ex, true

			a.conclude(ex, c.out)

			if ex.body != c.body || ex.text != c.text {
				t.Errorf("body = %d, text = %q; want %d, %q", ex.body, ex.text, c.body, c.text)
			}
			if !reflect.DeepEqual(ex.cited, c.cited) {
				t.Errorf("cited = %v, want %v", ex.cited, c.cited)
			}
			if !reflect.DeepEqual(ex.notes, c.notes) {
				t.Errorf("notes = %+v, want %+v", ex.notes, c.notes)
			}
			if ex.state != stDone || a.asking || a.current != nil {
				t.Errorf("the exchange is not settled: state %d, asking %v", ex.state, a.asking)
			}
			if c.body == bodyPassages && (ex.model != "" || ex.origin != "") {
				t.Errorf("a passage list still names a model: %q (%q)", ex.model, ex.origin)
			}
		})
	}
}

// An error from a backend is untrusted text: it is shown on one line, without
// control characters, and cut to a bounded length.
func TestOutcomeErrorsAreEscapedAndBounded(t *testing.T) {
	hostile := errors.New("bad\x1b[31m\x1b]0;title\x07\r\nsecond line " + strings.Repeat("x", 4000))
	outs := []ask.Outcome{
		{Kind: ask.SearchFailed, Err: hostile},
		{Kind: ask.ModelFailed, Err: hostile},
		{Kind: ask.Answered, Text: "text", Citations: llm.ProcessCitations("text", 0), Err: hostile},
	}
	for _, out := range outs {
		a := longTranscript(1)
		ex := &exchange{question: "q", state: stStreaming}
		a.tr.items = append(a.tr.items, ex)
		a.current, a.asking = ex, true
		a.conclude(ex, out)
		if len(ex.notes) != 1 {
			t.Fatalf("kind %d: notes = %+v", out.Kind, ex.notes)
		}
		text := ex.notes[0].text
		if strings.ContainsAny(text, "\x1b\x07\r\n") {
			t.Errorf("kind %d: the note carries control characters: %q", out.Kind, text)
		}
		if out.Kind != ask.SearchFailed && len(text) > 400 {
			t.Errorf("kind %d: the note is %d bytes long", out.Kind, len(text))
		}
	}
}
