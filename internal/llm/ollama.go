package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// DefaultLocalURL is where an Ollama service listens by default.
const DefaultLocalURL = "http://localhost:11434"

// SuggestedChatModel is the model named in the install command when the
// local service has no chat model.
const SuggestedChatModel = "llama3.2"

// Local is a client for an Ollama service on this machine.
type Local struct {
	base string
	http *http.Client
}

// NewLocal returns a client for the service at baseURL. The address must be
// on this machine. The local backend is presented to the user as keeping
// everything on the machine, so an address anywhere else is refused instead
// of quietly sending notes over the network.
func NewLocal(baseURL string) (*Local, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultLocalURL
	}
	u, err := parseBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("local model service: %w", err)
	}
	if !IsLoopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("local model service: %s is not on this machine; use the API backend for a remote service", u.Host)
	}
	return &Local{base: u.String(), http: newHTTPClient(false, true)}, nil
}

// Address is the service address.
func (l *Local) Address() string { return l.base }

// ModelInfo describes one installed model.
type ModelInfo struct {
	Name      string
	Size      int64
	Chat      bool
	Embedding bool
}

// Models lists the installed models. An error means the service is not
// reachable.
func (l *Local) Models(ctx context.Context) ([]ModelInfo, error) {
	resp, err := postJSON(ctx, l.http, opModels, http.MethodGet, l.base+"/api/tags", "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body struct {
		Models []struct {
			Name    string `json:"name"`
			Size    int64  `json:"size"`
			Details struct {
				Family   string   `json:"family"`
				Families []string `json:"families"`
			} `json:"details"`
			Capabilities []string `json:"capabilities"`
		} `json:"models"`
	}
	if err := decodeJSON(resp.Body, &body); err != nil {
		return nil, permanent(opModels, err)
	}
	var out []ModelInfo
	for _, m := range body.Models {
		if !ValidModelName(m.Name) {
			continue // a name that is not a model name is not offered
		}
		info := ModelInfo{Name: m.Name, Size: m.Size}
		if len(m.Capabilities) > 0 {
			for _, c := range m.Capabilities {
				switch c {
				case "embedding":
					info.Embedding = true
				case "completion":
					info.Chat = true
				}
			}
		} else {
			// Older services do not list capabilities: go by the family.
			families := strings.ToLower(m.Details.Family + " " + strings.Join(m.Details.Families, " "))
			info.Embedding = strings.Contains(families, "bert") || strings.Contains(strings.ToLower(m.Name), "embed")
			info.Chat = !info.Embedding
		}
		out = append(out, info)
	}
	return out, nil
}

// PickChat chooses the chat model: the preferred one when installed,
// otherwise the largest installed chat model.
func PickChat(models []ModelInfo, preferred string) (string, bool) {
	return pick(models, preferred, func(m ModelInfo) bool { return m.Chat })
}

// PickEmbedding chooses the embedding model: the preferred one when
// installed, otherwise the largest installed embedding model.
func PickEmbedding(models []ModelInfo, preferred string) (string, bool) {
	return pick(models, preferred, func(m ModelInfo) bool { return m.Embedding })
}

func pick(models []ModelInfo, preferred string, ok func(ModelInfo) bool) (string, bool) {
	var candidates []ModelInfo
	for _, m := range models {
		if !ok(m) {
			continue
		}
		if preferred != "" && SameModel(m.Name, preferred) {
			return m.Name, true
		}
		candidates = append(candidates, m)
	}
	if len(candidates) == 0 {
		return "", false
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Size > candidates[j].Size })
	return candidates[0].Name, true
}

// SameModel compares model names the way the service does: a name without a
// tag means the tag "latest".
func SameModel(a, b string) bool {
	norm := func(s string) string {
		if !strings.Contains(s, ":") {
			s += ":latest"
		}
		return s
	}
	return norm(a) == norm(b)
}

// maxShowBytes bounds the description of a model that is read to find its
// context window. A description holds the model's template, license, and
// metadata; one larger than this is not read.
const maxShowBytes = 8 << 20

