package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRoot = "github.com/example/Root" // uppercase on purpose: exercises '!' escaping
	testDep  = "github.com/Dep/Lib"
	testGone = "example.com/gone"

	// Keys of the escaped test modules.
	rootDir = "v1/modules/github.com/example/!root/"
	depRaw  = "github.com/!dep/!lib/@v/v1.0.0-!r!c.1"
)

type env struct {
	t         *testing.T
	proxy     *fakeProxy
	osv       *fakeOSV
	root      string
	data      *LocalStore
	raw       *LocalStore
	seedsFile string
	override  Store // wraps data when set (read counting)
}

func newEnv(t *testing.T, seeds ...string) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{
		t: t, proxy: newFakeProxy(t), osv: newFakeOSV(t), root: root,
		data:      NewLocalStore(filepath.Join(root, "data")),
		raw:       NewLocalStore(filepath.Join(root, "raw")),
		seedsFile: filepath.Join(root, "seeds.txt"),
	}
	require.NoError(t, os.WriteFile(e.seedsFile, []byte(strings.Join(seeds, "\n")+"\n"), fileMode))
	return e
}

func (e *env) crawler(maxNew int, skipOSV bool) *Crawler {
	cfg := Config{SeedsFile: e.seedsFile, Concurrency: 4, MaxNewVersions: maxNew, SkipOSV: skipOSV}
	var data Store = e.data
	if e.override != nil {
		data = e.override
	}
	return NewCrawler(cfg, data, e.raw, NewProxy(e.proxy.srv.URL, testHTTP), NewOSV(e.osv.srv.URL, testHTTP), func() time.Time { return fixedNow })
}

func (e *env) run(maxNew int, skipOSV bool) (*Stats, error) {
	e.t.Helper()
	return e.crawler(maxNew, skipOSV).Run(context.Background())
}

// read returns the decoded (gunzipped) content of a data key.
func (e *env) read(key string) string {
	e.t.Helper()
	b, err := NewPublisher(e.data).Get(context.Background(), key)
	require.NoError(e.t, err, key)
	return string(b)
}

func (e *env) exists(key string) bool {
	e.t.Helper()
	ok, err := NewPublisher(e.data).Exists(context.Background(), key)
	require.NoError(e.t, err)
	return ok
}

func (e *env) rawExists(key string) bool {
	e.t.Helper()
	_, err := e.raw.Head(context.Background(), key)
	if err == nil {
		return true
	}
	require.ErrorIs(e.t, err, ErrNotExist)
	return false
}

func (e *env) doc(key string) VersionDoc {
	e.t.Helper()
	var d VersionDoc
	require.NoError(e.t, json.Unmarshal([]byte(e.read(key)), &d), key)
	return d
}

// snapshot maps every file under the data root passing include to content+mtime.
func (e *env) snapshot(include func(rel string) bool) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	require.NoError(e.t, filepath.WalkDir(e.data.root, func(p string, d fs.DirEntry, err error) error {
		require.NoError(e.t, err)
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(e.data.root, p)
		rel = filepath.ToSlash(rel)
		if !include(rel) {
			return nil
		}
		b, err := os.ReadFile(p)
		require.NoError(e.t, err)
		fi, err := d.Info()
		require.NoError(e.t, err)
		out[rel] = string(b) + "|" + fi.ModTime().String()
		return nil
	}))
	return out
}

func versionFiles(rel string) bool {
	return strings.Contains(rel, "/@v/")
}

