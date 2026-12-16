package gdocs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// maxStreak is the number of documents in a row that may fail because
// Drive did not answer, or answered with a rate limit or a server error,
// before the run stops: the rest would fail the same way, one wait each.
const maxStreak = 5

// run is one sync. It holds the state in memory, works on that, and writes
// each change through as it is made; a dry run makes no change at all.
type run struct {
	tree
	opts Options
	res  *Result
	dry  bool

	st  *state  // nil in a dry run of a folder with no state
	dir *folder // nil in a dry run of a workspace with no folder

	rows   map[string]*docRow
	order  []string          // document IDs, in the order first written
	byFile map[string]string // file name to document ID
	// accounted are the file names this run has dealt with: removed, left
	// in place, or named in a problem. They are not strangers.
	accounted map[string]bool

	// failed counts the problems that are about a document, for the record
	// of the last run. streak counts the failures in a row that say Drive
	// is not answering.
	failed     int
	firstError string
	streak     int
	// claimed are the files a dry run would take into the state.
	claimed map[string]bool
}

// tree reads the Drive folder path of a file, reading each ancestor once a
// run. Both the Docs pass and the PDF pass use one.
type tree struct {
	ctx   context.Context
	drive *drive

	rootID  string
	folders map[string]*driveFolder // by ID; a nil entry cannot be read
}

func newTree(ctx context.Context, d *drive) tree {
	return tree{ctx: ctx, drive: d, folders: map[string]*driveFolder{}}
}

// driveFolder is what the path of a document needs from one of its
// ancestors.
type driveFolder struct {
	name   string
	parent string
}

func (r *run) problem(text string) {
	r.res.Problems = append(r.res.Problems, oneLine(text, 2*maxErrorRunes))
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// stops reports an error that ends the run instead of one document: the
// run was interrupted, or Google refused the grant.
func stops(err error) bool {
	var grant *GrantError
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &grant)
}

// unreachable reports an error that says Drive is not answering, as against
// one about the document asked for.
func unreachable(err error) bool {
	var ne *netError
	var api *apiError
	return errors.As(err, &ne) || (errors.As(err, &api) && api.transient())
}

