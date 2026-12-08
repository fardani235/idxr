package export

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// ErrExists is returned by Write when the destination exists and overriding
// was not requested. It matches fs.ErrExist.
var ErrExists error = existsError{}

type existsError struct{}

func (existsError) Error() string        { return "the file exists" }
func (existsError) Is(target error) bool { return target == fs.ErrExist }

// ErrInsideFolder is returned by WriteOutside when the destination directory
// is the folder, or lies inside it.
var ErrInsideFolder = errors.New("the destination is inside the indexed folder, and idxr writes nothing there")

// Write puts data in the file at path, atomically and readable only by the
// user: it writes a temporary file with mode 0600 in the destination
// directory and renames it into place. A missing destination directory is
// created with mode 0700.
//
// Without force an existing destination is refused with ErrExists. The name
// is reserved with an exclusive create first, so two writers cannot both
// find it free, and neither a file nor a symbolic link that is already there
// is ever followed or replaced. With force one rename replaces what is
// there; a symbolic link is replaced, not followed. A destination that is a
// directory, a device, or anything else that is not a file is refused.
//
// Write does not know the indexed folder; WriteOutside does.
func Write(path string, data []byte, force bool) error {
	return WriteOutside(path, data, force, "")
}

// WriteOutside is Write for a destination that must not be inside folder,
// the indexed folder, because idxr writes nothing there. An empty folder
// means there is none to keep out of.
//
// The rule is held against the directory itself and not against its name.
// The directory is opened once, starting from the deepest part of the path
// that exists; each directory that has to be created is created inside one
// already opened and checked; and the file is created, written, and renamed
// through the opened directory. A name on the way that is swapped for a
// symbolic link into the folder while this runs therefore leads nowhere:
// either the opened directory is outside the folder, and the file lands in
// it, or it is inside, and the call fails with ErrInsideFolder before
// anything is created.
func WriteOutside(path string, data []byte, force bool, folder string) (err error) {
	if path == "" {
		return errors.New("no file to write to")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	base := filepath.Base(abs)
	if base == "." || base == ".." || base == string(filepath.Separator) || filepath.Dir(abs) == abs {
		return fmt.Errorf("%s is not a file name", path)
	}
	dir, err := openDir(filepath.Dir(abs), folder)
	if err != nil {
		return err
	}
	defer dir.Close()

	switch info, err := dir.Lstat(base); {
	case err != nil:
	case info.IsDir():
		return fmt.Errorf("%s is a directory", path)
	case !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0:
		return fmt.Errorf("%s is not a regular file", path)
	}

	reserved := false
	if !force {
		f, err := dir.OpenFile(base, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			return ErrExists
		}
		if err != nil {
			return err
		}
		f.Close()
		reserved = true
	}

	var tmpName string
	var tmp *os.File
	for try := 0; ; try++ {
		var nonce [8]byte
		if _, err = rand.Read(nonce[:]); err != nil {
			break
		}
		tmpName = ".idxr-export-" + hex.EncodeToString(nonce[:]) + ".tmp"
		tmp, err = dir.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil || !errors.Is(err, fs.ErrExist) || try == 8 {
			break
		}
	}
	if err != nil {
		if reserved {
			dir.Remove(base)
		}
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			dir.Remove(tmpName)
			if reserved {
				// The empty reservation is this call's own file.
				dir.Remove(base)
			}
		}
	}()
	// The mode asked for is cut by the umask but never widened; say it
	// again in case the file system ignored it.
	if err = tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return dir.Rename(tmpName, base)
}

// openDir opens the directory at the absolute path dir, creating what is
// missing of it with mode 0700, and checks every directory it opens against
// folder.
func openDir(dir, folder string) (*os.Root, error) {
	// The deepest part of the path that exists.
	existing, missing := dir, []string(nil)
	for {
		info, err := os.Stat(existing)
		if err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("%s is not a directory", existing)
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return nil, err
		}
		missing = append([]string{filepath.Base(existing)}, missing...)
		existing = parent
	}
	root, err := os.OpenRoot(existing)
	if err != nil {
		return nil, err
	}
	check := func(r *os.Root) error {
		if folder == "" {
			return nil
		}
		inside, err := insideFolder(r, folder)
		if err != nil {
			return fmt.Errorf("%s cannot be checked against the indexed folder: %w", r.Name(), err)
		}
		if inside {
			return ErrInsideFolder
		}
		return nil
	}
	if err := check(root); err != nil {
		root.Close()
		return nil, err
	}
	for _, name := range missing {
		// Made inside a directory that is open and outside the folder. A
		// name that appeared meanwhile is opened as it is and checked; a
		// link that leaves the opened directory is refused by the root.
		if err := root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			root.Close()
			return nil, err
		}
		sub, err := root.OpenRoot(name)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = sub
		if err := check(root); err != nil {
			root.Close()
			return nil, err
		}
	}
	return root, nil
}

// maxNames bounds the search for a free file name.
const maxNames = 1000

// WriteNew writes data to a new file <prefix>-YYYYMMDD-HHMMSS.md under dir,
// named for the local time now, and returns its path. It never replaces a
// file: a name that is taken gets a numeric suffix, so two writes in one
// second are two files. folder is the indexed folder the file must be
// outside of, as for WriteOutside.
func WriteNew(dir, prefix string, now time.Time, data []byte, folder string) (string, error) {
	if dir == "" {
		return "", errors.New("no directory to write to")
	}
	stamp := now.Format("20060102-150405")
	for i := 1; i <= maxNames; i++ {
		name := prefix + "-" + stamp + ".md"
		if i > 1 {
			name = fmt.Sprintf("%s-%s-%d.md", prefix, stamp, i)
		}
		path := filepath.Join(dir, name)
		err := WriteOutside(path, data, false, folder)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free file name under %s", dir)
}
