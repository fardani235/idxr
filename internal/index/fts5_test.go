package index

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// Task 1.2, the risk check: the pure-Go driver must provide FTS5 with BM25.
// This test fails when FTS5 is unavailable, because CREATE VIRTUAL TABLE
// fails.
func TestFTS5AvailableWithBM25Ordering(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE VIRTUAL TABLE t USING fts5(body, tokenize='porter unicode61 remove_diacritics 2')`); err != nil {
		t.Fatalf("FTS5 is not available in the pure-Go driver: %v", err)
	}
	docs := []string{
		"pricing pricing pricing floor",                                // 1: most occurrences, short
		"pricing appears once in this much longer body of other words", // 2
		"nothing relevant here at all",                                 // 3
		"the café floor",                                               // 4
	}
	for i, d := range docs {
		if _, err := db.Exec(`INSERT INTO t(rowid, body) VALUES (?, ?)`, i+1, d); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query(`SELECT rowid, bm25(t) FROM t WHERE t MATCH ? ORDER BY bm25(t)`, `"pricing"`)
	if err != nil {
		t.Fatalf("MATCH failed: %v", err)
	}
	defer rows.Close()
	var ids []int
	var scores []float64
	for rows.Next() {
		var id int
		var score float64
		if err := rows.Scan(&id, &score); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		scores = append(scores, score)
	}
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("BM25 order = %v, want [1 2]", ids)
	}
	if !(scores[0] < scores[1] && scores[1] < 0) {
		t.Fatalf("BM25 scores = %v, want ascending negatives", scores)
	}
	// Phrase query and diacritic folding.
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM t WHERE t MATCH ?`, `"cafe floor"`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("phrase with folded diacritic matched %d rows, err %v", n, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM t WHERE t MATCH ?`, `"floor cafe"`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("reversed phrase matched %d rows, err %v", n, err)
	}
	// Stemming: a question word matches its inflected form in a note.
	if err := db.QueryRow(`SELECT count(*) FROM t WHERE t MATCH ?`, `"appear"`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("stemmed term matched %d rows, err %v", n, err)
	}
}
