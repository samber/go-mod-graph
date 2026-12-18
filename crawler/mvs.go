package main

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"

	"golang.org/x/mod/semver"
)

// graphSchemaVersion is the "v" field of graph.json; bump on breaking change only.
const graphSchemaVersion = 1

// Graph is the graph.json document. Field order is the serialized order.
type Graph struct {
	V      int         `json:"v"`
	Go     string      `json:"go"`
	Nodes  [][2]string `json:"nodes"`
	Edges  [][2]int    `json:"edges"`
	Errors [][3]string `json:"errors,omitempty"`
}

// Resolve runs Go's unpruned MVS from root: every reachable (path, version)
// requirement is walked, the selected version of a path is the semver max, and
// the root version is fixed. Permanent fetch failures (404/410/malformed) are
// recorded in Graph.Errors; any other error aborts.
func Resolve(ctx context.Context, src ModSource, rootPath, rootVersion string) (*Graph, error) {
	root := pair{rootPath, rootVersion}
	mods := map[pair]*GoMod{}
	selected := map[string]string{rootPath: rootVersion}
	seen := map[pair]bool{root: true}
	var errs [][3]string

	frontier := []pair{root}
	for len(frontier) > 0 {
		results := fetchAll(ctx, src, frontier)
		var next []pair
		for i, p := range frontier {
			r := results[i]
			if r.err != nil {
				if !isPermanent(r.err) {
					return nil, r.err
				}
				errs = append(errs, [3]string{p.path, p.version, reasonOf(r.err)})
				continue
			}
			mods[p] = r.mod
			for _, req := range r.mod.Requires {
				// Requirements on the root module are ignored, as in Go: the main module's version is fixed.
				if req.Path == rootPath {
					continue
				}
				if cur, ok := selected[req.Path]; !ok || higher(req.Version, cur) {
					selected[req.Path] = req.Version
				}
				q := pair{req.Path, req.Version}
				if !seen[q] {
					seen[q] = true
					next = append(next, q)
				}
			}
		}
		sort.Slice(next, func(i, j int) bool { return lessPair(next[i], next[j]) })
		frontier = next
	}

	return buildGraph(root, selected, mods, errs), nil
}

func buildGraph(root pair, selected map[string]string, mods map[pair]*GoMod, errs [][3]string) *Graph {
	paths := make([]string, 0, len(selected))
	for p := range selected {
		if p != root.path {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	paths = append([]string{root.path}, paths...)

	index := make(map[string]int, len(paths))
	g := &Graph{V: graphSchemaVersion, Nodes: make([][2]string, 0, len(paths)), Edges: [][2]int{}}
	for i, p := range paths {
		index[p] = i
		g.Nodes = append(g.Nodes, [2]string{p, selected[p]})
	}

	// Edges come from the selected version of each module only.
	edgeSeen := map[[2]int]bool{}
	for i, p := range paths {
		m := mods[pair{p, selected[p]}]
		if m == nil {
			continue
		}
		if i == 0 {
			g.Go = m.GoVersion
		}
		for _, req := range m.Requires {
			j, ok := index[req.Path]
			if !ok || j == i {
				continue
			}
			e := [2]int{i, j}
			if !edgeSeen[e] {
				edgeSeen[e] = true
				g.Edges = append(g.Edges, e)
			}
		}
	}
	sort.Slice(g.Edges, func(a, b int) bool {
		if g.Edges[a][0] != g.Edges[b][0] {
			return g.Edges[a][0] < g.Edges[b][0]
		}
		return g.Edges[a][1] < g.Edges[b][1]
	})

	sort.Slice(errs, func(a, b int) bool {
		if errs[a][0] != errs[b][0] {
			return errs[a][0] < errs[b][0]
		}
		return errs[a][1] < errs[b][1]
	})
	g.Errors = errs
	return g
}

type fetchResult struct {
	mod *GoMod
	err error
}

// fetchAll loads one BFS level concurrently; results align with ps.
func fetchAll(ctx context.Context, src ModSource, ps []pair) []fetchResult {
	out := make([]fetchResult, len(ps))
	var wg sync.WaitGroup
	for i, p := range ps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].mod, out[i].err = src.GoMod(ctx, p.path, p.version)
		}()
	}
	wg.Wait()
	return out
}

// higher reports whether a beats b: semver order, ties (e.g. "+incompatible"
// build metadata, ignored by semver) broken by string order for determinism.
func higher(a, b string) bool {
	if c := semver.Compare(a, b); c != 0 {
		return c > 0
	}
	return a > b
}

func lessPair(a, b pair) bool {
	if a.path != b.path {
		return a.path < b.path
	}
	return a.version < b.version
}

// reasonOf is the short failure reason stored in graph.json errors.
func reasonOf(err error) string {
	var se *StatusError
	if errors.As(err, &se) {
		return strconv.Itoa(se.Code)
	}
	return "malformed"
}
