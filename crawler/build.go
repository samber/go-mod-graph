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

// release is a crawled version of a root module, as listed in the feed and sitemaps.
type release struct {
	Module string
	IndexVersion
}

// rowOf is the index row of a stored version. A first release has nothing to be
// the same as, so it is never same_as_previous and stays indexable.
func rowOf(v VersionSummary) IndexVersion {
	return IndexVersion{
		V: v.Version, Time: v.Time, Direct: v.Stats.Direct, Total: v.Stats.Total, Depth: v.Stats.Depth,
		SameAsPrevious: v.Diff.Previous != nil && v.Diff.Empty(),
	}
}

// usedByCap bounds used_by so a ubiquitous module (golang.org/x/sys) keeps a small index;
// used_by_count carries the real number.
const usedByCap = 1000

// buildIndex assembles @index.json from the crawled versions (rows) of one module.
// usedBy is the full list sorted by module; the document keeps its first usedByCap entries.
func buildIndex(mod string, rows []IndexVersion, usedBy [][2]string) IndexDoc {
	sorted := append([]IndexVersion(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool { return higher(sorted[i].V, sorted[j].V) })
	doc := IndexDoc{Envelope: newEnvelope(), Module: mod, Versions: sorted, UsedBy: usedBy, UsedByCount: len(usedBy)}
	if doc.Versions == nil {
		doc.Versions = []IndexVersion{}
	}
	if doc.UsedBy == nil {
		doc.UsedBy = [][2]string{}
	}
	if len(doc.UsedBy) > usedByCap {
		doc.UsedBy = doc.UsedBy[:usedByCap]
	}
	if len(sorted) > 0 {
		doc.Latest = sorted[0].V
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
func buildFeed(now time.Time, all []release) FeedDoc {
	sorted := append([]release(nil), all...)
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Time != b.Time {
			return a.Time > b.Time
		}
		if a.Module != b.Module {
			return a.Module < b.Module
		}
		return higher(a.V, b.V)
	})
	if len(sorted) > feedSize {
		sorted = sorted[:feedSize]
	}
	doc := FeedDoc{Envelope: newEnvelope(), Generated: now.UTC().Format(timeLayout), Releases: []FeedRelease{}}
	for _, v := range sorted {
		doc.Releases = append(doc.Releases, FeedRelease{Module: v.Module, Version: v.V, Time: v.Time, Total: v.Total})
	}
	return doc
}
