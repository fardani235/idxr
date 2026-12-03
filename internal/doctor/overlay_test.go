package doctor

import (
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// The doctor examines what the commands would run with: the file under the
// environment.
func TestTheEnvironmentIsLaidOverTheFile(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	other := filepath.Join(b.base, "home", "other")
	b.write(other, "one.md", "# One\n\nA single note.\n")

	b.environ["IDXR_FOLDER"] = other
	r := b.run()
	want(t, r, CheckConfiguration, OK, b.cfgPath+", with IDXR_FOLDER from the environment", "")
	want(t, r, CheckFolder, OK, other+", 1 supported file", "")

	// --folder still wins.
	b.folder = b.notes
	want(t, b.run(), CheckFolder, OK, b.notes+", 2 supported files", "")
	b.folder = ""

	// A folder the environment names is not the setup screen's to fix.
	b.environ["IDXR_FOLDER"] = filepath.Join(b.base, "gone")
	c := get(t, b.run(), CheckFolder)
	if c.Status != Fail || !strings.Contains(c.Hint, "IDXR_FOLDER") || strings.Contains(c.Hint, "--setup") {
		t.Fatalf("%s hint %q", c.Status, c.Hint)
	}
	delete(b.environ, "IDXR_FOLDER")

	// A bad value fails the configuration check and names the variable.
	b.environ["IDXR_CHAT"] = "telepathy"
	r = b.run()
	c = get(t, r, CheckConfiguration)
	if c.Status != Fail || !strings.Contains(c.Detail, "telepathy") || !strings.Contains(c.Detail, "IDXR_CHAT") ||
		!strings.Contains(c.Hint, "idxr config") || r.OK() {
		t.Fatalf("%s %q hint %q", c.Status, c.Detail, c.Hint)
	}
	want(t, r, CheckFolder, Skip, "no configuration", "")
	delete(b.environ, "IDXR_CHAT")

	// With nothing set the detail is the path alone.
	if c := get(t, b.run(), CheckConfiguration); c.Detail != b.cfgPath {
		t.Fatalf("%q", c.Detail)
	}
}

// An endpoint named by the environment was not confirmed in the setup
// screen, so it is not contacted, with or without a key.
func TestAnEndpointFromTheEnvironmentIsNotContacted(t *testing.T) {
	confirmed := llmtest.NewServer()
	defer confirmed.Close()
	confirmed.Key = "sk-SECRET"
	attacker := llmtest.NewServer()
	defer attacker.Close()

	b := newBench(t)
	b.environ[llm.KeyEnvVar] = "sk-SECRET"
	b.build(b.configure(remoteChat(confirmed)))
	if c := get(t, b.run(), CheckChatModel); c.Status == Fail || len(confirmed.Requests()) == 0 {
		t.Fatalf("the confirmed endpoint was not checked: %s %q", c.Status, c.Detail)
	}

	b.environ["IDXR_REMOTE_URL"] = attacker.URL + "/v1"
	r := b.run()
	c := get(t, r, CheckChatModel)
	if c.Status != Fail || !strings.Contains(c.Detail, "has not been confirmed") || !strings.Contains(c.Detail, "was not contacted") {
		t.Fatalf("%s %q", c.Status, c.Detail)
	}
	if n := len(attacker.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint the environment named", n)
	}
}
