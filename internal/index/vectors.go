package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"

	"idxr/internal/vec"
)

// The kinds of vector index. Which one answers is chosen from the number of
// stored vectors; see Store.PlanVectors.
const (
	VectorKindNone   = "none"   // the index holds no vectors
	VectorKindMemory = "memory" // the exact scan, every vector in memory
	VectorKindExact  = "exact"  // the exact scan, read from disk in pages
	VectorKindIVF    = "ivf"    // the approximate inverted file
)

// The sizes that choose the vector index. They are constants, not settings:
// the first is about 39 MB of vectors at 768 dimensions, and the second is
// where the benchmark in the vector-search-at-scale design puts the limit of
// a comfortable exact scan.
const (
	VectorMemoryMax = 50_000
	VectorExactMax  = 100_000
	// VectorPageRows is how many vectors one read from disk returns.
	VectorPageRows = 1024
	// VectorProbes is how many lists of the approximate index one query reads.
	VectorProbes = 16
)

// The approximate index.
const (
	ivfMinLists = 64
	ivfMaxLists = 4096
	ivfSample   = 50_000 // the most vectors clustered to find the centroids
	// ivfSampleBytes also bounds the sample, for vectors far larger than
	// the usual 768 dimensions, where 50,000 of them are 38 MB.
	ivfSampleBytes = 128 << 20
	ivfIterations  = 10
	ivfBatch       = 10_000 // assignments written in one transaction
	ivfBuildPage   = 1000   // vectors read at once while assigning
	// ivfRebuildDivisor: the index is built again when the vectors assigned
	// since the last build pass one in this many, 20 percent.
	ivfRebuildDivisor = 5
	ivfSeed           = 0x69647872 // "idxr": a build is repeatable
	maxVectorPageRows = 1 << 16
)

// Meta keys of the approximate index. The state is "building" from the
// moment a build starts and "complete" only when its last transaction has
// committed, so a build that was interrupted is never taken for an index.
const (
	MetaVectorIndexState   = "vector_index_state"
	MetaVectorIndexModel   = "vector_index_model"
	MetaVectorIndexBackend = "vector_index_backend"
	MetaVectorIndexDims    = "vector_index_dims"
	// MetaVectorIndexCount is the number of stored vectors the index covers.
	MetaVectorIndexCount  = "vector_index_count"
	MetaVectorIndexLists  = "vector_index_lists"
	MetaVectorIndexProbes = "vector_index_probes"
	// MetaVectorIndexBuilt is when the build finished, in Unix nanoseconds,
	// and MetaVectorIndexTook how long it ran, in nanoseconds.
	MetaVectorIndexBuilt = "vector_index_built_ns"
	MetaVectorIndexTook  = "vector_index_took_ns"
	// MetaVectorIndexAssigned counts the vectors added to the lists since the
	// build. It is what decides when the lists no longer fit the corpus.
	MetaVectorIndexAssigned = "vector_index_assigned"
)

const (
	vectorStateBuilding = "building"
	vectorStateComplete = "complete"
)

// VectorLimits are the sizes a vector index is chosen and read with. The
// zero value of a field means its default.
type VectorLimits struct {
	MemoryMax int // the most vectors scanned in memory
	ExactMax  int // the most vectors scanned exactly from disk
	Page      int // vectors per read
	Probes    int // lists read per query of the approximate index
	Workers   int // goroutines that read and score
}

// vectorDefaults are the limits this build uses, without the workers. It is
// a variable only so a test can make a small corpus cross the sizes; see
// SetVectorLimitsForTest.
var vectorDefaults = VectorLimits{
	MemoryMax: VectorMemoryMax, ExactMax: VectorExactMax, Page: VectorPageRows, Probes: VectorProbes,
}

// DefaultVectorLimits returns the limits this build uses.
func DefaultVectorLimits() VectorLimits {
	l := vectorDefaults
	l.Workers = runtime.GOMAXPROCS(0)
	return l
}

