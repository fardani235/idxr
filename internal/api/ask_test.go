package api_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

const askKeys = "answer answer_tokens citations command context_tokens error filters mode model outcome prompt_tokens question " +
	"rerank_notice reranked session session_saved sources_dropped sources_used version warnings"

const citationKeys = "char_end char_start first_line heading kind last_line locator number page path text"

// local-api-mcp 3.1: every way a question ends, and the status it has.
func TestAskOutcomes(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))
	ask := func(q string) (*api.AskResult, *api.Error) {
		t.Helper()
		res, name, fail := svc.Ask(bg, api.AskRequest{Question: q}, nil)
		if fail == nil && name != "default" {
			t.Fatalf("workspace %q", name)
		}
		return res, fail
	}

	// Answered.
	res, fail := ask("what is the pricing floor?")
	if fail != nil {
		t.Fatal(fail)
	}
	doc := res.Document
	if doc.Version != 1 || doc.Command != "ask" || doc.Outcome != api.OutcomeAnswered || doc.Question != "what is the pricing floor?" ||
		doc.Mode != "keyword" || doc.Model != "qwen-test" || !strings.Contains(doc.Answer, "[1]") || len(doc.Citations) != 1 ||
		doc.Session != "" || doc.SessionSaved || doc.Error != "" || doc.PromptTokens == 0 || doc.ContextTokens == 0 || doc.SourcesUsed == 0 ||
		res.Partial || res.Note != "" {
		t.Fatalf("answered: %s", text(t, doc))
	}
	if got := keys(t, doc); got != askKeys {
		t.Fatalf("ask keys:\n got %s\nwant %s", got, askKeys)
	}
	c := doc.Citations[0]
	if got := keys(t, c); got != citationKeys {
		t.Fatalf("citation keys: %s", got)
	}
	if c.Number != 1 || c.Path != "pricing.md" || c.Kind != "markdown" || c.Heading != "Pricing" || c.CharEnd <= c.CharStart ||
		!strings.Contains(c.Text, "twenty dollars") {
		t.Fatalf("citation: %+v", c)
	}
	// The citation of an answer is a locator the citation read takes back.
	back, _, fail := svc.Citation(bg, api.CitationRequest{Path: c.Path, Kind: &c.Kind, Heading: &c.Heading, FirstLine: &c.FirstLine,
		LastLine: &c.LastLine, Page: &c.Page, CharStart: &c.CharStart, CharEnd: &c.CharEnd})
	if fail != nil || back.Text != c.Text {
		t.Fatalf("the citation read back: %+v %v", back, fail)
	}

	// Nothing found.
	res, fail = ask("zebra quantum chromodynamics")
	if fail != nil || res.Document.Outcome != api.OutcomeNoPassages || res.Document.Answer != "" || len(res.Document.Citations) != 0 ||
		res.Document.Error != api.NoPassagesText {
		t.Fatalf("no passages: %+v %v", res, fail)
	}
	if text(t, res.Document.Citations) != "[]" || text(t, res.Document.Warnings) != "[]" {
		t.Fatalf("empty lists are not []: %s", text(t, res.Document))
	}

	// An invalid filter is the caller's to fix.
	_, fail = ask("kind:spreadsheet pricing")
	wantCode(t, "an invalid filter", fail, api.CodeBadRequest)
	if fail.Details["field"] != "kind" || fail.Details["value"] != "spreadsheet" || fail.Details["reason"] == "" {
		t.Fatalf("details: %v", fail.Details)
	}
	_, fail = ask("")
	wantCode(t, "an empty question", fail, api.CodeBadRequest)
	_, fail = ask(strings.Repeat("x", 2001))
	wantCode(t, "a long question", fail, api.CodeBadRequest)

	// The model returns no text.
	srv.Set(func(s *llmtest.Server) { s.Answer = func([]llmtest.ChatMessage) []string { return nil } })
	res, fail = ask("what is the pricing floor?")
	if fail != nil || res.Document.Outcome != api.OutcomeModelEmpty || len(res.Document.Citations) == 0 || res.Document.Error != api.ModelEmptyText {
		t.Fatalf("model empty: %+v %v", res, fail)
	}

	// The answer passes the size limit: the part that fits, and the outcome
	// says so.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string {
			out := []string{"The floor is twenty dollars [1]. "}
			for i := 0; i < 700; i++ {
				out = append(out, strings.Repeat("x", 1023)+" ")
			}
			return out
		}
	})
	res, fail = ask("what is the pricing floor?")
	if fail != nil || res.Document.Outcome != api.OutcomeTooLong || !strings.HasPrefix(res.Document.Answer, "The floor is twenty dollars [1].") ||
		len(res.Document.Warnings) == 0 || res.Partial {
		t.Fatalf("too long: outcome %v, %d bytes, %v", res.Document.Outcome, len(res.Document.Answer), fail)
	}

	// The stream breaks after text: the partial answer, as a failed outcome.
	srv.Set(func(s *llmtest.Server) { s.Answer = nil; s.DropChat, s.DropAfter = -1, 3 })
	res, fail = ask("what is the pricing floor?")
	if fail != nil || res.Document.Outcome != api.OutcomeModelFailed || res.Document.Answer == "" ||
		!strings.HasPrefix(res.Document.Error, "The answer stopped early") {
		t.Fatalf("an error after text: %+v %v", res, fail)
	}

	// The model fails before any text: the model is unavailable.
	srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = 0, 0 })
	srv.Fail("/api/chat", -1, 500, "")
	_, fail = ask("what is the pricing floor?")
	wantCode(t, "a model that fails", fail, api.CodeModelUnavailable)
	if fail.Status() != 503 || strings.Contains(fail.Message, "twenty dollars") {
		t.Fatalf("model unavailable: %d %s", fail.Status(), fail.Message)
	}
	srv.ClearFaults()

	// No room for a passage in the model's window.
	d.Configure(func(c *config.Config) { apitest.LocalChat(srv)(c); c.Chat.ContextTokens = 600 })
	res, fail = ask("what is the pricing floor?")
	if fail != nil || res.Document.Outcome != api.OutcomeNoRoom || len(res.Document.Citations) != 0 || res.Document.Answer != "" ||
		!strings.Contains(res.Document.Error, "context window is too small") {
		t.Fatalf("no room: %+v %v", res, fail)
	}

	// No chat model: the passages are the result, and a question that finds
	// none is reported as having no model too.
	d.Configure(nil)
	chats := srv.Count("/api/chat")
	res, fail = ask("what is the pricing floor?")
	if fail != nil || res.Document.Outcome != api.OutcomeNoModel || len(res.Document.Citations) == 0 || res.Document.Model != "" ||
		res.Document.Error != api.NoModelText {
		t.Fatalf("no model: %+v %v", res, fail)
	}
	res, fail = ask("zebra quantum chromodynamics")
	if fail != nil || res.Document.Outcome != api.OutcomeNoModel || len(res.Document.Citations) != 0 {
		t.Fatalf("no model and no passages: %+v %v", res, fail)
	}
	if srv.Count("/api/chat") != chats {
		t.Fatal("a question without a chat model reached one")
	}
}

