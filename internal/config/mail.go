package config

import (
	"errors"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Mail is the mail account and the folder its messages are written to. The
// app password is not a setting: it is kept in the keyring, or given in
// MailPasswordEnv on each run.
type Mail struct {
	// Address is the account, one bare address such as name@example.com.
	Address string `json:"address"`
	// Folder is the absolute folder the messages are written to. Empty means
	// the default, DefaultMailFolder.
	Folder string `json:"folder"`
}

// MailPasswordEnv is the variable the app password is read from when there is
// no terminal to ask in or no keyring to keep it.
const MailPasswordEnv = "IDXR_MAIL_PASSWORD"

// maxAddressBytes is the longest address RFC 5321 allows in a path.
const maxAddressBytes = 254

// bareAddress is the address form idxr accepts: a local part of the
// characters real accounts use, and a domain of letters, digits, and hyphens
// in at least two labels. It is narrower than RFC 5322 on purpose: the
// address becomes a folder name and a keyring account name, so it may hold
// no separator, quote, space, or control character.
var bareAddress = regexp.MustCompile(
	`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$`)

// CheckAddress rejects anything that is not one bare address.
func CheckAddress(s string) error {
	if len(s) > maxAddressBytes {
		return fmt.Errorf("the address is longer than %d bytes", maxAddressBytes)
	}
	if err := checkName(s); err != nil {
		return err
	}
	if bareAddress.MatchString(s) && !strings.Contains(s, "..") &&
		!strings.HasPrefix(s, ".") && !strings.Contains(s, ".@") {
		return nil
	}
	if a, err := mail.ParseAddress(s); err == nil && (a.Name != "" || a.Address != s) {
		return errors.New("give one bare address, such as name@example.com, without a display name or angle brackets")
	}
	return errors.New("is not one bare address such as name@example.com")
}

// MailAccount is the keyring account that holds the app password of address.
func MailAccount(address string) string {
	return "mail:" + strings.ToLower(address)
}

// normalize checks the mail settings and makes a named folder absolute. A
// "~" at the start of the folder is the home directory.
func (m *Mail) normalize() error {
	m.Address = strings.TrimSpace(m.Address)
	m.Folder = strings.TrimSpace(m.Folder)
	if m.Address != "" {
		if err := CheckAddress(m.Address); err != nil {
			return fmt.Errorf("mail.address %s", sentenceTail(err))
		}
	}
	if m.Folder == "" {
		return nil
	}
	if err := checkName(m.Folder); err != nil {
		return fmt.Errorf("mail.folder: %w", err)
	}
	folder, err := ExpandHome(m.Folder)
	if err != nil {
		return fmt.Errorf("mail.folder: %w", err)
	}
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("mail.folder %q is not an absolute path; give the full path, or start it with ~/", m.Folder)
	}
	m.Folder = filepath.Clean(folder)
	return nil
}

// sentenceTail turns a check error into the end of a sentence that starts
// with the key: "is not ..." reads on, anything else follows a colon.
func sentenceTail(err error) string {
	if text := err.Error(); strings.HasPrefix(text, "is ") {
		return text
	}
	return ": " + err.Error()
}

// ExpandHome replaces a leading "~" or "~/" with the home directory.
func ExpandHome(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") && !(runtime.GOOS == "windows" && strings.HasPrefix(p, `~\`)) {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory to expand ~: %w", err)
	}
	return filepath.Join(home, p[1:]), nil
}

// DataDir is the user data directory idxr keeps its mail under: on Linux and
// the BSDs $XDG_DATA_HOME, or ~/.local/share when that is unset or not
// absolute; on macOS ~/Library/Application Support; on Windows the user
// configuration directory, %AppData%.
func DataDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("no user data directory: %w", err)
		}
		return dir, nil
	case "darwin", "ios":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("no user data directory: %w", err)
		}
		return filepath.Join(home, "Library", "Application Support"), nil
	}
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" && filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no user data directory: %w", err)
	}
	return filepath.Join(home, ".local", "share"), nil
}

// DefaultMailFolder is the folder an address's mail goes to when none is
// named: idxr/mail/<address> under dataBase, or under DataDir when dataBase
// is empty. The address is lower-cased, so one account has one folder
// whatever case it was typed in.
func DefaultMailFolder(address, dataBase string) (string, error) {
	if err := CheckAddress(address); err != nil {
		return "", fmt.Errorf("mail.address %s", sentenceTail(err))
	}
	if dataBase == "" {
		dir, err := DataDir()
		if err != nil {
			return "", err
		}
		dataBase = dir
	}
	return filepath.Join(dataBase, "idxr", "mail", strings.ToLower(address)), nil
}

// MailFolder is the folder the configured account's mail goes to, and whether
// it is the default. It needs an address when no folder is named.
func (c Config) MailFolder(dataBase string) (folder string, isDefault bool, err error) {
	if c.Mail.Folder != "" {
		return c.Mail.Folder, false, nil
	}
	if c.Mail.Address == "" {
		return "", true, errors.New("no mail address is set")
	}
	folder, err = DefaultMailFolder(c.Mail.Address, dataBase)
	return folder, true, err
}

// StateDir is the directory idxr keeps the files a person asked the terminal
// for: a citation that could not go to a clipboard, and an exported answer.
// It is $XDG_STATE_HOME/idxr when that variable is set and absolute; a
// relative value is ignored. Otherwise it is ~/Library/Application
// Support/idxr on macOS, the user configuration directory under idxr on
// Windows, and ~/.local/state/idxr everywhere else.
func StateDir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "idxr"), nil
	}
	switch runtime.GOOS {
	case "windows":
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("no user state directory: %w", err)
		}
		return filepath.Join(dir, "idxr"), nil
	case "darwin", "ios":
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("no user state directory: %v", err)
		}
		return filepath.Join(home, "Library", "Application Support", "idxr"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("no user state directory: %v", err)
	}
	return filepath.Join(home, ".local", "state", "idxr"), nil
}
