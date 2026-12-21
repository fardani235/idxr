package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"idxr/internal/api"
)

// route is one method and path of the API.
type route struct {
	method  string
	pattern string
	handle  http.HandlerFunc
}

func (s *Server) routes() {
	list := []route{
		{http.MethodGet, "/v1/health", s.health},
		{http.MethodGet, "/v1/workspaces", s.workspaces},
		{http.MethodGet, "/v1/contents", s.contents},
		{http.MethodGet, "/v1/models", s.models},
		{http.MethodGet, "/v1/filters", s.filters},
		{http.MethodPost, "/v1/search", s.search},
		{http.MethodPost, "/v1/citation", s.citation},
		{http.MethodPost, "/v1/related", s.related},
		{http.MethodPost, "/v1/estimate", s.estimate},
		{http.MethodPost, "/v1/ask", s.ask},
		{http.MethodGet, "/v1/doctor", s.doctor},
		{http.MethodGet, "/v1/sessions", s.sessions},
		{http.MethodGet, "/v1/sessions/{id}", s.session},
		{http.MethodDelete, "/v1/sessions/{id}", s.deleteSession},
		{http.MethodGet, "/v1/sessions/{id}/markdown", s.sessionMarkdown},
		{http.MethodGet, "/v1/bookmarks", s.bookmarks},
		{http.MethodPost, "/v1/bookmarks", s.toggleBookmark},
		{http.MethodDelete, "/v1/bookmarks/{session}/{exchange}/{citation}", s.deleteBookmark},
		{http.MethodPost, "/v1/index", s.startIndex},
		{http.MethodGet, "/v1/index/status", s.indexStatus},
		{http.MethodGet, "/v1/index/events", s.indexEvents},
		{http.MethodPost, "/v1/index/cancel", s.cancelIndex},
	}
	allowed := map[string][]string{}
	for _, r := range list {
		s.mux.HandleFunc(r.method+" "+r.pattern, r.handle)
		allowed[r.pattern] = append(allowed[r.pattern], r.method)
	}
	// A path that exists, asked for with a method it does not take.
	for pattern, methods := range allowed {
		allow := strings.Join(methods, ", ")
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Allow", allow)
			writeStatus(w, http.StatusMethodNotAllowed, &api.Error{Code: api.CodeBadRequest,
				Message: "This path does not take the " + methodName(r.Method) + " method; it takes " + allow + "."})
		})
	}
	// Everything else is not part of the API.
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, &api.Error{Code: api.CodeNotFound, Message: "There is no such path in the /v1 API."})
	})
}

func methodName(m string) string {
	if knownMethod(m) {
		return m
	}
	return "given"
}

// plain is a GET that takes no parameter and no body.
func plain(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := query(w, r); !ok {
		return false
	}
	return noBody(w, r)
}

// workspaceQuery is a GET or DELETE whose only parameter is the workspace.
func workspaceQuery(w http.ResponseWriter, r *http.Request) (api.WorkspaceRequest, bool) {
	values, ok := query(w, r, "workspace")
	if !ok || !noBody(w, r) {
		return api.WorkspaceRequest{}, false
	}
	return api.WorkspaceRequest{Workspace: values.Get("workspace")}, true
}

// noQuery is a POST, which takes its input in the body and no parameter.
func noQuery(w http.ResponseWriter, r *http.Request) bool {
	_, ok := query(w, r)
	return ok
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if plain(w, r) {
		writeJSON(w, http.StatusOK, s.svc.Health())
	}
}

func (s *Server) workspaces(w http.ResponseWriter, r *http.Request) {
	if !plain(w, r) {
		return
	}
	doc, fail := s.svc.Workspaces()
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	if !plain(w, r) {
		return
	}
	doc, fail := s.svc.Models()
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) filters(w http.ResponseWriter, r *http.Request) {
	if plain(w, r) {
		writeJSON(w, http.StatusOK, s.svc.Filters())
	}
}

