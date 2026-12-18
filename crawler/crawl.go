package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/mod/module"
)

// Config is the crawler configuration (CLI flags).
type Config struct {
	DataDir      string
	SeedsFile    string
	Concurrency  int
	MaxNewGraphs int // 0 = unlimited
	SkipOSV      bool
}

// Stats counts what a run did. Immutable* counters prove the append-only contract.
type Stats struct {
	Seeds            int
	RootVersions     int
	GraphsExisting   int
	GraphsWritten    atomic.Int64
	GraphsFailed     atomic.Int64
	SeedsFailed      atomic.Int64
	ImmutableWritten int64
	OSVModules       int
	OSVWritten       int64
	OSVFailed        int
	TempsCleaned     int
}

// Crawler wires the pieces of one crawl.
type Crawler struct {
	cfg     Config
	store   *Store
	proxy   *Proxy
	fetcher *Fetcher
	osv     *OSV
	now     func() time.Time
}

// NewCrawler builds a crawler. now is injected so OSV timestamps are testable.
func NewCrawler(cfg Config, proxy *Proxy, osv *OSV, now func() time.Time) *Crawler {
	store := NewStore(cfg.DataDir)
	return &Crawler{cfg: cfg, store: store, proxy: proxy, fetcher: NewFetcher(proxy, store, cfg.Concurrency), osv: osv, now: now}
}

// LoadSeeds reads one module path per line; '#' starts a comment; duplicates are dropped.
func LoadSeeds(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var seeds []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if err := module.CheckPath(line); err != nil {
			return nil, fmt.Errorf("%s:%d: invalid module path %q: %w", path, n, line, err)
		}
		if !seen[line] {
			seen[line] = true
			seeds = append(seeds, line)
		}
	}
	return seeds, sc.Err()
}

type rootTask struct{ mod, version string }

// Run crawls all seeds then refreshes OSV data. Per-module failures are logged and
// skipped; the returned error is non-nil only for setup failures, cancellation or OSV failure.
func (c *Crawler) Run(ctx context.Context) (*Stats, error) {
	st := &Stats{}
	seeds, err := LoadSeeds(c.cfg.SeedsFile)
	if err != nil {
		return st, fmt.Errorf("load seeds: %w", err)
	}
	st.Seeds = len(seeds)
	slog.Info("seeds loaded", "count", len(seeds))

	cleaned, err := c.store.CleanTemps()
	if err != nil {
		return st, fmt.Errorf("clean stale temp files: %w", err)
	}
	st.TempsCleaned = cleaned
	if cleaned > 0 {
		slog.Warn("removed stale temp files left by an interrupted run", "count", cleaned)
	}

	tasks := c.listRoots(ctx, seeds, st)
	st.RootVersions = len(tasks)

	var pending []rootTask
	for _, t := range tasks {
		file, err := c.store.VersionFile(t.mod, t.version, fileGraph)
		if err != nil {
			return st, err
		}
		ok, err := Exists(file)
		if err != nil {
			return st, err
		}
		if ok {
			st.GraphsExisting++
			continue
		}
		pending = append(pending, t)
	}
	if c.cfg.MaxNewGraphs > 0 && len(pending) > c.cfg.MaxNewGraphs {
		pending = pending[:c.cfg.MaxNewGraphs]
	}
	slog.Info("root versions", "total", len(tasks), "existing", st.GraphsExisting, "to_build", len(pending))

	forEach(ctx, c.cfg.Concurrency, pending, func(t rootTask) {
		if err := c.buildGraph(ctx, t); err != nil {
			st.GraphsFailed.Add(1)
			slog.Error("graph skipped", "module", t.mod, "version", t.version, "err", err)
			return
		}
		st.GraphsWritten.Add(1)
	})
	if err := ctx.Err(); err != nil {
		return st, err
	}
	st.ImmutableWritten = c.store.immutableWritten.Load()

	if !c.cfg.SkipOSV {
		if err := c.refreshOSV(ctx, seeds, st); err != nil {
			return st, err
		}
	}
	return st, nil
}

// listRoots returns every stable (module, version) of the seeds, seed order then ascending version.
func (c *Crawler) listRoots(ctx context.Context, seeds []string, st *Stats) []rootTask {
	perSeed := make([][]rootTask, len(seeds))
	idx := make([]int, len(seeds))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		versions, err := c.rootVersions(ctx, seeds[i])
		if err != nil {
			st.SeedsFailed.Add(1)
			slog.Error("seed skipped", "module", seeds[i], "err", err)
			return
		}
		for _, v := range versions {
			perSeed[i] = append(perSeed[i], rootTask{seeds[i], v})
		}
	})
	var all []rootTask
	for _, ts := range perSeed {
		all = append(all, ts...)
	}
	return all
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

