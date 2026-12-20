package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"idxr/internal/index"
	"idxr/internal/session"
)

// sizesTimeout bounds measuring the index for the document of a run that did
// not maintain it.
const sizesTimeout = 10 * time.Second

// subscriberBuffer is how many progress events wait for one subscriber. One
// that does not keep up misses events; it never holds up the run.
const subscriberBuffer = 32

// indexRun is one index run this service started. It lives until the run
// ends, however the request that started it ended.
type indexRun struct {
	workspace string
	root      string
	started   time.Time
	cancel    context.CancelFunc
	// done is closed when the run has ended, its session is closed, and it
	// is out of the registry. final is set before that.
	done chan struct{}

	mu sync.Mutex
	// last is the newest step, whether or not it was sent to a subscriber;
	// has says there is one.
	last      ProgressDocument
	has       bool
	lastPhase string
	lastSent  time.Time
	subs      map[*Subscription]struct{}
	final     IndexDoneDocument
	// ready says the session of the run is open and the run is going. Until
	// then the entry only holds the workspace's place: it is not a run a
	// status, a subscriber, or a cancel can see.
	ready bool
}

// Subscription is one listener of an index run's progress.
type Subscription struct {
	run *indexRun
	ch  chan ProgressDocument
}

// Progress delivers the steps of the run. A step is sent at once when the
// phase changes, and otherwise at most once every ProgressEvery; a listener
// that falls behind misses steps.
func (sub *Subscription) Progress() <-chan ProgressDocument { return sub.ch }

// Done is closed when the run has ended. Result is then its document.
func (sub *Subscription) Done() <-chan struct{} { return sub.run.done }

// Result is the document of the run. It is only meaningful once Done is
// closed.
func (sub *Subscription) Result() IndexDoneDocument {
	sub.run.mu.Lock()
	defer sub.run.mu.Unlock()
	return sub.run.final
}

// Workspace is the workspace the run is for.
func (sub *Subscription) Workspace() string { return sub.run.workspace }

// Close ends the subscription. The run goes on.
func (sub *Subscription) Close() {
	sub.run.mu.Lock()
	delete(sub.run.subs, sub)
	sub.run.mu.Unlock()
}

