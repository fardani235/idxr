// Package redact finds secret values in text and replaces each with a fixed
// placeholder. It is used on the copies of passages that go into a prompt for
// a chat model that is not on this machine; nothing stored is changed.
//
// It finds common credential shapes and long high-entropy values. It is not a
// complete detector: an unusual secret can pass, and ordinary text that looks
// like a key can be replaced. Both are why the caller tells the reader how
// many values were replaced, and why an allowlist exists.
//
// The package is pure: no file, no network, no terminal. It never returns,
// logs, or quotes a value it matched, and an error about an allowlist
// pattern never quotes the pattern.
package redact

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"regexp/syntax"
	"sort"
	"strings"
)

// Placeholder is what replaces a secret value.
const Placeholder = "[redacted]"

// Limits on an allowlist. They bound what a configuration file can make the
// scanner compile and run.
const (
	// MaxPatterns is the most allowlist patterns a redactor takes.
	MaxPatterns = 100
	// MaxPatternBytes is the longest allowlist pattern.
	MaxPatternBytes = 256
)

// The high-entropy rule: a run of at least minRunBytes bytes of ASCII
// letters, digits, and the punctuation of standard and URL-safe base64
// (+ / = _ -) is a candidate when it holds a letter and a digit and its bytes
// carry at least minEntropyBits bits each, or when any minRunBytes bytes in a
// row inside it do. A random 32-character hexadecimal or base64 value
// passes, and so does one with padding or a name joined to it, which would
// otherwise lower the measure of the whole run below the floor; prose does
// not form such a run, and a short or repetitive one is left alone.
const (
	minRunBytes    = 32
	minEntropyBits = 3.0
)

// minEdgeBytes is the shortest piece of a value the edge rule takes; see
// edgeRuns.
const minEdgeBytes = 8

// The pieces of a private-key block. The label holds the kind of key, as in
// "RSA PRIVATE KEY" and "PGP PRIVATE KEY BLOCK".
var (
	pemBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----`)
	pemEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----`)
	// pemBody is what follows a BEGIN line and still reads as the body of
	// its block: lines of "Name: value" headers and base64 text, with real
	// line breaks or the escaped ones a JSON file writes, with space at
	// either end of a line and a quote mark before it; and, for a key
	// written on one line, pieces of base64 text with a space between,
	// including a last piece shorter than the other pieces. It is matched
	// at the start of the text it is given.
	pemBody = regexp.MustCompile(`\A(?:(?:\r?\n|\\r\\n|\\n)[ \t>]*(?:[A-Za-z0-9-]+:[^\n\\]*|[A-Za-z0-9+/=]+[ \t]*)?| [A-Za-z0-9+/=]{16,})*(?: [A-Za-z0-9+/=]{1,15})?`)
	// pemTail is the end of a block whose BEGIN line is missing: the lines
	// of base64 text that lead to the END line, with the same line breaks.
	// The last line of a key is short, so the high-entropy rule alone would
	// leave it.
	pemTail = regexp.MustCompile(`(?:[A-Za-z0-9+/=]+[ \t]*(?:\r?\n|\\r\\n|\\n)[ \t>]*)+-----END [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----`)
)

// privateKeys are the candidates of the private-key rule. A block is the
// text from its BEGIN line through the next END line. A block whose END line
// is missing, because the passage was cut inside it, is taken through the
// lines that still read as its body; one whose BEGIN line is missing is the
// base64 lines that lead to its END line.
//
// The BEGIN and END lines are found once each and paired in one pass, and
// the body of a block without an END line is looked for only up to the next
// BEGIN line, so the work grows with the text: one expression for the whole
// block would look for an END line again from every BEGIN line that has
// none.
func privateKeys(text string) []span {
	if !strings.Contains(text, "PRIVATE KEY") {
		return nil
	}
	var out []span
	ends := pemEnd.FindAllStringIndex(text, -1)
	begins := pemBegin.FindAllStringIndex(text, -1)
	next := 0
	for i, b := range begins {
		for next < len(ends) && ends[next][0] < b[1] {
			next++
		}
		if next < len(ends) {
			out = append(out, span{b[0], ends[next][1]})
			continue
		}
		limit := len(text)
		if i+1 < len(begins) {
			limit = begins[i+1][0]
		}
		body := pemBody.FindStringIndex(text[b[1]:limit])
		out = append(out, span{b[0], b[1] + body[1]})
	}
	for _, m := range pemTail.FindAllStringIndex(text, -1) {
		out = append(out, span{m[0], m[1]})
	}
	return out
}

// before is what comes before a prefixed token: the start of the text, or a
// byte that is not a letter or a digit. An underscore and a dash count, so a
// token joined to a name, as in id_AKIA…, is still found, and the sk- inside
// "risk-" is not.
const before = `(?:^|[^A-Za-z0-9])`

