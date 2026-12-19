package main

import (
	"bufio"
	"bytes"
	"context"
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

const (
	fileGoMod = "go.mod"
	// ratioPrecision rounds the cache hit ratio to 4 decimals so stats files stay readable.
	ratioPrecision = 10000.0
	// catalogKey is the public module catalog; it is also the crawl state.
	catalogKey = dataPrefix + "modules.json"
	// Cap names reported in the crawl stats.
	capMaxDepth       = "max-depth"
	capMaxModules     = "max-modules"
	capMaxNewVersions = "max-new-versions"
)

// Config is the crawler configuration (CLI flags). Every cap: 0 = unlimited.
type Config struct {
	SeedsFile      string
	CompareFile    string // curated comparison pairs; "" = none
	Concurrency    int
	MaxNewVersions int // new per-version files per run
	MaxDepth       int // deepest module level computed (seeds are depth 0)
	MaxModules     int // modules computed per run
	SkipOSV        bool
	SiteURL        string // base URL of the SSR pages, for sitemaps and the purge and warm lists
	APIURL         string // public base URL of the data API, for the purge list
	PurgeList      string // file receiving the URLs to purge from the CDN; "" = not written
	WarmList       string // file receiving the URLs of new version pages to warm up; "" = not written
}

// Stats counts what a run did.
type Stats struct {
	Seeds             int
	SeedsFailed       atomic.Int64 // modules whose proxy listing failed transiently
	RootVersions      int          // stable versions listed for processed modules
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

	ModulesTotal    int         // catalog size
	ModulesComputed int         // processed modules that have at least one computed version
	ModulesDeferred int         // known, not processed this run (cap)
	CapHit          string      // cap that stopped the walk, "" if the walk reached its fixed point
	PerDepth        map[int]int // modules processed per depth level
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

	rowsMu sync.Mutex // guards moduleState.rows and built once builds start
	built  map[pair]*VersionSummary

	mods        map[string]*moduleState
	newBudget   int // remaining new per-version files; meaningful when cfg.MaxNewVersions > 0
	budgetEmpty bool

	changes changeLog // what this run uploaded, for the purge and warm lists

	failMu   sync.Mutex
	failures []error
}

// NewCrawler builds a crawler writing the data API to data and the raw cache to raw.
// now is injected so timestamps are testable.
func NewCrawler(cfg Config, data, raw Store, proxy *Proxy, osv *OSV, now func() time.Time) *Crawler {
	if cfg.SiteURL == "" {
		cfg.SiteURL = defaultSiteURL
	}
	if cfg.APIURL == "" {
		cfg.APIURL = defaultAPIURL
	}
	m := &Metrics{}
	return &Crawler{
		cfg: cfg, dataStore: data, rawStore: raw, data: NewPublisher(data), proxy: proxy,
		fetcher: NewFetcher(proxy, raw, cfg.Concurrency, m), osv: osv, now: now, metrics: m,
		built: map[pair]*VersionSummary{}, mods: map[string]*moduleState{}, newBudget: cfg.MaxNewVersions,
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

// moduleState is one module of the crawl: a seed or a dependency discovered in a graph.
type moduleState struct {
	mod         string
	seed        bool
	depth       int        // min distance from a seed over "appears in a graph of" edges
	prev        CatalogRow // catalog values before this run
	versions    []string   // stable versions listed by the proxy, ascending
	listed      bool       // the proxy listing succeeded
	processed   bool       // considered by the walk this run
	loaded      bool       // rows are valid: read from storage, or known empty
	fromIndex   bool       // rows came from @index.json, not from a key listing
	rows        map[string]IndexVersion
	prevUsedBy  [][2]string // used_by of the stored index, carried by checkpoints
	prevUsedCnt int
	lastCrawled string
	builtNow    bool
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

// Run walks the module graph from the seeds to a fixed point and publishes the data API.
// Per-version fetch failures are logged and retried next run; the returned error is
// non-nil for setup failures, cancellation, storage failures, or an incomplete OSV /
// retraction refresh.
//
// Crawl state is the catalog plus each module's @index.json: a run reads no
// per-version file except the previous release of each new version (diff) and the
// latest version of each computed module (used_by).
func (c *Crawler) Run(ctx context.Context) (st *Stats, err error) {
	// The lists describe what was uploaded, so they are written even when the run stops early.
	defer func() {
		if lerr := c.writeLists(); lerr != nil {
			err = errors.Join(err, lerr)
		}
	}()
	started := c.now()
	st = &Stats{PerDepth: map[int]int{}}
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

	if err := c.loadCatalog(ctx, seeds); err != nil {
		return st, err
	}
	if err := c.walk(ctx, st); err != nil {
		return st, err
	}
	if err := ctx.Err(); err != nil {
		return st, err
	}

	if err := c.loadUnprocessed(ctx); err != nil {
		return st, err
	}
	latest, ok := c.loadLatest(ctx)
	if err := ctx.Err(); err != nil {
		return st, err
	}
	if ok {
		c.publishIndexes(ctx, latest)
	}
	names := c.sortedNames()
	c.publishCatalog(ctx, st)

	c.publishRetractions(ctx, names)
	if !c.cfg.SkipOSV {
		c.publishAdvisories(ctx, names, st)
	}
	c.publishFeedAndSitemaps(ctx)
	c.publishCompare(ctx)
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

func (c *Crawler) sortedNames() []string {
	names := make([]string, 0, len(c.mods))
	for n := range c.mods {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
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
