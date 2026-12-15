package pgsource

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// run is one sync. It holds the state in memory, works on that, and writes
// each change through as it is made; a dry run makes no change at all.
type run struct {
	ctx  context.Context
	opts Options
	res  *Result
	dry  bool

	st  *state  // nil in a dry run of a folder with no state
	dir *folder // nil in a dry run with no folder

	rows   map[string]*objectRow
	order  []string          // identities, in the order first written
	byFile map[string]string // file path to identity
	// accounted are the paths this run has dealt with: removed, left in
	// place, or named in a problem. They are not strangers.
	accounted map[string]bool
	// claimed are the files a dry run would take into the state.
	claimed map[string]bool
	// vacated are the files a dry run would have removed by now: they are
	// still on disk, and a real run would find their names free.
	vacated map[string]bool

	// failed counts the problems that are about an object, for the record
	// of the last run, and failedObjects names them.
	failed        int
	firstError    string
	failedObjects map[string]bool
}

// scrub removes the password from text that is generated, recorded, or
// reported.
func (r *run) scrub(text string) string {
	if r.opts.Scrub != nil {
		return r.opts.Scrub(text)
	}
	return text
}

func (r *run) problem(text string) {
	r.res.Problems = append(r.res.Problems, oneLine(r.scrub(text), 2*maxErrorRunes))
}

