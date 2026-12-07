package index

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Maintenance thresholds. They are guesses, kept in one place.
const (
	// MaintainFiles is how many files a run must read or remove before the
	// index is maintained after it.
	MaintainFiles = 100
	// vacuumFreeDivisor: the database is compacted when more than one page in
	// this many is free, so a compact file is not rewritten for nothing.
	vacuumFreeDivisor = 10
	// measureTimeout bounds the checkpoint and the measurement that end a
	// maintenance.
	measureTimeout = 30 * time.Second
)

// Maintenance is the result of Store.Maintain.
type Maintenance struct {
	// IndexBytes is the size of the database after maintenance.
	IndexBytes int64
	// VectorBytes is the size of the stored vectors.
	VectorBytes int64
	// Vacuumed says the database was compacted.
	Vacuumed bool
}

// Maintain tidies the index after a large change. In order: it merges the
// segments of the full-text index, refreshes the statistics the query
// planner uses, compacts the database when more than a tenth of its pages
// are free, and measures the sizes.
//
// It is called outside any transaction and by the run that holds the write
// lock. The index is correct without it, so a caller reports a failure as a
// warning. The compaction rewrites the database: it needs free disk space of
// about the size of the index, and the database stays consistent if the
// process is killed during it.
func (s *Store) Maintain(ctx context.Context) (Maintenance, error) {
	var m Maintenance
	if s.ro != nil {
		return m, errors.New("the index is open read-only")
	}
	if s.maintainErr != nil {
		return m, s.maintainErr
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO chunks_fts(chunks_fts) VALUES ('optimize')`); err != nil {
		return m, fmt.Errorf("optimise the full-text index: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `ANALYZE`); err != nil {
		return m, fmt.Errorf("analyse the index: %w", err)
	}
	var free, pages int64
	if err := s.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
		return m, err
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return m, err
	}
	if free > pages/vacuumFreeDivisor {
		if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
			return m, fmt.Errorf("compact the index: %w", err)
		}
		m.Vacuumed = true
	}
	// The compacted database is in the write-ahead log until a checkpoint
	// moves it into the file and truncates the file. A reader in another
	// process can hold the checkpoint back; the next one finishes it, and the
	// size below is the size of the database either way.
	//
	// The work is done by now. What follows is short and is not given up for
	// an interrupt that arrives here, or a finished maintenance would be
	// reported as one that failed. The checkpoint waits for such a reader at
	// most the busy timeout.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), measureTimeout)
	defer cancel()
	var busy, logged, moved int
	_ = s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logged, &moved)

	var err error
	m.IndexBytes, m.VectorBytes, err = s.Sizes(ctx)
	return m, err
}

// Sizes measures the index: the size of the database, which is the size of
// its file once the write-ahead log is checkpointed, and the size of the
// stored vectors. It writes nothing.
func (s *Store) Sizes(ctx context.Context) (indexBytes, vectorBytes int64, err error) {
	var pages, pageSize int64
	if err = s.db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, 0, err
	}
	if err = s.db.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0, 0, err
	}
	if err = s.db.QueryRowContext(ctx, `SELECT coalesce(sum(length(blob)), 0) FROM vectors`).Scan(&vectorBytes); err != nil {
		return 0, 0, err
	}
	return pages * pageSize, vectorBytes, nil
}

// FormatBytes writes a size the way a person reads it.
func FormatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
