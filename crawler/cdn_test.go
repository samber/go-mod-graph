package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCDN serves the objects of a fakeS3 under /v1/..., like the public data API in front of
// the bucket: gzip objects carry Content-Encoding, a missing key is a 404. hidden keys answer
// 404 even when stored, which is a 404 the CDN cached before the file was written.
type fakeCDN struct {
	srv *httptest.Server
	s3  *fakeS3

	mu         sync.Mutex
	hidden     map[string]bool
	requests   map[string]int // "METHOD key" -> count
	afterWrite []string       // keys requested after this run's S3 PUT of the same key
	trackWrite bool
}

func newFakeCDN(t *testing.T, s3 *fakeS3) *fakeCDN {
	t.Helper()
	c := &fakeCDN{s3: s3, hidden: map[string]bool{}, requests: map[string]int{}}
	c.srv = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *fakeCDN) url() string { return c.srv.URL + "/v1/" }

func (c *fakeCDN) serve(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/")
	c.mu.Lock()
	c.requests[r.Method+" "+key]++
	hidden, track := c.hidden[key], c.trackWrite
	c.mu.Unlock()
	if track && c.s3.callCount("PUT", key) > 0 {
		c.mu.Lock()
		c.afterWrite = append(c.afterWrite, key)
		c.mu.Unlock()
	}
	obj, ok := c.s3.object(key)
	if !ok || hidden {
		http.NotFound(w, r)
		return
	}
	for k, v := range obj.headers {
		if !strings.HasPrefix(strings.ToLower(k), "x-amz-meta-") {
			w.Header()[k] = v
		}
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(obj.body)
}

func (c *fakeCDN) count(method, key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests[method+" "+key]
}

// cdnEnv is a crawl environment whose reads go through a fake CDN and whose writes go to a fake S3.
type cdnEnv struct {
	*env
	s3  *fakeS3
	cdn *fakeCDN
}

func newCDNEnv(t *testing.T, seeds ...string) *cdnEnv {
	t.Helper()
	e := newEnv(t, seeds...)
	e.populate()
	f := newFakeS3(t, testBucket)
	cdn := newFakeCDN(t, f)
	reader, err := NewHTTPReader(cdn.url(), HTTPOptions{Backoff: time.Millisecond})
	require.NoError(t, err)
	e.override = splitStore{Reader: reader, Writer: newTestS3(t, f, 1)}
	return &cdnEnv{env: e, s3: f, cdn: cdn}
}

func TestCDNCrawlNeverCallsTheStorageAPIToRead(t *testing.T) {
	e := newCDNEnv(t, testRoot)
	e.cdn.trackWrite = true

	_, err := e.run(0, true)
	require.NoError(t, err)
	// The fake S3 fails the test on any GET, HEAD or LIST; check the writes landed.
	for _, k := range []string{rootDir + "@v/v1.0.0.json", rootDir + "@index.json", rootDir + "@v/v1.0.0.mod", rootDir + "@v/v1.0.0.info", depRaw + ".mod", "v1/modules.json"} {
		_, ok := e.s3.object(k)
		assert.True(t, ok, k)
	}
	mod, _ := e.s3.object(depRaw + ".mod")
	assert.Equal(t, e.proxy.files["/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"], string(mod.body), "raw bytes are the proxy's")
	assert.Equal(t, "text/plain; charset=utf-8", mod.headers.Get("Content-Type"))
	assert.Empty(t, mod.headers.Get("Content-Encoding"), "raw files are not gzipped")
	info, _ := e.s3.object(rootDir + "@v/v1.0.0.info")
	assert.Equal(t, "application/json", info.headers.Get("Content-Type"))

	e.cdn.mu.Lock()
	assert.Empty(t, e.cdn.afterWrite, "a key written during the run is never read back")
	e.cdn.trackWrite = false
	e.cdn.mu.Unlock()

	// Second run: everything is read through the CDN, the proxy is not asked for any .mod or .info.
	proxyFiles := e.proxy.hitsWithSuffix(".mod") + e.proxy.hitsWithSuffix(".info")
	puts := e.s3.callCount("PUT", depRaw+".mod") + e.s3.callCount("PUT", rootDir+"@v/v1.0.0.json")
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.VersionsWritten.Load())
	assert.Equal(t, proxyFiles, e.proxy.hitsWithSuffix(".mod")+e.proxy.hitsWithSuffix(".info"), "second run hits no proxy .mod or .info")
	assert.Equal(t, puts, e.s3.callCount("PUT", depRaw+".mod")+e.s3.callCount("PUT", rootDir+"@v/v1.0.0.json"), "nothing is uploaded twice")
	assert.Positive(t, e.cdn.count("GET", "v1/modules.json"), "the previous state is read through the CDN")
	assert.Positive(t, e.cdn.count("GET", rootDir+"@index.json"))
	assert.Positive(t, st.FilesSkippedSame, "unchanged mutable files are skipped by comparing with the CDN copy")
}

