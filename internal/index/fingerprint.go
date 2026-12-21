package index

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"idxr/internal/chunk"
)

// The duplicate-file rules. They are constants, not settings, like the
// section and file caps of a search: a file is sketched with them when it is
// indexed, and a search compares sketches with them.
const (
	// ShingleTokens is the number of consecutive tokens in one shingle.
	ShingleTokens = 5
	// MinSketchTokens is the fewest words a file needs to be sketched. In a
	// script written without spaces each letter is a token and counts as
	// half a word, so the minimum is about as much text in any script. A
	// shorter file has no sketch and is never grouped, so short notes and
	// headings cannot match one another.
	MinSketchTokens = 100
	// SketchHashes is the number of hash functions, and so of minimums, in a
	// sketch.
	SketchHashes = 128
	// DuplicateMatches is the fewest equal minimums out of SketchHashes for
	// two files to be near-identical: an estimated Jaccard similarity of at
	// least 0.80 (0.80 × 128 = 102.4, rounded up).
	DuplicateMatches = 103
	// sketchVersion is stored with every sketch. A sketch of another version
	// was made with other rules and is treated as missing.
	sketchVersion = 1
)

// sketchBytes is the size of a stored sketch: SketchHashes little-endian
// 64-bit minimums.
const sketchBytes = SketchHashes * 8

// fingerprintSchema is what schema version 6 adds: one bounded MinHash
// sketch of each indexed file's normalized text. A file without a row is not
// grouped. The row goes with the file through the cascade.
const fingerprintSchema = `
CREATE TABLE file_fingerprints(
  file_id INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  version INTEGER NOT NULL,
  tokens  INTEGER NOT NULL,
  sketch  BLOB NOT NULL
);
`

// Sketch is the MinHash sketch of one file's normalized text: the number of
// tokens the text holds and, for each of SketchHashes hash functions, the
// least hash over the file's shingles.
type Sketch struct {
	Tokens int
	Mins   [SketchHashes]uint64
}

// Matches is the number of hash functions on which a and b have the same
// minimum. Matches/SketchHashes estimates the Jaccard similarity of the two
// files' shingle sets.
func (a *Sketch) Matches(b *Sketch) int {
	n := 0
	for i := range a.Mins {
		if a.Mins[i] == b.Mins[i] {
			n++
		}
	}
	return n
}

// Similarity is the estimated Jaccard similarity of a and b, from 0 to 1.
func (a *Sketch) Similarity(b *Sketch) float64 {
	return float64(a.Matches(b)) / SketchHashes
}

// NearIdentical reports whether a and b estimate a Jaccard similarity of at
// least 0.80.
func (a *Sketch) NearIdentical(b *Sketch) bool { return a.Matches(b) >= DuplicateMatches }

// hashSeeds and hashMults define the SketchHashes hash functions: function
// i maps the hash h of a shingle to (h ^ hashSeeds[i]) * hashMults[i]. Both
// are a fixed splitmix64 sequence, so every build makes the same sketch of
// the same text, and every multiplier is odd, so each function is a
// bijection. h is already a full mix of the shingle, so one xor and one
// multiply give each function its own order of the shingles; that keeps a
// sketch at a few nanoseconds a token, where a full mix per function costs
// several times as much.
var hashSeeds, hashMults = func() (s, m [SketchHashes]uint64) {
	x := uint64(0x6964787264757073) // "idxrdups"
	for i := range s {
		x += 0x9e3779b97f4a7c15
		s[i] = mix64(x)
		x += 0x9e3779b97f4a7c15
		m[i] = mix64(x) | 1
	}
	return s, m
}()

// mix64 is the splitmix64 finalizer: a bijection on 64-bit values that
// spreads every input bit over the output.
func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

const (
	fnvOffset = 14695981039346656037
	fnvPrime  = 1099511628211
)