// local-api-mcp 3.1: ask never indexes. A stale index is used as it is.
func TestAskUsesTheIndexAsItIs(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))
	file := d.IndexFile(d.Notes)
	at, ok := index.LastIndexed(file)
	if !ok {
		t.Fatal("the fixture recorded no run")
	}
	// The folder changes after the run.
	d.Write(d.Notes, "pricing.md", "# Pricing\n\nThe floor was raised to ninety dollars a month.\n")
	d.Write(d.Notes, "new.md", "# Unicorns\n\nUnicorns are mentioned only in this new note about unicorns.\n")
	res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered || !strings.Contains(res.Document.Citations[0].Text, "twenty dollars") {
		t.Fatalf("ask with a stale index: %+v %v", res, fail)
	}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "unicorns"}, nil)
	if fail != nil || res.Document.Outcome != api.OutcomeNoPassages {
		t.Fatalf("the new note was indexed by a question: %+v %v", res, fail)
	}
	if after, ok := index.LastIndexed(file); !ok || !after.Equal(at) {
		t.Fatalf("a question ran an index run: %v, was %v", after, at)
	}
	if st, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail != nil || st.Active {
		t.Fatalf("a question started an index run: %+v %v", st, fail)
	}
}

// local-api-mcp 3.1, 4.1: a question with a session continues the stored
// conversation and adds to it; without one it stores nothing.
func TestAskSessions(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	_, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(func(c *config.Config) { apitest.LocalChat(srv)(c); addWork(c) })
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	store := conversation.Path(d.State)

	// One-shot: nothing is stored, and no store is made.
	res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	if fail != nil || res.Document.Session != "" || res.Document.SessionSaved {
		t.Fatalf("one-shot: %+v %v", res, fail)
	}
	if _, err := os.Stat(d.State); !os.IsNotExist(err) {
		t.Fatalf("a one-shot question created the state directory: %v", err)
	}
	// A session that cannot exist yet is not found, and still nothing is
	// made.
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing", Session: "20260101T000000-abcdef"}, nil)
	wantCode(t, "a session with no store", fail, api.CodeNotFound)
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing", Session: "../../etc/passwd"}, nil)
	wantCode(t, "a session id that is not one", fail, api.CodeNotFound)
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing", Session: "  "}, nil)
	wantCode(t, "an empty session", fail, api.CodeBadRequest)
	if _, err := os.Stat(d.State); !os.IsNotExist(err) {
		t.Fatalf("a refused question created the state directory: %v", err)
	}

	// "new" starts a conversation: the store is opened, and the exchange is
	// its first.
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: api.NewSession}, nil)
	if fail != nil || !conversation.ValidID(res.Document.Session) || !res.Document.SessionSaved {
		t.Fatalf("a new session: %+v %v", res, fail)
	}
	id := res.Document.Session
	if info, err := os.Stat(store); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the store: %v %v", info, err)
	}
	if info, err := os.Stat(d.State); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the state directory: %v %v", info, err)
	}

	// Continuing it: the model is given the earlier exchange, the stored
	// question is searched with the new one, and the exchange is added.
	chats := srv.Count("/api/chat")
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "and how often is it paid?", Session: id}, nil)
	if fail != nil || res.Document.Session != id || !res.Document.SessionSaved || res.Document.Outcome != api.OutcomeAnswered {
		t.Fatalf("a continued session: %+v %v", res, fail)
	}
	reqs := srv.Requests()
	last := reqs[len(reqs)-1]
	if srv.Count("/api/chat") != chats+1 || !strings.Contains(last.Body, "what is the pricing floor?") {
		t.Fatalf("the prompt does not hold the earlier question: %s", last.Body)
	}
	// The follow-up names no subject; the stored question finds the passage.
	if len(res.Document.Citations) == 0 || res.Document.Citations[0].Path != "pricing.md" {
		t.Fatalf("the earlier question was not searched with the new one: %+v", res.Document.Citations)
	}
	show, fail := svc.Session(id)
	if fail != nil || len(show.Exchanges) != 2 || show.Session.Workspace != "default" || show.Session.Folder != d.Notes {
		t.Fatalf("the stored session: %+v %v", show, fail)
	}

	// A session of another workspace is refused, and nothing is written or
	// asked.
	chats = srv.Count("/api/chat")
	unchanged(t, "a session of another workspace", func() {
		_, _, fail = svc.Ask(bg, api.AskRequest{Workspace: "work", Question: "budget review", Session: id}, nil)
	}, d.State)
	wantCode(t, "a session of another workspace", fail, api.CodeBadRequest)
	if fail.Details["field"] != "session" || srv.Count("/api/chat") != chats {
		t.Fatalf("details %v, %d chat requests", fail.Details, srv.Count("/api/chat")-chats)
	}
	if show, _ := svc.Session(id); len(show.Exchanges) != 2 {
		t.Fatalf("the refused question was stored: %d exchanges", len(show.Exchanges))
	}
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing", Session: "20260101T000000-abcdef"}, nil)
	wantCode(t, "an unknown session", fail, api.CodeNotFound)

	// An exchange is stored whatever it ended as. A question that finds
	// nothing starts its own conversation here: in the one above, the stored
	// questions would be searched with it.
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "zebra quantum chromodynamics", Session: api.NewSession}, nil)
	if fail != nil || res.Document.Outcome != api.OutcomeNoPassages || !res.Document.SessionSaved || res.Document.Session == id {
		t.Fatalf("no passages with a session: %+v %v", res, fail)
	}
	if nothing, fail := svc.Session(res.Document.Session); fail != nil || len(nothing.Exchanges) != 1 || nothing.Exchanges[0].Body != "nothing" {
		t.Fatalf("the stored exchange: %s %v", text(t, nothing.Exchanges), fail)
	}
	srv.Fail("/api/chat", -1, 500, "")
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: id}, nil)
	wantCode(t, "a failed model with a session", fail, api.CodeModelUnavailable)
	if fail.Details["session"] != id || fail.Details["session_saved"] != true {
		t.Fatalf("the error does not name the session the exchange was added to: %v", fail.Details)
	}
	// A conversation the failed question started is named in the error, so
	// the caller continues it instead of starting another by trying again.
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: api.NewSession}, nil)
	wantCode(t, "a failed model with a new session", fail, api.CodeModelUnavailable)
	started, _ := fail.Details["session"].(string)
	if !conversation.ValidID(started) || started == id {
		t.Fatalf("the error does not name the session that was started: %v", fail.Details)
	}
	srv.ClearFaults()
	if res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: started}, nil); fail != nil || res.Document.Session != started {
		t.Fatalf("continuing the session a failed question started: %+v %v", res, fail)
	}
	// Without a session an error names none.
	srv.Fail("/api/chat", -1, 500, "")
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	if _, has := fail.Details["session"]; has {
		t.Fatalf("an error of a one-shot question names a session: %v", fail.Details)
	}
	srv.ClearFaults()
	show, _ = svc.Session(id)
	if len(show.Exchanges) != 3 || show.Exchanges[2].Body != "passages" || !strings.HasPrefix(show.Exchanges[2].Note, "The chat model failed") {
		t.Fatalf("stored exchanges: %s", text(t, show.Exchanges))
	}

	// A save that fails does not take the answer away.
	svc.SetSaveFailureForTest(errors.New("database or disk is full"))
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: id}, nil)
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered || res.Document.Answer == "" || res.Document.SessionSaved ||
		res.Document.Session != id || len(res.Document.Warnings) == 0 ||
		!strings.Contains(res.Document.Warnings[len(res.Document.Warnings)-1], "could not be saved") {
		t.Fatalf("a failed save: %+v %v", res, fail)
	}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: api.NewSession}, nil)
	if fail != nil || res.Document.Answer == "" || res.Document.SessionSaved || res.Document.Session != "" {
		t.Fatalf("a failed save of a new session: %+v %v", res, fail)
	}
	svc.SetSaveFailureForTest(nil)
	if show, _ := svc.Session(id); len(show.Exchanges) != 3 {
		t.Fatalf("a failed save stored something: %d exchanges", len(show.Exchanges))
	}
}

