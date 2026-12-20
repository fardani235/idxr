package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"idxr/internal/api"
	"idxr/internal/safetext"
)

// The limits of the HTTP server. A header is small and arrives at once; a
// body is small and is given a bounded time to arrive.
const (
	readHeaderTimeout = 10 * time.Second
	bodyTimeout       = 30 * time.Second
	// writeTimeout bounds one write of a response: a document, or one event
	// of a stream. A caller that stops reading does not hold a request, and
	// with it a place among the questions, for longer.
	writeTimeout = 30 * time.Second
	// unreadBodyTimeout is how long the rest of a body nobody read is
	// waited for once its request was answered.
	unreadBodyTimeout = 2 * time.Second
	idleTimeout       = 2 * time.Minute
	maxHeaderBytes    = 16 << 10
)

// Server answers the /v1 API. It is an http.Handler. Every request passes
// the Host check, then the bearer check unless it is the health check, and
// only then reaches a route.
type Server struct {
	svc *api.Service
	// tokenSum is the SHA-256 of the token. The bearer of a request is
	// hashed and the two sums are compared in constant time, so neither the
	// token nor its length is learned from how long a refusal takes.
	tokenSum [sha256.Size]byte
	// hosts are the values of the Host header the server answers to.
	hosts map[string]bool
	mux   *http.ServeMux

	logMu sync.Mutex
	logw  io.Writer
}

// NewServer returns the handler of the API for a listener bound to port.
// token is the bearer token. The access log is written to logw, one line per
// request; nil writes none.
func NewServer(svc *api.Service, token string, port uint16, logw io.Writer) *Server {
	s := &Server{svc: svc, tokenSum: sha256.Sum256([]byte(token)), logw: logw, mux: http.NewServeMux()}
	p := strconv.Itoa(int(port))
	s.hosts = map[string]bool{"127.0.0.1:" + p: true, "localhost:" + p: true, "[::1]:" + p: true}
	s.routes()
	return s
}

// HTTPServer is an http.Server for the handler, with the header and idle
// limits set. base is the context every request's context is made from.
// The server's own error log is discarded: it would write what a client
// sent, and the access log is the only log this server keeps.
func (s *Server) HTTPServer(base context.Context) *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          log.New(io.Discard, "", 0),
		BaseContext:       func(net.Listener) context.Context { return base },
	}
}

// entry is what the access log line of one request is written from. The
// handler fills in the workspace; nothing else of the request reaches it.
type entry struct {
	workspace string
	in        int64
	// read says the body was read to its end.
	read bool
}

type entryKey struct{}

func entryOf(r *http.Request) *entry {
	if e, ok := r.Context().Value(entryKey{}).(*entry); ok {
		return e
	}
	return &entry{}
}

// recorder counts what a response writes and remembers its status.
type recorder struct {
	http.ResponseWriter
	status int
	out    int64
	wrote  bool
}

func (r *recorder) WriteHeader(status int) {
	if !r.wrote {
		r.status, r.wrote = status, true
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(p []byte) (int, error) {
	r.wrote = true
	n, err := r.ResponseWriter.Write(p)
	r.out += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the connection, to flush an
// event and to set the deadline of a body.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &recorder{ResponseWriter: w, status: http.StatusOK}
	e := &entry{}
	r = r.WithContext(context.WithValue(r.Context(), entryKey{}, e))
	// A body is given a bounded time to arrive from the moment the request
	// is here, whether or not anything reads it: a request that is refused
	// without its body being read must not hold its connection until the
	// rest of that body comes, which may be never.
	expectsBody := r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody
	if expectsBody {
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTimeout))
	}
	defer func() {
		if expectsBody && !e.read {
			// The body was not read. What is left of it is given a moment,
			// for a caller that has sent it already, and no more.
			http.NewResponseController(w).SetReadDeadline(time.Now().Add(unreadBodyTimeout))
		}
	}()
	defer func() {
		failed := recover() != nil
		if failed && !rec.wrote {
			// What went wrong is not written anywhere: it could quote the
			// request. The caller is told that it was not its fault.
			writeError(rec, &api.Error{Code: api.CodeInternal, Message: "The server could not answer the request."})
			failed = false
		}
		if failed {
			rec.status = http.StatusInternalServerError
		}
		s.logLine(r, rec, e, time.Since(start))
		if failed {
			// Part of a response was written already. The connection is
			// ended, so the caller does not take that part for the whole.
			panic(http.ErrAbortHandler)
		}
	}()
	// No response is to be kept or guessed at by anything between the
	// server and the caller. No cross-origin header is ever set: a page in a
	// browser cannot read a response of this server.
	h := rec.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")

	// The Host check comes before everything, the health check included. A
	// page that points a name of its own at 127.0.0.1 sends that name here,
	// and is refused before any handler runs.
	if !s.hosts[strings.ToLower(r.Host)] {
		writeError(rec, &api.Error{Code: api.CodeBadRequest,
			Message: "The Host header does not name this server. Use 127.0.0.1, localhost, or [::1] with the port the server printed."})
		return
	}
	// A preflight request is not answered: no method, header, or origin is
	// ever allowed to a page.
	if r.Method == http.MethodOptions {
		rec.Header().Set("Allow", "GET, POST, DELETE")
		writeStatus(rec, http.StatusMethodNotAllowed, &api.Error{Code: api.CodeBadRequest, Message: "The OPTIONS method is not answered."})
		return
	}
	if !(r.Method == http.MethodGet && r.URL.Path == "/v1/health") && !s.authorized(r) {
		rec.Header().Set("WWW-Authenticate", `Bearer realm="idxr"`)
		writeError(rec, &api.Error{Code: api.CodeUnauthorized,
			Message: "Send the token of the token file in the Authorization header, as: Authorization: Bearer TOKEN."})
		return
	}
	// A path that is not written the one way a path of the API is written
	// is not one: it is not redirected to the path it could have meant.
	if path.Clean(r.URL.Path) != r.URL.Path {
		writeError(rec, &api.Error{Code: api.CodeNotFound, Message: "There is no such path in the /v1 API."})
		return
	}
	s.mux.ServeHTTP(rec, r)
}

