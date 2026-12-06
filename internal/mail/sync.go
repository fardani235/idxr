package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// LargeSync is the number of messages above which a sync asks first.
const LargeSync = 20_000

// batchSize is the number of messages whose structure is read in one
// request, and the number written between two commits of the state.
const batchSize = 50

// ConsentError says a sync would fetch more than LargeSync messages and was
// not allowed to: there was no one to ask and no --yes.
type ConsentError struct{ N int }

func (e *ConsentError) Error() string {
	return fmt.Sprintf("the sync would fetch %d messages, more than %d, and needs confirmation", e.N, LargeSync)
}

// Options say what one sync does.
type Options struct {
	// Folder is the absolute mail folder; Address is the account.
	Folder  string
	Address string
	Source  Source
	// Since sets the date bound, YYYY-MM-DD; All clears it. With neither,
	// the recorded bound is kept.
	Since string
	All   bool
	// DryRun reads the mailbox and the state and writes nothing.
	DryRun bool
	// Yes allows a large sync without asking. Otherwise Confirm is asked;
	// a nil Confirm refuses with a *ConsentError.
	Yes     bool
	Confirm func(n int) bool
	// Progress is told how the run goes; it may be nil.
	Progress func(Progress)
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Progress is one step of a run.
type Progress struct {
	// Phase is "fetch" or "remove".
	Phase       string
	Done, Total int
}

// Result is what a run did, or for a dry run what it would do.
type Result struct {
	// Mailbox is the name of the mailbox that was read.
	Mailbox string
	// Fetched messages were written; Failed could not be read and are
	// tried again on the next run; Removed were no longer in the mailbox.
	Fetched, Failed, Removed int
	// Skipped attachments were counted and not downloaded.
	Skipped int
	// Bound is the date bound in force, YYYY-MM-DD, or "".
	Bound string
	// Declined says the large-sync question was answered no; Pending is
	// the number of messages it asked about.
	Declined bool
	Pending  int
	// Problems are messages and attachments that were not written, one
	// sentence each. Warnings are what a person should know about a run
	// that finished.
	Problems []string
	Warnings []string
}

// ParseDay reads a YYYY-MM-DD date bound.
func ParseDay(s string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Year() < 1970 {
		return time.Time{}, fmt.Errorf("%q is not a date in the form YYYY-MM-DD from 1970 on", s)
	}
	return t, nil
}

// Sync brings the folder up to date with the mailbox. It never changes the
// mailbox. A failure to connect, to read the mailbox, or to write the folder
// stops the run with an error, and the next run resumes; a message that
// cannot be read is reported in the result and tried again on the next run.
func Sync(ctx context.Context, o Options) (Result, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Since != "" {
		if o.All {
			return Result{}, errors.New("a date bound and --all cannot be used together")
		}
		if _, err := ParseDay(o.Since); err != nil {
			return Result{}, err
		}
	}
	if !filepath.IsAbs(o.Folder) {
		return Result{}, fmt.Errorf("the mail folder %s is not an absolute path", o.Folder)
	}
	if o.DryRun {
		return dryRun(ctx, o)
	}
	return run(ctx, o)
}

// account is the address as the state records it.
func account(address string) string { return strings.ToLower(strings.TrimSpace(address)) }

// plan is what a run would do.
type runPlan struct {
	box   Mailbox
	reset bool
	bound string
	// boundDropped says a reset cleared an active date bound, so the whole
	// mailbox is fetched and the warning can say so.
	boundDropped bool
	missing      []uint32 // newest first
	deleted      []uint32
	recorded     int
}

// makePlan reads the mailbox and compares it with the record.
func makePlan(ctx context.Context, o Options, rec Record, have bool, recorded []uint32, damaged bool) (runPlan, error) {
	box, err := o.Source.Open(ctx)
	if err != nil {
		return runPlan{}, err
	}
	p := runPlan{box: box}
	p.reset = damaged || !have || rec.UIDValidity != box.UIDValidity || rec.Address != account(o.Address)
	if have {
		p.bound = rec.Since
	}
	switch {
	case o.All:
		p.bound = ""
	case o.Since != "":
		p.bound = o.Since
	}
	current, err := o.Source.UIDs(ctx)
	if err != nil {
		return runPlan{}, err
	}
	if p.reset {
		p.deleted = recorded
		recorded = nil
		// A reset of an existing mailbox, including a damaged state, rebuilds
		// it. Keeping the date bound would delete the older messages and then
		// not fetch them again, while the warning says the mailbox is fetched
		// again. A first sync has no such bound to drop.
		if ((have && rec.UIDValidity != 0) || damaged) && p.bound != "" {
			p.boundDropped = true
			p.bound = ""
		}
	}
	p.recorded = len(recorded)
	missing, deleted := diff(current, recorded)
	p.deleted = append(p.deleted, deleted...)
	if p.bound != "" {
		day, err := ParseDay(p.bound)
		if err != nil {
			return runPlan{}, fmt.Errorf("the recorded date bound: %w", err)
		}
		inBound, err := o.Source.UIDsSince(ctx, day)
		if err != nil {
			return runPlan{}, err
		}
		var highest uint32
		if len(recorded) > 0 {
			highest = recorded[len(recorded)-1]
		}
		missing = withinBound(missing, inBound, highest)
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i] > missing[j] })
	p.missing = missing
	return p, nil
}

