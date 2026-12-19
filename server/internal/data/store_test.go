package data_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/datatest"
)

func newStore(t *testing.T, srv *datatest.Server, opts ...func(*data.Options)) *data.Store {
	t.Helper()
	o := data.Options{Source: data.NewHTTPSource(srv.BaseURL(), nil, nil)}
	for _, f := range opts {
		f(&o)
	}
	return data.NewStore(o)
}

func newServer(t *testing.T) *datatest.Server {
	t.Helper()
	srv := datatest.NewServer(datatest.Files())
	t.Cleanup(srv.Close)
	return srv
}

func TestLoadGlobal(t *testing.T) {
	g, err := newStore(t, newServer(t)).Global(context.Background())
	require.NoError(t, err)

	require.Equal(t, 2, g.Advisories.Len())
	require.Len(t, g.Retractions, 2)
	require.Equal(t, 4, g.Catalog.ComputedCount(), "discovered-only modules have no page")

	e, ok := g.Catalog.Computed(datatest.Azure)
	require.True(t, ok)
	require.Equal(t, "v0.2.0", e.Latest)
	require.True(t, e.Seed)
	_, ok = g.Catalog.Computed(datatest.Deep)
	require.False(t, ok, "discovered, not computed")
	_, ok = g.Catalog.Lookup(datatest.Deep)
	require.True(t, ok)
	_, ok = g.Catalog.Lookup(datatest.Unknown)
	require.False(t, ok)

	require.Len(t, g.Compare, 1, "pair with a module lacking pages is dropped")
	p, ok := g.ComparePageBySlug("lo-vs-example-sdk")
	require.True(t, ok)
	require.Equal(t, datatest.Lo, p.A)
	require.Equal(t, datatest.Azure, p.B)

	require.Len(t, g.Feed.Releases, 4)
	require.Equal(t, time.Date(2026, 2, 20, 3, 30, 0, 0, time.UTC), g.Feed.Generated)

	require.Len(t, g.Seeds, 2)
	require.Equal(t, datatest.Azure, g.Seeds[0].Module, "ranked by used_by")
	require.Equal(t, 1, g.Seeds[0].UsedBy)
	require.Equal(t, datatest.Lo, g.Seeds[1].Module)
}

func TestVersionIsFetchedWithEscapedPathAndCached(t *testing.T) {
	srv := newServer(t)
	s := newStore(t, srv)
	ctx := context.Background()

	v, err := s.Version(ctx, datatest.Azure, "v0.2.0")
	require.NoError(t, err)
	require.Equal(t, datatest.Azure, v.Module)
	require.True(t, v.Diff.SameAsPrevious())
	require.Equal(t, 1, srv.Requests("modules/github.com/!azure/example-sdk/@v/v0.2.0.json"), "uppercase is escaped as !lower")

	again, err := s.Version(ctx, datatest.Azure, "v0.2.0")
	require.NoError(t, err)
	require.Same(t, v, again)
	require.Equal(t, 1, srv.Requests("modules/github.com/!azure/example-sdk/@v/v0.2.0.json"), "second read is an LRU hit")
}

func TestVersionDecoding(t *testing.T) {
	v, err := newStore(t, newServer(t)).Version(context.Background(), datatest.Lo, "v1.1.0")
	require.NoError(t, err)
	require.Equal(t, 7, len(v.Nodes))
	require.Equal(t, data.Node{Path: datatest.Lo, Version: "v1.1.0", Depth: 0}, v.Nodes[0])
	require.Equal(t, data.Stats{Direct: 2, Total: 6, Depth: 3}, v.Stats)
	require.True(t, v.Layout.Truncated)
	require.Equal(t, "v1.0.0", *v.Diff.Previous)
	require.Equal(t, []data.VersionChange{{Path: datatest.Text, From: "v0.2.0", To: "v0.3.0"}}, v.Diff.Upgraded)
	require.Equal(t, []data.FetchError{{Path: "example.com/gone", Version: "v1.0.0", Reason: "404"}}, v.Errors)
	require.False(t, v.Diff.SameAsPrevious())
}

func TestFirstReleaseIsNeverSameAsPrevious(t *testing.T) {
	v, err := newStore(t, newServer(t)).Version(context.Background(), datatest.Azure, "v0.1.0")
	require.NoError(t, err)
	require.Nil(t, v.Diff.Previous)
	require.True(t, v.Diff.Empty())
	require.False(t, v.Diff.SameAsPrevious())
}

