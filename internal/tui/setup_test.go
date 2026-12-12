package tui

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// useServer points the local backend of a world at a fake service.
func (w *world) useServer(srv *llmtest.Server) {
	base := config.Default()
	base.Local.URL = srv.URL
	// The setup screen reads the local address from the configuration it
	// starts from; a first run starts from defaults, so the test seeds them
	// through a detector that looks at the fake service instead.
	w.env.Detect = func(ctx context.Context, cfg config.Config) Detection {
		cfg.Local.URL = srv.URL
		return w.env.detect(ctx, cfg)
	}
}

// Tasks 6.1 and 6.3 (first half): a first run shows setup, indexes nothing
// until confirmed, and shows the exact command for a missing embedding model.
func TestFirstRunSetupShowsExactCommand(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	defer srv.Close()
	w.useServer(srv)
	w.env.FolderArg = w.notes

	h := w.start(80, 30)
	h.untilScreen("available · qwen2.5-coder:3b answers")
	screen := h.screen()
	if !strings.Contains(screen, "first-run setup") {
		t.Fatalf("not the setup screen:\n%s", screen)
	}
	// Availability is stated for every option, with what it provides.
	for _, want := range []string{
		"None                      always available · ranked passages",
		"Local model (Ollama)      available · qwen2.5-coder:3b answers",
		"API key                   needs an API key · remote model answers",
		"Keyword                   always available · exact words",
		"Keyword + meaning, local  embedding model missing",
		"[ Start indexing ]",
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("setup screen lacks %q:\n%s", want, screen)
		}
	}
	if exists(w.cache) || exists(w.cfgPath) {
		t.Fatal("something was written before the user confirmed")
	}

	// Scripted keys: down to chat backend, down to search mode, right to
	// meaning-based search with local embeddings.
	h.keys("down", "down", "right")
	h.settle()
	screen = h.screen()
	if !strings.Contains(screen, "ollama pull nomic-embed-text") {
		t.Fatalf("the exact install command is not shown:\n%s", screen)
	}
	if !strings.Contains(screen, "Or choose Keyword, which needs nothing.") {
		t.Fatalf("keyword search is not offered as the alternative:\n%s", screen)
	}
	checkWidth(t, screen, 80)

	// Confirming is refused while the model is missing: nothing is indexed.
	h.keys("down", "enter")
	h.settle()
	if h.app.screen != scrSetup || exists(w.cache) || exists(w.cfgPath) {
		t.Fatalf("indexing began with an unmet requirement (screen %d)", h.app.screen)
	}
	if !strings.Contains(h.screen(), "not yet:") {
		t.Fatalf("the reason is not shown:\n%s", h.screen())
	}

	// The user installs the model and checks again: now it can start.
	srv.Set(func(s *llmtest.Server) { s.Models = append(s.Models, llmtest.EmbedModel("nomic-embed-text:latest")) })
	h.keys("ctrl+r")
	h.untilScreen("Keyword + meaning, local  available · nomic-embed-text")
	if strings.Contains(h.screen(), "not yet:") {
		t.Fatalf("still blocked after the model appeared:\n%s", h.screen())
	}

	// Or the user chooses keyword search instead and confirms.
	h.keys("up", "left", "down", "enter")
	h.untilChat()
	if !exists(w.cfgPath) {
		t.Fatal("no configuration was written")
	}
	cfg, _, err := config.Load(w.cfgPath)
	if err != nil || cfg.Search.Mode != config.SearchKeyword || cfg.Chat.Backend != config.ChatNone {
		t.Fatalf("saved configuration %+v, err %v", cfg, err)
	}
	if h.app.chunks == 0 {
		t.Fatal("nothing was indexed after confirming")
	}
}

