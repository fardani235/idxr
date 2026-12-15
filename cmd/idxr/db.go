package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/pgsource"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
)

const dbHelp = `idxr db keeps a local Markdown description of the schema of a PostgreSQL
database, as files that idxr indexes and cites like any note.

Usage:
  idxr db setup [flags]    check the connection, and save it
  idxr db sync [flags]     read the catalog and update the files
  idxr db status [flags]   show the connection and the last sync

setup takes the host, the port (5432), the database, the user, and the
sslmode (prefer), connects in a read-only transaction, and only then writes
them to the configuration file and stores the password in the operating
system keyring, under service idxr and account
db:<user>@<host>:<port>/<database>. The password is never written to the
configuration file, shown, or taken as a flag. In a terminal, setup asks for
a missing value and for the password without showing it. Without a terminal
it needs the values as flags or IDXR_DB_ variables and the password from the
keyring or ` + config.DBPasswordEnv + `. On a machine
without a keyring nothing is stored, and ` + config.DBPasswordEnv + ` must be set
for every sync.

Know before you sync: function bodies, column defaults, and comments are
copied as they are, and can hold secrets; the only text removed is the
configured database password, written as [redacted]. With --samples, rows of your
tables are copied into the folder idxr indexes, and a remote model that
answers a question can be sent them. Samples are off by default: no row is
copied unless --samples is given. Every sync reads in one read-only
transaction and never writes to the database; give it a role that can only
read as well. Only sslmode verify-full checks which server answers; use it
for a server on another machine. In every other mode a server that asks
for the password in the clear is refused.

sync reads the catalog in one read-only, repeatable-read transaction and
writes one Markdown file per object into the Database folder inside the
workspace's folder, or into db.folder when that is set:

  Database/<schema>/tables/<name>.md      tables and partitioned tables
  Database/<schema>/views/<name>.md       views and materialized views
  Database/<schema>/functions/<name>.md   functions and procedures
  Database/<schema>/types/<name>.md       enums, domains, ranges, composite types
  Database/extensions/<name>.md           installed extensions

Every schema but the system ones is copied. Child partitions, foreign
tables, sequences, aggregates, and the objects an extension owns are not;
constraints, indexes, and triggers are in their table's file. Each file
starts with the object's name, kind, schema, and database, and an Object
line that names it. A function or procedure definition is cut at 256 KiB,
with a note that names the original size. A hidden state database in the
folder, .idxr-db.db, records what was written.

An object that did not change is not written again. One that changed, or
whose file was edited or deleted here, is written again. An object that is
gone from the database has its file removed, and only after the whole
catalog was read. An object that fails is reported and keeps its old copy,
and the run goes on. Only files this command wrote, whose Object line still
names their object, are ever replaced or removed; any other file in the
folder is left alone and named. A folder copied from one database is not
changed by a sync for another. Run idxr index after a sync to search the
description.

--samples N copies up to N rows, at most 5, from every table and partitioned
table into its file: ordered by the primary key, else by ctid, else in
table order, with a long value cut and a binary value shown as its size. A
table the role cannot read, or that takes longer than ten seconds, is
reported and written without rows. Views are never sampled.

A folder named with db.folder is outside every workspace and is not indexed
with one: index it for a run with idxr index --folder <db.folder>, or leave
db.folder empty to keep the description in the workspace.

sync and status use the active workspace; --workspace NAME or
IDXR_WORKSPACE selects another. db has no --folder and ignores IDXR_FOLDER.
It opens no index and no model, so a remote model that was not confirmed
does not stop it. setup and sync connect to the configured PostgreSQL
server and to nothing else; status connects to nothing and reads no
password.

The summary and the status go to standard output; progress and one line per
problem go to standard error.

Exit status: 0 the command completed, also when an object failed; 1 the
configuration, workspace, folder, state, lock, connection, or password
cannot be used or found, the catalog could not be read, or setup has not
been run; 2 usage error, or setup without a terminal and without the host,
the database, or the user; 130
or 143 interrupted.

Flags of setup, each with the variable that sets the same value:
  --db-host host          IDXR_DB_HOST      the server: a host name or an address
  --db-port port          IDXR_DB_PORT      the port; 5432 when it is not given
  --db-database name      IDXR_DB_DATABASE  the database
  --db-user name          IDXR_DB_USER      the role to connect as
  --db-sslmode mode       IDXR_DB_SSLMODE   disable, allow, prefer, require, verify-ca, or verify-full
  --db-folder folder      IDXR_DB_FOLDER    where the files are written; empty is Database in the workspace
  --json                                    write one JSON document to standard output

Flags of sync and status:
  --workspace name  use the workspace with this name for this run
  --dry-run         with sync: report what would change; write nothing
  --samples N       with sync: copy up to N rows of every table, 0 to 5
  --json            write one JSON document to standard output
`