// events collects what a streamed ask sends.
type events struct {
	mu        sync.Mutex
	order     []string
	retrieved []api.RetrievedDocument
	text      strings.Builder
	onToken   func(n int)
	tokens    int
}

func (e *events) hooks() *api.AskHooks {
	return &api.AskHooks{
		Retrieved: func(doc api.RetrievedDocument) {
			e.mu.Lock()
			e.order = append(e.order, "retrieved")
			e.retrieved = append(e.retrieved, doc)
			e.mu.Unlock()
		},
		Token: func(tok string) {
			e.mu.Lock()
			e.order = append(e.order, "token")
			e.text.WriteString(tok)
			e.tokens++
			n := e.tokens
			e.mu.Unlock()
			if e.onToken != nil {
				e.onToken(n)
			}
		},
	}
}

// local-api-mcp 3.2: the order and the payloads of a streamed answer, and how
// each outcome ends the stream.
func TestAskStream(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))

	// Retrieved, tokens, and the result.
	ev := &events{}
	res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Stream: true}, ev.hooks())
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered || res.Partial || res.Note != "" {
		t.Fatalf("streamed: %+v %v", res, fail)
	}
	if len(ev.order) < 2 || ev.order[0] != "retrieved" || strings.Count(strings.Join(ev.order, " "), "retrieved") != 1 || ev.tokens == 0 {
		t.Fatalf("order: %v", ev.order)
	}
	if strings.TrimSpace(ev.text.String()) != res.Document.Answer {
		t.Fatalf("the tokens %q are not the answer %q", ev.text.String(), res.Document.Answer)
	}
	got := ev.retrieved[0]
	if got.Mode != "keyword" || len(got.Hits) != res.Document.SourcesUsed || got.Hits[0].Number != 1 || got.Hits[0].Text == "" ||
		got.Dropped == nil || got.BudgetDropped == nil {
		t.Fatalf("retrieved: %s", text(t, got))
	}
	if keys(t, got) != "budget_dropped dropped filters hits mode notice" {
		t.Fatalf("retrieved keys: %s", keys(t, got))
	}
	done := res.Done()
	if keys(t, done) != askKeys+" note partial" && keys(t, done) != strings.Replace(askKeys, "outcome", "note outcome partial", 1) {
		t.Fatalf("done keys: %s", keys(t, done))
	}

	// A completed outcome without tokens: retrieved, then the result.
	ev = &events{}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "zebra quantum chromodynamics"}, ev.hooks())
	if fail != nil || res.Document.Outcome != api.OutcomeNoPassages || strings.Join(ev.order, " ") != "retrieved" {
		t.Fatalf("no passages: %+v %v, order %v", res, fail, ev.order)
	}
	srv.Set(func(s *llmtest.Server) { s.Answer = func([]llmtest.ChatMessage) []string { return nil } })
	ev = &events{}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, ev.hooks())
	if fail != nil || res.Document.Outcome != api.OutcomeModelEmpty || strings.Join(ev.order, " ") != "retrieved" {
		t.Fatalf("model empty: %+v %v, order %v", res, fail, ev.order)
	}
	srv.Set(func(s *llmtest.Server) { s.Answer = nil })

	// A failure before any token is an error, after the retrieved event.
	srv.Fail("/api/chat", -1, 500, "")
	ev = &events{}
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, ev.hooks())
	wantCode(t, "a failure before a token", fail, api.CodeModelUnavailable)
	if strings.Join(ev.order, " ") != "retrieved" {
		t.Fatalf("order: %v", ev.order)
	}
	srv.ClearFaults()

	// A failure after tokens keeps the text: answered, partial, with a note.
	srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = -1, 3 })
	ev = &events{}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, ev.hooks())
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered || !res.Partial || !strings.HasPrefix(res.Note, "The answer stopped early") ||
		res.Document.Answer == "" || ev.tokens == 0 || strings.TrimSpace(ev.text.String()) != res.Document.Answer {
		t.Fatalf("an error after tokens: %+v %v", res, fail)
	}
	srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = 0, 0 })

	// So does the size limit.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string {
			out := []string{"The floor is twenty dollars [1]. "}
			for i := 0; i < 700; i++ {
				out = append(out, strings.Repeat("x", 1023)+" ")
			}
			return out
		}
	})
	ev = &events{}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, ev.hooks())
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered || !res.Partial || res.Note != api.TooLongText {
		t.Fatalf("too long: outcome %v partial %v note %q %v", res.Document.Outcome, res.Partial, res.Note, fail)
	}
	srv.Set(func(s *llmtest.Server) { s.Answer = nil })

	// The token budget drops the lowest-ranked passages: they are not
	// numbered, and are named apart from what the caps set aside.
	for i := 0; i < 6; i++ {
		d.Write(d.Notes, fmt.Sprintf("tier%d.md", i), fmt.Sprintf("# Tier %d\n\n%s\n", i,
			strings.Repeat(fmt.Sprintf("The pricing floor of tier %d is discussed at length in this note. ", i), 18)))
	}
	d.Index(svc, "")
	d.Configure(func(c *config.Config) { apitest.LocalChat(srv)(c); c.Chat.ContextTokens = 2200 })
	ev = &events{}
	res, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor of each tier?"}, ev.hooks())
	if fail != nil || len(ev.retrieved) != 1 {
		t.Fatalf("budget: %+v %v", res, fail)
	}
	got = ev.retrieved[0]
	if len(got.BudgetDropped) == 0 || len(got.Hits) == 0 || len(got.Hits) != res.Document.SourcesUsed ||
		len(got.BudgetDropped) != res.Document.SourcesDropped {
		t.Fatalf("budget: %d hits, %d dropped by the budget, document says %d and %d", len(got.Hits), len(got.BudgetDropped),
			res.Document.SourcesUsed, res.Document.SourcesDropped)
	}
	for i, h := range got.Hits {
		if h.Number != i+1 {
			t.Fatalf("hit %d has number %d", i, h.Number)
		}
	}
	if strings.Contains(text(t, got.BudgetDropped), `"number"`) {
		t.Fatal("a dropped passage has a number")
	}
}