func TestIndex(t *testing.T) {
	ix, err := newStore(t, newServer(t)).Index(context.Background(), datatest.DepOnly)
	require.NoError(t, err)
	require.Equal(t, "v1.0.0", ix.Latest)
	require.Equal(t, []data.UsedBy{{Module: datatest.Azure, Version: "v0.2.0"}, {Module: datatest.Lo, Version: "v1.1.0"}}, ix.UsedBy)
	require.Equal(t, 0, ix.Position("v1.0.0"))
	require.Equal(t, -1, ix.Position("v9.9.9"))
}

func TestMissingFileIsNotFound(t *testing.T) {
	s := newStore(t, newServer(t))
	_, err := s.Index(context.Background(), datatest.Unknown)
	require.ErrorIs(t, err, data.ErrNotFound)
	_, err = s.Version(context.Background(), datatest.Lo, "v9.9.9")
	require.ErrorIs(t, err, data.ErrNotFound)
}

func TestInvalidModulePathIsNotFoundWithoutFetching(t *testing.T) {
	srv := newServer(t)
	_, err := newStore(t, srv).Index(context.Background(), "not a module")
	require.ErrorIs(t, err, data.ErrNotFound)
	_, err = newStore(t, srv).Version(context.Background(), datatest.Lo, "garbage")
	require.ErrorIs(t, err, data.ErrNotFound)
}

func TestUpstreamErrorIsUnavailableAndNotCached(t *testing.T) {
	srv := newServer(t)
	rel, err := data.ModuleIndexPath(datatest.Lo)
	require.NoError(t, err)
	srv.SetStatus(rel, http.StatusInternalServerError)
	s := newStore(t, srv)

	_, err = s.Index(context.Background(), datatest.Lo)
	require.ErrorIs(t, err, data.ErrUnavailable)
	require.NotErrorIs(t, err, data.ErrNotFound)
	require.Equal(t, data.MaxAttempts, srv.Requests(rel), "one retry on 5xx")

	srv.SetStatus(rel, http.StatusOK)
	ix, err := s.Index(context.Background(), datatest.Lo)
	require.NoError(t, err, "an error is never cached")
	require.Equal(t, datatest.Lo, ix.Module)
}

func TestNotFoundIsNotRetried(t *testing.T) {
	srv := newServer(t)
	_, err := newStore(t, srv).Index(context.Background(), datatest.Unknown)
	require.ErrorIs(t, err, data.ErrNotFound)
	rel, _ := data.ModuleIndexPath(datatest.Unknown)
	require.Equal(t, 1, srv.Requests(rel))
}

func TestTransientErrorIsRetriedOnce(t *testing.T) {
	var calls atomic.Int32
	files := datatest.Files()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "boom", http.StatusBadGateway)
			return
		}
		rel, _ := stringsCut(r.URL.Path, "/v1/")
		_, _ = w.Write(files[rel])
	}))
	defer ts.Close()
	body, err := data.NewHTTPSource(ts.URL+"/v1/", nil, nil).Fetch(context.Background(), data.KindGlobal, "advisories.json")
	require.NoError(t, err)
	require.NotEmpty(t, body)
	require.EqualValues(t, 2, calls.Load())
}

func stringsCut(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && s[:len(prefix)] == prefix {
		return s[len(prefix):], true
	}
	return s, false
}

func TestSlowUpstreamTimesOutAsUnavailable(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := data.NewHTTPSource(ts.URL+"/v1/", nil, nil).Fetch(ctx, data.KindGlobal, "feed.json")
	require.ErrorIs(t, err, data.ErrUnavailable)
}

func TestConnectionRefusedIsUnavailable(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	base := ts.URL + "/v1/"
	ts.Close()
	_, err := data.NewHTTPSource(base, nil, nil).Fetch(context.Background(), data.KindGlobal, "feed.json")
	require.ErrorIs(t, err, data.ErrUnavailable)
}

func TestMalformedAndWrongSchemaFilesAreUnavailable(t *testing.T) {
	srv := newServer(t)
	rel, _ := data.ModuleIndexPath(datatest.Lo)
	srv.Set(rel, []byte(`{"schema":1,`))
	s := newStore(t, srv)
	_, err := s.Index(context.Background(), datatest.Lo)
	require.ErrorIs(t, err, data.ErrUnavailable)

	srv.Set(rel, []byte(`{"schema":2,"module":"`+datatest.Lo+`","latest":"v1.1.0"}`))
	_, err = s.Index(context.Background(), datatest.Lo)
	require.ErrorIs(t, err, data.ErrUnavailable, "unknown schema must not be rendered")

	srv.Set(rel, []byte(`{"schema":1,"module":"example.com/other","latest":"v1.1.0"}`))
	_, err = s.Index(context.Background(), datatest.Lo)
	require.ErrorIs(t, err, data.ErrUnavailable, "a file holding another module is corrupt")
}

