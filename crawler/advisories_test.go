package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionRanges(t *testing.T) {
	cases := []struct {
		name   string
		events []osvEvent
		want   [][2]string
	}{
		{"introduced zero and fixed", []osvEvent{{Introduced: "0"}, {Fixed: "0.52.0"}}, [][2]string{{"v0.0.0", "v0.52.0"}}},
		{"unfixed", []osvEvent{{Introduced: "1.2.0"}}, [][2]string{{"v1.2.0", ""}}},
		{"two ranges", []osvEvent{{Introduced: "0"}, {Fixed: "1.0.1"}, {Introduced: "2.0.0"}, {Fixed: "2.0.3"}}, [][2]string{{"v0.0.0", "v1.0.1"}, {"v2.0.0", "v2.0.3"}}},
		{"second range unfixed", []osvEvent{{Introduced: "0"}, {Fixed: "1.0.1"}, {Introduced: "2.0.0"}}, [][2]string{{"v0.0.0", "v1.0.1"}, {"v2.0.0", ""}}},
		{"last affected is unfixed", []osvEvent{{Introduced: "1.0.0"}, {LastAffected: "1.4.0"}}, [][2]string{{"v1.0.0", ""}}},
		{"fixed without introduced is ignored", []osvEvent{{Fixed: "1.0.0"}}, nil},
		{"v prefix kept once", []osvEvent{{Introduced: "v1.0.0"}, {Fixed: "v1.1.0"}}, [][2]string{{"v1.0.0", "v1.1.0"}}},
		{"none", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, versionRanges(c.events))
		})
	}
}

func TestOSVRangesForOnlyThisGoModule(t *testing.T) {
	var v osvVuln
	require.NoError(t, json.Unmarshal([]byte(vulnJSON("GO-1", "example.com/a", "1.9.1")), &v))
	assert.Equal(t, [][2]string{{"v0.0.0", "v1.9.1"}}, v.rangesFor("example.com/a"))
	assert.Equal(t, [][2]string{{"v0.0.0", "v9.9.9"}}, v.rangesFor("other/mod"))
	assert.Empty(t, v.rangesFor("unrelated/mod"))
}

func TestOSVRangesForUnfixedAndMultipleRanges(t *testing.T) {
	body := `{"id":"GO-2","affected":[{"package":{"name":"example.com/a","ecosystem":"Go"},"ranges":[` +
		`{"type":"SEMVER","events":[{"introduced":"1.5.0"},{"fixed":"1.5.2"},{"introduced":"2.0.0"}]},` +
		`{"type":"GIT","events":[{"introduced":"abc"}]}]}]}`
	var v osvVuln
	require.NoError(t, json.Unmarshal([]byte(body), &v))
	assert.Equal(t, [][2]string{{"v1.5.0", "v1.5.2"}, {"v2.0.0", ""}}, v.rangesFor("example.com/a"), "GIT ranges ignored, open range = unfixed")
}

func TestCrawlAdvisoriesUnfixed(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@1.0.0-RC.1"] = []string{"GO-2024-0100"}
	e.osv.vulns["GO-2024-0100"] = `{"id":"GO-2024-0100","summary":"no fix","published":"2024-05-02T10:11:12.345Z","affected":[` +
		`{"package":{"name":"` + testDep + `","ecosystem":"Go"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]}`
	_, err := e.run(0, false)
	require.NoError(t, err)
	var doc AdvisoriesDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/advisories.json")), &doc))
	adv := doc.Advisories["GO-2024-0100"]
	assert.Equal(t, [][2]string{{"v0.0.0", ""}}, adv.Modules[testDep])
	assert.Equal(t, "2024-05-02T10:11:12Z", adv.Published, "second precision, UTC")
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
	st, err := e.run(0, false)
	require.NoError(t, err)
	assert.Equal(t, 4, st.AdvisoriesRaw)
	assert.Equal(t, 2, st.AdvisoriesDeduped)

	var doc AdvisoriesDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/advisories.json")), &doc))
	require.Len(t, doc.Advisories, 2)
	assert.Contains(t, doc.Advisories, "GO-2024-0001", "GO id preferred over its GHSA alias")
	assert.Contains(t, doc.Advisories, "GHSA-only")
	assert.Equal(t, []string{"CVE-2024-1", "GHSA-pair"}, doc.Advisories["GO-2024-0001"].Aliases)
	assert.Equal(t, [][2]string{{"v0.0.0", "v1.0.0"}}, doc.Advisories["GO-2024-0001"].Modules[testDep])
	assert.NotContains(t, doc.Advisories["GO-2024-0001"].Modules, testRoot, "the record lists no range for Root")
}

func TestCrawlOSVAllWithdrawnWritesEmptyAdvisories(t *testing.T) {
	e := newEnv(t, testRoot)
	e.populate()
	e.osv.byQuery[testDep+"@1.0.0-RC.1"] = []string{"GHSA-gone"}
	e.osv.vulns["GHSA-gone"] = `{"id":"GHSA-gone","withdrawn":"2024-01-01T00:00:00Z"}`
	_, err := e.run(0, false)
	require.NoError(t, err)
	var doc AdvisoriesDoc
	require.NoError(t, json.Unmarshal([]byte(e.read("v1/advisories.json")), &doc))
	assert.Empty(t, doc.Advisories)
}
