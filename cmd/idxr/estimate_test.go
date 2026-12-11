package main

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// --- embedding-estimate 1.1: the price setting in the config command ---

func priceOf(t *testing.T, d *desk) float64 {
	t.Helper()
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Search.EmbeddingPricePerMillion
}

func TestConfigEmbedPrice(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.LocalModel, c.Chat.ContextTokens = config.ChatLocal, "llama3.2", 8192
		c.Search.Mode, c.Search.EmbeddingModel = config.SearchHybrid, "embed-x"
	})
	before, _, _ := config.Load(d.cfgPath)

	// The default is shown on the search row, in hybrid mode and in keyword
	// mode alike.
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "search         hybrid, tokenizer english, embeddings local, model embed-x, embedding price not set (0), re-ranking off, relevance floor automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--search", "keyword")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "search         keyword, tokenizer english, embedding price not set (0), re-ranking off, relevance floor automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--json")
	doc, _ := document(t, r.stdout)
	if got := doc["config"].(map[string]any)["search"].(map[string]any)["embedding_price_per_million"]; got != 0.0 {
		t.Fatalf("the default in the document: %v", got)
	}

	// The flag and the variable are shown and write nothing; the flag wins.
	r = d.run("config", "--embed-price", "0.02")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, ", embedding price $0.02 per million tokens, re-ranking off, relevance floor automatic (0)\n") || !strings.Contains(r.stdout, "overrides      --embed-price\n") {
		t.Fatalf("%s", r.stdout)
	}
	d.environ["IDXR_EMBED_PRICE"] = "0.13"
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if got := doc["config"].(map[string]any)["search"].(map[string]any)["embedding_price_per_million"]; got != 0.13 {
		t.Fatalf("from the variable: %v", got)
	}
	r = d.run("config", "--embed-price", "0.02")
	if !strings.Contains(r.stdout, "embedding price $0.02 per") || !strings.Contains(r.stdout, "overrides      --embed-price\n") {
		t.Fatalf("flag over variable: %s", r.stdout)
	}
	delete(d.environ, "IDXR_EMBED_PRICE")
	if got := priceOf(t, d); got != 0 {
		t.Fatalf("showing wrote the file: %v", got)
	}

	// config set writes it: the file holds the number, the next read uses
	// it, and the folder, the chat settings, and the embedding model are as
	// they were.
	for _, c := range []struct {
		text  string
		value float64
	}{{"0.02", 0.02}, {"0.13", 0.13}, {"2", 2}, {"0", 0}} {
		r = d.run("config", "set", "--embed-price", c.text)
		wantStatus(t, r, exitOK)
		if !strings.HasSuffix(r.stdout, "\nwritten\n") || r.stderr != "" {
			t.Fatalf("%q %q", r.stdout, r.stderr)
		}
		after, _, err := config.Load(d.cfgPath)
		want := before
		want.Search.EmbeddingPricePerMillion = c.value
		if err != nil || !reflect.DeepEqual(after, want) {
			t.Fatalf("%s: %v\n%+v\n%+v", c.text, err, after, want)
		}
		if raw := d.rawConfig(); raw["search"].(map[string]any)["embedding_price_per_million"] != c.value {
			t.Fatalf("the file holds %v", raw["search"])
		}
	}
	wantStatus(t, d.run("config", "set", "--embed-price", "0.02"), exitOK)
	r = d.run("config")
	if !strings.Contains(r.stdout, ", embedding price $0.02 per million tokens, re-ranking off, relevance floor automatic (0)\n") || strings.Contains(r.stdout, "overrides") {
		t.Fatalf("the next read: %s", r.stdout)
	}
	// A set of something else keeps the price.
	wantStatus(t, d.run("config", "set", "--chat", "none"), exitOK)
	if got := priceOf(t, d); got != 0.02 {
		t.Fatalf("another set changed the price: %v", got)
	}
	// The variable is written too, as every setting is.
	d.environ["IDXR_EMBED_PRICE"] = "0.5"
	wantStatus(t, d.run("config", "set"), exitOK)
	delete(d.environ, "IDXR_EMBED_PRICE")
	if got := priceOf(t, d); got != 0.5 {
		t.Fatalf("the variable was not written: %v", got)
	}

	// A value that is not a price is refused, the message names the setting
	// and where the value came from, and the file is as it was.
	saved := tree(t, d.base)
	for _, bad := range []string{"-0.02", "cheap", "NaN", "Inf", "-Inf", "1e999", "2e-2", "0x10", "$1", "1000000.5", "0,02",
		strings.Repeat("9", 400), "\x1b[2J9"} {
		for _, args := range [][]string{{"config", "--embed-price", bad}, {"config", "set", "--embed-price", bad}} {
			r = d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "search.embedding_price_per_million") || !strings.Contains(r.stderr, "--embed-price") {
				t.Fatalf("%q: %s", args, r.stderr)
			}
			if strings.ContainsRune(r.stderr+r.stdout, 0x1b) || len(r.stderr) > 400 {
				t.Fatalf("%q: the message is not clean or not short: %q", args, r.stderr)
			}
		}
		d.environ["IDXR_EMBED_PRICE"] = bad
		r = d.run("config", "set", "--json")
		delete(d.environ, "IDXR_EMBED_PRICE")
		wantStatus(t, r, exitFailure)
		doc, _ := document(t, r.stdout)
		problems := fmt.Sprint(doc["problems"])
		if doc["ok"] != false || doc["written"] != false || !strings.Contains(problems, "search.embedding_price_per_million") ||
			!strings.Contains(problems, "IDXR_EMBED_PRICE") {
			t.Fatalf("%q from the variable: %v", bad, doc)
		}
	}
	if after := tree(t, d.base); after != saved {
		t.Fatalf("a refused price wrote something:\n%s\n---\n%s", saved, after)
	}
	// An empty value is a mistake, not "unset": 0 unsets.
	for _, args := range [][]string{{"config", "--embed-price", ""}, {"config", "set", "--embed-price", "  "}, {"config", "--embed-price"}} {
		wantStatus(t, d.run(args...), exitUsage)
	}
	// The help names the flag and its variable.
	r = d.run("config", "--help")
	if !regexp.MustCompile(`--embed-price number\s+IDXR_EMBED_PRICE\s+US dollars per million`).MatchString(r.stderr) {
		t.Fatalf("help:\n%s", r.stderr)
	}
}

