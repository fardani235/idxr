package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// lostList is what a run says when the seed list is gone.
const lostList = "Its added URLs are gone: add them again with idxr web add."

// webFolder finds <root>/Web without following a link. exists is false when
// there is none and create is false. created says this call made the folder.
func webFolder(root string, create bool) (dir string, exists, created bool, err error) {
	ws, err := os.OpenRoot(root)
	if err != nil {
		return "", false, false, err
	}
	defer ws.Close()
	dir = filepath.Join(root, Folder)
	info, err := ws.Lstat(Folder)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return dir, false, false, nil
		}
		if err := ws.Mkdir(Folder, 0o700); err != nil {
			return "", false, false, fmt.Errorf("create %s: %w", dir, err)
		}
		created = true
		info, err = ws.Lstat(Folder)
	}
	if err != nil {
		return "", false, created, err
	}
	if !info.IsDir() {
		// A link is refused as well: the pages are written to a real
		// folder inside the workspace, wherever a link points.
		return "", false, created, fmt.Errorf("%s is not a folder; the web source writes only to a real folder of that name", dir)
	}
	return dir, true, created, nil
}

func openFolder(dir string) (*folder, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &folder{root: root}, nil
}

// Add records a URL as a seed. It makes the Web folder and the state when
// they are missing and fetches nothing.
func Add(ctx context.Context, opts Options, raw string) (Change, error) {
	u, err := NormalizeURL(raw)
	if err != nil {
		return Change{}, err
	}
	out := Change{URL: u}
	if opts.Transport == nil && local(u) {
		return out, &URLError{"the URL names this machine or an address that is not public, and the web source connects only to public addresses"}
	}
	dir, _, created, err := webFolder(opts.Root, true)
	if err != nil {
		return out, err
	}
	unlock, err := tryLock(filepath.Join(dir, lockName))
	if err != nil {
		return out, err
	}
	defer unlock()
	st, rebuilt, moved, err := openState(dir, opts.now())
	if err != nil {
		return out, err
	}
	defer st.Close()
	switch {
	case moved != "":
		out.Problems = append(out.Problems, damagedNote(moved))
	case rebuilt && !created:
		// The folder was there and the state was not, so a state was lost,
		// or the folder was made by hand. Say so before the new state hides
		// the loss: a later sync sees a healthy state and cannot report it.
		out.Problems = append(out.Problems, "The Web folder held no state, so a new one was made. "+
			"Any URLs added before are gone: add them again with idxr web add.")
	}
	n, err := st.countSeeds(ctx)
	if err != nil {
		return out, err
	}
	added := false
	if n < MaxSeeds {
		if added, err = st.addSeed(ctx, u, opts.now()); err != nil {
			return out, err
		}
	} else {
		// A full list still reports a URL that is already in it.
		seeds, err := st.seeds(ctx)
		if err != nil {
			return out, err
		}
		known := false
		for _, s := range seeds {
			known = known || s.URL == u
		}
		if !known {
			return out, fmt.Errorf("%w: it holds %d URLs, which is the most it keeps; remove one with idxr web remove", ErrListFull, n)
		}
	}
	out.Duplicate = !added
	out.Seeds, out.Pages, err = listing(ctx, st)
	return out, err
}

