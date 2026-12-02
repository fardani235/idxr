package search

import (
	"context"
	"strings"
	"testing"
)

// Whatever is typed, the expression BuildMatch produces is valid FTS5: the
// query runs without a syntax error, and nothing in it is an operator.
func FuzzBuildMatchIsAlwaysValid(f *testing.F) {
	for _, seed := range []string{
		`pricing`, `"usage tiers" floor`, `a" OR "b`, `NEAR(a b, 2)`, `text:x*`, `^x - y`, `"""`, `{a b}: c`,
		"é\x00\xff\"", `(a AND b) NOT c`, `'; DROP TABLE chunks; --`, `"a""b"`, `* + -`, `x" NEAR/2 "y`,
	} {
		f.Add(seed)
	}
	c := newCorpus(f, notes)
	if _, err := c.ix.Run(context.Background()); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, q string) {
		match, ok := BuildMatch(q)
		if !ok {
			if match != "" {
				t.Fatalf("not ok but match %q", match)
			}
			return
		}
		// The expression is quoted strings joined by OR, and nothing else.
		rest := match
		for rest != "" {
			if rest[0] != '"' {
				t.Fatalf("unquoted text in %q", match)
			}
			end := 1
			for {
				i := strings.IndexByte(rest[end:], '"')
				if i < 0 {
					t.Fatalf("unterminated string in %q", match)
				}
				end += i + 1
				if end < len(rest) && rest[end] == '"' { // doubled quote inside a string
					end++
					continue
				}
				break
			}
			rest = rest[end:]
			if rest == "" {
				break
			}
			if !strings.HasPrefix(rest, " OR ") {
				t.Fatalf("unexpected text %q in %q", rest, match)
			}
			rest = rest[len(" OR "):]
		}
		if _, err := c.store.SearchKeyword(context.Background(), match, 5); err != nil {
			t.Fatalf("query %q built %q, which FTS5 rejects: %v", q, match, err)
		}
	})
}
