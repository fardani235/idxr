package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"idxr/internal/config"
	"idxr/internal/egress"
)

// openConfirmed opens the world's folder with cfg, confirmed as the setup
// screen does.
func openConfirmed(t *testing.T, w *world, cfg config.Config, folder string) *Session {
	t.Helper()
	opts := w.options()
	opts.Config, opts.Confirmed, opts.Folder = &cfg, true, folder
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func remoteEmbeddings(c *config.Config) {
	c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedRemote
	c.Search.RemoteEmbeddingModel = "embed-test"
	c.Remote.URL = "https://api.example.com/v1"
}

func stateDir(w *world) string { return filepath.Join(w.base, "state", "idxr") }

// Task 2.1: a remote chat and remote embeddings each get a recorder, and a
// line carries the workspace and the endpoint.
func TestRemoteBackendsAreRecorded(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	cfg := w.configure(func(c *config.Config) { remote(c); remoteEmbeddings(c) })
	s := openConfirmed(t, w, cfg, "")
	if s.ChatRecorder() == nil || s.Indexer(nil).Recorder == nil {
		t.Fatal("a remote backend has no recorder")
	}
	if _, ok := s.Engine.Embedder.(recordedEmbedder); !ok {
		t.Fatal("the question embedding is not recorded")
	}
	s.ChatRecorder().Record(egress.KindChat, "gpt-test", 2, 100, "q")
	tl, err := egress.Last(stateDir(w))
	if err != nil || len(tl.Entries) != 1 {
		t.Fatalf("%+v %v", tl, err)
	}
	e := tl.Entries[0]
	if e.Workspace != config.DefaultWorkspace || e.Endpoint != "https://api.example.com/v1" || e.Model != "gpt-test" {
		t.Fatalf("%+v", e)
	}
	// The embedder still names the configured model, so the index and the
	// floor match it.
	if s.Engine.Embedder.Model() != "embed-test" || s.Engine.Embedder.Backend() != s.Embedder.Backend() {
		t.Fatal("the recorded embedder is not the configured one")
	}
}

// Task 2.1: a local chat with remote embeddings has no chat recorder: only
// the embedding lines are written.
func TestLocalChatRemoteEmbeddings(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	cfg := w.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen-test"
		remoteEmbeddings(c)
	})
	s := openConfirmed(t, w, cfg, "")
	if s.Chat == nil {
		t.Fatal("no local chat")
	}
	if s.ChatRecorder() != nil {
		t.Fatal("a local chat has a recorder")
	}
	if s.Indexer(nil).Recorder == nil {
		t.Fatal("remote embeddings have no recorder")
	}
}

// Task 2.2: both backends local, and a remote endpoint on this machine:
// nothing is recorded, and the egress confirmation is still required.
func TestNothingLocalIsRecorded(t *testing.T) {
	w := newWorld(t)
	local := w.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen-test"
		c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedLocal
	})
	s := openConfirmed(t, w, local, "")
	if s.ChatRecorder() != nil || s.Indexer(nil).Recorder != nil {
		t.Fatal("a local backend has a recorder")
	}
	if _, ok := s.Engine.Embedder.(recordedEmbedder); ok {
		t.Fatal("a local question embedding is recorded")
	}
	s.Close()

	for _, url := range []string{"http://127.0.0.1:9/v1", "http://localhost:9/v1", "https://[::1]:9/v1", "https://LOCALHOST/v1"} {
		cfg := w.configure(func(c *config.Config) { remote(c); remoteEmbeddings(c); c.Remote.URL = url })
		if cfg.EgressIdentity() == "" {
			t.Fatalf("%s: the confirmation is URL-based and still applies", url)
		}
		opts := w.options()
		opts.Config = &cfg
		if _, err := Open(opts); err == nil {
			t.Fatalf("%s: an unconfirmed loopback endpoint was accepted", url)
		}
		s := openConfirmed(t, w, cfg, "")
		if s.Chat == nil || s.Embedder == nil {
			t.Fatalf("%s: no clients: %+v", url, s.Notes)
		}
		if s.ChatRecorder() != nil || s.Indexer(nil).Recorder != nil {
			t.Fatalf("%s: a loopback endpoint has a recorder", url)
		}
	}
	if _, err := os.Stat(filepath.Join(stateDir(w), egress.FileName)); !os.IsNotExist(err) {
		t.Fatal("a log was written")
	}
}

// Task 2.1: a run with --folder on a folder that is not a workspace records
// no workspace name.
func TestFolderRunHasNoWorkspace(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	other := filepath.Join(w.base, "other")
	w.write(other, "a.md", "# A\n\ntext\n")
	cfg := w.configure(func(c *config.Config) { remote(c) })
	s := openConfirmed(t, w, cfg, other)
	s.ChatRecorder().Record(egress.KindChat, "gpt-test", 1, 1, "q")
	tl, err := egress.Last(stateDir(w))
	if err != nil || len(tl.Entries) != 1 || tl.Entries[0].Workspace != "" {
		t.Fatalf("%+v %v", tl, err)
	}
}

// Task 2.1: a run with --folder on a workspace's folder records that
// workspace.
func TestFolderRunOnWorkspaceRecordsIt(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	cfg := w.configure(func(c *config.Config) { remote(c) })
	s := openConfirmed(t, w, cfg, w.notes)
	s.ChatRecorder().Record(egress.KindChat, "gpt-test", 1, 1, "q")
	tl, err := egress.Last(stateDir(w))
	if err != nil || len(tl.Entries) != 1 || tl.Entries[0].Workspace != config.DefaultWorkspace {
		t.Fatalf("%+v %v", tl, err)
	}
}

// No state directory: no log, and no recorder to call.
func TestNoStateDirectory(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	t.Setenv("XDG_STATE_HOME", "relative")
	t.Setenv("HOME", "")
	cfg := w.configure(func(c *config.Config) { remote(c) })
	opts := w.options()
	opts.StateDir = ""
	opts.Config, opts.Confirmed = &cfg, true
	s, err := Open(opts)
	if err != nil {
		if StateDir("") == "" {
			t.Skip("Open needs a state directory for its folder check here")
		}
		t.Fatal(err)
	}
	defer s.Close()
	if StateDir("") == "" && s.ChatRecorder() != nil {
		t.Fatal("a recorder without a state directory")
	}
}

type fakeEmbedder struct{ calls int }

func (f *fakeEmbedder) Model() string   { return "m" }
func (f *fakeEmbedder) Backend() string { return "remote example" }
func (f *fakeEmbedder) Address() string { return "https://example" }
func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.calls++
	return make([][]float32, len(texts)), nil
}

type lines struct{ n, texts, tokens int }

func (l *lines) Record(kind, model string, passages, tokens int, question string) {
	if kind != egress.KindEmbed || question != "" || model != "m" {
		panic("unexpected line")
	}
	l.n, l.texts, l.tokens = l.n+1, passages, tokens
}

// The question embedding is one line, with no question hash, before the
// request.
func TestRecordedEmbedder(t *testing.T) {
	inner, rec := &fakeEmbedder{}, &lines{}
	e := recordedEmbedder{Embedder: inner, rec: rec}
	if _, err := e.Embed(context.Background(), []string{"what is the password"}); err != nil {
		t.Fatal(err)
	}
	if rec.n != 1 || rec.texts != 1 || rec.tokens <= 0 || inner.calls != 1 {
		t.Fatalf("%+v %d", rec, inner.calls)
	}
}
