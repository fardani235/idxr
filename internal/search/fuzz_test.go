package search

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"idxr/internal/index"
	"idxr/internal/tokenizer"
)

// Whatever is typed, the expression BuildMatch produces is valid FTS5: the
// query runs without a syntax error, and nothing in it is an operator.
func FuzzBuildMatchIsAlwaysValid(f *testing.F) {
	for _, seed := range []string{
		`pricing`, `"usage tiers" floor`, `a" OR "b`, `NEAR(a b, 2)`, `text:x*`, `^x - y`, `"""`, `{a b}: c`,
		"é\x00\xff\"", `(a AND b) NOT c`, `'; DROP TABLE chunks; --`, `"a""b"`, `* + -`, `x" NEAR/2 "y`,
		`ab cd ef harga`, `"ab" "a b" abc`, `价格 この価格 harga`, "e\u0301 a\u0300\u0301 x", `the of and`, strings.Repeat("ab ", 60) + "pricing",
	} {
		f.Add(seed)
	}
	// One index per tokenizer, so every expression is run against the table
	// it was built for.
	stores := map[tokenizer.Type]*index.Store{}
	for _, typ := range tokenizer.All() {
		c := newCorpus(f, notes)
		c.ix.Settings.Tokenizer = typ
		if _, err := c.ix.Run(context.Background()); err != nil {
			f.Fatal(err)
		}
		stores[typ] = c.store
	}
	f.Fuzz(func(t *testing.T, q string) {
		for _, typ := range tokenizer.All() {
			checkMatch(t, q, typ, stores[typ])
		}
		if match, ok := BuildMatch(q, tokenizer.Type(q)); !tokenizer.Type(q).Valid() && (ok || match != "") {
			t.Fatalf("a value that is not a tokenizer built %q", match)
		}
	})
}

// checkMatch holds one expression to the rules: quoted strings joined by OR
// and nothing else, bounded, without a unit the trigram tokenizer cannot
// match, and accepted by FTS5.
func checkMatch(t *testing.T, q string, typ tokenizer.Type, store *index.Store) {
	t.Helper()
	match, ok := BuildMatch(q, typ)
	if !ok {
		if match != "" {
			t.Fatalf("%s: not ok but match %q", typ, match)
		}
		return
	}
	if len(match) > maxTerms*(4*maxTermLen+8) {
		t.Fatalf("%s: the expression is %d bytes", typ, len(match))
	}
	units := 0
	rest := match
	for rest != "" {
		if rest[0] != '"' {
			t.Fatalf("%s: unquoted text in %q", typ, match)
		}
		end := 1
		for {
			i := strings.IndexByte(rest[end:], '"')
			if i < 0 {
				t.Fatalf("%s: unterminated string in %q", typ, match)
			}
			end += i + 1
			if end < len(rest) && rest[end] == '"' { // doubled quote inside a string
				end++
				continue
			}
			break
		}
		unit := rest[1 : end-1]
		units++
		if unit == "" || !utf8.ValidString(unit) {
			t.Fatalf("%s: unit %q in %q", typ, unit, match)
		}
		if typ == tokenizer.Trigram && utf8.RuneCountInString(unit) < tokenizer.MinTrigramRunes {
			t.Fatalf("trigram: unit %q is too short to match, in %q", unit, match)
		}
		rest = rest[end:]
		if rest == "" {
			break
		}
		if !strings.HasPrefix(rest, " OR ") {
			t.Fatalf("%s: unexpected text %q in %q", typ, rest, match)
		}
		rest = rest[len(" OR "):]
	}
	if units > maxTerms {
		t.Fatalf("%s: %d units", typ, units)
	}
	if _, err := store.SearchKeyword(context.Background(), match, 5); err != nil {
		t.Fatalf("%s: query %q built %q, which FTS5 rejects: %v", typ, q, match, err)
	}
}
