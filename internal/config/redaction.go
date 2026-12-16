package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"idxr/internal/redact"
)

// Redaction holds the settings of the scan that replaces secret values in
// the passages sent to a chat model that is not on this machine. Like tui it
// is absent by default, is only set by editing the file, and is kept by
// every command that writes the file.
type Redaction struct {
	// Allow is redaction.allow: regular expressions for values that are safe
	// to send. A value the scan would replace is left as it is when one of
	// them matches the whole of it. It is written as a list even when empty.
	Allow []string `json:"allow"`
}

// UnmarshalJSON reads the section strictly, so that a wrong shape is refused
// by a message that names redaction.allow and not by the decoder's own,
// which names a Go type. No message holds a value from the file: an entry
// is named by its position.
//
// A null allow is no list, like an absent one. A key this build does not
// know is left alone, as in every other section.
func (r *Redaction) UnmarshalJSON(data []byte) error {
	var section map[string]json.RawMessage
	if !isJSON(data, '{') || json.Unmarshal(data, &section) != nil {
		return errors.New("redaction is not an object; it holds the list redaction.allow")
	}
	r.Allow = nil
	// The key is found whatever its letter case, as the decoder finds every
	// other key of the file; the key as this build writes it comes first.
	raw, ok := section["allow"]
	if !ok {
		for name, value := range section {
			if strings.EqualFold(name, "allow") {
				raw, ok = value, true
				break
			}
		}
	}
	if !ok || isJSON(raw, 'n') {
		return nil
	}
	var entries []json.RawMessage
	if !isJSON(raw, '[') || json.Unmarshal(raw, &entries) != nil {
		return errors.New("redaction.allow is not a list of regular expressions")
	}
	r.Allow = make([]string, len(entries))
	for i, e := range entries {
		if !isJSON(e, '"') || json.Unmarshal(e, &r.Allow[i]) != nil {
			return fmt.Errorf("redaction.allow entry %d is not a string", i+1)
		}
	}
	return nil
}

// isJSON reports whether the JSON value in data starts with first: '{' for
// an object, '[' for a list, '"' for a string, 'n' for null.
func isJSON(data []byte, first byte) bool {
	data = bytes.TrimLeft(data, " \t\r\n")
	return len(data) > 0 && data[0] == first
}

// normalize checks the allowlist: at most redact.MaxPatterns entries, each a
// regular expression of 1 to redact.MaxPatternBytes bytes. An error names
// redaction.allow and the position of the entry, and never quotes it: a
// pattern is written by someone who knows what their keys look like.
func (r *Redaction) normalize() error {
	if r.Allow == nil {
		r.Allow = []string{} // written as [], not as null
	}
	if len(r.Allow) > redact.MaxPatterns {
		return fmt.Errorf("redaction.allow holds %d patterns, and the most is %d", len(r.Allow), redact.MaxPatterns)
	}
	for i, p := range r.Allow {
		if err := redact.CheckPattern(p); err != nil {
			return fmt.Errorf("redaction.allow entry %d %w", i+1, err)
		}
	}
	return nil
}

// RedactionAllow is the effective redaction.allow: the patterns the file
// sets, and none when it sets no section.
func (c Config) RedactionAllow() []string {
	if c.Redaction == nil {
		return nil
	}
	return c.Redaction.Allow
}
