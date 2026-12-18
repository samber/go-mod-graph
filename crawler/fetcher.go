package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// GoMod is the part of a go.mod that MVS needs.
type GoMod struct {
	GoVersion string
	Requires  []module.Version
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

// Fetcher serves go.mod/info files from the store, downloading and persisting
// missing ones. Results (including errors) are memoized for the run, so a
// module version shared by many roots is fetched once.
type Fetcher struct {
	proxy *Proxy
	store *Store
	sem   chan struct{} // bounds concurrent proxy requests
	mods  group[pair, *GoMod]
	infos group[pair, struct{}]
}

// NewFetcher bounds proxy concurrency to concurrency requests.
func NewFetcher(proxy *Proxy, store *Store, concurrency int) *Fetcher {
	return &Fetcher{proxy: proxy, store: store, sem: make(chan struct{}, max(concurrency, 1))}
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

// GoMod returns the parsed go.mod of path@version, writing the raw file if absent.
func (f *Fetcher) GoMod(ctx context.Context, path, version string) (*GoMod, error) {
	return f.mods.do(pair{path, version}, func() (*GoMod, error) {
		file, err := f.store.VersionFile(path, version, fileGoMod)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			if err := f.acquire(ctx); err != nil {
				return nil, err
			}
			data, err = f.proxy.Mod(ctx, path, version)
			f.release()
			if err != nil {
				return nil, fmt.Errorf("go.mod %s@%s: %w", path, version, err)
			}
			if _, err := f.store.WriteImmutable(file, data); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		gm, err := parseGoMod(path, version, data)
		if err != nil {
			return nil, err
		}
		return gm, nil
	})
}

// EnsureInfo makes sure info.json of path@version is on disk.
func (f *Fetcher) EnsureInfo(ctx context.Context, path, version string) error {
	_, err := f.infos.do(pair{path, version}, func() (struct{}, error) {
		file, err := f.store.VersionFile(path, version, fileInfo)
		if err != nil {
			return struct{}{}, err
		}
		ok, err := Exists(file)
		if err != nil || ok {
			return struct{}{}, err
		}
		if err := f.acquire(ctx); err != nil {
			return struct{}{}, err
		}
		data, err := f.proxy.Info(ctx, path, version)
		f.release()
		if err != nil {
			return struct{}{}, fmt.Errorf("info %s@%s: %w", path, version, err)
		}
		_, err = f.store.WriteImmutable(file, data)
		return struct{}{}, err
	})
	return err
}

// parseGoMod extracts go directive and requirements. Requirements whose
// version is not valid semver are dropped: MVS cannot order them.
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
	}
	return gm, nil
}
