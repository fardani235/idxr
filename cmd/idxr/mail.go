package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/mail"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
)

const mailHelp = `idxr mail brings a Gmail mailbox into a folder of Markdown and PDF files.

Usage:
  idxr mail setup [flags]    check the address and app password, and save them
  idxr mail sync [flags]     fetch new mail into the mail folder
  idxr mail status [flags]   show the last sync

The sync reads All Mail and never changes the mailbox: nothing is marked
read, moved, labelled, or deleted, and no message is sent anywhere. Each
message becomes one message.md, with its PDF attachments beside it; other
attachments are counted and not downloaded. Index the folder with
idxr index --folder <mail folder>, or point the chat at it.

The mail folder is generated: a file edited there is replaced by the next
sync. See idxr mail setup --help, idxr mail sync --help, and idxr mail
status --help.
`

const mailSetupHelp = `idxr mail setup checks a Gmail address and app password and saves them.

Usage:
  idxr mail setup [flags]

Gmail needs an app password, not the account password: turn on 2-Step
Verification, then make one at https://myaccount.google.com/apppasswords.
A Workspace administrator can block app passwords.

Setup connects with the address and password first, and writes nothing when
the server refuses them. It then stores the password in the operating system
keyring, under service idxr and account mail:<address>, and writes the
address and mail folder to the configuration file. The password is never
written to the configuration file and is never a flag.

In a terminal, setup asks for the password without showing it. Without a
terminal, it reads ` + config.MailPasswordEnv + `. On a machine without a
keyring nothing is stored, and ` + config.MailPasswordEnv + ` must be set
for every sync.

The mail folder defaults to idxr/mail/<address> under the user data
directory ($XDG_DATA_HOME or ~/.local/share on Linux, ~/Library/Application
Support on macOS, %AppData% on Windows). It must not be the indexed folder,
be inside it, or hold it, and must not be inside idxr's cache or
configuration directory or hold them.

Exit status: 0 saved, 1 refused or failed, 2 usage error, 130 or 143
interrupted.

Flags:
  --mail-address address  IDXR_MAIL_ADDRESS  the Gmail address
  --mail-folder folder    IDXR_MAIL_FOLDER   the mail folder; empty is the default
  --json                                     write one JSON document to standard output
`

const mailSyncHelp = `idxr mail sync fetches the mail that is not in the mail folder yet.

Usage:
  idxr mail sync [flags]

It reads All Mail read-only, writes each new message as
<year>/<month>/<date>-<uid>-<hash>/message.md with its PDF attachments
beside it, and removes the files of messages that are no longer in the
mailbox. A message that cannot be read is reported and tried again on the
next run. An interrupted sync resumes where it stopped. Deleting the mail
folder and syncing again rebuilds it.

A sync that would fetch more than 20000 messages asks first in a terminal;
without a terminal it needs --yes.

The summary goes to standard output; progress and problems go to standard
error. The password comes from the keyring, or from ` + config.MailPasswordEnv + `.

Exit status: 0 the run finished, nothing was new, or the question was
declined; 1 not set up, or an authentication, network, disk, or state
failure; 2 usage error, or a large sync without a terminal and without
--yes; 130 or 143 interrupted.

Flags:
  --since YYYY-MM-DD  fetch only mail the server received on or after this date;
                      the bound is kept for later runs until --all
  --all               clear the date bound and fetch the older mail as well
  --dry-run           report what would be fetched and removed; write nothing
  --yes               do not ask before a large sync
  --quiet             do not write progress to standard error
  --json              write one JSON document to standard output
`

const mailStatusHelp = `idxr mail status shows the mail account and the last sync.

Usage:
  idxr mail status [flags]

It shows the address, the mail folder, the time of the last successful sync,
the error of a later run that failed, and the number of messages written. It
reads the state without changing it and does not connect.

Exit status: 0 shown, including before the first sync; 1 not set up, or the
state cannot be read; 2 usage error.

Flags:
  --json  write one JSON document to standard output
`

