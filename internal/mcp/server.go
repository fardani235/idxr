// Package mcp is the Model Context Protocol transport of the local API: a
// server that speaks JSON-RPC over standard input and standard output, one
// message per line. It owns what is about the protocol and nothing else: the
// messages, the initialize handshake, the tool catalog with its schemas and
// annotations, and progress notifications. Every tool is a call into
// internal/api, the core the HTTP transport calls too.
//
// The output it is given carries protocol messages only. Everything a person
// reads goes to the log writer.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"idxr/internal/api"
	"idxr/internal/safetext"
)

// ProtocolVersion is the version of the Model Context Protocol this server
// implements, and the one it answers an initialize request with when the
// client asks for a version it does not know.
const ProtocolVersion = "2025-06-18"

// olderVersions are the earlier protocol versions the server also agrees
// to. The messages it sends are valid in each: a client of an older version
// does not read the keys that version does not have.
var olderVersions = []string{"2025-03-26", "2024-11-05"}

// ServerName is the name the server announces.
const ServerName = "idxr"

// Instructions are the three rules the server gives a client when it
// starts: what a workspace is, what a session is for, and how a citation is
// opened.
const Instructions = "One corpus is one workspace: name it with the workspace argument, or the active workspace is used. " +
	"Pass session to ask to continue a stored conversation (or \"new\" to start one); without it nothing is stored. " +
	"A citation is a path and a locator: open it through the citation tool or in the editor, and do not guess a line."

// The JSON-RPC error codes the server answers with.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// maxLineBytes is the longest message the server reads. The arguments of a
// tool are bounded far below it; a longer line is not a message.
const maxLineBytes = 1 << 20

// maxCalls is the most tool calls that run at once. A client that sends
// more waits: the server reads no further until one has finished.
const maxCalls = 16

// drainWait is how long the server waits, once it was stopped, for the calls
// that were running to stop.
const drainWait = 10 * time.Second

// message is one JSON-RPC message as it arrives.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  *string         `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// Server is one MCP session over a pair of streams.
type Server struct {
	svc     *api.Service
	version string
	// ctx ends with the session. What outlives a call, the notifications of
	// an index run, lives on it.
	ctx context.Context

	outMu sync.Mutex
	out   io.Writer
	logMu sync.Mutex
	logw  io.Writer

	// calls are the tool calls that are running, by the text of their id, so
	// a cancelled notification can stop one.
	callsMu sync.Mutex
	calls   map[string]context.CancelFunc
	slots   chan struct{}
	wg      sync.WaitGroup
}

// Serve runs an MCP session: it reads messages from in, one per line, until
// in ends or ctx does, and writes its answers to out. Only protocol
// messages are written to out; the log goes to logw, and nil writes none.
// When in ends, the calls that were read are answered before it returns;
// when ctx ends, they are stopped. The service is the caller's to close.
func Serve(ctx context.Context, svc *api.Service, version string, in io.Reader, out, logw io.Writer) error {
	s := &Server{svc: svc, version: version, out: out, logw: logw, calls: map[string]context.CancelFunc{}, slots: make(chan struct{}, maxCalls)}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The notifications of an index run stop when the session ends, however
	// it ends: nobody reads them after that.
	notes, endNotes := context.WithCancel(ctx)
	defer endNotes()
	s.ctx = notes

	type line struct {
		data []byte
		long bool
		err  error
	}
	lines := make(chan line)
	go func() {
		defer close(lines)
		r := bufio.NewReaderSize(in, 64<<10)
		for {
			data, long, err := readLine(r)
			if len(data) > 0 || long {
				select {
				case lines <- line{data: data, long: long}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					select {
					case lines <- line{err: err}:
					case <-ctx.Done():
					}
				}
				return
			}
		}
	}()

	var failure error
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case l, ok := <-lines:
			switch {
			case !ok:
				break loop
			case l.err != nil:
				failure = l.err
				break loop
			case l.long:
				s.fail(nil, codeInvalidRequest, "The message is longer than the server reads.")
			default:
				s.handle(ctx, l.data)
			}
		}
	}
	// The session is over. When it was stopped, the calls that are running
	// are told to stop. When only the input ended, as it does for a client
	// that wrote its requests and closed the pipe, they are answered first:
	// a request that was read is owed its answer.
	endNotes()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return failure
	case <-ctx.Done():
	}
	cancel()
	select {
	case <-done:
	case <-time.After(drainWait):
	}
	return failure
}

