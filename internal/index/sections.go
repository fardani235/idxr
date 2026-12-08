package index

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"idxr/internal/chunk"
	"idxr/internal/vec"
)

// sectionSchema is what schema version 4 adds to an index of version 3: the
// table of sections and the column in which a passage names its section.
// baseSchema holds the same definitions for a new index.
//
// The index on the column is not here: it is created after the column is
// filled, so the fill does not maintain it row by row.
const sectionSchema = `
CREATE TABLE chunk_sections(
  id           INTEGER PRIMARY KEY,
  file_id      INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  ordinal      INTEGER NOT NULL,
  heading_path TEXT NOT NULL DEFAULT '',
  first_line   INTEGER NOT NULL DEFAULT 0,
  last_line    INTEGER NOT NULL DEFAULT 0,
  page         INTEGER NOT NULL DEFAULT 0,
  char_start   INTEGER NOT NULL,
  char_end     INTEGER NOT NULL
);
CREATE INDEX chunk_sections_file ON chunk_sections(file_id, ordinal);
ALTER TABLE chunks ADD COLUMN section_id INTEGER REFERENCES chunk_sections(id) ON DELETE CASCADE;
`

const sectionIndexSchema = `CREATE INDEX chunks_section ON chunks(section_id, ordinal);`

// section is one row of chunk_sections before it has an id: the union of the
// passages cut from one heading's text or one page.
type section struct {
	ordinal             int
	heading             string
	firstLine, lastLine int
	page                int
	charStart, charEnd  int
}

// start opens a section with its first passage.
func startSection(ordinal int, heading string, firstLine, lastLine, page, charStart, charEnd int) section {
	return section{ordinal: ordinal, heading: heading, firstLine: firstLine, lastLine: lastLine,
		page: page, charStart: charStart, charEnd: charEnd}
}

// add widens the section by one more of its passages.
func (s *section) add(firstLine, lastLine, charStart, charEnd int) {
	s.firstLine, s.lastLine = min(s.firstLine, firstLine), max(s.lastLine, lastLine)
	s.charStart, s.charEnd = min(s.charStart, charStart), max(s.charEnd, charEnd)
}

const insertSectionSQL = `INSERT INTO chunk_sections(file_id, ordinal, heading_path, first_line, last_line, page, char_start, char_end)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)`

