package gdocs

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// generatedName is the form of every document file name: a slug, eight
// hexadecimal digits of the document ID's hash, and .md. Only such a name
// is ever written or removed.
var generatedName = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)*)-([0-9a-f]{8})\.md$`)

// tempName is the form of the temporary file a document is written through.
var tempName = regexp.MustCompile(`^\.tmp-[0-9a-f]{16}$`)

// documentID is the form of a Drive file ID. An ID is put in a request path
// and in a link, so anything else is refused.
var documentID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// driveLink is the form of the link that is written: a document address on
// docs.google.com made of characters that are text in Markdown. linkID
// reads the document ID back from one.
var (
	driveLink = regexp.MustCompile(`^https://docs\.google\.com/[A-Za-z0-9/_.?=%:+,@~-]*$`)
	linkID    = regexp.MustCompile(`^https://docs\.google\.com/document/d/([A-Za-z0-9_-]{1,128})(?:[/?#]|$)`)
)

// The header lines that name a document's link and its Drive folder.
const (
	drivePrefix  = "Drive: "
	folderPrefix = "Folder: "
)

// rootPath is the Drive folder path of a document in the root, and
// pathSeparator stands between two folders of a path.
const (
	rootPath      = "My Drive"
	pathSeparator = " / "
)

// untitled is the title of a document whose name holds nothing to write.
const untitled = "Untitled"

// maxReadBytes is the largest document file that is read back.
const maxReadBytes = MaxExportBytes + 1<<20

// folds are letters whose plain form is not a base letter and a mark.
var folds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'Æ': "ae", 'ø': "o", 'Ø': "o", 'œ': "oe", 'Œ': "oe", 'ł': "l", 'Ł': "l",
	'đ': "d", 'Đ': "d", 'ð': "d", 'Ð': "d", 'þ': "th", 'Þ': "th", 'ı': "i",
}

// slug is the part of a file name made from a title: accents folded to
// ASCII, lower-case letters, digits, and hyphens, at most MaxSlugBytes. A
// title with no ASCII letter or digit gives "doc".
func slug(title string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range norm.NFD.String(title) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		s := string(r)
		if f, ok := folds[r]; ok {
			s = f
		}
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
				if hyphen && b.Len() > 0 {
					b.WriteByte('-')
				}
				hyphen = false
				b.WriteByte(c)
			} else {
				hyphen = true
			}
		}
		if b.Len() > MaxSlugBytes {
			break
		}
	}
	out := b.String()
	if len(out) > MaxSlugBytes {
		out = out[:MaxSlugBytes]
	}
	out = strings.Trim(out, "-")
	if out == "" {
		return "doc"
	}
	return out
}

// idHash is the eight hexadecimal digits that tell two documents with one
// title apart, and tie a file name to its document.
func idHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:4])
}

// fileName is the name of the file of the document with this title and ID.
func fileName(title, id string) string {
	return slug(title) + "-" + idHash(id) + ".md"
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// cleanTitle is a document or folder name as it is recorded: one line and
// bounded. It is "" for a name that holds nothing to write, and the file
// name of such a document is made from "doc".
func cleanTitle(name string) string { return oneLine(name, MaxTitleRunes) }

// shown is a cleaned title as it is written and reported: never empty.
func shown(title string) string {
	if title == "" {
		return untitled
	}
	return title
}

// canonicalLink is the address of a document, built from its ID.
func canonicalLink(id string) string {
	return "https://docs.google.com/document/d/" + id + "/edit"
}

// cleanLink is the link that is written for a document: the one Drive gave
// when it is a plain docs.google.com address of this very document, and
// otherwise the address built from the ID. What Drive returns is not
// trusted to be a link, or to lead to the document; and the ID in the link
// is what says, later, that a file is this document's.
func cleanLink(link, id string) string {
	if len(link) <= maxLinkBytes && driveLink.MatchString(link) {
		if m := linkID.FindStringSubmatch(link); m != nil && m[1] == id {
			return link
		}
	}
	return canonicalLink(id)
}

// dataDefinition is a link reference definition whose destination is a
// data: URI. The Markdown export puts every image of a document in one, as
// megabytes of base64.
var dataDefinition = regexp.MustCompile(`^ {0,3}\[[^\]]{1,200}\]:[ \t]*<?data:[^ \t>]*>?[ \t]*$`)

// cleanBody is the exported Markdown as it is written: valid UTF-8, line
// feeds for line ends, and no control character but the tab. The image
// payloads are left out: an image is not text, and it is not downloaded.
// Everything else is the export, unchanged.
func cleanBody(data []byte) string {
	s := strings.ToValidUTF8(string(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))), "�")
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	}
	s = strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
	if strings.Contains(s, "data:") {
		lines := strings.Split(s, "\n")
		kept := lines[:0]
		for _, line := range lines {
			if strings.Contains(line, "]:") && dataDefinition.MatchString(line) {
				continue
			}
			kept = append(kept, line)
		}
		s = strings.Join(kept, "\n")
	}
	return strings.Trim(s, "\n")
}

