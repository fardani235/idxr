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
	"strings"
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

// Chat returns a Chat that answers with model.
func (l *Local) Chat(model string) Chat { return &localChat{l: l, model: model} }

type localChat struct {
	l     *Local
	model string
}

func (c *localChat) Model() string  { return c.model }
func (c *localChat) Origin() string { return "local" }

// Stream sends the request and reads the answer. A transient failure is
// retried while no text has been delivered; see retryStream.
func (c *localChat) Stream(ctx context.Context, messages []Message, onToken func(string)) error {
	data, err := marshalBody(opChat, map[string]any{
		"model":    c.model,
		"messages": messages,
		"stream":   true,
		"think":    false,
		"options":  map[string]any{"num_ctx": 8192, "temperature": chatTemperature},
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
func (e *LocalEmbedder) Backend() string { return "local" }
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
