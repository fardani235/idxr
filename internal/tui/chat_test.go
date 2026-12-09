package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/llm/llmtest"
	"idxr/internal/search"
)

// localWorld is a configured world whose chat backend is a fake local
// service that answers with the given tokens.
func localWorld(t *testing.T, tokens ...string) (*world, *llmtest.Server) {
	t.Helper()
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	t.Cleanup(srv.Close)
	if len(tokens) > 0 {
		srv.Answer = func([]llmtest.ChatMessage) []string { return tokens }
	}
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend = config.ChatLocal
		c.Chat.LocalModel = "qwen2.5-coder:3b"
	})
	return w, srv
}

func last(lines []string, n int) string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// The tool works without any model: ranked, cited passages and a notice.
func TestNoModelShowsRankedPassages(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 40)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	screen := h.screen()
	if ex.body != bodyPassages || len(ex.cited) == 0 {
		t.Fatalf("body %v cited %v", ex.body, ex.cited)
	}
	for _, want := range []string{
		"[1] ## Decision We decided on usage tiers with a floor.",
		"No chat model is configured. Showing search results instead of a written",
		"Sources",
		"[1] pricing.md  lines 5–10",
		"search results, no model",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	checkWidth(t, screen, 80)

	// A PDF passage is cited by page.
	ex = h.ask("fusion constant")
	if ex.hits[0].Path != "paper.pdf" || ex.hits[0].Page != 2 {
		t.Fatalf("first hit %+v", ex.hits[0])
	}
	if !strings.Contains(h.screen(), "[1] paper.pdf  page 2") {
		t.Fatalf("no page locator:\n%s", h.screen())
	}
}

// Empty retrieval is answered honestly: no citations, and the model is not
// asked to make something up.
func TestNothingRelevant(t *testing.T) {
	w, srv := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	ex := h.ask("xylophone quasar nebula")
	screen := h.screen()
	if ex.body != bodyNothing || len(ex.cited) != 0 || len(ex.hits) != 0 {
		t.Fatalf("exchange %+v", ex)
	}
	if !strings.Contains(screen, "Nothing relevant to that question was found in this folder.") {
		t.Fatalf("no honest reply:\n%s", screen)
	}
	if strings.Contains(last(strings.Split(screen, "\n"), 12), "Sources") || regexp.MustCompile(`\[\d+\]`).MatchString(last(strings.Split(screen, "\n"), 12)) {
		t.Fatalf("citations shown for an empty retrieval:\n%s", screen)
	}
	if n := srv.Count("/api/chat"); n != 0 {
		t.Fatalf("the model was called %d times with nothing to cite", n)
	}
}

