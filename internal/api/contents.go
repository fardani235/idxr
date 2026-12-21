package api

import (
	"context"

	"idxr/internal/contents"
)

// ContentsDocument is the table of contents of a workspace's index: the
// document of idxr contents --json, key for key. Nodes is the whole tree and
// is never null: each node has "type" and "name", a folder "path", "files",
// "sections", and "children", a file "path", "kind", "status", "pages", and
// "children", and a section "file", "heading", "first_line", "last_line", and
// "page". The API returns the document only for a tree that was read, so OK
// is true and Error is empty: a failure is an error, not a document.
type ContentsDocument struct {
	Version   int    `json:"version"`
	Command   string `json:"command"`
	OK        bool   `json:"ok"`
	Workspace string `json:"workspace"`
	Folder    string `json:"folder"`
	Nodes     []any  `json:"nodes"`
	Error     string `json:"error"`
}

// Contents returns the table of contents of a workspace: its folders, its
// files with their kind, status, and pages, and the sections of its Markdown
// files, as the index holds them. It is a local read: the index is opened
// read-only, no file of the folder is read, nothing is written, no model is
// opened, and no egress rule applies. The index must exist; it is not
// created, upgraded, or written.
//
// The read takes no lock, so a run can write the index while it is read. A
// read that fails then is CodeConflict, and so is one that succeeds: rows
// read across a write are not known to be the index at one moment, and a tree
// that may be torn is not returned as the tree.
func (s *Service) Contents(ctx context.Context, req WorkspaceRequest) (ContentsDocument, string, *Error) {
	var none ContentsDocument
	t, fail := s.target(req.Workspace)
	if fail != nil {
		return none, "", fail
	}
	store, fail := s.openIndex(t)
	if fail != nil {
		return none, t.name, fail
	}
	defer store.Close()
	if s.reading != nil {
		s.reading()
	}
	files, err := store.Outline(ctx)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return none, t.name, s.contextError(ctx)
	default:
		return none, t.name, s.readFailure(t, store, err)
	}
	if store.Changed() {
		return none, t.name, conflict("The index of the workspace "+t.name+" was written by a run while it was read. Try again.", "workspace", t.name)
	}
	return ContentsDocument{
		Version:   DocumentVersion,
		Command:   "contents",
		OK:        true,
		Workspace: t.name,
		Folder:    t.root,
		Nodes:     contents.Build(files).Document(),
	}, t.name, nil
}
