package index

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveRoot turns the folder a user chose into the canonical absolute path
// the index is keyed by: absolute, with symbolic links resolved, and checked
// to be a directory.
func ResolveRoot(folder string) (string, error) {
	if strings.TrimSpace(folder) == "" {
		return "", fmt.Errorf("no folder given")
	}
	if folder == "~" || strings.HasPrefix(folder, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			folder = filepath.Join(home, folder[1:])
		}
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("folder does not exist: %s", abs)
		}
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a folder: %s", real)
	}
	return real, nil
}

// CacheBase returns the directory idxr keeps its indexes in: the user cache
// directory, or override when it is set.
func CacheBase(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("no user cache directory: %w", err)
	}
	return filepath.Join(dir, "idxr"), nil
}

// Location returns the index directory and file for a resolved root. The
// directory name is a hash of the absolute folder path, so two folders never
// share an index and the folder name does not appear in the cache.
func Location(cacheBase, root string) (dir, file string) {
	sum := sha256.Sum256([]byte(root))
	dir = filepath.Join(cacheBase, hex.EncodeToString(sum[:16]))
	return dir, filepath.Join(dir, "index.sqlite")
}

// CheckOutside returns an error when any of paths lies inside root. The tool
// must never create a file in the indexed folder, so a folder that contains
// its own cache, configuration, or state directory is refused instead of
// indexed.
func CheckOutside(root string, paths ...string) error {
	for _, p := range paths {
		if p == "" {
			continue
		}
		real := resolveExisting(p)
		if Inside(root, real) {
			return fmt.Errorf("the folder %s contains idxr's own directory %s; "+
				"choose a narrower folder, or move that directory with XDG_CACHE_HOME, XDG_CONFIG_HOME, or XDG_STATE_HOME", root, p)
		}
	}
	return nil
}

// Inside reports whether path is root or lies below it. Both must be
// absolute and clean.
func Inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// resolveExisting resolves symbolic links in the longest existing prefix of
// p, so a path that does not exist yet is still compared by its real location.
func resolveExisting(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	rest := ""
	cur := abs
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// ResolveExisting is p with symbolic links resolved in its longest existing
// prefix, so a path that does not exist yet is compared by where it would be
// created.
func ResolveExisting(p string) string {
	return resolveExisting(p)
}

// Contains reports whether path is root or lies below it, by where path
// really is: symbolic links are resolved in its longest existing prefix, and
// every directory above it that exists is compared with root as a file, so a
// second name for the folder (another letter case on a file system that
// ignores case, or another mount of it) is still the folder. root must be
// absolute, clean, and resolved. It is the check to make before a file is
// created at path: idxr writes nothing inside the indexed folder.
func Contains(root, path string) bool {
	real := resolveExisting(path)
	if Inside(root, real) {
		return true
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	for cur := real; ; {
		if info, err := os.Stat(cur); err == nil && os.SameFile(rootInfo, info) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}