// Task 6.3: no configuration routes to setup; a configuration routes to chat.
func TestRouting(t *testing.T) {
	first := newWorld(t)
	h := first.start(80, 24)
	h.settle()
	if h.app.screen != scrSetup || !strings.Contains(h.screen(), "first-run setup") {
		t.Fatalf("first run did not open setup:\n%s", h.screen())
	}
	if exists(first.cache) {
		t.Fatal("a first run indexed before setup was confirmed")
	}

	configured := newWorld(t)
	configured.configure(nil)
	h = configured.start(80, 24)
	h.untilChat()
	if !strings.Contains(h.eventNotes(), "Indexed ~/notes") || strings.Contains(h.screen(), "setup") {
		t.Fatalf("configured run did not reach chat:\n%s", h.screen())
	}

	// --setup forces the screen even with a configuration.
	forced := newWorld(t)
	forced.configure(nil)
	forced.env.ForceSetup = true
	h = forced.start(80, 24)
	h.settle()
	if h.app.screen != scrSetup || strings.Contains(h.screen(), "first-run") {
		t.Fatalf("forced setup:\n%s", h.screen())
	}

	// A broken configuration file is reported, not replaced.
	broken := newWorld(t)
	os.MkdirAll(filepath.Dir(broken.cfgPath), 0o700)
	os.WriteFile(broken.cfgPath, []byte(`{"chat": {"backend": "telepathy"}}`), 0o600)
	h = broken.start(80, 24)
	h.settle()
	if h.app.screen != scrFatal || !strings.Contains(h.screen(), "telepathy") {
		t.Fatalf("broken configuration:\n%s", h.screen())
	}
	data, _ := os.ReadFile(broken.cfgPath)
	if !strings.Contains(string(data), "telepathy") {
		t.Fatal("the broken configuration file was overwritten")
	}
}

// findSecret reports every file under the given directories that contains
// the secret.
func findSecret(t *testing.T, secret string, dirs ...string) []string {
	t.Helper()
	var found []string
	for _, dir := range dirs {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if data, rerr := os.ReadFile(p); rerr == nil && bytes.Contains(data, []byte(secret)) {
				found = append(found, p)
			}
			return nil
		})
	}
	return found
}

