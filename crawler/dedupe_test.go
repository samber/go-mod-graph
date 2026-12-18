package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalIDs(t *testing.T) {
	vulns := map[string]*osvVuln{
		"GO-2024-0001":   {ID: "GO-2024-0001", Aliases: []string{"CVE-2024-1", "GHSA-aaaa"}},
		"GHSA-aaaa":      {ID: "GHSA-aaaa", Aliases: []string{"CVE-2024-1", "GO-2024-0001"}},
		"GHSA-only":      {ID: "GHSA-only", Aliases: []string{"CVE-2024-2"}},
		"GHSA-withdrawn": {ID: "GHSA-withdrawn", Withdrawn: "2024-02-01T00:00:00Z"},
		// Linked to GO-2024-0003 only through a shared CVE, and not by id.
		"GO-2024-0003": {ID: "GO-2024-0003", Aliases: []string{"CVE-2024-3"}},
		"GHSA-cve3":    {ID: "GHSA-cve3", Aliases: []string{"CVE-2024-3"}},
		// Two GO ids in one group: smallest wins.
		"GO-2024-0009": {ID: "GO-2024-0009", Aliases: []string{"CVE-2024-9"}},
		"GO-2024-0008": {ID: "GO-2024-0008", Aliases: []string{"CVE-2024-9"}},
		// GHSA-only group of two: smallest wins.
		"GHSA-b": {ID: "GHSA-b", Aliases: []string{"CVE-2024-5"}},
		"GHSA-a": {ID: "GHSA-a", Aliases: []string{"CVE-2024-5"}},
	}
	ids := []string{"GHSA-aaaa", "GO-2024-0001", "GHSA-only", "GHSA-withdrawn", "GHSA-cve3", "GO-2024-0003",
		"GO-2024-0009", "GO-2024-0008", "GHSA-b", "GHSA-a", "GO-2024-0001", "GHSA-unfetched"}
	got := canonicalIDs(ids, vulns)
	assert.Equal(t, map[string]string{
		"GO-2024-0001":   "GO-2024-0001",
		"GHSA-aaaa":      "GO-2024-0001",
		"GHSA-only":      "GHSA-only",
		"GO-2024-0003":   "GO-2024-0003",
		"GHSA-cve3":      "GO-2024-0003",
		"GO-2024-0009":   "GO-2024-0008",
		"GO-2024-0008":   "GO-2024-0008",
		"GHSA-a":         "GHSA-a",
		"GHSA-b":         "GHSA-a",
		"GHSA-unfetched": "GHSA-unfetched",
	}, got)
	assert.NotContains(t, got, "GHSA-withdrawn")
}

func TestCanonicalIDsEmpty(t *testing.T) {
	assert.Empty(t, canonicalIDs(nil, nil))
}

func TestCrawlOSVDedupesAliasPairsAndDropsWithdrawn(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@1.0.0-RC.1"] = []string{"GHSA-pair", "GO-2024-0001", "GHSA-only", "GHSA-gone"}
	e.osv.byQuery[testRoot+"@1.1.0"] = []string{"GHSA-pair"}
	e.osv.vulns["GO-2024-0001"] = vulnJSON("GO-2024-0001", testDep, "1.0.0", "CVE-2024-1", "GHSA-pair")
	e.osv.vulns["GHSA-pair"] = vulnJSON("GHSA-pair", testDep, "1.0.0", "CVE-2024-1", "GO-2024-0001")
	e.osv.vulns["GHSA-only"] = vulnJSON("GHSA-only", testDep, "1.0.2")
	e.osv.vulns["GHSA-gone"] = `{"id":"GHSA-gone","summary":"x","withdrawn":"2024-01-01T00:00:00Z"}`
	_, err := e.run(0, false)
	require.NoError(t, err)

	var doc OSVDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("github.com/!dep/!lib/@osv.json")), &doc))
	assert.Equal(t, map[string][]string{"v1.0.0-RC.1": {"GHSA-only", "GO-2024-0001"}}, doc.Versions)
	assert.Len(t, doc.Vulns, 2)
	assert.Contains(t, doc.Vulns, "GO-2024-0001")
	assert.Contains(t, doc.Vulns, "GHSA-only")
	assert.Equal(t, "v1.0.0", doc.Vulns["GO-2024-0001"].Fixed)

	// The root only saw the GHSA half of the pair: its group has no GO member in this module, so the GHSA id is kept.
	var rootDoc OSVDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("github.com/example/!root/@osv.json")), &rootDoc))
	assert.Equal(t, map[string][]string{"v1.1.0": {"GHSA-pair"}}, rootDoc.Versions)
}

func TestCrawlOSVAllWithdrawnWritesEmptyMaps(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@1.0.0-RC.1"] = []string{"GHSA-gone"}
	e.osv.vulns["GHSA-gone"] = `{"id":"GHSA-gone","withdrawn":"2024-01-01T00:00:00Z"}`
	_, err := e.run(0, false)
	require.NoError(t, err)
	assert.Equal(t, `{"fetched":"2026-12-21T00:00:00Z","vulns":{},"versions":{}}`, e.read("github.com/!dep/!lib/@osv.json"))
}

func TestCleanTempsRemovesOnlyTempFiles(t *testing.T) {
	s := NewStore(t.TempDir())
	keep := filepath.Join(s.root, "a", "go.mod")
	_, err := s.WriteImmutable(keep, []byte("module a"))
	require.NoError(t, err)
	for _, p := range []string{
		filepath.Join(s.root, tmpPrefix+"1"),
		filepath.Join(s.root, "a", "@v", "v1.0.0", tmpPrefix+"2"),
	} {
		require.NoError(t, writeFileAll(p, "partial"))
	}
	n, err := s.CleanTemps()
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	noTempFiles(t, s.root)
	ok, err := Exists(keep)
	require.NoError(t, err)
	assert.True(t, ok)

	n, err = s.CleanTemps()
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestCleanTempsMissingDataDir(t *testing.T) {
	n, err := NewStore(filepath.Join(t.TempDir(), "absent")).CleanTemps()
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestCrawlCleansStaleTempsAtStart(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	require.NoError(t, writeFileAll(filepath.Join(e.data, "github.com", "x", tmpPrefix+"123"), "partial"))
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.Equal(t, 1, st.TempsCleaned)
	noTempFiles(t, e.data)
}

func writeFileAll(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), fileMode)
}
