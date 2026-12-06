package mail

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

var received = time.Date(2025, 3, 4, 10, 0, 0, 0, time.UTC)

const fakePDF = "%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF\n"

func b64(s string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(s))
	var b strings.Builder
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\n")
		enc = enc[76:]
	}
	b.WriteString(enc)
	return b.String()
}

// render runs one raw message through the fake source and the renderer.
func render(t *testing.T, raw string) (rendered, renderStats, *fakeSource, error) {
	t.Helper()
	f := newFake(t)
	f.add(1, raw, received)
	metas, err := f.Meta(context.Background(), []uint32{1})
	if err != nil || len(metas) != 1 {
		t.Fatalf("meta: %v %d", err, len(metas))
	}
	r, stats, err := renderMessage(context.Background(), f, Mailbox{UIDValidity: 7}, metas[0])
	return r, stats, f, err
}

func mustRender(t *testing.T, raw string) (rendered, renderStats, *fakeSource) {
	t.Helper()
	r, stats, f, err := render(t, raw)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	return r, stats, f
}

func wantIn(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("no %q in:\n%s", w, text)
		}
	}
}

func wantOut(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(text, w) {
			t.Errorf("%q in:\n%s", w, text)
		}
	}
}

const plainMessage = `From: Ana Lima <ana@example.com>
To: me@example.com, Bo <bo@example.com>
Cc: team@example.com
Subject: Pricing decision
Date: Tue, 04 Mar 2025 09:15:00 +0700
Message-ID: <abc123@example.com>
Content-Type: text/plain; charset=utf-8

We settled on usage tiers with a floor of twenty dollars.
`

func TestPlainMessage(t *testing.T) {
	r, stats, _ := mustRender(t, plainMessage)
	wantIn(t, r.markdown,
		"# Pricing decision\n",
		"- **From:** Ana Lima \\<ana@example.com\\>\n",
		"- **To:** me@example.com, Bo \\<bo@example.com\\>\n",
		"- **Cc:** team@example.com\n",
		"- **Date:** Tue, 04 Mar 2025 09:15:00 +0700\n",
		"- **Message-ID:** \\<abc123@example.com\\>\n",
		"\n## Message\n\nWe settled on usage tiers with a floor of twenty dollars.\n")
	// The date keeps its own offset: early on the 4th in +0700 is the 4th.
	if !strings.HasPrefix(r.dir, "2025/03/2025-03-04-1-") || !ValidMessageDir(r.dir) {
		t.Fatalf("dir %q", r.dir)
	}
	if r.hash != messageHash(Headers{MessageID: "abc123@example.com"}, 0, 0) || stats.skipped != 0 {
		t.Fatalf("hash %q, stats %+v", r.hash, stats)
	}
}

func TestDateOffsetKeepsTheMonth(t *testing.T) {
	// 23:30 on the 31st in -0500 is the 1st in UTC; it stays in January.
	raw := strings.Replace(plainMessage, "Tue, 04 Mar 2025 09:15:00 +0700", "Fri, 31 Jan 2025 23:30:00 -0500", 1)
	r, _, _ := mustRender(t, raw)
	if !strings.HasPrefix(r.dir, "2025/01/2025-01-31-") {
		t.Fatalf("dir %q", r.dir)
	}
	// Without a usable Date header the received date is used.
	raw = strings.Replace(plainMessage, "Date: Tue, 04 Mar 2025 09:15:00 +0700\n", "Date: not a date\n", 1)
	r, _, _ = mustRender(t, raw)
	if !strings.HasPrefix(r.dir, "2025/03/2025-03-04-") {
		t.Fatalf("dir %q", r.dir)
	}
}

func TestHTMLOnly(t *testing.T) {
	raw := `From: a@example.com
Subject: Newsletter
Content-Type: text/html; charset=utf-8

<html><head><title>T</title><style>p{color:red}</style><script>alert("x")</script></head>
<body><h1>Hello &amp; welcome</h1><p>First   paragraph<br>second line</p>
<ul><li>one</li><li>two</li></ul>
<table><tr><th>Plan</th><th>Price</th></tr><tr><td>Basic</td><td>&euro;20</td></tr></table>
<p><a href="https://example.com/pricing">See pricing</a> and <a href="javascript:alert(1)">this</a>.</p>
<img src="https://tracker.example.com/p.gif" alt="pixel">
</body></html>
`
	r, _, _ := mustRender(t, raw)
	wantIn(t, r.markdown, "Hello & welcome", "First paragraph\nsecond line", "- one\n- two",
		"Plan | Price\nBasic | €20", "See pricing (https://example.com/pricing) and this.")
	wantOut(t, r.markdown, "alert", "color:red", "javascript", "tracker", "<p>", "&amp;")
}

