package index

import (
	"context"
	"database/sql"
)

// OutlineFile is one indexed file as a table of contents shows it. Sections
// holds the sections of a Markdown file, in file order; it is empty for a
// PDF, whose stored sections are its pages, and for a file that produced no
// passage.
type OutlineFile struct {
	// Path is relative to the indexed folder, with forward slashes.
	Path   string
	Kind   string
	Status string
	// Pages is the page count of a PDF, and 0 for a Markdown file.
	Pages    int
	Sections []OutlineSection
}

// OutlineSection is one section of a Markdown file that produced passages:
// its heading path as the index stores it, "" for the text before the first
// heading, and the lines it covers.
type OutlineSection struct {
	Heading   string
	FirstLine int
	LastLine  int
	// Page is 0: only the sections of a Markdown file are part of an
	// outline. The field is kept so a section carries every locator.
	Page int
}

// Outline returns every file the index holds, ordered by path, each with its
// Markdown sections in file order. It reads the files and chunk_sections
// tables in one statement, so the result is the index at one moment, and it
// writes nothing: it is safe on a store from OpenReadOnly.
//
// The page rows a PDF stores as sections (page > 0) are left out, and so is
// any section row of a file that is not Markdown. A file that produced no
// text is returned with its status and no sections.
func (s *Store) Outline(ctx context.Context) ([]OutlineFile, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT f.id, f.path, f.kind, f.status, f.pages,
		       sec.id, sec.heading_path, sec.first_line, sec.last_line
		FROM files f
		LEFT JOIN chunk_sections sec
		       ON sec.file_id = f.id AND sec.page = 0 AND f.kind = 'markdown'
		ORDER BY f.path, f.id, sec.ordinal, sec.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var (
		out  []OutlineFile
		prev int64
	)
	for rows.Next() {
		var (
			id          int64
			f           OutlineFile
			secID       sql.NullInt64
			heading     sql.NullString
			first, last sql.NullInt64
		)
		if err := rows.Scan(&id, &f.Path, &f.Kind, &f.Status, &f.Pages, &secID, &heading, &first, &last); err != nil {
			return nil, err
		}
		if len(out) == 0 || id != prev {
			// Counts and locators are shown to a person; a row that holds a
			// negative one is shown as none.
			f.Pages = max(f.Pages, 0)
			out = append(out, f)
			prev = id
		}
		if !secID.Valid {
			continue
		}
		cur := &out[len(out)-1]
		cur.Sections = append(cur.Sections, OutlineSection{
			Heading:   heading.String,
			FirstLine: int(max(first.Int64, 0)),
			LastLine:  int(max(last.Int64, 0)),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
