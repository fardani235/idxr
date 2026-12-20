// Package extract finds the source files in a folder and turns Markdown,
// PDF, plain text, HTML, DOCX, and EPUB files into text with enough structure
// to chunk and cite.
package extract

import (
	"context"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

// Kind is the type of a source file.
type Kind string

const (
	KindMarkdown Kind = "markdown"
	KindPDF      Kind = "pdf"
	KindText     Kind = "text"
	KindHTML     Kind = "html"
	KindDOCX     Kind = "docx"
	KindEPUB     Kind = "epub"
)

// Kinds are the source kinds, in the order they are named to a person.
var Kinds = []Kind{KindMarkdown, KindPDF, KindText, KindHTML, KindDOCX, KindEPUB}

// File is one source file found in the folder. Rel is the path relative to
// the folder root, always with forward slashes.
type File struct {
	Rel       string
	Kind      Kind
	Size      int64
	ModTimeNS int64
}

// KindOf reports the source kind for a file name, by extension, ignoring
// case. The second result is false for an unsupported extension.
func KindOf(name string) (Kind, bool) {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown":
		return KindMarkdown, true
	case ".pdf":
		return KindPDF, true
	case ".txt":
		return KindText, true
	case ".html":
		return KindHTML, true
	case ".docx":
		return KindDOCX, true
	case ".epub":
		return KindEPUB, true
	}
	return "", false
}

// Walk lists the supported files under root in lexical order.
//
// Hidden entries (names starting with a dot, which covers .git) are skipped,
// and a hidden directory is not descended into. Files with any other
// extension are skipped silently. Only regular files are returned: a symbolic
// link is never followed, so the walk cannot leave the chosen folder, loop, or
// list one file twice. A directory that cannot be read is skipped.
//
// All access goes through root, which refuses any path that escapes the
// folder.
func Walk(ctx context.Context, root *os.Root) ([]File, error) {
	var files []File
	err := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if p == "." {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p == "." {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		kind, ok := KindOf(name)
		if !ok || !utf8.ValidString(p) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		files = append(files, File{Rel: p, Kind: kind, Size: info.Size(), ModTimeNS: info.ModTime().UnixNano()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}