// populate builds a small universe: Root has stable, rc, pseudo and +incompatible versions.
func (e *env) populate() {
	p := e.proxy
	p.setList(testRoot, "v1.0.0", "v1.1.0", "v1.2.0-rc.1", "v0.0.0-20200101000000-aaaaaaaaaaaa", "v2.0.0+incompatible")
	p.addMod(testRoot, "v1.0.0", "1.20", testDep+" v1.0.0-RC.1")
	p.addMod(testRoot, "v1.1.0", "1.21", testDep+" v1.0.0-RC.1", testGone+" v1.0.0")
	p.addMod(testRoot, "v2.0.0+incompatible", "")
	p.addMod(testRoot, "v1.2.0-rc.1", "1.21")
	p.addMod(testDep, "v1.0.0-RC.1", "1.16", "github.com/leaf/Pkg v0.0.0-20210101000000-bbbbbbbbbbbb")
	p.addMod("github.com/leaf/Pkg", "v0.0.0-20210101000000-bbbbbbbbbbbb", "")
	p.setTime(testRoot, "v1.0.0", "2024-01-01T00:00:00Z")
	p.setTime(testRoot, "v1.1.0", "2024-02-01T00:00:00Z")
	p.setTime(testRoot, "v2.0.0+incompatible", "2024-03-01T00:00:00Z")
}

func TestCrawlEndToEnd(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	st, err := e.run(0, true)
	require.NoError(t, err)

	assert.Equal(t, 3, st.RootVersions, "stable releases only: pre-release and pseudo-version skipped")
	assert.EqualValues(t, 3, st.VersionsWritten.Load())
	assert.EqualValues(t, 0, st.VersionsFailed.Load())

	for _, v := range []string{"v1.0.0", "v1.1.0", "v2.0.0+incompatible"} {
		assert.True(t, e.exists(rootDir+"@v/"+v+".json"), v)
	}
	assert.False(t, e.exists(rootDir+"@v/v1.2.0-!rc.1.json"), "pre-release root must not be crawled")
	assert.False(t, e.exists(rootDir+"@v/v0.0.0-20200101000000-aaaaaaaaaaaa.json"), "pseudo-version root must not be crawled")

	v100 := e.doc(rootDir + "@v/v1.0.0.json")
	assert.Equal(t, testRoot, v100.Module)
	assert.Equal(t, "2024-01-01T00:00:00Z", v100.Time)
	assert.Equal(t, "1.20", v100.Go)
	assert.Equal(t, []Require{{testDep, "v1.0.0-RC.1", false}}, v100.Requires)
	assert.Equal(t, []Node{{testRoot, "v1.0.0", 0}, {testDep, "v1.0.0-RC.1", 1}, {"github.com/leaf/Pkg", "v0.0.0-20210101000000-bbbbbbbbbbbb", 2}}, v100.Nodes)
	assert.Equal(t, [][2]int{{0, 1}, {1, 2}}, v100.Edges)
	assert.Equal(t, GraphStats{Direct: 1, Total: 2, Depth: 2}, v100.Stats)
	assert.Nil(t, v100.Diff.Previous, "first release has no previous")

	// Missing dependency go.mod is recorded, not fatal. Diff is vs v1.0.0 (same major, earlier time).
	v110 := e.doc(rootDir + "@v/v1.1.0.json")
	assert.Equal(t, [][3]string{{testGone, "v1.0.0", "404"}}, v110.Errors)
	require.NotNil(t, v110.Diff.Previous)
	assert.Equal(t, "v1.0.0", *v110.Diff.Previous)
	assert.Equal(t, [][2]string{{testGone, "v1.0.0"}}, v110.Diff.Added)

	// v2.0.0+incompatible is another major: no previous release.
	v2 := e.doc(rootDir + "@v/v2.0.0+incompatible.json")
	assert.Nil(t, v2.Diff.Previous)
	assert.Equal(t, "", v2.Go)

	// Raw cache holds go.mod and .info of roots and deps, escaped, never the missing one.
	for _, k := range []string{depRaw + ".mod", depRaw + ".info", "github.com/example/!root/@v/v1.0.0.mod", "github.com/example/!root/@v/v1.0.0.info"} {
		assert.True(t, e.rawExists(k), k)
	}
	assert.False(t, e.rawExists("example.com/gone/@v/v1.0.0.mod"))
	raw, err := e.raw.Get(context.Background(), depRaw+".mod")
	require.NoError(t, err)
	assert.Equal(t, e.proxy.files["/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"], string(raw), "raw cache keeps proxy bytes")

	// Uppercase never reaches the proxy or the stores.
	for _, p := range e.proxy.allPaths() {
		assert.NotRegexp(t, `[A-Z]`, p, "unescaped uppercase in request path")
	}
	require.NoError(t, filepath.WalkDir(e.root, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(e.root, p)
		if strings.HasPrefix(rel, "raw") || strings.HasPrefix(rel, "data/v1/modules") {
			assert.NotRegexp(t, `[A-Z]`, rel, "unescaped uppercase on disk")
		}
		return err
	}))
}