// shapes are the known credential shapes. The first group of each is the
// candidate. Every class in them is ASCII, so a candidate starts and ends on
// an ASCII byte and a replacement never splits a character of another
// script.
var shapes = []*regexp.Regexp{
	// A JSON Web Token: a header that is base64 of a JSON object, then two to
	// four more segments (a signed token has three in all, an encrypted one
	// five). A segment can be empty, as the key of a directly encrypted
	// token is.
	regexp.MustCompile(before + `(eyJ[A-Za-z0-9_-]{5,}(?:\.[A-Za-z0-9_-]*){2,4})`),
	// An AWS access key ID, long-term or temporary.
	regexp.MustCompile(before + `((?:AKIA|ASIA)[A-Z0-9]{16,})`),
	// GitHub tokens: personal, OAuth, user, server, refresh, and fine-grained.
	regexp.MustCompile(before + `(gh[pousr]_[A-Za-z0-9]{36,})`),
	regexp.MustCompile(before + `(github_pat_[A-Za-z0-9_]{22,})`),
	// Slack tokens, and the incoming-webhook address, which is one.
	regexp.MustCompile(before + `(xox[abeoprs]-[A-Za-z0-9-]{10,})`),
	regexp.MustCompile(before + `(xapp-[0-9]+-[A-Za-z0-9-]{10,})`),
	regexp.MustCompile(before + `(https://hooks\.slack\.com/services/[A-Za-z0-9_/+-]{20,})`),
	// A Google API key.
	regexp.MustCompile(before + `(AIza[A-Za-z0-9_-]{35,})`),
	// Stripe live secret and restricted keys.
	regexp.MustCompile(before + `([sr]k_live_[A-Za-z0-9]{16,})`),
	// The sk- keys several model APIs issue.
	regexp.MustCompile(before + `(sk-[A-Za-z0-9_-]{20,})`),
	// The credential of an Authorization header, as a header line, a shell
	// argument, or a JSON member, quoted or not, with the quote escaped or
	// not: the value after the Bearer or Basic scheme, not the header name
	// or the scheme. The value runs to the next space or quote, whatever it
	// holds, so no end of it is left behind. It starts with a character a
	// credential can start with, so a placeholder such as <token> or $TOKEN
	// is not one, and it has eight bytes or more: a shorter one is a word in
	// a sentence about the header far more often than a credential.
	regexp.MustCompile(`(?i)` + before + `authorization\\?["']?[ \t]*[:=][ \t\r\n]*\\?["']?(?:bearer|basic)(?:[ \t]+|%20)\\?["']?` +
		`([A-Za-z0-9._~+/=-](?:[^\s"'\\]|\\[^"']){7,})`),
}

// Redactor replaces secret values. The zero value and a nil one have no
// allowlist and are usable. It is safe for concurrent use.
type Redactor struct {
	// allow holds the allowlist, each pattern compiled to match a whole
	// candidate.
	allow []*regexp.Regexp
}

// CheckPattern says what is wrong with one allowlist pattern, or nil. The
// text of the error is fixed: it names the fault and never the pattern.
func CheckPattern(pattern string) error {
	_, err := compile(pattern)
	return err
}

// compile checks one allowlist pattern and compiles it as an expression for
// a whole candidate. The pattern is wrapped rather than matched and measured,
// because Go's leftmost-first matching would stop a|aa at the first
// alternative and call a whole match of "aa" a partial one.
func compile(pattern string) (*regexp.Regexp, error) {
	switch {
	case pattern == "":
		return nil, errors.New("is empty")
	case len(pattern) > MaxPatternBytes:
		return nil, fmt.Errorf("is longer than %d bytes", MaxPatternBytes)
	}
	// The pattern is parsed on its own, and the wrapper goes around what the
	// parser read, not around the text: a pattern that only parses inside
	// the wrapper is refused, and one whose text would swallow the wrapper,
	// as an unclosed \Q does, is wrapped all the same.
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, patternError(err)
	}
	re, err := regexp.Compile(`\A(?:` + parsed.String() + `)\z`)
	if err != nil {
		return nil, patternError(err)
	}
	return re, nil
}

// patternError is a compile failure without the pattern in it: the regexp
// package quotes the expression in its message, and only its fixed code is
// kept.
func patternError(err error) error {
	var se *syntax.Error
	if errors.As(err, &se) {
		return fmt.Errorf("is not a valid regular expression: %s", se.Code)
	}
	return errors.New("is not a valid regular expression")
}

