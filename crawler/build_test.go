package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/module"
)

func TestParseGoModRetractAndIndirect(t *testing.T) {
	src := "module example.com/m\n\ngo 1.21\n\nrequire (\n\texample.com/a v1.0.0\n\texample.com/b v1.2.0 // indirect\n)\n\n" +
		"retract v1.0.1 // typo\nretract [v1.0.3, v1.0.5] // broken release\nretract (\n\tv0.9.0\n\t[v0.1.0, v0.2.0] // old\n)\n"
	gm, err := parseGoMod("example.com/m", "v1.1.0", []byte(src))
	require.NoError(t, err)
	assert.True(t, gm.Indirect[module.Version{Path: "example.com/b", Version: "v1.2.0"}])
	assert.False(t, gm.Indirect[module.Version{Path: "example.com/a", Version: "v1.0.0"}])
	assert.Equal(t, []RetractLine{
		{"v1.0.1", "v1.0.1", "typo"},
		{"v1.0.3", "v1.0.5", "broken release"},
		{"v0.9.0", "v0.9.0", ""},
		{"v0.1.0", "v0.2.0", "old"},
	}, gm.Retracts)
}

func TestBuildRetractionsSortedAndOmitsEmpty(t *testing.T) {
	doc := buildRetractions(map[string][]RetractLine{
		"example.com/m":     {{"v1.0.5", "v1.0.5", "  later \n"}, {"v1.0.1", "v1.0.3", "range"}},
		"example.com/clean": nil,
	})
	assert.Equal(t, map[string][]Retraction{
		"example.com/m": {{"v1.0.1", "v1.0.3", "range"}, {"v1.0.5", "v1.0.5", "later"}},
	}, doc.Modules)
	out, err := marshalCompact(doc)
	require.NoError(t, err)
	assert.Equal(t, `{"schema":1,"license":"CC-BY-4.0","attribution":"`+schemaAttribution+`","modules":{"example.com/m":[["v1.0.1","v1.0.3","range"],["v1.0.5","v1.0.5","later"]]}}`, string(out))
	empty, err := marshalCompact(buildRetractions(nil))
	require.NoError(t, err)
	assert.Contains(t, string(empty), `"modules":{}`)
}

func vs(mod, version, ts string, direct, total, depth int, prev *string, added bool) VersionSummary {
	d := computeDiff("", nil, nil)
	if prev != nil {
		d.Previous = prev
		if added {
			d.Added = [][2]string{{"x", "v1.0.0"}}
		}
	}
	return VersionSummary{Module: mod, Version: version, Time: ts, Stats: GraphStats{Direct: direct, Total: total, Depth: depth}, Diff: d}
}

func rel(v VersionSummary) release { return release{Module: v.Module, IndexVersion: rowOf(v)} }

