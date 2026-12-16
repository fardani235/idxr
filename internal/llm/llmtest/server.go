package llmtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Model is one model the fake service lists.
type Model struct {
	Name         string   `json:"name"`
	Size         int64    `json:"size"`
	Capabilities []string `json:"capabilities,omitempty"`
}

// ChatMessage is a chat turn as received by the fake service.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request records one request the fake service received.
type Request struct {
	Method string
	Path   string
	Auth   string
	Body   string
}

// Server is a fake model service. It speaks the Ollama protocol under /api
// and the OpenAI-compatible protocol under /v1.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// Models is the installed model list.
	Models []Model
	// Answer returns the tokens to stream for a chat request. The default
	// answers with a sentence that cites source 1.
	Answer func(messages []ChatMessage) []string
	// BlockAfter, when positive, makes a chat stream stop after that many
	// tokens and wait until the client goes away or Release is closed.
	BlockAfter int
	Release    chan struct{}
	// Key, when set, is the bearer token the /v1 routes require.
	Key string
	// EchoAuth makes a refused /v1 request quote its Authorization header in
	// the error body, as some services do.
	EchoAuth bool
	// StreamError makes a chat stream answer with one error event that quotes
	// the API key, as some services do in a streamed failure.
	StreamError bool
	// FailEmbed makes the embedding routes answer HTTP 500.
	FailEmbed bool
	// BlockEmbed makes the embedding routes wait until the client goes away
	// or Release is closed, before they answer.
	BlockEmbed bool
	// BlockTags makes the local model list wait until the client goes away
	// or Release is closed, before it answers.
	BlockTags bool
	// FailModels makes the /v1 model list answer HTTP 500.
	FailModels bool
	// ContextLength, when positive, is the context window the local service
	// reports for every model, as "<architecture>.context_length" in the
	// model's description. Zero reports none.
	ContextLength int
	// ShowBody, when set, is the whole answer to a model description request,
	// for a service that answers with something unexpected.
	ShowBody string
	// BlockShow makes a model description request wait until the client goes
	// away or Release is closed, before it answers.
	BlockShow bool
	// ShowDelay makes a model description request wait this long before it
	// answers, for a service that is slow but does answer.
	ShowDelay time.Duration
	// SplitAt is the size of the pieces an event stream is written in, to
	// split events across reads. Zero writes whole events.
	SplitAt int
	// Vectors, when set, is the embedding of a text in place of Embed: a test
	// scripts the cosines a question and its passages have. Every vector it
	// returns must have the same length.
	Vectors func(text string) []float32
	// MaxEmbedBatch, when positive, makes the embedding routes answer HTTP
	// 413 to a request with more inputs than that. Zero accepts any batch; a
	// negative value rejects every batch, even one input.
	MaxEmbedBatch int
	// DropChat is how many chat streams are cut: the connection is closed
	// after DropAfter tokens, without an end of the stream. A negative value
	// cuts every stream.
	DropChat  int
	DropAfter int

	faults   []*fault
	requests []Request
}

// fault is a failure the server answers with instead of running a route.
type fault struct {
	path       string
	left       int // requests still to fail; negative means all of them
	status     int
	retryAfter string
	body       string
}

// Fail makes the next count requests to path answer with status, before the
// route's own behaviour. A negative count fails every request. retryAfter,
// when not empty, is sent as the Retry-After header.
func (s *Server) Fail(path string, count, status int, retryAfter string) {
	s.FailWith(path, count, status, retryAfter, fmt.Sprintf(`{"error":{"message":"injected failure %d"}}`, status))
}

// FailWith is Fail with the response body given.
func (s *Server) FailWith(path string, count, status int, retryAfter, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = append(s.faults, &fault{path: path, left: count, status: status, retryAfter: retryAfter, body: body})
}

// ClearFaults removes the failures set with Fail.
func (s *Server) ClearFaults() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = nil
}

// serve answers with a pending fault for the path, or runs the route.
func (s *Server) serve(routes http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		var hit *fault
		for _, f := range s.faults {
			if f.path == r.URL.Path && f.left != 0 {
				if f.left > 0 {
					f.left--
				}
				c := *f
				hit = &c
				break
			}
		}
		s.mu.Unlock()
		if hit == nil {
			routes.ServeHTTP(w, r)
			return
		}
		s.record(r)
		if hit.retryAfter != "" {
			w.Header().Set("Retry-After", hit.retryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(hit.status)
		io.WriteString(w, hit.body)
	})
}

// drops reports whether this chat stream is one to cut, and after how many
// tokens.
func (s *Server) drops() (bool, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.DropChat == 0 {
		return false, 0
	}
	if s.DropChat > 0 {
		s.DropChat--
	}
	return true, s.DropAfter
}

// cut closes the connection under a response that has begun, so the client
// sees the stream end without its last chunk.
func cut(w http.ResponseWriter) {
	w.(http.Flusher).Flush()
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		conn.Close()
	}
}