// subscribe adds a listener. It is given the newest step at once, so a
// listener that joins late knows where the run is.
func (r *indexRun) subscribe() *Subscription {
	sub := &Subscription{run: r, ch: make(chan ProgressDocument, subscriberBuffer)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.has {
		sub.ch <- r.last
	}
	r.subs[sub] = struct{}{}
	return sub
}

// publish records a step and sends it to the listeners when it is due: at
// once on a change of phase, and otherwise when ProgressEvery has passed
// since the last one sent. It is called from the indexing goroutine and
// never waits for a listener.
func (r *indexRun) publish(p index.Progress) {
	doc := ProgressDocument{Phase: p.Phase, Done: p.Done, Total: p.Total, Path: p.Path, Plan: EmbeddingEstimate(p.Plan)}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last, r.has = doc, true
	if doc.Phase == r.lastPhase && now.Sub(r.lastSent) < ProgressEvery {
		return
	}
	r.lastPhase, r.lastSent = doc.Phase, now
	for sub := range r.subs {
		select {
		case sub.ch <- doc:
		default:
		}
	}
}

// run looks up the active run of a resolved folder. A start that is still
// opening the index is not a run yet.
func (s *Service) run(root string) *indexRun {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	if r := s.runs[root]; r != nil && r.ready {
		return r
	}
	return nil
}

// StartIndex starts an index run for a workspace and returns at once. The
// run belongs to the service, not to the request: it goes on after the
// request has been answered, until it finishes, is cancelled, or the service
// is closed. One run is active for a workspace at a time; a second start is
// CodeConflict. With subscribe, the caller is also given a subscription made
// before the run starts, so it misses no step.
//
// The session is opened through session.Open, so the egress rule applies: a
// configuration that sends data off the machine and was not confirmed is
// CodeForbiddenEgress and nothing is created. The index is created when the
// folder has none; it is in the cache, never in the folder.
func (s *Service) StartIndex(ctx context.Context, req WorkspaceRequest, subscribe bool) (IndexStartedDocument, *Subscription, *Error) {
	var doc IndexStartedDocument
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, nil, fail
	}
	runCtx, cancel := context.WithCancel(s.base)
	r := &indexRun{workspace: t.name, root: t.root, cancel: cancel, done: make(chan struct{}), subs: map[*Subscription]struct{}{}}

	// The place is taken before anything is opened, so two starts that
	// arrive together cannot both run.
	s.runsMu.Lock()
	switch {
	case s.closed:
		s.runsMu.Unlock()
		cancel()
		return doc, nil, stopping()
	case s.runs[t.root] != nil:
		s.runsMu.Unlock()
		cancel()
		return doc, nil, conflict("An index run is already active for the workspace "+t.name+". Wait for it, or cancel it with POST /v1/index/cancel.",
			"workspace", t.name)
	}
	s.runs[t.root] = r
	s.runsWG.Add(1)
	s.runsMu.Unlock()
	abandon := func() {
		cancel()
		s.runsMu.Lock()
		delete(s.runs, t.root)
		s.runsMu.Unlock()
		close(r.done)
		s.runsWG.Done()
	}

	// Opening can wait for another process that is writing the index. That
	// wait ends when the request does; once the session is open, the run no
	// longer depends on the request.
	stop := context.AfterFunc(ctx, cancel)
	sess, fail := s.openSession(runCtx, t, false)
	if !stop() && fail == nil {
		sess.Close()
		fail = s.contextError(ctx)
	}
	if fail != nil {
		abandon()
		return doc, nil, fail
	}

	r.started = s.now()
	var sub *Subscription
	if subscribe {
		sub = r.subscribe()
	}
	s.runsMu.Lock()
	r.ready = true
	s.runsMu.Unlock()
	go s.runIndex(runCtx, r, sess)
	return IndexStartedDocument{Workspace: t.name, Started: utc(r.started)}, sub, nil
}

// runIndex is the goroutine of one run. Whatever happens in it, the session
// is closed, the run leaves the registry, and its listeners are told.
func (s *Service) runIndex(ctx context.Context, r *indexRun, sess *session.Session) {
	doc := IndexDoneDocument{IndexDocument: newIndexDocument(), Workspace: r.workspace}
	doc.Folder = sess.RootPath
	defer func() {
		if recover() != nil {
			doc.Error = "The index run stopped on an internal error. The previous index is still in use."
		}
		sess.Close()
		r.cancel()
		r.mu.Lock()
		r.final = doc
		r.mu.Unlock()
		s.runsMu.Lock()
		delete(s.runs, r.root)
		s.runsMu.Unlock()
		close(r.done)
		s.runsWG.Done()
	}()
	sum, err := sess.Indexer(r.publish).Run(ctx)
	fillIndexDocument(ctx, &doc.IndexDocument, sess, sum, err)
}

func newIndexDocument() IndexDocument {
	return IndexDocument{Version: DocumentVersion, Command: "index", Problems: []ProblemDocument{}, VectorIndex: index.VectorKindNone}
}