func TestCrawlWritesGzipWithSHA256Metadata(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	key := rootDir + "@v/v1.0.0.json"
	info, err := e.data.Head(context.Background(), key)
	require.NoError(t, err)
	stored, err := e.data.Get(context.Background(), key)
	require.NoError(t, err)
	require.Equal(t, byte(gzipMagic1), stored[0], "stored gzip-compressed")
	assert.Equal(t, sha256Hex([]byte(e.read(key))), info.Metadata[metaSHA256], "sha256 of the uncompressed bytes")
	meta, err := os.ReadFile(filepath.Join(e.data.root, filepath.FromSlash(key)) + metaSuffix)
	require.NoError(t, err)
	assert.Contains(t, string(meta), `"content_encoding":"gzip"`)
	assert.Contains(t, string(meta), `"content_type":"application/json"`)
}

func TestCrawlSecondRunRewritesNoVersionFile(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, false)
	require.NoError(t, err)
	before := e.snapshot(versionFiles)
	require.NotEmpty(t, before)
	proxyModHits := e.proxy.hitsWithSuffix(".mod") + e.proxy.hitsWithSuffix(".info")

	// Age the files so any rewrite would show in the mtime.
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	for rel := range before {
		require.NoError(t, os.Chtimes(filepath.Join(e.data.root, filepath.FromSlash(rel)), old, old))
	}
	before = e.snapshot(versionFiles)

	st, err := e.run(0, false)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.VersionsWritten.Load())
	assert.Equal(t, 3, st.VersionsExisting)
	assert.Equal(t, before, e.snapshot(versionFiles), "per-version files changed")
	assert.Equal(t, proxyModHits, e.proxy.hitsWithSuffix(".mod")+e.proxy.hitsWithSuffix(".info"), "second run must hit the raw cache only")
	assert.Positive(t, st.FilesSkippedSame, "unchanged mutable files are skipped by sha256")
}

func TestCrawlRawCacheWinsOverProxy(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	// A pre-existing dep go.mod (even one the proxy would disagree with) is trusted and never overwritten.
	pre := "module github.com/Dep/Lib\n\nrequire github.com/other/Thing v1.0.0\n"
	require.NoError(t, e.raw.Put(context.Background(), depRaw+".mod", []byte(pre), PutOptions{}))
	e.proxy.addMod("github.com/other/Thing", "v1.0.0", "")

	_, err := e.run(0, true)
	require.NoError(t, err)
	raw, err := e.raw.Get(context.Background(), depRaw+".mod")
	require.NoError(t, err)
	assert.Equal(t, pre, string(raw))
	assert.Contains(t, e.read(rootDir+"@v/v1.0.0.json"), "github.com/other/Thing")
	assert.Equal(t, 0, e.proxy.hitCount("/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"))
}

func TestCrawlTransientFailureWritesNoFileThenRecovers(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	depMod := "/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"
	e.proxy.setScript(depMod, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500)

	st, err := e.run(0, true)
	require.NoError(t, err, "per-version fetch errors are not fatal")
	assert.EqualValues(t, 2, st.VersionsFailed.Load(), "v1.0.0 and v1.1.0 both need the dep")
	assert.EqualValues(t, 1, st.VersionsWritten.Load(), "the +incompatible root has no deps")
	assert.False(t, e.exists(rootDir+"@v/v1.0.0.json"), "no file may record a transient failure")
	assert.False(t, e.exists(rootDir+"@v/v1.1.0.json"))

	e.proxy.setScript(depMod) // proxy healthy again
	st, err = e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.VersionsWritten.Load())
	assert.True(t, e.exists(rootDir+"@v/v1.0.0.json"))
}

