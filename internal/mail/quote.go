package mail

import (
	"regexp"
	"strings"
)

// The attribution lines a trailing quoted reply starts with.
var (
	// onWrote is "On <date>, <person> wrote:", which clients wrap over up to
	// three lines.
	onWrote = regexp.MustCompile(`(?is)^\s*On\s.{1,400}\swrote:\s*$`)
	// originalMessage is Outlook's separator.
	originalMessage = regexp.MustCompile(`(?i)^\s*-{2,}\s*Original Message\s*-{2,}\s*$`)
	fromLine        = regexp.MustCompile(`(?i)^\s*\*?From:\*?\s+\S`)
	sentOrDate      = regexp.MustCompile(`(?i)^\s*\*?(Sent|Date):\*?\s+\S`)
	forwarded       = regexp.MustCompile(`(?i)forward`)
)

// trimQuotedReply cuts the quoted reply at the end of a body: an attribution
// line and the quoted lines below it. It cuts only a block that runs to the
// end of the body and has new text above it, so a quote above new text, an
// inline reply, and a forwarded message are kept. When it is unsure it keeps
// the text: the cost of a missed cut is repeated text, the cost of a wrong
// cut is lost text.
func trimQuotedReply(body string) string {
	lines := strings.Split(body, "\n")
	if cut, ok := quotedTail(lines); ok {
		return strings.TrimRight(strings.Join(lines[:cut], "\n"), " \t\n")
	}
	if cut, ok := outlookTail(lines); ok {
		return strings.TrimRight(strings.Join(lines[:cut], "\n"), " \t\n")
	}
	return body
}

func isQuoted(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " \t"), ">")
}

func blank(line string) bool { return strings.TrimSpace(line) == "" }

// hasText says lines hold something other than white space and quotes.
func hasText(lines []string) bool {
	for _, l := range lines {
		if !blank(l) && !isQuoted(l) {
			return true
		}
	}
	return false
}

// quotedTail finds a trailing block of "> " lines with an "On ... wrote:"
// attribution above it, and returns where the attribution starts.
func quotedTail(lines []string) (int, bool) {
	end := len(lines)
	for end > 0 && blank(lines[end-1]) {
		end--
	}
	start := end
	for start > 0 && (isQuoted(lines[start-1]) || blank(lines[start-1])) {
		start--
	}
	if start == end {
		return 0, false // the body does not end with a quote
	}
	// Skip the blank lines between the attribution and the quote.
	attrEnd := start
	for attrEnd > 0 && blank(lines[attrEnd-1]) {
		attrEnd--
	}
	// The attribution is the one to three lines that end there.
	for n := 1; n <= 3 && attrEnd-n >= 0; n++ {
		from := attrEnd - n
		candidate := strings.Join(lines[from:attrEnd], " ")
		if !onWrote.MatchString(candidate) {
			continue
		}
		if !hasText(lines[:from]) {
			return 0, false // nothing would be left
		}
		return from, true
	}
	return 0, false
}

// outlookBlockStart moves a "From:" line back to the separator directly
// above it, so a header block is cut with its separator, and a message that
// opens with the block is not mistaken for a reply with text above it.
func outlookBlockStart(lines []string, i int) int {
	for k := i - 1; k >= 0 && k >= i-3; k-- {
		if blank(lines[k]) {
			continue
		}
		if originalMessage.MatchString(lines[k]) {
			return k
		}
		break
	}
	return i
}

// outlookTail finds the first "-----Original Message-----" separator, or
// "From:" line followed within three lines by "Sent:" or "Date:", that has
// new text above it, and returns where it starts: in that style everything
// below is the earlier conversation. A block introduced as a forwarded
// message is kept.
func outlookTail(lines []string) (int, bool) {
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		start := -1
		switch {
		case originalMessage.MatchString(line):
			start = i
		case fromLine.MatchString(line):
			for j := i + 1; j < len(lines) && j <= i+3; j++ {
				if sentOrDate.MatchString(lines[j]) {
					start = outlookBlockStart(lines, i)
					break
				}
			}
		}
		if start < 0 {
			continue
		}
		// The two lines with text above the block may not introduce a
		// forward.
		seen := 0
		for k := start - 1; k >= 0 && seen < 2; k-- {
			if blank(lines[k]) {
				continue
			}
			seen++
			if forwarded.MatchString(lines[k]) {
				return 0, false
			}
		}
		if !hasText(lines[:start]) {
			continue
		}
		return start, true
	}
	return 0, false
}
