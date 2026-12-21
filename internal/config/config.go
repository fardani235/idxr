// Package config reads and writes idxr's configuration file. The file holds
// choices and a reference to where the API key lives. It never holds the key.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/settings"
	"idxr/internal/tokenizer"
)

// Chat backends.
const (
	ChatNone   = "none"
	ChatLocal  = "local"
	ChatRemote = "remote"
)

// Search modes and embedding backends.
const (
	SearchKeyword = "keyword"
	SearchHybrid  = "hybrid"
	EmbedLocal    = "local"
	EmbedRemote   = "remote"
)

// Values of search.rerank.
const (
	RerankOff = "off"
	RerankOn  = "on"
)

// CurrentVersion is the version of the configuration file this build writes.
// It moves when a key is renamed, removed, or changes meaning; a new key with
// a default does not need it. Each step up has a migration in migrations.
const CurrentVersion = 2

// Config is everything the setup screen decides.
type Config struct {
	// Version is the version of the file's layout. A file without one is
	// version 0 and is migrated when it is read.
	Version int `json:"version"`
	// Workspaces are the named corpora, in the order they are shown.
	Workspaces []Workspace `json:"workspaces"`
	// Active names the workspace a run uses when none is selected. It is the
	// first workspace when it names none in the list.
	Active string `json:"active"`
	// Folder is the folder this run uses: the selected workspace's, or a
	// folder given for one run. It is filled from the workspace when it is
	// empty. It is shown in the config command's document, and is never
	// written to the file.
	Folder string `json:"folder"`
	// Selected is the workspace a run named with --workspace or
	// IDXR_WORKSPACE. It is not Active: a run does not change which
	// workspace the next start opens. It is never written.
	Selected   string     `json:"-"`
	Chat       Chat       `json:"chat"`
	Search     Search     `json:"search"`
	Local      Local      `json:"local"`
	Remote     Remote     `json:"remote"`
	Credential Credential `json:"credential"`
	// Mail is the mail account idxr mail syncs into a folder of its own.
	Mail Mail `json:"mail"`
	// Google is the Google account idxr google copies documents from.
	Google Google `json:"google"`
	// DB is the PostgreSQL database idxr db copies the schema of.
	DB DB `json:"db"`
	// Chunking overrides the chunk settings. It is absent by default and is
	// only set by editing the file.
	Chunking *Chunking `json:"chunking,omitempty"`
	// TUI holds the settings of the terminal interface. It is absent by
	// default and is only set by editing the file.
	TUI *TUI `json:"tui,omitempty"`
	// Redaction holds the allowlist of the secret scan. It is absent by
	// default and is only set by editing the file.
	Redaction *Redaction `json:"redaction,omitempty"`
	// OCR holds the language scanned PDF pages are recognized with. It is
	// absent by default, which is English.
	OCR *OCR `json:"ocr,omitempty"`
}

// Values of tui.motion.
const (
	MotionFull   = "full"
	MotionSubtle = "subtle"
	MotionOff    = "off"
)

// TUI holds the settings of the terminal interface. They change only what
// the screen draws: nothing stored or sent.
type TUI struct {
	// Motion is full, subtle, or off. Empty reads as full. It is written
	// even when empty, so a save over a file that sets it resets it.
	Motion string `json:"motion"`
}

// Chat selects the model that writes answers.
type Chat struct {
	Backend     string `json:"backend"`
	LocalModel  string `json:"local_model"`
	RemoteModel string `json:"remote_model"`
	// ContextTokens is the chat model's context window, in tokens. 0 means
	// automatic: the window is learned from the local service or from the
	// table of known models, and is a fixed fallback otherwise.
	ContextTokens int `json:"context_tokens"`
}

