package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

const (
	fileGoMod = "go.mod"
	// ratioPrecision rounds the cache hit ratio to 4 decimals so stats files stay readable.
	ratioPrecision = 10000.0
)

// Config is the crawler configuration (CLI flags).
type Config struct {
	SeedsFile      string
	Concurrency    int
	MaxNewVersions int // 0 = unlimited
	SkipOSV        bool
	SiteURL        string // base URL of the SSR pages, for sitemaps
}

// Stats counts what a run did.
type Stats struct {
	Seeds             int
	SeedsFailed       atomic.Int64
	RootVersions      int
	VersionsExisting  int
	VersionsWritten   atomic.Int64
	VersionsFailed    atomic.Int64
	TempsCleaned      int
	FilesUploaded     int64
	FilesSkippedSame  int64
	FilesSkippedExist int64
	BytesUploaded     int64
	AdvisoriesRaw     int
	AdvisoriesDeduped int
}

// Crawler wires the pieces of one crawl.
type Crawler struct {
	cfg       Config
	dataStore Store
	rawStore  Store
	data      *Publisher
	proxy     *Proxy
	fetcher   *Fetcher
	osv       *OSV
	now       func() time.Time
	metrics   *Metrics

	graphs    group[pair, *resolved]
	times     group[pair, []timedVersion] // key: module, semver major
	summaries group[pair, *VersionSummary]

	failMu   sync.Mutex
	failures []error
}

