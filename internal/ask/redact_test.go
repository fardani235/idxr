package ask_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/egress"
	"idxr/internal/llm"
	"idxr/internal/redact"
	"idxr/internal/search"
)

// Made-up values, assembled from pieces so that no line of this file holds
// something a secret scanner would report.
var (
	secretAWS    = "AKIA" + "IOSFODNN7EXAMPLE"
	secretGitHub = "gh" + "p_" + "16C7e42F292c6912E7710c838347Ae178B4a"
	secretHex    = "9f86d081884c7d659a2feaa0c55ad015"
	// secretLong is one value of 2,400 bytes: about 1,800 tokens by the
	// estimate, and four once it is replaced.
	secretLong = strings.Repeat("9f86d081884c7d65a2fe0c55", 100)
)

func redactor(t *testing.T, allow ...string) *redact.Redactor {
	t.Helper()
	r, err := redact.New(allow)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// withText is n hits whose texts are the given ones, in order.
func withText(texts ...string) []search.Hit {
	out := hits(len(texts))
	for i, text := range texts {
		out[i].Text = text
		out[i].Path = fmt.Sprintf("notes/n%d.md", i+1)
	}
	return out
}

func keyword(h []search.Hit) *fakeSearcher {
	return &fakeSearcher{res: search.Result{Hits: h, Mode: search.ModeKeyword}}
}

// sourceBlocks is the part of the last message that holds the sources:
// everything before the question.
func sourceBlocks(t *testing.T, messages []llm.Message) string {
	t.Helper()
	if len(messages) == 0 {
		t.Fatal("no prompt was sent")
	}
	last := messages[len(messages)-1].Content
	at := strings.LastIndex(last, "Question: ")
	if at < 0 || !strings.HasPrefix(last, "Sources:") {
		t.Fatalf("not a prompt: %q", last)
	}
	return last[:at]
}

// passageBlocks is the part of a re-ranking request that holds the passages.
func passageBlocks(t *testing.T, messages []llm.Message) string {
	t.Helper()
	if len(messages) != 2 {
		t.Fatalf("not a re-ranking request: %d messages", len(messages))
	}
	_, rest, ok := strings.Cut(messages[1].Content, "Passages:\n\n")
	if !ok {
		t.Fatalf("not a re-ranking request: %q", messages[1].Content)
	}
	at := strings.LastIndex(rest, "There are ")
	return rest[:at]
}

func retrieved(t *testing.T, rec *recorder) ask.Event {
	t.Helper()
	for _, ev := range rec.events {
		if ev.Kind == ask.Retrieved {
			return ev
		}
	}
	t.Fatalf("no Retrieved event among %v", rec.kinds())
	return ask.Event{}
}

// 3.2: the prompt of an answer holds the placeholder and not the value, in
// the text and in the heading; the hits, and so the citations, are as the
// index has them; and both the event and the outcome carry the count.
func TestAnswerPromptIsRedacted(t *testing.T) {
	h := withText("The deploy key is "+secretAWS+" and the token is "+secretGitHub+".\n", "Nothing secret here.\n")
	h[1].HeadingPath = "Keys > " + secretHex
	original := append([]search.Hit(nil), h...)
	chat := &fakeChat{tokens: []string{"It is hidden [1]."}}
	rec := &recorder{}
	out := ask.New(keyword(h), chat, ask.Options{Redactor: redactor(t)}).Answer(context.Background(), question("what is the key"), rec.emit)
	wantKind(t, out, ask.Answered)

	blocks := sourceBlocks(t, chat.messages)
	for _, secret := range []string{secretAWS, secretGitHub, secretHex} {
		if strings.Contains(blocks, secret) {
			t.Errorf("the prompt holds a secret value:\n%s", blocks)
		}
	}
	if n := strings.Count(blocks, redact.Placeholder); n != 3 {
		t.Fatalf("%d placeholders in the sources:\n%s", n, blocks)
	}
	if !strings.Contains(blocks, "The deploy key is [redacted] and the token is [redacted].\n</source>") ||
		!strings.Contains(blocks, `section="Keys ) [redacted]"`) {
		t.Fatalf("sources:\n%s", blocks)
	}
	// The paths and the places are what a citation names: they are as they were.
	if !strings.Contains(blocks, `file="notes/n1.md" location="lines 10-14"`) {
		t.Fatalf("sources:\n%s", blocks)
	}
	// The model is told what the placeholder is.
	if !strings.Contains(chat.messages[0].Content, "[redacted]") || !strings.Contains(chat.messages[0].Content, "Do not guess or restore") {
		t.Fatalf("system prompt: %q", chat.messages[0].Content)
	}
	ev := retrieved(t, rec)
	if out.Redacted != 3 || ev.Redacted != 3 {
		t.Fatalf("outcome %d, event %d", out.Redacted, ev.Redacted)
	}
	// What the caller is given, and cites from, is the text of the index.
	if !reflect.DeepEqual(ev.Result.Hits, original) || !reflect.DeepEqual(h, original) {
		t.Fatalf("the hits changed:\n%+v", ev.Result.Hits)
	}
	// No early event: nothing was re-ranked.
	if got := rec.kinds(); got[0] != ask.Retrieved {
		t.Fatalf("event kinds %v", got)
	}
}

// 3.2: without a redactor, as for a local model and a loopback endpoint,
// the source blocks hold the passages as they are and nothing is counted.
// The fixed rule about the placeholder is in the prompt all the same, so it
// is the source blocks that are looked at.
func TestNoRedactorSendsThePassagesAsTheyAre(t *testing.T) {
	h := withText("The deploy key is "+secretAWS+".\n", "Second with "+secretHex+".\n")
	chat := &stagedChat{ranking: []string{"[1,2]"}}
	chat.tokens = []string{"It is [1]."}
	rec := &recorder{}
	out := ask.New(keyword(h), chat, ask.Options{Rerank: true}).Answer(context.Background(), question("what is the key"), rec.emit)
	wantKind(t, out, ask.Answered)
	for _, blocks := range []string{sourceBlocks(t, chat.messages), passageBlocks(t, chat.rankMessages)} {
		if !strings.Contains(blocks, secretAWS) || !strings.Contains(blocks, secretHex) || strings.Contains(blocks, redact.Placeholder) {
			t.Fatalf("blocks:\n%s", blocks)
		}
	}
	if out.Redacted != 0 || retrieved(t, rec).Redacted != 0 {
		t.Fatalf("counted %d", out.Redacted)
	}
	for _, k := range rec.kinds() {
		if k == ask.Redacted {
			t.Fatal("a Redacted event without a redactor")
		}
	}
	if !strings.Contains(chat.messages[0].Content, redact.Placeholder) {
		t.Fatal("the fixed rule is not in the prompt")
	}
}

// 3.2: a section offered in place of its passage is redacted like one.
func TestOfferedSectionIsRedacted(t *testing.T) {
	h := sectioned(withText("short passage\n"))
	exp := &fakeExpander{sections: map[int64]string{h[0].ChunkID: "## Keys\n\nprod: " + secretGitHub + "\nstage: " + secretAWS + "\n"}}
	chat := &fakeChat{tokens: []string{"Hidden [1]."}}
	out := ask.New(keyword(h), chat, ask.Options{Expander: exp, Redactor: redactor(t)}).Answer(context.Background(), question("keys"), nil)
	blocks := sourceBlocks(t, chat.messages)
	if strings.Contains(blocks, secretGitHub) || strings.Contains(blocks, secretAWS) ||
		!strings.Contains(blocks, "prod: [redacted]\nstage: [redacted]\n") || out.Redacted != 2 {
		t.Fatalf("%d replaced:\n%s", out.Redacted, blocks)
	}
}

// 3.2: the request of a re-ranking call is redacted, the reader is told
// before it leaves, and a value in both requests is counted in each.
func TestRerankRequestIsRedacted(t *testing.T) {
	h := withText("The deploy key is "+secretAWS+".\n", "Clean.\n", "Another "+secretHex+" here.\n")
	h[1].HeadingPath = "Tokens > " + secretGitHub
	chat := &stagedChat{ranking: []string{"[3,1,2]"}}
	chat.tokens = []string{"Hidden [1]."}
	rec := &recorder{}
	var callsAtEvent []int
	emit := func(ev ask.Event) {
		if ev.Kind == ask.Redacted {
			callsAtEvent = append(callsAtEvent, chat.rankCalls)
		}
		rec.emit(ev)
	}
	out := ask.New(keyword(h), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("keys"), emit)
	wantKind(t, out, ask.Answered)
	if !out.Reranked || chat.rankCalls != 1 {
		t.Fatalf("reranked %v, %d calls", out.Reranked, chat.rankCalls)
	}
	passages := passageBlocks(t, chat.rankMessages)
	for _, secret := range []string{secretAWS, secretHex, secretGitHub} {
		if strings.Contains(passages, secret) {
			t.Fatalf("the re-ranking request holds a secret value:\n%s", passages)
		}
	}
	if n := strings.Count(passages, redact.Placeholder); n != 3 || !strings.Contains(passages, `section="Tokens ) [redacted]"`) {
		t.Fatalf("%d placeholders:\n%s", n, passages)
	}
	if !strings.Contains(chat.rankMessages[0].Content, "[redacted]") || !strings.Contains(chat.rankMessages[0].Content, "Do not guess or restore") {
		t.Fatalf("re-ranking rules: %q", chat.rankMessages[0].Content)
	}
	// One early event, with the request's count, before the request left.
	if got := rec.kinds(); len(got) < 2 || got[0] != ask.Redacted || got[1] != ask.Retrieved {
		t.Fatalf("event kinds %v", got)
	}
	if rec.events[0].Redacted != 3 || !reflect.DeepEqual(callsAtEvent, []int{0}) {
		t.Fatalf("early event %d, at call %v", rec.events[0].Redacted, callsAtEvent)
	}
	// Three in the re-ranking request and three in the prompt.
	if out.Redacted != 6 || retrieved(t, rec).Redacted != 6 {
		t.Fatalf("outcome %d, event %d", out.Redacted, retrieved(t, rec).Redacted)
	}
	if blocks := sourceBlocks(t, chat.messages); strings.Count(blocks, redact.Placeholder) != 3 || strings.Contains(blocks, secretAWS) {
		t.Fatalf("sources:\n%s", blocks)
	}
	// The order the model gave is applied to the hits as the index has them.
	if got := paths(retrieved(t, rec).Result.Hits); !reflect.DeepEqual(got, []string{"notes/n3.md", "notes/n1.md", "notes/n2.md"}) {
		t.Fatalf("order %v", got)
	}
	if !strings.Contains(retrieved(t, rec).Result.Hits[1].Text, secretAWS) {
		t.Fatal("the hit lost its text")
	}
}

// 3.2: a value that crosses the cut of a re-ranking request is replaced
// whole before the cut: no start of it is sent, and the placeholder is not
// cut. 3.3: a value that starts after the cut is not counted for the request.
func TestSecretAtTheRerankCut(t *testing.T) {
	filler := func(n int) string { return strings.Repeat("word ", n/5) + strings.Repeat("x", n%5) }
	cases := []struct {
		name string
		// before is how many characters come before the value.
		before int
		// shown says the request shows a placeholder for the value.
		shown bool
	}{
		{"well before the cut", 100, true},
		{"the value crosses the cut", llm.RerankPassageChars - 10, true},
		{"the placeholder crosses the cut", llm.RerankPassageChars - 4, true},
		{"the placeholder starts on the last character", llm.RerankPassageChars - 1, true},
		{"the value starts at the cut", llm.RerankPassageChars, false},
		{"the value starts after the cut", llm.RerankPassageChars + 50, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text := filler(c.before) + secretGitHub + " and then the rest of the passage goes on for a while.\n"
			h := withText(text, "Clean passage.\n")
			chat := &stagedChat{ranking: []string{"[1,2]"}}
			chat.tokens = []string{"Hidden [1]."}
			rec := &recorder{}
			out := ask.New(keyword(h), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("keys"), rec.emit)
			wantKind(t, out, ask.Answered)
			passages := passageBlocks(t, chat.rankMessages)
			// No part of the value: not the whole, and not its first bytes.
			for n := len(secretGitHub); n >= 4; n-- {
				if strings.Contains(passages, secretGitHub[:n]) {
					t.Fatalf("the request holds the first %d bytes of the value:\n%s", n, passages)
				}
			}
			// The placeholder is whole or absent: no piece of it ends the text.
			body, _, _ := strings.Cut(passages, "\n</passage>")
			shown := strings.Count(body, redact.Placeholder)
			for n := len(redact.Placeholder) - 1; n >= 1; n-- {
				if strings.HasSuffix(strings.TrimSuffix(body, " …"), redact.Placeholder[:n]) {
					t.Fatalf("the request ends inside a placeholder:\n%s", body)
				}
			}
			want, early := 0, 0
			if c.shown {
				want, early = 1, 1
			}
			if shown != want {
				t.Fatalf("%d placeholders shown, want %d:\n%s", shown, want, body)
			}
			// The request counts what it shows; the prompt holds the passage
			// whole, so it always counts the value.
			if out.Redacted != want+1 {
				t.Fatalf("counted %d, want %d", out.Redacted, want+1)
			}
			var events []int
			for _, ev := range rec.events {
				if ev.Kind == ask.Redacted {
					events = append(events, ev.Redacted)
				}
			}
			if len(events) != early || (early == 1 && events[0] != 1) {
				t.Fatalf("early events %v", events)
			}
		})
	}
}

