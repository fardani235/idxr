package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"idxr/internal/tokenizer"
)

// Step moves the index from schema version To-1 to To.
//
// A step that only adds to the schema (a table, a column, an index) keeps
// the stored chunks and vectors and runs in the upgrade transaction; it may
// fill what it added from the rows already stored. A step that changes what
// the chunk table already holds or the full-text table definition is marked
// Destructive: the external-content table and the vectors cannot be carried
// across it, so the index is discarded and built again.
type Step struct {
	To          int
	Destructive bool
	// Apply makes the change inside tx. It must not commit or roll back. It
	// is not called for a destructive step.
	Apply func(ctx context.Context, tx *sql.Tx) error
}

// migrations is the ordered list of schema steps. A schema change raises
// SchemaVersion and adds one step here.
//
//   - 2 adds the two tables of the approximate vector index, and an index
//     that makes counting the vectors cheap. Nothing stored is touched, so an
//     index keeps its chunks and vectors and embeds nothing again; the tables
//     stay empty until an indexing run builds the approximate index.
//   - 3 records the tokenizer of the full-text table. It touches no row and
//     no table definition: it writes down what an index of version 2 already
//     is, built with the English tokenizer. The version rises all the same,
//     so that an older build, which would query a trigram or unstemmed table
//     with the English rules and say nothing, refuses such an index instead.
//   - 4 adds the sections: a table of them and, on each passage, the section
//     it was cut from. Both are filled from the passages already stored, so
//     no file is read and no vector is computed again; see addSections. The
//     passage text, the full-text table, and the vectors are not touched.
//   - 5 adds the OCR page cache, empty, and each file's OCR state; a PDF
//     already indexed is marked legacy, so a scanned one is read again once
//     the OCR programs are there. See addOCR.
//   - 6 adds the file sketches that let a search set aside near-identical
//     copies of one document. They are filled from the passages already
//     stored, so no file is read and no vector is computed again; the
//     passages, the full-text table, and the vectors are not touched. See
//     addFingerprints.
var migrations = []Step{
	{To: 2, Apply: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, vectorIndexSchema)
		return err
	}},
	{To: 3, Apply: func(ctx context.Context, tx *sql.Tx) error {
		return setMeta(tx, MetaSearchTokenizer, tokenizer.English.String())
	}},
	{To: 4, Apply: addSections},
	{To: 5, Apply: addOCR},
	{To: 6, Apply: addFingerprints},
}

// targetVersion is SchemaVersion as a number. It is a variable only so a test
// can pretend a later schema exists; see SetMigrationsForTest.
var targetVersion = mustVersion(SchemaVersion)

func mustVersion(s string) int {
	v, kind := parseVersion(s)
	if kind != versionOK || v < 1 {
		panic("index: SchemaVersion is not a positive number: " + s)
	}
	return v
}

// currentVersion is the schema version this build writes, as recorded in meta.
func currentVersion() string { return strconv.Itoa(targetVersion) }

// SetMigrationsForTest replaces the schema version this build writes and the
// registry of steps, and returns a function that restores both. It exists so
// tests in other packages can exercise an upgrade before the first real
// schema change; nothing outside a test calls it. It is not safe to use from
// tests that run in parallel.
func SetMigrationsForTest(version int, steps []Step) (restore func()) {
	oldVersion, oldSteps := targetVersion, migrations
	targetVersion, migrations = version, steps
	return func() { targetVersion, migrations = oldVersion, oldSteps }
}

// DeleteMetaForTest removes a metadata value, and CheckpointForTest folds
// the write-ahead log into the index file so a read-only open accepts it.
// They exist so tests in other packages can leave an index as an older build
// or a damaged file would; nothing outside a test calls them.
func (s *Store) DeleteMetaForTest(key string) error {
	_, err := s.db.Exec(`DELETE FROM meta WHERE key = ?`, key)
	return err
}

