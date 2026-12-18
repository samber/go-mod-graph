package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testRoot = "github.com/example/Root" // uppercase on purpose: exercises '!' escaping
	testDep  = "github.com/Dep/Lib"
	testGone = "example.com/gone"
)

type env struct {
	t     *testing.T
	proxy *fakeProxy
	osv   *fakeOSV
	data  string
}

func newEnv(t *testing.T, seeds ...string) *env {
	t.Helper()
	e := &env{t: t, proxy: newFakeProxy(t), osv: newFakeOSV(t), data: t.TempDir()}
	require.NoError(t, os.WriteFile(filepath.Join(e.data, "seeds.txt"), []byte(strings.Join(seeds, "\n")+"\n"), fileMode))
	return e
}

func (e *env) run(maxNew int, skipOSV bool) (*Stats, error) {
	e.t.Helper()
	cfg := Config{DataDir: e.data, SeedsFile: filepath.Join(e.data, "seeds.txt"), Concurrency: 4, MaxNewGraphs: maxNew, SkipOSV: skipOSV}
	c := NewCrawler(cfg, NewProxy(e.proxy.srv.URL, testHTTP), NewOSV(e.osv.srv.URL, testHTTP), func() time.Time { return fixedNow })
	return c.Run(context.Background())
}

func (e *env) read(rel string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.data, filepath.FromSlash(rel)))
	require.NoError(e.t, err, rel)
	return string(b)
}

func (e *env) exists(rel string) bool {
	e.t.Helper()
	ok, err := Exists(filepath.Join(e.data, filepath.FromSlash(rel)))
	require.NoError(e.t, err)
	return ok
}

// snapshot maps relative path -> content+mtime for every file under data except mutable ones.
func (e *env) snapshot(include func(rel string) bool) map[string]string {
	e.t.Helper()
	out := map[string]string{}
	require.NoError(e.t, filepath.WalkDir(e.data, func(p string, d fs.DirEntry, err error) error {
		require.NoError(e.t, err)
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(e.data, p)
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

func immutableOnly(rel string) bool {
	return !strings.HasSuffix(rel, fileOSV) && !strings.HasSuffix(rel, "seeds.txt")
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
}

func TestCrawlEndToEnd(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	st, err := e.run(0, true)
	require.NoError(t, err)

	assert.Equal(t, 3, st.RootVersions, "stable releases only: pre-release and pseudo-version skipped")
	assert.EqualValues(t, 3, st.GraphsWritten.Load())
	assert.EqualValues(t, 0, st.GraphsFailed.Load())

	root := "github.com/example/!root/@v/"
	for _, v := range []string{"v1.0.0", "v1.1.0", "v2.0.0+incompatible"} {
		for _, f := range []string{fileGoMod, fileInfo, fileGraph} {
			assert.True(t, e.exists(root+v+"/"+f), v+"/"+f)
		}
	}
	assert.False(t, e.exists(root+"v1.2.0-!rc.1"), "pre-release root must not be crawled")
	assert.False(t, e.exists(root+"v0.0.0-20200101000000-aaaaaaaaaaaa"), "pseudo-version root must not be crawled")

	assert.Equal(t,
		`{"v":1,"go":"1.20","nodes":[["github.com/example/Root","v1.0.0"],["github.com/Dep/Lib","v1.0.0-RC.1"],["github.com/leaf/Pkg","v0.0.0-20210101000000-bbbbbbbbbbbb"]],"edges":[[0,1],[1,2]]}`,
		e.read("github.com/example/!root/@v/v1.0.0/graph.json"))

	// Missing dependency go.mod is recorded, not fatal.
	assert.Equal(t,
		`{"v":1,"go":"1.21","nodes":[["github.com/example/Root","v1.1.0"],["example.com/gone","v1.0.0"],["github.com/Dep/Lib","v1.0.0-RC.1"],["github.com/leaf/Pkg","v0.0.0-20210101000000-bbbbbbbbbbbb"]],"edges":[[0,1],[0,2],[2,3]],"errors":[["example.com/gone","v1.0.0","404"]]}`,
		e.read("github.com/example/!root/@v/v1.1.0/graph.json"))
	assert.Equal(t, "", mustJSON(t, e.read(root+"v2.0.0+incompatible/graph.json")).Go)

	// Deps get go.mod + info.json, never graph.json; paths/versions escaped.
	dep := "github.com/!dep/!lib/@v/v1.0.0-!r!c.1/"
	assert.True(t, e.exists(dep+fileGoMod))
	assert.True(t, e.exists(dep+fileInfo))
	assert.False(t, e.exists(dep+fileGraph))
	assert.False(t, e.exists("example.com/gone/@v/v1.0.0/go.mod"))

	// Files hold the raw proxy bytes.
	assert.Equal(t, e.proxy.files["/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"], e.read(dep+fileGoMod))
	assert.JSONEq(t, `{"Version":"v1.0.0-RC.1","Time":"2024-01-02T03:04:05Z"}`, e.read(dep+fileInfo))

	// Uppercase never reaches the proxy or the disk.
	for _, p := range e.proxy.allPaths() {
		assert.NotRegexp(t, `[A-Z]`, p, "unescaped uppercase in request path")
	}
	require.NoError(t, filepath.WalkDir(e.data, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(e.data, p)
		if strings.HasPrefix(rel, "github.com") {
			assert.NotRegexp(t, `[A-Z]`, rel, "unescaped uppercase on disk")
		}
		return err
	}))
}

func mustJSON(t *testing.T, s string) Graph {
	t.Helper()
	var g Graph
	require.NoError(t, json.Unmarshal([]byte(s), &g))
	return g
}

func TestCrawlSecondRunWritesNothingImmutable(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, false)
	require.NoError(t, err)
	before := e.snapshot(immutableOnly)
	require.NotEmpty(t, before)
	proxyModHits := e.proxy.hitsWithSuffix(".mod") + e.proxy.hitsWithSuffix(".info")

	// Age the files so any rewrite would show in the mtime.
	old := time.Now().Add(-72 * time.Hour).Truncate(time.Second)
	for rel := range before {
		require.NoError(t, os.Chtimes(filepath.Join(e.data, filepath.FromSlash(rel)), old, old))
	}
	before = e.snapshot(immutableOnly)

	st, err := e.run(0, false)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.GraphsWritten.Load())
	assert.EqualValues(t, 0, st.ImmutableWritten)
	assert.Equal(t, 3, st.GraphsExisting)
	assert.Equal(t, before, e.snapshot(immutableOnly), "immutable files changed")
	assert.Equal(t, proxyModHits, e.proxy.hitsWithSuffix(".mod")+e.proxy.hitsWithSuffix(".info"), "second run must not refetch files")
	assert.Positive(t, st.OSVWritten, "@osv.json is rewritten each run")
}

func TestCrawlExistingFileWinsOverProxy(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	// A pre-existing dep go.mod (even one the proxy would disagree with) is trusted and never overwritten.
	pre := "module github.com/Dep/Lib\n\nrequire github.com/other/Thing v1.0.0\n"
	path := filepath.Join(e.data, "github.com/!dep/!lib/@v/v1.0.0-!r!c.1/go.mod")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), dirMode))
	require.NoError(t, os.WriteFile(path, []byte(pre), fileMode))
	e.proxy.addMod("github.com/other/Thing", "v1.0.0", "")

	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, pre, e.read("github.com/!dep/!lib/@v/v1.0.0-!r!c.1/go.mod"))
	assert.Contains(t, e.read("github.com/example/!root/@v/v1.0.0/graph.json"), "github.com/other/Thing")
	assert.Equal(t, 0, e.proxy.hitCount("/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"))
}

