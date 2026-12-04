package index

import (
	"context"
	"strings"
	"testing"
)

// The queries of the vector index use the indexes they were written for:
// counting does not walk the vectors, a list is read along the map, and the
// new vectors are found without reading the old ones. A query that fell back
// to a scan of the table would still be correct and a hundred times slower.
func TestVectorQueriesUseTheirIndexes(t *testing.T) {
	s := syntheticStore(t, 2000, 8)
	if _, err := s.BuildVectorIndex(context.Background(), 2, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`ANALYZE`); err != nil {
		t.Fatal(err)
	}
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := s.db.Query(`EXPLAIN QUERY PLAN `+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			out = append(out, detail)
		}
		return strings.Join(out, " | ")
	}
	for name, c := range map[string]struct {
		query string
		args  []any
		want  []string
		not   []string
	}{
		"count": {
			`SELECT count(*) FROM vectors`, nil,
			[]string{"COVERING INDEX vectors_dims"}, nil},
		"page": {
			`SELECT chunk_id, blob FROM vectors WHERE chunk_id >= ? AND chunk_id <= ? AND +dims = ? AND typeof(blob) = 'blob' AND length(blob) = ? ORDER BY chunk_id LIMIT ?`,
			[]any{1, 100, 8, 8, 10},
			[]string{"INTEGER PRIMARY KEY (rowid>? AND rowid<?)"}, []string{"TEMP B-TREE"}},
		"list": {
			`SELECT v.chunk_id, v.blob FROM vector_map m CROSS JOIN vectors v
			 WHERE m.list_id = ? AND m.chunk_id >= ? AND m.chunk_id <= ? AND v.chunk_id = m.chunk_id AND v.dims = ? AND typeof(v.blob) = 'blob' AND length(v.blob) = ?
			 ORDER BY m.chunk_id LIMIT ?`,
			[]any{1, 1, 100, 8, 8, 10},
			[]string{"INDEX vector_map_list (list_id=? AND rowid>? AND rowid<?)", "SEARCH v USING INTEGER PRIMARY KEY"}, []string{"TEMP B-TREE", "SCAN"}},
		"new": {
			`SELECT v.chunk_id FROM vectors v WHERE v.dims = ? AND v.chunk_id >= ? AND v.chunk_id <= ?
			 AND NOT EXISTS (SELECT 1 FROM vector_map m WHERE m.chunk_id = v.chunk_id) ORDER BY v.chunk_id LIMIT ?`,
			[]any{8, 1, 100, 10},
			[]string{"COVERING INDEX vectors_dims (dims=? AND rowid>? AND rowid<?)", "SEARCH m USING INTEGER PRIMARY KEY"}, []string{"TEMP B-TREE"}},
	} {
		got := plan(c.query, c.args...)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: the plan lacks %q:\n%s", name, w, got)
			}
		}
		for _, n := range c.not {
			if strings.Contains(got, n) {
				t.Errorf("%s: the plan has %q:\n%s", name, n, got)
			}
		}
	}
}
