package main

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNodeDepthsShortestPathAndUnreachable(t *testing.T) {
	// 0->1->2->3, 0->3 (shortcut), 4 is unreachable.
	edges := [][2]int{{0, 1}, {0, 3}, {1, 2}, {2, 3}}
	assert.Equal(t, []int{0, 1, 2, 1, 3}, nodeDepths(5, edges), "unreachable = deepest + 1")
	assert.Equal(t, []int{0}, nodeDepths(1, nil))
	assert.Empty(t, nodeDepths(0, nil))
	// A cycle back to the root does not loop or change depths.
	assert.Equal(t, []int{0, 1}, nodeDepths(2, [][2]int{{0, 1}, {1, 0}}))
}

func chainNodes(depths ...int) []Node {
	nodes := make([]Node, len(depths))
	for i, d := range depths {
		nodes[i] = Node{Path: fmt.Sprintf("example.com/m%03d", i), Version: "v1.0.0", Depth: d}
	}
	return nodes
}

func TestLayoutSimple(t *testing.T) {
	nodes := chainNodes(0, 1, 1, 2)
	edges := [][2]int{{0, 1}, {0, 2}, {1, 3}}
	got := computeLayout(nodes, edges)
	// Widest rank: two nodes = 2*220 + 20 = 460.
	assert.Equal(t, Layout{
		Width: 460, Height: 2*80 + 28, NodeWidth: 220, NodeHeight: 28, MaxDepth: 2, Truncated: false,
		Nodes: [][3]int{{0, 120, 0}, {1, 0, 80}, {2, 240, 80}, {3, 120, 160}},
		Edges: []LayoutEdge{
			{0, 1, []int{230, 28, 110, 80}},
			{0, 2, []int{230, 28, 350, 80}},
			{1, 3, []int{110, 108, 230, 160}},
		},
	}, got)
}

func TestLayoutRootOnly(t *testing.T) {
	got := computeLayout(chainNodes(0), nil)
	assert.Equal(t, 220, got.Width)
	assert.Equal(t, 28, got.Height)
	assert.Equal(t, [][3]int{{0, 0, 0}}, got.Nodes)
	assert.Equal(t, []LayoutEdge{}, got.Edges)
	assert.False(t, got.Truncated)
}

func TestLayoutDepthCapSetsTruncated(t *testing.T) {
	nodes := chainNodes(0, 1, 2, 3, 4)
	edges := [][2]int{{0, 1}, {1, 2}, {2, 3}, {3, 4}}
	got := computeLayout(nodes, edges)
	assert.True(t, got.Truncated)
	assert.Equal(t, [][3]int{{0, 0, 0}, {1, 0, 80}, {2, 0, 160}}, got.Nodes, "depth > 2 dropped")
	assert.Len(t, got.Edges, 2, "edges only between laid-out nodes")
}

func TestLayoutMaxPerRankAlphabetical(t *testing.T) {
	depths := []int{0}
	for i := 0; i < layoutMaxPerRank+5; i++ {
		depths = append(depths, 1)
	}
	nodes := chainNodes(depths...)
	var edges [][2]int
	for i := 1; i < len(nodes); i++ {
		edges = append(edges, [2]int{0, i})
	}
	got := computeLayout(nodes, edges)
	assert.True(t, got.Truncated)
	assert.Len(t, got.Nodes, 1+layoutMaxPerRank, "root + 40 in rank 1")
	last := got.Nodes[len(got.Nodes)-1]
	assert.Equal(t, layoutMaxPerRank, last[0], "the first 40 by path are kept, the rest dropped")
	assert.Len(t, got.Edges, layoutMaxPerRank)
	assert.Equal(t, layoutMaxPerRank*layoutNodeWidth+(layoutMaxPerRank-1)*layoutColGap, got.Width)
	for _, n := range got.Nodes {
		assert.GreaterOrEqual(t, n[1], 0)
		assert.LessOrEqual(t, n[1]+layoutNodeWidth, got.Width)
	}
}

func TestLayoutExactlyMaxPerRankIsNotTruncated(t *testing.T) {
	depths := []int{0}
	for i := 0; i < layoutMaxPerRank; i++ {
		depths = append(depths, 1)
	}
	assert.False(t, computeLayout(chainNodes(depths...), nil).Truncated)
}

func TestLayoutBackAndSameRankEdges(t *testing.T) {
	nodes := chainNodes(0, 1, 1)
	edges := [][2]int{{1, 0}, {1, 2}}
	got := computeLayout(nodes, edges)
	require.Len(t, got.Edges, 2)
	// Node 1 at (0,80), node 0 at (120,0), node 2 at (240,80).
	assert.Equal(t, []int{110, 80, 230, 28}, got.Edges[0].Points, "back edge: requirer top to root bottom")
	assert.Equal(t, []int{110, 80, 110, 56, 350, 56, 350, 80}, got.Edges[1].Points, "same-rank edge arches above")
	for _, e := range got.Edges {
		for i, p := range e.Points {
			assert.GreaterOrEqual(t, p, 0, "edge %d point %d inside the canvas", e.To, i)
		}
	}
}

func TestLayoutDeterministic(t *testing.T) {
	nodes := chainNodes(0, 1, 1, 1, 2, 2, 3)
	edges := [][2]int{{0, 1}, {0, 2}, {0, 3}, {1, 4}, {2, 4}, {3, 5}, {5, 6}}
	first := computeLayout(nodes, edges)
	for i := 0; i < 20; i++ {
		assert.Equal(t, first, computeLayout(nodes, edges))
	}
}

func tv(version, ts string) timedVersion { return timedVersion{Version: version, Time: ts} }

