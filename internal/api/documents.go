package api

import (
	"time"

	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/search"
)

// DocumentVersion is the "version" of the command documents the API embeds:
// ask, index, doctor, contents, and related. It is the version the commands write, and moves
// only for a breaking change to their keys.
const DocumentVersion = 1

// APIVersion is the major version of the HTTP contract: the "/v1" of the
// path and the "api" of the health document.
const APIVersion = "1"

// The outcomes of an ask, as the ask document names them.
const (
	OutcomeAnswered    = "answered"
	OutcomeTooLong     = "too_long"
	OutcomeNoPassages  = "no_passages"
	OutcomeNoRoom      = "no_room"
	OutcomeNoModel     = "no_model"
	OutcomeModelFailed = "model_failed"
	OutcomeModelEmpty  = "model_empty"
)

// utc is a time as a new API document writes it: RFC 3339 in UTC, ending in
// Z, and "" for no time.
func utc(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// HealthDocument is the answer of the health check.
type HealthDocument struct {
	Status  string `json:"status"`
	API     string `json:"api"`
	Version string `json:"version"`
}

// WorkspaceDocument is one configured workspace.
type WorkspaceDocument struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// WorkspacesDocument is the workspace list. Active is the workspace the
// configuration names as active. Default is the workspace a request that
// names none uses: the one the server was started with, else the active one.
type WorkspacesDocument struct {
	Active     string              `json:"active"`
	Default    string              `json:"default"`
	Workspaces []WorkspaceDocument `json:"workspaces"`
}

// ChatModelDocument is the configured chat model. ContextSource is
// "setting", "known_model", or "unknown"; ContextTokens is 0 for "unknown".
type ChatModelDocument struct {
	Backend       string `json:"backend"`
	Model         string `json:"model"`
	ContextTokens int    `json:"context_tokens"`
	ContextSource string `json:"context_source"`
	KeyPresent    bool   `json:"key_present"`
}

// EmbeddingModelDocument is the configured embedding model.
type EmbeddingModelDocument struct {
	Backend    string `json:"backend"`
	Model      string `json:"model"`
	KeyPresent bool   `json:"key_present"`
}

// ModelsDocument is the configured models. A model that is not configured is
// null. No key value is ever part of it.
type ModelsDocument struct {
	Chat      *ChatModelDocument      `json:"chat"`
	Embedding *EmbeddingModelDocument `json:"embedding"`
}

// FilterListDocument is the filters a question may carry and the values a
// kind filter takes.
type FilterListDocument struct {
	Filters []string `json:"filters"`
	Kinds   []string `json:"kinds"`
}

// FiltersDocument is the filters a question applied, as applied: kind:md is
// "markdown". The lists are [] and the dates "" when not set. The dates are
// YYYY-MM-DD, local calendar dates, as the ask command writes them.
type FiltersDocument struct {
	Folder  []string `json:"folder"`
	File    []string `json:"file"`
	Kind    []string `json:"kind"`
	Heading []string `json:"heading"`
	Section []string `json:"section"`
	After   string   `json:"after"`
	Before  string   `json:"before"`
}

// NewFiltersDocument describes f. Every list is non-nil, so an empty one is
// written as [] and not as null.
func NewFiltersDocument(f index.Filter) FiltersDocument {
	list := func(v []string) []string { return append([]string{}, v...) }
	return FiltersDocument{Folder: list(f.Folders), File: list(f.Files), Kind: list(f.Kinds), Heading: list(f.Headings),
		Section: list(f.Sections), After: search.FilterDate(f.After), Before: search.FilterDate(f.Before)}
}

// PassageDocument is one passage with everything that places it in its
// file. FirstLine and LastLine are the lines of a Markdown or text file and
// the paragraphs of a Word document; Page is the page of a PDF and the
// chapter of an EPUB; CharStart and CharEnd are the character range, with
// CharEnd exclusive. Locator is the same place in words. A client that wants
// the passage again sends the fields back as they are.
type PassageDocument struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Heading   string `json:"heading"`
	Locator   string `json:"locator"`
	FirstLine int    `json:"first_line"`
	LastLine  int    `json:"last_line"`
	Page      int    `json:"page"`
	CharStart int    `json:"char_start"`
	CharEnd   int    `json:"char_end"`
	Text      string `json:"text"`
}

func newPassageDocument(h index.Hit) PassageDocument {
	return PassageDocument{Path: h.Path, Kind: h.Kind, Heading: h.HeadingPath, Locator: h.Locator(),
		FirstLine: h.FirstLine, LastLine: h.LastLine, Page: h.Page, CharStart: h.CharStart, CharEnd: h.CharEnd, Text: h.Text}
}