// Sketcher builds a sketch from a file's text, given in order and in pieces.
// The text is normalized with NFKC and folded to lower case; a token is a
// run of letters and digits, with the combining marks written on them, and
// everything else separates tokens. In a script written without spaces
// (Han, Hiragana, Katakana, Thai, Lao, Khmer) each letter is a token, with
// the marks written on it. A shingle is ShingleTokens consecutive
// tokens. Only the last ShingleTokens token hashes are held, so memory does
// not grow with the text.
//
// The zero value is ready to use.
type Sketcher struct {
	tokens int
	// halves is the length of the text in half words: 2 for a token of a
	// spaced script, 1 for a letter of a script written without spaces.
	halves   int
	unspaced bool                  // the token being read is a letter of such a script
	ring     [ShingleTokens]uint64 // the last token hashes, oldest at ring[tokens%ShingleTokens]
	tok      uint64                // the hash of the token being read
	inTok    bool
	mins     [SketchHashes]uint64
	init     bool
	// pending holds bytes of the last text that NFKC may still change with
	// the next text, so a sequence split across Write calls normalizes as a
	// whole.
	pending string
}

func (s *Sketcher) ensureInit() {
	if s.init {
		return
	}
	for i := range s.mins {
		s.mins[i] = ^uint64(0)
	}
	s.init = true
}

// Write adds text that directly follows what was written before: a token can
// continue across the join, and a character sequence split across the join
// still normalizes as one.
func (s *Sketcher) Write(text string) {
	s.ensureInit()
	if text == "" {
		return
	}
	src := []byte(s.pending + text)
	for len(src) > 0 {
		dst := make([]byte, len(src)+norm.MaxTransformChunkSize)
		nDst, nSrc, err := norm.NFKC.Transform(dst, src, false)
		if nDst > 0 {
			s.lex(string(dst[:nDst]))
		}
		src = src[nSrc:]
		switch {
		case err == nil:
			// Everything was complete and normalized.
		case errors.Is(err, transform.ErrShortSrc):
			// The remaining bytes can change when more text follows.
			s.pending = string(src)
			return
		case errors.Is(err, transform.ErrShortDst):
			if nDst == 0 && nSrc == 0 {
				s.pending = string(src)
				return
			}
		default:
			// Normalization should not fail; keep the search sound if it
			// does by taking the remainder as it is.
			s.pending = ""
			s.lex(string(src))
			return
		}
	}
	s.pending = ""
}

// lex reads text that is already normalized.
func (s *Sketcher) lex(text string) {
	s.ensureInit()
	var buf [utf8.UTFMax]byte
	for _, r := range text {
		switch {
		case unbroken(r):
			// A script written without spaces: each letter is a token,
			// or a long document would be a handful of tokens.
			s.breakToken()
			s.tok, s.inTok, s.unspaced = fnvOffset, true, true
			n := utf8.EncodeRune(buf[:], r)
			for _, b := range buf[:n] {
				s.tok = (s.tok ^ uint64(b)) * fnvPrime
			}
		case unicode.IsMark(r) && s.inTok:
			// A combining mark continues the token it is written on.
			n := utf8.EncodeRune(buf[:], unicode.ToLower(r))
			for _, b := range buf[:n] {
				s.tok = (s.tok ^ uint64(b)) * fnvPrime
			}
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if s.inTok && s.unspaced {
				// A letter of a script without spaces is its own token. A
				// following letter or digit from another script starts a
				// new token even when no space separates them.
				s.breakToken()
			}
			if !s.inTok {
				s.tok, s.inTok, s.unspaced = fnvOffset, true, false
			}
			n := utf8.EncodeRune(buf[:], unicode.ToLower(r))
			for _, b := range buf[:n] {
				s.tok = (s.tok ^ uint64(b)) * fnvPrime
			}
		default:
			s.breakToken()
		}
	}
}

// unbroken reports a letter of a script written without spaces between
// words.
func unbroken(r rune) bool {
	return r >= 0x0E00 && unicode.IsLetter(r) && (unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Thai, r) || unicode.Is(unicode.Lao, r) ||
		unicode.Is(unicode.Khmer, r))
}

// Break ends the token being read, if any: the next text starts a new token.
// It does not end the shingle, which runs across the break.
func (s *Sketcher) Break() {
	s.flushPending()
	s.breakToken()
}

// flushPending finishes normalization of the held tail with no text after it.
func (s *Sketcher) flushPending() {
	if s.pending == "" {
		return
	}
	text := s.pending
	s.pending = ""
	s.lex(norm.NFKC.String(text))
}

