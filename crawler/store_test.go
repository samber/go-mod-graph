package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStorePathsEscaped(t *testing.T) {
	s := NewStore("/data")
	p, err := s.VersionFile("github.com/BurntSushi/toml", "v1.0.0-RC.1", fileGoMod)
	require.NoError(t, err)
	assert.Equal(t, filepath.FromSlash("/data/github.com/!burnt!sushi/toml/@v/v1.0.0-!r!c.1/go.mod"), p)
	o, err := s.OSVFile("github.com/labstack/echo/v4")
	require.NoError(t, err)
	assert.Equal(t, filepath.FromSlash("/data/github.com/labstack/echo/v4/@osv.json"), o)
}

func TestStoreRejectsTraversal(t *testing.T) {
	s := NewStore(t.TempDir())
	for _, mod := range []string{"../x", "a/../../b", "/abs", "", "a b"} {
		_, err := s.VersionFile(mod, "v1.0.0", fileGoMod)
		assert.Error(t, err, mod)
	}
	for _, ver := range []string{"../v1", "v1/../x", ""} {
		_, err := s.VersionFile("example.com/m", ver, fileGoMod)
		assert.Error(t, err, ver)
	}
}

func TestWriteImmutableNeverRewrites(t *testing.T) {
	s := NewStore(t.TempDir())
	path := filepath.Join(s.root, "a", "b", "f.json")
	created, err := s.WriteImmutable(path, []byte("one"))
	require.NoError(t, err)
	assert.True(t, created)

	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(path, old, old))

	created, err = s.WriteImmutable(path, []byte("two"))
	require.NoError(t, err)
	assert.False(t, created)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "one", string(got))
	fi, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, fi.ModTime().Equal(old), "mtime changed: file was rewritten")
	assert.EqualValues(t, 1, s.immutableWritten.Load())
}

func TestWriteMutableReplaces(t *testing.T) {
	s := NewStore(t.TempDir())
	path := filepath.Join(s.root, "m", "@osv.json")
	require.NoError(t, s.WriteMutable(path, []byte("one")))
	require.NoError(t, s.WriteMutable(path, []byte("two")))
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "two", string(got))
	fi, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(fileMode), fi.Mode().Perm())
}

func noTempFiles(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		require.NoError(t, err)
		assert.False(t, strings.HasPrefix(d.Name(), tmpPrefix), "leftover temp file %s", p)
		return nil
	}))
}

func TestWriteAtomicRenameFailureLeavesNothing(t *testing.T) {
	s := NewStore(t.TempDir())
	// The destination is a non-empty directory, so the final rename must fail.
	dest := filepath.Join(s.root, "m", "@osv.json")
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "child"), dirMode))

	err := s.WriteMutable(dest, []byte("data"))
	require.Error(t, err)
	fi, statErr := os.Stat(dest)
	require.NoError(t, statErr)
	assert.True(t, fi.IsDir(), "destination must be untouched")
	noTempFiles(t, s.root)
	assert.EqualValues(t, 0, s.mutableWritten.Load())
}

func TestWriteAtomicUnwritableDirLeavesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	s := NewStore(t.TempDir())
	dir := filepath.Join(s.root, "ro")
	require.NoError(t, os.MkdirAll(dir, dirMode))
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, dirMode) })

	created, err := s.WriteImmutable(filepath.Join(dir, "f"), []byte("x"))
	require.Error(t, err)
	assert.False(t, created)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.EqualValues(t, 0, s.immutableWritten.Load())
}

func TestWriteImmutableEmptyContent(t *testing.T) {
	s := NewStore(t.TempDir())
	path := filepath.Join(s.root, "empty")
	created, err := s.WriteImmutable(path, nil)
	require.NoError(t, err)
	assert.True(t, created)
	fi, err := os.Stat(path)
	require.NoError(t, err)
	assert.EqualValues(t, 0, fi.Size())
}

func TestGraphVersionsUnescapes(t *testing.T) {
	s := NewStore(t.TempDir())
	for _, v := range []string{"v1.0.0-RC.1", "v1.1.0"} {
		p, err := s.VersionFile("github.com/Foo/bar", v, fileGraph)
		require.NoError(t, err)
		_, err = s.WriteImmutable(p, []byte("{}"))
		require.NoError(t, err)
	}
	// A version dir without graph.json is not "done".
	p, err := s.VersionFile("github.com/Foo/bar", "v1.2.0", fileGoMod)
	require.NoError(t, err)
	_, err = s.WriteImmutable(p, []byte("module x"))
	require.NoError(t, err)

	got, err := s.GraphVersions("github.com/Foo/bar")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"v1.0.0-RC.1", "v1.1.0"}, got)

	none, err := s.GraphVersions("github.com/none/here")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestLoadSeeds(t *testing.T) {
	write := func(content string) string {
		p := filepath.Join(t.TempDir(), "seeds.txt")
		require.NoError(t, os.WriteFile(p, []byte(content), fileMode))
		return p
	}
	got, err := LoadSeeds(write("# header\n\ngithub.com/a/b  # trailing\n  github.com/c/d\ngithub.com/a/b\n\r\n"))
	require.NoError(t, err)
	assert.Equal(t, []string{"github.com/a/b", "github.com/c/d"}, got)

	got, err = LoadSeeds(write(""))
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = LoadSeeds(write("github.com/ok/ok\nnot a path\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), ":2:")

	_, err = LoadSeeds(filepath.Join(t.TempDir(), "missing.txt"))
	require.Error(t, err)
}