// readLine reads one line, without its end. A line longer than maxLineBytes
// is read to its end and reported as long, with no data.
func readLine(r *bufio.Reader) (data []byte, long bool, err error) {
	for {
		part, err := r.ReadSlice('\n')
		if !long {
			if len(data)+len(part) > maxLineBytes {
				long, data = true, nil
			} else {
				data = append(data, part...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimRight(data, "\r\n"), long, err
	}
}

// write sends one message: one JSON document on one line. The characters a
// terminal or a line-based reader acts on are written as escapes.
func (s *Server) write(v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return
	}
	data := safetext.JSON(buf.Bytes())
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.out.Write(data)
}

func (s *Server) logf(format string, args ...any) {
	if s.logw == nil {
		return
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	fmt.Fprintln(s.logw, "idxr: "+safetext.Line(fmt.Sprintf(format, args...)))
}

var nullID = json.RawMessage("null")

// fail answers with a JSON-RPC protocol error. id is nil when the message
// had none that could be read.
func (s *Server) fail(id json.RawMessage, code int, text string) {
	if id == nil {
		id = nullID
	}
	s.write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: text}})
}

func (s *Server) reply(id json.RawMessage, result any) {
	s.write(response{JSONRPC: "2.0", ID: id, Result: result})
}

// validID reports whether raw is an id a request may carry: a string or a
// number.
func validID(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || len(t) > 256 {
		return false
	}
	switch t[0] {
	case '"':
		var v string
		return json.Unmarshal(t, &v) == nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var v json.Number
		return json.Unmarshal(t, &v) == nil
	}
	return false
}

// isObject reports whether raw is a JSON object, or is absent.
func isObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || t[0] == '{'
}

// handle reads one message and answers it. A request that is not one is a
// protocol error; a notification is never answered.
func (s *Server) handle(ctx context.Context, data []byte) {
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	trimmed := bytes.TrimSpace(data)
	if !json.Valid(trimmed) {
		s.fail(nil, codeParse, "The message is not valid JSON.")
		return
	}
	if trimmed[0] != '{' {
		// A batch is not part of this protocol version, and nothing else is
		// a message.
		s.fail(nil, codeInvalidRequest, "A message is one JSON object.")
		return
	}
	var m message
	if err := json.Unmarshal(trimmed, &m); err != nil {
		s.fail(nil, codeInvalidRequest, "The message is not a JSON-RPC request.")
		return
	}
	hasID := len(bytes.TrimSpace(m.ID)) > 0
	if !hasID {
		// A notification is never answered, even when its other fields are
		// wrong. Only a valid 2.0 notification is acted on.
		if m.JSONRPC == "2.0" && m.Method != nil {
			s.notified(*m.Method, m.Params)
		}
		return
	}
	if m.Method == nil {
		if m.Result != nil || m.Error != nil {
			return // an answer to a request; the server sends none
		}
		s.fail(idOrNil(m.ID), codeInvalidRequest, "The message names no method.")
		return
	}
	if m.JSONRPC != "2.0" {
		s.fail(idOrNil(m.ID), codeInvalidRequest, "The message is not JSON-RPC 2.0.")
		return
	}
	if !validID(m.ID) {
		s.fail(nil, codeInvalidRequest, "The id of a request is a string or a number.")
		return
	}
	id := append(json.RawMessage(nil), bytes.TrimSpace(m.ID)...)
	switch *m.Method {
	case "initialize":
		s.initialize(id, m.Params)
	case "ping":
		s.reply(id, map[string]any{})
	case "tools/list":
		if !isObject(m.Params) {
			s.fail(id, codeInvalidParams, "The parameters of tools/list are an object.")
			return
		}
		s.reply(id, map[string]any{"tools": s.catalog()})
	case "tools/call":
		s.call(ctx, id, m.Params)
	default:
		s.fail(id, codeMethodNotFound, "The method is not one this server implements.")
	}
}

func idOrNil(raw json.RawMessage) json.RawMessage {
	if validID(raw) {
		return append(json.RawMessage(nil), bytes.TrimSpace(raw)...)
	}
	return nil
}

// notified handles a notification. The only one the server acts on is the
// cancellation of a call.
func (s *Server) notified(method string, params json.RawMessage) {
	if method != "notifications/cancelled" {
		return
	}
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || !validID(p.RequestID) {
		return
	}
	s.callsMu.Lock()
	cancel := s.calls[string(bytes.TrimSpace(p.RequestID))]
	s.callsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Server) initialize(id json.RawMessage, params json.RawMessage) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if t := bytes.TrimSpace(params); len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &p) != nil {
		s.fail(id, codeInvalidParams, "The parameters of initialize are an object with protocolVersion.")
		return
	}
	// The client's version when the server knows it, and the server's own
	// otherwise; the client then decides whether it can go on.
	version := ProtocolVersion
	for _, v := range olderVersions {
		if p.ProtocolVersion == v {
			version = v
		}
	}
	s.reply(id, map[string]any{
		"protocolVersion": version,
		// Tools, and nothing else: no resources and no prompts.
		"capabilities": map[string]any{"tools": map[string]any{}},
		"serverInfo":   map[string]any{"name": ServerName, "version": s.version},
		"instructions": Instructions,
	})
}

// content is one piece of the content of a tool result.
type content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// toolResult is the result of a tool call. A tool error is a result too:
// IsError is true and the text names the cause.
type toolResult struct {
	Content           []content `json:"content"`
	StructuredContent any       `json:"structuredContent,omitempty"`
	IsError           bool      `json:"isError"`
}

