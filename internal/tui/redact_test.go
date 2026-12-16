package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// secret-redaction in the terminal chat. The remote endpoint of these tests
// is reached under a name that is not this machine's (see
// llmtest.OffMachine): an endpoint at 127.0.0.1 is on this machine and is
// not scanned.

// Made-up values, assembled from pieces so that no line of this file holds
// something a secret scanner would report.
var (
	keyAWS    = "AKIA" + "IOSFODNN7EXAMPLE"
	keyGitHub = "gh" + "p_" + "16C7e42F292c6912E7710c838347Ae178B4a"
	keysNote  = "# Vault\n\n## Tokens\n\nThe vault token is " + keyAWS + " and the vault backup token is " + keyGitHub + ".\n\n" +
		"## Rotation\n\nThe vault token rotates every ninety days.\n"
)

const redactionStart = "Secret text was redacted before sending to the model: "

// remoteWorld is a world whose folder holds a note with secret values and
// whose chat backend is a fake API endpoint, at a name that is not on this
// machine unless near is set. The harness is at the chat, with the
// configuration confirmed in the setup screen.
func remoteWorld(t *testing.T, near bool, change func(*config.Config)) (*world, *harness, *llmtest.Server) {
	t.Helper()
	needPdftotext(t)
	w := newWorld(t)
	w.write("vault.md", keysNote)
	srv := llmtest.NewServer()
	t.Cleanup(srv.Close)
	srv.Key = "sk-env-cccccccccccccccccccccccc"
	w.environ["IDXR_API_KEY"] = srv.Key
	endpoint := srv.URL
	if !near {
		endpoint = offMachine.Endpoint(srv.Handler())
	}
	w.configure(func(c *config.Config) {
		c.Remote.URL = endpoint + "/v1"
		c.Chat.Backend, c.Chat.RemoteModel = config.ChatRemote, "gpt-test"
		if change != nil {
			change(c)
		}
	})
	h := w.start(100, 44)
	h.untilScreen("has not been confirmed here")
	h.confirmSetup()
	h.untilChat()
	h.until("the first indexing run", func() bool { return !h.app.idxRunning })
	return w, h, srv
}

