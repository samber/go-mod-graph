package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Walk universe (seed A):
//
//	A v1.0.0 -> B v1.0.0
//	B v0.9.0 -> F v1.0.0          (only an old version of B pulls F)
//	B v1.0.0 -> C v1.0.0
//	B v1.1.0 -> C v1.0.0, D v1.0.0 (A selects B v1.0.0, so D hides in B's newer version)
//	C v1.0.0 -> B v1.0.0          (cycle B <-> C)
//	D v1.0.0 -> E v1.0.0
//
// Min distance from the seed over "appears in a graph of" (transitive: the graph of B v1.1.0 holds D and E): A 0, B 1, C 1, D 2, E 2, F 2.
const (
	wA = "example.com/a"
	wB = "example.com/b"
	wC = "example.com/c"
	wD = "example.com/d"
	wE = "example.com/e"
	wF = "example.com/f"
)

func (e *env) populateWalk() {
	p := e.proxy
	add := func(mod, ver, ts string, reqs ...string) {
		p.addMod(mod, ver, "1.21", reqs...)
		p.setTime(mod, ver, ts)
	}
	add(wA, "v1.0.0", "2024-01-01T00:00:00Z", wB+" v1.0.0")
	add(wB, "v0.9.0", "2023-01-01T00:00:00Z", wF+" v1.0.0")
	add(wB, "v1.0.0", "2024-01-01T00:00:00Z", wC+" v1.0.0")
	add(wB, "v1.1.0", "2024-02-01T00:00:00Z", wC+" v1.0.0", wD+" v1.0.0")
	add(wC, "v1.0.0", "2024-01-01T00:00:00Z", wB+" v1.0.0")
	add(wD, "v1.0.0", "2024-01-01T00:00:00Z", wE+" v1.0.0")
	add(wE, "v1.0.0", "2024-01-01T00:00:00Z")
	add(wF, "v1.0.0", "2024-01-01T00:00:00Z")
	p.setList(wA, "v1.0.0")
	p.setList(wB, "v0.9.0", "v1.0.0", "v1.1.0")
	p.setList(wC, "v1.0.0")
	p.setList(wD, "v1.0.0")
	p.setList(wE, "v1.0.0")
	p.setList(wF, "v1.0.0")
}

func (e *env) catalog() map[string]CatalogRow {
	e.t.Helper()
	var doc CatalogDoc
	require.NoError(e.t, json.Unmarshal([]byte(e.read(catalogKey)), &doc))
	out := map[string]CatalogRow{}
	for i, r := range doc.Modules {
		out[r.Module] = r
		if i > 0 {
			require.Less(e.t, doc.Modules[i-1].Module, r.Module, "catalog sorted by module")
		}
	}
	return out
}

func TestWalkReachesFixedPointWithMinDepths(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.Empty(t, st.CapHit)
	assert.Equal(t, map[int]int{0: 1, 1: 2, 2: 3}, st.PerDepth)
	assert.Equal(t, 6, st.ModulesTotal)
	assert.Equal(t, 6, st.ModulesComputed)
	assert.EqualValues(t, 8, st.VersionsWritten.Load())

	cat := e.catalog()
	want := map[string]CatalogRow{
		wA: {wA, "v1.0.0", 1, true, 0, ""},
		wB: {wB, "v1.1.0", 3, false, 1, ""},
		wC: {wC, "v1.0.0", 1, false, 1, ""}, // in A's graph (depth 1) and B's (depth 2): min wins
		wD: {wD, "v1.0.0", 1, false, 2, ""}, // only via B v1.1.0
		wE: {wE, "v1.0.0", 1, false, 2, ""}, // in the graph of B v1.1.0 through D
		wF: {wF, "v1.0.0", 1, false, 2, ""}, // only via B v0.9.0, an old version
	}
	require.Len(t, cat, len(want))
	for m, w := range want {
		got := cat[m]
		assert.NotEmpty(t, got.LastCrawled, m)
		got.LastCrawled = ""
		assert.Equal(t, w, got, m)
	}
	// Every computed module has the same pages as a seed.
	for _, m := range []string{wA, wB, wC, wD, wE, wF} {
		assert.True(t, e.exists("v1/modules/"+m[len("example.com/"):]+"/@index.json") || e.exists("v1/modules/"+m+"/@index.json"), m)
	}
}

