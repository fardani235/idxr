// Package question checks and cleans a question before it is searched for or
// sent to a model. The ask command, the local API, and the MCP server all
// clean a question here, so one text is accepted or refused the same way
// whichever of them received it.
package question

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"idxr/internal/safetext"
)

// MaxChars is the most characters a question may hold, counted after it is
// cleaned and the surrounding space is trimmed. The interactive input takes
// the same number.
const MaxChars = 2000

// ErrTooLong reports a question of more than MaxChars characters.
var ErrTooLong = fmt.Errorf("The question is longer than %d characters", MaxChars)

// ErrEmpty reports a question that holds nothing once it is cleaned.
var ErrEmpty = errors.New("The question is empty")

// ErrNotText reports a question that is not valid UTF-8.
var ErrNotText = errors.New("The question is not valid UTF-8 text")

// Clean checks a question and removes what is not text: control characters
// other than newline and tab, and invisible direction marks. The result is
// what is searched for, sent to the model, and echoed. It is 1 to MaxChars
// characters, or the error says why not.
func Clean(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrNotText
	}
	q := strings.TrimSpace(safetext.Display(raw))
	switch {
	case q == "":
		return "", ErrEmpty
	case utf8.RuneCountInString(q) > MaxChars:
		return "", ErrTooLong
	}
	return q, nil
}
