package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	idxsession "idxr/internal/session"
)

const configHelp = `idxr config prints the settings the commands run with and checks them.

Usage:
  idxr config [flags]        show and check the settings
  idxr config set [flags]    write them to the configuration file

The settings are built from the defaults, then the configuration file, then
the environment, then the flags. idxr config shows the result and writes
nothing; see idxr config set --help for writing it.

A workspace may set search and OCR settings of its own in the configuration
file; see "Workspace settings" below. They are part of the file: idxr config
shows the values of the workspace it selects, the active one or the one
--workspace names, and a variable or a flag still wins. With --folder or
IDXR_FOLDER the folder is not a workspace, and the global values are shown.
The overrides line names variables and flags only.

The settings go to standard output and each problem goes to standard error on
a line of its own. The settings are usable when every value is valid and the
folder exists, is a folder, and does not hold idxr's own cache or
configuration directory. The check contacts no model service and does not
read the API key or the keyring.

Exit status: 0 the settings are usable, 1 they are not or the file cannot be
read, 2 usage error, 130 or 143 interrupted.
` + configFlagsHelp

const configSetHelp = `idxr config set writes the configuration file without a terminal.

Usage:
  idxr config set [flags]

It starts from the current file, or from the defaults when there is none,
lays the environment and then the flags over it, checks the result as idxr
config does, and writes it. Settings that are not given keep their value, and
keys in the file that this build does not know are kept. The file is replaced
in one step, with mode 0600, and records the configuration version.

The search and OCR flags and variables write the global settings. The
settings a workspace sets for itself in the file are kept as they are, and
are never copied into the global ones; they are changed by editing the file.

Nothing is written when a value is invalid, when the folder does not exist or
holds idxr's own cache or configuration directory, or when the file was
written by a newer idxr. The status is then 1 and the file is as it was.

The API key is not a setting: it stays in the keyring or in IDXR_API_KEY.

A configuration that sends data off this machine is written as asked, but
writing it confirms nothing. index and ask refuse it until the setup screen
(idxr --setup, in a terminal) has confirmed it for the folder.

Exit status: 0 written, 1 not written, 2 usage error, 130 or 143 interrupted.
` + configFlagsHelp

