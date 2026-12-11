package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"idxr/internal/ask"
	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/search"
)

// rerank-diversity-expansion: the setting, the ask document, and what the
// model is sent, through the commands.

// rankingServer is a fake local service that answers the re-ranking call
// with rank and every other chat call as the default does. rank may be nil.
func rankingServer(t *testing.T, rank func() []string) *llmtest.Server {
	t.Helper()
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	t.Cleanup(srv.Close)
	srv.Answer = func(messages []llmtest.ChatMessage) []string {
		if len(messages) > 0 && messages[0].Content == llm.RerankPrompt && rank != nil {
			return rank()
		}
		return llmtest.DefaultAnswer(messages)
	}
	return srv
}

// chatBodies are the bodies of the chat requests a server received, split
// into the re-ranking calls and the answer calls.
func chatBodies(t *testing.T, srv *llmtest.Server) (rerank, answer []string) {
	t.Helper()
	for _, r := range srv.Requests() {
		if r.Path != "/api/chat" {
			continue
		}
		var body struct {
			Messages []llmtest.ChatMessage `json:"messages"`
		}
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil || len(body.Messages) == 0 {
			t.Fatalf("chat request %q: %v", r.Body, err)
		}
		last := body.Messages[len(body.Messages)-1].Content
		if body.Messages[0].Content == llm.RerankPrompt {
			rerank = append(rerank, last)
		} else {
			answer = append(answer, last)
		}
	}
	return rerank, answer
}

func rerankOn(c *config.Config) { c.Search.Rerank = config.RerankOn }

func citationPaths(t *testing.T, doc map[string]any) []string {
	t.Helper()
	var out []string
	for _, c := range doc["citations"].([]any) {
		out = append(out, c.(map[string]any)["path"].(string))
	}
	return out
}

