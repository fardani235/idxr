package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/doctor"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/session"
)

// The limits of the service. They are constants, not settings.
const (
	// MaxConcurrentAsks is the most questions answered at once.
	MaxConcurrentAsks = 4
	// AskWait is how long a question waits for one of those places before it
	// is refused as busy, and RetryAfterSeconds what the refusal tells the
	// caller to wait.
	AskWait           = time.Second
	RetryAfterSeconds = 1
	// AskDeadline bounds one question, from the wait for a place to the last
	// token.
	AskDeadline = 10 * time.Minute
	// SearchDeadline bounds one search.
	SearchDeadline = 2 * time.Minute
	// storeTimeout bounds one read or write of the session store. It is not
	// cut short by the caller going away: a save is not left half done.
	storeTimeout = 30 * time.Second
	// ProgressEvery is the least time between two progress events of one
	// phase of an index run.
	ProgressEvery = 200 * time.Millisecond
	// closeWait is how long Close waits for cancelled index runs to stop.
	closeWait = 30 * time.Second
)

// Options are what a service takes from outside. The zero value of a field
// is the real machine.
type Options struct {
	// Version is the version the binary reports.
	Version string
	// ConfigPath is the configuration file; empty means the one in the user
	// configuration directory.
	ConfigPath string
	// CacheBase is the directory indexes are kept in; empty means the user
	// cache directory.
	CacheBase string
	// StateDir is the state directory, where the session store is; empty
	// means the user state directory.
	StateDir string
	// Workspace is the workspace a request that names none uses; empty means
	// the active one.
	Workspace string
	// Getenv reads the environment; nil means no environment. It supplies the
	// API key and the settings the commands read from IDXR_ variables.
	// IDXR_FOLDER and IDXR_WORKSPACE are never read through it: a folder for
	// one run is not a workspace, and the workspace of a request is the one
	// it names or the one the server was started with.
	Getenv func(string) string
	// SecretsFor overrides the operating system keyring.
	SecretsFor func(account string) llm.SecretStore
	// PDF and OCR are the extractors an index run uses.
	PDF extract.PDFExtractor
	OCR extract.OCRExtractor
	// Probes replace what doctor looks at outside the process.
	Probes doctor.Probes
}

// Service is the shared core. It is safe for concurrent use. Each request
// opens what it needs and closes it: no session and no search engine is kept
// between two requests. What a service keeps for its life is the session
// store, opened by the first request that needs it, and the index runs it
// started.
type Service struct {
	opts Options

	// base ends when the service is closed. An index run lives on it, not on
	// the request that started it.
	base   context.Context
	cancel context.CancelFunc

	// asks holds one token per question being answered.
	asks        chan struct{}
	askWait     time.Duration
	askDeadline time.Duration
	now         func() time.Time

	storeMu sync.Mutex
	store   *conversation.Store

	runsMu sync.Mutex
	runs   map[string]*indexRun // by resolved folder
	runsWG sync.WaitGroup
	closed bool

	stopOnce sync.Once
	stopping chan struct{}

	// saveErr is a test seam: when set, saving an exchange fails with it.
	saveErr error
	// asking is a test seam: when set, it is called once a question holds a
	// place, before anything is opened.
	asking func()
	// reading is a test seam: when set, it is called once a contents or a
	// related read has opened the index, before anything is read from it.
	reading func()
}

// New returns a service. Close releases it.
func New(opts Options) *Service {
	base, cancel := context.WithCancel(context.Background())
	return &Service{
		opts:        opts,
		base:        base,
		cancel:      cancel,
		asks:        make(chan struct{}, MaxConcurrentAsks),
		askWait:     AskWait,
		askDeadline: AskDeadline,
		now:         time.Now,
		runs:        map[string]*indexRun{},
		stopping:    make(chan struct{}),
	}
}

// BeginShutdown marks the service as stopping. Requests still in flight are
// answered with the stopping error rather than treated as callers that went
// away. Close calls it too; a server calls it before it ends request contexts.
func (s *Service) BeginShutdown() {
	s.stopOnce.Do(func() { close(s.stopping) })
}

func (s *Service) isStopping() bool {
	select {
	case <-s.stopping:
		return true
	default:
		return false
	}
}