// label is an identity as a problem names it. An identity is as long as
// the argument list of a function; a problem line is not, and its reason
// must not be what is cut.
func label(identity string) string {
	const limit = 160
	rs := []rune(identity)
	if len(rs) <= limit {
		return identity
	}
	return string(rs[:limit]) + "…"
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Sync reads the catalog and brings the managed folder up to date. An
// object that fails is a line in Result.Problems and the run goes on; the
// error is only a run that could not be made, was stopped, or was
// interrupted.
func Sync(ctx context.Context, opts Options) (Result, error) {
	res := Result{Problems: []string{}}
	if opts.Catalog == nil || opts.Connection == "" || opts.Database == "" {
		return res, ErrNotSetUp
	}
	if opts.Samples < 0 || opts.Samples > MaxSamples {
		return res, fmt.Errorf("the number of sample rows %d is not from 0 to %d", opts.Samples, MaxSamples)
	}
	// The folder is looked at before anything is asked of the database, and
	// nothing is created before the connection is known to work.
	dir, exists, err := locate(opts.Parent, opts.Name, false, false)
	if err != nil {
		return res, err
	}
	// A folder copied from another database is refused before the lock is
	// made, and before the database is asked anything, so a refusal cannot
	// leave a new hidden file behind. The check is repeated after the lock
	// for a state that appears in between.
	if exists {
		if err := refuseOtherConnection(ctx, dir, opts.Connection); err != nil {
			return res, err
		}
	}
	if err := opts.Catalog.Verify(ctx); err != nil {
		return res, err
	}
	r := &run{
		ctx: ctx, opts: opts, res: &res, dry: opts.DryRun,
		rows: map[string]*objectRow{}, byFile: map[string]string{}, claimed: map[string]bool{}, vacated: map[string]bool{},
		accounted: map[string]bool{}, failedObjects: map[string]bool{},
	}
	switch {
	case r.dry && !exists:
		// Nothing to read, and nothing is made.
	case r.dry:
		st, err := openStateReadOnly(dir)
		switch {
		case errors.Is(err, errNoState):
			res.Notes = append(res.Notes, "The folder holds no state. A sync would make a new one, keep the object files it can match to an object, and remove nothing.")
		case isDamage(err):
			res.Notes = append(res.Notes, "The db state cannot be read. A sync would move it aside, make a new one, keep the object files it can match to an object, and remove nothing.")
		case err != nil:
			return res, err
		default:
			r.st = st
			defer st.Close()
		}
		if r.dir, err = openFolder(opts.Parent, opts.Name); err != nil {
			return res, err
		}
		defer r.dir.Close()
	default:
		if dir, _, err = locate(opts.Parent, opts.Name, true, opts.CreateParent); err != nil {
			return res, err
		}
		// The folder is opened and held. A state from a newer build is
		// refused before the lock is made or the state is changed.
		if r.dir, err = openFolder(opts.Parent, opts.Name); err != nil {
			return res, err
		}
		defer r.dir.Close()
		if err := r.dir.still(); err != nil {
			return res, err
		}
		if err := refuseNewerState(dir); err != nil {
			return res, err
		}
		// The lock is opened inside the verified folder that is held open.
		unlock, err := tryLock(r.dir.root, lockName)
		if err != nil {
			return res, err
		}
		defer unlock()
		// SQLite needs a path, so the state is opened by path after the
		// folder is checked again and checked once more after it opens. A
		// swap of the folder for a link between this check and the state
		// open is the remaining window, as in web and gdocs.
		if err := r.dir.still(); err != nil {
			return res, err
		}
		st, rebuilt, moved, err := openState(dir, opts.now())
		if err != nil {
			return res, err
		}
		r.st, res.Rebuilt = st, rebuilt
		defer st.Close()
		if err := r.dir.still(); err != nil {
			return res, err
		}
		if moved != "" {
			res.Problems = append(res.Problems, "The db state could not be read and was moved to "+moved+
				"; a new one was made. No file was removed.")
		}
	}
	// The state belongs to one database. Files copied from another are not
	// this database's to replace or remove.
	if r.st != nil {
		recorded, err := r.st.meta(ctx, metaConnection)
		if err != nil {
			return res, err
		}
		switch {
		case recorded != "" && recorded != opts.Connection:
			return res, &ConnectionError{Configured: opts.Connection, Found: oneLine(recorded, 600)}
		case recorded == "" && !r.dry:
			if err := r.st.setMeta(ctx, metaConnection, opts.Connection); err != nil {
				return res, err
			}
		}
	}

	err = r.sync()
	res.Objects = len(r.rows)
	if !r.dry {
		// The end of the run is recorded even when it was interrupted.
		last := ""
		switch {
		case err != nil && ctx.Err() != nil:
			last = "The last sync was interrupted."
		case err != nil:
			last = oneLine("The last sync stopped: "+r.scrub(err.Error()), maxErrorRunes)
		case r.failed == 1:
			last = oneLine(r.firstError, maxErrorRunes)
		case r.failed > 1:
			last = oneLine(fmt.Sprintf("%d objects had a problem; the first: %s", r.failed, r.firstError), maxErrorRunes)
		}
		if ferr := r.st.finish(context.WithoutCancel(ctx), opts.now(), err == nil, last); ferr != nil && err == nil {
			err = ferr
		}
	}
	return res, err
}

// refuseNewerState refuses a state from a newer build without taking the
// lock or changing the state file. A state that is absent, damaged, or
// unreadable is left to the normal path, which reports it in its own way.
func refuseNewerState(dir string) error {
	st, err := openStateReadOnly(dir)
	if err != nil {
		var newer *NewerStateError
		if errors.As(err, &newer) {
			return err
		}
		return nil
	}
	defer st.Close()
	return nil
}

// refuseOtherConnection reports the state in dir as another database's,
// without taking the lock and without writing anything. A state that is
// absent, damaged, or unreadable is left to the normal path, which reports
// it in its own way.
func refuseOtherConnection(ctx context.Context, dir, connection string) error {
	st, err := openStateReadOnly(dir)
	if err != nil {
		return nil
	}
	defer st.Close()
	recorded, err := st.meta(ctx, metaConnection)
	if err != nil || recorded == "" || recorded == connection {
		return nil
	}
	return &ConnectionError{Configured: connection, Found: oneLine(recorded, 600)}
}

func (r *run) sync() error {
	if err := r.load(); err != nil {
		return err
	}
	if !r.dry {
		if err := r.dir.cleanTemps(); err != nil {
			return err
		}
	}
	// The whole catalog is read before any file is touched. A read that
	// fails, or is interrupted, has removed and written nothing.
	snap, err := r.opts.Catalog.Read(r.ctx, r.opts.Samples)
	if err != nil {
		if r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		return fmt.Errorf("the catalog could not be read, so no file was changed: %w", err)
	}
	if snap == nil {
		return errors.New("the catalog could not be read, so no file was changed: no snapshot was returned")
	}
	if n := len(snap.Relations) + len(snap.Functions) + len(snap.Types) + len(snap.Extensions); n > MaxObjects {
		return fmt.Errorf("the database lists %d objects, more than the %d a sync copies, so no file was changed", n, MaxObjects)
	}
	objs := objects(snap)
	r.res.Listed = len(objs)
	listed := make(map[string]bool, len(objs))
	for _, o := range objs {
		listed[o.identity] = true
	}

	// Removals first: they need only the listing, which is complete, and
	// they free the names of the objects that are gone.
	if err := r.removeAbsent(listed); err != nil {
		return err
	}

	// An object whose file name is still held by another object's file
	// waits: that object may move in this run. The rounds end when one
	// places nothing; what is left then fails.
	pending := objs
	done := 0
	for round := 0; len(pending) > 0; round++ {
		var waiting []*object
		for _, o := range pending {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			wait, err := r.object(o, false)
			if err != nil {
				return err
			}
			if wait {
				waiting = append(waiting, o)
				continue
			}
			done++
			if r.opts.Progress != nil {
				r.opts.Progress(Progress{Done: done, Total: len(objs)})
			}
		}
		if len(waiting) == len(pending) {
			for _, o := range waiting {
				if _, err := r.object(o, true); err != nil {
					return err
				}
			}
			break
		}
		pending = waiting
	}
	for _, o := range objs {
		if r.failedObjects[o.identity] {
			continue
		}
		if o.sampled {
			r.res.Sampled++
		}
		if o.sampleError != "" {
			r.problem(label(o.identity) + ": its rows could not be sampled (" + o.sampleError + "), so its file holds no sample rows")
		}
	}
	return r.strangers()
}

// load reads the state into memory. A row that names a file no run could
// have written for it is dropped, and its file is left alone.
func (r *run) load() error {
	if r.st == nil {
		return nil
	}
	rows, err := r.st.objects(r.ctx)
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		if row.Identity == "" || row.Identity != oneLine(row.Identity, len(row.Identity)) ||
			!strings.HasPrefix(row.Identity, row.Kind+" ") || !validPath(row.File, row.Kind) || r.byFile[row.File] != "" {
			r.problem("The state held an object record that this tool did not write (" + label(row.Identity) +
				"); the record was dropped and no file was touched.")
			if !r.dry {
				if err := r.st.deleteObject(r.ctx, row.Identity); err != nil {
					return err
				}
			}
			continue
		}
		r.rows[row.Identity] = row
		r.order = append(r.order, row.Identity)
		r.byFile[row.File] = row.Identity
	}
	return nil
}