// ContextLength asks the service for the context window of model: the
// model_info value whose key ends in ".context_length". It is false when the
// service does not answer in time, does not know the model, or reports no
// usable number. A number above MaxContextTokens is taken as that bound.
//
// The request is made once, without a retry, and is bounded in time and in
// the size of the answer.
func (l *Local) ContextLength(ctx context.Context, model string) (int, bool) {
	ctx, cancel := context.WithTimeout(ctx, contextLookupTimeout)
	defer cancel()
	data, err := marshalBody(opModels, map[string]any{"model": model})
	if err != nil {
		return 0, false
	}
	resp, err := sendOnce(ctx, l.http, opModels, http.MethodPost, l.base+"/api/show", "", data)
	if err != nil {
		return 0, false
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxShowBytes+1))
	if err != nil || len(raw) > maxShowBytes {
		return 0, false
	}
	var body struct {
		ModelInfo map[string]json.RawMessage `json:"model_info"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return 0, false
	}
	return contextLength(body.ModelInfo)
}

// contextLength picks the context window out of a model's metadata. The key
// is "<architecture>.context_length". When the metadata names its
// architecture that key is the one; otherwise, and when several keys end the
// same way, the smallest usable value is taken, so the prompt is never sized
// to more than the model holds.
func contextLength(info map[string]json.RawMessage) (int, bool) {
	const suffix = ".context_length"
	var arch string
	if raw, ok := info["general.architecture"]; ok {
		_ = json.Unmarshal(raw, &arch)
	}
	if arch != "" {
		if n, ok := contextValue(info[arch+suffix]); ok {
			return n, true
		}
	}
	best, found := 0, false
	for key, raw := range info {
		if !strings.HasSuffix(key, suffix) {
			continue
		}
		if n, ok := contextValue(raw); ok && (!found || n < best) {
			best, found = n, true
		}
	}
	return best, found
}

// contextValue reads one reported window: a whole number above zero, written
// as a JSON number in plain digits. Anything else is not a window, and
// neither is a number too large to be one at all.
func contextValue(raw json.RawMessage) (int, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int(min(n, MaxContextTokens)), true
}

// Chat returns a Chat that answers with model, sized to the window the
// service reports for it.
func (l *Local) Chat(model string) Chat { return l.ChatWithContext(model, 0) }

// ChatWithContext returns a Chat that answers with model. contextTokens is
// chat.context_tokens: a positive number is the context window, and 0 means
// the window is learned from the service.
func (l *Local) ChatWithContext(model string, contextTokens int) Chat {
	return &localChat{l: l, model: model, configured: contextTokens}
}

type localChat struct {
	l          *Local
	model      string
	configured int

	// The service is asked for the window once; see reportedContext.
	mu       sync.Mutex
	asked    bool
	reported int
}

func (c *localChat) Model() string  { return c.model }
func (c *localChat) Origin() string { return "local" }

// Budget resolves the window, asking the service the first time when no
// window is configured, and reserves the answer.
func (c *localChat) Budget() Budget { return c.budget(context.Background()) }

func (c *localChat) budget(ctx context.Context) Budget {
	window, _ := Context(ctx, c, c.configured)
	return NewBudget(window)
}

// reportedContext asks the service for the model's window, once for this
// chat. A lookup that ctx interrupted is not an answer and is made again.
func (c *localChat) reportedContext(ctx context.Context) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.asked {
		n, _ := c.l.ContextLength(ctx, c.model)
		if ctx.Err() != nil {
			return 0, false
		}
		c.asked, c.reported = true, n
	}
	return c.reported, c.reported > 0
}

// Stream sends the request and reads the answer. A transient failure is
// retried while no text has been delivered; see retryStream.
func (c *localChat) Stream(ctx context.Context, messages []Message, onToken func(string)) error {
	// The service is told the window the prompt was sized to, and to stop
	// the answer at the reserve.
	b := c.budget(ctx)
	data, err := marshalBody(opChat, map[string]any{
		"model":    c.model,
		"messages": messages,
		"stream":   true,
		"think":    false,
		"options":  map[string]any{"num_ctx": b.Context, "num_predict": b.Answer, "temperature": chatTemperature},
	})
	if err != nil {
		return err
	}
	return retryStream(ctx, onToken, func(ctx context.Context, emit func(string)) error {
		return c.attempt(ctx, data, emit)
	})
}

// attempt is one request and its stream. The answer size budget is its own.
func (c *localChat) attempt(ctx context.Context, data []byte, onToken func(string)) error {
	resp, err := sendOnce(ctx, c.l.http, opChat, http.MethodPost, c.l.base+"/api/chat", "", data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// The response is one JSON object per line.
	r := bufio.NewReaderSize(capStream(resp.Body), 64<<10)
	var b budget
	for {
		line, err := readLine(r)
		if err != nil && !errors.Is(err, io.EOF) {
			// A line cut short by an error is not a line.
			return streamEnd(ctx, err)
		}
		if len(strings.TrimSpace(line)) > 0 {
			var ev struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				Done  bool   `json:"done"`
				Error string `json:"error"`
			}
			if json.Unmarshal([]byte(line), &ev) != nil {
				return malformed(opChat, "the backend sent a line that is not valid JSON")
			}
			if ev.Error != "" {
				return permanent(opChat, errors.New(errorMessage([]byte(line))))
			}
			if berr := b.emit(ev.Message.Content, onToken); berr != nil {
				return berr
			}
			if ev.Done {
				return nil
			}
		}
		if err != nil {
			return streamEnd(ctx, err)
		}
	}
}

// Embedder returns an embedder that uses model.
func (l *Local) Embedder(model string) *LocalEmbedder { return &LocalEmbedder{l: l, model: model} }

// LocalEmbedder computes embeddings with the local service.
type LocalEmbedder struct {
	l     *Local
	model string
}

func (e *LocalEmbedder) Model() string   { return e.model }
func (e *LocalEmbedder) Backend() string { return LocalEmbedBackend }
func (e *LocalEmbedder) Address() string { return e.l.base }

func (e *LocalEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	resp, err := postJSON(ctx, e.l.http, opEmbeddings, http.MethodPost, e.l.base+"/api/embed", "", map[string]any{
		"model": e.model,
		"input": texts,
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := decodeJSON(resp.Body, &body); err != nil {
		return nil, permanent(opEmbeddings, err)
	}
	if len(body.Embeddings) != len(texts) {
		return nil, permanent(opEmbeddings, fmt.Errorf("the backend returned %d embeddings for %d texts", len(body.Embeddings), len(texts)))
	}
	return body.Embeddings, nil
}

// LocalEmbedBackend is the backend identity an embedder of the local model
// service reports: what the index records beside the model.
const LocalEmbedBackend = "local"
