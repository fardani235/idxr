package pgsource

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// locate finds the managed folder parent/name without following a link.
// exists is false when there is none and create is false. An entry of that
// name that is not a real folder is a *FolderError. createParent lets a
// creating run make the parent as well, which is so for db.folder: a folder
// the user named may be new down to its last element.
func locate(parent, name string, create, createParent bool) (dir string, exists bool, err error) {
	dir = filepath.Join(parent, name)
	if name == "" || name == "." || name == ".." || name != filepath.Base(name) {
		return "", false, fmt.Errorf("%s is not a folder name", name)
	}
	if create && createParent {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", false, fmt.Errorf("create %s: %w", parent, err)
		}
	}
	ws, err := os.OpenRoot(parent)
	if errors.Is(err, fs.ErrNotExist) && !create {
		return dir, false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer ws.Close()
	info, err := ws.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return dir, false, nil
		}
		if err := ws.Mkdir(name, 0o700); err != nil {
			return "", false, fmt.Errorf("create %s: %w", dir, err)
		}
		info, err = ws.Lstat(name)
	}
	if err != nil {
		return "", false, err
	}
	if !info.IsDir() {
		// A link is refused as well: the files are written to a real folder,
		// wherever a link points.
		return "", false, &FolderError{Path: dir}
	}
	return dir, true, nil
}

// folder is the managed folder. Every file operation goes through root, so
// a symbolic link inside the folder cannot send a write or a removal
// outside it; a generated directory is opened and compared with its entry
// before it is used, so a link among them is refused; and a recorded path
// is checked before it is used.
type folder struct {
	root *os.Root
	path string // parent/name, for messages and the comparison in still

	// leafDir and leaf are the directory opened last. Objects are handled
	// in the order of their paths, so one open directory serves a run of
	// them.
	leafDir string
	leaf    *os.Root

	// truncated says the last list stopped at maxFolderEntries.
	truncated bool
}

// openFolder opens the managed folder parent/name. It is opened through
// the parent and then compared with the entry of that name, so a link put
// there after locate looked is not written through.
func openFolder(parent, name string) (*folder, error) {
	ws, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	full := filepath.Join(parent, name)
	sub, err := openReal(ws, name, full, false)
	if err != nil {
		return nil, err
	}
	return &folder{root: sub, path: full}, nil
}

// openReal opens the directory name inside parent when it is a real
// directory, making it first when create is set. shown is its path for a
// message. A link, a file, or an entry that was replaced between the look
// and the open is a *FolderError.
func openReal(parent *os.Root, name, shown string, create bool) (*os.Root, error) {
	entry, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && create {
		if err := parent.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		entry, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !entry.IsDir() {
		return nil, &FolderError{Path: shown}
	}
	sub, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := sub.Stat(".")
	if err == nil && !os.SameFile(entry, opened) {
		err = &FolderError{Path: shown}
	}
	if err != nil {
		sub.Close()
		return nil, err
	}
	return sub, nil
}

func (f *folder) Close() error {
	f.closeLeaf()
	return f.root.Close()
}

func (f *folder) closeLeaf() {
	if f.leaf != nil {
		f.leaf.Close()
		f.leaf, f.leafDir = nil, ""
	}
}

// still reports whether the managed folder's entry is still the real
// folder that was opened.
func (f *folder) still() error {
	entry, err := os.Lstat(f.path)
	if err != nil {
		return err
	}
	opened, err := f.root.Stat(".")
	if err != nil {
		return err
	}
	if !entry.IsDir() || !os.SameFile(entry, opened) {
		return &FolderError{Path: f.path}
	}
	return nil
}

// dir opens the directory of a generated path, one real directory at a
// time, and returns it with the file's name in it. With create the
// directories are made, mode 0700. The directory stays open until another
// is asked for.
func (f *folder) dir(file string, create bool) (*os.Root, string, error) {
	dirPath, base := path.Split(file)
	dirPath = strings.TrimSuffix(dirPath, "/")
	if dirPath == "" || base == "" {
		return nil, "", fmt.Errorf("%q is not an object file path", file)
	}
	if f.leaf != nil && f.leafDir == dirPath {
		// The directory is looked at again: it is held open, but its entry
		// may have been replaced since.
		if err := f.sameLeaf(dirPath); err == nil {
			return f.leaf, base, nil
		}
		f.closeLeaf()
	}
	f.closeLeaf()
	cur := f.root
	shown := f.path
	for _, part := range strings.Split(dirPath, "/") {
		shown = filepath.Join(shown, part)
		next, err := openReal(cur, part, shown, create)
		if cur != f.root {
			cur.Close()
		}
		if err != nil {
			return nil, "", err
		}
		cur = next
	}
	f.leaf, f.leafDir = cur, dirPath
	return cur, base, nil
}

// sameLeaf reports whether the open directory is still the entry at its
// path, with no link on the way.
func (f *folder) sameLeaf(dirPath string) error {
	walked := ""
	for _, part := range strings.Split(dirPath, "/") {
		walked = path.Join(walked, part)
		entry, err := f.root.Lstat(walked)
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return &FolderError{Path: filepath.Join(f.path, filepath.FromSlash(walked))}
		}
	}
	entry, err := f.root.Lstat(dirPath)
	if err != nil {
		return err
	}
	opened, err := f.leaf.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(entry, opened) {
		return &FolderError{Path: filepath.Join(f.path, filepath.FromSlash(dirPath))}
	}
	return nil
}