// SetVectorLimitsForTest replaces the sizes the vector index is chosen with,
// and returns a function that restores them. A zero field keeps its default.
// It exists so tests in other packages can reach the disk scan and the
// approximate index with a corpus of a few passages; nothing outside a test
// calls it, and there is no setting behind it. It is not safe to use from
// tests that run in parallel.
func SetVectorLimitsForTest(l VectorLimits) (restore func()) {
	old := vectorDefaults
	if l.MemoryMax > 0 {
		vectorDefaults.MemoryMax = l.MemoryMax
	}
	if l.ExactMax > 0 {
		vectorDefaults.ExactMax = l.ExactMax
	}
	if l.Page > 0 {
		vectorDefaults.Page = l.Page
	}
	if l.Probes > 0 {
		vectorDefaults.Probes = l.Probes
	}
	return func() { vectorDefaults = old }
}

// Filled returns l with every unset or unusable field replaced by its default.
func (l VectorLimits) Filled() VectorLimits {
	d := DefaultVectorLimits()
	if l.MemoryMax <= 0 {
		l.MemoryMax = d.MemoryMax
	}
	if l.ExactMax <= 0 {
		l.ExactMax = d.ExactMax
	}
	if l.ExactMax < l.MemoryMax {
		l.ExactMax = l.MemoryMax
	}
	if l.Page <= 0 {
		l.Page = d.Page
	}
	l.Page = min(l.Page, maxVectorPageRows)
	if l.Probes <= 0 {
		l.Probes = d.Probes
	}
	l.Probes = min(l.Probes, ivfMaxLists)
	if l.Workers <= 0 {
		l.Workers = d.Workers
	}
	l.Workers = min(l.Workers, 256)
	return l
}

// VectorIndexState is what the index records about its approximate index.
// Every field is read from the file, so none is trusted before Valid.
type VectorIndexState struct {
	State    string
	Model    string
	Backend  string
	Dims     int
	Count    int
	Lists    int
	Probes   int
	Assigned int
	BuiltNS  int64
	TookNS   int64
}

// VectorIndexState reads the record of the approximate index. It is all
// empty for an index that never had one.
func (s *Store) VectorIndexState(ctx context.Context) (VectorIndexState, error) {
	var v VectorIndexState
	// The keys share a prefix; '`' is the character after '_'.
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM meta WHERE key >= 'vector_index_' AND key < 'vector_index`'")
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return v, err
		}
		switch key {
		case MetaVectorIndexState:
			v.State = value
		case MetaVectorIndexModel:
			v.Model = value
		case MetaVectorIndexBackend:
			v.Backend = value
		case MetaVectorIndexDims:
			v.Dims = metaInt(value)
		case MetaVectorIndexCount:
			v.Count = metaInt(value)
		case MetaVectorIndexLists:
			v.Lists = metaInt(value)
		case MetaVectorIndexProbes:
			v.Probes = metaInt(value)
		case MetaVectorIndexAssigned:
			v.Assigned = metaInt(value)
		case MetaVectorIndexBuilt:
			v.BuiltNS = metaInt64(value)
		case MetaVectorIndexTook:
			v.TookNS = metaInt64(value)
		}
	}
	return v, rows.Err()
}

// metaInt reads a count recorded in the index. Anything but a plain
// non-negative number that fits is -1, which no caller takes for a count.
func metaInt(s string) int {
	v := metaInt64(s)
	if v > 1<<31-1 {
		return -1
	}
	return int(v)
}

func metaInt64(s string) int64 {
	if s == "" || len(s) > 19 {
		return -1
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return -1
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return -1
	}
	return v
}

// Built reports that a build completed with the lists it recorded: the state
// is complete and the recorded shape is one a build can produce. It says
// nothing about whether the index still fits the vectors; see Valid.
func (v VectorIndexState) Built() bool {
	return v.State == vectorStateComplete &&
		v.Dims > 0 && v.Dims <= vec.MaxDims &&
		v.Lists > 0 && v.Lists <= ivfMaxLists &&
		v.Count > 0 && v.Assigned >= 0 && v.Assigned <= v.Count
}