// Task 7.2: tokens appear as they arrive; cancel keeps the partial text and
// returns focus to the input.
func TestStreamingAndCancel(t *testing.T) {
	w, srv := localWorld(t, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(80, 24)
	h.untilChat()

	h.typeText("what did we decide about pricing")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	if !h.app.asking || h.app.current.state != stStreaming {
		t.Fatal("not streaming")
	}
	if !strings.Contains(h.screen(), "Usage tiers") || !strings.Contains(h.screen(), waitingLine) {
		t.Fatalf("tokens are not on screen while streaming:\n%s", h.screen())
	}

	// While generating, another question cannot be submitted.
	h.typeText("x")
	h.keys("enter", "backspace")
	if len(h.app.tr.items) != 2 {
		t.Fatal("a second question started during generation")
	}

	h.keys("esc")
	if h.app.asking || h.app.focus != focusInput || !h.app.input.Focused() {
		t.Fatalf("after cancel: asking=%v focus=%v", h.app.asking, h.app.focus)
	}
	h.settle()
	screen := h.screen()
	if !strings.Contains(screen, "Usage tiers") || !strings.Contains(screen, "Stopped. The text above is partial.") {
		t.Fatalf("partial text was not kept:\n%s", screen)
	}
	if strings.Contains(screen, "never") {
		t.Fatalf("text arrived after the cancel:\n%s", screen)
	}

	// The input takes a new question, which runs to completion.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 0 })
	ex := h.ask("fusion constant")
	if ex.raw != "Usage tiers never seen" || ex.state != stDone {
		t.Fatalf("second question: %q state %v", ex.raw, ex.state)
	}

	// ctrl+c during generation stops it instead of quitting.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 1 })
	h.typeText("pricing floor")
	h.keys("enter")
	h.until("one token", func() bool { return h.app.current != nil && h.app.current.raw != "" })
	h.keys("ctrl+c")
	if h.quit || h.app.asking {
		t.Fatal("ctrl+c during generation quit the program")
	}
	h.keys("ctrl+c")
	h.settle()
	if !h.quit {
		t.Fatal("ctrl+c at the prompt did not quit")
	}
}

const goAnswer = "The health endpoint is a small handler [1].\n\n```go\nfunc healthz(w http.ResponseWriter, r *http.Request) {\n\tw.WriteHeader(http.StatusOK)\n\tfmt.Fprintln(w, \"ok\")\n}\n```\n\n" +
	"Rollback is a redeploy of the previous image tag, and database migrations are forward only, so a rollback never runs a down migration [2]."

// visible makes escape sequences readable in a golden file.
func visible(s string) string { return strings.ReplaceAll(s, "\x1b", `\e`) }

// Task 7.3: the finished answer is rendered with Glamour and its Go block is
// highlighted by Chroma. Golden at 80 columns, with the escape sequences.
func TestRenderedAnswerGolden(t *testing.T) {
	w, _ := localWorld(t, strings.SplitAfter(goAnswer, " ")...)
	h := w.start(80, 40)
	h.untilChat()
	ex := h.ask("health check handler and rollback of a deploy")
	if ex.body != bodyProse {
		t.Fatalf("body %v notes %v", ex.body, noteTexts(ex))
	}
	lines := ex.lines(80, true, false, h.app.th, h.app.md)
	golden(t, "answer_80.golden", visible(strings.Join(lines, "\n"))+"\n")

	text := plain(strings.Join(lines, "\n"))
	// No code line is lost or cut.
	for _, code := range []string{
		"func healthz(w http.ResponseWriter, r *http.Request) {",
		"    w.WriteHeader(http.StatusOK)",
		`    fmt.Fprintln(w, "ok")`,
		"}",
	} {
		if !strings.Contains(text, "  "+code+"\n") {
			t.Errorf("code line missing or changed: %q\n%s", code, text)
		}
	}
	// The paragraph wraps inside the width.
	checkWidth(t, text, 80)
	if !strings.Contains(text, "database migrations are\n  forward only, so a rollback never runs a down migration [2].") {
		t.Errorf("paragraph is not wrapped as expected:\n%s", text)
	}
	// The code is highlighted: the keyword and the string differ in colour.
	raw := strings.Join(lines, "\n")
	kw := regexp.MustCompile(`\x1b\[([0-9;]+)mfunc\x1b`).FindStringSubmatch(raw)
	str := regexp.MustCompile(`\x1b\[([0-9;]+)m"ok"\x1b`).FindStringSubmatch(raw)
	if kw == nil || str == nil || kw[1] == str[1] {
		t.Errorf("no syntax highlighting: keyword %v string %v", kw, str)
	}
	// While streaming the text was plain; the rendered form replaced it.
	if strings.Contains(text, "```") {
		t.Error("the fence markers are still shown after rendering")
	}
}

// A code line with no place to break is wrapped, never cut.
func TestLongCodeLineIsWrappedNotTruncated(t *testing.T) {
	long := "x := \"" + strings.Repeat("abcdefghij", 20) + "\""
	w, _ := localWorld(t, "See [1].\n\n```go\n"+long+"\n```\n")
	h := w.start(60, 30)
	h.untilChat()
	ex := h.ask("pricing")
	text := plain(strings.Join(ex.lines(60, true, false, h.app.th, h.app.md), "\n"))
	checkWidth(t, text, 60)
	joined := strings.ReplaceAll(strings.ReplaceAll(text, "\n", ""), " ", "")
	if !strings.Contains(joined, strings.ReplaceAll(long, " ", "")) {
		t.Fatalf("part of the code line is gone:\n%s", text)
	}
}

// An invented citation is removed and the answer is marked.
func TestInventedCitationIsRemoved(t *testing.T) {
	w, _ := localWorld(t, "Usage tiers with a floor [1]. ", "The moon is cheese [9].")
	h := w.start(80, 30)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	screen := h.screen()
	if strings.Contains(screen, "[9]") {
		t.Fatalf("the invented marker is shown:\n%s", screen)
	}
	if !strings.Contains(screen, "The moon is cheese.") || !strings.Contains(screen, "Unsupported reference:") {
		t.Fatalf("the answer is not marked:\n%s", screen)
	}
	if len(ex.cited) != 1 || ex.cited[0] != 1 || ex.cited[0] > len(ex.hits) {
		t.Fatalf("cited %v with %d sources", ex.cited, len(ex.hits))
	}
	// Every listed citation refers to a chunk that was in the prompt.
	for _, n := range ex.cited {
		if n < 1 || n > len(ex.hits) {
			t.Fatalf("citation %d has no chunk", n)
		}
	}
}

const longPath = "projects/archive/2024/quarterly-planning/long-directory-name-for-rail-test/pricing-decision-record.md"

// threeAnswers asks three questions against a world with one long path.
func threeAnswers(t *testing.T, width int) *harness {
	t.Helper()
	w, _ := localWorld(t)
	w.write(longPath, "# Record\n\nThe pricing decision record says the quorum voted for usage tiers.\n")
	h := w.start(width, 50)
	h.untilChat()
	h.ask("quorum pricing decision record")
	h.ask("rollback of a deploy")
	h.ask("fusion constant")
	return h
}

// Task 7.5: the selected answer shows the full rail, the others one line;
// paths are shortened in the middle at 80 columns.
func TestCitationRailGolden(t *testing.T) {
	needPdftotext(t)
	for _, width := range []int{80, 120} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			h := threeAnswers(t, width)
			// Focus the transcript and select the first answer.
			h.keys("tab", "[", "[")
			screen := h.screen()
			golden(t, fmt.Sprintf("rail_%d.golden", width), screen+"\n")
			checkWidth(t, screen, width)

			if h.app.tr.selected != 1 {
				t.Fatalf("selected item %d, want the first answer", h.app.tr.selected)
			}
			// The first answer's rail is full; the third is one line.
			first := screen[strings.Index(screen, "quorum pricing decision record"):strings.Index(screen, "▌ rollback of a deploy")]
			third := screen[strings.Index(screen, "▌ fusion constant"):]
			if !strings.Contains(first, "Sources") || !regexp.MustCompile(`▸ \[1\] `).MatchString(first) {
				t.Errorf("selected answer has no full rail:\n%s", first)
			}
			if !regexp.MustCompile(`▪ \d+ sources?`).MatchString(third) || strings.Contains(third, "Sources\n") {
				t.Errorf("an unselected answer is not collapsed:\n%s", third)
			}
			// Every rail entry keeps its number and locator.
			entry := regexp.MustCompile(`^\s+(?:▸ )?\[(\d+)\] (\S+)  ((?:lines? \d+(?:–\d+)?)|(?:page \d+))$`)
			entries := 0
			for _, l := range strings.Split(first, "\n") {
				if strings.Contains(l, "] ") && strings.Contains(l, ".md") && !strings.HasPrefix(strings.TrimSpace(l), "[1] #") {
					if m := entry.FindStringSubmatch(l); m != nil {
						entries++
						if width == 80 && strings.Contains(m[2], "pricing-decision-record.md") && !strings.Contains(m[2], "…") {
							t.Errorf("the long path is not shortened at 80 columns: %q", l)
						}
						if width == 120 && m[2] == longPath {
							entries += 100 // seen in full
						}
					}
				}
			}
			if width == 80 && entries == 0 {
				t.Errorf("no rail entry with number and locator:\n%s", first)
			}
			if width == 120 && entries < 100 {
				t.Errorf("the long path is not shown in full at 120 columns:\n%s", first)
			}
			if width == 80 && !strings.Contains(first, "…") {
				t.Errorf("nothing is shortened at 80 columns:\n%s", first)
			}
		})
	}
}