func TestNestedMultipartWithPDFAndOtherAttachment(t *testing.T) {
	raw := `From: a@example.com
Subject: Contract
Message-ID: <c@example.com>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="outer"

--outer
Content-Type: multipart/alternative; boundary="inner"

--inner
Content-Type: text/plain; charset=utf-8
Content-Transfer-Encoding: quoted-printable

The signed contract is attached. Caf=C3=A9 at noon=
 tomorrow.
--inner
Content-Type: text/html; charset=utf-8

<p>HTML version that is not used</p>
--inner--
--outer
Content-Type: application/pdf; name="Signed Contract (final).pdf"
Content-Disposition: attachment; filename="../../Signed Contract (final).pdf"
Content-Transfer-Encoding: base64

` + b64(fakePDF) + `
--outer
Content-Type: image/png; name="photo.png"
Content-Disposition: attachment; filename="photo.png"
Content-Transfer-Encoding: base64

` + b64("not really a png") + `
--outer--
`
	r, stats, f := mustRender(t, raw)
	wantIn(t, r.markdown, "The signed contract is attached. Café at noon tomorrow.",
		"- **Attachments:** attachment-1-Signed-Contract-final.pdf\n",
		"- **Not downloaded:** 1 attachment that is not a PDF\n")
	wantOut(t, r.markdown, "HTML version")
	if len(r.pdfs) != 1 || r.pdfs[0].name != "attachment-1-Signed-Contract-final.pdf" || string(r.pdfs[0].data) != fakePDF {
		t.Fatalf("pdfs %+v", r.pdfs)
	}
	if stats.skipped != 1 {
		t.Fatalf("skipped %d", stats.skipped)
	}
	// Only the text part and the PDF were fetched; the HTML alternative and
	// the image were not.
	if got := strings.Join(f.partCalls, " "); got != "1:1.1 1:2" {
		t.Fatalf("fetched %s", got)
	}
}

func TestBase64AndCharset(t *testing.T) {
	raw := `From: =?ISO-8859-1?Q?Jos=E9?= <jose@example.com>
Subject: =?ISO-8859-1?Q?R=E9union?=
Content-Type: text/plain; charset=iso-8859-1
Content-Transfer-Encoding: base64

` + base64.StdEncoding.EncodeToString([]byte("Caf\xe9 cr\xe8me at five.")) + `
`
	r, _, _ := mustRender(t, raw)
	wantIn(t, r.markdown, "# Réunion\n", "José", "Café crème at five.")
}

func TestUnknownCharsetIsStillText(t *testing.T) {
	raw := "From: a@example.com\nSubject: x\nContent-Type: text/plain; charset=x-made-up\n\nplain words \xff here\n"
	r, _, _ := mustRender(t, raw)
	wantIn(t, r.markdown, "plain words", "here")
}

func TestEmptySubjectAndMissingMessageID(t *testing.T) {
	raw := "From: a@example.com\nContent-Type: text/plain\n\nbody\n"
	r, _, _ := mustRender(t, raw)
	wantIn(t, r.markdown, "# (no subject)\n")
	wantOut(t, r.markdown, "Message-ID")
	if r.hash != messageHash(Headers{}, 7, 1) {
		t.Fatalf("hash %q", r.hash)
	}
	if other := messageHash(Headers{}, 8, 1); other == r.hash {
		t.Fatal("the fallback hash does not depend on UIDVALIDITY")
	}
}

func TestOversizedPDFIsNotFetched(t *testing.T) {
	f := newFake(t)
	f.add(1, plainMessage, received)
	metas, _ := f.Meta(context.Background(), []uint32{1})
	m := metas[0]
	m.Parts = append(m.Parts, Part{Section: []int{2}, Type: "application/pdf", Encoding: "base64",
		Disposition: "attachment", Filename: "big.pdf", Size: encodedLimit("base64") + 1})
	r, stats, err := renderMessage(context.Background(), f, Mailbox{UIDValidity: 7}, m)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.partCalls) != 1 || stats.skipped != 1 || len(r.pdfs) != 0 {
		t.Fatalf("fetched %v, stats %+v", f.partCalls, stats)
	}
	wantIn(t, r.markdown, "- **Not downloaded:** 1 PDF over 64 MiB\n")
	if len(stats.problems) != 1 || !strings.Contains(stats.problems[0], "1 PDF over the size limit (64 MiB a PDF") {
		t.Fatalf("problems %v", stats.problems)
	}
}

