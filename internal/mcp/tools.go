package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"idxr/internal/api"
)

// tool is one entry of the catalog: what a client is told about it, and the
// call into the core it stands for.
type tool struct {
	name        string
	description string
	input       map[string]any
	output      map[string]any
	// The annotations. openWorld is asked when the catalog is listed: for
	// two tools it follows the configuration.
	readOnly    bool
	destructive bool
	idempotent  bool
	openWorld   func(s *Server) bool
	// run decodes the arguments and calls the core. text is the readable
	// form of the result, and "" for a result that is its data.
	run func(ctx context.Context, s *Server, args json.RawMessage, token json.RawMessage) (structured any, text string, fail *api.Error)
}

func never(*Server) bool  { return false }
func always(*Server) bool { return true }

// remoteEmbeddings: the tool can send text to the remote endpoint exactly
// when the configuration embeds there.
func remoteEmbeddings(s *Server) bool { return s.svc.RemoteEmbeddings() }

// The parts of a JSON Schema.

type props = map[string]any

func str(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func integer(description string) map[string]any {
	return map[string]any{"type": "integer", "description": description}
}

func number(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}

func boolean(description string) map[string]any {
	return map[string]any{"type": "boolean", "description": description}
}

func list(items map[string]any, description string) map[string]any {
	return map[string]any{"type": "array", "items": items, "description": description}
}

// input is the schema of a tool's arguments: an object that takes the named
// properties and no other.
func input(properties props, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

// output is the schema of a tool's structured result. Other keys are
// allowed: a key added later does not break a client that validates.
func output(properties props, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required}
}

func nullable(schema map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
}

const workspaceDescription = "The name of a configured workspace. Without it, the workspace the server was started with is used, or the active one."

func workspaceProp() map[string]any { return str(workspaceDescription) }

var locatorProps = props{
	"path":       str("The file, relative to the workspace folder, with forward slashes."),
	"kind":       str("The kind of the file: markdown, pdf, text, html, docx, or epub."),
	"heading":    str("The heading path of the passage."),
	"locator":    str("The place in the file, in words: lines, a page, a heading, a paragraph, or a chapter."),
	"first_line": integer("The first line of a Markdown or text passage, or the first paragraph of a Word passage."),
	"last_line":  integer("The last line or paragraph."),
	"page":       integer("The page of a PDF passage, or the chapter of an EPUB passage."),
	"char_start": integer("The first character of the passage in its file."),
	"char_end":   integer("The character after the last one of the passage."),
}

func with(base props, more props) props {
	out := props{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

var passageSchema = output(with(locatorProps, props{"text": str("The text of the passage.")}), "path", "locator", "text")

// relatedSchema is the related document: the passage the lookup started
// from and the best passage of each related file, numbered in rank order.
var relatedSchema = output(props{
	"version":   integer("The version of the document's keys: 1."),
	"command":   str("The command the document is of: related."),
	"ok":        boolean("True: the lookup ran."),
	"workspace": str("The workspace."),
	"mode":      str("How the related notes were ranked: meaning, by the stored embeddings, or keyword, by the words of the passage."),
	"notice":    str("Why the lookup used keywords, or that only a part of the workspace has embeddings; empty otherwise."),
	"source":    passageSchema,
	"related": list(output(with(locatorProps, props{
		"number": integer("The rank of the related note, from 1."),
		"text":   str("The text of the passage."),
	}), "number", "path", "locator", "text"), "The best passage of each related file, best first; no passage of the cited file is among them."),
	"error": str("Empty: a failure is a tool error."),
}, "version", "command", "ok", "workspace", "mode", "notice", "source", "related", "error")

var hitSchema = output(with(locatorProps, props{
	"number":     integer("The number of the source."),
	"text":       str("The text of the passage."),
	"score":      number("The fused rank score."),
	"in_keyword": boolean("Whether keyword search found the passage."),
	"in_vector":  boolean("Whether meaning-based search found the passage."),
}), "path", "locator", "text")

var filtersSchema = output(props{
	"folder": list(str(""), "The folder filters."), "file": list(str(""), "The file filters."),
	"kind": list(str(""), "The kind filters."), "heading": list(str(""), "The heading filters."),
	"section": list(str(""), "The section filters."), "after": str("The earliest modification date."), "before": str("The modification date bound."),
})

var searchSchema = output(props{
	"mode":    str("The search that ran: keyword or hybrid."),
	"notice":  str("Why the search was degraded, or empty."),
	"filters": filtersSchema,
	"hits":    list(hitSchema, "The passages found, numbered from 1."),
	"dropped": list(hitSchema, "The passages set aside, in rank order: those of a file that is a near-identical copy of a better-ranked file, and those whose section or file already had its share."),
}, "mode", "hits", "dropped")

var embeddingSchema = output(props{
	"passages":          integer("The passages that would be embedded."),
	"tokens":            integer("The estimated tokens of their text."),
	"seconds":           number("The expected time, or 0 when it is unknown."),
	"cost_usd":          number("The expected cost, or 0 when none is shown."),
	"price_per_million": number("The price the cost was computed from, or 0."),
	"remote":            boolean("Whether the passages would be sent to the remote endpoint."),
}, "passages", "tokens", "seconds", "cost_usd", "price_per_million", "remote")

var sourceSchema = output(props{
	"number": integer("The citation number."), "path": locatorProps["path"], "kind": locatorProps["kind"],
	"locator": locatorProps["locator"], "first_line": locatorProps["first_line"], "last_line": locatorProps["last_line"],
	"page": locatorProps["page"], "heading": locatorProps["heading"],
})

var sessionSchema = output(props{
	"id": str("The session id."), "workspace": str("The workspace the session was last saved for."),
	"folder": str("The folder the session is about."), "orphaned": boolean("Whether no workspace names the folder any more."),
	"title": str("The first question."), "created": str("When the session was created, UTC."),
	"updated": str("When the session was last added to, UTC."), "exchanges": integer("The number of exchanges."),
}, "id")

var bookmarkSchema = output(props{
	"session":  str("The session id."),
	"exchange": integer("The sequence number of the exchange."),
	"citation": integer("0 for the answer, or the citation number."),
	"at":       str("When the bookmark was made, UTC."),
	"question": str("The start of the exchange's question."),
	"answer":   str("The start of the exchange's answer."),
	"body":     str("What the exchange showed: prose, passages, nothing, no_room, or refused."),
	"source":   sourceSchema,
}, "session", "exchange", "citation")

// contentsSchema is the contents document. Its tree is recursive: a node is
// a folder, a file, or a section, told apart by "type", and the children of
// a folder and of a file are nodes again.
var contentsSchema = func() map[string]any {
	node := map[string]any{"$ref": "#/$defs/node"}
	typeOf := func(name string) map[string]any {
		return map[string]any{"type": "string", "enum": []any{name}, "description": "What the node is: " + name + "."}
	}
	schema := output(props{
		"version":   integer("The version of the document's keys: 1."),
		"command":   str("The command the document is of: contents."),
		"ok":        boolean("True: the tree was read."),
		"workspace": str("The workspace."),
		"folder":    str("The folder of the workspace."),
		"nodes":     list(node, "The folders and files at the top of the folder, folders first, each by name."),
		"error":     str("Empty: a failure is a tool error."),
	}, "version", "command", "ok", "workspace", "folder", "nodes", "error")
	schema["$defs"] = map[string]any{
		"node": map[string]any{
			"description": "One row of the table of contents: a folder, a file, or a section.",
			"oneOf": []any{
				map[string]any{"$ref": "#/$defs/folder"}, map[string]any{"$ref": "#/$defs/file"}, map[string]any{"$ref": "#/$defs/section"},
			},
		},
		"folder": output(props{
			"type":     typeOf("folder"),
			"name":     str("The last part of the folder's path."),
			"path":     str("The folder, relative to the workspace folder, with forward slashes: the value of a folder: filter."),
			"files":    integer("The files below the folder, at any depth."),
			"sections": integer("The sections below the folder, at any depth."),
			"children": list(node, "The folders and files in the folder, folders first, each by name."),
		}, "type", "name", "path", "files", "sections", "children"),
		"file": output(props{
			"type":     typeOf("file"),
			"name":     str("The last part of the file's path."),
			"path":     locatorProps["path"],
			"kind":     locatorProps["kind"],
			"status":   str("What the index recorded for the file: ok, no_text, unreadable, or too_large."),
			"pages":    integer("The pages of a PDF, or 0."),
			"children": list(node, "The sections of a Markdown file, in file order; empty for every other kind."),
		}, "type", "name", "path", "kind", "status", "pages", "children"),
		"section": output(props{
			"type":       typeOf("section"),
			"name":       str("The heading path, or \"(no heading)\" for the text before the first heading."),
			"file":       str("The path of the section's file."),
			"heading":    str("The heading path as the index stores it, empty for the text before the first heading: the value of a section: filter."),
			"first_line": integer("The first line of the section."),
			"last_line":  integer("The last line of the section."),
			"page":       integer("The page of the section, or 0."),
		}, "type", "name", "file", "heading", "first_line", "last_line", "page"),
	}
	return schema
}()

// decodeArgs reads the arguments of a tool by the rules of a request body.
func decodeArgs(args json.RawMessage, v any) *api.Error { return api.Decode(args, v) }

// none are the arguments of a tool that takes none.
type none struct{}

type idArgs struct {
	ID string `json:"id"`
}

func (a idArgs) check() *api.Error {
	if strings.TrimSpace(a.ID) == "" {
		return &api.Error{Code: api.CodeBadRequest, Message: "Give the id of the session.", Details: map[string]any{"field": "id"}}
	}
	return nil
}

// askArgs are the arguments of ask. There is no stream: a tool result is
// returned whole.
type askArgs struct {
	Workspace string `json:"workspace"`
	Question  string `json:"question"`
	Session   string `json:"session"`
}

// tools is the catalog: eighteen tools, each over one operation of the core.
var tools = []tool{
	{
		name:        "workspaces",
		description: "List the configured workspaces and the active one. A workspace is one named folder of documents with its own index.",
		input:       input(props{}),
		output: output(props{
			"active":  str("The active workspace."),
			"default": str("The workspace a call that names none uses."),
			"workspaces": list(output(props{"name": str("The name."), "folder": str("The folder.")}, "name", "folder"),
				"The configured workspaces."),
		}, "active", "workspaces"),
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a none
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.Workspaces()
			return doc, "", fail
		},
	},
	{
		name: "contents",
		description: "List the table of contents of a workspace's index: its folders, its files with their kind, status, and pages, and the sections of its Markdown files with their heading paths and lines. " +
			"Use it to learn what a workspace holds before a search: a file's path is the value of a file: filter, a folder's of a folder: filter, and a section's heading of a section: filter. " +
			"It reads the index as the last index run left it, always whole, and starts no run, opens no model, and sends nothing.",
		input:    input(props{"workspace": workspaceProp()}),
		output:   contentsSchema,
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Contents(ctx, a)
			if fail != nil {
				return nil, "", fail
			}
			return doc, "", nil
		},
	},
	{
		name: "search",
		description: "Find the passages of a workspace that match a question, without asking a chat model. " +
			"The question may carry filters such as folder:notes, file:\"notes/plan.md\", kind:pdf, heading:pricing, after:2026-01-01; the filters tool lists them.",
		input:    input(props{"question": str("The question, 1 to 2000 characters."), "workspace": workspaceProp()}, "question"),
		output:   searchSchema,
		readOnly: true, idempotent: true, openWorld: remoteEmbeddings,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.SearchRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Search(ctx, a)
			if fail != nil {
				return nil, "", fail
			}
			return doc, searchText(doc), nil
		},
	},
	{
		name: "ask",
		description: "Answer a question about a workspace from its index, with numbered citations. " +
			"Pass session to continue a stored conversation, or \"new\" to start one; without it nothing is stored. " +
			"The index is used as it is: start a run with index_start when index_status shows it is out of date.",
		input: input(props{
			"question":  str("The question, 1 to 2000 characters. It may carry filters."),
			"workspace": workspaceProp(),
			"session":   str("The id of a stored session of the workspace to continue, or \"new\" to start one."),
		}, "question"),
		output: output(props{
			"outcome":       str("How the question ended: answered, too_long, no_passages, no_room, no_model, model_failed, or model_empty."),
			"answer":        str("The answer, with [n] markers that name the citations."),
			"question":      str("The question as it was asked."),
			"mode":          str("The search that ran: keyword or hybrid."),
			"model":         str("The chat model that answered."),
			"citations":     list(output(with(locatorProps, props{"number": integer("The citation number."), "text": str("The text of the passage.")})), "The cited sources."),
			"prompt_tokens": integer("The size of the prompt."), "context_tokens": integer("The model's context window."),
			"answer_tokens": integer("The part of the window reserved for the answer."),
			"sources_used":  integer("The passages in the prompt."), "sources_dropped": integer("The passages the token budget left out."),
			"session":       str("The session the exchange was added to, or empty."),
			"session_saved": boolean("Whether the exchange was stored."),
			"warnings":      list(str(""), "What a person should know about the answer."),
			"error":         str("Why there is no whole answer, or empty."),
			"filters":       filtersSchema,
		}, "outcome", "answer", "citations", "session", "session_saved"),
		readOnly: false, idempotent: false, openWorld: always,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a askArgs
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			res, _, fail := s.svc.Ask(ctx, api.AskRequest{Workspace: a.Workspace, Question: a.Question, Session: a.Session}, nil)
			if fail != nil {
				return nil, "", fail
			}
			return res.Document, askText(res.Document), nil
		},
	},
	{
		name: "citation",
		description: "Return the text of one stored passage, named by its path and locator fields as a hit or a citation carries them. " +
			"Give the path and at least one locator field; give more when more than one passage matches.",
		input: input(props{
			"workspace": workspaceProp(), "path": locatorProps["path"], "kind": locatorProps["kind"], "heading": locatorProps["heading"],
			"first_line": locatorProps["first_line"], "last_line": locatorProps["last_line"], "page": locatorProps["page"],
			"char_start": locatorProps["char_start"], "char_end": locatorProps["char_end"],
		}, "path"),
		output:   passageSchema,
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.CitationRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Citation(ctx, a)
			if fail != nil {
				return nil, "", fail
			}
			return doc, doc.Path + " " + doc.Locator + "\n\n" + doc.Text, nil
		},
	},
	{
		name: "related",
		description: "Find the notes related to one stored passage, named by its path and locator fields as a hit or a citation carries them: the best passage of each of at most six other files, in rank order, and never a passage of the cited file. " +
			"The stored embedding of the passage ranks them when the index holds one; its words do otherwise, and the result says which. " +
			"Give the path and at least one locator field; give more when more than one passage matches. It reads the index only: it opens no model, embeds nothing, and sends nothing.",
		input: input(props{
			"workspace": workspaceProp(), "path": locatorProps["path"], "kind": locatorProps["kind"], "heading": locatorProps["heading"],
			"first_line": locatorProps["first_line"], "last_line": locatorProps["last_line"], "page": locatorProps["page"],
			"char_start": locatorProps["char_start"], "char_end": locatorProps["char_end"],
		}, "path"),
		output:   relatedSchema,
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.CitationRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Related(ctx, a)
			if fail != nil {
				return nil, "", fail
			}
			return doc, relatedText(doc), nil
		},
	},
	{
		name:        "index_status",
		description: "Report the state of a workspace's index: when the last run completed, whether this server is running one and how far it is, and whether another process holds the index.",
		input:       input(props{"workspace": workspaceProp()}),
		output: output(props{
			"workspace":       str("The workspace."),
			"last_indexed_at": str("When the last run completed, UTC, or empty."),
			"active":          boolean("Whether this server is running an index run."),
			"phase":           str("The phase of the active run: files, ocr, embed, ivf, or maintain."),
			"done":            integer("The steps done in the phase."),
			"total":           integer("The steps of the phase."),
			"path":            str("The file the step is about."),
			"plan":            nullable(embeddingSchema),
			"other_process":   str("write when another process is writing the index, open when one is opening it, or empty."),
		}, "workspace", "last_indexed_at", "active", "other_process"),
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.IndexStatus(a)
			return doc, "", fail
		},
	},
	{
		name: "index_start",
		description: "Start an index run for a workspace and return at once. It fails with a conflict while a run is active for the workspace. " +
			"With a progress token, progress notifications follow until the run ends; index_status reports it too.",
		input:    input(props{"workspace": workspaceProp()}),
		output:   output(props{"workspace": str("The workspace."), "started": str("When the run started, UTC.")}, "workspace", "started"),
		readOnly: false, idempotent: false, openWorld: remoteEmbeddings,
		run: func(ctx context.Context, s *Server, args, token json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, sub, fail := s.svc.StartIndex(ctx, a, token != nil)
			if fail != nil {
				return nil, "", fail
			}
			if sub != nil {
				// The run outlives the call, and so do its notifications.
				s.wg.Add(1)
				go s.follow(s.ctx, sub, token)
			}
			return doc, "", nil
		},
	},
	{
		name:        "index_cancel",
		description: "Cancel the index run this server is running for a workspace. It fails when there is none; a run of another process is not stopped.",
		input:       input(props{"workspace": workspaceProp()}),
		output:      output(props{"workspace": str("The workspace."), "cancelled": boolean("True: the run was told to stop.")}, "workspace", "cancelled"),
		readOnly:    false, idempotent: false, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.CancelIndex(a)
			return doc, "", fail
		},
	},
	{
		name:        "sessions",
		description: "List the stored conversations of a workspace, newest first, or of every workspace with all.",
		input: input(props{"workspace": workspaceProp(),
			"all": boolean("List every conversation in the store, of every workspace and of none. Not used with workspace.")}),
		output:   output(props{"sessions": list(sessionSchema, "The stored conversations.")}, "sessions"),
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.SessionsRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Sessions(a)
			return doc, "", fail
		},
	},
	{
		name:        "session_get",
		description: "Return one stored conversation with its exchanges and their citations. The exchange field of an exchange is what bookmark_toggle takes.",
		input:       input(props{"id": str("The session id.")}, "id"),
		output: output(props{
			"session": sessionSchema,
			"exchanges": list(output(props{
				"number":   integer("The position in the conversation, from 1."),
				"exchange": integer("The sequence number of the exchange, which never changes."),
				"question": str("The question."), "answer": str("The answer."),
				"body": str("What the exchange showed: prose, passages, nothing, no_room, or refused."),
				"note": str("Why the exchange is not a whole answer, or empty."), "model": str("The model that answered."),
				"origin": str("Where the model runs."), "partial": boolean("Whether the answer is partial."), "at": str("When it was asked, UTC."),
				"citations": list(sourceSchema, "The cited sources."),
			}), "The exchanges, oldest first."),
		}, "session", "exchanges"),
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a idArgs
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			if fail := a.check(); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.Session(strings.TrimSpace(a.ID))
			return doc, "", fail
		},
	},
	{
		name: "session_delete",
		description: "Delete one stored conversation with its exchanges and its bookmarks. No exported file and no note is removed. " +
			"It cannot be undone and asks nothing: ask the user first.",
		input:    input(props{"id": str("The session id.")}, "id"),
		output:   output(props{"session": str("The session id."), "deleted": boolean("True: the session was removed.")}, "session", "deleted"),
		readOnly: false, destructive: true, idempotent: false, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a idArgs
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			if fail := a.check(); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.DeleteSession(strings.TrimSpace(a.ID))
			return doc, "", fail
		},
	},
	{
		name:        "bookmarks",
		description: "List the bookmarks of a workspace's conversations, newest first.",
		input:       input(props{"workspace": workspaceProp()}),
		output:      output(props{"bookmarks": list(bookmarkSchema, "The bookmarks.")}, "bookmarks"),
		readOnly:    true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Bookmarks(a)
			return doc, "", fail
		},
	},
	{
		name:        "bookmark_toggle",
		description: "Bookmark an answer or one of its cited sources, or remove the bookmark when there is one.",
		input: input(props{
			"session":  str("The session id."),
			"exchange": integer("The sequence number of the exchange: the exchange field session_get returns, not the position."),
			"citation": integer("0, the default, for the answer; or the number of one of its cited sources."),
		}, "session", "exchange"),
		output: output(props{
			"added":    boolean("Whether the bookmark was added."),
			"removed":  boolean("Whether the bookmark was removed."),
			"bookmark": bookmarkSchema,
		}, "added", "removed"),
		readOnly: false, idempotent: false, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.BookmarkRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.ToggleBookmark(a)
			return doc, "", fail
		},
	},
	{
		name: "doctor",
		description: "Check whether this machine can index and answer, and return the report: one check each for the configuration, the folder, the index, and the models. " +
			"It changes nothing. A remote endpoint that was confirmed in the setup screen is asked for its model list.",
		input: input(props{"workspace": workspaceProp()}),
		output: output(props{
			"ok": boolean("Whether no check failed."),
			"checks": list(output(props{"name": str("The check."), "status": str("ok, warn, fail, or skip."),
				"detail": str("What was found."), "hint": str("What fixes it, or empty.")}, "name", "status"), "The checks."),
			"error": str("How many checks failed, or empty."),
		}, "ok", "checks"),
		// It may ask a configured remote endpoint for its model list.
		readOnly: true, idempotent: true, openWorld: always,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Doctor(ctx, a)
			return doc, "", fail
		},
	},
	{
		name:        "models",
		description: "Name the configured chat and embedding models: the backend, the model, the chat model's context window, and whether an API key is present. It contacts no model service and returns no key.",
		input:       input(props{}),
		output: output(props{
			"chat": nullable(output(props{"backend": str("local or remote."), "model": str("The model."),
				"context_tokens": integer("The context window, or 0 when it is unknown."),
				"context_source": str("setting, known_model, or unknown."), "key_present": boolean("Whether an API key is present.")})),
			"embedding": nullable(output(props{"backend": str("local or remote."), "model": str("The model."),
				"key_present": boolean("Whether an API key is present.")})),
		}),
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a none
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, fail := s.svc.Models()
			return doc, "", fail
		},
	},
	{
		name:        "filters",
		description: "List the filters a question may carry, as in folder:notes or kind:pdf, and the values a kind filter takes.",
		input:       input(props{}),
		output: output(props{"filters": list(str(""), "The filter names."), "kinds": list(str(""), "The values of a kind filter.")},
			"filters", "kinds"),
		readOnly: true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a none
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			return s.svc.Filters(), "", nil
		},
	},
	{
		name:        "estimate",
		description: "Estimate what the next index run of a workspace would embed: the passages, their tokens, the time, and the cost when the backend is remote and a price is set. It starts no run and sends nothing.",
		input:       input(props{"workspace": workspaceProp()}),
		output:      embeddingSchema,
		readOnly:    true, idempotent: true, openWorld: never,
		run: func(ctx context.Context, s *Server, args, _ json.RawMessage) (any, string, *api.Error) {
			var a api.WorkspaceRequest
			if fail := decodeArgs(args, &a); fail != nil {
				return nil, "", fail
			}
			doc, _, fail := s.svc.Estimate(ctx, a)
			return doc, "", fail
		},
	},
}