// CheckpointForTest: see DeleteMetaForTest.
func (s *Store) CheckpointForTest() error {
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// DropKeywordTableForTest removes the full-text table, as a damaged or partly
// restored file can, and keeps its triggers so the rebuild must drop them.
// It exists so tests in other packages can leave such a file; nothing outside
// a test calls it.
func (s *Store) DropKeywordTableForTest() error {
	_, err := s.db.Exec(`DROP TABLE chunks_fts`)
	return err
}

// Plan is what opening an index of a recorded schema version takes.
type Plan struct {
	// From is the recorded version, or -1 when the index records none that
	// can be read.
	From int
	// To is the version this build writes.
	To int
	// Steps is the chain to apply in place. It is empty when the index is
	// current and when the plan is destructive.
	Steps []Step
	// Destructive says the index must be discarded and built again.
	Destructive bool
	// Reason says why a rebuild is needed, when it is. It completes the
	// sentence "The index was rebuilt because ...". It is built from version
	// numbers only, never from text read out of the index.
	Reason string
}

// Current reports a plan with nothing to do.
func (p Plan) Current() bool { return !p.Destructive && len(p.Steps) == 0 }

// NewerSchemaError reports an index written by a newer build. Such an index
// is never upgraded, rebuilt, or deleted by this build.
type NewerSchemaError struct {
	Path  string
	Found string // the recorded version: digits only
	Build int    // the version this build writes
}

func (e *NewerSchemaError) Error() string {
	return fmt.Sprintf("index %s was written by a newer build of idxr (schema version %s, this build uses %d); "+
		"use the newer build, or remove the index file to rebuild it with this one", e.Path, shortVersion(e.Found), e.Build)
}

// UpgradeError reports a schema step that failed. The index is unchanged: it
// keeps the version and the rows it had.
type UpgradeError struct {
	Path string
	From int // the version the index still has
	To   int // the version of the step that failed
	Err  error
}

func (e *UpgradeError) Error() string {
	return fmt.Sprintf("index %s could not be upgraded from schema version %d: the step to version %d failed: %v; "+
		"the index was left as it was", e.Path, e.From, e.To, e.Err)
}

func (e *UpgradeError) Unwrap() error { return e.Err }

type versionKind int

const (
	versionOK      versionKind = iota
	versionTooBig              // digits, but more than any build will ever write
	versionUnusual             // not a plain decimal number
)

// maxVersionDigits bounds a version that is read as a number. A longer run of
// digits is still a number, and a newer one, so it is refused, not rebuilt.
const maxVersionDigits = 9

// parseVersion reads a recorded schema version. Only the canonical decimal
// form counts: no sign, no spaces, no leading zero. The value comes from a
// file, so nothing else is trusted to mean a version.
func parseVersion(s string) (int, versionKind) {
	if s == "" || (len(s) > 1 && s[0] == '0') {
		return 0, versionUnusual
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, versionUnusual
		}
	}
	if len(s) > maxVersionDigits {
		return 0, versionTooBig
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, versionUnusual
	}
	return v, versionOK
}

// shortVersion keeps a recorded version of absurd length out of a message.
func shortVersion(s string) string {
	if len(s) > maxVersionDigits {
		return s[:maxVersionDigits] + "..."
	}
	return s
}

