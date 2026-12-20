package question

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClean(t *testing.T) {
	cases := []struct {
		name, in, want string
		err            error
	}{
		{"plain", "what is the floor?", "what is the floor?", nil},
		{"trimmed", "  hello \n", "hello", nil},
		{"control characters are removed", "a\x00b\x1b[31mc", "", nil},
		{"newline and tab are kept", "a\tb\nc", "a\tb\nc", nil},
		{"direction marks are removed", "a‮b", "ab", nil},
		{"empty", "", "", ErrEmpty},
		{"only space", " \t\n ", "", ErrEmpty},
		{"only control", "\x00\x01", "", ErrEmpty},
		{"not UTF-8", "a\xffb", "", ErrNotText},
		{"exactly the bound", strings.Repeat("\U0001F600", MaxChars), strings.Repeat("\U0001F600", MaxChars), nil},
		{"one over the bound", strings.Repeat("x", MaxChars+1), "", ErrTooLong},
	}
	for _, c := range cases {
		got, err := Clean(c.in)
		if !errors.Is(err, c.err) {
			t.Errorf("%s: error %v, want %v", c.name, err, c.err)
			continue
		}
		if c.name == "control characters are removed" {
			if strings.ContainsAny(got, "\x00\x1b") {
				t.Errorf("%s: %q still holds a control character", c.name, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// FuzzClean: whatever the input, an accepted question is valid UTF-8, within
// the bound, trimmed, and free of the characters a terminal acts on.
func FuzzClean(f *testing.F) {
	for _, seed := range []string{"", "what?", "a\x00b", "\xff", strings.Repeat("x", MaxChars+1), "folder:notes x", "a‮b⁦"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		q, err := Clean(raw)
		if err != nil {
			if q != "" {
				t.Fatalf("a refused question returned text %q", q)
			}
			return
		}
		if !utf8.ValidString(q) {
			t.Fatalf("accepted text is not UTF-8: %q", q)
		}
		if n := utf8.RuneCountInString(q); n < 1 || n > MaxChars {
			t.Fatalf("accepted text has %d characters", n)
		}
		if q != strings.TrimSpace(q) {
			t.Fatalf("accepted text is not trimmed: %q", q)
		}
		for _, r := range q {
			if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
				t.Fatalf("accepted text holds the control character %U", r)
			}
		}
		// Cleaning is stable: what was accepted is accepted again unchanged.
		if again, err := Clean(q); err != nil || again != q {
			t.Fatalf("cleaning %q again gave %q, %v", q, again, err)
		}
	})
}