const configFlagsHelp = `
Flags, each with the environment variable that sets the same value:

  Workspace and folder
    --workspace name            IDXR_WORKSPACE           the workspace to use; it is not saved as active
    --folder folder             IDXR_FOLDER              the folder to index
  Answers
    --chat backend              IDXR_CHAT                none, local, or remote
    --local-model model         IDXR_LOCAL_MODEL         chat model of the local service
    --remote-model model        IDXR_REMOTE_MODEL        chat model of the API endpoint
    --context-tokens number     IDXR_CONTEXT_TOKENS      context window of the chat model; 0 is automatic
  Search
    --search mode               IDXR_SEARCH              keyword or hybrid
    --embed-backend backend     IDXR_EMBED_BACKEND       local or remote
    --embed-model model         IDXR_EMBED_MODEL         embedding model of the local service
    --remote-embed-model model  IDXR_REMOTE_EMBED_MODEL  embedding model of the API endpoint
    --tokenizer name            IDXR_TOKENIZER           keyword tokenizer: english, unicode, or trigram
    --rerank off|on             IDXR_RERANK              order the passages with the chat model before answering
    --embed-price number        IDXR_EMBED_PRICE         US dollars per million embedding tokens; 0 is not set
    --min-cosine number         IDXR_MIN_COSINE          relevance floor of meaning-based search, 0 to 1; 0 is automatic
  Services
    --local-url url             IDXR_LOCAL_URL           the local model service, on this machine
    --remote-url url            IDXR_REMOTE_URL          the API endpoint, https
  Mail
    --mail-address address      IDXR_MAIL_ADDRESS        the Gmail account idxr mail syncs
    --mail-folder folder        IDXR_MAIL_FOLDER         where the mail is written; empty is the default
  Google Docs
    --google-client-id id       IDXR_GOOGLE_CLIENT_ID    the OAuth client idxr google asks with
    --google-account address    IDXR_GOOGLE_ACCOUNT      the Google account whose documents are copied
  PostgreSQL
    --db-host host              IDXR_DB_HOST             the server idxr db reads: a host name or an address
    --db-port port              IDXR_DB_PORT             its port; 5432 when it is not given
    --db-database name          IDXR_DB_DATABASE         the database whose schema is copied
    --db-user name              IDXR_DB_USER             the role to connect as
    --db-sslmode mode           IDXR_DB_SSLMODE          disable, allow, prefer, require, verify-ca, or verify-full
    --db-folder folder          IDXR_DB_FOLDER           where the description is written; empty is Database in the workspace
  OCR
    --ocr-language names        IDXR_OCR_LANGUAGE        tesseract languages for scanned PDF pages, such as ind+eng; empty is eng
  Output
    --json                                               write one JSON document to standard output

A flag overrides its variable. A variable that is empty is not set. An empty
model flag clears that model, an empty --mail-address clears the account, and
an empty --mail-folder selects the default mail folder, and an empty
--google-client-id with an empty --google-account clears the Google account,
and an empty --ocr-language clears the OCR language, which is eng again; any
other flag needs a value. The mail app password is not a setting; see
idxr mail setup --help.

The Google client ID and account are given together or not at all. They are
public values: the client secret and the refresh token are never settings and
are kept in the operating system keyring by idxr google setup. Writing the
two values here does not complete that setup; idxr google sync still asks for
it.

The database host, database, and user are given together or not at all;
three empty flags clear the connection, and an empty --db-folder selects the
Database folder of the workspace. The database password is not a setting: it
is kept in the operating system keyring by idxr db setup, or read from
IDXR_DB_PASSWORD. Writing the connection here does not complete that setup,
and checks nothing against the server; idxr db sync still asks for it. A
folder named with --db-folder must be a folder of its own, outside every
workspace, the mail folder, and idxr's own directories.

The tokenizer decides how keyword search reads words: english stems English
words, unicode matches whole words of any language as written, and trigram
matches any run of three or more characters inside a word. The next idxr
index rebuilds the keyword index for a changed tokenizer from the passages it
already holds; no file is read again and nothing is embedded again.

Re-ranking is off unless it is turned on. When it is on and a chat model is
configured, one extra call to that model orders the retrieved passages
against the question before the answer is written. The call is given two
minutes; when it fails, takes longer, or returns something that is not an
order, the passages keep the order the search gave them and the answer says
so. Without a chat model nothing is re-ranked.

The relevance floor is the lowest cosine between a question and a passage
at which meaning-based search returns the passage. At 0, the default, it
follows the embedding model that produced the vectors in the index: 0.50 for
nomic-embed-text, 0.37 for qwen3-embedding, and 0.40 for a model this build
does not know. A value above 0, up to 1, is the floor whatever the model.
idxr doctor names the floor in use and where it came from.

The embedding price is what the API endpoint charges for embeddings. It is
used only to estimate the cost of an embedding run before it starts, and it
changes nothing that is stored or sent. Without it the estimate names the
tokens and no cost.

The OCR language is what tesseract recognizes the pages of a scanned PDF
with: one to eight tesseract language names joined by +, as in ind+eng or
script/Latin+eng, at most 64 bytes. A name is 1 to 32 ASCII letters, digits,
underscores, dashes, or slashes, starts with a letter or a digit, and has no
slash at its start or end and no two in a row. It is ocr.language in the
configuration file, as in "ocr": {"language": "ind+eng"}; without it the
language is eng. Each language needs its tesseract language pack, which is
installed apart from idxr (the package is often named like
tesseract-ocr-ind); idxr doctor checks the OCR programs and not the packs,
and a missing pack shows as failed OCR pages, tried again by every run,
when the folder is indexed.
After the language changes, the next idxr index that has the OCR programs
reads again the PDFs whose pages were recognized, recognizes those pages in
the new language, and writes and embeds all the passages of those PDFs
again. With an API endpoint for embeddings those passages are sent again.

Workspace settings. A workspace entry in the configuration file may hold a
search object and an ocr object with settings of its own, as in
  {"name": "legal", "folder": "/notes/legal",
   "search": {"tokenizer": "unicode", "rerank": "off", "min_cosine": 0},
   "ocr": {"language": "ind+eng"}}
search takes mode, embedding_backend, embedding_model,
remote_embedding_model, tokenizer, rerank, min_cosine, and
embedding_price_per_million; ocr takes language. They have no flag, no
variable, and no workspace subcommand: they are set by editing the file. A
key that is absent or an empty string, and an object that is empty, inherit
the global value; any other value replaces it for that workspace, 0 and off
included. A key or an object that is null is refused, and so is a value of
only white space, a value the global setting would refuse, and a key spelled
twice in different letter case; the message names the workspace and the
setting, and a mistake in any workspace stops the file from being read.
The order is: defaults, the global settings of the file, the selected
workspace's own settings, the environment, the flags. A run that is given a
folder, with --folder, IDXR_FOLDER, or a folder argument, uses the global
settings, also when a workspace names that folder; the next run of that
workspace uses its own again, and a changed tokenizer, embedding model, or
OCR language is then rebuilt, embedded, or recognized again as after any
change. A workspace that sends text to the API endpoint for embeddings must
be confirmed in the setup screen for its folder, like a global setting that
does. An idxr older than this one ignores these settings and keeps them.

The secret scan has one setting, and it has no flag and no variable:
redaction.allow in the configuration file. It is a list of at most 100
regular expressions of at most 256 bytes each, in Go's syntax, as in
"redaction": {"allow": ["AKIA[A-Z0-9]{9}EXAMPLE"]}. When the chat model is an
API endpoint that is not on this machine, each secret value in a passage
sent to it is replaced with [redacted]; a value is sent as it is when one of
the patterns matches the whole of it, not a part of it. A list that is not
valid is refused when the file is read: the message names redaction.allow
and the position of the entry, and never quotes a pattern. The redaction line
shows how many patterns are set, and idxr config set keeps the list as it is.
See idxr ask --help for what is scanned.
`

