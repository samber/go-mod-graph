package main

import (
	"encoding/xml"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSite = "https://go-mod-graph.samber.dev"

type parsedURLSet struct {
	URLs []struct {
		Loc     string `xml:"loc"`
		Lastmod string `xml:"lastmod"`
	} `xml:"url"`
}

type parsedIndex struct {
	Sitemaps []struct {
		Loc     string `xml:"loc"`
		Lastmod string `xml:"lastmod"`
	} `xml:"sitemap"`
}

func parseURLSet(t *testing.T, f sitemapFile) parsedURLSet {
	t.Helper()
	var p parsedURLSet
	require.NoError(t, xml.Unmarshal(f.Data, &p), f.Name)
	return p
}

func findFile(files []sitemapFile, name string) (sitemapFile, bool) {
	for _, f := range files {
		if f.Name == name {
			return f, true
		}
	}
	return sitemapFile{}, false
}

func summary(mod, version, ts string, prev *string) release {
	d := computeDiff("", nil, nil)
	if prev != nil {
		d.Previous = prev
		d.Added = [][2]string{{"x", "v1.0.0"}}
	}
	return rel(VersionSummary{Module: mod, Version: version, Time: ts, Diff: d})
}

func TestISOWeekLabelYearBoundary(t *testing.T) {
	cases := map[string]string{
		"2024-12-29T23:59:59Z": "2024-W52",
		"2024-12-30T00:00:00Z": "2025-W01", // Monday of ISO week 1 of 2025
		"2025-12-28T12:00:00Z": "2025-W52",
		"2025-12-29T00:00:00Z": "2026-W01",
		"2027-01-01T00:00:00Z": "2026-W53", // 2026 has 53 ISO weeks
		"2024-01-01T00:00:00Z": "2024-W01",
	}
	for in, want := range cases {
		ts, err := time.Parse(timeLayout, in)
		require.NoError(t, err)
		assert.Equal(t, want, isoWeekLabel(ts), in)
	}
}

func TestSitemapsWeeklyGroupingAtYearBoundary(t *testing.T) {
	now := time.Date(2025, 1, 20, 0, 0, 0, 0, time.UTC)
	prev := "v1.0.0"
	versions := []release{
		summary("example.com/a", "v1.0.1", "2024-12-29T10:00:00Z", &prev), // W52 of 2024
		summary("example.com/a", "v1.0.2", "2024-12-30T10:00:00Z", &prev), // W01 of 2025
		summary("example.com/b", "v1.0.0", "2025-01-03T10:00:00Z", nil),   // W01 of 2025
	}
	files, err := buildSitemaps(testSite, now, []hubEntry{{"example.com/a", "2024-12-30T10:00:00Z"}}, versions)
	require.NoError(t, err)
	w52, ok := findFile(files, "versions-2024-W52.xml")
	require.True(t, ok)
	assert.Len(t, parseURLSet(t, w52).URLs, 1)
	w01, ok := findFile(files, "versions-2025-W01.xml")
	require.True(t, ok)
	got := parseURLSet(t, w01)
	require.Len(t, got.URLs, 2)
	assert.Equal(t, testSite+"/m/example.com/a/@v1.0.2/", got.URLs[0].Loc)
	assert.Equal(t, "2024-12-30T10:00:00Z", got.URLs[0].Lastmod, "lastmod = release time")
	assert.Equal(t, "2025-01-03T10:00:00Z", w01.Lastmod, "newest entry")
	_, ok = findFile(files, "versions-2024-W01.xml")
	assert.False(t, ok)
}

func TestSitemapsExcludeSameAsPrevious(t *testing.T) {
	prev := "v1.0.0"
	same := summary("example.com/a", "v1.0.1", "2024-02-01T00:00:00Z", &prev)
	same.SameAsPrevious = true // unchanged graph
	changed := summary("example.com/a", "v1.0.2", "2024-02-02T00:00:00Z", &prev)
	first := summary("example.com/a", "v1.0.0", "2024-01-01T00:00:00Z", nil)
	now := time.Date(2024, 2, 3, 0, 0, 0, 0, time.UTC)
	files, err := buildSitemaps(testSite, now, nil, []release{same, changed, first})
	require.NoError(t, err)
	var locs []string
	for _, f := range files {
		if strings.HasPrefix(f.Name, "versions-") || f.Name == "recent.xml" {
			for _, u := range parseURLSet(t, f).URLs {
				locs = append(locs, u.Loc)
			}
		}
	}
	assert.NotContains(t, locs, testSite+"/m/example.com/a/@v1.0.1/", "noindex page stays out of every sitemap")
	assert.Contains(t, locs, testSite+"/m/example.com/a/@v1.0.2/")
	assert.Contains(t, locs, testSite+"/m/example.com/a/@v1.0.0/", "a first release is indexable")
}

func TestSitemapsSplitAt50000(t *testing.T) {
	const week = "2024-03-04T10:00:00Z" // Monday, 2024-W10
	n := sitemapMaxURLs + 1
	versions := make([]release, n)
	for i := range versions {
		versions[i] = summary(fmt.Sprintf("example.com/m%06d", i), "v1.0.0", week, nil)
	}
	hubs := make([]hubEntry, n)
	for i := range hubs {
		hubs[i] = hubEntry{fmt.Sprintf("example.com/m%06d", i), week}
	}
	files, err := buildSitemaps(testSite, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), hubs, versions)
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		want int
	}{
		{"versions-2024-W10.xml", sitemapMaxURLs}, {"versions-2024-W10-2.xml", 1},
		{"hubs-1.xml", sitemapMaxURLs}, {"hubs-2.xml", 1},
	} {
		f, ok := findFile(files, tc.name)
		require.True(t, ok, tc.name)
		assert.Len(t, parseURLSet(t, f).URLs, tc.want, tc.name)
	}
	_, ok := findFile(files, "versions-2024-W10-3.xml")
	assert.False(t, ok)
	last := files[len(files)-1]
	assert.Equal(t, "index.xml", last.Name)
	var idx parsedIndex
	require.NoError(t, xml.Unmarshal(last.Data, &idx))
	var locs []string
	for _, s := range idx.Sitemaps {
		locs = append(locs, s.Loc)
	}
	assert.Equal(t, []string{
		testSite + "/sitemaps/hubs-1.xml", testSite + "/sitemaps/hubs-2.xml",
		testSite + "/sitemaps/versions-2024-W10.xml", testSite + "/sitemaps/versions-2024-W10-2.xml",
		testSite + "/sitemaps/recent.xml",
	}, locs)
	for _, s := range idx.Sitemaps[:4] {
		assert.Equal(t, week, s.Lastmod)
	}
}