// Sync lists the owned Google Docs and brings the Google Docs folder up to
// date. A document that fails is a line in Result.Problems and the run goes
// on; the error is only a run that could not be made, was stopped, or was
// interrupted.
func Sync(ctx context.Context, opts Options) (Result, error) {
	res := Result{Problems: []string{}}
	if opts.ClientID == "" || opts.Account == "" || opts.Grant.ClientSecret == "" || opts.Grant.RefreshToken == "" {
		return res, ErrNoGrant
	}
	ep, err := opts.Endpoints.resolve()
	if err != nil {
		return res, err
	}
	// The folder is looked at before anything is asked of Google, and the
	// grant is tried before anything is created.
	dir, exists, err := docsFolder(opts.Root, false)
	if err != nil {
		return res, err
	}
	client := newClient(opts.Transport)
	tk := newTokens(opts, ep, client)
	if _, err := tk.token(ctx, false); err != nil {
		return res, err
	}
	r := &run{
		tree: newTree(ctx, newDrive(ep.DriveURL, client, opts.Version, opts.Wait, tk.token, tk.scrub)),
		opts: opts, res: &res, dry: opts.DryRun,
		rows: map[string]*docRow{}, byFile: map[string]string{}, claimed: map[string]bool{},
		accounted: map[string]bool{},
	}
	// The grant must be the configured account's: the keyring entry is
	// named after the account, but what it holds is Google's to say. A
	// grant of another account would list other documents, and every file
	// here would look deleted.
	granted, err := r.drive.about(ctx)
	if err != nil {
		return res, fmt.Errorf("the account of the grant could not be read, so nothing was changed: %w", err)
	}
	if !strings.EqualFold(granted, opts.Account) {
		return res, &AccountError{Configured: opts.Account, Found: oneLine(granted, 254)}
	}
	switch {
	case r.dry && !exists:
		// Nothing to read, and nothing is made.
	case r.dry:
		st, err := openStateReadOnly(dir)
		switch {
		case errors.Is(err, errNoState):
			res.Notes = append(res.Notes, "The Google Docs folder holds no state. A sync would make a new one, keep the document files it can match to a document, and remove nothing.")
		case isDamage(err):
			res.Notes = append(res.Notes, "The google state cannot be read. A sync would move it aside, make a new one, keep the document files it can match to a document, and remove nothing.")
		case err != nil:
			return res, err
		default:
			r.st = st
			defer st.Close()
		}
		if r.dir, err = openFolder(opts.Root); err != nil {
			return res, err
		}
		defer r.dir.Close()
	default:
		if dir, _, err = docsFolder(opts.Root, true); err != nil {
			return res, err
		}
		// A folder copied from another account is refused before the lock is
		// made, so a refusal cannot leave a new hidden file behind. When the
		// lock is already there, the check after it is enough: a refusal
		// adds nothing. The check is repeated after the lock for a state that
		// appears in between.
		if _, err := os.Lstat(filepath.Join(dir, lockName)); errors.Is(err, os.ErrNotExist) {
			if err := refuseOtherAccount(ctx, dir, opts.Account); err != nil {
				return res, err
			}
		}
		// The folder is opened and held before the lock and the state are
		// reached by its path, and looked at again after: an entry swapped
		// for a link in between is refused before any document is touched.
		if r.dir, err = openFolder(opts.Root); err != nil {
			return res, err
		}
		defer r.dir.Close()
		unlock, err := tryLock(filepath.Join(dir, lockName))
		if err != nil {
			return res, err
		}
		defer unlock()
		st, rebuilt, moved, err := openState(dir, opts.now())
		if err != nil {
			return res, err
		}
		r.st, res.Rebuilt = st, rebuilt
		defer st.Close()
		if err := r.dir.still(opts.Root); err != nil {
			return res, err
		}
		if moved != "" {
			res.Problems = append(res.Problems, "The google state could not be read and was moved to "+moved+
				"; a new one was made. No file was removed.")
		}
	}
	// The state belongs to one account. Documents copied from another are
	// not this account's to remove.
	if r.st != nil {
		recorded, err := r.st.meta(ctx, metaAccount)
		if err != nil {
			return res, err
		}
		switch {
		case recorded != "" && !strings.EqualFold(recorded, opts.Account):
			return res, &AccountError{Configured: opts.Account, Found: oneLine(recorded, 254), InState: true}
		case recorded == "" && !r.dry:
			if err := r.st.setMeta(ctx, metaAccount, strings.ToLower(opts.Account)); err != nil {
				return res, err
			}
		}
	}

	err = r.sync()
	res.Documents = len(r.rows)
	if !r.dry {
		// The end of the run is recorded even when it was interrupted.
		last := ""
		switch {
		case err != nil && ctx.Err() != nil:
			last = "The last sync was interrupted."
		case err != nil:
			last = oneLine("The last sync stopped: "+tk.scrub(err.Error()), maxErrorRunes)
		case r.failed == 1:
			last = oneLine(r.firstError, maxErrorRunes)
		case r.failed > 1:
			last = oneLine(fmt.Sprintf("%d documents had a problem; the first: %s", r.failed, r.firstError), maxErrorRunes)
		case res.Incomplete:
			last = "The last listing was not complete, so no file was removed."
		}
		if ferr := r.st.finish(context.WithoutCancel(ctx), opts.now(), err == nil, last); ferr != nil && err == nil {
			err = ferr
		}
	}
	return res, err
}

// refuseOtherAccount reports the state in dir as another account's, without
// taking the lock and without writing anything. A state that is absent,
// damaged, or unreadable is left to the normal path, which reports it in its
// own way.
func refuseOtherAccount(ctx context.Context, dir, account string) error {
	return refuseOtherAccountOf(ctx, docsState, Folder, dir, account)
}

