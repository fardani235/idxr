package pgsource

import (
	"context"
	"os"
	"path/filepath"
)

// What the tests in package pgsource_test need of the unexported parts.

const (
	LockName      = lockName
	DamagedPrefix = damagedPrefix
	StateVersion  = stateVersion
)

// TryLock takes the lock a sync takes.
func TryLock(path string) (func(), error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return tryLock(root, filepath.Base(path))
}

// Row is a row of the state.
type Row = objectRow

// StateOf reads the rows and the meta values of the state in dir, without
// writing anything.
func StateOf(dir string) (rows []Row, meta map[string]string, err error) {
	st, err := openStateReadOnly(dir)
	if err != nil {
		return nil, nil, err
	}
	defer st.Close()
	ctx := context.Background()
	if rows, err = st.objects(ctx); err != nil {
		return nil, nil, err
	}
	meta = map[string]string{}
	for _, key := range []string{metaVersion, metaLastSync, metaLastError, metaConnection} {
		if meta[key], err = st.meta(ctx, key); err != nil {
			return nil, nil, err
		}
	}
	return rows, meta, nil
}

// ContentHash is the hash the state records for a file.
func ContentHash(data []byte) string { return contentHash(data) }
