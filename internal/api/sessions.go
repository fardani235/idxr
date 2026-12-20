package api

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/safetext"
)

// SessionsRequest lists the stored conversations of a workspace, or of every
// workspace and of none with All.
type SessionsRequest struct {
	Workspace string `json:"workspace"`
	All       bool   `json:"all"`
}

// namedFolders are the folders the configured workspaces name, as sessions
// are keyed by them. A session whose folder is not among them is orphaned.
func namedFolders(cfg config.Config) map[string]bool {
	named := map[string]bool{}
	for _, w := range cfg.Workspaces {
		named[folderKey(w.Folder)] = true
	}
	return named
}

func unknownSession(id string) *Error {
	return notFound("There is no session " + strconv.Quote(safetext.Truncate(safetext.Line(id), 40)) + ".")
}

// Sessions lists the stored conversations, newest first. With All it lists
// every conversation in the store and needs no workspace. A machine with no
// store has none: the list is empty, and no store is created.
func (s *Service) Sessions(req SessionsRequest) (SessionListDocument, string, *Error) {
	doc := SessionListDocument{Sessions: []SessionDocument{}}
	var (
		named  map[string]bool
		folder string
		name   string
	)
	if req.All {
		if strings.TrimSpace(req.Workspace) != "" {
			return doc, "", badRequest("Give a workspace or all, not both.", "field", "all")
		}
		cfg, _, _, fail := s.loadConfig()
		if fail != nil {
			return doc, "", fail
		}
		named = namedFolders(cfg)
	} else {
		t, fail := s.target(req.Workspace)
		if fail != nil {
			return doc, "", fail
		}
		named, folder, name = namedFolders(t.cfg), t.root, t.name
	}
	store, fail := s.conversations(false)
	if fail != nil || store == nil {
		return doc, name, fail
	}
	ctx, cancel := storeContext()
	defer cancel()
	var (
		list []conversation.Session
		err  error
	)
	if req.All {
		list, err = store.ListAll(ctx)
	} else {
		list, err = store.List(ctx, folder)
	}
	if err != nil {
		return doc, name, storeFailure(err)
	}
	for _, sess := range list {
		doc.Sessions = append(doc.Sessions, newSessionDocument(sess, !named[sess.Folder]))
	}
	return doc, name, nil
}

// getSession reads one conversation by id, in whatever workspace it is.
func (s *Service) getSession(id string) (conversation.Session, []conversation.Exchange, *Error) {
	if !conversation.ValidID(id) {
		return conversation.Session{}, nil, unknownSession(id)
	}
	store, fail := s.conversations(false)
	if fail != nil {
		return conversation.Session{}, nil, fail
	}
	if store == nil {
		return conversation.Session{}, nil, unknownSession(id)
	}
	ctx, cancel := storeContext()
	defer cancel()
	sess, exchanges, err := store.Get(ctx, id)
	switch {
	case errors.Is(err, conversation.ErrNotFound):
		return sess, nil, unknownSession(id)
	case err != nil:
		return sess, nil, storeFailure(err)
	}
	return sess, exchanges, nil
}

// Session returns one stored conversation with its exchanges, oldest first.
// The id finds it in any workspace.
func (s *Service) Session(id string) (SessionShowDocument, *Error) {
	doc := SessionShowDocument{Exchanges: []ExchangeDocument{}}
	sess, exchanges, fail := s.getSession(id)
	if fail != nil {
		return doc, fail
	}
	cfg, _, _, fail := s.loadConfig()
	if fail != nil {
		return doc, fail
	}
	doc.Session = newSessionDocument(sess, !namedFolders(cfg)[sess.Folder])
	for i, ex := range exchanges {
		doc.Exchanges = append(doc.Exchanges, newExchangeDocument(i+1, ex))
	}
	return doc, nil
}

// SessionMarkdown is one stored conversation in the form of an exported
// answer, as idxr sessions export writes it. It is returned, not written:
// the caller decides where it goes.
func (s *Service) SessionMarkdown(id string) (string, *Error) {
	sess, exchanges, fail := s.getSession(id)
	if fail != nil {
		return "", fail
	}
	return conversation.Markdown(sess, exchanges, time.Local), nil
}

// DeleteSession removes one stored conversation with its exchanges and its
// bookmarks, and nothing else: no exported file and no note. It does not
// ask: the id is explicit, and a client asks its user.
func (s *Service) DeleteSession(id string) (SessionDeletedDocument, *Error) {
	doc := SessionDeletedDocument{}
	if !conversation.ValidID(id) {
		return doc, unknownSession(id)
	}
	store, fail := s.conversations(false)
	if fail != nil {
		return doc, fail
	}
	if store == nil {
		return doc, unknownSession(id)
	}
	ctx, cancel := storeContext()
	defer cancel()
	switch err := store.Delete(ctx, id); {
	case errors.Is(err, conversation.ErrNotFound):
		return doc, unknownSession(id)
	case err != nil:
		return doc, storeFailure(err)
	}
	return SessionDeletedDocument{Session: id, Deleted: true}, nil
}