// blocked is the reason the directory of a path cannot be used: a part of
// it is not a real directory, or cannot be looked at. A directory that is
// not there yet blocks nothing.
func (f *folder) blocked(file string) error {
	_, _, err := f.dir(file, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// present reports whether anything has the path. A directory on the way
// that is missing means nothing has; one that is not a real directory
// counts as present, so the caller looks closer and fails.
func (f *folder) present(file string) bool {
	dir, base, err := f.dir(file, false)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	_, err = dir.Lstat(base)
	return err == nil
}

// read reads an object file of at most maxFileBytes. It does not follow a
// link and does not wait on a file that is not a regular one.
func (f *folder) read(file string) ([]byte, error) {
	dir, base, err := f.dir(file, false)
	if err != nil {
		return nil, err
	}
	info, err := dir.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFileBytes {
		return nil, fmt.Errorf("%s is not an object file", file)
	}
	opened, err := dir.OpenFile(base, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, err
	}
	defer opened.Close()
	if info, err := opened.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not an object file", file)
	}
	data, err := io.ReadAll(io.LimitReader(opened, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("%s is not an object file", file)
	}
	return data, nil
}

// write puts data at the path through a hidden temporary file that is
// renamed into place, so the indexer never sees half an object. The path
// must be a generated one for the kind.
func (f *folder) write(file, kind string, data []byte) error {
	if !validPath(file, kind) {
		return fmt.Errorf("refusing to write %q: it is not an object file path", file)
	}
	dir, base, err := f.dir(file, true)
	if err != nil {
		return err
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	tmp := tempPrefix + hex.EncodeToString(rnd[:])
	out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		out.Close()
		dir.Remove(tmp)
		return err
	}
	if _, err := out.Write(data); err != nil {
		return fail(err)
	}
	// The mode is set again: a umask can only narrow it, and the file is
	// 0600 whatever the process inherited.
	if err := out.Chmod(0o600); err != nil {
		return fail(err)
	}
	if err := out.Sync(); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		dir.Remove(tmp)
		return err
	}
	if err := dir.Rename(tmp, base); err != nil {
		dir.Remove(tmp)
		return err
	}
	return nil
}

// remove deletes an object file, and then the directories it was in when
// they are left empty. A path that is not a generated one for the kind is
// refused, so a state database edited by hand cannot remove anything else.
// A file that is already gone is not an error.
func (f *folder) remove(file, kind string) error {
	if !validPath(file, kind) {
		return fmt.Errorf("refusing to remove %q: it is not an object file path", file)
	}
	dir, base, err := f.dir(file, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := dir.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to remove %q: it is a folder", file)
	}
	if err := dir.Remove(base); err != nil {
		return err
	}
	f.prune(path.Dir(file))
	return nil
}

// prune removes the generated directory dirPath, and the one above it,
// when they are empty. A directory that holds anything stays: the removal
// of a directory that is not empty fails, and that failure is the check.
func (f *folder) prune(dirPath string) {
	f.closeLeaf()
	for dirPath != "." && dirPath != "" && dirPath != "/" {
		// Every part of the path is a real directory: a link on the way is
		// not gone through, and a link is not removed.
		walked := ""
		for _, part := range strings.Split(dirPath, "/") {
			walked = path.Join(walked, part)
			info, err := f.root.Lstat(walked)
			if err != nil || !info.IsDir() {
				return
			}
		}
		if err := f.root.Remove(dirPath); err != nil {
			return
		}
		dirPath = path.Dir(dirPath)
	}
}

// toolEntry reports whether a hidden entry of the top of the folder is one
// this source keeps: the state, its journal, a damaged copy, or the lock.
func toolEntry(name string) bool {
	switch {
	case name == StateFile, name == StateFile+"-journal", name == lockName:
		return true
	case strings.HasPrefix(name, damagedPrefix):
		return true
	}
	return false
}

// list walks the folder as far as the layout goes. entries are the paths a
// run may report, with forward slashes and sorted: every file in a
// generated directory, and every other entry that is not one of the tool's
// own, which is not looked into. temps are the temporary files an
// interrupted run left.
func (f *folder) list() (entries, temps []string, err error) {
	f.closeLeaf()
	total := 0
	f.truncated = false
	// read lists one directory. Its entries are given to each with their
	// type; a directory that cannot be read is an error.
	read := func(dir string, each func(name string, e fs.DirEntry)) error {
		d, err := f.root.Open(dir)
		if err != nil {
			return err
		}
		defer d.Close()
		for total < maxFolderEntries {
			batch, err := d.ReadDir(1024)
			total += len(batch)
			for _, e := range batch {
				each(e.Name(), e)
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
		}
		f.truncated = true
		return nil
	}
	// files lists a directory that holds object files.
	files := func(dir string) error {
		return read(dir, func(name string, e fs.DirEntry) {
			if tempName.MatchString(name) && e.Type().IsRegular() {
				temps = append(temps, dir+"/"+name)
				return
			}
			entries = append(entries, dir+"/"+name)
		})
	}
	var schemas, kinds []string
	err = read(".", func(name string, e fs.DirEntry) {
		switch {
		case toolEntry(name):
		case tempName.MatchString(name) && e.Type().IsRegular():
			temps = append(temps, name)
		case e.IsDir() && name == dirExtensions:
			kinds = append(kinds, name)
		case e.IsDir() && len(name) <= MaxNameBytes && componentForm.MatchString(name):
			schemas = append(schemas, name)
		default:
			entries = append(entries, name)
		}
	})
	if err != nil {
		return nil, nil, err
	}
	for _, schema := range schemas {
		err := read(schema, func(name string, e fs.DirEntry) {
			switch {
			case e.IsDir() && (name == dirTables || name == dirViews || name == dirFunctions || name == dirTypes):
				kinds = append(kinds, schema+"/"+name)
			case tempName.MatchString(name) && e.Type().IsRegular():
				temps = append(temps, schema+"/"+name)
			default:
				entries = append(entries, schema+"/"+name)
			}
		})
		if err != nil {
			return nil, nil, err
		}
	}
	for _, dir := range kinds {
		if err := files(dir); err != nil {
			return nil, nil, err
		}
	}
	sort.Strings(entries)
	return entries, temps, nil
}

// cleanTemps removes the temporary files an interrupted run left.
func (f *folder) cleanTemps() error {
	_, temps, err := f.list()
	if err != nil {
		return err
	}
	for _, t := range temps {
		if err := f.root.Remove(t); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