// local-api-mcp 3.2: a caller that goes away stops the answer. The partial
// answer is stored only when a session was named.
func TestAskCancelled(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))
	// The model stops after two tokens and waits.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 2 })
	defer close(srv.Release)

	run := func(session string, stream bool) (*events, *api.Error) {
		ctx, cancel := context.WithCancel(bg)
		defer cancel()
		ev := &events{onToken: func(n int) {
			if n == 2 {
				cancel()
			}
		}}
		hooks := ev.hooks()
		if !stream {
			// Not streamed: the caller sees no token, and goes away once the
			// model has started.
			go func() {
				for srv.Count("/api/chat") == 0 {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(50 * time.Millisecond)
				cancel()
			}()
			hooks = nil
		}
		_, _, fail := svc.Ask(ctx, api.AskRequest{Question: "what is the pricing floor?", Session: session}, hooks)
		return ev, fail
	}

	// Without a session nothing is stored.
	ev, fail := run("", true)
	wantCode(t, "a cancelled stream", fail, api.CodeCancelled)
	if ev.tokens != 2 {
		t.Fatalf("%d tokens were sent, and the caller went away after 2", ev.tokens)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a cancelled question without a session was stored: %v", err)
	}

	// With a session the partial exchange is stored, marked partial.
	ev, fail = run(api.NewSession, true)
	wantCode(t, "a cancelled stream with a session", fail, api.CodeCancelled)
	list, _, fail := svc.Sessions(api.SessionsRequest{})
	if fail != nil || len(list.Sessions) != 1 || list.Sessions[0].Exchanges != 1 {
		t.Fatalf("stored sessions: %+v %v", list, fail)
	}
	show, fail := svc.Session(list.Sessions[0].ID)
	if fail != nil || len(show.Exchanges) != 1 || !show.Exchanges[0].Partial || show.Exchanges[0].Answer == "" ||
		show.Exchanges[0].Note != "Stopped. The text is partial." || strings.TrimSpace(ev.text.String()) != strings.TrimSpace(show.Exchanges[0].Answer) {
		t.Fatalf("the partial exchange: %s %v, sent %q", text(t, show.Exchanges), fail, ev.text.String())
	}

	// A question that is not streamed is cancelled the same way.
	_, fail = run("", false)
	wantCode(t, "a cancelled question", fail, api.CodeCancelled)

	// Closing the service ends a question too.
	done := make(chan *api.Error, 1)
	go func() {
		_, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
		done <- fail
	}()
	before := srv.Count("/api/chat")
	for srv.Count("/api/chat") == before {
		time.Sleep(time.Millisecond)
	}
	svc.Close()
	select {
	case fail := <-done:
		// The caller is still there, so it is told: an error, not silence.
		wantCode(t, "a question when the service closes", fail, api.CodeInternal)
		if !strings.Contains(fail.Message, "stopping") {
			t.Fatalf("message: %s", fail.Message)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("closing the service did not end the question")
	}
}

// local-api-mcp 3.1, 3.2: the deadline of a question is a timeout before any
// text, and a partial answer once text was streamed.
func TestAskDeadline(t *testing.T) {
	srv := models(t)
	_, svc := indexed(t, apitest.LocalChat(srv))
	defer close(srv.Release)
	svc.SetAskLimitsForTest(time.Second, 300*time.Millisecond)

	// The model stalls after its first tokens.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 2 })
	start := time.Now()
	_, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	wantCode(t, "a question past its deadline", fail, api.CodeTimeout)
	if fail.Status() != 504 || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout: %d after %v", fail.Status(), time.Since(start))
	}
	// Streamed, the text that was sent stands.
	ev := &events{}
	res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, ev.hooks())
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered || !res.Partial || !strings.Contains(res.Note, "time limit") || ev.tokens != 2 {
		t.Fatalf("a streamed question past its deadline: %+v %v, %d tokens", res, fail, ev.tokens)
	}

	// The model does not answer at all: a timeout either way.
	srv.Set(func(s *llmtest.Server) { s.BlockAfter = 0; s.BlockShow = true })
	ev = &events{}
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, ev.hooks())
	wantCode(t, "a streamed question that times out before a token", fail, api.CodeTimeout)
	if ev.tokens != 0 {
		t.Fatalf("%d tokens", ev.tokens)
	}
}

