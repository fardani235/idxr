package mail

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzRenderMessage feeds arbitrary messages through the decoder and the
// renderer: nothing may panic, the directory is always a generated name, the
// file is valid UTF-8 without control characters, and the body is capped.
func FuzzRenderMessage(f *testing.F) {
	f.Add(plainMessage)
	f.Add(raw3())
	f.Add("From: a@example.com\nSubject: x\nContent-Type: text/html\n\n<p>a<b>b</p><blockquote>On x wrote:<br>q</blockquote>")
	f.Add("Subject: =?utf-8?q?=1B=5B2J?=\nContent-Transfer-Encoding: quoted-printable\n\n=1B]0;x=07=\n")
	f.Fuzz(func(t *testing.T, raw string) {
		src := newFake(t)
		src.add(42, raw, received)
		metas, err := src.Meta(context.Background(), []uint32{42})
		if err != nil || len(metas) != 1 {
			return
		}
		r, _, err := renderMessage(context.Background(), src, Mailbox{UIDValidity: 3}, metas[0])
		if err != nil {
			if _, ok := err.(*badMessage); !ok {
				t.Fatalf("not a bad message: %T %v", err, err)
			}
			return
		}
		if !ValidMessageDir(r.dir) {
			t.Fatalf("dir %q", r.dir)
		}
		if !utf8.ValidString(r.markdown) {
			t.Fatal("invalid UTF-8")
		}
		for _, c := range r.markdown {
			if (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f || (c >= 0x80 && c <= 0x9f) || c == 0x202e {
				t.Fatalf("control %U in %q", c, r.markdown)
			}
		}
		if len(r.markdown) > MaxBodyBytes+64<<10 {
			t.Fatalf("%d bytes", len(r.markdown))
		}
		for _, p := range r.pdfs {
			if !strings.HasPrefix(p.name, "attachment-") || strings.ContainsAny(p.name, "/\\") {
				t.Fatalf("pdf name %q", p.name)
			}
		}
	})
}

// FuzzHTMLAndQuotes checks the HTML conversion and the quote trimming on
// arbitrary input: no panic, output within the limit, and trimming never
// grows the text.
func FuzzHTMLAndQuotes(f *testing.F) {
	f.Add("<p>x</p><table><tr><td>a<td>b</table><a href='https://e.com'>l</a>")
	f.Add("ok\n\nOn Mon, A wrote:\n> q")
	f.Fuzz(func(t *testing.T, in string) {
		out := htmlText([]byte(in), 4096)
		if len(out) > 4096 {
			t.Fatalf("%d bytes", len(out))
		}
		if trimmed := trimQuotedReply(in); len(trimmed) > len(in) {
			t.Fatal("trimming grew the text")
		}
	})
}
