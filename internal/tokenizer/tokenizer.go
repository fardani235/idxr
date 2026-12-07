// Package tokenizer names the tokenizers the keyword index can be built
// with, and the SQLite clause of each.
//
// The value is a setting, and it is also read back from the index file. Both
// are text from outside the program, so nothing here builds SQL from it: Parse
// accepts only the three canonical names, and SQL returns a constant chosen
// from the type.
package tokenizer

import (
	"fmt"
	"strconv"
	"unicode/utf8"
)

// Type is a keyword tokenizer. The zero value is not a tokenizer: Valid
// rejects it and Parse never returns it.
type Type string

const (
	// English is the Porter stemmer over unicode61, with diacritics removed.
	// It is the default, and what every index written before the setting
	// existed was built with.
	English Type = "english"
	// Unicode is unicode61 with diacritics removed and no stemming, for a
	// language whose words an English stemmer should not touch.
	Unicode Type = "unicode"
	// Trigram matches substrings of three characters or more. It ignores
	// case and keeps diacritics.
	Trigram Type = "trigram"
)

// Default is the tokenizer used when none is chosen.
const Default = English

// MinTrigramRunes is the shortest text the trigram tokenizer can match.
const MinTrigramRunes = 3

// The clauses, as written inside tokenize='...'. They are constants, hold no
// quote, and are never built from a setting.
const (
	englishSQL = "porter unicode61 remove_diacritics 2"
	unicodeSQL = "unicode61 remove_diacritics 2"
	trigramSQL = "trigram case_sensitive 0"
)

// All returns the tokenizers in the order they are documented.
func All() []Type { return []Type{English, Unicode, Trigram} }

// Names is the list of names for a message: "english, unicode, trigram".
const Names = "english, unicode, trigram"

// Parse reads a tokenizer name. Only the canonical lower-case names are
// accepted: no surrounding space, no other case, and not the empty string.
// The error quotes the value, shortened and escaped, so text from a file
// cannot write to a terminal through it.
func Parse(s string) (Type, error) {
	switch t := Type(s); t {
	case English, Unicode, Trigram:
		return t, nil
	}
	return "", fmt.Errorf("%s is not one of %s", quote(s), Names)
}

// quote shortens and escapes a rejected value for a message.
func quote(s string) string {
	const most = 40
	if len(s) > most {
		s = s[:most]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		return strconv.QuoteToASCII(s) + "..."
	}
	return strconv.QuoteToASCII(s)
}

// String is the canonical name, as written in the configuration and recorded
// in the index.
func (t Type) String() string { return string(t) }

// Valid reports whether t is one of the three tokenizers.
func (t Type) Valid() bool {
	switch t {
	case English, Unicode, Trigram:
		return true
	}
	return false
}

// SQL is the text inside tokenize='...' for t. It is "" for a value that is
// not a tokenizer, so such a value can never become part of a table
// definition; callers check Valid first.
func (t Type) SQL() string {
	switch t {
	case English:
		return englishSQL
	case Unicode:
		return unicodeSQL
	case Trigram:
		return trigramSQL
	}
	return ""
}
