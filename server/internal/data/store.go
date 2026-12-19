package data

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/sync/singleflight"

	"github.com/samber/go-mod-graph/server/internal/lru"
)

const (
	// VersionCacheBytes is the budget of the per-version file LRU (spec §5 memory budget).
	VersionCacheBytes = 100 << 20
	// IndexCacheBytes is the budget of the module @index.json LRU (spec §5 memory budget).
	IndexCacheBytes = 50 << 20
	// ParsedOverheadFactor converts a file's JSON size into the memory its parsed form holds:
	// string headers, slice headers and small-integer boxes make Go structs about 4x the JSON.
	// The LRUs hold parsed values so a hit costs no decoding, and this keeps the budget honest.
	ParsedOverheadFactor = 4
	// LoadTimeout bounds the loading of every global file, seed ranking included.
	LoadTimeout = 2 * time.Minute
	// LoadRetryInterval spaces lazy re-loads after a failed load, so a data API outage does not
	// turn every request into a fetch storm.
	LoadRetryInterval = 10 * time.Second
	// MaxRankedSeeds caps how many seeds are ranked by used_by at load: ranking reads one module
	// index per seed. Seeds beyond the cap still appear in the paginated module list.
	MaxRankedSeeds = 2000
	// RankConcurrency bounds parallel index reads while ranking seeds.
	RankConcurrency = 8

	cacheVersions = "version"
	cacheIndexes  = "module_index"
)

// StoreObserver receives store events for metrics. It includes the LRU events.
type StoreObserver interface {
	lru.Observer
	// Loaded reports a successful load of the global files.
	Loaded(advisories, retractions, modules int, generated, at time.Time)
	// LoadFailed reports a failed (re)load.
	LoadFailed()
}

type nopStoreObserver struct{ lru.NopObserver }

func (nopStoreObserver) Loaded(int, int, int, time.Time, time.Time) {}
func (nopStoreObserver) LoadFailed()                                {}

// Options configure a Store.
type Options struct {
	Source Source
	Logger *slog.Logger
	// Observer may be nil.
	Observer StoreObserver
	// VersionBudget and IndexBudget default to the spec's memory budget.
	VersionBudget int64
	IndexBudget   int64
	// Now defaults to time.Now.
	Now func() time.Time
}

// Store is the in-memory view of the data API: global files plus LRUs of per-version files and
// module indexes.
type Store struct {
	src    Source
	log    *slog.Logger
	obs    StoreObserver
	now    func() time.Time
	global atomic.Pointer[Global]

	loadMu      sync.Mutex
	lastAttempt time.Time
	lastErr     error

	versions *lru.Cache[string, *Version]
	indexes  *lru.Cache[string, *Index]
	flight   singleflight.Group
}

// NewStore returns a Store; nothing is loaded until Global or Reload is called.
func NewStore(o Options) *Store {
	s := &Store{src: o.Source, log: o.Logger, obs: o.Observer, now: o.Now}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.obs == nil {
		s.obs = nopStoreObserver{}
	}
	if s.now == nil {
		s.now = time.Now
	}
	versionBudget, indexBudget := o.VersionBudget, o.IndexBudget
	if versionBudget == 0 {
		versionBudget = VersionCacheBytes
	}
	if indexBudget == 0 {
		indexBudget = IndexCacheBytes
	}
	s.versions = lru.New[string, *Version](cacheVersions, versionBudget, s.obs)
	s.indexes = lru.New[string, *Index](cacheIndexes, indexBudget, s.obs)
	return s
}

// Source returns the underlying data source (sitemaps are streamed from it).
func (s *Store) Source() Source { return s.src }

// Global returns the loaded global files, loading them on first use. After a failed load the
// error is replayed for LoadRetryInterval before the next attempt.
func (s *Store) Global(ctx context.Context) (*Global, error) {
	if g := s.global.Load(); g != nil {
		return g, nil
	}
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	if g := s.global.Load(); g != nil {
		return g, nil
	}
	if s.lastErr != nil && s.now().Sub(s.lastAttempt) < LoadRetryInterval {
		return nil, s.lastErr
	}
	return s.loadLocked(ctx)
}

// Reload re-reads the global files and clears the LRUs. On failure the previous data keeps serving.
func (s *Store) Reload(ctx context.Context) (*Global, error) {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	g, err := s.loadLocked(ctx)
	if err != nil {
		return nil, err
	}
	s.versions.Clear()
	s.indexes.Clear()
	return g, nil
}

