package main

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

// --- conversation-aware-retrieval 1.2: the relevance floor in the config command ---

func floorOf(t *testing.T, d *desk) float64 {
	t.Helper()
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Search.MinCosine
}

func TestConfigMinCosine(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.LocalModel, c.Chat.ContextTokens = config.ChatLocal, "llama3.2", 8192
		c.Search.Mode, c.Search.EmbeddingModel = config.SearchHybrid, "embed-x"
		c.Search.Rerank, c.Search.EmbeddingPricePerMillion = config.RerankOn, 0.02
	})
	before, _, _ := config.Load(d.cfgPath)

	// The default is 0, shown as automatic, in the text and in the document.
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, ", re-ranking on, relevance floor automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--json")
	doc, _ := document(t, r.stdout)
	if got := doc["config"].(map[string]any)["search"].(map[string]any)["min_cosine"]; got != 0.0 {
		t.Fatalf("the default in the document: %v", got)
	}

	// The flag and the variable are shown and write nothing; the flag wins.
	r = d.run("config", "--min-cosine", "0.35")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, ", relevance floor 0.35\n") || !strings.Contains(r.stdout, "overrides      --min-cosine\n") {
		t.Fatalf("%s", r.stdout)
	}
	d.environ["IDXR_MIN_COSINE"] = "0.45"
	r = d.run("config")
	if wantStatus(t, r, exitOK); !strings.Contains(r.stdout, ", relevance floor 0.45\n") || !strings.Contains(r.stdout, "overrides      IDXR_MIN_COSINE\n") {
		t.Fatalf("from the variable: %s", r.stdout)
	}
	r = d.run("config", "--min-cosine", "0.35")
	if !strings.Contains(r.stdout, ", relevance floor 0.35\n") || !strings.Contains(r.stdout, "overrides      --min-cosine\n") {
		t.Fatalf("flag over variable: %s", r.stdout)
	}
	delete(d.environ, "IDXR_MIN_COSINE")
	if got := floorOf(t, d); got != 0 {
		t.Fatalf("showing wrote the file: %v", got)
	}

	// config set writes it: the file holds the number, and the folder, the
	// chat settings, and the other search settings are as they were.
	for _, c := range []struct {
		text  string
		value float64
	}{{"0.35", 0.35}, {"0.4", 0.4}, {"1", 1}, {"0", 0}} {
		r = d.run("config", "set", "--min-cosine", c.text)
		wantStatus(t, r, exitOK)
		if !strings.HasSuffix(r.stdout, "\nwritten\n") || r.stderr != "" {
			t.Fatalf("%q %q", r.stdout, r.stderr)
		}
		after, _, err := config.Load(d.cfgPath)
		want := before
		want.Search.MinCosine = c.value
		if err != nil || !reflect.DeepEqual(after, want) {
			t.Fatalf("%s: %v\n%+v\n%+v", c.text, err, after, want)
		}
		if raw := d.rawConfig(); raw["search"].(map[string]any)["min_cosine"] != c.value {
			t.Fatalf("the file holds %v", raw["search"])
		}
	}
	wantStatus(t, d.run("config", "set", "--min-cosine", "0.35"), exitOK)
	// A set of something else keeps the floor, and the variable is written
	// as every setting is.
	wantStatus(t, d.run("config", "set", "--rerank", "off"), exitOK)
	if got := floorOf(t, d); got != 0.35 {
		t.Fatalf("another set changed the floor: %v", got)
	}
	d.environ["IDXR_MIN_COSINE"] = "0.4"
	wantStatus(t, d.run("config", "set"), exitOK)
	delete(d.environ, "IDXR_MIN_COSINE")
	if got := floorOf(t, d); got != 0.4 {
		t.Fatalf("the variable was not written: %v", got)
	}

	// A value that is not a floor is refused, the message names the setting
	// and where the value came from, and the file is as it was. One that is
	// a number out of range names the range too.
	saved := tree(t, d.base)
	for _, bad := range []string{"-0.2", "1.5", "2", "high", "NaN", "Inf", "-Inf", "1e999", "3e-1", "0x1", "0,3", ".3",
		strings.Repeat("9", 400), "\x1b[2J0.3"} {
		outOfRange := bad == "-0.2" || bad == "1.5" || bad == "2"
		for _, args := range [][]string{{"config", "--min-cosine", bad}, {"config", "set", "--min-cosine", bad}} {
			r = d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "search.min_cosine") || !strings.Contains(r.stderr, "--min-cosine") {
				t.Fatalf("%q: %s", args, r.stderr)
			}
			if outOfRange && !strings.Contains(r.stderr, "from 0 to 1") {
				t.Fatalf("%q: the range is not named: %s", args, r.stderr)
			}
			if strings.ContainsRune(r.stderr+r.stdout, 0x1b) || len(r.stderr) > 400 {
				t.Fatalf("%q: the message is not clean or not short: %q", args, r.stderr)
			}
		}
		d.environ["IDXR_MIN_COSINE"] = bad
		r = d.run("config", "set", "--json")
		delete(d.environ, "IDXR_MIN_COSINE")
		wantStatus(t, r, exitFailure)
		doc, _ := document(t, r.stdout)
		problems := fmt.Sprint(doc["problems"])
		if doc["ok"] != false || doc["written"] != false || !strings.Contains(problems, "search.min_cosine") ||
			!strings.Contains(problems, "IDXR_MIN_COSINE") {
			t.Fatalf("%q from the variable: %v", bad, doc)
		}
	}
	if after := tree(t, d.base); after != saved {
		t.Fatalf("a refused floor wrote something:\n%s\n---\n%s", saved, after)
	}
	// An empty value is a mistake, not "automatic": 0 is.
	for _, args := range [][]string{{"config", "--min-cosine", ""}, {"config", "set", "--min-cosine", "  "}, {"config", "--min-cosine"}} {
		wantStatus(t, d.run(args...), exitUsage)
	}
	// The help names the flag, its variable, and what 0 means.
	for _, args := range [][]string{{"config", "--help"}, {"config", "set", "--help"}} {
		r = d.run(args...)
		if !regexp.MustCompile(`--min-cosine number\s+IDXR_MIN_COSINE\s+relevance floor`).MatchString(r.stderr) ||
			!strings.Contains(r.stderr, "0.50 for\nnomic-embed-text") {
			t.Fatalf("help:\n%s", r.stderr)
		}
	}
}

