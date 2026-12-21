package doctor

import (
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

// overrideBench configures two workspaces: default, which is active and sets
// nothing, and legal, which holds the given overrides. The global settings
// are keyword search with a local chat model.
func overrideBench(t *testing.T, srv *llmtest.Server, search *config.SearchOverride, fn func(*config.Config)) (*bench, string) {
	t.Helper()
	b := newBench(t)
	legal := filepath.Join(b.base, "home", "legal")
	b.write(legal, "contract.md", "# Contract\n\nThe parties agree on a termination notice of ninety days.\n")
	b.configure(func(c *config.Config) {
		localChat(srv)(c)
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "legal", Folder: legal, Search: search})
		if fn != nil {
			fn(c)
		}
	})
	return b, legal
}

func floorOf(v float64) *float64 { return &v }

// Task 1.2: the doctor examines the workspace's effective settings, however
// the workspace is chosen, and the global ones for a folder given for the
// run.
func TestWorkspaceOverrideIsExamined(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"),
		llmtest.EmbedModel("mxbai-embed-large:latest"))
	defer srv.Close()
	override := &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "mxbai-embed-large", MinCosine: floorOf(0.3)}
	const keyword = "keyword search is configured"
	const overridden = "relevance floor 0.3 for mxbai-embed-large, the configured model: set by search.min_cosine"

	b, legal := overrideBench(t, srv, override, nil)
	// The active workspace sets nothing: the global settings.
	r := b.run()
	want(t, r, CheckEmbedding, Skip, keyword, "")
	want(t, r, CheckFolder, OK, b.notes, "")

	// Named by the option.
	opts := b.options()
	opts.Workspace = "LEGAL"
	r = Run(t.Context(), opts)
	want(t, r, CheckEmbedding, OK, overridden, "")
	want(t, r, CheckFolder, OK, legal, "")
	want(t, r, CheckWorkspaces, OK, "legal is examined", "")

	// Named by the variable.
	b.environ["IDXR_WORKSPACE"] = "legal"
	r = b.run()
	want(t, r, CheckEmbedding, OK, overridden, "")
	want(t, r, CheckFolder, OK, legal, "")
	// A variable wins over the workspace's own value.
	b.environ["IDXR_SEARCH"] = "keyword"
	want(t, b.run(), CheckEmbedding, Skip, keyword, "")
	delete(b.environ, "IDXR_SEARCH")
	b.environ["IDXR_MIN_COSINE"] = "0.45"
	want(t, b.run(), CheckEmbedding, OK, "relevance floor 0.45 for mxbai-embed-large", "")
	delete(b.environ, "IDXR_MIN_COSINE")

	// A folder for the run is not a workspace: the global settings, also
	// with a workspace named and also for that workspace's own folder.
	b.environ["IDXR_FOLDER"] = legal
	r = b.run()
	want(t, r, CheckEmbedding, Skip, keyword, "")
	want(t, r, CheckFolder, OK, legal, "")
	delete(b.environ, "IDXR_FOLDER")
	b.folder = legal
	r = b.run()
	want(t, r, CheckEmbedding, Skip, keyword, "")
	want(t, r, CheckFolder, OK, legal, "")
	b.folder = ""
	delete(b.environ, "IDXR_WORKSPACE")

	// A name the file does not hold fails the folder check, and the other
	// checks run on the global settings.
	opts = b.options()
	opts.Workspace = "nowhere"
	r = Run(t.Context(), opts)
	want(t, r, CheckFolder, Fail, "there is no workspace named", "idxr workspace list")
	want(t, r, CheckEmbedding, Skip, keyword, "")

	// The active workspace's overrides apply without a name.
	b, legal = overrideBench(t, srv, override, func(c *config.Config) { c.Active = "legal" })
	r = b.run()
	want(t, r, CheckEmbedding, OK, overridden, "")
	want(t, r, CheckFolder, OK, legal, "")
	opts = b.options()
	opts.Workspace = config.DefaultWorkspace
	want(t, Run(t.Context(), opts), CheckEmbedding, Skip, keyword, "")
}

// Task 1.2: the egress settings examined are the workspace's. A workspace
// that turns remote embeddings on was not confirmed, so the endpoint is not
// contacted for it; a workspace that turns them off has nothing to confirm.
func TestWorkspaceOverrideEgressIsExamined(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	remote := llmtest.NewServer(llmtest.EmbedModel("embed-test"))
	defer remote.Close()

	b, _ := overrideBench(t, srv,
		&config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"},
		func(c *config.Config) { c.Remote.URL = remote.URL + "/v1" })
	b.environ["IDXR_API_KEY"] = "sk-test"
	want(t, b.run(), CheckEmbedding, Skip, "keyword search is configured", "")
	opts := b.options()
	opts.Workspace = "legal"
	c := get(t, Run(t.Context(), opts), CheckEmbedding)
	if c.Status == OK || !strings.Contains(c.Detail, "has not been confirmed in the setup screen for this folder; the endpoint was not contacted") {
		t.Fatalf("an unconfirmed remote workspace: %s %q", c.Status, c.Detail)
	}

	// The reverse: the global settings embed remotely and the workspace
	// searches by keyword.
	b, _ = overrideBench(t, srv, &config.SearchOverride{Mode: config.SearchKeyword}, func(c *config.Config) {
		c.Remote.URL = remote.URL + "/v1"
		c.Search.Mode, c.Search.EmbeddingBackend, c.Search.RemoteEmbeddingModel = config.SearchHybrid, config.EmbedRemote, "embed-test"
	})
	b.environ["IDXR_API_KEY"] = "sk-test"
	c = get(t, b.run(), CheckEmbedding)
	if !strings.Contains(c.Detail, "has not been confirmed") {
		t.Fatalf("the plain workspace under remote settings: %s %q", c.Status, c.Detail)
	}
	opts = b.options()
	opts.Workspace = "legal"
	want(t, Run(t.Context(), opts), CheckEmbedding, Skip, "keyword search is configured", "")
}
