package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode"
	"unicode/utf8"

	"idxr/internal/index"
)

// TokenFileName is the token file under the state directory.
const TokenFileName = "api.token"

// tokenBytes is the number of random bytes a new token is made of, and
// maxTokenBytes the longest token a file may hold.
const (
	tokenBytes    = 32
	maxTokenBytes = 4096
)

// Inside reports whether a path lies inside the folder of a configured
// workspace, and names the folder and the workspace. api.Service has one.
type Inside func(path string) (root, workspace string, inside bool)

// ResolveTokenPath turns the token file a person named into the path that
// is checked and used: absolute, with symbolic links resolved in its
// directory, so the path that is checked is the path that is written. The
// last name is not resolved: a link there is never read or written through.
func ResolveTokenPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("no token file is named, and this machine has no user state directory to keep one in; give --token-file")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("the token file %s cannot be used: %w", path, err)
	}
	if parent := filepath.Dir(abs); parent != abs {
		return filepath.Join(index.ResolveExisting(parent), filepath.Base(abs)), nil
	}
	return abs, nil
}

// LoadToken returns the token in the file at path, which ResolveTokenPath
// returned, creating the file when it is missing. created says it did.
//
// A path inside the folder of a configured workspace is refused before
// anything is created: idxr writes nothing inside a folder it indexes, and a
// token there would be indexed with the notes.
//
// A missing file is created with 32 random bytes, written as base64url
// without padding and without a newline, mode 0600, in a directory created
// mode 0700. An existing file is never replaced or rewritten: it must be a
// regular file, not a link, that no one but its owner can read or write,
// and it must hold one token: at least one character, none of them white
// space or a control character. Anything else is refused.
//
// No error names the token: an error names the path and what is wrong.
func LoadToken(path string, inside Inside) (token string, created bool, err error) {
	if inside != nil {
		if root, workspace, in := inside(path); in {
			return "", false, fmt.Errorf("the token file %s is inside the folder %s of the workspace %s, and idxr writes nothing inside an indexed folder; "+
				"name a file outside it with --token-file", path, root, workspace)
		}
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		token, err := createToken(path)
		if errors.Is(err, fs.ErrExist) {
			// Another start made it meanwhile. It is read like any other.
			token, err := readToken(path)
			return token, false, err
		}
		return token, err == nil, err
	case err != nil:
		return "", false, fmt.Errorf("the token file %s cannot be used: %w", path, err)
	case !info.Mode().IsRegular():
		return "", false, fmt.Errorf("the token file %s is not a regular file", path)
	}
	token, err = readToken(path)
	return token, false, err
}

// newToken is a new token: 32 random bytes as base64url without padding.
func newToken() (string, error) {
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// createToken makes the token file. The file is created exclusively, so a
// name that appeared meanwhile, a link included, is not written through.
func createToken(path string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", fmt.Errorf("a token could not be made: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("the directory of the token file %s could not be created: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", fs.ErrExist
		}
		return "", fmt.Errorf("the token file %s could not be created: %w", path, err)
	}
	fail := func(err error) (string, error) {
		f.Close()
		os.Remove(path)
		return "", fmt.Errorf("the token file %s could not be written: %w", path, err)
	}
	// The mode asked for is cut by the umask but never widened; it is said
	// again in case the file system ignored it.
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if _, err := io.WriteString(f, token); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", fmt.Errorf("the token file %s could not be written: %w", path, err)
	}
	return token, nil
}

// readToken reads the token of an existing file and checks the file and
// what it holds. The file that is checked is the one that is read: it is
// opened without following a link, and looked at through the open file.
func readToken(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow|nonBlock, 0)
	if err != nil {
		return "", fmt.Errorf("the token file %s cannot be read: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	switch {
	case err != nil:
		return "", fmt.Errorf("the token file %s cannot be read: %w", path, err)
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("the token file %s is not a regular file", path)
	case !private(info):
		return "", fmt.Errorf("the token file %s can be read or written by others (mode %04o); "+
			"make it private with chmod 600, or delete it and start again to make a new token", path, info.Mode().Perm())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTokenBytes+1))
	if err != nil {
		return "", fmt.Errorf("the token file %s cannot be read: %w", path, err)
	}
	if problem := tokenProblem(data); problem != "" {
		return "", fmt.Errorf("the token file %s %s; delete it and start again to make a new token", path, problem)
	}
	return string(data), nil
}

// tokenProblem is what is wrong with the content of a token file, or "".
// It completes the sentence "the token file PATH ...". The content is never
// part of it.
func tokenProblem(data []byte) string {
	switch {
	case len(data) == 0:
		return "is empty"
	case len(data) > maxTokenBytes:
		return fmt.Sprintf("holds more than %d bytes, which is not a token", maxTokenBytes)
	case !utf8.Valid(data):
		return "does not hold text"
	}
	for _, r := range string(data) {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "holds white space or a control character, such as a newline at its end"
		}
	}
	return ""
}
