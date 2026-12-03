package config

import (
	"reflect"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func str(s string) *string { return &s }

func base() Config {
	c := Default()
	c.Folder = "/file"
	return c
}

// Task 2.1: each variable and each flag sets its own field.
func TestApplyEveryVariableAndFlag(t *testing.T) {
	values := map[string]string{
		"IDXR_FOLDER": "/env", "IDXR_CHAT": "remote", "IDXR_LOCAL_MODEL": "llama3.2", "IDXR_REMOTE_MODEL": "gpt-x",
		"IDXR_LOCAL_URL": "http://127.0.0.1:9", "IDXR_REMOTE_URL": "https://api.example.com/v1",
		"IDXR_SEARCH": "hybrid", "IDXR_EMBED_BACKEND": "remote", "IDXR_EMBED_MODEL": "embed-local",
		"IDXR_REMOTE_EMBED_MODEL": "embed-remote",
	}
	if len(values) != len(EnvNames()) {
		t.Fatalf("the test covers %d of %d variables", len(values), len(EnvNames()))
	}
	want := base()
	want.Folder = "/env"
	want.Chat = Chat{Backend: "remote", LocalModel: "llama3.2", RemoteModel: "gpt-x"}
	want.Local.URL, want.Remote.URL = "http://127.0.0.1:9", "https://api.example.com/v1"
	want.Search = Search{Mode: "hybrid", EmbeddingBackend: "remote", EmbeddingModel: "embed-local", RemoteEmbeddingModel: "embed-remote"}

	got, err := Apply(base(), env(values), Overrides{})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("from the environment: %v\n%+v\n%+v", err, got, want)
	}
	if s := Sources(env(values), Overrides{}); !reflect.DeepEqual(s, EnvNames()) {
		t.Fatalf("sources %v", s)
	}

	o := Overrides{
		Folder: str("/env"), Chat: str("remote"), LocalModel: str("llama3.2"), RemoteModel: str("gpt-x"),
		LocalURL: str("http://127.0.0.1:9"), RemoteURL: str("https://api.example.com/v1"),
		Search: str("hybrid"), EmbeddingBackend: str("remote"), EmbeddingModel: str("embed-local"),
		RemoteEmbeddingModel: str("embed-remote"),
	}
	got, err = Apply(base(), nil, o)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("from the flags: %v\n%+v\n%+v", err, got, want)
	}
	if s := Sources(nil, o); len(s) != len(EnvNames()) || s[0] != "--folder" {
		t.Fatalf("sources %v", s)
	}
}

func TestApplyPrecedence(t *testing.T) {
	// Nothing set: the file.
	got, err := Apply(base(), env(nil), Overrides{})
	if err != nil || !reflect.DeepEqual(got, base()) {
		t.Fatalf("%v %+v", err, got)
	}
	if got, _ := Apply(base(), nil, Overrides{}); !reflect.DeepEqual(got, base()) {
		t.Fatalf("no environment: %+v", got)
	}
	// The environment over the file.
	e := env(map[string]string{"IDXR_FOLDER": "/env", "IDXR_CHAT": "local"})
	got, _ = Apply(base(), e, Overrides{})
	if got.Folder != "/env" || got.Chat.Backend != "local" {
		t.Fatalf("%+v", got)
	}
	// A flag over the environment, and only for the setting it names.
	got, _ = Apply(base(), e, Overrides{Folder: str("/flag")})
	if got.Folder != "/flag" || got.Chat.Backend != "local" {
		t.Fatalf("%+v", got)
	}
	if s := Sources(e, Overrides{Folder: str("/flag")}); !reflect.DeepEqual(s, []string{"IDXR_CHAT", "--folder"}) {
		t.Fatalf("sources %v", s)
	}
	// An empty variable, or one of white space, is unset.
	got, _ = Apply(base(), env(map[string]string{"IDXR_FOLDER": "", "IDXR_CHAT": "  \t"}), Overrides{})
	if !reflect.DeepEqual(got, base()) {
		t.Fatalf("%+v", got)
	}
	// An empty flag is a value: it clears a model.
	with := base()
	with.Chat.RemoteModel = "gpt-x"
	got, _ = Apply(with, env(map[string]string{"IDXR_REMOTE_MODEL": "gpt-y"}), Overrides{RemoteModel: str("")})
	if got.Chat.RemoteModel != "" {
		t.Fatalf("%+v", got.Chat)
	}
	// Values are trimmed.
	got, _ = Apply(base(), env(map[string]string{"IDXR_CHAT": " local\n"}), Overrides{Search: str(" keyword ")})
	if got.Chat.Backend != "local" || got.Search.Mode != "keyword" {
		t.Fatalf("%+v", got)
	}
}