// Task 7.6: tab forward, esc back, j/k between citations, [ and ] between
// answers, enter to open.
func TestFocusAndKeys(t *testing.T) {
	needPdftotext(t)
	h := threeAnswers(t, 100)
	app := h.app
	// The transcript holds the indexing notice, the first answer, the line
	// that says the conversation is kept, and the other two answers.
	if app.focus != focusInput || app.tr.selected != 4 {
		t.Fatalf("start: focus %v selected %d", app.focus, app.tr.selected)
	}
	// Typing j or [ in the input types; it does not navigate.
	h.typeText("j[")
	if app.input.Value() != "j[" || app.tr.selected != 4 {
		t.Fatalf("input swallowed keys: %q", app.input.Value())
	}
	h.keys("backspace", "backspace")

	h.keys("tab")
	if app.focus != focusTranscript {
		t.Fatal("tab did not focus the transcript")
	}
	// Select the second answer, which has several citations.
	h.keys("[")
	ex := app.tr.selectedExchange()
	if app.tr.selected != 3 || ex.question != "rollback of a deploy" || len(ex.cited) < 2 {
		t.Fatalf("selected %d %q cited %v", app.tr.selected, ex.question, ex.cited)
	}
	h.keys("j")
	if ex.selCit != 1 {
		t.Fatalf("j selected citation index %d", ex.selCit)
	}
	h.keys("k", "k", "j")
	if ex.selCit != 1 {
		t.Fatalf("k/j: citation index %d", ex.selCit)
	}

	// Open citation two.
	h.keys("enter")
	h.until("the source view", func() bool { return app.screen == scrSource && !app.src.loading })
	want := ex.hits[ex.cited[1]-1]
	if app.src.number != ex.cited[1] || app.src.hit.Path != want.Path {
		t.Fatalf("opened citation %d (%s)", app.src.number, app.src.hit.Path)
	}
	if !strings.Contains(h.screen(), fmt.Sprintf("citation [%d]", ex.cited[1])) {
		t.Fatalf("source view header:\n%s", h.screen())
	}
	// Return: same answer, same citation, transcript still focused.
	h.keys("esc")
	if app.screen != scrChat || app.focus != focusTranscript || app.tr.selected != 3 || ex.selCit != 1 {
		t.Fatalf("after esc: screen %v focus %v selected %d citation %d", app.screen, app.focus, app.tr.selected, ex.selCit)
	}
	if !regexp.MustCompile(fmt.Sprintf(`▸ \[%d\] `, ex.cited[1])).MatchString(h.screen()) {
		t.Fatalf("the cursor is not on the citation that was opened:\n%s", h.screen())
	}

	// Change the selected answer and come back.
	h.keys("[")
	if app.tr.selected != 1 {
		t.Fatalf("[ selected %d", app.tr.selected)
	}
	h.keys("[")
	if app.tr.selected != 1 {
		t.Fatal("[ moved past the first answer")
	}
	h.keys("]", "]", "]")
	if app.tr.selected != 4 {
		t.Fatalf("] selected %d", app.tr.selected)
	}
	// Tab from the transcript moves forward into the source view.
	h.keys("tab")
	h.until("the source view", func() bool { return app.screen == scrSource && !app.src.loading })
	h.keys("esc", "esc")
	if app.screen != scrChat || app.focus != focusInput || !app.input.Focused() {
		t.Fatalf("esc did not return to the input: focus %v", app.focus)
	}
}