// authorized reports whether the request carries the token as a bearer.
func (s *Server) authorized(r *http.Request) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	scheme, bearer, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	sum := sha256.Sum256([]byte(strings.TrimLeft(bearer, " ")))
	return subtle.ConstantTimeCompare(sum[:], s.tokenSum[:]) == 1
}

// logLine writes the access log line of one request: the method, the path,
// the status, the duration, the workspace, and the two byte counts. It holds
// no query, no header, no body, and nothing of a response. The path can
// carry a session id, which is not a secret; it is cleaned and cut all the
// same, because it is the caller's text.
func (s *Server) logLine(r *http.Request, rec *recorder, e *entry, took time.Duration) {
	if s.logw == nil {
		return
	}
	workspace := e.workspace
	if workspace == "" {
		workspace = "-"
	}
	method := r.Method
	if !knownMethod(method) {
		method = "OTHER"
	}
	line := fmt.Sprintf("idxr: %s %s %d %s workspace=%s in=%d out=%d\n", method,
		safetext.Truncate(safetext.Line(r.URL.EscapedPath()), 200), rec.status, took.Round(time.Millisecond), workspace, e.in, rec.out)
	s.logMu.Lock()
	defer s.logMu.Unlock()
	io.WriteString(s.logw, line)
}

func knownMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodOptions:
		return true
	}
	return false
}

// encode writes v as one JSON document on one line. The characters a
// terminal or a line-based reader acts on are written as escapes, which a
// parser reads back unchanged.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return safetext.JSON(buf.Bytes()), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := encode(v)
	if err != nil {
		writeError(w, &api.Error{Code: api.CodeInternal, Message: "The response could not be written."})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	write(w, data)
}

// write writes a piece of a response within the time one write is given.
func write(w http.ResponseWriter, data []byte) error {
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := w.Write(data)
	rc.SetWriteDeadline(time.Time{})
	return err
}

// writeError writes the error document with the status of its code. A
// caller that went away is sent nothing.
func writeError(w http.ResponseWriter, e *api.Error) { writeStatus(w, e.Status(), e) }

func writeStatus(w http.ResponseWriter, status int, e *api.Error) {
	if e.Code == api.CodeCancelled {
		if rec, ok := w.(*recorder); ok && !rec.wrote {
			rec.status = status
		}
		return
	}
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	writeJSON(w, status, e.Document())
}

// body reads the body of a request, up to the bound and within the time a
// body is given, and counts it for the access log. A body over the bound is
// refused without being read to its end.
func body(w http.ResponseWriter, r *http.Request) ([]byte, *api.Error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.MaxBodyBytes))
	entryOf(r).in = int64(len(data))
	if err == nil {
		// The whole body is here: the request may now take as long as its
		// work takes.
		entryOf(r).read = true
		http.NewResponseController(w).SetReadDeadline(time.Time{})
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, &api.Error{Code: api.CodeBadRequest, Message: "The request body is larger than 64 KiB.",
				Details: map[string]any{"limit_bytes": api.MaxBodyBytes}}
		}
		return nil, &api.Error{Code: api.CodeBadRequest, Message: "The request body could not be read."}
	}
	return data, nil
}

// decode reads the body of a request into v. Nothing is done for a request
// whose body is refused.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	data, fail := body(w, r)
	if fail == nil {
		fail = api.Decode(data, v)
	}
	if fail != nil {
		writeError(w, fail)
		return false
	}
	return true
}

// query reads the query parameters of a request. Only the named ones are
// accepted, each at most once: an unknown one is refused, and "folder" is
// refused with the reason. A request that takes no parameter names none.
func query(w http.ResponseWriter, r *http.Request, names ...string) (url.Values, bool) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, &api.Error{Code: api.CodeBadRequest, Message: "The query string cannot be read."})
		return nil, false
	}
	for name, given := range values {
		known := false
		for _, n := range names {
			known = known || n == name
		}
		field := safetext.Truncate(safetext.Line(name), 64)
		switch {
		case strings.EqualFold(name, "folder"):
			writeError(w, &api.Error{Code: api.CodeBadRequest, Details: map[string]any{"field": "folder"}, Message: api.FolderRefusedText})
			return nil, false
		case !known:
			writeError(w, &api.Error{Code: api.CodeBadRequest, Details: map[string]any{"field": field},
				Message: "The query parameter " + field + " is not known."})
			return nil, false
		case len(given) != 1:
			writeError(w, &api.Error{Code: api.CodeBadRequest, Details: map[string]any{"field": field},
				Message: "The query parameter " + field + " is given more than once."})
			return nil, false
		}
	}
	return values, true
}

// noBody refuses a body on a request that takes none, so a caller that sent
// one learns that it was not read.
func noBody(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength == 0 || r.Body == nil || r.Body == http.NoBody {
		return true
	}
	writeError(w, &api.Error{Code: api.CodeBadRequest, Message: "This request takes no body."})
	return false
}
