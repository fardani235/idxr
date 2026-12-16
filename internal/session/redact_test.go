package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/egress"
)

// A made-up access key ID, assembled so no line holds a key shape.
var testKey = "AKIA" + "IOSFODNN7EXAMPLE"

// redacts reports whether the session's redactor replaces the test key.
func redacts(s *Session) bool {
	r := s.Redactor()
	if r == nil {
		return false
	}
	out, marks := r.RedactMarked("the key " + testKey)
	return len(marks) == 1 && out == "the key [redacted]"
}

// 3.2: a remote chat that is not on this machine has a redactor, and it is
// the one the allowlist of the configuration built.
func TestRemoteChatIsRedacted(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	s := openConfirmed(t, w, w.configure(remote), "")
	if s.Chat == nil || !redacts(s) {
		t.Fatalf("chat %v, redactor %v", s.Chat, s.Redactor())
	}
	s.Close()
	if s.Redactor() != nil {
		t.Fatal("a closed session has a redactor")
	}

	cfg := w.configure(func(c *config.Config) {
		remote(c)
		c.Redaction = &config.Redaction{Allow: []string{`AKIA[A-Z0-9]{9}EXAMPLE`}}
	})
	s = openConfirmed(t, w, cfg, "")
	out, marks := s.Redactor().RedactMarked("docs " + testKey + " prod AKIA" + "Y34FZKBOKMUTVV7A")
	if out != "docs "+testKey+" prod [redacted]" || len(marks) != 1 {
		t.Fatalf("%q %v", out, marks)
	}
}

// 3.2: the allowlist is read from the file: a session opened from the file,
// as the commands open it, scans with it.
func TestAllowlistOfTheFileReachesTheSession(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	cfg := w.configure(func(c *config.Config) {
		remote(c)
		c.Redaction = &config.Redaction{Allow: []string{`AKIA[A-Z0-9]{9}EXAMPLE`}}
	})
	openConfirmed(t, w, cfg, "").Close()
	s, err := Open(w.options()) // from the file, with the confirmation on record
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if out, marks := s.Redactor().RedactMarked(testKey + " 9f86d081884c7d659a2feaa0c55ad015"); out != testKey+" [redacted]" || len(marks) != 1 {
		t.Fatalf("%q %v", out, marks)
	}
}