// buildGraph resolves one root version and writes graph.json last, so its
// presence means the version is fully crawled. Any non-permanent error aborts
// before graph.json is written, so a transient failure is retried next run.
func (c *Crawler) buildGraph(ctx context.Context, t rootTask) error {
	if err := c.fetcher.EnsureInfo(ctx, t.mod, t.version); err != nil {
		return err
	}
	g, err := Resolve(ctx, c.fetcher, t.mod, t.version)
	if err != nil {
		return err
	}
	failed := map[pair]bool{}
	for _, e := range g.Errors {
		failed[pair{e[0], e[1]}] = true
	}
	for _, n := range g.Nodes {
		if failed[pair{n[0], n[1]}] {
			continue
		}
		if err := c.fetcher.EnsureInfo(ctx, n[0], n[1]); err != nil {
			if isPermanent(err) {
				slog.Warn("info unavailable", "module", n[0], "version", n[1], "err", err)
				continue
			}
			return err
		}
	}
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	file, err := c.store.VersionFile(t.mod, t.version, fileGraph)
	if err != nil {
		return err
	}
	if _, err := c.store.WriteImmutable(file, data); err != nil {
		return err
	}
	slog.Info("graph written", "module", t.mod, "version", t.version, "nodes", len(g.Nodes), "errors", len(g.Errors))
	return nil
}

// refreshOSV rewrites @osv.json for every module appearing in a seed graph.
// Nothing is written when the batch query fails, so stale data survives an outage.
func (c *Crawler) refreshOSV(ctx context.Context, seeds []string, st *Stats) error {
	byModule, err := c.collectNodes(seeds)
	if err != nil {
		return err
	}
	mods := make([]string, 0, len(byModule))
	for m := range byModule {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	var pairs []pair
	for _, m := range mods {
		for _, v := range byModule[m] {
			pairs = append(pairs, pair{m, v})
		}
	}
	st.OSVModules = len(mods)
	slog.Info("osv query", "modules", len(mods), "versions", len(pairs))

	ids, err := c.osv.QueryBatch(ctx, pairs)
	if err != nil {
		return err
	}
	uniq := map[string]bool{}
	for _, l := range ids {
		for _, id := range l {
			uniq[id] = true
		}
	}
	vulns := c.fetchVulns(ctx, uniq)

	fetched := c.now()
	docs := map[string]*OSVDoc{}
	broken := map[string]bool{}
	for _, m := range mods {
		docs[m] = newOSVDoc(fetched)
	}
	// Aliased pairs (GO-* and GHSA-* for one advisory) collapse per module, so the
	// canonical id must be chosen over all versions of the module at once.
	moduleIDs := map[string][]string{}
	for i, p := range pairs {
		moduleIDs[p.path] = append(moduleIDs[p.path], ids[i]...)
	}
	canon := make(map[string]map[string]string, len(moduleIDs))
	for m, list := range moduleIDs {
		canon[m] = canonicalIDs(list, vulns)
	}
	for i, p := range pairs {
		kept := dedupeSorted(ids[i], canon[p.path])
		if len(kept) == 0 {
			continue
		}
		doc := docs[p.path]
		doc.Versions[p.version] = kept
		for _, id := range kept {
			v, ok := vulns[id]
			if !ok {
				broken[p.path] = true
				continue
			}
			aliases := v.Aliases
			if aliases == nil {
				aliases = []string{}
			}
			doc.Vulns[id] = OSVVuln{Summary: v.Summary, Aliases: aliases, Fixed: v.fixedFor(p.path)}
		}
	}
	for _, m := range mods {
		if broken[m] {
			st.OSVFailed++
			slog.Error("osv file skipped: vulnerability detail unavailable", "module", m)
			continue
		}
		data, err := json.Marshal(docs[m])
		if err != nil {
			return err
		}
		file, err := c.store.OSVFile(m)
		if err != nil {
			return err
		}
		if err := c.store.WriteMutable(file, data); err != nil {
			return err
		}
	}
	st.OSVWritten = c.store.mutableWritten.Load()
	if st.OSVFailed > 0 {
		return fmt.Errorf("osv: %d modules not refreshed", st.OSVFailed)
	}
	return nil
}

// fetchVulns downloads each vulnerability once; failures are logged and absent from the result.
func (c *Crawler) fetchVulns(ctx context.Context, ids map[string]bool) map[string]*osvVuln {
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	sort.Strings(list)
	var mu sync.Mutex
	out := map[string]*osvVuln{}
	forEach(ctx, c.cfg.Concurrency, list, func(id string) {
		v, err := c.osv.Vuln(ctx, id)
		if err != nil {
			slog.Error("osv vuln unavailable", "id", id, "err", err)
			return
		}
		mu.Lock()
		out[id] = v
		mu.Unlock()
	})
	return out
}

// collectNodes gathers, per module, the sorted distinct versions in all seed graphs on disk.
func (c *Crawler) collectNodes(seeds []string) (map[string][]string, error) {
	set := map[string]map[string]bool{}
	for _, seed := range seeds {
		versions, err := c.store.GraphVersions(seed)
		if err != nil {
			return nil, err
		}
		for _, v := range versions {
			file, err := c.store.VersionFile(seed, v, fileGraph)
			if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			var g Graph
			if err := json.Unmarshal(data, &g); err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
			for _, n := range g.Nodes {
				if set[n[0]] == nil {
					set[n[0]] = map[string]bool{}
				}
				set[n[0]][n[1]] = true
			}
		}
	}
	out := make(map[string][]string, len(set))
	for m, vs := range set {
		for v := range vs {
			out[m] = append(out[m], v)
		}
		sort.Strings(out[m])
	}
	return out, nil
}

// forEach runs fn over items with at most n goroutines; stops launching once ctx is done.
func forEach[T any](ctx context.Context, n int, items []T, fn func(T)) {
	sem := make(chan struct{}, max(n, 1))
	var wg sync.WaitGroup
	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			fn(it)
		}()
	}
	wg.Wait()
}

var errUsage = errors.New("usage")
