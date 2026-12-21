package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"idxr/internal/safetext"
)

// Workspace is one named corpus: a name a person chooses and the folder it
// stands for. The index stays keyed by the folder, so a workspace is only a
// label; renaming or removing one changes nothing on disk.
//
// Search and OCR are the settings the workspace sets for itself, over the
// global ones. They are nil when it sets none, and are set by editing the
// file only. Effective applies them.
type Workspace struct {
	Name   string          `json:"name"`
	Folder string          `json:"folder"`
	Search *SearchOverride `json:"search,omitempty"`
	OCR    *OCROverride    `json:"ocr,omitempty"`
}

// DefaultWorkspace is the name of the workspace a version 1 file's folder
// becomes, and of the first workspace that setup or config set creates.
const DefaultWorkspace = "default"

// MaxWorkspaceName is the longest workspace name, in characters.
const MaxWorkspaceName = 64

// maxFolderBytes bounds a workspace folder. Paths longer than this are not
// usable on the systems idxr runs on, and the value is shown on screen.
const maxFolderBytes = 4096

// workspaceName is the name rule: ASCII letters, digits, dot, underscore, and
// hyphen, starting with a letter or digit. The narrow set keeps a name safe
// to show on a terminal and to type on a command line without quoting.
var workspaceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// CheckWorkspaceName refuses a name that breaks the name rule. The message
// quotes a shortened, escaped form of the name, because it can come from a
// command line or a hand-edited file.
func CheckWorkspaceName(name string) error {
	if workspaceName.MatchString(name) {
		return nil
	}
	return fmt.Errorf("workspace name %s is not 1 to %d characters of letters, digits, '.', '_', or '-' starting with a letter or digit",
		quoteShort(name), MaxWorkspaceName)
}

// CheckWorkspaceFolder refuses a folder that cannot be stored for a
// workspace: one that is empty, too long, or not absolute. A folder name may
// hold any character the file system allows, control characters included, so
// every place that shows a folder cleans it first. A "~" is not expanded here; the configuration holds absolute
// paths only. It returns the cleaned path. The folder is not looked at on
// disk: a drive that is away is still a valid configuration.
func CheckWorkspaceFolder(folder string) (string, error) {
	if strings.TrimSpace(folder) == "" {
		return "", errors.New("the folder is empty")
	}
	if len(folder) > maxFolderBytes {
		return "", fmt.Errorf("the folder is longer than %d bytes", maxFolderBytes)
	}
	if !filepath.IsAbs(folder) {
		return "", fmt.Errorf("the folder %s is not an absolute path", quoteFolder(folder))
	}
	return filepath.Clean(folder), nil
}

// quoteShort is s shortened and quoted with Go escapes, safe to put in a
// message that a terminal shows.
func quoteShort(s string) string {
	return strconv.Quote(safetext.Truncate(s, 80))
}

// quoteFolder is a folder quoted with Go escapes. It is kept long enough to
// name a real path in full; the bound only stops a value of any length.
func quoteFolder(s string) string {
	return strconv.Quote(safetext.Truncate(s, 512))
}

// UnknownWorkspaceError reports a workspace name, from --workspace,
// IDXR_WORKSPACE, or a command, that the configuration does not hold.
type UnknownWorkspaceError struct {
	Name string
}

func (e *UnknownWorkspaceError) Error() string {
	return "there is no workspace named " + quoteShort(e.Name)
}

// FindWorkspace returns the index of the workspace named name, ignoring
// case, or -1.
func (c Config) FindWorkspace(name string) int {
	for i, w := range c.Workspaces {
		if strings.EqualFold(w.Name, name) {
			return i
		}
	}
	return -1
}

// ActiveWorkspace is the workspace the file names as active, or nil when the
// list is empty. It is meaningful after Normalize.
func (c Config) ActiveWorkspace() *Workspace {
	if i := c.FindWorkspace(c.Active); i >= 0 {
		return &c.Workspaces[i]
	}
	return nil
}

// SelectedWorkspace is the workspace this run uses: the selected one when a
// run named one, else the active one. It is nil when the list is empty.
func (c Config) SelectedWorkspace() *Workspace {
	if c.Selected != "" {
		if i := c.FindWorkspace(c.Selected); i >= 0 {
			return &c.Workspaces[i]
		}
		return nil
	}
	return c.ActiveWorkspace()
}