// Matches reports that the approximate index was built from vectors of the
// model, backend, and size the index now holds.
func (v VectorIndexState) Matches(st EmbeddingState) bool {
	return v.Built() && v.Model == st.Model && v.Backend == st.Backend && v.Dims == st.Dims
}

// Valid reports whether the approximate index may answer a query: a build
// completed, for the model, backend, and dimensions of the stored vectors,
// and it covers exactly the vectors that are stored now. An index that is
// being built, was built for other vectors, or has not yet been given the
// vectors a later run added is not valid, and the exact scan answers.
func (v VectorIndexState) Valid(st EmbeddingState) bool {
	return v.Matches(st) && v.Count == st.Vectors
}

// VectorPlan is the vector index a query against the index would use now.
type VectorPlan struct {
	Kind    string
	Vectors int
	Dims    int
	// Lists and Probes describe the approximate index; they are zero for an
	// exact scan. Probes is what a query reads, not what the build recorded.
	Lists  int
	Probes int
	// Bytes estimates the memory one query needs.
	Bytes int64
	// Built is when the approximate index was built, and Took how long that
	// took. Both are zero for an exact scan.
	Built time.Time
	Took  time.Duration
	// State is the record the plan was made from.
	State VectorIndexState
}

// vectorOverhead is what a vector costs in memory besides its values: the
// chunk id, the scale, and the norm.
const vectorOverhead = 16

// PlanVectors chooses the vector index for the stored vectors:
//
//   - at most MemoryMax: every vector in memory, scanned exactly;
//   - at most ExactMax: an exact scan that reads the vectors from disk;
//   - more: the approximate index when it is valid, and the exact scan from
//     disk when it is missing, stale, or still being built.
//
// The estimate is n × (dims + 16) bytes in memory, Page × dims × Workers for
// the scan from disk, and (lists + Probes × ceil(n / lists)) × dims plus the
// pages for the approximate index.
func (s *Store) PlanVectors(ctx context.Context, st EmbeddingState, limits VectorLimits) (VectorPlan, error) {
	limits = limits.Filled()
	p := VectorPlan{Kind: VectorKindNone, Vectors: st.Vectors, Dims: st.Dims}
	if st.Vectors <= 0 || st.Dims <= 0 || st.Dims > vec.MaxDims {
		p.Vectors = max(st.Vectors, 0)
		return p, nil
	}
	n, dims := int64(st.Vectors), int64(st.Dims)
	pages := int64(limits.Page) * dims * int64(limits.Workers)
	switch {
	case st.Vectors <= limits.MemoryMax:
		p.Kind, p.Bytes = VectorKindMemory, n*(dims+vectorOverhead)
		return p, nil
	case st.Vectors <= limits.ExactMax:
		p.Kind, p.Bytes = VectorKindExact, pages
		return p, nil
	}
	state, err := s.VectorIndexState(ctx)
	if err != nil {
		return p, err
	}
	p.State = state
	if !state.Valid(st) {
		p.Kind, p.Bytes = VectorKindExact, pages
		return p, nil
	}
	lists := int64(state.Lists)
	p.Kind, p.Lists, p.Probes = VectorKindIVF, state.Lists, min(limits.Probes, state.Lists)
	p.Bytes = (lists+int64(p.Probes)*((n+lists-1)/lists))*dims + pages
	if state.BuiltNS > 0 {
		p.Built = time.Unix(0, state.BuiltNS)
	}
	if state.TookNS > 0 {
		p.Took = time.Duration(state.TookNS)
	}
	return p, nil
}

// VectorPage is one read of stored vectors: row i is
// Data[i*Dims:(i+1)*Dims], one int8 per byte, and belongs to chunk IDs[i]. A
// page is reused from read to read, so a scan allocates it once.
type VectorPage struct {
	Dims int
	IDs  []int64
	Data []byte
}

// Len is the number of vectors in the page.
func (p *VectorPage) Len() int { return len(p.IDs) }

// Row is vector i in its stored form.
func (p *VectorPage) Row(i int) []byte { return p.Data[i*p.Dims : (i+1)*p.Dims] }