func TestCDNCachedNotFoundOnRawFileIsFetchedAndPutAgain(t *testing.T) {
	e := newCDNEnv(t, testRoot)
	_, err := e.run(0, true)
	require.NoError(t, err)
	depMod := "/github.com/!dep/!lib/@v/v1.0.0-!r!c.1.mod"
	before, _ := e.s3.object(depRaw + ".mod")
	require.Equal(t, 1, e.s3.callCount("PUT", depRaw+".mod"))
	proxyHits := e.proxy.hitCount(depMod)

	// The CDN still serves the 404 it cached before the first put: the dep go.mod, and the files
	// that make the crawler look at it again (index and the root's v1.0.0 graph file).
	for _, k := range []string{depRaw + ".mod", rootDir + "@index.json", rootDir + "@v/v1.0.0.json"} {
		e.cdn.hidden[k] = true
	}
	st, err := e.run(0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 0, st.VersionsFailed.Load())
	assert.Equal(t, proxyHits+1, e.proxy.hitCount(depMod), "a 404 from the CDN means: fetch from the proxy")
	assert.Equal(t, 2, e.s3.callCount("PUT", depRaw+".mod"), "and put again")
	after, _ := e.s3.object(depRaw + ".mod")
	assert.Equal(t, before.body, after.body, "identical bytes: the overwrite changes nothing")
}

func TestCDNServerErrorOnReadFailsInsteadOfAssumingAbsence(t *testing.T) {
	e := newCDNEnv(t, testRoot)
	_, err := e.run(0, true)
	require.NoError(t, err)
	puts := len(e.s3.keys())
	e.cdn.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	})
	_, err = e.run(0, true)
	require.Error(t, err, "an unreadable catalog stops the run")
	assert.Equal(t, puts, len(e.s3.keys()), "nothing is rewritten on a failed read")
}

func newTestReader(t *testing.T, h http.HandlerFunc) *HTTPReader {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	r, err := NewHTTPReader(srv.URL+"/v1/", HTTPOptions{Backoff: time.Millisecond})
	require.NoError(t, err)
	return r
}

func TestHTTPReaderStatuses(t *testing.T) {
	var calls atomic.Int32
	r := newTestReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/modules.json":
			_, _ = w.Write([]byte("ok"))
		case "/v1/flaky.json":
			if calls.Add(1) == 1 {
				http.Error(w, "x", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("recovered"))
		case "/v1/down.json":
			http.Error(w, "x", http.StatusInternalServerError)
		case "/v1/forbidden.json":
			http.Error(w, "x", http.StatusForbidden)
		default:
			http.NotFound(w, req)
		}
	})
	ctx := context.Background()
	got, err := r.Get(ctx, "v1/modules.json")
	require.NoError(t, err)
	assert.Equal(t, "ok", string(got))

	_, err = r.Get(ctx, "v1/absent.json")
	require.ErrorIs(t, err, ErrNotExist, "404 is absence")
	found, err := r.Exists(ctx, "v1/absent.json")
	require.NoError(t, err)
	assert.False(t, found)
	found, err = r.Exists(ctx, "v1/modules.json")
	require.NoError(t, err)
	assert.True(t, found)

	got, err = r.Get(ctx, "v1/flaky.json")
	require.NoError(t, err, "a 503 is retried")
	assert.Equal(t, "recovered", string(got))

	for _, k := range []string{"v1/down.json", "v1/forbidden.json"} {
		_, err = r.Get(ctx, k)
		require.Error(t, err, k)
		assert.NotErrorIs(t, err, ErrNotExist, k+": only a 404 is absence")
		_, err = r.Exists(ctx, k)
		require.Error(t, err, k)
	}
}

func TestHTTPReaderRejectsKeysOutsideTheDataPrefix(t *testing.T) {
	r := newTestReader(t, func(w http.ResponseWriter, req *http.Request) { t.Errorf("unexpected request %s", req.URL) })
	for _, k := range []string{"modules.json", "v2/x.json", "v1/", "../v1/x"} {
		_, err := r.Get(context.Background(), k)
		require.Error(t, err, k)
	}
}

