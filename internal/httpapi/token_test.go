package httpapi

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// local-api-mcp 1.3: the first start creates the token; a later start reads
// it and never replaces it; deleting it is how it is rotated.
func TestTokenFile(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, err := ResolveTokenPath(filepath.Join(base, "state", "idxr", TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	token, created, err := LoadToken(path, nil)
	if err != nil || !created {
		t.Fatalf("first start: created %v, %v", created, err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 || len(token) != 43 {
		t.Fatalf("the token is not 32 bytes as base64url without padding: %d characters, %v", len(token), err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != token {
		t.Fatalf("the file does not hold the token and nothing else: %d bytes, %v", len(data), err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Fatalf("the file has mode %04o", info.Mode().Perm())
		}
		if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o700 {
			t.Fatalf("the directory has mode %04o", info.Mode().Perm())
		}
	}
	// A second start reads the same token and writes nothing.
	before, _ := os.Stat(path)
	again, created, err := LoadToken(path, nil)
	after, _ := os.Stat(path)
	if err != nil || created || again != token || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("second start: created %v, same token %v, %v", created, again == token, err)
	}
	// Rotation: delete the file, and the next start makes another token.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	rotated, created, err := LoadToken(path, nil)
	if err != nil || !created || rotated == token || rotated == "" {
		t.Fatalf("rotation: created %v, new token %v, %v", created, rotated != token, err)
	}
	// Two tokens are never the same.
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		tok, err := newToken()
		if err != nil || seen[tok] {
			t.Fatalf("token %d: %v, repeated %v", i, err, seen[tok])
		}
		seen[tok] = true
	}
}

// An existing file that is not a private regular file holding one token is
// refused, is left as it is, and its content is never part of the error.
func TestTokenFileRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes and links differ on Windows")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const secret = "s3cret-token-value-0123456789"
	write := func(name, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(base, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cases := []struct {
		name, path, say string
	}{
		{"empty", write("empty", "", 0o600), "is empty"},
		{"a newline at the end", write("newline", secret+"\n", 0o600), "white space"},
		{"a space inside", write("space", "s3cret token", 0o600), "white space"},
		{"a tab", write("tab", secret+"\t", 0o600), "white space"},
		{"a control character", write("control", secret+"\x00", 0o600), "control character"},
		{"an escape", write("escape", secret+"\x1b[2J", 0o600), "control character"},
		{"a no-break space", write("nbsp", secret+" x", 0o600), "white space"},
		{"not text", write("binary", secret+"\xff\xfe", 0o600), "does not hold text"},
		{"too long", write("long", strings.Repeat("a", maxTokenBytes+1), 0o600), "not a token"},
		{"readable by the group", write("group", secret, 0o640), "by others"},
		{"readable by everyone", write("world", secret, 0o604), "by others"},
		{"writable by the group", write("groupw", secret, 0o620), "by others"},
	}
	// A directory, a link to a good file, and a link to nothing.
	dir := filepath.Join(base, "dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cases = append(cases, struct{ name, path, say string }{"a directory", dir, "not a regular file"})
	good := write("good", secret, 0o600)
	link := filepath.Join(base, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	cases = append(cases, struct{ name, path, say string }{"a link to a token file", link, "not a regular file"})
	dangling := filepath.Join(base, "dangling")
	if err := os.Symlink(filepath.Join(base, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	cases = append(cases, struct{ name, path, say string }{"a link to nothing", dangling, "not a regular file"})

	for _, c := range cases {
		before, _ := os.Lstat(c.path)
		token, created, err := LoadToken(c.path, nil)
		if err == nil || token != "" || created {
			t.Errorf("%s: accepted (created %v)", c.name, created)
			continue
		}
		if !strings.Contains(err.Error(), c.path) || !strings.Contains(err.Error(), c.say) {
			t.Errorf("%s: %v", c.name, err)
		}
		if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error holds the token: %v", c.name, err)
		}
		after, _ := os.Lstat(c.path)
		if after == nil || after.Mode() != before.Mode() || after.Size() != before.Size() {
			t.Errorf("%s: the file was changed", c.name)
		}
	}
	// The link to nothing was not written through.
	if _, err := os.Lstat(filepath.Join(base, "nowhere")); !os.IsNotExist(err) {
		t.Fatal("a file was created through a link")
	}
	// A good file is read as it is: any printable token a person put there.
	if token, created, err := LoadToken(good, nil); err != nil || created || token != secret {
		t.Fatalf("a good file: created %v, %v", created, err)
	}
}

// local-api-mcp 1.3: a token path inside the folder of a workspace is
// refused before anything is created there.
func TestTokenFileInsideAWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(base, "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := func(path string) (string, string, bool) {
		rel, err := filepath.Rel(notes, path)
		return notes, "default", err == nil && !strings.HasPrefix(rel, "..")
	}
	for _, name := range []string{"api.token", "sub/dir/api.token"} {
		path, err := ResolveTokenPath(filepath.Join(notes, name))
		if err != nil {
			t.Fatal(err)
		}
		token, created, err := LoadToken(path, inside)
		if err == nil || token != "" || created || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), notes) ||
			!strings.Contains(err.Error(), "default") {
			t.Fatalf("%s: created %v, %v", name, created, err)
		}
	}
	entries, err := os.ReadDir(notes)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the folder holds %v after a refused start: %v", entries, err)
	}
	// A link in the directory of the path is resolved before the check, so
	// a path that only looks outside is still refused.
	if runtime.GOOS != "windows" {
		outside := filepath.Join(base, "outside")
		if err := os.Symlink(notes, outside); err != nil {
			t.Fatal(err)
		}
		path, err := ResolveTokenPath(filepath.Join(outside, "api.token"))
		if err != nil || path != filepath.Join(notes, "api.token") {
			t.Fatalf("resolved %q: %v", path, err)
		}
		if _, _, err := LoadToken(path, inside); err == nil {
			t.Fatal("a token path through a link into the folder was accepted")
		}
		if entries, _ := os.ReadDir(notes); len(entries) != 0 {
			t.Fatalf("the folder holds %v", entries)
		}
	}
	if _, err := ResolveTokenPath(""); err == nil {
		t.Fatal("no path was accepted")
	}
	// A relative path is made absolute.
	if path, err := ResolveTokenPath("api.token"); err != nil || !filepath.IsAbs(path) {
		t.Fatalf("a relative path: %q %v", path, err)
	}
}