func TestCrawlMalformedDepGoModRecordedAndKept(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.setFile("/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod", "module\x00 (((")
	_, err := e.run(0, true)
	require.NoError(t, err)
	d := e.doc(rootDir + "@v/v1.0.0.json")
	assert.Equal(t, [][3]string{{testDep, "v1.0.0-RC.1", "malformed"}}, d.Errors)
	raw, err := e.raw.Get(context.Background(), depRaw+".mod")
	require.NoError(t, err)
	assert.Equal(t, "module\x00 (((", string(raw), "raw bytes kept")
}

func TestCrawlInfoMissingForDepIsNotFatal(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.delete("/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.info")
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.True(t, e.exists(rootDir+"@v/v1.0.0.json"))
	assert.False(t, e.rawExists(depRaw+".info"))
}

func TestCrawlRootInfoMissingSkipsVersion(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.delete("/github.com/example/!root/@v/v1.0.0.info")
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.VersionsFailed.Load())
	assert.False(t, e.exists(rootDir+"@v/v1.0.0.json"))
	assert.True(t, e.exists(rootDir+"@v/v1.1.0.json"))
}

func TestCrawlTransientInfoFailureAbortsVersionNotFreezesWrongDiff(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	// v1.0.0's publish time is needed to pick the previous release of v1.1.0: a transient failure must not skip it.
	e.proxy.setScript("/github.com/example/!root/@v/v1.0.0.info", 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500)
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.False(t, e.exists(rootDir+"@v/v1.1.0.json"), "v1.1.0 must wait for a reliable previous release")
	assert.EqualValues(t, 2, st.VersionsFailed.Load())
	assert.True(t, e.exists(rootDir+"@v/v2.0.0+incompatible.json"))
}

func TestCrawlSeedFailuresAreNotFatal(t *testing.T) {
	e := newEnv(t, "example.com/missing", testRoot, "example.com/broken")
	e.populate()
	e.proxy.setScript("/example.com/broken/@v/list", 500, 500, 500, 500, 500, 500)
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.SeedsFailed.Load())
	assert.EqualValues(t, 3, st.VersionsWritten.Load())
}

func TestCrawlEmptyListFallsBackToStableLatest(t *testing.T) {
	e := newEnv(t, "example.com/solo", "example.com/prerelease", "example.com/onlypre")
	p := e.proxy
	p.setList("example.com/solo")
	p.setLatest("example.com/solo", "v1.3.0")
	p.addMod("example.com/solo", "v1.3.0", "1.21")
	p.setList("example.com/prerelease")
	p.setLatest("example.com/prerelease", "v0.0.0-20200101000000-aaaaaaaaaaaa")
	p.setList("example.com/onlypre", "v1.0.0-beta.1")

	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, 1, st.RootVersions)
	assert.True(t, e.exists("v1/modules/example.com/solo/@v/v1.3.0.json"))
	assert.False(t, e.exists("v1/modules/example.com/prerelease/@index.json"))
	assert.False(t, e.exists("v1/modules/example.com/onlypre/@index.json"))
	assert.EqualValues(t, 0, st.SeedsFailed.Load(), "skipping a module without stable release is not a failure")
}

func TestCrawlMaxNewVersions(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	st, err := e.run(1, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.VersionsWritten.Load())
	assert.True(t, e.exists(rootDir+"@v/v1.0.0.json"), "oldest first")
	var idx IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(rootDir+"@index.json")), &idx))
	assert.Len(t, idx.Versions, 1, "index lists crawled versions only")

	st, err = e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.VersionsWritten.Load())
	assert.Equal(t, 1, st.VersionsExisting)
}

func TestCrawlLostIndexIsRebuiltFromStoredKeysAndMissingFileRebuilt(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	// Simulate a crash before the index update and before one version file was uploaded.
	for _, k := range []string{rootDir + "@index.json", rootDir + "@v/v1.1.0.json"} {
		p := filepath.Join(e.data.root, filepath.FromSlash(k))
		require.NoError(t, os.Remove(p))
		require.NoError(t, os.Remove(p+metaSuffix))
	}
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.VersionsWritten.Load())
	assert.Equal(t, 2, st.VersionsExisting)
	var idx IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(rootDir+"@index.json")), &idx))
	assert.Len(t, idx.Versions, 3, "index rebuilt")
}