// Search selects how passages are found.
type Search struct {
	Mode                 string `json:"mode"`
	EmbeddingBackend     string `json:"embedding_backend"`
	EmbeddingModel       string `json:"embedding_model"`
	RemoteEmbeddingModel string `json:"remote_embedding_model"`
	// Tokenizer is the keyword tokenizer: english, unicode, or trigram.
	Tokenizer string `json:"tokenizer"`
	// Rerank is off or on. When it is on and a chat model is configured, one
	// extra call to that model orders the retrieved passages against the
	// question before the prompt is built.
	Rerank string `json:"rerank"`
	// EmbeddingPricePerMillion is what the remote embedding backend charges,
	// in US dollars per million tokens. 0 means the price is not set, not
	// that embedding is free: an estimate then shows no cost. It changes
	// nothing that is stored or sent; it only prices the estimate.
	EmbeddingPricePerMillion float64 `json:"embedding_price_per_million"`
	// MinCosine is the relevance floor of meaning-based search: a passage
	// whose cosine to the question is below it is not returned. 0 means
	// automatic: the floor follows the embedding model that produced the
	// vectors in the index. A value above 0, up to 1, is the floor whatever
	// the model.
	MinCosine float64 `json:"min_cosine"`
}

// MaxEmbeddingPricePerMillion is the largest embedding price accepted: a
// dollar a token, far above any real price. The bound keeps a cost computed
// from the price a finite number that can be written and read.
const MaxEmbeddingPricePerMillion = 1_000_000

// Local is the local model service.
type Local struct {
	URL string `json:"url"`
}

// Remote is the OpenAI-compatible endpoint.
type Remote struct {
	URL string `json:"url"`
}

// Credential says where the API key is kept. It is a reference: the names of
// the keyring entry and of the environment variable, never the key.
//
// The names are confined to idxr's own namespace. The keyring service is
// always "idxr" and the variable name always starts with "IDXR_", so a
// configuration file cannot point the tool at another program's keyring
// entry or at an unrelated secret in the environment and have it sent as the
// API key.
type Credential struct {
	KeyringService string `json:"keyring_service"`
	KeyringAccount string `json:"keyring_account"`
	Env            string `json:"env"`
}

// Chunking overrides chunk settings.
type Chunking struct {
	MaxChars int `json:"max_chars"`
	Overlap  int `json:"overlap"`
}

// Default returns the configuration a first run starts from: keyword search
// and no chat model, which work on any machine.
func Default() Config {
	return Config{
		Version:    CurrentVersion,
		Workspaces: []Workspace{},
		Chat:       Chat{Backend: ChatNone},
		Search: Search{Mode: SearchKeyword, EmbeddingBackend: EmbedLocal, EmbeddingModel: settings.DefaultEmbeddingModel,
			Tokenizer: tokenizer.Default.String(), Rerank: RerankOff},
		Local:  Local{URL: llm.DefaultLocalURL},
		Remote: Remote{URL: llm.DefaultRemoteURL},
		Credential: Credential{
			KeyringService: llm.KeyringService,
			KeyringAccount: llm.KeyringAccount,
			Env:            llm.KeyEnvVar,
		},
		DB: DB{Port: DefaultDBPort, SSLMode: DefaultDBSSLMode},
	}
}

