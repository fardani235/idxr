package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"idxr/internal/safetext"
)

// Overrides are the settings a command was given as flags. A nil field was
// not given.
type Overrides struct {
	// Workspace selects a workspace for the run. It is not saved as active.
	Workspace *string
	// Folder is a folder for one run. It wins over Workspace.
	Folder, Chat, LocalModel, RemoteModel, LocalURL, RemoteURL     *string
	Search, EmbeddingBackend, EmbeddingModel, RemoteEmbeddingModel *string
	// Tokenizer is the keyword tokenizer.
	Tokenizer *string
	// Rerank is off or on.
	Rerank *string
	// EmbeddingPrice is the number as it was written, so a value that is not
	// a number is reported with the flag that gave it.
	EmbeddingPrice *string
	// MinCosine is the number as it was written, so a value that is not a
	// number is reported with the flag that gave it.
	MinCosine *string
	// ContextTokens is the number as it was written, so a value that is not
	// a number is reported with the flag that gave it.
	ContextTokens *string
	// MailAddress and MailFolder are the mail account and its folder.
	MailAddress, MailFolder *string
	// GoogleClientID and GoogleAccount are the OAuth client and the account
	// of the Google Docs source.
	GoogleClientID, GoogleAccount *string
	// DBHost, DBDatabase, DBUser, DBSSLMode, and DBFolder are the PostgreSQL
	// connection and the folder its description is written to. DBPort is the
	// number as it was written, so a value that is not a port is reported
	// with the flag that gave it.
	DBHost, DBPort, DBDatabase, DBUser, DBSSLMode, DBFolder *string
	// OCRLanguage is the language scanned PDF pages are recognized with. An
	// empty value clears the setting, which is English again.
	OCRLanguage *string
}

// overlayField ties one setting to its key in the file, its environment
// variable, and its flag. A text setting has a target; a setting of another
// type has a set function, which reads the text and may refuse it.
type overlayField struct {
	key, env, flag string
	override       func(*Overrides) *string
	target         func(*Config) *string
	set            func(*Config, string) error
}

// assign gives the setting the value v.
func (f overlayField) assign(cfg *Config, v string) error {
	if f.set != nil {
		return f.set(cfg, v)
	}
	*f.target(cfg) = v
	return nil
}

// setContextTokens reads chat.context_tokens from text: digits only, with an
// optional minus sign so that a negative number is refused as out of range,
// with the range named, by Normalize. Anything else is not a number.
func setContextTokens(cfg *Config, v string) error {
	n, err := strconv.Atoi(v)
	if err != nil || strings.HasPrefix(v, "+") {
		return fmt.Errorf("%s is not a whole number of tokens", strconv.Quote(safetext.Truncate(v, 40)))
	}
	cfg.Chat.ContextTokens = n
	return nil
}

// priceText is a price as a flag or a variable may write it: digits, with an
// optional fraction, and an optional minus sign so that a negative number is
// refused as out of range, with the range named, by Normalize. An exponent,
// a hexadecimal number, "inf", and "nan" are not prices.
var priceText = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// setEmbeddingPrice reads search.embedding_price_per_million from text. A
// number too large for the setting's type is not a number here; the range is
// checked by Normalize.
func setEmbeddingPrice(cfg *Config, v string) error {
	p, err := strconv.ParseFloat(v, 64)
	if err != nil || !priceText.MatchString(v) {
		return fmt.Errorf("%s is not a number of US dollars per million tokens", strconv.Quote(safetext.Truncate(v, 40)))
	}
	if p == 0 {
		p = 0 // "-0" is zero, and is written as 0
	}
	cfg.Search.EmbeddingPricePerMillion = p
	return nil
}

// setMinCosine reads search.min_cosine from text, in the form a price has:
// digits with an optional fraction. A negative number is read, so that
// Normalize refuses it with the range named.
func setMinCosine(cfg *Config, v string) error {
	m, err := strconv.ParseFloat(v, 64)
	if err != nil || !priceText.MatchString(v) {
		return fmt.Errorf("%s is not a number from 0 to 1", strconv.Quote(safetext.Truncate(v, 40)))
	}
	if m == 0 {
		m = 0 // "-0" is zero, and is written as 0
	}
	cfg.Search.MinCosine = m
	return nil
}

