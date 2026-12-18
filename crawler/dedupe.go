package main

import (
	"sort"
	"strings"
)

// goVulnPrefix is the Go vulnerability database ID prefix. OSV mirrors the same
// advisory under GO-* and GHSA-* ids that list each other in `aliases`.
const goVulnPrefix = "GO-"

// canonicalIDs maps every id to the id kept for its alias group, and omits
// withdrawn ids. Ids are in one group when they share an id or alias token.
// The kept id is the smallest GO-* id of the group, else the smallest id.
// Ids without a loaded record map to themselves so callers can still flag them.
func canonicalIDs(ids []string, vulns map[string]*osvVuln) map[string]string {
	uniq := map[string]bool{}
	for _, id := range ids {
		if v, ok := vulns[id]; ok && v.Withdrawn != "" {
			continue
		}
		uniq[id] = true
	}
	sorted := make([]string, 0, len(uniq))
	for id := range uniq {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)

	parent := make([]int, len(sorted))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	owner := map[string]int{}
	for i, id := range sorted {
		tokens := []string{id}
		if v, ok := vulns[id]; ok {
			tokens = append(tokens, v.Aliases...)
		}
		for _, tok := range tokens {
			if j, seen := owner[tok]; seen {
				parent[find(i)] = find(j)
			} else {
				owner[tok] = i
			}
		}
	}

	// sorted is ascending, so the first member seen is the smallest.
	best := map[int]string{}
	for i, id := range sorted {
		root := find(i)
		cur, ok := best[root]
		switch {
		case !ok:
			best[root] = id
		case strings.HasPrefix(id, goVulnPrefix) && !strings.HasPrefix(cur, goVulnPrefix):
			best[root] = id
		}
	}
	out := make(map[string]string, len(sorted))
	for i, id := range sorted {
		out[id] = best[find(i)]
	}
	return out
}

// dedupeSorted maps ids through canon, dropping ids absent from it (withdrawn)
// and duplicates, and returns them sorted.
func dedupeSorted(ids []string, canon map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ids {
		c, ok := canon[id]
		if !ok || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}
