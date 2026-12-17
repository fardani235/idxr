package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"idxr/internal/config"
	"idxr/internal/gdocs"
	"idxr/internal/llm"
	"idxr/internal/safetext"
)

const googleHelp = `idxr google keeps local Markdown copies of the Google Docs you own, and
local copies of the PDF files you own in Google Drive, in a workspace, as
files that idxr indexes and cites like any note.

Usage:
  idxr google setup            consent once, and store the grant in the keyring
  idxr google sync [flags]     list the documents and PDFs and update the files
  idxr google status [flags]   show the account and the last syncs

setup needs a terminal and an OAuth client of your own: idxr ships none. In
the Google Cloud console, make a project, set its consent screen to External
and publish it to production, turn on the Drive API, and create an OAuth
client of the type Desktop app. setup asks for its client ID and client
secret, sends you to Google to consent to the drive.readonly scope, and
waits on 127.0.0.1 for the answer. The address to open is always printed: a
browser on another machine can open it, and the address that browser ends on
can be pasted back into the terminal. Setup then names the account that
consented and asks before it stores anything. The client secret and the
refresh token go to the operating system keyring, under service idxr; the
client ID and the account go to the configuration file. Neither secret is ever
written to the file, shown, or taken as a flag.

Know before you consent: Google shows a warning for an app it has not
verified, and drive.readonly is a restricted scope under Google's policy for
such apps. While the app is in Testing instead of production, its refresh
token expires after seven days and setup must be run again. The grant can
read all of your Drive; idxr only lists the Google Docs and the PDF files
you own, exports the documents, downloads the PDFs, and reads the names of
their folders. The source is meant for a
personal Google account: a Google Workspace administrator may block the app.

sync runs two passes, the Docs and then the PDFs. The Docs pass writes one
Markdown file per document into the Google Docs folder inside the
workspace's folder: the title, a Drive line with the link, a Folder line
with the Drive folder path, and the exported text. Only Google Docs you own
that are not in the trash are copied as documents: no Sheets, Slides, or
Word files, no documents shared with you, no shared drives, no comments, no
suggestions, and no images. A hidden state database in that folder,
.idxr-google.db, records what was written.

The PDF pass downloads the PDF files you own that are not in the trash into
the Drive PDFs folder beside it, as the bytes Drive holds: no conversion
and no header, and the sync does no OCR itself. idxr index can OCR the
scanned pages of a copied PDF when tesseract and pdftoppm are installed;
without them a scanned PDF has no text to index. A file is
named from its title and its Drive ID, such as report-1a2b3c4d.pdf, and all
of them sit in that one folder; the Drive folder path is kept in the hidden
state, .idxr-drive-pdfs.db. PDFs shared with you, PDFs in shared drives,
and PDFs owned by someone else are not copied. --no-pdfs skips the PDF
pass and leaves that folder as it is. idxr index reads the PDFs page by
page, and an answer quotes them in place.

A document that did not change is not exported again. One that changed, was
renamed or moved, or whose file was edited here, is exported and replaced.
A PDF is downloaded again only when Drive's MD5 or size changed or its file
is missing; a new title renames its file, and a new Drive folder is only
recorded. A PDF file that was changed here is never replaced or removed: it
is reported until it is moved away. A PDF over 256 MiB is reported and
keeps its old copy.
A document that is gone from the listing, because it was deleted, trashed,
or is no longer yours, has its file removed, and only when the listing was
complete. A document that fails, or is over Drive's export size ceiling of
10 MB, is reported and keeps its old copy, and the run goes on. Only files
this command wrote, whose header still names their document, or whose bytes
are still the PDF it wrote, are ever replaced or removed; any other file in
Google Docs or Drive PDFs is left alone and named. When its state is lost, a
PDF file is kept only when its size and MD5 are the ones Drive gives. A
folder copied from one account is not changed by a sync for another. Run
idxr index after a sync to search the documents and PDFs.

sync and status use the active workspace; --workspace NAME or
IDXR_WORKSPACE selects another. google has no --folder and ignores
IDXR_FOLDER: a folder given for one run is not a workspace. It opens no
index and no model, so a remote model that was not confirmed does not stop
it. It connects to Google's token endpoint and to the Drive API, and to
nothing else. The Google Docs and Drive PDFs folders are two of the four
places idxr writes inside a folder it indexes; the others are the Web
folder of idxr web and the Database folder of idxr db.

The summary and the status go to standard output; progress and one line per
problem go to standard error.

The two passes are independent: when one cannot run, the other still runs
and its work is kept and reported, and the command exits 1. With --json the
top-level folder and counts are the Docs pass's, and a pdfs object holds the
PDF pass's: listed, downloaded, unchanged, removed, and failed for sync;
count, last_sync, and last_error for status.

Exit status: 0 the command completed, also when a document or a PDF failed;
1 the configuration, workspace, folder, state, lock, or grant cannot be
used, a listing failed, the consent was refused, or setup has not been run;
2 usage error, or setup without a terminal; 130 or 143 interrupted.

Flags of sync and status (setup takes none):
  --workspace name  use the workspace with this name for this run
  --dry-run         with sync: report what would change; write nothing
  --no-pdfs         with sync: skip the PDF pass; Drive PDFs is not touched
  --json            write one JSON document to standard output
`

