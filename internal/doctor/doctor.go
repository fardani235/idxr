// Package doctor reports whether this machine can index and answer: one
// check per part, each with a status, a detail, and a hint when there is
// something to do.
//
// It reads and never writes. It uses internal/session only for the shared
// state-directory rule, and creates nothing there; it reads the configuration
// and the folder directly and opens the index only when the file exists,
// read-only.
// The egress log is read the same way: without a lock, a mode change, or a
// directory created for it.
// Nothing from the folder is sent anywhere: the only requests are a model
// list from the local service and, when the configuration was confirmed in
// the setup screen, a model list from the remote endpoint.
//
// The package prints nothing. A check's text can quote a path, the
// configuration, or a backend's reply; WriteText escapes it, and a caller
// that shows it another way escapes it as well.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"idxr/internal/config"
	"idxr/internal/egress"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
)

// Status is the result of one check.
type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
	Skip Status = "skip"
)

// Check names, in report order.
const (
	CheckRuntime       = "runtime"
	CheckConfiguration = "configuration"
	CheckWorkspaces    = "workspaces"
	// CheckWorkspace is a workspace that was not examined and whose folder
	// is missing; there is one such check for each.
	CheckWorkspace    = "workspace"
	CheckFolder       = "folder"
	CheckPdftotext    = "pdftotext"
	CheckOCR          = "ocr"
	CheckIndex        = "index"
	CheckDisk         = "disk"
	CheckLocalService = "local service"
	CheckChatModel    = "chat model"
	CheckEmbedding    = "embedding model"
	CheckEgress       = "egress log"
)

// Check is one line of the report.
type Check struct {
	Name   string
	Status Status
	// Detail is a short sentence a person can act on.
	Detail string
	// Hint names what fixes it, usually a command. It is empty when there is
	// nothing to do.
	Hint string
}

// Report is the outcome of a run.
type Report struct {
	Checks []Check
	// Interrupted says the run was cancelled. Checks holds the ones that
	// finished before that.
	Interrupted bool
}

// OK reports that no check failed. A warning does not make it false.
func (r Report) OK() bool { return r.Count(Fail) == 0 }

// Count is the number of checks with status s.
func (r Report) Count(s Status) int {
	n := 0
	for _, c := range r.Checks {
		if c.Status == s {
			n++
		}
	}
	return n
}

// Limits and thresholds.
const (
	// ProbeTimeout bounds each probe that waits on something else: the model
	// services, the keyring, and pdftotext.
	ProbeTimeout = 3 * time.Second
	// IntegrityTimeout bounds the integrity check, which reads the whole
	// index and takes time in proportion to its size.
	IntegrityTimeout = 30 * time.Second
	// MinFreeBytes is the least free space that lets a run write at all.
	MinFreeBytes = 1 << 20
	// RecommendedFreeBytes is the least free space for an index rebuild.
	RecommendedFreeBytes = 256 << 20
)

// The bounds as variables, so a test does not wait for them.
var (
	probeTimeout     = ProbeTimeout
	integrityTimeout = IntegrityTimeout
)

// Hints.
const (
	hintSetup = "idxr --setup"
	hintIndex = "idxr index"
	hintServe = "ollama serve"
)

const noConfiguration = "no configuration"

// envFolder is the variable that names the folder over the configuration.
const envFolder = "IDXR_FOLDER"

// envWorkspace is the variable that selects a workspace over the active one.
const envWorkspace = "IDXR_WORKSPACE"

// hintWorkspaces is the hint for a workspace whose folder cannot be used.
const hintWorkspaces = "idxr workspace list; " + envWorkspace + " or " + envFolder + " chooses another for a run"

// Options say what to examine.
type Options struct {
	// Version is the version the binary reports.
	Version string
	// ConfigPath is the configuration file; empty means the one in the user
	// configuration directory.
	ConfigPath string
	// CacheBase is the directory indexes are kept in; empty means the user
	// cache directory.
	CacheBase string
	// StateDir is the directory the terminal writes copied citations and
	// exported answers under; empty means the user state directory.
	StateDir string
	// Workspace selects the workspace to examine, over IDXR_WORKSPACE.
	Workspace string
	// Folder is examined instead of the configured folder.
	Folder string
	// Getenv reads the environment; nil means no environment.
	Getenv func(string) string
	// SecretsFor overrides the operating system keyring.
	SecretsFor func(account string) llm.SecretStore
	// PDF is the extractor the commands use. Its Program, when set, is the
	// pdftotext that is examined.
	PDF extract.PDFExtractor
	// OCR is the OCR fallback the commands use. Its Tesseract and Pdftoppm,
	// when set, are the programs examined.
	OCR extract.OCRExtractor
	// Probes replace the parts that look outside the process. A nil field is
	// the real implementation.
	Probes Probes
	// Now is the clock the age of the approximate vector index is measured
	// with; nil means the system clock.
	Now func() time.Time
}

// Probes are the looks outside the process. A test replaces the ones it
// needs.
type Probes struct {
	// FindPdftotext resolves the pdftotext program.
	FindPdftotext func() (string, error)
	// PdftotextVersion runs program and returns the version it reports.
	PdftotextVersion func(ctx context.Context, program string) (string, error)
	// FindTesseract and FindPdftoppm resolve the two OCR programs.
	FindTesseract func() (string, error)
	FindPdftoppm  func() (string, error)
	// TesseractVersion and PdftoppmVersion run a program and return the
	// version it reports.
	TesseractVersion func(ctx context.Context, program string) (string, error)
	PdftoppmVersion  func(ctx context.Context, program string) (string, error)
	// FreeBytes is the free space on the filesystem that holds dir. It
	// returns errors.ErrUnsupported where that cannot be asked.
	FreeBytes func(dir string) (uint64, error)
	// LocalModels lists the models of the local service at url.
	LocalModels func(ctx context.Context, url string) ([]llm.ModelInfo, error)
	// RemoteModels asks the remote endpoint for its model list, which also
	// checks its address and key.
	RemoteModels func(ctx context.Context, remote *llm.Remote) ([]string, error)
	// ChatContext resolves the context window a prompt for the configured
	// chat model is sized to, and where the number came from. remote is the
	// checked endpoint and is nil for a local model. For a local model with
	// no window configured it asks the local service; for a remote one it
	// contacts nothing.
	ChatContext func(ctx context.Context, cfg config.Config, remote *llm.Remote) (int, llm.ContextSource)
}

