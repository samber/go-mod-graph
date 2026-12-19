package main

import (
	"sort"

	"golang.org/x/mod/semver"
)

const (
	// Only the first layers are drawn: deeper layers of a large graph make an unreadable, huge SVG.
	layoutMaxDepth = 2
	// A rank wider than 40 nodes is unreadable and would make the file megabytes; extra nodes stay in the tables.
	layoutMaxPerRank = 40
	// Node box in SVG user units: wide enough for typical module paths at the page's font size.
	layoutNodeWidth  = 220
	layoutNodeHeight = 28
	// Horizontal gap between boxes of one rank.
	layoutColGap = 20
	// Vertical distance between the tops of two ranks: node height plus a 52-unit corridor for edges.
	layoutRankPitch = 80
	// Height of the arch of same-rank edges; must stay below the 52-unit corridor between ranks.
	layoutEdgeStub = 24
)

// nodeDepths returns the shortest edge distance from node 0 for every node.
// Nodes unreachable through selected-version edges (their only requirer lost
// the version selection) get one more than the deepest reachable node.
func nodeDepths(n int, edges [][2]int) []int {
	adj := make([][]int, n)
	for _, e := range edges {
		adj[e[0]] = append(adj[e[0]], e[1])
	}
	const unseen = -1
	depth := make([]int, n)
	for i := range depth {
		depth[i] = unseen
	}
	if n == 0 {
		return depth
	}
	depth[0] = 0
	queue := []int{0}
	deepest := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if depth[next] == unseen {
				depth[next] = depth[cur] + 1
				deepest = max(deepest, depth[next])
				queue = append(queue, next)
			}
		}
	}
	for i := range depth {
		if depth[i] == unseen {
			depth[i] = deepest + 1
		}
	}
	return depth
}

// computeLayout draws the nodes of depth <= layoutMaxDepth in rows, at most
// layoutMaxPerRank per row (alphabetical, as nodes are sorted by path), each row
// centered. Same input gives the same coordinates.
func computeLayout(nodes []Node, edges [][2]int) Layout {
	ranks := make([][]int, layoutMaxDepth+1)
	for i, n := range nodes {
		if n.Depth <= layoutMaxDepth && len(ranks[n.Depth]) < layoutMaxPerRank {
			ranks[n.Depth] = append(ranks[n.Depth], i)
		}
	}
	rankWidth := func(count int) int {
		if count == 0 {
			return 0
		}
		return count*layoutNodeWidth + (count-1)*layoutColGap
	}
	width, lastRank := layoutNodeWidth, 0
	for r, members := range ranks {
		width = max(width, rankWidth(len(members)))
		if len(members) > 0 {
			lastRank = r
		}
	}

	lay := Layout{
		Width: width, Height: lastRank*layoutRankPitch + layoutNodeHeight,
		NodeWidth: layoutNodeWidth, NodeHeight: layoutNodeHeight, MaxDepth: layoutMaxDepth,
		Nodes: [][3]int{}, Edges: []LayoutEdge{},
	}
	type pos struct{ x, y int }
	placed := map[int]pos{}
	for r, members := range ranks {
		x0 := (width - rankWidth(len(members))) / 2
		for k, idx := range members {
			placed[idx] = pos{x0 + k*(layoutNodeWidth+layoutColGap), r * layoutRankPitch}
		}
	}
	idxs := make([]int, 0, len(placed))
	for idx := range placed {
		idxs = append(idxs, idx)
	}
	sort.Ints(idxs)
	for _, idx := range idxs {
		lay.Nodes = append(lay.Nodes, [3]int{idx, placed[idx].x, placed[idx].y})
	}
	lay.Truncated = len(placed) < len(nodes)

	for _, e := range edges {
		from, okF := placed[e[0]]
		to, okT := placed[e[1]]
		if !okF || !okT {
			continue
		}
		x1, x2 := from.x+layoutNodeWidth/2, to.x+layoutNodeWidth/2
		var pts []int
		switch {
		case to.y > from.y:
			// Down edge: bottom center of the requirer to top center of the requirement.
			pts = []int{x1, from.y + layoutNodeHeight, x2, to.y}
		case to.y < from.y:
			// Back edge: from the requirer's top to the target's bottom.
			pts = []int{x1, from.y, x2, to.y + layoutNodeHeight}
		default:
			// Same rank (rank 0 holds only the root, so this stays below y=0): arch through the corridor above.
			pts = []int{x1, from.y, x1, from.y - layoutEdgeStub, x2, to.y - layoutEdgeStub, x2, to.y}
		}
		lay.Edges = append(lay.Edges, LayoutEdge{From: e[0], To: e[1], Points: pts})
	}
	return lay
}

// timedVersion is a release with its publish time.
type timedVersion struct {
	Version string
	Time    string // timeLayout, sortable as a string
}

// pickPrevious returns the release published strictly before cur, of the same
// major version, latest by publish time (ties broken by semver). Choosing by time
// keeps a diff immutable when a backport of an older line ships later.
func pickPrevious(cur timedVersion, all []timedVersion) (timedVersion, bool) {
	var best timedVersion
	found := false
	for _, c := range all {
		if c.Version == cur.Version || semver.Major(c.Version) != semver.Major(cur.Version) || c.Time >= cur.Time {
			continue
		}
		if !found || c.Time > best.Time || (c.Time == best.Time && higher(c.Version, best.Version)) {
			best, found = c, true
		}
	}
	return best, found
}

// computeDiff compares the selected versions of two graphs, roots excluded.
func computeDiff(previous string, prevNodes, curNodes []Node) Diff {
	d := Diff{Added: [][2]string{}, Removed: [][2]string{}, Upgraded: [][3]string{}, Downgraded: [][3]string{}}
	if previous == "" {
		return d
	}
	d.Previous = &previous
	toMap := func(ns []Node) map[string]string {
		m := map[string]string{}
		for i, n := range ns {
			if i > 0 {
				m[n.Path] = n.Version
			}
		}
		return m
	}
	prev, cur := toMap(prevNodes), toMap(curNodes)
	for p, cv := range cur {
		pv, ok := prev[p]
		switch {
		case !ok:
			d.Added = append(d.Added, [2]string{p, cv})
		case pv != cv && higher(cv, pv):
			d.Upgraded = append(d.Upgraded, [3]string{p, pv, cv})
		case pv != cv:
			d.Downgraded = append(d.Downgraded, [3]string{p, pv, cv})
		}
	}
	for p, pv := range prev {
		if _, ok := cur[p]; !ok {
			d.Removed = append(d.Removed, [2]string{p, pv})
		}
	}
	sort.Slice(d.Added, func(i, j int) bool { return d.Added[i][0] < d.Added[j][0] })
	sort.Slice(d.Removed, func(i, j int) bool { return d.Removed[i][0] < d.Removed[j][0] })
	sort.Slice(d.Upgraded, func(i, j int) bool { return d.Upgraded[i][0] < d.Upgraded[j][0] })
	sort.Slice(d.Downgraded, func(i, j int) bool { return d.Downgraded[i][0] < d.Downgraded[j][0] })
	return d
}
