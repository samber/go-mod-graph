package spa

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":              {Data: []byte(`<!doctype html><div id="root"></div><script src="/assets/index-AbC123.js"></script>`)},
		"favicon.svg":             {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
		"assets/index-AbC123.js":  {Data: []byte(`console.log("app")`)},
		"assets/index-9z8y7x.css": {Data: []byte(`body{margin:0}`)},
		".gitkeep":                {Data: nil},
	}
}

func serve(t *testing.T, h http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, http.NoBody)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func newHandler(t *testing.T) *Handler {
	t.Helper()
	h, err := New(testFS())
	require.NoError(t, err)
	return h
}

func TestServesFilesWithCachePolicy(t *testing.T) {
	h := newHandler(t)
	tests := []struct {
		name        string
		target      string
		wantType    string
		wantCache   string
		wantContain string
	}{
		{"root serves index.html", "/", "text/html; charset=utf-8", IndexCacheControl, `<div id="root">`},
		{"root with the SPA query string", "/?mod=github.com/samber/lo&version=v1.0.0", "text/html; charset=utf-8", IndexCacheControl, `<div id="root">`},
		{"explicit index.html", "/index.html", "text/html; charset=utf-8", IndexCacheControl, `<div id="root">`},
		{"hashed js asset is immutable", "/assets/index-AbC123.js", "text/javascript; charset=utf-8", AssetCacheControl, "console.log"},
		{"hashed css asset is immutable", "/assets/index-9z8y7x.css", "text/css; charset=utf-8", AssetCacheControl, "margin"},
		{"unhashed root file has a short TTL", "/favicon.svg", "image/svg+xml", StaticCacheControl, "<svg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, h, http.MethodGet, tt.target, nil)
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.wantType, rec.Header().Get("Content-Type"))
			assert.Equal(t, tt.wantCache, rec.Header().Get("Cache-Control"))
			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
			assert.NotEmpty(t, rec.Header().Get("ETag"))
			assert.Contains(t, rec.Body.String(), tt.wantContain)
		})
	}
}

func TestImmutableHeaderOnlyUnderAssets(t *testing.T) {
	h := newHandler(t)
	for _, target := range []string{"/", "/index.html", "/favicon.svg"} {
		rec := serve(t, h, http.MethodGet, target, nil)
		assert.NotContains(t, rec.Header().Get("Cache-Control"), "immutable", target)
	}
}

func TestUnknownPathsAre404WithoutSPAFallback(t *testing.T) {
	h := newHandler(t)
	for _, target := range []string{
		"/m/github.com/samber/lo/", "/nope", "/assets/", "/assets", "/assets/missing-abc.js",
		"/.gitkeep", "/../etc/passwd", "/assets/../../secret", "/%2e%2e/secret", "//index.html.bak",
	} {
		t.Run(target, func(t *testing.T) {
			rec := serve(t, h, http.MethodGet, target, nil)
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.NotContains(t, rec.Body.String(), `<div id="root">`)
		})
	}
}

func TestConditionalRequest(t *testing.T) {
	h := newHandler(t)
	first := serve(t, h, http.MethodGet, "/assets/index-AbC123.js", nil)
	etag := first.Header().Get("ETag")
	require.NotEmpty(t, etag)

	again := serve(t, h, http.MethodGet, "/assets/index-AbC123.js", map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, again.Code)
	assert.Empty(t, again.Body.String())
}

func TestHeadHasHeadersWithoutBody(t *testing.T) {
	rec := serve(t, newHandler(t), http.MethodHead, "/", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, IndexCacheControl, rec.Header().Get("Cache-Control"))
	assert.Empty(t, rec.Body.String())
}

func TestHasIndex(t *testing.T) {
	assert.True(t, newHandler(t).HasIndex())

	empty, err := New(fstest.MapFS{".gitkeep": {}})
	require.NoError(t, err)
	assert.False(t, empty.HasIndex())
	assert.Equal(t, http.StatusNotFound, serve(t, empty, http.MethodGet, "/", nil).Code,
		"an unbuilt bundle answers 404 rather than an empty 200")
}

// The embedded directory always exists and is readable, even when only the placeholder is present.
func TestEmbeddedDistIsReadable(t *testing.T) {
	dist, err := Dist()
	require.NoError(t, err)
	h, err := New(dist)
	require.NoError(t, err)
	assert.NotNil(t, h)
}

func TestFillReplacesMarkersAndRefreshesETag(t *testing.T) {
	fsys := fstest.MapFS{"index.html": {Data: []byte(`<body><!--chrome:nav--><div id="root"></div><!--chrome:footer--></body>`)}}
	h, err := New(fsys)
	require.NoError(t, err)
	before := serve(t, h, http.MethodGet, "/", nil).Header().Get("ETag")

	require.NoError(t, h.Fill(map[string]string{"<!--chrome:nav-->": "<header>nav</header>", "<!--chrome:footer-->": "<footer>foot</footer>"}))

	rec := serve(t, h, http.MethodGet, "/", nil)
	assert.Equal(t, `<body><header>nav</header><div id="root"></div><footer>foot</footer></body>`, rec.Body.String())
	assert.NotEqual(t, before, rec.Header().Get("ETag"), "the ETag follows the filled body")
	assert.Equal(t, IndexCacheControl, rec.Header().Get("Cache-Control"))
}

func TestFillRejectsMissingOrRepeatedMarker(t *testing.T) {
	for name, page := range map[string]string{"missing": `<div id="root"></div>`, "repeated": `<!--chrome:nav--><!--chrome:nav-->`} {
		t.Run(name, func(t *testing.T) {
			h, err := New(fstest.MapFS{"index.html": {Data: []byte(page)}})
			require.NoError(t, err)
			require.Error(t, h.Fill(map[string]string{"<!--chrome:nav-->": "x"}))
			assert.Equal(t, page, serve(t, h, http.MethodGet, "/", nil).Body.String(), "a failed fill leaves the shell untouched")
		})
	}
}

func TestFillWithoutIndexIsANoop(t *testing.T) {
	h, err := New(fstest.MapFS{".gitkeep": {}})
	require.NoError(t, err)
	require.NoError(t, h.Fill(map[string]string{"<!--chrome:nav-->": "x"}))
}
