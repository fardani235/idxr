package api

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"idxr/internal/config"
	"idxr/internal/doctor"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/question"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/session"
)

// Health is the health document. It reads nothing.
func (s *Service) Health() HealthDocument {
	return HealthDocument{Status: "ok", API: APIVersion, Version: s.opts.Version}
}

// Workspaces lists the configured workspaces. With no configuration the
// list is empty and no workspace is active. It reads the configuration file
// and nothing else.
func (s *Service) Workspaces() (WorkspacesDocument, *Error) {
	doc := WorkspacesDocument{Workspaces: []WorkspaceDocument{}}
	cfg, exists, _, fail := s.loadConfig()
	if fail != nil {
		return doc, fail
	}
	if !exists {
		return doc, nil
	}
	doc.Active = cfg.Active
	doc.Default = cfg.Active
	if name := s.workspaceName(""); name != "" {
		if i := cfg.FindWorkspace(name); i >= 0 {
			doc.Default = cfg.Workspaces[i].Name
		}
	}
	for _, w := range cfg.Workspaces {
		doc.Workspaces = append(doc.Workspaces, WorkspaceDocument{Name: w.Name, Folder: folderKey(w.Folder)})
	}
	return doc, nil
}

// The sources of a chat model's context window, as the models document
// names them.
const (
	ContextFromSetting = "setting"
	ContextFromTable   = "known_model"
	ContextUnknown     = "unknown"
)

// settings is the configuration the models are read from: the global
// settings of the file and the IDXR_ settings of the environment, without
// the overrides of any workspace. A server default workspace that is not
// configured does not hide the models.
func (s *Service) settings() (cfg config.Config, exists bool, fail *Error) {
	loaded, exists, _, fail := s.loadConfig()
	if fail != nil || !exists {
		return loaded, exists, fail
	}
	cfg, err := config.ApplyGlobal(loaded, s.getenv, config.Overrides{})
	if err != nil {
		return cfg, true, internal("The configuration cannot be used: " + Sentence(err.Error()) + ".")
	}
	return cfg, true, nil
}

// Models names the configured chat and embedding models: the backend, the
// model, whether a key is present for a remote backend, and for the chat
// model its context window. The window is the setting, or the value the
// table of known remote models gives, or 0 with the source "unknown": no
// model service is asked. A model that is not configured is null. The key
// is looked up to say whether there is one; its value goes nowhere.
func (s *Service) Models() (ModelsDocument, *Error) {
	var doc ModelsDocument
	cfg, exists, fail := s.settings()
	if fail != nil {
		return doc, fail
	}
	if !exists {
		return doc, nil
	}
	keyPresent := func() bool {
		if !cfg.UsesRemote() {
			return false
		}
		key, _ := llm.ResolveKey(session.Secrets(cfg, s.opts.SecretsFor), s.getenv, cfg.Credential.Env)
		return key != ""
	}
	switch cfg.Chat.Backend {
	case config.ChatLocal:
		if cfg.Chat.LocalModel != "" {
			doc.Chat = &ChatModelDocument{Backend: config.ChatLocal, Model: cfg.Chat.LocalModel}
		}
	case config.ChatRemote:
		if cfg.Chat.RemoteModel != "" {
			doc.Chat = &ChatModelDocument{Backend: config.ChatRemote, Model: cfg.Chat.RemoteModel, KeyPresent: keyPresent()}
		}
	}
	if c := doc.Chat; c != nil {
		c.ContextSource = ContextUnknown
		if cfg.Chat.ContextTokens > 0 {
			c.ContextTokens, c.ContextSource = cfg.Chat.ContextTokens, ContextFromSetting
		} else if c.Backend == config.ChatRemote {
			if n, ok := llm.KnownContext(c.Model); ok {
				c.ContextTokens, c.ContextSource = n, ContextFromTable
			}
		}
	}
	if model := cfg.ActiveEmbeddingModel(); model != "" {
		doc.Embedding = &EmbeddingModelDocument{Backend: cfg.Search.EmbeddingBackend, Model: model}
		if cfg.RemoteEmbeddings() {
			doc.Embedding.KeyPresent = keyPresent()
		}
	}
	return doc, nil
}