// Task 7.7: the source view for Markdown lines and for a PDF page.
func TestSourceViewGolden(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 16)
	h.untilChat()

	// Markdown: the Health check section of deploy.md, lines 5 to 15.
	ex := h.ask("healthz handler")
	if ex.hits[0].Path != "projects/deploy.md" || ex.hits[0].FirstLine != 5 || ex.hits[0].LastLine != 15 {
		t.Fatalf("first hit %+v", ex.hits[0])
	}
	h.keys("tab", "enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	screen := h.screen()
	golden(t, "source_markdown.golden", screen+"\n")
	checkWidth(t, screen, 80)
	// The title names the section the passage sits in, shortened to fit, and
	// keeps the file, the lines, and the citation number whole.
	if title := strings.Split(screen, "\n")[0]; !strings.HasPrefix(title, " projects/deploy.md · Deploy ch") ||
		!strings.HasSuffix(title, "Health check · lines 5–15 · citation [1]") {
		t.Errorf("header:\n%s", screen)
	}
	// The cited lines are visible and marked; lines outside are not marked.
	for _, want := range []string{"▌  5 │ ## Health check", "▌  9 │ ```go", "   3 │ Steps for a production deploy"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	// Scroll past the cited range without leaving the view.
	h.keys("pgdown", "j", "j", "j")
	past := h.screen()
	golden(t, "source_markdown_scrolled.golden", past+"\n")
	if h.app.screen != scrSource || !strings.Contains(past, "  16 │ ## Rollback") || strings.Contains(past, "▌") {
		t.Errorf("after scrolling:\n%s", past)
	}
	// g returns to the cited passage.
	h.keys("G", "g")
	if !strings.Contains(h.screen(), "▌  5 │ ## Health check") {
		t.Errorf("g did not return to the passage:\n%s", h.screen())
	}
	h.keys("esc", "esc")

	// PDF: page text, with the page number stated and no line numbers.
	if ex = h.ask("fusion constant"); ex.hits[0].Page != 2 {
		t.Fatalf("first hit %+v", ex.hits[0])
	}
	h.keys("tab", "enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	screen = h.screen()
	golden(t, "source_pdf.golden", screen+"\n")
	if !strings.Contains(screen, "paper.pdf · page 2 of 3 · citation [1]") {
		t.Errorf("the page number is not stated:\n%s", screen)
	}
	if !strings.Contains(screen, "▌  │ The fusion constant is sixty, which needs no score calibration.") {
		t.Errorf("the page text is not shown and marked:\n%s", screen)
	}
	if regexp.MustCompile(`\d+ │`).MatchString(screen) {
		t.Errorf("line numbers were invented for a PDF:\n%s", screen)
	}
	if strings.Contains(screen, "Retrieval Notes") || strings.Contains(screen, "zeppelin") {
		t.Errorf("text from another page is shown:\n%s", screen)
	}
}

// Task 7.8: a note edited after indexing is disclosed as changed, with the
// current text and a re-index on offer, instead of showing shifted lines.
func TestStaleCitationIsDisclosed(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(90, 24)
	h.untilChat()
	ex := h.ask("usage tiers floor decision")
	if ex.hits[0].Path != "pricing.md" || ex.hits[0].FirstLine != 5 {
		t.Fatalf("first hit %+v", ex.hits[0])
	}

	// Edit the cited note: three new lines at the top shift everything down.
	path := filepath.Join(w.notes, "pricing.md")
	old, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append([]byte("Draft.\nNot final.\n\n"), old...), 0o644); err != nil {
		t.Fatal(err)
	}

	h.keys("tab", "enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	screen := h.screen()
	if !strings.Contains(screen, "This file changed since it was indexed. Showing the passage as it was indexed.") {
		t.Fatalf("the change is not disclosed:\n%s", screen)
	}
	if !strings.Contains(screen, "c current file text · r re-index") {
		t.Fatalf("current text and re-index are not offered:\n%s", screen)
	}
	// The passage is shown as indexed, with its indexed line numbers. The
	// shifted file's line 5 ("Notes from the third quarter…") is not passed
	// off as the citation.
	if !strings.Contains(screen, "▌  5 │ ## Decision") || strings.Contains(screen, "Notes from the third quarter") {
		t.Fatalf("shifted lines are shown as the citation:\n%s", screen)
	}

	// c: the current file, with the passage found at its new lines.
	h.keys("c")
	screen = h.screen()
	if !strings.Contains(screen, "Current file text. The cited passage is unchanged and is now at lines 8–13.") {
		t.Fatalf("current text view:\n%s", screen)
	}
	if !strings.Contains(screen, "▌  8 │ ## Decision") {
		t.Fatalf("the passage is not marked at its new place:\n%s", screen)
	}
	h.keys("c")
	if !strings.Contains(h.screen(), "▌  5 │ ## Decision") {
		t.Fatal("c did not toggle back")
	}

	// r: re-index, then the same question cites the new lines.
	runs := h.app.idxRun
	h.keys("r")
	h.until("re-index", func() bool { return h.app.idxRun == runs+1 && h.app.screen == scrChat })
	ex = h.ask("usage tiers floor decision")
	if ex.hits[0].FirstLine != 8 {
		t.Fatalf("after re-index the passage is cited at line %d", ex.hits[0].FirstLine)
	}
	h.keys("tab", "enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	if strings.Contains(h.screen(), "changed since") || !strings.Contains(h.screen(), "▌  8 │ ## Decision") {
		t.Fatalf("fresh citation:\n%s", h.screen())
	}
	h.keys("esc")

	// The passage itself rewritten: the current view says it is gone.
	os.WriteFile(path, []byte("# Pricing\n\nEverything was rewritten and nothing of the old text remains here.\n"), 0o644)
	h.keys("enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	h.keys("c")
	if !strings.Contains(strings.Join(strings.Fields(h.screen()), " "), "The cited passage is no longer in the file in the form it was indexed.") {
		t.Fatalf("rewritten passage:\n%s", h.screen())
	}
	h.keys("esc")

	// The file deleted: said so, with the indexed passage still readable.
	os.Remove(path)
	h.keys("enter")
	h.until("the source view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	if !strings.Contains(h.screen(), "This file can no longer be read.") || !strings.Contains(h.screen(), "## Decision") {
		t.Fatalf("deleted file:\n%s", h.screen())
	}
}

// Task 7.9: the status line after one answer.
func TestStatusLineGolden(t *testing.T) {
	needPdftotext(t)
	w, _ := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	lines := strings.Split(h.screen(), "\n")
	if got := strings.Join(strings.Fields(lines[len(lines)-1]), " "); got != "~/notes · 4 files · 12 passages · keyword qwen2.5-coder:3b (local)" {
		t.Errorf("status before any answer: %q", got)
	}
	h.ask("what did we decide about pricing")
	screen := h.screen()
	golden(t, "status_80.golden", screen+"\n")
	lines = strings.Split(screen, "\n")
	status := lines[len(lines)-1]
	if width(status) > 80 {
		t.Errorf("status line is %d columns", width(status))
	}
	for _, want := range []string{"~/notes", "4 files", "12 passages", "keyword", "qwen2.5-coder:3b (local)"} {
		if !strings.Contains(status, want) {
			t.Errorf("status line lacks %q: %q", want, status)
		}
	}
	// A narrow terminal shortens the folder, not the counts or the model.
	h.send(tea.WindowSizeMsg{Width: 60, Height: 24})
	lines = strings.Split(h.screen(), "\n")
	status = lines[len(lines)-1]
	if width(status) > 60 || !strings.Contains(status, "qwen2.5-coder:3b (local)") || !strings.Contains(status, "4 files · 12 passages · keyword") {
		t.Errorf("narrow status line: %q", status)
	}
}

// Follow-up questions: the retrieval query carries the previous question,
// and the prompt carries the previous exchange.
func TestFollowUpUsesRecentTurns(t *testing.T) {
	w, srv := localWorld(t)
	h := w.start(80, 30)
	h.untilChat()
	h.ask("what did we decide about pricing")
	ex := h.ask("and why?")
	if len(ex.hits) == 0 {
		t.Fatal("the follow-up retrieved nothing")
	}
	for _, hit := range ex.hits {
		if hit.Path != "pricing.md" {
			t.Fatalf("the follow-up retrieved %s, not the pricing note", hit.Path)
		}
	}
	reqs := srv.Requests()
	body := reqs[len(reqs)-1].Body
	for _, want := range []string{
		`{"role":"user","content":"what did we decide about pricing"}`,
		`{"role":"assistant","content":"The notes cover this [1]. More detail is in [2]."}`,
		`Question: and why?`,
		`\u003csource number=\"1\" file=\"pricing.md\"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("prompt lacks %s:\n%s", want, body)
		}
	}
	// Only retrieved chunks are in the prompt: as many sources as hits.
	if n := strings.Count(body, `\u003csource number=`); n != len(ex.hits) {
		t.Errorf("%d sources in the prompt for %d retrieved chunks", n, len(ex.hits))
	}
}

// A chat backend that fails falls back to the cited passages.
func TestChatFailureFallsBackToPassages(t *testing.T) {
	w, srv := localWorld(t)
	h := w.start(80, 30)
	h.untilChat()
	srv.Close()
	ex := h.ask("what did we decide about pricing")
	if ex.body != bodyPassages || ex.model != "" {
		t.Fatalf("body %v model %q", ex.body, ex.model)
	}
	screen := h.screen()
	if !strings.Contains(screen, "The chat model failed (") || !strings.Contains(screen, "Showing search results instead.") {
		t.Fatalf("no fallback notice:\n%s", screen)
	}
	if !strings.Contains(screen, "[1] ## Decision") {
		t.Fatalf("no passages:\n%s", screen)
	}
}

// Hybrid search end to end in-process: a paraphrase finds the note through
// the vector ranking, and the answer's citations are processed.
func TestHybridSearchInChat(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string {
		return []string{"We charge through usage tiers [1].", " Also see [2, 42]."}
	}
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Search.Mode = config.SearchHybrid
	})
	h := w.start(100, 40)
	h.untilChat()
	if !strings.Contains(h.screen(), "Embedded 12 passages with nomic-embed-text.") || h.app.mode != search.ModeHybrid {
		t.Fatalf("not embedded:\n%s", h.screen())
	}
	// No word of this question is in pricing.md's Decision section title or
	// first sentence; "money" and "charge" reach it by meaning.
	ex := h.ask("zeppelin and how much money do we charge")
	var vectorOnly, keyword bool
	for _, hit := range ex.hits {
		if hit.Path == "pricing.md" && hit.InVector && !hit.InKeyword {
			vectorOnly = true
		}
		if hit.Path == "paper.pdf" && hit.InKeyword {
			keyword = true
		}
	}
	if !vectorOnly || !keyword {
		t.Fatalf("merged list lacks a vector-only pricing hit (%v) or the keyword hit (%v): %+v", vectorOnly, keyword, hitSummary(ex))
	}
	screen := h.screen()
	if !strings.Contains(screen, "Also see [2].") || strings.Contains(screen, "42") || !strings.Contains(screen, "Unsupported reference") {
		t.Fatalf("citations were not processed:\n%s", screen)
	}
	if !strings.Contains(screen, "keyword + meaning") {
		t.Fatalf("status line:\n%s", screen)
	}
}

func hitSummary(ex *exchange) []string {
	var out []string
	for _, h := range ex.hits {
		out = append(out, fmt.Sprintf("%s kw=%v vec=%v", h.Path, h.InKeyword, h.InVector))
	}
	return out
}

// The embedding backend dies after indexing: questions still work, and the
// failure is reported once with the address.
func TestEmbeddingBackendDownAtQuestionTime(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Search.Mode = config.SearchHybrid
	})
	h := w.start(100, 40)
	h.untilChat()
	url := srv.URL
	srv.Close()
	first := h.ask("pricing")
	second := h.ask("rollback")
	notes := strings.Join(append(noteTexts(first), noteTexts(second)...), "\n")
	if strings.Count(notes, "Embedding backend "+url+" failed") != 1 {
		t.Fatalf("the failure was not reported exactly once:\n%s", notes)
	}
	if len(first.hits) == 0 || len(second.hits) == 0 || h.app.mode != search.ModeKeyword {
		t.Fatal("keyword search did not carry on")
	}
}

// Indexing can be cancelled from its progress view; the previous index
// keeps answering.
func TestCancelIndexingKeepsPreviousIndex(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.configure(nil)
	h := w.start(80, 30)
	h.untilChat()
	chunks := h.app.chunks

	// Make the next run hang on a PDF, then start it and cancel.
	slow := filepath.Join(t.TempDir(), "pdftotext")
	os.WriteFile(slow, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)
	h.app.env.PDF = extract.PDFExtractor{Program: slow}
	future := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(w.notes, "paper.pdf"), future, future)
	h.keys("ctrl+r")
	if h.app.screen != scrIndexing {
		t.Fatal("no progress view")
	}
	h.settle()
	if !strings.Contains(h.screen(), "/6 files") || !strings.Contains(h.screen(), "esc cancel") {
		t.Fatalf("progress view:\n%s", h.screen())
	}
	start := time.Now()
	h.keys("esc")
	h.untilChat()
	if time.Since(start) > 10*time.Second {
		t.Fatal("cancel did not stop the run promptly")
	}
	if !strings.Contains(h.screen(), "Indexing was cancelled. The previous index is still in use") {
		t.Fatalf("no cancel notice:\n%s", h.screen())
	}
	if h.app.chunks != chunks {
		t.Fatalf("chunk count changed from %d to %d", chunks, h.app.chunks)
	}
	ex := h.ask("fusion constant")
	if len(ex.hits) == 0 || ex.hits[0].Path != "paper.pdf" {
		t.Fatalf("the previous index does not answer: %+v", hitSummary(ex))
	}
}
