package export

import (
	"strings"
	"testing"
	"time"
)

// An answer of the largest size the pipeline keeps is exported in bounded
// time, whatever it is made of.
func TestLargeHostileAnswerIsExportedQuickly(t *testing.T) {
	if raceDetector || testing.Short() {
		t.Skip("a timing test: not run with the race detector or in short mode")
	}
	const size = 512 << 10
	fill := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	for name, answer := range map[string]string{
		"tags and backticks": fill("`<a "),
		"open brackets":      fill("["),
		"bang brackets":      fill("!["),
		"nested quotes":      fill(strings.Repeat("> ", 60) + "<b>\n"),
		"nested lists":       fill(strings.Repeat("- ", 60) + "x\n"),
		"backtick runs":      fill("` `` ``` ```` "),
		"definitions":        fill("[a]: b\n"),
		"stars":              fill("*a **b "),
		"comment opens":      fill("<!-- "),
		"fences":             fill("```\n<x>\n"),
		"links":              fill("[a](b"),
		"pipes":              fill("|a|b|\n|-|-|\n"),
		"link ends":          fill("]("),
		"images":             fill("![a](b"),
		"angle links":        fill("[a](<b"),
		"titles":             fill("[a](b \"c"),
		"reference links":    fill("[a][b"),
		"autolinks":          fill("<http://a "),
		"emphasis runs":      fill("_*~"),
		"entities":           fill("&a"),
		"spaces":             fill("    \n"),
		"setext":             fill("a\n=\n"),
		"html attributes":    fill("<a b='"),
	} {
		start := time.Now()
		doc := Markdown(Answer{Question: "q", Answer: answer, Sources: []Source{floor()}})
		took := time.Since(start)
		t.Logf("%-20s %8s  %d bytes", name, took.Round(time.Millisecond), len(doc))
		if took > 10*time.Second {
			t.Errorf("%s: the export took %s", name, took)
		}
	}
}
