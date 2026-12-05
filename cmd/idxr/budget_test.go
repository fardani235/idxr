package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// ledgerNotes writes n notes that all answer a question about the ledger,
// each one passage of about size characters, so a question retrieves several
// passages of a known size.
func (d *desk) ledgerNotes(n, size int) {
	d.t.Helper()
	for i := 1; i <= n; i++ {
		body := fmt.Sprintf("# Ledger %d\n\nThe ledger audit of quarter %d found the following. ", i, i)
		for len(body) < size {
			body += fmt.Sprintf("Ledger entry %d was reconciled against the bank statement and the audit trail. ", i)
		}
		d.write(d.notes, fmt.Sprintf("ledger%d.md", i), body+"\n")
	}
}

// chatBody is the last chat request the fake service received, decoded.
func chatBody(t *testing.T, srv *llmtest.Server) map[string]any {
	t.Helper()
	reqs := chatRequests(srv)
	if len(reqs) == 0 {
		t.Fatal("no chat request")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(reqs[len(reqs)-1].Body), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func number(t *testing.T, doc map[string]any, key string) int {
	t.Helper()
	v, ok := doc[key].(float64)
	if !ok {
		t.Fatalf("%s is %T (%v), not a number", key, doc[key], doc[key])
	}
	return int(v)
}

// Token budgeting, task 4.2: the ask document carries the prompt tokens, the
// window, the answer reserve, and the used and dropped passage counts, and
// the text form writes the same as one line on standard error, with the count
// named as an estimate.
func TestAskReportsThePromptCost(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.ContextLength = 40960
	d.configure(localChat(srv))

	r := d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	prompt := number(t, doc, "prompt_tokens")
	if number(t, doc, "context_tokens") != 40960 || number(t, doc, "answer_tokens") != 4096 ||
		number(t, doc, "sources_used") != 1 || number(t, doc, "sources_dropped") != 0 || prompt < 200 || prompt > 2000 {
		t.Fatalf("cost in the document: %s", r.stdout)
	}
	if len(doc["citations"].([]any)) != 1 {
		t.Fatalf("citations: %v", doc["citations"])
	}
	line := fmt.Sprintf("idxr: Prompt: about %s of 40,960 tokens; answer reserve 4,096; sources 1 of 1.\n", grouped(prompt))
	if !strings.Contains(r.stderr, line) {
		t.Fatalf("standard error lacks %q:\n%s", line, r.stderr)
	}
	// The request asked the service for the same window and reserve.
	options := chatBody(t, srv)["options"].(map[string]any)
	if options["num_ctx"] != 40960.0 || options["num_predict"] != 4096.0 {
		t.Fatalf("request options %v", options)
	}

	// The text form: the line is on standard error, never on standard output.
	r = d.run("ask", "pricing floor")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, line) || strings.Contains(r.stdout, "Prompt:") || strings.Contains(r.stdout, "tokens") {
		t.Fatalf("stdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	// The line is progress: --quiet leaves standard error empty, and the
	// document still carries the numbers.
	r = d.run("ask", "--quiet", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("--quiet standard error: %s", r.stderr)
	}
	if doc, _ := document(t, r.stdout); number(t, doc, "prompt_tokens") != prompt || number(t, doc, "context_tokens") != 40960 {
		t.Fatalf("%s", r.stdout)
	}

	// No prompt was built: the five keys are there and are 0.
	for name, args := range map[string][]string{
		"no passage":  {"ask", "--json", "quantum chromodynamics"},
		"usage error": {"ask", "--json", ""},
	} {
		doc, _ := document(t, d.run(args...).stdout)
		for _, key := range []string{"prompt_tokens", "context_tokens", "answer_tokens", "sources_used", "sources_dropped"} {
			if number(t, doc, key) != 0 {
				t.Errorf("%s: %s = %v", name, key, doc[key])
			}
		}
	}
}

func TestCostLine(t *testing.T) {
	c := llm.Cost{Prompt: 1234, Context: 8192, Answer: 2048, Used: 4, Dropped: 2, Estimated: true}
	if got, want := costLine(c), "Prompt: about 1,234 of 8,192 tokens; answer reserve 2,048; sources 4 of 6."; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	c.Estimated = false
	if got := costLine(c); strings.Contains(got, "about") {
		t.Fatalf("an exact count is named as an estimate: %q", got)
	}
	for n, want := range map[int]string{0: "0", 12: "12", 999: "999", 1000: "1,000", 40960: "40,960", 1000000: "1,000,000", -1500: "-1,500"} {
		if got := grouped(n); got != want {
			t.Errorf("grouped(%d) = %q, want %q", n, got, want)
		}
	}
}

// Token budgeting, tasks 3.1 and 3.2: with a window that holds some of the
// passages, the lowest-ranked are dropped. A dropped passage is not in the
// prompt, has no number, is not cited, and is not listed, in the text form or
// in the document.
func TestAskDropsThePassagesThatDoNotFit(t *testing.T) {
	d := newDesk(t)
	d.ledgerNotes(8, 1300)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	// A window of 3000 keeps 750 for the answer; the rules and the question
	// take about 260, and each passage about 440.
	d.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.ContextTokens = 3000 })

	// The model cites the first passage, the sixth, and a seventh.
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Reconciled [1]. Also [6]. And [7]."} }
	r := d.run("ask", "--json", "ledger audit")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	used, dropped := number(t, doc, "sources_used"), number(t, doc, "sources_dropped")
	if used < 1 || dropped < 1 || used+dropped != 6 {
		t.Fatalf("%d used and %d dropped: the window does not exercise a drop\n%s", used, dropped, r.stdout)
	}
	if number(t, doc, "context_tokens") != 3000 || number(t, doc, "answer_tokens") != 750 ||
		number(t, doc, "prompt_tokens")+750 > 3000 {
		t.Fatalf("the prompt does not fit: %s", r.stdout)
	}
	// The prompt holds exactly the used passages.
	prompt := chatBody(t, srv)["messages"].([]any)
	last := prompt[len(prompt)-1].(map[string]any)["content"].(string)
	if n := strings.Count(last, "<source number="); n != used {
		t.Fatalf("%d sources in the prompt, %d used", n, used)
	}
	for n := 1; n <= 8; n++ {
		if strings.Contains(last, fmt.Sprintf(`<source number="%d"`, n)) != (n <= used) {
			t.Fatalf("source %d in the prompt, with %d used", n, used)
		}
	}
	// The markers of the dropped and of the invented passage are removed and
	// reported; only source 1 is cited.
	if !strings.HasPrefix(doc["answer"].(string), "Reconciled [1].") {
		t.Fatalf("answer %q", doc["answer"])
	}
	if strings.Contains(doc["answer"].(string), "[6]") || strings.Contains(doc["answer"].(string), "[7]") {
		t.Fatalf("a marker for a passage that was not in the prompt stayed: %q", doc["answer"])
	}
	citations := doc["citations"].([]any)
	if len(citations) != 1 || citations[0].(map[string]any)["number"] != 1.0 {
		t.Fatalf("citations %v", citations)
	}
	if !strings.Contains(r.stderr, "Unsupported reference") ||
		!strings.Contains(r.stderr, fmt.Sprintf("; answer reserve 750; sources %d of 6.", used)) ||
		!strings.Contains(r.stderr, fmt.Sprintf("with %s", plural(used, "passage", "passages"))) {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	// An answer that cites nothing lists the passages the model was given:
	// the used ones, and none of the dropped.
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"It was reconciled."} }
	})
	r = d.run("ask", "ledger audit")
	wantStatus(t, r, exitOK)
	if n := strings.Count(r.stdout, "\n["); n != used {
		t.Fatalf("%d sources listed, %d were in the prompt:\n%s", n, used, r.stdout)
	}
	if strings.Contains(r.stdout, fmt.Sprintf("[%d] ", used+1)) {
		t.Fatalf("a dropped passage is listed:\n%s", r.stdout)
	}

	// The model fails: the passages in the document are the prompt set too.
	srv.Fail("/api/chat", -1, 400, "")
	r = d.run("ask", "--json", "ledger audit")
	wantStatus(t, r, exitFailure)
	doc, _ = document(t, r.stdout)
	if doc["outcome"] != outcomeModelFailed || len(doc["citations"].([]any)) != used ||
		number(t, doc, "sources_used") != used || number(t, doc, "sources_dropped") != dropped {
		t.Fatalf("%s", r.stdout)
	}
}