// local-api-mcp 3.3: four questions are answered at once. A fifth waits a
// moment for a place and is then refused as busy; reads are not held up.
func TestAskConcurrency(t *testing.T) {
	srv := models(t)
	_, svc := indexed(t, apitest.LocalChat(srv))
	svc.SetAskLimitsForTest(150*time.Millisecond, time.Minute)

	// Each question that gets a place waits here until it is let go.
	var held atomic.Int32
	hold := make(chan struct{})
	svc.SetAskingForTest(func() {
		held.Add(1)
		<-hold
	})
	results := make(chan *api.AskResult, 8)
	fails := make(chan *api.Error, 8)
	askOne := func() {
		res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
		results <- res
		fails <- fail
	}
	for i := 0; i < api.MaxConcurrentAsks; i++ {
		go askOne()
	}
	deadline := time.Now().Add(10 * time.Second)
	for held.Load() != api.MaxConcurrentAsks {
		if time.Now().After(deadline) {
			t.Fatalf("%d questions hold a place", held.Load())
		}
		time.Sleep(time.Millisecond)
	}

	// A fifth waits, then is busy.
	start := time.Now()
	_, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	wantCode(t, "a fifth question", fail, api.CodeBusy)
	if waited := time.Since(start); fail.Status() != 429 || fail.RetryAfter != 1 || waited < 150*time.Millisecond || waited > 5*time.Second {
		t.Fatalf("busy: %d, retry after %d, after %v", fail.Status(), fail.RetryAfter, waited)
	}
	// The bounds on the question apply before a place is waited for: no
	// work, and no wait, for a request that is refused anyway.
	start = time.Now()
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: ""}, nil)
	wantCode(t, "an empty question while busy", fail, api.CodeBadRequest)
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "kind:nope x"}, nil)
	wantCode(t, "an invalid filter while busy", fail, api.CodeBadRequest)
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("a refused question waited for a place: %v", time.Since(start))
	}
	// Reads are not subject to the bound.
	start = time.Now()
	if _, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing floor"}); fail != nil {
		t.Fatalf("a search while four questions are active: %v", fail)
	}
	if _, fail := svc.Workspaces(); fail != nil {
		t.Fatal(fail)
	}
	if _, _, fail := svc.Sessions(api.SessionsRequest{}); fail != nil {
		t.Fatal(fail)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("reads were held up: %v", time.Since(start))
	}

	// A place freed during the wait lets the fifth proceed.
	svc.SetAskLimitsForTest(10*time.Second, time.Minute)
	go askOne()
	time.Sleep(50 * time.Millisecond)
	if held.Load() != api.MaxConcurrentAsks {
		t.Fatalf("the fifth question got a place while four hold one: %d", held.Load())
	}
	hold <- struct{}{} // one question goes on, and frees its place when done
	deadline = time.Now().Add(10 * time.Second)
	for held.Load() != api.MaxConcurrentAsks+1 {
		if time.Now().After(deadline) {
			t.Fatal("the waiting question did not get the freed place")
		}
		time.Sleep(time.Millisecond)
	}
	close(hold)
	// Every question that had a place was answered, each with its own
	// session and engine: none failed because another closed something it
	// was using.
	for i := 0; i < api.MaxConcurrentAsks+1; i++ {
		select {
		case fail := <-fails:
			res := <-results
			if fail != nil || res.Document.Outcome != api.OutcomeAnswered {
				t.Fatalf("a concurrent question: %+v %v", res, fail)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a question did not finish")
		}
	}
}