// A floor in the file that is not usable stops the commands, and the message
// names the setting.
func TestBadMinCosineInTheFileStopsTheCommands(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	for _, value := range []string{"-0.1", `"0.3"`, "1e999", "1.5"} {
		d.writeConfig(fmt.Sprintf(`{"version": 1, "folder": %q, "search": {"min_cosine": %s}}`, d.notes, value))
		for _, args := range [][]string{{"index"}, {"ask", "anything"}, {"config"}, {"config", "set", "--min-cosine", "0.3"}} {
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "min_cosine") {
				t.Fatalf("%s, %q: %s", value, args, r.stderr)
			}
		}
	}
}

// --- conversation-aware-retrieval 1.4: the floor in the doctor report ---

// The text report and the JSON report name the floor, its model, and its
// source inside the embedding check's detail, and the report's field set is
// the one it was: the checks function refuses a check with any other key.
func TestDoctorNamesTheRelevanceFloor(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"),
		llmtest.EmbedModel("mxbai-embed-large:latest"))
	defer srv.Close()
	d := newDoctorDesk(t)

	// detail runs doctor both ways and returns the embedding check's detail,
	// which must be the same text in both.
	detail := func(status string, args ...string) string {
		t.Helper()
		text := d.run(append([]string{"doctor"}, args...)...)
		r := d.run(append([]string{"doctor", "--json"}, args...)...)
		doc, keys := document(t, r.stdout)
		if strings.Join(keys, " ") != doctorKeys {
			t.Fatalf("keys %v, want %s", keys, doctorKeys)
		}
		c := checks(t, doc)["embedding model"]
		if c["status"] != status {
			t.Fatalf("status %v, want %s: %v", c["status"], status, c)
		}
		got := c["detail"].(string)
		if !strings.Contains(text.stdout, "embedding model  "+got+"\n") {
			t.Fatalf("the text report lacks the detail %q:\n%s", got, text.stdout)
		}
		return got
	}

	// A known model, before and after the index exists.
	d.configure(hybridLocal(srv))
	if got := detail("ok"); !strings.HasSuffix(got, "; relevance floor 0.50 for nomic-embed-text, the configured model: from the model table") {
		t.Fatalf("%q", got)
	}
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	if got := detail("ok"); !strings.HasSuffix(got, "; relevance floor 0.50 for nomic-embed-text, the model of the index: from the model table") {
		t.Fatalf("%q", got)
	}
	// The override, from the file and from the environment.
	wantStatus(t, d.run("config", "set", "--min-cosine", "0.35"), exitOK)
	if got := detail("ok"); !strings.HasSuffix(got, "; relevance floor 0.35 for nomic-embed-text, the model of the index: set by search.min_cosine") {
		t.Fatalf("%q", got)
	}
	d.environ["IDXR_MIN_COSINE"] = "0.45"
	if got := detail("ok"); !strings.Contains(got, "relevance floor 0.45 for nomic-embed-text") {
		t.Fatalf("from the variable: %q", got)
	}
	delete(d.environ, "IDXR_MIN_COSINE")
	wantStatus(t, d.run("config", "set", "--min-cosine", "0"), exitOK)

	// A configuration model that differs from the index's is flagged, and no
	// floor is named because no question runs with one.
	wantStatus(t, d.run("config", "set", "--embed-model", "mxbai-embed-large"), exitOK)
	got := detail("warn")
	if !strings.Contains(got, "the index was embedded with nomic-embed-text") || !strings.Contains(got, "the configured model is mxbai-embed-large") ||
		strings.Contains(got, "relevance floor") {
		t.Fatalf("%q", got)
	}
	// Re-embedded with the model this build does not know: the default.
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	if got := detail("ok"); !strings.HasSuffix(got, "; relevance floor 0.40 for mxbai-embed-large, the model of the index: the default, because this build does not know the model") {
		t.Fatalf("%q", got)
	}
}

// conversation-aware-retrieval 7.2: the help of the commands names the floor,
// the order of the re-ranking call and the caps, and the two-question
// follow-up.
func TestHelpNamesTheRetrievalRules(t *testing.T) {
	d := newDesk(t)
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"config", "--help"}, []string{"--min-cosine number", "IDXR_MIN_COSINE", "0.37 for qwen3-embedding", "0.40 for a model this build", "idxr doctor names the floor"}},
		{[]string{"config", "set", "--help"}, []string{"--min-cosine number", "IDXR_MIN_COSINE", "0 is automatic"}},
		{[]string{"doctor", "--help"}, []string{"relevance floor", "the model of the index", "search.min_cosine", "the model table"}},
		{[]string{"ask", "--help"}, []string{"orders the candidate passages before those caps", "relevance floor", "search.min_cosine", "the last two stored questions"}},
	} {
		r := d.run(c.args...)
		wantStatus(t, r, exitOK)
		text := strings.Join(strings.Fields(r.stderr), " ")
		for _, want := range c.want {
			if !strings.Contains(text, want) {
				t.Errorf("%v lacks %q:\n%s", c.args, want, r.stderr)
			}
		}
	}
}