// 3.2: nothing on this machine is scanned: no chat, a local chat, a local
// chat with remote embeddings, and a remote endpoint at a loopback address.
func TestNothingOnThisMachineIsRedacted(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	for name, fn := range map[string]func(*config.Config){
		"no chat":    nil,
		"local chat": func(c *config.Config) { c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen-test" },
		"local chat, remote embeddings": func(c *config.Config) {
			c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen-test"
			remoteEmbeddings(c)
		},
		"no chat, remote embeddings": remoteEmbeddings,
	} {
		s := openConfirmed(t, w, w.configure(fn), "")
		if s.Redactor() != nil {
			t.Fatalf("%s: a redactor", name)
		}
		s.Close()
	}
	for _, url := range []string{"http://127.0.0.1:9/v1", "http://localhost:9/v1", "https://[::1]:9/v1", "https://LOCALHOST/v1"} {
		s := openConfirmed(t, w, w.configure(func(c *config.Config) { remote(c); c.Remote.URL = url }), "")
		if s.Chat == nil {
			t.Fatalf("%s: no chat: %+v", url, s.Notes)
		}
		if s.Redactor() != nil {
			t.Fatalf("%s: a loopback endpoint has a redactor", url)
		}
		s.Close()
	}
}

// 3.2: the redactor does not depend on the egress log or on a state
// directory: without one there is no recorder, and the scan is still on.
func TestRedactorNeedsNoStateDirectory(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	// A state directory that cannot be one: a file is in its place.
	blocked := filepath.Join(w.base, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := w.configure(remote)
	opts := w.options()
	opts.StateDir = filepath.Join(blocked, "idxr")
	opts.Config, opts.Confirmed = &cfg, true
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Chat == nil || !redacts(s) {
		t.Fatal("no redactor without a usable state directory")
	}
	// Whatever the recorder does with a directory it cannot write, nothing
	// was logged, and the scan did not wait for it.
	if rec := s.ChatRecorder(); rec != nil {
		rec.Record(egress.KindChat, "gpt-test", 1, 1, "q")
	}
	if _, err := os.Stat(filepath.Join(blocked, "idxr", egress.FileName)); err == nil {
		t.Fatal("a log was written under a file")
	}
}

// 3.2: every Apply decides again. A switch from a local model to the remote
// endpoint turns the scan on, a switch back turns it off, and a
// configuration that is refused leaves neither a chat nor a redactor.
func TestApplyRebuildsTheRedactor(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	local := w.configure(func(c *config.Config) { c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen-test" })
	s := openConfirmed(t, w, local, "")
	if s.Redactor() != nil {
		t.Fatal("a local chat has a redactor")
	}
	far := local
	remote(&far)
	if err := s.Apply(far, true); err != nil {
		t.Fatal(err)
	}
	if s.Chat == nil || !redacts(s) {
		t.Fatal("the switch to the remote endpoint did not turn the scan on")
	}
	// A new allowlist takes effect with the next Apply.
	allowed := far
	allowed.Redaction = &config.Redaction{Allow: []string{`AKIA[A-Z0-9]{16}`}}
	if err := s.Apply(allowed, false); err != nil {
		t.Fatal(err)
	}
	if redacts(s) || s.Redactor() == nil {
		t.Fatal("the allowlist of the new configuration is not in use")
	}
	// Another endpoint was not confirmed: the session keeps nothing to send
	// with, and nothing left over from before.
	elsewhere := far
	elsewhere.Remote.URL = "https://other.example.net/v1"
	var refused *EgressError
	if err := s.Apply(elsewhere, false); !errors.As(err, &refused) {
		t.Fatalf("%v", err)
	}
	if s.Chat != nil || s.Redactor() != nil {
		t.Fatal("a refused configuration kept a client or a redactor")
	}
	if err := s.Apply(far, false); err != nil {
		t.Fatal(err)
	}
	if !redacts(s) {
		t.Fatal("the scan is off after the refusal")
	}
	// A loopback endpoint, confirmed: a chat and no scan.
	near := far
	near.Remote.URL = "http://127.0.0.1:9/v1"
	if err := s.Apply(near, true); err != nil {
		t.Fatal(err)
	}
	if s.Chat == nil || s.Redactor() != nil {
		t.Fatal("a loopback endpoint is scanned")
	}
	if err := s.Apply(local, true); err != nil {
		t.Fatal(err)
	}
	if s.Redactor() != nil {
		t.Fatal("the switch back to the local model left the scan on")
	}
}

// 3.2: the session never holds a chat that leaves the machine without a
// redactor. A remote endpoint with no key builds no chat, and so no redactor;
// an allowlist that does not compile is a failure with no chat, and its
// message does not quote the pattern.
func TestNoRemoteChatWithoutARedactor(t *testing.T) {
	w := newWorld(t)
	cfg := w.configure(remote) // no key in the keyring or the environment
	s := openConfirmed(t, w, cfg, "")
	if s.Chat != nil || s.Redactor() != nil {
		t.Fatalf("chat %v, redactor %v", s.Chat, s.Redactor())
	}

	w.secrets.Set("sk-test")
	if err := s.Apply(cfg, false); err != nil || s.Chat == nil || !redacts(s) {
		t.Fatalf("%v", err)
	}
	// A configuration built in memory that was never checked.
	const marker = "SECRETPATTERN"
	bad := cfg
	bad.Redaction = &config.Redaction{Allow: []string{marker + "("}}
	err := s.Apply(bad, false)
	if err == nil || !strings.Contains(err.Error(), "redaction.allow") || strings.Contains(err.Error(), marker) {
		t.Fatalf("%v", err)
	}
	if s.Chat != nil || s.Redactor() != nil {
		t.Fatal("a session with an allowlist that does not compile kept a chat")
	}
	// The same list does no harm where nothing is scanned.
	bad.Chat.Backend, bad.Chat.LocalModel = config.ChatLocal, "qwen-test"
	if err := s.Apply(bad, false); err != nil || s.Chat == nil || s.Redactor() != nil {
		t.Fatalf("%v", err)
	}
}

// 4.1: the sentence for the reader, exactly, and none for no redaction.
func TestRedactionNote(t *testing.T) {
	cases := map[int]string{
		-1:   "",
		0:    "",
		1:    "Secret text was redacted before sending to the model: 1 value replaced with [redacted]. Add a safe pattern to redaction.allow to keep it.",
		2:    "Secret text was redacted before sending to the model: 2 values replaced with [redacted]. Add a safe pattern to redaction.allow to keep it.",
		1204: "Secret text was redacted before sending to the model: 1204 values replaced with [redacted]. Add a safe pattern to redaction.allow to keep it.",
	}
	for n, want := range cases {
		if got := RedactionNote(n); got != want {
			t.Errorf("RedactionNote(%d) = %q", n, got)
		}
	}
}