// Concurrent questions that add to one conversation are saved one after
// another: every exchange is stored, each with its own sequence number.
func TestConcurrentSavesAreSerialized(t *testing.T) {
	srv := models(t)
	_, svc := indexed(t, apitest.LocalChat(srv))
	first, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: api.NewSession}, nil)
	if fail != nil || !first.Document.SessionSaved {
		t.Fatalf("%+v %v", first, fail)
	}
	id := first.Document.Session
	const n = 4
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, _, fail := svc.Ask(bg, api.AskRequest{Question: fmt.Sprintf("what is the pricing floor, asked again %d?", i), Session: id}, nil)
			if fail != nil || !res.Document.SessionSaved {
				t.Errorf("question %d: %+v %v", i, res, fail)
			}
		}()
	}
	wg.Wait()
	show, fail := svc.Session(id)
	if fail != nil || len(show.Exchanges) != n+1 {
		t.Fatalf("%d exchanges stored, want %d: %v", len(show.Exchanges), n+1, fail)
	}
	seen := map[int]bool{}
	for i, ex := range show.Exchanges {
		if ex.Number != i+1 || seen[ex.Exchange] || ex.Exchange < 1 {
			t.Fatalf("exchange %d has number %d and sequence %d", i, ex.Number, ex.Exchange)
		}
		seen[ex.Exchange] = true
	}
}
