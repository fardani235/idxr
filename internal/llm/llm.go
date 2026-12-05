// Package llm talks to the model backends: a local Ollama service and any
// OpenAI-compatible endpoint. It also builds prompts, processes citation
// markers, and resolves the API key.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"idxr/internal/safetext"
)

// Message is one chat turn.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Chat streams an answer from a model.
type Chat interface {
	// Model is the model name, shown in the status line.
	Model() string
	// Origin says where the model runs: "local" or the remote host name.
	Origin() string
	// Budget is the context window the prompt is sized to and the part of it
	// reserved for the answer. Stream asks the backend for the same limits.
	// The first call may ask the local service for the model's window.
	Budget() Budget
	// Stream sends the messages and calls onToken for each piece of text as
	// it arrives. It returns when the answer is complete, ctx is cancelled,
	// or the backend fails.
	Stream(ctx context.Context, messages []Message, onToken func(string)) error
}

// chatTemperature is how much freedom the model gets. A grounded answer
// copies the numbered sources. A higher temperature makes a small model
// invent facts, repeat itself, or drop the citation rule, and nothing in the
// prompt rewards variety.
const chatTemperature = 0.0

// Limits on what a backend may send back. A backend is not trusted to be
// well behaved: a broken or hostile one must not exhaust memory.
const (
	// MaxAnswerBytes bounds one streamed answer.
	MaxAnswerBytes = 512 << 10
	// maxLineBytes bounds one line of a streamed response.
	maxLineBytes = 1 << 20
	// maxBodyBytes bounds a response that is read whole.
	maxBodyBytes = 64 << 20
	// maxErrorBytes bounds how much of an error body is read.
	maxErrorBytes = 4 << 10
	// maxStreamBytes bounds the bytes read for one streamed answer, whatever
	// they contain. It stops a backend that sends empty events without end.
	maxStreamBytes = 32 << 20
)

// idleTimeout is how long a response body may send nothing before the
// request is given up. It is long because a local model can take minutes to
// load before its first token.
var idleTimeout = 5 * time.Minute

// ErrBackendStalled is returned when a backend stops sending a response.
var ErrBackendStalled = errors.New("the backend stopped sending data")

// ErrAnswerTooLong is returned when a streamed answer passes MaxAnswerBytes.
// The text received so far has already been delivered.
var ErrAnswerTooLong = errors.New("the answer was cut off because it passed the size limit")

// newHTTPClient returns a client for one backend. There is no overall
// timeout, because a streamed answer may run for minutes and is cancelled
// through its context; connecting, waiting for headers, and waiting between
// reads are bounded. Redirects are refused: a backend that redirects could
// move the request, with its API key and the passages in it, to another host.
//
// loopbackOnly makes the client refuse to connect to any address that is not
// on this machine. The check is made on the resolved address at connect time,
// so a host name that resolves somewhere else is caught as well.
func newHTTPClient(useProxy, loopbackOnly bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	if loopbackOnly {
		dialer.Control = loopbackControl
	}
	tr := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
		MaxIdleConns:          4,
		IdleConnTimeout:       60 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	if useProxy && !loopbackOnly {
		tr.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// loopbackControl is a dial hook that allows loopback addresses only.
func loopbackControl(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errUnreadableAddress
	}
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i] // zone of a link-local address
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return errNotThisMachine
	}
	return nil
}

// modelName is the form of a local model name: what Ollama accepts, and
// nothing that could read as part of a shell command when the name is shown
// in an install command.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,199}$`)

// ValidModelName reports whether s is an acceptable local model name.
func ValidModelName(s string) bool { return modelName.MatchString(s) }

// IsLoopbackHost reports whether host names this machine: "localhost" or a
// loopback address.
func IsLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// parseBaseURL validates a backend address. It must be an absolute http or
// https URL with a host and without credentials, query, or fragment.
func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("the address is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("the address is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("the address must start with http:// or https://")
	}
	if u.Hostname() == "" {
		return nil, errors.New("the address has no host")
	}
	if u.User != nil {
		return nil, errors.New("the address must not contain a user name or password")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the address must not contain a query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// postJSON sends body as JSON and returns the response when its status is
// 200. Any other status becomes a *Error carrying a short, cleaned excerpt of
// the body, and so does a failure to get a response. A transient failure is
// retried within the retry budget; the body is marshaled once and a new
// request is built from it for every attempt. op names the operation in the
// error.
func postJSON(ctx context.Context, client *http.Client, op, method, endpoint, key string, body any) (*http.Response, error) {
	data, err := marshalBody(op, body)
	if err != nil {
		return nil, err
	}
	return withRetry(ctx, func(ctx context.Context) (*http.Response, error) {
		return sendOnce(ctx, client, op, method, endpoint, key, data)
	})
}

// marshalBody encodes a request body once, for every attempt to share. A nil
// body is no body.
func marshalBody(op string, body any) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, permanent(op, errors.New("the request could not be encoded"))
	}
	return data, nil
}