// New returns a redactor whose allowlist is the given patterns. A candidate
// that one of them matches as a whole is left as it is. An invalid pattern,
// or more than MaxPatterns of them, is an error that quotes no pattern.
func New(allow []string) (*Redactor, error) {
	if len(allow) > MaxPatterns {
		return nil, fmt.Errorf("the allowlist holds more than %d patterns", MaxPatterns)
	}
	r := &Redactor{allow: make([]*regexp.Regexp, 0, len(allow))}
	for i, p := range allow {
		re, err := compile(p)
		if err != nil {
			return nil, fmt.Errorf("allowlist pattern %d %w", i+1, err)
		}
		r.allow = append(r.allow, re)
	}
	return r, nil
}

// Redact returns text with each secret value replaced by Placeholder, and
// how many were replaced. The text is returned as it is when nothing is.
func (r *Redactor) Redact(text string) (out string, replaced int) {
	out, marks := r.RedactMarked(text)
	return out, len(marks)
}

// RedactMarked is Redact that also says where the placeholders are: marks
// holds the byte offset in out of each one, in order. A caller that cuts out
// uses them to count the replacements that are still in what it kept, which
// counting the placeholder text cannot do: a passage can hold that text
// already.
func (r *Redactor) RedactMarked(text string) (out string, marks []int) {
	return r.replace(text, false)
}

// RedactPassage is RedactMarked for the text of a passage, which can begin
// or end in the middle of a value: the file was cut into passages by length,
// and a passage is scanned on its own. It also replaces the piece of a value
// at either end of the text; see edgeRuns. A heading is not cut, and is not
// scanned this way.
func (r *Redactor) RedactPassage(text string) (out string, marks []int) {
	return r.replace(text, true)
}

func (r *Redactor) replace(text string, edges bool) (out string, marks []int) {
	spans := r.spans(text, edges)
	if len(spans) == 0 {
		return text, nil
	}
	var b strings.Builder
	b.Grow(len(text))
	marks = make([]int, 0, len(spans))
	last := 0
	for _, s := range spans {
		b.WriteString(text[last:s.start])
		marks = append(marks, b.Len())
		b.WriteString(Placeholder)
		last = s.end
	}
	b.WriteString(text[last:])
	return b.String(), marks
}

// span is the byte range [start, end) of a candidate.
type span struct{ start, end int }

// spans are the ranges of text to replace: the candidates of every rule,
// made non-overlapping, without the ones the allowlist keeps. edges adds the
// candidates of the edge rule.
func (r *Redactor) spans(text string, edges bool) []span {
	if len(text) < minEdgeBytes {
		return nil // shorter than any candidate
	}
	var found []span
	for _, re := range shapes {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			// A dot that ends a sentence is not part of a token, but it is
			// trimmed only when the shorter text is still a complete
			// candidate of the same shape: a value of dots, or one that
			// would fall below the rule's minimum length, is replaced whole
			// instead of leaving an end behind.
			start, end := m[2], m[3]
			for end > start && text[end-1] == '.' && wholeMatch(re, text[start:end-1]) {
				end--
			}
			found = append(found, span{start, end})
		}
	}
	found = append(found, privateKeys(text)...)
	found = append(found, entropyRuns(text)...)
	if edges {
		found = append(found, edgeRuns(text)...)
	}
	if len(found) == 0 {
		return nil
	}
	// The earliest start comes first, and of two that start together the
	// longest. A candidate that overlaps the one before it is not a second
	// replacement; when it reaches past that one, the span grows to hold it,
	// so no part of anything a rule found stays in the text. The result is
	// one span, replaced and counted once.
	sort.Slice(found, func(i, j int) bool {
		if found[i].start != found[j].start {
			return found[i].start < found[j].start
		}
		return found[i].end > found[j].end
	})
	merged := found[:0]
	for _, c := range found {
		if n := len(merged); n > 0 && c.start < merged[n-1].end {
			merged[n-1].end = max(merged[n-1].end, c.end)
			continue
		}
		merged = append(merged, c)
	}
	if r == nil || len(r.allow) == 0 {
		return merged
	}
	// The allowlist is asked last, about the spans as they would be replaced.
	kept := merged[:0]
	for _, s := range merged {
		if !r.allowed(text[s.start:s.end]) {
			kept = append(kept, s)
		}
	}
	return kept
}

// wholeMatch reports whether a shape's expression matches all of s as its
// candidate.
func wholeMatch(re *regexp.Regexp, s string) bool {
	m := re.FindStringSubmatchIndex(s)
	return m != nil && m[0] == 0 && m[1] == len(s) && m[2] == 0 && m[3] == len(s)
}

// allowed reports whether an allowlist pattern matches the whole candidate.
func (r *Redactor) allowed(candidate string) bool {
	for _, re := range r.allow {
		if re.MatchString(candidate) {
			return true
		}
	}
	return false
}