// VectorRange is the chunk ids From through UpTo, both included, that a scan
// still has to read. Every read moves From past what it returned.
type VectorRange struct {
	From, UpTo int64
	done       bool
}

// AllVectors is the range of every chunk id.
func AllVectors() VectorRange { return VectorRange{From: -1 << 63, UpTo: 1<<63 - 1} }

// Done reports that the range has been read to its end.
func (r *VectorRange) Done() bool { return r.done || r.From > r.UpTo }

// advance moves the range past a page that a read of at most limit rows
// returned. A short page is the last one.
func (r *VectorRange) advance(page *VectorPage, limit int) {
	if n := page.Len(); n < limit || page.IDs[n-1] >= r.UpTo {
		r.done = true
	} else {
		r.From = page.IDs[n-1] + 1 // below UpTo, so it cannot overflow
	}
}

func checkPage(dims, limit int) error {
	if dims <= 0 || dims > vec.MaxDims {
		return errors.New("the vectors have an unusable number of dimensions")
	}
	if limit <= 0 || limit > maxVectorPageRows {
		return errors.New("the page size is out of range")
	}
	return nil
}

// fillPage reads the rows of a query that selects a chunk id and a blob of
// dims bytes into page.
func (s *Store) fillPage(ctx context.Context, page *VectorPage, dims int, query string, args ...any) error {
	page.Dims, page.IDs, page.Data = dims, page.IDs[:0], page.Data[:0]
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id   int64
			blob sql.RawBytes // copied into the page below, not kept
		)
		if err := rows.Scan(&id, &blob); err != nil {
			return err
		}
		if len(blob) != dims {
			// Every query that reads a page selects blobs of dims bytes.
			return errors.New("a stored vector is not of the size it was selected by")
		}
		page.IDs = append(page.IDs, id)
		page.Data = append(page.Data, blob...)
	}
	return rows.Err()
}

// ReadVectors reads the next page of stored vectors by keyset: at most limit
// vectors of dims values from the range r, in chunk id order, and moves r
// past them. A row of another size cannot be compared and is skipped, as
// Vectors skips it. The page is empty when r is done.
func (s *Store) ReadVectors(ctx context.Context, r *VectorRange, limit, dims int, page *VectorPage) error {
	if err := checkPage(dims, limit); err != nil {
		return err
	}
	if r.Done() {
		page.Dims, page.IDs, page.Data = dims, page.IDs[:0], page.Data[:0]
		return nil
	}
	// +dims keeps the planner on the table: every row is read anyway, and
	// going through the index on dims would add a lookup to each.
	if err := s.fillPage(ctx, page, dims, `
		SELECT chunk_id, blob FROM vectors
		WHERE chunk_id >= ? AND chunk_id <= ? AND +dims = ? AND typeof(blob) = 'blob' AND length(blob) = ?
		ORDER BY chunk_id LIMIT ?`, r.From, r.UpTo, dims, dims, limit); err != nil {
		return err
	}
	r.advance(page, limit)
	return nil
}

// VectorIDRange is the lowest and the highest chunk id that has a vector. ok
// is false when there are none.
func (s *Store) VectorIDRange(ctx context.Context) (lo, hi int64, ok bool, err error) {
	var a, b *int64
	if err = s.db.QueryRowContext(ctx, `SELECT min(chunk_id), max(chunk_id) FROM vectors`).Scan(&a, &b); err != nil {
		return 0, 0, false, err
	}
	if a == nil || b == nil {
		return 0, 0, false, nil
	}
	return *a, *b, true, nil
}

