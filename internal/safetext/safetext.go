// Package safetext makes untrusted text safe to draw on a terminal.
//
// Everything idxr shows comes from somewhere it does not control: note text,
// PDF text, file names, model output, and error bodies from HTTP backends. Any
// of these can carry escape sequences that move the cursor, rewrite the
// screen, set the window title, or write to the clipboard. Text is stored
// verbatim and cleaned here, at the point of display.
package safetext

import (
	"strings"
	"unicode/utf8"
)

// escSymbol replaces an escape byte so that a stripped sequence stays visible
// as something odd instead of vanishing.
const escSymbol = "␛"

// Display returns s with every terminal control character removed. Newlines
// and tabs are kept. Carriage returns are dropped, C0 and C1 controls are
// dropped, the escape character becomes a visible symbol, invalid UTF-8
// becomes the replacement character, and bidirectional override characters
// are removed so text cannot be displayed in a different order than stored.
func Display(s string) string {
	if clean(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			continue
		}
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == 0x1b:
			b.WriteString(escSymbol)
		case r == 0x2028 || r == 0x2029:
			b.WriteByte('\n')
		case dropped(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Line is Display for a value that must stay on one line, such as a path or
// an error message: line breaks and tabs become single spaces.
func Line(s string) string {
	s = Display(s)
	if !strings.ContainsAny(s, "\n\t") {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, s)
}

// Truncate cuts s to at most max runes, marking a cut with an ellipsis.
func Truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == max-1 {
			if utf8.RuneCountInString(s[i:]) > 1 {
				return s[:i] + "…"
			}
			return s
		}
		n++
	}
	return s
}

func dropped(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e: // bidirectional embeddings and overrides
		return true
	case r >= 0x2066 && r <= 0x2069: // bidirectional isolates
		return true
	case r == 0x200e, r == 0x200f, r == 0x061c: // direction marks
		return true
	case r == 0xfeff: // byte order mark
		return true
	case r >= 0xe0000 && r <= 0xe007f: // invisible tag characters
		return true
	}
	return false
}

func clean(s string) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f {
				return false
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if dropped(r) || r == 0x2028 || r == 0x2029 {
			return false
		}
		i += size
	}
	return true
}

// Styled cleans text that already carries colour: output of a renderer, or a
// finished screen. The only escape sequences kept are select-graphic-rendition
// sequences (ESC [ digits and separators m), which change colour and weight
// and nothing else. Every other escape, control character, and bidirectional
// control is treated exactly as Display treats it.
//
// Display is applied to text before it is rendered. Styled is applied after,
// because a renderer can create control characters that were not in its
// input: a Markdown renderer decodes "&#27;" into an escape byte.
func Styled(s string) string {
	if !needsStyledPass(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			if n := sgrLen(s[i:]); n > 0 {
				b.WriteString(s[i : i+n])
				i += n
				continue
			}
			b.WriteString(escSymbol)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteRune(utf8.RuneError)
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == 0x2028 || r == 0x2029:
			b.WriteByte('\n')
		case dropped(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sgrLen returns the length of the colour sequence at the start of s, or 0
// when s does not start with one.
func sgrLen(s string) int {
	if len(s) < 3 || s[0] != 0x1b || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s) && i < 64; i++ {
		c := s[i]
		switch {
		case c == 'm':
			return i + 1
		case (c >= '0' && c <= '9') || c == ';' || c == ':':
		default:
			return 0
		}
	}
	return 0
}

// needsStyledPass reports whether s holds anything Styled would change.
func needsStyledPass(s string) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b {
			n := sgrLen(s[i:])
			if n == 0 {
				return true
			}
			i += n
			continue
		}
		if c < utf8.RuneSelf {
			if (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f {
				return true
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || dropped(r) || r == 0x2028 || r == 0x2029 {
			return true
		}
		i += size
	}
	return false
}

// JSON makes an encoded JSON document safe to print. A JSON encoder already
// writes the C0 controls as escapes, but it writes DEL, the C1 controls, and
// the bidirectional and invisible characters as they are, and a terminal acts
// on some of them. Each such character is rewritten as a \u escape, which a
// parser reads back as the same character, so no data is lost. doc must be
// valid JSON: outside ASCII, these characters occur only inside strings.
func JSON(doc []byte) []byte {
	if clean(string(doc)) {
		return doc
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 0, len(doc)+16)
	unit := func(u rune) {
		out = append(out, '\\', 'u', hex[u>>12&0xf], hex[u>>8&0xf], hex[u>>4&0xf], hex[u&0xf])
	}
	for i := 0; i < len(doc); {
		r, size := utf8.DecodeRune(doc[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			unit(utf8.RuneError)
		case r == 0x7f || r == 0x2028 || r == 0x2029 || (r >= utf8.RuneSelf && dropped(r)):
			if r > 0xffff {
				r -= 0x10000
				unit(0xd800 + (r>>10)&0x3ff)
				unit(0xdc00 + r&0x3ff)
			} else {
				unit(r)
			}
		default:
			out = append(out, doc[i:i+size]...)
		}
		i += size
	}
	return out
}
