package main

import (
	"sort"
	"time"

	"golang.org/x/mod/module"
)

// feedSize is the number of releases in feed.json (spec §2: last 1,000).
const feedSize = 1000

// withDepths pairs the graph's [path, version] nodes with their depth.
func withDepths(g *Graph) []Node {
	depths := nodeDepths(len(g.Nodes), g.Edges)
	nodes := make([]Node, len(g.Nodes))
	for i, n := range g.Nodes {
		nodes[i] = Node{Path: n[0], Version: n[1], Depth: depths[i]}
	}
	return nodes
}

// buildVersionDoc assembles the per-version file. root may be nil when the root
// go.mod itself is permanently unavailable (requires then stay empty).
func buildVersionDoc(mod, version string, published time.Time, g *Graph, root *GoMod, diff Diff) VersionDoc {
	nodes := withDepths(g)
	edges := g.Edges
	if edges == nil {
		edges = [][2]int{}
	}
	st := GraphStats{Total: len(nodes) - 1}
	for _, n := range nodes {
		st.Depth = max(st.Depth, n.Depth)
	}
	for _, e := range edges {
		if e[0] == 0 {
			st.Direct++
		}
	}
	return VersionDoc{
		Envelope: newEnvelope(),
		Module:   mod,
		Version:  version,
		Time:     published.UTC().Format(timeLayout),
		Go:       g.Go,
		Requires: requiresOf(root),
		Nodes:    nodes,
		Edges:    edges,
		Stats:    st,
		Diff:     diff,
		Layout:   computeLayout(nodes, edges),
		Errors:   g.Errors,
	}
}

func requiresOf(root *GoMod) []Require {
	out := []Require{}
	if root == nil {
		return out
	}
	for _, r := range root.Requires {
		out = append(out, Require{Path: r.Path, Version: r.Version, Indirect: root.Indirect[module.Version{Path: r.Path, Version: r.Version}]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// buildIndex assembles @index.json from the crawled versions of one module.
func buildIndex(mod string, versions []VersionSummary, usedBy [][2]string) IndexDoc {
	sorted := append([]VersionSummary(nil), versions...)
	sort.Slice(sorted, func(i, j int) bool { return higher(sorted[i].Version, sorted[j].Version) })
	doc := IndexDoc{Envelope: newEnvelope(), Module: mod, Versions: []IndexVersion{}, UsedBy: usedBy}
	if doc.UsedBy == nil {
		doc.UsedBy = [][2]string{}
	}
	for _, v := range sorted {
		doc.Versions = append(doc.Versions, IndexVersion{
			V: v.Version, Time: v.Time, Direct: v.Stats.Direct, Total: v.Stats.Total, Depth: v.Stats.Depth,
			// A first release has nothing to be the same as: it stays indexable.
			SameAsPrevious: v.Diff.Previous != nil && v.Diff.Empty(),
		})
	}
	if len(sorted) > 0 {
		doc.Latest = sorted[0].Version
	}
	return doc
}

// buildUsedBy maps each module to the crawled roots whose latest version selects it.
func buildUsedBy(latest map[string]VersionSummary) map[string][][2]string {
	out := map[string][][2]string{}
	roots := make([]string, 0, len(latest))
	for r := range latest {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	for _, r := range roots {
		v := latest[r]
		for i, n := range v.Nodes {
			if i == 0 {
				continue
			}
			out[n.Path] = append(out[n.Path], [2]string{r, v.Version})
		}
	}
	return out
}

// buildFeed lists the most recent releases, newest first (ties: module, then semver descending).
func buildFeed(now time.Time, all []VersionSummary) FeedDoc {
	sorted := append([]VersionSummary(nil), all...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Time != b.Time {
			return a.Time > b.Time
		}
		if a.Module != b.Module {
			return a.Module < b.Module
		}
		return higher(a.Version, b.Version)
	})
	if len(sorted) > feedSize {
		sorted = sorted[:feedSize]
	}
	doc := FeedDoc{Envelope: newEnvelope(), Generated: now.UTC().Format(timeLayout), Releases: []FeedRelease{}}
	for _, v := range sorted {
		doc.Releases = append(doc.Releases, FeedRelease{Module: v.Module, Version: v.Version, Time: v.Time, Total: v.Stats.Total})
	}
	return doc
}