// configFlag is one setting flag of the config command.
type configFlag struct {
	name string
	// mayBeEmpty says an empty value is a choice (no model) and not a mistake.
	mayBeEmpty bool
	target     func(*config.Overrides) **string
}

var configFlags = []configFlag{
	{"workspace", false, func(o *config.Overrides) **string { return &o.Workspace }},
	{"folder", false, func(o *config.Overrides) **string { return &o.Folder }},
	{"chat", false, func(o *config.Overrides) **string { return &o.Chat }},
	{"local-model", true, func(o *config.Overrides) **string { return &o.LocalModel }},
	{"remote-model", true, func(o *config.Overrides) **string { return &o.RemoteModel }},
	{"context-tokens", false, func(o *config.Overrides) **string { return &o.ContextTokens }},
	{"local-url", false, func(o *config.Overrides) **string { return &o.LocalURL }},
	{"remote-url", false, func(o *config.Overrides) **string { return &o.RemoteURL }},
	{"search", false, func(o *config.Overrides) **string { return &o.Search }},
	{"embed-backend", false, func(o *config.Overrides) **string { return &o.EmbeddingBackend }},
	{"embed-model", true, func(o *config.Overrides) **string { return &o.EmbeddingModel }},
	{"remote-embed-model", true, func(o *config.Overrides) **string { return &o.RemoteEmbeddingModel }},
	{"tokenizer", false, func(o *config.Overrides) **string { return &o.Tokenizer }},
	{"rerank", false, func(o *config.Overrides) **string { return &o.Rerank }},
	{"embed-price", false, func(o *config.Overrides) **string { return &o.EmbeddingPrice }},
	{"min-cosine", false, func(o *config.Overrides) **string { return &o.MinCosine }},
	{"mail-address", true, func(o *config.Overrides) **string { return &o.MailAddress }},
	{"mail-folder", true, func(o *config.Overrides) **string { return &o.MailFolder }},
	{"google-client-id", true, func(o *config.Overrides) **string { return &o.GoogleClientID }},
	{"google-account", true, func(o *config.Overrides) **string { return &o.GoogleAccount }},
	{"db-host", true, func(o *config.Overrides) **string { return &o.DBHost }},
	{"db-port", false, func(o *config.Overrides) **string { return &o.DBPort }},
	{"db-database", true, func(o *config.Overrides) **string { return &o.DBDatabase }},
	{"db-user", true, func(o *config.Overrides) **string { return &o.DBUser }},
	{"db-sslmode", false, func(o *config.Overrides) **string { return &o.DBSSLMode }},
	{"db-folder", true, func(o *config.Overrides) **string { return &o.DBFolder }},
	{"ocr-language", true, func(o *config.Overrides) **string { return &o.OCRLanguage }},
}

