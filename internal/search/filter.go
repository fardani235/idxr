package search

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"idxr/internal/index"
	"idxr/internal/safetext"
)

// The filter fields a question may carry.
const (
	FieldFolder  = "folder"
	FieldFile    = "file"
	FieldKind    = "kind"
	FieldHeading = "heading"
	FieldSection = "section"
	FieldAfter   = "after"
	FieldBefore  = "before"
)

// maxFilterValues bounds the values of one field, so a question cannot turn
// into a query with an unbounded number of parameters.
const maxFilterValues = 16

// dateLayout is the one date form a filter accepts.
const dateLayout = "2006-01-02"

// valueEnd are the characters that end a bare filter value, besides
// whitespace. A value that holds one of them must be quoted.
const valueEnd = `,.;:!?)]}"`

// FilterError is a filter that cannot be applied. Field is the filter it
// names, or "" when the question holds filters and nothing to search for.
// Value is the value as typed. Error escapes and shortens it, so the message
// is safe to show.
type FilterError struct {
	Field  string
	Value  string
	Reason string
}

func (e *FilterError) Error() string {
	if e.Field == "" {
		return "The question holds filters and no words to search for. Add a question after the filters, as in: folder:notes what was decided"
	}
	if e.Field == "range" {
		return "The date range " + shown(e.Value) + " is empty: " + e.Reason
	}
	return "The filter " + e.Field + ":" + strconv.Quote(shown(e.Value)) + " cannot be used: " + e.Reason
}

// shown is a value made safe and short for a message.
func shown(v string) string { return safetext.Truncate(safetext.Line(v), 60) }