// A price in the file that is not usable stops the commands, and the message
// names the setting.
func TestBadPriceInTheFileStopsTheCommands(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	for _, value := range []string{"-1", `"0.02"`, "1e999", "5000000"} {
		d.writeConfig(fmt.Sprintf(`{"version": 1, "folder": %q, "search": {"embedding_price_per_million": %s}}`, d.notes, value))
		for _, args := range [][]string{{"index"}, {"ask", "anything"}, {"config"}, {"config", "set", "--embed-price", "0.02"}} {
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "embedding_price_per_million") {
				t.Fatalf("%s, %q: %s", value, args, r.stderr)
			}
		}
	}
}

// --- 3.2: the document ---

var embeddingKeys = []string{"cost_usd", "passages", "price_per_million", "remote", "seconds", "tokens"}

// embedding is the estimate of an index document, with its keys checked.
func embedding(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	e, ok := doc["embedding"].(map[string]any)
	if !ok {
		t.Fatalf("embedding is %v", doc["embedding"])
	}
	if got := mapKeys(e); got != strings.Join(embeddingKeys, " ") {
		t.Fatalf("embedding keys %s", got)
	}
	return e
}

func TestIndexDocumentCarriesTheEstimate(t *testing.T) {
	// Local embeddings, with a price set that does not apply.
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	d.configure(func(c *config.Config) {
		hybridLocal(srv)(c)
		c.Search.EmbeddingPricePerMillion = 0.02
	})
	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	e := embedding(t, doc)
	tokens, _ := e["tokens"].(float64)
	if e["passages"] != 2.0 || tokens < 2 || e["seconds"] != 0.0 || e["cost_usd"] != 0.0 || e["price_per_million"] != 0.0 || e["remote"] != false {
		t.Fatalf("local with a price: %v", e)
	}
	line := fmt.Sprintf("idxr: Embedding 2 passages: about %d tokens, time unknown, no cost.\n", int(tokens))
	if strings.Count(r.stderr, line) != 1 || strings.Count(r.stderr, "Embedding ") != 1 {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// Nothing to embed: null, and no line.
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, keys := document(t, r.stdout)
	if v, has := doc["embedding"]; !has || v != nil || !strings.Contains(r.stdout, `"embedding":null`) {
		t.Fatalf("embedding %v in keys %v", v, keys)
	}
	if strings.Contains(r.stderr, "Embedding ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	r = d.run("index")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "Embedding ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	// Remote embeddings with a price: the cost is the product, to six
	// decimal places.
	d = newDesk(t)
	remote := llmtest.NewServer(llmtest.EmbedModel("embed-test"))
	defer remote.Close()
	remote.Key = "sk-test-estimate"
	d.environ["IDXR_API_KEY"] = remote.Key
	// A price high enough for the cost of two short notes to show.
	cfg := d.configure(func(c *config.Config) {
		hybridRemote(remote)(c)
		c.Search.EmbeddingPricePerMillion = 1500
	})
	d.confirm(cfg)
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	e = embedding(t, doc)
	tokens, _ = e["tokens"].(float64)
	wantCost := math.Round(tokens*1500/1_000_000*1e6) / 1e6
	if e["passages"] != 2.0 || tokens < 2 || e["seconds"] != 0.0 || e["price_per_million"] != 1500.0 || e["remote"] != true ||
		e["cost_usd"] != wantCost || wantCost < 0.01 {
		t.Fatalf("remote with a price: %v, want the cost %v", e, wantCost)
	}
	// At most six decimals are written.
	if m := regexp.MustCompile(`"cost_usd":([0-9.]+)`).FindStringSubmatch(r.stdout); m == nil || len(m[1]) > len("0.123456")+3 {
		t.Fatalf("cost in %s", r.stdout)
	}
	line = fmt.Sprintf("idxr: Embedding 2 passages: about %d tokens, time unknown, about $%.2f.\n", int(tokens), tokens*1500/1_000_000)
	if strings.Count(r.stderr, line) != 1 {
		t.Fatalf("no %q in:\n%s", line, r.stderr)
	}
	if strings.Contains(r.stdout+r.stderr, remote.Key) {
		t.Fatal("the key is in the output")
	}

	// A new note, a real small price: the cost is less than the document's
	// six places hold, and is not written as 0, which would say "no cost".
	d.configure(func(c *config.Config) {
		hybridRemote(remote)(c)
		c.Search.EmbeddingPricePerMillion = 0.0001
	})
	d.write(d.notes, "extra.md", "# Extra\n\nA further note about bicycles and their maintenance schedule.\n")
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	e = embedding(t, doc)
	if e["passages"] != 1.0 || e["cost_usd"] != 0.000001 || e["price_per_million"] != 0.0001 || e["remote"] != true {
		t.Fatalf("a tiny cost: %v", e)
	}
	if !strings.Contains(r.stderr, ", less than $0.0001.\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// The second run with the model has a rate only if the first embedded
	// at least 8 passages; it did not, so the time is still unknown.
	if e["seconds"] != 0.0 {
		t.Fatalf("a time from a run too short to measure: %v", e)
	}

	// Remote without a price: remote, and no cost or price.
	d.configure(hybridRemote(remote))
	d.write(d.notes, "more.md", "# More\n\nAnother note, this one about the kettle and its descaling schedule.\n")
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	e = embedding(t, doc)
	if e["passages"] != 1.0 || e["cost_usd"] != 0.0 || e["price_per_million"] != 0.0 || e["remote"] != true {
		t.Fatalf("remote without a price: %v", e)
	}
	if !regexp.MustCompile(`idxr: Embedding 1 passage: about \d+ tokens, time unknown\.\n`).MatchString(r.stderr) || strings.Contains(r.stderr, "$") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

func TestEmbeddingEstimateOfAPlan(t *testing.T) {
	if embeddingEstimate(nil) != nil {
		t.Fatal("no plan is not null")
	}
	for _, c := range []struct {
		plan index.EmbedPlan
		want embeddingDocument
	}{
		{index.EmbedPlan{Passages: 1234, Tokens: 456789, Seconds: 130, CostUSD: 0.00913578, PricePerMillion: 0.02, Remote: true},
			embeddingDocument{Passages: 1234, Tokens: 456789, Seconds: 130, CostUSD: 0.009136, PricePerMillion: 0.02, Remote: true}},
		// A cost below the six places is the smallest they hold.
		{index.EmbedPlan{Passages: 1, Tokens: 20, CostUSD: 2e-9, PricePerMillion: 0.0001, Remote: true},
			embeddingDocument{Passages: 1, Tokens: 20, CostUSD: 0.000001, PricePerMillion: 0.0001, Remote: true}},
		// No price: nothing about a cost.
		{index.EmbedPlan{Passages: 5, Tokens: 100, Seconds: 2.5, Remote: true},
			embeddingDocument{Passages: 5, Tokens: 100, Seconds: 2.5, Remote: true}},
		// Whatever a plan holds, the cost can be written.
		{index.EmbedPlan{Passages: 5, Tokens: 100, CostUSD: 9.2e18, PricePerMillion: 1e6, Remote: true},
			embeddingDocument{Passages: 5, Tokens: 100, CostUSD: 9.2e18, PricePerMillion: 1e6, Remote: true}},
		// Local: the price is not repeated, whatever the plan holds.
		{index.EmbedPlan{Passages: 5, Tokens: 100, CostUSD: 3, PricePerMillion: 0.02},
			embeddingDocument{Passages: 5, Tokens: 100}},
	} {
		if got := embeddingEstimate(&c.plan); *got != c.want {
			t.Errorf("%+v:\n got %+v\nwant %+v", c.plan, *got, c.want)
		}
	}
}

// --- 3.1: the line ---

// lines runs events through the progress callback and returns what it wrote.
func progressOutput(quiet bool, events ...index.Progress) string {
	var stderr bytes.Buffer
	e := &cmdEnv{stderr: &stderr}
	report := e.progressLines(quiet)
	for _, p := range events {
		report(p)
	}
	return stderr.String()
}

func TestProgressLinesWriteTheEstimateOnce(t *testing.T) {
	defer func(d time.Duration) { progressEvery = d }(progressEvery)
	plan := &index.EmbedPlan{Passages: 64, Tokens: 1920}
	const sentence = "idxr: Embedding 64 passages: about 1,920 tokens, time unknown, no cost.\n"
	run := []index.Progress{
		{Phase: "files", Done: 0, Total: 3},
		{Phase: "files", Done: 3, Total: 3},
		{Phase: "embed", Done: 0, Total: 64, Plan: plan},
		{Phase: "embed", Done: 32, Total: 64, Plan: plan},
		{Phase: "embed", Done: 64, Total: 64, Plan: plan},
		{Phase: "maintain"},
	}

	// The usual pace: no progress line is due yet, and the estimate is
	// written all the same, although its event has Done 0.
	progressEvery = time.Hour
	for _, quiet := range []bool{false, true} {
		if got := progressOutput(quiet, run...); got != sentence {
			t.Fatalf("quiet %v:\n%s", quiet, got)
		}
	}
	// Every line is due: the estimate comes before the first "embedded"
	// line and is written once.
	progressEvery = 0
	got := progressOutput(false, run...)
	want := "idxr: read 3 of 3 files\n" + sentence + "idxr: embedded 32 of 64 passages\nidxr: embedded 64 of 64 passages\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	// Quiet keeps the estimate and drops the progress.
	if got := progressOutput(true, run...); got != sentence {
		t.Fatalf("quiet:\n%s", got)
	}
	// A consumer that first sees a later event still writes the estimate,
	// before the count of that event.
	got = progressOutput(false, run[3], run[4])
	if got != sentence+"idxr: embedded 32 of 64 passages\nidxr: embedded 64 of 64 passages\n" {
		t.Fatalf("from a later event:\n%s", got)
	}
	// No plan, no line: a run with nothing to embed, or another phase.
	for _, quiet := range []bool{false, true} {
		got := progressOutput(quiet, index.Progress{Phase: "embed", Done: 0, Total: 0},
			index.Progress{Phase: "files", Done: 0, Total: 3, Plan: plan})
		if got != "" {
			t.Fatalf("quiet %v:\n%s", quiet, got)
		}
	}
	// The callback is never nil: quiet does not remove it.
	if (&cmdEnv{stderr: &bytes.Buffer{}}).progressLines(true) == nil {
		t.Fatal("no callback when quiet")
	}
}

// A run whose first request starts at once writes the estimate before the
// first "embedded" line; --quiet keeps the estimate and no progress.
func TestIndexWritesTheEstimateBeforeItEmbeds(t *testing.T) {
	defer func(d time.Duration) { progressEvery = d }(progressEvery)
	progressEvery = 0

	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	d.configure(hybridLocal(srv))
	estimate := regexp.MustCompile(`(?m)^idxr: Embedding 2 passages: about \d+ tokens, time unknown, no cost\.$`)

	// The estimate is on standard error when the first embedding request
	// has not been made: the run is stopped at the event that carries it.
	ctx, cancel := context.WithCancel(context.Background())
	d.beforeIndex = func(_ *idxsession.Session, ix *index.Indexer) {
		report := ix.OnProgress
		ix.OnProgress = func(p index.Progress) {
			report(p)
			if p.Phase == "embed" && p.Plan != nil {
				cancel()
			}
		}
	}
	r := d.runWith(invocation{ctx: ctx}, "index", "--json")
	d.beforeIndex = nil
	if r.status != 130 || srv.Count("/api/embed") != 0 {
		t.Fatalf("status %d after %d embedding requests\n%s", r.status, srv.Count("/api/embed"), r.stderr)
	}
	if len(estimate.FindAllString(r.stderr, -1)) != 1 {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// The interrupted run still says what it set out to embed.
	doc, _ := document(t, r.stdout)
	if e := embedding(t, doc); doc["cancelled"] != true || e["passages"] != 2.0 {
		t.Fatalf("%v", doc)
	}

	// A whole run: the estimate, then the progress.
	r = d.run("index")
	wantStatus(t, r, exitOK)
	at := estimate.FindStringIndex(r.stderr)
	progress := strings.Index(r.stderr, "idxr: embedded 2 of 2 passages\n")
	if at == nil || progress < 0 || at[0] > progress || len(estimate.FindAllString(r.stderr, -1)) != 1 {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if srv.Count("/api/embed") == 0 {
		t.Fatal("nothing was embedded")
	}

	// --quiet: the estimate, and no progress.
	d2 := newDesk(t)
	d2.configure(hybridLocal(srv))
	r = d2.run("index", "--quiet")
	wantStatus(t, r, exitOK)
	if len(estimate.FindAllString(r.stderr, -1)) != 1 {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	for _, progress := range []string{"embedded 2 of 2", "read ", "indexing "} {
		if strings.Contains(r.stderr, progress) {
			t.Fatalf("--quiet wrote progress (%q):\n%s", progress, r.stderr)
		}
	}
	// With nothing to embed, there is no estimate.
	r = d2.run("index", "--quiet")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "Embedding ") || strings.Contains(r.stderr, "embedded ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

// ask brings the index up to date first, and estimates as index does.
func TestAskWritesTheEstimate(t *testing.T) {
	defer func(d time.Duration) { progressEvery = d }(progressEvery)
	progressEvery = 0
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	estimate := regexp.MustCompile(`(?m)^idxr: Embedding 2 passages: about \d+ tokens, time unknown, no cost\.$`)

	for _, quiet := range []bool{false, true} {
		d := newDesk(t)
		d.configure(hybridLocal(srv))
		args := []string{"ask", "what did we decide about pricing"}
		if quiet {
			args = []string{"ask", "--quiet", "what did we decide about pricing"}
		}
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		at := estimate.FindStringIndex(r.stderr)
		if at == nil || len(estimate.FindAllString(r.stderr, -1)) != 1 {
			t.Fatalf("quiet %v, standard error:\n%s", quiet, r.stderr)
		}
		progress := strings.Index(r.stderr, "idxr: embedded 2 of 2 passages\n")
		if quiet && progress >= 0 || !quiet && (progress < 0 || at[0] > progress) {
			t.Fatalf("quiet %v, standard error:\n%s", quiet, r.stderr)
		}
		// The estimate is on standard error only: the answer is the result.
		if strings.Contains(r.stdout, "Embedding ") {
			t.Fatalf("standard output:\n%s", r.stdout)
		}
		// The next question embeds nothing and estimates nothing.
		r = d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.Contains(r.stderr, "Embedding ") {
			t.Fatalf("quiet %v, a second estimate:\n%s", quiet, r.stderr)
		}
	}

	// With --no-index nothing is embedded and nothing is estimated.
	d := newDesk(t)
	d.configure(hybridLocal(srv))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	r := d.run("ask", "--no-index", "what did we decide about pricing")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "Embedding ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

// The second run with a model states a time, from the rate the first one
// recorded; a changed model has none until it has run.
func TestIndexEstimatesATimeFromTheRecordedRate(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"), llmtest.EmbedModel("other-embed"))
	defer srv.Close()
	d.configure(hybridLocal(srv))
	for i := 0; i < 10; i++ {
		d.write(d.notes, fmt.Sprintf("n%02d.md", i), fmt.Sprintf("# Note %d\n\nThis is note number %d with enough letters to pass the minimum text rule.\n", i, i))
	}
	r := d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if e := embedding(t, doc); e["passages"] != 12.0 || e["seconds"] != 0.0 {
		t.Fatalf("the first run: %v", e)
	}
	// Twelve passages were enough to record the pace.
	for i := 10; i < 15; i++ {
		d.write(d.notes, fmt.Sprintf("n%02d.md", i), fmt.Sprintf("# Note %d\n\nThis is note number %d with enough letters to pass the minimum text rule.\n", i, i))
	}
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	e := embedding(t, doc)
	if secs, _ := e["seconds"].(float64); e["passages"] != 5.0 || !(secs > 0) {
		t.Fatalf("the second run: %v", e)
	}
	if !regexp.MustCompile(`idxr: Embedding 5 passages: about \d+ tokens, about \d+[smhd]( \d+[smh])?, no cost\.\n`).MatchString(r.stderr) {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	// Another model: every passage again, and no time.
	d.configure(func(c *config.Config) {
		hybridLocal(srv)(c)
		c.Search.EmbeddingModel = "other-embed"
	})
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if e := embedding(t, doc); e["passages"] != 17.0 || e["seconds"] != 0.0 {
		t.Fatalf("after the model change: %v", e)
	}
	if !strings.Contains(r.stderr, "idxr: Embedding 17 passages: ") || !strings.Contains(r.stderr, ", time unknown, no cost.\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}