// configDocument is the --json output of the config command. Its keys are a
// contract; see documentVersion. Version is the version of the document;
// the version of the configuration is config.version.
type configDocument struct {
	Version int    `json:"version"`
	Command string `json:"command"`
	OK      bool   `json:"ok"`
	// Path is the configuration file. Written says config set replaced it.
	Path    string `json:"path"`
	Written bool   `json:"written"`
	// Config is the effective settings, or null when the file cannot be
	// read. It holds the names of where the API key is kept, never the key.
	Config   *config.Config `json:"config"`
	Problems []string       `json:"problems"`
	Warning  string         `json:"warning"`
	Error    string         `json:"error"`
}

func runConfig(e *cmdEnv, args []string) int {
	set := len(args) > 0 && args[0] == "set"
	name, help := "config", configHelp
	if set {
		name, help, args = "config set", configSetHelp, args[1:]
	}
	c := &common{name: name, flags: flag.NewFlagSet("idxr "+name, flag.ContinueOnError)}
	c.flags.SetOutput(io.Discard)
	c.flags.BoolVar(&c.json, "json", false, "")
	values := make([]string, len(configFlags))
	for i, f := range configFlags {
		c.flags.StringVar(&values[i], f.name, "", "")
	}

	doc := configDocument{Version: documentVersion, Command: name, Problems: []string{}}
	// end writes the document and returns status. failure is the document's
	// error; it is empty exactly when status is 0.
	end := func(status int, failure string, say bool) int {
		if say {
			e.say(failure)
		}
		if c.json {
			doc.Error = failure
			if err := e.writeDocument(doc); err != nil {
				e.say("The settings could not be written to standard output: " + err.Error())
				return exitFailure
			}
		}
		return status
	}

	err := c.flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(e.stderr, help)
		return exitOK
	case err != nil:
		c.json = c.json || wantsJSON(args)
		return end(exitUsage, c.usage(sentence(err.Error())), true)
	case c.flags.NArg() > 0:
		c.json = c.json || wantsJSON(c.flags.Args())
		problem := name + " takes no argument; every setting is a flag"
		if !set && c.flags.Arg(0) == "set" {
			problem = "set comes first: idxr config set [flags]"
		}
		return end(exitUsage, c.usage(problem), true)
	}
	var over config.Overrides
	given := map[string]bool{}
	c.flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	for i, f := range configFlags {
		if !given[f.name] {
			continue
		}
		// An empty value is most often an unset variable in a script. It is
		// reported, not read as "use the default".
		if strings.TrimSpace(values[i]) == "" && !f.mayBeEmpty {
			return end(exitUsage, c.usage("The value given with --"+f.name+" is empty"), true)
		}
		*f.target(&over) = &values[i]
	}

	path := e.configPath
	if path == "" {
		if path, err = config.DefaultPath(); err != nil {
			return end(exitFailure, sentence(err.Error())+".", true)
		}
	}
	doc.Path = path
	cfg, exists, err := config.Load(path)
	if err != nil {
		// A file that cannot be read is not overlaid or replaced: what it
		// holds is unknown, and a newer build's file is not this one's to
		// rewrite.
		return end(exitFailure, sentence(err.Error())+".", true)
	}

	cfg, problems := effectiveSettings(e, cfg, over, path, set)
	mailFolder, mailDefault := "", false
	if cfg.Mail.Address != "" || cfg.Mail.Folder != "" {
		mailFolder, mailDefault, _ = cfg.MailFolder(e.dataBase)
	}
	doc.Config, doc.Problems = &cfg, problems
	// The version the file records now, for the first line of the text form.
	// A file without one is 0 and is read as the current version.
	stored := cfg.Version
	if exists {
		if v, err := config.FileVersion(path); err == nil {
			stored = v
		}
	}
	if e.ctx.Err() != nil {
		return end(e.interrupted(), interruptedText, true)
	}

	failure, warning := "", ""
	switch {
	case len(problems) > 0:
		failure = plural(len(problems), "problem", "problems")
		if set {
			failure = "The configuration was not written: " + failure
		}
	case set:
		if err := config.Save(path, cfg); err != nil {
			failure = "The configuration was not written: " + sentence(err.Error())
		} else {
			doc.Written = true
			stored = cfg.Version // the file now records this version
			warning = remoteWarning(cfg)
		}
	}
	doc.OK, doc.Warning = failure == "", warning

	if !c.json {
		result := "ok"
		switch {
		case failure != "" && set:
			result = "not written"
		case failure != "":
			result = "not usable"
		case set:
			result = "written"
		}
		text := configText(path, exists || doc.Written, cfg, stored, config.Sources(e.getenv, over), result,
			mailFolder, mailDefault)
		if _, err := io.WriteString(e.stdout, text); err != nil {
			e.say("The settings could not be written to standard output: " + err.Error())
			return exitFailure
		}
	}
	for _, p := range problems {
		e.say(p)
	}
	if warning != "" {
		e.say(warning)
	}
	if failure != "" {
		// The problems were said one by one. A failed write was not.
		return end(exitFailure, failure+".", len(problems) == 0)
	}
	return end(exitOK, "", false)
}