func TestAPDFThatIsNotOne(t *testing.T) {
	raw := `From: a@example.com
Subject: x
Content-Type: multipart/mixed; boundary="b"

--b
Content-Type: text/plain

see attached
--b
Content-Type: application/octet-stream; name="invoice.pdf"
Content-Transfer-Encoding: base64

` + b64("MZ this is an executable") + `
--b--
`
	r, stats, _ := mustRender(t, raw)
	if len(r.pdfs) != 0 || stats.skipped != 1 || len(stats.problems) != 1 {
		t.Fatalf("pdfs %d, stats %+v", len(r.pdfs), stats)
	}
	wantIn(t, r.markdown, "1 PDF that could not be read")
}

func TestLongBodyIsCut(t *testing.T) {
	line := strings.Repeat("é", 50) + "\n"
	body := strings.Repeat(line, MaxBodyBytes/len(line)+10)
	raw := "From: a@example.com\nSubject: long\nContent-Type: text/plain; charset=utf-8\n\n" + body
	r, _, _ := mustRender(t, raw)
	wantIn(t, r.markdown, "- **From:**", "*The message was cut here: its text is longer than 2 MiB.*")
	if len(r.markdown) > MaxBodyBytes+4096 {
		t.Fatalf("the file is %d bytes", len(r.markdown))
	}
	if !strings.Contains(r.markdown, strings.Repeat("é", 10)) || strings.Contains(r.markdown, "\uFFFD") {
		t.Fatal("the body was cut inside a character")
	}
}

func TestUnreadableStructureIsABadMessage(t *testing.T) {
	_, _, _, err := render(t, "no header here")
	if _, ok := err.(*badMessage); !ok {
		t.Fatalf("err %v", err)
	}
}

func TestHostileTextIsCleaned(t *testing.T) {
	raw := "From: a@example.com\nSubject: =?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte("pay\x1b[2J\u202enow\r\n# forged")) +
		"?=\nContent-Type: text/plain; charset=utf-8\n\nline \x1b]0;title\x07 one\x9b\n# Heading\n```\nSetext\n---\n"
	r, _, _ := mustRender(t, raw)
	for _, bad := range []string{"\x1b", "\x07", "\u202e", "\r", "\u009b"} {
		if strings.Contains(r.markdown, bad) {
			t.Errorf("%q in %q", bad, r.markdown)
		}
	}
	// The subject stays one heading line; body lines cannot open headings
	// or a code fence.
	lines := strings.Split(r.markdown, "\n")
	if !strings.HasPrefix(lines[0], "# pay") || !strings.Contains(lines[0], "forged") {
		t.Fatalf("title %q", lines[0])
	}
	wantIn(t, r.markdown, "\n\\# Heading\n", "\n\\```\n", "\n\\---\n")
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "# ") {
			t.Fatalf("a second title: %q", l)
		}
	}
}