// RemoteEmbeddings reports whether the configuration sends passages, and the
// question of a search, to the remote endpoint to be embedded: by the global
// settings, or by the effective settings of any workspace, since a request
// may name any of them. It is false when there is no configuration or it
// cannot be read.
func (s *Service) RemoteEmbeddings() bool {
	loaded, exists, _, fail := s.loadConfig()
	if fail != nil || !exists {
		return false
	}
	if cfg, err := config.ApplyGlobal(loaded, s.getenv, config.Overrides{}); err == nil && cfg.RemoteEmbeddings() {
		return true
	}
	for _, w := range loaded.Workspaces {
		name := w.Name
		cfg, err := config.Apply(loaded, s.getenv, config.Overrides{Workspace: &name})
		if err == nil && cfg.RemoteEmbeddings() {
			return true
		}
	}
	return false
}

// Filters lists the filters a question may carry and the values a kind
// filter takes. Both come from the filter parser.
func (s *Service) Filters() FilterListDocument {
	return FilterListDocument{Filters: search.FilterFields(), Kinds: search.FilterKinds()}
}

// cleanQuestion checks the question of a request by the rule of the ask
// command and reads its filters. Nothing is opened before both pass.
func cleanQuestion(raw string) (clean, text string, filter index.Filter, fail *Error) {
	clean, err := question.Clean(raw)
	if err != nil {
		return "", "", filter, badRequest(Sentence(err.Error())+".", "field", "question", "max_characters", question.MaxChars)
	}
	text, filter, err = search.Parse(clean)
	if err != nil {
		return "", "", filter, filterError(err)
	}
	return clean, text, filter, nil
}

// filterError is a filter that cannot be applied, with the field, the
// value, and the reason. The value is the caller's own text, cut short.
func filterError(err error) *Error {
	var ferr *search.FilterError
	if !errors.As(err, &ferr) {
		return badRequest(Sentence(err.Error()) + ".")
	}
	return badRequest(Sentence(ferr.Error())+".", "field", ferr.Field,
		"value", safetext.Truncate(safetext.Line(ferr.Value), 60), "reason", ferr.Reason)
}

// SearchRequest is a search.
type SearchRequest struct {
	Workspace string `json:"workspace"`
	Question  string `json:"question"`
}

// Search finds the passages for a question, with the filters, the ranking,
// and the vector path a question is answered with. It calls no chat model
// and stores nothing. Hybrid search embeds the question with the configured
// embedding model, which is why the egress rule applies: a configuration
// that sends data off the machine and was not confirmed is refused before
// anything is opened. When the embedding backend fails, the result is the
// keyword result with a notice. The index must exist; it is not created,
// upgraded, or written.
func (s *Service) Search(ctx context.Context, req SearchRequest) (SearchDocument, string, *Error) {
	var doc SearchDocument
	_, text, filter, fail := cleanQuestion(req.Question)
	if fail != nil {
		return doc, "", fail
	}
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, "", fail
	}
	ctx, cancel := context.WithTimeout(ctx, SearchDeadline)
	defer cancel()
	defer context.AfterFunc(s.base, cancel)()
	sess, fail := s.openSession(ctx, t, true)
	if fail != nil {
		return doc, t.name, fail
	}
	defer sess.Close()
	res, err := sess.Engine.SearchQuery(ctx, search.Query{Text: llm.RetrievalQuery(text), Filter: filter})
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return doc, t.name, s.contextError(ctx)
	default:
		var ferr *search.FilterError
		if errors.As(err, &ferr) {
			return doc, t.name, filterError(err)
		}
		return doc, t.name, internal(SearchFailedText(err), "workspace", t.name)
	}
	return SearchDocument{Mode: string(res.Mode), Notice: res.Notice, Filters: NewFiltersDocument(filter),
		Hits: hitDocuments(res.Hits), Dropped: droppedDocuments(res.Dropped)}, t.name, nil
}