// breakToken ends the token being read without changing pending text.
func (s *Sketcher) breakToken() {
	if !s.inTok {
		return
	}
	s.inTok = false
	s.ring[s.tokens%ShingleTokens] = s.tok
	s.tokens++
	if s.unspaced {
		s.halves++
	} else {
		s.halves += 2
	}
	if s.tokens < ShingleTokens {
		return
	}
	// The shingle is the last ShingleTokens tokens, oldest first.
	h := uint64(ShingleTokens)
	for i := range ShingleTokens {
		h = mix64(h ^ s.ring[(s.tokens+i)%ShingleTokens])
	}
	for i := range s.mins {
		if v := (h ^ hashSeeds[i]) * hashMults[i]; v < s.mins[i] {
			s.mins[i] = v
		}
	}
}

// Sketch ends the text and returns its sketch. ok is false when the text has
// fewer than MinSketchTokens words, a letter of a script written without
// spaces counting as half a word: such a file is not sketched. A sketched
// text has at least MinSketchTokens tokens.
func (s *Sketcher) Sketch() (sk Sketch, ok bool) {
	s.flushPending()
	s.breakToken()
	if s.halves < 2*MinSketchTokens {
		return Sketch{Tokens: s.tokens}, false
	}
	return Sketch{Tokens: s.tokens, Mins: s.mins}, true
}

// passageJoiner feeds a file's passages, in order, to a Sketcher as one text:
// the overlap between adjacent passages is written once, and a passage that
// does not continue the one before starts a new token.
//
// A passage's character range is relative to its file for most kinds and to
// its page or chapter for a PDF or an EPUB, so a passage continues the one
// before only on the same page. A passage whose text is not as long as its
// range is written whole.
type passageJoiner struct {
	sk      Sketcher
	started bool
	page    int
	end     int // the end of the text written so far on page
}

func (j *passageJoiner) add(text string, page, charStart, charEnd int) {
	fills := utf8.RuneCountInString(text) == charEnd-charStart
	if j.started && page == j.page && charStart < j.end && charEnd > charStart && fills {
		if charEnd <= j.end {
			return // inside what was written
		}
		skip := j.end - charStart
		for i := range text {
			if skip == 0 {
				text = text[i:]
				break
			}
			skip--
		}
		j.sk.Write(text)
		j.end = charEnd
		return
	}
	if !j.started || page != j.page || charStart != j.end || !fills {
		j.sk.Break()
	}
	j.started, j.page, j.end = true, page, charEnd
	j.sk.Write(text)
}

// SketchText is the sketch of one text. ok is false for a text of fewer
// than MinSketchTokens tokens.
func SketchText(text string) (Sketch, bool) {
	var s Sketcher
	s.Write(text)
	return s.Sketch()
}

// sketchChunks is the sketch of a file's passages, in ordinal order.
func sketchChunks(chunks []chunk.Chunk) (Sketch, bool) {
	var j passageJoiner
	for _, c := range chunks {
		j.add(c.Text, c.Page, c.CharStart, c.CharEnd)
	}
	return j.sk.Sketch()
}

func encodeSketch(sk Sketch) []byte {
	b := make([]byte, sketchBytes)
	for i, m := range sk.Mins {
		binary.LittleEndian.PutUint64(b[i*8:], m)
	}
	return b
}

// decodeSketch reads a stored sketch. ok is false for a row this build did
// not write: another version, another size, or too few tokens.
func decodeSketch(version, tokens int64, blob []byte) (Sketch, bool) {
	if version != sketchVersion || len(blob) != sketchBytes || tokens < MinSketchTokens || tokens > int64(^uint(0)>>1) {
		return Sketch{}, false
	}
	sk := Sketch{Tokens: int(tokens)}
	for i := range sk.Mins {
		sk.Mins[i] = binary.LittleEndian.Uint64(blob[i*8:])
	}
	return sk, true
}

const insertFingerprintSQL = `INSERT INTO file_fingerprints(file_id, version, tokens, sketch) VALUES (?, ?, ?, ?)`