// refuseOtherAccountOf is refuseOtherAccount for the state of kind k in the
// managed folder name.
func refuseOtherAccountOf(ctx context.Context, k *stateKind, name, dir, account string) error {
	st, err := openStateReadOnlyOf(k, dir)
	if err != nil {
		return nil
	}
	defer st.Close()
	recorded, err := st.meta(ctx, metaAccount)
	if err != nil || recorded == "" || strings.EqualFold(recorded, account) {
		return nil
	}
	return &AccountError{Configured: account, Found: oneLine(recorded, 254), InState: true, Folder: name}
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
	docs, complete, err := r.listing()
	if err != nil {
		return err
	}
	r.res.Listed, r.res.Incomplete = len(docs), !complete
	listed := make(map[string]bool, len(docs))
	for _, d := range docs {
		listed[d.ID] = true
	}

	// Removals first: they need only the listing. A document that is not
	// in a complete listing is trashed, deleted, or no longer owned. A
	// listing that is not complete says nothing about what is gone.
	if complete {
		if err := r.removeAbsent(listed); err != nil {
			return err
		}
	} else {
		r.problem("The Drive listing was not complete, so no file was removed on this run.")
	}

	if len(docs) > 0 {
		if err := r.findRoot(); err != nil {
			return err
		}
	}
	for i, d := range docs {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if err := r.document(d, i+1, len(docs)); err != nil {
			return err
		}
		if r.streak >= maxStreak {
			return fmt.Errorf("%d documents in a row could not be fetched, so the run stopped; the last: %s", r.streak, r.firstStreak())
		}
	}
	return r.strangers()
}

// firstStreak is the problem of the last document that failed.
func (r *run) firstStreak() string {
	if n := len(r.res.Problems); n > 0 {
		return r.res.Problems[n-1]
	}
	return "Drive did not answer"
}

// load reads the state into memory. A row that names a file no run could
// have written for it is dropped, and its file is left alone.
func (r *run) load() error {
	if r.st == nil {
		return nil
	}
	rows, err := r.st.docs(r.ctx)
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		if !documentID.MatchString(row.ID) || !generatedName.MatchString(row.File) || row.File != fileName(row.Name, row.ID) ||
			r.byFile[row.File] != "" {
			r.problem("The state held a document record that this tool did not write (" + row.ID + "); the record was dropped and no file was touched.")
			if !r.dry {
				if err := r.st.deleteDoc(r.ctx, row.ID); err != nil {
					return err
				}
			}
			continue
		}
		r.rows[row.ID] = row
		r.order = append(r.order, row.ID)
		r.byFile[row.File] = row.ID
	}
	return nil
}

// listing reads every page of the owned, non-trashed Google Docs. complete
// is false when Drive says the search did not cover everything, or when the
// listing is longer than a run reads: nothing may then be removed. An error
// is a listing that failed, on any page.
func (r *run) listing() (docs []driveFile, complete bool, err error) {
	return r.listAll(docsListing, r.problem)
}

// listKind is what one listing asks Drive for, and how its problems name
// the files.
type listKind struct {
	query, fields, mime string
	// one and many name one listed file and several, as in "listed
	// document has"; plural names them in "more than N documents".
	one, many, plural string
}

var docsListing = listKind{query: listQuery, fields: listFields, mime: docMime,
	one: "listed document has", many: "listed documents have", plural: "documents"}

// listAll reads every page of the listing k, as listing does for the Google
// Docs.
func (t *tree) listAll(k listKind, problem func(string)) (docs []driveFile, complete bool, err error) {
	complete = true
	seen := map[string]bool{}
	tokens := map[string]bool{}
	token := ""
	skipped := 0
	for page := 1; ; page++ {
		p, err := t.drive.list(t.ctx, k.query, k.fields, token)
		if err != nil {
			return nil, false, fmt.Errorf("the Drive listing failed, so nothing was changed: %w", err)
		}
		if p.IncompleteSearch {
			complete = false
		}
		for _, f := range *p.Files {
			// The query asks for owned, non-trashed Google Docs. What comes
			// back is checked again: a file of another kind, a trashed one,
			// or one owned by someone else is never copied.
			if f.MimeType != k.mime || f.Trashed || (f.OwnedByMe != nil && !*f.OwnedByMe) {
				continue
			}
			if !documentID.MatchString(f.ID) {
				skipped++
				continue
			}
			if seen[f.ID] {
				continue
			}
			if len(docs) >= MaxDocuments {
				complete = false
				continue
			}
			seen[f.ID] = true
			docs = append(docs, f)
		}
		token = p.NextPageToken
		if token == "" {
			break
		}
		if tokens[token] || page >= maxPages {
			// A listing that goes round, or never ends, is not one to
			// remove anything by.
			complete = false
			break
		}
		tokens[token] = true
	}
	if skipped > 0 {
		problem(count(skipped, k.one, k.many) + " an ID this tool does not accept, and was skipped.")
	}
	if !complete && len(docs) >= MaxDocuments {
		problem(fmt.Sprintf("The account lists more than %d %s; the rest were not copied.", MaxDocuments, k.plural))
	}
	return docs, complete, nil
}