// diff returns the UIDs of current that are not recorded, and the recorded
// UIDs that are no longer current. Both inputs are ascending.
func diff(current, recorded []uint32) (missing, deleted []uint32) {
	i, j := 0, 0
	for i < len(current) || j < len(recorded) {
		switch {
		case j == len(recorded) || (i < len(current) && current[i] < recorded[j]):
			missing = append(missing, current[i])
			i++
		case i == len(current) || recorded[j] < current[i]:
			deleted = append(deleted, recorded[j])
			j++
		default:
			i++
			j++
		}
	}
	return missing, deleted
}

// withinBound keeps the missing UIDs the server dates on or after the bound,
// and every one above the highest written UID: new mail is fetched whatever
// its date, so a clock difference cannot hide it. Before anything is written
// there is no such UID, and the bound alone decides.
func withinBound(missing, inBound []uint32, highest uint32) []uint32 {
	in := make(map[uint32]bool, len(inBound))
	for _, u := range inBound {
		in[u] = true
	}
	out := missing[:0:0]
	for _, u := range missing {
		if in[u] || (highest > 0 && u > highest) {
			out = append(out, u)
		}
	}
	return out
}

// addStale adds the recorded messages whose generated file was edited or
// removed to the plan, so the next fetch writes them again. A message that is
// gone from the mailbox is left to the removal path. Rows written before the
// state stored file times are checked for existence only, until they are
// written again.
func addStale(ctx context.Context, st *State, dir *folder, p *runPlan) error {
	if p.reset {
		return nil
	}
	records, err := st.Records(ctx)
	if err != nil {
		return err
	}
	gone := make(map[uint32]bool, len(p.deleted))
	for _, u := range p.deleted {
		gone[u] = true
	}
	added := false
	for _, r := range records {
		if gone[r.UID] {
			continue
		}
		size, mtime, err := dir.messageStat(r.Path)
		switch {
		case err != nil:
			// A file that cannot be read is written again; the write reports
			// a real permission problem.
			p.missing = append(p.missing, r.UID)
			added = true
		case r.Size != 0 || r.MTimeNS != 0:
			if size != r.Size || mtime != r.MTimeNS {
				p.missing = append(p.missing, r.UID)
				added = true
			}
		}
	}
	if added {
		sort.Slice(p.missing, func(i, j int) bool { return p.missing[i] > p.missing[j] })
	}
	return nil
}

func dryRun(ctx context.Context, o Options) (Result, error) {
	var (
		rec      Record
		have     bool
		recorded []uint32
		damaged  bool
		res      Result
	)
	st, err := OpenStateReadOnly(o.Folder)
	switch {
	case err == nil:
		defer st.Close()
		if rec, have, err = st.Record(ctx); err != nil {
			return res, err
		}
		if recorded, err = st.UIDs(ctx); err != nil {
			return res, err
		}
	case errors.Is(err, ErrNoState) || errors.Is(err, os.ErrNotExist):
	case isDamage(err):
		damaged = true
		res.Warnings = append(res.Warnings, "The mail state is damaged; a sync would set it aside and fetch the mailbox again.")
	default:
		return res, err
	}
	defer o.Source.Close()
	p, err := makePlan(ctx, o, rec, have, recorded, damaged)
	if err != nil {
		return res, err
	}
	if !p.reset {
		dir, derr := openFolder(o.Folder)
		switch {
		case derr == nil:
			err := addStale(ctx, st, dir, &p)
			dir.Close()
			if err != nil {
				return res, err
			}
		case !errors.Is(derr, os.ErrNotExist):
			return res, derr
		}
	}
	res.Mailbox, res.Bound = p.box.Name, p.bound
	res.Fetched, res.Removed = len(p.missing), len(p.deleted)
	return res, nil
}