func TestWalkUsedByCountsComputedModulesLatest(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	_, err := e.run(0, true)
	require.NoError(t, err)
	idx := func(m string) IndexDoc {
		var d IndexDoc
		require.NoError(t, json.Unmarshal([]byte(e.read("v1/modules/"+m+"/@index.json")), &d))
		return d
	}
	assert.Equal(t, [][2]string{{wA, "v1.0.0"}, {wC, "v1.0.0"}}, idx(wB).UsedBy)
	assert.Equal(t, 2, idx(wB).UsedByCount)
	assert.Equal(t, [][2]string{{wA, "v1.0.0"}, {wB, "v1.1.0"}}, idx(wC).UsedBy)
	assert.Equal(t, [][2]string{{wB, "v1.1.0"}}, idx(wD).UsedBy)
	assert.Equal(t, [][2]string{{wB, "v1.1.0"}, {wD, "v1.0.0"}}, idx(wE).UsedBy)
	assert.Equal(t, [][2]string{}, idx(wF).UsedBy, "B's latest no longer pulls F")
	assert.Equal(t, 0, idx(wF).UsedByCount)
}

func TestUsedByCapKeepsFirstSortedAndTheRealCount(t *testing.T) {
	var users [][2]string
	for i := 0; i < usedByCap+5; i++ {
		users = append(users, [2]string{fmt.Sprintf("example.com/u%05d", i), "v1.0.0"})
	}
	doc := buildIndex("example.com/m", nil, users)
	assert.Len(t, doc.UsedBy, usedByCap)
	assert.Equal(t, usedByCap+5, doc.UsedByCount)
	assert.Equal(t, "example.com/u00000", doc.UsedBy[0][0])
	assert.Equal(t, fmt.Sprintf("example.com/u%05d", usedByCap-1), doc.UsedBy[usedByCap-1][0])
}

func TestWalkMaxDepthRecordsButDoesNotCompute(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	e.maxDepth = 1
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, capMaxDepth, st.CapHit)
	assert.Equal(t, map[int]int{0: 1, 1: 2}, st.PerDepth)
	assert.Equal(t, 3, st.ModulesDeferred, "D, E and F are known but beyond the cap")
	cat := e.catalog()
	assert.Len(t, cat, 6)
	assert.Equal(t, CatalogRow{Module: wD, Depth: 2}, cat[wD])
	assert.Equal(t, CatalogRow{Module: wF, Depth: 2}, cat[wF])
	assert.Equal(t, CatalogRow{Module: wE, Depth: 2}, cat[wE])
	assert.False(t, e.exists("v1/modules/"+wD+"/@index.json"))

	// Raising the cap resumes: only the missing modules are computed.
	e.maxDepth = 0
	st, err = e.run(0, true)
	require.NoError(t, err)
	assert.Empty(t, st.CapHit)
	assert.EqualValues(t, 3, st.VersionsWritten.Load(), "D, E and F")
	assert.Len(t, e.catalog(), 6)
}

func TestWalkMaxModulesCutsFarthestFirst(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	e.maxModules = 2
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, capMaxModules, st.CapHit)
	assert.Equal(t, map[int]int{0: 1, 1: 1}, st.PerDepth, "A, then B (path order inside depth 1)")
	cat := e.catalog()
	assert.Equal(t, 3, cat[wB].VersionCount, "all versions of a computed module")
	for _, m := range []string{wC, wD, wE, wF} {
		assert.Equal(t, 0, cat[m].VersionCount, m)
		assert.Equal(t, "", cat[m].Latest, m)
	}
	assert.Equal(t, 4, st.ModulesDeferred)
}

func TestWalkMaxNewVersionsStopsDeterministically(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	st, err := e.run(2, true)
	require.NoError(t, err)
	assert.Equal(t, capMaxNewVersions, st.CapHit)
	assert.EqualValues(t, 2, st.VersionsWritten.Load())
	assert.True(t, e.exists("v1/modules/"+wA+"/@v/v1.0.0.json"))
	assert.True(t, e.exists("v1/modules/"+wB+"/@v/v0.9.0.json"), "first pending version in (depth, module, version) order")
	assert.False(t, e.exists("v1/modules/"+wB+"/@v/v1.0.0.json"))
	cat := e.catalog()
	assert.Contains(t, cat, wF, "F was discovered through B v0.9.0")
	assert.NotContains(t, cat, wD, "B v1.1.0 was never computed")
}

func TestWalkIsDeterministicWhateverTheConcurrency(t *testing.T) {
	trees := make([]map[string]string, 0, 3)
	for _, conc := range []int{1, 3, 16} {
		e := newEnv(t, wA)
		e.populateWalk()
		e.concurrency = conc
		_, err := e.run(0, true)
		require.NoError(t, err)
		trees = append(trees, dataTree(t, e))
	}
	require.NotEmpty(t, trees[0])
	assert.Equal(t, trees[0], trees[1])
	assert.Equal(t, trees[0], trees[2])
}

func TestWalkCappedRunsAreDeterministicToo(t *testing.T) {
	var trees []map[string]string
	for _, conc := range []int{1, 8} {
		e := newEnv(t, wA)
		e.populateWalk()
		e.concurrency = conc
		_, err := e.run(4, true)
		require.NoError(t, err)
		trees = append(trees, dataTree(t, e))
	}
	assert.Equal(t, trees[0], trees[1])
}

