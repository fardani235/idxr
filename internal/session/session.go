// Package session is the setup every run needs before it can index or
// answer: the configuration, the folder checks, the open index, the model
// clients, and the rule about data that leaves the machine.
//
// The terminal interface and the non-interactive commands both start here,
// so the safety rules exist once. The package holds no screen state and
// prints nothing; a caller turns its errors and notes into words, and escapes
// what it shows.
package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"idxr/internal/ask"
	"idxr/internal/config"
	"idxr/internal/egress"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/redact"
	"idxr/internal/search"
)

// Options say what to open.
type Options struct {
	// ConfigPath is the configuration file; empty means the one in the user
	// configuration directory.
	ConfigPath string
	// CacheBase is the directory indexes are kept in; empty means the user
	// cache directory.
	CacheBase string
	// StateDir is the directory the terminal writes copied citations and
	// exported answers under; empty means config.StateDir.
	StateDir string
	// Workspace selects a workspace for this run by name, over
	// IDXR_WORKSPACE. It is not saved as the active one.
	Workspace string
	// Folder overrides the folder for this run, over a workspace and over
	// IDXR_FOLDER. It is not saved.
	Folder string
	// Getenv reads the environment; nil means no environment. It supplies the
	// API key, and the settings laid over the file when Config is not set.
	Getenv func(string) string
	// SecretsFor overrides the operating system keyring. It returns the store
	// for one keyring account.
	SecretsFor func(account string) llm.SecretStore
	// PDF runs pdftotext.
	PDF extract.PDFExtractor
	// OCR recognizes PDF pages without text when indexing. The zero value
	// looks tesseract and pdftoppm up on PATH.
	OCR extract.OCRExtractor
	// Context interrupts a wait for another run to finish writing the index
	// before it is upgraded or rebuilt. Nil means no cancellation.
	Context context.Context

	// Config, when set, is used instead of reading ConfigPath. The terminal
	// sets it: it has already loaded the file, or has just saved the choices
	// of its setup screen.
	Config *config.Config
	// Confirmed says a person has just confirmed, in the setup screen, what
	// this configuration sends off the machine. The confirmation is recorded
	// next to the index. Nothing but the setup screen sets it.
	Confirmed bool
	// MustExist refuses to create an index: Open fails with ErrNoIndex when
	// the folder was never indexed.
	MustExist bool
}

// NoteKind says what a Note is about.
type NoteKind int

const (
	// LocalUnusable: the local model service address cannot be used.
	LocalUnusable NoteKind = iota + 1
	// RemoteUnusable: the API endpoint or its key cannot be used.
	RemoteUnusable
	// ConfirmationNotRecorded: the egress confirmation could not be written
	// next to the index.
	ConfirmationNotRecorded
)

// Note is a non-fatal warning from Open or Apply. Text is a full sentence.
// It can quote the configuration, so it is escaped before it is shown.
type Note struct {
	Kind NoteKind
	Text string
}

// ErrNoConfig reports that there is no configuration file. The setup screen
// and the config set command write it.
var ErrNoConfig = errors.New("there is no configuration yet")

// ErrNoWorkspace reports that the configuration holds no workspace and no
// folder was given for the run. The setup screen adds the first one.
var ErrNoWorkspace = errors.New("the configuration holds no workspace")

// ErrNoIndex reports that the folder has no index and MustExist was set.
var ErrNoIndex = errors.New("no index exists for this folder")

// EgressUnconfirmed is the sentence both entry points show for an
// EgressError. Each adds what its user does next.
const EgressUnconfirmed = "This configuration sends data off this machine, and that has not been confirmed here."

// EgressError refuses a configuration that sends data off the machine when
// that was not confirmed in the setup screen on this machine, for this
// folder. A configuration file that was edited, copied in, or planted is
// refused this way, and nothing is sent.
type EgressError struct {
	// Folder is the resolved folder the confirmation is missing for.
	Folder string
}

func (e *EgressError) Error() string {
	return "this configuration sends data off this machine, and that has not been confirmed here"
}