func TestApplyRejectsABadValueAndNamesItsSource(t *testing.T) {
	cases := []struct {
		env  map[string]string
		o    Overrides
		want []string
	}{
		{map[string]string{"IDXR_CHAT": "telepathy"}, Overrides{}, []string{"chat.backend", "IDXR_CHAT"}},
		{nil, Overrides{Chat: str("Remote")}, []string{"chat.backend", "--chat"}},
		{map[string]string{"IDXR_CHAT": "telepathy"}, Overrides{Chat: str("psychic")}, []string{"psychic", "--chat"}},
		{map[string]string{"IDXR_SEARCH": "fuzzy"}, Overrides{}, []string{"search.mode", "IDXR_SEARCH"}},
		{nil, Overrides{EmbeddingBackend: str("cloud")}, []string{"search.embedding_backend", "--embed-backend"}},
		// The local service is on this machine, whatever names it.
		{map[string]string{"IDXR_LOCAL_URL": "http://203.0.113.9:11434"}, Overrides{}, []string{"local.url", "not on this machine", "IDXR_LOCAL_URL"}},
		{nil, Overrides{LocalURL: str("file:///etc/passwd")}, []string{"local.url", "--local-url"}},
		// A remote endpoint in use is https, and holds no credentials.
		{map[string]string{"IDXR_CHAT": "remote", "IDXR_REMOTE_URL": "http://api.example.com/v1"}, Overrides{}, []string{"remote.url", "https", "IDXR_REMOTE_URL"}},
		{nil, Overrides{Chat: str("remote"), RemoteURL: str("https://user:pass@api.example.com")}, []string{"remote.url", "--remote-url"}},
		{map[string]string{"IDXR_LOCAL_MODEL": "x; rm -rf ~"}, Overrides{}, []string{"chat.local_model", "IDXR_LOCAL_MODEL"}},
		{nil, Overrides{RemoteModel: str("gpt\x1b[2J")}, []string{"chat.remote_model", "control character", "--remote-model"}},
		{nil, Overrides{EmbeddingModel: str("$(id)")}, []string{"search.embedding_model", "--embed-model"}},
		{nil, Overrides{RemoteEmbeddingModel: str(strings.Repeat("m", 300))}, []string{"search.remote_embedding_model", "--remote-embed-model"}},
	}
	for _, c := range cases {
		_, err := Apply(base(), env(c.env), c.o)
		if err == nil {
			t.Errorf("%v %+v was accepted", c.env, c.o)
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: %q lacks %q", c.env, err, want)
			}
		}
	}
	// A bad value in the file is not blamed on a variable that set another.
	bad := base()
	bad.Search.Mode = "fuzzy"
	_, err := Apply(bad, env(map[string]string{"IDXR_CHAT": "local"}), Overrides{})
	if err == nil || strings.Contains(err.Error(), "set by") {
		t.Fatalf("%v", err)
	}
}

// The overlay reads its ten variables and nothing else: not the API key, and
// not a variable the file names.
func TestApplyReadsOnlyItsOwnVariables(t *testing.T) {
	allowed := map[string]bool{}
	for _, n := range EnvNames() {
		allowed[n] = true
	}
	read := func(k string) string {
		if !allowed[k] {
			t.Errorf("Apply read %s", k)
		}
		return ""
	}
	if _, err := Apply(base(), read, Overrides{}); err != nil {
		t.Fatal(err)
	}
	Sources(read, Overrides{})
	// The credential names cannot be set from outside the file.
	for _, n := range EnvNames() {
		if strings.Contains(n, "KEY") || strings.Contains(n, "CREDENTIAL") || strings.Contains(n, "KEYRING") {
			t.Errorf("%s sets a credential", n)
		}
	}
}