// listing is the seed list and the page count of a state.
func listing(ctx context.Context, st *state) ([]SeedStatus, int, error) {
	seeds, err := st.seeds(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := make([]SeedStatus, 0, len(seeds))
	for _, s := range seeds {
		row := SeedStatus{URL: s.URL, Page: s.Page, Error: s.Error}
		if s.AttemptedNS > 0 {
			row.Attempted = time.Unix(0, s.AttemptedNS)
		}
		out = append(out, row)
	}
	pages, err := st.countPages(ctx)
	return out, pages, err
}

// local reports a URL whose host can only be this machine or an address
// that is not public, which a sync would refuse to connect to.
func local(u string) bool {
	parsed, err := url.Parse(u)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(parsed.Hostname(), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return !publicAddr(addr)
	}
	return false
}

func damagedNote(moved string) string {
	return "The web state could not be read and was moved to " + moved + "; a new one was made. " + lostList
}

// Remove takes a URL out of the seed list, with its links. The pages only
// it kept are removed by the next sync. It creates nothing.
func Remove(ctx context.Context, opts Options, raw string) (Change, error) {
	u, err := NormalizeURL(raw)
	if err != nil {
		return Change{}, &NotSeedError{URL: oneLine(raw, 200)}
	}
	out := Change{URL: u}
	dir, exists, _, err := webFolder(opts.Root, false)
	if err != nil {
		return out, err
	}
	if !exists {
		return out, &NotSeedError{URL: u}
	}
	if _, err := os.Lstat(filepath.Join(dir, StateFile)); errors.Is(err, fs.ErrNotExist) {
		return out, &NotSeedError{URL: u}
	}
	unlock, err := tryLock(filepath.Join(dir, lockName))
	if err != nil {
		return out, err
	}
	defer unlock()
	st, _, moved, err := openState(dir, opts.now())
	if err != nil {
		return out, err
	}
	defer st.Close()
	if moved != "" {
		out.Problems = append(out.Problems, damagedNote(moved))
	}
	removed, err := st.removeSeed(ctx, u)
	if err != nil {
		return out, err
	}
	if out.Seeds, out.Pages, err = listing(ctx, st); err != nil {
		return out, err
	}
	if !removed {
		return out, &NotSeedError{URL: u}
	}
	out.Notes = append(out.Notes, "The pages only this URL kept are removed by the next idxr web sync.")
	return out, nil
}

// ReadStatus reads the state without writing anything: no folder, no state,
// and no lock are made. Before the first add it is the zero Status.
func ReadStatus(ctx context.Context, opts Options) (Status, error) {
	var out Status
	dir, exists, _, err := webFolder(opts.Root, false)
	if err != nil || !exists {
		return out, err
	}
	st, err := openStateReadOnly(dir)
	if errors.Is(err, ErrNoState) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer st.Close()
	if out.Seeds, out.Pages, err = listing(ctx, st); err != nil {
		return out, err
	}
	if out.LastSync, err = st.lastSync(ctx); err != nil {
		return out, err
	}
	out.LastError, err = st.meta(ctx, metaLastError)
	return out, err
}

// outcome is how one requested URL ended in this run.
type outcome struct {
	kind fetchKind
	// final is the page's URL, for a page that is held after the fetch and
	// for one that is gone.
	final  string
	status int
	reason string
	// links are the same-host links of the main text, for a page.
	links []string
}

// run is one sync. It holds the state in memory, works on that, and writes
// each change through as it is made; a dry run makes the same changes in
// memory only.
type run struct {
	ctx  context.Context
	opts Options
	res  *Result
	dry  bool

	st  *state
	dir *folder
	f   *fetcher

	seeds  []*seedRow
	pages  map[string]*pageRow
	order  []string // page URLs, in the order first written
	links  map[string][]*linkRow
	byFile map[string]string // file name to page URL
	// start are the pages the state held when the run began: the only ones
	// the removal pass considers.
	start   map[string]bool
	rebuilt bool

	requested int
	capped    int
	outcomes  map[string]*outcome // by requested URL
	finals    map[string]*outcome // by final URL
	// failed counts the problems that are about a page, for the record of
	// the last run.
	failed     int
	firstError string
}

func (r *run) problem(text string) {
	text = oneLine(text, 2*maxErrorRunes)
	r.res.Problems = append(r.res.Problems, text)
}

func (r *run) pageProblem(u, reason string) {
	text := oneLine(u+": "+reason, 2*maxErrorRunes)
	r.res.Problems = append(r.res.Problems, text)
	if r.failed++; r.failed == 1 {
		r.firstError = text
	}
}

// Sync fetches the seeds and their links and brings the Web folder up to
// date. A page that fails is a line in Result.Problems and the run goes on;
// the error is only a run that could not be made or was interrupted.
func Sync(ctx context.Context, opts Options) (Result, error) {
	res := Result{Problems: []string{}}
	dir, exists, _, err := webFolder(opts.Root, false)
	if err != nil {
		return res, err
	}
	if !exists {
		res.Nothing = true
		res.Notes = append(res.Notes, "There is no Web folder in "+opts.Root+", so there is nothing to sync. "+
			"If the folder was removed, its added URLs went with it: add them again with idxr web add.")
		return res, nil
	}
	r := &run{
		ctx: ctx, opts: opts, res: &res, dry: opts.DryRun,
		pages: map[string]*pageRow{}, links: map[string][]*linkRow{}, byFile: map[string]string{},
		start: map[string]bool{}, outcomes: map[string]*outcome{}, finals: map[string]*outcome{},
	}
	if r.dry {
		st, err := openStateReadOnly(dir)
		switch {
		case errors.Is(err, ErrNoState):
			res.Nothing = true
			res.Notes = append(res.Notes, "The Web folder holds no state, so there is no added URL to check. "+
				"A sync would make a new state and keep the page files it finds; URLs that were added before must be added again with idxr web add.")
			return res, nil
		case isDamage(err):
			res.Nothing = true
			res.Notes = append(res.Notes, "The web state cannot be read. A sync would move it aside, make a new one, and keep the page files it finds. "+lostList)
			return res, nil
		case err != nil:
			return res, err
		}
		r.st = st
	} else {
		unlock, err := tryLock(filepath.Join(dir, lockName))
		if err != nil {
			return res, err
		}
		defer unlock()
		st, rebuilt, moved, err := openState(dir, opts.now())
		if err != nil {
			return res, err
		}
		r.st, r.rebuilt, res.Rebuilt = st, rebuilt, rebuilt
		switch {
		case moved != "":
			res.Problems = append(res.Problems, damagedNote(moved))
		case rebuilt:
			res.Notes = append(res.Notes, "The Web folder held no state, so a new one was made. "+
				"URLs that were added before are gone: add them again with idxr web add.")
		}
	}
	defer r.st.Close()
	if r.dir, err = openFolder(dir); err != nil {
		return res, err
	}
	defer r.dir.Close()
	r.f = newFetcher(opts)
	defer r.f.close()

	err = r.sync()
	res.Seeds, res.Pages = len(r.seeds), len(r.pages)
	if !r.dry {
		// The end of the run is recorded even when it was interrupted.
		last := ""
		switch {
		case err != nil && ctx.Err() != nil:
			last = "The last sync was interrupted."
		case err != nil:
			last = oneLine("The last sync stopped: "+err.Error(), maxErrorRunes)
		case r.failed == 1:
			last = oneLine(r.firstError, maxErrorRunes)
		case r.failed > 1:
			last = oneLine(fmt.Sprintf("%d pages had a problem; the first: %s", r.failed, r.firstError), maxErrorRunes)
		}
		if ferr := r.st.finish(context.WithoutCancel(ctx), opts.now(), err == nil, last); ferr != nil && err == nil {
			err = ferr
		}
	}
	return res, err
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
	if err := r.adopt(); err != nil {
		return err
	}
	if len(r.seeds) == 0 {
		r.res.Nothing = true
		if !r.rebuilt {
			r.res.Notes = append(r.res.Notes, "No URL is added, so nothing was fetched. Add one with idxr web add <url>.")
		}
	}

	// The seeds first, in the order they were added, so that the page cap
	// never leaves a seed out for the links of an earlier one.
	for _, s := range r.seeds {
		if err := r.seed(s); err != nil {
			return err
		}
	}
	for _, s := range r.seeds {
		rows := r.links[s.URL]
		if len(rows) > MaxLinksPerSeed {
			rows = rows[:MaxLinksPerSeed]
		}
		for _, l := range rows {
			if err := r.link(l); err != nil {
				return err
			}
		}
	}
	if r.capped > 0 {
		r.res.Dropped += r.capped
		r.problem(fmt.Sprintf("The run reached %d pages; %s not fetched.", MaxPagesPerRun, count(r.capped, "page was", "pages were")))
	}
	return r.sweep()
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// load reads the state into memory. A row that names a file no run could
// have written is dropped, and its file is left alone.
func (r *run) load() error {
	seeds, err := r.st.seeds(r.ctx)
	if err != nil {
		return err
	}
	for i := range seeds {
		r.seeds = append(r.seeds, &seeds[i])
	}
	pages, err := r.st.pages(r.ctx)
	if err != nil {
		return err
	}
	for i := range pages {
		p := &pages[i]
		n, nerr := NormalizeURL(p.URL)
		if nerr != nil || n != p.URL || !generatedName.MatchString(p.File) || r.byFile[p.File] != "" {
			r.problem("The state held a page record that this tool did not write (" + p.URL + "); the record was dropped and no file was touched.")
			if !r.dry {
				if err := r.st.deletePage(r.ctx, p.URL); err != nil {
					return err
				}
			}
			continue
		}
		r.pages[p.URL] = p
		r.order = append(r.order, p.URL)
		r.byFile[p.File] = p.URL
		r.start[p.URL] = true
	}
	links, err := r.st.links(r.ctx)
	if err != nil {
		return err
	}
	for i := range links {
		l := &links[i]
		r.links[l.Seed] = append(r.links[l.Seed], l)
	}
	// A pointer to a page that is not held points at nothing.
	for _, s := range r.seeds {
		if s.Page != "" && r.pages[s.Page] == nil {
			s.Page = ""
		}
	}
	for _, rows := range r.links {
		for _, l := range rows {
			if l.FinalURL != "" && r.pages[l.FinalURL] == nil {
				l.FinalURL = ""
			}
		}
	}
	return nil
}

// adopt looks at the files in the folder that the state does not record. A
// file with a generated name whose header names a URL, and whose name is the
// name that title and URL generate, is taken into the state: it is what a
// lost state had written. Every other file is left alone and named once.
func (r *run) adopt() error {
	names, _, err := r.dir.names()
	if err != nil {
		return err
	}
	var strangers []string
	for _, name := range names {
		if r.byFile[name] != "" {
			continue
		}
		if r.adoptFile(name) {
			continue
		}
		strangers = append(strangers, name)
	}
	if len(strangers) == 0 {
		return nil
	}
	shown := strangers
	more := ""
	if len(shown) > 20 {
		more = fmt.Sprintf(", and %d more", len(shown)-20)
		shown = shown[:20]
	}
	r.problem(count(len(strangers), "entry in "+Folder+" was", "entries in "+Folder+" were") +
		" not written by this state and left alone: " + strings.Join(shown, ", ") + more + ".")
	return nil
}

func (r *run) adoptFile(name string) bool {
	if !generatedName.MatchString(name) {
		return false
	}
	data, err := r.dir.read(name)
	if err != nil {
		return false
	}
	title, u, body, ok := parseHeader(data)
	if !ok || fileName(title, u) != name || r.pages[u] != nil {
		return false
	}
	size, mtime, err := r.dir.stat(name)
	if err != nil {
		return false
	}
	p := &pageRow{URL: u, File: name, Title: title, BodyHash: bodyHash(body), Size: size, MTimeNS: mtime}
	if !r.dry {
		if err := r.st.putPage(r.ctx, *p); err != nil {
			return false
		}
	}
	r.pages[u] = p
	r.order = append(r.order, u)
	r.byFile[name] = u
	r.res.Adopted++
	return true
}

// owned reports whether the file a record names may be replaced or removed
// for it: there is no such file, or it is a regular file whose header names
// the record's URL. The state can be edited, and a name of the generated
// form can be a file of the person's own, so the record alone is not
// enough: the file has to say it is that page.
func (r *run) owned(p *pageRow) bool {
	if !r.dir.present(p.File) {
		return true
	}
	data, err := r.dir.read(p.File)
	if err != nil {
		return false
	}
	_, u, _, ok := parseHeader(data)
	return ok && u == p.URL
}

const notOwned = " is not the page file this state wrote any more (its header does not name the page), so it was left alone"

// intact reports whether a page's file is as the state recorded it.
func (r *run) intact(p *pageRow) bool {
	size, mtime, err := r.dir.stat(p.File)
	return err == nil && size == p.Size && mtime == p.MTimeNS
}

// visit fetches one URL, once per run, and brings its page up to date.
// expect is the final URL its last fetch ended at, or "". It returns nil
// when the page cap left the URL out.
func (r *run) visit(req, expect string) (*outcome, error) {
	if o := r.outcomes[req]; o != nil {
		return o, nil
	}
	if r.requested >= MaxPagesPerRun {
		r.capped++
		return nil, nil
	}
	r.requested++
	if r.opts.Progress != nil {
		r.opts.Progress(Progress{Done: r.requested, URL: req})
	}
	held := r.pages[expect]
	etag, modified := "", ""
	if held != nil && held.FetchedNS != 0 && r.intact(held) {
		// A file that was edited or deleted is written again, so its page
		// is asked for whole.
		etag, modified = held.ETag, held.LastModified
	}
	got, err := r.f.page(r.ctx, req, etag, modified)
	if err != nil {
		return nil, err
	}
	if got.kind == fetchNotModified && (held == nil || got.final.String() != expect || (etag == "" && modified == "")) {
		// The answer is about a page that is not the one held.
		if got, err = r.f.page(r.ctx, req, "", ""); err != nil {
			return nil, err
		}
		if got.kind == fetchNotModified {
			got = fetched{status: got.status, reason: "the site answered 304 to a request that was not conditional"}
		}
	}
	o := &outcome{kind: got.kind, status: got.status, reason: got.reason}
	switch got.kind {
	case fetchNotModified:
		r.res.Fetched++
		o.final = expect
		if r.finals[expect] == nil {
			r.res.Unchanged++
			r.finals[expect] = o
			if err := r.touch(held, ""); err != nil {
				return nil, err
			}
		}
	case fetchGone:
		o.final = got.final.String()
		o.reason = fmt.Sprintf("the site answered %d: the page is gone", got.status)
		if r.pages[o.final] != nil {
			if err := r.removePage(o.final); err != nil {
				return nil, err
			}
			o.reason += ", and its copy was removed"
		}
		r.pageProblem(req, o.reason)
	case fetchPage:
		r.res.Fetched++
		final := got.final.String()
		if prev := r.finals[final]; prev != nil {
			// Another URL of this run ended at the same page.
			*o = *prev
			break
		}
		o.final = final
		ex, reason := extractPage(got.body, got.contentType, got.final, r.opts.maxNodes)
		if reason == "" {
			reason, err = r.writePage(final, ex, got)
			if err != nil {
				return nil, err
			}
		}
		if reason != "" {
			o.kind, o.reason, o.final = fetchFailed, reason, ""
			if err := r.touch(r.pages[final], reason); err != nil {
				return nil, err
			}
			r.pageProblem(req, reason+r.keeps(final))
		} else {
			o.links = ex.Links
		}
		r.finals[final] = o
	default:
		if err := r.touch(held, got.reason); err != nil {
			return nil, err
		}
		r.pageProblem(req, got.reason+r.keeps(expect))
	}
	r.outcomes[req] = o
	return o, nil
}

// keeps ends a problem line with what happened to the copy that is held.
func (r *run) keeps(u string) string {
	if u != "" && r.pages[u] != nil {
		return "; its copy is kept"
	}
	return ""
}

// touch records the error of a page's last fetch, or clears it.
func (r *run) touch(p *pageRow, reason string) error {
	if p == nil {
		return nil
	}
	reason = oneLine(reason, maxErrorRunes)
	if p.Error == reason {
		return nil
	}
	p.Error = reason
	if r.dry {
		return nil
	}
	return r.st.putPage(r.ctx, *p)
}

// writePage brings the file and the record of a fetched page up to date. A
// page whose text, title, and file are as recorded is not written. reason
// is set when the page could not be written and what is held was kept.
func (r *run) writePage(final string, ex extracted, got fetched) (reason string, err error) {
	name := fileName(ex.Title, final)
	hash := bodyHash(ex.Body)
	old := r.pages[final]
	row := pageRow{
		URL: final, File: name, Title: ex.Title, BodyHash: hash, ETag: got.etag, LastModified: got.lastModified,
		FetchedNS: r.opts.now().UnixNano(), Status: got.status,
	}
	if old != nil && old.File == name && old.BodyHash == hash && old.Title == ex.Title && r.intact(old) {
		row.Size, row.MTimeNS = old.Size, old.MTimeNS
		r.res.Unchanged++
		return "", r.putPage(row)
	}
	if old != nil && old.File == name && !r.owned(old) {
		return "the file " + name + notOwned, nil
	}
	if old == nil || old.File != name {
		// The name is new for this page. It is taken only when nothing
		// holds it: a file the state does not record is never overwritten.
		if owner := r.byFile[name]; owner != "" && owner != final {
			return "its file name " + name + " belongs to the page " + owner + ", so it was not written", nil
		}
		if r.dir.present(name) {
			return "a file named " + name + " is in " + Folder + " and this state did not write it, so it was not overwritten", nil
		}
	}
	if !r.dry {
		if err := r.dir.write(name, pageContent(ex.Title, final, ex.Body)); err != nil {
			return "its file could not be written: " + oneLine(err.Error(), 200), nil
		}
		if row.Size, row.MTimeNS, err = r.dir.stat(name); err != nil {
			return "its file could not be read back: " + oneLine(err.Error(), 200), nil
		}
	}
	if err := r.putPage(row); err != nil {
		return "", err
	}
	r.res.Written++
	if old == nil {
		r.res.Added++
		return "", nil
	}
	r.res.Updated++
	if old.File != name {
		// The title changed: the page has a new name and the old file goes.
		delete(r.byFile, old.File)
		if !r.owned(old) {
			r.problem("The old file " + old.File + " of " + final + notOwned + ".")
		} else if !r.dry {
			if err := r.dir.remove(old.File); err != nil {
				r.problem("The old file " + old.File + " of " + final + " could not be removed: " + err.Error())
			}
		}
	}
	return "", nil
}

func (r *run) putPage(row pageRow) error {
	if r.pages[row.URL] == nil {
		r.order = append(r.order, row.URL)
	}
	p := row
	r.pages[row.URL] = &p
	r.byFile[row.File] = row.URL
	if r.dry {
		return nil
	}
	return r.st.putPage(r.ctx, row)
}

// removePage removes a page's file and its record, and clears every pointer
// to it. Only a file the state records is removed.
func (r *run) removePage(u string) error {
	p := r.pages[u]
	if p == nil {
		return nil
	}
	if !r.owned(p) {
		// The record goes; the file is not this page's to remove.
		r.problem("The file " + p.File + " of " + u + notOwned + "; its record was dropped.")
		if !r.dry {
			if err := r.st.deletePage(r.ctx, u); err != nil {
				return err
			}
		}
		r.forget(u, p)
		return nil
	}
	if !r.dry {
		if err := r.dir.remove(p.File); err != nil {
			r.problem("The file " + p.File + " of " + u + " could not be removed: " + err.Error())
			return nil
		}
		if err := r.st.deletePage(r.ctx, u); err != nil {
			return err
		}
	}
	r.forget(u, p)
	r.res.Removed++
	return nil
}

// forget takes a page out of the run's picture of the state.
func (r *run) forget(u string, p *pageRow) {
	delete(r.pages, u)
	delete(r.byFile, p.File)
	for _, s := range r.seeds {
		if s.Page == u {
			s.Page = ""
		}
	}
	for _, rows := range r.links {
		for _, l := range rows {
			if l.FinalURL == u {
				l.FinalURL = ""
			}
		}
	}
}

// seed fetches one seed. Its link rows are replaced only after its fetch,
// its extraction, and its page write succeeded; otherwise they stay, so a
// page that only this seed links to is not removed because the seed failed.
func (r *run) seed(s *seedRow) error {
	r.res.Considered++
	o, err := r.visit(s.URL, s.Page)
	if err != nil {
		return err
	}
	if o == nil {
		r.res.Considered += min(len(r.links[s.URL]), MaxLinksPerSeed)
		return nil
	}
	s.AttemptedNS, s.Status = r.opts.now().UnixNano(), o.status
	if o.kind != fetchPage {
		r.res.Considered += min(len(r.links[s.URL]), MaxLinksPerSeed)
		switch o.kind {
		case fetchNotModified:
			s.Error = ""
		case fetchGone:
			s.Page, s.Error = "", oneLine(o.reason, maxErrorRunes)
		default:
			s.Error = oneLine(o.reason, maxErrorRunes)
		}
		if r.dry {
			return nil
		}
		return r.st.putSeed(r.ctx, *s)
	}
	s.Page, s.Error = o.final, ""
	found := o.links
	r.res.Considered += len(found)
	if len(found) > MaxLinksPerSeed {
		over := len(found) - MaxLinksPerSeed
		r.res.Dropped += over
		r.problem(fmt.Sprintf("%s: %s past the first %d not followed.", s.URL, count(over, "link was", "links were"), MaxLinksPerSeed))
		found = found[:MaxLinksPerSeed]
	}
	before := map[string]*linkRow{}
	for _, l := range r.links[s.URL] {
		before[l.URL] = l
	}
	rows := make([]*linkRow, 0, len(found))
	flat := make([]linkRow, 0, len(found))
	for _, u := range found {
		l := &linkRow{Seed: s.URL, URL: u}
		if prev := before[u]; prev != nil {
			// A link that is still there keeps what its last fetch found,
			// so its page stays kept until it is fetched again.
			*l = *prev
		}
		rows = append(rows, l)
		flat = append(flat, *l)
	}
	r.links[s.URL] = rows
	if r.dry {
		return nil
	}
	return r.st.replaceLinks(r.ctx, *s, flat)
}

// link fetches one linked page and records where it ended.
func (r *run) link(l *linkRow) error {
	o, err := r.visit(l.URL, l.FinalURL)
	if err != nil {
		return err
	}
	if o == nil {
		return nil
	}
	before := *l
	l.Status = o.status
	switch o.kind {
	case fetchPage, fetchNotModified:
		l.FinalURL, l.Error = o.final, ""
	case fetchGone:
		l.FinalURL, l.Error = "", oneLine(o.reason, maxErrorRunes)
	default:
		l.Error = oneLine(o.reason, maxErrorRunes)
	}
	if r.dry || *l == before {
		return nil
	}
	return r.st.putLink(r.ctx, *l)
}

// sweep removes the pages the state held at the start that no seed and no
// link keeps. A run that made a new state removes none: it has no seed yet,
// and would otherwise remove every page it just adopted. A page that was
// adopted and never fetched by this state is not removed either: the state
// never knew what kept it.
func (r *run) sweep() error {
	if r.rebuilt {
		return nil
	}
	kept := map[string]bool{}
	for _, s := range r.seeds {
		if s.Page != "" {
			kept[s.Page] = true
		}
	}
	for _, rows := range r.links {
		for _, l := range rows {
			if l.FinalURL != "" {
				kept[l.FinalURL] = true
			}
		}
	}
	for _, u := range r.order {
		p := r.pages[u]
		if p == nil || !r.start[u] || kept[u] {
			continue
		}
		if p.FetchedNS == 0 {
			if r.dir.present(p.File) {
				continue
			}
			// The adopted file was deleted by hand; only its record is left.
			if !r.dry {
				if err := r.st.deletePage(r.ctx, u); err != nil {
					return err
				}
			}
			delete(r.pages, u)
			delete(r.byFile, p.File)
			continue
		}
		if err := r.removePage(u); err != nil {
			return err
		}
	}
	return nil
}
