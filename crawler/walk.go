package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"golang.org/x/mod/module"
)

// loadCatalog seeds the module set: the stored catalog, then the seeds at depth 0.
// An unreadable catalog stops the run: continuing would recompute everything silently.
func (c *Crawler) loadCatalog(ctx context.Context, seeds []string) error {
	data, err := c.data.Get(ctx, catalogKey)
	switch {
	case err == nil:
		var doc CatalogDoc
		if jerr := json.Unmarshal(data, &doc); jerr != nil {
			return fmt.Errorf("%s: %w: %v", catalogKey, ErrMalformed, jerr)
		}
		for _, r := range doc.Modules {
			c.mods[r.Module] = &moduleState{mod: r.Module, depth: r.Depth, prev: r, seed: r.Seed, rows: map[string]IndexVersion{}}
		}
		slog.Info("catalog loaded", "modules", len(doc.Modules))
	case errors.Is(err, ErrNotExist):
	default:
		return err
	}
	isSeed := map[string]bool{}
	for _, s := range seeds {
		isSeed[s] = true
		m := c.mods[s]
		if m == nil {
			m = &moduleState{mod: s, rows: map[string]IndexVersion{}}
			c.mods[s] = m
		}
		m.seed, m.depth = true, 0
	}
	for _, m := range c.mods {
		if !isSeed[m.mod] && m.seed {
			// Dropped from the seeds file: now an ordinary dependency, one hop out.
			m.seed, m.depth = false, max(m.depth, 1)
		}
	}
	return nil
}

// levelNames returns the modules of depth d not yet processed, sorted by path.
func (c *Crawler) levelNames(d int) []string {
	var names []string
	for n, m := range c.mods {
		if m.depth == d && !m.processed {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

func (c *Crawler) deepest() int {
	d := 0
	for _, m := range c.mods {
		d = max(d, m.depth)
	}
	return d
}

// walk is the breadth-first walk to a fixed point: each level computes every missing
// stable version of its modules, and every module appearing in a new graph joins the
// next level. Order is (depth, path), so caps cut the farthest depth first and the
// result does not depend on concurrency.
func (c *Crawler) walk(ctx context.Context, st *Stats) error {
	processed := 0
	for d := 0; d <= c.deepest(); d++ {
		names := c.levelNames(d)
		if len(names) == 0 {
			continue
		}
		if c.cfg.MaxDepth > 0 && d > c.cfg.MaxDepth {
			st.CapHit = capMaxDepth
			break
		}
		limited := false
		if c.cfg.MaxModules > 0 {
			remaining := c.cfg.MaxModules - processed
			if remaining <= 0 {
				st.CapHit = capMaxModules
				break
			}
			if len(names) > remaining {
				names, limited = names[:remaining], true
				st.CapHit = capMaxModules
			}
		}
		if c.budgetEmpty {
			st.CapHit = capMaxNewVersions
			break
		}
		c.walkLevel(ctx, d, names, st)
		if err := ctx.Err(); err != nil {
			return err
		}
		processed += len(names)
		if c.budgetEmpty {
			st.CapHit = capMaxNewVersions
			break
		}
		if limited {
			break
		}
	}
	if st.CapHit != "" {
		slog.Warn("walk stopped by a cap: remaining modules are recorded, not computed", "cap", st.CapHit)
	}
	return nil
}

type buildTask struct {
	m       *moduleState
	version string
}

func (c *Crawler) walkLevel(ctx context.Context, d int, names []string, st *Stats) {
	level := make([]*moduleState, len(names))
	for i, n := range names {
		level[i] = c.mods[n]
	}
	forEach(ctx, c.cfg.Concurrency, level, func(m *moduleState) { c.prepare(ctx, m, st) })
	if ctx.Err() != nil {
		return
	}
	st.PerDepth[d] += len(level)

	var tasks []buildTask
	for _, m := range level {
		m.processed = true
		if !m.listed {
			continue
		}
		for _, v := range m.versions {
			st.RootVersions++
			if _, ok := m.rows[v]; ok {
				st.VersionsExisting++
			} else {
				tasks = append(tasks, buildTask{m, v})
			}
		}
	}
	if c.cfg.MaxNewVersions > 0 && len(tasks) >= c.newBudget {
		if len(tasks) > c.newBudget {
			tasks = tasks[:c.newBudget]
		}
		c.budgetEmpty = true
	}
	if c.cfg.MaxNewVersions > 0 {
		c.newBudget -= len(tasks)
	}
	slog.Info("level", "depth", d, "modules", len(level), "to_build", len(tasks))

	sums := make([]*VersionSummary, len(tasks))
	idx := make([]int, len(tasks))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		t := tasks[i]
		sum, err := c.buildVersion(ctx, t.m, t.version)
		if err != nil {
			st.VersionsFailed.Add(1)
			slog.Error("version skipped", "module", t.m.mod, "version", t.version, "err", err)
			return
		}
		sums[i] = sum
		st.VersionsWritten.Add(1)
	})
	if ctx.Err() != nil {
		return
	}

	discovered := map[string]bool{}
	for i, sum := range sums {
		if sum == nil {
			continue
		}
		tasks[i].m.builtNow = true
		for _, n := range sum.Nodes {
			if n.Path != tasks[i].m.mod {
				discovered[n.Path] = true
			}
		}
	}
	found := make([]string, 0, len(discovered))
	for p := range discovered {
		found = append(found, p)
	}
	sort.Strings(found)
	for _, p := range found {
		c.discover(p, d+1)
	}
	c.checkpoint(ctx, level, st)
}

// discover records a module seen in a graph of a depth-d module: new modules enter the
// frontier at d+1, known ones keep the smaller depth.
func (c *Crawler) discover(path string, depth int) {
	if err := module.CheckPath(path); err != nil {
		// A go.mod can require anything: an invalid path is not a module and has no page.
		slog.Debug("not a module path, not discovered", "path", path, "err", err)
		return
	}
	if m, ok := c.mods[path]; ok {
		m.depth = min(m.depth, depth)
		return
	}
	c.mods[path] = &moduleState{mod: path, depth: depth, rows: map[string]IndexVersion{}}
}

// prepare loads the stored state of a module and lists its stable versions.
func (c *Crawler) prepare(ctx context.Context, m *moduleState, st *Stats) {
	if m.prev.VersionCount > 0 {
		if err := c.loadRows(ctx, m); err != nil {
			c.fail(fmt.Errorf("load %s: %w", m.mod, err))
			return
		}
	} else {
		m.loaded = true
	}
	versions, err := c.rootVersions(ctx, m.mod)
	switch {
	case err == nil:
		m.versions, m.listed = versions, true
	case errors.Is(err, ErrNotFound):
		// Not on the proxy (private, removed): recorded with no version.
		m.listed = true
		slog.Info("module not on the proxy", "module", m.mod)
	default:
		st.SeedsFailed.Add(1)
		slog.Error("module skipped: proxy listing failed", "module", m.mod, "err", err)
		return
	}
	m.lastCrawled = c.now().UTC().Format(timeLayout)
	if m.fromIndex {
		if err := c.adoptOrphans(ctx, m); err != nil {
			c.fail(err)
			m.listed = false
		}
	}
}

// loadRows reads @index.json into rows. Without a usable index, the stored keys are
// listed and their files read once to rebuild it (recovery only).
func (c *Crawler) loadRows(ctx context.Context, m *moduleState) error {
	key, err := indexKey(m.mod)
	if err != nil {
		return err
	}
	data, err := c.data.Get(ctx, key)
	switch {
	case err == nil:
		var doc IndexDoc
		if jerr := json.Unmarshal(data, &doc); jerr != nil {
			slog.Warn("index unreadable, rebuilding from stored files", "module", m.mod, "err", jerr)
			break
		}
		for _, v := range doc.Versions {
			m.rows[v.V] = v
		}
		m.prevUsedBy, m.prevUsedCnt, m.fromIndex, m.loaded = doc.UsedBy, doc.UsedByCount, true, true
		return nil
	case errors.Is(err, ErrNotExist):
	default:
		return err
	}
	if err := c.rebuildRows(ctx, m); err != nil {
		return err
	}
	m.loaded = true
	return nil
}

// adoptOrphans checks, with one HEAD each, the listed versions the index does not know:
// a stored file (upload done, index write lost in a crash) is adopted, not recomputed.
func (c *Crawler) adoptOrphans(ctx context.Context, m *moduleState) error {
	for _, v := range m.versions {
		if _, ok := m.rows[v]; ok {
			continue
		}
		vkey, err := versionKey(m.mod, v)
		if err != nil {
			return err
		}
		found, err := c.data.Exists(ctx, vkey)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		sum, err := c.readSummary(ctx, m.mod, v)
		if err != nil {
			return err
		}
		slog.Warn("adopting stored version missing from the index", "module", m.mod, "version", v)
		m.rows[v] = rowOf(*sum)
	}
	return nil
}

// rebuildRows recovers rows from the stored per-version files of a module without index.
func (c *Crawler) rebuildRows(ctx context.Context, m *moduleState) error {
	dir, err := moduleKeyDir(m.mod)
	if err != nil {
		return err
	}
	prefix := dir + "/@v/"
	keys, err := c.data.List(ctx, prefix)
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		slog.Warn("no usable index: rebuilding from stored files", "module", m.mod, "files", len(keys))
	}
	for _, k := range keys {
		name, ok := strings.CutSuffix(strings.TrimPrefix(k, prefix), ".json")
		if !ok {
			continue
		}
		v, err := module.UnescapeVersion(name)
		if err != nil {
			return fmt.Errorf("unescape version in %q: %w", k, err)
		}
		sum, err := c.readSummary(ctx, m.mod, v)
		if err != nil {
			return err
		}
		m.rows[v] = rowOf(*sum)
	}
	return nil
}