// 3.3: a source the token budget dropped was not sent, and what was
// replaced in it is not counted.
func TestDroppedSourcesAreNotCounted(t *testing.T) {
	// A window of 4096 has room for four of these passages; see
	// TestPromptSetIsTheCitationSet.
	var texts []string
	for i := 0; i < 8; i++ {
		texts = append(texts, strings.Repeat("abcd ", 300)+secretAWS+"\n")
	}
	chat := &fakeChat{tokens: []string{"Decided [1]."}, window: 4096}
	rec := &recorder{}
	out := ask.New(keyword(withText(texts...)), chat, ask.Options{Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
	wantKind(t, out, ask.Answered)
	used, dropped := out.Cost.Used, out.Cost.Dropped
	if used < 1 || dropped < 1 || used+dropped != 8 {
		t.Fatalf("%d used and %d dropped: the window does not exercise a drop", used, dropped)
	}
	if out.Redacted != used || retrieved(t, rec).Redacted != used {
		t.Fatalf("counted %d for %d sources in the prompt", out.Redacted, used)
	}
	if n := strings.Count(sourceBlocks(t, chat.messages), redact.Placeholder); n != used {
		t.Fatalf("%d placeholders for %d sources", n, used)
	}
}

// 3.3: the prompt is fitted with the redacted copies. A source that fits
// only once its value is replaced is in the prompt, whole, and the cost and
// the egress line are those of the request that was sent.
func TestFitUsesRedactedText(t *testing.T) {
	text := "The key is " + secretLong + " and that is all.\n"
	window := 2048

	// As it is, the passage does not fit the window.
	plain := &fakeChat{tokens: []string{"never sent"}, window: window}
	out := ask.New(keyword(withText(text)), plain, ask.Options{}).Answer(context.Background(), question("q"), nil)
	wantKind(t, out, ask.NoRoom)
	if plain.calls != 0 {
		t.Fatal("the test passage fits without redaction")
	}

	chat := &fakeChat{tokens: []string{"Hidden [1]."}, window: window}
	rec := &egressRecorder{chat: chat}
	events := &recorder{}
	out = ask.New(keyword(withText(text)), chat, ask.Options{Redactor: redactor(t), Recorder: rec}).Answer(context.Background(), question("q"), events.emit)
	wantKind(t, out, ask.Answered)
	if out.Cost.Used != 1 || out.Cost.Dropped != 0 || out.Redacted != 1 {
		t.Fatalf("cost %+v, %d replaced", out.Cost, out.Redacted)
	}
	blocks := sourceBlocks(t, chat.messages)
	if !strings.Contains(blocks, "The key is [redacted] and that is all.\n") {
		t.Fatalf("the source is not whole:\n%s", blocks)
	}
	// The count is that of the messages that were sent.
	want := llm.BuildPrompt(nil, []llm.Source{{Path: "notes/n1.md", Locator: "lines 10-14", Heading: "Top > Section",
		Text: "The key is [redacted] and that is all.\n"}}, "q", chat.Budget())
	if !reflect.DeepEqual(want.Messages, chat.messages) || want.Cost != out.Cost {
		t.Fatalf("cost %+v, want %+v", out.Cost, want.Cost)
	}
	if retrieved(t, events).Cost != out.Cost {
		t.Fatal("the event and the outcome name different costs")
	}
	if len(rec.lines) != 1 || rec.lines[0].kind != egress.KindChat || rec.lines[0].tokens != out.Cost.Prompt || rec.lines[0].passages != 1 {
		t.Fatalf("egress %+v, cost %+v", rec.lines, out.Cost)
	}
}

// 3.3: the request of a re-ranking call is fitted with the redacted copies
// too, and its egress line names the tokens of the request that was sent.
func TestRerankFitUsesRedactedText(t *testing.T) {
	// Each passage is 500 characters, all of it one value. Two of them cost
	// about 700 tokens as they are and under 20 replaced.
	value := func(i int) string {
		sum := sha256.Sum256([]byte{byte(i)})
		return strings.Repeat(hex.EncodeToString(sum[:]), 8)[:500]
	}
	h := withText(value(1)+"\n", value(2)+"\n", value(3)+"\n")
	window := 1000

	plain := &stagedChat{ranking: []string{"[1,2,3]"}}
	plain.tokens, plain.window = []string{"x [1]."}, window
	out := ask.New(keyword(h), plain, ask.Options{Rerank: true}).Answer(context.Background(), question("q"), nil)
	if plain.rankCalls != 0 || out.RerankNotice != ask.RerankFailed {
		t.Fatalf("the test passages fit without redaction: %d calls, notice %q", plain.rankCalls, out.RerankNotice)
	}

	chat := &stagedChat{ranking: []string{"[3,2,1]"}}
	chat.tokens, chat.window = []string{"Hidden [1]."}, window
	rec := &egressRecorder{}
	out = ask.New(keyword(h), chat, ask.Options{Rerank: true, Redactor: redactor(t), Recorder: rec}).Answer(context.Background(), question("q"), nil)
	if chat.rankCalls != 1 || !out.Reranked || out.RerankNotice != "" {
		t.Fatalf("%d calls, reranked %v, notice %q", chat.rankCalls, out.Reranked, out.RerankNotice)
	}
	passages := passageBlocks(t, chat.rankMessages)
	if strings.Count(passages, "<passage number=") != 3 || strings.Count(passages, redact.Placeholder) != 3 || strings.Contains(passages, value(1)[:16]) {
		t.Fatalf("request:\n%s", passages)
	}
	if !llm.RerankFits(chat.rankMessages, chat.Budget()) {
		t.Fatal("a request that does not fit was sent")
	}
	if len(rec.lines) == 0 || rec.lines[0].kind != egress.KindRerank || rec.lines[0].tokens != llm.RerankTokens(chat.rankMessages) || rec.lines[0].passages != 3 {
		t.Fatalf("egress %+v, request %d tokens", rec.lines, llm.RerankTokens(chat.rankMessages))
	}
	// Three in the request, and one for each source the prompt has room for.
	if out.Cost.Used < 1 || out.Redacted != 3+out.Cost.Used {
		t.Fatalf("counted %d with %d sources in the prompt", out.Redacted, out.Cost.Used)
	}
}

// 3.3: a re-ranking request that leaves passages out counts the ones it
// holds, and one that is not sent counts nothing.
func TestRerankCountsOnlyWhatIsSent(t *testing.T) {
	t.Run("some passages fit", func(t *testing.T) {
		var texts []string
		for i := 0; i < 10; i++ {
			texts = append(texts, secretAWS+" "+strings.Repeat(string(rune('b'+i)), 580)+"\n")
		}
		chat := &stagedChat{reverse: true}
		chat.tokens, chat.window = []string{"An answer [1]."}, 1500
		rec := &recorder{}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
		if chat.rankCalls != 1 {
			t.Fatalf("%d calls, notice %q", chat.rankCalls, out.RerankNotice)
		}
		sent := strings.Count(passageBlocks(t, chat.rankMessages), "<passage number=")
		if sent < 2 || sent >= 10 {
			t.Fatalf("%d of 10 passages were sent: the window does not exercise the fit", sent)
		}
		if rec.events[0].Kind != ask.Redacted || rec.events[0].Redacted != sent {
			t.Fatalf("early event %+v for %d passages", rec.events[0], sent)
		}
		if out.Redacted != sent+out.Cost.Used {
			t.Fatalf("counted %d for %d passages and %d sources", out.Redacted, sent, out.Cost.Used)
		}
	})
	t.Run("the request does not fit", func(t *testing.T) {
		// Prose the scan leaves alone, too long for the window even so.
		long := strings.Repeat("abcd ", 119) + secretAWS + "\n"
		chat := &stagedChat{ranking: []string{"[1,2]"}}
		chat.tokens, chat.window = []string{"x [1]."}, 600
		rec := &recorder{}
		out := ask.New(keyword(withText(long, long)), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
		if chat.rankCalls != 0 || out.RerankNotice != ask.RerankFailed {
			t.Fatalf("%d calls, notice %q", chat.rankCalls, out.RerankNotice)
		}
		for _, k := range rec.kinds() {
			if k == ask.Redacted {
				t.Fatal("a Redacted event for a request that was not sent")
			}
		}
		// Only the sources of the prompt, if any fit, are counted.
		if out.Redacted != out.Cost.Used {
			t.Fatalf("counted %d for %d sources", out.Redacted, out.Cost.Used)
		}
	})
	t.Run("the question was stopped before the request", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		s := keyword(withText("a "+secretAWS+"\n", "b "+secretHex+"\n"))
		s.during = cancel
		chat := &stagedChat{ranking: []string{"[1,2]"}}
		rec := &recorder{}
		out := ask.New(s, chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(ctx, question("q"), rec.emit)
		if !out.Stopped || out.Redacted != 0 || chat.rankCalls != 0 || len(rec.events) != 0 {
			t.Fatalf("outcome %+v, %d calls, events %v", out, chat.rankCalls, rec.kinds())
		}
	})
}

// 3.3 and 4.1: whatever the question ends as after a redacted request, the
// outcome keeps the count, and the reader was told before it ended.
func TestFailuresKeepTheCount(t *testing.T) {
	texts := []string{"The key is " + secretAWS + ".\n", "Clean.\n"}
	t.Run("the model fails", func(t *testing.T) {
		chat := &fakeChat{err: errors.New("boom")}
		rec := &recorder{}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
		wantKind(t, out, ask.ModelFailed)
		if out.Redacted != 1 || retrieved(t, rec).Redacted != 1 {
			t.Fatalf("outcome %d", out.Redacted)
		}
	})
	t.Run("the model returns nothing", func(t *testing.T) {
		chat := &fakeChat{}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Redactor: redactor(t)}).Answer(context.Background(), question("q"), nil)
		wantKind(t, out, ask.ModelEmpty)
		if out.Redacted != 1 {
			t.Fatalf("outcome %d", out.Redacted)
		}
	})
	t.Run("the answer is cut off", func(t *testing.T) {
		chat := &fakeChat{tokens: []string{strings.Repeat("a", llm.MaxAnswerBytes), "b"}}
		rec := &recorder{}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
		if !out.TooLong || out.Redacted != 1 || retrieved(t, rec).Redacted != 1 {
			t.Fatalf("too long %v, %d", out.TooLong, out.Redacted)
		}
	})
	t.Run("the answer is stopped", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		chat := &fakeChat{tokens: []string{"partial ", "never"}, obey: true, after: func(int) { cancel() }}
		rec := &recorder{}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Redactor: redactor(t)}).Answer(ctx, question("q"), rec.emit)
		if !out.Stopped || out.Redacted != 1 || retrieved(t, rec).Redacted != 1 {
			t.Fatalf("stopped %v, %d", out.Stopped, out.Redacted)
		}
	})
	t.Run("no room after a re-ranking request", func(t *testing.T) {
		// The request shows 600 characters of each passage and fits; the
		// prompt would hold each passage whole, and none fits.
		long := "k " + secretAWS + " " + strings.Repeat("abcd ", 2000) + "\n"
		chat := &stagedChat{ranking: []string{"[2,1]"}}
		chat.tokens, chat.window = []string{"never sent"}, 1200
		rec := &recorder{}
		out := ask.New(keyword(withText(long, long)), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
		wantKind(t, out, ask.NoRoom)
		if chat.rankCalls != 1 || chat.calls != 0 {
			t.Fatalf("%d re-ranking calls, %d answers", chat.rankCalls, chat.calls)
		}
		// Two in the request that left; none for the prompt that did not.
		if out.Redacted != 2 || retrieved(t, rec).Redacted != 2 || rec.events[0].Kind != ask.Redacted {
			t.Fatalf("outcome %d, events %v", out.Redacted, rec.kinds())
		}
	})
	t.Run("stopped during the re-ranking call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		chat := &stagedChat{hang: true, duringRank: cancel}
		rec := &recorder{}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(ctx, question("q"), rec.emit)
		if !out.Stopped || chat.rankCalls != 1 {
			t.Fatalf("outcome %+v, %d calls", out, chat.rankCalls)
		}
		// The passages were never reported, and the reader was still told.
		if got := rec.kinds(); !reflect.DeepEqual(got, []ask.EventKind{ask.Redacted}) || rec.events[0].Redacted != 1 || out.Redacted != 1 {
			t.Fatalf("events %v, outcome %d", got, out.Redacted)
		}
	})
	t.Run("the re-ranking call fails", func(t *testing.T) {
		chat := &stagedChat{rankErr: errors.New("boom")}
		chat.tokens = []string{"Fine [1]."}
		out := ask.New(keyword(withText(texts...)), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("q"), nil)
		if out.RerankNotice != ask.RerankFailed || out.Redacted != 2 {
			t.Fatalf("notice %q, %d", out.RerankNotice, out.Redacted)
		}
	})
}