// effectiveSettings lays the environment and the flags over cfg and checks
// the result. It returns the settings to show and what is wrong with them,
// one sentence each; with no problem the settings are usable and are what
// config set writes. For config set (set is true) the folder is written into
// the selected workspace, or into a first workspace named "default" when
// there is none, and the active workspace stays as it is. It contacts
// nothing, reads no key, and writes nothing.
func effectiveSettings(e *cmdEnv, cfg config.Config, over config.Overrides, path string, set bool) (config.Config, []string) {
	problems := []string{}
	// A problem starts with the key it is about, so it is not capitalised.
	add := func(text string) { problems = append(problems, strings.TrimSuffix(text, ".")+".") }

	// idxr config shows what a run would use: the selected workspace's own
	// search and OCR settings over the global ones. config set writes, so it
	// lays the environment and the flags over the global settings only; a
	// workspace's value is never written into the global sections, and the
	// workspace entries keep their own settings as they are.
	apply := config.Apply
	if set {
		apply = config.ApplyGlobal
	}
	cfg, err := apply(cfg, e.getenv, over)
	var unknown *config.UnknownWorkspaceError
	switch {
	case errors.As(err, &unknown):
		add("workspace: " + workspaceListHint(unknown))
		return cfg, problems
	case err != nil:
		add(err.Error())
	case !cfg.UsesRemote():
		// An endpoint that is not in use is not checked when the file is
		// loaded. It is checked here, so a bad address is found when it is
		// written and not on the day a backend is switched to it.
		if _, err := llm.CheckRemoteURL(cfg.Remote.URL); err != nil {
			msg := "remote.url: " + strings.TrimSuffix(err.Error(), ".")
			switch {
			case over.RemoteURL != nil:
				msg += " (set by --remote-url)"
			case e.getenv != nil && strings.TrimSpace(e.getenv("IDXR_REMOTE_URL")) != "":
				msg += " (set by IDXR_REMOTE_URL)"
			}
			add(msg)
		}
	}
	switch {
	case strings.TrimSpace(cfg.Folder) == "" && len(cfg.Workspaces) == 0:
		add("workspaces: there is none; run idxr --setup in a terminal to add the first one, " +
			"or give a folder with --folder or IDXR_FOLDER")
	case strings.TrimSpace(cfg.Folder) == "":
		add("folder: none is set; give one with --folder or IDXR_FOLDER")
	default:
		if root, ferr := idxsession.CheckFolder(cfg.Folder, e.cacheBase, path, e.stateDir); ferr != nil {
			add("folder: " + ferr.Error())
		} else {
			// The file holds the folder the index is keyed by: absolute, with
			// symbolic links resolved, as the setup screen saves it.
			cfg.Folder = root
		}
	}
	if !set {
		// Every workspace's folder is checked, so a corpus that went missing
		// is found before a run selects it. config set does not need them:
		// a drive that is away does not stop a write of another setting.
		// The effective folder was checked above. A workspace that names the
		// same folder is not checked again, or one missing folder would be
		// reported twice.
		checked := ""
		if strings.TrimSpace(cfg.Folder) != "" {
			checked = filepath.Clean(cfg.Folder)
		}
		for _, w := range cfg.Workspaces {
			if checked != "" && filepath.Clean(w.Folder) == checked {
				continue
			}
			if _, ferr := idxsession.CheckFolder(w.Folder, e.cacheBase, path, e.stateDir); ferr != nil {
				add("workspace " + w.Name + ": " + ferr.Error())
			}
		}
	} else if err == nil && len(problems) == 0 {
		// config set writes the folder into a workspace. The list is copied:
		// the settings loaded from the file are not changed in place.
		cfg.Workspaces = append([]config.Workspace(nil), cfg.Workspaces...)
		w := cfg.SelectedWorkspace()
		except := ""
		if w != nil {
			except = w.Name
		}
		if other := idxsession.WorkspaceAt(cfg, cfg.Folder, except); other != "" {
			add("folder: " + cfg.Folder + " is the folder of the workspace " + other + " already; a folder may be used once")
			return cfg, problems
		}
		if w != nil {
			w.Folder = cfg.Folder
		} else {
			cfg.Workspaces = append(cfg.Workspaces, config.Workspace{Name: config.DefaultWorkspace, Folder: cfg.Folder})
			cfg.Active = config.DefaultWorkspace
		}
		check := cfg
		if nerr := check.Normalize(); nerr != nil {
			add("folder: " + nerr.Error())
		}
	}
	if err == nil && (cfg.Mail.Address != "" || cfg.Mail.Folder != "") {
		// The mail folder is generated; it may not overlap any workspace's
		// folder, the folder of the run, or idxr's own directories. It need
		// not exist yet.
		notes := idxsession.CorpusFolders(cfg)
		if folder, isDefault, ferr := cfg.MailFolder(e.dataBase); ferr != nil {
			if cfg.Mail.Folder != "" || cfg.Mail.Address != "" {
				add("mail.folder: " + ferr.Error())
			}
		} else if ferr := idxsession.CheckMailFolder(folder, isDefault, notes, e.cacheBase, path); ferr != nil {
			add("mail.folder: " + ferr.Error())
		}
	}
	if err == nil && cfg.DB.Folder != "" {
		// A folder named with db.folder is generated too. It may not overlap
		// any workspace's folder, the folder of the run, idxr's own
		// directories, or the mail folder, and need not exist yet. Nothing
		// is asked of the server, and the keyring is not read.
		places := idxsession.Places{CacheBase: e.cacheBase, ConfigPath: path, StateDir: e.stateDir, DataBase: e.dataBase}
		if ferr := idxsession.CheckConfiguredDBFolder(cfg, places); ferr != nil {
			add(ferr.Error())
		}
	}
	return cfg, problems
}

