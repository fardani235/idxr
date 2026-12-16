package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/egress"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	idxsession "idxr/internal/session"
)

// secret-redaction, through the commands. The remote endpoint of these tests
// is reached under a name that is not this machine's (see llmtest.OffMachine),
// because an endpoint at 127.0.0.1 is on this machine and is not scanned.

// Made-up values, assembled from pieces so that no line of this file holds
// something a secret scanner would report.
var (
	keyAWS    = "AKIA" + "IOSFODNN7EXAMPLE"
	keyGitHub = "gh" + "p_" + "16C7e42F292c6912E7710c838347Ae178B4a"
	keyHex    = "9f86d081884c7d659a2feaa0c55ad015"
	keysNote  = "# Deploy\n\n## Keys\n\nThe deploy key is " + keyAWS + " and the deploy token is " + keyGitHub + ".\n\n" +
		"## Rotation " + keyHex + "\n\nThe deploy key rotates every ninety days.\n"
)

const (
	redactedOne = "Secret text was redacted before sending to the model: 1 value replaced with [redacted]. Add a safe pattern to redaction.allow to keep it."
	redactedN   = "Secret text was redacted before sending to the model: %d values replaced with [redacted]. Add a safe pattern to redaction.allow to keep it."
)

// offMachineChat points the configuration at srv under a name that is not
// on this machine.
func offMachineChat(srv *llmtest.Server) func(*config.Config) {
	endpoint := offMachine.Endpoint(srv.Handler())
	return func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = endpoint + "/v1"
	}
}

// keysDesk is a desk whose folder holds a note with secret values, and a
// fake endpoint that asks for the key the desk has.
func keysDesk(t *testing.T) (*desk, *llmtest.Server) {
	t.Helper()
	d := newDesk(t)
	d.write(d.notes, "keys.md", keysNote)
	srv := llmtest.NewServer()
	t.Cleanup(srv.Close)
	srv.Key = "sk-test"
	d.environ[llm.KeyEnvVar] = "sk-test"
	return d, srv
}