// Parse takes the filters out of a question. It returns the text that is
// left, which is what is searched for and what a model sees, and the filter.
//
// A filter is a field name, a colon, and a value: folder:projects/alpha,
// file:"notes/plan.md", kind:pdf, heading:"Release plan",
// section:"Pricing / Decision", after:2026-01-01, before:2026-02-01. The
// name is case-insensitive and is recognised at the start of the question or
// after whitespace, and only outside a quoted phrase, so "folder:notes" and a
// URL that holds a field name stay text. A value is a double-quoted string or
// a bare run of characters that ends at whitespace or at one of
// ,.;:!?)]}" followed by whitespace, the end, or a quote; punctuation
// inside a bare value is refused, so it is quoted. Inside a quoted value a
// backslash before a quote or a backslash writes that character itself, so a
// value can hold a quote; a backslash before anything else is a backslash,
// and a bare value has no escape. A filter and the whitespace after it are
// removed; every other character is left as written, and the text is
// trimmed. An unbalanced quote in the text is not a phrase, as in
// BuildMatch.
//
// Repeated folder, file, kind, heading, or section values are alternatives;
// the latest after and the earliest before are the bounds. kind:md is
// kind:markdown and kind:txt is kind:text, and the trailing slashes of a folder are dropped. A file is
// an exact path and is used as written. A section is a whole heading path,
// compared byte for byte, and the empty quoted value selects the text before
// a file's first heading. A date is the first instant of that local calendar
// date.
//
// err is a *FilterError for an unknown kind, a date that is not YYYY-MM-DD, an
// empty or unterminated value, a quoted value that ends inside an escape, too
// many values, an empty date range, and a question that holds filters and no
// word.
func Parse(question string) (text string, f index.Filter, err error) {
	var (
		b             strings.Builder
		after, before string // the bounds as typed, compared as dates
		found         bool
	)
	b.Grow(len(question))
	i := 0
	for i < len(question) {
		c := question[i]
		if c == '"' {
			// A phrase runs to the next quote. With no next quote, the
			// quote is text and the rest is not a phrase.
			if j := strings.IndexByte(question[i+1:], '"'); j >= 0 {
				end := i + 1 + j + 1
				b.WriteString(question[i:end])
				i = end
				continue
			}
			b.WriteByte(c)
			i++
			continue
		}
		if atWordStart(question, i) {
			if field, n := fieldAt(question[i:]); n > 0 {
				value, used, ferr := valueAt(field, question[i+n:])
				if ferr != nil {
					return "", index.Filter{}, ferr
				}
				if ferr := add(&f, &after, &before, field, value); ferr != nil {
					return "", index.Filter{}, ferr
				}
				found = true
				i += n + used
				// The whitespace after a filter goes with it.
				for i < len(question) {
					r, size := utf8.DecodeRuneInString(question[i:])
					if !unicode.IsSpace(r) {
						break
					}
					i += size
				}
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	text = strings.TrimSpace(b.String())
	if !found {
		return text, index.Filter{}, nil
	}
	if after != "" && before != "" && after > before {
		return "", index.Filter{}, &FilterError{Field: "range", Value: "after:" + after + " before:" + before,
			Reason: "the after date is later than the before date"}
	}
	if after != "" {
		f.After = dayStart(after)
	}
	if before != "" {
		f.Before = dayStart(before)
	}
	if len(words(text)) == 0 {
		return "", index.Filter{}, &FilterError{}
	}
	return text, f, nil
}

// atWordStart reports whether byte i of s begins the string or follows
// whitespace.
func atWordStart(s string, i int) bool {
	if i == 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return unicode.IsSpace(r)
}

// fieldAt returns the filter field s begins with and the length of its name
// and colon, or 0 when s does not begin with one.
func fieldAt(s string) (field string, n int) {
	for _, name := range filterFields {
		if len(s) > len(name) && s[len(name)] == ':' && strings.EqualFold(s[:len(name)], name) {
			return name, len(name) + 1
		}
	}
	return "", 0
}

// valueAt reads the value at the start of s, and returns it and the bytes it
// used, quotes included.
func valueAt(field, s string) (value string, used int, err error) {
	if strings.HasPrefix(s, `"`) {
		return quotedAt(field, s)
	}
	end := strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(valueEnd, r)
	})
	if end < 0 {
		return s, len(s), nil
	}
	// Punctuation ends a bare value only where the word ends too: at the end
	// of a sentence or a clause, as in "folder:notes, what". Punctuation
	// inside a word, as in folder:v1.2 or folder:.obsidian, would cut the
	// value short and search the wrong folder without a word of warning, so
	// it is refused and the value has to be quoted. A quote is not part of
	// this: it begins a phrase.
	rest := strings.TrimLeftFunc(s[end:], func(r rune) bool { return r != '"' && strings.ContainsRune(valueEnd, r) })
	if r, _ := utf8.DecodeRuneInString(rest); rest != "" && r != '"' && !unicode.IsSpace(r) {
		word := s
		if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
			word = s[:i]
		}
		return "", 0, &FilterError{Field: field, Value: word,
			Reason: "a value that holds punctuation must be quoted, as in " + field + `:"v1.2"`}
	}
	return s[:end], end, nil
}

// quotedAt reads the quoted value s begins with, and returns it and the
// bytes it used, both quotes included. A backslash before a quote or a
// backslash writes that character; before anything else it is a backslash,
// so a value written before there was an escape, such as "C:\notes" with one
// backslash, reads as it did. A value that ends before its closing quote is
// refused. The reason names the escape when one may be why: the text ends at
// a backslash, or a quote in it was escaped and so did not close the value.
func quotedAt(field, s string) (value string, used int, err error) {
	var b strings.Builder
	quoteEscaped := false
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			return b.String(), i + 1, nil
		case c == '\\' && i+1 == len(s):
			return "", 0, &FilterError{Field: field, Value: s[1:],
				Reason: `the quoted value ends inside an escape; write \\ for a backslash, and close the value with a quote`}
		case c == '\\' && (s[i+1] == '"' || s[i+1] == '\\'):
			i++
			b.WriteByte(s[i])
			quoteEscaped = quoteEscaped || s[i] == '"'
		default:
			b.WriteByte(c)
		}
	}
	reason := "the quoted value has no closing quote"
	if quoteEscaped {
		reason = `the quoted value ends inside an escape and has no closing quote: \" is a quote inside the value; write \\ for a backslash`
	}
	return "", 0, &FilterError{Field: field, Value: s[1:], Reason: reason}
}