// normalizeWorkspaces checks the list and the names that point into it. It
// fills Folder, when it is empty, from the selected or the active workspace.
func (c *Config) normalizeWorkspaces() error {
	if c.Workspaces == nil {
		c.Workspaces = []Workspace{}
	}
	names := make(map[string]string, len(c.Workspaces))
	folders := make(map[string]string, len(c.Workspaces))
	for i := range c.Workspaces {
		w := &c.Workspaces[i]
		if err := CheckWorkspaceName(w.Name); err != nil {
			return fmt.Errorf("workspaces: %w", err)
		}
		folded := strings.ToLower(w.Name)
		if other, ok := names[folded]; ok {
			return fmt.Errorf("workspaces: the names %s and %s differ only in case; a name may be used once", quoteShort(other), quoteShort(w.Name))
		}
		names[folded] = w.Name
		folder, err := CheckWorkspaceFolder(w.Folder)
		if err != nil {
			return fmt.Errorf("workspaces: workspace %s: %w", w.Name, err)
		}
		w.Folder = folder
		if other, ok := folders[folder]; ok {
			return fmt.Errorf("workspaces: the workspaces %s and %s both name the folder %s; a folder may be used once",
				other, w.Name, quoteFolder(folder))
		}
		folders[folder] = w.Name
		if err := w.normalizeOverrides(); err != nil {
			return fmt.Errorf("workspaces: workspace %s: %w", w.Name, err)
		}
	}
	// The active name keeps the stored spelling. A name the list does not
	// hold is read as the first workspace.
	switch i := c.FindWorkspace(c.Active); {
	case i >= 0:
		c.Active = c.Workspaces[i].Name
	case len(c.Workspaces) > 0:
		c.Active = c.Workspaces[0].Name
	default:
		c.Active = ""
	}
	if c.Selected != "" {
		i := c.FindWorkspace(c.Selected)
		if i < 0 {
			return &UnknownWorkspaceError{Name: c.Selected}
		}
		c.Selected = c.Workspaces[i].Name
	}
	if c.Folder == "" {
		if w := c.SelectedWorkspace(); w != nil {
			c.Folder = w.Folder
		}
	}
	return nil
}

// migrate1to2 turns the single folder of a version 1 file into a list of
// workspaces. A folder becomes one workspace named "default" that is active,
// unless the file already holds a non-empty list, which is kept. A folder
// that is null or empty means no workspace. The top-level folder key is
// removed either way.
func migrate1to2(raw map[string]any) error {
	value, had := raw["folder"]
	delete(raw, "folder")
	if !had || value == nil {
		return nil
	}
	folder, ok := value.(string)
	if !ok {
		text, _ := json.Marshal(value)
		return fmt.Errorf("folder %s is not a text value", quoteShort(string(text)))
	}
	if strings.TrimSpace(folder) == "" {
		return nil
	}
	if list, ok := raw["workspaces"].([]any); ok && len(list) > 0 {
		return nil
	}
	// A version 1 file could name the folder from the home directory, or
	// relative to where the command ran; the configuration now holds absolute
	// paths, so both are resolved once here.
	expanded, err := ExpandHome(folder)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(expanded) {
		if expanded, err = filepath.Abs(expanded); err != nil {
			return err
		}
	}
	raw["workspaces"] = []any{map[string]any{"name": DefaultWorkspace, "folder": expanded}}
	raw["active"] = DefaultWorkspace
	return nil
}

// Select makes the workspace named name the one this run uses: Selected and
// Folder become its name and folder. Active is not changed. A name the list
// does not hold is an *UnknownWorkspaceError. The search and OCR settings are
// left as they are; Effective lays the selected workspace's overrides over
// them.
func (c *Config) Select(name string) error {
	i := c.FindWorkspace(name)
	if i < 0 {
		return &UnknownWorkspaceError{Name: name}
	}
	c.Selected = c.Workspaces[i].Name
	c.Folder = c.Workspaces[i].Folder
	return nil
}