// Normalize fills empty fields with defaults and rejects values the tool
// does not understand, so a hand-edited file fails loudly instead of
// silently doing something else.
func (c *Config) Normalize() error {
	d := Default()
	// A configuration built in memory has no version yet. Any other version
	// is one this build cannot write: Load has already migrated an older file
	// and refused a newer one.
	if c.Version == 0 {
		c.Version = CurrentVersion
	}
	if c.Version != CurrentVersion {
		return fmt.Errorf("version %d is not the version this build writes, which is %d", c.Version, CurrentVersion)
	}
	if c.Chat.Backend == "" {
		c.Chat.Backend = d.Chat.Backend
	}
	if c.Search.Mode == "" {
		c.Search.Mode = d.Search.Mode
	}
	if c.Search.EmbeddingBackend == "" {
		c.Search.EmbeddingBackend = d.Search.EmbeddingBackend
	}
	if c.Search.EmbeddingModel == "" {
		c.Search.EmbeddingModel = d.Search.EmbeddingModel
	}
	if c.Search.Tokenizer == "" {
		c.Search.Tokenizer = d.Search.Tokenizer
	}
	if c.Search.Rerank == "" {
		c.Search.Rerank = d.Search.Rerank
	}
	if c.Local.URL == "" {
		c.Local.URL = d.Local.URL
	}
	if c.Remote.URL == "" {
		c.Remote.URL = d.Remote.URL
	}
	if c.Credential.KeyringService == "" {
		c.Credential.KeyringService = d.Credential.KeyringService
	}
	if c.Credential.KeyringAccount == "" {
		c.Credential.KeyringAccount = d.Credential.KeyringAccount
	}
	if c.Credential.Env == "" {
		c.Credential.Env = d.Credential.Env
	}
	if err := c.normalizeWorkspaces(); err != nil {
		return err
	}
	if err := c.Mail.normalize(); err != nil {
		return err
	}
	if err := c.Google.normalize(); err != nil {
		return err
	}
	if err := c.DB.normalize(); err != nil {
		return err
	}
	if c.Credential.KeyringService != llm.KeyringService {
		return fmt.Errorf("credential.keyring_service must be %q", llm.KeyringService)
	}
	if !accountName.MatchString(c.Credential.KeyringAccount) {
		return errors.New("credential.keyring_account may hold letters, digits, dot, dash and underscore only")
	}
	if !envName.MatchString(c.Credential.Env) {
		return errors.New("credential.env must be a variable name that starts with IDXR_")
	}
	// Local model names are shown inside an install command, so they are
	// held to the characters a model name can have.
	if c.Chat.LocalModel != "" && !llm.ValidModelName(c.Chat.LocalModel) {
		return errors.New("chat.local_model is not a valid model name")
	}
	if err := checkLocalEmbeddingModelName(c.Search.EmbeddingModel); err != nil {
		return err
	}
	for name, value := range map[string]string{
		"chat.local_model":              c.Chat.LocalModel,
		"chat.remote_model":             c.Chat.RemoteModel,
		"search.embedding_model":        c.Search.EmbeddingModel,
		"search.remote_embedding_model": c.Search.RemoteEmbeddingModel,
		"credential.keyring_service":    c.Credential.KeyringService,
		"credential.keyring_account":    c.Credential.KeyringAccount,
		"credential.env":                c.Credential.Env,
	} {
		if err := checkName(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	switch c.Chat.Backend {
	case ChatNone, ChatLocal, ChatRemote:
	default:
		return fmt.Errorf("chat.backend %q is not one of none, local, remote", c.Chat.Backend)
	}
	if c.Chat.ContextTokens < 0 || c.Chat.ContextTokens > llm.MaxContextTokens {
		return fmt.Errorf("chat.context_tokens %d is not a whole number from 0 to %d; 0 means automatic",
			c.Chat.ContextTokens, llm.MaxContextTokens)
	}
	if err := checkSearchMode(c.Search.Mode); err != nil {
		return err
	}
	if err := checkEmbeddingBackend(c.Search.EmbeddingBackend); err != nil {
		return err
	}
	if err := checkEmbeddingPrice(c.Search.EmbeddingPricePerMillion); err != nil {
		return err
	}
	if c.Search.EmbeddingPricePerMillion == 0 {
		c.Search.EmbeddingPricePerMillion = 0 // negative zero is written as 0
	}
	if err := checkMinCosine(c.Search.MinCosine); err != nil {
		return err
	}
	if c.Search.MinCosine == 0 {
		c.Search.MinCosine = 0 // negative zero is written as 0
	}
	// Only the canonical name is kept. The value is parsed here once, and
	// nothing later builds anything from the text of the setting.
	tok, err := checkTokenizer(c.Search.Tokenizer)
	if err != nil {
		return err
	}
	c.Search.Tokenizer = tok.String()
	if err := checkRerank(c.Search.Rerank); err != nil {
		return err
	}
	// An absent or empty value is left as it is, so a file without the
	// section stays without it; Motion reads it as full.
	if c.TUI != nil {
		switch c.TUI.Motion {
		case "", MotionFull, MotionSubtle, MotionOff:
		default:
			return fmt.Errorf("tui.motion %s is not one of full, subtle, off", strconv.Quote(safetext.Truncate(c.TUI.Motion, 40)))
		}
	}
	// An absent section stays absent; one that is set is checked, and its
	// list is written even when empty.
	if c.Redaction != nil {
		if err := c.Redaction.normalize(); err != nil {
			return err
		}
	}
	// An absent section stays absent, and an empty language stays empty.
	if c.OCR != nil {
		if err := c.OCR.normalize(); err != nil {
			return err
		}
	}
	if _, err := llm.NewLocal(c.Local.URL); err != nil {
		return fmt.Errorf("local.url: %w", err)
	}
	if c.UsesRemote() {
		if _, err := llm.CheckRemoteURL(c.Remote.URL); err != nil {
			return fmt.Errorf("remote.url: %w", err)
		}
	}
	return c.Settings().Validate()
}

// The checks of the search settings. Each takes a value that is set and
// names the setting in its error. The global section and a workspace's
// overrides are held to the same ones. A value is quoted shortened: it can
// come from a file or a variable of any length.

func checkSearchMode(v string) error {
	return checkSearchModeWith(v, strconv.Quote)
}

// checkSearchModeOverride is checkSearchMode with the value shortened: it can
// come from a hand-edited file.
func checkSearchModeOverride(v string) error {
	return checkSearchModeWith(v, quoteShort)
}

func checkSearchModeWith(v string, quote func(string) string) error {
	switch v {
	case SearchKeyword, SearchHybrid:
		return nil
	}
	return fmt.Errorf("search.mode %s is not one of keyword, hybrid", quote(v))
}

func checkEmbeddingBackend(v string) error {
	return checkEmbeddingBackendWith(v, strconv.Quote)
}

// checkEmbeddingBackendOverride is checkEmbeddingBackend with the value
// shortened: it can come from a hand-edited file.
func checkEmbeddingBackendOverride(v string) error {
	return checkEmbeddingBackendWith(v, quoteShort)
}

func checkEmbeddingBackendWith(v string, quote func(string) string) error {
	switch v {
	case EmbedLocal, EmbedRemote:
		return nil
	}
	return fmt.Errorf("search.embedding_backend %s is not one of local, remote", quote(v))
}

// checkLocalEmbeddingModelName holds search.embedding_model to the
// characters a model name can have.
func checkLocalEmbeddingModelName(v string) error {
	if v != "" && !llm.ValidModelName(v) {
		return errors.New("search.embedding_model is not a valid model name")
	}
	return nil
}

// checkEmbeddingModel is every check of search.embedding_model.
func checkEmbeddingModel(v string) error {
	if err := checkLocalEmbeddingModelName(v); err != nil {
		return err
	}
	if err := checkName(v); err != nil {
		return fmt.Errorf("search.embedding_model: %w", err)
	}
	return nil
}

// checkRemoteEmbeddingModel is every check of search.remote_embedding_model.
func checkRemoteEmbeddingModel(v string) error {
	if err := checkName(v); err != nil {
		return fmt.Errorf("search.remote_embedding_model: %w", err)
	}
	return nil
}

// checkEmbeddingPrice is written so that NaN, which compares false with
// everything, is refused with the rest.
func checkEmbeddingPrice(p float64) error {
	if !(p >= 0 && p <= MaxEmbeddingPricePerMillion) {
		return fmt.Errorf("search.embedding_price_per_million %s is not a number of US dollars from 0 to %d; 0 means not set",
			FormatPrice(p), MaxEmbeddingPricePerMillion)
	}
	return nil
}

// checkMinCosine is written like the price check, so that NaN is refused
// with the rest.
func checkMinCosine(m float64) error {
	if !(m >= 0 && m <= 1) {
		return fmt.Errorf("search.min_cosine %s is not a number from 0 to 1; 0 means automatic", FormatPrice(m))
	}
	return nil
}

func checkTokenizer(v string) (tokenizer.Type, error) {
	tok, err := tokenizer.Parse(v)
	if err != nil {
		return "", fmt.Errorf("search.tokenizer %w", err)
	}
	return tok, nil
}

func checkRerank(v string) error {
	switch v {
	case RerankOff, RerankOn:
		return nil
	}
	// The value is shortened: it can come from a variable of any length.
	return fmt.Errorf("search.rerank %s is not one of off, on", strconv.Quote(safetext.Truncate(v, 40)))
}

var (
	accountName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	envName     = regexp.MustCompile(`^IDXR_[A-Z0-9_]{1,60}$`)
)

// KeyringAccount is the keyring entry that holds the key for the configured
// endpoint: the account name joined with the endpoint's host. A key is bound
// to the host it was entered for. Pointing the configuration at another host
// finds no key there, instead of sending the old host's key to the new one.
// It is "" when the endpoint address is not usable.
func (c Config) KeyringAccount() string {
	u, err := llm.CheckRemoteURL(c.Remote.URL)
	if err != nil {
		return ""
	}
	return c.Credential.KeyringAccount + "@" + strings.ToLower(u.Host)
}

// EgressIdentity names what this configuration sends off the machine and
// where. It is "" when nothing leaves the machine. The identity the user
// confirmed in the setup screen is recorded next to the index; a
// configuration whose identity differs is shown in setup again before any
// data is sent.
func (c Config) EgressIdentity() string {
	if !c.UsesRemote() {
		return ""
	}
	return fmt.Sprintf("url=%s;chat=%t;embeddings=%t", c.Remote.URL, c.Chat.Backend == ChatRemote, c.RemoteEmbeddings())
}

// checkName rejects a model or credential name that is too long or holds a
// control character. Such a name is never legitimate, and these values are
// shown on screen and sent in requests.
func checkName(s string) error {
	if len(s) > 256 {
		return errors.New("the name is longer than 256 bytes")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return errors.New("the name contains a control character")
		}
	}
	return nil
}

// FormatPrice writes a price as a plain decimal number, without an exponent.
// A value that is not a finite number is written as its name. The text is
// kept short: it is shown on a line, and the value can come from a file.
func FormatPrice(p float64) string {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return strconv.FormatFloat(p, 'g', -1, 64)
	}
	s := strconv.FormatFloat(p, 'f', -1, 64)
	if len(s) > 40 {
		s = strconv.FormatFloat(p, 'g', -1, 64)
	}
	return s
}