// NewCrawler builds a crawler writing the data API to data and the raw cache to raw.
// now is injected so timestamps are testable.
func NewCrawler(cfg Config, data, raw Store, proxy *Proxy, osv *OSV, now func() time.Time) *Crawler {
	if cfg.SiteURL == "" {
		cfg.SiteURL = defaultSiteURL
	}
	m := &Metrics{}
	return &Crawler{
		cfg: cfg, dataStore: data, rawStore: raw, data: NewPublisher(data), proxy: proxy,
		fetcher: NewFetcher(proxy, raw, cfg.Concurrency, m), osv: osv, now: now, metrics: m,
	}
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

// seedState is one seed and its stable versions, ascending.
type seedState struct {
	mod      string
	versions []string
}

type versionTask struct {
	seed    int
	version string
}

// resolved is the MVS result of one root version, with what the data file needs.
type resolved struct {
	graph *Graph
	nodes []Node
	root  *GoMod // nil when the root go.mod is permanently unavailable
	time  time.Time
}

// fail records a non-fatal-for-the-loop error; Run returns all of them at the end.
func (c *Crawler) fail(err error) {
	c.metrics.Errors.Add(1)
	slog.Error("crawl step failed", "err", err)
	c.failMu.Lock()
	c.failures = append(c.failures, err)
	c.failMu.Unlock()
}

// Run crawls all seeds and publishes the data API. Per-version fetch failures are
// logged and retried next run; the returned error is non-nil for setup failures,
// cancellation, storage failures, or an incomplete OSV / retraction refresh.
func (c *Crawler) Run(ctx context.Context) (*Stats, error) {
	started := c.now()
	st := &Stats{}
	seeds, err := LoadSeeds(c.cfg.SeedsFile)
	if err != nil {
		return st, fmt.Errorf("load seeds: %w", err)
	}
	st.Seeds = len(seeds)
	slog.Info("seeds loaded", "count", len(seeds))

	for _, s := range []Store{c.dataStore, c.rawStore} {
		if tc, ok := s.(tempCleaner); ok {
			n, err := tc.CleanTemps()
			if err != nil {
				return st, fmt.Errorf("clean stale temp files: %w", err)
			}
			st.TempsCleaned += n
		}
	}
	if st.TempsCleaned > 0 {
		slog.Warn("removed stale temp files left by an interrupted run", "count", st.TempsCleaned)
	}

	states := c.listRoots(ctx, seeds, st)
	var tasks []versionTask
	for i, s := range states {
		for _, v := range s.versions {
			tasks = append(tasks, versionTask{i, v})
		}
	}
	st.RootVersions = len(tasks)

	existing, err := c.findExisting(ctx, states, tasks)
	if err != nil {
		return st, err
	}
	var pending []versionTask
	for _, t := range tasks {
		if existing[pair{states[t.seed].mod, t.version}] {
			st.VersionsExisting++
		} else {
			pending = append(pending, t)
		}
	}
	if c.cfg.MaxNewVersions > 0 && len(pending) > c.cfg.MaxNewVersions {
		pending = pending[:c.cfg.MaxNewVersions]
	}
	slog.Info("root versions", "total", len(tasks), "existing", st.VersionsExisting, "to_build", len(pending))

	forEach(ctx, c.cfg.Concurrency, pending, func(t versionTask) {
		s := states[t.seed]
		if err := c.buildVersion(ctx, s, t.version, existing); err != nil {
			st.VersionsFailed.Add(1)
			slog.Error("version skipped", "module", s.mod, "version", t.version, "err", err)
			return
		}
		st.VersionsWritten.Add(1)
	})
	if err := ctx.Err(); err != nil {
		return st, err
	}

	crawled := c.loadSummaries(ctx, states, tasks)
	if err := ctx.Err(); err != nil {
		return st, err
	}
	c.publishIndexes(ctx, states, crawled)

	var all []VersionSummary
	for _, vs := range crawled {
		all = append(all, vs...)
	}
	nodeVersions := map[string]map[string]bool{}
	for _, v := range all {
		for _, n := range v.Nodes {
			if nodeVersions[n.Path] == nil {
				nodeVersions[n.Path] = map[string]bool{}
			}
			nodeVersions[n.Path][n.Version] = true
		}
	}

	c.publishRetractions(ctx, nodeVersions)
	if !c.cfg.SkipOSV {
		c.publishAdvisories(ctx, nodeVersions, st)
	}
	c.publishFeedAndSitemaps(ctx, states, crawled, all)
	if err := ctx.Err(); err != nil {
		return st, err
	}
	c.publishCrawlStats(ctx, st, started)

	st.FilesUploaded = c.data.uploaded.Load()
	st.FilesSkippedSame = c.data.skippedSame.Load()
	st.FilesSkippedExist = c.data.skippedExisting.Load()
	st.BytesUploaded = c.data.bytesUploaded.Load()
	if len(c.failures) > 0 {
		return st, errors.Join(c.failures...)
	}
	return st, nil
}

// listRoots lists the stable versions of every seed; failed seeds are logged and dropped.
func (c *Crawler) listRoots(ctx context.Context, seeds []string, st *Stats) []seedState {
	perSeed := make([]*seedState, len(seeds))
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
		perSeed[i] = &seedState{mod: seeds[i], versions: versions}
	})
	var out []seedState
	for _, s := range perSeed {
		if s != nil && len(s.versions) > 0 {
			out = append(out, *s)
		}
	}
	return out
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

// findExisting HEADs the per-version file of every task: a version with a file is never recomputed.
func (c *Crawler) findExisting(ctx context.Context, states []seedState, tasks []versionTask) (map[pair]bool, error) {
	found := make([]bool, len(tasks))
	errs := make([]error, len(tasks))
	idx := make([]int, len(tasks))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		s := states[tasks[i].seed]
		key, err := versionKey(s.mod, tasks[i].version)
		if err != nil {
			errs[i] = err
			return
		}
		found[i], errs[i] = c.data.Exists(ctx, key)
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out := map[pair]bool{}
	for i, ok := range found {
		if ok {
			out[pair{states[tasks[i].seed].mod, tasks[i].version}] = true
		}
	}
	return out, nil
}

