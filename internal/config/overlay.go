package config

import (
	"fmt"
	"strings"
)

// Overrides are the settings a command was given as flags. A nil field was
// not given.
type Overrides struct {
	Folder, Chat, LocalModel, RemoteModel, LocalURL, RemoteURL     *string
	Search, EmbeddingBackend, EmbeddingModel, RemoteEmbeddingModel *string
}

// overlayField ties one setting to its key in the file, its environment
// variable, and its flag.
type overlayField struct {
	key, env, flag string
	override       func(*Overrides) *string
	target         func(*Config) *string
}

// overlayFields are the settings the environment and the flags can set. The
// credential names and the chunk settings are not among them: they are set in
// the file only, and the API key is never a setting.
var overlayFields = []overlayField{
	{"folder", "IDXR_FOLDER", "--folder",
		func(o *Overrides) *string { return o.Folder }, func(c *Config) *string { return &c.Folder }},
	{"chat.backend", "IDXR_CHAT", "--chat",
		func(o *Overrides) *string { return o.Chat }, func(c *Config) *string { return &c.Chat.Backend }},
	{"chat.local_model", "IDXR_LOCAL_MODEL", "--local-model",
		func(o *Overrides) *string { return o.LocalModel }, func(c *Config) *string { return &c.Chat.LocalModel }},
	{"chat.remote_model", "IDXR_REMOTE_MODEL", "--remote-model",
		func(o *Overrides) *string { return o.RemoteModel }, func(c *Config) *string { return &c.Chat.RemoteModel }},
	{"local.url", "IDXR_LOCAL_URL", "--local-url",
		func(o *Overrides) *string { return o.LocalURL }, func(c *Config) *string { return &c.Local.URL }},
	{"remote.url", "IDXR_REMOTE_URL", "--remote-url",
		func(o *Overrides) *string { return o.RemoteURL }, func(c *Config) *string { return &c.Remote.URL }},
	{"search.mode", "IDXR_SEARCH", "--search",
		func(o *Overrides) *string { return o.Search }, func(c *Config) *string { return &c.Search.Mode }},
	{"search.embedding_backend", "IDXR_EMBED_BACKEND", "--embed-backend",
		func(o *Overrides) *string { return o.EmbeddingBackend }, func(c *Config) *string { return &c.Search.EmbeddingBackend }},
	{"search.embedding_model", "IDXR_EMBED_MODEL", "--embed-model",
		func(o *Overrides) *string { return o.EmbeddingModel }, func(c *Config) *string { return &c.Search.EmbeddingModel }},
	{"search.remote_embedding_model", "IDXR_REMOTE_EMBED_MODEL", "--remote-embed-model",
		func(o *Overrides) *string { return o.RemoteEmbeddingModel }, func(c *Config) *string { return &c.Search.RemoteEmbeddingModel }},
}

// EnvNames are the environment variables Apply reads, in the order of the
// settings.
func EnvNames() []string {
	names := make([]string, len(overlayFields))
	for i, f := range overlayFields {
		names[i] = f.env
	}
	return names
}

// envValue is the value of an environment variable, or "" when it is unset.
// A variable that is empty or only white space is unset.
func envValue(getenv func(string) string, name string) string {
	if getenv == nil {
		return ""
	}
	return strings.TrimSpace(getenv(name))
}

// Sources names what Apply would lay over a configuration: the environment
// variables that are set, then the flags that were given. A setting given
// both ways is named by its flag only, because the flag is what is used.
func Sources(getenv func(string) string, o Overrides) []string {
	var env, flags []string
	for _, f := range overlayFields {
		switch {
		case f.override(&o) != nil:
			flags = append(flags, f.flag)
		case envValue(getenv, f.env) != "":
			env = append(env, f.env)
		}
	}
	return append(env, flags...)
}

// Apply returns the effective settings: cfg, which is the defaults under the
// file, then the environment variables that are set, then o. The result is
// normalized again. When that fails the settings are returned as they were
// laid over, to be shown, together with the error; they are not to be used.
// An error about a value that came from the environment or a flag names the
// variable or the flag.
//
// Apply contacts nothing and reads only the ten variables of EnvNames. It
// does not read the API key.
func Apply(cfg Config, getenv func(string) string, o Overrides) (Config, error) {
	source := map[string]string{}
	for _, f := range overlayFields {
		if v := envValue(getenv, f.env); v != "" {
			*f.target(&cfg), source[f.key] = v, f.env
		}
		if v := f.override(&o); v != nil {
			*f.target(&cfg), source[f.key] = strings.TrimSpace(*v), f.flag
		}
	}
	if err := cfg.Normalize(); err != nil {
		// Normalize starts its message with the key it rejects.
		for key, from := range source {
			if rest, ok := strings.CutPrefix(err.Error(), key); ok && !isKeyChar(rest) {
				return cfg, fmt.Errorf("%w (set by %s)", err, from)
			}
		}
		return cfg, err
	}
	return cfg, nil
}

// isKeyChar reports whether rest continues a key name, so that one key is
// not taken for the start of a longer one.
func isKeyChar(rest string) bool {
	if rest == "" {
		return false
	}
	c := rest[0]
	return c == '_' || c == '.' || (c >= 'a' && c <= 'z')
}
