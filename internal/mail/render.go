package mail

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MessageFile is the name of the Markdown file in a message's directory.
const MessageFile = "message.md"

// messageDir matches the relative directory of a message, and nothing a
// stored path could use to leave the mail folder.
var messageDir = regexp.MustCompile(`^[0-9]{4}/[0-9]{2}/[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{1,10}-[0-9a-f]{8}$`)

// ValidMessageDir says p is a directory name this package generates.
func ValidMessageDir(p string) bool { return messageDir.MatchString(p) }

// messageDate is the date a message is filed under: its Date header with its
// own offset when it is plausible, its received date otherwise.
func messageDate(h Headers, internal time.Time) time.Time {
	if y := h.Date.Year(); !h.Date.IsZero() && y >= 1970 && y <= 9999 {
		return h.Date
	}
	if y := internal.Year(); !internal.IsZero() && y >= 1970 && y <= 9999 {
		return internal
	}
	return time.Unix(0, 0).UTC()
}

// messageHash names a message: the hash of its Message-ID, or of the
// mailbox's UIDVALIDITY and the UID when it has none.
func messageHash(h Headers, uidValidity, uid uint32) string {
	key := "message-id:" + h.MessageID
	if h.MessageID == "" {
		key = fmt.Sprintf("uid:%d:%d", uidValidity, uid)
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// dirFor is the relative directory of a message:
// <year>/<month>/<YYYY-MM-DD>-<uid>-<hash8>. The subject is not in it: it is
// sender text.
func dirFor(date time.Time, uid uint32, hash string) string {
	return fmt.Sprintf("%04d/%02d/%04d-%02d-%02d-%d-%s",
		date.Year(), int(date.Month()), date.Year(), int(date.Month()), date.Day(), uid, hash[:8])
}

// pdfName is the file name of the nth PDF attachment: the sender's name
// reduced to letters, digits, dot, dash, and underscore, without a leading
// dot, cut short, and ending in .pdf.
func pdfName(n int, filename string) string {
	base := filename
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if strings.HasSuffix(strings.ToLower(base), ".pdf") {
		base = base[:len(base)-4]
	}
	var b strings.Builder
	dash := false
	for _, r := range base {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if ok {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 80 {
			break
		}
	}
	name := strings.Trim(b.String(), "-._")
	if name == "" {
		name = "file"
	}
	return "attachment-" + strconv.Itoa(n) + "-" + name + ".pdf"
}

// rendered is a message ready to be written.
type rendered struct {
	dir      string
	hash     string
	markdown string
	pdfs     []pdfFile
}

type pdfFile struct {
	name string
	data []byte
}

// attachmentNote is what the message file says about attachments.
type attachmentNote struct {
	written    []string
	skipped    int
	oversized  int
	unreadable int
}

// renderMarkdown writes the message file: the subject as the title, a
// header block, and the body under "Message".
func renderMarkdown(h Headers, date time.Time, body string, cut bool, att attachmentNote) string {
	var b strings.Builder
	subject := h.Subject
	if strings.TrimSpace(subject) == "" {
		subject = "(no subject)"
	}
	b.WriteString("# " + escapeInline(subject) + "\n\n")
	field := func(name, value string) {
		if value != "" {
			b.WriteString("- **" + name + ":** " + escapeInline(value) + "\n")
		}
	}
	field("From", h.From)
	field("To", h.To)
	field("Cc", h.Cc)
	field("Date", date.Format("Mon, 02 Jan 2006 15:04:05 -0700"))
	if h.MessageID != "" {
		field("Message-ID", "<"+h.MessageID+">")
	}
	if len(att.written) > 0 {
		field("Attachments", strings.Join(att.written, ", "))
	}
	var notes []string
	if n := att.skipped - att.oversized - att.unreadable; n > 0 {
		notes = append(notes, plural(n, "attachment that is not a PDF", "attachments that are not PDFs"))
	}
	if att.oversized > 0 {
		notes = append(notes, plural(att.oversized, "PDF", "PDFs")+fmt.Sprintf(" over %d MiB", MaxPDFBytes>>20))
	}
	if att.unreadable > 0 {
		notes = append(notes, plural(att.unreadable, "PDF that could not be read", "PDFs that could not be read"))
	}
	if len(notes) > 0 {
		field("Not downloaded", strings.Join(notes, ", "))
	}
	b.WriteString("\n## Message\n\n")
	if strings.TrimSpace(body) == "" {
		b.WriteString("(no text)\n")
	} else {
		b.WriteString(escapeBlocks(body))
		b.WriteString("\n")
	}
	if cut {
		fmt.Fprintf(&b, "\n*The message was cut here: its text is longer than %d MiB.*\n", MaxBodyBytes>>20)
	}
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// escapeInline keeps header text from being read as Markdown markup that
// changes the file's structure: a leading heading marker or list marker, and
// angle brackets that would be taken for HTML.
func escapeInline(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "<", `\<`, ">", `\>`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`)
	return r.Replace(s)
}

var (
	atxHeading      = regexp.MustCompile(`^ {0,3}#`)
	setextUnderline = regexp.MustCompile(`^ {0,3}(=+|-+)\s*$`)
	fence           = regexp.MustCompile("^ {0,3}(```|~~~)")
)

// escapeBlocks keeps body lines from opening a heading or a code fence, so
// the heading path of every passage is "<subject> / Message" and the body
// cannot swallow the rest of the file into a code block.
func escapeBlocks(body string) string {
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		if atxHeading.MatchString(l) || setextUnderline.MatchString(l) || fence.MatchString(l) {
			trimmed := strings.TrimLeft(l, " ")
			lines[i] = l[:len(l)-len(trimmed)] + `\` + trimmed
		}
	}
	return strings.Join(lines, "\n")
}

// prepareBody turns decoded body bytes into the text to write: HTML is
// converted, controls are removed, the quoted reply is trimmed, and the
// result is cut at MaxBodyBytes on a character boundary.
func prepareBody(data []byte, html bool) (text string, cut bool) {
	if html {
		if len(data) > MaxHTMLBytes {
			data, cut = []byte(cutUTF8(string(data), MaxHTMLBytes)), true
		}
		text = htmlText(data, MaxBodyBytes+1)
	} else {
		if len(data) > MaxBodyBytes+1 {
			data, cut = []byte(cutUTF8(string(data), MaxBodyBytes+1)), true
		}
		text = string(data)
	}
	text = cleanText(text)
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	text = strings.Trim(strings.Join(lines, "\n"), "\n")
	text = collapseBlankLines(text)
	if len(text) > MaxBodyBytes {
		cut = true
	}
	if cut {
		// A body that was cut has no end to trim a quoted reply from.
		return cutUTF8(text, MaxBodyBytes), true
	}
	return trimQuotedReply(text), false
}

// collapseBlankLines keeps at most one blank line in a row.
func collapseBlankLines(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	run := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			run++
			if run > 2 {
				continue
			}
		} else {
			run = 0
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
