package chunk

import (
	"testing"
	"unicode/utf8"

	"idxr/internal/extract"
	"idxr/internal/settings"
)

// Whatever the Markdown, every chunk's locator reproduces its text, chunks
// stay inside the size limit, and line numbers are in range.
func FuzzMarkdownLocators(f *testing.F) {
	f.Add("# a\n\ntext\n## b\n```go\nx\n```\n", 300, 50)
	f.Add("no heading at all, just one long line "+string(make([]byte, 600)), 200, 100)
	f.Add("---\nfront: matter\n---\nTitle\n===\né日本語\r\n", 250, 0)
	f.Fuzz(func(t *testing.T, src string, max, overlap int) {
		if !utf8.ValidString(src) || len(src) > 1<<16 {
			return
		}
		s := settings.Default()
		s.ChunkMaxChars, s.ChunkOverlap = max, overlap
		if s.Validate() != nil {
			return
		}
		lines := 1
		for i := 0; i < len(src); i++ {
			if src[i] == '\n' {
				lines++
			}
		}
		for i, c := range Markdown(src, extract.ParseMarkdown(src), s) {
			got, ok := SliceChars(src, c.CharStart, c.CharEnd)
			if !ok || got != c.Text {
				t.Fatalf("chunk %d: range %d-%d does not reproduce the text", i, c.CharStart, c.CharEnd)
			}
			if n := c.CharEnd - c.CharStart; n <= 0 || n > max {
				t.Fatalf("chunk %d has %d characters, limit %d", i, n, max)
			}
			if c.FirstLine < 1 || c.LastLine < c.FirstLine || c.LastLine > lines {
				t.Fatalf("chunk %d: lines %d-%d of %d", i, c.FirstLine, c.LastLine, lines)
			}
			if c.Ordinal != i {
				t.Fatalf("chunk %d has ordinal %d", i, c.Ordinal)
			}
		}
	})
}