// Close stops the service: it cancels the index runs it started and the
// questions it is answering, waits for the runs to stop, and closes the
// session store. It is safe to call twice.
func (s *Service) Close() error {
	s.BeginShutdown()
	s.runsMu.Lock()
	s.closed = true
	s.runsMu.Unlock()
	s.cancel()
	done := make(chan struct{})
	go func() {
		s.runsWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(closeWait):
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if s.store == nil {
		return nil
	}
	err := s.store.Close()
	s.store = nil
	return err
}

// SetSaveFailureForTest makes every save of an exchange fail with err, so a
// test can exercise an answer whose exchange could not be stored. Nothing
// outside a test calls it.
func (s *Service) SetSaveFailureForTest(err error) { s.saveErr = err }

// SetAskLimitsForTest replaces how long a question waits for a place and how
// long it may take, so a test does not wait a second or ten minutes. Nothing
// outside a test calls it.
func (s *Service) SetAskLimitsForTest(wait, deadline time.Duration) {
	s.askWait, s.askDeadline = wait, deadline
}

// SetAskingForTest sets a function called once a question holds one of the
// places, before anything is opened. Nothing outside a test calls it.
func (s *Service) SetAskingForTest(fn func()) { s.asking = fn }

// SetReadingForTest sets a function called once a contents or a related
// read has opened the index, before it reads anything from it, so a test can
// write the index in between. Nothing outside a test calls it.
func (s *Service) SetReadingForTest(fn func()) { s.reading = fn }

// getenv reads the environment for the configuration overlay and the API
// key. The two variables that choose what a run is about are not read: a
// request names its workspace, and no request is given a folder.
func (s *Service) getenv(key string) string {
	if key == "IDXR_FOLDER" || key == "IDXR_WORKSPACE" || s.opts.Getenv == nil {
		return ""
	}
	return s.opts.Getenv(key)
}

// stateDir is the state directory, or "" when the machine has none.
func (s *Service) stateDir() string { return session.StateDir(s.opts.StateDir) }

// configPath is the configuration file.
func (s *Service) configPath() (string, *Error) {
	if s.opts.ConfigPath != "" {
		return s.opts.ConfigPath, nil
	}
	path, err := config.DefaultPath()
	if err != nil {
		return "", internal(Sentence(err.Error()) + ".")
	}
	return path, nil
}

// loadConfig reads the configuration file as it is, without the environment
// and without a selected workspace. exists is false when there is none; cfg
// is then the defaults.
func (s *Service) loadConfig() (cfg config.Config, exists bool, path string, fail *Error) {
	path, fail = s.configPath()
	if fail != nil {
		return cfg, false, "", fail
	}
	cfg, exists, err := config.Load(path)
	if err != nil {
		return cfg, false, path, internal("The configuration cannot be read: " + Sentence(err.Error()) + ".")
	}
	return cfg, exists, path, nil
}

// effective is the configuration a request for the named workspace runs
// with: the file, the IDXR_ settings of the environment, and the workspace
// selected. With an empty name the server's default workspace is selected,
// and without one the active workspace. exists is false when there is no
// configuration file.
func (s *Service) effective(workspace string) (cfg config.Config, exists bool, path string, fail *Error) {
	loaded, exists, path, fail := s.loadConfig()
	if fail != nil || !exists {
		return loaded, exists, path, fail
	}
	name := s.workspaceName(workspace)
	var over config.Overrides
	if name != "" {
		over.Workspace = &name
	}
	cfg, err := config.Apply(loaded, s.getenv, over)
	if err != nil {
		var unknown *config.UnknownWorkspaceError
		if errors.As(err, &unknown) {
			return cfg, true, path, unknownWorkspace(name)
		}
		return cfg, true, path, internal("The configuration cannot be used: " + Sentence(err.Error()) + ".")
	}
	return cfg, true, path, nil
}

// workspaceName is the workspace a request means: the one it names, else the
// one the server was started with, else "" for the active one.
func (s *Service) workspaceName(requested string) string {
	if name := strings.TrimSpace(requested); name != "" {
		return name
	}
	return strings.TrimSpace(s.opts.Workspace)
}

// WorkspaceName is the configured name of the workspace a request means, as
// the configuration spells it, or "" when there is none: no configuration,
// no workspace, or a name the configuration does not hold. It is the name a
// log line carries, so what a caller sent is never written as it came.
func (s *Service) WorkspaceName(requested string) string {
	cfg, exists, _, fail := s.effective(requested)
	if fail != nil || !exists {
		return ""
	}
	if ws := cfg.SelectedWorkspace(); ws != nil {
		return ws.Name
	}
	return ""
}

// shownName is a workspace name made safe to put in a message or a detail.
// It came from a request, so it is not trusted to be a name.
func shownName(name string) string { return safetext.Truncate(safetext.Line(name), 80) }

func unknownWorkspace(name string) *Error {
	err := &config.UnknownWorkspaceError{Name: name}
	return notFound(Sentence(err.Error())+". GET /v1/workspaces lists the workspaces.", "workspace", shownName(name))
}

const noConfigText = "There is no configuration yet. Run idxr --setup in a terminal once, or write one with idxr config set."

const noWorkspaceText = "The configuration holds no workspace. Run idxr --setup in a terminal to add the first one, " +
	"or add one with idxr workspace add NAME FOLDER."

// target is the workspace a request is about: its name, its resolved
// folder, and the configuration the request runs with.
type target struct {
	cfg  config.Config
	path string // the configuration file
	name string
	root string // the resolved folder
}

// target resolves the workspace of a request. It reads the configuration,
// selects the workspace, and checks its folder as the commands do; it opens
// no index and no model, and applies no egress rule. A request for a
// workspace that is not configured, and a request with no workspace to fall
// back on, is CodeNotFound.
func (s *Service) target(workspace string) (*target, *Error) {
	cfg, exists, path, fail := s.effective(workspace)
	if fail != nil {
		return nil, fail
	}
	if !exists {
		return nil, notFound(noConfigText)
	}
	ws := cfg.SelectedWorkspace()
	if ws == nil || strings.TrimSpace(ws.Folder) == "" {
		return nil, notFound(noWorkspaceText)
	}
	if _, err := index.ResolveRoot(ws.Folder); err != nil {
		return nil, notFound("The folder of the workspace "+ws.Name+" cannot be used: "+Sentence(err.Error())+".",
			"workspace", ws.Name)
	}
	root, err := session.CheckFolder(ws.Folder, s.opts.CacheBase, path, s.opts.StateDir)
	if err != nil {
		// The folder holds one of idxr's own directories. Nothing is read
		// from it or written for it until that is changed.
		return nil, conflict("The folder of the workspace "+ws.Name+" cannot be used: "+Sentence(err.Error())+".",
			"workspace", ws.Name)
	}
	return &target{cfg: cfg, path: path, name: ws.Name, root: root}, nil
}

// indexFile is the index file of a resolved folder.
func (s *Service) indexFile(root string) (string, *Error) {
	base, err := index.CacheBase(s.opts.CacheBase)
	if err != nil {
		return "", internal(Sentence(err.Error()) + ".")
	}
	_, file := index.Location(base, root)
	return file, nil
}

// indexExists reports whether the folder has a non-empty index file.
func indexExists(file string) bool {
	info, err := os.Lstat(file)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// indexFilled reports whether file is an index whose folder was recorded, so
// an indexing run has filled it. It reads the metadata without writing.
func indexFilled(file string) bool {
	if !indexExists(file) {
		return false
	}
	folder, err := index.RecordedFolder(file)
	return err == nil && folder != ""
}

// indexNewer reports whether file is an index written by a newer build.
func indexNewer(file string) bool {
	store, err := index.OpenReadOnly(file)
	if store != nil {
		store.Close()
	}
	var newer *index.NewerSchemaError
	return errors.As(err, &newer)
}

func noIndex(t *target) *Error {
	return newError(CodeNoIndex, "The workspace "+t.name+" has no index. Run idxr index, or POST /v1/index.", "workspace", t.name)
}

// openSession opens the model session of a workspace: the path of ask,
// search, and index start. It is session.Open, with the options the commands
// give it, so the folder checks, the egress rule, the redaction rule, and
// the model clients are the ones the commands have. It never sets Confirmed:
// no request records a confirmation.
func (s *Service) openSession(ctx context.Context, t *target, mustExist bool) (*session.Session, *Error) {
	if mustExist && t.cfg.EgressIdentity() != "" {
		// The confirmation is kept in the index. Where there is no index
		// that was ever filled there is none, and that is the refusal a
		// person must act on: it comes before the missing index, also for
		// an index file that was created and left empty.
		if file, fail := s.indexFile(t.root); fail == nil && !indexFilled(file) {
			return nil, newError(CodeForbiddenEgress, EgressRefusal(t.root), "workspace", t.name, "folder", t.root)
		}
	}
	sess, err := session.Open(session.Options{
		ConfigPath: t.path,
		CacheBase:  s.opts.CacheBase,
		StateDir:   s.opts.StateDir,
		Workspace:  t.name,
		Getenv:     s.getenv,
		SecretsFor: s.opts.SecretsFor,
		PDF:        s.opts.PDF,
		OCR:        s.opts.OCR,
		Context:    ctx,
		MustExist:  mustExist,
	})
	if err == nil {
		return sess, nil
	}
	var (
		refused *session.EgressError
		unknown *config.UnknownWorkspaceError
		newer   *index.NewerSchemaError
	)
	switch {
	case errors.As(err, &refused):
		return nil, newError(CodeForbiddenEgress, EgressRefusal(refused.Folder), "workspace", t.name, "folder", refused.Folder)
	case errors.As(err, &unknown):
		return nil, unknownWorkspace(t.name)
	case errors.Is(err, session.ErrNoConfig):
		return nil, notFound(noConfigText)
	case errors.Is(err, session.ErrNoWorkspace):
		return nil, notFound(noWorkspaceText)
	case errors.Is(err, session.ErrNoIndex):
		if file, fail := s.indexFile(t.root); fail == nil && indexNewer(file) {
			return nil, conflict("The index of the workspace "+t.name+" was written by a newer build of idxr. It was left as it is.",
				"workspace", t.name)
		}
		return nil, noIndex(t)
	case errors.As(err, &newer):
		return nil, conflict("The index of the workspace "+t.name+" was written by a newer build of idxr. It was left as it is.",
			"workspace", t.name)
	case ctx.Err() != nil:
		return nil, s.contextError(ctx)
	}
	return nil, internal("The workspace "+t.name+" cannot be opened: "+safetext.Truncate(Sentence(err.Error()), 300)+".",
		"workspace", t.name)
}

// contextError is the error of an operation whose context ended: a timeout
// when it passed its deadline, a server that is stopping when that is what
// ended it, and a caller that went away otherwise. Only the last has nobody
// to answer: a caller that is still there is told why its request ended.
func (s *Service) contextError(ctx context.Context) *Error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return newError(CodeTimeout, "The request passed its time limit and was stopped.")
	case s.isStopping() || s.base.Err() != nil:
		return stopping()
	}
	return newError(CodeCancelled, "The request was cancelled.")
}