// chatsSent is what the endpoint was sent in its chat requests: the last
// message of each re-ranking request and of each answer request, and every
// body.
func chatsSent(t *testing.T, srv *llmtest.Server) (rerank, answer []string, bodies string) {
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

// redactionNotes are the redaction notes of an exchange.
func redactionNotes(ex *exchange) []string {
	var out []string
	for _, n := range ex.notes {
		if strings.HasPrefix(n.text, redactionStart) {
			out = append(out, n.text)
		}
	}
	return out
}

func redactionNote(n int) string {
	values := fmt.Sprintf("%d values", n)
	if n == 1 {
		values = "1 value"
	}
	return redactionStart + values + " replaced with [redacted]. Add a safe pattern to redaction.allow to keep it."
}

// 3.2, 4.1: a question to an endpoint that is not on this machine sends the
// placeholder and not the values, and the exchange shows a note with the
// number. The citations, the source view, and the stored conversation are
// as they would be without the scan.
func TestChatRedactsWhatLeavesTheMachine(t *testing.T) {
	w, h, srv := remoteWorld(t, false, nil)
	ex := h.ask("what is the vault token")
	if ex.body != bodyProse {
		t.Fatalf("body %v: %v", ex.body, noteTexts(ex))
	}
	_, answers, bodies := chatsSent(t, srv)
	if len(answers) != 1 {
		t.Fatalf("%d answer requests", len(answers))
	}
	if strings.Contains(bodies, keyAWS) || strings.Contains(bodies, keyGitHub) {
		t.Fatalf("a secret value was sent:\n%s", bodies)
	}
	if !strings.Contains(answers[0], "The vault token is [redacted] and the vault backup token is [redacted].") {
		t.Fatalf("prompt:\n%s", answers[0])
	}
	replaced := strings.Count(answers[0][:strings.LastIndex(answers[0], "Question: ")], "[redacted]")
	notes := redactionNotes(ex)
	if len(notes) != 1 || notes[0] != redactionNote(replaced) || replaced != 2 {
		t.Fatalf("notes %q for %d replacements", notes, replaced)
	}
	// The note is on the screen, as a warning, and holds no value.
	screen := h.screen()
	if !strings.Contains(flat(screen), "! "+redactionNote(replaced)) {
		t.Fatalf("the screen lacks the note:\n%s", screen)
	}
	if strings.Contains(screen, keyAWS) || strings.Contains(screen, keyGitHub) {
		t.Fatalf("the chat screen shows a secret value:\n%s", screen)
	}
	checkWidth(t, screen, 100)

	// The hits are the passages as the index has them, and the source view
	// shows the file as it is.
	found := false
	for _, hit := range ex.hits {
		found = found || strings.Contains(hit.Text, keyAWS)
		if strings.Contains(hit.Text, "[redacted]") {
			t.Fatalf("a hit was changed: %q", hit.Text)
		}
	}
	if !found {
		t.Fatal("no hit holds the passage with the key")
	}
	h.keys("tab")
	h.openSourceView()
	if view := h.screen(); !strings.Contains(view, keyAWS) || strings.Contains(view, "[redacted]") {
		t.Fatalf("the source view does not show the file as it is:\n%s", view)
	}
	h.keys("esc")
	if data, _ := os.ReadFile(filepath.Join(w.notes, "vault.md")); string(data) != keysNote {
		t.Fatal("the note changed")
	}

	// The stored conversation holds the place and the answer, and no
	// passage text.
	h.saved(ex)
	stored := w.exchangesOf(ex.conv.id)
	if len(stored) != 1 || len(stored[0].Citations) == 0 || stored[0].Citations[0].Path != "vault.md" || !strings.Contains(stored[0].Answer, "The notes cover this") {
		t.Fatalf("stored %+v", stored)
	}
	entries, err := os.ReadDir(w.env.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, _ := os.ReadFile(filepath.Join(w.env.StateDir, e.Name()))
		for _, text := range []string{keyAWS, keyGitHub, "The vault token is"} {
			if strings.Contains(string(data), text) {
				t.Fatalf("%s holds passage text", e.Name())
			}
		}
	}

	// Asking again replaces the same values, and each exchange has its note.
	h.keys("esc") // back to the question field
	if h.app.focus != focusInput {
		t.Fatal("the question field is not focused")
	}
	again := h.ask("what is the vault token")
	if got := redactionNotes(again); again == ex || len(got) != 1 || got[0] != redactionNote(replaced) {
		t.Fatalf("notes of the second exchange %q", got)
	}
	if _, answers, _ := chatsSent(t, srv); len(answers) != 2 || strings.Contains(answers[1], keyAWS) {
		t.Fatal("the second request holds a value")
	}
}

// 4.1: a question with nothing to replace shows no note.
func TestChatWithoutRedactionShowsNoNote(t *testing.T) {
	_, h, _ := remoteWorld(t, false, nil)
	ex := h.ask("what did we decide about pricing")
	if ex.body != bodyProse || len(redactionNotes(ex)) != 0 || strings.Contains(h.screen(), "redacted") {
		t.Fatalf("notes %q", noteTexts(ex))
	}
}

// 3.2, 4.1: a local model, and a remote endpoint at a loopback address, are
// sent the passages as they are and show no note.
func TestChatDoesNotScanOnThisMachine(t *testing.T) {
	t.Run("local model", func(t *testing.T) {
		needPdftotext(t)
		w, srv := localWorld(t)
		w.write("vault.md", keysNote)
		h := w.start(100, 44)
		h.untilChat()
		ex := h.ask("what is the vault token")
		if body := lastPrompt(t, srv); !strings.Contains(body, keyAWS) || strings.Contains(body, "the vault token is [redacted]") {
			t.Fatalf("prompt: %s", body)
		}
		if len(redactionNotes(ex)) != 0 || strings.Contains(h.screen(), "Secret text") {
			t.Fatalf("notes %q", noteTexts(ex))
		}
	})
	t.Run("loopback endpoint", func(t *testing.T) {
		_, h, srv := remoteWorld(t, true, nil)
		ex := h.ask("what is the vault token")
		_, answers, _ := chatsSent(t, srv)
		if len(answers) != 1 || !strings.Contains(answers[0], "The vault token is "+keyAWS) || strings.Contains(answers[0], "[redacted]") {
			t.Fatalf("prompt: %v", answers)
		}
		if len(redactionNotes(ex)) != 0 || strings.Contains(h.screen(), "Secret text") {
			t.Fatalf("notes %q", noteTexts(ex))
		}
	})
}

// 4.1: an answer the user stops keeps the note.
func TestStoppedAnswerKeepsTheRedactionNote(t *testing.T) {
	_, h, srv := remoteWorld(t, false, nil)
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func([]llmtest.ChatMessage) []string { return []string{"The vault ", "never ", "seen"} }
		s.BlockAfter = 1
	})
	h.typeText("what is the vault token")
	h.keys("enter")
	h.until("the first token", func() bool { return h.app.current != nil && h.app.current.raw == "The vault " })
	// The note is there while the answer is being written: it came with the
	// passages, before the first token.
	if got := redactionNotes(h.app.current); len(got) != 1 || got[0] != redactionNote(2) || !strings.Contains(flat(h.screen()), redactionNote(2)) {
		t.Fatalf("notes while the answer streams: %q\n%s", noteTexts(h.app.current), h.screen())
	}
	h.keys("esc")
	h.settle()
	ex := h.lastExchange()
	screen := flat(h.screen())
	if !ex.partial || !strings.Contains(screen, "Stopped. The text above is partial.") {
		t.Fatalf("not stopped: %q", noteTexts(ex))
	}
	if got := redactionNotes(ex); len(got) != 1 || got[0] != redactionNote(2) || !strings.Contains(screen, redactionNote(2)) {
		t.Fatalf("notes %q\n%s", noteTexts(ex), h.screen())
	}
}

