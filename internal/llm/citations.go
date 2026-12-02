package llm

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// citationRE matches one marker: [3], or a list such as [1, 2].
var citationRE = regexp.MustCompile(`\[\s*\d{1,4}(?:\s*[,;]\s*\d{1,4})*\s*\]`)

var numberRE = regexp.MustCompile(`\d+`)

// Citations is the result of checking an answer's markers against the
// sources that were in its prompt.
type Citations struct {
	// Text is the answer with every marker that names no source removed and
	// every list written as separate markers.
	Text string
	// Cited lists the source numbers the answer refers to, ascending.
	Cited []int
	// Unsupported reports that at least one marker named a source that was
	// not in the prompt and was removed.
	Unsupported bool
}

// ProcessCitations validates the markers in answer against sources numbered
// 1 to n. A marker outside that range is removed and the answer is flagged.
// Text inside code is left alone: there, [1] is an index, not a citation.
func ProcessCitations(answer string, n int) Citations {
	out := Citations{}
	cited := map[int]bool{}
	out.Text = mapProse(answer, func(prose string) string {
		return replaceMarkers(prose, func(nums []int) string {
			var keep strings.Builder
			for _, num := range nums {
				if num >= 1 && num <= n {
					cited[num] = true
					keep.WriteString("[" + strconv.Itoa(num) + "]")
				} else {
					out.Unsupported = true
				}
			}
			return keep.String()
		})
	})
	for num := range cited {
		out.Cited = append(out.Cited, num)
	}
	sort.Ints(out.Cited)
	return out
}

// EmphasizeCitations wraps each marker in Markdown bold so the renderer
// styles it. It expects text that ProcessCitations has already cleaned.
func EmphasizeCitations(answer string) string {
	return mapProse(answer, func(prose string) string {
		return citationRE.ReplaceAllStringFunc(prose, func(m string) string { return "**" + m + "**" })
	})
}

// replaceMarkers rewrites every marker in prose with fn's result. When a
// marker is removed entirely, one space before it goes too, so "text [9]."
// becomes "text." and not "text .".
func replaceMarkers(prose string, fn func(nums []int) string) string {
	var b strings.Builder
	last := 0
	for _, loc := range citationRE.FindAllStringIndex(prose, -1) {
		var nums []int
		for _, d := range numberRE.FindAllString(prose[loc[0]:loc[1]], -1) {
			v, _ := strconv.Atoi(d)
			nums = append(nums, v)
		}
		repl := fn(nums)
		before := prose[last:loc[0]]
		if repl == "" && strings.HasSuffix(before, " ") {
			before = before[:len(before)-1]
		}
		b.WriteString(before)
		b.WriteString(repl)
		last = loc[1]
	}
	b.WriteString(prose[last:])
	return b.String()
}

// mapProse applies fn to the parts of a Markdown text that are not code:
// fenced blocks and inline code spans pass through unchanged.
func mapProse(text string, fn func(string) string) string {
	var b strings.Builder
	inFence := false
	var fence string
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if len(line)-len(trimmed) <= 3 {
			if !inFence {
				if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
					inFence, fence = true, trimmed[:3]
					b.WriteString(line)
					continue
				}
			} else if strings.HasPrefix(trimmed, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
				inFence = false
				b.WriteString(line)
				continue
			}
		}
		if inFence {
			b.WriteString(line)
			continue
		}
		// Inline code: text between backticks on the same line.
		parts := strings.Split(line, "`")
		for i, part := range parts {
			if i > 0 {
				b.WriteString("`")
			}
			if i%2 == 0 || i == len(parts)-1 {
				b.WriteString(fn(part))
			} else {
				b.WriteString(part)
			}
		}
	}
	return b.String()
}