// remoteWarning says that writing a configuration confirmed nothing. It is
// "" for a configuration that sends nothing off the machine.
func remoteWarning(cfg config.Config) string {
	if !cfg.UsesRemote() {
		return ""
	}
	return "This configuration sends data off this machine to " + cfg.Remote.URL +
		". Writing it confirmed nothing: index and ask refuse it until the setup screen has confirmed it for " +
		cfg.Folder + ". Run idxr --setup in a terminal for that."
}

// configText is the settings for a person: one line per group, then the
// result. stored is the version the file records; a file that was migrated in
// memory is named with both versions. Every value is cleaned of what a
// terminal would act on.
func configText(path string, exists bool, cfg config.Config, stored int, sources []string, result string,
	mailFolder string, mailDefault bool) string {
	file := path + ", no file yet"
	if exists {
		if stored != cfg.Version {
			file = fmt.Sprintf("%s, version %d, read as %d", path, stored, cfg.Version)
		} else {
			file = fmt.Sprintf("%s, version %d", path, cfg.Version)
		}
	}
	chat := cfg.Chat.Backend
	switch cfg.Chat.Backend {
	case config.ChatLocal:
		chat += ", model " + orNone(cfg.Chat.LocalModel)
	case config.ChatRemote:
		chat += ", model " + orNone(cfg.Chat.RemoteModel)
	}
	// The window is shown whatever the backend, so the value a later switch
	// of backend would run with is not a surprise.
	if cfg.Chat.ContextTokens > 0 {
		chat += fmt.Sprintf(", context window %d tokens", cfg.Chat.ContextTokens)
	} else {
		chat += ", context window automatic (0)"
	}
	search := cfg.Search.Mode + ", tokenizer " + orNone(cfg.Search.Tokenizer)
	if cfg.Search.Mode == config.SearchHybrid {
		search += ", embeddings " + cfg.Search.EmbeddingBackend + ", model " + orNone(cfg.ActiveEmbeddingModel())
	}
	// The price is shown whatever the search mode, as the context window is:
	// the value a later switch to remote embeddings would run with is not a
	// surprise.
	if cfg.Search.EmbeddingPricePerMillion == 0 {
		search += ", embedding price not set (0)"
	} else {
		search += ", embedding price $" + config.FormatPrice(cfg.Search.EmbeddingPricePerMillion) + " per million tokens"
	}
	search += ", re-ranking " + orNone(cfg.Search.Rerank)
	// The floor is shown whatever the search mode, like the price.
	if cfg.Search.MinCosine == 0 {
		search += ", relevance floor automatic (0)"
	} else {
		search += ", relevance floor " + config.FormatPrice(cfg.Search.MinCosine)
	}
	rows := [][2]string{{"configuration", file}}
	rows = append(rows, workspaceRows(cfg)...)
	rows = append(rows, [][2]string{
		{"folder", orNone(cfg.Folder)},
		{"chat", chat},
		{"search", search},
		{"local", cfg.Local.URL},
		{"remote", cfg.Remote.URL},
		{"credential", "keyring " + cfg.Credential.KeyringService + ", account " + cfg.Credential.KeyringAccount +
			", env " + cfg.Credential.Env},
		{"mail", mailText(cfg, mailFolder, mailDefault)},
		{"google", googleText(cfg)},
		{"db", dbText(cfg)},
		{"ocr", ocrText(cfg)},
		{"tui", motionText(cfg)},
		{"redaction", redactionText(cfg)},
	}...)
	if len(sources) > 0 {
		rows = append(rows, [2]string{"overrides", strings.Join(sources, ", ")})
	}
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%-13s  %s\n", r[0], safetext.Line(r[1]))
	}
	b.WriteString(result + "\n")
	return b.String()
}