func TestCrawlAdoptsStoredVersionMissingFromIndex(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	// An index written before the last two versions were uploaded (crash between the two steps).
	var idx IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(rootDir+"@index.json")), &idx))
	idx.Versions = idx.Versions[len(idx.Versions)-1:]
	data, err := marshalCompact(idx)
	require.NoError(t, err)
	_, err = NewPublisher(e.data).PutMutable(context.Background(), rootDir+"@index.json", data, mediaJSON)
	require.NoError(t, err)

	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.VersionsWritten.Load(), "stored files are adopted, never recomputed")
	var after IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(rootDir+"@index.json")), &after))
	assert.Len(t, after.Versions, 3)
}

// Crash recovery never looks at publish dates (the recent sitemap has a 90-day window, the crawl state has none).
func TestCrawlCrashRecoveryHasNoTimeWindow(t *testing.T) {
	const mod = "example.com/old"
	e := newEnv(t, mod)
	var list []string
	for i := 0; i < 4; i++ {
		v := fmt.Sprintf("v1.%d.0", i)
		list = append(list, v)
		e.proxy.addMod(mod, v, "1.21", fmt.Sprintf("example.com/dep%d v1.0.0", i))
		e.proxy.addMod(fmt.Sprintf("example.com/dep%d", i), "v1.0.0", "1.21")
		// Eleven years before the fixed clock: far outside any recency window.
		e.proxy.setTime(mod, v, time.Date(2015, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(timeLayout))
	}
	e.proxy.setList(mod, list...)
	_, err := e.run(0, true)
	require.NoError(t, err)

	dir := "v1/modules/example.com/old/"
	// Crash after the uploads of v1.1.0 and v1.2.0 but before the index write: the index only knows v1.0.0.
	var idx IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(dir+"@index.json")), &idx))
	idx.Versions = idx.Versions[len(idx.Versions)-1:]
	require.Equal(t, "v1.0.0", idx.Versions[0].V)
	idx.Latest = "v1.0.0"
	data, err := marshalCompact(idx)
	require.NoError(t, err)
	_, err = NewPublisher(e.data).PutMutable(context.Background(), dir+"@index.json", data, mediaJSON)
	require.NoError(t, err)
	// And v1.3.0 was never uploaded.
	p := filepath.Join(e.data.root, filepath.FromSlash(dir+"@v/v1.3.0.json"))
	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Remove(p+metaSuffix))
	before := e.snapshot(func(rel string) bool {
		return strings.HasSuffix(rel, "@v/v1.1.0.json") || strings.HasSuffix(rel, "@v/v1.2.0.json")
	})
	require.Len(t, before, 2)

	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.VersionsWritten.Load(), "only the never-computed version is computed, however old")
	assert.True(t, e.exists(dir+"@v/v1.3.0.json"))
	assert.Equal(t, before, e.snapshot(func(rel string) bool {
		return strings.HasSuffix(rel, "@v/v1.1.0.json") || strings.HasSuffix(rel, "@v/v1.2.0.json")
	}), "stored versions are adopted, not rewritten")
	var after IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(dir+"@index.json")), &after))
	assert.Len(t, after.Versions, 4)
	assert.Equal(t, "v1.3.0", after.Latest)
}

// countingStore counts per-version data file reads.
type countingStore struct {
	Store
	mu   sync.Mutex
	gets map[string]int
}

func (c *countingStore) Get(ctx context.Context, key string) ([]byte, error) {
	if strings.Contains(key, "/@v/") {
		c.mu.Lock()
		c.gets[key]++
		c.mu.Unlock()
	}
	return c.Store.Get(ctx, key)
}

func (c *countingStore) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, v := range c.gets {
		n += v
	}
	return n
}