// graphOf resolves (memoized) one root version: MVS, dependency infos, root go.mod.
func (c *Crawler) graphOf(ctx context.Context, mod, version string) (*resolved, error) {
	return c.graphs.do(pair{mod, version}, func() (*resolved, error) {
		info, err := c.fetcher.Info(ctx, mod, version)
		if err != nil {
			return nil, err
		}
		published, err := time.Parse(time.RFC3339, info.Time)
		if err != nil {
			return nil, fmt.Errorf("%s@%s: %w: info time %q: %v", mod, version, ErrMalformed, info.Time, err)
		}
		begin := time.Now()
		g, err := Resolve(ctx, c.fetcher, mod, version)
		if err != nil {
			return nil, err
		}
		c.metrics.ObserveMVS(time.Since(begin))

		failed := map[pair]bool{}
		for _, e := range g.Errors {
			failed[pair{e[0], e[1]}] = true
		}
		for _, n := range g.Nodes {
			if failed[pair{n[0], n[1]}] {
				continue
			}
			if _, err := c.fetcher.Info(ctx, n[0], n[1]); err != nil {
				if isPermanent(err) {
					slog.Warn("info unavailable", "module", n[0], "version", n[1], "err", err)
					continue
				}
				return nil, err
			}
		}
		root, err := c.fetcher.GoMod(ctx, mod, version)
		if err != nil {
			if !isPermanent(err) {
				return nil, err
			}
			root = nil
		}
		return &resolved{graph: g, nodes: withDepths(g), root: root, time: published}, nil
	})
}

// timesOf returns the publish time of every listed version of mod (memoized). A version
// whose .info is permanently missing is skipped; any other failure aborts, because a
// wrong "previous release" would be frozen into an immutable file.
func (c *Crawler) timesOf(ctx context.Context, mod, major string, listed []string) ([]timedVersion, error) {
	return c.times.do(pair{mod, major}, func() ([]timedVersion, error) {
		// Only the same major can be a previous release: other majors cannot block this one.
		var versions []string
		for _, v := range listed {
			if semver.Major(v) == major {
				versions = append(versions, v)
			}
		}
		out := make([]timedVersion, len(versions))
		ok := make([]bool, len(versions))
		errs := make([]error, len(versions))
		idx := make([]int, len(versions))
		for i := range idx {
			idx[i] = i
		}
		forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
			info, err := c.fetcher.Info(ctx, mod, versions[i])
			if err == nil {
				var t time.Time
				if t, err = time.Parse(time.RFC3339, info.Time); err == nil {
					out[i], ok[i] = timedVersion{versions[i], t.UTC().Format(timeLayout)}, true
					return
				}
				err = fmt.Errorf("%s@%s: %w: info time %q", mod, versions[i], ErrMalformed, info.Time)
			}
			if isPermanent(err) {
				slog.Warn("version has no usable publish time, ignored for diffs", "module", mod, "version", versions[i], "err", err)
				return
			}
			errs[i] = err
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := errors.Join(errs...); err != nil {
			return nil, err
		}
		var res []timedVersion
		for i := range out {
			if ok[i] {
				res = append(res, out[i])
			}
		}
		return res, nil
	})
}

// readSummary loads a stored per-version file; ErrNotExist when the version was never written.
func (c *Crawler) readSummary(ctx context.Context, mod, version string) (*VersionSummary, error) {
	return c.summaries.do(pair{mod, version}, func() (*VersionSummary, error) {
		key, err := versionKey(mod, version)
		if err != nil {
			return nil, err
		}
		data, err := c.data.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		var s VersionSummary
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("%s: %w: %v", key, ErrMalformed, err)
		}
		return &s, nil
	})
}

// nodesOf returns the nodes of a previous release: the stored file when it exists, else a fresh resolution.
func (c *Crawler) nodesOf(ctx context.Context, mod, version string, existing map[pair]bool) ([]Node, error) {
	if existing[pair{mod, version}] {
		s, err := c.readSummary(ctx, mod, version)
		if err != nil {
			return nil, err
		}
		return s.Nodes, nil
	}
	r, err := c.graphOf(ctx, mod, version)
	if err != nil {
		return nil, fmt.Errorf("previous release %s@%s: %w", mod, version, err)
	}
	return r.nodes, nil
}

