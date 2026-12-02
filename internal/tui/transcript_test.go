package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// longTranscript returns an app on the chat screen with n finished answers.
func longTranscript(n int) *App {
	a := New(Env{})
	a.screen = scrChat
	a.w, a.h = 100, 40
	for i := 0; i < n; i++ {
		hit := search.Hit{Hit: index.Hit{Path: fmt.Sprintf("notes/n%04d.md", i), FirstLine: 1, LastLine: 9, Text: "text"}}
		a.tr.items = append(a.tr.items, &exchange{
			question: fmt.Sprintf("question number %d", i),
			state:    stDone,
			body:     bodyProse,
			text:     fmt.Sprintf("Answer number %d talks about usage tiers with a floor [1].\n\n```go\nx := %d\n```\n", i, i),
			hits:     []search.Hit{hit},
			cited:    []int{1},
			model:    "m",
			origin:   "local",
		})
	}
	a.tr.selected = n - 1
	return a
}

// Task 7.1: a thousand messages stay responsive, and scrolling up stops
// autoscroll.
func TestThousandMessagesStayResponsive(t *testing.T) {
	a := longTranscript(1000)

	start := time.Now()
	first := a.View().Content
	cold := time.Since(start)
	if !strings.Contains(stripANSI(first), "question number 999") {
		t.Fatal("the newest answer is not in view")
	}

	// A streaming answer appended at the end: each token is one update and
	// one draw, with a thousand answers above it.
	ex := &exchange{question: "streaming question", state: stStreaming, model: "m", origin: "local"}
	a.tr.items = append(a.tr.items, ex)
	a.current, a.asking, a.gen = ex, true, 1
	const tokens = 300
	start = time.Now()
	for i := 0; i < tokens; i++ {
		a.Update(streamMsg{gen: 1, events: []streamEvent{{token: fmt.Sprintf("word%d ", i)}}})
		_ = a.View().Content
	}
	perToken := time.Since(start) / tokens
	t.Logf("first draw of 1000 answers: %s; per streamed token with redraw: %s", cold, perToken)
	// Limits are what a person notices, with room for a slow or instrumented
	// run; the measured values are logged above.
	if perToken > 50*time.Millisecond {
		t.Fatalf("a token takes %s to draw with 1000 messages", perToken)
	}
	// The first draw renders a screenful, not a thousand answers; so does a
	// resize, which invalidates every cached rendering.
	if cold > 500*time.Millisecond {
		t.Fatalf("the first draw takes %s", cold)
	}
	start = time.Now()
	a.Update(tea.WindowSizeMsg{Width: 90, Height: 40})
	_ = a.View().Content
	if resize := time.Since(start); resize > 500*time.Millisecond {
		t.Fatalf("a resize takes %s", resize)
	}
	screen := stripANSI(a.View().Content)
	if !strings.Contains(screen, "word299") {
		t.Fatal("autoscroll did not follow the streamed text")
	}

	// Keys stay responsive too.
	start = time.Now()
	for i := 0; i < 100; i++ {
		a.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
		_ = a.View().Content
	}
	if per := time.Since(start) / 100; per > 100*time.Millisecond {
		t.Fatalf("a page-up takes %s", per)
	}

	// Scrolling up stopped autoscroll: new tokens do not move the window.
	if a.tr.follow {
		t.Fatal("scrolling up did not stop autoscroll")
	}
	before := stripANSI(a.View().Content)
	top := a.tr.top
	a.Update(streamMsg{gen: 1, events: []streamEvent{{token: "LATE-TOKEN "}}})
	after := stripANSI(a.View().Content)
	if a.tr.top != top || strings.Contains(after, "LATE-TOKEN") {
		t.Fatal("the window moved while scrolled up")
	}
	if strings.Split(before, "\n")[0] != strings.Split(after, "\n")[0] {
		t.Fatal("the top line changed while scrolled up")
	}
	if !strings.Contains(after, "↓ more") {
		t.Fatal("no hint that newer text is below")
	}

	// Scrolling back to the bottom resumes autoscroll.
	for i := 0; i < 200 && !a.tr.follow; i++ {
		a.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	if !a.tr.follow {
		t.Fatal("reaching the bottom did not resume autoscroll")
	}
	a.Update(streamMsg{gen: 1, events: []streamEvent{{token: "FINAL-TOKEN"}}})
	if !strings.Contains(stripANSI(a.View().Content), "FINAL-TOKEN") {
		t.Fatal("autoscroll did not resume")
	}
}

func BenchmarkDrawThousandMessages(b *testing.B) {
	a := longTranscript(1000)
	_ = a.View().Content
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = a.View().Content
	}
}