func (c *countingStore) reset() {
	c.mu.Lock()
	c.gets = map[string]int{}
	c.mu.Unlock()
}

// versionGetsForOneNewVersion stores n versions, adds one, and returns the number of
// per-version file reads of that last run.
func versionGetsForOneNewVersion(t *testing.T, n int) int {
	t.Helper()
	const mod = "example.com/big"
	e := newEnv(t, mod)
	e.proxy.addMod("example.com/dep", "v1.0.0", "1.21")
	var versions []string
	add := func(i int) {
		v := fmt.Sprintf("v1.%d.0", i)
		versions = append(versions, v)
		e.proxy.addMod(mod, v, "1.21", "example.com/dep v1.0.0")
		e.proxy.setTime(mod, v, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(timeLayout))
		e.proxy.setList(mod, versions...)
	}
	for i := 0; i < n; i++ {
		add(i)
	}
	cs := &countingStore{Store: e.data, gets: map[string]int{}}
	e.override = cs
	_, err := e.run(0, true)
	require.NoError(t, err)

	add(n)
	cs.reset()
	st, err := e.run(0, true)
	require.NoError(t, err)
	require.EqualValues(t, 1, st.VersionsWritten.Load())
	require.Equal(t, n, st.VersionsExisting)
	return cs.total()
}

func TestCrawlOneNewVersionReadsOnlyConstantPerVersionFiles(t *testing.T) {
	small := versionGetsForOneNewVersion(t, 5)
	large := versionGetsForOneNewVersion(t, 60)
	assert.Equal(t, small, large, "reads must not grow with the number of stored versions")
	assert.LessOrEqual(t, large, 2, "previous release for the diff, nothing else (latest is the new build)")
}

func TestCrawlNoNewVersionReadsOnlyLatestPerSeed(t *testing.T) {
	e := newEnv(t, testRoot, "example.com/user")
	e.populate()
	e.proxy.setList("example.com/user", "v0.1.0")
	e.proxy.addMod("example.com/user", "v0.1.0", "1.21", testRoot+" v1.1.0")
	_, err := e.run(0, true)
	require.NoError(t, err)
	cs := &countingStore{Store: e.data, gets: map[string]int{}}
	e.override = cs
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.VersionsWritten.Load())
	assert.Equal(t, 2, cs.total(), "one read per seed, for used_by")
}

func TestCrawlModuleSetPersistsAndSurvivesLostState(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	want := []string{testGone, testDep, testRoot, "github.com/leaf/Pkg"}
	read := func() []string {
		var doc ModulesDoc
		require.NoError(t, json.Unmarshal([]byte(e.read(modulesKey)), &doc))
		return doc.Modules
	}
	// The latest version (v2.0.0+incompatible) has no dependency: only the stored set keeps the others.
	assert.Equal(t, want, read())
	_, err = e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, want, read(), "stored set carried over")

	p := filepath.Join(e.data.root, filepath.FromSlash(modulesKey))
	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Remove(p+metaSuffix))
	_, err = e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, want, read(), "a lost set is rebuilt from the stored files")
}

func TestCrawlSeedListFailureKeepsStoredReleasesInFeedAndIndex(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	e.proxy.setScript("/github.com/example/!root/@v/list", 500, 500, 500, 500, 500, 500, 500, 500, 500)
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.SeedsFailed.Load())
	var feed FeedDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/feed.json")), &feed))
	assert.Len(t, feed.Releases, 3, "a flaky proxy listing must not empty the feed")
	assert.True(t, e.exists("v1/sitemaps/hubs-1.xml"))
}

