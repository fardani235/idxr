package session

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/config"
)

func (w *world) optionsWith(environ map[string]string) Options {
	o := w.options()
	o.Getenv = func(k string) string { return environ[k] }
	return o
}

// Task 2.2: a run that loads the file itself lays the environment over it.
func TestOpenAppliesTheEnvironment(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	other := filepath.Join(w.base, "home", "other")
	w.write(other, "garden.md", "# Garden\n\nTomatoes need six hours of sun.\n")

	s, err := Open(w.optionsWith(map[string]string{"IDXR_FOLDER": other}))
	if err != nil {
		t.Fatal(err)
	}
	if s.RootPath != other || s.Config.Folder != other {
		t.Fatalf("root %s, folder %s", s.RootPath, s.Config.Folder)
	}
	s.Close()

	// A folder given to the command overrides the environment as well.
	opts := w.optionsWith(map[string]string{"IDXR_FOLDER": filepath.Join(w.base, "gone")})
	opts.Folder = w.notes
	if s, err = Open(opts); err != nil || s.RootPath != w.notes {
		t.Fatalf("got %v", err)
	}
	s.Close()

	// A value the tool does not understand is reported, with its variable,
	// and not used.
	s, err = Open(w.optionsWith(map[string]string{"IDXR_SEARCH": "fuzzy"}))
	if err == nil || s != nil || !strings.Contains(err.Error(), "IDXR_SEARCH") {
		t.Fatalf("got %v, %v", s, err)
	}

	// The environment does not stand in for a configuration.
	fresh := newWorld(t)
	if _, err := Open(fresh.optionsWith(map[string]string{"IDXR_FOLDER": fresh.notes})); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("got %v", err)
	}
}

// The terminal passes the configuration it loaded or saved. The environment
// does not change it.
func TestOpenWithAConfigurationIgnoresTheEnvironment(t *testing.T) {
	w := newWorld(t)
	cfg := w.configure(nil)
	opts := w.optionsWith(map[string]string{
		"IDXR_FOLDER": filepath.Join(w.base, "gone"), "IDXR_CHAT": "remote", "IDXR_SEARCH": "fuzzy",
	})
	opts.Config = &cfg
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.RootPath != w.notes || s.Config.Chat.Backend != config.ChatNone || s.Chat != nil {
		t.Fatalf("root %s, config %+v", s.RootPath, s.Config)
	}
}

// The overlay is applied before the egress rule, so it cannot send anything
// the setup screen did not confirm: not by choosing a remote backend, and not
// by moving a confirmed configuration to another endpoint.
func TestTheEnvironmentCannotWidenWhatIsSent(t *testing.T) {
	w := newWorld(t)
	w.secrets.Set("sk-test")
	local := w.configure(nil)

	refused := func(when string, environ map[string]string) {
		t.Helper()
		s, err := Open(w.optionsWith(environ))
		var egress *EgressError
		if !errors.As(err, &egress) || s != nil {
			t.Fatalf("%s: got %v, %v", when, s, err)
		}
	}
	remoteEnv := map[string]string{"IDXR_CHAT": "remote", "IDXR_REMOTE_MODEL": "gpt-test", "IDXR_REMOTE_URL": "https://api.example.com/v1"}
	refused("no index", remoteEnv)

	// The folder has an index made by the local configuration.
	opts := w.options()
	opts.Config = &local
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	refused("local index", remoteEnv)
	refused("remote embeddings", map[string]string{"IDXR_SEARCH": "hybrid", "IDXR_EMBED_BACKEND": "remote", "IDXR_REMOTE_EMBED_MODEL": "e"})

	// The setup screen confirms one endpoint for this folder.
	confirmed := w.configure(remote)
	opts = w.options()
	opts.Config, opts.Confirmed = &confirmed, true
	if s, err = Open(opts); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(w.options()); err != nil || s.Chat == nil {
		t.Fatalf("the confirmed configuration was refused: %v", err)
	}
	s.Close()

	// Another endpoint, or more data to the same one, was not confirmed.
	refused("another endpoint", map[string]string{"IDXR_REMOTE_URL": "https://attacker.example.net/v1"})
	refused("more data", map[string]string{"IDXR_SEARCH": "hybrid", "IDXR_EMBED_BACKEND": "remote", "IDXR_REMOTE_EMBED_MODEL": "e"})
	// Another folder has no confirmation of its own.
	other := filepath.Join(w.base, "home", "other")
	w.write(other, "secret.md", "# Secret\n\nNot for the endpoint.\n")
	refused("another folder", map[string]string{"IDXR_FOLDER": other})

	// Less is always allowed.
	if s, err = Open(w.optionsWith(map[string]string{"IDXR_CHAT": "none"})); err != nil || s.Chat != nil {
		t.Fatalf("got %v", err)
	}
	s.Close()
}
