package index

import (
	"strings"
	"testing"

	"idxr/internal/extract/doctest"
)

// BenchmarkSketch measures sketching a text of about 100,000 tokens.
func BenchmarkSketch(b *testing.B) {
	text := strings.Join(doctest.Prose(1, 1000, 100), "\n")
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		SketchText(text)
	}
}