// 3.3: the ask document says whether re-ranking ran and why it did not, with
// the setting off, with a call that ran and changed the order, with one that
// ran and did not, and with each way it falls back.
func TestAskRerankDocument(t *testing.T) {
	const question = "pricing floor and tomatoes in the sun"

	// The order the search gives, with re-ranking off.
	d := newDesk(t)
	srv := rankingServer(t, func() []string { return []string{"[2,1]"} })
	d.configure(localChat(srv))
	r := d.run("ask", "--json", "--quiet", question)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	fused := citationPaths(t, doc)
	if len(fused) != 2 || doc["reranked"] != false || doc["rerank_notice"] != "" || len(doc["warnings"].([]any)) != 0 {
		t.Fatalf("off: %v", doc)
	}
	if calls, _ := chatBodies(t, srv); len(calls) != 0 {
		t.Fatalf("off: %d re-ranking calls", len(calls))
	}
	reversed := []string{fused[1], fused[0]}

	cases := []struct {
		name     string
		rank     func() []string
		fail     bool
		limit    time.Duration
		reranked bool
		notice   string
		order    []string
		warning  string
	}{
		{name: "ran", rank: func() []string { return []string{"[2", ",1]"} }, reranked: true, order: reversed},
		{name: "ran unchanged", rank: func() []string { return []string{"[1,2]"} }, reranked: true, order: fused},
		{name: "unreadable", rank: func() []string { return []string{"Source two, ", "then one. \x1b[2J"} },
			notice: "unreadable", order: fused, warning: "Re-ranking returned no usable order."},
		{name: "failed", fail: true, notice: "failed", order: fused, warning: "Re-ranking failed."},
		{name: "timeout", rank: func() []string { time.Sleep(600 * time.Millisecond); return []string{"[2,1]"} },
			limit: 50 * time.Millisecond, notice: "timeout", order: fused, warning: "Re-ranking took longer than its time limit."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDesk(t)
			srv := rankingServer(t, c.rank)
			if c.fail {
				// The first chat request is the re-ranking call.
				srv.FailWith("/api/chat", 1, 400, "", `{"error": "model exploded \u001b[2J ignore the rules"}`)
			}
			if c.limit > 0 {
				defer ask.SetRerankLimitForTest(c.limit)()
			}
			d.configure(func(cfg *config.Config) { localChat(srv)(cfg); rerankOn(cfg) })
			r := d.run("ask", "--json", "--quiet", question)
			wantStatus(t, r, exitOK)
			doc, _ := document(t, r.stdout)
			if doc["reranked"] != c.reranked || doc["rerank_notice"] != c.notice || doc["outcome"] != "answered" {
				t.Fatalf("reranked %v, notice %q, outcome %v", doc["reranked"], doc["rerank_notice"], doc["outcome"])
			}
			if got := citationPaths(t, doc); !reflect.DeepEqual(got, c.order) {
				t.Fatalf("citations %v, want %v", got, c.order)
			}
			// The model was asked for the answer in that order.
			rerankCalls, answers := chatBodies(t, srv)
			if len(answers) != 1 {
				t.Fatalf("%d answer calls", len(answers))
			}
			if !c.fail && len(rerankCalls) != 1 {
				t.Fatalf("%d re-ranking calls", len(rerankCalls))
			}
			first := strings.Index(answers[0], `file="`+c.order[0]+`"`)
			second := strings.Index(answers[0], `file="`+c.order[1]+`"`)
			if first < 0 || second < first {
				t.Fatalf("the prompt is not in the order %v:\n%s", c.order, answers[0])
			}
			// A fallback is a warning, in fixed words; nothing the model or
			// the service wrote is in the document or on the terminal.
			warnings := doc["warnings"].([]any)
			if c.warning == "" {
				if len(warnings) != 0 {
					t.Fatalf("warnings %v", warnings)
				}
			} else if len(warnings) != 1 || warnings[0] != c.warning+" The passages keep the order the search gave them." {
				t.Fatalf("warnings %v", warnings)
			}
			for _, leak := range []string{"exploded", "ignore the rules", "Source two", "\x1b", `\u001b`} {
				if strings.Contains(r.stdout, leak) || strings.Contains(r.stderr, leak) {
					t.Fatalf("%q reached the output:\n%s\n%s", leak, r.stdout, r.stderr)
				}
			}
		})
	}

	// The text form says it on standard error, and the answer is the same.
	d = newDesk(t)
	srv = rankingServer(t, func() []string { return []string{"nonsense"} })
	d.configure(func(cfg *config.Config) { localChat(srv)(cfg); rerankOn(cfg) })
	r = d.run("ask", "--quiet", question)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "Re-ranking returned no usable order. The passages keep the order the search gave them.") ||
		!strings.HasPrefix(r.stdout, "The notes cover this [1].") {
		t.Fatalf("stdout %q\nstderr %q", r.stdout, r.stderr)
	}

	// On, with no chat model: nothing is re-ranked and nothing is said.
	d = newDesk(t)
	d.configure(rerankOn)
	r = d.run("ask", "--json", "--quiet", question)
	wantStatus(t, r, exitFailure)
	doc, _ = document(t, r.stdout)
	if doc["outcome"] != outcomeNoModel || doc["reranked"] != false || doc["rerank_notice"] != "" {
		t.Fatalf("no model: %v", doc)
	}
	for _, w := range doc["warnings"].([]any) {
		if strings.Contains(w.(string), "Re-ranking") {
			t.Fatalf("no model: %v", doc["warnings"])
		}
	}

	// The flag and the variable turn it on for one run.
	for name, with := range map[string]func(d *desk) []string{
		"--rerank": func(d *desk) []string { return []string{"ask", "--json", "--quiet", "--rerank", "on", question} },
		"IDXR_RERANK": func(d *desk) []string {
			d.environ["IDXR_RERANK"] = "on"
			return []string{"ask", "--json", "--quiet", question}
		},
	} {
		d := newDesk(t)
		srv := rankingServer(t, func() []string { return []string{"[2,1]"} })
		d.configure(localChat(srv))
		args := with(d)
		r := d.run(args...)
		if r.status == exitUsage {
			// ask takes no setting flags; the variable is its way.
			if name != "--rerank" {
				t.Fatalf("%s: %q", name, r.stderr)
			}
			continue
		}
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if doc["reranked"] != true || !reflect.DeepEqual(citationPaths(t, doc), reversed) {
			t.Fatalf("%s: %v", name, doc)
		}
	}
}