// Motion is the effective tui.motion level: full when the file sets none.
// A value Normalize would refuse is read as off, so a configuration that was
// never normalized cannot turn motion on.
func (c Config) Motion() string {
	if c.TUI == nil || c.TUI.Motion == "" {
		return MotionFull
	}
	switch c.TUI.Motion {
	case MotionFull, MotionSubtle, MotionOff:
		return c.TUI.Motion
	}
	return MotionOff
}

// Reranks reports whether re-ranking is turned on. It still needs a chat
// model to run.
func (c Config) Reranks() bool { return c.Search.Rerank == RerankOn }

// UsesRemote reports whether any backend sends data to the remote endpoint.
func (c Config) UsesRemote() bool {
	return c.Chat.Backend == ChatRemote || c.RemoteEmbeddings()
}

// RemoteEmbeddings reports whether chunk text is sent to the remote endpoint.
func (c Config) RemoteEmbeddings() bool {
	return c.Search.Mode == SearchHybrid && c.Search.EmbeddingBackend == EmbedRemote
}

// ActiveEmbeddingModel is the embedding model in use, or "" for keyword
// search.
func (c Config) ActiveEmbeddingModel() string {
	if c.Search.Mode != SearchHybrid {
		return ""
	}
	if c.Search.EmbeddingBackend == EmbedRemote {
		return c.Search.RemoteEmbeddingModel
	}
	return c.Search.EmbeddingModel
}