func (s *Store) loadLocked(ctx context.Context) (*Global, error) {
	// A request that triggered the load may go away; the load serves every later request too.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), LoadTimeout)
	defer cancel()
	s.lastAttempt = s.now()
	g, err := s.load(ctx)
	if err != nil {
		s.lastErr = err
		s.obs.LoadFailed()
		s.log.Error("load global data", slog.Any("error", err))
		return nil, err
	}
	s.lastErr = nil
	s.global.Store(g)
	generated, _ := time.Parse(time.RFC3339, g.Catalog.Generated)
	s.obs.Loaded(g.Advisories.Len(), len(g.Retractions), len(g.Catalog.entries), generated, g.LoadedAt)
	s.log.Info("global data loaded",
		slog.Int("advisories", g.Advisories.Len()), slog.Int("retractions", len(g.Retractions)),
		slog.Int("modules", len(g.Catalog.entries)), slog.Int("computed", g.Catalog.ComputedCount()),
		slog.Int("compare_pages", len(g.Compare)), slog.Int("ranked_seeds", len(g.Seeds)))
	return g, nil
}

// decodeFile fetches rel and decodes it into dst, then checks the schema envelope.
func decodeFile[T any](ctx context.Context, s *Store, kind Kind, rel string, dst *T, env func(*T) Envelope) error {
	raw, err := s.src.Fetch(ctx, kind, rel)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	if err := env(dst).check(rel); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return nil
}

func (s *Store) load(ctx context.Context) (*Global, error) {
	var (
		adv  AdvisoriesFile
		ret  RetractionsFile
		cat  CatalogFile
		cmpf CompareFile
		feed FeedFile
	)
	if err := decodeFile(ctx, s, KindGlobal, "advisories.json", &adv, func(f *AdvisoriesFile) Envelope { return f.Envelope }); err != nil {
		return nil, err
	}
	if err := decodeFile(ctx, s, KindGlobal, "retractions.json", &ret, func(f *RetractionsFile) Envelope { return f.Envelope }); err != nil {
		return nil, err
	}
	if err := decodeFile(ctx, s, KindGlobal, "modules.json", &cat, func(f *CatalogFile) Envelope { return f.Envelope }); err != nil {
		return nil, err
	}
	// compare.json and feed.json are optional: without them the matching pages simply are empty.
	if err := decodeFile(ctx, s, KindGlobal, "compare.json", &cmpf, func(f *CompareFile) Envelope { return f.Envelope }); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if err := decodeFile(ctx, s, KindGlobal, "feed.json", &feed, func(f *FeedFile) Envelope { return f.Envelope }); err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	g := &Global{
		Advisories:        NewAdvisoryDB(adv),
		Retractions:       ret.Modules,
		Catalog:           NewCatalog(cat),
		AdvisoriesFetched: adv.Fetched,
		LoadedAt:          s.now(),
	}
	generated, _ := time.Parse(time.RFC3339, feed.Generated)
	g.Feed = Feed{Generated: generated, Releases: feed.Releases}

	pages, err := buildCompare(cmpf.Pairs, g.Catalog)
	if err != nil {
		// Ambiguous slugs must not break the whole site: log and publish no comparison.
		s.log.Error("compare pages disabled", slog.Any("error", err))
	}
	g.Compare = pages
	g.compareBy = make(map[string]ComparePage, len(pages))
	for _, p := range pages {
		g.compareBy[p.Slug] = p
	}
	g.Seeds = s.rankSeeds(ctx, g.Catalog)
	return g, nil
}

// rankSeeds orders seeds by the number of crawled roots that depend on them. A seed whose index
// cannot be read ranks last instead of failing the load.
func (s *Store) rankSeeds(ctx context.Context, c *Catalog) []RankedSeed {
	seeds := c.Seeds()
	if len(seeds) > MaxRankedSeeds {
		s.log.Warn("ranking only part of the seeds", slog.Int("seeds", len(seeds)), slog.Int("ranked", MaxRankedSeeds))
		seeds = seeds[:MaxRankedSeeds]
	}
	ranked := make([]RankedSeed, len(seeds))
	sem := make(chan struct{}, RankConcurrency)
	var wg sync.WaitGroup
	for i, e := range seeds {
		ranked[i] = RankedSeed{Module: e.Module, Latest: e.Latest, VersionCount: e.VersionCount}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			ix, err := s.fetchIndex(ctx, e.Module)
			if err != nil {
				s.log.Warn("rank seed: index unreadable", slog.String("module", e.Module), slog.Any("error", err))
				return
			}
			ranked[i].UsedBy = len(ix.UsedBy)
		}()
	}
	wg.Wait()
	slices.SortFunc(ranked, func(a, b RankedSeed) int {
		return cmp.Or(cmp.Compare(b.UsedBy, a.UsedBy), cmp.Compare(a.Module, b.Module))
	})
	return ranked
}