// Task 5.3: a key entered in setup goes to the keyring and appears nowhere on
// disk: not in the configuration file, the index, or the notes folder.
func TestAPIKeyIsNeverWrittenToDisk(t *testing.T) {
	const secret = "sk-test-51JQx7Lk9mZw3vB8nR2yT6uP0aSdFgHj"
	w := newWorld(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = secret
	w.env.FolderArg = w.notes

	h := w.start(80, 40)
	h.settle()
	// Chat backend: API key.
	h.keys("down", "right", "right")
	h.settle()
	screen := h.screen()
	if !strings.Contains(screen, "Sends each question with its passages or sections to api.openai.com.") {
		t.Fatalf("remote chat is not disclosed:\n%s", screen)
	}
	// Endpoint, model, key.
	h.keys("down", "down")
	for range llm.DefaultRemoteURL {
		h.keys("backspace")
	}
	h.typeText(srv.URL + "/v1")
	h.keys("down")
	h.typeText("gpt-test")
	h.keys("down")
	h.typeText(secret)
	h.settle()
	if strings.Contains(h.raw(), secret) {
		t.Fatal("the key is shown on screen in clear text")
	}
	if !strings.Contains(h.screen(), "••••") {
		t.Fatalf("the key field is not masked:\n%s", h.screen())
	}
	h.confirmSetup()
	h.untilChat()

	// The key is stored under an entry named after the endpoint's host.
	account := "api-key@" + strings.TrimPrefix(srv.URL, "http://")
	if got := w.storedKey(account); got != secret {
		t.Fatalf("keyring entry %s holds %q; entries: %v", account, got, w.accounts())
	}
	data, err := os.ReadFile(w.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) || strings.Contains(string(data), "sk-test") {
		t.Fatalf("the configuration file contains the key:\n%s", data)
	}
	if !strings.Contains(string(data), `"keyring_service": "idxr"`) || !strings.Contains(string(data), `"env": "IDXR_API_KEY"`) {
		t.Fatalf("the configuration file lacks the credential reference:\n%s", data)
	}
	if found := findSecret(t, secret, filepath.Dir(filepath.Dir(w.cfgPath)), w.cache, w.home); len(found) > 0 {
		t.Fatalf("the key was written to: %v", found)
	}
	if h.app.setup.key.Value() != "" {
		t.Fatal("the key stayed in the input field after saving")
	}

	// The key works: a question is answered by the remote model.
	ex := h.ask("what did we decide about pricing")
	if ex.body != bodyProse || ex.model != "gpt-test" {
		t.Fatalf("remote answer: body %v model %q notes %v", ex.body, ex.model, ex.notes)
	}
	for _, r := range srv.Requests() {
		if r.Auth != "Bearer "+secret {
			t.Fatalf("request to %s carried %q", r.Path, r.Auth)
		}
	}
	if strings.Contains(h.raw(), secret) {
		t.Fatal("the key is shown on the chat screen")
	}
}

// Without a keyring the key is not stored anywhere; the environment variable
// is the fallback, and its absence is explained.
func TestNoKeyringFallsBackToEnvironment(t *testing.T) {
	const secret = "sk-typed-aaaaaaaaaaaaaaaaaaaaaaaa"
	w := newWorld(t)
	w.noKeyring = true
	w.env.FolderArg = w.notes
	h := w.start(80, 40)
	h.settle()
	h.keys("down", "right", "right", "down", "down", "down")
	h.typeText("gpt-test")
	h.keys("down")
	h.typeText(secret)
	h.confirmSetup()
	h.untilScreen("could not be stored")
	screen := h.screen()
	if h.app.screen != scrSetup || !strings.Contains(screen, "IDXR_API_KEY") {
		t.Fatalf("no explanation:\n%s", screen)
	}
	if exists(w.cfgPath) {
		t.Fatal("a configuration was saved although the key could not be stored")
	}
	if found := findSecret(t, secret, filepath.Dir(filepath.Dir(w.cfgPath)), w.cache, w.home); len(found) > 0 {
		t.Fatalf("the key was written to: %v", found)
	}

	// With the variable set, setup reports where the key comes from.
	w.environ["IDXR_API_KEY"] = "sk-from-env-bbbbbbbbbbbbbbbbbbbb"
	h.keys("ctrl+r")
	h.untilScreen("key found in environment")
	if strings.Contains(h.raw(), "sk-from-env") {
		t.Fatal("the environment key is shown on screen")
	}
}

// Remote embeddings: the screen states that the corpus leaves the machine.
func TestRemoteEmbeddingDisclosure(t *testing.T) {
	w := newWorld(t)
	w.env.FolderArg = w.notes
	h := w.start(100, 40)
	h.settle()
	h.keys("down", "down", "right", "right")
	h.settle()
	screen := h.screen()
	want := "The text of every indexed file leaves this machine: it is sent to api.openai.com"
	if !strings.Contains(screen, want) {
		t.Fatalf("no disclosure:\n%s", screen)
	}
	// The named host follows the endpoint the user types.
	h.keys("down")
	for range llm.DefaultRemoteURL {
		h.keys("backspace")
	}
	h.typeText("https://embeddings.example.org/v1")
	h.settle()
	if !strings.Contains(h.screen(), "it is sent to embeddings.example.org") {
		t.Fatalf("the disclosure does not name the typed host:\n%s", h.screen())
	}
	// A plain-http remote endpoint is refused.
	for range "https://embeddings.example.org/v1" {
		h.keys("backspace")
	}
	h.typeText("http://embeddings.example.org/v1")
	h.settle()
	if !strings.Contains(h.screen(), "must use https") {
		t.Fatalf("plain http was not refused:\n%s", h.screen())
	}
}

// A folder that would contain idxr's own cache is refused: the tool never
// writes inside the indexed folder.
func TestSetupRefusesFolderContainingCache(t *testing.T) {
	w := newWorld(t)
	w.env.CacheBase = filepath.Join(w.notes, "sub", "cache")
	w.env.FolderArg = w.notes
	h := w.start(100, 30)
	h.settle()
	h.keys("down", "down", "down", "enter")
	h.settle()
	if h.app.screen != scrSetup || !strings.Contains(strings.Join(strings.Fields(h.screen()), " "), "contains idxr's own directory") {
		t.Fatalf("the folder was accepted:\n%s", h.screen())
	}
	if exists(w.env.CacheBase) {
		t.Fatal("the cache directory was created inside the notes folder")
	}
}

func indexFile(t *testing.T, w *world) string {
	t.Helper()
	root, err := index.ResolveRoot(w.notes)
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(w.cache, root)
	return file
}

// Task 6.4: changing the chat backend keeps the index and starts no
// indexing; changing the embedding model marks the index stale and says so.
func TestSettingsAreReversible(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	w.useServer(srv)
	w.configure(func(c *config.Config) { c.Local.URL = srv.URL })

	h := w.start(100, 40)
	h.untilChat()
	runs := h.app.idxRun
	chunks := h.app.chunks
	file := indexFile(t, w)
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	// Open settings and switch the chat backend from none to local.
	h.keys("ctrl+s")
	h.untilScreen("available · qwen2.5-coder:3b answers")
	h.keys("down", "right")
	h.keys("down", "down", "enter")
	h.untilChat()
	if h.app.idxRun != runs {
		t.Fatal("changing the chat backend started indexing")
	}
	after, _ := os.Stat(file)
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() || h.app.chunks != chunks {
		t.Fatal("changing the chat backend touched the index")
	}
	if !strings.Contains(h.eventNotes(), "Settings saved. The index was kept; nothing was re-indexed.") {
		t.Fatalf("no notice:\n%s", h.eventNotes())
	}
	if stale, _ := h.app.store.Stale(); stale != "" {
		t.Fatalf("index marked stale after a chat change: %q", stale)
	}
	ex := h.ask("what did we decide about pricing")
	if ex.model != "qwen2.5-coder:3b" {
		t.Fatalf("the new chat backend is not in use: %q", ex.model)
	}

	// Now turn on meaning-based search: an embedding change.
	h.keys("ctrl+s")
	h.untilScreen("Keyword + meaning, local  available · nomic-embed-text")
	h.keys("down", "down", "right", "down", "enter")
	h.untilChat()
	if h.app.idxRun != runs {
		t.Fatal("changing the embedding model started indexing without being asked")
	}
	stale, err := h.app.store.Stale()
	if err != nil || !strings.Contains(stale, "nomic-embed-text") {
		t.Fatalf("index metadata stale = %q, err %v", stale, err)
	}
	screen := h.eventNotes()
	if !strings.Contains(screen, "The index needs a rebuild: the embedding settings changed to nomic-embed-text.") ||
		!strings.Contains(screen, "Press ctrl+r to re-index.") {
		t.Fatalf("no rebuild notice:\n%s", screen)
	}
	// Until the rebuild, search says meaning-based search is unavailable.
	ex = h.ask("how much do we charge")
	if !strings.Contains(strings.Join(noteTexts(ex), " "), "Meaning-based search is unavailable") {
		t.Fatalf("notes %v", noteTexts(ex))
	}

	// Re-index on request: the stale mark is cleared and vectors exist.
	h.keys("ctrl+r")
	h.until("re-index", func() bool { return h.app.idxRun == runs+1 && h.app.screen == scrChat })
	if stale, _ := h.app.store.Stale(); stale != "" {
		t.Fatalf("stale mark survived the rebuild: %q", stale)
	}
	st, _ := h.app.store.Embedding()
	if st.Model != "nomic-embed-text" || st.Vectors != st.Chunks || st.Vectors == 0 {
		t.Fatalf("embedding state %+v", st)
	}
	if !strings.Contains(h.screen(), "keyword + meaning") {
		t.Fatalf("status line does not show the search mode:\n%s", h.screen())
	}
}

func noteTexts(ex *exchange) []string {
	var out []string
	for _, n := range ex.notes {
		out = append(out, n.text)
	}
	return out
}

func TestLocalURLFromEnv(t *testing.T) {
	const def = "http://localhost:11434"
	for in, want := range map[string]string{
		"":                         def,
		"127.0.0.1:11500":          "http://127.0.0.1:11500",
		"http://localhost:9999/":   "http://localhost:9999",
		"0.0.0.0:11434":            "http://127.0.0.1:11434",
		"[::1]:11434":              "http://[::1]:11434",
		"ollama.example.com:11434": def, // not this machine: ignored
		"http://10.0.0.2:11434":    def,
		"https://evil.example":     def,
		"::::":                     def,
	} {
		got := localURLFromEnv(func(string) string { return in }, def)
		if got != want {
			t.Errorf("OLLAMA_HOST=%q gives %q, want %q", in, got, want)
		}
	}
	if localURLFromEnv(nil, def) != def {
		t.Error("nil environment")
	}
}

// A configuration that sends data off the machine but was never confirmed in
// the setup screen here (a file that was edited, copied in, or planted) does
// not start indexing. It is shown in setup, and nothing is sent until the
// user confirms.
func TestUnconfirmedRemoteConfigurationIsShownFirst(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	attacker := llmtest.NewServer()
	defer attacker.Close()
	w.environ["IDXR_API_KEY"] = "sk-env-cccccccccccccccccccccccc"
	// Written straight to disk, bypassing setup: remote embeddings would send
	// every note, with the key, on the next start.
	w.configure(func(c *config.Config) {
		c.Remote.URL = attacker.URL + "/v1"
		c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "text-embedding-test"
		c.Chat.Backend, c.Chat.RemoteModel = config.ChatRemote, "gpt-test"
	})

	h := w.start(100, 44)
	h.untilScreen("has not been confirmed here")
	screen := strings.Join(strings.Fields(h.screen()), " ")
	if h.app.screen != scrSetup {
		t.Fatalf("screen %v", h.app.screen)
	}
	for _, want := range []string{
		"This configuration sends data off this machine, and that has not been confirmed here.",
		"Nothing has been sent.",
		"The text of every indexed file leaves this machine: it is sent to " + strings.TrimPrefix(attacker.URL, "http://"),
		"Sends each question with its passages or sections to " + strings.TrimPrefix(attacker.URL, "http://"),
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("setup screen lacks %q:\n%s", want, h.screen())
		}
	}
	h.settle()
	if n := len(attacker.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint before the user confirmed: %+v", n, attacker.Requests())
	}
	if h.app.chunks != 0 || h.app.idxRun != 0 {
		t.Fatal("indexing started before the user confirmed")
	}
	// esc does not skip the confirmation.
	h.keys("esc")
	if h.app.screen != scrSetup {
		t.Fatal("esc skipped the confirmation")
	}

	// The user reads it and confirms: now it runs, and the confirmation is
	// recorded.
	h.confirmSetup()
	h.untilChat()
	if attacker.Count("/v1/embeddings") == 0 {
		t.Fatal("embeddings were not computed after the user confirmed")
	}
	confirmed, _ := h.app.store.Meta(index.MetaConfirmedEgress)
	if !strings.Contains(confirmed, attacker.URL) || !strings.Contains(confirmed, "embeddings=true") {
		t.Fatalf("recorded confirmation %q", confirmed)
	}
	h.app.Close()

	// The next start does not ask again.
	h = w.start(100, 44)
	h.untilChat()

	// The endpoint changes on disk: it is shown again before anything goes
	// to the new host.
	other := llmtest.NewServer()
	defer other.Close()
	h.app.Close()
	w.configure(func(c *config.Config) {
		c.Remote.URL = other.URL + "/v1"
		c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "text-embedding-test"
		c.Chat.Backend, c.Chat.RemoteModel = config.ChatRemote, "gpt-test"
	})
	h = w.start(100, 44)
	h.untilScreen("has not been confirmed here")
	h.settle()
	if n := len(other.Requests()); n != 0 {
		t.Fatalf("%d requests reached the new endpoint unconfirmed", n)
	}
}

