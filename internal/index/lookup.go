package index

import (
	"context"
	"errors"
	"strings"
)

// ErrNoPassage reports that no stored passage matches a locator.
var ErrNoPassage = errors.New("no stored passage matches")

// ErrAmbiguousPassage reports that more than one stored passage matches a
// locator, so it does not name one.
var ErrAmbiguousPassage = errors.New("more than one stored passage matches")

// PassageLocator names one stored passage by the fields the index keeps for
// it. Path is the file, relative to the indexed folder, with forward slashes,
// as a hit carries it. Every other field is optional: nil is not compared,
// and a field that is set must equal the stored value exactly.
//
// FirstLine and LastLine are the lines of a Markdown or text file and the
// paragraphs of a Word document; Page is the page of a PDF and the chapter
// of an EPUB; CharStart and CharEnd are the character range, with CharEnd
// exclusive, as a hit carries them.
type PassageLocator struct {
	Path      string
	Kind      *string
	Heading   *string
	FirstLine *int
	LastLine  *int
	Page      *int
	CharStart *int
	CharEnd   *int
}

// Fields is the number of locator fields that are set, besides the path.
func (l PassageLocator) Fields() int {
	n := 0
	for _, set := range []bool{l.Kind != nil, l.Heading != nil, l.FirstLine != nil, l.LastLine != nil,
		l.Page != nil, l.CharStart != nil, l.CharEnd != nil} {
		if set {
			n++
		}
	}
	return n
}

// Passage returns the one stored passage whose path and every set locator
// field equal l. It is ErrNoPassage when none does and ErrAmbiguousPassage
// when more than one does. It reads the index only: no file is opened, and
// nothing is written. Every value is a bound parameter.
func (s *Store) Passage(ctx context.Context, l PassageLocator) (Hit, error) {
	where := []string{"c.path = ?"}
	args := []any{l.Path}
	text := func(column string, v *string) {
		if v != nil {
			where = append(where, column+" = ?")
			args = append(args, *v)
		}
	}
	number := func(column string, v *int) {
		if v != nil {
			where = append(where, column+" = ?")
			args = append(args, *v)
		}
	}
	text("f.kind", l.Kind)
	text("c.heading_path", l.Heading)
	number("c.first_line", l.FirstLine)
	number("c.last_line", l.LastLine)
	number("c.page", l.Page)
	number("c.char_start", l.CharStart)
	number("c.char_end", l.CharEnd)
	// Two rows are enough to tell one match from several.
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+hitColumns+`
		FROM chunks c `+hitJoins+`
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY c.id LIMIT 2`, args...)
	if err != nil {
		if ctx.Err() != nil {
			return Hit{}, ctx.Err()
		}
		return Hit{}, err
	}
	defer rows.Close()
	var found []Hit
	for rows.Next() {
		h, err := scanHit(rows)
		if err != nil {
			return Hit{}, err
		}
		found = append(found, h)
	}
	if err := rows.Err(); err != nil {
		if ctx.Err() != nil {
			return Hit{}, ctx.Err()
		}
		return Hit{}, err
	}
	switch len(found) {
	case 0:
		return Hit{}, ErrNoPassage
	case 1:
		return found[0], nil
	}
	return Hit{}, ErrAmbiguousPassage
}