// PlanUpgrade says how an index that records schema version from is brought
// to the version this build writes:
//
//   - the same version: an empty plan;
//   - an older version with a complete chain of non-destructive steps: the
//     steps, to apply in place;
//   - an older version whose chain has a destructive step or a missing one,
//     or a version that cannot be read: a destructive plan with the reason;
//   - a newer version: a *NewerSchemaError, never a rebuild. Its Path is for
//     the caller to fill in.
//
// (The design calls this Plan; a function and a type cannot share the name.)
func PlanUpgrade(from string) (Plan, error) {
	plan := Plan{From: -1, To: targetVersion}
	v, kind := parseVersion(from)
	switch kind {
	case versionTooBig:
		return plan, &NewerSchemaError{Found: from, Build: targetVersion}
	case versionUnusual:
		plan.Destructive = true
		plan.Reason = "it records no schema version this build can read"
		return plan, nil
	}
	plan.From = v
	if v > targetVersion {
		return plan, &NewerSchemaError{Found: from, Build: targetVersion}
	}
	for to := v + 1; to <= targetVersion; to++ {
		step, ok := stepTo(to)
		switch {
		case !ok:
			plan.Steps, plan.Destructive = nil, true
			plan.Reason = fmt.Sprintf("this build has no upgrade from schema version %d to %d", to-1, to)
			return plan, nil
		case step.Destructive:
			plan.Steps, plan.Destructive = nil, true
			plan.Reason = fmt.Sprintf("the change to schema version %d cannot keep the stored passages", to)
			return plan, nil
		}
		plan.Steps = append(plan.Steps, step)
	}
	return plan, nil
}

func stepTo(to int) (Step, bool) {
	for _, s := range migrations {
		if s.To == to {
			return s, true
		}
	}
	return Step{}, false
}

// checkMigrations reports a registry that could not work: steps out of order,
// a version twice, a step outside the versions this build knows, or a step
// that does nothing. A test holds the shipped registry to it.
func checkMigrations(steps []Step, target int) error {
	last := 1
	for _, s := range steps {
		switch {
		case s.To <= last:
			return fmt.Errorf("step to version %d is out of order or repeated", s.To)
		case s.To > target:
			return fmt.Errorf("step to version %d is past schema version %d", s.To, target)
		case !s.Destructive && s.Apply == nil:
			return fmt.Errorf("step to version %d does nothing", s.To)
		}
		last = s.To
	}
	return nil
}

// OpenUpgrade is Open for a run that may write: an index of an older schema
// is brought to the current one first.
//
//   - Steps that keep the stored chunks and vectors run in place, in one
//     transaction that also records the new version. A step that fails rolls
//     everything back and returns an *UpgradeError; the index keeps its
//     version and rows.
//   - When a step is destructive or missing, the index files are deleted and
//     an empty index is created. rebuilt is then the reason, a clause that
//     completes "The index was rebuilt because ...". The index is a cache, so
//     the next indexing run restores it, at the price of reading and
//     embedding everything again; the caller reports that.
//   - An index written by a newer build returns a *NewerSchemaError and is
//     left exactly as it is.
//
// The reason for a rebuild is also recorded in the new index, under
// MetaRebuildReason, until an indexing run completes: the run that rebuilds
// may be refused or interrupted before it indexes, and the run that then
// reads and embeds everything again must still be able to say why.
//
// The index is opened and planned under the open lock. Anything that changes
// it then waits for the write lock, so an index is never upgraded or removed
// under a run that is writing it; ctx interrupts that wait. Under the write
// lock it is opened and planned again, because another process may have done
// the work meanwhile.
func OpenUpgrade(ctx context.Context, path string) (s *Store, rebuilt string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	unlock, err := lockOpen(path)
	if err != nil {
		return nil, "", err
	}
	s, found, err := openAny(path)
	unlock()
	if err != nil {
		var schema *SchemaError
		if !errors.As(err, &schema) {
			return nil, "", err
		}
		found = schema.Found
	} else if found == currentVersion() {
		return s, "", nil
	} else {
		s.Close()
	}
	// Refuse a newer index before waiting for anyone: nothing will be written.
	if _, perr := PlanUpgrade(found); perr != nil {
		return nil, "", newerAt(perr, path)
	}

	writeUnlock, err := lockWrite(ctx, path)
	if err != nil {
		return nil, "", err
	}
	defer writeUnlock()
	unlock, err = lockOpen(path)
	if err != nil {
		return nil, "", err
	}
	// The open lock is held while the index is opened and while its files
	// are removed and created again. It is not held while steps run: every
	// writer takes the write lock first, and a process that only opens the
	// index should be refused or wait where it can be interrupted, not hang
	// on the open lock for as long as a step takes.
	opened := false
	release := func() {
		if !opened {
			opened = true
			unlock()
		}
	}
	defer release()

	s, found, err = openAny(path)
	if err != nil {
		var schema *SchemaError
		if !errors.As(err, &schema) {
			return nil, "", err
		}
		found = schema.Found
		s = nil
	} else if found == currentVersion() {
		// Another process upgraded or rebuilt it while this one waited.
		return s, "", nil
	}
	plan, perr := PlanUpgrade(found)
	if perr != nil {
		closeStore(s)
		return nil, "", newerAt(perr, path)
	}
	if !plan.Destructive {
		release()
		if err := s.upgrade(ctx, plan); err != nil {
			s.Close()
			return nil, "", err
		}
		return s, "", nil
	}

	closeStore(s)
	// The log goes first. A process killed part way then leaves the old
	// database without its log, which is still a consistent database of the
	// old version; the other order would leave a new database next to the
	// log of the old one.
	for _, suffix := range []string{"-wal", "-shm", ""} {
		if rerr := os.Remove(path + suffix); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return nil, "", fmt.Errorf("remove outdated index: %w", rerr)
		}
	}
	if s, err = open(path); err != nil {
		return nil, "", err
	}
	// The reason stays with the new index until a run has reported it.
	if err := s.SetMeta(MetaRebuildReason, plan.Reason); err != nil {
		s.Close()
		return nil, "", fmt.Errorf("record the rebuild: %w", err)
	}
	return s, plan.Reason, nil
}

