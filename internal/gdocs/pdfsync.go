package gdocs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// pdfRun is one PDF sync. It holds the state in memory, works on that, and
// writes each change through as it is made; a dry run makes no change at
// all.
//
// A PDF file carries no header, so what says a file is the one this tool
// wrote is its content: a recorded file is replaced, renamed, or removed
// only while its SHA-256 is the recorded one, and a file the state does not
// record is taken in only when its size and MD5 are the ones Drive gives.
type pdfRun struct {
	tree
	opts Options
	res  *PDFResult
	dry  bool

	st  *state  // nil in a dry run of a folder with no state
	dir *folder // nil in a dry run of a workspace with no folder
	// dl is the client of the downloads, with the PDF timeout.
	dl *http.Client

	rows   map[string]*pdfRow
	order  []string          // Drive IDs, in the order first written
	byFile map[string]string // file name to Drive ID
	// accounted are the file names this run has dealt with: removed, left
	// in place, or named in a problem. They are not strangers.
	accounted map[string]bool
	// claimed are the files a dry run would take into the state.
	claimed map[string]bool

	failed     int
	firstError string
	streak     int
}

func (r *pdfRun) problem(text string) {
	r.res.Problems = append(r.res.Problems, oneLine(text, 2*maxErrorRunes))
}

// SyncPDFs lists the owned PDFs in Drive and brings the Drive PDFs folder
// up to date. A PDF that fails is a line in PDFResult.Problems and the run
// goes on; the error is only a run that could not be made, was stopped, or
// was interrupted.
func SyncPDFs(ctx context.Context, opts Options) (PDFResult, error) {
	res := PDFResult{Problems: []string{}}
	if opts.ClientID == "" || opts.Account == "" || opts.Grant.ClientSecret == "" || opts.Grant.RefreshToken == "" {
		return res, ErrNoGrant
	}
	ep, err := opts.Endpoints.resolve()
	if err != nil {
		return res, err
	}
	// The folder is looked at before anything is asked of Google, and the
	// grant is tried before anything is created.
	dir, exists, err := managedFolder(opts.Root, PDFFolder, false)
	if err != nil {
		return res, err
	}
	client := newClient(opts.Transport)
	tk := newTokens(opts, ep, client)
	if _, err := tk.token(ctx, false); err != nil {
		return res, err
	}
	r := &pdfRun{
		tree: newTree(ctx, newDrive(ep.DriveURL, client, opts.Version, opts.Wait, tk.token, tk.scrub)),
		opts: opts, res: &res, dry: opts.DryRun,
		dl:   newClientWithTimeout(opts.Transport, pdfDownloadTimeout(opts.DownloadTimeout)),
		rows: map[string]*pdfRow{}, byFile: map[string]string{}, accounted: map[string]bool{}, claimed: map[string]bool{},
	}
	// The grant must be the configured account's, as for the Docs: a grant
	// of another account would list other PDFs, and every file here would
	// look deleted.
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
		st, err := openStateReadOnlyOf(pdfState, dir)
		switch {
		case errors.Is(err, errNoState):
			res.Notes = append(res.Notes, "The Drive PDFs folder holds no state. A sync would make a new one, keep the PDF files whose size and MD5 match a PDF in Drive, and remove nothing.")
		case isDamage(err):
			res.Notes = append(res.Notes, "The Drive PDFs state cannot be read. A sync would move it aside, make a new one, keep the PDF files whose size and MD5 match a PDF in Drive, and remove nothing.")
		case err != nil:
			return res, err
		default:
			r.st = st
			defer st.Close()
		}
		if r.dir, err = openManaged(opts.Root, PDFFolder, pdfGeneratedName, pdfToolEntry); err != nil {
			return res, err
		}
		defer r.dir.Close()
	default:
		// A folder copied from another account is refused before the folder
		// or the lock is made, so a refusal leaves no new hidden file behind;
		// the check is repeated after the lock for a state that appears in
		// between.
		if exists {
			if _, err := os.Lstat(filepath.Join(dir, pdfLockName)); errors.Is(err, os.ErrNotExist) {
				if err := refuseOtherAccountOf(ctx, pdfState, PDFFolder, dir, opts.Account); err != nil {
					return res, err
				}
			}
		}
		if dir, _, err = managedFolder(opts.Root, PDFFolder, true); err != nil {
			return res, err
		}
		// The folder is opened and held before the lock and the state are
		// reached by its path, and looked at again after: an entry swapped
		// for a link in between is refused before any PDF is touched.
		if r.dir, err = openManaged(opts.Root, PDFFolder, pdfGeneratedName, pdfToolEntry); err != nil {
			return res, err
		}
		defer r.dir.Close()
		unlock, err := tryLock(filepath.Join(dir, pdfLockName))
		if err != nil {
			return res, err
		}
		defer unlock()
		st, rebuilt, moved, err := openStateOf(pdfState, dir, opts.now())
		if err != nil {
			return res, err
		}
		r.st, res.Rebuilt = st, rebuilt
		defer st.Close()
		if err := r.dir.still(opts.Root); err != nil {
			return res, err
		}
		if moved != "" {
			res.Problems = append(res.Problems, "The Drive PDFs state could not be read and was moved to "+moved+
				"; a new one was made. No file was removed.")
		}
	}
	// The state belongs to one account. PDFs copied from another are not
	// this account's to replace or remove.
	if r.st != nil {
		recorded, err := r.st.meta(ctx, metaAccount)
		if err != nil {
			return res, err
		}
		switch {
		case recorded != "" && !strings.EqualFold(recorded, opts.Account):
			return res, &AccountError{Configured: opts.Account, Found: oneLine(recorded, 254), InState: true, Folder: PDFFolder}
		case recorded == "" && !r.dry:
			if err := r.st.setMeta(ctx, metaAccount, strings.ToLower(opts.Account)); err != nil {
				return res, err
			}
		}
	}

	err = r.sync()
	res.PDFs = len(r.rows)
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
			last = oneLine(fmt.Sprintf("%d PDFs had a problem; the first: %s", r.failed, r.firstError), maxErrorRunes)
		case res.Incomplete:
			last = "The last listing was not complete, so no file was removed."
		}
		if ferr := r.st.finish(context.WithoutCancel(ctx), opts.now(), err == nil, last); ferr != nil && err == nil {
			err = ferr
		}
	}
	return res, err
}