func insertSection(ctx context.Context, stmt *sql.Stmt, fileID int64, s section) (int64, error) {
	res, err := stmt.ExecContext(ctx, fileID, s.ordinal, s.heading, s.firstLine, s.lastLine, s.page, s.charStart, s.charEnd)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// writeSections inserts the sections of one file's passages and returns, for
// each passage, the id of its section. The passages of a section are adjacent
// (see chunk.Chunk), so a new section starts where the number changes. A
// passage without a number names no section and gets a NULL.
func writeSections(tx *sql.Tx, fileID int64, chunks []chunk.Chunk) ([]sql.NullInt64, error) {
	ids := make([]sql.NullInt64, len(chunks))
	stmt, err := tx.Prepare(insertSectionSQL)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for i := 0; i < len(chunks); {
		c := chunks[i]
		if c.Section <= 0 {
			i++
			continue
		}
		sec := startSection(c.Section, c.HeadingPath, c.FirstLine, c.LastLine, c.Page, c.CharStart, c.CharEnd)
		j := i + 1
		for ; j < len(chunks) && chunks[j].Section == c.Section; j++ {
			sec.add(chunks[j].FirstLine, chunks[j].LastLine, chunks[j].CharStart, chunks[j].CharEnd)
		}
		id, err := insertSection(context.Background(), stmt, fileID, sec)
		if err != nil {
			return nil, err
		}
		for ; i < j; i++ {
			ids[i] = sql.NullInt64{Int64: id, Valid: true}
		}
	}
	return ids, nil
}

// addSections is the step to schema version 4. It creates the section table
// and the column, then fills both from the passages already stored: each
// file's passages are walked in order, and a new section starts where the
// heading path or the page changes. No file is read and no vector is touched.
//
// Two adjacent headings with the same path cannot be told apart from the
// passages alone and become one section; a file indexed by this build
// carries the exact sections from the chunker.
//
// One file is handled at a time, and a file's rows are read to the end before
// anything is written, so no statement changes a table another is reading.
// What is held for a file is two numbers per passage and one heading path per
// section.
func addSections(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, sectionSchema); err != nil {
		return err
	}
	files, err := queryIDs(ctx, tx, `SELECT DISTINCT file_id FROM chunks ORDER BY file_id`)
	if err != nil {
		return err
	}
	insert, err := tx.PrepareContext(ctx, insertSectionSQL)
	if err != nil {
		return err
	}
	defer insert.Close()
	assign, err := tx.PrepareContext(ctx, `UPDATE chunks SET section_id = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer assign.Close()

	var (
		sections []section
		chunkIDs []int64
		owner    []int32 // owner[i] is the index in sections of passage chunkIDs[i]
	)
	for _, fileID := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		sections, chunkIDs, owner = sections[:0], chunkIDs[:0], owner[:0]
		rows, err := tx.QueryContext(ctx, `SELECT id, heading_path, first_line, last_line, page, char_start, char_end
			FROM chunks WHERE file_id = ? ORDER BY ordinal, id`, fileID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var (
				id                              int64
				heading                         string
				first, last, page, cStart, cEnd int
			)
			if err := rows.Scan(&id, &heading, &first, &last, &page, &cStart, &cEnd); err != nil {
				rows.Close()
				return err
			}
			if n := len(sections); n > 0 && sections[n-1].heading == heading && sections[n-1].page == page {
				sections[n-1].add(first, last, cStart, cEnd)
			} else {
				// The number follows the chunker: the page for a PDF, and the
				// count of sections so far for Markdown.
				ordinal := n + 1
				if page > 0 {
					ordinal = page
				}
				sections = append(sections, startSection(ordinal, heading, first, last, page, cStart, cEnd))
			}
			chunkIDs = append(chunkIDs, id)
			owner = append(owner, int32(len(sections)-1))
		}
		err = rows.Err()
		if cerr := rows.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		// The passages come in section order, so each section is inserted
		// when its first passage is reached.
		var (
			current   int32 = -1
			sectionID int64
		)
		for i, id := range chunkIDs {
			if owner[i] != current {
				current = owner[i]
				if sectionID, err = insertSection(ctx, insert, fileID, sections[current]); err != nil {
					return err
				}
			}
			if _, err := assign.ExecContext(ctx, sectionID, id); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, sectionIndexSchema)
	return err
}

func queryIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SectionText rebuilds the text of a section from its passages: they are read
// in order, and each adds the text beyond what the ones before it already
// wrote, so the overlap between adjacent passages is counted once. The
// character ranges make the joins exact, and nothing is read from the corpus.
//
// At most maxRunes characters are returned. complete is true when text is the
// whole section. It is false, and text is what was read up to the cap, when
// the section is longer than maxRunes. It is also false, with no text, when
// there is nothing sound to return: no such section, a section without
// passages, or passages whose ranges do not join into the one run of text
// the section records, from its first character to its last. A caller uses
// the text only when complete is true.
//
// The read stops at the cap, so a section of thousands of passages costs no
// more than a short one.
func (s *Store) SectionText(ctx context.Context, id int64, maxRunes int) (text string, complete bool, err error) {
	return s.sectionText(ctx, id, maxRunes, "", "", false)
}

// SectionTextOf is SectionText for the section of a passage that was found
// at path under the section heading: a section that no longer belongs to
// that file, or no longer has that heading, has no text. A section id can be
// reused by an indexing run between a search and the read, and the text of
// another file must not stand in for a passage, least of all under a filter
// that the other file does not meet.
func (s *Store) SectionTextOf(ctx context.Context, id int64, path, heading string, maxRunes int) (text string, complete bool, err error) {
	return s.sectionText(ctx, id, maxRunes, path, heading, true)
}

func (s *Store) sectionText(ctx context.Context, id int64, maxRunes int, path, heading string, owned bool) (text string, complete bool, err error) {
	if id <= 0 || maxRunes <= 0 {
		return "", false, nil
	}
	query := `SELECT sec.char_start, sec.char_end, c.char_start, c.char_end, c.text
		FROM chunks c JOIN chunk_sections sec ON sec.id = c.section_id
		WHERE c.section_id = ?`
	args := []any{id}
	if owned {
		query += ` AND sec.file_id = c.file_id AND sec.heading_path = ?
			AND sec.file_id = (SELECT f.id FROM files f WHERE f.path = ?)`
		args = append(args, heading, path)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY c.ordinal, c.id`, args...)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var (
		b     strings.Builder
		runes int
		pos   int // the character offset the text written so far ends at
		last  int // the character offset the section ends at
		first = true
	)
	for rows.Next() {
		var (
			from, to   int // the section's range
			start, end int // the passage's
			passage    string
		)
		if err := rows.Scan(&from, &to, &start, &end, &passage); err != nil {
			return "", false, err
		}
		n := utf8.RuneCountInString(passage)
		if start < 0 || end-start != n {
			// The range is not the range of this text; the join would guess.
			return "", false, nil
		}
		if first {
			if start != from {
				// The section does not begin with this passage.
				return "", false, nil
			}
			pos, last, first = start, to, false
		}
		if start > pos {
			// Text is missing between two passages.
			return "", false, nil
		}
		if end <= pos {
			continue // nothing new
		}
		fresh := skipRunes(passage, pos-start)
		add := end - pos
		if runes+add > maxRunes {
			b.WriteString(firstRunes(fresh, maxRunes-runes))
			return b.String(), false, nil
		}
		b.WriteString(fresh)
		runes += add
		pos = end
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	if first || pos != last {
		// No passage, or the passages end before the section does.
		return "", false, nil
	}
	return b.String(), true, nil
}

// skipRunes returns s without its first n characters.
func skipRunes(s string, n int) string {
	for i := range s {
		if n <= 0 {
			return s[i:]
		}
		n--
	}
	return ""
}

// firstRunes returns the first n characters of s.
func firstRunes(s string, n int) string {
	for i := range s {
		if n <= 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// MaxVectorsByID bounds the ids of one VectorsByID call. It is far above what
// one question asks for, and keeps the memory of a call bounded whatever the
// caller passes.
const MaxVectorsByID = 4096

// vectorsByIDBatch is the most ids in one statement, below SQLite's limit on
// bound parameters.
const vectorsByIDBatch = 512

// VectorsByID loads the stored vectors of the given passages, and only those,
// into a set of the recorded size, in the stored quantized form. A passage
// without a vector is simply not in the set. The order of the set is not the
// order of ids; look a passage up by Set.IDs.
//
// A vector that is stored and cannot be compared, because its size is not the
// recorded one or it is not a blob, is an error: a caller that orders
// passages by their similarity cannot do so with some of them unknown. More
// than MaxVectorsByID ids is an error too.
func (s *Store) VectorsByID(ctx context.Context, ids []int64) (*vec.Set, error) {
	if len(ids) > MaxVectorsByID {
		return nil, errors.New("too many vectors asked for at once")
	}
	st, err := s.Embedding()
	if err != nil {
		return nil, err
	}
	set := &vec.Set{Dims: st.Dims}
	if st.Dims <= 0 || st.Dims > vec.MaxDims || st.Vectors == 0 {
		return set, nil
	}
	seen := make(map[int64]bool, len(ids))
	for len(ids) > 0 {
		batch := ids[:min(len(ids), vectorsByIDBatch)]
		ids = ids[len(batch):]
		args := make([]any, 0, len(batch))
		for _, id := range batch {
			if !seen[id] {
				seen[id] = true
				args = append(args, id)
			}
		}
		if len(args) == 0 {
			continue
		}
		if err := s.addVectors(ctx, set, args); err != nil {
			return nil, err
		}
	}
	return set, nil
}

func (s *Store) addVectors(ctx context.Context, set *vec.Set, ids []any) error {
	rows, err := s.db.QueryContext(ctx, `SELECT chunk_id, dims, scale, typeof(blob), blob FROM vectors
		WHERE chunk_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY chunk_id`, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	q := make([]int8, set.Dims)
	for rows.Next() {
		var (
			id    int64
			dims  int
			scale float64
			kind  string
			blob  sql.RawBytes // copied into the set below, not kept
		)
		if err := rows.Scan(&id, &dims, &scale, &kind, &blob); err != nil {
			return err
		}
		if kind != "blob" || dims != set.Dims || len(blob) != set.Dims {
			return errors.New("a stored vector is not of the recorded size")
		}
		for i, b := range blob {
			q[i] = int8(b)
		}
		set.Add(id, q, float32(scale))
	}
	return rows.Err()
}