// 3.3: outcomes that sent nothing count nothing.
func TestNothingSentCountsNothing(t *testing.T) {
	r := redactor(t)
	h := withText("The key is " + secretAWS + ".\n")
	for name, out := range map[string]ask.Outcome{
		"no model":      ask.New(keyword(h), nil, ask.Options{Redactor: r}).Answer(context.Background(), question("q"), nil),
		"no passages":   ask.New(found(0), &fakeChat{}, ask.Options{Redactor: r}).Answer(context.Background(), question("q"), nil),
		"search failed": ask.New(&fakeSearcher{err: errors.New("x")}, &fakeChat{}, ask.Options{Redactor: r}).Answer(context.Background(), question("q"), nil),
		"no room":       ask.New(keyword(h), &fakeChat{window: 512}, ask.Options{Redactor: r}).Answer(context.Background(), question("q"), nil),
		"clean passage": ask.New(found(2), &fakeChat{tokens: []string{"a [1]"}}, ask.Options{Redactor: r}).Answer(context.Background(), question("q"), nil),
	} {
		if out.Redacted != 0 {
			t.Errorf("%s: counted %d", name, out.Redacted)
		}
	}
}

// 3.2: the question and the earlier turns are sent as they are, and are not
// counted; only the passages are scanned.
func TestQuestionAndHistoryAreNotScanned(t *testing.T) {
	h := withText("The key is "+secretAWS+".\n", "Clean.\n")
	chat := &stagedChat{ranking: []string{"[1,2]"}}
	chat.tokens = []string{"Hidden [1]."}
	req := ask.Request{
		Question: "is " + secretGitHub + " still valid",
		History:  []llm.Exchange{{Question: "what about " + secretHex, Answer: "It was " + secretHex + " [1]."}},
	}
	s := keyword(h)
	out := ask.New(s, chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), req, nil)
	wantKind(t, out, ask.Answered)
	last := chat.messages[len(chat.messages)-1].Content
	if !strings.HasSuffix(last, "Question: is "+secretGitHub+" still valid") {
		t.Fatalf("the question was changed: %q", last[len(last)-80:])
	}
	if chat.messages[1].Content != "what about "+secretHex || !strings.Contains(chat.messages[2].Content, secretHex) {
		t.Fatalf("the history was changed: %q / %q", chat.messages[1].Content, chat.messages[2].Content)
	}
	if !strings.Contains(chat.rankMessages[1].Content, "Question: is "+secretGitHub+" still valid") {
		t.Fatal("the question of the re-ranking request was changed")
	}
	if !strings.Contains(s.queries[0], secretGitHub) {
		t.Fatal("the retrieval query was changed")
	}
	// One passage value, in each of the two requests.
	if out.Redacted != 2 {
		t.Fatalf("counted %d", out.Redacted)
	}
}