// ForeignFolderError refuses a first sync into a folder that already holds
// something the sync did not write. A sync removes the directories it
// generates whenever it starts over, so the folder must be its own.
type ForeignFolderError struct {
	Folder string
	Entry  string
}

func (e *ForeignFolderError) Error() string {
	return fmt.Sprintf("the mail folder %s already holds %s, which a mail sync did not write; "+
		"choose a new or empty folder for the mail", e.Folder, e.Entry)
}

// checkOwnFolder refuses a folder that exists, has no state, and holds
// anything but the files a sync writes: the hidden state, lock, and the year
// directories of messages.
func checkOwnFolder(folder string) error {
	if _, err := os.Lstat(filepath.Join(folder, StateFile)); err == nil {
		return nil
	}
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == lockFile || name == damagedFile || strings.HasPrefix(name, StateFile+"-"):
		case e.IsDir() && yearDir.MatchString(name):
		default:
			return &ForeignFolderError{Folder: folder, Entry: name}
		}
	}
	return nil
}

func run(ctx context.Context, o Options) (res Result, err error) {
	if err := checkOwnFolder(o.Folder); err != nil {
		return res, err
	}
	if err := os.MkdirAll(o.Folder, 0o700); err != nil {
		return res, fmt.Errorf("create the mail folder: %w", err)
	}
	if info, err := os.Stat(o.Folder); err != nil {
		return res, err
	} else if !info.IsDir() {
		return res, fmt.Errorf("the mail folder %s is not a folder", o.Folder)
	}
	unlock, err := tryLock(filepath.Join(o.Folder, lockFile))
	if err != nil {
		if errors.Is(err, ErrBusy) {
			return res, err
		}
		return res, fmt.Errorf("lock the mail folder: %w", err)
	}
	defer unlock()
	st, damaged, err := openState(o.Folder)
	if err != nil {
		return res, err
	}
	defer st.Close()
	if damaged {
		res.Warnings = append(res.Warnings, "The mail state was damaged. It was moved to "+damagedFile+
			", and the mailbox is fetched again.")
	}
	dir, err := openFolder(o.Folder)
	if err != nil {
		return res, err
	}
	defer dir.Close()

	// A failure is recorded for mail status, whatever stopped the run.
	defer func() {
		if err == nil {
			return
		}
		reason := err.Error()
		if ctx.Err() != nil {
			reason = "the sync was interrupted"
		}
		st.Failed(context.WithoutCancel(ctx), account(o.Address), reason, o.Now())
	}()

	if _, err := dir.cleanTemps(); err != nil {
		return res, fmt.Errorf("clean the mail folder: %w", err)
	}
	rec, have, err := st.Record(ctx)
	if err != nil {
		return res, err
	}
	recorded, err := st.UIDs(ctx)
	if err != nil {
		return res, err
	}
	defer o.Source.Close()
	p, err := makePlan(ctx, o, rec, have, recorded, damaged)
	if err != nil {
		return res, err
	}
	res.Mailbox, res.Bound = p.box.Name, p.bound
	if err := addStale(ctx, st, dir, &p); err != nil {
		return res, err
	}

	if n := len(p.missing); n > LargeSync && !o.Yes {
		if o.Confirm == nil {
			return res, &ConsentError{N: n}
		}
		if !o.Confirm(n) {
			res.Declined, res.Pending = true, n
			return res, nil
		}
	}

	if p.reset {
		cleared, err := dir.clear()
		if err != nil {
			return res, fmt.Errorf("clear the mail folder: %w", err)
		}
		if err := st.Reset(ctx); err != nil {
			return res, err
		}
		if have && rec.UIDValidity != 0 && cleared > 0 && !damaged {
			text := fmt.Sprintf(
				"The mailbox was renumbered or replaced since the last sync, so the %s written before were removed and the mailbox is fetched again.",
				plural(cleared, "message", "messages"))
			if p.boundDropped {
				text = fmt.Sprintf(
					"The mailbox was renumbered or replaced since the last sync, so the %s written before were removed. The date bound was cleared, and the whole mailbox is fetched again.",
					plural(cleared, "message", "messages"))
			}
			res.Warnings = append(res.Warnings, text)
		}
		res.Removed = len(p.deleted)
	} else if len(p.deleted) > 0 {
		n, err := removeMessages(ctx, o, st, dir, p.deleted, &res)
		res.Removed = n
		if err != nil {
			return res, err
		}
	}
	if err := st.SetMailbox(ctx, account(o.Address), p.box.Name, p.box.UIDValidity); err != nil {
		return res, err
	}
	if err := st.SetSince(ctx, p.bound); err != nil {
		return res, err
	}

	if err := fetchMessages(ctx, o, st, dir, p, &res); err != nil {
		return res, err
	}
	if err := st.Succeeded(ctx, o.Now()); err != nil {
		return res, err
	}
	return res, nil
}

