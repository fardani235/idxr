package api

import (
	"context"
	"errors"

	"idxr/internal/index"
	"idxr/internal/search"
)

// The modes of a related lookup, as the related document names them.
const (
	RelatedByMeaning = string(search.ModeMeaning)
	RelatedByKeyword = string(search.ModeKeyword)
)

// NoRelatedText says that a related lookup found nothing.
const NoRelatedText = "No related notes were found."

// RelatedEntryDocument is one related note: a numbered passage. It has the
// keys of a passage and its number, and nothing about how it was found: a
// related note is one list, in rank order.
type RelatedEntryDocument struct {
	Number int `json:"number"`
	PassageDocument
}

// RelatedDocument is the notes related to one stored passage: the document
// of idxr related --json, key for key. Source is the passage the lookup
// started from. Related is the best passage of each related file, best
// first, numbered from 1, and never null. Mode is "meaning" when the stored
// vectors ranked them and "keyword" when the words of the passage did;
// Notice then says why, and is "" otherwise.
//
// The API returns the document only for a lookup that ran, so OK is true
// and Error is empty: a failure is an error, not a document. The command
// writes it for a failure too, with OK false, Mode empty, Source null,
// Related empty, and Error set.
type RelatedDocument struct {
	Version   int                    `json:"version"`
	Command   string                 `json:"command"`
	OK        bool                   `json:"ok"`
	Workspace string                 `json:"workspace"`
	Mode      string                 `json:"mode"`
	Notice    string                 `json:"notice"`
	Source    *PassageDocument       `json:"source"`
	Related   []RelatedEntryDocument `json:"related"`
	Error     string                 `json:"error"`
}

// NewRelatedDocument is the document of a related lookup that ran for the
// workspace.
func NewRelatedDocument(workspace string, res search.Related) RelatedDocument {
	source := newPassageDocument(res.Source)
	doc := RelatedDocument{Version: DocumentVersion, Command: "related", OK: true, Workspace: workspace,
		Mode: string(res.Mode), Notice: res.Notice, Source: &source, Related: make([]RelatedEntryDocument, 0, len(res.Hits))}
	for i, h := range res.Hits {
		doc.Related = append(doc.Related, RelatedEntryDocument{Number: i + 1, PassageDocument: newPassageDocument(h)})
	}
	return doc
}

// FailedRelatedDocument is the document the related command writes for a
// lookup that did not run: no mode, no source, and no related note.
func FailedRelatedDocument(workspace, failure string) RelatedDocument {
	return RelatedDocument{Version: DocumentVersion, Command: "related", Workspace: workspace,
		Related: []RelatedEntryDocument{}, Error: failure}
}

// Locator checks the locator fields of the request by the rules of a
// citation read and returns the locator they name. The details of a refusal
// name the field: "path", "locator" when no locator field was given, or the
// field that cannot be used.
func (r CitationRequest) Locator() (index.PassageLocator, *Error) { return r.locator() }

// AmbiguousLocatorText says that a locator names more than one passage.
const AmbiguousLocatorText = "More than one passage matches. Give more locator fields: kind, heading, first_line, last_line, page, char_start, or char_end."

// Related returns the notes related to one stored passage, named as a
// citation read names it: the best passage of each of at most six other
// files, in rank order, and never a passage of the cited file. The stored
// vector of the passage ranks them when the index holds one, under the
// relevance floor of the workspace's effective settings; its words do
// otherwise, and the document says which.
//
// It is a local read: the index is opened read-only, no file of the folder
// is read, nothing is written, no model client is built, nothing is
// embedded, and no egress rule applies. Exactly one passage must match the
// path and every field given: none is CodeNotFound, and more than one is
// CodeBadRequest, asking for more fields.
//
// The read takes no lock, so a run can write the index while it is read. A
// lookup that then fails is CodeConflict, and so is one that succeeds: what
// was read across a write is not known to be the index at one moment.
func (s *Service) Related(ctx context.Context, req CitationRequest) (RelatedDocument, string, *Error) {
	var none RelatedDocument
	loc, fail := req.locator()
	if fail != nil {
		return none, "", fail
	}
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return none, "", fail
	}
	// A lookup can read every stored vector. It is bounded like a search,
	// and ends with the service.
	ctx, cancel := context.WithTimeout(ctx, SearchDeadline)
	defer cancel()
	defer context.AfterFunc(s.base, cancel)()
	store, fail := s.openIndex(t)
	if fail != nil {
		return none, t.name, fail
	}
	defer store.Close()
	if s.reading != nil {
		s.reading()
	}
	written := func() *Error {
		return conflict("The index of the workspace "+t.name+" was written by a run while it was read. Try again.", "workspace", t.name)
	}
	hit, err := store.Passage(ctx, loc)
	switch {
	case ctx.Err() != nil:
		return none, t.name, s.contextError(ctx)
	case store.Changed():
		// Whatever the lookup said, it said it of an index in the middle of
		// a write.
		return none, t.name, written()
	case err == nil:
	case errors.Is(err, index.ErrNoPassage):
		return none, t.name, notFound("The index of the workspace "+t.name+" holds no passage at that path and locator.", "workspace", t.name)
	case errors.Is(err, index.ErrAmbiguousPassage):
		return none, t.name, badRequest(AmbiguousLocatorText, "field", "locator")
	default:
		return none, t.name, s.readFailure(t, store, err)
	}
	res, err := search.FindRelated(ctx, store, hit, t.cfg.Search.MinCosine)
	switch {
	case ctx.Err() != nil:
		return none, t.name, s.contextError(ctx)
	case err != nil:
		return none, t.name, s.readFailure(t, store, err)
	case store.Changed():
		return none, t.name, written()
	}
	return NewRelatedDocument(t.name, res), t.name, nil
}