// Token budgeting, task 3.1: a window with no room for one passage. The model
// is not called; the status is 3, as for no passage, and the outcome tells
// the two apart.
func TestAskNoRoom(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.ContextTokens = 600 })

	r := d.run("ask", "pricing floor")
	wantStatus(t, r, exitNoPassage)
	if r.stdout != "" {
		t.Fatalf("standard output: %q", r.stdout)
	}
	for _, want := range []string{
		"context window is too small for the prompt, so no answer was written",
		"the window is 600 tokens, 512 are reserved for the answer",
		"idxr config set --context-tokens",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("standard error lacks %q:\n%s", want, r.stderr)
		}
	}
	if strings.Contains(r.stderr, "asking qwen-test") {
		t.Fatalf("the command says it asked the model:\n%s", r.stderr)
	}

	r = d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitNoPassage)
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != outcomeNoRoom || doc["answer"] != "" || doc["model"] != "" || len(doc["citations"].([]any)) != 0 ||
		!strings.Contains(doc["error"].(string), "too small") {
		t.Fatalf("%s", r.stdout)
	}
	if number(t, doc, "context_tokens") != 600 || number(t, doc, "answer_tokens") != 512 || number(t, doc, "sources_used") != 0 ||
		number(t, doc, "sources_dropped") != 1 || number(t, doc, "prompt_tokens") < 100 {
		t.Fatalf("%s", r.stdout)
	}
	if n := len(chatRequests(srv)); n != 0 {
		t.Fatalf("the model was called %d times", n)
	}
	// The other status 3 still reads as before.
	r = d.run("ask", "--json", "quantum chromodynamics")
	wantStatus(t, r, exitNoPassage)
	if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeNoPassages {
		t.Fatalf("%s", r.stdout)
	}
}