// embedTooLarge answers HTTP 413 when the batch is above MaxEmbedBatch.
func (s *Server) embedTooLarge(w http.ResponseWriter, inputs int) bool {
	s.mu.Lock()
	limit := s.MaxEmbedBatch
	s.mu.Unlock()
	if limit == 0 || (limit > 0 && inputs <= limit) {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusRequestEntityTooLarge)
	fmt.Fprintf(w, `{"error":{"message":"a batch of %d inputs is too large"}}`, inputs)
	return true
}

// EmbedBatches returns the number of inputs in each embedding request
// received, in order.
func (s *Server) EmbedBatches() []int {
	var out []int
	for _, r := range s.Requests() {
		if r.Path != "/api/embed" && r.Path != "/v1/embeddings" {
			continue
		}
		var req struct {
			Input []string `json:"input"`
		}
		json.Unmarshal([]byte(r.Body), &req)
		out = append(out, len(req.Input))
	}
	return out
}

// ChatModel and EmbedModel are convenience constructors for Models.
func ChatModel(name string, size int64) Model {
	return Model{Name: name, Size: size, Capabilities: []string{"completion"}}
}

func EmbedModel(name string) Model {
	return Model{Name: name, Size: 1, Capabilities: []string{"embedding"}}
}

// NewServer starts a fake service on a loopback port.
func NewServer(models ...Model) *Server {
	s := &Server{Models: models, Release: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/tags", s.tags)
	mux.HandleFunc("POST /api/show", s.show)
	mux.HandleFunc("POST /api/chat", s.ollamaChat)
	mux.HandleFunc("POST /api/embed", s.ollamaEmbed)
	mux.HandleFunc("GET /v1/models", s.openaiModels)
	mux.HandleFunc("POST /v1/chat/completions", s.openaiChat)
	mux.HandleFunc("POST /v1/embeddings", s.openaiEmbed)
	s.Server = httptest.NewServer(s.serve(mux))
	return s
}

// Handler is what answers the service's requests. OffMachine.Endpoint takes
// it to serve the service under a name that is not on this machine.
func (s *Server) Handler() http.Handler { return s.Config.Handler }

// Requests returns the requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Count returns how many requests were made to path.
func (s *Server) Count(path string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Path == path {
			n++
		}
	}
	return n
}

// Set changes the server's behaviour under its lock.
func (s *Server) Set(fn func(*Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

func (s *Server) record(r *http.Request) []byte {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Body: string(body)})
	return body
}

func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	key, echo := s.Key, s.EchoAuth
	s.mu.Unlock()
	if key == "" || r.Header.Get("Authorization") == "Bearer "+key {
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	message := "Incorrect API key provided"
	if echo {
		message += ": " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
	return false
}

func (s *Server) tags(w http.ResponseWriter, r *http.Request) {
	s.record(r)
	s.mu.Lock()
	models, block := append([]Model(nil), s.Models...), s.BlockTags
	s.mu.Unlock()
	if block {
		s.wait(r)
		if r.Context().Err() != nil {
			return
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"models": models})
}

// show describes one model, as the local service does: the architecture and,
// when ContextLength is set, the context window under the architecture's key.
// A model that is not installed is HTTP 404.
func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string `json:"model"`
	}
	json.Unmarshal(s.record(r), &req)
	s.mu.Lock()
	models, length, body, block, delay := append([]Model(nil), s.Models...), s.ContextLength, s.ShowBody, s.BlockShow, s.ShowDelay
	s.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if block {
		s.wait(r)
		if r.Context().Err() != nil {
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if body != "" {
		io.WriteString(w, body)
		return
	}
	installed := false
	for _, m := range models {
		if m.Name == req.Model || m.Name == req.Model+":latest" {
			installed = true
		}
	}
	if !installed {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"error":"model '%s' not found"}`, strings.NewReplacer(`"`, "", `\`, "").Replace(req.Model))
		return
	}
	info := map[string]any{"general.architecture": "fake"}
	if length > 0 {
		info["fake.context_length"] = length
	}
	json.NewEncoder(w).Encode(map[string]any{"model_info": info, "capabilities": []string{"completion"}})
}

// DefaultAnswer cites the first source, and the second when there is one.
func DefaultAnswer(messages []ChatMessage) []string {
	last := ""
	if len(messages) > 0 {
		last = messages[len(messages)-1].Content
	}
	tokens := []string{"The ", "notes ", "cover ", "this ", "[1]."}
	if strings.Contains(last, `<source number="2"`) {
		tokens = append(tokens, " More ", "detail ", "is ", "in ", "[2].")
	}
	return tokens
}

func (s *Server) tokens(body []byte) ([]string, int) {
	var req struct {
		Messages []ChatMessage `json:"messages"`
	}
	json.Unmarshal(body, &req)
	s.mu.Lock()
	answer, block := s.Answer, s.BlockAfter
	s.mu.Unlock()
	if answer == nil {
		answer = DefaultAnswer
	}
	return answer(req.Messages), block
}

// wait blocks a stream until the client disconnects or Release is closed.
func (s *Server) wait(r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-s.Release:
	}
}

