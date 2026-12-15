package pgsource

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The directories of the layout: one per kind inside a schema's directory,
// and one for the extensions at the top.
const (
	dirTables     = "tables"
	dirViews      = "views"
	dirFunctions  = "functions"
	dirTypes      = "types"
	dirExtensions = "extensions"
)

// fallbackName is the name of a directory or a file whose source holds no
// ASCII letter or digit.
const fallbackName = "object"

// The forms of the generated names. A component is lower-case ASCII
// letters and digits in groups joined by single hyphens, at most
// MaxNameBytes long; a file adds .md inside that limit. Only a path of this
// form is ever written or removed.
var (
	componentForm = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	fileForm      = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*\.md$`)
	// tempName is the form of the temporary file an object is written
	// through.
	tempName = regexp.MustCompile(`^\.tmp-[0-9a-f]{16}$`)
)

// folds are letters whose plain form is not a base letter and a mark.
var folds = map[rune]string{
	'ß': "ss", 'æ': "ae", 'Æ': "ae", 'ø': "o", 'Ø': "o", 'œ': "oe", 'Œ': "oe", 'ł': "l", 'Ł': "l",
	'đ': "d", 'Đ': "d", 'ð': "d", 'Ð': "d", 'þ': "th", 'Þ': "th", 'ı': "i",
}

// sanitize is the part of a name made from a catalog name: accents folded
// to ASCII, lower-case letters, digits, and single hyphens. It is "" when
// the name holds no ASCII letter or digit. The result is not bounded here;
// fit bounds it.
func sanitize(name string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range norm.NFD.String(name) {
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
		if b.Len() > 4*MaxNameBytes {
			// More than any name keeps; the rest only costs time.
			break
		}
	}
	return b.String()
}

// shortHash is the eight hexadecimal digits that tell two names with one
// sanitized form apart.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fit makes a name component of base and the fixed tail (a suffix such as
// "-1234", then an extension such as ".md") that is at most MaxNameBytes
// long. A base that is too long is cut and given a hyphen and the short
// hash of key, so two long names that share a beginning still differ. An
// empty base is fallbackName.
func fit(base, tail, key string) string {
	if base == "" {
		base = fallbackName
	}
	limit := MaxNameBytes - len(tail)
	if len(base) > limit {
		base = strings.TrimRight(base[:limit-9], "-") + "-" + shortHash(key)
	}
	return base + tail
}

// object is one object of a snapshot with what the sync needs of it.
type object struct {
	// identity is the value of the Object header line and the key of the
	// state: "table public.orders", "function public.f(integer)", or
	// "extension pgcrypto". It is one clean line.
	identity string
	kind     string // the Kind header line
	schema   string // cleaned
	name     string // cleaned
	oid      int64
	// dir is the kind directory, and file the path below the managed
	// folder, with forward slashes; file is "" when no name could be given.
	dir  string
	file string
	// rawSchema is the schema name as the catalog has it, which the
	// directory is made from, and argTypes the argument types of a function
	// or a procedure, which are part of its file name.
	rawSchema string
	argTypes  string
	// render writes the Markdown of the object for the database of that
	// name. The identity is given, because assignNames may have changed it.
	render func(database, identity string) ([]byte, error)
	// sampled says the file holds sample rows, and sampleError why the rows
	// of a table that was to be sampled could not be read.
	sampled     bool
	sampleError string
}

// The kinds as the Kind header line names them.
const (
	kindTable       = "table"
	kindPartitioned = "partitioned table"
	kindView        = "view"
	kindMatView     = "materialized view"
	kindFunction    = "function"
	kindProcedure   = "procedure"
	kindType        = "type"
	kindExtension   = "extension"
)

// kindDir is the directory of a kind, or "" for a kind this build does not
// write.
func kindDir(kind string) string {
	switch kind {
	case kindTable, kindPartitioned:
		return dirTables
	case kindView, kindMatView:
		return dirViews
	case kindFunction, kindProcedure:
		return dirFunctions
	case kindType:
		return dirTypes
	case kindExtension:
		return dirExtensions
	}
	return ""
}

// cleanName is a catalog name as it is written and recorded: one line and
// bounded, and never empty.
func cleanName(name string) string {
	if s := oneLine(name, maxNameRunes); s != "" {
		return s
	}
	return "(unnamed)"
}

// qualified is schema.name as the identity has it.
func qualified(schema, name string) string { return cleanName(schema) + "." + cleanName(name) }

// validPath reports whether file is a path this build generates for an
// object of kind: extensions/<file> for an extension, and otherwise
// <schema>/<kind directory>/<file>, with every component of the generated
// form and length.
func validPath(file, kind string) bool {
	parts := strings.Split(file, "/")
	dir := kindDir(kind)
	if dir == "" {
		return false
	}
	okFile := func(name string) bool { return len(name) <= MaxNameBytes && fileForm.MatchString(name) }
	if kind == kindExtension {
		return len(parts) == 2 && parts[0] == dirExtensions && okFile(parts[1])
	}
	return len(parts) == 3 && len(parts[0]) <= MaxNameBytes && componentForm.MatchString(parts[0]) &&
		parts[0] != dirExtensions && parts[1] == dir && okFile(parts[2])
}

// schemaDirs gives every schema a directory name: its sanitized name, cut
// to MaxNameBytes. Two schemas whose names sanitize alike are told apart by
// the order of their names: the later one gets a hyphen and the short hash
// of its name. A schema whose directory would be the extensions directory
// gets the hash as well.
func schemaDirs(schemas []string) map[string]string {
	sorted := append([]string(nil), schemas...)
	sort.Strings(sorted)
	out := make(map[string]string, len(sorted))
	taken := map[string]bool{dirExtensions: true}
	for _, schema := range sorted {
		if _, done := out[schema]; done {
			continue
		}
		base := sanitize(schema)
		dir := fit(base, "", schema)
		if taken[dir] {
			dir = fit(base, "-"+shortHash(schema), schema)
		}
		for n := 2; taken[dir]; n++ {
			// Two names with one hash, which does not happen by accident.
			dir = fit(base, "-"+shortHash(schema+"\x00"+strconv.Itoa(n)), schema)
		}
		taken[dir] = true
		out[schema] = dir
	}
	return out
}

// assignNames orders the objects by identity and gives each a path. A file
// name is the sanitized object name, with the sanitized argument types for a
// function or a procedure that has any, so overloads differ. A name that is
// taken, on a file system that may ignore case, gets the catalog object ID,
// and after that the short hash of the identity; an object that still has
// no name of its own is left without one and fails.
//
// Two objects whose cleaned identities are the same, which needs names that
// differ only in characters that are never written, are told apart by the
// object ID in the identity of the later one.
func assignNames(objects []*object) {
	sort.SliceStable(objects, func(i, j int) bool {
		if objects[i].identity != objects[j].identity {
			return objects[i].identity < objects[j].identity
		}
		return objects[i].oid < objects[j].oid
	})
	seen := map[string]bool{}
	for _, o := range objects {
		if seen[o.identity] {
			o.identity = oneLine(o.identity+" [oid "+strconv.FormatInt(o.oid, 10)+"]", 4*maxTypeRunes)
		}
		seen[o.identity] = true
	}
	var schemas []string
	for _, o := range objects {
		if o.kind != kindExtension {
			schemas = append(schemas, o.rawSchema)
		}
	}
	dirs := schemaDirs(schemas)
	taken := map[string]bool{}
	for _, o := range objects {
		o.dir = kindDir(o.kind)
		prefix := dirExtensions + "/"
		if o.kind != kindExtension {
			prefix = dirs[o.rawSchema] + "/" + o.dir + "/"
		}
		base := sanitize(o.name)
		if args := sanitize(o.argTypes); args != "" {
			if base == "" {
				base = fallbackName
			}
			base += "-" + args
		}
		oid := "-" + strconv.FormatInt(o.oid, 10)
		for _, name := range []string{
			fit(base, ".md", o.identity),
			fit(base, oid+".md", o.identity),
			fit(base, oid+"-"+shortHash(o.identity)+".md", o.identity),
		} {
			if !taken[prefix+name] {
				taken[prefix+name] = true
				o.file = prefix + name
				break
			}
		}
	}
}