// HitDocument is one search hit: a numbered passage and how it was found.
type HitDocument struct {
	Number int `json:"number"`
	PassageDocument
	Score     float64 `json:"score"`
	InKeyword bool    `json:"in_keyword"`
	InVector  bool    `json:"in_vector"`
}

// DroppedDocument is a passage that was found and is not a source. It has
// the fields of a hit without a number.
type DroppedDocument struct {
	PassageDocument
	Score     float64 `json:"score"`
	InKeyword bool    `json:"in_keyword"`
	InVector  bool    `json:"in_vector"`
}

func hitDocuments(hits []search.Hit) []HitDocument {
	out := make([]HitDocument, 0, len(hits))
	for i, h := range hits {
		out = append(out, HitDocument{Number: i + 1, PassageDocument: newPassageDocument(h.Hit),
			Score: h.Score, InKeyword: h.InKeyword, InVector: h.InVector})
	}
	return out
}

func droppedDocuments(hits []search.Hit) []DroppedDocument {
	out := make([]DroppedDocument, 0, len(hits))
	for _, h := range hits {
		out = append(out, DroppedDocument{PassageDocument: newPassageDocument(h.Hit),
			Score: h.Score, InKeyword: h.InKeyword, InVector: h.InVector})
	}
	return out
}

// SearchDocument is the result of a search. Mode is the mode that ran:
// "keyword" or "hybrid". Notice explains a degraded search and is "" else.
// Dropped are the passages found and set aside, in rank order: those of
// near-identical copies of a better-ranked file and those over the section
// and file caps.
type SearchDocument struct {
	Mode    string            `json:"mode"`
	Notice  string            `json:"notice"`
	Filters FiltersDocument   `json:"filters"`
	Hits    []HitDocument     `json:"hits"`
	Dropped []DroppedDocument `json:"dropped"`
}

// RetrievedDocument is what a streamed ask found, sent before the first
// token: the search document, where Hits are the numbered sources in the
// prompt after the token budget and Dropped the passages of near-identical
// copies of a better-ranked file and those the section and file caps set
// aside, plus BudgetDropped, the passages the token budget left out of the
// prompt.
type RetrievedDocument struct {
	SearchDocument
	BudgetDropped []DroppedDocument `json:"budget_dropped"`
}

// CitationDocument is one cited source of an answer. The first eight keys
// are the ask command's; kind, char_start, and char_end are added here, so a
// client can ask for the passage again without parsing the locator.
type CitationDocument struct {
	Number    int    `json:"number"`
	Path      string `json:"path"`
	Locator   string `json:"locator"`
	FirstLine int    `json:"first_line"`
	LastLine  int    `json:"last_line"`
	Page      int    `json:"page"`
	Heading   string `json:"heading"`
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	CharStart int    `json:"char_start"`
	CharEnd   int    `json:"char_end"`
}

func newCitationDocument(n int, h search.Hit) CitationDocument {
	return CitationDocument{Number: n, Path: h.Path, Locator: h.Locator(), FirstLine: h.FirstLine, LastLine: h.LastLine,
		Page: h.Page, Heading: h.HeadingPath, Text: h.Text, Kind: h.Kind, CharStart: h.CharStart, CharEnd: h.CharEnd}
}

// AskDocument is the answer to a question: the document of idxr ask --json,
// key for key, plus session_saved. Session is the stored conversation the
// exchange was added to, and "" for a question without one.
type AskDocument struct {
	Version        int                `json:"version"`
	Command        string             `json:"command"`
	Question       string             `json:"question"`
	Outcome        string             `json:"outcome"`
	Mode           string             `json:"mode"`
	Answer         string             `json:"answer"`
	Model          string             `json:"model"`
	Citations      []CitationDocument `json:"citations"`
	PromptTokens   int                `json:"prompt_tokens"`
	ContextTokens  int                `json:"context_tokens"`
	AnswerTokens   int                `json:"answer_tokens"`
	SourcesUsed    int                `json:"sources_used"`
	SourcesDropped int                `json:"sources_dropped"`
	Reranked       bool               `json:"reranked"`
	RerankNotice   string             `json:"rerank_notice"`
	Filters        FiltersDocument    `json:"filters"`
	Session        string             `json:"session"`
	SessionSaved   bool               `json:"session_saved"`
	Warnings       []string           `json:"warnings"`
	Error          string             `json:"error"`
}

// AskDoneDocument is the last event of a streamed ask: the ask document,
// whether the answer is partial, and why.
type AskDoneDocument struct {
	AskDocument
	Partial bool   `json:"partial"`
	Note    string `json:"note"`
}

