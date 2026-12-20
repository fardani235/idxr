package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// DefaultRemoteURL is the OpenAI API base address.
const DefaultRemoteURL = "https://api.openai.com/v1"

// Remote is a client for an OpenAI-compatible endpoint.
type Remote struct {
	base *url.URL
	key  string
	http *http.Client
	// local says the client connects only to loopback addresses.
	local bool
}

// CheckRemoteURL validates an endpoint address. The API key and the user's
// passages travel in every request, so the address must use https; plain
// http is accepted only for a service on this machine.
func CheckRemoteURL(raw string) (*url.URL, error) {
	u, err := parseBaseURL(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !IsLoopbackHost(u.Hostname()) {
		return nil, errors.New("the address must use https, so the API key and your text are not sent in the clear")
	}
	return u, nil
}

// CheckKey rejects a key that cannot be sent as a header value.
func CheckKey(key string) error {
	if key == "" {
		return errors.New("the API key is empty")
	}
	if len(key) > 4096 {
		return errors.New("the API key is too long")
	}
	for _, r := range key {
		if r <= 0x20 || r >= 0x7f {
			return errors.New("the API key contains a space or a character that is not printable ASCII")
		}
	}
	return nil
}

// NewRemote returns a client for the endpoint at baseURL. An empty key is
// accepted for a service on this machine that needs none.
func NewRemote(baseURL, key string) (*Remote, error) {
	u, err := CheckRemoteURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("API endpoint: %w", err)
	}
	key = strings.TrimSpace(key)
	if key != "" {
		if err := CheckKey(key); err != nil {
			return nil, err
		}
	} else if !IsLoopbackHost(u.Hostname()) {
		return nil, errors.New("no API key is configured")
	}
	// Plain http is only accepted for this machine, and a host that names
	// this machine is taken to be on it (the egress log does not record
	// it): either way the connection is held to a loopback address, so a
	// name that resolves elsewhere is refused rather than sent to.
	local := u.Scheme == "http" || IsLoopbackHost(u.Hostname())
	return &Remote{base: u, key: key, http: newHTTPClient(true, local), local: local}, nil
}

// Address is the endpoint address.
func (r *Remote) Address() string { return r.base.String() }

// Host is the endpoint host, for display.
func (r *Remote) Host() string { return r.base.Host }

// OnThisMachine reports whether the endpoint's host names this machine:
// "localhost" or a loopback address. A request to it does not leave the
// machine: the client refuses to connect to any address that is not
// loopback.
func (r *Remote) OnThisMachine() bool { return r.local }

func (r *Remote) endpoint(path string) string { return r.base.String() + path }

// Models asks the endpoint for its model list, which verifies the address and
// the key, and returns the model names the endpoint lists.
func (r *Remote) Models(ctx context.Context) ([]string, error) {
	resp, err := postJSON(ctx, r.http, opModels, http.MethodGet, r.endpoint("/models"), r.key, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := decodeJSON(resp.Body, &body); err != nil {
		return nil, permanent(opModels, err)
	}
	names := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		if strings.TrimSpace(m.ID) != "" {
			names = append(names, m.ID)
		}
	}
	return names, nil
}

// Check asks the endpoint for its model list, to verify the address and key.
func (r *Remote) Check(ctx context.Context) error {
	_, err := r.Models(ctx)
	return err
}

// Chat returns a Chat that answers with model, sized to the window the
// table of known models gives it, or to the fallback.
func (r *Remote) Chat(model string) Chat { return r.ChatWithContext(model, 0) }

// ChatWithContext returns a Chat that answers with model. contextTokens is
// chat.context_tokens: a positive number is the context window, and 0 means
// the table of known models, then the fallback.
func (r *Remote) ChatWithContext(model string, contextTokens int) Chat {
	return &remoteChat{r: r, model: model, configured: contextTokens}
}

type remoteChat struct {
	r          *Remote
	model      string
	configured int
}

func (c *remoteChat) Model() string  { return c.model }
func (c *remoteChat) Origin() string { return c.r.Host() }

