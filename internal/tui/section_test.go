package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/ask"
	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// rerank-diversity-expansion: the source view opens at the section, and the
// note for a re-ranking call that fell back.

// tallNote is a note whose "Tall" section is cut into two passages. The word
// xebec is in its last line, and so in the second passage only.
func tallNote() (text string, heading, first, last int) {
	var b strings.Builder
	b.WriteString("# Notes\n\nA short opening part of the note.\n\n## Before\n\nA small section before the tall one.\n\n")
	heading = strings.Count(b.String(), "\n") + 1
	b.WriteString("## Tall\n\n")
	for i := 0; i < 24; i++ {
		fmt.Fprintf(&b, "Line %02d of the tall section is filler text about nothing in particular.\n", i)
	}
	b.WriteString("The last line of the tall section names the xebec.\n")
	last = strings.Count(b.String(), "\n")
	b.WriteString("\n## After\n\nA small section after the tall one.\n")
	return b.String(), heading, 0, last
}

// 4.2: a Markdown citation opens at its section. The title names the
// section's heading; the passage is marked and the rest of the section is
// not; and when the passage starts too far into the section to be on screen
// from its heading, the view opens at the passage, with the whole file still
// there to scroll through.
func TestSourceViewOpensAtTheSection(t *testing.T) {
	w := newWorld(t)
	note, heading, _, last := tallNote()
	w.write("tall.md", note)
	w.configure(nil)
	h := w.start(100, 44)
	h.untilChat()

	ex := h.ask("xebec")
	hit := ex.hits[0]
	if hit.Path != "tall.md" || !hit.HasSection() || hit.SectionFirstLine != heading || hit.LastLine < last ||
		hit.FirstLine <= heading+10 || hit.SectionHeading != "Notes / Tall" {
		t.Fatalf("fixture: hit %+v, the section starts at line %d", hit.Hit, heading)
	}
	open := func() string {
		t.Helper()
		h.keys("enter")
		h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
		return h.screen()
	}
	h.keys("tab")
	screen := open()
	checkWidth(t, screen, 100)

	// The title: the file, the section's heading, the passage's lines.
	title := strings.Split(screen, "\n")[0]
	if want := fmt.Sprintf(" tall.md · Notes / Tall · lines %d–%d · citation [1]", hit.FirstLine, hit.LastLine); title != want {
		t.Fatalf("title %q, want %q", title, want)
	}
	// The view opens at the section: its heading is on screen, two lines
	// from the top, and it is not marked.
	if h.app.src.offset != heading-1-2 {
		t.Fatalf("offset %d, the section's heading is line %d", h.app.src.offset, heading)
	}
	headingLine := fmt.Sprintf("  %2d │ ## Tall", heading)
	if !strings.Contains(screen, headingLine) {
		t.Fatalf("the section's heading is not shown unmarked as %q:\n%s", headingLine, screen)
	}
	// The passage is marked, from its first line to its last; the part of
	// the section before it is not.
	marked := map[int]bool{}
	for _, l := range strings.Split(screen, "\n") {
		var n int
		if rest, ok := strings.CutPrefix(l, "▌ "); ok {
			if _, err := fmt.Sscanf(strings.TrimSpace(rest), "%d", &n); err == nil {
				marked[n] = true
			}
		}
	}
	for n := heading; n <= hit.LastLine+2; n++ {
		if want := n >= hit.FirstLine && n <= hit.LastLine; marked[n] != want {
			t.Fatalf("line %d marked %v, want %v:\n%s", n, marked[n], want, screen)
		}
	}
	if !strings.Contains(screen, "names the xebec.") {
		t.Fatalf("the cited line is not visible:\n%s", screen)
	}

	// The whole file is loaded: scrolling up reaches its first line, and g
	// returns to where the view opened.
	h.keys("pgup", "pgup")
	if !strings.Contains(h.screen(), "   1 │ # Notes") {
		t.Fatalf("the top of the file is not reachable:\n%s", h.screen())
	}
	h.keys("G")
	if !strings.Contains(h.screen(), "A small section after the tall one.") {
		t.Fatalf("the end of the file is not reachable:\n%s", h.screen())
	}
	h.keys("g")
	if h.app.src.offset != heading-1-2 || h.screen() != screen {
		t.Fatalf("g did not return to the section:\n%s", h.screen())
	}
	h.keys("esc")

	// A terminal too short to show the passage from the section's heading:
	// the view opens at the passage, and the title still names the section.
	h.send(tea.WindowSizeMsg{Width: 100, Height: 16})
	screen = open()
	if h.app.src.offset != hit.FirstLine-1-2 {
		t.Fatalf("offset %d, the passage starts at line %d", h.app.src.offset, hit.FirstLine)
	}
	if strings.Contains(screen, "## Tall") || !strings.Contains(screen, fmt.Sprintf("▌ %2d │ Line", hit.FirstLine)) {
		t.Fatalf("the short view is not at the passage:\n%s", screen)
	}
	if !strings.HasPrefix(screen, " tall.md · Notes / Tall · lines ") {
		t.Fatalf("title:\n%s", screen)
	}
	// The heading is a few lines up.
	for range hit.FirstLine - heading {
		h.keys("k")
	}
	if !strings.Contains(h.screen(), headingLine) {
		t.Fatalf("the section's heading is not reachable by scrolling:\n%s", h.screen())
	}
	h.keys("g")
	if h.app.src.offset != hit.FirstLine-1-2 {
		t.Fatalf("g: offset %d", h.app.src.offset)
	}
	h.keys("esc")

	// A narrow terminal shortens the heading, not the lines or the number.
	h.send(tea.WindowSizeMsg{Width: 50, Height: 16})
	title = strings.Split(open(), "\n")[0]
	if width(title) > 50 || !strings.HasSuffix(title, fmt.Sprintf("· lines %d–%d · citation [1]", hit.FirstLine, hit.LastLine)) ||
		!strings.HasPrefix(title, " tall.md · ") || !strings.Contains(title, "…") {
		t.Fatalf("narrow title %q", title)
	}
	h.send(tea.WindowSizeMsg{Width: 40, Height: 16})
	title = strings.Split(h.screen(), "\n")[0]
	if width(title) > 40 || !strings.Contains(title, "citation [1]") || strings.Contains(title, "Tall") {
		t.Fatalf("very narrow title %q", title)
	}
	h.keys("esc")
	h.send(tea.WindowSizeMsg{Width: 100, Height: 44})

	// A stale file keeps the earlier behaviour: the passage as it was
	// indexed, all of it marked, the notice, and no section in the title.
	if err := os.WriteFile(filepath.Join(w.notes, "tall.md"), []byte("Draft.\n\n"+note), 0o644); err != nil {
		t.Fatal(err)
	}
	screen = open()
	if !strings.Contains(screen, "This file changed since it was indexed. Showing the passage as it was indexed.") {
		t.Fatalf("the change is not disclosed:\n%s", screen)
	}
	title = strings.Split(screen, "\n")[0]
	if want := fmt.Sprintf(" tall.md · lines %d–%d · citation [1]", hit.FirstLine, hit.LastLine); title != want {
		t.Fatalf("stale title %q, want %q", title, want)
	}
	if strings.Contains(screen, "## Tall") || !strings.Contains(screen, fmt.Sprintf("▌ %2d │ Line", hit.FirstLine+1)) || h.app.src.offset != 0 {
		t.Fatalf("the stale view shows more than the stored passage:\n%s", screen)
	}
}