// CitationRequest names one stored passage: the path of its file and at
// least one of the locator fields a hit or a citation carries. A field that
// is absent is not compared.
type CitationRequest struct {
	Workspace string  `json:"workspace"`
	Path      string  `json:"path"`
	Kind      *string `json:"kind"`
	Heading   *string `json:"heading"`
	FirstLine *int    `json:"first_line"`
	LastLine  *int    `json:"last_line"`
	Page      *int    `json:"page"`
	CharStart *int    `json:"char_start"`
	CharEnd   *int    `json:"char_end"`
}

// maxPathBytes and maxHeadingBytes bound the text fields of a locator. No
// stored path or heading is longer.
const (
	maxPathBytes    = 4096
	maxHeadingBytes = 16 << 10
)

// locator checks the request and returns the locator it names.
func (r CitationRequest) locator() (index.PassageLocator, *Error) {
	l := index.PassageLocator{Path: r.Path, Kind: r.Kind, Heading: r.Heading, FirstLine: r.FirstLine, LastLine: r.LastLine,
		Page: r.Page, CharStart: r.CharStart, CharEnd: r.CharEnd}
	switch {
	case r.Path == "":
		return l, badRequest("Give the path of the file the passage is in, as a hit or a citation names it.", "field", "path")
	case len(r.Path) > maxPathBytes || !utf8.ValidString(r.Path) || strings.ContainsRune(r.Path, 0):
		return l, badRequest("The path is not one the index can hold.", "field", "path")
	case l.Fields() == 0:
		return l, badRequest("Give at least one locator field with the path: kind, heading, first_line, last_line, page, char_start, or char_end.",
			"field", "locator")
	case r.Heading != nil && len(*r.Heading) > maxHeadingBytes:
		return l, badRequest("The heading is longer than any the index holds.", "field", "heading")
	}
	if r.Kind != nil {
		// The kind is compared as the index stores it: md is markdown.
		kind, ok := search.KindOf(*r.Kind)
		if !ok {
			return l, badRequest("The kind must be "+search.KindsText+".", "field", "kind")
		}
		l.Kind = &kind
	}
	for _, f := range []struct {
		name  string
		value *int
	}{{"first_line", r.FirstLine}, {"last_line", r.LastLine}, {"page", r.Page}, {"char_start", r.CharStart}, {"char_end", r.CharEnd}} {
		if f.value != nil && *f.value < 0 {
			return l, badRequest("The field "+f.name+" must not be negative.", "field", f.name)
		}
	}
	return l, nil
}

// Citation returns the stored passage a locator names, with its text and
// every locator field. Exactly one passage must match the path and every
// field given: none is CodeNotFound, and more than one is CodeBadRequest,
// asking for more fields. It is a local read: the index is opened read-only,
// no file is read, nothing is written, and no egress rule applies.
func (s *Service) Citation(ctx context.Context, req CitationRequest) (PassageDocument, string, *Error) {
	var doc PassageDocument
	loc, fail := req.locator()
	if fail != nil {
		return doc, "", fail
	}
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, "", fail
	}
	store, fail := s.openIndex(t)
	if fail != nil {
		return doc, t.name, fail
	}
	defer store.Close()
	hit, err := store.Passage(ctx, loc)
	switch {
	case err == nil:
	case errors.Is(err, index.ErrNoPassage):
		return doc, t.name, notFound("The index of the workspace "+t.name+" holds no passage at that path and locator.", "workspace", t.name)
	case errors.Is(err, index.ErrAmbiguousPassage):
		return doc, t.name, badRequest("More than one passage matches. Give more locator fields: kind, heading, first_line, last_line, page, char_start, or char_end.",
			"field", "locator")
	case ctx.Err() != nil:
		return doc, t.name, s.contextError(ctx)
	default:
		return doc, t.name, s.readFailure(t, store, err)
	}
	return newPassageDocument(hit), t.name, nil
}