// removeMessages deletes the files and records of messages that are gone.
func removeMessages(ctx context.Context, o Options, st *State, dir *folder, uids []uint32, res *Result) (int, error) {
	paths, err := st.Paths(ctx)
	if err != nil {
		return 0, err
	}
	for i, u := range uids {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		p := paths[u]
		if ValidMessageDir(p) {
			if err := dir.remove(p); err != nil {
				return i, fmt.Errorf("remove a deleted message: %w", err)
			}
		} else {
			res.Problems = append(res.Problems, fmt.Sprintf("message %d: its recorded folder %q is not one the sync writes, so it was left in place", u, p))
		}
		if err := st.Forget(ctx, []uint32{u}); err != nil {
			return i, err
		}
		if o.Progress != nil {
			o.Progress(Progress{Phase: "remove", Done: i + 1, Total: len(uids)})
		}
	}
	return len(uids), nil
}

// metaBatch reads the structures of a batch. When the server's answer for
// the batch cannot be parsed, the batch is split until the message that
// caused it is alone; that message comes back with its error, so the sync
// records it as failed and continues. A network or protocol failure still
// stops the run.
func metaBatch(ctx context.Context, src Source, uids []uint32) ([]Meta, error) {
	metas, err := src.Meta(ctx, uids)
	if err == nil {
		return metas, nil
	}
	var re *ResponseError
	if !errors.As(err, &re) {
		return nil, err
	}
	if len(uids) == 1 {
		return []Meta{{UID: uids[0], Err: err}}, nil
	}
	mid := len(uids) / 2
	left, err := metaBatch(ctx, src, uids[:mid])
	if err != nil {
		return nil, err
	}
	right, err := metaBatch(ctx, src, uids[mid:])
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

// fetchMessages writes the missing messages, newest first, committing the
// state after each batch. A batch cut short by a failure is committed before
// the failure is returned, so the next run does not fetch it again.
func fetchMessages(ctx context.Context, o Options, st *State, dir *folder, p runPlan, res *Result) error {
	total := len(p.missing)
	done := 0
	for start := 0; start < total; start += batchSize {
		batch := p.missing[start:min(start+batchSize, total)]
		var written []Written
		failed := map[uint32]string{}
		commit := func() error {
			return st.Commit(context.WithoutCancel(ctx), written, failed, o.Now())
		}
		metas, err := metaBatch(ctx, o.Source, batch)
		if err != nil {
			return err
		}
		byUID := make(map[uint32]Meta, len(metas))
		for _, m := range metas {
			byUID[m.UID] = m
		}
		for _, uid := range batch {
			if err := ctx.Err(); err != nil {
				commit()
				return err
			}
			m, ok := byUID[uid]
			if !ok {
				continue // gone since the search; the next run removes nothing
			}
			r, stats, err := renderMessage(ctx, o.Source, p.box, m)
			var bad *badMessage
			switch {
			case errors.As(err, &bad):
				failed[uid] = bad.reason
				res.Failed++
				res.Problems = append(res.Problems, fmt.Sprintf("message %d could not be read and is tried again on the next run: %s", uid, bad.reason))
			case err != nil:
				commit()
				return err
			default:
				if err := dir.write(r); err != nil {
					commit()
					return fmt.Errorf("write a message: %w", err)
				}
				size, mtime, err := dir.messageStat(r.dir)
				if err != nil {
					commit()
					return fmt.Errorf("record a message: %w", err)
				}
				written = append(written, Written{UID: uid, Path: r.dir, Hash: r.hash, Size: size, MTimeNS: mtime})
				res.Fetched++
				res.Skipped += stats.skipped
				res.Problems = append(res.Problems, stats.problems...)
			}
			done++
			if o.Progress != nil {
				o.Progress(Progress{Phase: "fetch", Done: done, Total: total})
			}
		}
		if err := commit(); err != nil {
			return err
		}
	}
	return nil
}

// badMessage is a message that cannot be read. It is recorded as failed and
// tried again; the run goes on.
type badMessage struct{ reason string }

func (e *badMessage) Error() string { return e.reason }

// renderStats is what rendering one message counted.
type renderStats struct {
	skipped  int
	problems []string
}

// decodedSize estimates the decoded size of a part from the encoded size the
// server reports.
func decodedSize(p Part) int64 {
	switch p.Encoding {
	case "base64":
		return p.Size / 4 * 3 * 76 / 78
	case "quoted-printable":
		return p.Size / 3
	}
	return p.Size
}

// messagePDFBudget is MaxMessagePDFBytes; tests lower it.
var messagePDFBudget int64 = MaxMessagePDFBytes

// fatal says an error from the source stops the run: the connection is gone
// or the run was cancelled. Anything else is about the one message.
func fatal(ctx context.Context, err error) bool {
	var ne *NetworkError
	return ctx.Err() != nil || errors.As(err, &ne) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// renderMessage fetches the parts of one message and renders it.
func renderMessage(ctx context.Context, src Source, box Mailbox, m Meta) (rendered, renderStats, error) {
	var stats renderStats
	if m.Err != nil {
		return rendered{}, stats, &badMessage{reason: m.Err.Error()}
	}
	h, err := parseHeaders(m.Header)
	if err != nil {
		return rendered{}, stats, &badMessage{reason: err.Error()}
	}
	date := messageDate(h, m.InternalDate)
	hash := messageHash(h, box.UIDValidity, m.UID)
	parts := m.Parts
	extra := 0
	if len(parts) > MaxParts {
		parts, extra = parts[:MaxParts], len(parts)-MaxParts
	}
	pl := planParts(parts)
	att := attachmentNote{skipped: pl.skipped + extra, oversized: pl.oversized}
	label := fmt.Sprintf("message %d (%s)", m.UID, truncateRunes(orNoSubject(h.Subject), 60))

	var body string
	var cut bool
	if pl.body != nil {
		data, complete, err := src.Part(ctx, m.UID, pl.body.Section, MaxTextFetchBytes)
		if err != nil {
			if fatal(ctx, err) {
				return rendered{}, stats, err
			}
			return rendered{}, stats, &badMessage{reason: err.Error()}
		}
		decoded, partial, err := decodePart(*pl.body, data, MaxTextFetchBytes)
		if err != nil {
			return rendered{}, stats, &badMessage{reason: err.Error()}
		}
		body, cut = prepareBody(decoded, pl.html)
		cut = cut || !complete || partial
	}

	var pdfs []pdfFile
	var held int64 // decoded PDF bytes of this message held for the write
	for _, part := range pl.pdfs {
		if held+min(decodedSize(part), MaxPDFBytes) > messagePDFBudget {
			att.skipped++
			att.oversized++
			continue
		}
		data, complete, err := src.Part(ctx, m.UID, part.Section, encodedLimit(part.Encoding))
		if err != nil {
			// The server could not send the part. The message is tried
			// again on the next run rather than written without it.
			if fatal(ctx, err) {
				return rendered{}, stats, err
			}
			return rendered{}, stats, &badMessage{reason: "an attachment could not be fetched: " + err.Error()}
		}
		var decoded []byte
		partial := false
		if complete {
			decoded, partial, err = decodePart(part, data, MaxPDFBytes)
		}
		data = nil
		switch {
		case !complete, err == nil && partial && len(decoded) >= MaxPDFBytes,
			err == nil && held+int64(len(decoded)) > messagePDFBudget:
			att.skipped++
			att.oversized++
		case err != nil || partial || !looksLikePDF(decoded):
			att.skipped++
			att.unreadable++
			stats.problems = append(stats.problems, label+": an attachment named as a PDF could not be read as one and was not written")
		default:
			name := pdfName(len(pdfs)+1, part.Filename)
			pdfs = append(pdfs, pdfFile{name: name, data: decoded})
			att.written = append(att.written, name)
			held += int64(len(decoded))
		}
	}
	if att.oversized > 0 {
		stats.problems = append(stats.problems, fmt.Sprintf("%s: %s over the size limit (%d MiB a PDF, %d MiB a message) not downloaded",
			label, plural(att.oversized, "PDF", "PDFs"), MaxPDFBytes>>20, MaxMessagePDFBytes>>20))
	}
	stats.skipped = att.skipped
	return rendered{
		dir:      dirFor(date, m.UID, hash),
		hash:     hash,
		markdown: renderMarkdown(h, date, body, cut, att),
		pdfs:     pdfs,
	}, stats, nil
}

func orNoSubject(s string) string {
	if strings.TrimSpace(s) == "" {
		return "no subject"
	}
	return s
}

// looksLikePDF checks for the PDF header near the start, where readers look
// for it.
func looksLikePDF(data []byte) bool {
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	return bytes.Contains(head, []byte("%PDF-"))
}