// dbWarning is what setup says before it asks for anything.
const dbWarning = `idxr db copies the description of a PostgreSQL schema into files that idxr
indexes. Before you go on:

  - Function bodies, column defaults, and comments are copied as they are.
    They can contain secrets, such as a key written into a function. The
    configured database password is the only text removed: it is written
    as [redacted] in a generated file.
  - With --samples, sampled rows of your tables are copied into the indexed
    folder, and a remote model that answers a question can be sent them.
  - Samples are off by default: no rows are copied unless --samples is given.
  - Every sync reads in a read-only transaction and never writes to the
    database. A read-only database role is recommended as well: one that can
    connect and read, and nothing else.

The password is stored in the operating system keyring, or read from
` + config.DBPasswordEnv + `, never in the configuration file.

`

// dbNotSetUp is the refusal of sync and status before setup.
const dbNotSetUp = "No database connection is set up here. Run idxr db setup first."

// dbNoConfig is the refusal of sync and status when there is no
// configuration file at all. It names idxr db setup as well as the setup
// screen, since both steps are needed.
const dbNoConfig = "There is no configuration yet. Run idxr --setup in a terminal once to add the first workspace, " +
	"and idxr db setup to record the connection. Nothing was changed."

// dbDocument is the --json output of a db usage error, and the keys every
// db document carries. Its keys are a contract; see documentVersion. No
// document ever holds the password.
type dbDocument struct {
	Version  int      `json:"version"`
	Command  string   `json:"command"`
	Action   string   `json:"action"`
	OK       bool     `json:"ok"`
	Folder   string   `json:"folder"`
	Problems []string `json:"problems"`
	Error    string   `json:"error"`
}

