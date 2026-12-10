package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// generatedName is the form of every page file name: a slug, eight
// hexadecimal digits of the URL's hash, and .md. Only such a name is ever
// written or removed.
var generatedName = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)*)-([0-9a-f]{8})\.md$`)

// tempName is the form of the temporary file a page is written through.
var tempName = regexp.MustCompile(`^\.tmp-[0-9a-f]{16}$`)

// sourcePrefix starts the header line that names a page's final URL.
const sourcePrefix = "Source: "

// folds are letters whose plain form is not a base letter and a mark.
var folds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'Æ': "ae", 'ø': "o", 'Ø': "o", 'œ': "oe", 'Œ': "oe", 'ł': "l", 'Ł': "l",
	'đ': "d", 'Đ': "d", 'ð': "d", 'Ð': "d", 'þ': "th", 'Þ': "th", 'ı': "i",
}

// slug is the part of a file name made from a title: accents folded to
// ASCII, lower-case letters, digits, and hyphens, at most MaxSlugBytes. A
// title with no ASCII letter or digit gives "page".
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
		return "page"
	}
	return out
}

// urlHash is the eight hexadecimal digits that tell two pages with one
// title apart.
func urlHash(u string) string {
	sum := sha256.Sum256([]byte(u))
	return hex.EncodeToString(sum[:4])
}

// fileName is the name of the page with this title and final URL.
func fileName(title, u string) string {
	return slug(title) + "-" + urlHash(u) + ".md"
}

func bodyHash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// pageContent is a page file: the title as the first heading, the final URL
// on one line under it, and the body. It holds no time, which would rewrite
// an unchanged page.
func pageContent(title, u, body string) []byte {
	return []byte("# " + escape(title) + "\n\n" + sourcePrefix + sourceForm(u) + "\n\n" + body + "\n")
}

// sourceForm writes a URL for the Source line. A URL may hold brackets,
// parentheses, and asterisks, and a path such as /[x](javascript:...) would
// be read as a link where the file is rendered. A backslash before each
// bracket and asterisk, and before an ampersand that would start a
// character reference, keeps the line text. A URL holds no backslash, so
// the line reads back as the URL exactly.
func sourceForm(u string) string {
	if !strings.ContainsAny(u, "[]*&") {
		return u
	}
	rs := []rune(u)
	var b strings.Builder
	for i, r := range rs {
		if r == '[' || r == ']' || r == '*' || (r == '&' && entityLike(rs[i+1:])) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// parseHeader reads a page file back: the title, the URL, and the body. ok
// is false for a file that does not have the form.
func parseHeader(data []byte) (title, u, body string, ok bool) {
	s := string(data)
	head, rest, found := strings.Cut(s, "\n\n")
	if !found || !strings.HasPrefix(head, "# ") || strings.Contains(head, "\n") {
		return "", "", "", false
	}
	source, body, found := strings.Cut(rest, "\n\n")
	if !found || !strings.HasPrefix(source, sourcePrefix) || strings.Contains(source, "\n") {
		return "", "", "", false
	}
	u = strings.TrimPrefix(source, sourcePrefix)
	if strings.Contains(u, "\\") {
		u = unescape(u)
	}
	if n, err := NormalizeURL(u); err != nil || n != u || sourceForm(u) != strings.TrimPrefix(source, sourcePrefix) {
		return "", "", "", false
	}
	title = unescape(strings.TrimPrefix(head, "# "))
	if title == "" || title != oneLine(title, MaxTitleRunes) {
		return "", "", "", false
	}
	return title, u, strings.TrimSuffix(body, "\n"), true
}

// unescape undoes escape.
func unescape(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\\`*[]<|_&", s[i+1]) >= 0 {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// folder is the Web folder. Every file operation goes through root, so a
// symbolic link inside the folder cannot send a write or a removal outside
// it, and a recorded name is checked before it is used.
type folder struct {
	root *os.Root
}

func (f *folder) Close() error { return f.root.Close() }

// stat is the size and modification time of a page file. A missing file, or
// one that is not a regular file, is an error, so the sync writes it again.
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
// into place, so the indexer never sees half a page. The name must be a
// generated one.
func (f *folder) write(name string, data []byte) error {
	if !generatedName.MatchString(name) {
		return fmt.Errorf("refusing to write %q: it is not a page file name", name)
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

// remove deletes a page file. A name that is not a generated one is
// refused, so a state database edited by hand cannot remove anything else.
// A file that is already gone is not an error.
func (f *folder) remove(name string) error {
	if !generatedName.MatchString(name) {
		return fmt.Errorf("refusing to remove %q: it is not a page file name", name)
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

// names lists the entries of the folder that are not hidden, sorted, and
// the temporary files an interrupted run left.
func (f *folder) names() (visible, temps []string, err error) {
	dir, err := f.root.Open(".")
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	for len(visible)+len(temps) < maxFolderEntries {
		entries, err := dir.ReadDir(1024)
		for _, e := range entries {
			name := e.Name()
			switch {
			case tempName.MatchString(name) && e.Type().IsRegular():
				temps = append(temps, name)
			case strings.HasPrefix(name, "."):
			default:
				visible = append(visible, name)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
	}
	sort.Strings(visible)
	return visible, temps, nil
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

// read reads a page file of at most maxAdoptBytes. It does not follow a
// link and does not wait on a file that is not a regular one.
func (f *folder) read(name string) ([]byte, error) {
	info, err := f.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxAdoptBytes {
		return nil, fmt.Errorf("%s is not a page file", name)
	}
	file, err := f.root.OpenFile(name, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a page file", name)
	}
	return io.ReadAll(io.LimitReader(file, maxAdoptBytes))
}