// workspaceRows are the workspace lines of the settings: one per workspace
// with its folder, the file's active one marked, and the selected one marked
// when a run selected another.
func workspaceRows(cfg config.Config) [][2]string {
	if len(cfg.Workspaces) == 0 {
		return [][2]string{{"workspaces", "(none)"}}
	}
	width := 0
	for _, w := range cfg.Workspaces {
		width = max(width, len(w.Name))
	}
	rows := make([][2]string, 0, len(cfg.Workspaces))
	for i, w := range cfg.Workspaces {
		label := ""
		if i == 0 {
			label = "workspaces"
		}
		text := fmt.Sprintf("%-*s  %s", width, w.Name, w.Folder)
		var marks []string
		if w.Name == cfg.Active {
			marks = append(marks, "active")
		}
		if cfg.Selected != "" && w.Name == cfg.Selected && cfg.Selected != cfg.Active {
			marks = append(marks, "selected")
		}
		// A workspace that sets search or OCR settings of its own runs with
		// them; the rows below show the selected workspace's values.
		if len(marks) > 0 {
			text += "  (" + strings.Join(marks, ", ") + ")"
		}
		rows = append(rows, [2]string{label, text})
	}
	return rows
}

// motionText is the tui row of the settings: the effective motion level,
// marked when the file sets none.
func motionText(cfg config.Config) string {
	text := "motion " + cfg.Motion()
	if cfg.TUI == nil || cfg.TUI.Motion == "" {
		text += " (default)"
	}
	return text
}

