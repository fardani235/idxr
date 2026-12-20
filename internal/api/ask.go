package api

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"idxr/internal/ask"
	"idxr/internal/conversation"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
)

// NewSession is the value of a request's session that starts a conversation
// instead of continuing one: the exchange is saved as the first of a new
// session, and the response carries its id.
const NewSession = "new"

// AskRequest is one question. Session is the id of a stored conversation of
// the workspace to continue, NewSession to start one, or empty for a
// question that stores nothing. Stream is read by the HTTP transport, which
// passes hooks to Ask when it is set.
type AskRequest struct {
	Workspace string `json:"workspace"`
	Question  string `json:"question"`
	Session   string `json:"session"`
	Stream    bool   `json:"stream"`
}

// AskHooks receive the steps of a streamed answer, on the goroutine that
// called Ask: Retrieved once, after the search succeeded and before any
// token, and Token for each piece of the answer as it arrives.
type AskHooks struct {
	Retrieved func(RetrievedDocument)
	Token     func(text string)
}

// AskResult is a finished question. Partial and Note are set for a streamed
// answer that was cut short after text was sent.
type AskResult struct {
	Document AskDocument
	Partial  bool
	Note     string
}

// Done is the result as the last event of a stream carries it.
func (r *AskResult) Done() AskDoneDocument {
	return AskDoneDocument{AskDocument: r.Document, Partial: r.Partial, Note: r.Note}
}

// acquire takes one of the places a question is answered in, waiting up to
// the ask wait for one. A question that gets none is refused as busy.
func (s *Service) acquire(ctx context.Context) (release func(), fail *Error) {
	release = func() { <-s.asks }
	select {
	case s.asks <- struct{}{}:
		return release, nil
	default:
	}
	wait := time.NewTimer(s.askWait)
	defer wait.Stop()
	select {
	case s.asks <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, s.contextError(ctx)
	case <-s.base.Done():
		return nil, stopping()
	case <-wait.C:
		e := newError(CodeBusy, "Too many questions are being answered. Try again in a moment.", "limit", MaxConcurrentAsks)
		e.RetryAfter = RetryAfterSeconds
		return nil, e
	}
}

// talk is the stored conversation a question adds to. id is "" for one that
// the save creates.
type talk struct {
	id        string
	exchanges []conversation.Exchange
}

// continueSession loads the conversation a question continues. The store is
// opened only when the machine has one: a question that names a conversation
// creates nothing. A session of another folder is refused, because the
// history it would bring is about other notes.
func (s *Service) continueSession(id string, sess *session.Session, t *target) (*talk, *Error) {
	if id == NewSession {
		return &talk{}, nil
	}
	stored, exchanges, fail := s.getSession(id)
	if fail != nil {
		return nil, fail
	}
	if stored.Folder != sess.RootPath {
		return nil, badRequest("The session "+stored.ID+" belongs to the workspace "+
			strconv.Quote(safetext.Truncate(safetext.Line(stored.Workspace), 80))+", whose folder is "+stored.Folder+
			", and this request is for the workspace "+t.name+". Name that workspace to continue it.",
			"field", "session", "workspace", t.name)
	}
	return &talk{id: stored.ID, exchanges: exchanges}, nil
}

// save adds the finished exchange to the conversation, built from the
// outcome by the rule the terminal chat and ask --session use. It returns
// the id of the session, which is new for a conversation the save started.
func (s *Service) save(tk *talk, t *target, sess *session.Session, q string, out ask.Outcome, hits []search.Hit) (string, error) {
	if s.saveErr != nil {
		return "", s.saveErr
	}
	settled := conversation.Settle(out, len(hits))
	now := s.now()
	f := conversation.Finished{Question: q, Body: settled.Body, Answer: settled.Text, Partial: settled.Partial,
		Cost: out.Cost, Hits: hits, Cited: settled.Cited, At: now, Note: ExchangeNote(out)}
	if sess.Chat != nil && settled.Body == conversation.Prose {
		f.Model, f.Origin = sess.Chat.Model(), sess.Chat.Origin()
	}
	store, fail := s.conversations(true)
	if fail != nil {
		return "", errors.New(strings.TrimSuffix(fail.Message, "."))
	}
	ctx, cancel := storeContext()
	defer cancel()
	id, _, err := store.Save(ctx, tk.id, sess.RootPath, t.name, f.Build(), now)
	return id, err
}

