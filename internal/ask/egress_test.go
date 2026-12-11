package ask_test

import (
	"context"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/egress"
	"idxr/internal/llm"
	"idxr/internal/search"
)

// egressLine is one call of a recorder, as the service made it.
type egressLine struct {
	kind, model      string
	passages, tokens int
	question         string
}

// egressRecorder collects the calls; sentAt is how many chat calls the
// backend had seen when each was recorded, and rankAt is the same for the
// re-ranking calls when rankCalls is set.
type egressRecorder struct {
	lines     []egressLine
	chat      *fakeChat
	rankCalls func() int
	sentAt    []int
	rankAt    []int
}

func (r *egressRecorder) Record(kind, model string, passages, tokens int, question string) {
	r.lines = append(r.lines, egressLine{kind, model, passages, tokens, question})
	if r.chat != nil {
		r.sentAt = append(r.sentAt, r.chat.calls)
	}
	if r.rankCalls != nil {
		r.rankAt = append(r.rankAt, r.rankCalls())
	}
}

// Task 3.1: a question is recorded once, before the stream, with the sources
// in the prompt, the prompt tokens, the model, and the cleaned question
// without its filter.
func TestChatRecord(t *testing.T) {
	s := found(3)
	chat := &fakeChat{tokens: []string{"Yes [1]."}}
	rec := &egressRecorder{chat: chat}
	out := ask.New(s, chat, ask.Options{Recorder: rec}).Answer(context.Background(),
		ask.Request{Question: "folder:notes kind:md what is the password"}, nil)
	wantKind(t, out, ask.Answered)
	if len(rec.lines) != 1 {
		t.Fatalf("lines %+v", rec.lines)
	}
	l := rec.lines[0]
	if l.kind != egress.KindChat || l.model != "fake-model" || l.passages != out.Cost.Used || l.passages != 3 ||
		l.tokens != out.Cost.Prompt || l.tokens <= 0 {
		t.Fatalf("line %+v, cost %+v", l, out.Cost)
	}
	if l.question != "what is the password" || strings.Contains(l.question, "folder:") {
		t.Fatalf("question %q", l.question)
	}
	if rec.sentAt[0] != 0 || chat.calls != 1 {
		t.Fatal("the line was not recorded before the request")
	}
}

// Task 3.1: a question that ends with no room, no passage, or no model, or
// whose filter does not parse, sends nothing and records nothing.
func TestNothingSentNothingRecorded(t *testing.T) {
	for name, tc := range map[string]struct {
		s    ask.Searcher
		chat *fakeChat
		q    string
		kind ask.OutcomeKind
	}{
		"no room":     {&fakeSearcher{res: search.Result{Hits: sized(3, 1500)}}, &fakeChat{window: 512}, "what was decided?", ask.NoRoom},
		"no passages": {&fakeSearcher{}, &fakeChat{}, "q", ask.NoPassages},
		"bad filter":  {found(2), &fakeChat{}, "before:nonsense q", ask.SearchFailed},
	} {
		rec := &egressRecorder{}
		out := ask.New(tc.s, tc.chat, ask.Options{Recorder: rec, Rerank: true}).Answer(context.Background(), question(tc.q), nil)
		wantKind(t, out, tc.kind)
		if len(rec.lines) != 0 || tc.chat.calls != 0 {
			t.Fatalf("%s: lines %+v, calls %d", name, rec.lines, tc.chat.calls)
		}
	}
}

// Task 3.1: a question stopped after the result is announced but before the
// stream sends nothing and records nothing.
func TestCancelledBeforeStreamRecordsNothing(t *testing.T) {
	s := found(1)
	chat := &fakeChat{tokens: []string{"hi"}, obey: true}
	rec := &egressRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := ask.New(s, chat, ask.Options{Recorder: rec}).Answer(ctx, question("q"), func(ev ask.Event) {
		if ev.Kind == ask.Retrieved {
			cancel()
		}
	})
	if len(rec.lines) != 0 || chat.calls != 0 {
		t.Fatalf("a question stopped before the stream wrote %+v and called %d times", rec.lines, chat.calls)
	}
	if !out.Stopped || out.Text != "" {
		t.Fatalf("outcome %+v, want stopped with no text", out)
	}
}

// Task 3.1: a service without a chat model sends nothing and records nothing.
func TestNoModelNotRecorded(t *testing.T) {
	rec := &egressRecorder{}
	var chat llm.Chat
	out := ask.New(found(2), chat, ask.Options{Recorder: rec}).Answer(context.Background(), question("q"), nil)
	wantKind(t, out, ask.NoModel)
	if len(rec.lines) != 0 {
		t.Fatalf("lines %+v", rec.lines)
	}
}

// Task 3.2: a re-ranking call is recorded before it is sent, with the
// candidates it carries, its token estimate, and the question; the answer
// that follows is a second line.
func TestRerankRecord(t *testing.T) {
	s := found(4)
	chat := &stagedChat{fakeChat: fakeChat{tokens: []string{"Yes [1]."}}, ranking: []string{"[2,1,4,3]"}}
	rec := &egressRecorder{rankCalls: func() int { return chat.rankCalls }}
	out := ask.New(s, chat, ask.Options{Rerank: true, Recorder: rec}).Answer(context.Background(), question("kind:md which one"), nil)
	wantKind(t, out, ask.Answered)
	if !out.Reranked || len(rec.lines) != 2 {
		t.Fatalf("reranked %v, lines %+v", out.Reranked, rec.lines)
	}
	r, c := rec.lines[0], rec.lines[1]
	if r.kind != egress.KindRerank || r.passages != 4 || r.tokens != llm.RerankTokens(chat.rankMessages) ||
		r.question != "which one" || r.model != "fake-model" {
		t.Fatalf("rerank line %+v", r)
	}
	if c.kind != egress.KindChat || c.question != "which one" {
		t.Fatalf("chat line %+v", c)
	}
	if len(rec.rankAt) != 2 || rec.rankAt[0] != 0 || rec.rankAt[1] != 1 {
		t.Fatalf("the rerank line was not written before the call: %v", rec.rankAt)
	}
}

// A re-ranking call that does not fit is not sent and not recorded.
func TestRerankNotSentNotRecorded(t *testing.T) {
	s := &fakeSearcher{res: search.Result{Hits: sized(3, 600)}}
	chat := &stagedChat{fakeChat: fakeChat{tokens: []string{"x"}, window: 1}}
	rec := &egressRecorder{}
	ask.New(s, chat, ask.Options{Rerank: true, Recorder: rec}).Answer(context.Background(), question("q"), nil)
	if chat.rankCalls != 0 {
		t.Fatal("the call was sent")
	}
	for _, l := range rec.lines {
		if l.kind == egress.KindRerank {
			t.Fatalf("an unsent call was recorded: %+v", rec.lines)
		}
	}
}

// A service without a recorder works as before.
func TestNoRecorder(t *testing.T) {
	out, _ := run(context.Background(), found(1), &fakeChat{tokens: []string{"ok [1]"}}, question("q"))
	wantKind(t, out, ask.Answered)
}