// stopping is the error of a request the server ended because it is
// stopping.
func stopping() *Error {
	return internal("The server is stopping, so the request was not finished.")
}

// openIndex opens the index of a workspace for a local read: read-only, as
// an immutable file, so nothing is written, no lock is taken, no model
// client is built, and no egress rule applies. An index that is not there is
// CodeNoIndex. One with a write-ahead log pending, which a read would have
// to write to use, is CodeConflict.
func (s *Service) openIndex(t *target) (*index.Store, *Error) {
	file, fail := s.indexFile(t.root)
	if fail != nil {
		return nil, fail
	}
	if !indexExists(file) {
		return nil, noIndex(t)
	}
	store, err := index.OpenReadOnly(file)
	var (
		schema *index.SchemaError
		newer  *index.NewerSchemaError
	)
	switch {
	case err == nil:
	case errors.Is(err, index.ErrPendingWAL):
		return nil, conflict("The index of the workspace "+t.name+" has a write-ahead log pending: a run has it open and has written to it, "+
			"or an indexing run was interrupted. Wait for the run, or start one to finish it.", "workspace", t.name)
	case errors.As(err, &newer):
		return nil, conflict("The index of the workspace "+t.name+" was written by a newer build of idxr. It was left as it is.",
			"workspace", t.name)
	case errors.As(err, &schema):
		return nil, newError(CodeNoIndex, "The index of the workspace "+t.name+
			" was written by another version of idxr and was left as it is. Run idxr index, or POST /v1/index, to bring it up to date.",
			"workspace", t.name)
	default:
		return nil, internal("The index of the workspace "+t.name+" cannot be read.", "workspace", t.name)
	}
	// The first indexing run records the folder. Without it the file is an
	// index that was only ever created.
	recorded, err := store.Meta(index.MetaRootPath)
	switch {
	case err != nil:
		store.Close()
		return nil, s.readFailure(t, store, err)
	case recorded == "":
		store.Close()
		return nil, noIndex(t)
	}
	return store, nil
}