// mailSyncDocument is the --json output of mail sync. Its keys are a
// contract; see documentVersion.
type mailSyncDocument struct {
	Version  int      `json:"version"`
	Command  string   `json:"command"`
	Action   string   `json:"action"`
	OK       bool     `json:"ok"`
	Address  string   `json:"address"`
	Folder   string   `json:"folder"`
	Fetched  int      `json:"fetched"`
	Skipped  int      `json:"skipped"`
	Removed  int      `json:"removed"`
	Failed   int      `json:"failed"`
	Bound    string   `json:"bound"`
	DryRun   bool     `json:"dry_run"`
	Problems []string `json:"problems"`
	Error    string   `json:"error"`
}

// mailStatusDocument is the --json output of mail status.
type mailStatusDocument struct {
	Version   int      `json:"version"`
	Command   string   `json:"command"`
	Action    string   `json:"action"`
	OK        bool     `json:"ok"`
	Address   string   `json:"address"`
	Folder    string   `json:"folder"`
	LastSync  string   `json:"last_sync"`
	LastError string   `json:"last_error"`
	Messages  int      `json:"messages"`
	Problems  []string `json:"problems"`
	Error     string   `json:"error"`
}

// mailSetupDocument is the --json output of mail setup.
type mailSetupDocument struct {
	Version  int      `json:"version"`
	Command  string   `json:"command"`
	Action   string   `json:"action"`
	OK       bool     `json:"ok"`
	Address  string   `json:"address"`
	Folder   string   `json:"folder"`
	Problems []string `json:"problems"`
	Error    string   `json:"error"`
}

const notSetUp = "No mail account is set up. Run idxr mail setup first."

func runMail(e *cmdEnv, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(e.stderr, mailHelp)
		e.say("Name a mail command: setup, sync, or status. Run idxr mail --help for usage.")
		return exitUsage
	}
	switch args[0] {
	case "setup":
		return runMailSetup(e, args[1:])
	case "sync":
		return runMailSync(e, args[1:])
	case "status":
		return runMailStatus(e, args[1:])
	case "-h", "-help", "--help", "help":
		fmt.Fprint(e.stderr, mailHelp)
		return exitOK
	}
	if wantsJSON(args) {
		e.writeDocument(mailSetupDocument{Version: documentVersion, Command: "mail", Problems: []string{},
			Error: "Unknown mail command " + safetext.Truncate(args[0], 40) + ". Run idxr mail --help for usage."})
	}
	e.say("Unknown mail command " + safetext.Truncate(args[0], 40) + "; give setup, sync, or status. Run idxr mail --help for usage.")
	return exitUsage
}

// mailFlags is a mail subcommand's flag set: --json always, the others as
// the subcommand takes them. There is no --folder: the indexed folder is not
// the mail folder, and the mail folder is mail.folder.
func mailFlags(name string) *common {
	c := &common{name: "mail " + name, flags: flag.NewFlagSet("idxr mail "+name, flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	c.flags.BoolVar(&c.json, "json", false, "")
	return c
}

// parseMail parses a mail subcommand's flags. done says the caller returns
// status at once: help was shown, or the arguments were wrong.
func parseMail(e *cmdEnv, c *common, args []string, help string, usage func(string) int) (status int, done bool) {
	err := c.flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(e.stderr, help)
		return exitOK, true
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return usage(c.usage(sentence(err.Error()))), true
	case c.flags.NArg() > 0:
		c.json = c.json || wantsJSON(c.flags.Args())
		return usage(c.usage(c.name + " takes no argument")), true
	}
	return 0, false
}

// mailSettings loads the configuration with the environment and flags laid
// over it, and finds the mail folder. The file as it is on disk is returned
// as well, for setup to write into.
type mailSettings struct {
	path      string
	exists    bool
	file      config.Config // the file, without the overlay
	cfg       config.Config // the effective settings
	folder    string
	isDefault bool
}

func (e *cmdEnv) loadMail(over config.Overrides) (mailSettings, error) {
	var s mailSettings
	s.path = e.configPath
	if s.path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return s, err
		}
		s.path = p
	}
	file, exists, err := config.Load(s.path)
	if err != nil {
		return s, err
	}
	s.file, s.exists = file, exists
	cfg, err := config.Apply(file, e.getenv, over)
	if err != nil {
		return s, err
	}
	s.cfg = cfg
	return s, nil
}