// Token budgeting, tasks 2.1 and 4.1: the setting, from the file or from the
// environment, is the window of the request, for a local model whatever the
// service reports.
func TestAskUsesTheConfiguredContext(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.ContextLength = 40960
	d.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.ContextTokens = 6000 })

	wantStatus(t, d.run("ask", "--quiet", "pricing floor"), exitOK)
	if o := chatBody(t, srv)["options"].(map[string]any); o["num_ctx"] != 6000.0 || o["num_predict"] != 1500.0 {
		t.Fatalf("from the file: %v", o)
	}
	if n := srv.Count("/api/show"); n != 0 {
		t.Fatalf("the service was asked for the window %d times though it is set", n)
	}
	// The environment over the file.
	d.environ["IDXR_CONTEXT_TOKENS"] = "2048"
	wantStatus(t, d.run("ask", "--quiet", "pricing floor"), exitOK)
	if o := chatBody(t, srv)["options"].(map[string]any); o["num_ctx"] != 2048.0 || o["num_predict"] != 512.0 {
		t.Fatalf("from the environment: %v", o)
	}
	// 0 from the environment is automatic: the service is asked.
	d.environ["IDXR_CONTEXT_TOKENS"] = "0"
	wantStatus(t, d.run("ask", "--quiet", "pricing floor"), exitOK)
	if o := chatBody(t, srv)["options"].(map[string]any); o["num_ctx"] != 40960.0 || o["num_predict"] != 4096.0 {
		t.Fatalf("automatic: %v", o)
	}
	// A value that is not a window stops the command before anything is
	// asked, and the message names the setting and the variable.
	asked := len(srv.Requests())
	for _, bad := range []string{"-1", "lots", "1000001", "4096.5", "\x1b[2J"} {
		d.environ["IDXR_CONTEXT_TOKENS"] = bad
		r := d.run("ask", "pricing floor")
		wantStatus(t, r, exitFailure)
		// The command starts its sentence with a capital.
		if !strings.Contains(r.stderr, "hat.context_tokens") || !strings.Contains(r.stderr, "IDXR_CONTEXT_TOKENS") || r.stdout != "" {
			t.Errorf("%q: %s", bad, r.stderr)
		}
		if strings.Contains(r.stderr, "\x1b") {
			t.Errorf("an escape sequence from the environment was printed: %q", r.stderr)
		}
	}
	if len(srv.Requests()) != asked {
		t.Fatal("a command with an invalid window contacted the service")
	}
}

// Token budgeting, task 4.1: a remote question carries max_tokens equal to
// the reserve, and its window comes from the setting or the fallback without
// the local service being asked.
func TestAskRemoteCarriesTheAnswerLimit(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	srv.ContextLength = 40960 // the local route, which a remote model must not use
	d.environ[llm.KeyEnvVar] = "sk-test"
	d.confirm(d.configure(remoteChat(srv)))

	r := d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if number(t, doc, "context_tokens") != 8192 || number(t, doc, "answer_tokens") != 2048 {
		t.Fatalf("%s", r.stdout)
	}
	body := chatBody(t, srv)
	if body["max_tokens"] != 2048.0 || body["temperature"] != 0.0 {
		t.Fatalf("request: max_tokens %v, temperature %v", body["max_tokens"], body["temperature"])
	}
	if _, has := body["options"]; has {
		t.Fatal("the remote request carries the local service's options")
	}

	// The setting does not change what is sent off the machine, so it needs
	// no new confirmation, and it sets the limit.
	d.environ["IDXR_CONTEXT_TOKENS"] = "32768"
	r = d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); number(t, doc, "context_tokens") != 32768 || number(t, doc, "answer_tokens") != 4096 {
		t.Fatalf("%s", r.stdout)
	}
	if chatBody(t, srv)["max_tokens"] != 4096.0 {
		t.Fatalf("max_tokens %v", chatBody(t, srv)["max_tokens"])
	}
	if n := srv.Count("/api/show"); n != 0 {
		t.Fatalf("a remote question asked the local service %d times", n)
	}
}