// EmbeddingDocument is an embedding estimate. Every figure is an estimate.
// Seconds is 0 when the time is unknown. CostUSD and PricePerMillion are 0
// when no cost is shown: the backend is local, or no price is set.
type EmbeddingDocument struct {
	Passages        int     `json:"passages"`
	Tokens          int     `json:"tokens"`
	Seconds         float64 `json:"seconds"`
	CostUSD         float64 `json:"cost_usd"`
	PricePerMillion float64 `json:"price_per_million"`
	Remote          bool    `json:"remote"`
}

// ProblemDocument is one file an indexing run could not fully index.
type ProblemDocument struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// IndexDocument is the result of an indexing run: the document of idxr index
// --json, key for key.
type IndexDocument struct {
	Version          int                `json:"version"`
	Command          string             `json:"command"`
	Folder           string             `json:"folder"`
	Files            int                `json:"files"`
	Passages         int                `json:"passages"`
	Total            int                `json:"total"`
	Indexed          int                `json:"indexed"`
	Unchanged        int                `json:"unchanged"`
	Removed          int                `json:"removed"`
	Cancelled        bool               `json:"cancelled"`
	Rebuilt          string             `json:"rebuilt"`
	Warning          string             `json:"warning"`
	Problems         []ProblemDocument  `json:"problems"`
	Error            string             `json:"error"`
	IndexBytes       int64              `json:"index_bytes"`
	VectorBytes      int64              `json:"vector_bytes"`
	Maintained       bool               `json:"maintained"`
	VectorIndex      string             `json:"vector_index"`
	VectorIndexBytes int64              `json:"vector_index_bytes"`
	VectorBuildMS    int64              `json:"vector_build_ms"`
	Tokenizer        string             `json:"tokenizer"`
	KeywordRebuilt   bool               `json:"keyword_rebuilt"`
	Embedding        *EmbeddingDocument `json:"embedding"`
}

// IndexDoneDocument is the last event of an index run: the index document
// and the workspace the run was for.
type IndexDoneDocument struct {
	IndexDocument
	Workspace string `json:"workspace"`
}

// IndexStartedDocument says that a run was started. Started is UTC.
type IndexStartedDocument struct {
	Workspace string `json:"workspace"`
	Started   string `json:"started"`
}

// IndexCancelledDocument says that the active run was told to stop.
type IndexCancelledDocument struct {
	Workspace string `json:"workspace"`
	Cancelled bool   `json:"cancelled"`
}

// ProgressDocument is one step of an index run. Phase is "files", "ocr",
// "embed", "ivf", or "maintain". Plan is the embedding estimate, in the
// "embed" phase of a run that has passages to embed, and null otherwise.
type ProgressDocument struct {
	Phase string             `json:"phase"`
	Done  int                `json:"done"`
	Total int                `json:"total"`
	Path  string             `json:"path"`
	Plan  *EmbeddingDocument `json:"plan"`
}

// IndexStatusDocument is the state of a workspace's index, read without
// opening it. LastIndexedAt is when the last run completed, in UTC, and ""
// when none has. Active says this server is running an index run; Phase,
// Done, Total, Path, and Plan are then its last step. OtherProcess is
// "write" when another process is writing the index, "open" when another
// process is opening it, and "" otherwise.
type IndexStatusDocument struct {
	Workspace     string             `json:"workspace"`
	LastIndexedAt string             `json:"last_indexed_at"`
	Active        bool               `json:"active"`
	Phase         string             `json:"phase"`
	Done          int                `json:"done"`
	Total         int                `json:"total"`
	Path          string             `json:"path"`
	Plan          *EmbeddingDocument `json:"plan"`
	OtherProcess  string             `json:"other_process"`
}

// DoctorCheckDocument is one check of the doctor report.
type DoctorCheckDocument struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint"`
}

// DoctorDocument is the doctor report: the document of idxr doctor --json.
type DoctorDocument struct {
	Version int                   `json:"version"`
	Command string                `json:"command"`
	OK      bool                  `json:"ok"`
	Checks  []DoctorCheckDocument `json:"checks"`
	Error   string                `json:"error"`
}

// SessionDocument is one stored conversation: the record of idxr sessions
// list --json. The times are RFC 3339, UTC.
type SessionDocument struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Folder    string `json:"folder"`
	// Orphaned says no workspace names the session's folder any more.
	Orphaned  bool   `json:"orphaned"`
	Title     string `json:"title"`
	Created   string `json:"created"`
	Updated   string `json:"updated"`
	Exchanges int    `json:"exchanges"`
}

// titleRunes is how much of the first question a session's title shows.
const titleRunes = 72

func newSessionDocument(s conversation.Session, orphaned bool) SessionDocument {
	return SessionDocument{ID: s.ID, Workspace: s.Workspace, Folder: s.Folder, Orphaned: orphaned,
		Title: s.Title(titleRunes), Created: utc(s.Created), Updated: utc(s.Updated), Exchanges: s.Exchanges}
}