// pagesPDF is a pdftotext stand-in that prints the given pages, or the one
// page asked for.
func pagesPDF(t *testing.T, pages ...string) extract.PDFExtractor {
	t.Helper()
	dir := t.TempDir()
	for i, p := range pages {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("page%d", i+1)), []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\ncat > /dev/null\n" +
		"if [ \"$4\" = \"-f\" ]; then cat '" + dir + "'/page\"$5\"; printf '\\f'; exit 0; fi\n" +
		"for p in '" + dir + "'/page*; do cat \"$p\"; printf '\\f'; done\n"
	program := filepath.Join(dir, "pdftotext")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return extract.PDFExtractor{Program: program}
}

// 4.2: a PDF citation opens its page. The page number is stated, the
// passage's lines are marked and the rest of the page is not, no line number
// is invented, and no other page is shown.
func TestSourceViewOpensThePDFPage(t *testing.T) {
	w := newWorld(t)
	var tall strings.Builder
	tall.WriteString("Method\n\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&tall, "Line %02d of the second page is filler text about nothing in particular.\n", i)
	}
	tall.WriteString("The last line of the second page names the dirigible.\n")
	w.write("long.pdf", "%PDF-1.4 stand-in; the fake extractor ignores it")
	w.env.PDF = pagesPDF(t, "The first page has enough text of its own, about the bassoon.\n", tall.String(), "A third page with enough text of its own, about the oboe.\n")
	w.configure(nil)
	h := w.start(100, 60)
	h.untilChat()

	ex := h.ask("dirigible")
	hit := ex.hits[0]
	if hit.Path != "long.pdf" || hit.Page != 2 || hit.CharStart == 0 || hit.SectionPage != 2 || hit.SectionCharStart != 0 {
		t.Fatalf("fixture: hit %+v", hit.Hit)
	}
	open := func() string {
		t.Helper()
		h.keys("enter")
		h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
		return h.screen()
	}
	h.keys("tab")
	screen := open()
	if title := strings.Split(screen, "\n")[0]; title != " long.pdf · page 2 of 3 · citation [1]" {
		t.Fatalf("title %q", title)
	}
	// Tall enough: the view opens at the top of the page.
	if h.app.src.offset != 0 || !strings.Contains(screen, "   │ Method") {
		t.Fatalf("the view is not at the top of the page (offset %d):\n%s", h.app.src.offset, screen)
	}
	for _, want := range []string{"▌  │ The last line of the second page names the dirigible.", "   │ Line 00 of the second page"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("screen lacks %q:\n%s", want, screen)
		}
	}
	// The marked lines are the passage: its text holds every one of them,
	// and the end of the first, where the passage starts inside a line.
	markedLines := 0
	for _, l := range strings.Split(screen, "\n") {
		if rest, ok := strings.CutPrefix(l, "▌  │ "); ok {
			markedLines++
			if markedLines == 1 {
				rest = rest[len(rest)-10:]
			}
			if !strings.Contains(hit.Text, rest) {
				t.Fatalf("a marked line is not in the passage: %q", rest)
			}
		}
	}
	if markedLines < 3 || markedLines > 25 {
		t.Fatalf("%d marked lines:\n%s", markedLines, screen)
	}
	if strings.Contains(screen, "bassoon") || strings.Contains(screen, "oboe") {
		t.Fatalf("another page is shown:\n%s", screen)
	}
	for _, l := range strings.Split(screen, "\n")[2:] {
		if strings.Contains(l, "│") && strings.TrimSpace(strings.TrimPrefix(strings.SplitN(l, "│", 2)[0], "▌")) != "" {
			t.Fatalf("a line number was invented for a PDF: %q", l)
		}
	}
	h.keys("esc")

	// Too short for the passage to be on screen from the top of the page:
	// the view opens at the passage, on the same page.
	h.send(tea.WindowSizeMsg{Width: 100, Height: 14})
	screen = open()
	if h.app.src.offset == 0 || strings.Contains(screen, "│ Method") || !strings.Contains(screen, "▌  │ ") ||
		!strings.HasPrefix(screen, " long.pdf · page 2 of 3 · citation [1]") {
		t.Fatalf("the short view (offset %d):\n%s", h.app.src.offset, screen)
	}
	h.keys("pgup", "pgup", "pgup", "pgup")
	if !strings.Contains(h.screen(), "   │ Method") || strings.Contains(h.screen(), "bassoon") {
		t.Fatalf("scrolling up does not stop at the top of the page:\n%s", h.screen())
	}
}