// 4.1: a failure of the model after a redacted prompt keeps the note.
func TestModelFailureKeepsTheRedactionNote(t *testing.T) {
	_, h, srv := remoteWorld(t, false, nil)
	srv.Fail("/v1/chat/completions", 100, 400, "")
	ex := h.ask("what is the vault token")
	if ex.body != bodyPassages || !strings.Contains(flat(h.screen()), "The chat model failed") {
		t.Fatalf("body %v: %q", ex.body, noteTexts(ex))
	}
	if got := redactionNotes(ex); len(got) != 1 || got[0] != redactionNote(2) {
		t.Fatalf("notes %q", noteTexts(ex))
	}
}

// 3.3, 4.1: with re-ranking on, both requests are redacted, and the exchange
// has one note, with the number of values replaced in the two.
func TestChatRedactsTheRerankRequest(t *testing.T) {
	_, h, srv := remoteWorld(t, false, func(c *config.Config) { c.Search.Rerank = config.RerankOn })
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func(messages []llmtest.ChatMessage) []string {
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
	})
	ex := h.ask("what is the vault token")
	reranks, answers, bodies := chatsSent(t, srv)
	if len(reranks) != 1 || len(answers) != 1 || strings.Contains(bodies, keyAWS) || strings.Contains(bodies, keyGitHub) {
		t.Fatalf("%d re-ranking requests, %d answers", len(reranks), len(answers))
	}
	total := strings.Count(reranks[0], "[redacted]") + strings.Count(answers[0][:strings.LastIndex(answers[0], "Question: ")], "[redacted]")
	if got := redactionNotes(ex); len(got) != 1 || got[0] != redactionNote(total) || total != 4 {
		t.Fatalf("notes %q for %d replacements", got, total)
	}
}