// Bookmarks lists the bookmarks of a workspace's conversations, newest
// first. A machine with no store has none.
func (s *Service) Bookmarks(req WorkspaceRequest) (BookmarkListDocument, string, *Error) {
	doc := BookmarkListDocument{Bookmarks: []BookmarkDocument{}}
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, "", fail
	}
	store, fail := s.conversations(false)
	if fail != nil || store == nil {
		return doc, t.name, fail
	}
	ctx, cancel := storeContext()
	defer cancel()
	list, err := store.Bookmarks(ctx, t.root)
	if err != nil {
		return doc, t.name, storeFailure(err)
	}
	for _, b := range list {
		doc.Bookmarks = append(doc.Bookmarks, newBookmarkDocument(b))
	}
	return doc, t.name, nil
}

// BookmarkRequest names one bookmark: a session, the sequence number of one
// of its exchanges, and a citation number, or 0 for the answer.
type BookmarkRequest struct {
	Session  string `json:"session"`
	Exchange int    `json:"exchange"`
	Citation int    `json:"citation"`
}

func (r BookmarkRequest) check() *Error {
	switch {
	case strings.TrimSpace(r.Session) == "":
		return badRequest("Give the id of the session the exchange is in.", "field", "session")
	case r.Exchange < 1:
		return badRequest("Give the sequence number of the exchange, which is 1 or more: the exchange field of a stored exchange.", "field", "exchange")
	case r.Citation < 0 || r.Citation > conversation.MaxCitationNumber:
		return badRequest("The citation is 0 for the answer, or the number of one of its cited sources.", "field", "citation")
	}
	return nil
}

func unknownBookmark() *Error {
	return notFound("There is no such session, exchange, citation, or bookmark.")
}

// bookmarkAnswerRunes is how much of a question and an answer a bookmark
// document carries: what a list of bookmarks carries.
const bookmarkAnswerRunes = 400

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ToggleBookmark makes the bookmark when there is none and removes it when
// there is one. Exchange is the sequence number of the exchange, the one
// that never changes, not its position in the conversation.
func (s *Service) ToggleBookmark(req BookmarkRequest) (BookmarkToggledDocument, *Error) {
	var doc BookmarkToggledDocument
	if fail := req.check(); fail != nil {
		return doc, fail
	}
	id := strings.TrimSpace(req.Session)
	if !conversation.ValidID(id) {
		return doc, unknownBookmark()
	}
	// The store is not created for a bookmark: without one there is no
	// exchange to point at.
	store, fail := s.conversations(false)
	if fail != nil {
		return doc, fail
	}
	if store == nil {
		return doc, unknownBookmark()
	}
	ctx, cancel := storeContext()
	defer cancel()
	now := s.now()
	set, err := store.ToggleBookmark(ctx, id, req.Exchange, req.Citation, now)
	switch {
	case errors.Is(err, conversation.ErrNotFound):
		return doc, unknownBookmark()
	case err != nil:
		return doc, storeFailure(err)
	case !set:
		return BookmarkToggledDocument{Removed: true}, nil
	}
	// The bookmark holds no text of its own: what it shows is read from the
	// exchange it points at.
	mark := BookmarkDocument{Session: id, Exchange: req.Exchange, Citation: req.Citation, At: utc(now)}
	if _, exchanges, err := store.Get(ctx, id); err == nil {
		for _, ex := range exchanges {
			if ex.Seq != req.Exchange {
				continue
			}
			mark.Question, mark.Answer = cutRunes(ex.Question, bookmarkAnswerRunes), cutRunes(ex.Answer, bookmarkAnswerRunes)
			mark.Body = string(ex.Body)
			for _, c := range ex.Citations {
				if req.Citation != 0 && c.Number == req.Citation {
					src := newSourceDocument(c)
					mark.Source = &src
				}
			}
		}
	}
	return BookmarkToggledDocument{Added: true, Bookmark: &mark}, nil
}

// DeleteBookmark removes one bookmark. The exchange it pointed at is not
// changed. A bookmark that is not there is CodeNotFound.
func (s *Service) DeleteBookmark(req BookmarkRequest) *Error {
	if fail := req.check(); fail != nil {
		return fail
	}
	id := strings.TrimSpace(req.Session)
	if !conversation.ValidID(id) {
		return unknownBookmark()
	}
	store, fail := s.conversations(false)
	if fail != nil {
		return fail
	}
	if store == nil {
		return unknownBookmark()
	}
	ctx, cancel := storeContext()
	defer cancel()
	switch err := store.RemoveBookmark(ctx, id, req.Exchange, req.Citation); {
	case errors.Is(err, conversation.ErrNotFound):
		return unknownBookmark()
	case err != nil:
		return storeFailure(err)
	}
	return nil
}