// rootVersions lists stable releases; falls back to @latest only when the list is empty.
func (c *Crawler) rootVersions(ctx context.Context, mod string) ([]string, error) {
	list, err := c.proxy.List(ctx, mod)
	if err != nil {
		return nil, fmt.Errorf("list: %w", err)
	}
	if stable := stableVersions(list); len(stable) > 0 {
		return stable, nil
	}
	if len(list) > 0 {
		slog.Warn("no stable version in list, skipping module", "module", mod, "listed", len(list))
		return nil, nil
	}
	latest, err := c.proxy.Latest(ctx, mod)
	if err != nil {
		return nil, fmt.Errorf("latest: %w", err)
	}
	if !isStable(latest) {
		slog.Warn("empty version list and @latest is not stable, skipping module", "module", mod, "latest", latest)
		return nil, nil
	}
	return []string{latest}, nil
}

// loadUnprocessed reads the index of known modules the walk did not reach (cap), so their
// stored releases stay in the feed, sitemaps and used_by.
func (c *Crawler) loadUnprocessed(ctx context.Context) error {
	var todo []*moduleState
	for _, n := range c.sortedNames() {
		if m := c.mods[n]; !m.loaded && m.prev.VersionCount > 0 {
			todo = append(todo, m)
		}
	}
	forEach(ctx, c.cfg.Concurrency, todo, func(m *moduleState) {
		if err := c.loadRows(ctx, m); err != nil && ctx.Err() == nil {
			c.fail(fmt.Errorf("load %s: %w", m.mod, err))
		}
	})
	return ctx.Err()
}
