package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
)

// MailSecrets is the keyring entry that holds the app password of address.
// It is always under idxr's own service and named after the address, so a
// configuration file cannot point it at another program's secret.
func MailSecrets(address string, secretsFor func(account string) llm.SecretStore) llm.SecretStore {
	account := config.MailAccount(address)
	if secretsFor != nil {
		return secretsFor(account)
	}
	return llm.NewOSKeyring(llm.KeyringService, account)
}

func addCorpusFolder(out *[]string, seen map[string]bool, f string) {
	f = strings.TrimSpace(f)
	if f == "" {
		return
	}
	if expanded, err := config.ExpandHome(f); err == nil {
		f = expanded
	}
	if abs, err := filepath.Abs(f); err == nil {
		f = abs
	}
	if !seen[f] {
		seen[f] = true
		*out = append(*out, f)
	}
}

// WorkspaceFolders are the folders of every workspace, cleaned the same way
// as CorpusFolders cleans the indexed folders.
func WorkspaceFolders(cfg config.Config) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range cfg.Workspaces {
		addCorpusFolder(&out, seen, w.Folder)
	}
	return out
}

// CorpusFolders are the folders a mail folder may not overlap: every
// workspace's folder, then the folder of the run when it is another one,
// such as a folder given for one run. A "~" in the run's folder is expanded.
func CorpusFolders(cfg config.Config) []string {
	out := WorkspaceFolders(cfg)
	seen := make(map[string]bool, len(out))
	for _, f := range out {
		seen[f] = true
	}
	addCorpusFolder(&out, seen, cfg.Folder)
	return out
}

// CheckMailFolder refuses a mail folder that would mix generated mail into
// another folder idxr uses. The folder must be absolute, and may not be a
// file system root, the home directory, or a folder that holds it. It must not be
// any of the indexed folders in notes, lie inside one, or contain one; the
// first overlap is the error and names both folders. It must not lie inside
// the cache directory, or inside the configuration directory unless it is
// the default folder, which macOS and Windows put there; and it must not
// contain either directory. notes may be empty when no folder is indexed
// yet. A folder that does not exist is compared by where it would be
// created, and is accepted.
func CheckMailFolder(folder string, isDefault bool, notes []string, cacheBase, configPath string) error {
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("the mail folder %s is not an absolute path", folder)
	}
	mailDir := index.ResolveExisting(filepath.Clean(folder))
	if filepath.Dir(mailDir) == mailDir {
		return fmt.Errorf("the mail folder %s is the root of a file system; choose a folder of its own", folder)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if index.Inside(mailDir, index.ResolveExisting(home)) {
			return fmt.Errorf("the mail folder %s is the home directory or holds it; choose a folder of its own", folder)
		}
	}
	for _, n := range notes {
		if n == "" {
			continue
		}
		notesDir := index.ResolveExisting(n)
		if index.Inside(notesDir, mailDir) || index.Inside(mailDir, notesDir) {
			return fmt.Errorf("the mail folder %s overlaps the indexed folder %s; "+
				"the generated mail must be a folder of its own, outside the notes and not holding them", folder, n)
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
	for _, own := range []struct{ dir, what string }{{cache, "cache"}, {configDir, "configuration"}} {
		if own.dir == "" {
			continue
		}
		real := index.ResolveExisting(own.dir)
		if index.Inside(mailDir, real) {
			return fmt.Errorf("the mail folder %s contains idxr's own %s directory %s; choose another folder", folder, own.what, own.dir)
		}
		if index.Inside(real, mailDir) && !(isDefault && own.what == "configuration") {
			return fmt.Errorf("the mail folder %s is inside idxr's own %s directory %s; choose another folder", folder, own.what, own.dir)
		}
	}
	return nil
}