// 3.3: a re-ranking call that fell back adds a short note to the answer,
// built from the code; a call that ran, and re-ranking that is off, add none.
// Nothing the model wrote in a bad reply is shown.
func TestRerankFallbackNote(t *testing.T) {
	needPdftotext(t)
	const note = "The passages keep the order the search gave them."
	cases := []struct {
		name string
		on   bool
		// rank is the reply as written. swap and keep build one from the
		// request instead: an order of every candidate the call was shown,
		// which is more than the sources, with the first two exchanged or
		// as they came.
		rank       []string
		swap, keep bool
		fail       bool
		limit      bool
		want       string
		first      string // the file of source 1
		ranked     bool
	}{
		{name: "off", swap: true},
		{name: "ran", on: true, swap: true, ranked: true},
		{name: "ran unchanged", on: true, keep: true},
		{name: "unreadable", on: true, rank: []string{"I prefer the second one. \x1b[2J<script>"}, want: "Re-ranking returned no usable order. " + note},
		{name: "failed", on: true, fail: true, want: "Re-ranking failed. " + note},
		{name: "timeout", on: true, limit: true, swap: true, want: "Re-ranking took longer than its time limit. " + note},
	}
	var fused []string
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, srv := localWorld(t)
			var rerankCalls atomic.Int32
			srv.Answer = func(messages []llmtest.ChatMessage) []string {
				if len(messages) > 0 && messages[0].Content == llm.RerankPrompt {
					rerankCalls.Add(1)
					if c.limit {
						// Longer than the limit the test sets below.
						time.Sleep(700 * time.Millisecond)
					}
					if c.swap || c.keep {
						n := strings.Count(messages[len(messages)-1].Content, "<passage number=")
						order := make([]string, n)
						for i := range order {
							order[i] = fmt.Sprint(i + 1)
						}
						if c.swap && n > 1 {
							order[0], order[1] = order[1], order[0]
						}
						return []string{"[" + strings.Join(order, ",") + "]"}
					}
					return c.rank
				}
				return llmtest.DefaultAnswer(messages)
			}
			if c.fail {
				srv.FailWith("/api/chat", 1, 400, "", `{"error": "model exploded \u001b[2J"}`)
			}
			if c.limit {
				defer ask.SetRerankLimitForTest(60 * time.Millisecond)()
			}
			if c.on {
				cfg, _, err := config.Load(w.cfgPath)
				if err != nil {
					t.Fatal(err)
				}
				cfg.Search.Rerank = config.RerankOn
				if err := config.Save(w.cfgPath, cfg); err != nil {
					t.Fatal(err)
				}
			}
			h := w.start(100, 40)
			h.untilChat()
			ex := h.ask("what did we decide about pricing")
			if ex.body != bodyProse || len(ex.hits) != 3 {
				t.Fatalf("exchange %+v", ex)
			}
			var order []string
			for _, hit := range ex.hits {
				order = append(order, fmt.Sprintf("%s:%d", hit.Path, hit.FirstLine))
			}
			if c.name == "off" {
				fused = order
			}
			want := fused
			if c.ranked {
				want = []string{fused[1], fused[0], fused[2]}
			}
			if strings.Join(order, " ") != strings.Join(want, " ") {
				t.Fatalf("sources %v, want %v", order, want)
			}
			if c.on != (rerankCalls.Load() > 0 || c.fail) {
				t.Fatalf("%d re-ranking calls", rerankCalls.Load())
			}
			screen := strings.Join(strings.Fields(h.screen()), " ")
			if c.want == "" {
				if strings.Contains(screen, "Re-ranking") {
					t.Fatalf("a note without a fallback:\n%s", h.screen())
				}
			} else if !strings.Contains(screen, c.want) || strings.Count(screen, "Re-ranking") != 1 {
				t.Fatalf("the screen lacks %q:\n%s", c.want, h.screen())
			}
			for _, leak := range []string{"exploded", "I prefer", "<script>", "\x1b[2J"} {
				if strings.Contains(h.raw(), leak) {
					t.Fatalf("%q reached the screen", leak)
				}
			}
			checkWidth(t, h.screen(), 100)
		})
	}
}

