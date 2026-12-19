package data

import (
	"cmp"
	"slices"
	"sort"
	"time"
)

// Catalog is modules.json in memory: every module the crawler knows, sorted by path.
type Catalog struct {
	// Generated is the crawler's generation time (RFC 3339).
	Generated string
	entries   []CatalogEntry
	// computed holds the positions in entries of modules that have data, in path order.
	computed []int
}

// NewCatalog indexes a modules.json file. Rows are re-sorted when the file is not, because every
// lookup is a binary search.
func NewCatalog(f CatalogFile) *Catalog {
	entries := f.Modules
	byPath := func(a, b CatalogEntry) int { return cmp.Compare(a.Module, b.Module) }
	if !slices.IsSortedFunc(entries, byPath) {
		entries = slices.Clone(entries)
		slices.SortFunc(entries, byPath)
	}
	c := &Catalog{Generated: f.Generated, entries: entries}
	for i := range entries {
		if entries[i].Computed() {
			c.computed = append(c.computed, i)
		}
	}
	return c
}

// Lookup returns the catalog row of a module, computed or not.
func (c *Catalog) Lookup(module string) (CatalogEntry, bool) {
	i := sort.Search(len(c.entries), func(i int) bool { return c.entries[i].Module >= module })
	if i < len(c.entries) && c.entries[i].Module == module {
		return c.entries[i], true
	}
	return CatalogEntry{}, false
}

// Computed returns the row of a module that has pages. A module discovered as a dependency but
// never computed has none.
func (c *Catalog) Computed(module string) (CatalogEntry, bool) {
	e, ok := c.Lookup(module)
	return e, ok && e.Computed()
}

// Len returns the number of catalog rows, computed or not.
func (c *Catalog) Len() int { return len(c.entries) }

// ComputedCount returns how many modules have pages.
func (c *Catalog) ComputedCount() int { return len(c.computed) }

// ComputedPage returns the modules with pages at positions [from, to) of the path-ordered list.
func (c *Catalog) ComputedPage(from, to int) []CatalogEntry {
	from, to = max(from, 0), min(to, len(c.computed))
	if from >= to {
		return nil
	}
	out := make([]CatalogEntry, 0, to-from)
	for _, i := range c.computed[from:to] {
		out = append(out, c.entries[i])
	}
	return out
}

// Seeds returns the computed seed rows in path order.
func (c *Catalog) Seeds() []CatalogEntry {
	var out []CatalogEntry
	for _, i := range c.computed {
		if c.entries[i].Seed {
			out = append(out, c.entries[i])
		}
	}
	return out
}

// RankedSeed is a seed with the number of crawled roots depending on it.
type RankedSeed struct {
	Module       string
	Latest       string
	UsedBy       int
	VersionCount int
}

// ComparePage is one curated comparison with its URL slug.
type ComparePage struct {
	Slug string
	A, B string
}

// Feed is feed.json in memory.
type Feed struct {
	Generated time.Time
	Releases  []FeedRelease
}

// Global is everything loaded at boot and on reload. It is immutable once published, so readers
// share it without locks.
type Global struct {
	Advisories  *AdvisoryDB
	Retractions map[string][]Retraction
	Catalog     *Catalog
	Compare     []ComparePage
	compareBy   map[string]ComparePage
	Seeds       []RankedSeed
	Feed        Feed
	// AdvisoriesFetched is the crawler's advisories snapshot time (RFC 3339).
	AdvisoriesFetched string
	LoadedAt          time.Time
}

// ComparePageBySlug finds a curated comparison.
func (g *Global) ComparePageBySlug(slug string) (ComparePage, bool) {
	p, ok := g.compareBy[slug]
	return p, ok
}

// ComparesOf lists the comparisons a module takes part in, in compare.json order.
func (g *Global) ComparesOf(module string) []ComparePage {
	var out []ComparePage
	for _, p := range g.Compare {
		if p.A == module || p.B == module {
			out = append(out, p)
		}
	}
	return out
}

// buildCompare assigns slugs to the curated pairs. Pairs whose modules lack pages are dropped:
// a comparison page needs both latest versions. A slug collision drops every comparison rather
// than publish ambiguous URLs; the error tells the caller why.
func buildCompare(pairs []ComparePair, catalog *Catalog) ([]ComparePage, error) {
	var modules []string
	for _, p := range pairs {
		modules = append(modules, p.A, p.B)
	}
	// Slugs depend on every module of the file, computed or not, so a module crawled later does
	// not rename the URLs of pairs published earlier.
	slugs, err := BuildSlugs(modules)
	if err != nil {
		return nil, err
	}
	var out []ComparePage
	seen := map[string]bool{}
	for _, p := range pairs {
		if _, ok := catalog.Computed(p.A); !ok {
			continue
		}
		if _, ok := catalog.Computed(p.B); !ok {
			continue
		}
		slug, err := CompareSlug(slugs, p.A, p.B)
		if err != nil {
			return nil, err
		}
		if seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, ComparePage{Slug: slug, A: p.A, B: p.B})
	}
	return out, nil
}