// removeAbsent removes the file and the row of every recorded object the
// catalog does not hold.
func (r *run) removeAbsent(listed map[string]bool) error {
	kept := r.order[:0:0]
	for _, id := range r.order {
		row := r.rows[id]
		if listed[id] {
			kept = append(kept, id)
			continue
		}
		// A directory on the way that is a link, or is not a directory, is
		// not gone through: the file and the record stay.
		if r.dir != nil {
			if err := r.dir.blocked(row.File); err != nil {
				r.problem(label(id) + ": its file " + row.File + " could not be removed: " + describe(err))
				r.accounted[row.File] = true
				kept = append(kept, id)
				continue
			}
		}
		// The record alone is not enough to remove a file: the state can be
		// edited, and a name of the generated form can be a file of the
		// person's own. The file has to say it is that object.
		mine := r.ours(row.File, id)
		gone := false
		if !r.dry {
			if mine {
				if err := r.dir.remove(row.File, row.Kind); err != nil {
					r.problem(label(id) + ": its file " + row.File + " could not be removed: " + describe(err))
					kept = append(kept, id)
					continue
				}
				gone = true
			}
			if err := r.st.deleteObject(r.ctx, id); err != nil {
				return err
			}
		}
		delete(r.rows, id)
		delete(r.byFile, row.File)
		if !gone {
			// The file is still there: a dry run would remove it, and one
			// that is not ours is left and named below. Either way this run
			// has accounted for it, so it is not a stranger.
			r.accounted[row.File] = true
			if r.dry && mine {
				r.vacated[row.File] = true
			}
		}
		if !mine {
			r.problem(label(id) + ": the file " + row.File + notOurs + "; its record was dropped")
			continue
		}
		r.res.Removed++
	}
	r.order = kept
	return nil
}

// fail records that one object could not be copied. Its file and its row
// stay as they are; the row, when there is one, keeps the reason for the
// next run.
func (r *run) fail(o *object, row *objectRow, reason string) error {
	text := oneLine(r.scrub(label(o.identity)+": "+reason), 2*maxErrorRunes)
	r.res.Problems = append(r.res.Problems, text)
	r.res.Failed++
	r.failedObjects[o.identity] = true
	if r.failed++; r.failed == 1 {
		r.firstError = text
	}
	if row != nil && !r.dry {
		row.Status, row.Error = statusFailed, oneLine(r.scrub(reason), maxErrorRunes)
		return r.st.putObject(r.ctx, *row)
	}
	return nil
}