// respond writes the document of a call that succeeded, or its error.
func respond(w http.ResponseWriter, status int, doc any, fail *api.Error) {
	if fail != nil {
		writeError(w, fail)
		return
	}
	writeJSON(w, status, doc)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	var req api.SearchRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, workspace, fail := s.svc.Search(r.Context(), req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) citation(w http.ResponseWriter, r *http.Request) {
	var req api.CitationRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, workspace, fail := s.svc.Citation(r.Context(), req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

// related is the notes related to one stored passage. It takes the fields
// of a citation read in the body and no parameter, and reads the index only.
func (s *Server) related(w http.ResponseWriter, r *http.Request) {
	var req api.CitationRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, workspace, fail := s.svc.Related(r.Context(), req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) estimate(w http.ResponseWriter, r *http.Request) {
	var req api.WorkspaceRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, workspace, fail := s.svc.Estimate(r.Context(), req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

// contents is the table of contents of a workspace's index. It takes the
// workspace and nothing else, and reads the index only.
func (s *Server) contents(w http.ResponseWriter, r *http.Request) {
	req, ok := workspaceQuery(w, r)
	if !ok {
		return
	}
	doc, workspace, fail := s.svc.Contents(r.Context(), req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) doctor(w http.ResponseWriter, r *http.Request) {
	req, ok := workspaceQuery(w, r)
	if !ok {
		return
	}
	doc, workspace, fail := s.svc.Doctor(r.Context(), req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	values, ok := query(w, r, "workspace", "all")
	if !ok || !noBody(w, r) {
		return
	}
	req := api.SessionsRequest{Workspace: values.Get("workspace")}
	if values.Has("all") {
		switch values.Get("all") {
		case "true":
			req.All = true
		case "false":
		default:
			writeError(w, &api.Error{Code: api.CodeBadRequest, Message: "The query parameter all is true or false.",
				Details: map[string]any{"field": "all"}})
			return
		}
	}
	doc, workspace, fail := s.svc.Sessions(req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	if !plain(w, r) {
		return
	}
	doc, fail := s.svc.Session(r.PathValue("id"))
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) sessionMarkdown(w http.ResponseWriter, r *http.Request) {
	if !plain(w, r) {
		return
	}
	text, fail := s.svc.SessionMarkdown(r.PathValue("id"))
	if fail != nil {
		writeError(w, fail)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	write(w, []byte(text))
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	if !plain(w, r) {
		return
	}
	if _, fail := s.svc.DeleteSession(r.PathValue("id")); fail != nil {
		writeError(w, fail)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) bookmarks(w http.ResponseWriter, r *http.Request) {
	req, ok := workspaceQuery(w, r)
	if !ok {
		return
	}
	doc, workspace, fail := s.svc.Bookmarks(req)
	entryOf(r).workspace = workspace
	respond(w, http.StatusOK, doc, fail)
}

func (s *Server) toggleBookmark(w http.ResponseWriter, r *http.Request) {
	var req api.BookmarkRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, fail := s.svc.ToggleBookmark(req)
	switch {
	case fail != nil:
		writeError(w, fail)
	case doc.Removed:
		writeJSON(w, http.StatusOK, map[string]bool{"removed": true})
	default:
		writeJSON(w, http.StatusCreated, doc.Bookmark)
	}
}

func (s *Server) deleteBookmark(w http.ResponseWriter, r *http.Request) {
	if !plain(w, r) {
		return
	}
	req := api.BookmarkRequest{Session: r.PathValue("session")}
	var err1, err2 error
	req.Exchange, err1 = pathNumber(r.PathValue("exchange"))
	req.Citation, err2 = pathNumber(r.PathValue("citation"))
	if err1 != nil || err2 != nil {
		writeError(w, &api.Error{Code: api.CodeBadRequest,
			Message: "The exchange and the citation of a bookmark are whole numbers: /v1/bookmarks/SESSION/EXCHANGE/CITATION."})
		return
	}
	if fail := s.svc.DeleteBookmark(req); fail != nil {
		writeError(w, fail)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pathNumber reads a number of a path: digits and nothing else.
func pathNumber(text string) (int, error) {
	if text == "" || len(text) > 9 || strings.Trim(text, "0123456789") != "" {
		return 0, strconv.ErrSyntax
	}
	return strconv.Atoi(text)
}

func (s *Server) startIndex(w http.ResponseWriter, r *http.Request) {
	var req api.WorkspaceRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, _, fail := s.svc.StartIndex(r.Context(), req, false)
	entryOf(r).workspace = s.svc.WorkspaceName(req.Workspace)
	respond(w, http.StatusAccepted, doc, fail)
}

func (s *Server) cancelIndex(w http.ResponseWriter, r *http.Request) {
	var req api.WorkspaceRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	doc, fail := s.svc.CancelIndex(req)
	entryOf(r).workspace = s.svc.WorkspaceName(req.Workspace)
	respond(w, http.StatusAccepted, doc, fail)
}

func (s *Server) indexStatus(w http.ResponseWriter, r *http.Request) {
	req, ok := workspaceQuery(w, r)
	if !ok {
		return
	}
	doc, fail := s.svc.IndexStatus(req)
	entryOf(r).workspace = s.svc.WorkspaceName(req.Workspace)
	respond(w, http.StatusOK, doc, fail)
}

// indexEvents streams the progress of the active run. Closing the stream
// ends the subscription and nothing else: the run goes on.
func (s *Server) indexEvents(w http.ResponseWriter, r *http.Request) {
	req, ok := workspaceQuery(w, r)
	if !ok {
		return
	}
	sub, fail := s.svc.IndexEvents(req)
	entryOf(r).workspace = s.svc.WorkspaceName(req.Workspace)
	if fail != nil {
		writeError(w, fail)
		return
	}
	defer sub.Close()
	out := newStream(w)
	out.start()
	for {
		select {
		case p := <-sub.Progress():
			if out.event("progress", p) != nil {
				return
			}
		case <-sub.Done():
			// The steps that were waiting come before the result.
			for pending := true; pending; {
				select {
				case p := <-sub.Progress():
					out.event("progress", p)
				default:
					pending = false
				}
			}
			out.event("done", sub.Result())
			return
		case <-r.Context().Done():
			return
		}
	}
}

// ask answers a question, as one document or as a stream of events.
//
// A stream starts with the first event. An error before that is an error
// document with its status, like any other; once events have been sent, an
// error is an "error" event and the stream ends.
func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	var req api.AskRequest
	if !noQuery(w, r) || !decode(w, r, &req) {
		return
	}
	if !req.Stream {
		res, workspace, fail := s.svc.Ask(r.Context(), req, nil)
		entryOf(r).workspace = workspace
		if fail != nil {
			writeError(w, fail)
			return
		}
		writeJSON(w, http.StatusOK, res.Document)
		return
	}
	// A stream whose caller stopped reading stops the answer, as one whose
	// caller went away does.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	out := newStream(w)
	out.onFail = cancel
	hooks := &api.AskHooks{
		Retrieved: func(doc api.RetrievedDocument) { out.event("retrieved", doc) },
		Token:     func(text string) { out.event("token", map[string]string{"text": text}) },
	}
	res, workspace, fail := s.svc.Ask(ctx, req, hooks)
	entryOf(r).workspace = workspace
	switch {
	case fail == nil:
		out.event("done", res.Done())
	case !out.started:
		writeError(w, fail)
	case fail.Code != api.CodeCancelled:
		out.event("error", fail.Document())
	}
}