// docContent is a document file: the title as the first heading, the Drive
// link, the Drive folder path, and the body. It holds no time, which would
// rewrite an unchanged document. The title and the path are escaped, and
// the link is one cleanLink made, so no value can start another line or a
// link.
func docContent(title, link, path, body string) []byte {
	return []byte("# " + escape(shown(title)) + "\n\n" + drivePrefix + link + "\n\n" + folderPrefix + escape(path) + "\n\n" + body + "\n")
}

// parseHeader reads a document file back: the title, the link, and the
// folder path. ok is false for a file that does not have the form.
func parseHeader(data []byte) (title, link, path string, ok bool) {
	head, rest, found := strings.Cut(string(data), "\n\n")
	if !found || !strings.HasPrefix(head, "# ") || strings.Contains(head, "\n") {
		return "", "", "", false
	}
	drive, rest, found := strings.Cut(rest, "\n\n")
	if !found || !strings.HasPrefix(drive, drivePrefix) || strings.Contains(drive, "\n") {
		return "", "", "", false
	}
	folder, _, found := strings.Cut(rest, "\n\n")
	if !found || !strings.HasPrefix(folder, folderPrefix) || strings.Contains(folder, "\n") {
		return "", "", "", false
	}
	title = unescape(strings.TrimPrefix(head, "# "))
	link = strings.TrimPrefix(drive, drivePrefix)
	path = unescape(strings.TrimPrefix(folder, folderPrefix))
	if title == "" || title != oneLine(title, MaxTitleRunes) || len(link) > maxLinkBytes || !driveLink.MatchString(link) {
		return "", "", "", false
	}
	return title, link, path, true
}

// docsFolder finds <root>/Google Docs without following a link. exists is
// false when there is none and create is false. An entry of that name that
// is not a real folder is a *FolderError.
func docsFolder(root string, create bool) (dir string, exists bool, err error) {
	return managedFolder(root, Folder, create)
}

// managedFolder finds <root>/<name> as docsFolder finds the Google Docs
// folder.
func managedFolder(root, name string, create bool) (dir string, exists bool, err error) {
	ws, err := os.OpenRoot(root)
	if err != nil {
		return "", false, err
	}
	defer ws.Close()
	dir = filepath.Join(root, name)
	info, err := ws.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return dir, false, nil
		}
		if err := ws.Mkdir(name, 0o700); err != nil {
			return "", false, fmt.Errorf("create %s: %w", dir, err)
		}
		info, err = ws.Lstat(name)
	}
	if err != nil {
		return "", false, err
	}
	if !info.IsDir() {
		// A link is refused as well: the documents are written to a real
		// folder inside the workspace, wherever a link points.
		return "", false, &FolderError{Path: dir}
	}
	return dir, true, nil
}

// folder is a managed folder: Google Docs or Drive PDFs. Every file
// operation goes through root, so a symbolic link inside the folder cannot
// send a write or a removal outside it, and a recorded name is checked
// before it is used.
type folder struct {
	root *os.Root
	// name is the folder's name in the workspace, gen the form of every
	// file name the source writes there, and tool reports a hidden entry the
	// source keeps there.
	name string
	gen  *regexp.Regexp
	tool func(string) bool
}

// openFolder opens the Google Docs folder of the workspace at root. It is
// opened through the workspace and then compared with the entry of that
// name, so a link put there after docsFolder looked is not written through.
func openFolder(root string) (*folder, error) {
	return openManaged(root, Folder, generatedName, toolEntry)
}

// openManaged opens the managed folder name of the workspace at root, as
// openFolder opens the Google Docs folder.
func openManaged(root, name string, gen *regexp.Regexp, tool func(string) bool) (*folder, error) {
	ws, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	sub, err := ws.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	entry, err := ws.Lstat(name)
	if err == nil {
		var opened fs.FileInfo
		if opened, err = sub.Stat("."); err == nil && (!entry.IsDir() || !os.SameFile(entry, opened)) {
			err = &FolderError{Path: filepath.Join(root, name)}
		}
	}
	if err != nil {
		sub.Close()
		return nil, err
	}
	return &folder{root: sub, name: name, gen: gen, tool: tool}, nil
}