// buildVersion computes and uploads one per-version file. A transient error aborts
// before the upload, so the version is retried by the next run.
func (c *Crawler) buildVersion(ctx context.Context, s seedState, version string, existing map[pair]bool) error {
	res, err := c.graphOf(ctx, s.mod, version)
	if err != nil {
		return err
	}
	times, err := c.timesOf(ctx, s.mod, semver.Major(version), s.versions)
	if err != nil {
		return err
	}
	diff := computeDiff("", nil, nil)
	if prev, ok := pickPrevious(timedVersion{version, res.time.UTC().Format(timeLayout)}, times); ok {
		prevNodes, err := c.nodesOf(ctx, s.mod, prev.Version, existing)
		if err != nil {
			return err
		}
		diff = computeDiff(prev.Version, prevNodes, res.nodes)
	}
	doc := buildVersionDoc(s.mod, version, res.time, res.graph, res.root, diff)
	data, err := marshalCompact(doc)
	if err != nil {
		return err
	}
	key, err := versionKey(s.mod, version)
	if err != nil {
		return err
	}
	if _, err := c.data.PutImmutable(ctx, key, data, mediaJSON); err != nil {
		return err
	}
	slog.Info("version written", "module", s.mod, "version", version, "nodes", len(doc.Nodes), "errors", len(doc.Errors))
	return nil
}

// loadSummaries reads the stored file of every listed version; versions never written are skipped.
// The result is indexed like states, versions ascending. A seed with a read failure is
// recorded in failures and left out, so no index is built from partial data.
func (c *Crawler) loadSummaries(ctx context.Context, states []seedState, tasks []versionTask) map[int][]VersionSummary {
	type result struct {
		s   *VersionSummary
		err error
	}
	results := make([]result, len(tasks))
	idx := make([]int, len(tasks))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		s := states[tasks[i].seed]
		sum, err := c.readSummary(ctx, s.mod, tasks[i].version)
		results[i] = result{sum, err}
	})
	out := map[int][]VersionSummary{}
	broken := map[int]bool{}
	for i, r := range results {
		seed := tasks[i].seed
		switch {
		case r.err == nil && r.s != nil:
			out[seed] = append(out[seed], *r.s)
		case r.err == nil, errors.Is(r.err, ErrNotExist):
			// Never written (failed or beyond -max-new-versions): not crawled.
		case ctx.Err() != nil:
			return out
		default:
			broken[seed] = true
			c.fail(fmt.Errorf("read %s@%s: %w", states[seed].mod, tasks[i].version, r.err))
		}
	}
	for seed := range broken {
		delete(out, seed)
	}
	return out
}

// publishIndexes writes @index.json of every seed with crawled versions.
func (c *Crawler) publishIndexes(ctx context.Context, states []seedState, crawled map[int][]VersionSummary) {
	latest := map[string]VersionSummary{}
	for seed, vs := range crawled {
		best := vs[0]
		for _, v := range vs[1:] {
			if higher(v.Version, best.Version) {
				best = v
			}
		}
		latest[states[seed].mod] = best
	}
	usedBy := buildUsedBy(latest)
	for seed, vs := range crawled {
		mod := states[seed].mod
		doc := buildIndex(mod, vs, usedBy[mod])
		c.putMutableDoc(ctx, indexKey, mod, doc)
	}
}

func (c *Crawler) putMutableDoc(ctx context.Context, keyFn func(string) (string, error), arg string, doc any) {
	key, err := keyFn(arg)
	if err != nil {
		c.fail(err)
		return
	}
	c.putMutableKey(ctx, key, doc)
}

func (c *Crawler) putMutableKey(ctx context.Context, key string, doc any) {
	data, err := marshalCompact(doc)
	if err != nil {
		c.fail(fmt.Errorf("encode %s: %w", key, err))
		return
	}
	if _, err := c.data.PutMutable(ctx, key, data, mediaJSON); err != nil && ctx.Err() == nil {
		c.fail(err)
	}
}