// sent is what an endpoint was sent in its chat requests: the last message
// of each re-ranking request and of each answer request, and every body.
func sent(t *testing.T, srv *llmtest.Server) (rerank, answer []string, bodies string) {
	t.Helper()
	for _, r := range srv.Requests() {
		if r.Path != "/v1/chat/completions" {
			continue
		}
		bodies += r.Body + "\n"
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
	return rerank, answer, bodies
}

// sources is the part of an answer request that holds the sources.
func sources(t *testing.T, prompt string) string {
	t.Helper()
	at := strings.LastIndex(prompt, "Question: ")
	if at < 0 {
		t.Fatalf("not a prompt: %q", prompt)
	}
	return prompt[:at]
}

func stderrLines(r result) []string {
	return strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n")
}

func hasLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

func warningsOf(t *testing.T, doc map[string]any) []string {
	t.Helper()
	list, ok := doc["warnings"].([]any)
	if !ok {
		t.Fatalf("warnings is %T", doc["warnings"])
	}
	out := make([]string, len(list))
	for i, w := range list {
		out[i], _ = w.(string)
	}
	return out
}

// 3.2, 3.3, 4.1: a question to an endpoint that is not on this machine
// sends the placeholder and not the values, says so on standard error and in
// the document with the count, and leaves the citations, the file, and the
// index as they were. The egress line and the prompt cost are those of the
// request that was sent.
func TestAskRedactsWhatLeavesTheMachine(t *testing.T) {
	d, srv := keysDesk(t)
	d.confirm(d.configure(offMachineChat(srv)))

	r := d.run("ask", "--json", "what is the deploy key")
	wantStatus(t, r, exitOK)
	_, answers, bodies := sent(t, srv)
	if len(answers) != 1 {
		t.Fatalf("%d answer requests", len(answers))
	}
	for _, secret := range []string{keyAWS, keyGitHub, keyHex} {
		if strings.Contains(bodies, secret) {
			t.Fatalf("a secret value was sent:\n%s", bodies)
		}
	}
	blocks := sources(t, answers[0])
	if !strings.Contains(blocks, "The deploy key is [redacted] and the deploy token is [redacted].") {
		t.Fatalf("sources:\n%s", blocks)
	}
	replaced := strings.Count(blocks, "[redacted]")
	if replaced < 3 {
		t.Fatalf("%d placeholders in the sources:\n%s", replaced, blocks)
	}
	// The reader is told, with the number, on standard error and in the
	// document, and in neither is there a value.
	want := fmt.Sprintf(redactedN, replaced)
	doc, _ := document(t, r.stdout)
	if !hasLine(stderrLines(r), "idxr: "+want) || !hasLine(warningsOf(t, doc), want) {
		t.Fatalf("no warning %q:\n%s\n%v", want, r.stderr, doc["warnings"])
	}
	for _, secret := range []string{keyAWS, keyGitHub, keyHex} {
		if strings.Contains(r.stderr, secret) || strings.Contains(strings.Join(warningsOf(t, doc), "\n"), secret) {
			t.Fatalf("a warning holds a secret value:\n%s", r.stderr)
		}
	}
	// A citation is local: it holds the passage as the index has it.
	if !strings.Contains(r.stdout, keyAWS) || !strings.Contains(r.stdout, keyGitHub) {
		t.Fatalf("the citations lost the passage text: %s", r.stdout)
	}
	// The file is as it was written.
	if data, _ := os.ReadFile(filepath.Join(d.notes, "keys.md")); string(data) != keysNote {
		t.Fatal("the note changed")
	}
	// The egress line and the prompt cost are those of the request sent:
	// the estimate of the messages the endpoint received.
	var body struct {
		Messages []llm.Message `json:"messages"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(bodies)), &body); err != nil {
		t.Fatal(err)
	}
	tokens := 16 // the margin of a prompt
	for _, m := range body.Messages {
		tokens += llm.Estimate(m.Content) + 4 // the framing of a message
	}
	tl, err := egress.Last(filepath.Join(d.base, "state", "idxr"))
	if err != nil || len(tl.Entries) != 1 {
		t.Fatalf("egress %+v %v", tl, err)
	}
	// The cost is counted by part and each part is rounded up, so it is the
	// recount of the whole or a few tokens above it, and never the far
	// larger count of the passages as the index has them.
	e, cost := tl.Entries[0], number(t, doc, "prompt_tokens")
	if e.Kind != egress.KindChat || e.Tokens != cost || cost < tokens || cost > tokens+8 {
		t.Fatalf("egress line %+v, document %d, request %d tokens", e, cost, tokens)
	}
	if unredacted := tokens + llm.Estimate(keyAWS+keyGitHub+keyHex) - 3*llm.Estimate("[redacted]"); cost >= unredacted {
		t.Fatalf("the cost %d is not below that of the passages as they are, %d", cost, unredacted)
	}

	// Asking again sends the same request: the index was not changed, and
	// the same values are replaced.
	r = d.run("ask", "--json", "--no-index", "what is the deploy key")
	wantStatus(t, r, exitOK)
	if _, again, _ := sent(t, srv); len(again) != 2 || again[1] != again[0] {
		t.Fatal("the second request differs from the first")
	}

	// The text form says the same, and --quiet does not hide it.
	for _, args := range [][]string{{"ask", "--no-index", "what is the deploy key"}, {"ask", "--no-index", "--quiet", "what is the deploy key"}} {
		r = d.run(args...)
		wantStatus(t, r, exitOK)
		if !hasLine(stderrLines(r), "idxr: "+want) {
			t.Fatalf("%v: no warning:\n%s", args, r.stderr)
		}
		for _, secret := range []string{keyAWS, keyGitHub, keyHex} {
			if strings.Contains(r.stderr, secret) {
				t.Fatalf("%v: standard error holds a secret value:\n%s", args, r.stderr)
			}
		}
		// The citation lines are local: a heading is shown as the file has it.
		if !strings.Contains(r.stdout, "Deploy / Rotation "+keyHex) {
			t.Fatalf("%v: the citation lost its heading:\n%s", args, r.stdout)
		}
	}
}

// 4.1: one value is named in the singular, exactly.
func TestAskRedactionWarningSingular(t *testing.T) {
	d, srv := keysDesk(t)
	d.write(d.notes, "keys.md", "# Deploy\n\nThe deploy key for the production account is "+keyAWS+".\n")
	d.confirm(d.configure(offMachineChat(srv)))
	r := d.run("ask", "--json", `file:"keys.md" what is the deploy key`)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if !hasLine(stderrLines(r), "idxr: "+redactedOne) || !hasLine(warningsOf(t, doc), redactedOne) {
		t.Fatalf("stderr:\n%s\nwarnings: %v", r.stderr, doc["warnings"])
	}
}

// 3.2, 4.1: a local model, and a remote endpoint at a loopback address, are
// sent the passages as they are, and nothing is said.
func TestAskDoesNotScanOnThisMachine(t *testing.T) {
	t.Run("local model", func(t *testing.T) {
		d := newDesk(t)
		d.write(d.notes, "keys.md", keysNote)
		srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
		defer srv.Close()
		d.configure(localChat(srv))
		r := d.run("ask", "--json", "what is the deploy key")
		wantStatus(t, r, exitOK)
		_, answers := chatBodies(t, srv)
		if len(answers) != 1 || !strings.Contains(sources(t, answers[0]), keyAWS) || strings.Contains(sources(t, answers[0]), "[redacted]") {
			t.Fatalf("sources: %v", answers)
		}
		if strings.Contains(r.stderr, "redacted") || strings.Contains(r.stdout, "redaction.allow") {
			t.Fatalf("a notice for a local model:\n%s", r.stderr)
		}
	})
	t.Run("loopback endpoint", func(t *testing.T) {
		d, srv := keysDesk(t)
		d.confirm(d.configure(remoteChat(srv)))
		r := d.run("ask", "--json", "what is the deploy key")
		wantStatus(t, r, exitOK)
		_, answers, _ := sent(t, srv)
		if len(answers) != 1 || !strings.Contains(sources(t, answers[0]), keyAWS) || !strings.Contains(sources(t, answers[0]), keyGitHub) ||
			strings.Contains(sources(t, answers[0]), "[redacted]") {
			t.Fatalf("sources: %v", answers)
		}
		if strings.Contains(r.stderr, "redacted") || strings.Contains(r.stdout, "redaction.allow") {
			t.Fatalf("a notice for a loopback endpoint:\n%s", r.stderr)
		}
	})
}

// 3.2, 3.3: with re-ranking on, both requests are redacted, and the count
// is the values replaced in the two.
func TestAskRedactsTheRerankRequest(t *testing.T) {
	d, srv := keysDesk(t)
	srv.Answer = func(messages []llmtest.ChatMessage) []string {
		if messages[0].Content == llm.RerankPrompt {
			n := strings.Count(messages[len(messages)-1].Content, "<passage number=")
			order := make([]string, n)
			for i := range order {
				order[i] = fmt.Sprint(i + 1)
			}
			return []string{"[" + strings.Join(order, ",") + "]"}
		}
		return llmtest.DefaultAnswer(messages)
	}
	d.confirm(d.configure(func(c *config.Config) { offMachineChat(srv)(c); c.Search.Rerank = config.RerankOn }))
	r := d.run("ask", "--json", "what is the deploy key")
	wantStatus(t, r, exitOK)
	reranks, answers, bodies := sent(t, srv)
	if len(reranks) != 1 || len(answers) != 1 {
		t.Fatalf("%d re-ranking requests, %d answers", len(reranks), len(answers))
	}
	for _, secret := range []string{keyAWS, keyGitHub, keyHex} {
		if strings.Contains(bodies, secret) {
			t.Fatalf("a secret value was sent:\n%s", bodies)
		}
	}
	doc, _ := document(t, r.stdout)
	if doc["reranked"] != true {
		t.Fatalf("not re-ranked: %s", r.stdout)
	}
	replaced := strings.Count(reranks[0], "[redacted]") + strings.Count(sources(t, answers[0]), "[redacted]")
	want := fmt.Sprintf(redactedN, replaced)
	if strings.Count(reranks[0], "[redacted]") < 3 || !hasLine(warningsOf(t, doc), want) || !hasLine(stderrLines(r), "idxr: "+want) {
		t.Fatalf("no warning %q:\n%s", want, r.stderr)
	}
	// The sentence is written once, with the final number.
	if n := strings.Count(r.stderr, "Secret text was redacted"); n != 1 {
		t.Fatalf("the warning was written %d times", n)
	}
	// Both requests are in the egress log with the tokens of what was sent.
	tl, err := egress.Last(filepath.Join(d.base, "state", "idxr"))
	if err != nil || len(tl.Entries) != 2 {
		t.Fatalf("egress %+v %v", tl, err)
	}
	for _, e := range tl.Entries {
		if e.Kind == egress.KindChat && e.Tokens != number(t, doc, "prompt_tokens") {
			t.Fatalf("egress line %+v, document %d", e, number(t, doc, "prompt_tokens"))
		}
	}
}

// 3.2: the allowlist of the configuration file reaches the scan: a value it
// matches whole is sent, and the others are not.
func TestAskHonoursTheAllowlistOfTheFile(t *testing.T) {
	d, srv := keysDesk(t)
	d.confirm(d.configure(func(c *config.Config) {
		offMachineChat(srv)(c)
		c.Redaction = &config.Redaction{Allow: []string{`AKIA[A-Z0-9]{9}EXAMPLE`, `ghp_`}}
	}))
	r := d.run("ask", "--json", "what is the deploy key")
	wantStatus(t, r, exitOK)
	_, answers, bodies := sent(t, srv)
	blocks := sources(t, answers[0])
	if !strings.Contains(blocks, "The deploy key is "+keyAWS+" and the deploy token is [redacted].") {
		t.Fatalf("sources:\n%s", blocks)
	}
	// The pattern that matches only the start of the token keeps nothing.
	if strings.Contains(bodies, keyGitHub) || strings.Contains(bodies, keyHex) {
		t.Fatal("a value the allowlist does not match whole was sent")
	}
	doc, _ := document(t, r.stdout)
	if want := fmt.Sprintf(redactedN, strings.Count(blocks, "[redacted]")); !hasLine(warningsOf(t, doc), want) {
		t.Fatalf("warnings %v, want %q", doc["warnings"], want)
	}
}

// 3.2: the allowlist of the configuration file also reaches the re-ranking
// request: a value it matches whole is sent there, and the others are not.
func TestAskHonoursTheAllowlistOfTheFileForReranking(t *testing.T) {
	d, srv := keysDesk(t)
	srv.Answer = func(messages []llmtest.ChatMessage) []string {
		if messages[0].Content == llm.RerankPrompt {
			n := strings.Count(messages[len(messages)-1].Content, "<passage number=")
			order := make([]string, n)
			for i := range order {
				order[i] = fmt.Sprint(i + 1)
			}
			return []string{"[" + strings.Join(order, ",") + "]"}
		}
		return llmtest.DefaultAnswer(messages)
	}
	d.confirm(d.configure(func(c *config.Config) {
		offMachineChat(srv)(c)
		c.Search.Rerank = config.RerankOn
		c.Redaction = &config.Redaction{Allow: []string{`AKIA[A-Z0-9]{9}EXAMPLE`, `ghp_`}}
	}))
	r := d.run("ask", "--json", "what is the deploy key")
	wantStatus(t, r, exitOK)
	reranks, answers, bodies := sent(t, srv)
	if len(reranks) != 1 || len(answers) != 1 {
		t.Fatalf("%d re-ranking requests, %d answers", len(reranks), len(answers))
	}
	for _, blocks := range []string{reranks[0], sources(t, answers[0])} {
		if !strings.Contains(blocks, keyAWS) || strings.Contains(blocks, keyGitHub) || !strings.Contains(blocks, "[redacted]") {
			t.Fatalf("the allowlist did not reach the request:\n%s", blocks)
		}
	}
	if strings.Contains(bodies, keyGitHub) || strings.Contains(bodies, keyHex) {
		t.Fatal("a value the allowlist does not match whole was sent")
	}
	doc, _ := document(t, r.stdout)
	if doc["reranked"] != true {
		t.Fatalf("not re-ranked: %s", r.stdout)
	}
	replaced := strings.Count(reranks[0], "[redacted]") + strings.Count(sources(t, answers[0]), "[redacted]")
	if want := fmt.Sprintf(redactedN, replaced); !hasLine(warningsOf(t, doc), want) {
		t.Fatalf("warnings %v, want %q", doc["warnings"], want)
	}
}

// 3.2: the question is sent as typed, and is not counted.
func TestAskSendsTheQuestionAsTyped(t *testing.T) {
	d, srv := keysDesk(t)
	d.write(d.notes, "keys.md", "# Deploy\n\nThe deploy key rotates every ninety days.\n")
	d.confirm(d.configure(offMachineChat(srv)))
	r := d.run("ask", "--json", "does the deploy key "+keyAWS+" rotate")
	wantStatus(t, r, exitOK)
	_, answers, _ := sent(t, srv)
	if len(answers) != 1 || !strings.HasSuffix(answers[0], "Question: does the deploy key "+keyAWS+" rotate") {
		t.Fatalf("the question was changed: %v", answers)
	}
	if strings.Contains(r.stderr, "redacted") {
		t.Fatalf("a question was counted:\n%s", r.stderr)
	}
}

// 4.1: whatever the question ends as after a redacted request, the warning
// is on standard error and in the document.
func TestAskWarnsWhateverTheQuestionEndsAs(t *testing.T) {
	warned := func(t *testing.T, r result) {
		t.Helper()
		doc, _ := document(t, r.stdout)
		found := false
		for _, w := range warningsOf(t, doc) {
			found = found || strings.HasPrefix(w, "Secret text was redacted before sending to the model: ")
		}
		if !found || !strings.Contains(r.stderr, "idxr: Secret text was redacted before sending to the model: ") {
			t.Fatalf("no warning:\n%s\n%s", r.stdout, r.stderr)
		}
		// The warning comes before the failure is reported.
		if at, end := strings.Index(r.stderr, "Secret text was redacted"), strings.LastIndex(r.stderr, "idxr: "); at > end {
			t.Fatalf("the warning is the last line:\n%s", r.stderr)
		}
		for _, secret := range []string{keyAWS, keyGitHub, keyHex} {
			if strings.Contains(r.stderr, secret) {
				t.Fatalf("standard error holds a secret value:\n%s", r.stderr)
			}
		}
	}
	t.Run("the model fails", func(t *testing.T) {
		d, srv := keysDesk(t)
		d.confirm(d.configure(offMachineChat(srv)))
		wantStatus(t, d.run("index", "--quiet"), exitOK)
		srv.Fail("/v1/chat/completions", 100, 400, "")
		r := d.run("ask", "--json", "--no-index", "what is the deploy key")
		wantStatus(t, r, exitFailure)
		if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeModelFailed {
			t.Fatalf("%s", r.stdout)
		}
		warned(t, r)
	})
	t.Run("the answer is cut off", func(t *testing.T) {
		d, srv := keysDesk(t)
		srv.Answer = func([]llmtest.ChatMessage) []string {
			return []string{"Hidden [1]. ", strings.Repeat("a", llm.MaxAnswerBytes)}
		}
		d.confirm(d.configure(offMachineChat(srv)))
		r := d.run("ask", "--json", "what is the deploy key")
		if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeTooLong {
			t.Fatalf("%s\n%s", r.stdout, r.stderr)
		}
		warned(t, r)
	})
	t.Run("the answer is stopped", func(t *testing.T) {
		d, srv := keysDesk(t)
		srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Hidden [1]. ", "never sent"} }
		srv.BlockAfter = 1
		d.confirm(d.configure(offMachineChat(srv)))
		wantStatus(t, d.run("index", "--quiet"), exitOK)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan result, 1)
		go func() {
			done <- d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGINT)}, "ask", "--json", "--no-index", "what is the deploy key")
		}()
		deadline := time.Now().Add(20 * time.Second)
		for srv.Count("/v1/chat/completions") == 0 {
			if time.Now().After(deadline) {
				t.Fatal("the model was never asked")
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond) // let the first token arrive
		cancel()
		r := <-done
		wantStatus(t, r, 130)
		if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeInterrupted {
			t.Fatalf("%s", r.stdout)
		}
		warned(t, r)
	})
	t.Run("stopped during the re-ranking call", func(t *testing.T) {
		// The passages are never reported: the question ends in the call.
		// The request had left, so the warning is still written.
		d, srv := keysDesk(t)
		srv.BlockAfter = 0
		block := make(chan struct{})
		srv.Answer = func(messages []llmtest.ChatMessage) []string {
			if messages[0].Content == llm.RerankPrompt {
				<-block
			}
			return []string{"never sent"}
		}
		defer close(block)
		d.confirm(d.configure(func(c *config.Config) { offMachineChat(srv)(c); c.Search.Rerank = config.RerankOn }))
		wantStatus(t, d.run("index", "--quiet"), exitOK)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan result, 1)
		go func() {
			done <- d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGINT)}, "ask", "--json", "--no-index", "what is the deploy key")
		}()
		deadline := time.Now().Add(20 * time.Second)
		for srv.Count("/v1/chat/completions") == 0 {
			if time.Now().After(deadline) {
				t.Fatal("the model was never asked")
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		r := <-done
		wantStatus(t, r, 130)
		doc, _ := document(t, r.stdout)
		if doc["outcome"] != outcomeInterrupted || len(doc["citations"].([]any)) != 0 {
			t.Fatalf("%s", r.stdout)
		}
		warned(t, r)
	})
	t.Run("no room after a re-ranking request", func(t *testing.T) {
		d, srv := keysDesk(t)
		// A long section: the re-ranking request shows its first 600
		// characters and fits; whole, no passage of it fits the prompt.
		d.write(d.notes, "keys.md", "# Deploy\n\nThe deploy key is "+keyAWS+". "+strings.Repeat("The deploy key rotates. ", 60)+"\n\n"+
			"# Other\n\nThe deploy key backup is "+keyGitHub+". "+strings.Repeat("The deploy key is kept. ", 60)+"\n")
		srv.Answer = func(messages []llmtest.ChatMessage) []string {
			if messages[0].Content == llm.RerankPrompt {
				return []string{"[1,2]"}
			}
			return []string{"never sent"}
		}
		d.confirm(d.configure(func(c *config.Config) {
			offMachineChat(srv)(c)
			c.Search.Rerank, c.Chat.ContextTokens = config.RerankOn, 1100
		}))
		r := d.run("ask", "--json", `file:"keys.md" what is the deploy key`)
		doc, _ := document(t, r.stdout)
		reranks, answers, _ := sent(t, srv)
		if doc["outcome"] != outcomeNoRoom || len(reranks) != 1 || len(answers) != 0 {
			t.Fatalf("%d re-ranking requests, %d answers: %s\n%s", len(reranks), len(answers), r.stdout, r.stderr)
		}
		wantStatus(t, r, exitNoPassage)
		warned(t, r)
		if want := fmt.Sprintf(redactedN, 2); !hasLine(warningsOf(t, doc), want) {
			t.Fatalf("warnings %v", doc["warnings"])
		}
	})
	t.Run("nothing to redact", func(t *testing.T) {
		d, srv := keysDesk(t)
		d.confirm(d.configure(offMachineChat(srv)))
		r := d.run("ask", "--json", `file:"pricing.md" pricing floor`)
		wantStatus(t, r, exitOK)
		if doc, _ := document(t, r.stdout); len(warningsOf(t, doc)) != 0 || strings.Contains(r.stderr, "redacted") {
			t.Fatalf("a notice without a redaction:\n%s\n%s", r.stdout, r.stderr)
		}
	})
}

// 3.2: a stored conversation keeps the place of each citation and the
// answer; no passage text, replaced or not, is in the store.
func TestAskSessionStoresNoPassageText(t *testing.T) {
	d, srv := keysDesk(t)
	d.confirm(d.configure(offMachineChat(srv)))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	id := d.seed(d.store(), d.notes, config.DefaultWorkspace, sessionStart, pricingExchange())
	r := d.run("ask", "--json", "--no-index", "--session", id, "what is the deploy key")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["session"] != id {
		t.Fatalf("%s", r.stdout)
	}
	shown := d.run("sessions", "show", "--json", id)
	wantStatus(t, shown, exitOK)
	if !strings.Contains(shown.stdout, "keys.md") || !strings.Contains(shown.stdout, "The notes cover this") {
		t.Fatalf("the exchange lost its citation place or its answer: %s", shown.stdout)
	}
	entries, err := os.ReadDir(filepath.Join(d.base, "state", "idxr"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(d.base, "state", "idxr", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{keyAWS, keyGitHub, keyHex, "The deploy key is"} {
			if strings.Contains(string(data), text) {
				t.Fatalf("%s holds passage text", e.Name())
			}
		}
	}
}

// 3.2: a remote embedding batch is not scanned by this change: the passages
// are embedded as they are.
func TestRemoteEmbeddingsAreNotScanned(t *testing.T) {
	d, srv := keysDesk(t)
	endpoint := offMachine.Endpoint(srv.Handler())
	d.confirm(d.configure(func(c *config.Config) {
		c.Remote.URL = endpoint + "/v1"
		c.Search.Mode, c.Search.EmbeddingBackend = config.SearchHybrid, config.EmbedRemote
		c.Search.RemoteEmbeddingModel = "embed-test"
	}))
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	batches := ""
	for _, r := range srv.Requests() {
		if r.Path == "/v1/embeddings" {
			batches += r.Body
		}
	}
	if !strings.Contains(batches, keyAWS) || strings.Contains(batches, "[redacted]") {
		t.Fatalf("the embedding batch was changed: %.300s", batches)
	}
}

// 2.2: idxr config shows the allowlist as a count, and its document carries
// the list when the file sets the section.
func TestConfigShowsTheAllowlist(t *testing.T) {
	d := newDesk(t)
	row := func(r result) string {
		for _, line := range strings.Split(r.stdout, "\n") {
			if strings.HasPrefix(line, "redaction ") {
				return line
			}
		}
		return ""
	}
	section := func(t *testing.T) (any, bool) {
		t.Helper()
		r := d.run("config", "--json")
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		v, ok := doc["config"].(map[string]any)["redaction"]
		return v, ok
	}
	cases := []struct {
		name    string
		section string // the redaction member of the file, or "" for none
		row     string
		// list is the allow list of the document, or nil for no section.
		list []any
	}{
		{"absent", ``, "allow none (default)", nil},
		{"null", `"redaction": null,`, "allow none (default)", nil},
		{"empty section", `"redaction": {},`, "allow none (default)", []any{}},
		{"null list", `"redaction": {"allow": null},`, "allow none (default)", []any{}},
		{"empty list", `"redaction": {"allow": []},`, "allow none (default)", []any{}},
		{"one", `"redaction": {"allow": ["AKIA[A-Z0-9]{9}EXAMPLE"]},`, "allow 1 pattern", []any{"AKIA[A-Z0-9]{9}EXAMPLE"}},
		{"two", `"redaction": {"allow": ["a+", "(?i)b|c"]},`, "allow 2 patterns", []any{"a+", "(?i)b|c"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := `{"version": 2, ` + c.section + ` "workspaces": [{"name": "default", "folder": ` + quoted(d.notes) + `}], "active": "default"}`
			if err := os.MkdirAll(filepath.Dir(d.cfgPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(d.cfgPath, []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
			r := d.run("config")
			wantStatus(t, r, exitOK)
			if got := row(r); got != "redaction      "+c.row {
				t.Fatalf("row %q, want %q", got, c.row)
			}
			got, ok := section(t)
			if c.list == nil {
				if ok {
					t.Fatalf("the document holds a redaction key: %v", got)
				}
				return
			}
			if !ok || !reflect.DeepEqual(got, map[string]any{"allow": c.list}) {
				t.Fatalf("document section %v (%v), want allow %v", got, ok, c.list)
			}
		})
	}
}

// quoted is s as a JSON string.
func quoted(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// 2.2: a file with an invalid allowlist fails to load like any other
// invalid setting: status 1, the key named, the pattern not quoted, and in
// the document an error, a null config, and no problem.
func TestConfigRefusesAnInvalidAllowlist(t *testing.T) {
	d := newDesk(t)
	const marker = "SECRETPATTERN"
	long := strings.Repeat("a", 257)
	many := strings.Repeat(`"a",`, 100) + `"a"`
	cases := []struct{ name, section, want string }{
		{"not an object", `"redaction": "` + marker + `"`, "redaction.allow"},
		{"a list", `"redaction": ["` + marker + `"]`, "redaction.allow"},
		{"allow is not a list", `"redaction": {"allow": "` + marker + `"}`, "redaction.allow is not a list"},
		{"allow is an object", `"redaction": {"allow": {"` + marker + `": 1}}`, "redaction.allow is not a list"},
		{"an entry is a number", `"redaction": {"allow": ["a", 7]}`, "redaction.allow entry 2 is not a string"},
		{"an entry is null", `"redaction": {"allow": [null]}`, "redaction.allow entry 1 is not a string"},
		{"an entry is a list", `"redaction": {"allow": [["` + marker + `"]]}`, "redaction.allow entry 1 is not a string"},
		{"an empty entry", `"redaction": {"allow": ["a", ""]}`, "redaction.allow entry 2 is empty"},
		{"a long entry", `"redaction": {"allow": ["` + long + `"]}`, "redaction.allow entry 1 is longer than 256 bytes"},
		{"an invalid pattern", `"redaction": {"allow": ["` + marker + `("]}`, "redaction.allow entry 1 is not a valid regular expression"},
		{"too many", `"redaction": {"allow": [` + many + `]}`, "redaction.allow holds 101 patterns, and the most is 100"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := `{"version": 2, ` + c.section + `, "workspaces": [{"name": "default", "folder": ` + quoted(d.notes) + `}], "active": "default"}`
			if err := os.MkdirAll(filepath.Dir(d.cfgPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(d.cfgPath, []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"config"}, {"config", "--json"}, {"config", "set", "--rerank", "on"}, {"ask", "q"}, {"index"}} {
				r := d.run(args...)
				wantStatus(t, r, exitFailure)
				if !strings.Contains(r.stderr, c.want) {
					t.Fatalf("%v: standard error does not say %q:\n%s", args, c.want, r.stderr)
				}
				if strings.Contains(r.stderr, marker) || strings.Contains(r.stdout, marker) || strings.Contains(r.stderr, "aaaa") {
					t.Fatalf("%v: the output quotes the file:\n%s%s", args, r.stdout, r.stderr)
				}
			}
			r := d.run("config", "--json")
			doc, _ := document(t, r.stdout)
			if doc["config"] != nil || !strings.Contains(doc["error"].(string), "redaction.allow") || len(doc["problems"].([]any)) != 0 || doc["ok"] != false {
				t.Fatalf("%s", r.stdout)
			}
			// Nothing was written over the file.
			if data, _ := os.ReadFile(d.cfgPath); string(data) != file {
				t.Fatal("the file changed")
			}
		})
	}
}

// 2.1: config set keeps the section as it is, whatever it writes.
func TestConfigSetKeepsTheAllowlist(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) {
		c.Redaction = &config.Redaction{Allow: []string{`AKIA[A-Z0-9]{9}EXAMPLE`, `(?i)b|c`}}
	})
	wantStatus(t, d.run("config", "set", "--rerank", "on", "--context-tokens", "4096"), exitOK)
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Reranks() || !reflect.DeepEqual(cfg.RedactionAllow(), []string{`AKIA[A-Z0-9]{9}EXAMPLE`, `(?i)b|c`}) {
		t.Fatalf("%+v", cfg.Redaction)
	}
	// A file without the section stays without it.
	if err := os.Remove(d.cfgPath); err != nil {
		t.Fatal(err)
	}
	d.configure(nil)
	wantStatus(t, d.run("config", "set", "--rerank", "on"), exitOK)
	if data, _ := os.ReadFile(d.cfgPath); strings.Contains(string(data), "redaction") {
		t.Fatalf("a section was added:\n%s", data)
	}
	// There is no flag and no variable for it.
	r := d.run("config", "set", "--redaction-allow", "x")
	wantStatus(t, r, exitUsage)
	for _, name := range config.EnvNames() {
		if strings.Contains(strings.ToLower(name), "redact") {
			t.Fatalf("a variable sets the allowlist: %s", name)
		}
	}
}

// 4.2: the help of ask and of config say what the reader needs to know.
func TestRedactionHelp(t *testing.T) {
	for _, want := range []string{"[redacted]", "redaction.allow", "not on this machine", "Secret text was redacted before sending to the model",
		"question", "--quiet"} {
		if !strings.Contains(askHelp, want) {
			t.Errorf("idxr ask --help does not say %q", want)
		}
	}
	for _, want := range []string{"redaction.allow", "regular expression", "whole", "100", "256", "[redacted]"} {
		if !strings.Contains(configHelp, want) || !strings.Contains(configSetHelp, want) {
			t.Errorf("idxr config --help does not say %q", want)
		}
	}
}

// 5.1: the real binary, as a process, reaching an endpoint that is not on
// this machine: no secret value is in anything it sends, and the reader is
// told.
func TestProcessAskRedacts(t *testing.T) {
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	endpoint := offMachine.Endpoint(srv.Handler())
	configure := func(c *config.Config) {
		c.Chat.Backend, c.Chat.RemoteModel = config.ChatRemote, "gpt-test"
		c.Remote.URL = endpoint + "/v1"
		c.Redaction = &config.Redaction{Allow: []string{keyHex}}
	}
	m := newMachine(t, func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "keys.md"), []byte(keysNote), 0o644); err != nil {
			t.Fatal(err)
		}
	}, configure)
	m.env = append(m.env, offMachine.Environ()...)
	m.env = append(m.env, llm.KeyEnvVar+"=sk-test")
	// The confirmation the setup screen would have recorded for the folder.
	path := filepath.Join(m.base, "config", "idxr", "config.json")
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := idxsession.Open(idxsession.Options{ConfigPath: path, CacheBase: filepath.Join(m.base, "cache", "idxr"),
		Config: &cfg, Confirmed: true,
		Getenv:     func(k string) string { return map[string]string{llm.KeyEnvVar: "sk-test"}[k] },
		SecretsFor: func(string) llm.SecretStore { return &llm.MemorySecrets{} }})
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()

	r := m.wait(m.start("", "ask", "--json", "what is the deploy key"))
	wantStatus(t, r, exitOK)
	_, answers, bodies := sent(t, srv)
	if len(answers) != 1 {
		t.Fatalf("%d answer requests\n%s", len(answers), r.stderr)
	}
	if strings.Contains(bodies, keyAWS) || strings.Contains(bodies, keyGitHub) {
		t.Fatalf("a secret value was sent:\n%s", bodies)
	}
	// The allowlisted value is sent, and is not counted.
	blocks := sources(t, answers[0])
	if !strings.Contains(blocks, keyHex) || strings.Count(blocks, "[redacted]") != 2 {
		t.Fatalf("sources:\n%s", blocks)
	}
	doc, _ := document(t, r.stdout)
	want := fmt.Sprintf(redactedN, 2)
	if !hasLine(warningsOf(t, doc), want) || !hasLine(stderrLines(r), "idxr: "+want) {
		t.Fatalf("no warning %q:\n%s", want, r.stderr)
	}
	for _, req := range srv.Requests() {
		if req.Auth != "Bearer sk-test" {
			t.Fatalf("request to %s without the key", req.Path)
		}
	}
}