// Token budgeting, task 2.2: chat.context_tokens is shown by idxr config,
// written by idxr config set, and rejected when it is not a whole number from
// 0 up, with the setting and its source named and the file left as it was.
func TestConfigContextTokens(t *testing.T) {
	d := newDesk(t)

	// 0 is shown as automatic, in the text and in the document.
	r := d.run("config", "set", "--folder", d.notes)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "chat           none, context window automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
	// A file without the key reads 0, and the write recorded the key.
	if got := d.rawConfig()["chat"].(map[string]any)["context_tokens"]; got != 0.0 {
		t.Fatalf("the file records context_tokens %v", got)
	}

	// A positive number is written, read back, and shown.
	r = d.run("config", "set", "--context-tokens", "32768")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "context window 32768 tokens\n") || !strings.Contains(r.stdout, "overrides      --context-tokens\n") {
		t.Fatalf("%s", r.stdout)
	}
	if got := d.rawConfig()["chat"].(map[string]any)["context_tokens"]; got != 32768.0 {
		t.Fatalf("the file records context_tokens %v", got)
	}
	if cfg, _, err := config.Load(d.cfgPath); err != nil || cfg.Chat.ContextTokens != 32768 {
		t.Fatalf("%d, %v", cfg.Chat.ContextTokens, err)
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if got := doc["config"].(map[string]any)["chat"].(map[string]any)["context_tokens"]; got != 32768.0 {
		t.Fatalf("the document shows context_tokens %v", got)
	}

	// The variable sets it for a run, and the flag overrides the variable.
	d.environ["IDXR_CONTEXT_TOKENS"] = "4096"
	r = d.run("config")
	if !strings.Contains(r.stdout, "context window 4096 tokens\n") || !strings.Contains(r.stdout, "overrides      IDXR_CONTEXT_TOKENS\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--context-tokens", "8192")
	if !strings.Contains(r.stdout, "context window 8192 tokens\n") || !strings.Contains(r.stdout, "overrides      --context-tokens\n") {
		t.Fatalf("%s", r.stdout)
	}
	delete(d.environ, "IDXR_CONTEXT_TOKENS")

	// A value that is not a window is rejected, the problem names the setting
	// and the flag, and nothing is written.
	before, _ := os.ReadFile(d.cfgPath)
	for _, bad := range []string{"-1", "-32768", "1000001", "lots", "8k", "4096.5", "+4096", "0x1000", " ", "99999999999999999999"} {
		r = d.run("config", "set", "--context-tokens", bad)
		if strings.TrimSpace(bad) == "" {
			wantStatus(t, r, exitUsage)
		} else {
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "chat.context_tokens") || !strings.Contains(r.stderr, "--context-tokens") ||
				!strings.HasSuffix(r.stdout, "\nnot written\n") {
				t.Errorf("%q: stdout %q, stderr %q", bad, r.stdout, r.stderr)
			}
		}
		if after, _ := os.ReadFile(d.cfgPath); string(after) != string(before) {
			t.Fatalf("%q: the file was written", bad)
		}
	}
	// A negative number from the variable names the variable.
	d.environ["IDXR_CONTEXT_TOKENS"] = "-5"
	r = d.run("config")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "chat.context_tokens -5") || !strings.Contains(r.stderr, "IDXR_CONTEXT_TOKENS") {
		t.Fatalf("%s", r.stderr)
	}
	delete(d.environ, "IDXR_CONTEXT_TOKENS")

	// 0 goes back to automatic.
	r = d.run("config", "set", "--context-tokens", "0")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "context window automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}

	// A file that holds an unusable value is refused when it is read, with
	// the setting named, whatever the value is.
	for _, value := range []string{`-1`, `1000001`, `"4096"`, `4096.5`, `true`, `[4096]`, `{"n":1}`, `1e99`} {
		d.writeConfig(`{"version":1,"folder":"` + d.notes + `","chat":{"backend":"none","context_tokens":` + value + `}}`)
		r = d.run("config")
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "context_tokens") {
			t.Errorf("%s: %s", value, r.stderr)
		}
		if r := d.run("ask", "pricing floor"); r.status != exitFailure || !strings.Contains(r.stderr, "context_tokens") {
			t.Errorf("ask with %s in the file: status %d, %s", value, r.status, r.stderr)
		}
	}
	// A file from before the setting, without the key, is automatic.
	d.writeConfig(`{"version":1,"folder":"` + d.notes + `","chat":{"backend":"none"}}`)
	r = d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "context window automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
}