func TestCrawlCancelledContext(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := e.crawler(0, false).Run(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestCrawlBadSeedsFileIsFatal(t *testing.T) {
	e := newEnv(t, "not a module path")
	_, err := e.run(0, true)
	require.Error(t, err)
}

func TestCrawlCleansStaleTempsAtStart(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	require.NoError(t, writeFileAll(filepath.Join(e.data.root, "v1", "x", tmpPrefix+"123"), "partial"))
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, 1, st.TempsCleaned)
	noTempFiles(t, e.root)
}

func TestCrawlIndexUsedByAndSameAsPrevious(t *testing.T) {
	e := newEnv(t, testRoot, "example.com/user")
	e.populate()
	e.proxy.setList("example.com/user", "v0.1.0")
	e.proxy.addMod("example.com/user", "v0.1.0", "1.21", testRoot+" v1.1.0")
	e.proxy.setTime("example.com/user", "v0.1.0", "2024-04-01T00:00:00Z")
	// v1.2.0 equals v1.1.0 once the dependency set is compared.
	e.proxy.setList(testRoot, "v1.0.0", "v1.1.0", "v1.2.0", "v2.0.0+incompatible")
	e.proxy.addMod(testRoot, "v1.2.0", "1.21", testDep+" v1.0.0-RC.1", testGone+" v1.0.0")
	e.proxy.setTime(testRoot, "v1.2.0", "2024-02-15T00:00:00Z")
	_, err := e.run(0, true)
	require.NoError(t, err)

	var idx IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read(rootDir+"@index.json")), &idx))
	assert.Equal(t, "v2.0.0+incompatible", idx.Latest)
	var got []string
	for _, v := range idx.Versions {
		got = append(got, v.V)
	}
	assert.Equal(t, []string{"v2.0.0+incompatible", "v1.2.0", "v1.1.0", "v1.0.0"}, got, "semver descending")
	same := map[string]bool{}
	for _, v := range idx.Versions {
		same[v.V] = v.SameAsPrevious
	}
	assert.Equal(t, map[string]bool{"v2.0.0+incompatible": false, "v1.2.0": true, "v1.1.0": false, "v1.0.0": false}, same)
	assert.Equal(t, [][2]string{{"example.com/user", "v0.1.0"}}, idx.UsedBy, "user's latest selects Root")

	var userIdx IndexDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/modules/example.com/user/@index.json")), &userIdx))
	assert.Equal(t, "v0.1.0", userIdx.Latest)
	assert.Equal(t, [][2]string{}, userIdx.UsedBy)
	assert.False(t, e.exists("v1/modules/github.com/!dep/!lib/@index.json"), "deps-only modules get no index")
}

func TestCrawlBackportDoesNotChangeExistingDiff(t *testing.T) {
	e := newEnv(t, "example.com/m")
	p := e.proxy
	p.setList("example.com/m", "v1.0.0", "v1.1.0")
	p.addMod("example.com/m", "v1.0.0", "1.21")
	p.addMod("example.com/m", "v1.1.0", "1.21", "example.com/a v1.0.0")
	p.addMod("example.com/a", "v1.0.0", "1.21")
	p.setTime("example.com/m", "v1.0.0", "2024-01-01T00:00:00Z")
	p.setTime("example.com/m", "v1.1.0", "2024-03-01T00:00:00Z")
	_, err := e.run(0, true)
	require.NoError(t, err)
	before := e.read("v1/modules/example.com/m/@v/v1.1.0.json")

	// A v1.0.1 backport ships later, but published between: v1.1.0's file must not move.
	p.setList("example.com/m", "v1.0.0", "v1.0.1", "v1.1.0")
	p.addMod("example.com/m", "v1.0.1", "1.21", "example.com/a v1.0.0")
	p.setTime("example.com/m", "v1.0.1", "2024-04-01T00:00:00Z")
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.VersionsWritten.Load())
	assert.Equal(t, before, e.read("v1/modules/example.com/m/@v/v1.1.0.json"))
	d := e.doc("v1/modules/example.com/m/@v/v1.0.1.json")
	require.NotNil(t, d.Diff.Previous)
	assert.Equal(t, "v1.1.0", *d.Diff.Previous, "previous is by publish time, not semver")
}

// --- advisories and retractions ---