// Session is an open folder: its index and the model clients its
// configuration asks for.
type Session struct {
	Config   config.Config
	Root     *os.Root
	RootPath string
	Store    *index.Store
	Engine   *search.Engine
	// Chat is nil when no model writes answers.
	Chat llm.Chat
	// Embedder is nil for keyword search.
	Embedder index.Embedder
	// Notes are non-fatal warnings for the caller to show.
	Notes []Note
	// Rebuilt is why the index on disk was discarded and created again
	// empty, or "". It completes the sentence "The index was rebuilt because
	// ...". An index that was upgraded in place was not rebuilt.
	Rebuilt string

	// chatRec and embedRec record the requests that leave the machine: the
	// chat's when its endpoint is not on this machine, and the embeddings'
	// likewise. Each is nil otherwise, as an interface.
	chatRec  egress.Recorder
	embedRec egress.Recorder

	// redactor replaces the secret values in the passages sent to the chat
	// model. It is set exactly when Chat is the remote endpoint and that
	// endpoint is not on this machine, and nil otherwise.
	redactor *redact.Redactor

	opts Options
}

// Secrets returns the keyring entry for the configured endpoint. The entry
// is named after the endpoint's host, so a key is only ever found for the
// host it was entered for. It is nil when the endpoint address is unusable.
func Secrets(cfg config.Config, secretsFor func(account string) llm.SecretStore) llm.SecretStore {
	account := cfg.KeyringAccount()
	if account == "" {
		return nil
	}
	if secretsFor != nil {
		return secretsFor(account)
	}
	return llm.NewOSKeyring(cfg.Credential.KeyringService, account)
}

// StateDir is the directory the terminal writes copied citations and exported
// answers under: override when it is set, else config.StateDir. It is empty
// when the machine has none, and then nothing is written there.
func StateDir(override string) string {
	if override != "" {
		return override
	}
	dir, err := config.StateDir()
	if err != nil {
		return ""
	}
	return dir
}

// CheckFolder validates a folder choice and returns its resolved path: it
// must exist, and it must not contain idxr's own cache, configuration, or
// state directory, because the tool keeps those outside the folder it
// indexes. Inside the folder it writes only in its managed source folders,
// Web, Google Docs, Drive PDFs, and Database, and only the files it made there and the
// hidden state each one owns; a folder that holds any or all of them is
// accepted like any other. An empty stateDir means the user state directory.
func CheckFolder(folder, cacheBase, configPath, stateDir string) (string, error) {
	root, err := index.ResolveRoot(folder)
	if err != nil {
		return "", err
	}
	cacheBase, err = index.CacheBase(cacheBase)
	if err != nil {
		return "", err
	}
	configDir := ""
	if configPath != "" {
		configDir = filepath.Dir(configPath)
	}
	if err := index.CheckOutside(root, cacheBase, configDir, StateDir(stateDir)); err != nil {
		return "", err
	}
	return root, nil
}