// resolveFolder finds the mail folder and checks that it does not overlap
// any workspace's folder, the folder of the run, idxr's own directories, or
// a folder named with db.folder.
func (e *cmdEnv) resolveFolder(s *mailSettings) error {
	folder, isDefault, err := s.cfg.MailFolder(e.dataBase)
	if err != nil {
		return err
	}
	// Every workspace's folder is checked, and the folder of the run: the
	// sync writes generated notes, and any corpus may be indexed.
	notes := idxsession.CorpusFolders(s.cfg)
	if err := idxsession.CheckMailFolder(folder, isDefault, notes, e.cacheBase, s.path); err != nil {
		return fmt.Errorf("mail.folder: %w", err)
	}
	// A folder named with db.folder is generated as well, and each source
	// removes files it recorded: neither may hold the other.
	if err := idxsession.CheckMailAndDBFolders(folder, s.cfg.DB.Folder); err != nil {
		return fmt.Errorf("mail.folder: %w", err)
	}
	s.folder, s.isDefault = folder, isDefault
	return nil
}

// mailPassword finds the app password: the keyring, then the environment.
func (e *cmdEnv) mailPassword(address string) string {
	key, _ := llm.ResolveKey(idxsession.MailSecrets(address, e.secretsFor), e.getenv, config.MailPasswordEnv)
	return key
}

// newMailSource is the IMAP source of the account, or the one a test gave.
func (e *cmdEnv) newMailSource(address, password string) mail.Source {
	if e.mailSource != nil {
		return e.mailSource(address, password)
	}
	return mail.NewIMAP(mail.IMAPOptions{Username: address, Password: password})
}

// mailFailure turns a mail error into a sentence that names what to do.
func mailFailure(err error, address string) string {
	var auth *mail.AuthError
	var consent *mail.ConsentError
	var newer *mail.NewerStateError
	switch {
	case errors.As(err, &auth):
		text := "The server refused the app password for " + address + "."
		if auth.Text != "" {
			text = "The server refused the app password for " + address + " (" + strings.TrimSuffix(auth.Text, ".") + ")."
		}
		return text + " Gmail needs an app password, which needs 2-Step Verification: make one at " +
			"https://myaccount.google.com/apppasswords and run idxr mail setup again. A Workspace administrator can block app passwords."
	case errors.Is(err, mail.ErrNoAllMail):
		return sentence(err.Error()) + ". The sync reads only All Mail; check that IMAP shows All Mail for this account."
	case errors.Is(err, mail.ErrBusy):
		return "Another mail sync is running for this folder. Wait for it to finish."
	case errors.As(err, &consent):
		return fmt.Sprintf("The sync would fetch %d messages, more than %d. Run it again with --yes, or bound it with --since YYYY-MM-DD.",
			consent.N, mail.LargeSync)
	case errors.As(err, &newer):
		return sentence(err.Error()) + "."
	}
	var ne *mail.NetworkError
	if errors.As(err, &ne) {
		return "The mail sync stopped: " + strings.TrimSuffix(err.Error(), ".") + ". The next run resumes where this one stopped."
	}
	return sentence(err.Error()) + "."
}