func TestPickPreviousByTimeSameMajor(t *testing.T) {
	all := []timedVersion{
		tv("v1.0.0", "2024-01-01T00:00:00Z"),
		tv("v1.1.0", "2024-02-01T00:00:00Z"),
		tv("v2.0.0", "2024-03-01T00:00:00Z"),
		tv("v1.0.1", "2024-04-01T00:00:00Z"), // backport shipped after v2
		tv("v2.1.0", "2024-05-01T00:00:00Z"),
	}
	cases := []struct {
		cur  string
		want string
		ok   bool
	}{
		{"v1.0.0", "", false},
		{"v1.1.0", "v1.0.0", true},
		{"v2.0.0", "", false}, // major boundary
		{"v2.1.0", "v2.0.0", true},
		{"v1.0.1", "v1.1.0", true}, // by publish time, not semver
	}
	for _, c := range cases {
		var cur timedVersion
		for _, a := range all {
			if a.Version == c.cur {
				cur = a
			}
		}
		got, ok := pickPrevious(cur, all)
		assert.Equal(t, c.ok, ok, c.cur)
		assert.Equal(t, c.want, got.Version, c.cur)
	}
}

func TestPickPreviousBackportLaterDoesNotChangeExisting(t *testing.T) {
	base := []timedVersion{tv("v1.0.0", "2024-01-01T00:00:00Z"), tv("v1.2.0", "2024-03-01T00:00:00Z")}
	before, ok := pickPrevious(base[1], base)
	require.True(t, ok)
	withBackport := append(append([]timedVersion{}, base...), tv("v1.1.1", "2024-06-01T00:00:00Z"))
	after, ok := pickPrevious(base[1], withBackport)
	require.True(t, ok)
	assert.Equal(t, before, after, "a release published later never becomes the previous of an older one")
}

func TestPickPreviousIncompatibleIsItsOwnMajor(t *testing.T) {
	all := []timedVersion{tv("v1.0.0", "2024-01-01T00:00:00Z"), tv("v2.0.0+incompatible", "2024-02-01T00:00:00Z"), tv("v2.1.0+incompatible", "2024-03-01T00:00:00Z")}
	_, ok := pickPrevious(all[1], all)
	assert.False(t, ok)
	got, ok := pickPrevious(all[2], all)
	require.True(t, ok)
	assert.Equal(t, "v2.0.0+incompatible", got.Version)
}

func TestPickPreviousSameTimeTieAndNone(t *testing.T) {
	all := []timedVersion{tv("v1.0.0", "2024-01-01T00:00:00Z"), tv("v1.0.1", "2024-01-01T00:00:00Z"), tv("v1.1.0", "2024-02-01T00:00:00Z")}
	got, ok := pickPrevious(all[2], all)
	require.True(t, ok)
	assert.Equal(t, "v1.0.1", got.Version, "same time: higher semver")
	_, ok = pickPrevious(all[1], all)
	assert.False(t, ok, "equal publish time is not 'before'")
	_, ok = pickPrevious(all[0], nil)
	assert.False(t, ok)
}

func TestComputeDiff(t *testing.T) {
	prev := []Node{{"root", "v1.0.0", 0}, {"a", "v1.0.0", 1}, {"b", "v1.0.0", 1}, {"c", "v2.0.0", 1}, {"d", "v1.0.0", 1}}
	cur := []Node{{"root", "v1.1.0", 0}, {"a", "v1.1.0", 1}, {"b", "v1.0.0", 1}, {"c", "v1.0.0", 1}, {"e", "v0.1.0", 1}}
	d := computeDiff("v1.0.0", prev, cur)
	require.NotNil(t, d.Previous)
	assert.Equal(t, "v1.0.0", *d.Previous)
	assert.Equal(t, [][2]string{{"e", "v0.1.0"}}, d.Added)
	assert.Equal(t, [][2]string{{"d", "v1.0.0"}}, d.Removed)
	assert.Equal(t, [][3]string{{"a", "v1.0.0", "v1.1.0"}}, d.Upgraded)
	assert.Equal(t, [][3]string{{"c", "v2.0.0", "v1.0.0"}}, d.Downgraded)
	assert.False(t, d.Empty())
}

func TestComputeDiffRootExcludedAndSortedAndNoNil(t *testing.T) {
	prev := []Node{{"root", "v1.0.0", 0}, {"z", "v1.0.0", 1}, {"a", "v1.0.0", 1}}
	cur := []Node{{"root", "v1.1.0", 0}, {"z", "v1.0.0", 1}, {"a", "v1.0.0", 1}}
	d := computeDiff("v1.0.0", prev, cur)
	assert.True(t, d.Empty(), "root version change alone is not a diff")
	assert.NotNil(t, d.Added)
	assert.NotNil(t, d.Removed)
	assert.NotNil(t, d.Upgraded)
	assert.NotNil(t, d.Downgraded)

	cur2 := []Node{{"root", "v1.1.0", 0}, {"m", "v1.0.0", 1}, {"b", "v1.0.0", 1}}
	d2 := computeDiff("v1.0.0", prev, cur2)
	assert.Equal(t, [][2]string{{"b", "v1.0.0"}, {"m", "v1.0.0"}}, d2.Added)
	assert.Equal(t, [][2]string{{"a", "v1.0.0"}, {"z", "v1.0.0"}}, d2.Removed)
}

func TestComputeDiffNoPrevious(t *testing.T) {
	d := computeDiff("", nil, []Node{{"root", "v1.0.0", 0}, {"a", "v1.0.0", 1}})
	assert.Nil(t, d.Previous)
	assert.True(t, d.Empty())
}