func TestHTTPReaderTimeout(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	r, err := NewHTTPReader(srv.URL+"/v1/", HTTPOptions{Timeout: 100 * time.Millisecond, Attempts: 1})
	require.NoError(t, err)
	_, err = r.Get(context.Background(), "v1/x.json")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotExist)
}

func TestHTTPReaderBodyCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 100))
	}))
	t.Cleanup(srv.Close)
	r, err := NewHTTPReader(srv.URL+"/v1/", HTTPOptions{MaxBody: 50, Attempts: 1})
	require.NoError(t, err)
	_, err = r.Get(context.Background(), "v1/x.json")
	require.ErrorIs(t, err, ErrMalformed)
}

func gz(t *testing.T, s string) []byte {
	t.Helper()
	z, err := gzipBytes([]byte(s))
	require.NoError(t, err)
	return z
}

func TestPublisherGetDecodesGzipWithOrWithoutContentEncoding(t *testing.T) {
	r := newTestReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/header.json":
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gz(t, `{"a":1}`))
		case "/v1/noheader.json":
			// A CDN that drops Content-Encoding hands the client the stored gzip bytes.
			w.Header().Set("Content-Encoding", "identity")
			_, _ = w.Write(gz(t, `{"a":2}`))
		case "/v1/plain.json":
			_, _ = w.Write([]byte(`{"a":3}`))
		default:
			http.NotFound(w, req)
		}
	})
	p := NewPublisher(splitStore{Reader: r, Writer: NewLocalStore(t.TempDir())})
	for k, want := range map[string]string{"v1/header.json": `{"a":1}`, "v1/noheader.json": `{"a":2}`, "v1/plain.json": `{"a":3}`} {
		got, err := p.Get(context.Background(), k)
		require.NoError(t, err, k)
		assert.Equal(t, want, string(got), k)
	}
}

// countingReader counts reads, to prove how often the Publisher goes to the CDN.
type countingReader struct {
	Reader
	gets, exists atomic.Int32
}

func (c *countingReader) Get(ctx context.Context, key string) ([]byte, error) {
	c.gets.Add(1)
	return c.Reader.Get(ctx, key)
}

func (c *countingReader) Exists(ctx context.Context, key string) (bool, error) {
	c.exists.Add(1)
	return c.Reader.Exists(ctx, key)
}

func TestPublisherReadsAMutableKeyOnceThenTrustsItsHash(t *testing.T) {
	local := NewLocalStore(t.TempDir())
	seed := NewPublisher(local)
	ctx := context.Background()
	_, err := seed.PutMutable(ctx, "v1/g.json", []byte(`{"v":1}`), mediaJSON)
	require.NoError(t, err)

	cr := &countingReader{Reader: local}
	p := NewPublisher(splitStore{Reader: cr, Writer: local})
	wrote, err := p.PutMutable(ctx, "v1/g.json", []byte(`{"v":1}`), mediaJSON)
	require.NoError(t, err)
	assert.False(t, wrote, "same content as the stored copy")
	wrote, err = p.PutMutable(ctx, "v1/g.json", []byte(`{"v":2}`), mediaJSON)
	require.NoError(t, err)
	assert.True(t, wrote)
	wrote, err = p.PutMutable(ctx, "v1/g.json", []byte(`{"v":2}`), mediaJSON)
	require.NoError(t, err)
	assert.False(t, wrote, "the hash of what this run wrote is remembered")
	assert.EqualValues(t, 1, cr.gets.Load(), "one read of the key for the whole run")
}

func TestPublisherRefusesToReadBackAWrittenKey(t *testing.T) {
	local := NewLocalStore(t.TempDir())
	cr := &countingReader{Reader: local}
	p := NewPublisher(splitStore{Reader: cr, Writer: local})
	ctx := context.Background()
	require.NoError(t, p.PutRaw(ctx, "v1/modules/m/@v/v1.0.0.mod", []byte("module m\n"), rawPutOptions(rawModExt)))
	_, err := p.GetRaw(ctx, "v1/modules/m/@v/v1.0.0.mod")
	require.ErrorIs(t, err, errReadAfterWrite)
	found, err := p.Exists(ctx, "v1/modules/m/@v/v1.0.0.mod")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Zero(t, cr.gets.Load()+cr.exists.Load(), "no read at all for a key written this run")
}