// ReadVectorList reads the next page of one list of the approximate index,
// through the map: at most limit vectors of the list from the range r, in
// chunk id order, and moves r past them.
func (s *Store) ReadVectorList(ctx context.Context, list int64, r *VectorRange, limit, dims int, page *VectorPage) error {
	if err := checkPage(dims, limit); err != nil {
		return err
	}
	if r.Done() {
		page.Dims, page.IDs, page.Data = dims, page.IDs[:0], page.Data[:0]
		return nil
	}
	// CROSS JOIN fixes the order of the join: the map is walked along its
	// index on the list, which ends in the chunk id, and each vector is then
	// found by its key.
	if err := s.fillPage(ctx, page, dims, `
		SELECT v.chunk_id, v.blob FROM vector_map m CROSS JOIN vectors v
		WHERE m.list_id = ? AND m.chunk_id >= ? AND m.chunk_id <= ? AND v.chunk_id = m.chunk_id AND v.dims = ? AND typeof(v.blob) = 'blob' AND length(v.blob) = ?
		ORDER BY m.chunk_id LIMIT ?`, list, r.From, r.UpTo, dims, dims, limit); err != nil {
		return err
	}
	r.advance(page, limit)
	return nil
}

// VectorList is one list of the approximate index: its centroid in the
// stored form, one int8 per byte, and the number of vectors in it.
type VectorList struct {
	ID       int64
	Centroid []byte
	Count    int
}

// VectorLists loads the centroids of the approximate index, in list order.
// A centroid of another size than dims, or more lists than a build makes,
// is an error: the index is then not one this build wrote.
func (s *Store) VectorLists(ctx context.Context, dims int) ([]VectorList, error) {
	if dims <= 0 || dims > vec.MaxDims {
		return nil, errors.New("the vectors have an unusable number of dimensions")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT list_id, CASE WHEN typeof(centroid) = 'blob' AND length(centroid) = ? THEN centroid END, count
		FROM vector_lists ORDER BY list_id LIMIT ?`, dims, ivfMaxLists+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VectorList
	for rows.Next() {
		var l VectorList
		var count int64
		if err := rows.Scan(&l.ID, &l.Centroid, &count); err != nil {
			return nil, err
		}
		if len(l.Centroid) != dims {
			return nil, errors.New("a list of the approximate index has a centroid of the wrong size")
		}
		if len(out) == ivfMaxLists {
			return nil, errors.New("the approximate index has more lists than a build makes")
		}
		l.Count = int(min(max(count, 0), 1<<31-1))
		out = append(out, l)
	}
	return out, rows.Err()
}

// VectorCount is the number of stored vectors.
func (s *Store) VectorCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM vectors`).Scan(&n)
	return n, err
}

// VectorListCount is the number of lists the approximate index should have
// for n vectors: the square root, between 64 and 4096.
func VectorListCount(n int) int {
	lists := ivfMinLists
	for lists < ivfMaxLists && lists*lists < n {
		lists++
	}
	return lists
}

// VectorBuild is the result of building the approximate index.
type VectorBuild struct {
	Lists   int
	Vectors int
	Took    time.Duration
}