// EmbeddingIdentity names the embedding setup, to detect a change between
// two configurations. It is "" for keyword search.
func (c Config) EmbeddingIdentity() string {
	if c.Search.Mode != SearchHybrid {
		return ""
	}
	if c.Search.EmbeddingBackend == EmbedRemote {
		return "remote " + c.Remote.URL + " " + c.Search.RemoteEmbeddingModel
	}
	return "local " + c.Search.EmbeddingModel
}

// Settings returns the index settings this configuration asks for.
func (c Config) Settings() settings.Settings {
	s := settings.Default()
	if c.Chunking != nil {
		if c.Chunking.MaxChars != 0 {
			s.ChunkMaxChars = c.Chunking.MaxChars
		}
		s.ChunkOverlap = c.Chunking.Overlap
	}
	if m := c.ActiveEmbeddingModel(); m != "" {
		s.EmbeddingModel = m
	}
	// An empty tokenizer keeps the default: the first run shows and uses a
	// configuration that was never normalized. Any other text is carried as
	// it is, so Validate refuses an unknown one instead of this silently
	// choosing another.
	if c.Search.Tokenizer != "" {
		s.Tokenizer = tokenizer.Type(c.Search.Tokenizer)
	}
	return s
}

// DefaultPath is the configuration file under the user configuration
// directory.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no user configuration directory: %w", err)
	}
	return filepath.Join(dir, "idxr", "config.json"), nil
}