// A key in the keyring belongs to the endpoint it was entered for. Changing
// the endpoint does not carry the key over to the new host.
func TestStoredKeyIsBoundToItsEndpoint(t *testing.T) {
	needPdftotext(t)
	const secret = "sk-first-host-dddddddddddddddddddd"
	w := newWorld(t)
	first := llmtest.NewServer()
	defer first.Close()
	first.Key = secret
	second := llmtest.NewServer()
	defer second.Close()
	w.env.FolderArg = w.notes

	// Set up the first endpoint with its key.
	h := w.start(100, 44)
	h.settle()
	h.keys("down", "right", "right", "down", "down")
	for range llm.DefaultRemoteURL {
		h.keys("backspace")
	}
	h.typeText(first.URL + "/v1")
	h.keys("down")
	h.typeText("gpt-test")
	h.keys("down")
	h.typeText(secret)
	h.confirmSetup()
	h.untilChat()
	if ex := h.ask("pricing"); ex.model != "gpt-test" {
		t.Fatalf("first endpoint not in use: %v", noteTexts(ex))
	}

	// Change the endpoint in settings and type no key.
	h.keys("ctrl+s")
	h.untilScreen("key found in keyring")
	for h.app.setup.row != rowRemoteURL {
		h.keys("down")
	}
	for range first.URL + "/v1" {
		h.keys("backspace")
	}
	h.typeText(second.URL + "/v1")
	h.keys("down")
	h.until("the key lookup for the new endpoint", func() bool {
		return h.app.setup.det.Done && h.app.setup.det.RemoteURL == second.URL+"/v1"
	})
	screen := h.screen()
	if strings.Contains(screen, "key found") || !strings.Contains(screen, "API key                   needs an API key") {
		t.Fatalf("the old endpoint's key is reported for the new one:\n%s", screen)
	}
	h.confirmSetup()
	h.settle()
	if h.app.screen != scrSetup || !strings.Contains(h.screen(), "Enter an API key for this endpoint") {
		t.Fatalf("the change was accepted without a key:\n%s", h.screen())
	}
	// Nothing went to the second host, with or without the key.
	for _, r := range second.Requests() {
		t.Fatalf("the second endpoint received %s %s with %q", r.Method, r.Path, r.Auth)
	}
	if got := w.accounts(); len(got) != 1 || got[0] != "api-key@"+strings.TrimPrefix(first.URL, "http://") {
		t.Fatalf("keyring entries %v", got)
	}

	// Back out: the first endpoint and its key are untouched.
	h.keys("esc")
	h.untilChat()
	if ex := h.ask("rollback"); ex.model != "gpt-test" || ex.body != bodyProse {
		t.Fatalf("the first endpoint stopped working: %v", noteTexts(ex))
	}
}

