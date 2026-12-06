package mail

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	gomessage "github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // non-UTF-8 charsets
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
)

// Headers are the header fields a message file shows, decoded and cleaned.
type Headers struct {
	Subject   string
	From      string
	To        string
	Cc        string
	Date      time.Time // zero when the Date header cannot be read
	MessageID string
}

// maxHeaderValue is the most runes of one header value written.
const maxHeaderValue = 2000

// parseHeaders reads the header block of a message.
func parseHeaders(raw []byte) (Headers, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Headers{}, errors.New("the message has no header")
	}
	// The block may be cut at MaxHeaderBytes, mid-line. An end of header is
	// added so the reader sees a complete block.
	block := append(bytes.TrimRight(raw, "\r\n"), "\r\n\r\n"...)
	th, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(block)))
	if err != nil {
		return Headers{}, fmt.Errorf("the header cannot be read: %w", err)
	}
	h := gomail.Header{Header: gomessage.Header{Header: th}}
	var out Headers
	if s, err := h.Subject(); err == nil {
		out.Subject = s
	} else {
		out.Subject = h.Get("Subject")
	}
	out.From = addressField(h, "From")
	out.To = addressField(h, "To")
	out.Cc = addressField(h, "Cc")
	if d, err := h.Date(); err == nil {
		out.Date = d
	}
	if id, err := h.MessageID(); err == nil {
		out.MessageID = id
	}
	if out.MessageID == "" {
		out.MessageID = strings.Trim(strings.TrimSpace(h.Get("Message-Id")), "<>")
	}
	out.Subject = cleanLine(out.Subject)
	out.From = cleanLine(out.From)
	out.To = cleanLine(out.To)
	out.Cc = cleanLine(out.Cc)
	out.MessageID = cleanLine(out.MessageID)
	return out, nil
}

// addressField is an address list as text. A list that does not parse is
// shown as it was sent, decoded where it can be.
func addressField(h gomail.Header, key string) string {
	if list, err := h.AddressList(key); err == nil && len(list) > 0 {
		parts := make([]string, 0, len(list))
		for _, a := range list {
			if name := strings.TrimSpace(a.Name); name != "" && name != a.Address {
				parts = append(parts, name+" <"+a.Address+">")
			} else {
				parts = append(parts, a.Address)
			}
		}
		return strings.Join(parts, ", ")
	}
	if text, err := h.Text(key); err == nil {
		return text
	}
	return h.Get(key)
}

// cleanLine makes untrusted header text one line of printable text.
func cleanLine(s string) string {
	s = cleanText(s)
	s = strings.Join(strings.Fields(s), " ")
	return truncateRunes(s, maxHeaderValue)
}

// cleanText makes untrusted text valid UTF-8 without control characters:
// line breaks become "\n", tabs stay, and every other C0 and C1 control,
// escape, and bidirectional override is removed, so nothing in a message
// file can act on a terminal or reorder what is shown.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r' || r == '\u2028' || r == '\u2029' || r == '\v' || r == '\f':
			b.WriteByte('\n')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		case r == 0xfeff, r >= 0xe0000 && r <= 0xe007f:
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// plan is what a message's structure asks the sync to fetch.
type plan struct {
	// body is the part the text comes from, nil when there is none.
	body *Part
	// html says body is HTML and is converted.
	html bool
	// pdfs are the PDF attachments to fetch.
	pdfs []Part
	// skipped counts attachments that are not fetched, and oversized the
	// PDFs among them that are over MaxPDFBytes.
	skipped, oversized int
}

// planParts chooses the parts to fetch: the first text/plain part that is
// not an attachment, or else the first such text/html part, and every PDF.
// Every other leaf that is not a text alternative is a skipped attachment.
func planParts(parts []Part) plan {
	var p plan
	for i := range parts {
		part := &parts[i]
		if part.Type == "text/plain" && part.Disposition != "attachment" {
			p.body = part
			break
		}
	}
	if p.body == nil {
		for i := range parts {
			part := &parts[i]
			if part.Type == "text/html" && part.Disposition != "attachment" {
				p.body, p.html = part, true
				break
			}
		}
	}
	for i := range parts {
		part := parts[i]
		if p.body != nil && sameSection(part.Section, p.body.Section) {
			continue
		}
		switch {
		case isPDF(part):
			if encodedLimit(part.Encoding) < part.Size {
				p.skipped++
				p.oversized++
				continue
			}
			p.pdfs = append(p.pdfs, part)
		case (part.Type == "text/plain" || part.Type == "text/html") && part.Disposition != "attachment":
			// The other form of the body, or a second inline text part.
		default:
			p.skipped++
		}
	}
	return p
}

func sameSection(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// isPDF says a part is a PDF attachment: typed as one, or a generic binary
// part with a .pdf name. The bytes are checked again after the fetch.
func isPDF(p Part) bool {
	switch p.Type {
	case "application/pdf", "application/x-pdf":
		return true
	case "application/octet-stream", "binary/octet-stream":
		name := p.Filename
		if name == "" {
			name = p.Params["name"]
		}
		return strings.HasSuffix(strings.ToLower(strings.TrimSpace(name)), ".pdf")
	}
	return false
}

// encodedLimit is the most encoded bytes a part can have and still decode
// to at most MaxPDFBytes: base64 takes four bytes for three and a line break
// every 76 characters.
func encodedLimit(encoding string) int64 {
	switch encoding {
	case "base64":
		return MaxPDFBytes/3*4*78/76 + 4096
	case "quoted-printable":
		return MaxPDFBytes * 3
	}
	return MaxPDFBytes
}

// decodePart undoes the transfer encoding of data and, for text, converts
// it from its charset to UTF-8. A part cut short decodes as far as it goes;
// partial is then true. A part that cannot be decoded at all is an error.
func decodePart(p Part, data []byte, limit int64) (out []byte, partial bool, err error) {
	h := gomessage.Header{}
	ct := p.Type
	if ct == "" {
		ct = "text/plain"
	}
	h.SetContentType(ct, p.Params)
	if p.Encoding != "" {
		h.Set("Content-Transfer-Encoding", p.Encoding)
	}
	entity, err := gomessage.New(h, bytes.NewReader(data))
	if err != nil && !gomessage.IsUnknownCharset(err) && !gomessage.IsUnknownEncoding(err) {
		return nil, false, err
	}
	// An unknown charset or encoding leaves the bytes as they are; the text
	// is made valid UTF-8 later.
	out, rerr := io.ReadAll(io.LimitReader(entity.Body, limit+1))
	if int64(len(out)) > limit {
		out, partial = out[:limit], true
	}
	if rerr != nil {
		if len(out) == 0 {
			return nil, false, fmt.Errorf("the %s part cannot be decoded: %w", p.Type, rerr)
		}
		partial = true
	}
	return out, partial, nil
}