func TestWalkIncrementalSecondRunComputesNothing(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	_, err := e.run(0, true)
	require.NoError(t, err)
	before := e.snapshot(versionFiles)

	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.VersionsWritten.Load())
	assert.Equal(t, st.RootVersions, st.VersionsExisting)
	assert.Equal(t, before, e.snapshot(versionFiles))

	// A new release of a deep module is picked up, and what it pulls joins the walk.
	e.proxy.addMod(wD, "v1.1.0", "1.21", wE+" v1.0.0", "example.com/g v1.0.0")
	e.proxy.setTime(wD, "v1.1.0", "2024-03-01T00:00:00Z")
	e.proxy.setList(wD, "v1.0.0", "v1.1.0")
	e.proxy.addMod("example.com/g", "v1.0.0", "1.21")
	e.proxy.setList("example.com/g", "v1.0.0")
	st, err = e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 2, st.VersionsWritten.Load(), "D v1.1.0 and the new module G")
	cat := e.catalog()
	assert.Equal(t, CatalogRow{Module: "example.com/g", Latest: "v1.0.0", VersionCount: 1, Depth: 3, LastCrawled: cat["example.com/g"].LastCrawled}, cat["example.com/g"])
	assert.Equal(t, "v1.1.0", cat[wD].Latest)
	assert.Equal(t, 2, cat[wD].VersionCount)
}

func TestWalkSeedRemovedFromFileBecomesDependency(t *testing.T) {
	e := newEnv(t, wA, wB)
	e.populateWalk()
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.True(t, e.catalog()[wB].Seed)
	assert.Equal(t, 0, e.catalog()[wB].Depth)

	require.NoError(t, writeFileAll(e.seedsFile, wA+"\n"))
	_, err = e.run(0, true)
	require.NoError(t, err)
	assert.False(t, e.catalog()[wB].Seed)
	assert.GreaterOrEqual(t, e.catalog()[wB].Depth, 1)
}

func TestDiscoverKeepsMinimumDepth(t *testing.T) {
	c := &Crawler{mods: map[string]*moduleState{}}
	c.discover("example.com/x", 3)
	c.discover("example.com/x", 2)
	c.discover("example.com/x", 4)
	assert.Equal(t, 2, c.mods["example.com/x"].depth)
	assert.False(t, c.mods["example.com/x"].seed)
}

func TestCatalogBytesAreCompactAndOrdered(t *testing.T) {
	doc := CatalogDoc{Envelope: newEnvelope(), Generated: "2026-12-21T03:30:00Z", Modules: []CatalogRow{
		{"example.com/a", "v1.2.0", 3, true, 0, "2026-12-21T03:12:00Z"},
		{"example.com/b", "", 0, false, 4, ""},
	}}
	out, err := marshalCompact(doc)
	require.NoError(t, err)
	assert.Equal(t, `{"schema":1,"license":"CC-BY-4.0","attribution":"`+schemaAttribution+`","generated":"2026-12-21T03:30:00Z","modules":[`+
		`["example.com/a","v1.2.0",3,true,0,"2026-12-21T03:12:00Z"],["example.com/b","",0,false,4,""]]}`, string(out))
	var back CatalogDoc
	require.NoError(t, json.Unmarshal(out, &back))
	assert.Equal(t, doc, back)
}

func TestCompareKeepsOnlyComputedPairsOrderedAndSorted(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	e.maxDepth = 1 // A, B, C computed; D, E, F known only
	require.NoError(t, writeFileAll(filepath.Join(e.root, "compare.txt"),
		"# curated\n"+wC+" "+wB+"\n"+wA+" "+wB+" # reversed pair below is the same\n"+wB+" "+wA+"\n"+wA+" "+wD+"\n"+wA+" "+wA+"\n"+wA+" example.com/unknown\n"))
	e.compareFile = filepath.Join(e.root, "compare.txt")
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t,
		`{"schema":1,"license":"CC-BY-4.0","attribution":"`+schemaAttribution+`","pairs":[["example.com/a","example.com/b"],["example.com/b","example.com/c"]]}`,
		e.read("v1/compare.json"))
}

func TestCompareWithoutFileIsEmptyAndBadFileFails(t *testing.T) {
	e := newEnv(t, wA)
	e.populateWalk()
	_, err := e.run(0, true)
	require.NoError(t, err)
	assert.Contains(t, e.read("v1/compare.json"), `"pairs":[]`)

	require.NoError(t, writeFileAll(filepath.Join(e.root, "bad.txt"), "only-one-field\n"))
	e.compareFile = filepath.Join(e.root, "bad.txt")
	_, err = e.run(0, true)
	require.Error(t, err)
	e.compareFile = filepath.Join(e.root, "missing.txt")
	_, err = e.run(0, true)
	require.Error(t, err)
}