// 4.1: a question stopped during the re-ranking call never reports its
// passages. The request had left, so the exchange still has the note.
func TestStopDuringRerankKeepsTheRedactionNote(t *testing.T) {
	_, h, srv := remoteWorld(t, false, func(c *config.Config) { c.Search.Rerank = config.RerankOn })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	srv.Set(func(s *llmtest.Server) {
		s.Answer = func(messages []llmtest.ChatMessage) []string {
			if messages[0].Content == llm.RerankPrompt {
				<-release
			}
			return []string{"never sent"}
		}
	})
	h.typeText("what is the vault token")
	h.keys("enter")
	h.until("the re-ranking request", func() bool { return srv.Count("/v1/chat/completions") == 1 })
	if h.app.current == nil || len(h.app.current.hits) != 0 {
		t.Fatal("the passages were reported before the re-ranking call returned")
	}
	h.keys("esc")
	h.settle()
	ex := h.lastExchange()
	reranks, answers, bodies := chatsSent(t, srv)
	if len(reranks) != 1 || len(answers) != 0 || strings.Contains(bodies, keyAWS) {
		t.Fatalf("%d re-ranking requests, %d answers", len(reranks), len(answers))
	}
	want := redactionNote(strings.Count(reranks[0], "[redacted]"))
	if got := redactionNotes(ex); len(got) != 1 || got[0] != want || !strings.Contains(flat(h.screen()), want) {
		t.Fatalf("notes %q, want %q\n%s", noteTexts(ex), want, h.screen())
	}
}

// 3.2: the scan follows the configuration the session was given last: a
// switch to a local model turns it off, and a switch back turns it on.
func TestChatFollowsTheBackendInUse(t *testing.T) {
	_, h, srv := remoteWorld(t, false, nil)
	if ex := h.ask("what is the vault token"); len(redactionNotes(ex)) != 1 {
		t.Fatalf("notes %q", noteTexts(ex))
	}
	local := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10))
	t.Cleanup(local.Close)
	far := h.app.cfg
	near := far
	near.Local.URL, near.Chat.Backend, near.Chat.LocalModel = local.URL, config.ChatLocal, "qwen2.5-coder:3b"
	if err := h.app.sess.Apply(near, true); err != nil {
		t.Fatal(err)
	}
	h.app.be.chat = h.app.sess.Chat
	ex := h.ask("what is the vault token")
	if body := lastPrompt(t, local); !strings.Contains(body, keyAWS) {
		t.Fatalf("the local prompt was changed: %s", body)
	}
	if len(redactionNotes(ex)) != 0 {
		t.Fatalf("a note for a local model: %q", noteTexts(ex))
	}
	if err := h.app.sess.Apply(far, true); err != nil {
		t.Fatal(err)
	}
	h.app.be.chat = h.app.sess.Chat
	if ex := h.ask("what is the vault token"); len(redactionNotes(ex)) != 1 {
		t.Fatalf("notes %q", noteTexts(ex))
	}
	if _, _, bodies := chatsSent(t, srv); strings.Contains(bodies, keyAWS) || strings.Contains(bodies, keyGitHub) {
		t.Fatal("a secret value was sent to the endpoint")
	}
}

// 4.1: one note per exchange: a later, larger number replaces the text of
// the note, and nothing else changes it.
func TestNoteRedactionKeepsOneNote(t *testing.T) {
	a := &App{}
	ex := &exchange{}
	a.noteRedaction(ex, 0)
	if len(ex.notes) != 0 {
		t.Fatal("a note for no redaction")
	}
	a.noteRedaction(ex, 2)
	ex.notes = append(ex.notes, note{noteInfo, "another"})
	a.noteRedaction(ex, 2)
	a.noteRedaction(ex, 1)
	a.noteRedaction(ex, 5)
	a.noteRedaction(ex, 0)
	if got := noteTexts(ex); len(got) != 2 || got[0] != redactionNote(5) || got[1] != "another" || ex.redacted != 5 {
		t.Fatalf("%q", got)
	}
	if ex.notes[0].level != noteWarn {
		t.Fatal("the note is not a warning")
	}
}
