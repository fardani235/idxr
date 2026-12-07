// Package search retrieves chunks for a question: keyword search through the
// full-text index, optional meaning-based search through stored vectors, and
// a merge of the two.
package search

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"idxr/internal/tokenizer"
)

// Limits on what one question can turn into.
const (
	maxTerms    = 48
	maxTermLen  = 64
	maxQueryLen = 4096
)

// stopwords are English question words that say nothing about the subject.
// They are dropped from unquoted input so a question outside the corpus does
// not match every note that contains "the". A quoted phrase is never
// filtered. They are used with the English tokenizer only: in another
// language "air" or "into" may be the word that was asked about.
var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a about after all also am an and any are as at be been but by can could
		did do does for from had has have he her his how i if in into is it its me my no not of on or our
		she should so some than that the their them then there these they this to us was we were what when
		where which who whom why will with would you your`) {
		stopwords[w] = true
	}
}

// BuildMatch turns a question into an FTS5 MATCH expression for an index
// built with the tokenizer t. The tokenizer is the one the index records,
// not the one the configuration asks for: the expression has to fit the
// table that exists.
//
// Text inside double quotes is a phrase: its words must appear together and
// in order. Every other word is a term. Units are joined with OR and ranked
// by BM25, so a chunk that holds more of the question ranks higher and a
// natural-language question does not need every word to match.
//
// Every unit is emitted as an FTS5 string literal with embedded quotes
// doubled. Nothing the user types is interpreted as query syntax: operators
// such as AND, NOT, NEAR, a column filter, or a prefix star arrive as plain
// words. ok is false when the question has no searchable word.
//
// The tokenizer decides two things and nothing else:
//
//   - english drops the English stop words from unquoted input, unless the
//     question holds nothing else;
//   - unicode and trigram keep every word;
//   - trigram keeps a quoted part as written, punctuation included, so an
//     exact identifier or part number can be searched; unquoted input is
//     still split into words at punctuation;
//   - trigram leaves out a term or a phrase shorter than three characters,
//     which a trigram index cannot match. It is left out when it is added,
//     before duplicates are removed and before the term limit applies, so
//     short words never use up the limit and hide a longer word after them.
//     A question of nothing but such words has no searchable word.
//
// A value of t that is not a tokenizer has no rules, so it has no
// expression: ok is false.
func BuildMatch(question string, t tokenizer.Type) (match string, ok bool) {
	if !t.Valid() {
		return "", false
	}
	if len(question) > maxQueryLen {
		question = question[:maxQueryLen]
		for !utf8.ValidString(question) && len(question) > 0 {
			question = question[:len(question)-1]
		}
	}
	if !utf8.ValidString(question) {
		// A question can arrive as arbitrary bytes. An invalid byte is a
		// separator, as punctuation is, so no unit carries one into FTS5.
		question = strings.ToValidUTF8(question, " ")
	}
	var phrases, terms, dropped []string
	seen := map[string]bool{}
	add := func(list *[]string, unit string) {
		if t == tokenizer.Trigram && utf8.RuneCountInString(unit) < tokenizer.MinTrigramRunes {
			return
		}
		key := strings.ToLower(unit)
		if !seen[key] {
			seen[key] = true
			*list = append(*list, unit)
		}
	}
	parts := strings.Split(question, `"`)
	for i, part := range parts {
		quoted := i%2 == 1 && i < len(parts)-1 // an unbalanced quote is not a phrase
		if quoted && t == tokenizer.Trigram {
			// A trigram index holds punctuation as characters, so a quoted
			// part is kept as written: "v1.2.3" and "pkg/module.Run" match
			// exactly. Runs of whitespace are folded to one space.
			add(&phrases, phraseText(part))
			continue
		}
		ws := words(part)
		if len(ws) == 0 {
			continue
		}
		if quoted {
			add(&phrases, strings.Join(ws, " "))
			continue
		}
		for _, w := range ws {
			if t == tokenizer.English && stopwords[strings.ToLower(w)] {
				dropped = append(dropped, w)
				continue
			}
			add(&terms, w)
		}
	}
	if len(phrases) == 0 && len(terms) == 0 {
		// Only stop words were given; search for them instead of nothing.
		for _, w := range dropped {
			add(&terms, w)
		}
	}
	units := append(phrases, terms...)
	if len(units) == 0 {
		return "", false
	}
	if len(units) > maxTerms {
		units = units[:maxTerms]
	}
	quotedUnits := make([]string, len(units))
	for i, u := range units {
		quotedUnits[i] = `"` + strings.ReplaceAll(u, `"`, `""`) + `"`
	}
	return strings.Join(quotedUnits, " OR "), true
}

// words splits text into runs of letters, digits, and marks, the units the
// unicode61 tokenizer indexes. Punctuation splits a word for english and
// unicode, and for an unquoted part of a question under trigram. An unbroken
// run of characters is one unit, so text written without spaces, such as
// Chinese or Japanese, is one term per run.
func words(text string) []string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
	out := fields[:0]
	for _, f := range fields {
		if utf8.RuneCountInString(f) > maxTermLen {
			f = string([]rune(f)[:maxTermLen])
		}
		out = append(out, f)
	}
	return out
}

// phraseText is a quoted part of a question as written, with control
// characters and runs of whitespace folded to one space. A trigram index
// holds punctuation as characters, so the punctuation is kept: an exact
// identifier or part number can be searched. A control character, a NUL in
// particular, would end an FTS5 string, so it is a separator.
func phraseText(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	return strings.Join(strings.Fields(text), " ")
}