const notOurs = " is not the file this tool wrote for the object any more (its header does not name the object), so it was left alone"

const inTheWay = "a file named %s that this tool did not write is in the folder, so the object was not written and the file was left alone"

// present reports whether anything is at the path. In a dry run, a file
// that a real run would have removed by now is not there.
func (r *run) present(file string) bool {
	return r.dir != nil && !r.vacated[file] && r.dir.present(file)
}

// ours reports whether the file a record names may be replaced or removed
// for the object: there is no such file, or it is a regular file whose
// header has the form and names that object.
func (r *run) ours(file, identity string) bool {
	if !r.present(file) {
		return true
	}
	return r.names(file, identity)
}

// names reports whether the file at the path is a regular file whose
// header names the object. It is what makes a file the state does not
// record the one a lost state wrote: the path already agrees, because it is
// the one the object generates.
func (r *run) names(file, identity string) bool {
	data, err := r.dir.read(file)
	if err != nil {
		return false
	}
	got, ok := parseHeader(data)
	return ok && got == identity
}

// holds reports whether the file at the path has exactly this content.
func (r *run) holds(file, hash string) bool {
	if r.dir == nil {
		return false
	}
	data, err := r.dir.read(file)
	return err == nil && contentHash(data) == hash
}

// object brings one listed object up to date. wait is true when its file
// name is held by another object's file and final is false: the caller
// tries again after the other objects.
func (r *run) object(o *object, final bool) (wait bool, err error) {
	row := r.rows[o.identity]
	if o.file == "" || !validPath(o.file, o.kind) {
		return false, r.fail(o, row, "no file name could be made for it, so it was not written")
	}
	content, rerr := o.render(r.opts.Database, o.identity)
	if rerr != nil {
		kept := ""
		if row != nil {
			kept = "; its old copy was kept"
		}
		return false, r.fail(o, row, "it could not be rendered: "+rerr.Error()+kept)
	}
	// The configured database password is removed before the content is
	// hashed or written, so no generated file can hold it.
	content = []byte(r.scrub(string(content)))
	hash := contentHash(content)
	target := o.file
	// A directory on the way that is a link, or is not a directory, is not
	// written through.
	if r.dir != nil {
		if err := r.dir.blocked(target); err != nil {
			return false, r.fail(o, row, "its file "+target+" cannot be written: "+describe(err))
		}
	}

	// The object is written to a name that is free, to the row's own file
	// while its header still names the object, or to a file a lost state
	// wrote for this object; anything else at the name is someone's file
	// and is left.
	adopt, same := false, false
	if row != nil && row.File == target {
		switch {
		case r.holds(target, hash):
			// The file is what the catalog gives. The row follows a hash
			// that was edited, a failure that is over, and a new object ID.
			r.res.Unchanged++
			if !r.dry && (row.Hash != hash || row.Status != statusOK || row.OID != o.oid || row.Schema != o.schema || row.Name != o.name) {
				next := *row
				next.Hash, next.Status, next.Error, next.OID, next.Schema, next.Name = hash, statusOK, "", o.oid, o.schema, o.name
				if err := r.st.putObject(r.ctx, next); err != nil {
					return false, err
				}
				r.rows[o.identity] = &next
			}
			return false, nil
		case !r.ours(target, o.identity):
			return false, r.fail(o, row, "the file "+target+notOurs)
		}
	} else {
		if owner := r.byFile[target]; owner != "" && owner != o.identity {
			if !final {
				return true, nil
			}
			return false, r.fail(o, row, "its file name "+target+" is the name of the file of "+label(owner)+", so it was not written")
		}
		if r.present(target) {
			// The file is named here, once; strangers must skip it. A run
			// that fails before the row is written has still accounted for
			// it.
			r.accounted[target] = true
			if !r.names(target, o.identity) {
				return false, r.fail(o, row, fmt.Sprintf(inTheWay, target))
			}
			adopt = true
			same = r.holds(target, hash)
		}
	}
	if r.dry {
		if adopt {
			r.claimed[target] = true
			r.res.Adopted++
		}
		if row != nil && row.File != target {
			// A real run moves the object here and frees its old name, which
			// an object that waits for it then takes. The dry run follows
			// that in memory, so it reports what the real run would do.
			if r.ours(row.File, o.identity) {
				r.vacated[row.File] = true
			}
			delete(r.byFile, row.File)
			r.accounted[row.File] = true
			moved := *row
			moved.File = target
			r.rows[o.identity] = &moved
		}
		r.byFile[target] = o.identity
		switch {
		case same:
			r.res.Unchanged++
		case row == nil && !adopt:
			r.res.Added++
			r.res.Written++
		default:
			r.res.Updated++
			r.res.Written++
		}
		return false, nil
	}

	if !same {
		if err := r.dir.write(target, o.kind, content); err != nil {
			kept := ""
			if row != nil {
				kept = "; its old copy was kept"
			}
			return false, r.fail(o, row, "its file "+target+" could not be written: "+describe(err)+kept)
		}
	}
	// The state is changed only now that the file is there. A moved object
	// loses its old file first: a run that stops between the two leaves a
	// file the next run takes back, and never a record of a file that is
	// not this object's.
	if row != nil && row.File != target {
		removed := false
		if !r.ours(row.File, o.identity) {
			r.problem(label(o.identity) + ": its old file " + row.File + notOurs)
		} else if err := r.dir.remove(row.File, row.Kind); err != nil {
			r.problem(label(o.identity) + ": its old file " + row.File + " could not be removed: " + describe(err))
		} else {
			removed = true
		}
		delete(r.byFile, row.File)
		if !removed {
			// The old file stays; it was named above, so strangers must not
			// name it again.
			r.accounted[row.File] = true
		}
	}
	next := objectRow{Identity: o.identity, Kind: o.kind, Schema: o.schema, Name: o.name, File: target, Hash: hash,
		OID: o.oid, SyncedNS: r.opts.now().UnixNano(), Status: statusOK}
	if err := r.st.putObject(r.ctx, next); err != nil {
		return false, err
	}
	if row == nil {
		r.order = append(r.order, o.identity)
	}
	r.rows[o.identity] = &next
	r.byFile[target] = o.identity
	switch {
	case adopt:
		r.res.Adopted++
		fallthrough
	case row != nil:
		if same {
			r.res.Unchanged++
		} else {
			r.res.Updated++
			r.res.Written++
		}
	default:
		r.res.Added++
		r.res.Written++
	}
	return false, nil
}