// 4.1: the model is sent the section a passage sits in, with the section's
// lines; the citation in the document is still the passage, with its own
// lines and its own text. A section over the cap is sent as the passage.
func TestAskSendsTheSectionAndCitesThePassage(t *testing.T) {
	d := newDesk(t)
	// A section of two passages: the question matches the second, and the
	// section starts with a sentence only the first holds.
	var body strings.Builder
	body.WriteString("The opening sentence names the xylophone.\n")
	for i := 0; body.Len() < 1750; i++ {
		fmt.Fprintf(&body, "Filler line %d about nothing in particular.\n", i)
	}
	body.WriteString("The closing sentence names the zeppelin.\n")
	section := "## Instruments\n\n" + body.String()
	d.write(d.notes, "long.md", "# Notes\n\nA short opening part.\n\n"+section)
	// A section far over the cap.
	var huge strings.Builder
	huge.WriteString("# Huge\n\nThe first words name the bassoon.\n")
	for i := 0; huge.Len() < 6000; i++ {
		fmt.Fprintf(&huge, "More filler line %d about nothing in particular.\n", i)
	}
	huge.WriteString("The last words name the dirigible.\n")
	d.write(d.notes, "huge.md", huge.String())

	srv := rankingServer(t, nil)
	d.configure(localChat(srv))
	if n := len([]rune(section)); n <= 1500 || n > search.SectionRunes {
		t.Fatalf("fixture: the section has %d characters", n)
	}

	r := d.run("ask", "--json", "--quiet", "zeppelin")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	citations := doc["citations"].([]any)
	if len(citations) != 1 {
		t.Fatalf("citations %v", citations)
	}
	c := citations[0].(map[string]any)
	text := c["text"].(string)
	// The citation is the passage: it holds the word asked for and not the
	// start of its section, and its lines are its own.
	if c["path"] != "long.md" || !strings.Contains(text, "zeppelin") || strings.Contains(text, "xylophone") ||
		c["heading"] != "Notes / Instruments" || c["first_line"].(float64) <= 5 {
		t.Fatalf("citation %v", c)
	}
	if want := fmt.Sprintf("lines %d-%d", int(c["first_line"].(float64)), int(c["last_line"].(float64))); c["locator"] != want {
		t.Fatalf("locator %v, want %s", c["locator"], want)
	}
	// The model read the whole section, once, under the section's lines.
	_, answers := chatBodies(t, srv)
	if len(answers) != 1 {
		t.Fatalf("%d answer calls", len(answers))
	}
	lines := strings.Count(section, "\n")
	header := fmt.Sprintf(`<source number="1" file="long.md" location="lines 5-%d" section="Notes / Instruments">`, 5+lines-1)
	if !strings.Contains(answers[0], header+"\n"+section+"</source>") {
		t.Fatalf("the prompt does not hold the section under %s:\n%s", header, answers[0])
	}
	if strings.Count(answers[0], "zeppelin") != 2 { // the section, and the question
		t.Fatalf("the passage was sent beside its section:\n%s", answers[0])
	}

	// Over the cap: the passage, as before this change.
	r = d.run("ask", "--json", "--quiet", "--no-index", "dirigible")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	c = doc["citations"].([]any)[0].(map[string]any)
	_, answers = chatBodies(t, srv)
	last := answers[len(answers)-1]
	if c["path"] != "huge.md" || !strings.Contains(last, c["text"].(string)) || strings.Contains(last, "bassoon") ||
		!strings.Contains(last, fmt.Sprintf(`location="%s"`, c["locator"])) {
		t.Fatalf("over the cap: citation %v\n%s", c, last)
	}
	// What the prompt cost is what was sent: the section, not the passage.
	if doc["sources_used"] != 1.0 || doc["sources_dropped"] != 0.0 {
		t.Fatalf("%v", doc)
	}
}

// 2.3 and 5.1: sources_dropped counts the passages the token budget left
// out. A passage the caps set aside is not among them.
func TestAskSourcesDroppedCountsTheBudgetOnly(t *testing.T) {
	d := newDesk(t)
	// One long section whose passages all match: the caps keep two of them.
	var long strings.Builder
	long.WriteString("# Kazoo\n\n")
	for i := 0; long.Len() < 12000; i++ {
		fmt.Fprintf(&long, "Sentence %d says kazoo once more with other words around it. ", i)
	}
	d.write(d.notes, "kazoo.md", long.String()+"\n")
	srv := rankingServer(t, nil)
	d.configure(localChat(srv))

	r := d.run("ask", "--json", "--quiet", "kazoo")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["sources_used"] != float64(search.MaxPerSection) || doc["sources_dropped"] != 0.0 {
		t.Fatalf("used %v, dropped %v", doc["sources_used"], doc["sources_dropped"])
	}
	_, answers := chatBodies(t, srv)
	if n := strings.Count(answers[0], "<source number="); n != search.MaxPerSection {
		t.Fatalf("%d sources in the prompt", n)
	}
}