// What fits is counted in rows of the screen. A section of a few long
// paragraphs is short in lines and tall on screen: the view opens at the
// section only when the passage is still on screen from there, and the
// marked passage is visible either way.
func TestSourceViewCountsWrappedRows(t *testing.T) {
	w := newWorld(t)
	var b strings.Builder
	b.WriteString("# Notes\n\nA short opening part of the note.\n\n## Tall\n\n")
	heading := strings.Count(b.String(), "\n") - 1
	for i := 0; i < 4; i++ {
		// One line of about 400 characters: five or six rows at 80 columns.
		for j := 0; j < 8; j++ {
			fmt.Fprintf(&b, "Paragraph %d sentence %d is filler about nothing at all. ", i, j)
		}
		b.WriteString("\n\n")
	}
	b.WriteString("The last line of the tall section names the xebec.\n")
	w.write("wide.md", b.String())
	w.configure(nil)
	h := w.start(80, 24)
	h.untilChat()

	ex := h.ask("xebec")
	hit := ex.hits[0]
	if hit.Path != "wide.md" || hit.SectionFirstLine != heading || hit.FirstLine <= heading || hit.FirstLine-heading > 12 {
		t.Fatalf("fixture: hit %+v, the section starts at line %d", hit.Hit, heading)
	}
	visibleMark := func(screen string) bool {
		return strings.Contains(screen, fmt.Sprintf("▌ %2d │ ", hit.FirstLine))
	}
	h.keys("tab", "enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	screen := h.screen()
	checkWidth(t, screen, 80)
	// In lines the passage is close to the heading; in rows it is not. The
	// view is at the passage, and its first line is on screen and marked.
	if !visibleMark(screen) {
		t.Fatalf("the cited passage is off screen (offset %d, passage at line %d):\n%s", h.app.src.offset, hit.FirstLine, screen)
	}
	if h.app.src.offset == heading-1-2 {
		t.Fatalf("the view opened at the section although the passage does not fit under it:\n%s", screen)
	}
	// A terminal tall enough for the rows opens at the section.
	h.keys("esc")
	h.send(tea.WindowSizeMsg{Width: 80, Height: 60})
	h.keys("enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	screen = h.screen()
	if h.app.src.offset != heading-1-2 || !visibleMark(screen) || !strings.Contains(screen, "│ ## Tall") {
		t.Fatalf("the tall view (offset %d):\n%s", h.app.src.offset, screen)
	}
	// Every size in between keeps the first cited line on screen, and g
	// brings it back after scrolling away.
	for height := 10; height <= 60; height += 3 {
		for _, width := range []int{40, 57, 80, 132} {
			h.send(tea.WindowSizeMsg{Width: width, Height: height})
			h.keys("G", "g")
			if screen := h.screen(); !visibleMark(screen) {
				t.Fatalf("%dx%d: the cited passage is off screen (offset %d):\n%s", width, height, h.app.src.offset, screen)
			}
		}
	}
}