// googleWarning is what setup says before it asks for the client.
const googleWarning = `idxr google setup needs an OAuth client of your own Google Cloud project.
Before you go on:

  - The client must be of the type Desktop app, in a project whose consent
    screen is an External app published to production, with the Drive API
    turned on. idxr ships no client and no credential.
  - Google shows an "unverified app" warning for it. The scope asked for,
    drive.readonly, is a restricted scope, and an unverified app is subject
    to Google's restricted-scope policy.
  - While the app is in Testing, its refresh token expires after seven days,
    and the sync stops until setup is run again.
  - The grant can read all of your Drive. idxr only lists the Google Docs
    and the PDF files you own, exports the documents, downloads the PDFs,
    and reads the names of their folders. idxr google sync copies the
    PDFs too, unless it is given --no-pdfs.
  - This is meant for a personal Google account. A Google Workspace
    administrator may block the app.

The client secret and the refresh token are stored in the operating system
keyring, never in the configuration file.

`

// googleNotSetUp is the refusal of sync and status before setup.
const googleNotSetUp = "Google Docs is not set up here. Run idxr google setup in a terminal first."

// googleNoConfig is the refusal of sync and status when there is no
// configuration file at all. It names idxr google setup as well as the setup
// screen, since both steps are needed.
const googleNoConfig = "There is no configuration yet. Run idxr --setup in a terminal once to add the first workspace, " +
	"and idxr google setup to consent. Nothing was changed."

// googleDocument is the --json output of a google usage error, and the keys
// every google document carries. Its keys are a contract; see
// documentVersion.
type googleDocument struct {
	Version  int      `json:"version"`
	Command  string   `json:"command"`
	Action   string   `json:"action"`
	OK       bool     `json:"ok"`
	Folder   string   `json:"folder"`
	Problems []string `json:"problems"`
	Error    string   `json:"error"`
}

// googleSyncDocument is the --json output of google sync. The top-level
// folder and counters are the Docs pass's; pdfs holds the PDF pass's.
type googleSyncDocument struct {
	Version   int            `json:"version"`
	Command   string         `json:"command"`
	Action    string         `json:"action"`
	OK        bool           `json:"ok"`
	Folder    string         `json:"folder"`
	Listed    int            `json:"listed"`
	Exported  int            `json:"exported"`
	Unchanged int            `json:"unchanged"`
	Removed   int            `json:"removed"`
	Failed    int            `json:"failed"`
	DryRun    bool           `json:"dry_run"`
	PDFs      googleSyncPDFs `json:"pdfs"`
	Problems  []string       `json:"problems"`
	Error     string         `json:"error"`
}

// googleSyncPDFs are the counts of the PDF pass of a sync. They are zero
// when the pass did not run, as with --no-pdfs.
type googleSyncPDFs struct {
	Listed     int `json:"listed"`
	Downloaded int `json:"downloaded"`
	Unchanged  int `json:"unchanged"`
	Removed    int `json:"removed"`
	Failed     int `json:"failed"`
}

