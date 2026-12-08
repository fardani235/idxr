//go:build unix

package export

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// maxUp bounds the walk towards the root of the file system.
const maxUp = 1024

// insideFolder reports whether the opened directory dir is the folder or
// lies below it. It asks the directory itself and not its name: from the
// open handle it looks at each parent in turn through the ".." entries,
// which nobody can point elsewhere, and compares each with the folder as a
// file. It needs search permission on the directories above, and opens none
// of them.
func insideFolder(dir *os.Root, folder string) (bool, error) {
	var want unix.Stat_t
	if err := unix.Stat(folder, &want); err != nil {
		return false, err
	}
	f, err := dir.Open(".")
	if err != nil {
		return false, err
	}
	defer f.Close()
	fd := int(f.Fd())
	var prev unix.Stat_t
	if err := unix.Fstat(fd, &prev); err != nil {
		return false, err
	}
	if same(&prev, &want) {
		return true, nil
	}
	for up := 1; up <= maxUp; up++ {
		var st unix.Stat_t
		if err := unix.Fstatat(fd, strings.Repeat("../", up)+".", &st, 0); err != nil {
			return false, err
		}
		if same(&st, &want) {
			return true, nil
		}
		if same(&st, &prev) {
			return false, nil // the root: its parent is itself
		}
		prev = st
	}
	return false, errors.New("the directory is nested too deeply")
}

func same(a, b *unix.Stat_t) bool {
	return uint64(a.Dev) == uint64(b.Dev) && uint64(a.Ino) == uint64(b.Ino)
}
