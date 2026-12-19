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
	// modulesKey holds the set of modules seen in crawled graphs (crawler state, see ModulesDoc).
	modulesKey = dataPrefix + "state/modules.json"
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

	rowsMu sync.Mutex // guards seedState.rows and built once builds start
	built  map[pair]*VersionSummary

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
		built: map[pair]*VersionSummary{},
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

// seedState is one seed, its listed stable versions (ascending) and the versions
// already crawled, known from storage without reading their files.
type seedState struct {
	mod      string
	versions []string
	listed   bool                    // the proxy listing succeeded: new versions can be built
	rows     map[string]IndexVersion // crawled versions; guarded by Crawler.rowsMu once builds start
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
//
// Crawl state is each seed's @index.json: a run reads no per-version file except
// the previous release of each new version (diff) and the latest version of each
// seed (used_by), so its cost does not grow with the number of stored versions.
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
	if err := c.loadStates(ctx, states); err != nil {
		return st, err
	}
	var pending []versionTask
	for i, s := range states {
		for _, v := range s.versions {
			st.RootVersions++
			if _, ok := s.rows[v]; ok {
				st.VersionsExisting++
			} else {
				pending = append(pending, versionTask{i, v})
			}
		}
	}
	if c.cfg.MaxNewVersions > 0 && len(pending) > c.cfg.MaxNewVersions {
		pending = pending[:c.cfg.MaxNewVersions]
	}
	slog.Info("root versions", "total", st.RootVersions, "existing", st.VersionsExisting, "to_build", len(pending))

	forEach(ctx, c.cfg.Concurrency, pending, func(t versionTask) {
		s := states[t.seed]
		if err := c.buildVersion(ctx, s, t.version); err != nil {
			st.VersionsFailed.Add(1)
			slog.Error("version skipped", "module", s.mod, "version", t.version, "err", err)
			return
		}
		st.VersionsWritten.Add(1)
	})
	if err := ctx.Err(); err != nil {
		return st, err
	}

	latest, ok := c.loadLatest(ctx, states)
	if err := ctx.Err(); err != nil {
		return st, err
	}
	if ok {
		c.publishIndexes(ctx, states, latest)
	}
	modules := c.moduleSet(ctx, states, latest)
	c.publishModules(ctx, modules)

	c.publishRetractions(ctx, modules)
	if !c.cfg.SkipOSV {
		c.publishAdvisories(ctx, modules, st)
	}
	c.publishFeedAndSitemaps(ctx, states)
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

// listRoots lists the stable versions of every seed. A seed whose listing fails is
// kept (without versions to build) so its stored releases stay in the feed and sitemaps.
func (c *Crawler) listRoots(ctx context.Context, seeds []string, st *Stats) []*seedState {
	states := make([]*seedState, len(seeds))
	idx := make([]int, len(seeds))
	for i := range idx {
		idx[i] = i
		states[i] = &seedState{mod: seeds[i], rows: map[string]IndexVersion{}}
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		versions, err := c.rootVersions(ctx, seeds[i])
		if err != nil {
			st.SeedsFailed.Add(1)
			slog.Error("seed skipped", "module", seeds[i], "err", err)
			return
		}
		states[i].versions, states[i].listed = versions, true
	})
	return states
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

// loadStates fills rows of every seed from storage.
func (c *Crawler) loadStates(ctx context.Context, states []*seedState) error {
	errs := make([]error, len(states))
	idx := make([]int, len(states))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) { errs[i] = c.loadState(ctx, states[i]) })
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// loadState reads @index.json. A version listed by the proxy but absent from it is
// checked with one HEAD: a file written before a crash that lost the index update is adopted.
// Without an index, the stored keys are listed and their files read once to rebuild it.
func (c *Crawler) loadState(ctx context.Context, s *seedState) error {
	key, err := indexKey(s.mod)
	if err != nil {
		return err
	}
	data, err := c.data.Get(ctx, key)
	indexed := false
	switch {
	case err == nil:
		var doc IndexDoc
		if jerr := json.Unmarshal(data, &doc); jerr != nil {
			slog.Warn("index unreadable, rebuilding from stored files", "module", s.mod, "err", jerr)
			break
		}
		for _, v := range doc.Versions {
			s.rows[v.V] = v
		}
		indexed = true
	case errors.Is(err, ErrNotExist):
	default:
		return err
	}
	if !indexed {
		return c.rebuildRows(ctx, s)
	}
	for _, v := range s.versions {
		if _, ok := s.rows[v]; ok {
			continue
		}
		vkey, err := versionKey(s.mod, v)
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
		sum, err := c.readSummary(ctx, s.mod, v)
		if err != nil {
			return err
		}
		slog.Warn("adopting stored version missing from the index", "module", s.mod, "version", v)
		s.rows[v] = rowOf(*sum)
	}
	return nil
}

