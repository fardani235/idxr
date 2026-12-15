package pgsource

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                        "plain",
		"  two\n\nlines\r\nhere\t ":    "two lines here",
		"a b c\u0085d\u00a0e":          "a b c d e",
		"esc\x1b[2Jape\x00\x7f":        "esc[2Jape",
		"bi\u202edi\u2066 zero\u200bw": "bidi zerow",
		"bad\xffutf8":                  "badutf8",
		"":                             "",
		"\n\n":                         "",
	} {
		if got := oneLine(in, 100); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}
	if got := oneLine("abcdefghij", 4); got != "abcd" {
		t.Errorf("%q", got)
	}
	if got := oneLine("ab cdefghij", 3); got != "ab" {
		t.Errorf("a cut never ends in a space: %q", got)
	}
}

// What escape writes is one line that Markdown reads as text, and unescape
// gives the text back exactly: the Object line of a file is compared with
// the identity it was made from.
func TestEscapeIsTextAndIsUndone(t *testing.T) {
	for in, want := range map[string]string{
		"orders":                 "orders",
		"order_total":            "order_total",
		"_private_":              "\\_private\\_",
		"a*b":                    "a\\*b",
		"[x](http://evil)":       "\\[x\\](http\\://evil)",
		"![img](x)":              "\\!\\[img\\](x)",
		"<script>":               "\\<script\\>",
		"a|b":                    "a\\|b",
		"`code`":                 "\\`code\\`",
		"# heading":              "\\# heading",
		"- item":                 "\\- item",
		"+ item":                 "\\+ item",
		"=== rule":               "\\=== rule",
		"1. first":               "1\\. first",
		"12) second":             "12\\) second",
		"www.example.com":        "www\\.example.com",
		"a@b.example":            "a\\@b.example",
		"&amp;":                  "\\&amp;",
		"~~gone~~":               "\\~\\~gone\\~\\~",
		"back\\slash":            "back\\\\slash",
		"numeric(10,2)":          "numeric(10,2)",
		"'ok'::public.mood":      "'ok'\\:\\:public.mood",
		"function f(integer, x)": "function f(integer, x)",
		"$math$ ^sup {x}":        "\\$math\\$ \\^sup \\{x\\}",
	} {
		got := escapeLine(in)
		if got != want {
			t.Errorf("escape(%q) = %q, want %q", in, got, want)
		}
		if back := unescape(got); back != in {
			t.Errorf("unescape(escape(%q)) = %q", in, back)
		}
		if strings.ContainsAny(got, "\n\r") {
			t.Errorf("%q holds a line break", got)
		}
	}
}

func FuzzEscapeRoundTrip(f *testing.F) {
	for _, seed := range []string{"", "a_b", "\\", "\\\\-", "[x](y)", "1. x", "-", "www.x", "`", "a\\`b", "1)", "\\)"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			t.Skip()
		}
		line := oneLine(s, 500)
		if back := unescape(escapeLine(line)); back != line {
			t.Fatalf("at the start of a line: %q -> %q -> %q", line, escapeLine(line), back)
		}
		got := escape(line)
		if back := unescape(got); back != line {
			t.Fatalf("%q -> %q -> %q", line, got, back)
		}
		// No character that starts a construct is left without its
		// backslash.
		rs := []rune(got)
		for i, r := range rs {
			if strings.ContainsRune("`*[]<>|&!#~:@$^{}", r) {
				n := 0
				for j := i - 1; j >= 0 && rs[j] == '\\'; j-- {
					n++
				}
				if n%2 == 0 {
					t.Fatalf("%q: %q at %d is not escaped", got, r, i)
				}
			}
		}
		// The identity of a file survives its own header line.
		if id, ok := parseHeader([]byte("# x\n\nKind: table\nSchema: s\nDatabase: d\nObject: " + got + "\n")); line != "" && (!ok || id != line) {
			t.Fatalf("the header of %q reads back as %q, %v", line, id, ok)
		}
	})
}

// Inside a line the characters that only start a block are left alone.
func TestEscapeInsideALine(t *testing.T) {
	for in, want := range map[string]string{"1.3": "1.3", "- x": "- x", "12) y": "12) y", "=x": "=x", "+1": "+1", "# h": "\\# h", "www.x.y": "www\\.x.y"} {
		if got := escape(in); got != want {
			t.Errorf("escape(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFenceIsLongerThanAnyRun(t *testing.T) {
	for text, want := range map[string]int{"": 3, "a ` b": 3, "``": 3, "```": 4, "x ````` y ``": 6, "`\n``\n```": 4} {
		if got := fence(text); got != strings.Repeat("`", want) {
			t.Errorf("fence(%q) = %q, want %d", text, got, want)
		}
	}
}

func TestCleanBlock(t *testing.T) {
	got := cleanBlock("\n\nline one\r\nline\ttwo\rthree\x1b[31m\u202e\x00 four\n\n")
	if got != "line one\nline\ttwo\nthree[31m\nfour" {
		t.Fatalf("%q", got)
	}
	if got := cleanBlock("bad \xff byte"); got != "bad  byte" {
		t.Fatalf("%q", got)
	}
}

func TestCutBytes(t *testing.T) {
	if got, cut := cutBytes("héllo", 10); got != "héllo" || cut {
		t.Fatalf("%q %v", got, cut)
	}
	// A cut never splits a character.
	if got, cut := cutBytes("héllo", 2); got != "h" || !cut {
		t.Fatalf("%q %v", got, cut)
	}
	if got, cut := cutBytes("héllo", 3); got != "hé" || !cut {
		t.Fatalf("%q %v", got, cut)
	}
}

func TestRedact(t *testing.T) {
	secret := "p@ss word/1&x"
	text := "failed: password=p@ss word/1&x, url postgres://u:p%40ss%20word%2F1&x@h/d and p%40ss+word%2F1%26x"
	got := redact(text, secret)
	if strings.Contains(got, secret) || strings.Contains(got, "p%40ss") || strings.Count(got, "[redacted]") != 3 {
		t.Fatalf("%q", got)
	}
	if redact("nothing", "") != "nothing" {
		t.Fatal("an empty secret changed the text")
	}
}