// overlayFields are the settings the environment and the flags can set. The
// credential names and the chunk settings are not among them: they are set in
// the file only, and the API key is never a setting.
var overlayFields = []overlayField{
	{"workspace", "IDXR_WORKSPACE", "--workspace",
		func(o *Overrides) *string { return o.Workspace }, func(c *Config) *string { return &c.Selected }, nil},
	{"folder", "IDXR_FOLDER", "--folder",
		func(o *Overrides) *string { return o.Folder }, func(c *Config) *string { return &c.Folder }, nil},
	{"chat.backend", "IDXR_CHAT", "--chat",
		func(o *Overrides) *string { return o.Chat }, func(c *Config) *string { return &c.Chat.Backend }, nil},
	{"chat.local_model", "IDXR_LOCAL_MODEL", "--local-model",
		func(o *Overrides) *string { return o.LocalModel }, func(c *Config) *string { return &c.Chat.LocalModel }, nil},
	{"chat.remote_model", "IDXR_REMOTE_MODEL", "--remote-model",
		func(o *Overrides) *string { return o.RemoteModel }, func(c *Config) *string { return &c.Chat.RemoteModel }, nil},
	{"chat.context_tokens", "IDXR_CONTEXT_TOKENS", "--context-tokens",
		func(o *Overrides) *string { return o.ContextTokens }, nil, setContextTokens},
	{"local.url", "IDXR_LOCAL_URL", "--local-url",
		func(o *Overrides) *string { return o.LocalURL }, func(c *Config) *string { return &c.Local.URL }, nil},
	{"remote.url", "IDXR_REMOTE_URL", "--remote-url",
		func(o *Overrides) *string { return o.RemoteURL }, func(c *Config) *string { return &c.Remote.URL }, nil},
	{"search.mode", "IDXR_SEARCH", "--search",
		func(o *Overrides) *string { return o.Search }, func(c *Config) *string { return &c.Search.Mode }, nil},
	{"search.embedding_backend", "IDXR_EMBED_BACKEND", "--embed-backend",
		func(o *Overrides) *string { return o.EmbeddingBackend }, func(c *Config) *string { return &c.Search.EmbeddingBackend }, nil},
	{"search.embedding_model", "IDXR_EMBED_MODEL", "--embed-model",
		func(o *Overrides) *string { return o.EmbeddingModel }, func(c *Config) *string { return &c.Search.EmbeddingModel }, nil},
	{"search.remote_embedding_model", "IDXR_REMOTE_EMBED_MODEL", "--remote-embed-model",
		func(o *Overrides) *string { return o.RemoteEmbeddingModel }, func(c *Config) *string { return &c.Search.RemoteEmbeddingModel }, nil},
	{"search.tokenizer", "IDXR_TOKENIZER", "--tokenizer",
		func(o *Overrides) *string { return o.Tokenizer }, func(c *Config) *string { return &c.Search.Tokenizer }, nil},
	{"search.rerank", "IDXR_RERANK", "--rerank",
		func(o *Overrides) *string { return o.Rerank }, func(c *Config) *string { return &c.Search.Rerank }, nil},
	{"search.embedding_price_per_million", "IDXR_EMBED_PRICE", "--embed-price",
		func(o *Overrides) *string { return o.EmbeddingPrice }, nil, setEmbeddingPrice},
	{"search.min_cosine", "IDXR_MIN_COSINE", "--min-cosine",
		func(o *Overrides) *string { return o.MinCosine }, nil, setMinCosine},
	{"mail.address", "IDXR_MAIL_ADDRESS", "--mail-address",
		func(o *Overrides) *string { return o.MailAddress }, func(c *Config) *string { return &c.Mail.Address }, nil},
	{"mail.folder", "IDXR_MAIL_FOLDER", "--mail-folder",
		func(o *Overrides) *string { return o.MailFolder }, func(c *Config) *string { return &c.Mail.Folder }, nil},
	{"google.client_id", "IDXR_GOOGLE_CLIENT_ID", "--google-client-id",
		func(o *Overrides) *string { return o.GoogleClientID }, func(c *Config) *string { return &c.Google.ClientID }, nil},
	{"google.account", "IDXR_GOOGLE_ACCOUNT", "--google-account",
		func(o *Overrides) *string { return o.GoogleAccount }, func(c *Config) *string { return &c.Google.Account }, nil},
	{"db.host", "IDXR_DB_HOST", "--db-host",
		func(o *Overrides) *string { return o.DBHost }, func(c *Config) *string { return &c.DB.Host }, nil},
	{"db.port", "IDXR_DB_PORT", "--db-port",
		func(o *Overrides) *string { return o.DBPort }, nil, setDBPort},
	{"db.database", "IDXR_DB_DATABASE", "--db-database",
		func(o *Overrides) *string { return o.DBDatabase }, func(c *Config) *string { return &c.DB.Database }, nil},
	{"db.user", "IDXR_DB_USER", "--db-user",
		func(o *Overrides) *string { return o.DBUser }, func(c *Config) *string { return &c.DB.User }, nil},
	{"db.sslmode", "IDXR_DB_SSLMODE", "--db-sslmode",
		func(o *Overrides) *string { return o.DBSSLMode }, func(c *Config) *string { return &c.DB.SSLMode }, nil},
	{"db.folder", "IDXR_DB_FOLDER", "--db-folder",
		func(o *Overrides) *string { return o.DBFolder }, func(c *Config) *string { return &c.DB.Folder }, nil},
	{"ocr.language", "IDXR_OCR_LANGUAGE", "--ocr-language",
		func(o *Overrides) *string { return o.OCRLanguage }, nil, setOCRLanguage},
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
// file, then the overrides of the workspace the run uses, then the
// environment variables that are set, then o. The result is normalized
// again. When that fails the settings are returned as they were laid over,
// to be shown, together with the error; they are not to be used. An error
// about a value that came from the environment or a flag names the variable
// or the flag.
//
// The workspace the run uses is the one o or IDXR_WORKSPACE names, else the
// active one. Its overrides are part of the file layer, so a variable or a
// flag wins over them. A folder given for the run, by o or IDXR_FOLDER, is
// not a workspace: the run then uses the global settings, also when a
// workspace is named with it and when a workspace names that folder.
//
// cfg must hold the global settings as the file stores them. The result is
// for running and showing; a write path uses ApplyGlobal, so that a
// workspace's values are never written into the global sections.
//
// Apply contacts nothing and reads only the variables of EnvNames. It does
// not read the API key.
func Apply(cfg Config, getenv func(string) string, o Overrides) (Config, error) {
	return apply(cfg, getenv, o, true)
}

// ApplyGlobal is Apply without the overrides of any workspace: the global
// settings under the environment and o, with the workspace and the folder of
// the run selected as Apply selects them. It is what config set writes, and
// what a view of the global settings shows.
func ApplyGlobal(cfg Config, getenv func(string) string, o Overrides) (Config, error) {
	return apply(cfg, getenv, o, false)
}

func apply(cfg Config, getenv func(string) string, o Overrides, workspaceOverrides bool) (Config, error) {
	if workspaceOverrides && envValue(getenv, "IDXR_FOLDER") == "" && o.Folder == nil {
		// The overrides go under the environment and the flags, so they are
		// laid over first. A name the list does not hold selects nothing
		// here and is refused below.
		selected := cfg
		selected.Selected = envValue(getenv, "IDXR_WORKSPACE")
		if o.Workspace != nil {
			selected.Selected = strings.TrimSpace(*o.Workspace)
		}
		if w := selected.SelectedWorkspace(); w != nil {
			cfg = cfg.withOverrides(*w)
		}
	}
	source := map[string]string{}
	// The workspace and the folder are laid over after the rest, in their
	// own order: the file's active workspace fills the folder, then a
	// selected workspace replaces it, then a folder for one run replaces
	// that. They are held aside until then.
	var workspace, folder *string
	// unread is the first value that could not be read as its setting's
	// type. A flag overrides its variable, so a variable that cannot be read
	// is not a problem when the flag gives a value that can.
	var unread error
	for _, f := range overlayFields {
		var bad error
		assign := func(cfg *Config, v string) error {
			switch f.key {
			case "workspace":
				workspace = &v
				return nil
			case "folder":
				folder = &v
				return nil
			}
			return f.assign(cfg, v)
		}
		if v := envValue(getenv, f.env); v != "" {
			source[f.key] = f.env
			if err := assign(&cfg, v); err != nil {
				bad = fmt.Errorf("%s: %w (set by %s)", f.key, err, f.env)
			}
		}
		if v := f.override(&o); v != nil {
			source[f.key], bad = f.flag, nil
			if err := assign(&cfg, strings.TrimSpace(*v)); err != nil {
				bad = fmt.Errorf("%s: %w (set by %s)", f.key, err, f.flag)
			}
		}
		if unread == nil {
			unread = bad
		}
	}
	// select lays the workspace and the folder over cfg. On a failure it is
	// still done as far as it goes, so the settings shown are the ones laid
	// over.
	selectRun := func() error {
		var err error
		if workspace != nil {
			err = cfg.Select(*workspace)
		}
		if folder != nil {
			cfg.Folder = *folder
		}
		return err
	}
	if unread != nil {
		selectRun()
		return cfg, unread
	}
	if err := cfg.Normalize(); err != nil {
		selectRun()
		// Normalize starts its message with the key it rejects.
		for key, from := range source {
			if rest, ok := strings.CutPrefix(err.Error(), key); ok && !isKeyChar(rest) {
				return cfg, fmt.Errorf("%w (set by %s)", err, from)
			}
		}
		return cfg, err
	}
	if err := selectRun(); err != nil {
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
