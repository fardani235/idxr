package session

import (
	"fmt"
	"os"
	"path/filepath"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
)

// DBSecrets is the keyring entry that holds the password of the configured
// database connection. It is always under idxr's own service and named after
// the connection, so a configuration file cannot point it at another
// program's secret, and a changed connection finds no password.
func DBSecrets(db config.DB, secretsFor func(account string) llm.SecretStore) llm.SecretStore {
	account := config.DBAccount(db)
	if secretsFor != nil {
		return secretsFor(account)
	}
	return llm.NewOSKeyring(llm.KeyringService, account)
}

// CheckDBFolder refuses a db.folder that would mix the generated description
// of a database into another folder idxr uses. It is the rule of the mail
// folder: the folder must be absolute, and may not be a file system root,
// the home directory, or a folder that holds it. It must not be any of the
// indexed folders in notes, lie inside one, or contain one; the first overlap
// is the error and names both folders. It must not lie inside the cache,
// the configuration, or the state directory, and must not contain any of
// them. A folder that does not exist is compared by where it would be
// created, and is accepted. An empty stateDir means the user state
// directory.
//
// The default folder, <workspace>/Database, is not checked here: it is
// inside its own workspace on purpose.
func CheckDBFolder(folder string, notes []string, cacheBase, configPath, stateDir string) error {
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("the database folder %s is not an absolute path", folder)
	}
	dbDir := index.ResolveExisting(filepath.Clean(folder))
	if filepath.Dir(dbDir) == dbDir {
		return fmt.Errorf("the database folder %s is the root of a file system; choose a folder of its own", folder)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if index.Inside(dbDir, index.ResolveExisting(home)) {
			return fmt.Errorf("the database folder %s is the home directory or holds it; choose a folder of its own", folder)
		}
	}
	for _, n := range notes {
		if n == "" {
			continue
		}
		notesDir := index.ResolveExisting(n)
		if index.Inside(notesDir, dbDir) || index.Inside(dbDir, notesDir) {
			return fmt.Errorf("the database folder %s overlaps the indexed folder %s; "+
				"a folder named with db.folder must be a folder of its own, outside the notes and not holding them. "+
				"Leave db.folder empty to write into the Database folder of the workspace", folder, n)
		}
	}
	cache, err := index.CacheBase(cacheBase)
	if err != nil {
		return err
	}
	configDir := ""
	if configPath != "" {
		configDir = filepath.Dir(configPath)
	}
	// The state directory holds the conversations and the record of what
	// left the machine. A workspace may not hold it, and neither may this
	// folder; it may not be written into either.
	for _, own := range []struct{ dir, what string }{{cache, "cache"}, {configDir, "configuration"}, {StateDir(stateDir), "state"}} {
		if own.dir == "" {
			continue
		}
		real := index.ResolveExisting(own.dir)
		if index.Inside(dbDir, real) {
			return fmt.Errorf("the database folder %s contains idxr's own %s directory %s; choose another folder", folder, own.what, own.dir)
		}
		if index.Inside(real, dbDir) {
			return fmt.Errorf("the database folder %s is inside idxr's own %s directory %s; choose another folder", folder, own.what, own.dir)
		}
	}
	return nil
}

// CheckMailAndDBFolders refuses a mail folder and a db.folder that are not
// folders of their own relative to each other: neither may be the other, lie
// inside it, or contain it. Both are generated, and each source removes
// files it recorded. Either may not exist yet; it is compared by where it
// would be created. An empty folder is not set and overlaps nothing.
func CheckMailAndDBFolders(mailFolder, dbFolder string) error {
	if mailFolder == "" || dbFolder == "" {
		return nil
	}
	mailDir := index.ResolveExisting(filepath.Clean(mailFolder))
	dbDir := index.ResolveExisting(filepath.Clean(dbFolder))
	if index.Inside(mailDir, dbDir) || index.Inside(dbDir, mailDir) {
		return fmt.Errorf("the database folder %s overlaps the mail folder %s; each must be a folder of its own, "+
			"outside the other and not holding it", dbFolder, mailFolder)
	}
	return nil
}

// ConfiguredMailFolder is the mail folder the configuration leads to, or ""
// when mail is not set up or no folder can be named for it.
func ConfiguredMailFolder(cfg config.Config, dataBase string) string {
	if cfg.Mail.Address == "" && cfg.Mail.Folder == "" {
		return ""
	}
	folder, _, err := cfg.MailFolder(dataBase)
	if err != nil {
		return ""
	}
	return folder
}

func checkConfiguredDBFolder(cfg config.Config, p Places, notes []string) error {
	if cfg.DB.Folder == "" {
		return nil
	}
	if err := CheckDBFolder(cfg.DB.Folder, notes, p.CacheBase, p.ConfigPath, p.StateDir); err != nil {
		return fmt.Errorf("db.folder: %w", err)
	}
	if err := CheckMailAndDBFolders(ConfiguredMailFolder(cfg, p.DataBase), cfg.DB.Folder); err != nil {
		return fmt.Errorf("db.folder: %w", err)
	}
	return nil
}

// CheckConfiguredDBFolder applies the rules of a user-set db.folder to a
// configuration: against every workspace's folder and the folder of the
// run, idxr's own directories, and the mail folder. An empty db.folder is
// the default and passes. The error starts with the key it is about.
func CheckConfiguredDBFolder(cfg config.Config, p Places) error {
	return checkConfiguredDBFolder(cfg, p, CorpusFolders(cfg))
}

// CheckConfiguredDBFolderWithoutRun applies the same rules as
// CheckConfiguredDBFolder to every workspace's folder but not to cfg.Folder,
// which is the folder of a run. The db commands ignore IDXR_FOLDER, so a
// folder given for one run of another command does not overlap db.folder.
func CheckConfiguredDBFolderWithoutRun(cfg config.Config, p Places) error {
	return checkConfiguredDBFolder(cfg, p, WorkspaceFolders(cfg))
}
