package main

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeyBuildersEscape(t *testing.T) {
	k, err := versionKey("github.com/BurntSushi/toml", "v1.0.0-RC.1")
	require.NoError(t, err)
	assert.Equal(t, "v1/modules/github.com/!burnt!sushi/toml/@v/v1.0.0-!r!c.1.json", k)
	k, err = indexKey("github.com/labstack/echo/v4")
	require.NoError(t, err)
	assert.Equal(t, "v1/modules/github.com/labstack/echo/v4/@index.json", k)
	k, err = rawKey("github.com/BurntSushi/toml", "v1.0.0", ".mod")
	require.NoError(t, err)
	assert.Equal(t, "v1/modules/github.com/!burnt!sushi/toml/@v/v1.0.0.mod", k)
}

func TestRawKeysShareTheGraphKeyDirectory(t *testing.T) {
	graph, err := versionKey("github.com/gin-gonic/gin", "v1.12.0")
	require.NoError(t, err)
	assert.Equal(t, "v1/modules/github.com/gin-gonic/gin/@v/v1.12.0.json", graph)
	for _, ext := range []string{rawModExt, rawInfoExt} {
		raw, err := rawKey("github.com/gin-gonic/gin", "v1.12.0", ext)
		require.NoError(t, err)
		assert.Equal(t, path.Dir(graph), path.Dir(raw), ext)
		assert.Equal(t, strings.TrimSuffix(graph, ".json")+ext, raw, ext)
	}
}

func TestRawPutOptionsContentTypes(t *testing.T) {
	assert.Equal(t, PutOptions{ContentType: "text/plain; charset=utf-8"}, rawPutOptions(rawModExt))
	assert.Equal(t, PutOptions{ContentType: "application/json"}, rawPutOptions(rawInfoExt))
}

func TestRawKeyInvalidPathIsPermanent(t *testing.T) {
	_, err := rawKey("gofpdf", "v1.0.0", ".mod")
	require.ErrorIs(t, err, ErrMalformed)
	assert.True(t, isPermanent(err), "recorded in the graph errors, never retried forever")
}

func TestKeyBuildersRejectTraversal(t *testing.T) {
	for _, mod := range []string{"../x", "a/../../b", "/abs", "", "a b"} {
		_, err := versionKey(mod, "v1.0.0")
		assert.Error(t, err, mod)
		_, err = rawKey(mod, "v1.0.0", ".mod")
		assert.Error(t, err, mod)
	}
	for _, ver := range []string{"../v1", "v1/../x", ""} {
		_, err := versionKey("example.com/m", ver)
		assert.Error(t, err, ver)
	}
}

func TestLocalStoreRejectsBadKeys(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	ctx := context.Background()
	for _, key := range []string{"", "/abs", "a/../b", "../x", "a//b", "a\\b", "x" + metaSuffix} {
		_, err := s.Head(ctx, key)
		assert.Error(t, err, key)
		assert.NotErrorIs(t, err, ErrNotExist, key)
		assert.Error(t, s.Put(ctx, key, []byte("x"), PutOptions{}), key)
	}
}

func TestLocalStoreRoundTripWithMetadata(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "a/b/f.json", []byte("body"), PutOptions{ContentType: mediaJSON, ContentEncoding: "gzip", Metadata: map[string]string{"SHA256": "abc"}}))
	got, err := s.Get(ctx, "a/b/f.json")
	require.NoError(t, err)
	assert.Equal(t, "body", string(got))
	info, err := s.Head(ctx, "a/b/f.json")
	require.NoError(t, err)
	assert.EqualValues(t, 4, info.Size)
	assert.Equal(t, "abc", info.Metadata["sha256"], "metadata keys are lower-cased")
	fi, err := os.Stat(filepath.Join(s.root, "a", "b", "f.json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(fileMode), fi.Mode().Perm())
}

func TestLocalStoreListSkipsSidecarsAndTemps(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "m/a/@v/v1.json", []byte("x"), PutOptions{ContentType: mediaJSON}))
	require.NoError(t, s.Put(ctx, "m/a/@v/v2.json", []byte("x"), PutOptions{}))
	require.NoError(t, s.Put(ctx, "m/b/@v/v1.json", []byte("x"), PutOptions{}))
	require.NoError(t, writeFileAll(filepath.Join(s.root, "m", "a", "@v", tmpPrefix+"1"), "partial"))
	got, err := s.List(ctx, "m/a/@v/")
	require.NoError(t, err)
	assert.Equal(t, []string{"m/a/@v/v1.json", "m/a/@v/v2.json"}, got)
	got, err = s.List(ctx, "absent/")
	require.NoError(t, err)
	assert.Empty(t, got)
	_, err = s.List(ctx, "m/a")
	require.Error(t, err, "prefix must end with /")
}

func TestLocalStoreMissingIsErrNotExist(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	_, err := s.Head(context.Background(), "nope")
	require.ErrorIs(t, err, ErrNotExist)
	_, err = s.Get(context.Background(), "nope")
	require.ErrorIs(t, err, ErrNotExist)
}

func TestLocalStorePutReplaces(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "m/f", []byte("one"), PutOptions{}))
	require.NoError(t, s.Put(ctx, "m/f", []byte("two"), PutOptions{}))
	got, err := s.Get(ctx, "m/f")
	require.NoError(t, err)
	assert.Equal(t, "two", string(got))
}

func TestLocalStoreMalformedSidecar(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	require.NoError(t, writeFileAll(filepath.Join(s.root, "k"), "x"))
	require.NoError(t, writeFileAll(filepath.Join(s.root, "k"+metaSuffix), "{not json"))
	_, err := s.Head(context.Background(), "k")
	require.ErrorIs(t, err, ErrMalformed)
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
	root := t.TempDir()
	// The destination is a non-empty directory, so the final rename must fail.
	dest := filepath.Join(root, "m", "f")
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "child"), dirMode))

	err := NewLocalStore(root).Put(context.Background(), "m/f", []byte("data"), PutOptions{})
	require.Error(t, err)
	fi, statErr := os.Stat(dest)
	require.NoError(t, statErr)
	assert.True(t, fi.IsDir(), "destination must be untouched")
	noTempFiles(t, root)
}

func TestWriteAtomicUnwritableDirLeavesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "ro")
	require.NoError(t, os.MkdirAll(dir, dirMode))
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, dirMode) })

	require.Error(t, NewLocalStore(root).Put(context.Background(), "ro/f", []byte("x"), PutOptions{}))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestCleanTempsRemovesOnlyTempFiles(t *testing.T) {
	s := NewLocalStore(t.TempDir())
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "a/go.mod", []byte("module a"), PutOptions{}))
	for _, p := range []string{
		filepath.Join(s.root, tmpPrefix+"1"),
		filepath.Join(s.root, "a", "@v", tmpPrefix+"2"),
	} {
		require.NoError(t, writeFileAll(p, "partial"))
	}
	n, err := s.CleanTemps()
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	noTempFiles(t, s.root)
	_, err = s.Head(ctx, "a/go.mod")
	require.NoError(t, err)

	n, err = s.CleanTemps()
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestCleanTempsMissingDir(t *testing.T) {
	n, err := NewLocalStore(filepath.Join(t.TempDir(), "absent")).CleanTemps()
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func writeFileAll(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), fileMode)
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