func (r *pdfRun) sync() error {
	if err := r.load(); err != nil {
		return err
	}
	if !r.dry {
		if err := r.dir.cleanTemps(); err != nil {
			return err
		}
	}
	pdfs, complete, err := r.listAll(pdfListing, r.problem)
	if err != nil {
		return err
	}
	r.res.Listed, r.res.Incomplete = len(pdfs), !complete
	listed := make(map[string]bool, len(pdfs))
	for _, d := range pdfs {
		listed[d.ID] = true
	}
	// Removals need only the listing, and only a complete one: a listing
	// that is not complete says nothing about what is gone.
	if complete {
		if err := r.removeAbsent(listed); err != nil {
			return err
		}
	} else {
		r.problem("The Drive listing of the PDFs was not complete, so no PDF file was removed on this run.")
	}
	if len(pdfs) > 0 {
		if err := r.findRoot(); err != nil {
			return err
		}
	}
	for i, d := range pdfs {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if err := r.pdf(d, i+1, len(pdfs)); err != nil {
			return err
		}
		if r.streak >= maxStreak {
			last := "Drive did not answer"
			if n := len(r.res.Problems); n > 0 {
				last = r.res.Problems[n-1]
			}
			return fmt.Errorf("%d PDFs in a row could not be fetched, so the run stopped; the last: %s", r.streak, last)
		}
	}
	return r.strangers()
}

