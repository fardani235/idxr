package index

import (
	"errors"
	"fmt"
	"strconv"

	"idxr/internal/vec"
)

// FillVectorsForTest adds n passages with vectors to an index without
// reading a folder or calling an embedding backend: gen writes vector i into
// v, which arrives zeroed. It exists so the tests and benchmarks of the
// vector index can use a corpus of a size no fixture folder has; nothing
// outside a test calls it. The passages belong to one file record that no
// folder holds, so the next indexing run removes them.
//
// It records model, backend, and dims as the embedding of the index, and
// refuses an index that holds vectors of another size. It returns the chunk
// ids it added, in order.
func FillVectorsForTest(s *Store, model, backend string, dims, n int, gen func(i int, v []float32)) ([]int64, error) {
	if s.ro != nil {
		return nil, errors.New("the index is open read-only")
	}
	if dims <= 0 || dims > vec.MaxDims || n < 0 {
		return nil, errors.New("unusable size")
	}
	st, err := s.Embedding()
	if err != nil {
		return nil, err
	}
	if st.Vectors > 0 && st.Dims != dims {
		return nil, fmt.Errorf("the index holds vectors of %d dimensions", st.Dims)
	}
	var files int
	if err := s.db.QueryRow(`SELECT count(*) FROM files`).Scan(&files); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("synthetic-%d.md", files)
	res, err := s.db.Exec(`INSERT INTO files(path, kind, size, mtime_ns, content_hash, status) VALUES (?, 'markdown', 0, 0, '', ?)`, path, StatusOK)
	if err != nil {
		return nil, err
	}
	fileID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	for _, kv := range [][2]string{
		{MetaEmbeddingModel, model}, {MetaEmbeddingBackend, backend}, {MetaEmbeddingDims, strconv.Itoa(dims)},
	} {
		if err := s.SetMeta(kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	ids := make([]int64, 0, n)
	v := make([]float32, dims)
	const batch = 10_000
	for lo := 0; lo < n; lo += batch {
		if err := fillBatch(s, fileID, path, dims, lo, min(lo+batch, n), v, gen, &ids); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func fillBatch(s *Store, fileID int64, path string, dims, lo, hi int, v []float32, gen func(int, []float32), ids *[]int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	chunk, err := tx.Prepare(`INSERT INTO chunks(file_id, ordinal, path, text, char_start, char_end) VALUES (?, ?, ?, ?, 0, 0)`)
	if err != nil {
		return err
	}
	defer chunk.Close()
	vector, err := tx.Prepare(`INSERT INTO vectors(chunk_id, dims, scale, blob) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer vector.Close()
	for i := lo; i < hi; i++ {
		res, err := chunk.Exec(fileID, i, path, "p"+strconv.Itoa(i))
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		clear(v)
		gen(i, v)
		q, scale := vec.Quantize(v)
		if _, err := vector.Exec(id, dims, scale, vectorBlob(q)); err != nil {
			return err
		}
		*ids = append(*ids, id)
	}
	return tx.Commit()
}
