//go:build !unix

package export

import (
	"os"

	"idxr/internal/index"
)

// insideFolder reports whether the opened directory dir is the folder or
// lies below it, by the directory's name with symbolic links resolved. This
// system has no way to ask an open directory for its parents.
func insideFolder(dir *os.Root, folder string) (bool, error) {
	return index.Contains(folder, dir.Name()), nil
}