// BuildVectorIndex builds the approximate index from the stored vectors and
// replaces the one there was. The caller holds the write lock.
//
//  1. The state goes to building. It stays there until step 5, so a cancel or
//     a failure at any point is never taken for a complete index.
//  2. A random sample of at most 50,000 vectors is read in one pass over the
//     table and clustered with ten iterations of k-means into
//     clamp(ceil(sqrt(n)), 64, 4096) lists.
//  3. One transaction removes the old lists and map, and stores the centroids
//     as int8 with a scale.
//  4. The table is read again in pages; every vector is assigned to the
//     nearest stored centroid, and the pairs are written in transactions of
//     10,000.
//  5. The last transaction counts the lists, records what the index was built
//     from, and only then marks it complete.
//
// ctx is checked between pages and between passes of the clustering. A build
// that stops before step 5 leaves the state at building, which no query uses,
// and the next build starts over. progress, when set, is called with the
// vectors assigned so far and the total.
func (s *Store) BuildVectorIndex(ctx context.Context, workers int, progress func(done, total int)) (VectorBuild, error) {
	var built VectorBuild
	if s.ro != nil {
		return built, errors.New("the index is open read-only")
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if progress == nil {
		progress = func(int, int) {}
	}
	start := time.Now()
	st, err := s.Embedding()
	if err != nil {
		return built, err
	}
	dims := st.Dims
	if dims <= 0 || dims > vec.MaxDims {
		return built, errors.New("the index records no usable vector size")
	}
	// The state goes to building before the sample and the clustering pass,
	// which take the most time. A cancel or a failure then leaves building,
	// not the record of the index this build replaces.
	if err := s.setVectorState(ctx, vectorStateBuilding); err != nil {
		return built, err
	}
	progress(0, st.Vectors)

	sample, usable, err := s.sampleVectors(ctx, dims)
	if err != nil {
		return built, err
	}
	if usable == 0 {
		return built, errors.New("the index holds no vectors of the recorded size")
	}
	unit, err := vec.KMeans(ctx, sample, dims, VectorListCount(usable), ivfIterations, workers, ivfSeed)
	if err != nil {
		return built, err
	}
	sample = nil
	lists := len(unit) / dims

	// The centroids are stored as int8, and the vectors are assigned to the
	// stored ones: a later run that adds vectors, and every query, sees
	// exactly the centroids the lists were filled against.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return built, err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM vector_map`, `DELETE FROM vector_lists`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return built, err
		}
	}
	for c := 0; c < lists; c++ {
		q, scale := vec.Quantize(unit[c*dims : (c+1)*dims])
		blob := vectorBlob(q)
		if _, err := tx.ExecContext(ctx, `INSERT INTO vector_lists(list_id, centroid, scale) VALUES (?, ?, ?)`, c+1, blob, scale); err != nil {
			return built, err
		}
		vec.UnitCentroid(unit[c*dims:(c+1)*dims], blob)
	}
	if err := tx.Commit(); err != nil {
		return built, err
	}

	a := &assigner{s: s, dims: dims, unit: unit, workers: workers}
	assigned, err := a.run(ctx, false, func(done int) { progress(done, usable) })
	if err != nil {
		return built, err
	}
	if err := ctx.Err(); err != nil {
		return built, err
	}

	built = VectorBuild{Lists: lists, Vectors: assigned, Took: time.Since(start)}
	tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		return built, err
	}
	defer tx.Rollback()
	count, err := recountLists(ctx, tx)
	if err != nil {
		return built, err
	}
	for _, kv := range [][2]string{
		{MetaVectorIndexModel, st.Model},
		{MetaVectorIndexBackend, st.Backend},
		{MetaVectorIndexDims, strconv.Itoa(dims)},
		{MetaVectorIndexCount, strconv.Itoa(count)},
		{MetaVectorIndexLists, strconv.Itoa(lists)},
		{MetaVectorIndexProbes, strconv.Itoa(min(VectorProbes, lists))},
		{MetaVectorIndexAssigned, "0"},
		{MetaVectorIndexBuilt, strconv.FormatInt(time.Now().UnixNano(), 10)},
		{MetaVectorIndexTook, strconv.FormatInt(int64(built.Took), 10)},
		// Last: everything above is in place when a reader sees this.
		{MetaVectorIndexState, vectorStateComplete},
	} {
		if err := setMeta(tx, kv[0], kv[1]); err != nil {
			return built, err
		}
	}
	if err := tx.Commit(); err != nil {
		return built, err
	}
	return built, nil
}

