// Package llmtest provides deterministic stand-ins for model backends: an
// embedding function that understands a few synonyms, and an HTTP server that
// speaks enough of the Ollama and OpenAI-compatible protocols for tests. It
// is imported only by tests.
package llmtest

import (
	"context"
	"errors"
	"hash/fnv"
	"strings"
	"sync"
	"unicode"
)

// Dims is the size of the vectors Embed produces.
const Dims = 256

// concepts maps words that mean the same thing onto one dimension, so a
// paraphrase lands near the passage it paraphrases without sharing a word.
var concepts = map[string]string{}

func init() {
	groups := map[string]string{
		"pricing": "pricing price prices priced cost costs charge charged billing billed tiers floor dollars pay pays money expensive minimum",
		"deploy":  "deploy deployment release rollout rollback redeploy ship production",
		"search":  "search retrieval ranking keyword embeddings fusion vector passages",
	}
	for concept, words := range groups {
		for _, w := range strings.Fields(words) {
			concepts[w] = concept
		}
	}
}

var skip = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a an and are as at be by do does for from how in is it much of on or our the this to was we what when which why with") {
		skip[w] = true
	}
}

// Embed is a bag-of-concepts embedding. Words in the same synonym group
// share a dimension that carries most of the weight; every other word adds a
// little on a hashed dimension.
func Embed(text string) []float32 {
	v := make([]float32, Dims)
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if skip[w] {
			continue
		}
		weight := float32(0.15)
		if c, ok := concepts[w]; ok {
			w, weight = "concept:"+c, 1
		}
		h := fnv.New32a()
		h.Write([]byte(w))
		v[h.Sum32()%Dims] += weight
	}
	return v
}

// Embedder is a fake embedding backend. It satisfies index.Embedder.
type Embedder struct {
	Name string // model name; default "fake-embed"
	Kind string // backend; default "fake"
	Addr string // address; default "http://fake.invalid"

	mu sync.Mutex
	// FailAfter makes every call after the first FailAfter calls fail. Zero
	// means never fail; a negative value fails every call.
	FailAfter int
	Calls     int
	Texts     int
}

func (e *Embedder) Model() string {
	if e.Name == "" {
		return "fake-embed"
	}
	return e.Name
}

func (e *Embedder) Backend() string {
	if e.Kind == "" {
		return "fake"
	}
	return e.Kind
}

func (e *Embedder) Address() string {
	if e.Addr == "" {
		return "http://fake.invalid"
	}
	return e.Addr
}

// Counts returns the calls and texts seen so far.
func (e *Embedder) Counts() (calls, texts int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Calls, e.Texts
}

func (e *Embedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.Calls++
	if e.FailAfter < 0 || (e.FailAfter > 0 && e.Calls > e.FailAfter) {
		return nil, errors.New("connection refused")
	}
	e.Texts += len(texts)
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = Embed(t)
	}
	return out, nil
}