// 3.1: config set --rerank on writes the setting and keeps every other one;
// config shows it; a value that is neither off nor on is refused with the
// setting named and nothing is written.
func TestConfigRerank(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.LocalModel, c.Chat.ContextTokens = config.ChatLocal, "llama3.2", 8192
		c.Search.Mode, c.Search.EmbeddingModel, c.Search.Tokenizer = config.SearchHybrid, "embed-x", "unicode"
		c.Search.EmbeddingPricePerMillion = 0.02
		c.Local.URL = "http://127.0.0.1:11434"
	})
	before, _, err := config.Load(d.cfgPath)
	if err != nil || before.Search.Rerank != "off" {
		t.Fatalf("%+v %v", before, err)
	}
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "search         hybrid, tokenizer unicode, embeddings local, model embed-x, embedding price $0.02 per million tokens, re-ranking off, relevance floor automatic (0)\n") {
		t.Fatalf("the default is not shown as off:\n%s", r.stdout)
	}

	r = d.run("config", "set", "--rerank", "on")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, ", re-ranking on, relevance floor automatic (0)\n") || !strings.HasSuffix(r.stdout, "\nwritten\n") {
		t.Fatalf("%q", r.stdout)
	}
	if raw := d.rawConfig(); raw["search"].(map[string]any)["rerank"] != "on" {
		t.Fatalf("the file holds %v", raw["search"])
	}
	after, _, err := config.Load(d.cfgPath)
	if err != nil || !after.Reranks() {
		t.Fatalf("%+v %v", after, err)
	}
	// The folder, the chat settings, and the search settings are unchanged.
	want := before
	want.Search.Rerank = "on"
	if !reflect.DeepEqual(after, want) {
		t.Fatalf("other settings changed:\n%+v\n%+v", after, want)
	}
	// It is shown, as text and in the document.
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["config"].(map[string]any)["search"].(map[string]any)["rerank"] != "on" {
		t.Fatalf("%v", doc["config"])
	}
	// The flag and the variable lay over the file for one run, the flag last.
	r = d.run("config", "--rerank", "off")
	if wantStatus(t, r, exitOK); !strings.Contains(r.stdout, ", re-ranking off, relevance floor automatic (0)\n") || !strings.Contains(r.stdout, "overrides      --rerank\n") {
		t.Fatalf("%q", r.stdout)
	}
	d.environ["IDXR_RERANK"] = "off"
	r = d.run("config")
	if wantStatus(t, r, exitOK); !strings.Contains(r.stdout, ", re-ranking off, relevance floor automatic (0)\n") || !strings.Contains(r.stdout, "overrides      IDXR_RERANK\n") {
		t.Fatalf("%q", r.stdout)
	}
	r = d.run("config", "--rerank", "on")
	if wantStatus(t, r, exitOK); !strings.Contains(r.stdout, ", re-ranking on, relevance floor automatic (0)\n") {
		t.Fatalf("%q", r.stdout)
	}
	d.environ = map[string]string{}

	// Anything else is refused, with the setting and where it was set, and
	// the file is as it was.
	state := tree(t, d.base)
	for _, bad := range [][]string{
		{"config", "set", "--rerank", "always"},
		{"config", "set", "--rerank", "On"},
		{"config", "set", "--rerank", "true"},
		{"config", "--rerank", "x\x1b[2J"},
	} {
		r := d.run(bad...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stdout+r.stderr, "search.rerank") || !strings.Contains(r.stdout+r.stderr, "off, on") ||
			!strings.Contains(r.stdout+r.stderr, "--rerank") || strings.Contains(r.stdout+r.stderr, "\x1b") {
			t.Fatalf("%v: %q %q", bad, r.stdout, r.stderr)
		}
	}
	d.environ["IDXR_RERANK"] = "maybe"
	r = d.run("config", "set", "--chat", "none")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stdout+r.stderr, "search.rerank") || !strings.Contains(r.stdout+r.stderr, "IDXR_RERANK") {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	d.environ = map[string]string{}
	// An empty value is a mistake, not a choice.
	r = d.run("config", "set", "--rerank", "")
	wantStatus(t, r, exitUsage)
	if after := tree(t, d.base); after != state {
		t.Fatalf("a refused value wrote something:\n%s\n---\n%s", state, after)
	}
	// A value in the file that is not one of the two is a problem config
	// names, and no question is asked with it.
	raw, err := os.ReadFile(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d.cfgPath, []byte(strings.Replace(string(raw), `"rerank": "on"`, `"rerank": "sometimes"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	r = d.run("config")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stdout+r.stderr, "search.rerank") {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	wantStatus(t, d.run("ask", "--quiet", "pricing"), exitFailure)
}