// add puts one value into the filter. after and before keep the latest and
// the earliest date as typed; they are turned into instants once the whole
// question is read.
func add(f *index.Filter, after, before *string, field, value string) error {
	fail := func(reason string) error { return &FilterError{Field: field, Value: value, Reason: reason} }
	// A file is an exact path: it is not trimmed, and a name that is only
	// spaces is a name. A section is a whole heading path, and an empty
	// value is the text before a file's first heading. Every other value
	// needs something besides space.
	if field != FieldSection && (value == "" || (field != FieldFile && strings.TrimSpace(value) == "")) {
		return fail("the value is empty")
	}
	appendValue := func(list *[]string, v string) error {
		for _, have := range *list {
			if have == v {
				return nil
			}
		}
		if len(*list) == maxFilterValues {
			return fail(fmt.Sprintf("a question takes at most %d %s values", maxFilterValues, field))
		}
		*list = append(*list, v)
		return nil
	}
	switch field {
	case FieldFolder:
		// A stored path never ends in a slash, so every trailing one goes:
		// projects// is projects.
		v := strings.TrimRight(value, "/")
		if strings.TrimSpace(v) == "" {
			return fail("the value is empty")
		}
		return appendValue(&f.Folders, v)
	case FieldFile:
		return appendValue(&f.Files, value)
	case FieldKind:
		if kind, ok := kindOf(value); ok {
			return appendValue(&f.Kinds, kind)
		}
		return fail("the kind must be " + KindsText)
	case FieldHeading:
		return appendValue(&f.Headings, value)
	case FieldSection:
		// An empty value is the heading path of the text before a file's
		// first heading, and is kept as written.
		return appendValue(&f.Sections, value)
	case FieldAfter, FieldBefore:
		if !validDate(value) {
			return fail("the date must be written YYYY-MM-DD, as in 2026-01-31")
		}
		// The dates are YYYY-MM-DD, so they compare as strings.
		if field == FieldAfter && value > *after {
			*after = value
		}
		if field == FieldBefore && (*before == "" || value < *before) {
			*before = value
		}
		return nil
	}
	return fail("unknown filter")
}

// validDate reports whether v is a calendar date written YYYY-MM-DD.
func validDate(v string) bool {
	if len(v) != len(dateLayout) {
		return false
	}
	for i := 0; i < len(v); i++ {
		if i == 4 || i == 7 {
			if v[i] != '-' {
				return false
			}
		} else if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	_, err := time.Parse(dateLayout, v)
	return err == nil
}

// dayStart is the first instant whose local date is the date v, which
// validDate accepted, or a later date when v never began in the local zone.
// Where local midnight does not exist, because a daylight-saving change
// skips it, that is the first instant after the gap; time.Date would give an
// instant of the day before. Where the whole date does not exist, as when
// Samoa skipped 2011-12-30, it is the first instant of the next date there
// is, so after:2011-12-30 keeps the files of 2011-12-31.
func dayStart(v string) time.Time {
	d, _ := time.Parse(dateLayout, v)
	return firstInstant(d.Year(), d.Month(), d.Day(), time.Local)
}

func firstInstant(y int, m time.Month, d int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	target := y*10000 + int(m)*100 + d
	dateOf := func(sec int64) int {
		yy, mm, dd := time.Unix(sec, 0).In(loc).Date()
		return yy*10000 + int(mm)*100 + dd
	}
	// Midnight is within a few hours of what time.Date returns, or a day
	// further when a zone skips a date; a zone changes at whole seconds.
	// Widen the window until it holds the change of date, then search its
	// seconds for the first one at or after the date.
	lo, hi := t.Add(-3*time.Hour).Unix(), t.Add(3*time.Hour).Unix()
	for i := 0; i < 3 && dateOf(lo) >= target; i++ {
		lo -= 24 * 3600
	}
	for i := 0; i < 3 && dateOf(hi) < target; i++ {
		hi += 24 * 3600
	}
	if dateOf(lo) >= target || dateOf(hi) < target {
		return t
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		if dateOf(mid) >= target {
			hi = mid
		} else {
			lo = mid
		}
	}
	return time.Unix(hi, 0).In(loc)
}

// FilterDate is a date bound of a filter as YYYY-MM-DD in local time, and ""
// for no bound.
func FilterDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(time.Local).Format(dateLayout)
}