func (p Probes) withDefaults() Probes {
	if p.FindPdftotext == nil {
		p.FindPdftotext = extract.FindPdftotext
	}
	if p.PdftotextVersion == nil {
		p.PdftotextVersion = pdftotextVersion
	}
	if p.FindTesseract == nil {
		p.FindTesseract = extract.FindTesseract
	}
	if p.FindPdftoppm == nil {
		p.FindPdftoppm = extract.FindPdftoppm
	}
	if p.TesseractVersion == nil {
		p.TesseractVersion = extract.TesseractVersion
	}
	if p.PdftoppmVersion == nil {
		p.PdftoppmVersion = extract.PdftoppmVersion
	}
	if p.FreeBytes == nil {
		p.FreeBytes = freeBytes
	}
	if p.LocalModels == nil {
		p.LocalModels = func(ctx context.Context, url string) ([]llm.ModelInfo, error) {
			local, err := llm.NewLocal(url)
			if err != nil {
				return nil, err
			}
			return local.Models(ctx)
		}
	}
	if p.RemoteModels == nil {
		p.RemoteModels = func(ctx context.Context, remote *llm.Remote) ([]string, error) {
			return remote.Models(ctx)
		}
	}
	if p.ChatContext == nil {
		p.ChatContext = chatContext
	}
	return p
}

// Run examines the machine and returns the report. It stops at the first
// check that ctx interrupts; that check is not in the report.
func Run(ctx context.Context, opts Options) Report {
	if ctx == nil {
		ctx = context.Background()
	}
	opts.Probes = opts.Probes.withDefaults()
	d := &run{ctx: ctx, opts: opts}
	defer d.close()

	var report Report
	for _, check := range []func() Check{
		d.runtime, d.configuration, d.workspaces, d.folder, d.pdftotext, d.ocr, d.index,
		d.disk, d.localService, d.chatModel, d.embeddingModel, d.egressLog,
	} {
		if ctx.Err() != nil {
			report.Interrupted = true
			break
		}
		d.extra = nil
		c := check()
		if ctx.Err() != nil {
			// The probe was cut short, so what it found is not a finding.
			report.Interrupted = true
			break
		}
		report.Checks = append(report.Checks, c)
		report.Checks = append(report.Checks, d.extra...)
	}
	return report
}

// run is the state the checks share. Each check leaves what the later ones
// need: the configuration, the resolved folder, the open index.
type run struct {
	ctx  context.Context
	opts Options

	// cfg is nil when there is no usable configuration.
	cfg *config.Config
	// workspaceErr is the selection of a workspace that the configuration
	// does not hold.
	workspaceErr error
	// extra are checks a check adds after itself, such as one per workspace
	// that was not examined.
	extra []Check
	// root is the resolved folder, or "" with rootWhy saying why not.
	root    string
	rootWhy string
	// store is the index opened read-only, or nil.
	store *index.Store
	// indexUnread says an index is there and could not be read, so what it
	// records is unknown rather than absent.
	indexUnread bool

	modelsAsked bool
	models      []llm.ModelInfo
	modelsErr   error

	remoteAsked bool
	remote      *llm.Remote
	remoteCheck Check    // the failure, when remote is nil
	remoteList  []string // the models the endpoint lists, when remote is not nil
	keySource   string
}

func (d *run) close() {
	if d.store != nil {
		d.store.Close()
		d.store = nil
	}
}

// probeContext bounds one probe.
func (d *run) probeContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(d.ctx, probeTimeout)
}

func ok(name, detail string) Check   { return Check{Name: name, Status: OK, Detail: detail} }
func skip(name, detail string) Check { return Check{Name: name, Status: Skip, Detail: detail} }
func warn(name, detail, hint string) Check {
	return Check{Name: name, Status: Warn, Detail: detail, Hint: hint}
}
func fail(name, detail, hint string) Check {
	return Check{Name: name, Status: Fail, Detail: detail, Hint: hint}
}