// writeFingerprint stores the sketch of a file's passages, made with
// sketchChunks, in the file's transaction. A file too short to sketch, ok
// false, gets no row.
func writeFingerprint(tx *sql.Tx, fileID int64, sk Sketch, ok bool) error {
	if !ok {
		return nil
	}
	_, err := tx.Exec(insertFingerprintSQL, fileID, sketchVersion, sk.Tokens, encodeSketch(sk))
	return err
}

// addFingerprints is the step to schema version 6. It creates the sketch
// table and fills it from the passages already stored: each file's passages
// are read in order and joined as an indexing run joins them. No file is
// read, no vector is touched, and nothing but the new table is written.
//
// One file is handled at a time, and its rows are read to the end before its
// sketch is written. What is held is one sketch and one passage at a time.
func addFingerprints(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, fingerprintSchema); err != nil {
		return err
	}
	files, err := queryIDs(ctx, tx, `SELECT DISTINCT file_id FROM chunks ORDER BY file_id`)
	if err != nil {
		return err
	}
	insert, err := tx.PrepareContext(ctx, insertFingerprintSQL)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, fileID := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		sk, ok, err := sketchStored(ctx, tx, fileID)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if _, err := insert.ExecContext(ctx, fileID, sketchVersion, sk.Tokens, encodeSketch(sk)); err != nil {
			return err
		}
	}
	return nil
}

// sketchStored is the sketch of the passages stored for one file.
func sketchStored(ctx context.Context, tx *sql.Tx, fileID int64) (Sketch, bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT text, page, char_start, char_end
		FROM chunks WHERE file_id = ? ORDER BY ordinal, id`, fileID)
	if err != nil {
		return Sketch{}, false, err
	}
	defer rows.Close()
	var j passageJoiner
	for rows.Next() {
		var (
			text               string
			page, cStart, cEnd int
		)
		if err := rows.Scan(&text, &page, &cStart, &cEnd); err != nil {
			return Sketch{}, false, err
		}
		j.add(text, page, cStart, cEnd)
	}
	if err := rows.Err(); err != nil {
		return Sketch{}, false, err
	}
	sk, ok := j.sk.Sketch()
	return sk, ok, nil
}

// maxSketchPaths bounds the paths named in one statement of FileSketches,
// below every SQLite limit on bound parameters.
const maxSketchPaths = 500

// FileSketches returns the stored sketches of the files at paths. A path
// without a usable sketch, because the file is short, is not indexed, or has
// a row this build did not write, is left out of the map; that is not an
// error. The paths are read in batches, so the work grows with the number of
// paths asked for and not with the corpus. It reads only, and works on an
// index opened read-only.
func (s *Store) FileSketches(ctx context.Context, paths []string) (map[string]Sketch, error) {
	out := make(map[string]Sketch, len(paths))
	seen := make(map[string]bool, len(paths))
	unique := make([]string, 0, len(paths))
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			unique = append(unique, p)
		}
	}
	for lo := 0; lo < len(unique); lo += maxSketchPaths {
		batch := unique[lo:min(lo+maxSketchPaths, len(unique))]
		if err := s.readSketches(ctx, batch, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) readSketches(ctx context.Context, paths []string, out map[string]Sketch) error {
	if len(paths) == 0 {
		return nil
	}
	args := make([]any, len(paths))
	for i, p := range paths {
		args[i] = p
	}
	marks := strings.Repeat(",?", len(paths))[1:]
	rows, err := s.db.QueryContext(ctx, `SELECT f.path, fp.version, fp.tokens, fp.sketch
		FROM files f JOIN file_fingerprints fp ON fp.file_id = f.id
		WHERE f.path IN (`+marks+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		// The values are scanned untyped: SQLite stores any type in any
		// column, and a row of the wrong types is one this build did not
		// write, so it is missing, not a failed search.
		var (
			path                  string
			version, tokens, blob any
		)
		if err := rows.Scan(&path, &version, &tokens, &blob); err != nil {
			return err
		}
		v, vok := version.(int64)
		t, tok := tokens.(int64)
		b, bok := blob.([]byte)
		if !vok || !tok || !bok {
			continue
		}
		if sk, ok := decodeSketch(v, t, b); ok {
			out[path] = sk
		}
	}
	return rows.Err()
}
