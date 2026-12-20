// Package contents turns the outline of an index into a table of contents:
// a tree of folders, files, and Markdown sections, with the text and JSON
// forms the contents command prints. The terminal's contents screen draws
// the same tree.
//
// The tree is built from what the index holds and nothing else. Nothing here
// reads a file of the corpus, opens a model, or writes anything.
package contents

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// Type is what a node is.
type Type string

const (
	Folder  Type = "folder"
	File    Type = "file"
	Section Type = "section"
)

// NoHeading is the name of a section that has no heading path: the text of a
// Markdown file before its first heading.
const NoHeading = "(no heading)"

// The words of a scoped question, after its filters.
const (
	FolderWords = "what is in this folder?"
	FileWords   = "what does this say?"
)

// Node is one row of the table of contents. Which fields are set depends on
// Type. The values are as the index stores them: a caller that shows one
// cleans it first, and Text and the JSON writer of the command do.
type Node struct {
	Type Type
	// Name is the last part of a folder's or a file's path, and the heading
	// path of a section, or NoHeading when it has none.
	Name string
	// Path is the path of a folder or a file, relative to the indexed
	// folder, with "/" between its parts and none at the end.
	Path string

	// Files and Sections count what lies below a folder, at any depth.
	Files    int
	Sections int

	// Kind, Status, and Pages are a file's: "markdown", "pdf", "text",
	// "html", "docx", or "epub", the status the index recorded, and the
	// page count of a PDF.
	Kind   string
	Status string
	Pages  int

	// File, Heading, FirstLine, LastLine, and Page are a section's: the path
	// of its file, its heading path as stored ("" when it has none), and
	// where it is.
	File      string
	Heading   string
	FirstLine int
	LastLine  int
	Page      int

	// Children are a folder's folders and files, folders first, each kind
	// by name without case; and a file's sections, in file order.
	Children []*Node
}

// Tree is the table of contents of one index.
type Tree struct {
	// Nodes are the folders and files at the top of the indexed folder.
	Nodes []*Node
	// Files and Sections count the whole tree.
	Files    int
	Sections int
}

// Build makes the tree from the outline of an index. Folders are derived
// from the file paths: the index stores none. A folder's counts cover
// everything below it.
func Build(files []index.OutlineFile) *Tree {
	t := &Tree{}
	folders := map[string]*Node{}
	for _, f := range files {
		file := &Node{Type: File, Path: f.Path, Kind: f.Kind, Status: f.Status, Pages: f.Pages}
		for _, s := range f.Sections {
			name := s.Heading
			if name == "" {
				name = NoHeading
			}
			file.Children = append(file.Children, &Node{Type: Section, Name: name, File: f.Path,
				Heading: s.Heading, FirstLine: s.FirstLine, LastLine: s.LastLine, Page: s.Page})
		}
		sections := len(file.Children)
		t.Files++
		t.Sections += sections

		// Walk the folders of the path, making each the first time it is
		// seen. A folder's path is the text of the file's path up to its
		// slash, so it is the prefix a folder filter matches.
		siblings := &t.Nodes
		start := 0
		for i := 0; i < len(f.Path); i++ {
			if f.Path[i] != '/' {
				continue
			}
			path := f.Path[:i]
			dir, ok := folders[path]
			if !ok {
				dir = &Node{Type: Folder, Name: f.Path[start:i], Path: path}
				folders[path] = dir
				*siblings = append(*siblings, dir)
			}
			dir.Files++
			dir.Sections += sections
			siblings = &dir.Children
			start = i + 1
		}
		file.Name = f.Path[start:]
		*siblings = append(*siblings, file)
	}
	order(t.Nodes)
	for _, dir := range folders {
		order(dir.Children)
	}
	return t
}