func (s *Server) ollamaChat(w http.ResponseWriter, r *http.Request) {
	tokens, block := s.tokens(s.record(r))
	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher := w.(http.Flusher)
	enc := json.NewEncoder(w)
	drop, dropAfter := s.drops()
	w.WriteHeader(http.StatusOK)
	for i, tok := range tokens {
		if drop && i == dropAfter {
			cut(w)
			return
		}
		if block > 0 && i == block {
			s.wait(r)
			if r.Context().Err() != nil {
				return
			}
		}
		enc.Encode(map[string]any{"message": map[string]string{"role": "assistant", "content": tok}, "done": false})
		flusher.Flush()
	}
	if drop {
		cut(w)
		return
	}
	enc.Encode(map[string]any{"message": map[string]string{"role": "assistant", "content": ""}, "done": true})
}

func (s *Server) openaiChat(w http.ResponseWriter, r *http.Request) {
	body := s.record(r)
	if !s.authorized(w, r) {
		return
	}
	tokens, block := s.tokens(body)
	s.mu.Lock()
	split := s.SplitAt
	s.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	flusher := w.(http.Flusher)
	write := func(event string) {
		if split <= 0 {
			io.WriteString(w, event)
			flusher.Flush()
			return
		}
		for len(event) > 0 {
			n := min(split, len(event))
			io.WriteString(w, event[:n])
			flusher.Flush()
			event = event[n:]
		}
	}
	write(": keep-alive\n\n")
	s.mu.Lock()
	streamErr, key := s.StreamError, s.Key
	s.mu.Unlock()
	if streamErr {
		data, _ := json.Marshal(map[string]any{"error": map[string]string{"message": "the key " + key + " was rejected"}})
		write("data: " + string(data) + "\n\n")
		return
	}
	drop, dropAfter := s.drops()
	for i, tok := range tokens {
		if drop && i == dropAfter {
			cut(w)
			return
		}
		if block > 0 && i == block {
			s.wait(r)
			if r.Context().Err() != nil {
				return
			}
		}
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": tok}}}})
		write("data: " + string(data) + "\n\n")
	}
	if drop {
		cut(w)
		return
	}
	write("data: [DONE]\n\n")
}

func (s *Server) openaiModels(w http.ResponseWriter, r *http.Request) {
	s.record(r)
	if !s.authorized(w, r) {
		return
	}
	s.mu.Lock()
	fail, models := s.FailModels, append([]Model(nil), s.Models...)
	s.mu.Unlock()
	if fail {
		http.Error(w, `{"error":{"message":"the model list is unavailable"}}`, http.StatusInternalServerError)
		return
	}
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{"id": m.Name})
	}
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// embedWaits holds an embedding request while BlockEmbed is set. It reports
// whether the client went away.
func (s *Server) embedWaits(r *http.Request) bool {
	s.mu.Lock()
	block := s.BlockEmbed
	s.mu.Unlock()
	if block {
		s.wait(r)
	}
	return r.Context().Err() != nil
}

func (s *Server) embedFails(w http.ResponseWriter) bool {
	s.mu.Lock()
	fail := s.FailEmbed
	s.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"error":"embedding model crashed"}`)
	}
	return fail
}

// vector is the embedding of a text: the scripted one when Vectors is set.
func (s *Server) vector(text string) []float32 {
	s.mu.Lock()
	vectors := s.Vectors
	s.mu.Unlock()
	if vectors != nil {
		return vectors(text)
	}
	return Embed(text)
}

func (s *Server) ollamaEmbed(w http.ResponseWriter, r *http.Request) {
	body := s.record(r)
	if s.embedWaits(r) || s.embedFails(w) {
		return
	}
	var req struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	json.Unmarshal(body, &req)
	if s.embedTooLarge(w, len(req.Input)) {
		return
	}
	s.mu.Lock()
	known := false
	for _, m := range s.Models {
		if m.Name == req.Model || m.Name == req.Model+":latest" {
			known = true
		}
	}
	s.mu.Unlock()
	if !known {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"error":"model \"%s\" not found, try pulling it first"}`, req.Model)
		return
	}
	out := make([][]float32, len(req.Input))
	for i, t := range req.Input {
		out[i] = s.vector(t)
	}
	json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
}

func (s *Server) openaiEmbed(w http.ResponseWriter, r *http.Request) {
	body := s.record(r)
	if !s.authorized(w, r) || s.embedWaits(r) || s.embedFails(w) {
		return
	}
	var req struct {
		Input []string `json:"input"`
	}
	json.Unmarshal(body, &req)
	if s.embedTooLarge(w, len(req.Input)) {
		return
	}
	// Answer in reverse order with explicit positions, as the protocol allows.
	data := make([]map[string]any, 0, len(req.Input))
	for i := len(req.Input) - 1; i >= 0; i-- {
		data = append(data, map[string]any{"index": i, "embedding": s.vector(req.Input[i])})
	}
	json.NewEncoder(w).Encode(map[string]any{"data": data})
}