// entropyRuns are the candidates of the high-entropy rule: each complete run
// that passes it.
func entropyRuns(text string) []span {
	var out []span
	for i := 0; i < len(text); {
		if !runByte(text[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(text) && runByte(text[j]) {
			j++
		}
		if j-i >= minRunBytes && highEntropy(text[i:j]) {
			out = append(out, span{i, j})
		}
		i = j
	}
	return out
}

// runByte reports whether c can be part of a high-entropy run.
func runByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return c == '+' || c == '/' || c == '=' || c == '_' || c == '-'
}

// edgeRuns are the candidates of the edge rule: the piece of a value that
// the start or the end of a passage cut off. Such a piece no longer has the
// shape or the length of a secret, and the rest of it is in the passage
// before or after, where it is replaced; without this rule the piece would
// be sent.
//
// A piece is the run of letters, digits, base64 punctuation, and dots that
// touches the first or the last byte of the text, when it is minEdgeBytes
// long or more and holds a letter and a digit. A text that begins or ends
// with space, a line break, or a full stop has no piece there, which is how
// a passage that ends where its text ends reads. The rule cannot tell a cut
// value from an identifier that happens to end a passage, and replaces
// both; a piece shorter than minEdgeBytes is left.
func edgeRuns(text string) []span {
	edge := func(c byte) bool { return runByte(c) || c == '.' }
	mixed := func(s string) bool {
		letter, digit := false, false
		for i := 0; i < len(s); i++ {
			switch c := s[i]; {
			case c >= '0' && c <= '9':
				digit = true
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
				letter = true
			}
		}
		return letter && digit
	}
	var out []span
	n := len(text)
	if n == 0 {
		return nil
	}
	if text[0] != '.' {
		j := 0
		for j < n && edge(text[j]) {
			j++
		}
		if j >= minEdgeBytes && mixed(text[:j]) {
			out = append(out, span{0, j})
		}
	}
	if text[n-1] != '.' {
		i := n
		for i > 0 && edge(text[i-1]) {
			i--
		}
		if n-i >= minEdgeBytes && i > 0 && mixed(text[i:]) {
			out = append(out, span{i, n})
		}
	}
	return out
}

// windowBits[c] is c*log2(c), the term a byte value seen c times adds to
// the entropy sum of a window.
var windowBits = func() (t [minRunBytes + 1]float64) {
	for c := 2; c <= minRunBytes; c++ {
		t[c] = float64(c) * math.Log2(float64(c))
	}
	return t
}()

// highEntropy reports whether a run is a candidate: it holds a letter and a
// digit and carries at least minEntropyBits bits per byte, as a whole or in
// some minRunBytes bytes in a row.
func highEntropy(run string) bool {
	if wholeEntropy(run) {
		return true
	}
	if len(run) <= minRunBytes {
		return false
	}
	// A window of minRunBytes bytes moves over the run. Its entropy is
	// log2(W) - (1/W) * sum of c*log2(c) over the counts c of its bytes; the
	// sum changes by two table entries for each byte that enters or leaves.
	const w = minRunBytes
	var counts [256]int
	letters, digits := 0, 0
	sum := 0.0
	kind := func(c byte) (letter, digit int) {
		switch {
		case c >= '0' && c <= '9':
			return 0, 1
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			return 1, 0
		}
		return 0, 0
	}
	floor := (math.Log2(w) - minEntropyBits) * w
	for i := 0; i < len(run); i++ {
		// The byte that leaves goes first, so a count never passes w.
		if i >= w {
			c := run[i-w]
			sum += windowBits[counts[c]-1] - windowBits[counts[c]]
			counts[c]--
			l, d := kind(c)
			letters, digits = letters-l, digits-d
		}
		c := run[i]
		sum += windowBits[counts[c]+1] - windowBits[counts[c]]
		counts[c]++
		l, d := kind(c)
		letters, digits = letters+l, digits+d
		// The sum is compared with a hair of slack: it is built up from
		// differences, and a window exactly at the floor must still pass.
		if i >= w-1 && letters > 0 && digits > 0 && sum <= floor+1e-9 {
			return true
		}
	}
	return false
}

// wholeEntropy reports whether a run holds a letter and a digit and carries
// at least minEntropyBits bits per byte.
func wholeEntropy(run string) bool {
	var counts [256]int
	letter, digit := false, false
	for i := 0; i < len(run); i++ {
		c := run[i]
		counts[c]++
		switch {
		case c >= '0' && c <= '9':
			digit = true
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			letter = true
		}
	}
	if !letter || !digit {
		return false
	}
	n := float64(len(run))
	bits := 0.0
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			bits -= p * math.Log2(p)
		}
	}
	return bits >= minEntropyBits
}