// sendOnce makes one attempt: it sends data, when there is any, and returns
// the response when its status is 200. A failure is a *Error with its class,
// except a context that ended, which is reported as the context's error.
func sendOnce(parent context.Context, client *http.Client, op, method, endpoint, key string, data []byte) (*http.Response, error) {
	var reader io.Reader
	if data != nil {
		reader = bytes.NewReader(data)
	}
	// The request gets its own context so a stalled body can be given up
	// without the caller having cancelled anything.
	ctx, cancel := context.WithCancel(parent)
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		cancel()
		return nil, permanent(op, errors.New("the request could not be built"))
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		if cerr := parent.Err(); cerr != nil {
			return nil, contextError(cerr)
		}
		return nil, &Error{Class: classifyTransport(err), Op: op, Err: withoutKey(cleanNetError(err), key)}
	}
	resp.Body = newIdleBody(resp.Body, cancel)
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	excerpt, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	failure := &Error{
		Class:  classifyStatus(resp.StatusCode),
		Op:     op,
		Status: resp.StatusCode,
		// The key is removed before anything else is added to the message.
		Err: withoutKey(statusError(resp.StatusCode, []byte(scrubKey(string(excerpt), key)), key), key),
	}
	if failure.Class == Transient {
		failure.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
	}
	return nil, failure
}

// keyRemoved stands in for the API key in an error message.
const keyRemoved = "[API key removed]"

// scrubKey removes the API key from text a backend sent back. A backend can
// quote the request's Authorization header in its error body, and that text
// is shown on screen, printed by the commands, and may end up in a log.
func scrubKey(text, key string) string {
	if key == "" {
		return text
	}
	text = strings.ReplaceAll(text, key, keyRemoved)
	// The text may be an excerpt that ends inside the key. A long enough
	// start of the key at the very end is removed as well.
	for n := len(key) - 1; n >= minKeyPart; n-- {
		if strings.HasSuffix(text, key[:n]) {
			return text[:len(text)-n] + keyRemoved
		}
	}
	return text
}

// minKeyPart is the shortest start of the key that is treated as the key
// when an excerpt ends with it.
const minKeyPart = 6

// withoutKey is err with the API key removed from its message.
func withoutKey(err error, key string) error {
	if err == nil || key == "" || !strings.Contains(err.Error(), key) {
		return err
	}
	return errors.New(scrubKey(err.Error(), key))
}

// idleBody is a response body that gives up when the backend sends nothing
// for idleTimeout. Giving up cancels the request, which unblocks the read.
type idleBody struct {
	body    io.ReadCloser
	cancel  context.CancelFunc
	timer   *time.Timer
	expired atomic.Bool
}

func newIdleBody(body io.ReadCloser, cancel context.CancelFunc) *idleBody {
	b := &idleBody{body: body, cancel: cancel}
	b.timer = time.AfterFunc(idleTimeout, func() {
		b.expired.Store(true)
		cancel()
	})
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	if n > 0 {
		b.timer.Reset(idleTimeout)
	}
	if err != nil && b.expired.Load() {
		return n, ErrBackendStalled
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.body.Close()
	b.cancel()
	return err
}

// capped limits a stream to maxStreamBytes and reports passing it as an
// answer that is too long.
type capped struct {
	r    io.Reader
	left int64
}

func capStream(r io.Reader) io.Reader { return &capped{r: r, left: maxStreamBytes} }

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrAnswerTooLong
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

func statusError(status int, body []byte, key string) error {
	if status >= 300 && status < 400 {
		return fmt.Errorf("the backend answered with a redirect (HTTP %d), which is refused", status)
	}
	msg := errorMessageWithoutKey(body, key)
	if msg == "" {
		return fmt.Errorf("the backend answered HTTP %d", status)
	}
	return fmt.Errorf("the backend answered HTTP %d: %s", status, msg)
}

// errorMessage pulls the message out of the error shapes the two protocols
// use, {"error": "text"} and {"error": {"message": "text"}}, falling back to
// the raw body. The result is one clean, short line.
func errorMessage(body []byte) string { return errorMessageWithoutKey(body, "") }

// errorMessageWithoutKey is errorMessage with the API key removed. The key
// is looked for in the decoded message, where a backend that wrote it with
// JSON escapes has it in the clear, and before the message is shortened, so
// that a cut cannot leave part of the key behind.
func errorMessageWithoutKey(body []byte, key string) string {
	var shaped struct {
		Error json.RawMessage `json:"error"`
	}
	msg := string(body)
	if json.Unmarshal(body, &shaped) == nil && len(shaped.Error) > 0 {
		var text string
		var obj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(shaped.Error, &text) == nil {
			msg = text
		} else if json.Unmarshal(shaped.Error, &obj) == nil && obj.Message != "" {
			msg = obj.Message
		}
	}
	return safetext.Truncate(safetext.Line(strings.TrimSpace(scrubKey(msg, key))), 200)
}

// cleanNetError shortens a transport error to what a user can act on. The
// request URL is dropped; it is known, and is shown separately as the address.
func cleanNetError(err error) error {
	if errors.Is(err, ErrBackendStalled) {
		return ErrBackendStalled
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return timedOut{}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return errors.New("timed out")
	}
	return errors.New(safetext.Truncate(safetext.Line(err.Error()), 200))
}

// decodeJSON reads a bounded JSON body.
func decodeJSON(r io.Reader, v any) error {
	data, err := io.ReadAll(io.LimitReader(r, maxBodyBytes+1))
	if err != nil {
		return errors.New("the response could not be read")
	}
	if len(data) > maxBodyBytes {
		return errors.New("the response is larger than the size limit")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return errors.New("the response is not valid JSON")
	}
	return nil
}

// budget counts streamed bytes against MaxAnswerBytes.
type budget struct{ used int }

func (b *budget) emit(token string, onToken func(string)) error {
	if token == "" {
		return nil
	}
	if b.used+len(token) > MaxAnswerBytes {
		return ErrAnswerTooLong
	}
	b.used += len(token)
	onToken(token)
	return nil
}