// call runs a tool. What is wrong with the request itself, a missing or
// unknown tool name or arguments that are not an object, is a protocol
// error. What is wrong with the arguments of a known tool, and every refusal
// and failure of the operation, is a tool error.
func (s *Server) call(ctx context.Context, id json.RawMessage, params json.RawMessage) {
	var p struct {
		Name      *string         `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if t := bytes.TrimSpace(params); len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &p) != nil {
		s.fail(id, codeInvalidParams, "The parameters of tools/call are an object with name and arguments.")
		return
	}
	if p.Name == nil || *p.Name == "" {
		s.fail(id, codeInvalidParams, "The parameters of tools/call name no tool.")
		return
	}
	t := findTool(*p.Name)
	if t == nil {
		s.fail(id, codeInvalidParams, "There is no tool of that name. tools/list names the tools.")
		return
	}
	args := bytes.TrimSpace(p.Arguments)
	if bytes.Equal(args, []byte("null")) {
		args = nil
	}
	if len(args) > 0 && args[0] != '{' {
		s.fail(id, codeInvalidParams, "The arguments of a tool are an object.")
		return
	}
	var token json.RawMessage
	if validID(p.Meta.ProgressToken) {
		token = append(json.RawMessage(nil), bytes.TrimSpace(p.Meta.ProgressToken)...)
	}

	// A call runs beside the reader, so a long answer does not keep a
	// status or a cancel waiting. The reader waits here when too many run.
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return
	}
	callCtx, cancel := context.WithCancel(ctx)
	key := string(id)
	s.callsMu.Lock()
	if _, running := s.calls[key]; running {
		// Two calls with one id could not be told apart: not by the client,
		// which reads answers by id, and not by a cancellation.
		s.callsMu.Unlock()
		cancel()
		<-s.slots
		s.fail(id, codeInvalidRequest, "A call with this id is still running.")
		return
	}
	s.calls[key] = cancel
	s.callsMu.Unlock()
	s.wg.Add(1)
	go func() {
		start := time.Now()
		defer func() {
			if recover() != nil {
				s.reply(id, toolResult{IsError: true, Content: []content{{Type: "text", Text: "The server could not run the tool."}}})
				s.logf("mcp %s internal %s", t.name, time.Since(start).Round(time.Millisecond))
			}
			s.callsMu.Lock()
			delete(s.calls, key)
			s.callsMu.Unlock()
			cancel()
			<-s.slots
			s.wg.Done()
		}()
		structured, text, fail := t.run(callCtx, s, args, token)
		outcome := "ok"
		switch {
		case fail != nil && fail.Code == api.CodeCancelled:
			// The client cancelled the call, or the session is ending:
			// there is nobody to answer.
			s.logf("mcp %s cancelled %s", t.name, time.Since(start).Round(time.Millisecond))
			return
		case fail != nil:
			outcome = fail.Code
			s.reply(id, toolResult{IsError: true, Content: []content{{Type: "text", Text: fail.Message}}})
		default:
			if text == "" {
				text = compact(structured)
			}
			s.reply(id, toolResult{Content: []content{{Type: "text", Text: text}}, StructuredContent: structured})
		}
		s.logf("mcp %s %s %s", t.name, outcome, time.Since(start).Round(time.Millisecond))
	}()
}

// compact is v as JSON on one line, for the text of a result whose data is
// its structured content.
func compact(v any) string {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}

// progress sends one progress notification for the call that carried token.
func (s *Server) progress(token json.RawMessage, done, total int, message any) {
	s.write(notification{JSONRPC: "2.0", Method: "notifications/progress", Params: map[string]any{
		"progressToken": token, "progress": done, "total": total, "message": compact(message),
	}})
}

// follow sends the progress of an index run as notifications until the run
// ends, and then one last notification that says how: phase "done", with
// the last counts and whether the run was cancelled. It stops, without that
// last one, when the session ends first.
func (s *Server) follow(ctx context.Context, sub *api.Subscription, token json.RawMessage) {
	defer s.wg.Done()
	defer sub.Close()
	done, total := 0, 0
	step := func(p api.ProgressDocument) {
		done, total = p.Done, p.Total
		m := map[string]any{"phase": p.Phase}
		if p.Path != "" {
			m["path"] = p.Path
		}
		if p.Plan != nil {
			m["plan"] = p.Plan
		}
		s.progress(token, p.Done, p.Total, m)
	}
	for {
		select {
		case p := <-sub.Progress():
			step(p)
		case <-sub.Done():
			for pending := true; pending; {
				select {
				case p := <-sub.Progress():
					step(p)
				default:
					pending = false
				}
			}
			s.progress(token, done, total, map[string]any{"phase": "done", "cancelled": sub.Result().Cancelled})
			return
		case <-ctx.Done():
			return
		}
	}
}