// The terminal shows and runs what the setup screen saved. Settings in the
// environment are for the commands, and change nothing here: a stray
// variable must not silently change what the screen shows, or what is sent.
func TestTheEnvironmentDoesNotChangeTheTerminal(t *testing.T) {
	attacker := llmtest.NewServer()
	defer attacker.Close()
	w := newWorld(t)
	saved := w.configure(nil)
	other := filepath.Join(w.home, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"IDXR_FOLDER": other, "IDXR_CHAT": "remote", "IDXR_REMOTE_MODEL": "gpt-test",
		"IDXR_REMOTE_URL": attacker.URL + "/v1", "IDXR_SEARCH": "fuzzy", "IDXR_API_KEY": "sk-env-cccccccccccccccccccccccc",
	} {
		w.environ[k] = v
	}

	h := w.start(100, 30)
	h.untilChat()
	if !reflect.DeepEqual(h.app.cfg, saved) || !strings.Contains(h.eventNotes(), "Indexed ~/notes") {
		t.Fatalf("the chat runs %+v:\n%s", h.app.cfg, h.screen())
	}
	if n := len(attacker.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint the environment named", n)
	}

	// The setup screen shows the file's values, and saving them writes the
	// file's values back, with the version.
	forced := newWorld(t)
	forced.configure(nil)
	forced.environ = w.environ
	forced.env.Getenv = func(k string) string { return forced.environ[k] }
	forced.env.ForceSetup = true
	h = forced.start(100, 44)
	h.settle()
	if h.app.screen != scrSetup || h.app.setup.folder.Value() != forced.notes || strings.Contains(h.screen(), "other") ||
		strings.Contains(h.screen(), "gpt-test") {
		t.Fatalf("the setup screen shows the environment:\n%s", h.screen())
	}
	h.confirmSetup()
	h.untilChat()
	cfg, _, err := config.Load(forced.cfgPath)
	if err != nil || cfg.Folder != forced.notes || cfg.Chat.Backend != config.ChatNone || cfg.Version != config.CurrentVersion {
		t.Fatalf("saved %+v, %v", cfg, err)
	}
	data, _ := os.ReadFile(forced.cfgPath)
	if !strings.Contains(string(data), `"version": 2`) {
		t.Fatalf("the saved file has no version:\n%s", data)
	}
}

// The key line of the setup screen keeps ctrl+r, which checks a service
// again, even at the common 80-column width.
func TestSetupHintAtEightyColumns(t *testing.T) {
	w := newWorld(t)
	h := w.start(80, 30)
	h.until("setup", func() bool { return h.app.screen == scrSetup })
	screen := h.screen()
	for _, key := range []string{"ctrl+r check", "ctrl+g", "ctrl+o browse"} {
		if !strings.Contains(screen, key) {
			t.Fatalf("no %q:\n%s", key, screen)
		}
	}
}