// readFailure is the error of a read of an index opened read-only. An
// immutable read takes no lock, so an index a run wrote meanwhile can read
// as broken: that is a conflict to try again after, not a failure.
func (s *Service) readFailure(t *target, store *index.Store, err error) *Error {
	if store != nil && store.Changed() {
		return conflict("The index of the workspace "+t.name+" was written by a run while it was read. Try again.", "workspace", t.name)
	}
	// The cause can quote stored metadata or a passage, so it is not put in
	// the answer: a person checks the index with idxr doctor.
	return internal("The index of the workspace "+t.name+" cannot be read.", "workspace", t.name)
}

// folderKey is the folder a workspace's sessions are stored under: where the
// folder really is, as the session that indexes it resolves it. A folder
// that is not there now is compared by its name.
func folderKey(folder string) string {
	if root, err := index.ResolveRoot(folder); err == nil {
		return root
	}
	if abs, err := filepath.Abs(folder); err == nil {
		return abs
	}
	return filepath.Clean(folder)
}

// StateDirProblem is why the state directory cannot be used with this
// configuration, or "": it is inside the folder of a configured workspace,
// and idxr writes nothing inside a folder it indexes. Both servers refuse to
// start with one, and the session store is not opened with one.
func (s *Service) StateDirProblem() string {
	cfg, _, _, fail := s.loadConfig()
	if fail != nil {
		// A configuration that cannot be read cannot be checked for a
		// workspace around the state directory: refuse rather than skip the
		// check.
		return fail.Message
	}
	dir := s.stateDir()
	if root, name, inside := insideWorkspace(cfg, dir); inside {
		return "The state directory " + dir + " is inside the folder " + root + " of the workspace " + name +
			", and idxr writes nothing inside an indexed folder. Move it with XDG_STATE_HOME."
	}
	return ""
}