func closeStore(s *Store) {
	if s != nil {
		s.Close()
	}
}

// newerAt fills in the path of a *NewerSchemaError from PlanUpgrade.
func newerAt(err error, path string) error {
	var newer *NewerSchemaError
	if errors.As(err, &newer) {
		newer.Path = path
	}
	return err
}

// upgrade applies a non-destructive plan in one transaction that also records
// the new version. Any failure, a cancelled ctx, or a panic in a step rolls
// the whole chain back.
func (s *Store) upgrade(ctx context.Context, plan Plan) (err error) {
	fail := func(to int, cause error) error {
		return &UpgradeError{Path: s.path, From: plan.From, To: to, Err: cause}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(plan.From+1, err)
	}
	defer tx.Rollback()

	for _, step := range plan.Steps {
		if step.Apply == nil {
			return fail(step.To, errors.New("the step does nothing"))
		}
		if err := applyStep(ctx, tx, step); err != nil {
			return fail(step.To, err)
		}
	}
	// A step must not leave a chunk without its file or a vector without its
	// chunk. Foreign keys are not enforced on rows a step rewrites with them
	// deferred, so they are checked before the version is recorded.
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fail(plan.To, err)
	}
	broken := rows.Next()
	rerr := rows.Err()
	if cerr := rows.Close(); rerr == nil {
		rerr = cerr
	}
	if rerr != nil {
		// A check that could not run has not shown the rows to be sound.
		return fail(plan.To, rerr)
	}
	if broken {
		return fail(plan.To, errors.New("the steps left rows that refer to missing rows"))
	}
	// The version is replaced only where it is still the one that was
	// planned for, so a plan is never applied to an index it was not made for.
	res, err := tx.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = ? AND value = ?`,
		strconv.Itoa(plan.To), MetaSchemaVersion, strconv.Itoa(plan.From))
	if err != nil {
		return fail(plan.To, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fail(plan.To, errors.New("the recorded schema version changed during the upgrade"))
	}
	if err := tx.Commit(); err != nil {
		return fail(plan.To, err)
	}
	// An index this build keeps using is in write-ahead-log mode.
	s.useWAL()
	return nil
}

// applyStep runs one step and turns a panic in it into an error, so the
// transaction is rolled back and the failure is reported like any other.
func applyStep(ctx context.Context, tx *sql.Tx, step Step) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the step panicked: %s", strings.TrimSpace(fmt.Sprint(r)))
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	return step.Apply(ctx, tx)
}