// removeAbsent removes the file and the row of every recorded document the
// listing does not hold.
func (r *run) removeAbsent(listed map[string]bool) error {
	kept := r.order[:0:0]
	for _, id := range r.order {
		row := r.rows[id]
		if listed[id] {
			kept = append(kept, id)
			continue
		}
		// The record alone is not enough to remove a file: the state can be
		// edited, and a name of the generated form can be a file of the
		// person's own. The file has to say it is that document.
		mine := r.ours(row.File, id)
		gone := false
		if !r.dry {
			if mine {
				if err := r.dir.remove(row.File); err != nil {
					r.problem(shown(row.Name) + ": its file " + row.File + " could not be removed: " + err.Error())
					kept = append(kept, id)
					continue
				}
				gone = true
			}
			if err := r.st.deleteDoc(r.ctx, id); err != nil {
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
		}
		if !mine {
			r.problem(shown(row.Name) + ": the file " + row.File + notOurs + "; its record was dropped")
			continue
		}
		r.res.Removed++
	}
	r.order = kept
	return nil
}

// findRoot learns the ID of My Drive, so a path that ends there is told
// from one that ends in a folder someone else shared. When Drive will not
// name it, a folder with no parent is taken for it.
func (r *tree) findRoot() error {
	f, err := r.drive.file(r.ctx, "root")
	switch {
	case err == nil && documentID.MatchString(f.ID):
		r.rootID = f.ID
	case err != nil && (stops(err) || unreachable(err)):
		return fmt.Errorf("the Drive root could not be read, so nothing more was changed: %w", err)
	}
	return nil
}

// folderInfo reads one ancestor, once a run. ok is false for a folder Drive
// will not show, where the path ends.
func (r *tree) folderInfo(id string) (f *driveFolder, ok bool, err error) {
	if f, known := r.folders[id]; known {
		return f, f != nil, nil
	}
	got, err := r.drive.file(r.ctx, id)
	if err != nil {
		var api *apiError
		if errors.As(err, &api) && !api.transient() {
			r.folders[id] = nil
			return nil, false, nil
		}
		return nil, false, err
	}
	f = &driveFolder{name: shown(cleanTitle(got.Name)), parent: got.firstParent()}
	r.folders[id] = f
	return f, true, nil
}

// path is the Drive folder path of a document, and the parent it was built
// from: the first parent ID in sorted order, then that folder's ancestors
// up to My Drive. A document in the root, or one whose folder cannot be
// read, is in "My Drive".
func (r *tree) path(d driveFile) (parent, path string, err error) {
	parent = d.firstParent()
	var names []string
	atRoot := parent == ""
	seen := map[string]bool{}
	for id := parent; id != ""; {
		if id == r.rootID {
			atRoot = true
			break
		}
		if seen[id] || len(names) >= MaxDepth {
			break
		}
		seen[id] = true
		f, ok, err := r.folderInfo(id)
		if err != nil {
			return parent, "", err
		}
		if !ok {
			break
		}
		if f.parent == "" && r.rootID == "" {
			// Drive did not name the root, so the top of the tree is it.
			atRoot = true
			break
		}
		names = append(names, f.name)
		id = f.parent
	}
	parts := make([]string, 0, len(names)+1)
	if atRoot || len(names) == 0 {
		parts = append(parts, rootPath)
	}
	for i := len(names) - 1; i >= 0; i-- {
		parts = append(parts, names[i])
	}
	return parent, oneLine(strings.Join(parts, pathSeparator), MaxPathRunes), nil
}

// fail records that one document could not be copied. Its file and its row
// stay as they are; the row, when there is one, keeps the reason for the
// next run.
func (r *run) fail(title string, row *docRow, cause error, reason string) error {
	text := oneLine(shown(title)+": "+reason, 2*maxErrorRunes)
	r.res.Problems = append(r.res.Problems, text)
	r.res.Failed++
	if r.failed++; r.failed == 1 {
		r.firstError = text
	}
	if cause != nil && unreachable(cause) {
		r.streak++
	} else {
		r.streak = 0
	}
	if row != nil && !r.dry {
		row.Status, row.Error = statusFailed, oneLine(reason, maxErrorRunes)
		return r.st.putDoc(r.ctx, *row)
	}
	return nil
}

const notOurs = " is not the file this tool wrote for the document any more (its header does not name the document), so it was left alone"

// ours reports whether the file a record names may be replaced or removed
// for the document id: there is no such file, or it is a regular file
// whose header has the form and whose link names that document.
func (r *run) ours(name, id string) bool {
	if r.dir == nil || !r.dir.present(name) {
		return true
	}
	data, err := r.dir.read(name)
	if err != nil {
		return false
	}
	_, link, _, ok := parseHeader(data)
	if !ok {
		return false
	}
	m := linkID.FindStringSubmatch(link)
	return m != nil && m[1] == id
}

// intact reports whether the file of a row is still what was written: a
// regular file whose content has the recorded hash.
func (r *run) intact(row *docRow) bool {
	if r.dir == nil {
		return false
	}
	data, err := r.dir.read(row.File)
	return err == nil && contentHash(data) == row.Hash
}

// adoptable reports whether the file at name, which the state does not
// record, is the one a lost state wrote for this document: its header has
// the form, its title is the document's, and its link names the document.
// The name already agrees: it is the one the title and the ID generate.
func (r *run) adoptable(name, id, title string) bool {
	data, err := r.dir.read(name)
	if err != nil {
		return false
	}
	got, link, _, ok := parseHeader(data)
	if !ok || got != shown(title) {
		return false
	}
	m := linkID.FindStringSubmatch(link)
	return m != nil && m[1] == id
}

const inTheWay = "a file named %s that this tool did not write is in the Google Docs folder, so the document was not written and the file was left alone"

// document brings one listed document up to date.
func (r *run) document(d driveFile, n, total int) error {
	title := cleanTitle(d.Name)
	link := cleanLink(d.WebViewLink, d.ID)
	modified := oneLine(d.ModifiedTime, 64)
	target := fileName(title, d.ID)
	row := r.rows[d.ID]

	parent, path, err := r.path(d)
	if err != nil {
		if stops(err) {
			return err
		}
		return r.fail(title, row, err, "its Drive folder could not be read: "+err.Error())
	}
	if row != nil && modified != "" && row.Modified == modified && row.Name == title && row.Folder == path &&
		row.Link == link && row.File == target && r.intact(row) {
		r.res.Unchanged++
		r.streak = 0
		if row.Status != statusOK && !r.dry {
			row.Status, row.Error = statusOK, ""
			return r.st.putDoc(r.ctx, *row)
		}
		return nil
	}

	// The document is written. A name that is free, the row's own file
	// while its header still names the document, or a file a lost state
	// wrote for this document may be written to; anything else at the name
	// is someone's file and is left.
	adopt := false
	if row != nil && row.File == target && !r.ours(target, d.ID) {
		return r.fail(title, row, nil, "the file "+target+notOurs)
	}
	if row == nil || row.File != target {
		if owner := r.byFile[target]; owner != "" && owner != d.ID {
			return r.fail(title, row, nil, "its file name "+target+" is the name of another document's file, so it was not written")
		}
		if r.dir != nil && r.dir.present(target) {
			if !r.adoptable(target, d.ID, title) {
				// The file is named here, once; strangers must skip it.
				r.accounted[target] = true
				return r.fail(title, row, nil, fmt.Sprintf(inTheWay, target))
			}
			adopt = true
			// A run that fails before the row is written has still
			// accounted for this file.
			r.accounted[target] = true
		}
	}
	if r.dry {
		r.streak = 0
		if adopt {
			r.claimed[target] = true
			r.res.Adopted++
		}
		if row == nil && !adopt {
			r.res.Added++
		} else {
			r.res.Updated++
		}
		r.res.Exported++
		return nil
	}

	if r.opts.Progress != nil {
		r.opts.Progress(Progress{Done: n, Total: total, Title: shown(title)})
	}
	body, err := r.drive.export(r.ctx, d.ID)
	switch {
	case err != nil && stops(err):
		return err
	case errors.Is(err, errTooLarge) && row != nil:
		return r.fail(title, row, err, "it is over the export size ceiling of 10 MB, so it was not exported; its old copy was kept")
	case errors.Is(err, errTooLarge):
		return r.fail(title, row, err, "it is over the export size ceiling of 10 MB, so it was not exported")
	case err != nil:
		return r.fail(title, row, err, "it could not be exported: "+err.Error())
	}
	content := docContent(title, link, path, cleanBody(body))
	hash := contentHash(content)

	// A file that already holds exactly this is not written again.
	same := false
	if adopt || (row != nil && row.File == target) {
		if data, err := r.dir.read(target); err == nil {
			same = contentHash(data) == hash
		}
	}
	if !same {
		if err := r.dir.write(target, content); err != nil {
			return r.fail(title, row, nil, "its file "+target+" could not be written: "+err.Error())
		}
	}
	// The state is changed only now that the file is there. A renamed
	// document loses its old file first: a run that stops between the two
	// leaves a file the next run takes back, and never a record of a file
	// that is not this document's.
	if row != nil && row.File != target {
		removed := false
		if !r.ours(row.File, d.ID) {
			r.problem(shown(title) + ": its old file " + row.File + notOurs)
		} else if err := r.dir.remove(row.File); err != nil {
			r.problem(shown(title) + ": its old file " + row.File + " could not be removed: " + err.Error())
		} else {
			removed = true
		}
		delete(r.byFile, row.File)
		if !removed {
			// The old file stays; it was named above, so strangers must
			// not name it again.
			r.accounted[row.File] = true
		}
	}
	next := docRow{ID: d.ID, Name: title, Modified: modified, Parent: parent, Folder: path, File: target, Hash: hash,
		Link: link, SyncedNS: r.opts.now().UnixNano(), Status: statusOK}
	if err := r.st.putDoc(r.ctx, next); err != nil {
		return err
	}
	if row == nil {
		r.order = append(r.order, d.ID)
	}
	r.rows[d.ID] = &next
	r.byFile[target] = d.ID
	r.streak = 0
	switch {
	case adopt:
		r.res.Adopted++
		fallthrough
	case row != nil:
		if same {
			r.res.Unchanged++
		} else {
			r.res.Updated++
			r.res.Exported++
		}
	default:
		r.res.Added++
		r.res.Exported++
	}
	return nil
}

// strangers names, once, the entries of the folder that the state does not
// record. They are never written or removed.
func (r *run) strangers() error {
	if r.dir == nil {
		return nil
	}
	names, _, err := r.dir.names()
	if err != nil {
		return err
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
	r.problem(count(len(left), "entry in "+Folder+" was", "entries in "+Folder+" were") +
		" not written by this tool and left alone: " + strings.Join(shown, ", ") + more + ".")
	return nil
}

// ReadStatus reads the state without writing anything: no folder, no state,
// and no lock are made. Before the first sync it is the zero Status.
func ReadStatus(ctx context.Context, opts Options) (Status, error) {
	var out Status
	dir, exists, err := docsFolder(opts.Root, false)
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
	if out.Documents, out.Failed, err = st.counts(ctx); err != nil {
		return out, err
	}
	if out.LastSync, err = st.lastSync(ctx); err != nil {
		return out, err
	}
	out.LastError, err = st.meta(ctx, metaLastError)
	return out, err
}
