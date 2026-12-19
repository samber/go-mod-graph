package pages_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestCacheTagPerRouteClass pins the Cache-Tag of every route class: the purge workflow is
// written against these exact values (spec §7).
func TestCacheTagPerRouteClass(t *testing.T) {
	e := newEnv(t, "")
	cases := []struct{ name, path, want string }{
		{"hub of a seed", hubLo, "modules,hub,latest,seed,m:github.com/samber/lo"},
		{"hub with an uppercase path", hubAzure, "modules,hub,latest,seed,m:github.com/!azure/example-sdk"},
		{"hub of a dependency", hubDepOnly, "modules,hub,latest,dependency,m:example.com/dep-only"},
		{"latest version page", versionLo, "modules,version,latest,seed,m:github.com/samber/lo"},
		{"older version page", versionLoOld, "modules,version,seed,m:github.com/samber/lo"},
		{"older version page, uppercase path", versionAzOld, "modules,version,seed,m:github.com/!azure/example-sdk"},
		{"badge", "/badge/github.com/samber/lo.svg", "modules,badge,latest,m:github.com/samber/lo"},
		{"badge of a dependency", "/badge/example.com/dep-only.svg", "modules,badge,latest,m:example.com/dep-only"},
		{"compare", comparePath, "lists,compare,latest"},
		{"top", "/top/", "lists,top"},
		{"feed", "/feed/", "lists,feed"},
		{"feed week", "/feed/2026-W07/", "lists,feed"},
		{"feed xml", "/feed.xml", "lists,feed"},
		{"sitemap index", "/sitemaps/index.xml", "lists,sitemap"},
		{"sitemap recent", "/sitemaps/recent.xml", "lists,sitemap"},
		{"sitemap hubs", "/sitemaps/hubs-1.xml", "lists,sitemap"},
		{"sitemap closed week", "/sitemaps/versions-2026-W07.xml", "lists,sitemap"},
		{"robots", "/robots.txt", "lists"},
		{"404 unknown module", "/m/example.com/unknown/", "notfound"},
		{"404 unknown version", "/m/github.com/samber/lo/@v9.9.9/", "notfound"},
		{"404 unknown path", "/nope", "notfound"},
		{"404 unknown compare", "/compare/a-vs-b/", "notfound"},
		{"404 unknown badge", "/badge/example.com/unknown.svg", "notfound"},
		{"404 unknown feed week", "/feed/2001-W01/", "notfound"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.get(tc.path)
			require.Equal(t, tc.want, rec.Header().Get("Cache-Tag"), tc.path)
			// The tags are headers only: the body must stay deterministic and tag-free.
			require.NotContains(t, rec.Body.String(), "Cache-Tag")
			require.NotContains(t, rec.Body.String(), "modules,")
		})
	}
}

func TestCacheTagAbsentFromRedirectsAndErrors(t *testing.T) {
	e := newEnv(t, "")
	for _, p := range []string{"/top", "/m/github.com/samber/lo", "/m/github.com/samber/lo/@latest/", "/feed"} {
		rec := e.get(p)
		require.Equal(t, http.StatusMovedPermanently, rec.Code, p)
		require.Empty(t, rec.Header().Get("Cache-Tag"), p)
	}

	// A failing data API answers 503 no-store: a tag would make the failure purgeable, not cacheable.
	e.srv.SetStatus("advisories.json", http.StatusInternalServerError)
	rec := e.get(hubLo)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Empty(t, rec.Header().Get("Cache-Tag"))
}

func TestCacheTagSurvivesConditionalRequests(t *testing.T) {
	e := newEnv(t, "")
	first := e.get(hubLo)
	rec := e.do(http.MethodGet, hubLo, "If-None-Match", first.Header().Get("ETag"))
	require.Equal(t, http.StatusNotModified, rec.Code)
	require.Equal(t, first.Header().Get("Cache-Tag"), rec.Header().Get("Cache-Tag"))
	require.False(t, strings.Contains(rec.Body.String(), "modules"))
}
