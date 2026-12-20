package ask_test

import (
	"context"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/redact"
	"idxr/internal/search"
)

// htmlHits are passages of an HTML file: the locator names the heading.
func htmlHits(headings ...string) []search.Hit {
	out := hits(len(headings))
	for i, heading := range headings {
		out[i].Path, out[i].Kind = "saved/guide.html", "html"
		out[i].HeadingPath = heading
		out[i].CharStart, out[i].CharEnd = 100*i, 100*i+80
	}
	return out
}

// document-formats "No duplicated heading": in a prompt, the heading of an
// HTML source is in its location and is not given again as its section.
func TestPromptNamesAnHTMLHeadingOnce(t *testing.T) {
	h := htmlHits("Guide / Install", "")
	h = append(h, hits(1)...)
	chat := &fakeChat{tokens: []string{"Fasten the brackets [1]."}}
	out := ask.New(keyword(h), chat, ask.Options{}).Answer(context.Background(), question("how"), nil)
	wantKind(t, out, ask.Answered)
	blocks := sourceBlocks(t, chat.messages)
	for _, want := range []string{
		`<source number="1" file="saved/guide.html" location="Guide / Install, characters 1-80">`,
		`<source number="2" file="saved/guide.html" location="document, characters 101-180">`,
		// A Markdown source is written as it always was.
		`<source number="3" file="notes/file.md" location="lines 10-14" section="Top ) Section">`,
	} {
		if !strings.Contains(blocks, want) {
			t.Errorf("the prompt lacks %s:\n%s", want, blocks)
		}
	}
	if n := strings.Count(blocks, "Guide / Install"); n != 1 {
		t.Fatalf("the heading is in the prompt %d times:\n%s", n, blocks)
	}
}

// The locator of an HTML source names its heading, and the locator is sent.
// A value redacted in the heading must not leave in the locator.
func TestSecretInAnHTMLHeadingIsNotSentInTheLocator(t *testing.T) {
	h := htmlHits("Keys / "+secretAWS, "Tokens / "+secretGitHub+" / old")
	chat := &fakeChat{tokens: []string{"Hidden [1]."}}
	rec := &recorder{}
	out := ask.New(keyword(h), chat, ask.Options{Redactor: redactor(t)}).Answer(context.Background(), question("keys"), rec.emit)
	wantKind(t, out, ask.Answered)
	blocks := sourceBlocks(t, chat.messages)
	for _, m := range chat.messages {
		for _, secret := range []string{secretAWS, secretGitHub} {
			if strings.Contains(m.Content, secret) {
				t.Fatalf("the prompt holds a secret value:\n%s", m.Content)
			}
		}
	}
	for _, want := range []string{
		`location="Keys / ` + redact.Placeholder + `, characters 1-80">`,
		`location="Tokens / ` + redact.Placeholder + ` / old, characters 101-180">`,
	} {
		if !strings.Contains(blocks, want) {
			t.Errorf("the prompt lacks %s:\n%s", want, blocks)
		}
	}
	if strings.Contains(blocks, "section=") {
		t.Fatalf("the heading is given a second time:\n%s", blocks)
	}
	// One value in each heading: counted once each, not twice.
	if out.Redacted != 2 || retrieved(t, rec).Redacted != 2 {
		t.Fatalf("counted %d", out.Redacted)
	}
	// The citations are as the index has them.
	if got := retrieved(t, rec).Result.Hits[0].Locator(); got != "Keys / "+secretAWS+", characters 1-80" {
		t.Fatalf("the hit changed: %q", got)
	}
}

// The same holds for a section offered in place of the passage: its locator
// names the section's heading.
func TestSecretInAnOfferedHTMLSectionHeadingIsNotSent(t *testing.T) {
	h := htmlHits("Keys / " + secretAWS)
	h[0].SectionID, h[0].SectionHeading = 100, "Keys / "+secretAWS
	h[0].SectionCharStart, h[0].SectionCharEnd = 0, 900
	exp := &sectionExpander{text: "Keys\n\nThe whole section, with no value in its text.\n"}
	chat := &fakeChat{tokens: []string{"Hidden [1]."}}
	out := ask.New(keyword(h), chat, ask.Options{Expander: exp, Redactor: redactor(t)}).Answer(context.Background(), question("keys"), nil)
	wantKind(t, out, ask.Answered)
	blocks := sourceBlocks(t, chat.messages)
	if strings.Contains(blocks, secretAWS) || strings.Contains(blocks, "section=") ||
		!strings.Contains(blocks, `location="Keys / `+redact.Placeholder+`, characters 1-900">`) ||
		!strings.Contains(blocks, "The whole section") {
		t.Fatalf("sources:\n%s", blocks)
	}

	// An expander that returns a locator of another shape: nothing of the
	// heading is kept from it.
	exp = &sectionExpander{text: "The whole section.\n", locator: "somewhere under Keys / " + secretAWS}
	chat = &fakeChat{tokens: []string{"Hidden [1]."}}
	ask.New(keyword(h), chat, ask.Options{Expander: exp, Redactor: redactor(t)}).Answer(context.Background(), question("keys"), nil)
	if blocks := sourceBlocks(t, chat.messages); strings.Contains(blocks, secretAWS) || !strings.Contains(blocks, `location="Keys / `+redact.Placeholder+`">`) {
		t.Fatalf("sources:\n%s", blocks)
	}
}

// sectionExpander offers one section text for every hit, at the locator
// the hit's section has, or at the locator given.
type sectionExpander struct {
	text    string
	locator string
}

func (e *sectionExpander) Section(_ context.Context, h search.Hit) (text, locator, heading string, complete bool, err error) {
	loc := e.locator
	if loc == "" {
		loc = h.SectionLocator()
	}
	return e.text, loc, h.SectionHeading, true, nil
}

// Review finding: a value split by an invisible character is not found in
// the heading as the file has it, and is whole again in the locator, which
// is written on one clean line. The heading is redacted as it is sent.
func TestSecretSplitByAnInvisibleCharacterIsNotSentInTheLocator(t *testing.T) {
	for _, split := range []string{"\u200e", "\u202e", "\ufeff", "\x01", "\x7f", "\u0085", "\U000e0041"} {
		heading := "Keys / " + secretAWS[:8] + split + secretAWS[8:]
		h := htmlHits(heading)
		h[0].SectionID, h[0].SectionHeading, h[0].SectionCharEnd = 100, heading, 900
		for name, opts := range map[string]ask.Options{
			"the passage": {Redactor: redactor(t)},
			"the section": {Redactor: redactor(t), Expander: &sectionExpander{text: "The whole section.\n"}},
		} {
			chat := &fakeChat{tokens: []string{"Hidden [1]."}}
			out := ask.New(keyword(h), chat, opts).Answer(context.Background(), question("keys"), nil)
			wantKind(t, out, ask.Answered)
			for _, m := range chat.messages {
				if strings.Contains(m.Content, secretAWS) {
					t.Fatalf("split by %q, %s: the prompt holds the value:\n%s", split, name, m.Content)
				}
			}
			if blocks := sourceBlocks(t, chat.messages); !strings.Contains(blocks, `location="Keys / `+redact.Placeholder+`, characters `) || out.Redacted != 1 {
				t.Fatalf("split by %q, %s: %d replaced:\n%s", split, name, out.Redacted, blocks)
			}
		}
	}
}