// SourceDocument is one cited source of a stored exchange. It has no text:
// the passage is not stored.
type SourceDocument struct {
	Number    int    `json:"number"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Locator   string `json:"locator"`
	FirstLine int    `json:"first_line"`
	LastLine  int    `json:"last_line"`
	Page      int    `json:"page"`
	Heading   string `json:"heading"`
}

func newSourceDocument(c conversation.Citation) SourceDocument {
	return SourceDocument{Number: c.Number, Path: c.Path, Kind: c.Kind, Locator: c.Locator(),
		FirstLine: c.FirstLine, LastLine: c.LastLine, Page: c.Page, Heading: c.Heading}
}

// ExchangeDocument is one stored exchange: the record of idxr sessions show
// --json, plus exchange. Number is the position in the conversation as it is
// now, from 1. Exchange is the sequence number the store gave the exchange,
// which never changes and is never reused: it is what a bookmark names.
type ExchangeDocument struct {
	Number         int              `json:"number"`
	Exchange       int              `json:"exchange"`
	Question       string           `json:"question"`
	Answer         string           `json:"answer"`
	Body           string           `json:"body"`
	Note           string           `json:"note"`
	Model          string           `json:"model"`
	Origin         string           `json:"origin"`
	Partial        bool             `json:"partial"`
	At             string           `json:"at"`
	PromptTokens   int              `json:"prompt_tokens"`
	ContextTokens  int              `json:"context_tokens"`
	AnswerTokens   int              `json:"answer_tokens"`
	SourcesUsed    int              `json:"sources_used"`
	SourcesDropped int              `json:"sources_dropped"`
	Citations      []SourceDocument `json:"citations"`
}

func newExchangeDocument(n int, e conversation.Exchange) ExchangeDocument {
	d := ExchangeDocument{Number: n, Exchange: e.Seq, Question: e.Question, Answer: e.Answer, Body: string(e.Body), Note: e.Note,
		Model: e.Model, Origin: e.Origin, Partial: e.Partial, At: utc(e.At),
		PromptTokens: e.Cost.Prompt, ContextTokens: e.Cost.Context, AnswerTokens: e.Cost.Answer,
		SourcesUsed: e.Cost.Used, SourcesDropped: e.Cost.Dropped, Citations: []SourceDocument{}}
	for _, c := range e.Citations {
		d.Citations = append(d.Citations, newSourceDocument(c))
	}
	return d
}

// SessionListDocument is the stored conversations of a workspace, or of
// every workspace.
type SessionListDocument struct {
	Sessions []SessionDocument `json:"sessions"`
}

// SessionShowDocument is one stored conversation with its exchanges.
type SessionShowDocument struct {
	Session   SessionDocument    `json:"session"`
	Exchanges []ExchangeDocument `json:"exchanges"`
}

// SessionDeletedDocument says that a conversation was removed.
type SessionDeletedDocument struct {
	Session string `json:"session"`
	Deleted bool   `json:"deleted"`
}

// BookmarkDocument is one bookmark. Exchange is the sequence number of the
// exchange it points at. Citation is 0 for a bookmarked answer and the
// citation number otherwise; Source is then the cited source, and absent for
// an answer. Question and Answer are the start of the exchange's.
type BookmarkDocument struct {
	Session  string          `json:"session"`
	Exchange int             `json:"exchange"`
	Citation int             `json:"citation"`
	At       string          `json:"at"`
	Question string          `json:"question"`
	Answer   string          `json:"answer"`
	Body     string          `json:"body"`
	Source   *SourceDocument `json:"source,omitempty"`
}

func newBookmarkDocument(b conversation.Bookmark) BookmarkDocument {
	d := BookmarkDocument{Session: b.Session, Exchange: b.Seq, Citation: b.Citation, At: utc(b.At),
		Question: b.Question, Answer: b.Answer, Body: string(b.Body)}
	if b.Citation != 0 {
		src := newSourceDocument(b.Source)
		d.Source = &src
	}
	return d
}

// BookmarkListDocument is the bookmarks of a workspace, newest first.
type BookmarkListDocument struct {
	Bookmarks []BookmarkDocument `json:"bookmarks"`
}

// BookmarkToggledDocument is the result of a toggle. When the bookmark was
// added, Added is true and Bookmark is it; when it was removed, Removed is
// true and there is no bookmark.
type BookmarkToggledDocument struct {
	Added    bool              `json:"added"`
	Removed  bool              `json:"removed"`
	Bookmark *BookmarkDocument `json:"bookmark,omitempty"`
}