// order sorts the children of one folder: folders before files, and each
// kind by name without case. Names that differ only in case, and then equal
// names, are ordered by their bytes and their path, so the order is the same
// on every run.
func order(nodes []*Node) {
	keys := make(map[*Node]string, len(nodes))
	for _, n := range nodes {
		keys[n] = strings.ToLower(n.Name)
	}
	slices.SortFunc(nodes, func(a, b *Node) int {
		if a.Type != b.Type {
			if a.Type == Folder {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(keys[a], keys[b]), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
	})
}

// StatusText is a file status in words: "no text" for no_text. A status this
// build does not know is shown as it is stored, on one clean line.
func StatusText(status string) string {
	switch status {
	case index.StatusOK:
		return "ok"
	case index.StatusNoText:
		return "no text"
	case index.StatusUnreadable:
		return "unreadable"
	case index.StatusTooLarge:
		return "too large"
	}
	return safetext.Truncate(safetext.Line(status), 40)
}

// Readable reports whether a file node has text to open: the index recorded
// it as read.
func (n *Node) Readable() bool { return n.Type == File && n.Status == index.StatusOK }

// Count is what a row says after its name: a folder's files and sections, a
// file's sections or pages, "document" for a readable file of another kind,
// or the status that explains why it has none, and a section's lines.
func (n *Node) Count() string {
	switch n.Type {
	case Folder:
		return plural(n.Files, "file", "files") + ", " + plural(n.Sections, "section", "sections")
	case File:
		switch {
		case n.Status != index.StatusOK:
			return StatusText(n.Status)
		case n.Kind == "pdf":
			return plural(n.Pages, "page", "pages")
		case n.Kind != "markdown" && n.Kind != "":
			// A text, HTML, DOCX, or EPUB file has no sections in the
			// outline: it is one document.
			return "document"
		}
		return plural(len(n.Children), "section", "sections")
	}
	return n.Locator()
}

// Locator names where a section is: "line 5" or "lines 5-30", or "" for a
// node that is not a section or a section without lines.
func (n *Node) Locator() string {
	switch {
	case n.Type != Section:
		return ""
	case n.Page > 0:
		return fmt.Sprintf("page %d", n.Page)
	case n.FirstLine <= 0:
		return ""
	case n.LastLine <= n.FirstLine:
		return fmt.Sprintf("line %d", n.FirstLine)
	}
	return fmt.Sprintf("lines %d-%d", n.FirstLine, n.LastLine)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// WriteText writes the tree as text: one row per node, two spaces per level,
// a folder's name with a slash after it, and each row's count in brackets.
// depth bounds the levels written: 1 is the top entries, 2 adds their
// children, and 0 or less is the whole tree. Every name is written as one
// line with the characters a terminal acts on removed.
func (t *Tree) WriteText(w io.Writer, depth int) error {
	bw := bufio.NewWriter(w)
	var walk func(nodes []*Node, level int)
	walk = func(nodes []*Node, level int) {
		if depth > 0 && level >= depth {
			return
		}
		for _, n := range nodes {
			for i := 0; i < level; i++ {
				bw.WriteString("  ")
			}
			bw.WriteString(safetext.Line(n.Name))
			if n.Type == Folder {
				bw.WriteByte('/')
			}
			if count := n.Count(); count != "" {
				bw.WriteString("  (" + count + ")")
			}
			bw.WriteByte('\n')
			walk(n.Children, level+1)
		}
	}
	walk(t.Nodes, 0)
	return bw.Flush()
}

// The nodes of the JSON document. Each kind has its own keys, and a folder's
// and a file's children are always a list.
type (
	folderDoc struct {
		Type     Type   `json:"type"`
		Name     string `json:"name"`
		Path     string `json:"path"`
		Files    int    `json:"files"`
		Sections int    `json:"sections"`
		Children []any  `json:"children"`
	}
	fileDoc struct {
		Type     Type   `json:"type"`
		Name     string `json:"name"`
		Path     string `json:"path"`
		Kind     string `json:"kind"`
		Status   string `json:"status"`
		Pages    int    `json:"pages"`
		Children []any  `json:"children"`
	}
	sectionDoc struct {
		Type      Type   `json:"type"`
		Name      string `json:"name"`
		File      string `json:"file"`
		Heading   string `json:"heading"`
		FirstLine int    `json:"first_line"`
		LastLine  int    `json:"last_line"`
		Page      int    `json:"page"`
	}
)

// Document is the whole tree as the values of the JSON document's "nodes":
// a list that is never nil. The values are as the index stores them, so a
// path in the document is the path a file filter takes; the writer of the
// document escapes what a terminal would act on.
func (t *Tree) Document() []any { return documentOf(t.Nodes) }

func documentOf(nodes []*Node) []any {
	out := make([]any, 0, len(nodes))
	for _, n := range nodes {
		switch n.Type {
		case Folder:
			out = append(out, folderDoc{Type: Folder, Name: n.Name, Path: n.Path, Files: n.Files, Sections: n.Sections,
				Children: documentOf(n.Children)})
		case File:
			out = append(out, fileDoc{Type: File, Name: n.Name, Path: n.Path, Kind: n.Kind, Status: n.Status, Pages: n.Pages,
				Children: documentOf(n.Children)})
		default:
			out = append(out, sectionDoc{Type: Section, Name: n.Name, File: n.File, Heading: n.Heading,
				FirstLine: n.FirstLine, LastLine: n.LastLine, Page: n.Page})
		}
	}
	return out
}

// Filter is the filter that narrows a question to one node: a folder by its
// path prefix, a file by its exact path, and a section by its file and its
// whole heading path, including the empty path of the text before the file's
// first heading.
func (n *Node) Filter() index.Filter {
	switch n.Type {
	case Folder:
		return index.Filter{Folders: []string{n.Path}}
	case File:
		return index.Filter{Files: []string{n.Path}}
	}
	return index.Filter{Files: []string{n.File}, Sections: []string{n.Heading}}
}

// Question is the scoped question a node starts: its filter in the syntax of
// a question, then the words. It is text for the question field, to be
// edited and sent by the person; nothing here sends it.
func (n *Node) Question() string {
	words := FileWords
	if n.Type == Folder {
		words = FolderWords
	}
	return search.FilterText(n.Filter()) + " " + words
}
