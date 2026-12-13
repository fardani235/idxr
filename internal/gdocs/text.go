package gdocs

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// droppedRune reports a character that is never written into a header or a
// message: a control, a bidirectional override, or an invisible mark. It is
// the set safetext.Display drops.
func droppedRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f:
		return true
	case r >= 0x80 && r <= 0x9f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	case r == 0xfeff, r == 0x200b, r == 0x2060:
		return true
	case r >= 0xe0000 && r <= 0xe007f:
		return true
	case r == utf8.RuneError:
		return true
	}
	return false
}

// oneLine cleans text for a header, a record, or a report: every kind of
// white space and line break becomes one space, characters that are never
// written are dropped, and the result holds at most max characters with no
// space at either end.
func oneLine(s string, max int) string {
	var b strings.Builder
	space, n := false, 0
	for _, r := range s {
		if n >= max {
			break
		}
		switch {
		case r == 0x85 || r == 0xa0 || r == 0x2028 || r == 0x2029 || unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case droppedRune(r):
			continue
		}
		if space {
			if n+1 >= max {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func alnum(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// escape writes one line of text so that Markdown reads it as text: it
// cannot start a link, an image, emphasis, code, an HTML tag, a character
// reference, or a bare address a renderer would link. An underscore inside a word is left: it is not
// emphasis there.
func escape(s string) string {
	if !strings.ContainsAny(s, "\\`*[]<>|_&!#~:@.") {
		return s
	}
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range rs {
		switch r {
		case '\\', '`', '*', '[', ']', '<', '>', '|', '&', '!', '#', '~', ':', '@':
			// The colon and the at sign as well: a renderer that links bare
			// addresses would make one of "https://…" or "a@b.example".
			b.WriteByte('\\')
		case '.':
			// "www." starts a bare address too.
			if i >= 3 && strings.EqualFold(string(rs[i-3:i]), "www") {
				b.WriteByte('\\')
			}
		case '_':
			if !(i > 0 && alnum(rs[i-1]) && i+1 < len(rs) && alnum(rs[i+1])) {
				b.WriteByte('\\')
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// unescape undoes escape.
func unescape(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\\`*[]<>|_&!#~:@.", s[i+1]) >= 0 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// redact removes every secret from text. The token endpoint and Drive are
// not trusted to leave a secret out of an answer, and an answer can end up
// in a message.
func redact(text string, secrets ...string) string {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		text = strings.ReplaceAll(text, s, "[redacted]")
		// The same secret as a URL or a form carries it.
		for _, form := range []string{url.QueryEscape(s), url.PathEscape(s)} {
			if form != s {
				text = strings.ReplaceAll(text, form, "[redacted]")
			}
		}
	}
	return text
}