// KindsText names the values a kind filter takes, as a message says them.
const KindsText = "markdown, md, pdf, text, txt, html, docx, or epub"

// filterKinds are the values a kind filter takes, in the order a message
// names them, each with the kind the index stores for it: md is markdown and
// txt is text. The parser and the list a client is shown both read this
// table, so they cannot drift.
var filterKinds = []struct{ value, kind string }{
	{"markdown", "markdown"}, {"md", "markdown"}, {"pdf", "pdf"}, {"text", "text"}, {"txt", "text"},
	{"html", "html"}, {"docx", "docx"}, {"epub", "epub"},
}

// filterFields are the filter fields, in the order they are documented.
var filterFields = []string{FieldFolder, FieldFile, FieldKind, FieldHeading, FieldSection, FieldAfter, FieldBefore}

// FilterFields are the names of the filters a question may carry.
func FilterFields() []string { return append([]string(nil), filterFields...) }

// FilterKinds are the values a kind filter accepts, as the parser reads
// them.
func FilterKinds() []string {
	out := make([]string, len(filterKinds))
	for i, k := range filterKinds {
		out[i] = k.value
	}
	return out
}

// KindOf is the file kind a kind filter value names, as the index stores it,
// and whether the value is one a kind filter accepts.
func KindOf(value string) (string, bool) { return kindOf(value) }

// kindOf is the file kind a kind filter value names, as the index stores
// it: md is markdown and txt is text. Case is ignored.
func kindOf(value string) (string, bool) {
	v := strings.ToLower(value)
	for _, k := range filterKinds {
		if k.value == v {
			return k.kind, true
		}
	}
	return "", false
}

// FilterText writes a filter in the syntax of a question, one field after
// another: folder:projects/alpha kind:markdown after:2026-01-01. A value that
// a bare value could not hold is quoted, and a quote or a backslash inside a
// quoted value is written with a backslash before it, so Parse reads the
// value back as it is. It is "" for an empty filter. The values come from the
// user or from the index: a caller escapes the text before showing it.
func FilterText(f index.Filter) string {
	var parts []string
	put := func(field string, values ...string) {
		for _, v := range values {
			if v == "" || strings.IndexFunc(v, func(r rune) bool {
				return unicode.IsSpace(r) || strings.ContainsRune(valueEnd, r)
			}) >= 0 {
				v = `"` + quoteEscaper.Replace(v) + `"`
			}
			parts = append(parts, field+":"+v)
		}
	}
	put(FieldFolder, f.Folders...)
	put(FieldFile, f.Files...)
	put(FieldKind, f.Kinds...)
	put(FieldHeading, f.Headings...)
	put(FieldSection, f.Sections...)
	if d := FilterDate(f.After); d != "" {
		put(FieldAfter, d)
	}
	if d := FilterDate(f.Before); d != "" {
		put(FieldBefore, d)
	}
	return strings.Join(parts, " ")
}

// quoteEscaper writes the two characters a quoted value escapes.
var quoteEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// CleanQuestion is the text of a question without its filters, for a
// question whose filters are not applied: an earlier question in a
// conversation. A question that does not parse is returned as it is.
func CleanQuestion(question string) string {
	text, _, err := Parse(question)
	if err != nil {
		return question
	}
	return text
}
