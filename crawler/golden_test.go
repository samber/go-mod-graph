package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// -update rewrites the golden files from the current output; review the diff before committing.
var update = flag.Bool("update", false, "rewrite golden files")

// goldenFiles maps a golden file name to the data key it must match byte for byte.
var goldenFiles = map[string]string{
	"version-v1.0.0.json":  rootDir + "@v/v1.0.0.json",
	"version-v1.1.0.json":  rootDir + "@v/v1.1.0.json",
	"version-v1.2.0.json":  rootDir + "@v/v1.2.0.json",
	"index-root.json":      rootDir + "@index.json",
	"index-user.json":      "v1/modules/example.com/user/@index.json",
	"modules.json":         "v1/modules.json",
	"compare.json":         "v1/compare.json",
	"advisories.json":      "v1/advisories.json",
	"retractions.json":     "v1/retractions.json",
	"feed.json":            "v1/feed.json",
	"sitemap-hubs-1.xml":   "v1/sitemaps/hubs-1.xml",
	"sitemap-versions.xml": "v1/sitemaps/versions-2024-W05.xml",
	"sitemap-recent.xml":   "v1/sitemaps/recent.xml",
	"sitemap-index.xml":    "v1/sitemaps/index.xml",
}

// populateGolden is a small universe covering every file type: a seed with
// four releases (one identical to its predecessor), a second seed using the first,
// an advisory with an alias pair, an unfixed range, and a retraction.
func (e *env) populateGolden() {
	p := e.proxy
	p.setList(testRoot, "v1.0.0", "v1.1.0", "v1.2.0", "v2.0.0+incompatible")
	p.addMod(testRoot, "v1.0.0", "1.20", testDep+" v1.0.0-RC.1 // indirect")
	p.addMod(testRoot, "v1.1.0", "1.21", testDep+" v1.0.0-RC.1", testGone+" v1.0.0")
	p.addMod(testRoot, "v1.2.0", "1.21", testDep+" v1.0.0-RC.1", testGone+" v1.0.0")
	p.addMod(testRoot, "v2.0.0+incompatible", "")
	p.addMod(testDep, "v1.0.0-RC.1", "1.16", "github.com/leaf/Pkg v0.0.0-20210101000000-bbbbbbbbbbbb")
	p.addMod("github.com/leaf/Pkg", "v0.0.0-20210101000000-bbbbbbbbbbbb", "")
	p.setTime(testRoot, "v1.0.0", "2024-01-01T00:00:00Z")
	p.setTime(testRoot, "v1.1.0", "2024-01-29T00:00:00Z") // 2024-W05
	p.setTime(testRoot, "v1.2.0", "2024-01-30T00:00:00Z") // 2024-W05, same graph as v1.1.0
	p.setTime(testRoot, "v2.0.0+incompatible", "2024-03-01T00:00:00Z")

	p.setList("example.com/user", "v0.1.0")
	p.addMod("example.com/user", "v0.1.0", "1.21", testRoot+" v1.2.0")
	p.setTime("example.com/user", "v0.1.0", "2024-01-31T00:00:00Z")

	p.setLatest(testDep, "v1.0.5")
	p.addRawMod(testDep, "v1.0.5", "module github.com/Dep/Lib\n\nretract v1.0.1 // oops\nretract [v1.0.2, v1.0.4] // broken\n")

	o := e.osv
	o.byQuery[testDep+"@"] = []string{"GHSA-pair", "GO-2024-0001", "GO-2024-0100"}
	o.byQuery[testRoot+"@"] = []string{"GO-2024-0100"}
	o.vulns["GO-2024-0001"] = vulnJSON("GO-2024-0001", testDep, "1.0.0", "CVE-2024-1", "GHSA-pair")
	o.vulns["GHSA-pair"] = vulnJSON("GHSA-pair", testDep, "1.0.0", "CVE-2024-1", "GO-2024-0001")
	o.vulns["GO-2024-0100"] = `{"id":"GO-2024-0100","summary":"unfixed <flaw> & more","published":"2024-05-02T10:11:12.345Z","affected":[` +
		`{"package":{"name":"` + testDep + `","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0.5.0"}]}]},` +
		`{"package":{"name":"` + testRoot + `","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"1.2.0"},{"fixed":"1.3.0"}]}]}]}`
}

func goldenEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, testRoot, "example.com/user")
	e.populateGolden()
	e.purgeList, e.warmList = filepath.Join(e.root, "purge.txt"), filepath.Join(e.root, "warm.txt")
	e.compareFile = filepath.Join(e.root, "compare.txt")
	require.NoError(t, writeFileAll(e.compareFile, "example.com/user "+testRoot+"\n"+testRoot+" example.com/never\n"))
	_, err := e.run(0, false)
	require.NoError(t, err)
	return e
}

func TestGoldenFiles(t *testing.T) {
	e := goldenEnv(t)
	got := map[string]string{"purge-list.txt": mustRead(t, e.purgeList), "warm-list.txt": mustRead(t, e.warmList)}
	for name, key := range goldenFiles {
		got[name] = e.read(key)
	}
	for name, got := range got {
		path := filepath.Join("testdata", "golden", name)
		if *update {
			require.NoError(t, os.MkdirAll(filepath.Dir(path), dirMode))
			require.NoError(t, os.WriteFile(path, []byte(got), fileMode))
			continue
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err, "missing golden file; run: go test -run TestGoldenFiles -update")
		assert.Equal(t, string(want), got, name)
	}
}

// dataTree returns the plain content of every data file except the crawl stats
// (which holds durations) plus each file's stored metadata.
func dataTree(t *testing.T, e *env) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(e.data.root, func(p string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(e.data.root, p)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "v1/stats/") {
			return nil
		}
		raw, err := os.ReadFile(p)
		require.NoError(t, err)
		out[rel] = string(raw)
		return nil
	}))
	return out
}

func TestOutputIsByteDeterministic(t *testing.T) {
	a, b := goldenEnv(t), goldenEnv(t)
	first, second := dataTree(t, a), dataTree(t, b)
	require.NotEmpty(t, first)
	assert.Equal(t, first, second, "same input must give the same bytes, gzip and metadata included")
}

func TestVersionFilesAreCompactJSONInSchemaOrder(t *testing.T) {
	e := goldenEnv(t)
	got := e.read(rootDir + "@v/v1.0.0.json")
	assert.True(t, strings.HasPrefix(got, `{"schema":1,"license":"CC-BY-4.0","attribution":"`+schemaAttribution+`","module":"github.com/example/Root","version":"v1.0.0","time":"2024-01-01T00:00:00Z","go":"1.20","requires":[`))
	var compact bytes.Buffer
	require.NoError(t, json.Compact(&compact, []byte(got)))
	assert.Equal(t, compact.String(), got, "no insignificant whitespace")
	order := []string{`"requires"`, `"nodes"`, `"edges"`, `"stats"`, `"diff"`, `"layout"`}
	last := -1
	for _, k := range order {
		i := strings.Index(got, k)
		require.Greater(t, i, last, k)
		last = i
	}
}