func TestGlobalFailureIsRetriedOnlyAfterCooldown(t *testing.T) {
	srv := newServer(t)
	srv.SetStatus("advisories.json", http.StatusInternalServerError)
	now := time.Date(2026, 2, 20, 0, 0, 0, 0, time.UTC)
	s := newStore(t, srv, func(o *data.Options) { o.Now = func() time.Time { return now } })

	_, err := s.Global(context.Background())
	require.ErrorIs(t, err, data.ErrUnavailable)
	calls := srv.Requests("advisories.json")

	_, err = s.Global(context.Background())
	require.ErrorIs(t, err, data.ErrUnavailable)
	require.Equal(t, calls, srv.Requests("advisories.json"), "no new fetch within the cooldown")

	srv.SetStatus("advisories.json", http.StatusOK)
	now = now.Add(data.LoadRetryInterval + time.Second)
	_, err = s.Global(context.Background())
	require.NoError(t, err)
}

func TestMissingOptionalFilesAreEmpty(t *testing.T) {
	files := datatest.Files()
	delete(files, "compare.json")
	delete(files, "feed.json")
	srv := datatest.NewServer(files)
	defer srv.Close()
	g, err := newStore(t, srv).Global(context.Background())
	require.NoError(t, err)
	require.Empty(t, g.Compare)
	require.Empty(t, g.Feed.Releases)
}

func TestMissingCatalogFailsTheLoad(t *testing.T) {
	files := datatest.Files()
	delete(files, "modules.json")
	srv := datatest.NewServer(files)
	defer srv.Close()
	_, err := newStore(t, srv).Global(context.Background())
	require.ErrorIs(t, err, data.ErrNotFound)
}

type recorder struct {
	mu                      sync.Mutex
	loaded, failed          int
	hits, misses, evictions int
}

func (r *recorder) Hit(string)            { r.mu.Lock(); r.hits++; r.mu.Unlock() }
func (r *recorder) Miss(string)           { r.mu.Lock(); r.misses++; r.mu.Unlock() }
func (r *recorder) Evict(_ string, n int) { r.mu.Lock(); r.evictions += n; r.mu.Unlock() }
func (r *recorder) Bytes(string, int64)   {}
func (r *recorder) Loaded(int, int, int, time.Time, time.Time) {
	r.mu.Lock()
	r.loaded++
	r.mu.Unlock()
}
func (r *recorder) LoadFailed() { r.mu.Lock(); r.failed++; r.mu.Unlock() }

func TestReloadSwapsGlobalsClearsCachesAndKeepsOldDataOnFailure(t *testing.T) {
	srv := newServer(t)
	rec := &recorder{}
	s := newStore(t, srv, func(o *data.Options) { o.Observer = rec })
	ctx := context.Background()

	g1, err := s.Global(ctx)
	require.NoError(t, err)
	_, err = s.Version(ctx, datatest.Lo, "v1.1.0")
	require.NoError(t, err)
	vrel, _ := data.VersionPath(datatest.Lo, "v1.1.0")
	require.Equal(t, 1, srv.Requests(vrel))

	g2, err := s.Reload(ctx)
	require.NoError(t, err)
	require.NotSame(t, g1, g2)
	_, err = s.Version(ctx, datatest.Lo, "v1.1.0")
	require.NoError(t, err)
	require.Equal(t, 2, srv.Requests(vrel), "reload clears the LRUs")

	srv.SetStatus("modules.json", http.StatusInternalServerError)
	_, err = s.Reload(ctx)
	require.ErrorIs(t, err, data.ErrUnavailable)
	g3, err := s.Global(ctx)
	require.NoError(t, err)
	require.Same(t, g2, g3, "a failed reload keeps serving the previous data")
	require.Equal(t, 2, rec.loaded)
	require.Equal(t, 1, rec.failed)
}

func TestLRUStaysUnderBudgetAndEvicts(t *testing.T) {
	srv := newServer(t)
	rec := &recorder{}
	// A budget that holds one parsed version file at most.
	s := newStore(t, srv, func(o *data.Options) { o.VersionBudget = 6 << 10; o.Observer = rec })
	ctx := context.Background()
	for _, v := range []struct{ m, v string }{{datatest.Lo, "v1.1.0"}, {datatest.Lo, "v1.0.0"}, {datatest.Azure, "v0.2.0"}, {datatest.Azure, "v0.1.0"}} {
		_, err := s.Version(ctx, v.m, v.v)
		require.NoError(t, err)
	}
	require.Positive(t, rec.evictions, "a small budget forces evictions")
}

