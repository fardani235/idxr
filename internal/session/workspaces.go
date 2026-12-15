package session

import (
	"fmt"
	"path/filepath"
	"strings"

	"idxr/internal/config"
	"idxr/internal/index"
)

// The changes to the workspace list. The workspace command and the terminal's
// workspace screen both make them here, so the rules exist once. Each takes a
// configuration and returns a changed, normalized copy; the caller saves it.
// None of them touches a folder or an index: a workspace is only a name for a
// folder, and the index stays keyed by the folder.

// Places are idxr's own directories, which a workspace folder may not hold,
// and the data directory the default mail folder is under. An empty field
// means the user directory.
type Places struct {
	CacheBase, ConfigPath, StateDir, DataBase string
}

// begin copies the list, so a change never reaches the caller's slice, and
// clears the folder and the selection of a run: the result is what the file
// holds.
func begin(cfg config.Config) config.Config {
	cfg.Workspaces = append([]config.Workspace(nil), cfg.Workspaces...)
	cfg.Folder, cfg.Selected = "", ""
	return cfg
}

func finish(cfg config.Config) (config.Config, error) {
	if err := cfg.Normalize(); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

// AddWorkspace adds a workspace named name for folder. The folder must be
// usable as CheckFolder decides; it is stored resolved. It may not be the
// folder of another workspace, and may not overlap the mail folder when mail
// is set up, or a folder named with db.folder. Adding to an empty list makes
// the workspace active.
func AddWorkspace(cfg config.Config, name, folder string, p Places) (config.Config, error) {
	cfg = begin(cfg)
	if err := config.CheckWorkspaceName(name); err != nil {
		return config.Config{}, err
	}
	if i := cfg.FindWorkspace(name); i >= 0 {
		return config.Config{}, fmt.Errorf("a workspace named %s exists already; names are compared ignoring case", cfg.Workspaces[i].Name)
	}
	root, err := CheckFolder(folder, p.CacheBase, p.ConfigPath, p.StateDir)
	if err != nil {
		return config.Config{}, err
	}
	if other := WorkspaceAt(cfg, root, ""); other != "" {
		return config.Config{}, fmt.Errorf("the folder %s is the folder of the workspace %s already", root, other)
	}
	if err := checkMailOverlap(cfg, root, p); err != nil {
		return config.Config{}, err
	}
	if err := checkDBOverlap(cfg, root, p); err != nil {
		return config.Config{}, err
	}
	cfg.Workspaces = append(cfg.Workspaces, config.Workspace{Name: name, Folder: root})
	if len(cfg.Workspaces) == 1 {
		cfg.Active = name
	}
	return finish(cfg)
}

// WorkspaceAt names the workspace, other than the one named except, whose
// folder is root, comparing as stored and with symbolic links resolved on
// both sides, or returns "". root is a folder as CheckFolder resolves it.
// Two names for one folder would share one index, so callers refuse it.
func WorkspaceAt(cfg config.Config, root, except string) string {
	resolved := index.ResolveExisting(root)
	for _, w := range cfg.Workspaces {
		if except != "" && strings.EqualFold(w.Name, except) {
			continue
		}
		if filepath.Clean(w.Folder) == filepath.Clean(root) || index.ResolveExisting(w.Folder) == resolved {
			return w.Name
		}
	}
	return ""
}

// checkMailOverlap refuses a folder that overlaps the configured mail
// folder: the sync writes generated notes there, and they would be indexed.
func checkMailOverlap(cfg config.Config, root string, p Places) error {
	if cfg.Mail.Address == "" && cfg.Mail.Folder == "" {
		return nil
	}
	mailFolder, isDefault, err := cfg.MailFolder(p.DataBase)
	if err != nil {
		return nil // no mail folder can be named, so none can overlap
	}
	if err := CheckMailFolder(mailFolder, isDefault, []string{root}, p.CacheBase, p.ConfigPath); err != nil {
		return fmt.Errorf("mail.folder: %w", err)
	}
	return nil
}

// checkDBOverlap refuses a folder that overlaps a folder named with
// db.folder: the sync writes the generated description there, outside every
// workspace, and removes the files it recorded. It also refuses a db.folder
// that overlaps the mail folder.
func checkDBOverlap(cfg config.Config, root string, p Places) error {
	if cfg.DB.Folder == "" {
		return nil
	}
	if err := CheckDBFolder(cfg.DB.Folder, []string{root}, p.CacheBase, p.ConfigPath, p.StateDir); err != nil {
		return fmt.Errorf("db.folder: %w", err)
	}
	// The mail folder and db.folder are checked against each other
	// wherever either is: a file edited by hand is found here as well.
	if err := CheckMailAndDBFolders(ConfiguredMailFolder(cfg, p.DataBase), cfg.DB.Folder); err != nil {
		return fmt.Errorf("db.folder: %w", err)
	}
	return nil
}

// RemoveWorkspace removes the workspace named name and returns it. Removing
// the active workspace makes the first remaining one active; removing the
// last leaves an empty list. Nothing on disk is deleted.
func RemoveWorkspace(cfg config.Config, name string) (config.Config, config.Workspace, error) {
	cfg = begin(cfg)
	i := cfg.FindWorkspace(name)
	if i < 0 {
		return config.Config{}, config.Workspace{}, &config.UnknownWorkspaceError{Name: name}
	}
	removed := cfg.Workspaces[i]
	cfg.Workspaces = append(cfg.Workspaces[:i], cfg.Workspaces[i+1:]...)
	if strings.EqualFold(cfg.Active, removed.Name) {
		cfg.Active = "" // Normalize makes the first remaining one active
	}
	cfg, err := finish(cfg)
	return cfg, removed, err
}

// RenameWorkspace renames the workspace named old to newName. The new name is
// compared with the other workspaces first, ignoring case, so a rename that
// only changes case is allowed. The active name follows a rename of the
// active workspace; the folder, and so the index, stay.
func RenameWorkspace(cfg config.Config, old, newName string) (config.Config, error) {
	cfg = begin(cfg)
	i := cfg.FindWorkspace(old)
	if i < 0 {
		return config.Config{}, &config.UnknownWorkspaceError{Name: old}
	}
	for j, w := range cfg.Workspaces {
		if j != i && strings.EqualFold(w.Name, newName) {
			return config.Config{}, fmt.Errorf("a workspace named %s exists already; names are compared ignoring case", w.Name)
		}
	}
	if err := config.CheckWorkspaceName(newName); err != nil {
		return config.Config{}, err
	}
	wasActive := strings.EqualFold(cfg.Active, cfg.Workspaces[i].Name)
	cfg.Workspaces[i].Name = newName
	if wasActive {
		cfg.Active = newName
	}
	return finish(cfg)
}

// UseWorkspace makes the workspace named name active. Its folder must be
// usable now, so the next start does not open a folder that is not there.
func UseWorkspace(cfg config.Config, name string, p Places) (config.Config, error) {
	cfg = begin(cfg)
	i := cfg.FindWorkspace(name)
	if i < 0 {
		return config.Config{}, &config.UnknownWorkspaceError{Name: name}
	}
	if _, err := CheckFolder(cfg.Workspaces[i].Folder, p.CacheBase, p.ConfigPath, p.StateDir); err != nil {
		return config.Config{}, fmt.Errorf("the workspace %s cannot be used: %w", cfg.Workspaces[i].Name, err)
	}
	cfg.Active = cfg.Workspaces[i].Name
	return finish(cfg)
}