func TestCrawlTransientFailureWritesNoGraphThenRecovers(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	depMod := "/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"
	e.proxy.setScript(depMod, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500, 500)

	st, err := e.run(0, true)
	require.NoError(t, err, "per-module fetch errors are not fatal")
	assert.EqualValues(t, 2, st.GraphsFailed.Load(), "v1.0.0 and v1.1.0 both need the dep")
	assert.EqualValues(t, 1, st.GraphsWritten.Load(), "the +incompatible root has no deps")
	assert.False(t, e.exists("github.com/example/!root/@v/v1.0.0/graph.json"), "no graph may record a transient failure")
	assert.False(t, e.exists("github.com/example/!root/@v/v1.1.0/graph.json"))

	e.proxy.setScript(depMod) // proxy healthy again
	st, err = e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.GraphsWritten.Load())
	assert.True(t, e.exists("github.com/example/!root/@v/v1.0.0/graph.json"))
}

func TestCrawlMalformedDepGoModRecordedAndKept(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.setFile("/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod", "module\x00 (((")
	_, err := e.run(0, true)
	require.NoError(t, err)
	g := mustJSON(t, e.read("github.com/example/!root/@v/v1.0.0/graph.json"))
	assert.Equal(t, [][3]string{{testDep, "v1.0.0-RC.1", "malformed"}}, g.Errors)
	assert.Equal(t, "module\x00 (((", e.read("github.com/!dep/!lib/@v/v1.0.0-!r!c.1/go.mod"), "raw bytes kept")
}

func TestCrawlInfoMissingForDepIsNotFatal(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.delete("/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.info")
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.True(t, e.exists("github.com/example/!root/@v/v1.0.0/graph.json"))
	assert.False(t, e.exists("github.com/!dep/!lib/@v/v1.0.0-!r!c.1/info.json"))
}

func TestCrawlRootInfoMissingSkipsVersion(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.proxy.delete("/github.com/example/!root/@v/v1.0.0.info")
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.GraphsFailed.Load())
	assert.False(t, e.exists("github.com/example/!root/@v/v1.0.0/graph.json"))
	assert.True(t, e.exists("github.com/example/!root/@v/v1.1.0/graph.json"))
}

