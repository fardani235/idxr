package pgsource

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

// escaped are the characters escape puts a backslash before, somewhere.
const escaped = "\\`*[]<>|_&!#~:@.-+=$^{})"

// escape writes one line of text so that Markdown reads it as text: it
// cannot start a link, an image, emphasis, code, an HTML tag, a character
// reference, a heading, a table cell, or a bare address a renderer would
// link. An underscore inside a word is left: it is not
// emphasis there, and the names of a schema are full of them.
func escape(s string) string { return escapeAt(s, false) }

// escapeLine is escape for text that starts a line or a list item, where a
// few more characters begin a block: a hyphen or a plus a list, an equals
// sign a heading underline, and a number with a full stop or a parenthesis
// a numbered list.
func escapeLine(s string) string { return escapeAt(s, true) }

func escapeAt(s string, lineStart bool) string {
	if !strings.ContainsAny(s, escaped) {
		return s
	}
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range rs {
		switch r {
		case '\\', '`', '*', '[', ']', '<', '>', '|', '&', '!', '#', '~', ':', '@', '$', '^', '{', '}':
			// The colon and the at sign as well: a renderer that links bare
			// addresses would make one of "https://…" or "a@b.example".
			b.WriteByte('\\')
		case '-', '+', '=':
			// At the start of a line these begin a list, a rule, or a
			// heading underline.
			if lineStart && i == 0 {
				b.WriteByte('\\')
			}
		case ')':
			// "1)" at the start of a line is a numbered list.
			if lineStart && allDigits(rs[:i]) {
				b.WriteByte('\\')
			}
		case '.':
			// "www." starts a bare address too, and "1." at the start of a
			// line a numbered list.
			if i >= 3 && strings.EqualFold(string(rs[i-3:i]), "www") {
				b.WriteByte('\\')
			} else if lineStart && allDigits(rs[:i]) {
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

func allDigits(rs []rune) bool {
	for _, r := range rs {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(rs) > 0
}

// unescape undoes escape.
func unescape(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(escaped, s[i+1]) >= 0 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// cleanBlock is a definition or a body as it is written inside a fence:
// valid UTF-8, line feeds for line ends, and no control character but the
// tab. Characters a terminal or a renderer acts on between the lines, such
// as a bidirectional override, are dropped as well: the text is shown to a
// person who is deciding whether to trust it.
func cleanBlock(s string) string {
	s = strings.ToValidUTF8(s, "�")
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	}
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == 0x2028 || r == 0x2029 {
			return '\n'
		}
		if droppedRune(r) {
			return -1
		}
		return r
	}, s)
	return strings.Trim(s, "\n")
}

// fence is a run of backticks longer than any run in text, and at least
// three, so text cannot close the block it is written in.
func fence(text string) string {
	longest, run := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// cutBytes cuts s to at most limit bytes at a character boundary. cut says
// something was left out.
func cutBytes(s string, limit int) (out string, cut bool) {
	if len(s) <= limit {
		return s, false
	}
	end := limit
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end], true
}

// redact removes every secret from text. The server is not trusted to leave
// the password out of an answer, and an answer can end up in a message.
func redact(text string, secrets ...string) string {
	for _, s := range secrets {
		if s == "" {
			continue
		}
		text = strings.ReplaceAll(text, s, "[redacted]")
		// The same secret as a URL or a form carries it.
		for _, form := range []string{url.QueryEscape(s), url.PathEscape(s), url.UserPassword("", s).String()} {
			form = strings.TrimPrefix(form, ":")
			if form != s && form != "" {
				text = strings.ReplaceAll(text, form, "[redacted]")
			}
		}
	}
	return text
}
