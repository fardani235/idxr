package gdocs

import "context"

// pdfStateVersion is the version of the PDF state schema this build writes.
const pdfStateVersion = 1

// pdfs holds one row per PDF that has a file. modified is Drive's modified
// time as text, md5 and size what Drive said of the bytes, parent the ID of
// the parent the folder path was built from, folder that path, and hash the
// SHA-256 of the file as it was written.
const pdfSchema = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE pdfs (
	id        TEXT PRIMARY KEY,
	name      TEXT    NOT NULL,
	modified  TEXT    NOT NULL,
	md5       TEXT    NOT NULL,
	size      INTEGER NOT NULL,
	parent    TEXT    NOT NULL,
	folder    TEXT    NOT NULL,
	file      TEXT    NOT NULL,
	hash      TEXT    NOT NULL,
	synced_ns INTEGER NOT NULL,
	status    INTEGER NOT NULL,
	error     TEXT    NOT NULL
);
`

// pdfState is the state of the Drive PDFs folder. It follows every rule of
// the Google Docs state.
var pdfState = &stateKind{
	file: PDFStateFile, damaged: pdfDamagedPrefix, label: "Drive PDFs state", version: pdfStateVersion,
	schema: pdfSchema,
	tables: map[string]string{
		"meta": `SELECT key, value FROM meta LIMIT 0`,
		"pdfs": `SELECT id, name, modified, md5, size, parent, folder, file, hash, synced_ns, status, error FROM pdfs LIMIT 0`,
	},
	types: map[string]string{
		"meta": `SELECT count(*) FROM meta WHERE typeof(key) <> 'text' OR typeof(value) <> 'text'`,
		"pdfs": `SELECT count(*) FROM pdfs WHERE typeof(id) <> 'text' OR typeof(name) <> 'text' OR typeof(modified) <> 'text'
			OR typeof(md5) <> 'text' OR typeof(size) <> 'integer' OR typeof(parent) <> 'text' OR typeof(folder) <> 'text'
			OR typeof(file) <> 'text' OR typeof(hash) <> 'text'
			OR typeof(synced_ns) <> 'integer' OR typeof(status) <> 'integer' OR typeof(error) <> 'text'`,
		"meta (length)": `SELECT count(*) FROM meta WHERE length(key) > 8192 OR length(value) > 8192`,
		"pdfs (length)": `SELECT count(*) FROM pdfs WHERE length(id) > 8192 OR length(name) > 8192 OR length(modified) > 8192
			OR length(md5) > 8192 OR length(parent) > 8192 OR length(folder) > 8192 OR length(file) > 8192
			OR length(hash) > 8192 OR length(error) > 8192`,
	},
	ddl: tableDDLOf(pdfSchema),
}

// pdfRow is a written PDF, keyed by its Drive ID.
type pdfRow struct {
	ID       string
	Name     string // the title as it was recorded
	Modified string
	MD5      string
	Size     int64
	Parent   string
	Folder   string
	File     string
	Hash     string
	SyncedNS int64
	Status   int
	Error    string
}

// pdfs lists the PDFs in the order they were first written.
func (s *state) pdfs(ctx context.Context) ([]pdfRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, modified, md5, size, parent, folder, file, hash, synced_ns, status, error
		FROM pdfs ORDER BY rowid LIMIT ?`, maxStateRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pdfRow
	for rows.Next() {
		var r pdfRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Modified, &r.MD5, &r.Size, &r.Parent, &r.Folder, &r.File, &r.Hash,
			&r.SyncedNS, &r.Status, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// pdfCounts are the number of PDFs, and of those whose last copy failed.
func (s *state) pdfCounts(ctx context.Context) (pdfs, failed int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(status <> 0), 0) FROM pdfs`).Scan(&pdfs, &failed)
	return pdfs, failed, err
}

// putPDF records a PDF, keeping its place in the order.
func (s *state) putPDF(ctx context.Context, r pdfRow) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pdfs (id, name, modified, md5, size, parent, folder, file, hash, synced_ns, status, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, modified = excluded.modified, md5 = excluded.md5,
			size = excluded.size, parent = excluded.parent, folder = excluded.folder, file = excluded.file,
			hash = excluded.hash, synced_ns = excluded.synced_ns, status = excluded.status, error = excluded.error`,
		r.ID, r.Name, r.Modified, r.MD5, r.Size, r.Parent, r.Folder, r.File, r.Hash, r.SyncedNS, r.Status, r.Error)
	return err
}

// deletePDF forgets a PDF.
func (s *state) deletePDF(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM pdfs WHERE id = ?`, id)
	return err
}