// insideWorkspace reports whether path lies inside the folder of a configured
// workspace of cfg, and names the folder and workspace when it does.
func insideWorkspace(cfg config.Config, path string) (root, workspace string, inside bool) {
	if path == "" {
		return "", "", false
	}
	for _, w := range cfg.Workspaces {
		if root := folderKey(w.Folder); index.Contains(root, path) {
			return root, w.Name, true
		}
	}
	return "", "", false
}

// InsideWorkspace reports whether path lies inside the folder of a
// configured workspace, and names the folder and the workspace when it does.
// The comparison is by where the path and the folders really are, so a link
// into a folder counts as inside it. A configuration that cannot be read
// names no workspace.
func (s *Service) InsideWorkspace(path string) (root, workspace string, inside bool) {
	if path == "" {
		return "", "", false
	}
	cfg, _, _, fail := s.loadConfig()
	if fail != nil {
		return "", "", false
	}
	return insideWorkspace(cfg, path)
}

// CheckWorkspace reports whether the workspace the server was started with
// is configured. It is nil when no configuration exists yet: the workspace
// list is then empty, and every request that needs a workspace says so. A
// configuration that exists but cannot be read is an error even when no
// workspace was named, so startup does not skip the safety checks.
func (s *Service) CheckWorkspace() *Error {
	if s.workspaceName("") == "" {
		_, _, _, fail := s.loadConfig()
		return fail
	}
	_, _, _, fail := s.effective("")
	return fail
}

// conversations returns the session store of the process, opening it the
// first time it is needed. For a read the store is opened only when the
// machine has one: with none the result is nil and no error, and nothing is
// created. For a write the store is created when it is missing.
//
// The store is one connection, so the writes of concurrent requests are done
// one after another. It is not opened, and not written, while the state
// directory lies inside an indexed folder.
func (s *Service) conversations(write bool) (*conversation.Store, *Error) {
	dir := s.stateDir()
	if dir == "" {
		if !write {
			return nil, nil
		}
		return nil, internal("This machine has no user state directory, so no conversation can be stored. Set XDG_STATE_HOME.")
	}
	if problem := s.StateDirProblem(); problem != "" {
		return nil, conflict(problem)
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if s.store != nil {
		return s.store, nil
	}
	if s.base.Err() != nil {
		// The service was closed, and its store with it. It is not opened
		// again for a request that is still on its way out.
		return nil, stopping()
	}
	var (
		store *conversation.Store
		err   error
	)
	if write {
		store, err = conversation.Open(dir)
	} else {
		store, err = conversation.OpenExisting(dir)
		if errors.Is(err, conversation.ErrNoStore) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, storeFailure(err)
	}
	s.store = store
	return store, nil
}

func storeFailure(err error) *Error {
	return internal("The session store cannot be used: " + safetext.Truncate(Sentence(err.Error()), 300) + ".")
}

// storeContext is the context of one read or write of the session store. It
// outlives the request: a save is not stopped by the caller going away.
func storeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), storeTimeout)
}