// ocrLanguageShow is the most characters of an OCR language the ocr row
// shows. A valid language is at most 64 bytes; only a value that was refused
// is longer, and it is shown cut.
const ocrLanguageShow = 64

// ocrText is the ocr row of the settings: the effective OCR language, marked
// when no section sets one. A value from a flag or a variable is shown also
// when it was refused, so it is made one line and cut: it can be of any
// length and hold anything.
func ocrText(cfg config.Config) string {
	if cfg.OCR == nil || cfg.OCR.Language == "" {
		return "language " + cfg.OCRLanguage() + " (default)"
	}
	return "language " + safetext.Truncate(safetext.Line(cfg.OCR.Language), ocrLanguageShow)
}

// redactionText is the redaction row of the settings: how many patterns
// redaction.allow holds. The patterns are not shown: the row is a count.
func redactionText(cfg config.Config) string {
	switch n := len(cfg.RedactionAllow()); n {
	case 0:
		return "allow none (default)"
	case 1:
		return "allow 1 pattern"
	default:
		return fmt.Sprintf("allow %d patterns", n)
	}
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}

// mailText is the mail row of the settings: the account and the folder its
// mail goes to, marked when it is the default.
func mailText(cfg config.Config, folder string, isDefault bool) string {
	text := "address " + orNone(cfg.Mail.Address)
	switch {
	case folder != "" && isDefault:
		text += ", folder " + folder + " (default)"
	case folder != "":
		text += ", folder " + folder
	default:
		text += ", folder default"
	}
	return text
}

// googleText is the google row of the settings: the OAuth client and the
// account, or that they are not set. The grant is in the keyring and is not
// read here.
func googleText(cfg config.Config) string {
	if cfg.Google.ClientID == "" && cfg.Google.Account == "" {
		return "not set; run idxr google setup"
	}
	return "client ID " + orNone(cfg.Google.ClientID) + ", account " + orNone(cfg.Google.Account)
}

// dbText is the db row of the settings: the connection and the folder its
// description goes to, or that they are not set. The password is in the
// keyring or the environment and is not read here.
func dbText(cfg config.Config) string {
	folder := "folder Database in the workspace (default)"
	if cfg.DB.Folder != "" {
		folder = "folder " + cfg.DB.Folder
	}
	if !cfg.DB.Set() {
		return "not set; run idxr db setup (" + folder + ")"
	}
	return "host " + cfg.DB.Host + ", port " + strconv.Itoa(cfg.DB.Port) + ", database " + cfg.DB.Database +
		", user " + cfg.DB.User + ", sslmode " + cfg.DB.SSLMode + ", " + folder
}
