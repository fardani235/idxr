package safetext

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDisplayStripsTerminalControl(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello\n\tworld", "hello\n\tworld"},
		{"csi", "a\x1b[2Jb", "a␛[2Jb"},
		{"osc title", "a\x1b]0;pwned\x07b", "a␛]0;pwnedb"},
		{"osc52 clipboard", "\x1b]52;c;ZXZpbA==\x1b\\", "␛]52;c;ZXZpbA==␛\\"},
		{"c1 csi", "a\u009b2Jb", "a2Jb"},
		{"carriage return", "safe\rEVIL", "safeEVIL"},
		{"backspace", "abc\b\b\bxyz", "abcxyz"},
		{"nul and del", "a\x00b\x7fc", "abc"},
		{"bidi override", "a\u202eevil\u202cb", "aevilb"},
		{"bidi isolate", "a\u2066x\u2069b", "axb"},
		{"invalid utf8", "a\xffb", "a�b"},
		{"line separator", "a\u2028b", "a\nb"},
		{"bom", "\ufeffa", "a"},
		{"unicode kept", "héllo — 日本語 ✓", "héllo — 日本語 ✓"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Display(c.in)
			if got != c.want {
				t.Fatalf("Display(%q) = %q, want %q", c.in, got, c.want)
			}
			if strings.ContainsAny(got, "\x1b\r\x07\x00\b") {
				t.Fatalf("control byte survived in %q", got)
			}
		})
	}
}

func TestLineIsSingleLine(t *testing.T) {
	got := Line("a\nb\tc\x1b[31m")
	if got != "a b c␛[31m" {
		t.Fatalf("got %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate("abcdef", 4); got != "abc…" {
		t.Fatalf("got %q", got)
	}
	if got := Truncate("abc", 4); got != "abc" {
		t.Fatalf("got %q", got)
	}
	if got := Truncate("日本語です", 3); got != "日本…" {
		t.Fatalf("got %q", got)
	}
	if got := Truncate("abcd", 4); got != "abcd" {
		t.Fatalf("got %q", got)
	}
}

func FuzzDisplay(f *testing.F) {
	f.Add("a\x1b[2Jb")
	f.Add("\xff\xfe\x00")
	f.Fuzz(func(t *testing.T, s string) {
		got := Display(s)
		for _, r := range got {
			if r == '\n' || r == '\t' {
				continue
			}
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				t.Fatalf("control rune %U survived", r)
			}
		}
		if Display(got) != got {
			t.Fatalf("not idempotent for %q", s)
		}
	})
}

func TestStyledKeepsOnlyColour(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello\nworld", "hello\nworld"},
		{"colour kept", "\x1b[1;38;5;205mhi\x1b[m \x1b[0m", "\x1b[1;38;5;205mhi\x1b[m \x1b[0m"},
		{"truecolour kept", "\x1b[38:2::1:2:3mx\x1b[m", "\x1b[38:2::1:2:3mx\x1b[m"},
		{"clear screen", "a\x1b[2Jb", "a␛[2Jb"},
		{"cursor move", "\x1b[10;10Hx", "␛[10;10Hx"},
		{"osc title", "\x1b]0;t\x07x", "␛]0;tx"},
		{"osc clipboard", "\x1b]52;c;QUJD\x1b\\", "␛]52;c;QUJD␛\\"},
		{"dcs", "\x1bP+q544e\x1b\\", "␛P+q544e␛\\"},
		{"hyperlink", "\x1b]8;;http://x/\x07t\x1b]8;;\x07", "␛]8;;http://x/t␛]8;;"},
		{"private mode", "\x1b[?1049h", "␛[?1049h"},
		{"sgr with intermediate is not colour", "\x1b[1 m", "␛[1 m"},
		{"unterminated", "\x1b[31", "␛[31"},
		{"lone escape at end", "x\x1b", "x␛"},
		{"c1", "a\u009b31mb", "a31mb"},
		{"bidi", "a\u202eb\u2066c", "abc"},
		{"carriage return and bell", "a\r\x07b", "ab"},
		{"colour around hostile", "\x1b[31m\x1b[2J\x1b[m", "\x1b[31m␛[2J\x1b[m"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Styled(c.in); got != c.want {
				t.Fatalf("Styled(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func FuzzStyled(f *testing.F) {
	f.Add("\x1b[31mred\x1b[m \x1b]0;t\x07 \x1bP q \x1b\\")
	f.Add("\x1b[\x1b[m\x1b")
	f.Fuzz(func(t *testing.T, s string) {
		got := Styled(s)
		if Styled(got) != got {
			t.Fatalf("not idempotent for %q", s)
		}
		// Remove the colour sequences; nothing that controls a terminal may
		// be left.
		rest := got
		for {
			i := strings.IndexByte(rest, 0x1b)
			if i < 0 {
				break
			}
			n := sgrLen(rest[i:])
			if n == 0 {
				t.Fatalf("escape that is not a colour sequence survived in %q", got)
			}
			rest = rest[:i] + rest[i+n:]
		}
		for _, r := range rest {
			if r == '\n' || r == '\t' {
				continue
			}
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
				t.Fatalf("control rune %U survived in %q", r, got)
			}
		}
	})
}

func TestJSONEscapesWhatATerminalActsOn(t *testing.T) {
	// DEL, a C1 control sequence introducer, a bidirectional override, a
	// byte order mark, an invisible tag character, and a line separator.
	in := "a\x7fb\u009b2Jc\u202ed\ufeffe\U000e0041f\u2028g"
	doc, err := json.Marshal(map[string]string{"k": in, "plain": "naïve ☂ text"})
	if err != nil {
		t.Fatal(err)
	}
	out := JSON(doc)
	for i := 0; i < len(out); {
		r, size := utf8.DecodeRune(out[i:])
		if r == 0x7f || (r >= 0x80 && dropped(r)) || r == 0x2028 || (r == utf8.RuneError && size == 1) {
			t.Fatalf("%q still holds %U", out, r)
		}
		i += size
	}
	// Nothing is lost: a parser reads the same text back.
	var back map[string]string
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("%v in %q", err, out)
	}
	if back["k"] != in || back["plain"] != "naïve ☂ text" {
		t.Fatalf("got %q", back)
	}
	if !strings.Contains(string(out), "naïve ☂ text") {
		t.Fatalf("ordinary text was escaped: %s", out)
	}
	// A clean document is returned as it is.
	clean := []byte(`{"a":"b\u001b[2J","n":1}`)
	if got := JSON(clean); string(got) != string(clean) {
		t.Fatalf("got %s", got)
	}
	// An encoder that writes the line and paragraph separators as they are.
	if got := JSON([]byte("\"a\u2028b\u2029c\"")); string(got) != `"a\u2028b\u2029c"` {
		t.Fatalf("got %s", got)
	}
	// Invalid UTF-8 cannot come from an encoder, and is still made harmless.
	if got := JSON([]byte("\"\xff\"")); string(got) != `"\ufffd"` {
		t.Fatalf("got %s", got)
	}
}