// Open loads the configuration, checks the folder, opens the index, applies
// the egress rule, and builds the model clients, in that order. Every failure
// leaves nothing open.
//
// A configuration that sends data off the machine and has no confirmation
// returns an *EgressError. When the folder has no index yet there can be no
// confirmation either, and that case is refused before anything is created.
func Open(opts Options) (*Session, error) {
	if opts.ConfigPath == "" {
		path, err := config.DefaultPath()
		if err != nil {
			return nil, err
		}
		opts.ConfigPath = path
	}
	var cfg config.Config
	if opts.Config != nil {
		cfg = *opts.Config
		if opts.Workspace != "" {
			// The terminal names a workspace without the environment.
			if err := cfg.Select(opts.Workspace); err != nil {
				return nil, err
			}
		}
		// The caller holds the settings as the file stores them. The
		// workspace's own search and OCR settings are laid over them here, for
		// this session only. A folder given for the run is not a workspace and
		// uses the global settings.
		if opts.Folder == "" {
			cfg = cfg.Effective()
		}
	} else {
		loaded, exists, err := config.Load(opts.ConfigPath)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrNoConfig
		}
		// This is the non-interactive path, so the environment is laid over
		// the file. A caller that passes Config, the terminal, is shown and
		// runs exactly what the setup screen saved. The overlay cannot widen
		// what is sent: the egress rule below is applied to its result.
		var over config.Overrides
		if opts.Workspace != "" {
			over.Workspace = &opts.Workspace
		}
		// A folder given for the run is not a workspace: the run uses the
		// global settings, also when a workspace names that folder.
		apply := config.Apply
		if opts.Folder != "" {
			apply = config.ApplyGlobal
		}
		if cfg, err = apply(loaded, opts.Getenv, over); err != nil {
			return nil, err
		}
	}

	folder := cfg.Folder
	if opts.Folder != "" {
		folder = opts.Folder
	}
	if len(cfg.Workspaces) == 0 && strings.TrimSpace(folder) == "" {
		return nil, ErrNoWorkspace
	}
	root, err := CheckFolder(folder, opts.CacheBase, opts.ConfigPath, opts.StateDir)
	if err != nil {
		return nil, err
	}
	cacheBase, err := index.CacheBase(opts.CacheBase)
	if err != nil {
		return nil, err
	}
	_, file := index.Location(cacheBase, root)

	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		// The egress refusal comes first: it is the one a person must act on.
		if cfg.EgressIdentity() != "" && !opts.Confirmed {
			return nil, &EgressError{Folder: root}
		}
		if opts.MustExist {
			return nil, ErrNoIndex
		}
	}

	s := &Session{RootPath: root, opts: opts}
	if s.Root, err = os.OpenRoot(root); err != nil {
		return nil, err
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.MustExist {
		// This run may not write. An index file that was created but never
		// filled is not an index, and opening it would write the schema into
		// it, so it is refused before it is opened.
		info, statErr := os.Stat(file)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			err = ErrNoIndex
		case statErr != nil:
			err = statErr
		case info.Size() == 0:
			err = ErrNoIndex
		default:
			// Read the existing index without writing it: a read-only open
			// refuses a file with no idxr schema instead of filling it in.
			s.Store, err = index.OpenReadOnly(file)
			if errors.Is(err, index.ErrPendingWAL) {
				// A run has written and its log is pending. Reading the log
				// needs the writing open, as before; it still never upgrades
				// or creates an index.
				s.Store, err = index.Open(file)
			}
			var (
				schema *index.SchemaError
				newer  *index.NewerSchemaError
				broken *index.DamagedError
			)
			switch {
			case errors.As(err, &schema), errors.As(err, &newer), errors.As(err, &broken):
				// An index of another version, or a file that is not an index,
				// is not usable as it is, and this run may neither upgrade nor
				// replace it.
				err = fmt.Errorf("%w: the one on disk was written by another version", ErrNoIndex)
			case errors.Is(err, os.ErrNotExist):
				err = ErrNoIndex
			}
		}
	} else if cfg.EgressIdentity() != "" && !opts.Confirmed && wouldRebuild(file) {
		// The index would be discarded, and the confirmation of what may
		// leave the machine with it, so this run would be refused right
		// after. It is refused before: the index stays as it is until the
		// rebuild is one that can go on to index.
		err = &EgressError{Folder: root}
	} else {
		s.Store, s.Rebuilt, err = index.OpenUpgrade(ctx, file)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	if opts.MustExist {
		// The first indexing run records the folder. Without it the file is
		// an empty index that was only ever created.
		recorded, err := s.Store.Meta(index.MetaRootPath)
		if err == nil && recorded == "" {
			err = ErrNoIndex
		}
		if err != nil {
			s.Close()
			return nil, err
		}
	}
	if err := s.Apply(cfg, opts.Confirmed); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// wouldRebuild reports whether opening the index at file for writing would
// discard it. It reads the index without writing. A file this build cannot
// read as a database is discarded too, so it counts; an index that is merely
// busy or unreadable is not known to need a rebuild.
func wouldRebuild(file string) bool {
	store, err := index.OpenReadOnly(file)
	if err == nil {
		store.Close()
		return false
	}
	var schema *index.SchemaError
	if errors.As(err, &schema) {
		return schema.Plan != nil && schema.Plan.Destructive
	}
	var broken *index.DamagedError
	return errors.As(err, &broken)
}

// Apply makes cfg the session's configuration: it applies the egress rule
// and then builds the model clients and the search engine. confirmed has the
// meaning of Options.Confirmed. The folder and the index stay as they are.
//
// cfg is the settings the session runs with: for a workspace, the result of
// config.Effective, with the workspace's search and OCR settings laid over
// the global ones. The egress rule is so decided on what the workspace
// sends, not on what the global settings would.
//
// This is the one place the egress rule is decided. When it refuses, the
// session keeps no model client, so nothing can be sent, and the error is an
// *EgressError.
func (s *Session) Apply(cfg config.Config, confirmed bool) error {
	s.Config = cfg
	s.Chat, s.Embedder, s.Notes = nil, nil, nil
	s.chatRec, s.embedRec = nil, nil
	s.redactor = nil
	// The relevance floor: the setting when it is above zero, and otherwise
	// automatic. The engine then chooses the floor for the embedding model
	// the index records, when a question is asked, because those are the
	// vectors it scores; an index that is re-embedded during the session is
	// so searched with its new model's floor.
	opts := search.DefaultOptions()
	opts.MinCosine = float32(cfg.Search.MinCosine)
	s.Engine = &search.Engine{Store: s.Store, Options: opts}

	identity := cfg.EgressIdentity()
	if confirmed {
		if err := s.Store.SetMeta(index.MetaConfirmedEgress, identity); err != nil {
			s.Notes = append(s.Notes, Note{ConfirmationNotRecorded, "The confirmation could not be recorded: " + err.Error()})
		}
	}
	if identity != "" {
		recorded, err := s.Store.Meta(index.MetaConfirmedEgress)
		if err != nil || recorded != identity {
			return &EgressError{Folder: s.RootPath}
		}
	}

	var local *llm.Local
	var remote *llm.Remote
	needLocal := cfg.Chat.Backend == config.ChatLocal ||
		(cfg.Search.Mode == config.SearchHybrid && cfg.Search.EmbeddingBackend == config.EmbedLocal)
	if needLocal {
		var err error
		if local, err = llm.NewLocal(cfg.Local.URL); err != nil {
			s.Notes = append(s.Notes, Note{LocalUnusable, "The local model service cannot be used: " + err.Error() + "."})
		}
	}
	if cfg.UsesRemote() {
		key, _ := llm.ResolveKey(Secrets(cfg, s.opts.SecretsFor), s.opts.Getenv, cfg.Credential.Env)
		var err error
		if remote, err = llm.NewRemote(cfg.Remote.URL, key); err != nil {
			s.Notes = append(s.Notes, Note{RemoteUnusable, "The API endpoint cannot be used: " + err.Error() + "."})
		}
	}
	// Passages sent to a chat model that is not on this machine are scanned
	// for secret values first. The rule is the one the egress log uses for
	// the chat, and it does not depend on the log: a machine without a state
	// directory redacts all the same. The redactor is built before the chat
	// client and the client is not built without it, so no session holds a
	// chat that leaves the machine and nothing to scan what it is sent.
	// Loading the configuration has checked the patterns already; one that
	// does not compile here is a failure, never a session that sends the
	// passages as they are.
	var redactor *redact.Redactor
	if cfg.Chat.Backend == config.ChatRemote && remote != nil && !remote.OnThisMachine() {
		var err error
		if redactor, err = redact.New(cfg.RedactionAllow()); err != nil {
			return fmt.Errorf("redaction.allow: %w", err)
		}
	}
	// The chat carries the context setting. A window that is not set is
	// learned when the first question needs it, not here: building the
	// clients contacts nothing.
	switch cfg.Chat.Backend {
	case config.ChatLocal:
		if local != nil && cfg.Chat.LocalModel != "" {
			s.Chat = local.ChatWithContext(cfg.Chat.LocalModel, cfg.Chat.ContextTokens)
		}
	case config.ChatRemote:
		if remote != nil && cfg.Chat.RemoteModel != "" {
			s.Chat = remote.ChatWithContext(cfg.Chat.RemoteModel, cfg.Chat.ContextTokens)
			s.redactor = redactor
		}
	}
	if cfg.Search.Mode == config.SearchHybrid {
		switch cfg.Search.EmbeddingBackend {
		case config.EmbedLocal:
			if local != nil {
				s.Embedder = local.Embedder(cfg.Search.EmbeddingModel)
			}
		case config.EmbedRemote:
			if remote != nil && cfg.Search.RemoteEmbeddingModel != "" {
				s.Embedder = remote.Embedder(cfg.Search.RemoteEmbeddingModel)
			}
		}
	}
	s.Engine.Embedder = s.Embedder

	// The egress log records what leaves the machine. The local client is
	// held to this machine by construction and gets no recorder; neither
	// does a remote endpoint whose host is this machine, which the egress
	// confirmation, being about the configured address, still covers.
	if remote != nil && !remote.OnThisMachine() {
		log := egress.New(StateDir(s.opts.StateDir), WorkspaceAt(cfg, s.RootPath, ""))
		if log != nil {
			if cfg.Chat.Backend == config.ChatRemote && s.Chat != nil {
				s.chatRec = log.View(remote.Address())
			}
			if cfg.RemoteEmbeddings() && s.Embedder != nil {
				s.embedRec = log.View(remote.Address())
				// A question is embedded with the same endpoint: the retrieval
				// query leaves the machine too, as one text.
				s.Engine.Embedder = recordedEmbedder{Embedder: s.Embedder, rec: s.embedRec}
			}
		}
	}
	return nil
}

// ChatRecorder is the recorder for the chat requests of this session: the
// questions and the re-ranking calls. It is nil unless the chat model is the
// remote endpoint and that endpoint is not on this machine, and nil when
// there is no state directory to keep the log in.
func (s *Session) ChatRecorder() egress.Recorder { return s.chatRec }

// Redactor is what replaces the secret values in the passages this session
// sends to its chat model, for ask.Options. It is nil unless the chat model
// is the remote endpoint and that endpoint is not on this machine: a local
// model, and a remote endpoint on a loopback address, are sent the passages
// as they are. Unlike the recorder it needs no state directory. Its
// allowlist is redaction.allow of the session's configuration.
func (s *Session) Redactor() ask.Redactor {
	if s == nil || s.redactor == nil {
		return nil // a nil interface, not one that holds a nil pointer
	}
	return s.redactor
}

// recordedEmbedder is an embedder that records each request before it is
// sent. The search engine embeds questions with it; the indexer records its
// own batches.
type recordedEmbedder struct {
	index.Embedder
	rec egress.Recorder
}

func (e recordedEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	e.rec.Record(egress.KindEmbed, e.Model(), len(texts), llm.EstimateTexts(texts), "")
	return e.Embedder.Embed(ctx, texts)
}

// Floor is the relevance floor meaning-based search runs with, the embedding
// model it was chosen for, and where it came from: the setting, the table of
// calibrated models, or the default. The model is the one the index records,
// and the configured one before the first indexing run. The name can come
// from an index file, so it is escaped before it is shown.
func (s *Session) Floor() (floor float32, model string, source search.FloorSource, err error) {
	return s.Engine.Floor()
}

// Indexer returns an indexer that brings this session's index up to date
// with its folder. onProgress may be nil.
//
// The indexer is told the embedding price and whether embeddings are remote,
// for the estimate it makes before it embeds. Whether they are remote is the
// configuration's rule, not the embedder's Backend, which names the host of
// a remote backend and is therefore never the word "remote".
func (s *Session) Indexer(onProgress func(index.Progress)) *index.Indexer {
	return &index.Indexer{
		Store: s.Store, Root: s.Root, RootPath: s.RootPath,
		Settings: s.Config.Settings(), PDF: s.opts.PDF, OCR: s.opts.OCR, Embedder: s.Embedder,
		OCRLanguage:   s.Config.OCRLanguage(),
		RebuildReason: s.Rebuilt, OnProgress: onProgress,
		EmbeddingPricePerMillion: s.Config.Search.EmbeddingPricePerMillion,
		RemoteEmbeddings:         s.Config.RemoteEmbeddings(),
		Recorder:                 s.embedRec,
	}
}

// EmbeddedWith names where passages are embedded, for the report of a run
// that embedded some: the model and the backend, and for a remote backend
// its address, because that is where the text of the notes was sent. It is
// "" when nothing embeds. It can quote the configuration, so it is escaped
// before it is shown.
func (s *Session) EmbeddedWith() string {
	e := s.Embedder
	if e == nil {
		return ""
	}
	if s.Config.RemoteEmbeddings() {
		return fmt.Sprintf("%s (%s, at %s)", e.Model(), e.Backend(), e.Address())
	}
	return fmt.Sprintf("%s (%s)", e.Model(), e.Backend())
}

// Close releases the index and the folder. It is safe on a nil session and
// safe to call twice.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	var err error
	if s.Store != nil {
		err = s.Store.Close()
		s.Store = nil
	}
	if s.Root != nil {
		if rerr := s.Root.Close(); err == nil {
			err = rerr
		}
		s.Root = nil
	}
	s.Engine, s.Chat, s.Embedder = nil, nil, nil
	s.chatRec, s.embedRec = nil, nil
	s.redactor = nil
	return err
}