func TestViewAlwaysFillsTheTranscriptArea(t *testing.T) {
	for _, n := range []int{0, 1, 3, 40} {
		a := longTranscript(n)
		for _, size := range [][2]int{{80, 24}, {120, 50}, {40, 10}, {200, 60}} {
			a.w, a.h = size[0], size[1]
			lines := strings.Split(a.View().Content, "\n")
			if len(lines) != size[1] {
				t.Fatalf("%d answers at %dx%d: %d lines drawn", n, size[0], size[1], len(lines))
			}
			checkWidth(t, strings.Join(lines, "\n"), size[0])
		}
	}
	a := longTranscript(1)
	a.w, a.h = 30, 5
	if !strings.Contains(a.View().Content, "needs a terminal") {
		t.Fatal("no message for a terminal that is too small")
	}
}

func TestElideMiddle(t *testing.T) {
	if got := elideMiddle("short.md", 20); got != "short.md" {
		t.Errorf("a path that fits was changed: %q", got)
	}
	if got := elideMiddle("projects/archive/2024/planning/pricing-decision.md", 30); got != "projects/…/pricing-decision.md" {
		t.Errorf("elideMiddle = %q", got)
	}
	wide := strings.Repeat("日本語のファイル名", 4) + ".md"
	for _, in := range []string{
		"short.md", "projects/archive/2024/planning/pricing-decision.md", "abcdef", "", wide,
		"mixed/日本語/" + wide, "a" + wide, strings.Repeat("é", 100), "👨‍👩‍👧‍👦 family notes.md",
	} {
		for max := -2; max <= 130; max++ {
			got := elideMiddle(in, max) // must not panic
			if max > 0 && width(got) > max {
				t.Fatalf("elideMiddle(%q, %d) = %q is %d columns", in, max, got, width(got))
			}
			if max <= 0 && got != "" {
				t.Fatalf("elideMiddle(%q, %d) = %q", in, max, got)
			}
			if width(in) <= max && got != in {
				t.Fatalf("elideMiddle(%q, %d) changed a path that fits: %q", in, max, got)
			}
			if width(in) > max && max >= 12 && !strings.Contains(got, "…") {
				t.Fatalf("elideMiddle(%q, %d) = %q has no ellipsis", in, max, got)
			}
		}
	}
	// The file name end survives.
	if got := elideMiddle(wide, 24); !strings.HasSuffix(got, ".md") {
		t.Errorf("the end of the name is gone: %q", got)
	}
}

// A file named in wide characters is cited at every ordinary terminal width
// without a crash and without a line running past the edge.
func TestRailWithWideCharacterFileName(t *testing.T) {
	name := strings.Repeat("資料", 15) + ".md"
	ex := &exchange{
		question: "q", state: stDone, body: bodyPassages,
		hits:  []search.Hit{{Hit: index.Hit{Path: "メモ/" + name, FirstLine: 1, LastLine: 3, Text: "本文"}}},
		cited: []int{1},
	}
	a := New(Env{})
	a.screen = scrChat
	a.rootPath = "/home/ユーザー/" + strings.Repeat("ノート", 20)
	a.tr.items = []*exchange{ex}
	a.tr.selected = 0
	for w := 40; w <= 130; w++ {
		a.w, a.h = w, 20
		for _, f := range []focus{focusInput, focusTranscript} {
			a.focus = f
			checkWidth(t, a.View().Content, w)
		}
		a.src = sourceView{hit: ex.hits[0], number: 1}
		a.screen = scrSource
		checkWidth(t, a.View().Content, w)
		a.screen = scrIndexing
		checkWidth(t, a.View().Content, w)
		a.screen = scrChat
	}
}

func FuzzElideMiddle(f *testing.F) {
	f.Add("projects/日本語/file.md", 20)
	f.Fuzz(func(t *testing.T, s string, max int) {
		if max > 500 || max < -5 || len(s) > 2000 {
			return
		}
		got := elideMiddle(safetextLine(s), max)
		if max > 0 && width(got) > max {
			t.Fatalf("%d columns for max %d: %q", width(got), max, got)
		}
	})
}

// wrap never returns a line wider than asked, whatever the text.
func TestWrapNeverExceedsWidth(t *testing.T) {
	for _, text := range []string{
		strings.Repeat(" ", 300) + "- level",
		strings.Repeat("x", 500),
		"a\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\t\tb",
		strings.Repeat("日本語", 80),
		"word " + strings.Repeat(" ", 200) + " word",
		strings.Repeat("ab ", 200),
		"",
	} {
		for _, w := range []int{1, 7, 20, 78} {
			var joined strings.Builder
			for i, line := range wrap(text, w) {
				if n := width(line); n > w && !(w == 1 && n == 2) { // a wide character cannot fit one column
					t.Fatalf("width %d: line %d is %d columns: %q", w, i, n, line)
				}
				joined.WriteString(line)
			}
			want := strings.ReplaceAll(strings.ReplaceAll(text, "\t", "    "), " ", "")
			if got := strings.ReplaceAll(joined.String(), " ", ""); got != want {
				t.Fatalf("width %d: text was lost or changed: %q", w, got)
			}
		}
	}
}

func safetextLine(s string) string { return safetext.Line(s) }