// googleStatusDocument is the --json output of google status. The
// top-level folder, documents, last_sync, and last_error are the Docs';
// pdfs holds the PDFs'.
type googleStatusDocument struct {
	Version   int              `json:"version"`
	Command   string           `json:"command"`
	Action    string           `json:"action"`
	OK        bool             `json:"ok"`
	Folder    string           `json:"folder"`
	Account   string           `json:"account"`
	Documents int              `json:"documents"`
	LastSync  string           `json:"last_sync"`
	LastError string           `json:"last_error"`
	PDFs      googleStatusPDFs `json:"pdfs"`
	Problems  []string         `json:"problems"`
	Error     string           `json:"error"`
}

// googleStatusPDFs is the PDF side of a status.
type googleStatusPDFs struct {
	Count     int    `json:"count"`
	LastSync  string `json:"last_sync"`
	LastError string `json:"last_error"`
}

// googleStores are the keyring entries of the grant of account: the client
// secret and the refresh token. They are always under idxr's own service
// and named after the account, so a configuration file cannot point them at
// another program's secret, and a changed account has no grant.
func (e *cmdEnv) googleStores(account string) (secret, token llm.SecretStore) {
	sa, ta := config.GoogleSecretAccount(account), config.GoogleTokenAccount(account)
	if e.secretsFor != nil {
		return e.secretsFor(sa), e.secretsFor(ta)
	}
	return llm.NewOSKeyring(llm.KeyringService, sa), llm.NewOSKeyring(llm.KeyringService, ta)
}