func findTool(name string) *tool {
	for i := range tools {
		if tools[i].name == name {
			return &tools[i]
		}
	}
	return nil
}

// catalog is the tool list as tools/list returns it.
func (s *Server) catalog() []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"name":         t.name,
			"description":  t.description,
			"inputSchema":  t.input,
			"outputSchema": t.output,
			"annotations": map[string]any{
				"readOnlyHint":    t.readOnly,
				"destructiveHint": t.destructive,
				"idempotentHint":  t.idempotent,
				"openWorldHint":   t.openWorld(s),
			},
		})
	}
	return out
}

// sourceLine is one source as a person reads it: [1] notes/pricing.md lines
// 14-38 Pricing > Floor.
func sourceLine(number int, path, locator, kind, heading string) string {
	var b strings.Builder
	b.WriteString("[")
	b.WriteString(itoa(number))
	b.WriteString("] " + path + " " + locator)
	// The locator of an HTML source names its heading already.
	if heading != "" && kind != "html" {
		b.WriteString(" " + heading)
	}
	return b.String()
}

func itoa(n int) string {
	data, _ := json.Marshal(n)
	return string(data)
}

// askText is an answer as a person reads it: the answer, or the sentence
// for why there is none, then the numbered sources, then the warnings.
func askText(doc api.AskDocument) string {
	var b strings.Builder
	switch {
	case doc.Answer != "":
		b.WriteString(doc.Answer)
	case doc.Error != "":
		b.WriteString(doc.Error)
	default:
		b.WriteString("No answer was written.")
	}
	b.WriteString("\n")
	if doc.Answer != "" && doc.Error != "" {
		b.WriteString("\n" + doc.Error + "\n")
	}
	for i, c := range doc.Citations {
		if i == 0 {
			b.WriteString("\n")
		}
		b.WriteString(sourceLine(c.Number, c.Path, c.Locator, c.Kind, c.Heading) + "\n")
	}
	for i, w := range doc.Warnings {
		if i == 0 {
			b.WriteString("\n")
		}
		b.WriteString("Warning: " + w + "\n")
	}
	if doc.Session != "" {
		saved := "not saved"
		if doc.SessionSaved {
			saved = "saved"
		}
		b.WriteString("\nSession " + doc.Session + " (" + saved + ")\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// searchText is a search result as a person reads it: each passage under
// its numbered source line.
func searchText(doc api.SearchDocument) string {
	var b strings.Builder
	if doc.Notice != "" {
		b.WriteString(doc.Notice + "\n\n")
	}
	if len(doc.Hits) == 0 {
		b.WriteString("No passage was found.")
		return b.String()
	}
	for _, h := range doc.Hits {
		b.WriteString(sourceLine(h.Number, h.Path, h.Locator, h.Kind, h.Heading) + "\n" + strings.TrimSpace(h.Text) + "\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// relatedText is a related lookup as a person reads it: the notice when
// there is one, then each related note on its numbered source line, or the
// sentence that says there is none.
func relatedText(doc api.RelatedDocument) string {
	var b strings.Builder
	if doc.Notice != "" {
		b.WriteString(doc.Notice + "\n\n")
	}
	if len(doc.Related) == 0 {
		b.WriteString(api.NoRelatedText)
		return b.String()
	}
	for _, r := range doc.Related {
		b.WriteString(sourceLine(r.Number, r.Path, r.Locator, r.Kind, r.Heading) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