// Ask answers one question about a workspace from its index as it is. It
// never indexes: a workspace without an index is CodeNoIndex, and an index
// older than the folder is used as it stands.
//
// The order is the order of what a caller must fix first. The question and
// its filters are checked before anything is opened. A place among the
// concurrent questions is taken, or the request is CodeBusy. The session is
// opened through session.Open, so a configuration that sends data off the
// machine and was not confirmed is CodeForbiddenEgress, before a missing
// index and before any model call. Only then is the conversation loaded.
//
// With a session, the stored exchanges are the history and the stored
// questions the earlier questions, and the finished exchange is added to the
// conversation whatever it ended as, as ask --session does. A save that
// fails does not take the answer away: the document says session_saved false
// and carries a warning. Without a session nothing is stored.
//
// With hooks the answer is streamed. An error then ends the question two
// ways: before any token it is returned as an error, and after tokens the
// text that was sent stands, so the result is an answered outcome marked
// partial, with a note. A caller that goes away ends the question as
// CodeCancelled; the partial answer is stored when a session was named.
func (s *Service) Ask(ctx context.Context, req AskRequest, hooks *AskHooks) (*AskResult, string, *Error) {
	q, _, filter, fail := cleanQuestion(req.Question)
	if fail != nil {
		return nil, "", fail
	}
	sessionID := strings.TrimSpace(req.Session)
	switch {
	case req.Session != "" && sessionID == "":
		return nil, "", badRequest("The session is empty. Give the id of a stored session, \"new\" to start one, or leave it out.", "field", "session")
	case sessionID != "" && sessionID != NewSession && !conversation.ValidID(sessionID):
		return nil, "", unknownSession(sessionID)
	}

	release, fail := s.acquire(ctx)
	if fail != nil {
		return nil, "", fail
	}
	defer release()
	if s.asking != nil {
		s.asking()
	}
	// The deadline covers everything from here: the open, the search, and
	// the answer. Stopping the server ends the question too.
	ctx, cancel := context.WithTimeout(ctx, s.askDeadline)
	defer cancel()
	defer context.AfterFunc(s.base, cancel)()

	t, fail := s.target(req.Workspace)
	if fail != nil {
		return nil, "", fail
	}
	sess, fail := s.openSession(ctx, t, true)
	if fail != nil {
		return nil, t.name, fail
	}
	defer sess.Close()

	doc := AskDocument{Version: DocumentVersion, Command: "ask", Question: q, Citations: []CitationDocument{},
		Warnings: []string{}, Filters: NewFiltersDocument(filter)}
	warn := func(text string) { doc.Warnings = append(doc.Warnings, text) }
	for _, n := range sess.Notes {
		warn(NoteText(n))
	}

	// The conversation is loaded now that the folder is known, and before
	// the search or the model: a question that cannot add to the
	// conversation it was given searches and sends nothing.
	var tk *talk
	if sessionID != "" {
		if tk, fail = s.continueSession(sessionID, sess, t); fail != nil {
			return nil, t.name, fail
		}
		doc.Session = tk.id
	}

	// hits are the passages in the prompt, or every passage found when there
	// is no model. A passage the token budget dropped is not among them.
	var hits []search.Hit
	svc := ask.New(sess.Engine, sess.Chat, ask.Options{Rerank: sess.Config.Reranks(), Expander: sess.Engine,
		Recorder: sess.ChatRecorder(), Redactor: sess.Redactor()})
	areq := ask.Request{Question: q}
	if tk != nil {
		areq.History, areq.Previous = conversation.Conversation(tk.exchanges)
	}
	redactionTold := false
	tellRedaction := func(replaced int) {
		if why := session.RedactionNote(replaced); why != "" && !redactionTold {
			redactionTold = true
			warn(why)
		}
	}
	tokens := false
	out := svc.Answer(ctx, areq, func(ev ask.Event) {
		switch ev.Kind {
		case ask.Token:
			tokens = true
			if hooks != nil && hooks.Token != nil {
				hooks.Token(ev.Token)
			}
			return
		case ask.Retrieved:
		default:
			return
		}
		hits = ev.Result.Hits
		doc.Mode = string(ev.Result.Mode)
		if f := ev.Result.Filters; !f.Empty() {
			doc.Filters = NewFiltersDocument(f)
		}
		if ev.Result.Notice != "" {
			warn(ev.Result.Notice)
		}
		// The document carries the code; the warning is the sentence for
		// it. Neither holds text from the model.
		doc.Reranked, doc.RerankNotice = ev.Reranked, session.RerankCode(ev.RerankNotice)
		if why := session.RerankNote(ev.RerankNotice); why != "" {
			warn(why)
		}
		tellRedaction(ev.Redacted)
		if cost := ev.Cost; cost.Context > 0 {
			doc.PromptTokens, doc.ContextTokens, doc.AnswerTokens = cost.Prompt, cost.Context, cost.Answer
			doc.SourcesUsed, doc.SourcesDropped = cost.Used, cost.Dropped
		}
		if len(hits) > 0 && sess.Chat != nil {
			doc.Model = sess.Chat.Model()
		}
		if hooks != nil && hooks.Retrieved != nil {
			hooks.Retrieved(RetrievedDocument{
				SearchDocument: SearchDocument{Mode: doc.Mode, Notice: ev.Result.Notice, Filters: doc.Filters,
					Hits: hitDocuments(ev.Result.Hits), Dropped: droppedDocuments(ev.Result.Dropped)},
				BudgetDropped: droppedDocuments(ev.Dropped),
			})
		}
	})
	// The outcome is the last word on the re-ranking call and on redaction:
	// a question that ended before its passages were reported still says
	// what the call did and what was sent.
	doc.Reranked, doc.RerankNotice = out.Reranked, session.RerankCode(out.RerankNotice)
	tellRedaction(out.Redacted)

	// How the question was cut short, if it was. A deadline that passed is a
	// timeout; any other end of the context is a caller that went away.
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded) && (out.Err != nil || out.Stopped)
	gone := !timedOut && (out.Stopped || errors.Is(ctx.Err(), context.Canceled))

	// The exchange is added to the conversation whatever it ended as, as
	// the terminal chat does. A failure to save does not take the answer
	// away: it is reported with it.
	if tk != nil {
		id, err := s.save(tk, t, sess, q, out, hits)
		if err != nil {
			name := tk.id
			if name == "" {
				name = "that was to be started"
			}
			warn("The exchange could not be saved to the session " + name + ": " + safetext.Truncate(Sentence(err.Error()), 300) + ".")
		} else {
			doc.Session, doc.SessionSaved = id, true
		}
	}

	// stored names the conversation in an error: a question that failed was
	// still added to it, and a conversation the question started exists, so
	// the caller is told its id and does not start another by trying again.
	stored := func(e *Error) *Error {
		if doc.SessionSaved {
			if e.Details == nil {
				e.Details = map[string]any{}
			}
			e.Details["session"], e.Details["session_saved"] = doc.Session, true
		}
		return e
	}
	if gone {
		if s.isStopping() || s.base.Err() != nil {
			// The server ended it: answer with the stopping error.
			return nil, t.name, stored(stopping())
		}
		return nil, t.name, newError(CodeCancelled, "The request was cancelled.")
	}

	cite := func(numbers []int) {
		for _, n := range numbers {
			if n >= 1 && n <= len(hits) {
				doc.Citations = append(doc.Citations, newCitationDocument(n, hits[n-1]))
			}
		}
	}
	all := make([]int, len(hits))
	for i := range all {
		all[i] = i + 1
	}
	result := &AskResult{}
	// partial ends a streamed answer whose text was already sent: the text
	// stands, and the note says why it is not whole.
	partial := func(note string) (*AskResult, string, *Error) {
		doc.Outcome, doc.Answer = OutcomeAnswered, strings.TrimSpace(out.Citations.Text)
		if len(doc.Citations) == 0 {
			cite(out.Citations.Cited)
		}
		result.Document, result.Partial, result.Note = doc, true, note
		return result, t.name, nil
	}
	streamed := hooks != nil && tokens
	done := func(outcome, failure string) (*AskResult, string, *Error) {
		doc.Outcome, doc.Error = outcome, failure
		result.Document = doc
		return result, t.name, nil
	}

	if timedOut {
		const text = "The question passed its time limit and was stopped."
		if streamed {
			return partial(text)
		}
		return nil, t.name, stored(newError(CodeTimeout, text, "workspace", t.name))
	}

	switch out.Kind {
	case ask.SearchFailed:
		var ferr *search.FilterError
		if errors.As(out.Err, &ferr) {
			return nil, t.name, filterError(out.Err)
		}
		return nil, t.name, stored(internal(SearchFailedText(out.Err), "workspace", t.name))
	case ask.NoPassages:
		if sess.Chat == nil {
			// Without a chat model no question can be answered, whatever
			// the search finds. That is the outcome to report.
			return done(OutcomeNoModel, NoModelText)
		}
		return done(OutcomeNoPassages, NoPassagesText)
	case ask.NoRoom:
		// Passages were found and none fits the model's window. Nothing was
		// sent, and no passage is listed: none was in a prompt.
		return done(OutcomeNoRoom, NoRoomText(out.Cost))
	case ask.NoModel:
		cite(all)
		return done(OutcomeNoModel, NoModelText)
	case ask.ModelFailed:
		text := ModelFailedText(out.Err)
		if streamed {
			return partial(text)
		}
		return nil, t.name, stored(newError(CodeModelUnavailable, text, "workspace", t.name))
	case ask.ModelEmpty:
		cite(all)
		return done(OutcomeModelEmpty, ModelEmptyText)
	case ask.Answered:
	default:
		return nil, t.name, internal("The question ended in a way this version does not know.")
	}

	doc.Answer = strings.TrimSpace(out.Citations.Text)
	cited := out.Citations.Cited
	if out.Citations.Unsupported {
		warn(UnsupportedReferenceText)
	}
	if len(cited) == 0 {
		cited = all
		warn(NoCitationText)
	}
	cite(cited)
	switch {
	case out.Err != nil:
		// The stream broke part way.
		text := StoppedEarlyText(out.Err)
		if hooks != nil {
			return partial(text)
		}
		return done(OutcomeModelFailed, text)
	case out.TooLong:
		warn(TooLongText)
		if hooks != nil {
			return partial(TooLongText)
		}
		return done(OutcomeTooLong, "")
	}
	return done(OutcomeAnswered, "")
}