// Budget is the window and the answer reserve. Nothing is contacted for it.
func (c *remoteChat) Budget() Budget {
	window, _ := Context(context.Background(), c, c.configured)
	return NewBudget(window)
}

// Stream sends the request and reads the answer. A transient failure is
// retried while no text has been delivered; see retryStream.
func (c *remoteChat) Stream(ctx context.Context, messages []Message, onToken func(string)) error {
	data, err := marshalBody(opChat, map[string]any{
		"model":       c.model,
		"messages":    messages,
		"stream":      true,
		"temperature": chatTemperature,
		// The answer stops at the reserve, so what a question can cost is
		// known before it is sent.
		"max_tokens": c.Budget().Answer,
	})
	if err != nil {
		return err
	}
	return retryStream(ctx, onToken, func(ctx context.Context, emit func(string)) error {
		return c.attempt(ctx, data, emit)
	})
}

// attempt is one request and its stream. The answer size budget is its own.
func (c *remoteChat) attempt(ctx context.Context, data []byte, onToken func(string)) error {
	resp, err := sendOnce(ctx, c.r.http, opChat, http.MethodPost, c.r.endpoint("/chat/completions"), c.r.key, data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var b budget
	err = readSSE(capStream(resp.Body), func(data string) (bool, error) {
		if strings.TrimSpace(data) == "[DONE]" {
			return true, nil
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			return false, malformed(opChat, "the backend sent an event that is not valid JSON")
		}
		if len(ev.Error) > 0 && string(ev.Error) != "null" {
			// The backend's own words can quote the request's Authorization
			// header; the key must not reach a caller's screen or log.
			return false, permanent(opChat, errors.New(errorMessageWithoutKey([]byte(data), c.r.key)))
		}
		for _, ch := range ev.Choices {
			if err := b.emit(ch.Delta.Content, onToken); err != nil {
				return false, err
			}
		}
		return false, nil
	})
	if err == nil || errors.Is(err, ErrAnswerTooLong) {
		return err
	}
	return streamEnd(ctx, err)
}

// Embedder returns an embedder that uses model.
func (r *Remote) Embedder(model string) *RemoteEmbedder { return &RemoteEmbedder{r: r, model: model} }

// RemoteEmbedder computes embeddings with the remote endpoint. Using it
// sends the text of every indexed chunk to that endpoint.
type RemoteEmbedder struct {
	r     *Remote
	model string
}

func (e *RemoteEmbedder) Model() string   { return e.model }
func (e *RemoteEmbedder) Backend() string { return remoteBackend(e.r.Host()) }
func (e *RemoteEmbedder) Address() string { return e.r.Address() }

func (e *RemoteEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	resp, err := postJSON(ctx, e.r.http, opEmbeddings, http.MethodPost, e.r.endpoint("/embeddings"), e.r.key, map[string]any{
		"model": e.model,
		"input": texts,
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := decodeJSON(resp.Body, &body); err != nil {
		return nil, permanent(opEmbeddings, err)
	}
	if len(body.Data) != len(texts) {
		return nil, permanent(opEmbeddings, fmt.Errorf("the backend returned %d embeddings for %d texts", len(body.Data), len(texts)))
	}
	out := make([][]float32, len(texts))
	for i, d := range body.Data {
		at := i
		if d.Index != nil {
			at = *d.Index
		}
		if at < 0 || at >= len(out) || out[at] != nil {
			return nil, malformed(opEmbeddings, "the backend returned embeddings with unusable positions")
		}
		out[at] = d.Embedding
	}
	return out, nil
}

// remoteBackend is the backend identity of an embedder at the endpoint host:
// what the index records beside the model, so two endpoints that offer a
// model of one name are told apart.
func remoteBackend(host string) string { return "remote " + host }

// RemoteEmbedBackend is the backend identity an embedder of the endpoint at
// baseURL reports, built without a client and without a key, so it contacts
// nothing. It is what RemoteEmbedder.Backend returns for the same address.
func RemoteEmbedBackend(baseURL string) (string, error) {
	u, err := CheckRemoteURL(baseURL)
	if err != nil {
		return "", fmt.Errorf("API endpoint: %w", err)
	}
	return remoteBackend(u.Host), nil
}