// 3.2: asking again redacts the same values in the same way.
func TestRepeatedQuestionsRedactAlike(t *testing.T) {
	h := withText("The key is "+secretAWS+" and "+secretHex+".\n", "Token "+secretGitHub+".\n")
	r := redactor(t)
	var prompts []string
	var counts []int
	for i := 0; i < 3; i++ {
		chat := &fakeChat{tokens: []string{"Hidden [1]."}}
		out := ask.New(keyword(h), chat, ask.Options{Redactor: r}).Answer(context.Background(), question("q"), nil)
		prompts = append(prompts, chat.messages[len(chat.messages)-1].Content)
		counts = append(counts, out.Redacted)
	}
	if prompts[0] != prompts[1] || prompts[1] != prompts[2] || !reflect.DeepEqual(counts, []int{3, 3, 3}) {
		t.Fatalf("counts %v", counts)
	}
}

// 3.2: an allowlist keeps its values in both requests, and the rest go.
func TestAllowlistReachesBothRequests(t *testing.T) {
	h := withText("Example "+secretAWS+" and real "+secretGitHub+".\n", "Clean.\n")
	chat := &stagedChat{ranking: []string{"[1,2]"}}
	chat.tokens = []string{"Hidden [1]."}
	out := ask.New(keyword(h), chat, ask.Options{Rerank: true, Redactor: redactor(t, `AKIA[A-Z0-9]{9}EXAMPLE`)}).
		Answer(context.Background(), question("q"), nil)
	for _, blocks := range []string{sourceBlocks(t, chat.messages), passageBlocks(t, chat.rankMessages)} {
		if !strings.Contains(blocks, "Example "+secretAWS+" and real [redacted].") || strings.Contains(blocks, secretGitHub) {
			t.Fatalf("blocks:\n%s", blocks)
		}
	}
	if out.Redacted != 2 {
		t.Fatalf("counted %d", out.Redacted)
	}
}