// fillIndexDocument fills doc with the result of a run, as idxr index --json
// reports it: the counts, the sizes, the warnings a finished run carries,
// and the sentence of a run that was cancelled or failed.
func fillIndexDocument(ctx context.Context, doc *IndexDocument, sess *session.Session, sum index.Summary, runErr error) {
	doc.Files, doc.Passages, doc.Total = sum.Files, sum.Chunks, sum.Total
	doc.Indexed, doc.Unchanged, doc.Removed = sum.Indexed, sum.Unchanged, sum.Removed
	doc.Rebuilt = sum.Rebuilt
	doc.Tokenizer, doc.KeywordRebuilt = sum.Tokenizer, sum.KeywordRebuilt
	doc.Embedding = EmbeddingEstimate(sum.EmbedPlan)
	doc.Maintained, doc.IndexBytes, doc.VectorBytes = sum.Maintained, sum.IndexBytes, sum.VectorBytes
	if sum.VectorIndex != "" {
		doc.VectorIndex = sum.VectorIndex
	}
	doc.VectorIndexBytes, doc.VectorBuildMS = sum.VectorIndexBytes, BuildMillis(sum.VectorBuild)
	if !sum.Maintained {
		// The document carries the sizes of every run. A run too small to
		// maintain the index did not measure it, and a run that was
		// cancelled has a context that is over.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sizesTimeout)
		if ib, vb, err := sess.Store.Sizes(sctx); err == nil {
			doc.IndexBytes, doc.VectorBytes = ib, vb
		}
		cancel()
	}
	for _, p := range sum.Problems {
		doc.Problems = append(doc.Problems, ProblemDocument{Path: p.Path, Status: p.Status, Reason: p.Reason})
	}
	var warnings []string
	if w := RebuildWarning(sum, sess.EmbeddedWith()); w != "" {
		warnings = append(warnings, w)
	}
	if w := KeywordWarning(sum); w != "" {
		warnings = append(warnings, w)
	}
	if sum.EmbedError != "" {
		warnings = append(warnings, "Keyword search only for now: "+sum.EmbedError+".")
	}
	if sum.Warning != "" {
		warnings = append(warnings, Sentence(sum.Warning)+".")
	}
	for _, n := range sess.Notes {
		warnings = append(warnings, NoteText(n))
	}
	doc.Warning = strings.Join(warnings, " ")
	switch {
	case sum.Cancelled || ctx.Err() != nil:
		doc.Cancelled = true
		doc.Error = CancelledText(sum.Indexed)
	case runErr != nil:
		doc.Error = StoppedText(runErr)
	}
}

// CancelIndex cancels the active index run of a workspace, if this service
// has one. A run another process owns is not in this service's registry: it
// is not stopped, and the answer is CodeNotFound. The cancel is asked for
// and the call returns; the run stops at its next step.
func (s *Service) CancelIndex(req WorkspaceRequest) (IndexCancelledDocument, *Error) {
	var doc IndexCancelledDocument
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, fail
	}
	r := s.run(t.root)
	if r == nil {
		return doc, notFound("No index run of this server is active for the workspace "+t.name+".", "workspace", t.name)
	}
	r.cancel()
	return IndexCancelledDocument{Workspace: t.name, Cancelled: true}, nil
}

// IndexStatus is the state of a workspace's index. It opens no index: it
// looks at whether the index file exists, at the time the last completed run
// recorded beside it, at this service's run registry, and at the index's
// lock files. A run of this service comes first: it is reported as active,
// and the locks it holds are not another process's. Without one, a lock
// another process holds is reported as "write" or "open". A workspace with
// no index and no active run is CodeNoIndex.
func (s *Service) IndexStatus(req WorkspaceRequest) (IndexStatusDocument, *Error) {
	var doc IndexStatusDocument
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, fail
	}
	file, fail := s.indexFile(t.root)
	if fail != nil {
		return doc, fail
	}
	r := s.run(t.root)
	if r == nil && !indexExists(file) {
		return doc, noIndex(t)
	}
	doc.Workspace = t.name
	if at, ok := index.LastIndexed(file); ok {
		doc.LastIndexedAt = utc(at)
	}
	if r == nil {
		doc.OtherProcess = string(index.ProbeLocks(file))
		return doc, nil
	}
	doc.Active = true
	r.mu.Lock()
	doc.Phase, doc.Done, doc.Total, doc.Path, doc.Plan = r.last.Phase, r.last.Done, r.last.Total, r.last.Path, r.last.Plan
	r.mu.Unlock()
	return doc, nil
}

// IndexEvents subscribes to the active index run of a workspace. It opens no
// index. Without an active run of this service it is CodeNotFound. Closing
// the subscription ends only the subscription.
func (s *Service) IndexEvents(req WorkspaceRequest) (*Subscription, *Error) {
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return nil, fail
	}
	r := s.run(t.root)
	if r == nil {
		return nil, notFound("No index run of this server is active for the workspace "+t.name+".", "workspace", t.name)
	}
	return r.subscribe(), nil
}