func sortedModules(nodeVersions map[string]map[string]bool) []string {
	mods := make([]string, 0, len(nodeVersions))
	for m := range nodeVersions {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	return mods
}

func (c *Crawler) publishRetractions(ctx context.Context, nodeVersions map[string]map[string]bool) {
	byModule, err := c.collectRetractions(ctx, sortedModules(nodeVersions))
	if err != nil {
		if ctx.Err() == nil {
			c.fail(fmt.Errorf("retractions not refreshed: %w", err))
		}
		return
	}
	c.putMutableKey(ctx, dataPrefix+"retractions.json", buildRetractions(byModule))
}

func (c *Crawler) publishAdvisories(ctx context.Context, nodeVersions map[string]map[string]bool, st *Stats) {
	byModule := map[string][]string{}
	for m, vs := range nodeVersions {
		for v := range vs {
			byModule[m] = append(byModule[m], v)
		}
		sort.Strings(byModule[m])
	}
	res, err := c.buildAdvisories(ctx, byModule)
	if err != nil {
		if ctx.Err() == nil {
			c.fail(err)
		}
		return
	}
	st.AdvisoriesRaw, st.AdvisoriesDeduped = res.Raw, res.Deduped
	c.putMutableKey(ctx, dataPrefix+"advisories.json", res.Doc)
}

func (c *Crawler) publishFeedAndSitemaps(ctx context.Context, states []seedState, crawled map[int][]VersionSummary, all []VersionSummary) {
	c.putMutableKey(ctx, dataPrefix+"feed.json", buildFeed(c.now(), all))

	var hubs []hubEntry
	for seed, vs := range crawled {
		best := vs[0]
		for _, v := range vs[1:] {
			if higher(v.Version, best.Version) {
				best = v
			}
		}
		hubs = append(hubs, hubEntry{Module: states[seed].mod, Time: best.Time})
	}
	files, err := buildSitemaps(c.cfg.SiteURL, c.now(), hubs, all)
	if err != nil {
		c.fail(err)
		return
	}
	for _, f := range files {
		if _, err := c.data.PutMutable(ctx, sitemapKeyPrefix+f.Name, f.Data, mediaXML); err != nil && ctx.Err() == nil {
			c.fail(err)
		}
	}
}

func (c *Crawler) publishCrawlStats(ctx context.Context, st *Stats, started time.Time) {
	m := c.metrics
	hits, misses := m.RawHits.Load(), m.RawMisses.Load()
	ratio := 0.0
	if hits+misses > 0 {
		ratio = math.Round(float64(hits)/float64(hits+misses)*ratioPrecision) / ratioPrecision
	}
	now := c.now()
	doc := CrawlStatsDoc{
		Envelope: newEnvelope(), Generated: now.UTC().Format(timeLayout),
		Seeds: st.Seeds, SeedsFailed: st.SeedsFailed.Load(), NewVersions: st.VersionsWritten.Load(), VersionsFailed: st.VersionsFailed.Load(),
		MVSMsP50: m.mvsPercentile(percentileP50), MVSMsP95: m.mvsPercentile(percentileP95),
		ProxyFetches: c.proxy.Fetches.Load(), RawCacheHitRatio: ratio,
		AdvisoriesRaw: st.AdvisoriesRaw, AdvisoriesDeduped: st.AdvisoriesDeduped,
		BytesUploaded: c.data.bytesUploaded.Load(), FilesUploaded: c.data.uploaded.Load(),
		FilesSkippedSame: c.data.skippedSame.Load(), FilesSkippedExists: c.data.skippedExisting.Load(),
		Errors: m.Errors.Load(), DurationMs: now.Sub(started).Milliseconds(),
	}
	c.putMutableKey(ctx, statsKeyPrefix+isoWeekLabel(now)+".json", doc)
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