// describe is a file error as a problem shows it. A path error names the
// file by its path inside the folder, which the problem names already; what
// is left is the operation and the reason.
func describe(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	return err.Error()
}

// strangers names, once, the entries of the folder that the state does not
// record. They are never written or removed.
func (r *run) strangers() error {
	if r.dir == nil {
		return nil
	}
	names, _, err := r.dir.list()
	if err != nil {
		return err
	}
	if r.dir.truncated {
		r.problem(fmt.Sprintf("The folder holds more than %d entries; the rest were not looked at.", maxFolderEntries))
	}
	var left []string
	for _, name := range names {
		if r.byFile[name] == "" && !r.claimed[name] && !r.accounted[name] {
			left = append(left, name)
		}
	}
	if len(left) == 0 {
		return nil
	}
	shown, more := left, ""
	if len(shown) > 20 {
		more = fmt.Sprintf(", and %d more", len(shown)-20)
		shown = shown[:20]
	}
	r.problem(count(len(left), "entry in the folder was", "entries in the folder were") +
		" not written by this tool and left alone: " + strings.Join(shown, ", ") + more + ".")
	return nil
}

// ReadStatus reads the state without writing anything: no folder, no state,
// and no lock are made, and nothing is asked of the database. Before the
// first sync it is the zero Status.
func ReadStatus(ctx context.Context, opts Options) (Status, error) {
	var out Status
	dir, exists, err := locate(opts.Parent, opts.Name, false, false)
	if err != nil || !exists {
		return out, err
	}
	st, err := openStateReadOnly(dir)
	if errors.Is(err, errNoState) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer st.Close()
	if out.Objects, out.Failed, err = st.counts(ctx); err != nil {
		return out, err
	}
	if out.LastSync, err = st.lastSync(ctx); err != nil {
		return out, err
	}
	if out.LastError, err = st.meta(ctx, metaLastError); err != nil {
		return out, err
	}
	out.Connection, err = st.meta(ctx, metaConnection)
	return out, err
}