const maxConfigBytes = 1 << 20

// Load reads the configuration. exists is false, with no error, when there is
// no file yet: that is a first run.
//
// A file of an older version is migrated in memory; Load never writes, so the
// file keeps its version until a command saves it. A file of a newer version
// is refused with a *NewerConfigError.
func Load(path string) (cfg Config, exists bool, err error) {
	raw, err := readRaw(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), false, nil
	}
	if err != nil {
		return Config{}, true, err
	}
	if err := migrate(path, raw); err != nil {
		return Config{}, true, err
	}
	// The file holds workspaces, not a folder. A folder key left in a
	// version 2 file by hand is not read: it would be a corpus the list
	// does not show.
	delete(raw, "folder")
	data, _ := json.Marshal(raw)
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, true, fmt.Errorf("configuration file %s: %w", path, err)
	}
	if err := cfg.Normalize(); err != nil {
		return Config{}, true, fmt.Errorf("configuration file %s: %w", path, err)
	}
	if err := cfg.checkWorkspaceEndpoints(); err != nil {
		return Config{}, true, fmt.Errorf("configuration file %s: %w", path, err)
	}
	return cfg, true, nil
}

func readRaw(path string) (map[string]any, error) {
	// The open never waits: a named pipe put where the file should be would
	// otherwise hold every start until something wrote to it.
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("configuration file %s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("configuration file %s is too large", path)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("configuration file %s is not valid JSON: %w", path, err)
	}
	if raw == nil {
		// The document is the JSON null. It holds no setting, like an empty
		// object, and is read as one: the callers write into the map.
		raw = map[string]any{}
	}
	return raw, nil
}

// Save writes the configuration with mode 0600 in a directory of mode 0700,
// and records the current version. Keys already in the file that this version
// does not know are kept, at every level, so a setting this build does not
// read survives a rewrite. The write is atomic: a temporary file in the same
// directory is renamed over the old one.
//
// A file written by a newer build is not replaced: its known keys may mean
// something else there, and stamping it with this build's version would make
// the newer build read it wrongly. That is a *NewerConfigError.
func Save(path string, cfg Config) error {
	cfg.Version = CurrentVersion
	if err := cfg.Normalize(); err != nil {
		return err
	}
	if err := cfg.checkWorkspaceEndpoints(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create configuration directory: %w", err)
	}

	known, err := toMap(cfg)
	if err != nil {
		return err
	}
	merged := known
	if existing, err := readRaw(path); err == nil {
		if v, err := fileVersion(existing); err == nil && v > CurrentVersion {
			return &NewerConfigError{Path: path, Found: v, Supported: CurrentVersion}
		}
		// The file may spell the ocr section's keys in another letter case,
		// which is read; it is written under the one this build writes.
		foldOCRSection(existing)
		merged = merge(existing, known)
		foldOCRLanguage(merged)
		merged["workspaces"] = mergeWorkspaces(existing["workspaces"], known["workspaces"])
		if cfg.Chunking == nil {
			delete(merged, "chunking")
		}
		if cfg.TUI == nil {
			delete(merged, "tui")
		}
		// A cleared language removes the section: an empty --ocr-language
		// is how the default is chosen again. The fold above left it one key.
		if cfg.OCR == nil {
			delete(merged, "ocr")
		}
		// The redaction section is not deleted like the two above: a save
		// from a program that read the file before the section was written
		// by hand keeps the list in the file.
	}
	// The folder of a run is never saved; the workspaces hold the folders.
	// This also drops the folder key of a version 1 file being replaced.
	delete(merged, "folder")
	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".config-*.tmp") // created with mode 0600
	if err != nil {
		return fmt.Errorf("write configuration: %w", err)
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write configuration: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("write configuration: %w", err)
	}
	return nil
}