// dbSetupDocument is the --json output of db setup.
type dbSetupDocument struct {
	Version  int      `json:"version"`
	Command  string   `json:"command"`
	Action   string   `json:"action"`
	OK       bool     `json:"ok"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Database string   `json:"database"`
	User     string   `json:"user"`
	Folder   string   `json:"folder"`
	Problems []string `json:"problems"`
	Error    string   `json:"error"`
}

// dbSyncDocument is the --json output of db sync.
type dbSyncDocument struct {
	Version   int      `json:"version"`
	Command   string   `json:"command"`
	Action    string   `json:"action"`
	OK        bool     `json:"ok"`
	Folder    string   `json:"folder"`
	Listed    int      `json:"listed"`
	Written   int      `json:"written"`
	Unchanged int      `json:"unchanged"`
	Removed   int      `json:"removed"`
	Failed    int      `json:"failed"`
	Sampled   int      `json:"sampled"`
	DryRun    bool     `json:"dry_run"`
	Problems  []string `json:"problems"`
	Error     string   `json:"error"`
}

// dbStatusDocument is the --json output of db status.
type dbStatusDocument struct {
	Version   int      `json:"version"`
	Command   string   `json:"command"`
	Action    string   `json:"action"`
	OK        bool     `json:"ok"`
	Folder    string   `json:"folder"`
	Host      string   `json:"host"`
	Port      int      `json:"port"`
	Database  string   `json:"database"`
	User      string   `json:"user"`
	Objects   int      `json:"objects"`
	LastSync  string   `json:"last_sync"`
	LastError string   `json:"last_error"`
	Problems  []string `json:"problems"`
	Error     string   `json:"error"`
}

// dbSetupFlags are the connection flags of db setup, with the override each
// one sets, the variable that sets the same value, and what it is called in
// a prompt.
var dbSetupFlags = []struct {
	name, env, what string
	target          func(*config.Overrides) **string
}{
	{"db-host", "IDXR_DB_HOST", "host", func(o *config.Overrides) **string { return &o.DBHost }},
	{"db-port", "IDXR_DB_PORT", "port", func(o *config.Overrides) **string { return &o.DBPort }},
	{"db-database", "IDXR_DB_DATABASE", "database", func(o *config.Overrides) **string { return &o.DBDatabase }},
	{"db-user", "IDXR_DB_USER", "user", func(o *config.Overrides) **string { return &o.DBUser }},
	{"db-sslmode", "IDXR_DB_SSLMODE", "sslmode", func(o *config.Overrides) **string { return &o.DBSSLMode }},
	{"db-folder", "IDXR_DB_FOLDER", "folder", func(o *config.Overrides) **string { return &o.DBFolder }},
}

// dbPassword finds the database password: the keyring, then the
// environment. It is taken as it is: a password may begin or end with a
// space.
func (e *cmdEnv) dbPassword(db config.DB) string {
	if p, err := idxsession.DBSecrets(db, e.secretsFor).Get(); err == nil && p != "" {
		return p
	}
	if e.getenv != nil {
		return e.getenv(config.DBPasswordEnv)
	}
	return ""
}

// newDBCatalog is the catalog of the configured database, or the one a
// test gave.
func (e *cmdEnv) newDBCatalog(db config.DB, password string) (pgsource.Catalog, error) {
	s := pgsource.Settings{Host: db.Host, Port: db.Port, Database: db.Database, User: db.User, SSLMode: db.SSLMode}
	if e.dbCatalog != nil {
		return e.dbCatalog(s, password)
	}
	return pgsource.NewCatalog(s, password)
}

// dbPlace is where the files of a run go: the Database folder of the
// workspace at root, or db.folder when it is set, which is then checked
// against every workspace folder and idxr's own folders. IDXR_FOLDER is
// ignored by db, so the folder of a run is not checked. parent and name are
// the folder's two halves, and custom says it is db.folder.
func (e *cmdEnv) dbPlace(cfg config.Config, path, root string) (parent, name, folder string, custom bool, err error) {
	if cfg.DB.Folder == "" {
		return root, pgsource.Folder, filepath.Join(root, pgsource.Folder), false, nil
	}
	places := idxsession.Places{CacheBase: e.cacheBase, ConfigPath: path, StateDir: e.stateDir, DataBase: e.dataBase}
	if err := idxsession.CheckConfiguredDBFolderWithoutRun(cfg, places); err != nil {
		return "", "", "", true, err
	}
	return filepath.Dir(cfg.DB.Folder), filepath.Base(cfg.DB.Folder), cfg.DB.Folder, true, nil
}

// dbScrubber removes the password from every text of the server, or of an
// error, that a db command shows. The catalog's errors hold none; this is
// the last guard before the terminal and the JSON document. What the
// command writes itself, the summary and the status, holds only settings
// and counts and is not passed through it.
func dbScrubber(password string) func(string) string {
	if password == "" {
		return func(s string) string { return s }
	}
	return func(s string) string { return strings.ReplaceAll(s, password, "[redacted]") }
}

// parseSamples reads the value of --samples: a whole number from 0 up,
// written in digits. capped says the number was above the limit and the
// limit is used.
func parseSamples(text string) (n int, capped bool, ok bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false, false
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, false, false
		}
	}
	// A number of any length is a number; one that is too long for an int
	// is above the limit like any other.
	n, err := strconv.Atoi(text)
	if err != nil || n > pgsource.MaxSamples {
		return pgsource.MaxSamples, true, true
	}
	return n, false, true
}

func runDB(e *cmdEnv, args []string) int {
	c := &common{name: "db", flags: flag.NewFlagSet("idxr db", flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	var dryRun bool
	var samplesText string
	c.flags.StringVar(&c.workspace, "workspace", "", "")
	c.flags.StringVar(&c.folder, "folder", "", "")
	c.flags.BoolVar(&c.json, "json", false, "")
	c.flags.BoolVar(&dryRun, "dry-run", false, "")
	c.flags.StringVar(&samplesText, "samples", "", "")
	connection := make([]string, len(dbSetupFlags))
	for i, f := range dbSetupFlags {
		c.flags.StringVar(&connection[i], f.name, "", "")
	}

	// The documents share their first keys; end fills whichever one the
	// action has. scrub removes the password once it is known.
	doc := dbDocument{Version: documentVersion, Command: "db", Problems: []string{}}
	setup := dbSetupDocument{Version: documentVersion, Command: "db", Action: "setup"}
	status := dbStatusDocument{Version: documentVersion, Command: "db", Action: "status"}
	sync := dbSyncDocument{Version: documentVersion, Command: "db", Action: "sync"}
	scrub := dbScrubber("")
	end := func(code int, failure string) int {
		failure = scrub(failure)
		if failure != "" {
			e.say(failure)
		}
		if c.json {
			ok := failure == "" && code == exitOK
			for i, p := range doc.Problems {
				doc.Problems[i] = scrub(p)
			}
			var v any
			switch doc.Action {
			case "setup":
				setup.OK, setup.Error, setup.Folder, setup.Problems = ok, failure, doc.Folder, doc.Problems
				v = setup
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
		fmt.Fprint(e.stderr, dbHelp)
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
		fmt.Fprint(e.stderr, dbHelp)
		return exitOK
	case "setup", "sync", "status":
	default:
		return usage("Unknown subcommand " + strconv.Quote(safetext.Truncate(sub, 40)) + "; give setup, sync, or status")
	}
	doc.Action = sub
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	connectionGiven := ""
	for _, f := range dbSetupFlags {
		if given[f.name] && connectionGiven == "" {
			connectionGiven = f.name
		}
	}
	samples, capped := 0, false
	switch {
	case given["folder"]:
		return usage("--folder is not used with db: a folder given for one run is not a workspace and has no Database folder. " +
			"Give --workspace, or name another place for the files with --db-folder in idxr db setup")
	case len(positional) > 1:
		return usage(sub + " takes no argument")
	case sub == "setup" && given["workspace"]:
		return usage("--workspace is not used with setup: the connection is for the whole configuration")
	case sub == "setup" && given["dry-run"]:
		return usage("--dry-run is not used with setup; it is a flag of sync")
	case sub == "setup" && given["samples"]:
		return usage("--samples is not used with setup; it is a flag of sync")
	case sub != "setup" && connectionGiven != "":
		return usage("--" + connectionGiven + " is only used with setup, which checks the connection before it is saved")
	case c.workspaceProblem("") != "":
		return usage(c.workspaceProblem(""))
	case given["dry-run"] && sub != "sync":
		return usage("--dry-run is only used with sync")
	case given["samples"] && sub != "sync":
		return usage("--samples is only used with sync")
	case given["samples"]:
		n, over, ok := parseSamples(samplesText)
		if !ok {
			return usage("--samples takes a whole number of rows from 0 to " + strconv.Itoa(pgsource.MaxSamples) + ", and " +
				strconv.Quote(safetext.Truncate(samplesText, 40)) + " is not one")
		}
		samples, capped = n, over
	}

	if sub == "setup" {
		var over config.Overrides
		for i, f := range dbSetupFlags {
			if !given[f.name] {
				continue
			}
			// An empty value is most often an unset variable in a script.
			// Only the folder may be empty: that is the default folder.
			if strings.TrimSpace(connection[i]) == "" && f.name != "db-folder" {
				return usage("The value given with --" + f.name + " is empty")
			}
			*f.target(&over) = &connection[i]
		}
		return runDBSetup(e, c, over, &doc, &setup, &scrub, end, usage)
	}

	cfg, path, root, failure := e.sourceRootFor(strings.TrimSpace(c.workspace), dbNoConfig)
	if failure != "" {
		return end(exitFailure, failure)
	}
	if !cfg.DB.Set() {
		return end(exitFailure, dbNotSetUp)
	}
	parent, name, folder, custom, err := e.dbPlace(cfg, path, root)
	if err != nil {
		doc.Problems = append(doc.Problems, keyed(err))
		return end(exitFailure, keyed(err)+" Nothing was changed.")
	}
	doc.Folder = folder
	db := cfg.DB
	target := db.Identity()
	opts := pgsource.Options{Parent: parent, Name: name, CreateParent: custom, Database: db.Database, Connection: target,
		Samples: samples, DryRun: dryRun}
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
		// The status reads the state and nothing else: no connection is
		// made, and the keyring is not read.
		st, err := pgsource.ReadStatus(e.ctx, opts)
		if err != nil {
			if pgsource.IsDamaged(err) {
				return end(exitFailure, sentence(err.Error())+". The next idxr db sync moves it aside and makes a new one; no file is removed.")
			}
			return end(exitFailure, dbFailure("status", err, db))
		}
		status.Host, status.Port, status.Database, status.User = db.Host, db.Port, db.Database, db.User
		status.Objects, status.LastError = st.Objects, st.LastError
		last := "never; run idxr db sync"
		if !st.LastSync.IsZero() {
			status.LastSync = st.LastSync.UTC().Format(time.RFC3339)
			last = st.LastSync.Local().Format("2006-01-02 15:04:05 -0700")
		}
		lastError := st.LastError
		if lastError == "" {
			lastError = "none"
		}
		shownFolder := folder
		if !custom {
			shownFolder += " (default)"
		}
		if st.Connection != "" && st.Connection != target {
			note := "The files in this folder were copied from " + st.Connection + ", and the configured database is " + target +
				". A sync changes nothing there until the folder is moved away or that database is set up again."
			doc.Problems = append(doc.Problems, note)
			e.say(note)
		}
		var b strings.Builder
		for _, r := range [][2]string{{"host", db.Host}, {"port", strconv.Itoa(db.Port)}, {"database", db.Database}, {"user", db.User},
			{"folder", shownFolder}, {"objects", strconv.Itoa(st.Objects)}, {"last sync", last}, {"last error", lastError}} {
			fmt.Fprintf(&b, "%-10s  %s\n", r[0], safetext.Line(r[1]))
		}
		return text(b.String())
	}

	// sync
	sync.DryRun = dryRun
	password := e.dbPassword(db)
	if password == "" {
		return end(exitFailure, "There is no password for "+db.User+" at "+target+" in the keyring or in "+config.DBPasswordEnv+
			". Run idxr db setup to store it, or set "+config.DBPasswordEnv+
			"; writing the connection with idxr config set does not complete the setup.")
	}
	scrub = dbScrubber(password)
	opts.Scrub = scrub
	catalog, err := e.newDBCatalog(db, password)
	if err != nil {
		return end(exitFailure, dbFailure("sync", err, db))
	}
	opts.Catalog = catalog

	verb := "syncing "
	if dryRun {
		verb = "checking "
	}
	e.say(verb + target + " into " + folder)
	if capped {
		e.say(fmt.Sprintf("--samples %s is above the limit; at most %d rows of a table are copied.",
			safetext.Truncate(strings.TrimSpace(samplesText), 20), pgsource.MaxSamples))
	}
	last := time.Now()
	opts.Progress = func(p pgsource.Progress) {
		if time.Since(last) < progressEvery || p.Done == p.Total {
			return
		}
		last = time.Now()
		e.say(fmt.Sprintf("looked at %d of %d objects", p.Done, p.Total))
	}
	res, err := pgsource.Sync(e.ctx, opts)
	sync.Listed, sync.Written, sync.Unchanged, sync.Removed, sync.Failed, sync.Sampled =
		res.Listed, res.Written, res.Unchanged, res.Removed, res.Failed, res.Sampled
	for _, p := range res.Problems {
		p = scrub(p)
		doc.Problems = append(doc.Problems, p)
		e.say(p)
	}
	for _, n := range res.Notes {
		e.say(scrub(n))
	}
	if err != nil {
		if e.ctx.Err() != nil {
			return end(e.interrupted(), "The db sync was interrupted. "+
				plural(res.Written, "object was", "objects were")+" written before it stopped; the next run goes on.")
		}
		return end(exitFailure, dbFailure("sync", err, db))
	}
	return text(dbSummary(target, folder, res, dryRun, samples, capped) + "\n")
}

// dbFailure turns a db error into a sentence that names what to do. The
// errors of the package never hold the password. sub is the subcommand that
// failed, sync or status, and the default names it rather than guessing.
func dbFailure(sub string, err error, db config.DB) string {
	var newer *pgsource.NewerStateError
	var notFolder *pgsource.FolderError
	var other *pgsource.ConnectionError
	var catalog *pgsource.CatalogError
	switch {
	case errors.As(err, &other):
		return sentence(err.Error()) + ". The files there are not this database's to replace or remove, so nothing was changed. " +
			"Move the folder away to start a copy for " + other.Configured + ", or set up " + other.Found + " again with idxr db setup."
	case errors.Is(err, pgsource.ErrBusy):
		return "Another db sync is writing this folder. Wait for that run to finish."
	case errors.Is(err, pgsource.ErrInterrupted):
		return "The last db sync was interrupted before it finished. Run idxr db sync to repair the state."
	case errors.Is(err, pgsource.ErrNotSetUp):
		return dbNotSetUp
	case errors.As(err, &newer):
		return sentence(err.Error()) + ". Nothing was changed."
	case errors.As(err, &notFolder):
		return sentence(err.Error()) + ". Nothing was written."
	case pgsource.IsDamaged(err):
		return sentence(err.Error()) + ". Run idxr db sync to move it aside and make a new one; no file is removed."
	case errors.As(err, &catalog) && catalog.Cleartext:
		return dbCleartext(db) + " No file was changed."
	case errors.As(err, &catalog) && catalog.Auth:
		return "The server at " + db.Address() + " refused the user " + db.User + " or the password (" +
			strings.TrimSuffix(catalog.Err.Error(), ".") + "). Run idxr db setup to check them. No file was changed."
	case errors.As(err, &catalog):
		return "The database " + db.Identity() + " could not be read (" + strings.TrimSuffix(strings.TrimSpace(catalog.Error()), ".") +
			"). No file was changed or removed."
	}
	return "The db " + sub + " stopped: " + strings.TrimSuffix(strings.TrimSpace(err.Error()), ".") + "."
}

// dbCleartext says why a server that asked for the password in the clear
// was refused, and what to change.
func dbCleartext(db config.DB) string {
	return "The server at " + db.Address() + " asked for the password in the clear, and sslmode " + db.SSLMode +
		" does not check which server answers, so it was not sent. Set --db-sslmode verify-full with idxr db setup, " +
		"or have the server ask with scram-sha-256."
}

// dbSummary is the one-line result of a sync.
func dbSummary(target, folder string, res pgsource.Result, dryRun bool, samples int, capped bool) string {
	folder, target = safetext.Line(folder), safetext.Line(target)
	note := ""
	if capped {
		note = fmt.Sprintf(" --samples was above the limit, so at most %d rows of a table were copied.", pgsource.MaxSamples)
		if dryRun {
			note = fmt.Sprintf(" --samples is above the limit; at most %d rows of a table would be copied.", pgsource.MaxSamples)
		}
	}
	if dryRun {
		return fmt.Sprintf("Dry run for %s into %s: %s would be added, %d updated, and %d removed; %d listed, %d unchanged, %d failed. Nothing was written.%s",
			target, folder, plural(res.Added, "object", "objects"), res.Updated, res.Removed, res.Listed, res.Unchanged, res.Failed, note)
	}
	adopted := ""
	if res.Adopted > 0 {
		adopted = " " + plural(res.Adopted, "object file was", "object files were") + " found and kept."
	}
	sampled := ""
	if samples > 0 {
		sampled = fmt.Sprintf(", %s sampled", plural(res.Sampled, "table", "tables"))
	}
	return fmt.Sprintf("Synced the schema of %s into %s: %d listed, %d written, %d unchanged, %d removed, %d failed%s.%s%s",
		target, folder, res.Listed, res.Written, res.Unchanged, res.Removed, res.Failed, sampled, adopted, note)
}

// loopback reports a host that is this machine, where no one else is on
// the path.
func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// runDBSetup takes the connection values, checks them by connecting in a
// read-only transaction, and only then writes them to the configuration
// and stores the password in the keyring. Nothing is stored unless every
// step before it succeeded.
func runDBSetup(e *cmdEnv, c *common, over config.Overrides, doc *dbDocument, setup *dbSetupDocument,
	scrub *func(string) string, end func(int, string) int, usage func(string) int) int {
	path := e.configPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return end(exitFailure, sentence(err.Error())+".")
		}
		path = p
	}
	file, _, err := config.Load(path)
	if err != nil {
		return end(exitFailure, sentence(err.Error())+". Nothing was written.")
	}
	// The warning comes first, on standard error, with or without a
	// terminal: it is what the person agrees to by going on.
	fmt.Fprint(e.stderr, dbWarning)

	// The three values a connection needs come from a flag, a variable, or
	// the file, in that order; one that is missing is asked for in a
	// terminal and is a usage error without one.
	var typed io.Reader = strings.NewReader("")
	if e.stdin != nil {
		typed = e.stdin
	}
	in := bufio.NewReaderSize(io.LimitReader(typed, 64<<10), 4<<10)
	required := []struct {
		flag, env, prompt string
		target            **string
		stored            string
	}{
		{"--db-host", "IDXR_DB_HOST", "PostgreSQL host: ", &over.DBHost, file.DB.Host},
		{"--db-database", "IDXR_DB_DATABASE", "Database: ", &over.DBDatabase, file.DB.Database},
		{"--db-user", "IDXR_DB_USER", "User: ", &over.DBUser, file.DB.User},
	}
	for _, r := range required {
		fromEnv := ""
		if e.getenv != nil {
			fromEnv = strings.TrimSpace(e.getenv(r.env))
		}
		if *r.target != nil || fromEnv != "" || r.stored != "" {
			continue
		}
		if !e.stdinIsTerminal {
			return usage("Give the " + strings.TrimPrefix(r.flag, "--db-") + " with " + r.flag + " or " + r.env)
		}
		fmt.Fprint(e.stderr, r.prompt)
		line, _ := in.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			return usage("No " + strings.TrimPrefix(r.flag, "--db-") + " was given")
		}
		*r.target = &line
	}
	effective, err := config.Apply(file, e.getenv, over)
	if err != nil {
		doc.Problems = append(doc.Problems, keyed(err))
		return end(exitFailure, keyed(err)+" Nothing was written.")
	}
	db := effective.DB
	setup.Host, setup.Port, setup.Database, setup.User = db.Host, db.Port, db.Database, db.User
	places := idxsession.Places{CacheBase: e.cacheBase, ConfigPath: path, StateDir: e.stateDir, DataBase: e.dataBase}
	if err := idxsession.CheckConfiguredDBFolderWithoutRun(effective, places); err != nil {
		doc.Problems = append(doc.Problems, keyed(err))
		return end(exitFailure, keyed(err)+" Nothing was written.")
	}
	// The folder the files will go to: db.folder, or the Database folder of
	// the active workspace when there is one. IDXR_FOLDER is not looked at.
	switch ws := effective.SelectedWorkspace(); {
	case db.Folder != "":
		doc.Folder = db.Folder
	case ws != nil && strings.TrimSpace(ws.Folder) != "":
		doc.Folder = filepath.Join(ws.Folder, pgsource.Folder)
	}

	// Where the password comes from, and whether it can be kept.
	target := db.User + " at " + db.Identity()
	store := idxsession.DBSecrets(db, e.secretsFor)
	kept, kerr := store.Get()
	keyring := !errors.Is(kerr, llm.ErrNoKeyring)
	if kerr != nil {
		kept = ""
	}
	fromEnv := ""
	if e.getenv != nil {
		fromEnv = e.getenv(config.DBPasswordEnv)
	}
	var password string
	switch {
	case !keyring && fromEnv == "":
		return end(exitFailure, "There is no keyring on this machine to keep the database password, and "+config.DBPasswordEnv+
			" is not set. The password can come from the operating system keyring or from "+config.DBPasswordEnv+": set "+
			config.DBPasswordEnv+", here and for every sync, or run setup where a keyring is available. Nothing was written.")
	case !keyring:
		password = fromEnv
	case e.stdinIsTerminal:
		hint := ""
		if fromEnv != "" || kept != "" {
			hint = "; press Enter to keep the one that is set"
		}
		fmt.Fprintf(e.stderr, "Password for %s (not shown%s): ", safetext.Line(target), hint)
		typed, err := e.askPassword()
		fmt.Fprintln(e.stderr)
		if err != nil {
			return end(exitFailure, "The password could not be read: "+sentence(err.Error())+". Nothing was written.")
		}
		// Only the end of the line is taken off: a password may begin or
		// end with a space.
		password = strings.TrimRight(typed, "\r\n")
		if password == "" {
			password = kept
		}
		if password == "" {
			password = fromEnv
		}
		if password == "" {
			return end(exitFailure, "No password was given. Nothing was written.")
		}
	default:
		// Without a terminal the keyring password is used first, as for a
		// sync, and the variable serves when the keyring holds none.
		password = kept
		if password == "" {
			password = fromEnv
		}
		if password == "" {
			return end(exitFailure, "There is no terminal to ask for the database password in, the keyring holds none for "+target+
				", and "+config.DBPasswordEnv+" is not set. Set "+config.DBPasswordEnv+
				" and run idxr db setup again, or run it in a terminal. Nothing was written.")
		}
	}
	// From here on no message may hold the password.
	*scrub = dbScrubber(password)

	// The connection is verified before anything is written.
	catalog, err := e.newDBCatalog(db, password)
	if err == nil {
		err = catalog.Verify(e.ctx)
	}
	if err != nil {
		if e.ctx.Err() != nil {
			return end(e.interrupted(), interruptedText+" Nothing was written.")
		}
		var refused *pgsource.CatalogError
		reason := strings.TrimSuffix(strings.TrimSpace(err.Error()), ".")
		switch {
		case errors.As(err, &refused) && refused.Cleartext:
			return end(exitFailure, dbCleartext(db)+" Nothing was written.")
		case errors.As(err, &refused) && refused.Auth:
			return end(exitFailure, "The server at "+db.Address()+" refused the user "+db.User+" or the password ("+
				strings.TrimSuffix(refused.Err.Error(), ".")+"). Nothing was written.")
		case errors.As(err, &refused):
			return end(exitFailure, "The connection to "+db.Identity()+" could not be verified ("+reason+"). Nothing was written.")
		}
		return end(exitFailure, "The setup failed: "+reason+". Nothing was written.")
	}

	// The configuration is checked before the keyring is written, so a
	// value that cannot be saved leaves nothing behind.
	previous := file.DB
	file.DB = db
	check := file
	if err := check.Normalize(); err != nil {
		return end(exitFailure, "The configuration cannot be written: "+keyed(err)+" Nothing was written.")
	}
	stored := false
	if keyring {
		if err := store.Set(password); err != nil {
			return end(exitFailure, "The password could not be stored in the keyring: "+sentence(err.Error())+
				". The configuration was not written.")
		}
		stored = true
	}
	if err := config.Save(path, file); err != nil {
		if stored {
			// The keyring is put back as it was, so a failure stores nothing.
			if kept == "" {
				store.Delete()
			} else {
				store.Set(kept)
			}
		}
		return end(exitFailure, "The configuration was not written: "+sentence(err.Error())+". Nothing was stored.")
	}
	if stored && previous.Set() && config.DBAccount(previous) != config.DBAccount(db) {
		// The password of the connection that was set up before is not left
		// behind in the keyring.
		idxsession.DBSecrets(previous, e.secretsFor).Delete()
	}
	if db.SSLMode != "verify-full" && !loopback(db.Host) {
		e.say("sslmode " + db.SSLMode + " does not check that the server is " + db.Host +
			". Use --db-sslmode verify-full for a server on another machine, so the password and the schema go only to that server.")
	}
	if !c.json {
		where := "The password is in the keyring."
		if !stored {
			where = "No keyring is available, so no password was stored: set " + config.DBPasswordEnv + " for every sync."
		}
		folder := "the Database folder of the workspace"
		if db.Folder != "" {
			folder = db.Folder
		}
		text := fmt.Sprintf("The database %s is set up for the user %s. The files go to %s. %s Run idxr db sync next.\n",
			safetext.Line(db.Identity()), safetext.Line(db.User), safetext.Line(folder), where)
		if _, err := io.WriteString(e.stdout, text); err != nil {
			e.say("The summary could not be written: " + err.Error())
			return exitFailure
		}
	}
	return end(exitOK, "")
}