func runMailSetup(e *cmdEnv, args []string) int {
	c := mailFlags("setup")
	var address, folder string
	c.flags.StringVar(&address, "mail-address", "", "")
	c.flags.StringVar(&folder, "mail-folder", "", "")
	doc := mailSetupDocument{Version: documentVersion, Command: "mail", Action: "setup", Problems: []string{}}
	end := func(status int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			doc.OK, doc.Error = failure == "" && status == exitOK, failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}
	if status, done := parseMail(e, c, args, mailSetupHelp, func(text string) int { return end(exitUsage, text) }); done {
		return status
	}
	var over config.Overrides
	c.flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "mail-address":
			over.MailAddress = &address
		case "mail-folder":
			over.MailFolder = &folder
		}
	})
	if over.MailAddress != nil && strings.TrimSpace(address) == "" {
		return end(exitUsage, c.usage("The value given with --mail-address is empty"))
	}

	s, err := e.loadMail(over)
	if err != nil {
		return end(exitFailure, keyed(err))
	}
	if s.cfg.Mail.Address == "" {
		if !e.stdinIsTerminal {
			return end(exitUsage, c.usage("Give the address with --mail-address or IDXR_MAIL_ADDRESS"))
		}
		fmt.Fprint(e.stderr, "Gmail address: ")
		line, err := readLine(e.stdin)
		if err != nil || strings.TrimSpace(line) == "" {
			return end(exitUsage, c.usage("No address was given"))
		}
		line = strings.TrimSpace(line)
		over.MailAddress = &line
		if s, err = e.loadMail(over); err != nil {
			return end(exitFailure, keyed(err))
		}
	}
	addr := s.cfg.Mail.Address
	doc.Address = addr
	if err := e.resolveFolder(&s); err != nil {
		doc.Problems = append(doc.Problems, keyed(err))
		return end(exitFailure, keyed(err)+" Nothing was written.")
	}
	doc.Folder = s.folder

	// Where the password comes from, and whether it can be kept.
	store := idxsession.MailSecrets(addr, e.secretsFor)
	_, kerr := store.Get()
	keyring := !errors.Is(kerr, llm.ErrNoKeyring)
	envPassword := ""
	if e.getenv != nil {
		envPassword = strings.TrimSpace(e.getenv(config.MailPasswordEnv))
	}
	var password string
	switch {
	case !keyring && envPassword == "":
		return end(exitFailure, "There is no keyring on this machine to keep the app password, and "+config.MailPasswordEnv+
			" is not set. Set "+config.MailPasswordEnv+" to the app password, here and for every sync, or run setup where a keyring is available. Nothing was written.")
	case !keyring || !e.stdinIsTerminal:
		if envPassword == "" {
			return end(exitFailure, "There is no terminal to ask for the app password in. Set "+config.MailPasswordEnv+
				" to it and run idxr mail setup again. Nothing was written.")
		}
		password = envPassword
	default:
		fmt.Fprintf(e.stderr, "App password for %s (not shown): ", safetext.Line(addr))
		p, err := e.askPassword()
		fmt.Fprintln(e.stderr)
		if err != nil {
			return end(exitFailure, "The password could not be read: "+sentence(err.Error())+". Nothing was written.")
		}
		password = strings.TrimSpace(p)
		if password == "" {
			return end(exitFailure, "No password was given. Nothing was written.")
		}
	}

	src := e.newMailSource(addr, password)
	_, err = src.Open(e.ctx)
	src.Close()
	if err != nil {
		if e.ctx.Err() != nil {
			return end(e.interrupted(), interruptedText+" Nothing was written.")
		}
		return end(exitFailure, mailFailure(err, addr)+" Nothing was written.")
	}

	stored := false
	if keyring {
		if err := store.Set(password); err != nil {
			return end(exitFailure, "The app password could not be stored in the keyring: "+sentence(err.Error())+
				". The configuration was not written.")
		}
		stored = true
	}
	file := s.file
	file.Mail.Address = addr
	file.Mail.Folder = s.cfg.Mail.Folder // "" keeps the default
	if err := config.Save(s.path, file); err != nil {
		return end(exitFailure, "The configuration was not written: "+sentence(err.Error())+".")
	}

	if !c.json {
		where := "The password is in the keyring."
		if !stored {
			where = "No keyring is available, so nothing was stored: set " + config.MailPasswordEnv + " for every sync."
		}
		text := fmt.Sprintf("Mail is set up for %s. Messages go to %s. %s Run idxr mail sync next.\n",
			safetext.Line(addr), safetext.Line(s.folder), where)
		if _, err := io.WriteString(e.stdout, text); err != nil {
			e.say("The summary could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

// keyed is a configuration error as a sentence. It starts with the key it
// is about, such as mail.folder, which keeps its case.
func keyed(err error) string {
	var unknown *config.UnknownWorkspaceError
	if errors.As(err, &unknown) {
		// IDXR_WORKSPACE names no workspace. Mail selects no folder by it,
		// but a name that is wrong is reported as it is for every command.
		return workspaceListHint(unknown)
	}
	return strings.TrimSuffix(strings.TrimSpace(err.Error()), ".") + "."
}

// askPassword reads the password with echo off.
func (e *cmdEnv) askPassword() (string, error) {
	if e.readPassword != nil {
		return e.readPassword()
	}
	b, err := term.ReadPassword(os.Stdin.Fd())
	return string(b), err
}

// readLine reads one line of input, at most 1 KiB of it.
func readLine(r io.Reader) (string, error) {
	if r == nil {
		return "", io.EOF
	}
	line, err := bufio.NewReader(io.LimitReader(r, 1024)).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func runMailSync(e *cmdEnv, args []string) int {
	c := mailFlags("sync")
	var since string
	var all, dryRun, yes bool
	c.flags.BoolVar(&c.quiet, "quiet", false, "")
	c.flags.StringVar(&since, "since", "", "")
	c.flags.BoolVar(&all, "all", false, "")
	c.flags.BoolVar(&dryRun, "dry-run", false, "")
	c.flags.BoolVar(&yes, "yes", false, "")
	doc := mailSyncDocument{Version: documentVersion, Command: "mail", Action: "sync", Problems: []string{}}
	end := func(status int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			doc.OK, doc.Error = failure == "" && status == exitOK, failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}
	if status, done := parseMail(e, c, args, mailSyncHelp, func(text string) int { return end(exitUsage, text) }); done {
		return status
	}
	doc.DryRun = dryRun
	sinceGiven := false
	c.flags.Visit(func(f *flag.Flag) { sinceGiven = sinceGiven || f.Name == "since" })
	switch {
	case sinceGiven && all:
		return end(exitUsage, c.usage("Give --since or --all, not both"))
	case sinceGiven:
		if _, err := mail.ParseDay(strings.TrimSpace(since)); err != nil {
			return end(exitUsage, c.usage("--since: "+err.Error()))
		}
		since = strings.TrimSpace(since)
	}

	s, err := e.loadMail(config.Overrides{})
	if err != nil {
		return end(exitFailure, keyed(err))
	}
	if s.cfg.Mail.Address == "" {
		return end(exitFailure, notSetUp)
	}
	addr := s.cfg.Mail.Address
	doc.Address = addr
	if err := e.resolveFolder(&s); err != nil {
		doc.Problems = append(doc.Problems, keyed(err))
		return end(exitFailure, keyed(err))
	}
	doc.Folder = s.folder
	password := e.mailPassword(addr)
	if password == "" {
		return end(exitFailure, "There is no app password for "+addr+" in the keyring or in "+config.MailPasswordEnv+
			". Run idxr mail setup, or set "+config.MailPasswordEnv+".")
	}

	opts := mail.Options{
		Folder:  s.folder,
		Address: addr,
		Source:  e.newMailSource(addr, password),
		Since:   since,
		All:     all,
		DryRun:  dryRun,
		Yes:     yes,
	}
	if e.stdinIsTerminal {
		opts.Confirm = func(n int) bool {
			fmt.Fprintf(e.stderr, "idxr: this sync would fetch %d messages, which can take hours. Fetch them? [y/N] ", n)
			line, err := readLine(e.stdin)
			if err != nil {
				fmt.Fprintln(e.stderr)
				return false
			}
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes"
		}
	}
	if !c.quiet {
		opts.Progress = e.mailProgress()
		verb := "syncing"
		if dryRun {
			verb = "checking"
		}
		e.say(verb + " " + addr + " into " + s.folder)
	}
	res, err := mail.Sync(e.ctx, opts)
	doc.Fetched, doc.Skipped, doc.Removed, doc.Failed, doc.Bound = res.Fetched, res.Skipped, res.Removed, res.Failed, res.Bound
	doc.Problems = append(doc.Problems, res.Problems...)
	for _, p := range res.Problems {
		e.say(p)
	}
	for _, w := range res.Warnings {
		e.say(w)
	}
	if err != nil {
		if e.ctx.Err() != nil {
			return end(e.interrupted(), "The mail sync was interrupted. "+
				plural(res.Fetched, "message was", "messages were")+" written before it stopped; the next run resumes.")
		}
		var consent *mail.ConsentError
		if errors.As(err, &consent) {
			return end(exitUsage, mailFailure(err, addr))
		}
		return end(exitFailure, mailFailure(err, addr))
	}
	if !c.json {
		if _, err := fmt.Fprintln(e.stdout, mailSummary(addr, s.folder, res, dryRun)); err != nil {
			e.say("The summary could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}

// mailProgress writes a progress line to standard error now and then.
func (e *cmdEnv) mailProgress() func(mail.Progress) {
	last := time.Now()
	return func(p mail.Progress) {
		if time.Since(last) < progressEvery && p.Done != p.Total {
			return
		}
		last = time.Now()
		switch p.Phase {
		case "remove":
			e.say(fmt.Sprintf("removed %d of %d deleted messages", p.Done, p.Total))
		default:
			e.say(fmt.Sprintf("fetched %d of %d messages", p.Done, p.Total))
		}
	}
}

// mailSummary is the one-line result of a sync.
func mailSummary(address, folder string, res mail.Result, dryRun bool) string {
	bound := "no date bound"
	if res.Bound != "" {
		bound = "mail received since " + res.Bound
	}
	switch {
	case dryRun:
		return fmt.Sprintf("Dry run for %s into %s (%s): %s would be fetched and %s removed. Nothing was written.",
			safetext.Line(address), safetext.Line(folder), bound,
			plural(res.Fetched, "message", "messages"), plural(res.Removed, "message", "messages"))
	case res.Declined:
		return fmt.Sprintf("Nothing was fetched for %s: the sync of %s was declined (%s).",
			safetext.Line(address), plural(res.Pending, "message", "messages"), bound)
	}
	return fmt.Sprintf("Synced %s into %s (%s): %d fetched, %d removed, %d failed, %s not downloaded.",
		safetext.Line(address), safetext.Line(folder), bound, res.Fetched, res.Removed, res.Failed,
		plural(res.Skipped, "attachment", "attachments"))
}

func runMailStatus(e *cmdEnv, args []string) int {
	c := mailFlags("status")
	doc := mailStatusDocument{Version: documentVersion, Command: "mail", Action: "status", Problems: []string{}}
	end := func(status int, failure string) int {
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			doc.OK, doc.Error = failure == "" && status == exitOK, failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The result could not be written: " + err.Error())
				return exitFailure
			}
		}
		return status
	}
	if status, done := parseMail(e, c, args, mailStatusHelp, func(text string) int { return end(exitUsage, text) }); done {
		return status
	}
	s, err := e.loadMail(config.Overrides{})
	if err != nil {
		return end(exitFailure, keyed(err))
	}
	if s.cfg.Mail.Address == "" {
		return end(exitFailure, notSetUp)
	}
	addr := s.cfg.Mail.Address
	doc.Address = addr
	if err := e.resolveFolder(&s); err != nil {
		doc.Problems = append(doc.Problems, keyed(err))
		return end(exitFailure, keyed(err))
	}
	doc.Folder = s.folder

	var rec mail.Record
	have := false
	st, err := mail.OpenStateReadOnly(s.folder)
	switch {
	case err == nil:
		defer st.Close()
		if rec, have, err = st.Record(e.ctx); err == nil {
			doc.Messages, err = st.Count(e.ctx)
		}
		if err != nil {
			return end(exitFailure, "The mail state cannot be read: "+sentence(err.Error())+".")
		}
	case errors.Is(err, mail.ErrNoState) || errors.Is(err, os.ErrNotExist):
	default:
		return end(exitFailure, "The mail state cannot be read: "+sentence(err.Error())+".")
	}
	if have && !rec.LastSync.IsZero() {
		doc.LastSync = rec.LastSync.Format(time.RFC3339)
	}
	if have {
		doc.LastError = rec.LastError
	}

	if !c.json {
		last := "never; run idxr mail sync"
		if doc.LastSync != "" {
			last = rec.LastSync.Local().Format("2006-01-02 15:04:05 -0700")
		}
		folder := s.folder
		if s.isDefault {
			folder += " (default)"
		}
		rows := [][2]string{
			{"address", addr},
			{"folder", folder},
			{"last sync", last},
		}
		if doc.LastError != "" {
			when := ""
			if !rec.LastErrorAt.IsZero() {
				when = " (" + rec.LastErrorAt.Local().Format("2006-01-02 15:04:05 -0700") + ")"
			}
			rows = append(rows, [2]string{"last error", doc.LastError + when})
		}
		if have && rec.Since != "" {
			rows = append(rows, [2]string{"date bound", "mail received since " + rec.Since})
		}
		rows = append(rows, [2]string{"messages", fmt.Sprint(doc.Messages)})
		var b strings.Builder
		for _, r := range rows {
			fmt.Fprintf(&b, "%-10s  %s\n", r[0], safetext.Line(r[1]))
		}
		if _, err := io.WriteString(e.stdout, b.String()); err != nil {
			e.say("The status could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}