// reason is an error as part of a detail: one line, of bounded length.
func reason(err error) string {
	return safetext.Truncate(safetext.Line(err.Error()), 200)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// --- machine checks ---

func (d *run) runtime() Check {
	version := d.opts.Version
	if version == "" {
		version = "dev"
	}
	return ok(CheckRuntime, fmt.Sprintf("idxr %s, %s, %s/%s", version, runtime.Version(), runtime.GOOS, runtime.GOARCH))
}

func (d *run) configuration() Check {
	if d.opts.ConfigPath == "" {
		path, err := config.DefaultPath()
		if err != nil {
			return fail(CheckConfiguration, reason(err), "")
		}
		d.opts.ConfigPath = path
	}
	cfg, exists, err := config.Load(d.opts.ConfigPath)
	switch {
	case err != nil:
		return fail(CheckConfiguration, configProblem(d.opts.ConfigPath, err), hintSetup)
	case !exists:
		return fail(CheckConfiguration, "there is none at "+d.opts.ConfigPath, hintSetup)
	}
	// The commands lay the environment over the file, so the doctor examines
	// what they would run with, and says which variables changed it.
	// The workspace is selected here and not by Apply, so that a name the
	// file does not hold is reported by the folder check, with the other
	// checks still run on the file's settings.
	getenv := d.opts.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	name := strings.TrimSpace(d.opts.Workspace)
	if name == "" {
		name = strings.TrimSpace(getenv(envWorkspace))
	}
	withoutWorkspace := func(k string) string {
		if k == envWorkspace {
			return ""
		}
		return getenv(k)
	}
	// The examined workspace's own search and OCR settings are laid over the
	// global ones, under the variables, as the commands lay them. A folder
	// for the run is not a workspace: it is examined with the global
	// settings, and so is a name the file does not hold.
	var over config.Overrides
	apply := config.Apply
	unknown := name != "" && cfg.FindWorkspace(name) < 0
	if name != "" && !unknown {
		over.Workspace = &name
	}
	if unknown || d.opts.Folder != "" {
		apply = config.ApplyGlobal
	}
	effective, err := apply(cfg, withoutWorkspace, over)
	if err == nil && unknown {
		d.workspaceErr = &config.UnknownWorkspaceError{Name: name}
	}
	if err != nil {
		// The file loaded, so the value that is wrong came from a variable,
		// or is one a variable brought into use. The setup screen does not
		// read the variables and cannot fix that.
		return fail(CheckConfiguration, configProblem(d.opts.ConfigPath, err), "correct or unset the IDXR_ variables, then run idxr config")
	}
	d.cfg = &effective
	if set := config.Sources(d.opts.Getenv, config.Overrides{}); len(set) > 0 {
		return ok(CheckConfiguration, d.opts.ConfigPath+", with "+strings.Join(set, ", ")+" from the environment")
	}
	return ok(CheckConfiguration, d.opts.ConfigPath)
}

// configProblem names the file once and then what is wrong with it. The
// error names the file as well, in more than one form; that is taken out so
// a long path cannot push the cause out of the detail.
func configProblem(path string, err error) string {
	text := pathless(err).Error()
	text = strings.ReplaceAll(text, "configuration file "+path, "")
	text = strings.ReplaceAll(text, path, "")
	text = strings.TrimLeft(text, ": ")
	if text == "" {
		text = "cannot be read"
	}
	text = safetext.Truncate(safetext.Line(text), 200)
	if strings.HasPrefix(text, "is ") {
		return path + " " + text
	}
	return path + ": " + text
}

// examined is the workspace whose folder the folder check examines, or nil
// when the folder is one given for the run.
func (d *run) examined() *config.Workspace {
	if d.cfg == nil || d.workspaceErr != nil || d.opts.Folder != "" {
		return nil
	}
	if d.opts.Getenv != nil && strings.TrimSpace(d.opts.Getenv(envFolder)) != "" {
		return nil
	}
	return d.cfg.SelectedWorkspace()
}

// workspaces lists the workspaces, names the active one and the examined
// one, and adds a skip check for each other workspace whose folder is
// missing. It only looks at the folders; it reads none of them.
func (d *run) workspaces() Check {
	if d.cfg == nil {
		return skip(CheckWorkspaces, noConfiguration)
	}
	if len(d.cfg.Workspaces) == 0 {
		return skip(CheckWorkspaces, "the configuration holds no workspace")
	}
	examined := d.examined()
	detail := plural(len(d.cfg.Workspaces), "workspace", "workspaces") + ", " + d.cfg.Active + " is active"
	if examined != nil && examined.Name != d.cfg.Active {
		detail += ", " + examined.Name + " is examined"
	}
	for _, w := range d.cfg.Workspaces {
		if examined != nil && w.Name == examined.Name {
			continue
		}
		if _, err := os.Stat(w.Folder); err != nil {
			d.extra = append(d.extra, skip(CheckWorkspace,
				w.Name+": "+safetext.Truncate(safetext.Line(w.Folder), 200)+" "+missingReason(err)+"; not examined"))
		}
	}
	return ok(CheckWorkspaces, detail)
}

// missingReason says why a folder cannot be looked at.
func missingReason(err error) string {
	if errors.Is(err, os.ErrNotExist) {
		return "does not exist"
	}
	return "cannot be read: " + reason(pathless(err))
}

func (d *run) folder() Check {
	// A name the file does not hold is a failure even when a folder is given
	// for the run: the run commands refuse it, so the report must too.
	if d.workspaceErr != nil {
		d.rootWhy = "the workspace does not exist"
		return fail(CheckFolder, reason(d.workspaceErr), "idxr workspace list")
	}
	folder, hint, label := d.opts.Folder, "", ""
	if folder == "" {
		if d.cfg == nil {
			d.rootWhy = noConfiguration
			return skip(CheckFolder, noConfiguration)
		}
		folder, hint = d.cfg.Folder, hintWorkspaces
		if d.opts.Getenv != nil && strings.TrimSpace(d.opts.Getenv(envFolder)) != "" {
			// The setup screen does not change a folder the environment names.
			hint = "set " + envFolder + " to the folder, or unset it"
		} else if w := d.examined(); w != nil {
			label = "workspace " + w.Name + ": "
		} else if strings.TrimSpace(folder) == "" {
			d.rootWhy = "there is no workspace"
			return fail(CheckFolder, "the configuration holds no workspace", hintSetup+" adds the first one; "+envFolder+" gives a folder for a run")
		}
	}
	d.rootWhy = "the folder cannot be used"
	root, err := index.ResolveRoot(folder)
	if err != nil {
		return fail(CheckFolder, label+reason(err), hint)
	}
	// The tool never writes inside the indexed folder, so a folder that
	// holds its cache, its configuration, or its state directory is refused
	// by every command.
	configDir := ""
	if d.opts.ConfigPath != "" {
		configDir = filepath.Dir(d.opts.ConfigPath)
	}
	cacheBase, _ := index.CacheBase(d.opts.CacheBase)
	if err := index.CheckOutside(root, cacheBase, configDir, session.StateDir(d.opts.StateDir)); err != nil {
		return fail(CheckFolder, label+reason(err), "")
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return fail(CheckFolder, label+root+" cannot be read: "+reason(pathless(err)), "")
	}
	defer dir.Close()
	files, err := extract.Walk(d.ctx, dir)
	if err != nil {
		return fail(CheckFolder, label+root+" cannot be read: "+reason(pathless(err)), "")
	}
	d.root, d.rootWhy = root, ""
	if len(files) == 0 {
		return warn(CheckFolder, label+root+", no Markdown, PDF, text, HTML, DOCX, or EPUB files", "")
	}
	return ok(CheckFolder, label+root+", "+plural(len(files), "supported file", "supported files"))
}

// pathless drops the path from a file error; the detail names it already.
func pathless(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func (d *run) pdftotext() Check {
	const hint = "install poppler (the package is often named poppler-utils)"
	program := d.opts.PDF.Program
	if program == "" {
		found, err := d.opts.Probes.FindPdftotext()
		if err != nil {
			return warn(CheckPdftotext, "not installed; PDF files will be reported as unreadable, and Markdown files are still indexed", hint)
		}
		program = found
	}
	ctx, cancel := d.probeContext()
	defer cancel()
	version, err := d.opts.Probes.PdftotextVersion(ctx, program)
	switch {
	case err != nil:
		return warn(CheckPdftotext, program+" did not report a version: "+reason(err), hint)
	case version == "":
		return warn(CheckPdftotext, program+" did not report a version", hint)
	}
	return ok(CheckPdftotext, program+", version "+version)
}

// ocr reports the two programs of the OCR fallback. A missing one is a
// warning: scanned PDF pages are then left without text, as they always
// were, and nothing else changes.
func (d *run) ocr() Check {
	type program struct {
		name, path, install string
		find                func() (string, error)
		version             func(context.Context, string) (string, error)
	}
	programs := []program{
		{name: extract.TesseractName, path: d.opts.OCR.Tesseract, install: "tesseract (the package is often named tesseract-ocr)",
			find: d.opts.Probes.FindTesseract, version: d.opts.Probes.TesseractVersion},
		{name: extract.PdftoppmName, path: d.opts.OCR.Pdftoppm, install: "poppler (the package is often named poppler-utils)",
			find: d.opts.Probes.FindPdftoppm, version: d.opts.Probes.PdftoppmVersion},
	}
	var missing, installs []string
	for i, p := range programs {
		if p.path != "" {
			continue
		}
		found, err := p.find()
		if err != nil || found == "" {
			missing, installs = append(missing, p.name), append(installs, p.install)
			continue
		}
		programs[i].path = found
	}
	if len(missing) > 0 {
		verb := " is"
		if len(missing) > 1 {
			verb = " are"
		}
		return warn(CheckOCR, strings.Join(missing, " and ")+verb+" not installed; scanned PDF pages are not OCRed, and text PDF pages are still indexed",
			"install "+strings.Join(installs, " and "))
	}
	var found []string
	for _, p := range programs {
		ctx, cancel := d.probeContext()
		version, err := p.version(ctx, p.path)
		cancel()
		switch {
		case err != nil:
			return warn(CheckOCR, p.path+" did not report a version: "+reason(err), "install "+p.install)
		case version == "":
			return warn(CheckOCR, p.path+" did not report a version", "install "+p.install)
		}
		found = append(found, p.path+", version "+version)
	}
	return ok(CheckOCR, strings.Join(found, "; ")+"; scanned PDF pages are OCRed")
}

func (d *run) index() Check {
	if d.root == "" {
		return skip(CheckIndex, d.rootWhy)
	}
	cacheBase, err := index.CacheBase(d.opts.CacheBase)
	if err != nil {
		return fail(CheckIndex, reason(err), "")
	}
	_, file := index.Location(cacheBase, d.root)
	const hintRebuild = "remove the index file, then run idxr index"

	info, err := os.Lstat(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return warn(CheckIndex, "this folder has not been indexed yet", hintIndex)
	case err != nil:
		return fail(CheckIndex, file+" cannot be read: "+reason(pathless(err)), "")
	case !info.Mode().IsRegular():
		return fail(CheckIndex, file+" is not a regular file", "")
	case info.Size() == 0:
		return warn(CheckIndex, file+" was created but never filled", hintIndex)
	}

	store, err := index.OpenReadOnly(file)
	var (
		schema *index.SchemaError
		newer  *index.NewerSchemaError
		broken *index.DamagedError
	)
	switch {
	case errors.Is(err, index.ErrPendingWAL):
		d.indexUnread = true
		return warn(CheckIndex, file+" has a write-ahead log pending: another run has the index open, or a run was interrupted; it was left as it is and the index was not read", hintIndex)
	case errors.As(err, &newer):
		// A newer build wrote it. No run of this build upgrades, rebuilds, or
		// deletes it, so the commands fail until one of the two is done.
		d.indexUnread = true
		return fail(CheckIndex, fmt.Sprintf("%s was written by a newer build of idxr (schema %s, this build uses %d); this build refuses it and leaves it as it is",
			file, safetext.Truncate(safetext.Line(newer.Found), 40), newer.Build),
			"use the newer idxr, or remove the index file and run idxr index to rebuild it with this one")
	case errors.As(err, &schema):
		d.indexUnread = true
		found := schema.Found
		if found == "" {
			found = "none"
		}
		uses := index.SchemaVersion
		if schema.Plan != nil {
			uses = strconv.Itoa(schema.Plan.To)
		}
		was := fmt.Sprintf("%s was written by another version (schema %s, this build uses %s)",
			file, safetext.Truncate(safetext.Line(found), 40), uses)
		if plan := schema.Plan; plan != nil && !plan.Destructive {
			return warn(CheckIndex, was+"; the next run upgrades this index in place and keeps its passages", hintIndex)
		}
		why := "it cannot be upgraded"
		if schema.Plan != nil && schema.Plan.Reason != "" {
			why = schema.Plan.Reason
		}
		return warn(CheckIndex, was+"; the next run rebuilds this index because "+why+d.rebuildCost(), hintIndex)
	case errors.As(err, &broken):
		d.indexUnread = true
		return fail(CheckIndex, file+" is damaged: "+safetext.Truncate(safetext.Line(broken.Reason), 200), hintRebuild)
	case err != nil:
		return fail(CheckIndex, file+" cannot be read: "+reason(pathless(err)), "")
	}

	// unreadable reports a read that failed. An index another run wrote
	// while it was read is not known to be damaged.
	unreadable := func(what string) Check {
		d.indexUnread = true
		changed := store.Changed()
		store.Close()
		if changed {
			return warn(CheckIndex, file+" was written by another run while it was checked", "idxr doctor")
		}
		return fail(CheckIndex, file+" "+what, hintRebuild)
	}

	recorded, err := store.Meta(index.MetaRootPath)
	if err != nil {
		return unreadable("cannot be read: " + reason(err))
	}
	files, passages, err := store.Counts()
	if err != nil {
		return unreadable("cannot be read: " + reason(err))
	}
	// The keyword tokenizer is read from the index: no model is contacted.
	// An index that records none was built with the English one. A record
	// that is not a tokenizer is reported after the integrity check, which
	// says more about a damaged file than this does.
	keyword, keywordErr := store.KeywordTokenizer()
	if _, unknown := errors.AsType[*index.TokenizerError](keywordErr); keywordErr != nil && !unknown {
		return unreadable("cannot be read: " + reason(keywordErr))
	}
	ctx, cancel := context.WithTimeout(d.ctx, integrityTimeout)
	defer cancel()
	problem, err := store.QuickCheck(ctx)
	switch {
	case err != nil && d.ctx.Err() != nil:
		store.Close()
		return Check{} // interrupted; Run drops it
	case err != nil && ctx.Err() != nil:
		d.store = store
		return warn(CheckIndex, fmt.Sprintf("%s: the integrity check did not finish within %s", file, integrityTimeout), "")
	case err != nil:
		return unreadable("could not be checked: " + reason(err))
	case problem != "":
		return unreadable("failed the integrity check: " + safetext.Truncate(safetext.Line(problem), 200))
	}

	d.store = store
	if recorded == "" {
		return warn(CheckIndex, file+" was created but never filled", hintIndex)
	}
	present, err := store.HasKeywordTable()
	if err != nil {
		return unreadable("cannot be read: " + reason(err))
	}
	if !present {
		return fail(CheckIndex, file+" has no keyword index; questions fail until it is rebuilt", hintIndex)
	}
	if te, unknown := errors.AsType[*index.TokenizerError](keywordErr); unknown {
		// Questions fail on such an index, with this reason. The file itself
		// is sound, and the next indexing run rebuilds the keyword index.
		return fail(CheckIndex, fmt.Sprintf("%s records a keyword tokenizer this build does not know: %s; questions fail until the keyword index is rebuilt",
			file, reason(te.Err)), hintIndex)
	}
	return ok(CheckIndex, fmt.Sprintf("%s, %s, %s, %s tokenizer", file, plural(files, "file", "files"),
		plural(passages, "passage", "passages"), keyword)+d.vectorIndex(store))
}

// vectorIndex is the part of the index detail that names the vector index a
// question would use: its kind, the memory a question needs, and for the
// approximate index its lists, its probes, and when and how long it was
// built. It is empty for an index without embeddings, and when the record
// cannot be read: the index check has passed by then, and what cannot be
// said is left out.
func (d *run) vectorIndex(store *index.Store) string {
	st, err := store.Embedding()
	if err != nil {
		return ""
	}
	ctx, cancel := d.probeContext()
	defer cancel()
	limits := index.DefaultVectorLimits()
	plan, err := store.PlanVectors(ctx, st, limits)
	if err != nil {
		return ""
	}
	memory := ", about " + index.FormatBytes(plan.Bytes) + " of memory a question"
	switch plan.Kind {
	case index.VectorKindMemory:
		return "; vector index: exact scan in memory" + memory
	case index.VectorKindExact:
		out := "; vector index: exact scan from disk" + memory
		if st.Vectors > limits.ExactMax {
			out += "; the approximate index is missing or out of date, and the next idxr index builds it"
		}
		return out
	case index.VectorKindIVF:
		out := fmt.Sprintf("; vector index: approximate (ivf), %s, %s", plural(plan.Lists, "list", "lists"), plural(plan.Probes, "probe", "probes")) + memory
		if !plan.Built.IsZero() {
			out += ", built " + age(d.now().Sub(plan.Built))
			if plan.Took > 0 {
				out += " in " + roundDuration(plan.Took)
			}
		}
		return out
	}
	return ""
}

// now is the time the build age is measured from.
func (d *run) now() time.Time {
	if d.opts.Now != nil {
		return d.opts.Now()
	}
	return time.Now()
}

// age says how long ago something happened, coarsely. The time comes from
// the index file, so one in the future, or absurdly far back, is not
// believed.
func age(d time.Duration) string {
	switch {
	case d < 0, d > 100*365*24*time.Hour:
		return "at an unknown time"
	case d < time.Minute:
		return "less than a minute ago"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute", "minutes") + " ago"
	case d < 48*time.Hour:
		return plural(int(d/time.Hour), "hour", "hours") + " ago"
	}
	return plural(int(d/(24*time.Hour)), "day", "days") + " ago"
}

// roundDuration writes a build time with no more precision than it is read
// with.
func roundDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

// rebuildCost says what a rebuild of the index repeats besides reading the
// files: the embedding, and where the passages go for it. It is empty for
// keyword search.
func (d *run) rebuildCost() string {
	if d.cfg == nil || d.cfg.Search.Mode != config.SearchHybrid {
		return ""
	}
	model := safetext.Truncate(safetext.Line(d.cfg.ActiveEmbeddingModel()), 80)
	if !d.cfg.RemoteEmbeddings() {
		return ", and embeds every passage again with " + model + " (local)"
	}
	// Only the host is named: the address is a configuration value that was
	// not validated here.
	host := "the API endpoint"
	if u, err := llm.CheckRemoteURL(d.cfg.Remote.URL); err == nil {
		host = u.Host
	}
	return ", and sends every passage to " + safetext.Line(host) + " again to embed it with " + model +
		", once that is confirmed again in the setup screen"
}

func (d *run) disk() Check {
	cacheBase, err := index.CacheBase(d.opts.CacheBase)
	if err != nil {
		return skip(CheckDisk, "no usable cache directory: "+reason(err))
	}
	dir, found := existingAncestor(cacheBase)
	if !found {
		return skip(CheckDisk, "no usable cache directory: nothing on the way to "+cacheBase+" exists")
	}
	free, err := d.opts.Probes.FreeBytes(dir)
	switch {
	case errors.Is(err, errors.ErrUnsupported):
		return skip(CheckDisk, "free space cannot be read on this platform")
	case err != nil:
		return skip(CheckDisk, "free space under "+dir+" cannot be read: "+reason(pathless(err)))
	}
	const hint = "free some space on the disk that holds the cache directory"
	detail := formatBytes(free) + " free"
	switch {
	case free < MinFreeBytes:
		return fail(CheckDisk, detail+" under "+dir+"; an index cannot be written", hint)
	case free < RecommendedFreeBytes:
		return warn(CheckDisk, detail+" under "+dir+"; an index rebuild may need up to "+formatBytes(RecommendedFreeBytes), hint)
	}
	return ok(CheckDisk, detail)
}

// existingAncestor is dir, or the nearest directory above it that exists.
// The cache directory is created by the first indexing run, so it is often
// not there yet.
func existingAncestor(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		if info, err := os.Stat(abs); err == nil && info.IsDir() {
			return abs, true
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", false
		}
		abs = parent
	}
}

// formatBytes writes a size the way a person reads it.
func formatBytes(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// --- backend checks ---

func (d *run) chatIsLocal() bool {
	return d.cfg != nil && d.cfg.Chat.Backend == config.ChatLocal
}

func (d *run) embeddingsAreLocal() bool {
	return d.cfg != nil && d.cfg.Search.Mode == config.SearchHybrid && d.cfg.Search.EmbeddingBackend == config.EmbedLocal
}

// localModels asks the local service for its model list, once.
func (d *run) localModels() ([]llm.ModelInfo, error) {
	if !d.modelsAsked {
		d.modelsAsked = true
		ctx, cancel := d.probeContext()
		defer cancel()
		d.models, d.modelsErr = d.opts.Probes.LocalModels(ctx, d.cfg.Local.URL)
	}
	return d.models, d.modelsErr
}

// findModel looks a configured name up in the service's list. The name must
// be the service's own: only the tag "latest" may be left out, as the service
// itself allows. A prefix or another tag is a different model.
func findModel(models []llm.ModelInfo, name string) (llm.ModelInfo, bool) {
	for _, m := range models {
		if llm.SameModel(m.Name, name) {
			return m, true
		}
	}
	return llm.ModelInfo{}, false
}

// listed reports whether the endpoint's model list holds name, with the same
// rule as the local service: only the tag "latest" may be left out.
func listed(models []string, name string) bool {
	for _, m := range models {
		if llm.SameModel(m, name) {
			return true
		}
	}
	return false
}

// pullHint is the command that installs a local model. A name is put in a
// command only when it has the form of a model name.
func pullHint(names ...string) string {
	var commands []string
	for _, name := range names {
		if llm.ValidModelName(name) {
			commands = append(commands, "ollama pull "+name)
		}
	}
	return strings.Join(commands, " && ")
}

func (d *run) localService() Check {
	if d.cfg == nil {
		return skip(CheckLocalService, noConfiguration)
	}
	chat, embeddings := d.chatIsLocal(), d.embeddingsAreLocal()
	if !chat && !embeddings {
		return skip(CheckLocalService, "the configuration does not use it")
	}
	address := d.cfg.Local.URL
	models, err := d.localModels()
	if err != nil {
		detail := address + " is not reachable: " + reason(err)
		if chat {
			return fail(CheckLocalService, detail, hintServe)
		}
		return warn(CheckLocalService, detail+"; keyword search still works", hintServe)
	}
	detail := address + ", " + plural(len(models), "model", "models")
	chatModel, embeddingModel := d.cfg.Chat.LocalModel, d.cfg.Search.EmbeddingModel
	_, hasChat := findModel(models, chatModel)
	_, hasEmbedding := findModel(models, embeddingModel)
	chatMissing := chat && chatModel != "" && !hasChat
	embeddingMissing := embeddings && !hasEmbedding
	switch {
	case chatMissing && embeddingMissing:
		return fail(CheckLocalService, detail+"; "+chatModel+" and "+embeddingModel+" are not among them", pullHint(chatModel, embeddingModel))
	case chatMissing:
		return fail(CheckLocalService, detail+"; "+chatModel+" is not among them", pullHint(chatModel))
	case embeddingMissing:
		return warn(CheckLocalService, detail+"; "+embeddingModel+" is not among them", pullHint(embeddingModel))
	}
	return ok(CheckLocalService, detail)
}

// chatContext is the window the commands would size a prompt to: the same
// chat, asked the same way.
func chatContext(ctx context.Context, cfg config.Config, remote *llm.Remote) (int, llm.ContextSource) {
	var chat llm.Chat
	switch {
	case remote != nil:
		chat = remote.ChatWithContext(cfg.Chat.RemoteModel, cfg.Chat.ContextTokens)
	case cfg.Chat.Backend == config.ChatLocal:
		if local, err := llm.NewLocal(cfg.Local.URL); err == nil {
			chat = local.ChatWithContext(cfg.Chat.LocalModel, cfg.Chat.ContextTokens)
		}
	}
	return llm.Context(ctx, chat, cfg.Chat.ContextTokens)
}

// contextDetail names the context window the prompt is sized to and where
// the number came from, to end the chat model check's detail.
func (d *run) contextDetail(remote *llm.Remote) string {
	// The same bound a question gives the lookup, so the doctor does not
	// name the fallback while a question would get the real window.
	ctx, cancel := context.WithTimeout(d.ctx, llm.ContextLookupBound())
	defer cancel()
	tokens, source := d.opts.Probes.ChatContext(ctx, *d.cfg, remote)
	window := "; context window " + grouped(tokens) + " tokens, "
	switch source {
	case llm.ContextFromSetting:
		return window + "from the setting chat.context_tokens"
	case llm.ContextFromLocal:
		return window + "reported by the local service"
	case llm.ContextFromTable:
		return window + "from the table of known models"
	}
	return window + "the fallback, as the model's window is not known; set chat.context_tokens to the real one"
}

// grouped writes n with a comma between each three digits.
func grouped(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (d *run) chatModel() Check {
	if d.cfg == nil {
		return skip(CheckChatModel, noConfiguration)
	}
	switch d.cfg.Chat.Backend {
	case config.ChatLocal:
		model := d.cfg.Chat.LocalModel
		if model == "" {
			return fail(CheckChatModel, "the local backend is chosen without a model", hintSetup)
		}
		models, err := d.localModels()
		if err != nil {
			return fail(CheckChatModel, model+" cannot be reached: the local service does not answer", hintServe)
		}
		found, present := findModel(models, model)
		switch {
		case !present:
			return fail(CheckChatModel, model+" is not offered by the local service", pullHint(model))
		case !found.Chat:
			return fail(CheckChatModel, model+" is offered by the local service, but not as a chat model", hintSetup)
		}
		return ok(CheckChatModel, model+" (local)"+d.contextDetail(nil))

	case config.ChatRemote:
		model := d.cfg.Chat.RemoteModel
		if model == "" {
			return fail(CheckChatModel, "the API backend is chosen without a model", hintSetup)
		}
		remote, failure := d.remoteEndpoint()
		if remote == nil {
			return fail(CheckChatModel, failure.Detail, failure.Hint)
		}
		switch {
		case len(d.remoteList) == 0:
			return warn(CheckChatModel, model+" at "+remote.Host()+", "+d.keySource+"; the endpoint lists no models, so it was not verified"+d.contextDetail(remote), "")
		case !listed(d.remoteList, model):
			return warn(CheckChatModel, model+" is not among the "+plural(len(d.remoteList), "model", "models")+" the endpoint lists; it may still work"+d.contextDetail(remote), hintSetup)
		}
		return ok(CheckChatModel, model+" at "+remote.Host()+", "+d.keySource+", listed by the endpoint"+d.contextDetail(remote))
	}
	return ok(CheckChatModel, "none is configured; questions are answered with ranked passages, and idxr ask writes no answer")
}

// remoteEndpoint checks the remote endpoint once, for the chat and the
// embedding check: that sending to it was confirmed, that there is a key,
// and that it answers a model list request. It returns the client, or nil
// and a check that holds the failure.
//
// The confirmation comes first. The commands refuse a configuration that
// sends data off the machine unless the setup screen recorded, next to this
// folder's index, that a person agreed to it; a configuration file that was
// edited or planted has no such record. Doctor holds to the same rule,
// because its one request carries the API key: without the record it does
// not contact the endpoint at all.
func (d *run) remoteEndpoint() (*llm.Remote, Check) {
	if d.remoteAsked {
		return d.remote, d.remoteCheck
	}
	d.remoteAsked = true
	refuse := func(detail, hint string) (*llm.Remote, Check) {
		d.remoteCheck = Check{Detail: detail, Hint: hint}
		return nil, d.remoteCheck
	}

	host := d.cfg.Remote.URL
	if u, err := llm.CheckRemoteURL(d.cfg.Remote.URL); err == nil {
		host = u.Host
	}
	if !d.egressConfirmed() {
		if d.indexUnread {
			return refuse("whether sending to "+host+" was confirmed is recorded in the index, which could not be read; the endpoint was not contacted", hintIndex)
		}
		return refuse("sending to "+host+" has not been confirmed in the setup screen for this folder; the endpoint was not contacted", hintSetup)
	}

	key, source := d.resolveKey()
	remote, err := llm.NewRemote(d.cfg.Remote.URL, key)
	switch {
	case err != nil && key == "":
		return refuse("there is no API key for "+host+", in the keyring or in "+d.keyVariable(),
			hintSetup+", or set "+d.keyVariable())
	case err != nil:
		return refuse(reason(err), hintSetup)
	}
	switch source {
	case llm.KeyFromKeyring:
		d.keySource = "key from the keyring"
	case llm.KeyFromEnv:
		d.keySource = "key from the environment (" + d.keyVariable() + ")"
	default:
		d.keySource = "no key, as the endpoint is on this machine"
	}

	ctx, cancel := d.probeContext()
	defer cancel()
	models, err := d.opts.Probes.RemoteModels(ctx, remote)
	if err != nil {
		return refuse(host+" did not give its model list ("+d.keySource+"): "+reason(err), hintSetup)
	}
	d.remote, d.remoteList = remote, models
	return remote, Check{}
}

// egressConfirmed reports whether the index of this folder records the
// confirmation of exactly what this configuration sends, and where.
func (d *run) egressConfirmed() bool {
	if d.store == nil {
		return false
	}
	recorded, err := d.store.Meta(index.MetaConfirmedEgress)
	return err == nil && recorded != "" && recorded == d.cfg.EgressIdentity()
}

func (d *run) keyVariable() string {
	if d.cfg.Credential.Env != "" {
		return d.cfg.Credential.Env
	}
	return llm.KeyEnvVar
}

// resolveKey finds the API key as the commands do. A keyring that does not
// answer within the probe timeout is treated as absent, and the environment
// is still read.
func (d *run) resolveKey() (key, source string) {
	type found struct{ key, source string }
	env := d.keyVariable()
	done := make(chan found, 1)
	go func() {
		k, s := llm.ResolveKey(session.Secrets(*d.cfg, d.opts.SecretsFor), d.opts.Getenv, env)
		done <- found{k, s}
	}()
	ctx, cancel := d.probeContext()
	defer cancel()
	select {
	case f := <-done:
		return f.key, f.source
	case <-ctx.Done():
		return llm.ResolveKey(nil, d.opts.Getenv, env)
	}
}

// embeddingModel is the embedding check. When the check can run meaning-based
// search, its detail ends with the relevance floor a question runs with; see
// floorDetail.
func (d *run) embeddingModel() Check {
	if d.cfg == nil {
		return skip(CheckEmbedding, noConfiguration)
	}
	if d.cfg.Search.Mode != config.SearchHybrid {
		return skip(CheckEmbedding, "keyword search is configured")
	}
	c, usable := d.embeddingModelState()
	if usable {
		c.Detail = strings.TrimSuffix(c.Detail, ".") + d.floorDetail()
	}
	return c
}

// floorDetail is the part of the embedding detail that names the relevance
// floor of meaning-based search: the value, the embedding model it belongs
// to, and where it came from, which is the search.min_cosine setting, the
// table of calibrated models, or the default of a model this build does not
// know.
//
// The model is the one the index records, because a question is scored
// against the index's vectors. When there is no index, or its record cannot
// be read or names no model, it is the configured model. It is empty when no
// model is named at all. The model name can come from an index file, so it
// is cleaned and shortened.
func (d *run) floorDetail() string {
	model, from := d.cfg.ActiveEmbeddingModel(), "the configured model"
	if d.store != nil {
		if st, err := d.store.Embedding(); err == nil && st.Model != "" {
			model, from = st.Model, "the model of the index"
		}
	}
	if strings.TrimSpace(model) == "" {
		return ""
	}
	floor, source := search.EffectiveFloor(d.cfg.Search.MinCosine, model)
	name := safetext.Truncate(safetext.Line(model), 80)
	value := strconv.FormatFloat(float64(floor), 'f', 2, 32)
	if source == search.FloorFromSetting {
		// The setting is shown as it was written, not rounded.
		value = config.FormatPrice(d.cfg.Search.MinCosine)
	}
	text := fmt.Sprintf("; relevance floor %s for %s, %s", value, name, from)
	switch source {
	case search.FloorFromSetting:
		return text + ": set by search.min_cosine"
	case search.FloorFromTable:
		return text + ": from the model table"
	}
	return text + ": the default, because this build does not know the model"
}

// embeddingModelState is the embedding check without the floor. usable says
// whether meaning-based search can run, so the floor it names is the one a
// question would use.
func (d *run) embeddingModelState() (Check, bool) {

	var embedder index.Embedder
	var label string
	if d.cfg.Search.EmbeddingBackend == config.EmbedRemote {
		model := d.cfg.Search.RemoteEmbeddingModel
		if model == "" {
			return fail(CheckEmbedding, "the API backend is chosen for embeddings without a model", hintSetup), false
		}
		remote, failure := d.remoteEndpoint()
		if remote == nil {
			return fail(CheckEmbedding, failure.Detail, failure.Hint), false
		}
		label = model + " at " + remote.Host()
		embedder = remote.Embedder(model)
		// The listing is a hint, not a verdict: the endpoint may serve a
		// model it does not list. The floor is named only when the vectors
		// in the index are the embedder's, or before the first index.
		usable := d.store == nil && !d.indexUnread
		if d.store != nil {
			if u, _, err := search.VectorState(d.store, embedder); err == nil {
				usable = u
			}
		}
		switch {
		case len(d.remoteList) == 0:
			return warn(CheckEmbedding, label+"; the endpoint lists no models, so it was not verified", ""), usable
		case !listed(d.remoteList, model):
			return warn(CheckEmbedding, model+" is not among the "+plural(len(d.remoteList), "model", "models")+" the endpoint lists; it may still work", hintSetup), usable
		}
		label += ", listed by the endpoint"
	} else {
		model := d.cfg.Search.EmbeddingModel
		models, err := d.localModels()
		if err != nil {
			return warn(CheckEmbedding, model+" cannot be checked: the local service does not answer; keyword search still works", hintServe), false
		}
		found, present := findModel(models, model)
		switch {
		case !present:
			return fail(CheckEmbedding, model+" is not offered by the local service", pullHint(model)), false
		case !found.Embedding:
			return fail(CheckEmbedding, model+" is offered by the local service, but not as an embedding model", hintSetup), false
		}
		local, err := llm.NewLocal(d.cfg.Local.URL)
		if err != nil {
			return fail(CheckEmbedding, reason(err), hintSetup), false
		}
		embedder, label = local.Embedder(model), model+" (local)"
	}

	if d.store == nil {
		if d.indexUnread {
			return skip(CheckEmbedding, label+"; the index could not be read, so it was not compared"), false
		}
		return ok(CheckEmbedding, label+"; there is no index to compare it with"), true
	}
	if stale, err := d.store.Stale(); err == nil && stale != "" {
		usable, _, _ := search.VectorState(d.store, embedder)
		return warn(CheckEmbedding, label+"; the index is out of date: "+safetext.Truncate(safetext.Line(stale), 200), hintIndex), usable
	}
	usable, why, err := search.VectorState(d.store, embedder)
	switch {
	case err != nil:
		return warn(CheckEmbedding, label+"; the embeddings in the index cannot be read: "+reason(err), hintIndex), false
	case why != "":
		return warn(CheckEmbedding, label+". "+why, hintIndex), usable
	}
	return ok(CheckEmbedding, label+", every passage in the index is embedded with it"), true
}

// --- the egress log ---

// egressLog shows the last requests the egress log recorded, oldest first:
// when, from which workspace, to which endpoint and model, what kind, and
// how much. It never shows a question hash or any text. The log is a record
// and not a requirement, so the check never fails: a log that exists and
// cannot be read is a warning.
func (d *run) egressLog() Check {
	dir := session.StateDir(d.opts.StateDir)
	if dir == "" {
		return ok(CheckEgress, "no request is recorded: there is no state directory to keep the log in")
	}
	path := egress.Path(dir)
	t, err := egress.Last(dir)
	if err != nil {
		return warn(CheckEgress, path+" cannot be read: "+reason(err),
			"make it a regular file you own and can read, or remove it")
	}
	if !t.Exists {
		return ok(CheckEgress, "no request has been recorded; there is no log at "+path)
	}
	damaged := ""
	if t.Damaged > 0 {
		damaged = "; " + plural(t.Damaged, "unreadable line", "unreadable lines") + " skipped"
	}
	if len(t.Entries) == 0 {
		if t.Damaged > 0 {
			return ok(CheckEgress, "no readable entry in "+path+damaged)
		}
		if t.Bytes == 0 {
			return ok(CheckEgress, "no request has been recorded; the log at "+path+" is empty")
		}
		return ok(CheckEgress, "no readable entry in "+path)
	}
	parts := make([]string, len(t.Entries))
	for i, e := range t.Entries {
		parts[i] = egressEntry(e)
	}
	head := "the last request, in " + path + ": "
	if len(parts) > 1 {
		head = fmt.Sprintf("the last %d requests, oldest first, in %s: ", len(parts), path)
	}
	return ok(CheckEgress, head+strings.Join(parts, "; ")+damaged)
}

// egressEntry is one entry as the report shows it. The values come from a
// file and are cleaned and cut here as well as where the report is shown.
func egressEntry(e egress.Entry) string {
	field := func(s string) string { return safetext.Truncate(safetext.Line(s), 80) }
	workspace := "no workspace"
	if e.Workspace != "" {
		workspace = "workspace " + field(e.Workspace)
	}
	var counted string
	switch e.Kind {
	case egress.KindChat:
		counted = plural(e.Passages, "source", "sources")
	case egress.KindRerank:
		counted = plural(e.Passages, "candidate", "candidates")
	default:
		counted = plural(e.Passages, "text", "texts")
	}
	tokens := grouped(e.Tokens) + " tokens"
	if e.Tokens == 1 {
		tokens = "1 token"
	}
	return fmt.Sprintf("%s, %s, %s to %s with %s, %s, about %s",
		e.Time.UTC().Format("2006-01-02 15:04:05 UTC"), workspace, e.Kind, field(e.Endpoint), field(e.Model),
		counted, tokens)
}