func (f *folder) Close() error { return f.root.Close() }

// still reports whether the folder's entry in the workspace at root is
// still the real folder that was opened.
func (f *folder) still(root string) error {
	entry, err := os.Lstat(filepath.Join(root, f.name))
	if err != nil {
		return err
	}
	opened, err := f.root.Stat(".")
	if err != nil {
		return err
	}
	if !entry.IsDir() || !os.SameFile(entry, opened) {
		return &FolderError{Path: filepath.Join(root, f.name)}
	}
	return nil
}

// stat is the size and modification time of a document file. A missing
// file, or one that is not a regular file, is an error, so the sync writes
// it again.
func (f *folder) stat(name string) (size, mtimeNS int64, err error) {
	info, err := f.root.Lstat(name)
	if err != nil {
		return 0, 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, 0, fmt.Errorf("%s is not a regular file", name)
	}
	return info.Size(), info.ModTime().UnixNano(), nil
}

// present reports whether anything has the name.
func (f *folder) present(name string) bool {
	_, err := f.root.Lstat(name)
	return err == nil
}

// write puts data at name through a hidden temporary file that is renamed
// into place, so the indexer never sees half a document. The name must be
// a generated one.
func (f *folder) write(name string, data []byte) error {
	if !f.gen.MatchString(name) {
		return fmt.Errorf("refusing to write %q: it is not a document file name", name)
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := tempPrefix + hex.EncodeToString(rnd[:])
	file, err := f.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		file.Close()
		f.root.Remove(tmp)
		return err
	}
	if _, err := file.Write(data); err != nil {
		return fail(err)
	}
	// The mode is set again: a umask can only narrow it, and the file is
	// 0600 whatever the process inherited.
	if err := file.Chmod(0o600); err != nil {
		return fail(err)
	}
	if err := file.Sync(); err != nil {
		return fail(err)
	}
	if err := file.Close(); err != nil {
		f.root.Remove(tmp)
		return err
	}
	if err := f.root.Rename(tmp, name); err != nil {
		f.root.Remove(tmp)
		return err
	}
	return nil
}

// remove deletes a document file. A name that is not a generated one is
// refused, so a state database edited by hand cannot remove anything else.
// A file that is already gone is not an error.
func (f *folder) remove(name string) error {
	if !f.gen.MatchString(name) {
		return fmt.Errorf("refusing to remove %q: it is not a document file name", name)
	}
	info, err := f.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to remove %q: it is a folder", name)
	}
	return f.root.Remove(name)
}

// names lists the entries of the folder that a run may report - every
// non-hidden entry and every hidden entry that is not one of the tool's own -
// sorted, and the temporary files an interrupted run left.
func (f *folder) names() (entries, temps []string, err error) {
	dir, err := f.root.Open(".")
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	total := 0
	for total < maxFolderEntries {
		batch, err := dir.ReadDir(1024)
		total += len(batch)
		for _, e := range batch {
			name := e.Name()
			switch {
			case tempName.MatchString(name) && e.Type().IsRegular():
				temps = append(temps, name)
			case strings.HasPrefix(name, "."):
				// A hidden entry of the tool's own is not a stranger; any
				// other hidden entry is left and reported like a visible one.
				if !f.tool(name) {
					entries = append(entries, name)
				}
			default:
				entries = append(entries, name)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
	}
	sort.Strings(entries)
	return entries, temps, nil
}

// toolEntry reports whether a hidden entry is one this source keeps: the
// state, its journal, a damaged copy, the lock, or a temporary file.
func toolEntry(name string) bool {
	switch {
	case name == StateFile, name == StateFile+"-journal", name == lockName:
		return true
	case strings.HasPrefix(name, damagedPrefix), tempName.MatchString(name):
		return true
	}
	return false
}

// cleanTemps removes the temporary files an interrupted run left.
func (f *folder) cleanTemps() error {
	_, temps, err := f.names()
	if err != nil {
		return err
	}
	for _, t := range temps {
		if err := f.root.Remove(t); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// read reads a document file of at most maxReadBytes. It does not follow a
// link and does not wait on a file that is not a regular one.
func (f *folder) read(name string) ([]byte, error) {
	info, err := f.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxReadBytes {
		return nil, fmt.Errorf("%s is not a document file", name)
	}
	file, err := f.root.OpenFile(name, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a document file", name)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxReadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxReadBytes {
		return nil, fmt.Errorf("%s is not a document file", name)
	}
	return data, nil
}