func runGoogle(e *cmdEnv, args []string) int {
	c := &common{name: "google", flags: flag.NewFlagSet("idxr google", flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	var dryRun, noPDFs bool
	c.flags.StringVar(&c.workspace, "workspace", "", "")
	c.flags.StringVar(&c.folder, "folder", "", "")
	c.flags.BoolVar(&c.json, "json", false, "")
	c.flags.BoolVar(&dryRun, "dry-run", false, "")
	c.flags.BoolVar(&noPDFs, "no-pdfs", false, "")

	// The documents share their first keys; end fills whichever one the
	// action has.
	doc := googleDocument{Version: documentVersion, Command: "google", Problems: []string{}}
	status := googleStatusDocument{Version: documentVersion, Command: "google", Action: "status"}
	sync := googleSyncDocument{Version: documentVersion, Command: "google", Action: "sync"}
	end := func(code int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			ok := failure == "" && code == exitOK
			var v any
			switch doc.Action {
			case "sync":
				sync.OK, sync.Error, sync.Folder, sync.Problems = ok, failure, doc.Folder, doc.Problems
				v = sync
			case "status":
				status.OK, status.Error, status.Folder, status.Problems = ok, failure, doc.Folder, doc.Problems
				v = status
			default:
				doc.OK, doc.Error = ok, failure
				v = doc
			}
			if err := e.writeDocument(v); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return code
	}
	usage := func(problem string) int { return end(exitUsage, c.usage(problem)) }

	positional, err := interleaved(c.flags, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(e.stderr, googleHelp)
		return exitOK
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return usage(sentence(err.Error()))
	}
	if len(positional) == 0 {
		return usage("Give a subcommand: setup, sync, or status")
	}
	sub := positional[0]
	switch sub {
	case "help":
		fmt.Fprint(e.stderr, googleHelp)
		return exitOK
	case "setup", "sync", "status":
	default:
		return usage("Unknown subcommand " + strconv.Quote(safetext.Truncate(sub, 40)) + "; give setup, sync, or status")
	}
	doc.Action = sub
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	switch {
	case given["folder"]:
		return usage("--folder is not used with google: a folder given for one run is not a workspace and has no Google Docs folder. Give --workspace")
	case len(positional) > 1:
		return usage(sub + " takes no argument")
	case sub == "setup" && (given["workspace"] || given["json"] || given["dry-run"] || given["no-pdfs"]):
		return usage("setup takes no flag: it is for the whole configuration, and it talks to a person")
	case c.workspaceProblem("") != "":
		return usage(c.workspaceProblem(""))
	case given["dry-run"] && sub != "sync":
		return usage("--dry-run is only used with sync")
	case given["no-pdfs"] && sub != "sync":
		return usage("--no-pdfs is only used with sync")
	}
	if sub == "setup" {
		if !e.stdinIsTerminal {
			return usage("The consent needs a terminal: setup asks for the client secret and waits for you to consent in a browser")
		}
		return runGoogleSetup(e)
	}

	cfg, _, root, failure := e.sourceRootFor(strings.TrimSpace(c.workspace), googleNoConfig)
	if failure != "" {
		return end(exitFailure, failure)
	}
	folder := filepath.Join(root, gdocs.Folder)
	doc.Folder = folder
	if !cfg.Google.Set() {
		return end(exitFailure, googleNotSetUp)
	}
	account := cfg.Google.Account
	opts := gdocs.Options{
		Root: root, Version: version, ClientID: cfg.Google.ClientID, Account: account, DryRun: dryRun,
		Endpoints: e.googleEndpoints, Transport: e.googleTransport, Wait: e.googleWait,
	}
	text := func(s string) int {
		if !c.json {
			if _, err := io.WriteString(e.stdout, s); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return end(exitOK, "")
	}

	if sub == "status" {
		statusFailure := func(err error) int {
			if gdocs.IsDamaged(err) {
				return end(exitFailure, sentence(err.Error())+". The next idxr google sync moves it aside and makes a new one; no file is removed.")
			}
			return end(exitFailure, googleFailure("status", err))
		}
		st, err := gdocs.ReadStatus(e.ctx, opts)
		if err != nil {
			return statusFailure(err)
		}
		pst, err := gdocs.ReadPDFStatus(e.ctx, opts)
		if err != nil {
			return statusFailure(err)
		}
		status.Account, status.Documents, status.LastError = account, st.Documents, st.LastError
		status.PDFs.Count, status.PDFs.LastError = pst.Documents, pst.LastError
		// when is a last sync as the text shows it, and as the document
		// holds it.
		when := func(st gdocs.Status) (text, stamp string) {
			if st.LastSync.IsZero() {
				return "never; run idxr google sync", ""
			}
			return st.LastSync.Local().Format("2006-01-02 15:04:05 -0700"), st.LastSync.UTC().Format(time.RFC3339)
		}
		orNone := func(s string) string {
			if s == "" {
				return "none"
			}
			return s
		}
		last, stamp := when(st)
		pdfLast, pdfStamp := when(pst)
		status.LastSync, status.PDFs.LastSync = stamp, pdfStamp
		var b strings.Builder
		for _, r := range [][2]string{{"account", account}, {"folder", folder}, {"documents", fmt.Sprint(st.Documents)},
			{"last sync", last}, {"last error", orNone(st.LastError)},
			{"pdf folder", filepath.Join(root, gdocs.PDFFolder)}, {"pdfs", fmt.Sprint(pst.Documents)},
			{"pdf sync", pdfLast}, {"pdf error", orNone(pst.LastError)}} {
			fmt.Fprintf(&b, "%-10s  %s\n", r[0], safetext.Line(r[1]))
		}
		return text(b.String())
	}

	// sync
	sync.DryRun = dryRun
	secretStore, tokenStore := e.googleStores(account)
	secret, serr := secretStore.Get()
	token, terr := tokenStore.Get()
	switch {
	case errors.Is(serr, llm.ErrNoKeyring) || errors.Is(terr, llm.ErrNoKeyring):
		return end(exitFailure, "The operating system keyring, which holds the Google grant, is not available. "+
			"Run idxr google sync where the keyring is, or run idxr google setup there.")
	case serr != nil || terr != nil || strings.TrimSpace(secret) == "" || strings.TrimSpace(token) == "":
		return end(exitFailure, "The keyring holds no Google grant for "+account+". Run idxr google setup in a terminal to consent; "+
			"writing the client ID and the account with idxr config set does not complete it.")
	}
	opts.Grant = gdocs.Grant{ClientSecret: strings.TrimSpace(secret), RefreshToken: strings.TrimSpace(token)}
	// A refresh token Google issues in place of the stored one is kept, and
	// the PDF pass uses it: the old one may stop working.
	opts.SaveRefreshToken = func(t string) error {
		// Taken first: Google may have revoked the old one already, also
		// when the keyring cannot keep the new one.
		opts.Grant.RefreshToken = t
		return tokenStore.Set(t)
	}

	verb := "syncing "
	if dryRun {
		verb = "checking "
	}
	opts.Progress = func(p gdocs.Progress) {
		if p.PDF {
			e.say(fmt.Sprintf("downloading %d of %d: %s", p.Done, p.Total, p.Title))
			return
		}
		e.say(fmt.Sprintf("exporting %d of %d: %s", p.Done, p.Total, p.Title))
	}
	report := func(problems, notes []string) {
		for _, p := range problems {
			doc.Problems = append(doc.Problems, p)
			e.say(p)
		}
		for _, n := range notes {
			e.say(n)
		}
	}
	interrupted := func(exported, downloaded int) int {
		written := plural(exported, "document was", "documents were")
		if downloaded > 0 {
			written = plural(exported, "document", "documents") + " and " + plural(downloaded, "PDF", "PDFs") + " were"
		}
		return end(e.interrupted(), "The google sync was interrupted. "+written+" written before it stopped; the next run goes on.")
	}

	// The Docs pass, then the PDF pass. They are independent: a side that
	// cannot run is reported and the other still runs, unless what stopped
	// it is the grant itself, which the other side would meet the same way.
	e.say(verb + folder)
	res, err := gdocs.Sync(e.ctx, opts)
	sync.Listed, sync.Exported, sync.Unchanged, sync.Removed, sync.Failed = res.Listed, res.Exported, res.Unchanged, res.Removed, res.Failed
	report(res.Problems, res.Notes)
	var failures, summaries []string
	if err != nil {
		if e.ctx.Err() != nil {
			return interrupted(res.Exported, 0)
		}
		failures = append(failures, googleFailure("sync", err))
	} else {
		summaries = append(summaries, googleSummary(account, folder, res, dryRun))
	}
	if !noPDFs && !grantWide(err) {
		pdfFolder := filepath.Join(root, gdocs.PDFFolder)
		e.say(verb + pdfFolder)
		pres, perr := gdocs.SyncPDFs(e.ctx, opts)
		sync.PDFs = googleSyncPDFs{Listed: pres.Listed, Downloaded: pres.Downloaded, Unchanged: pres.Unchanged,
			Removed: pres.Removed, Failed: pres.Failed}
		report(pres.Problems, pres.Notes)
		if perr != nil {
			if e.ctx.Err() != nil {
				return interrupted(res.Exported, pres.Downloaded)
			}
			failures = append(failures, googleFailure("sync of the Drive PDFs", perr))
		} else {
			summaries = append(summaries, googlePDFSummary(account, pdfFolder, pres, dryRun))
		}
	}
	if len(failures) > 0 {
		// The work of a side that ran is kept and its summary shown; the
		// command still fails.
		if !c.json && len(summaries) > 0 {
			io.WriteString(e.stdout, strings.Join(summaries, "\n")+"\n")
		}
		return end(exitFailure, strings.Join(failures, " "))
	}
	return text(strings.Join(summaries, "\n") + "\n")
}

// grantWide reports an error of one pass that is about the grant, not
// about that pass's folder: the other pass would fail the same way.
func grantWide(err error) bool {
	var grant *gdocs.GrantError
	var account *gdocs.AccountError
	return errors.Is(err, gdocs.ErrNoGrant) || errors.As(err, &grant) || (errors.As(err, &account) && !account.InState)
}

// googleFailure turns a google error into a sentence that names what to do.
// The errors of the package never hold a secret. sub is the subcommand that
// failed, sync or status, and the default names it rather than guessing.
func googleFailure(sub string, err error) string {
	var newer *gdocs.NewerStateError
	var grant *gdocs.GrantError
	var notFolder *gdocs.FolderError
	var account *gdocs.AccountError
	switch {
	case errors.As(err, &account) && account.InState:
		name := account.Folder
		if name == "" {
			name = gdocs.Folder
		}
		return sentence(err.Error()) + ". The files there are not this account's to replace or remove, so nothing was changed. " +
			"Move the " + name + " folder away to start a copy for " + account.Configured + ", or set up " + account.Found + " again with idxr google setup."
	case errors.As(err, &account):
		return sentence(err.Error()) + ". Nothing was changed. Run idxr google setup in a terminal to consent as " + account.Configured + "."
	case errors.Is(err, gdocs.ErrBusy):
		return "Another google sync is writing this folder. Wait for that run to finish."
	case errors.Is(err, gdocs.ErrInterrupted):
		return "The last google sync was interrupted before it finished. Run idxr google sync to repair the state."
	case errors.Is(err, gdocs.ErrNoGrant):
		return googleNotSetUp
	case errors.As(err, &grant):
		return sentence(grant.Error()) + ". Run idxr google setup in a terminal to consent again. Nothing was removed."
	case errors.As(err, &newer):
		return sentence(err.Error()) + ". Nothing was changed."
	case errors.As(err, &notFolder):
		return sentence(err.Error()) + ". Nothing was written."
	case gdocs.IsDamaged(err):
		return sentence(err.Error()) + ". Run idxr google sync to move it aside and make a new one; no file is removed."
	}
	return "The google " + sub + " stopped: " + strings.TrimSuffix(strings.TrimSpace(err.Error()), ".") + "."
}

// googlePDFSummary is the one-line result of the PDF pass of a sync.
func googlePDFSummary(account, folder string, res gdocs.PDFResult, dryRun bool) string {
	folder, account = safetext.Line(folder), safetext.Line(account)
	if dryRun {
		return fmt.Sprintf("Dry run for %s: %s would be added, %d updated, and %d removed; %d listed, %d unchanged, %d failed. Nothing was written.",
			folder, plural(res.Added, "PDF", "PDFs"), res.Updated, res.Removed, res.Listed, res.Unchanged, res.Failed)
	}
	extra := ""
	if res.Renamed > 0 {
		extra += " " + plural(res.Renamed, "PDF file was", "PDF files were") + " renamed for a new title."
	}
	if res.Adopted > 0 {
		extra += " " + plural(res.Adopted, "PDF file was", "PDF files were") + " found and kept."
	}
	return fmt.Sprintf("Synced the Drive PDFs of %s into %s: %d listed, %d downloaded, %d unchanged, %d removed, %d failed.%s",
		account, folder, res.Listed, res.Downloaded, res.Unchanged, res.Removed, res.Failed, extra)
}

// googleSummary is the one-line result of a sync.
func googleSummary(account, folder string, res gdocs.Result, dryRun bool) string {
	folder, account = safetext.Line(folder), safetext.Line(account)
	if dryRun {
		return fmt.Sprintf("Dry run for %s: %s would be added, %d updated, and %d removed; %d listed, %d unchanged, %d failed. Nothing was written.",
			folder, plural(res.Added, "document", "documents"), res.Updated, res.Removed, res.Listed, res.Unchanged, res.Failed)
	}
	adopted := ""
	if res.Adopted > 0 {
		adopted = " " + plural(res.Adopted, "document file was", "document files were") + " found and kept."
	}
	return fmt.Sprintf("Synced the Google Docs of %s into %s: %d listed, %d exported, %d unchanged, %d removed, %d failed.%s",
		account, folder, res.Listed, res.Exported, res.Unchanged, res.Removed, res.Failed, adopted)
}

// personalDomains are the domains of a personal Google account. Any other
// domain may be a Google Workspace account.
var personalDomains = map[string]bool{"gmail.com": true, "googlemail.com": true}

// runGoogleSetup asks for the OAuth client, runs the consent, and stores
// the grant in the keyring and the client ID and account in the
// configuration. Nothing is stored unless every step before it succeeded.
func runGoogleSetup(e *cmdEnv) int {
	fail := func(code int, text string) int {
		e.say(text)
		return code
	}
	path := e.configPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return fail(exitFailure, sentence(err.Error())+".")
		}
		path = p
	}
	file, _, err := config.Load(path)
	if err != nil {
		return fail(exitFailure, sentence(err.Error())+". Nothing was stored.")
	}
	// The same environment overlay that sync and status apply. Setup is the
	// only google subcommand that writes the client ID and the account, so
	// what it stores must be what the other commands use. When an override
	// forces another value, setup refuses instead of storing a grant the
	// next run cannot find.
	effective, err := config.Apply(file, e.getenv, config.Overrides{})
	if err != nil {
		return fail(exitFailure, "The configuration cannot be read: "+keyed(err)+" Nothing was stored.")
	}
	var envAccount, envClient string
	if e.getenv != nil {
		envAccount = strings.TrimSpace(e.getenv("IDXR_GOOGLE_ACCOUNT"))
		envClient = strings.TrimSpace(e.getenv("IDXR_GOOGLE_CLIENT_ID"))
	}
	// A machine without a keyring cannot keep the grant, and is told before
	// anyone consents to anything.
	_, probe := e.googleStores(effective.Google.Account)
	if _, err := probe.Get(); errors.Is(err, llm.ErrNoKeyring) {
		return fail(exitFailure, "There is no operating system keyring on this machine to keep the client secret and the refresh token, "+
			"and they are kept nowhere else. Run idxr google setup where a keyring is available. Nothing was stored.")
	}

	fmt.Fprint(e.stderr, googleWarning)
	prompt := "OAuth client ID: "
	if effective.Google.ClientID != "" {
		prompt = "OAuth client ID [" + safetext.Line(effective.Google.ClientID) + "]: "
	}
	fmt.Fprint(e.stderr, prompt)
	in := bufio.NewReaderSize(io.LimitReader(e.stdin, 1<<20), 16<<10)
	line, _ := in.ReadString('\n')
	clientID := strings.TrimSpace(line)
	if clientID == "" {
		clientID = effective.Google.ClientID
	}
	if clientID == "" {
		return fail(exitFailure, "No client ID was given. Nothing was stored.")
	}
	if err := config.CheckGoogleClientID(clientID); err != nil {
		return fail(exitFailure, "The client ID "+strings.TrimSuffix(err.Error(), ".")+". Nothing was stored.")
	}
	if envClient != "" && envClient != clientID {
		return fail(exitFailure, "The environment sets IDXR_GOOGLE_CLIENT_ID to "+safetext.Line(envClient)+
			", but the client ID given is "+safetext.Line(clientID)+
			". Unset IDXR_GOOGLE_CLIENT_ID, or give the same ID. Nothing was stored.")
	}
	fmt.Fprint(e.stderr, "OAuth client secret (not shown): ")
	typed, err := e.askPassword()
	fmt.Fprintln(e.stderr)
	if err != nil {
		return fail(exitFailure, "The client secret could not be read: "+sentence(err.Error())+". Nothing was stored.")
	}
	clientSecret := strings.TrimSpace(typed)
	if clientSecret == "" {
		return fail(exitFailure, "No client secret was given. Nothing was stored.")
	}
	// From here on no message may hold the secret.
	scrub := func(s string) string { return strings.ReplaceAll(s, clientSecret, "[redacted]") }

	// Lines typed while the consent is waited for: the address a browser
	// on another machine ended on.
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	pasted := make(chan string)
	go func() {
		defer close(pasted)
		for {
			line, err := in.ReadString('\n')
			if strings.TrimSpace(line) != "" {
				select {
				case pasted <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	open := e.googleOpen
	if open == nil {
		open = func(target string) error { return gdocs.OpenBrowser(runtime.GOOS, target) }
		if runtime.GOOS != "darwin" && runtime.GOOS != "windows" && e.getenv != nil &&
			e.getenv("DISPLAY") == "" && e.getenv("WAYLAND_DISPLAY") == "" {
			// No display to open a browser on, such as a remote shell.
			open = nil
		}
	}
	consent, err := gdocs.RunConsent(ctx, gdocs.ConsentOptions{
		ClientID: clientID, ClientSecret: clientSecret, Version: version, Open: open, Pasted: pasted,
		Endpoints: e.googleEndpoints, Transport: e.googleTransport, Timeout: e.googleConsentTimeout,
		Show: func(authURL string, opened bool) {
			if opened {
				e.say("A browser was opened for the consent. If none appeared, or the browser is on another machine, open this address there:")
			} else {
				e.say("No browser could be opened here. Open this address in a browser, on this machine or another, to consent:")
			}
			fmt.Fprintln(e.stderr, "  "+safetext.Line(authURL))
			e.say("Waiting for the consent. If that browser cannot reach this machine, paste the address it ends on here and press Enter.")
		},
	})
	var grant *gdocs.GrantError
	switch {
	case err != nil && e.ctx.Err() != nil:
		return fail(e.interrupted(), interruptedText+" Nothing was stored.")
	case errors.Is(err, gdocs.ErrConsentRefused):
		return fail(exitFailure, "The consent was refused. Nothing was stored.")
	case errors.Is(err, gdocs.ErrNoEmail):
		return fail(exitFailure, "Google returned no email address for the account, so setup cannot record which account the grant is for. Nothing was stored.")
	case errors.As(err, &grant):
		return fail(exitFailure, "Google refused the client or the code ("+scrub(grant.Reason)+
			"). Check the client ID and the client secret, and run idxr google setup again. Nothing was stored.")
	case err != nil:
		return fail(exitFailure, "The setup failed: "+scrub(strings.TrimSuffix(strings.TrimSpace(err.Error()), "."))+". Nothing was stored.")
	}
	account := consent.Account
	if err := config.CheckAddress(account); err != nil {
		return fail(exitFailure, "Google named an account that is not an email address idxr can record. Nothing was stored.")
	}
	if envAccount != "" && !strings.EqualFold(envAccount, account) {
		return fail(exitFailure, "The environment sets IDXR_GOOGLE_ACCOUNT to "+safetext.Line(envAccount)+
			", but the consent was given by "+safetext.Line(account)+
			". Unset IDXR_GOOGLE_ACCOUNT, or consent as "+safetext.Line(envAccount)+". Nothing was stored.")
	}
	// The person says the account is theirs before anything is kept. The
	// address that was opened can be seen by other users of this machine,
	// and one of them could have consented with an account of their own;
	// its documents would then be copied here.
	confirm := e.googleConfirm
	if confirm == nil {
		confirm = func(account string) (bool, error) {
			fmt.Fprintf(e.stderr, "The consent was given by %s. Store the grant for this account? [y/N]: ", safetext.Line(account))
			select {
			case line, ok := <-pasted:
				if !ok {
					return false, nil
				}
				answer := strings.ToLower(strings.TrimSpace(line))
				return answer == "y" || answer == "yes", nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
	}
	yes, err := confirm(account)
	switch {
	case e.ctx.Err() != nil:
		return fail(e.interrupted(), interruptedText+" Nothing was stored.")
	case err != nil || !yes:
		return fail(exitFailure, "The grant for "+account+" was not confirmed. Nothing was stored.")
	}

	// The configuration is checked before the keyring is written, so a
	// value that cannot be saved leaves nothing behind.
	previous := file.Google.Account
	file.Google = config.Google{ClientID: clientID, Account: account}
	check := file
	if err := check.Normalize(); err != nil {
		return fail(exitFailure, "The configuration cannot be written: "+keyed(err)+" Nothing was stored.")
	}
	scrubAll := func(s string) string { return strings.ReplaceAll(scrub(s), consent.RefreshToken, "[redacted]") }
	secretStore, tokenStore := e.googleStores(account)
	oldSecret, _ := secretStore.Get()
	oldToken, _ := tokenStore.Get()
	// restore puts the keyring back as it was, so a failure stores nothing.
	put := func(store llm.SecretStore, old string) {
		if old == "" {
			store.Delete()
		} else {
			store.Set(old)
		}
	}
	restore := func() {
		put(secretStore, oldSecret)
		put(tokenStore, oldToken)
	}
	if err := secretStore.Set(clientSecret); err != nil {
		restore()
		return fail(exitFailure, "The client secret could not be stored in the keyring: "+sentence(scrubAll(err.Error()))+". Nothing was stored.")
	}
	if err := tokenStore.Set(consent.RefreshToken); err != nil {
		restore()
		return fail(exitFailure, "The refresh token could not be stored in the keyring: "+sentence(scrubAll(err.Error()))+". Nothing was stored.")
	}
	if err := config.Save(path, file); err != nil {
		restore()
		return fail(exitFailure, "The configuration was not written: "+sentence(err.Error())+". Nothing was stored.")
	}
	if previous != "" && !strings.EqualFold(previous, account) {
		// The grant of the account that was set up before is not left
		// behind in the keyring.
		oldS, oldT := e.googleStores(previous)
		oldS.Delete()
		oldT.Delete()
	}
	if _, domain, _ := strings.Cut(strings.ToLower(account), "@"); !personalDomains[domain] {
		e.say(account + " is not a gmail.com address. If it is a Google Workspace account, an administrator may block the app, and the sync then stops with a refused grant.")
	}
	text := fmt.Sprintf("Google Docs is set up for %s. The client secret and the refresh token are in the keyring. Run idxr google sync next.\n",
		safetext.Line(account))
	if _, err := io.WriteString(e.stdout, text); err != nil {
		e.say("The summary could not be written: " + err.Error())
		return exitFailure
	}
	return exitOK
}