// ModuleIndexPath is the data path of a module's @index.json.
func ModuleIndexPath(modulePath string) (string, error) {
	esc, err := module.EscapePath(modulePath)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return "modules/" + esc + "/@index.json", nil
}

// VersionPath is the data path of a per-version file.
func VersionPath(modulePath, version string) (string, error) {
	escPath, err := module.EscapePath(modulePath)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	escVersion, err := module.EscapeVersion(version)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	return "modules/" + escPath + "/@v/" + escVersion + ".json", nil
}

// Index returns a module's index, from the LRU when present.
func (s *Store) Index(ctx context.Context, modulePath string) (*Index, error) {
	v, err := s.cached(ctx, "i\x00"+modulePath, func() (any, bool) { return s.indexes.Get(modulePath) },
		func(ctx context.Context) (any, error) {
			ix, err := s.fetchIndex(ctx, modulePath)
			if err == nil {
				s.indexes.Add(modulePath, ix, int64(ix.size)*ParsedOverheadFactor)
			}
			return ix, err
		})
	if err != nil {
		return nil, err
	}
	return v.(*Index), nil
}

// Version returns a per-version file, from the LRU when present.
func (s *Store) Version(ctx context.Context, modulePath, version string) (*Version, error) {
	key := modulePath + "\x00" + version
	v, err := s.cached(ctx, "v\x00"+key, func() (any, bool) { return s.versions.Get(key) },
		func(ctx context.Context) (any, error) {
			ver, err := s.fetchVersion(ctx, modulePath, version)
			if err == nil {
				s.versions.Add(key, ver, int64(ver.size)*ParsedOverheadFactor)
			}
			return ver, err
		})
	if err != nil {
		return nil, err
	}
	return v.(*Version), nil
}

// cached runs load once per key across concurrent callers. The shared load ignores the first
// caller's cancellation (its result serves everyone) while each caller still honours its own.
func (s *Store) cached(ctx context.Context, key string, get func() (any, bool), load func(context.Context) (any, error)) (any, error) {
	if v, ok := get(); ok {
		return v, nil
	}
	ch := s.flight.DoChan(key, func() (any, error) { return load(context.WithoutCancel(ctx)) })
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, ctx.Err())
	case res := <-ch:
		return res.Val, res.Err
	}
}

func (s *Store) fetchIndex(ctx context.Context, modulePath string) (*Index, error) {
	rel, err := ModuleIndexPath(modulePath)
	if err != nil {
		return nil, err
	}
	raw, err := s.src.Fetch(ctx, KindModuleIndex, rel)
	if err != nil {
		return nil, err
	}
	ix := &Index{size: len(raw)}
	if err := json.Unmarshal(raw, ix); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	if err := ix.check(rel); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if ix.Module != modulePath {
		return nil, fmt.Errorf("%w: %s holds module %q", ErrUnavailable, rel, ix.Module)
	}
	return ix, nil
}

func (s *Store) fetchVersion(ctx context.Context, modulePath, version string) (*Version, error) {
	rel, err := VersionPath(modulePath, version)
	if err != nil {
		return nil, err
	}
	raw, err := s.src.Fetch(ctx, KindVersion, rel)
	if err != nil {
		return nil, err
	}
	v := &Version{size: len(raw)}
	if err := json.Unmarshal(raw, v); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrUnavailable, rel, err)
	}
	if err := v.check(rel); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if v.Module != modulePath || v.Version != version || len(v.Nodes) == 0 {
		return nil, fmt.Errorf("%w: %s holds %s@%s", ErrUnavailable, rel, v.Module, v.Version)
	}
	return v, nil
}

// SitemapPath validates a sitemap file name and returns its data path.
func SitemapPath(name string) (string, bool) {
	if !sitemapNameOK(name) {
		return "", false
	}
	return "sitemaps/" + name, true
}

// IsFrozenSitemap reports weekly version sitemaps, which never change once their week is over.
func IsFrozenSitemap(name string) bool { return strings.HasPrefix(name, "versions-") }