func TestConcurrentMissesFetchOnce(t *testing.T) {
	srv := newServer(t)
	s := newStore(t, srv)
	vrel, _ := data.VersionPath(datatest.Lo, "v1.1.0")
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Version(context.Background(), datatest.Lo, "v1.1.0")
			require.NoError(t, err)
		}()
	}
	wg.Wait()
	require.LessOrEqual(t, srv.Requests(vrel), 2, "singleflight collapses concurrent misses")
}

func TestCancelledCallerGetsErrorWithoutBreakingTheLoad(t *testing.T) {
	srv := newServer(t)
	s := newStore(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Index(ctx, datatest.Lo)
	require.ErrorIs(t, err, data.ErrUnavailable)
}

func TestSitemapStream(t *testing.T) {
	srv := newServer(t)
	st, err := data.NewHTTPSource(srv.BaseURL(), nil, nil).Open(context.Background(), data.KindSitemap, "sitemaps/index.xml")
	require.NoError(t, err)
	defer func() { _ = st.Body.Close() }()
	body, err := io.ReadAll(st.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "<sitemapindex")

	_, err = data.NewHTTPSource(srv.BaseURL(), nil, nil).Open(context.Background(), data.KindSitemap, "sitemaps/nope.xml")
	require.ErrorIs(t, err, data.ErrNotFound)
}

func TestSitemapPathValidation(t *testing.T) {
	for _, ok := range []string{"index.xml", "hubs-1.xml", "versions-2026-W07.xml", "versions-2026-W07-2.xml", "recent.xml", "recent-3.xml"} {
		_, valid := data.SitemapPath(ok)
		require.True(t, valid, ok)
	}
	for _, bad := range []string{"", "../index.xml", "index.json", "hubs-.xml", "versions-2026.xml", "a/b.xml", "recent-x.xml", "index.xml/"} {
		_, valid := data.SitemapPath(bad)
		require.False(t, valid, bad)
	}
}

func TestDirSourceReadsGzipAndPlainFiles(t *testing.T) {
	dir := t.TempDir()
	v1 := filepath.Join(dir, "v1", "modules", "github.com", "!azure", "example-sdk")
	require.NoError(t, os.MkdirAll(v1, 0o755))
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, err := zw.Write([]byte(`{"hello":"gzip"}`))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(filepath.Join(v1, "@index.json"), gz.Bytes(), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v1", "feed.json"), []byte(`{"hello":"plain"}`), 0o600))

	src := data.NewDirSource(dir, nil)
	got, err := src.Fetch(context.Background(), data.KindGlobal, "modules/github.com/!azure/example-sdk/@index.json")
	require.NoError(t, err)
	require.JSONEq(t, `{"hello":"gzip"}`, string(got))
	got, err = src.Fetch(context.Background(), data.KindGlobal, "feed.json")
	require.NoError(t, err)
	require.JSONEq(t, `{"hello":"plain"}`, string(got))

	_, err = src.Fetch(context.Background(), data.KindGlobal, "absent.json")
	require.True(t, errors.Is(err, data.ErrNotFound))
	_, err = src.Fetch(context.Background(), data.KindGlobal, "../outside.json")
	require.True(t, errors.Is(err, data.ErrNotFound), "paths cannot leave the data directory")
	_, err = src.Fetch(context.Background(), data.KindGlobal, "/etc/passwd")
	require.True(t, errors.Is(err, data.ErrNotFound))
}

func TestHTTPSourceInflatesRawGzipBodies(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(`{"ok":true}`))
	require.NoError(t, zw.Close())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Raw gzip bytes without Content-Encoding: what a CDN may serve for a .gz-stored object.
		_, _ = w.Write(gz.Bytes())
	}))
	defer ts.Close()
	got, err := data.NewHTTPSource(ts.URL+"/v1/", nil, nil).Fetch(context.Background(), data.KindGlobal, "feed.json")
	require.NoError(t, err)
	require.JSONEq(t, `{"ok":true}`, string(got))
}

type fetchLog struct {
	mu      sync.Mutex
	entries []string
}

func (f *fetchLog) Fetched(kind data.Kind, status int, cfCache string, _ time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, string(kind)+"/"+http.StatusText(status)+"/"+cfCache)
}
func (f *fetchLog) Retried(data.Kind)  {}
func (f *fetchLog) TimedOut(data.Kind) {}

func TestFetchObserverSeesKindStatusAndCacheHeader(t *testing.T) {
	srv := newServer(t)
	obs := &fetchLog{}
	_, err := data.NewHTTPSource(srv.BaseURL(), nil, obs).Fetch(context.Background(), data.KindGlobal, "feed.json")
	require.NoError(t, err)
	require.Equal(t, []string{"global/OK/HIT"}, obs.entries)
}