func TestBuildIndexSortsDescendingAndFlagsSame(t *testing.T) {
	p := "v1.0.0"
	doc := buildIndex("example.com/m", []IndexVersion{
		rowOf(vs("example.com/m", "v1.0.0", "2024-01-01T00:00:00Z", 1, 2, 2, nil, false)),
		rowOf(vs("example.com/m", "v1.10.0", "2024-03-01T00:00:00Z", 3, 4, 2, &p, true)),
		rowOf(vs("example.com/m", "v1.2.0", "2024-02-01T00:00:00Z", 1, 2, 2, &p, false)),
	}, nil)
	assert.Equal(t, "v1.10.0", doc.Latest, "semver, not lexical")
	var order []string
	for _, v := range doc.Versions {
		order = append(order, v.V)
	}
	assert.Equal(t, []string{"v1.10.0", "v1.2.0", "v1.0.0"}, order)
	assert.False(t, doc.Versions[0].SameAsPrevious)
	assert.True(t, doc.Versions[1].SameAsPrevious)
	assert.False(t, doc.Versions[2].SameAsPrevious, "first release")
	assert.NotNil(t, doc.UsedBy)
	out, err := marshalCompact(doc)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"used_by":[]`)
	assert.Contains(t, string(out), `{"v":"v1.10.0","time":"2024-03-01T00:00:00Z","direct":3,"total":4,"depth":2,"same_as_previous":false}`)
}

func TestBuildUsedByUsesLatestOfEachRootSorted(t *testing.T) {
	latest := map[string]VersionSummary{
		"example.com/z": {Module: "example.com/z", Version: "v2.0.0", Nodes: []Node{{"example.com/z", "v2.0.0", 0}, {"example.com/dep", "v1.0.0", 1}}},
		"example.com/a": {Module: "example.com/a", Version: "v1.0.0", Nodes: []Node{{"example.com/a", "v1.0.0", 0}, {"example.com/dep", "v1.1.0", 1}, {"example.com/z", "v2.0.0", 2}}},
	}
	got := buildUsedBy(latest)
	assert.Equal(t, [][2]string{{"example.com/a", "v1.0.0"}, {"example.com/z", "v2.0.0"}}, got["example.com/dep"])
	assert.Equal(t, [][2]string{{"example.com/a", "v1.0.0"}}, got["example.com/z"])
	assert.NotContains(t, got, "example.com/a", "a root is not listed as using itself")
}

func TestBuildFeedLimitAndOrder(t *testing.T) {
	var all []release
	for i := 0; i < feedSize+10; i++ {
		ts := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Hour).Format(timeLayout)
		all = append(all, rel(vs(fmt.Sprintf("example.com/m%d", i), "v1.0.0", ts, 0, i, 0, nil, false)))
	}
	feed := buildFeed(time.Date(2026, 12, 21, 3, 30, 0, 0, time.UTC), all)
	require.Len(t, feed.Releases, feedSize)
	assert.Equal(t, "2026-12-21T03:30:00Z", feed.Generated)
	assert.Equal(t, fmt.Sprintf("example.com/m%d", feedSize+9), feed.Releases[0].Module, "newest first")
	assert.Equal(t, feedSize+9, feed.Releases[0].Total)
	assert.Equal(t, "example.com/m10", feed.Releases[feedSize-1].Module, "oldest 10 cut")
}

func TestBuildFeedTieBreak(t *testing.T) {
	ts := "2024-01-01T00:00:00Z"
	feed := buildFeed(time.Now(), []release{
		rel(vs("example.com/b", "v1.0.0", ts, 0, 0, 0, nil, false)),
		rel(vs("example.com/a", "v1.0.0", ts, 0, 0, 0, nil, false)),
		rel(vs("example.com/a", "v1.1.0", ts, 0, 0, 0, nil, false)),
	})
	var got []string
	for _, r := range feed.Releases {
		got = append(got, r.Module+"@"+r.Version)
	}
	assert.Equal(t, []string{"example.com/a@v1.1.0", "example.com/a@v1.0.0", "example.com/b@v1.0.0"}, got)
}

func TestBuildVersionDocStatsAndRootlessRequires(t *testing.T) {
	g := &Graph{
		V: 1, Go: "1.21",
		Nodes: [][2]string{{"example.com/r", "v1.0.0"}, {"example.com/a", "v1.0.0"}, {"example.com/b", "v1.0.0"}, {"example.com/c", "v1.0.0"}},
		Edges: [][2]int{{0, 1}, {0, 2}, {1, 3}, {2, 3}},
	}
	gm := &GoMod{
		Requires: []module.Version{{Path: "example.com/b", Version: "v1.0.0"}, {Path: "example.com/a", Version: "v1.0.0"}},
		Indirect: map[module.Version]bool{{Path: "example.com/b", Version: "v1.0.0"}: true},
	}
	doc := buildVersionDoc("example.com/r", "v1.0.0", time.Date(2024, 1, 1, 0, 0, 0, 999, time.UTC), g, gm, computeDiff("", nil, nil))
	assert.Equal(t, GraphStats{Direct: 2, Total: 3, Depth: 2}, doc.Stats)
	assert.Equal(t, []Require{{"example.com/a", "v1.0.0", false}, {"example.com/b", "v1.0.0", true}}, doc.Requires, "sorted by path")
	assert.Equal(t, "2024-01-01T00:00:00Z", doc.Time)
	assert.Nil(t, doc.Errors)

	bare := buildVersionDoc("example.com/r", "v1.0.0", time.Now(), &Graph{Nodes: [][2]string{{"example.com/r", "v1.0.0"}}}, nil, computeDiff("", nil, nil))
	out, err := marshalCompact(bare)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"requires":[]`)
	assert.Contains(t, string(out), `"edges":[]`)
	assert.NotContains(t, string(out), `"errors"`, "errors key omitted when empty")
	assert.Contains(t, string(out), `"diff":{"previous":null,"added":[],"removed":[],"upgraded":[],"downgraded":[]}`)
}

func TestMarshalCompactNoHTMLEscapeNoNewline(t *testing.T) {
	out, err := marshalCompact(map[string]string{"s": "a<b>&c"})
	require.NoError(t, err)
	assert.Equal(t, `{"s":"a<b>&c"}`, string(out))
}

func TestPublisherGzipDeterministicAndRoundTrip(t *testing.T) {
	a, err := gzipBytes([]byte(`{"a":1}`))
	require.NoError(t, err)
	b, err := gzipBytes([]byte(`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, a, b, "same input, same gzip bytes")
	plain, err := gunzipIfNeeded(a)
	require.NoError(t, err)
	assert.Equal(t, `{"a":1}`, string(plain))
	plain, err = gunzipIfNeeded([]byte(`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, `{"a":1}`, string(plain), "already-decoded bodies pass through")
	_, err = gunzipIfNeeded([]byte{gzipMagic1, gzipMagic2, 0x00})
	require.Error(t, err)
}