// load reads the state into memory. A row that names a file no run could
// have written for it is dropped, and its file is left alone.
func (r *pdfRun) load() error {
	if r.st == nil {
		return nil
	}
	rows, err := r.st.pdfs(r.ctx)
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		if !documentID.MatchString(row.ID) || !pdfGeneratedName.MatchString(row.File) || row.File != pdfFileName(row.Name, row.ID) ||
			r.byFile[row.File] != "" {
			r.problem("The Drive PDFs state held a record that this tool did not write (" + oneLine(row.ID, 130) +
				"); the record was dropped and no file was touched.")
			if !r.dry {
				if err := r.st.deletePDF(r.ctx, row.ID); err != nil {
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

// recorded measures the file of a row. present is false when there is no
// entry of that name; intact says the entry is a regular file whose content
// has the recorded hash, so it may be replaced, renamed, or removed.
func (r *pdfRun) recorded(row *pdfRow) (got digest, present, intact bool) {
	if r.dir == nil || !r.dir.present(row.File) {
		return digest{}, false, false
	}
	got, err := r.dir.measure(row.File)
	return got, true, err == nil && got.SHA256 == row.Hash
}

const changedHere = " was changed here since this tool wrote it, so it was left alone"

// removeAbsent removes the file and the row of every recorded PDF the
// listing does not hold, while the file is still the one written.
func (r *pdfRun) removeAbsent(listed map[string]bool) error {
	kept := r.order[:0:0]
	for _, id := range r.order {
		row := r.rows[id]
		if listed[id] {
			kept = append(kept, id)
			continue
		}
		_, present, intact := r.recorded(row)
		mine := !present || intact
		gone := !present
		if !r.dry {
			if present && intact {
				if err := r.dir.remove(row.File); err != nil {
					r.problem(shown(row.Name) + ": the PDF is gone from Drive, and its file " + row.File + " could not be removed: " + err.Error())
					kept = append(kept, id)
					continue
				}
				gone = true
			}
			if err := r.st.deletePDF(context.WithoutCancel(r.ctx), id); err != nil {
				return err
			}
		}
		delete(r.rows, id)
		delete(r.byFile, row.File)
		if !gone {
			// The file is still there: a dry run would remove it, and a
			// changed one is left and named below. Either way this run has
			// accounted for it, so it is not a stranger.
			r.accounted[row.File] = true
		}
		if !mine {
			r.problem(shown(row.Name) + ": the PDF is gone from Drive, and its file " + row.File + changedHere + "; its record was dropped")
			continue
		}
		r.res.Removed++
	}
	r.order = kept
	return nil
}

// fail records that one PDF could not be copied. Its file and its row stay
// as they are; the row, when there is one, keeps the reason for the next
// run.
func (r *pdfRun) fail(title string, row *pdfRow, cause error, reason string) error {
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
		return r.st.putPDF(r.ctx, *row)
	}
	return nil
}

const pdfInTheWay = "a file named %s that this tool did not write for this PDF is in the Drive PDFs folder, so the PDF was not written and the file was left alone"

// writeError is a downloaded PDF that could not be put in the folder.
type writeError struct{ err error }

func (e *writeError) Error() string { return e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// errMismatch says the bytes that came are not the ones Drive described.
var errMismatch = errors.New("the downloaded bytes do not match the size and MD5 Drive gives for the PDF, so they were not written")

// pdf brings one listed PDF up to date.
func (r *pdfRun) pdf(d driveFile, n, total int) error {
	title := cleanTitle(d.Name)
	modified := oneLine(d.ModifiedTime, 64)
	target := pdfFileName(title, d.ID)
	row := r.rows[d.ID]
	size, sized := driveSize(d)
	sum := driveMD5(d)

	parent, path, err := r.path(d)
	if err != nil {
		if stops(err) {
			return err
		}
		return r.fail(title, row, err, "its Drive folder could not be read: "+err.Error())
	}

	// The recorded file, as it is now. One that was changed here is never
	// replaced: the PDF fails until the file is moved away.
	var local *digest
	reclaimed := false
	if row != nil {
		got, present, intact := r.recorded(row)
		if present && !intact {
			// A file that holds exactly Drive's bytes is this PDF, though the
			// state missed its last write (a run stopped between the two):
			// it is recorded again and nothing is written.
			if got.SHA256 == "" || sum == "" || !sized || got.MD5 != sum || got.Size != size {
				r.accounted[row.File] = true
				return r.fail(title, row, nil, "its file "+row.File+changedHere+"; move it away to copy the PDF again")
			}
			reclaimed = true
			row.Hash, row.MD5, row.Size = got.SHA256, got.MD5, got.Size
		}
		if present {
			local = &got
		}
	}

	// The bytes here are Drive's: only the title or the folder may differ.
	if local != nil && sum != "" && sized && local.MD5 == sum && local.Size == size {
		if reclaimed {
			r.res.Adopted++
		}
		return r.keep(row, title, modified, parent, path, target, reclaimed)
	}

	if sized && size > pdfLimit {
		reason := "it is over the size ceiling of 256 MiB, so it was not downloaded"
		if local != nil {
			reason += "; its old copy was kept"
		}
		return r.fail(title, row, nil, reason)
	}
	if sum == "" {
		// Bytes that cannot be checked against Drive's are not written.
		reason := "Drive gives no MD5 for it, so its bytes could not be checked and it was not downloaded"
		if local != nil {
			reason += "; its old copy was kept"
		}
		return r.fail(title, row, nil, reason)
	}

	// The bytes are downloaded, unless a file a lost state wrote for this
	// PDF is at the name already. A name that is free, or the row's own
	// intact file, may be written to; anything else there is left.
	var adopted *digest
	if row == nil || row.File != target {
		if owner := r.byFile[target]; owner != "" && owner != d.ID {
			return r.fail(title, row, nil, "its file name "+target+" is the name of another PDF's file, so it was not written")
		}
		if r.dir != nil && r.dir.present(target) {
			got, err := r.dir.measure(target)
			// The name already agrees: it is the one the title and the ID
			// generate. The content must be Drive's as well.
			if err != nil || sum == "" || !sized || got.MD5 != sum || got.Size != size {
				r.accounted[target] = true
				return r.fail(title, row, nil, fmt.Sprintf(pdfInTheWay, target))
			}
			adopted = &got
			r.accounted[target] = true
		}
	}
	if r.dry {
		r.streak = 0
		switch {
		case adopted != nil:
			r.claimed[target] = true
			r.res.Adopted++
			r.res.Unchanged++
		case row == nil:
			r.res.Added++
			r.res.Downloaded++
		default:
			r.res.Updated++
			r.res.Downloaded++
		}
		return nil
	}

	got, same := digest{}, false
	if adopted != nil {
		got = *adopted
	} else {
		if r.opts.Progress != nil {
			r.opts.Progress(Progress{Done: n, Total: total, Title: shown(title), PDF: true})
		}
		var keep *digest
		if row != nil && row.File == target {
			keep = local
		}
		got, same, err = r.fetch(d.ID, target, sum, size, sized, keep)
		var werr *writeError
		kept := ""
		if local != nil {
			kept = "; its old copy was kept"
		}
		switch {
		case err != nil && stops(err):
			return err
		case errors.Is(err, errPDFTooLarge):
			return r.fail(title, row, err, "it is over the size ceiling of 256 MiB, so it was not written"+kept)
		case errors.Is(err, errMismatch):
			return r.fail(title, row, err, errMismatch.Error()+kept)
		case errors.As(err, &werr):
			r.accounted[target] = true
			return r.fail(title, row, nil, "its file "+target+" could not be written: "+werr.Error()+kept)
		case err != nil:
			return r.fail(title, row, err, "it could not be downloaded: "+err.Error()+kept)
		}
	}

	// The state is changed only now that the file is there, and is written
	// even when the run is being stopped: a file whose record was not
	// written would look changed here to the next run. A renamed PDF loses
	// its old file, while that file is still the one written; it is
	// measured again, since the download took time.
	if row != nil && row.File != target {
		if local != nil {
			now, err := r.dir.measure(row.File)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				// The old file is already gone.
			case err != nil:
				r.problem(shown(title) + ": its old file " + row.File + " could not be checked before removal, so it was left alone: " + err.Error())
				r.accounted[row.File] = true
			case now.SHA256 != row.Hash:
				r.problem(shown(title) + ": its old file " + row.File + changedHere)
				r.accounted[row.File] = true
			default:
				if err := r.dir.remove(row.File); err != nil {
					r.problem(shown(title) + ": its old file " + row.File + " could not be removed: " + err.Error())
					r.accounted[row.File] = true
				}
			}
		}
		delete(r.byFile, row.File)
	}
	next := pdfRow{ID: d.ID, Name: title, Modified: modified, MD5: got.MD5, Size: got.Size, Parent: parent, Folder: path,
		File: target, Hash: got.SHA256, SyncedNS: r.opts.now().UnixNano(), Status: statusOK}
	if err := r.st.putPDF(context.WithoutCancel(r.ctx), next); err != nil {
		return err
	}
	if row == nil {
		r.order = append(r.order, d.ID)
	}
	r.rows[d.ID] = &next
	r.byFile[target] = d.ID
	r.streak = 0
	switch {
	case adopted != nil:
		r.res.Adopted++
		r.res.Unchanged++
	case same:
		r.res.Unchanged++
	case row == nil:
		r.res.Added++
		r.res.Downloaded++
	default:
		r.res.Updated++
		r.res.Downloaded++
	}
	return nil
}

// keep deals with a PDF whose bytes here are the ones in Drive: nothing is
// downloaded. A new title renames the file to the new generated name, and
// a new folder path is recorded.
// reclaimed says the row's hash was just taken from the file, and must be
// written.
func (r *pdfRun) keep(row *pdfRow, title, modified, parent, path, target string, reclaimed bool) error {
	if row.File != target {
		if owner := r.byFile[target]; owner != "" && owner != row.ID {
			return r.fail(title, row, nil, "its file name "+target+" is the name of another PDF's file, so it was not renamed")
		}
		if r.dir.present(target) {
			r.accounted[target] = true
			return r.fail(title, row, nil, fmt.Sprintf(pdfInTheWay, target))
		}
	}
	r.streak = 0
	if r.dry {
		if row.File != target {
			r.res.Renamed++
		}
		r.res.Unchanged++
		return nil
	}
	next := *row
	next.Name, next.Modified, next.Parent, next.Folder, next.File = title, modified, parent, path, target
	next.Status, next.Error = statusOK, ""
	if row.File != target {
		if err := r.dir.rename(row.File, target); err != nil {
			r.accounted[row.File] = true
			return r.fail(title, row, nil, "its file "+row.File+" could not be renamed to "+target+": "+err.Error())
		}
		next.SyncedNS = r.opts.now().UnixNano()
		r.res.Renamed++
	}
	if next != *row || reclaimed {
		// Written even when the run is being stopped: the file may already
		// have its new name.
		if err := r.st.putPDF(context.WithoutCancel(r.ctx), next); err != nil {
			return err
		}
	}
	delete(r.byFile, row.File)
	r.byFile[target] = row.ID
	r.rows[row.ID] = &next
	r.res.Unchanged++
	return nil
}

// fetch downloads a PDF into a hidden temporary file and checks the bytes
// against what Drive gave: the MD5, and the size when it gave one. When
// keep is the file at target and holds the same bytes, the download is
// thrown away and same is true; otherwise the file is put in place, over
// keep only while the file there is still keep. The whole download, with
// its retries, has the download timeout.
func (r *pdfRun) fetch(id, target, sum string, size int64, sized bool, keep *digest) (got digest, same bool, err error) {
	file, tmp, err := r.dir.createTemp()
	if err != nil {
		return got, false, &writeError{err}
	}
	timeout := pdfDownloadTimeout(r.opts.DownloadTimeout)
	dctx, cancel := context.WithTimeout(r.ctx, timeout)
	got, err = r.drive.download(dctx, r.dl, id, file, pdfLimit)
	if err != nil && r.ctx.Err() == nil && dctx.Err() != nil {
		// This PDF's own time ran out, not the run's: it fails alone.
		err = &netError{fmt.Errorf("the download did not finish within %s", timeout)}
	}
	cancel()
	if err == nil && ((sum != "" && got.MD5 != sum) || (sized && got.Size != size)) {
		err = errMismatch
	}
	if err == nil {
		if serr := file.Sync(); serr != nil {
			err = &writeError{serr}
		}
	}
	if cerr := file.Close(); cerr != nil && err == nil {
		err = &writeError{cerr}
	}
	if err != nil {
		r.dir.root.Remove(tmp)
		return got, false, err
	}
	if keep != nil && keep.SHA256 == got.SHA256 {
		r.dir.root.Remove(tmp)
		return got, true, nil
	}
	replace := ""
	if keep != nil {
		replace = keep.SHA256
	}
	if err := r.dir.commit(tmp, target, replace); err != nil {
		return got, false, &writeError{err}
	}
	return got, false, nil
}

// strangers names, once, the entries of the folder that the state does not
// record. They are never written or removed.
func (r *pdfRun) strangers() error {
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
	r.problem(count(len(left), "entry in "+PDFFolder+" was", "entries in "+PDFFolder+" were") +
		" not written by this tool and left alone: " + strings.Join(shown, ", ") + more + ".")
	return nil
}

// ReadPDFStatus reads the PDF state without writing anything: no folder,
// no state, and no lock are made. Before the first PDF sync it is the zero
// Status. Status.Documents is the number of PDFs.
func ReadPDFStatus(ctx context.Context, opts Options) (Status, error) {
	var out Status
	dir, exists, err := managedFolder(opts.Root, PDFFolder, false)
	if err != nil || !exists {
		return out, err
	}
	st, err := openStateReadOnlyOf(pdfState, dir)
	if errors.Is(err, errNoState) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer st.Close()
	if out.Documents, out.Failed, err = st.pdfCounts(ctx); err != nil {
		return out, err
	}
	if out.LastSync, err = st.lastSync(ctx); err != nil {
		return out, err
	}
	out.LastError, err = st.meta(ctx, metaLastError)
	return out, err
}