func TestCrawlAdvisoriesGlobalFile(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@"] = []string{"GO-2024-0002", "GO-2024-0001"}
	e.osv.byQuery[testRoot+"@"] = []string{"GO-2024-0001"}
	e.osv.vulns["GO-2024-0001"] = vulnJSON("GO-2024-0001", testDep, "1.0.0", "CVE-2024-0001")
	e.osv.vulns["GO-2024-0002"] = vulnJSON("GO-2024-0002", testDep, "1.0.1")
	st, err := e.run(0, false)
	require.NoError(t, err)
	assert.Equal(t, 2, st.AdvisoriesRaw)
	assert.Equal(t, 2, st.AdvisoriesDeduped)

	var doc AdvisoriesDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/advisories.json")), &doc))
	assert.Equal(t, "2026-12-21T00:00:00Z", doc.Fetched)
	a := doc.Advisories["GO-2024-0001"]
	assert.Equal(t, []string{"CVE-2024-0001"}, a.Aliases)
	assert.Equal(t, "summary of GO-2024-0001", a.Summary)
	assert.Equal(t, [][2]string{{"v0.0.0", "v1.0.0"}}, a.Modules[testDep])
	assert.NotContains(t, a.Modules, testRoot, "the record lists no range for Root")
	assert.Equal(t, []string{}, doc.Advisories["GO-2024-0002"].Aliases, "aliases serialize as [] not null")
}

func TestCrawlOSVZeroVulnsStillWritesFile(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, false)
	require.NoError(t, err)
	assert.Equal(t,
		`{"schema":1,"license":"CC-BY-4.0","attribution":"`+schemaAttribution+`","fetched":"2026-12-21T00:00:00Z","advisories":{}}`,
		e.read("v1/advisories.json"))
}

func TestCrawlOSVBatchFailureKeepsOldFile(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, false)
	require.NoError(t, err)
	before := e.read("v1/advisories.json")

	e.osv.batchHook = func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "down", http.StatusInternalServerError)
		return true
	}
	_, err = e.run(0, false)
	require.Error(t, err)
	assert.Equal(t, before, e.read("v1/advisories.json"))
}

func TestCrawlOSVDetailFailureKeepsOldFileAndFails(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@"] = []string{"GO-BROKEN"}
	e.osv.vulnCode["GO-BROKEN"] = 500
	_, err := e.run(0, false)
	require.Error(t, err)
	assert.False(t, e.exists("v1/advisories.json"), "no partial advisories file")
	assert.True(t, e.exists(rootDir+"@index.json"), "other files are still published")
}

func TestCrawlSkipOSVWritesNoAdvisories(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.False(t, e.exists("v1/advisories.json"))
	assert.Empty(t, e.osv.batchSize)
}

func TestCrawlRetractionsFromLatestGoMod(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.setLatest(testDep, "v1.0.5")
	e.proxy.addRawMod(testDep, "v1.0.5", "module github.com/Dep/Lib\n\nretract v1.0.1 // oops\nretract [v1.0.2, v1.0.4] // broken\n")
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.JSONEq(t,
		`{"schema":1,"license":"CC-BY-4.0","attribution":"`+schemaAttribution+`","modules":{"github.com/Dep/Lib":[["v1.0.1","v1.0.1","oops"],["v1.0.2","v1.0.4","broken"]]}}`,
		e.read("v1/retractions.json"))
}

func TestCrawlRetractionsTransientFailureKeepsOldFileAndFails(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.setScript("/github.com/!dep/!lib/@latest", 500, 500, 500, 500, 500, 500, 500, 500, 500, 500)
	_, err := e.run(0, true)
	require.Error(t, err)
	assert.False(t, e.exists("v1/retractions.json"))
}

func TestCrawlFeedStatsAndSitemapsWritten(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	var feed FeedDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/feed.json")), &feed))
	require.Len(t, feed.Releases, 3)
	assert.Equal(t, "v2.0.0+incompatible", feed.Releases[0].Version, "newest first")
	assert.True(t, e.exists("v1/stats/crawl-2026-W52.json"))
	assert.True(t, e.exists("v1/sitemaps/index.xml"))
	assert.True(t, e.exists("v1/sitemaps/hubs-1.xml"))
	assert.True(t, e.exists("v1/sitemaps/versions-2024-W01.xml"))
	assert.True(t, e.exists("v1/sitemaps/recent.xml"))
}