// rebuildRows recovers rows from the stored per-version files of a seed without index.
func (c *Crawler) rebuildRows(ctx context.Context, s *seedState) error {
	dir, err := moduleKeyDir(s.mod)
	if err != nil {
		return err
	}
	prefix := dir + "/@v/"
	keys, err := c.data.List(ctx, prefix)
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		slog.Warn("no usable index: rebuilding from stored files", "module", s.mod, "files", len(keys))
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
		sum, err := c.readSummary(ctx, s.mod, v)
		if err != nil {
			return err
		}
		s.rows[v] = rowOf(*sum)
	}
	return nil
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

// timesOf returns the publish time of every listed version of the same major (memoized).
// Crawled versions answer from their index row; the others from their .info. A version
// whose .info is permanently missing is skipped; any other failure aborts, because a
// wrong "previous release" would be frozen into an immutable file.
func (c *Crawler) timesOf(ctx context.Context, s *seedState, major string) ([]timedVersion, error) {
	return c.times.do(pair{s.mod, major}, func() ([]timedVersion, error) {
		var versions []string
		known := map[string]string{}
		c.rowsMu.Lock()
		for _, v := range s.versions {
			if semver.Major(v) != major {
				continue
			}
			versions = append(versions, v)
			if r, ok := s.rows[v]; ok {
				known[v] = r.Time
			}
		}
		c.rowsMu.Unlock()

		out := make([]timedVersion, len(versions))
		ok := make([]bool, len(versions))
		errs := make([]error, len(versions))
		idx := make([]int, len(versions))
		for i := range idx {
			idx[i] = i
		}
		forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
			if ts, hit := known[versions[i]]; hit {
				out[i], ok[i] = timedVersion{versions[i], ts}, true
				return
			}
			info, err := c.fetcher.Info(ctx, s.mod, versions[i])
			if err == nil {
				var t time.Time
				if t, err = time.Parse(time.RFC3339, info.Time); err == nil {
					out[i], ok[i] = timedVersion{versions[i], t.UTC().Format(timeLayout)}, true
					return
				}
				err = fmt.Errorf("%s@%s: %w: info time %q", s.mod, versions[i], ErrMalformed, info.Time)
			}
			if isPermanent(err) {
				slog.Warn("version has no usable publish time, ignored for diffs", "module", s.mod, "version", versions[i], "err", err)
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

// summaryOf returns a crawled version: from this run's builds, else from storage.
func (c *Crawler) summaryOf(ctx context.Context, mod, version string) (*VersionSummary, error) {
	c.rowsMu.Lock()
	built := c.built[pair{mod, version}]
	c.rowsMu.Unlock()
	if built != nil {
		return built, nil
	}
	return c.readSummary(ctx, mod, version)
}

// nodesOf returns the nodes of a previous release: the stored file when crawled, else a fresh resolution.
func (c *Crawler) nodesOf(ctx context.Context, s *seedState, version string) ([]Node, error) {
	c.rowsMu.Lock()
	_, crawled := s.rows[version]
	c.rowsMu.Unlock()
	if crawled {
		sum, err := c.summaryOf(ctx, s.mod, version)
		if err != nil {
			return nil, err
		}
		return sum.Nodes, nil
	}
	r, err := c.graphOf(ctx, s.mod, version)
	if err != nil {
		return nil, fmt.Errorf("previous release %s@%s: %w", s.mod, version, err)
	}
	return r.nodes, nil
}

// buildVersion computes and uploads one per-version file. A transient error aborts
// before the upload, so the version is retried by the next run.
func (c *Crawler) buildVersion(ctx context.Context, s *seedState, version string) error {
	res, err := c.graphOf(ctx, s.mod, version)
	if err != nil {
		return err
	}
	times, err := c.timesOf(ctx, s, semver.Major(version))
	if err != nil {
		return err
	}
	diff := computeDiff("", nil, nil)
	if prev, ok := pickPrevious(timedVersion{version, res.time.UTC().Format(timeLayout)}, times); ok {
		prevNodes, err := c.nodesOf(ctx, s, prev.Version)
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
	sum := &VersionSummary{Module: s.mod, Version: version, Time: doc.Time, Nodes: doc.Nodes, Stats: doc.Stats, Diff: doc.Diff}
	c.rowsMu.Lock()
	s.rows[version] = rowOf(*sum)
	c.built[pair{s.mod, version}] = sum
	c.rowsMu.Unlock()
	slog.Info("version written", "module", s.mod, "version", version, "nodes", len(doc.Nodes), "errors", len(doc.Errors))
	return nil
}

// latestRow returns the highest crawled version of a seed.
func latestRow(rows map[string]IndexVersion) (IndexVersion, bool) {
	var best IndexVersion
	found := false
	for _, r := range rows {
		if !found || higher(r.V, best.V) {
			best, found = r, true
		}
	}
	return best, found
}

// loadLatest returns the stored summary of each seed's latest crawled version, keyed by module.
// ok is false when one could not be read: used_by would be incomplete, so no index is written.
func (c *Crawler) loadLatest(ctx context.Context, states []*seedState) (map[string]VersionSummary, bool) {
	type result struct {
		sum *VersionSummary
		err error
	}
	results := make([]result, len(states))
	idx := make([]int, len(states))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		r, ok := latestRow(states[i].rows)
		if !ok {
			return
		}
		sum, err := c.summaryOf(ctx, states[i].mod, r.V)
		results[i] = result{sum, err}
	})
	out := map[string]VersionSummary{}
	ok := true
	for i, r := range results {
		switch {
		case r.err != nil:
			if ctx.Err() == nil {
				c.fail(fmt.Errorf("read latest version of %s, indexes not refreshed: %w", states[i].mod, r.err))
			}
			ok = false
		case r.sum != nil:
			out[states[i].mod] = *r.sum
		}
	}
	return out, ok
}

// publishIndexes writes @index.json of every seed with crawled versions.
func (c *Crawler) publishIndexes(ctx context.Context, states []*seedState, latest map[string]VersionSummary) {
	usedBy := buildUsedBy(latest)
	for _, s := range states {
		if len(s.rows) == 0 {
			continue
		}
		rows := make([]IndexVersion, 0, len(s.rows))
		for _, r := range s.rows {
			rows = append(rows, r)
		}
		c.putMutableDoc(ctx, indexKey, s.mod, buildIndex(s.mod, rows, usedBy[s.mod]))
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

// moduleSet is the sorted set of modules seen as a node in any crawled graph: the
// stored set, plus the nodes of this run's builds and of each seed's latest version.
// A missing stored set is recovered once by reading the stored files.
func (c *Crawler) moduleSet(ctx context.Context, states []*seedState, latest map[string]VersionSummary) []string {
	set := map[string]bool{}
	add := func(nodes []Node) {
		for _, n := range nodes {
			set[n.Path] = true
		}
	}
	for _, sum := range latest {
		add(sum.Nodes)
	}
	c.rowsMu.Lock()
	for _, sum := range c.built {
		add(sum.Nodes)
	}
	c.rowsMu.Unlock()

	data, err := c.data.Get(ctx, modulesKey)
	switch {
	case err == nil:
		var doc ModulesDoc
		if jerr := json.Unmarshal(data, &doc); jerr != nil {
			c.fail(fmt.Errorf("%s: %w: %v", modulesKey, ErrMalformed, jerr))
			break
		}
		for _, m := range doc.Modules {
			set[m] = true
		}
	case errors.Is(err, ErrNotExist):
		c.recoverModules(ctx, states, add)
	default:
		c.fail(err)
	}
	mods := make([]string, 0, len(set))
	for m := range set {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	return mods
}

// recoverModules reads every stored version once to rebuild a lost module set.
func (c *Crawler) recoverModules(ctx context.Context, states []*seedState, add func([]Node)) {
	var mu sync.Mutex
	var tasks []pair
	for _, s := range states {
		for v := range s.rows {
			tasks = append(tasks, pair{s.mod, v})
		}
	}
	if len(tasks) > 0 {
		slog.Warn("module set missing: rebuilding from stored files", "files", len(tasks))
	}
	forEach(ctx, c.cfg.Concurrency, tasks, func(p pair) {
		sum, err := c.summaryOf(ctx, p.path, p.version)
		if err != nil {
			if ctx.Err() == nil {
				c.fail(fmt.Errorf("recover modules from %s@%s: %w", p.path, p.version, err))
			}
			return
		}
		mu.Lock()
		add(sum.Nodes)
		mu.Unlock()
	})
}

func (c *Crawler) publishModules(ctx context.Context, mods []string) {
	c.putMutableKey(ctx, modulesKey, ModulesDoc{Envelope: newEnvelope(), Modules: mods})
}

func (c *Crawler) publishRetractions(ctx context.Context, mods []string) {
	byModule, err := c.collectRetractions(ctx, mods)
	if err != nil {
		if ctx.Err() == nil {
			c.fail(fmt.Errorf("retractions not refreshed: %w", err))
		}
		return
	}
	c.putMutableKey(ctx, dataPrefix+"retractions.json", buildRetractions(byModule))
}

func (c *Crawler) publishAdvisories(ctx context.Context, mods []string, st *Stats) {
	res, err := c.buildAdvisories(ctx, mods)
	if err != nil {
		if ctx.Err() == nil {
			c.fail(err)
		}
		return
	}
	st.AdvisoriesRaw, st.AdvisoriesDeduped = res.Raw, res.Deduped
	c.putMutableKey(ctx, dataPrefix+"advisories.json", res.Doc)
}

func (c *Crawler) publishFeedAndSitemaps(ctx context.Context, states []*seedState) {
	var all []release
	var hubs []hubEntry
	for _, s := range states {
		for _, r := range s.rows {
			all = append(all, release{Module: s.mod, IndexVersion: r})
		}
		if r, ok := latestRow(s.rows); ok {
			hubs = append(hubs, hubEntry{Module: s.mod, Time: r.Time})
		}
	}
	c.putMutableKey(ctx, dataPrefix+"feed.json", buildFeed(c.now(), all))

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
