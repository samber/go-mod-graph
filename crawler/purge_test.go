package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func lines(t *testing.T, path string) []string {
	t.Helper()
	s := mustRead(t, path)
	if s == "" {
		return nil
	}
	require.True(t, strings.HasSuffix(s, "\n"), "one URL per line, newline-terminated")
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

const (
	purgeAPI  = defaultAPIURL + "/"
	purgeSite = defaultSiteURL
)

func TestPurgeListOfAFirstRunCoversEveryMutableObjectAndPage(t *testing.T) {
	e := goldenEnv(t)
	purge, warm := lines(t, e.purgeList), lines(t, e.warmList)
	require.True(t, sort.StringsAreSorted(purge))
	require.True(t, sort.StringsAreSorted(warm))

	for _, want := range []string{
		compareChangedMarker,
		purgeAPI + "v1/modules.json",
		purgeAPI + "v1/compare.json",
		purgeAPI + "v1/advisories.json",
		purgeAPI + "v1/retractions.json",
		purgeAPI + "v1/feed.json",
		purgeAPI + rootDir + "@index.json",
		purgeAPI + "v1/sitemaps/index.xml",
		purgeAPI + "v1/sitemaps/recent.xml",
		purgeAPI + "v1/sitemaps/hubs-1.xml",
		purgeAPI + "v1/sitemaps/versions-2024-W05.xml",
		purgeSite + "/m/github.com/example/Root/",
		purgeSite + "/badge/github.com/example/Root.svg",
		purgeSite + "/m/example.com/user/",
		purgeSite + "/top/", purgeSite + "/feed/", purgeSite + "/feed.xml",
		purgeSite + "/sitemaps/index.xml", purgeSite + "/sitemaps/recent.xml", purgeSite + "/sitemaps/hubs-1.xml",
	} {
		assert.Contains(t, purge, want)
	}
	// Weekly version sitemaps are frozen on the site, and per-version files are immutable: never purged.
	assert.NotContains(t, purge, purgeSite+"/sitemaps/versions-2024-W05.xml")
	for _, u := range purge {
		assert.NotContains(t, u, "/@v/", "per-version files are immutable")
		assert.NotContains(t, u, "/m/github.com/example/Root/@", "new version pages were never cached")
	}
	assert.Contains(t, warm, purgeSite+"/m/github.com/example/Root/@v1.0.0/")
	assert.Contains(t, warm, purgeSite+"/m/example.com/user/@v0.1.0/")
	for _, u := range warm {
		assert.Contains(t, u, "/@v", u)
	}
}

func TestPurgeListIsEmptyOfSiteAndModuleURLsWhenNothingChanged(t *testing.T) {
	e := goldenEnv(t)
	require.NoError(t, os.WriteFile(e.purgeList, nil, fileMode))
	_, err := e.run(0, false)
	require.NoError(t, err)

	warm := lines(t, e.warmList)
	assert.Empty(t, warm, "no new version")
	// Only the weekly stats file differs between two identical runs (it counts fetches and cache hits).
	assert.Equal(t, []string{purgeAPI + statsKeyPrefix + isoWeekLabel(fixedNow) + ".json"}, lines(t, e.purgeList))
}

func TestPurgeListFollowsANewVersion(t *testing.T) {
	e := goldenEnv(t)
	e.proxy.setList("example.com/user", "v0.1.0", "v0.2.0")
	e.proxy.addMod("example.com/user", "v0.2.0", "1.21", testRoot+" v1.2.0", testGone+" v1.0.0")
	e.proxy.setTime("example.com/user", "v0.2.0", "2024-02-05T00:00:00Z")
	_, err := e.run(0, false)
	require.NoError(t, err)

	purge, warm := lines(t, e.purgeList), lines(t, e.warmList)
	assert.Equal(t, []string{purgeSite + "/m/example.com/user/@v0.2.0/"}, warm)
	assert.Contains(t, purge, purgeSite+"/m/example.com/user/")
	assert.Contains(t, purge, purgeSite+"/badge/example.com/user.svg")
	assert.Contains(t, purge, purgeAPI+"v1/modules/example.com/user/@index.json")
	assert.Contains(t, purge, compareChangedMarker, "user is in a compared pair")
	assert.Contains(t, purge, purgeSite+"/top/")
	assert.Contains(t, purge, purgeSite+"/feed.xml")
	assert.Contains(t, purge, purgeSite+"/m/github.com/example/Root/", "Root's used_by lists the new latest version of user")
	assert.NotContains(t, purge, purgeAPI+"v1/advisories.json", "advisories are unchanged")
	assert.NotContains(t, purge, purgeAPI+"v1/compare.json", "compare.json is unchanged")
}

func TestPurgeListOmitsCompareMarkerForUncomparedModules(t *testing.T) {
	var l changeLog
	l.index("example.com/solo")
	l.setPairs([][2]string{{"example.com/a", "example.com/b"}})
	purge, warm := l.lists(purgeSite, defaultAPIURL)
	assert.Empty(t, warm)
	assert.Equal(t, []string{purgeSite + "/badge/example.com/solo.svg", purgeSite + "/m/example.com/solo/", purgeSite + "/top/"}, purge)
}

func TestListFilesAreOnlyWrittenWhenRequested(t *testing.T) {
	e := goldenEnv(t)
	other := newEnv(t, testRoot)
	other.populateGolden()
	_, err := other.run(0, false)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(other.root, "purge.txt"))
	assert.FileExists(t, e.purgeList)
}