func TestCrawlSeedFailuresAreNotFatal(t *testing.T) {
	e := newEnv(t, "example.com/missing", testRoot, "example.com/broken")
	e.populate()
	e.proxy.setScript("/example.com/broken/@v/list", 500, 500, 500, 500, 500, 500)
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.SeedsFailed.Load())
	assert.EqualValues(t, 3, st.GraphsWritten.Load())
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
	assert.True(t, e.exists("example.com/solo/@v/v1.3.0/graph.json"))
	assert.False(t, e.exists("example.com/prerelease"))
	assert.False(t, e.exists("example.com/onlypre"))
	assert.EqualValues(t, 0, st.SeedsFailed.Load(), "skipping a module without stable release is not a failure")
}

func TestCrawlMaxNewGraphs(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	st, err := e.run(1, true)
	require.NoError(t, err)
	assert.EqualValues(t, 1, st.GraphsWritten.Load())
	st, err = e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.GraphsWritten.Load())
	assert.Equal(t, 1, st.GraphsExisting)
}

func TestCrawlInterruptedLeavesGraphlessVersionRetried(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	// Simulate a crash after go.mod/info were written but before graph.json.
	dir := filepath.Join(e.data, "github.com/example/!root/@v/v1.0.0")
	require.NoError(t, os.MkdirAll(dir, dirMode))
	require.NoError(t, os.WriteFile(filepath.Join(dir, fileGoMod), []byte(e.proxy.files["/github.com/example/!root/@v/v1.0.0.mod"]), fileMode))
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 3, st.GraphsWritten.Load())
}

func TestCrawlCancelledContext(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := Config{DataDir: e.data, SeedsFile: filepath.Join(e.data, "seeds.txt"), Concurrency: 2}
	c := NewCrawler(cfg, NewProxy(e.proxy.srv.URL, testHTTP), NewOSV(e.osv.srv.URL, testHTTP), time.Now)
	_, err := c.Run(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestCrawlBadSeedsFileIsFatal(t *testing.T) {
	e := newEnv(t, "not a module path")
	_, err := e.run(0, true)
	require.Error(t, err)
}

// --- OSV integration ---

func TestCrawlOSVZeroVulnsStillWritesFile(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, false)
	require.NoError(t, err)
	for _, m := range []string{"github.com/example/!root", "github.com/!dep/!lib", "github.com/leaf/!pkg"} {
		assert.Equal(t, `{"fetched":"2026-12-21T00:00:00Z","vulns":{},"versions":{}}`, e.read(m+"/@osv.json"), m)
	}
}

func TestCrawlOSVWithVulns(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@1.0.0-RC.1"] = []string{"GO-2024-0002", "GO-2024-0001"}
	e.osv.byQuery[testRoot+"@1.1.0"] = []string{"GO-2024-0001"}
	e.osv.vulns["GO-2024-0001"] = vulnJSON("GO-2024-0001", testDep, "1.0.0", "CVE-2024-0001")
	e.osv.vulns["GO-2024-0002"] = vulnJSON("GO-2024-0002", testDep, "1.0.1")
	_, err := e.run(0, false)
	require.NoError(t, err)

	var doc OSVDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("github.com/!dep/!lib/@osv.json")), &doc))
	assert.Equal(t, map[string][]string{"v1.0.0-RC.1": {"GO-2024-0001", "GO-2024-0002"}}, doc.Versions)
	assert.Equal(t, OSVVuln{Summary: "summary of GO-2024-0001", Aliases: []string{"CVE-2024-0001"}, Fixed: "v1.0.0"}, doc.Vulns["GO-2024-0001"])
	assert.Equal(t, []string{}, doc.Vulns["GO-2024-0002"].Aliases, "aliases serialize as [] not null")

	// Root module: its own vuln, fixed unknown for it since the record lists another module.
	var rootDoc OSVDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("github.com/example/!root/@osv.json")), &rootDoc))
	assert.Equal(t, map[string][]string{"v1.1.0": {"GO-2024-0001"}}, rootDoc.Versions)
	assert.Equal(t, "", rootDoc.Vulns["GO-2024-0001"].Fixed)
}

func TestCrawlOSVBatchFailureKeepsOldFiles(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, false)
	require.NoError(t, err)
	before := e.read("github.com/!dep/!lib/@osv.json")

	e.osv.batchHook = func(w http.ResponseWriter, r *http.Request) bool {
		http.Error(w, "down", http.StatusInternalServerError)
		return true
	}
	_, err = e.run(0, false)
	require.Error(t, err)
	assert.Equal(t, before, e.read("github.com/!dep/!lib/@osv.json"))
}

func TestCrawlOSVDetailFailureSkipsOnlyAffectedModules(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@1.0.0-RC.1"] = []string{"GO-BROKEN"}
	e.osv.vulnCode["GO-BROKEN"] = 500
	st, err := e.run(0, false)
	require.Error(t, err)
	assert.Equal(t, 1, st.OSVFailed)
	assert.False(t, e.exists("github.com/!dep/!lib/@osv.json"))
	assert.True(t, e.exists("github.com/example/!root/@osv.json"))
}

func TestCrawlSkipOSVWritesNoOSVFile(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.False(t, e.exists("github.com/example/!root/@osv.json"))
	assert.Empty(t, e.osv.batchSize)
}