// recountLists stores how many vectors each list holds and returns the
// number of stored vectors, both as the transaction sees them.
func recountLists(ctx context.Context, tx execerContext) (vectors int, err error) {
	if _, err := tx.ExecContext(ctx, `
		UPDATE vector_lists SET count = (SELECT count(*) FROM vector_map m WHERE m.list_id = vector_lists.list_id)`); err != nil {
		return 0, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM vectors`).Scan(&vectors)
	return vectors, err
}

// sampleVectors reads the table once and keeps a uniform random sample (a
// reservoir) of at most ivfSample vectors and ivfSampleBytes, so the memory
// of a build does not grow with the corpus. usable is the number of vectors
// of the recorded size.
//
// A smaller sample, 64 vectors a list, was tried: it halves the build at
// 100,000 vectors and cost two points of recall on the test corpus (0.973
// against 0.991). The build runs once; a missed passage is missed every time.
func (s *Store) sampleVectors(ctx context.Context, dims int) (sample []byte, usable int, err error) {
	rng := newBuildRand()
	keep := max(min(ivfSample, ivfSampleBytes/dims), 1)
	var page VectorPage
	all := AllVectors()
	for !all.Done() {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if err := s.ReadVectors(ctx, &all, ivfBuildPage, dims, &page); err != nil {
			return nil, 0, err
		}
		for i := 0; i < page.Len(); i++ {
			switch {
			case usable < keep:
				sample = append(sample, page.Row(i)...)
			default:
				if j := rng.IntN(usable + 1); j < keep {
					copy(sample[j*dims:(j+1)*dims], page.Row(i))
				}
			}
			usable++
		}
	}
	return sample, usable, nil
}

// AssignVectors gives the vectors the approximate index does not hold yet to
// their nearest lists, and records that the index covers them. The caller
// holds the write lock, and has checked that the index was built for the
// vectors that are stored. It returns the number assigned.
//
// While it runs the recorded count is behind the number of vectors, so no
// query uses the index; the last transaction brings the two together.
func (s *Store) AssignVectors(ctx context.Context, state VectorIndexState, workers int, progress func(done int)) (int, error) {
	if s.ro != nil {
		return 0, errors.New("the index is open read-only")
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	lists, err := s.VectorLists(ctx, state.Dims)
	if err != nil {
		return 0, err
	}
	if len(lists) == 0 || len(lists) != state.Lists {
		return 0, fmt.Errorf("the approximate index records %d lists and holds %d", state.Lists, len(lists))
	}
	dims := state.Dims
	unit := make([]float32, len(lists)*dims)
	for c, l := range lists {
		if l.ID != int64(c+1) {
			return 0, errors.New("the lists of the approximate index are not numbered as a build numbers them")
		}
		vec.UnitCentroid(unit[c*dims:(c+1)*dims], l.Centroid)
	}
	a := &assigner{s: s, dims: dims, unit: unit, workers: workers}
	assigned, err := a.run(ctx, true, progress)
	if err != nil {
		return assigned, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return assigned, err
	}
	defer tx.Rollback()
	count, err := recountLists(ctx, tx)
	if err != nil {
		return assigned, err
	}
	if err := setMeta(tx, MetaVectorIndexAssigned, strconv.Itoa(min(state.Assigned+assigned, count))); err != nil {
		return assigned, err
	}
	if err := setMeta(tx, MetaVectorIndexCount, strconv.Itoa(count)); err != nil {
		return assigned, err
	}
	return assigned, tx.Commit()
}

// unmappedVectors counts the stored vectors that are in no list. Every row
// of the map belongs to a vector, so the difference of the two counts is the
// number, and neither count reads a vector.
func (s *Store) unmappedVectors(ctx context.Context) (vectors, unmapped int, err error) {
	var mapped int
	err = s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM vectors), (SELECT count(*) FROM vector_map)`).Scan(&vectors, &mapped)
	return vectors, vectors - mapped, err
}

// dropVectorIndex removes the approximate index inside a transaction that
// removes the vectors it was built from.
func dropVectorIndex(tx execer) error {
	for _, q := range []string{`DELETE FROM vector_map`, `DELETE FROM vector_lists`} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return setMeta(tx, MetaVectorIndexState, "")
}

// dropVectorIndexNow removes the approximate index in a transaction of its
// own, for a caller that is not already in one. The caller holds the write
// lock.
func (s *Store) dropVectorIndexNow(ctx context.Context) error {
	if s.ro != nil {
		return errors.New("the index is open read-only")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := dropVectorIndex(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// setVectorState writes the state of the approximate index in a transaction
// of its own. The caller holds the write lock.
func (s *Store) setVectorState(ctx context.Context, state string) error {
	if s.ro != nil {
		return errors.New("the index is open read-only")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setMeta(tx, MetaVectorIndexState, state); err != nil {
		return err
	}
	return tx.Commit()
}