func TestPDFNames(t *testing.T) {
	for in, want := range map[string]string{
		"report.pdf":                "attachment-3-report.pdf",
		"../../etc/passwd":          "attachment-3-passwd.pdf",
		`C:\Users\x\Q1 Results.PDF`: "attachment-3-Q1-Results.pdf",
		".hidden.pdf":               "attachment-3-hidden.pdf",
		"":                          "attachment-3-file.pdf",
		"…ünïcode….pdf":             "attachment-3-n-code.pdf",
		strings.Repeat("a", 300):    "attachment-3-" + strings.Repeat("a", 80) + ".pdf",
		"name\x00with\nnul.pdf":     "attachment-3-name-with-nul.pdf",
	} {
		if got := pdfName(3, in); got != want {
			t.Errorf("pdfName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidMessageDir(t *testing.T) {
	for p, want := range map[string]bool{
		"2025/03/2025-03-04-12-0123abcd":    true,
		"2025/03/2025-03-04-12-0123abcd/":   false,
		"../2025/03/2025-03-04-12-0123abcd": false,
		"/etc":                              false,
		"2025/03/../../x":                   false,
		"":                                  false,
		"2025/03/2025-03-04-12-0123ABCD":    false,
	} {
		if ValidMessageDir(p) != want {
			t.Errorf("%q: want %v", p, want)
		}
	}
}

func TestHTMLText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"<p>a</p><p>b</p>", "a\n\nb"},
		{"<div>x<div>y</div></div>", "x\ny"},
		{"a &lt;b&gt; &quot;c&quot; &#39;d&#39; &nbsp;e", "a <b> \"c\" 'd' e"},
		{"<ol><li>first<li>second</ol>", "1. first\n2. second"},
		{`<a href="mailto:x@example.com">x@example.com</a>`, "x@example.com"},
		{`<a href="https://e.com/a">https://e.com/a</a>`, "https://e.com/a"},
		{`<a href="data:text/html,evil">click</a>`, "click"},
		{"<p>unclosed <b>bold <i>and <div>broken", "unclosed bold and\nbroken"},
		{"<blockquote>quoted<br>more</blockquote>after", "> quoted\n> more\n\nafter"},
		{"<pre>  code\n  kept</pre>", "  code\n  kept"},
		{"<script>var a = '<p>x</p>';</script>visible", "visible"},
		{"<style><p>y</p></style>z", "z"},
		{"<html><head><title>T</title><body><p>Hello &amp; goodbye</p>", "Hello & goodbye"},
		{"<<<>>>", "<<<>>>"},
		{"", ""},
	} {
		if got := htmlText([]byte(tc.in), 1<<20); got != tc.want {
			t.Errorf("htmlText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := htmlText([]byte(strings.Repeat("<p>word</p>", 10000)), 100); len(got) > 100 {
		t.Fatalf("output of %d bytes", len(got))
	}
}

func TestQuotedReplies(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"gmail reply", "Sounds good.\n\nOn Mon, 3 Mar 2025 at 10:00, Ana <ana@example.com> wrote:\n> Can we meet?\n> Thanks", "Sounds good."},
		{"wrapped attribution", "Yes.\n\nOn Mon, 3 Mar 2025 at 10:00 AM Ana Lima <\nana@example.com> wrote:\n\n> Can we meet?\n", "Yes."},
		{"outlook", "Approved.\n\n-----Original Message-----\nFrom: Bo\nSent: Monday\nSubject: Budget\n\nPlease approve.", "Approved."},
		{"outlook header", "Done.\n\nFrom: Bo <bo@example.com>\nSent: Monday, March 3, 2025\nTo: me\n\nPlease do it.", "Done."},
		{"outlook quote above a reply", "-----Original Message-----\nFrom: Bo <bo@example.com>\nSent: Monday, 3 March 2025\n\nPlease approve the budget.\n\nApproved, go ahead.",
			"-----Original Message-----\nFrom: Bo <bo@example.com>\nSent: Monday, 3 March 2025\n\nPlease approve the budget.\n\nApproved, go ahead."},
		{"pasted header above a reply", "From: Bo <bo@example.com>\nSent: Monday, 3 March 2025\n\nPlease approve.\n\nApproved.",
			"From: Bo <bo@example.com>\nSent: Monday, 3 March 2025\n\nPlease approve.\n\nApproved."},
		{"outlook reply with a gap before the header", "Approved.\n\n-----Original Message-----\n\nFrom: Bo\nSent: Monday\n\nPlease approve.", "Approved."},
		{"quote above new text", "> Can we meet?\n\nYes, at noon.", "> Can we meet?\n\nYes, at noon."},
		{"inline reply", "On Mon, Ana wrote:\n> one\nanswer one\n> two\nanswer two", "On Mon, Ana wrote:\n> one\nanswer one\n> two\nanswer two"},
		{"trailing quote without attribution", "ok\n\n> earlier text", "ok\n\n> earlier text"},
		{"nothing but the quote", "On Mon, Ana wrote:\n> only quoted", "On Mon, Ana wrote:\n> only quoted"},
		{"forwarded", "FYI\n\n---------- Forwarded message ---------\nFrom: Bo <bo@example.com>\nDate: Mon, 3 Mar 2025\nSubject: x\n\nbody", "FYI\n\n---------- Forwarded message ---------\nFrom: Bo <bo@example.com>\nDate: Mon, 3 Mar 2025\nSubject: x\n\nbody"},
		{"plain text mentioning wrote", "She wrote: hello\nOn second thought, no.", "She wrote: hello\nOn second thought, no."},
	} {
		if got := trimQuotedReply(tc.in); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

func TestExpandUIDs(t *testing.T) {
	got, err := expandUIDs(uidSet(t, [2]uint32{5, 7}, [2]uint32{1, 1}, [2]uint32{6, 9}), 100)
	if err != nil || len(got) != 6 || got[0] != 1 || got[5] != 9 {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := expandUIDs(uidSet(t, [2]uint32{1, 4294967295}), MaxUIDs); err == nil {
		t.Fatal("a range of four billion UIDs was expanded")
	}
	if _, err := expandUIDs(uidSet(t, [2]uint32{3, 0}), 100); err == nil {
		t.Fatal("an open-ended range was expanded")
	}
}
