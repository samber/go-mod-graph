package main

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// RetractLine is one retract directive: an inclusive version interval and its rationale.
type RetractLine struct {
	Low, High, Rationale string
}

// GoMod is the part of a go.mod that MVS and the data files need.
type GoMod struct {
	GoVersion string
	Requires  []module.Version
	Indirect  map[module.Version]bool // requirements marked "// indirect"
	Retracts  []RetractLine
}

// ModSource yields the requirements of a module version.
type ModSource interface {
	GoMod(ctx context.Context, path, version string) (*GoMod, error)
}

type pair struct{ path, version string }

// flight memoizes one computation per key, shared by concurrent callers.
type flight[V any] struct {
	once sync.Once
	val  V
	err  error
}

type group[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]*flight[V]
}

func (g *group[K, V]) do(k K, fn func() (V, error)) (V, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[K]*flight[V])
	}
	f, ok := g.m[k]
	if !ok {
		f = &flight[V]{}
		g.m[k] = f
	}
	g.mu.Unlock()
	f.once.Do(func() { f.val, f.err = fn() })
	return f.val, f.err
}

// Fetcher serves go.mod/.info files from the store, next to the graph files, downloading and
// persisting missing ones. Results (including errors) are memoized for the run,
// so a module version shared by many roots is fetched once. Raw files are public and never change:
// a re-upload (after a stale CDN 404) carries the same bytes.
type Fetcher struct {
	proxy   *Proxy
	pub     *Publisher
	sem     chan struct{} // bounds concurrent proxy requests
	metrics *Metrics
	mods    group[pair, *GoMod]
	infos   group[pair, proxyInfo]
	latests group[string, string]
}

// NewFetcher bounds proxy concurrency to concurrency requests.
func NewFetcher(proxy *Proxy, pub *Publisher, concurrency int, m *Metrics) *Fetcher {
	return &Fetcher{proxy: proxy, pub: pub, sem: make(chan struct{}, max(concurrency, 1)), metrics: m}
}

func (f *Fetcher) acquire(ctx context.Context) error {
	select {
	case f.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *Fetcher) release() { <-f.sem }

// cached returns the raw file for key, fetching it with get and storing it on a miss.
func (f *Fetcher) cached(ctx context.Context, key string, opts PutOptions, get func() ([]byte, error)) ([]byte, error) {
	data, err := f.pub.GetRaw(ctx, key)
	if err == nil {
		f.metrics.RawHits.Add(1)
		return data, nil
	}
	if !errors.Is(err, ErrNotExist) {
		return nil, err
	}
	f.metrics.RawMisses.Add(1)
	if err := f.acquire(ctx); err != nil {
		return nil, err
	}
	data, err = get()
	f.release()
	if err != nil {
		return nil, err
	}
	// The memoized fetch runs once per key. A miss can be a 404 the CDN cached for a file that
	// exists: the put then rewrites identical bytes.
	if err := f.pub.PutRaw(ctx, key, data, opts); err != nil {
		return nil, err
	}
	return data, nil
}

// GoMod returns the parsed go.mod of path@version, caching the raw file.
func (f *Fetcher) GoMod(ctx context.Context, path, version string) (*GoMod, error) {
	return f.mods.do(pair{path, version}, func() (*GoMod, error) {
		key, err := rawKey(path, version, rawModExt)
		if err != nil {
			return nil, err
		}
		data, err := f.cached(ctx, key, rawPutOptions(rawModExt), func() ([]byte, error) {
			b, err := f.proxy.Mod(ctx, path, version)
			if err != nil {
				return nil, fmt.Errorf("go.mod %s@%s: %w", path, version, err)
			}
			return b, nil
		})
		if err != nil {
			return nil, err
		}
		return parseGoMod(path, version, data)
	})
}

// Info returns the parsed .info of path@version, caching the raw file.
func (f *Fetcher) Info(ctx context.Context, path, version string) (proxyInfo, error) {
	return f.infos.do(pair{path, version}, func() (proxyInfo, error) {
		key, err := rawKey(path, version, rawInfoExt)
		if err != nil {
			return proxyInfo{}, err
		}
		data, err := f.cached(ctx, key, rawPutOptions(rawInfoExt), func() ([]byte, error) {
			b, err := f.proxy.Info(ctx, path, version)
			if err != nil {
				return nil, fmt.Errorf("info %s@%s: %w", path, version, err)
			}
			return b, nil
		})
		if err != nil {
			return proxyInfo{}, err
		}
		return parseInfo(data)
	})
}

// Latest returns the proxy's @latest version of path (never cached: it moves).
func (f *Fetcher) Latest(ctx context.Context, path string) (string, error) {
	return f.latests.do(path, func() (string, error) {
		if err := f.acquire(ctx); err != nil {
			return "", err
		}
		defer f.release()
		return f.proxy.Latest(ctx, path)
	})
}

// parseGoMod extracts go directive, requirements and retractions. Requirements
// whose version is not valid semver are dropped: MVS cannot order them.
func parseGoMod(path, version string, data []byte) (*GoMod, error) {
	mf, err := modfile.ParseLax(fileGoMod, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse go.mod %s@%s: %w: %v", path, version, ErrMalformed, err)
	}
	gm := &GoMod{}
	if mf.Go != nil {
		gm.GoVersion = mf.Go.Version
	}
	for _, r := range mf.Require {
		if !semver.IsValid(r.Mod.Version) {
			continue
		}
		gm.Requires = append(gm.Requires, r.Mod)
		if r.Indirect {
			if gm.Indirect == nil {
				gm.Indirect = map[module.Version]bool{}
			}
			gm.Indirect[r.Mod] = true
		}
	}
	for _, r := range mf.Retract {
		gm.Retracts = append(gm.Retracts, RetractLine{Low: r.Low, High: r.High, Rationale: r.Rationale})
	}
	return gm, nil
}
