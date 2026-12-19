package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestProxy(t *testing.T, f *fakeProxy) *Proxy {
	t.Helper()
	return NewProxy(f.srv.URL, testHTTP)
}

func TestProxyListParsesLines(t *testing.T) {
	f := newFakeProxy(t)
	f.setFile("/example.com/m/@v/list", "v1.0.0\r\nv1.1.0\n\n  v2.0.0+incompatible \n")
	got, err := newTestProxy(t, f).List(context.Background(), "example.com/m")
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.0.0", "v1.1.0", "v2.0.0+incompatible"}, got)
}

func TestProxyListEmpty(t *testing.T) {
	f := newFakeProxy(t)
	f.setFile("/example.com/m/@v/list", "")
	got, err := newTestProxy(t, f).List(context.Background(), "example.com/m")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestProxyEscapesUppercase(t *testing.T) {
	f := newFakeProxy(t)
	f.addMod("github.com/BurntSushi/toml", "v1.0.0-RC.1", "1.16")
	data, err := newTestProxy(t, f).Mod(context.Background(), "github.com/BurntSushi/toml", "v1.0.0-RC.1")
	require.NoError(t, err)
	assert.Contains(t, string(data), "module github.com/BurntSushi/toml")
	assert.Equal(t, 1, f.hitCount("/github.com/!burnt!sushi/toml/@v/v1.0.0-!r!c.1.mod"))
}

func TestProxyInvalidInputsRejectedBeforeRequest(t *testing.T) {
	f := newFakeProxy(t)
	p := newTestProxy(t, f)
	_, err := p.List(context.Background(), "../etc/passwd")
	require.Error(t, err)
	_, err = p.Mod(context.Background(), "example.com/m", "../v1")
	require.Error(t, err)
	assert.Empty(t, f.allPaths())
}

func TestProxyNotFoundNoRetry(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusGone} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			f := newFakeProxy(t)
			f.setScript("/example.com/m/@v/v1.0.0.mod", code, code, code)
			_, err := newTestProxy(t, f).Mod(context.Background(), "example.com/m", "v1.0.0")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrNotFound)
			assert.Equal(t, 1, f.hitCount("/example.com/m/@v/v1.0.0.mod"))
		})
	}
}

func TestProxy429ThenSuccess(t *testing.T) {
	f := newFakeProxy(t)
	f.addMod("example.com/m", "v1.0.0", "1.21")
	f.setScript("/example.com/m/@v/v1.0.0.mod", 429, 429)
	data, err := newTestProxy(t, f).Mod(context.Background(), "example.com/m", "v1.0.0")
	require.NoError(t, err)
	assert.Contains(t, string(data), "module example.com/m")
	assert.Equal(t, 3, f.hitCount("/example.com/m/@v/v1.0.0.mod"))
}

func TestProxy500ExhaustsRetries(t *testing.T) {
	f := newFakeProxy(t)
	f.setScript("/example.com/m/@v/v1.0.0.mod", 500, 500, 500, 500, 500)
	_, err := newTestProxy(t, f).Mod(context.Background(), "example.com/m", "v1.0.0")
	require.Error(t, err)
	assert.False(t, isPermanent(err), "a 500 must stay retryable on the next run")
	var se *StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 500, se.Code)
	assert.Equal(t, testHTTP.Attempts, f.hitCount("/example.com/m/@v/v1.0.0.mod"))
}

func TestProxyOther4xxNoRetryAndNotPermanent(t *testing.T) {
	f := newFakeProxy(t)
	f.setScript("/example.com/m/@v/v1.0.0.mod", 403, 403)
	_, err := newTestProxy(t, f).Mod(context.Background(), "example.com/m", "v1.0.0")
	require.Error(t, err)
	assert.False(t, isPermanent(err))
	assert.Equal(t, 1, f.hitCount("/example.com/m/@v/v1.0.0.mod"))
}

func TestProxyConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := NewProxy(url, testHTTP).List(context.Background(), "example.com/m")
	require.Error(t, err)
	assert.False(t, isPermanent(err))
	assert.Contains(t, err.Error(), "after 3 attempts")
}

func TestProxyTimeout(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	p := NewProxy(srv.URL, HTTPOptions{Timeout: 30 * time.Millisecond, Attempts: 2, Backoff: time.Millisecond})
	start := time.Now()
	_, err := p.List(context.Background(), "example.com/m")
	require.Error(t, err)
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.EqualValues(t, 2, hits.Load())
}

func TestProxyContextCancelStopsRetries(t *testing.T) {
	f := newFakeProxy(t)
	f.setScript("/example.com/m/@v/list", 500, 500, 500, 500, 500)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newTestProxy(t, f).List(ctx, "example.com/m")
	require.ErrorIs(t, err, context.Canceled)
}

func TestProxyRetryAfterHonoured(t *testing.T) {
	c := newHTTPClient(testHTTP)
	assert.Equal(t, 2*time.Second, c.waitFor(1, 2*time.Second))
	assert.Equal(t, maxRetryAfter, c.waitFor(1, time.Hour))
	assert.Equal(t, time.Millisecond, c.waitFor(1, 0))
	assert.Equal(t, 4*time.Millisecond, c.waitFor(3, 0))
	assert.Equal(t, maxBackoff, c.waitFor(40, 0), "cap must hold even for huge attempt counts")
	assert.Equal(t, time.Duration(0), parseRetryAfter("-3"))
	assert.Equal(t, time.Duration(0), parseRetryAfter("soon"))
	assert.Equal(t, 7*time.Second, parseRetryAfter("7"))
}

func TestProxyInfoMalformed(t *testing.T) {
	tests := map[string]string{
		"not json":       "<html>oops</html>",
		"empty":          "",
		"no version":     `{"Time":"2024-01-01T00:00:00Z"}`,
		"wrong type":     `{"Version":42}`,
		"truncated json": `{"Version":"v1.0.0",`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFakeProxy(t)
			f.setFile("/example.com/m/@v/v1.0.0.info", body)
			_, err := newTestProxy(t, f).Info(context.Background(), "example.com/m", "v1.0.0")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrMalformed)
			assert.True(t, isPermanent(err))
		})
	}
}

func TestProxyLatest(t *testing.T) {
	f := newFakeProxy(t)
	f.setLatest("example.com/m", "v1.4.0")
	v, err := newTestProxy(t, f).Latest(context.Background(), "example.com/m")
	require.NoError(t, err)
	assert.Equal(t, "v1.4.0", v)

	f.setFile("/example.com/n/@latest", "garbage")
	_, err = newTestProxy(t, f).Latest(context.Background(), "example.com/n")
	assert.ErrorIs(t, err, ErrMalformed)
}

func TestStableVersions(t *testing.T) {
	got := stableVersions([]string{
		"v1.10.0", "v1.2.0", "v1.3.0-rc.1", "v0.0.0-20200101000000-aaaaaaaaaaaa",
		"v2.0.0+incompatible", "not-a-version", "v1", "v1.0.0-RC.1", "",
	})
	assert.Equal(t, []string{"v1.2.0", "v1.10.0", "v2.0.0+incompatible"}, got)
}