func toMap(cfg Config) (map[string]any, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// mergeWorkspaces keeps the keys this build does not know inside each
// workspace entry. The list is replaced by the new one, in its order; an
// entry is matched to an existing one by name, ignoring case, and then by
// folder, so a rename or a new folder keeps the entry's other keys. The
// search and ocr sections of an entry are merged by mergeWorkspaceEntry.
func mergeWorkspaces(existing, known any) any {
	newList, ok := known.([]any)
	oldList, ok2 := existing.([]any)
	if !ok || !ok2 {
		return known
	}
	field := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	used := make([]bool, len(oldList))
	find := func(match func(map[string]any) bool) map[string]any {
		for i, o := range oldList {
			if om, ok := o.(map[string]any); ok && !used[i] && match(om) {
				used[i] = true
				return om
			}
		}
		return nil
	}
	out := make([]any, len(newList))
	for i, n := range newList {
		out[i] = n
		nm, ok := n.(map[string]any)
		if !ok {
			continue
		}
		old := find(func(om map[string]any) bool { return strings.EqualFold(field(om, "name"), field(nm, "name")) })
		if old == nil {
			old = find(func(om map[string]any) bool { return field(om, "folder") == field(nm, "folder") })
		}
		if old != nil {
			out[i] = mergeWorkspaceEntry(old, nm)
		}
	}
	return out
}

// merge lays known over existing. Objects are merged key by key; any other
// value from known replaces the existing one.
func merge(existing, known map[string]any) map[string]any {
	out := make(map[string]any, len(existing)+len(known))
	for k, v := range existing {
		out[k] = v
	}
	for k, v := range known {
		if km, ok := v.(map[string]any); ok {
			if em, ok := out[k].(map[string]any); ok {
				out[k] = merge(em, km)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// NewerConfigError refuses a configuration file written by a newer build.
// The file is left as it is.
type NewerConfigError struct {
	Path string
	// Found is the version the file records; Supported is the newest one
	// this build reads.
	Found, Supported int
}

func (e *NewerConfigError) Error() string {
	return fmt.Sprintf("configuration file %s has version %d, and this build of idxr reads up to version %d; "+
		"use the newer idxr that wrote it", e.Path, e.Found, e.Supported)
}

// migration moves the raw document from version i to i+1. It works on the
// raw document and not on a struct, so a renamed key can be read under its old
// name and written under the new one while the keys this build does not know
// stay where they are.
type migration func(raw map[string]any) error

// migrations[i] moves a document from version i to i+1, so there are exactly
// CurrentVersion of them.
var migrations = []migration{migrate0to1, migrate1to2}

// migrate0to1 has nothing to move: a file that predates the version field
// holds the same keys, and Normalize fills the ones it lacks. The step exists
// so the version is recorded.
func migrate0to1(map[string]any) error { return nil }

// fileVersion reads the version a raw document records. A document without
// one is version 0. A version that is not a whole number from 0 up is
// malformed.
func fileVersion(raw map[string]any) (int, error) {
	v, ok := raw["version"]
	if !ok {
		return 0, nil
	}
	n, ok := v.(json.Number)
	if !ok {
		return 0, errors.New("version is not a whole number")
	}
	i, err := strconv.Atoi(n.String())
	if err != nil || i < 0 {
		return 0, errors.New("version is not a whole number from 0 up")
	}
	return i, nil
}

// migrate brings raw to the current version in place, or refuses it.
func migrate(path string, raw map[string]any) error {
	v, err := fileVersion(raw)
	if err != nil {
		return fmt.Errorf("configuration file %s: %w", path, err)
	}
	if v > CurrentVersion {
		return &NewerConfigError{Path: path, Found: v, Supported: CurrentVersion}
	}
	for ; v < CurrentVersion; v++ {
		if err := migrations[v](raw); err != nil {
			return fmt.Errorf("configuration file %s: version %d could not be migrated: %w", path, v, err)
		}
	}
	raw["version"] = json.Number(strconv.Itoa(CurrentVersion))
	return nil
}

// FileVersion reads the version a file records without migrating it: 0 for a
// file without one. It lets a display name the version on disk before the
// next write records the current one.
func FileVersion(path string) (int, error) {
	raw, err := readRaw(path)
	if err != nil {
		return 0, err
	}
	return fileVersion(raw)
}