func TestSitemapsExactly50000IsOneFile(t *testing.T) {
	hubs := make([]hubEntry, sitemapMaxURLs)
	for i := range hubs {
		hubs[i] = hubEntry{fmt.Sprintf("example.com/m%06d", i), "2024-03-04T10:00:00Z"}
	}
	files, err := buildSitemaps(testSite, time.Now(), hubs, nil)
	require.NoError(t, err)
	_, ok := findFile(files, "hubs-2.xml")
	assert.False(t, ok)
}

func TestSitemapsRecentWindow(t *testing.T) {
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	ago := func(days int, extra time.Duration) string {
		return now.AddDate(0, 0, -days).Add(extra).Format(timeLayout)
	}
	versions := []release{
		summary("example.com/d91", "v1.0.0", ago(91, 0), nil),
		summary("example.com/d90-1s", "v1.0.0", ago(90, -time.Second), nil), // 1s past the window
		summary("example.com/d90", "v1.0.0", ago(90, 0), nil),               // exactly 90 days: inside
		summary("example.com/d89", "v1.0.0", ago(89, 0), nil),
		summary("example.com/d1", "v1.0.0", ago(1, 0), nil),
	}
	files, err := buildSitemaps(testSite, now, nil, versions)
	require.NoError(t, err)
	recent, ok := findFile(files, "recent.xml")
	require.True(t, ok)
	var locs []string
	for _, u := range parseURLSet(t, recent).URLs {
		locs = append(locs, u.Loc)
	}
	assert.Equal(t, []string{
		testSite + "/m/example.com/d1/@v1.0.0/",
		testSite + "/m/example.com/d89/@v1.0.0/",
		testSite + "/m/example.com/d90/@v1.0.0/",
	}, locs, "89 and 90 days in, 91 days out, newest first")
}

func TestSitemapsRecentSplitsAt50000(t *testing.T) {
	now := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	n := sitemapMaxURLs + 3
	versions := make([]release, n)
	for i := range versions {
		// Distinct seconds keep the newest-first order total: module i is the i-th oldest.
		ts := now.AddDate(0, 0, -30).Add(time.Duration(i) * time.Second).Format(timeLayout)
		versions[i] = summary(fmt.Sprintf("example.com/m%06d", i), "v1.0.0", ts, nil)
	}
	files, err := buildSitemaps(testSite, now, nil, versions)
	require.NoError(t, err)
	first, ok := findFile(files, "recent.xml")
	require.True(t, ok)
	second, ok := findFile(files, "recent-2.xml")
	require.True(t, ok)
	_, ok = findFile(files, "recent-3.xml")
	assert.False(t, ok)
	a, b := parseURLSet(t, first), parseURLSet(t, second)
	assert.Len(t, a.URLs, sitemapMaxURLs)
	assert.Len(t, b.URLs, 3)
	assert.Contains(t, a.URLs[0].Loc, fmt.Sprintf("m%06d", n-1), "newest first")
	assert.Contains(t, b.URLs[2].Loc, "m000000", "oldest last")
	var idx parsedIndex
	require.NoError(t, xml.Unmarshal(files[len(files)-1].Data, &idx))
	var locs []string
	for _, s := range idx.Sitemaps {
		locs = append(locs, s.Loc)
	}
	assert.Contains(t, locs, testSite+"/sitemaps/recent.xml")
	assert.Contains(t, locs, testSite+"/sitemaps/recent-2.xml")
}

func TestSitemapsEmptyStillHasRecentAndIndex(t *testing.T) {
	files, err := buildSitemaps(testSite, time.Now(), nil, nil)
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.Equal(t, "recent.xml", files[0].Name)
	assert.Empty(t, files[0].Lastmod)
	assert.NotContains(t, string(files[1].Data), "<lastmod>")
}

func TestSitemapURLsEscaped(t *testing.T) {
	assert.Equal(t, testSite+"/m/github.com/Azure/x/", pageURL(testSite, "github.com/Azure/x", ""), "case kept, not escaped with '!'")
	assert.Equal(t, testSite+"/m/example.com/m/@v2.0.0+incompatible/", pageURL(testSite+"/", "example.com/m", "v2.0.0+incompatible"))
	assert.Equal(t, "&amp;&lt;", xmlEscape("&<"))
	files, err := buildSitemaps(testSite, time.Now(), []hubEntry{{"example.com/a b", "2024-01-01T00:00:00Z"}}, nil)
	require.NoError(t, err)
	assert.Contains(t, string(files[0].Data), "/m/example.com/a%20b/")
}

func TestSitemapRendersDeclarationAndNamespace(t *testing.T) {
	files, err := buildSitemaps(testSite, time.Now(), []hubEntry{{"example.com/a", "2024-01-01T00:00:00Z"}}, nil)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(files[0].Data), `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`))
}