// A passage that already holds the placeholder text, as a Database file
// does, is not counted as redacted.
func TestPlaceholderInAPassageIsNotCounted(t *testing.T) {
	h := withText("password [redacted] for the role\n", "Clean.\n")
	chat := &stagedChat{ranking: []string{"[1,2]"}}
	chat.tokens = []string{"Hidden [1]."}
	rec := &recorder{}
	out := ask.New(keyword(h), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("q"), rec.emit)
	if out.Redacted != 0 || rec.kinds()[0] != ask.Retrieved {
		t.Fatalf("counted %d, events %v", out.Redacted, rec.kinds())
	}
	if !strings.Contains(sourceBlocks(t, chat.messages), "password [redacted] for the role") {
		t.Fatal("the passage was changed")
	}
}

// A passage is cut from its file by length, so its text can begin or end
// inside a value. The piece is replaced in both requests; a heading is not
// cut and is scanned without that rule.
func TestPieceOfAValueAtAPassageEdge(t *testing.T) {
	piece := secretGitHub[:14]
	h := withText("The deploy token is "+piece, secretGitHub[14:]+" and that is the token.\n")
	h[0].HeadingPath, h[1].HeadingPath = "release-notes-v2", "release-notes-v2"
	chat := &stagedChat{ranking: []string{"[1,2]"}}
	chat.tokens = []string{"Hidden [1]."}
	out := ask.New(keyword(h), chat, ask.Options{Rerank: true, Redactor: redactor(t)}).Answer(context.Background(), question("q"), nil)
	wantKind(t, out, ask.Answered)
	for _, blocks := range []string{sourceBlocks(t, chat.messages), passageBlocks(t, chat.rankMessages)} {
		if strings.Contains(blocks, piece) || strings.Contains(blocks, secretGitHub[14:]) {
			t.Fatalf("a piece of the value was sent:\n%s", blocks)
		}
		if !strings.Contains(blocks, "The deploy token is [redacted]") || !strings.Contains(blocks, "[redacted] and that is the token.") {
			t.Fatalf("blocks:\n%s", blocks)
		}
		if strings.Count(blocks, `section="release-notes-v2"`) != 2 {
			t.Fatalf("a heading was changed:\n%s", blocks)
		}
	}
	// Two pieces, in each of the two requests.
	if out.Redacted != 4 {
		t.Fatalf("counted %d", out.Redacted)
	}
}
