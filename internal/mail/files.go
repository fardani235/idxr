package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
)

// The generated layout, as the sync walks it to clean and reset.
var (
	yearDir  = regexp.MustCompile(`^[0-9]{4}$`)
	monthDir = regexp.MustCompile(`^[0-9]{2}$`)
)

// tempPrefix starts the name of a directory a message is rendered into
// before it is renamed into place. It is hidden, so the indexer skips it.
const tempPrefix = ".tmp-"

// folder is the mail folder. Every file operation goes through root, so a
// symbolic link inside the folder cannot send a write or a removal outside
// it, and a stored path is checked before it is used.
type folder struct {
	root *os.Root
}

func openFolder(dir string) (*folder, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &folder{root: root}, nil
}

func (f *folder) Close() error { return f.root.Close() }

// write renders a message into a hidden temporary directory beside its final
// place and renames it there, so the indexer never sees a half-written
// message. An older copy at the final place is replaced.
func (f *folder) write(r rendered) error {
	if !ValidMessageDir(r.dir) {
		return fmt.Errorf("refusing to write the message directory %q", r.dir)
	}
	parent := path.Dir(r.dir)
	if err := f.root.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := path.Join(parent, tempPrefix+path.Base(r.dir)+"-"+hex.EncodeToString(rnd[:]))
	if err := f.root.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	fail := func(err error) error {
		f.root.RemoveAll(tmp)
		return err
	}
	if err := f.writeFile(path.Join(tmp, MessageFile), []byte(r.markdown)); err != nil {
		return fail(err)
	}
	for _, p := range r.pdfs {
		if err := f.writeFile(path.Join(tmp, p.name), p.data); err != nil {
			return fail(err)
		}
	}
	if err := f.root.RemoveAll(r.dir); err != nil {
		return fail(err)
	}
	if err := f.root.Rename(tmp, r.dir); err != nil {
		return fail(err)
	}
	return nil
}

// messageStat is the size and modification time of a message's Markdown
// file. A missing or unusable file is reported, so the sync writes it again.
func (f *folder) messageStat(dir string) (size, mtimeNS int64, err error) {
	info, err := f.root.Stat(path.Join(dir, MessageFile))
	if err != nil {
		return 0, 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, 0, fmt.Errorf("%s is not a regular file", path.Join(dir, MessageFile))
	}
	return info.Size(), info.ModTime().UnixNano(), nil
}

func (f *folder) writeFile(name string, data []byte) error {
	file, err := f.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

// remove deletes a message's directory, then its month and year directories
// when they are left empty. A path that is not one this package generates is
// refused, so a state database edited by hand cannot remove anything else.
func (f *folder) remove(dir string) error {
	if !ValidMessageDir(dir) {
		return fmt.Errorf("refusing to remove %q: it is not a generated message directory", dir)
	}
	if err := f.root.RemoveAll(dir); err != nil {
		return err
	}
	month := path.Dir(dir)
	if f.root.Remove(month) == nil {
		f.root.Remove(path.Dir(month))
	}
	return nil
}

// generated lists the message directories in the folder, and the
// temporary directories the sync makes beside them. Anything else, whoever
// put it there, is not listed. A symbolic link is never listed or followed.
func (f *folder) generated() (messages, temps []string, err error) {
	fsys := f.root.FS()
	years, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, nil, err
	}
	for _, y := range years {
		if !y.IsDir() || !yearDir.MatchString(y.Name()) {
			continue
		}
		months, err := fs.ReadDir(fsys, y.Name())
		if err != nil {
			return nil, nil, err
		}
		for _, m := range months {
			if !m.IsDir() || !monthDir.MatchString(m.Name()) {
				continue
			}
			dir := path.Join(y.Name(), m.Name())
			entries, err := fs.ReadDir(fsys, dir)
			if err != nil {
				return nil, nil, err
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				p := path.Join(dir, e.Name())
				switch {
				case strings.HasPrefix(e.Name(), tempPrefix):
					temps = append(temps, p)
				case ValidMessageDir(p):
					messages = append(messages, p)
				}
			}
		}
	}
	return messages, temps, nil
}

// cleanTemps removes the temporary directories an interrupted run left.
func (f *folder) cleanTemps() (int, error) {
	_, temps, err := f.generated()
	if err != nil {
		return 0, err
	}
	for _, t := range temps {
		if err := f.root.RemoveAll(t); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
	}
	return len(temps), nil
}

// clear removes every generated message directory, for a mailbox that was
// renumbered or a state that was lost.
func (f *folder) clear() (int, error) {
	messages, temps, err := f.generated()
	if err != nil {
		return 0, err
	}
	for _, t := range temps {
		f.root.RemoveAll(t)
	}
	for _, m := range messages {
		if err := f.remove(m); err != nil {
			return 0, err
		}
	}
	return len(messages), nil
}