// WorkspaceRequest is a request that names nothing but its workspace.
type WorkspaceRequest struct {
	Workspace string `json:"workspace"`
}

// Estimate is what the next index run of a workspace would embed: the
// passages, their tokens, the expected time, and the cost when the backend
// is remote and a price is set. It is made from the index as it is, read-only,
// with the identity of the configured embedding model and without a client
// for it, so nothing is sent, nothing is written, and no run is started. A
// keyword-only workspace embeds nothing, and its estimate is empty.
func (s *Service) Estimate(ctx context.Context, req WorkspaceRequest) (EmbeddingDocument, string, *Error) {
	var doc EmbeddingDocument
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return doc, "", fail
	}
	store, fail := s.openIndex(t)
	if fail != nil {
		return doc, t.name, fail
	}
	defer store.Close()
	opts := index.EstimateOptions{Model: t.cfg.ActiveEmbeddingModel()}
	if opts.Model != "" {
		opts.Backend = llm.LocalEmbedBackend
		if t.cfg.RemoteEmbeddings() {
			backend, err := llm.RemoteEmbedBackend(t.cfg.Remote.URL)
			if err != nil {
				return doc, t.name, conflict("The embedding estimate cannot be made: "+Sentence(err.Error())+".", "workspace", t.name)
			}
			opts.Backend, opts.Remote = backend, true
			opts.PricePerMillion = t.cfg.Search.EmbeddingPricePerMillion
		}
	}
	plan, err := store.Estimate(ctx, opts)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return doc, t.name, s.contextError(ctx)
	default:
		return doc, t.name, s.readFailure(t, store, err)
	}
	return *EmbeddingEstimate(&plan), t.name, nil
}

// Doctor runs the doctor command's checks and returns its report. It needs
// no configuration: that is then the failed check. It applies no egress
// rule: an endpoint that was not confirmed is a failed check, and is not
// contacted. A workspace that is not configured is CodeNotFound.
func (s *Service) Doctor(ctx context.Context, req WorkspaceRequest) (DoctorDocument, string, *Error) {
	doc := DoctorDocument{Version: DocumentVersion, Command: "doctor", Checks: []DoctorCheckDocument{}}
	name := s.workspaceName(req.Workspace)
	// examined is the workspace the report is about, for the log: the one
	// named, or the active one.
	examined := ""
	cfg, exists, _, fail := s.loadConfig()
	switch {
	case fail != nil:
		// A configuration that cannot be read is doctor's to report.
	case name == "":
		examined = cfg.Active
	case exists && cfg.FindWorkspace(name) < 0, !exists && strings.TrimSpace(req.Workspace) != "":
		return doc, "", unknownWorkspace(name)
	case exists:
		name = cfg.Workspaces[cfg.FindWorkspace(name)].Name
		examined = name
	default:
		// No configuration, and the name is only the server's default: the
		// report says that there is no configuration.
		name = ""
	}
	report := doctor.Run(ctx, doctor.Options{
		Version:    s.opts.Version,
		ConfigPath: s.opts.ConfigPath,
		CacheBase:  s.opts.CacheBase,
		StateDir:   s.opts.StateDir,
		Workspace:  name,
		Getenv:     s.getenv,
		SecretsFor: s.opts.SecretsFor,
		PDF:        s.opts.PDF,
		OCR:        s.opts.OCR,
		Probes:     s.opts.Probes,
	})
	if report.Interrupted {
		return doc, examined, s.contextError(ctx)
	}
	for _, c := range report.Checks {
		doc.Checks = append(doc.Checks, DoctorCheckDocument{Name: c.Name, Status: string(c.Status), Detail: c.Detail, Hint: c.Hint})
	}
	doc.OK = report.OK()
	doc.Error = report.Failure()
	return doc, examined, nil
}
