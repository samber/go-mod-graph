package pages_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/datatest"
	"github.com/samber/go-mod-graph/server/internal/httpx"
	"github.com/samber/go-mod-graph/server/internal/pages"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	reloadToken = "test-reload-token"
	// maxHTMLBytes is the uncompressed HTML budget of an SEO page (spec §4 rule 7).
	maxHTMLBytes = 100 * 1024
)

type env struct {
	srv     *datatest.Server
	store   *data.Store
	pages   *pages.Handlers
	handler http.Handler
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newEnv(t testing.TB, token string, mutate ...func(map[string][]byte)) *env {
	t.Helper()
	files := datatest.Files()
	for _, m := range mutate {
		m(files)
	}
	srv := datatest.NewServer(files)
	t.Cleanup(srv.Close)
	store := data.NewStore(data.Options{Source: data.NewHTTPSource(srv.BaseURL(), nil, nil), Logger: discardLogger()})
	p, err := pages.New(pages.Options{Store: store, Logger: discardLogger(), ReloadToken: token})
	require.NoError(t, err)
	mux := http.NewServeMux()
	p.Register(mux)
	mux.Handle("/", p.NotFoundHandler())
	return &env{srv: srv, store: store, pages: p, handler: httpx.Recover(discardLogger())(mux)}
}

func (e *env) do(method, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, http.NoBody)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *env) get(target string) *httptest.ResponseRecorder { return e.do(http.MethodGet, target) }

// Paths of the fixture pages.
const (
	hubLo        = "/m/github.com/samber/lo/"
	versionLo    = "/m/github.com/samber/lo/@v1.1.0/"
	versionLoOld = "/m/github.com/samber/lo/@v1.0.0/"
	hubAzure     = "/m/github.com/Azure/example-sdk/"
	versionAzure = "/m/github.com/Azure/example-sdk/@v0.2.0/"
	versionAzOld = "/m/github.com/Azure/example-sdk/@v0.1.0/"
	hubDepOnly   = "/m/example.com/dep-only/"
	comparePath  = "/compare/lo-vs-example-sdk/"
)

var (
	scriptRE   = regexp.MustCompile(`(?i)<script[^>]*>`)
	titleRE    = regexp.MustCompile(`<title>([^<]*)</title>`)
	descRE     = regexp.MustCompile(`<meta name="description" content="([^"]*)">`)
	canonicalR = regexp.MustCompile(`<link rel="canonical" href="([^"]*)">`)
	robotsRE   = regexp.MustCompile(`<meta name="robots" content="([^"]*)">`)
	h1RE       = regexp.MustCompile(`<h1[ >]`)
)

func match1(t *testing.T, re *regexp.Regexp, body string) string {
	t.Helper()
	m := re.FindStringSubmatch(body)
	require.NotNil(t, m, "no match for %s", re)
	return m[1]
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(path, got, 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "missing golden file: run go test ./internal/pages -update")
	require.Equal(t, string(want), string(got), "golden mismatch for %s: run go test ./internal/pages -update to review the diff", name)
}

func TestGolden(t *testing.T) {
	e := newEnv(t, "")
	cases := []struct{ name, path string }{
		{"hub_lo", hubLo},
		{"hub_azure", hubAzure},
		{"version_lo", versionLo},
		{"version_lo_old", versionLoOld},
		{"version_azure_noindex", versionAzure},
		{"compare", comparePath},
		{"top", "/top/"},
		{"feed", "/feed/"},
		{"feed_week", "/feed/2026-W07/"},
		{"feed_xml", "/feed.xml"},
		{"badge_lo", "/badge/github.com/samber/lo.svg"},
		{"robots", "/robots.txt"},
		{"not_found", "/m/example.com/unknown/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.get(tc.path)
			golden(t, tc.name, rec.Body.Bytes())
		})
	}
}

func TestIndexablePagesRules(t *testing.T) {
	e := newEnv(t, "")
	paths := []string{hubLo, versionLo, versionLoOld, hubAzure, versionAzOld, hubDepOnly, comparePath, "/top/", "/feed/", "/feed/2026-W07/"}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			rec := e.get(p)
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()

			// No client JS except the theme toggle script: the others are the JSON-LD data block.
			for _, s := range scriptRE.FindAllString(body, -1) {
				if s == `<script src="`+e.pages.JSPath()+`" defer>` {
					continue
				}
				require.Equal(t, `<script type="application/ld+json">`, s, "client script in %s", p)
			}
			require.Contains(t, body, `<script src="`+e.pages.JSPath()+`" defer></script>`)
			require.Less(t, len(body), maxHTMLBytes, "HTML budget")
			require.Len(t, h1RE.FindAllString(body, -1), 1, "exactly one <h1>")

			canonical := match1(t, canonicalR, body)
			require.Equal(t, "https://go-mod-graph.samber.dev"+p, canonical, "self-canonical")
			require.Equal(t, "<"+canonical+`>; rel="canonical"`, rec.Header().Get("Link"))

			title, desc := match1(t, titleRE, body), match1(t, descRE, body)
			for _, text := range []string{title, desc} {
				require.NotRegexp(t, `(?i)\d+\s+(known\s+)?(advisor|vulnerab|cve)`, text, "advisory counts change weekly and stay out of title/description")
			}
			require.NotEmpty(t, rec.Header().Get("ETag"))
			require.Contains(t, body, `<link rel="stylesheet" href="`+e.pages.CSSPath()+`">`)
			require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
			require.Contains(t, rec.Header().Get("Content-Security-Policy"), "default-src 'none'")
			require.Contains(t, rec.Header().Get("Content-Security-Policy"), "script-src 'self';", "same-origin scripts only, no inline script")
			require.NotContains(t, rec.Header().Get("Content-Security-Policy"), "unsafe-inline")
		})
	}
}

func TestNoindexRule(t *testing.T) {
	e := newEnv(t, "")
	same := e.get(versionAzure)
	require.Equal(t, http.StatusOK, same.Code)
	require.Equal(t, "noindex, follow", match1(t, robotsRE, same.Body.String()))
	require.Equal(t, "noindex, follow", same.Header().Get("X-Robots-Tag"))
	require.Contains(t, same.Body.String(), `<link rel="canonical" href="https://go-mod-graph.samber.dev`+versionAzure+`">`, "noindex pages keep a self canonical")

	for _, p := range []string{versionLo, versionLoOld, versionAzOld, hubAzure, hubLo} {
		rec := e.get(p)
		require.NotContains(t, rec.Body.String(), `name="robots"`, p)
		require.Empty(t, rec.Header().Get("X-Robots-Tag"), p)
	}
	// A first release has no previous release: it stays indexable even though its diff is empty.
	require.NotContains(t, e.get(versionAzOld).Body.String(), `name="robots"`)
}

func TestCacheControlPerRoute(t *testing.T) {
	e := newEnv(t, "")
	const (
		versionCache = "public, max-age=3600, s-maxage=604800, stale-while-revalidate=604800, stale-if-error=604800"
		listCache    = "public, max-age=300, s-maxage=3600, stale-while-revalidate=3600, stale-if-error=86400"
		otherCache   = "public, max-age=300, s-maxage=2592000"
	)
	cases := []struct{ path, want string }{
		{versionLo, versionCache},
		{versionAzure, versionCache},
		{hubLo, otherCache},
		{comparePath, otherCache},
		{"/top/", listCache},
		{"/feed/", listCache},
		{"/feed/2026-W07/", listCache},
		{"/feed.xml", listCache},
		{"/badge/github.com/samber/lo.svg", otherCache},
		{"/robots.txt", otherCache},
		{"/sitemaps/index.xml", listCache},
		{"/sitemaps/recent.xml", listCache},
		{"/sitemaps/hubs-1.xml", listCache},
		{"/sitemaps/versions-2026-W07.xml", listCache},
		{"/m/example.com/unknown/", "public, max-age=60"},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, e.get(tc.path).Header().Get("Cache-Control"), tc.path)
	}
}

func TestETagAndConditionalRequests(t *testing.T) {
	e := newEnv(t, "")
	first := e.get(versionLo)
	etag := first.Header().Get("ETag")
	require.Regexp(t, `^"[0-9a-f]{32}"$`, etag)

	again := e.get(versionLo)
	require.Equal(t, etag, again.Header().Get("ETag"), "same data, same ETag")

	cond := e.do(http.MethodGet, versionLo, "If-None-Match", etag)
	require.Equal(t, http.StatusNotModified, cond.Code)
	require.Empty(t, cond.Body.Bytes())

	other := e.do(http.MethodGet, versionLo, "If-None-Match", `"stale"`)
	require.Equal(t, http.StatusOK, other.Code)

	require.NotEqual(t, etag, e.get(versionLoOld).Header().Get("ETag"))
}

func TestOutputIsDeterministicAcrossInstances(t *testing.T) {
	a, b := newEnv(t, ""), newEnv(t, "")
	for _, p := range []string{hubLo, versionLo, hubAzure, comparePath, "/top/", "/feed/", "/feed.xml", "/badge/github.com/samber/lo.svg"} {
		for range 3 {
			require.Equal(t, a.get(p).Body.String(), b.get(p).Body.String(), p)
		}
	}
}

func TestHeadRequestHasNoBody(t *testing.T) {
	e := newEnv(t, "")
	for _, p := range []string{hubLo, "/m/example.com/unknown/", "/sitemaps/index.xml", "/robots.txt"} {
		rec := e.do(http.MethodHead, p)
		require.Empty(t, rec.Body.Bytes(), p)
	}
	require.Equal(t, http.StatusOK, e.do(http.MethodHead, hubLo).Code)
	require.Equal(t, http.StatusMethodNotAllowed, e.do(http.MethodPost, hubLo).Code)
}

func TestRedirects(t *testing.T) {
	e := newEnv(t, "")
	cases := []struct{ from, to string }{
		{"/m/github.com/samber/lo", hubLo},
		{"/m/github.com/samber/lo/@v1.1.0", versionLo},
		{"/m/github.com/samber/lo/@latest/", hubLo},
		{"/m/github.com/samber/lo/@latest", hubLo},
		{"/m/github.com/Azure/example-sdk", hubAzure},
		{"/top", "/top/"},
		{"/top/1/", "/top/"},
		{"/top/2", "/top/2/"},
		{"/feed/2026-W07", "/feed/2026-W07/"},
		{"/compare/lo-vs-example-sdk", comparePath},
	}
	for _, tc := range cases {
		rec := e.get(tc.from)
		require.Equal(t, http.StatusMovedPermanently, rec.Code, tc.from)
		require.Equal(t, tc.to, rec.Header().Get("Location"), tc.from)
	}
	require.Equal(t, "public, max-age=3600", e.get("/m/github.com/samber/lo").Header().Get("Cache-Control"))
}

func TestNotFound(t *testing.T) {
	e := newEnv(t, "")
	paths := []string{
		"/m/example.com/unknown/",                  // not in the catalog
		"/m/golang.org/x/text/",                    // discovered, never computed
		"/m/example.com/deep/",                     // discovered, never computed
		"/m/github.com/samber/lo/@v9.9.9/",         // version not in the index
		"/m/github.com/samber/lo/@garbage/",        // not semver
		"/m/github.com/samber/lo/@v1.1.0/extra/",   // extra segment
		"/m/github.com/samber/lo/@/",               // empty version
		"/m/github.com/azure/example-sdk/",         // case is never folded
		"/m/github.com/AZURE/example-sdk/@v0.2.0/", // case is never folded
		"/m/",                             // no module
		"/m/not%20a%20module/",            // invalid path
		"/compare/nope-vs-nothing/",       // not a curated pair
		"/compare/",                       // no slug
		"/feed/2026-W08/",                 // open week (crawl time is inside it)
		"/feed/2025-W52/",                 // no release
		"/feed/2026-W99/",                 // not a week
		"/feed/garbage/",                  // not a week
		"/top/99/",                        // beyond the last page
		"/top/0/",                         // not a page
		"/top/02/",                        // non canonical page number
		"/badge/example.com/unknown.svg",  // unknown module
		"/badge/example.com/deep.svg",     // discovered, never computed
		"/badge/github.com/samber/lo",     // missing .svg
		"/sitemaps/nope.xml",              // not a sitemap name
		"/sitemaps/versions-2026-W01.xml", // valid name, absent file
		"/some/random/path",               // SPA catch-all
		"/feed.xml/extra",                 // not the feed
	}
	for _, p := range paths {
		rec := e.get(p)
		require.Equal(t, http.StatusNotFound, rec.Code, p)
		if !strings.HasPrefix(p, "/sitemaps/") && !strings.HasPrefix(p, "/feed.xml") {
			require.Contains(t, rec.Body.String(), "<h1>Page not found</h1>", p)
			require.Contains(t, rec.Body.String(), `name="robots" content="noindex, follow"`, p)
		}
		require.NotEqual(t, http.StatusOK, rec.Code)
	}
}

func TestPathTraversalNeverReachesTheDataAPI(t *testing.T) {
	e := newEnv(t, "")
	for _, p := range []string{"/sitemaps/../advisories.json", "/sitemaps/%2e%2e/advisories.json", "/badge/../../x.svg", "/m/../top/"} {
		rec := e.get(p)
		require.NotEqual(t, http.StatusOK, rec.Code, p)
	}
	require.Equal(t, 0, e.srv.Requests("advisories.json"))
}

func TestNotFoundIsNotARedirectToSearch(t *testing.T) {
	rec := newEnv(t, "").get("/m/example.com/unknown/")
	require.Empty(t, rec.Header().Get("Location"))
}

func TestUpstreamFailureIs503NeverCached(t *testing.T) {
	e := newEnv(t, "")
	brokenIndex, err := data.ModuleIndexPath(datatest.Broken)
	require.NoError(t, err)
	e.srv.SetStatus(brokenIndex, http.StatusInternalServerError)
	loVersion, err := data.VersionPath(datatest.Lo, "v1.1.0")
	require.NoError(t, err)
	e.srv.SetStatus(loVersion, http.StatusBadGateway)

	for _, p := range []string{"/m/" + datatest.Broken + "/", versionLo, "/badge/" + datatest.Broken + ".svg"} {
		rec := e.get(p)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, p)
		require.Equal(t, "30", rec.Header().Get("Retry-After"), p)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), p)
		require.Empty(t, rec.Header().Get("ETag"), p)
	}
	// Recovery needs no restart: nothing about the failure was cached.
	e.srv.SetStatus(loVersion, http.StatusOK)
	require.Equal(t, http.StatusOK, e.get(versionLo).Code)
}

func TestGlobalDataUnavailableIs503(t *testing.T) {
	e := newEnv(t, "")
	e.srv.SetStatus("advisories.json", http.StatusInternalServerError)
	for _, p := range []string{hubLo, "/top/", "/feed/", "/feed.xml", comparePath} {
		rec := e.get(p)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, p)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), p)
	}
	// robots.txt and 404s need no data.
	require.Equal(t, http.StatusOK, e.get("/robots.txt").Code)
	require.Equal(t, http.StatusNotFound, e.get("/nope").Code)
}

func TestVersionPageContent(t *testing.T) {
	body := newEnv(t, "").get(versionLo).Body.String()

	require.Equal(t, "github.com/samber/lo v1.1.0 dependencies: 2 direct, 6 total | Go Module Dependency Graph", match1(t, titleRE, body))
	require.Contains(t, body, "<h1>github.com/samber/lo v1.1.0 dependencies</h1>")
	require.Contains(t, body, "has 2 direct dependencies and 6 in total, maximum depth 3, Go 1.21. Released 2026-02-10.")
	require.Contains(t, body, `href="/?mod=github.com%2Fsamber%2Flo&amp;version=v1.1.0"`)

	// Graph: crawler-readable labels, summary, truncation notice, links to pages that exist.
	require.Contains(t, body, `<svg xmlns="http://www.w3.org/2000/svg" class="graph-svg"`)
	require.Contains(t, body, "<title id=\"graph-title\">Dependency graph of github.com/samber/lo v1.1.0</title>")
	require.Contains(t, body, ">github.com/samber/lo</text>")
	require.Contains(t, body, `<a href="/m/github.com/Azure/example-sdk/"><g class="g-node">`)
	require.Contains(t, body, "Showing 6 of 7 modules: up to 2 levels from the root, closest first.")

	// Dependency tables: direct, then all, with links only to modules that have pages.
	require.Contains(t, body, "<h2 id=\"direct\">Direct dependencies (2)</h2>")
	require.Contains(t, body, "<h2 id=\"all\">Transitive dependencies (4)</h2>")
	require.Contains(t, body, `<a href="/m/github.com/Azure/example-sdk/">github.com/Azure/example-sdk</a>`)
	require.Contains(t, body, `<td>golang.org/x/text<td>v0.3.0<td>direct`, "no page, no link")

	// Advisories: fixed and unfixed, with the honest wording and the govulncheck pointer.
	require.Contains(t, body, "Known advisories in selected dependency versions")
	require.Contains(t, body, "govulncheck")
	require.Contains(t, body, `href="https://pkg.go.dev/vuln/GO-2026-0001"`)
	require.Contains(t, body, `<td>v0.3.8<td>Parsing flaw in x/text`)
	require.Contains(t, body, `href="https://pkg.go.dev/vuln/GO-2026-0002"`)
	require.Contains(t, body, "no fix yet")
	require.Contains(t, body, "CVE-2026-0001, GHSA-aaaa-bbbb-cccc")

	// Retraction of a dependency, fetch errors, diff.
	require.Contains(t, body, "<strong>Retracted dependency.</strong>")
	require.Contains(t, body, "published by mistake")
	require.Contains(t, body, "example.com/gone@v1.0.0: 404")
	require.Contains(t, body, "<h2 id=\"changes\">Changes since v1.0.0</h2>")
	require.Contains(t, body, "<h3>Upgraded (1)</h3>")
	require.Contains(t, body, "golang.org/x/text v0.2.0 to v0.3.0\n")

	// Navigation.
	require.Contains(t, body, `rel="prev" href="/m/github.com/samber/lo/@v1.0.0/"`)
	require.NotContains(t, body, `rel="next"`)
	require.NotContains(t, body, "A newer version is available")
	require.NotContains(t, body, "Version history", "history belongs to the hub")
}

func TestOldVersionPageNoticesAndNavigation(t *testing.T) {
	body := newEnv(t, "").get(versionLoOld).Body.String()
	require.Contains(t, body, `A newer version is available: <a href="/m/github.com/samber/lo/">v1.1.0</a>`)
	require.Contains(t, body, "<strong>Retracted version.</strong>")
	require.Contains(t, body, "broken release")
	require.Contains(t, body, `rel="next" href="/m/github.com/samber/lo/@v1.1.0/"`)
	require.NotContains(t, body, `rel="prev"`)
	require.NotContains(t, body, "Changes since", "first release has no previous")
}

func TestHubContent(t *testing.T) {
	body := newEnv(t, "").get(hubLo).Body.String()
	require.Equal(t, "github.com/samber/lo dependencies (v1.1.0): 2 direct, 6 total | Go Module Dependency Graph", match1(t, titleRE, body))
	require.Contains(t, body, "<h1>github.com/samber/lo dependencies</h1>")
	require.Contains(t, body, "<h2 id=\"versions\">Version history</h2>")
	require.Contains(t, body, `<a href="/m/github.com/samber/lo/@v1.0.0/">v1.0.0</a>`)
	require.Contains(t, body, `<span class="tag">latest</span>`)
	require.Contains(t, body, `<span class="tag bad">retracted</span>`, "v1.0.0 is retracted by the module itself")
	require.Contains(t, body, `<svg xmlns="http://www.w3.org/2000/svg" class="chart-svg"`)
	require.Contains(t, body, "<h2 id=\"compare\">Compare</h2>")
	require.Contains(t, body, `<a href="/compare/lo-vs-example-sdk/">github.com/samber/lo vs github.com/Azure/example-sdk</a>`)
	require.Contains(t, body, `<img src="/badge/github.com/samber/lo.svg"`)
	require.Contains(t, body, "[![deps](https://go-mod-graph.samber.dev/badge/github.com/samber/lo.svg)](https://go-mod-graph.samber.dev/m/github.com/samber/lo/)")
	require.Contains(t, body, "<h2 id=\"retractions\">Retracted versions</h2>")
	require.NotContains(t, body, "Used by", "lo is not used by a crawled module")

	dep := newEnv(t, "").get(hubDepOnly).Body.String()
	require.Contains(t, dep, "<h2 id=\"used-by\">Used by</h2>", "a dependency-only module still gets a hub with its dependents")
	require.Contains(t, dep, `<a href="/m/github.com/Azure/example-sdk/">github.com/Azure/example-sdk (v0.2.0)</a>`)
	require.NotContains(t, dep, "indexed seed")
	require.Contains(t, newEnv(t, "").get(hubAzure).Body.String(), "indexed seed")
}

func TestUppercaseModuleKeepsItsCase(t *testing.T) {
	body := newEnv(t, "").get(hubAzure).Body.String()
	require.Contains(t, body, "<h1>github.com/Azure/example-sdk dependencies</h1>")
	require.Contains(t, body, `<link rel="canonical" href="https://go-mod-graph.samber.dev/m/github.com/Azure/example-sdk/">`)
	require.NotContains(t, body, "!azure", "the escaped form is a storage detail")
}

func TestJSONLD(t *testing.T) {
	body := newEnv(t, "").get(versionLo).Body.String()
	m := regexp.MustCompile(`<script type="application/ld\+json">(.*)</script>`).FindStringSubmatch(body)
	require.NotNil(t, m)
	var doc struct {
		Context string           `json:"@context"`
		Graph   []map[string]any `json:"@graph"`
	}
	require.NoError(t, json.Unmarshal([]byte(m[1]), &doc))
	require.Equal(t, "https://schema.org", doc.Context)
	require.Len(t, doc.Graph, 2)
	require.Equal(t, "SoftwareSourceCode", doc.Graph[0]["@type"])
	require.Equal(t, "https://github.com/samber/lo", doc.Graph[0]["codeRepositoryUrl"])
	require.Equal(t, "v1.1.0", doc.Graph[0]["version"])
	require.Equal(t, "https://go-mod-graph.samber.dev"+versionLo, doc.Graph[0]["url"])
	require.Equal(t, "BreadcrumbList", doc.Graph[1]["@type"])
	items := doc.Graph[1]["itemListElement"].([]any)
	require.Len(t, items, 3, "home, module, version")
	last := items[2].(map[string]any)
	require.EqualValues(t, 3, last["position"])
	require.Equal(t, "https://go-mod-graph.samber.dev"+versionLo, last["item"])

	hub := newEnv(t, "").get(hubLo).Body.String()
	require.Contains(t, hub, `"item":"https://go-mod-graph.samber.dev/m/github.com/samber/lo/"`)
}

func TestMarkupIsEscaped(t *testing.T) {
	e := newEnv(t, "", func(files map[string][]byte) {
		hostile, err := json.Marshal(`</title><script>alert(1)</script> & "quoted"`)
		require.NoError(t, err)
		files["advisories.json"] = []byte(strings.ReplaceAll(string(files["advisories.json"]),
			`"Unfixed flaw in example.com/unfixed"`, string(hostile)))
	})
	body := e.get(versionLo).Body.String()
	require.NotContains(t, body, "<script>alert(1)")
	require.Contains(t, body, "&lt;/title&gt;&lt;script&gt;alert(1)&lt;/script&gt; &amp; &#34;quoted&#34;")
	for _, s := range scriptRE.FindAllString(body, -1) {
		if strings.HasPrefix(s, `<script src="/assets/theme.`) {
			continue
		}
		require.Equal(t, `<script type="application/ld+json">`, s)
	}
}

func TestComparePage(t *testing.T) {
	body := newEnv(t, "").get(comparePath).Body.String()
	require.Equal(t, "github.com/samber/lo vs github.com/Azure/example-sdk: dependencies compared | Go Module Dependency Graph", match1(t, titleRE, body))
	require.Contains(t, body, "<h1>github.com/samber/lo vs github.com/Azure/example-sdk</h1>")
	require.Contains(t, body, "<h2 id=\"shared\">Shared dependencies (1)</h2>")
	require.Contains(t, body, `<a href="/m/example.com/dep-only/">example.com/dep-only</a><td>v1.0.0<td>v1.0.0`)
	require.Contains(t, body, "<h2 id=\"only-a\">Only in github.com/samber/lo (5)</h2>")
	require.Contains(t, body, "<h2 id=\"only-b\">Only in github.com/Azure/example-sdk (0)</h2>")
	require.Contains(t, body, "Every dependency of github.com/Azure/example-sdk also appears in the other module.")
	require.Contains(t, body, "GO-2026-0001")
	require.Contains(t, body, `<td>v0.3.8<td>Parsing flaw in x/text`)
}

func TestTopPage(t *testing.T) {
	body := newEnv(t, "").get("/top/").Body.String()
	require.Contains(t, body, "<h2 id=\"seeds\">Ranked by dependents</h2>")
	azure := strings.Index(body, `<a href="/m/github.com/Azure/example-sdk/">github.com/Azure/example-sdk</a><td>v0.2.0<td>1<td>`)
	lo := strings.Index(body, `<a href="/m/github.com/samber/lo/">github.com/samber/lo</a><td>v1.1.0<td>0<td>`)
	require.Positive(t, azure)
	require.Greater(t, lo, azure, "seeds are ranked by used_by, most used first")
	require.Contains(t, body, "All modules (1 to 4 of 4)")
	require.NotContains(t, body, "example.com/deep", "discovered-only modules have no page")
}

func TestFeedPages(t *testing.T) {
	e := newEnv(t, "")
	feed := e.get("/feed/").Body.String()
	require.Contains(t, feed, "The 4 most recent releases crawled")
	require.Contains(t, feed, `<a href="/m/github.com/samber/lo/@v1.1.0/">v1.1.0</a>`)
	require.Contains(t, feed, `<a href="/feed/2026-W07/">2026-W07</a>`)
	require.NotContains(t, feed, `href="/feed/2026-W08/"`, "the open week has no page")

	week := e.get("/feed/2026-W07/").Body.String()
	require.Contains(t, week, "1 release published in ISO week 2026-W07 (2026-02-09 to 2026-02-15).")
	require.Contains(t, week, `rel="prev" href="/feed/2026-W04/"`)
	require.NotContains(t, week, `rel="next"`)
	require.Contains(t, week, `<link rel="canonical" href="https://go-mod-graph.samber.dev/feed/2026-W07/">`)
	require.NotContains(t, week, "github.com/Azure/example-sdk", "other weeks stay out")
}

func TestFeedWeekNeedsACompleteWindow(t *testing.T) {
	// A truncated feed (1,000 releases) cannot tell whether its oldest week is complete.
	e := newEnv(t, "", func(files map[string][]byte) {
		var doc struct {
			Schema      int              `json:"schema"`
			License     string           `json:"license"`
			Attribution string           `json:"attribution"`
			Generated   string           `json:"generated"`
			Releases    []map[string]any `json:"releases"`
		}
		require.NoError(t, json.Unmarshal(files["feed.json"], &doc))
		for len(doc.Releases) < 1000 {
			doc.Releases = append(doc.Releases, map[string]any{"module": "github.com/samber/lo", "version": "v1.0.0", "time": "2026-01-05T09:30:00Z", "total": 1})
		}
		b, err := json.Marshal(doc)
		require.NoError(t, err)
		files["feed.json"] = b
	})
	require.Equal(t, http.StatusNotFound, e.get("/feed/2026-W02/").Code, "oldest week of a full window may be partial")
	require.Equal(t, http.StatusOK, e.get("/feed/2026-W04/").Code)
	require.Equal(t, http.StatusOK, e.get("/feed/2026-W07/").Code)
}

func TestAtomFeed(t *testing.T) {
	rec := newEnv(t, "").get("/feed.xml")
	require.Equal(t, "application/atom+xml; charset=utf-8", rec.Header().Get("Content-Type"))
	var feed struct {
		XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
		Updated string   `xml:"updated"`
		Entries []struct {
			ID      string `xml:"id"`
			Title   string `xml:"title"`
			Updated string `xml:"updated"`
			Link    struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &feed))
	require.Equal(t, datatest.Generated, feed.Updated)
	require.Len(t, feed.Entries, 4)
	require.Equal(t, "github.com/Azure/example-sdk v0.2.0", feed.Entries[0].Title)
	require.Equal(t, "https://go-mod-graph.samber.dev/m/github.com/Azure/example-sdk/@v0.2.0/", feed.Entries[0].Link.Href)
	require.Equal(t, "2026-02-17T08:00:00Z", feed.Entries[0].Updated)
}

func TestBadge(t *testing.T) {
	rec := newEnv(t, "").get("/badge/github.com/samber/lo.svg")
	require.Equal(t, "image/svg+xml", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Header().Get("Content-Security-Policy"), "default-src 'none'")
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), new(struct{ XMLName xml.Name })))
	require.Contains(t, rec.Body.String(), `aria-label="deps: 6"`)
	require.NotContains(t, rec.Body.String(), "<script")

	azure := newEnv(t, "").get("/badge/github.com/Azure/example-sdk.svg")
	require.Equal(t, http.StatusOK, azure.Code)
	require.Contains(t, azure.Body.String(), `aria-label="deps: 1"`)
}

func TestRobots(t *testing.T) {
	rec := newEnv(t, "").get("/robots.txt")
	require.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Body.String(), "Sitemap: https://go-mod-graph.samber.dev/sitemaps/index.xml\n")
	require.Contains(t, rec.Body.String(), "User-agent: *\nAllow: /\n")
	require.NotContains(t, rec.Body.String(), "Crawl-delay")
}

func TestSitemapsAreStreamed(t *testing.T) {
	e := newEnv(t, "")
	rec := e.get("/sitemaps/index.xml")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "application/xml; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Contains(t, rec.Body.String(), "<sitemapindex")
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), new(struct{ XMLName xml.Name })))

	e.srv.SetStatus("sitemaps/recent.xml", http.StatusInternalServerError)
	bad := e.get("/sitemaps/recent.xml")
	require.Equal(t, http.StatusServiceUnavailable, bad.Code)
	require.Equal(t, "no-store", bad.Header().Get("Cache-Control"))
}

func TestReloadRoute(t *testing.T) {
	t.Run("absent without a token", func(t *testing.T) {
		e := newEnv(t, "")
		rec := e.do(http.MethodPost, "/internal/reload", "Authorization", "Bearer anything")
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	e := newEnv(t, reloadToken)
	t.Run("token checks", func(t *testing.T) {
		cases := []struct {
			name    string
			method  string
			headers []string
			want    int
		}{
			{"missing header", http.MethodPost, nil, http.StatusUnauthorized},
			{"wrong token", http.MethodPost, []string{"Authorization", "Bearer nope"}, http.StatusUnauthorized},
			{"token prefix", http.MethodPost, []string{"Authorization", "Bearer " + reloadToken[:5]}, http.StatusUnauthorized},
			{"token with suffix", http.MethodPost, []string{"Authorization", "Bearer " + reloadToken + "x"}, http.StatusUnauthorized},
			{"empty token", http.MethodPost, []string{"Authorization", "Bearer "}, http.StatusUnauthorized},
			{"basic scheme", http.MethodPost, []string{"Authorization", "Basic " + reloadToken}, http.StatusUnauthorized},
			{"bare token", http.MethodPost, []string{"Authorization", reloadToken}, http.StatusUnauthorized},
			{"get refused", http.MethodGet, []string{"Authorization", "Bearer " + reloadToken}, http.StatusMethodNotAllowed},
			{"valid", http.MethodPost, []string{"Authorization", "Bearer " + reloadToken}, http.StatusOK},
		}
		for _, tc := range cases {
			rec := e.do(tc.method, "/internal/reload", tc.headers...)
			require.Equal(t, tc.want, rec.Code, tc.name)
			require.NotContains(t, rec.Body.String(), reloadToken, tc.name)
		}
	})

	t.Run("reload picks up new data and keeps old data on failure", func(t *testing.T) {
		before := e.get(hubLo).Body.String()
		require.NotContains(t, before, "brand new summary")
		e.srv.Set("advisories.json", bytes.ReplaceAll(datatest.Files()["advisories.json"], []byte("Parsing flaw in x/text"), []byte("brand new summary")))

		require.Contains(t, e.get(versionLo).Body.String(), "Parsing flaw in x/text", "served from memory until the reload")
		rec := e.do(http.MethodPost, "/internal/reload", "Authorization", "Bearer "+reloadToken)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.JSONEq(t, `{"status":"ok","modules":8,"computed":4,"advisories":2,"retractions":2}`, rec.Body.String())
		require.Contains(t, e.get(versionLo).Body.String(), "brand new summary")

		e.srv.SetStatus("modules.json", http.StatusInternalServerError)
		fail := e.do(http.MethodPost, "/internal/reload", "Authorization", "Bearer "+reloadToken)
		require.Equal(t, http.StatusBadGateway, fail.Code)
		require.Contains(t, e.get(versionLo).Body.String(), "brand new summary", "a failed reload keeps the previous data")
	})
}

func TestStylesheet(t *testing.T) {
	e := newEnv(t, "")
	path := e.pages.CSSPath()
	require.Regexp(t, `^/assets/site\.[0-9a-f]{8}\.css$`, path)
	rec := e.get(path)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/css; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	require.Less(t, rec.Body.Len(), 10*1024, "one stylesheet under 10 KB")
	require.Equal(t, path, e.pages.CSSPath(), "the hash is content-derived and stable")
}

func TestModulePathsKeepCaseAndSlashes(t *testing.T) {
	e := newEnv(t, "")
	require.Equal(t, http.StatusOK, e.get("/m/github.com/Azure/example-sdk/@v0.2.0/").Code)
	require.Equal(t, http.StatusNotFound, e.get("/m/github.com/azure/example-sdk/@v0.2.0/").Code)
	// The path escape of the data API never leaks into URLs or upstream lookups for the folded form.
	rel, err := data.ModuleIndexPath("github.com/azure/example-sdk")
	require.NoError(t, err)
	require.Equal(t, 0, e.srv.Requests(rel), "a case-folded URL is rejected before any data read")
}

func TestUnknownModulesNeverReachTheDataAPI(t *testing.T) {
	e := newEnv(t, "")
	for _, p := range []string{"/m/example.com/unknown/", "/m/example.com/deep/", "/m/github.com/samber/lo/@v9.9.9/", "/badge/example.com/unknown.svg"} {
		require.Equal(t, http.StatusNotFound, e.get(p).Code)
	}
	for _, rel := range []string{"modules/example.com/unknown/@index.json", "modules/example.com/deep/@index.json", "modules/github.com/samber/lo/@v/v9.9.9.json"} {
		require.Equal(t, 0, e.srv.Requests(rel), rel)
	}
}

func BenchmarkVersionPage(b *testing.B) {
	e := newEnv(b, "")
	req := httptest.NewRequest(http.MethodGet, versionLo, http.NoBody)
	warm := httptest.NewRecorder()
	e.handler.ServeHTTP(warm, req)
	require.Equal(b, http.StatusOK, warm.Code)
	b.ReportAllocs()
	b.SetBytes(int64(warm.Body.Len()))
	b.ResetTimer()
	for range b.N {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
	}
}

func TestGraphSVGFitsItsContainer(t *testing.T) {
	e := newEnv(t, "")
	svg := regexp.MustCompile(`<svg[^>]*class="graph-svg[^>]*>`).FindString(e.get(versionLo).Body.String())
	require.NotEmpty(t, svg)
	require.Contains(t, svg, `viewBox="-4 -4 708 196"`)
	require.Contains(t, svg, `style="--w:708"`)
	require.NotRegexp(t, `\s(width|height)=`, svg, "size comes from the viewBox and CSS, never fixed pixels")
	require.NotContains(t, svg, "g-wide", "a 708px layout fits the content width")
}

func TestWideGraphScrollsInsteadOfShrinking(t *testing.T) {
	v := &data.Version{
		Nodes:  []data.Node{{Path: "example.com/root", Version: "v1.0.0"}},
		Layout: data.Layout{Width: 9600, Height: 108, NodeWidth: 220, NodeHeight: 28, Nodes: []data.LayoutNode{{Index: 0, X: 4690}}},
	}
	svg := string(pages.GraphSVGForTest(v))
	require.Contains(t, svg, `class="graph-svg g-wide"`)
	require.Contains(t, svg, `viewBox="-4 -4 9608 116"`)
	require.NotRegexp(t, `<svg[^>]*\s(width|height)=`, svg)
}

func TestVersionCellsDoNotWrapAndModulesBreakAtSlashes(t *testing.T) {
	body := newEnv(t, "").get(versionLo).Body.String()
	require.Contains(t, body, "golang.org/<wbr>x/<wbr>text", "advisory modules wrap only after a slash")
	css := string(newEnv(t, "").pages.CSSForTest())
	require.Contains(t, css, ".t-adv td:is(:nth-child(3),:nth-child(4))")
	require.Contains(t, css, "white-space:nowrap")
	require.Contains(t, css, ".t-adv :is(th,td):is(:nth-child(1),:nth-child(3),:nth-child(4)){width:1%}", "ID, version and Fixed in shrink to content, Summary takes the rest")
}

// chromeBlock extracts the element that starts with open and ends with closeTag, whitespace-normalised.
func chromeBlock(t *testing.T, doc, open, closeTag string) string {
	t.Helper()
	i := strings.Index(doc, open)
	require.GreaterOrEqual(t, i, 0, "missing %s", open)
	j := strings.Index(doc[i:], closeTag)
	require.GreaterOrEqual(t, j, 0, "missing %s", closeTag)
	block := doc[i : i+j+len(closeTag)]
	block = strings.ReplaceAll(block, ` aria-current="page"`, "") // the current link differs per page
	block = regexp.MustCompile(`>\s+<`).ReplaceAllString(block, "><")
	return strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(block, " "))
}

// The SPA shell holds markers, not a copy of the chrome: the server injects the SSR markup.
func TestSPAShellHasChromeMarkersOnly(t *testing.T) {
	shell, err := os.ReadFile(filepath.Join("..", "..", "..", "app", "index.html"))
	require.NoError(t, err)
	for _, marker := range []string{pages.NavMarker, pages.FooterMarker} {
		require.Equal(t, 1, strings.Count(string(shell), marker), marker)
	}
	require.NotContains(t, string(shell), `site-nav-bar`, "no hand-written navbar copy")
	require.NotContains(t, string(shell), `site-footer`, "no hand-written footer copy")
	require.Contains(t, string(shell), `content="`+pages.BingVerification+`"`, "Bing token equals the one SSR pages send")
}

// The filled SPA shell shows the same navbar and footer as the server-rendered pages.
func TestChromeSlotsMatchSSRPages(t *testing.T) {
	e := newEnv(t, "")
	slots, err := e.pages.ChromeSlots()
	require.NoError(t, err)
	page := e.get(hubLo).Body.String()
	for marker, c := range map[string]struct{ open, closeTag string }{
		pages.NavMarker:    {`<header class="site-nav-bar">`, `</header>`},
		pages.FooterMarker: {`<footer class="site-footer">`, `</footer>`},
	} {
		require.Equal(t, chromeBlock(t, slots[marker], c.open, c.closeTag), chromeBlock(t, page, c.open, c.closeTag), marker)
	}
	require.Contains(t, slots[pages.NavMarker], `<a href="/" aria-current="page">Interactive</a>`, "the SPA page is the Interactive section")
}

func TestSSRPagesCarryTheBingVerification(t *testing.T) {
	require.Contains(t, newEnv(t, "").get(hubLo).Body.String(), `<meta name="msvalidate.01" content="`+pages.BingVerification+`">`)
}

func TestNavbarContent(t *testing.T) {
	e := newEnv(t, "")
	body := e.get(hubLo).Body.String()
	nav := chromeBlock(t, body, `<header class="site-nav-bar">`, `</header>`)
	require.Contains(t, nav, `<a class="site-brand" href="/" aria-label="Go Module Dependency Graph">`)
	require.Contains(t, nav, `<span class="site-brand-name">Go Module Dependency Graph</span>`)
	require.Contains(t, nav, `<a href="/">Interactive</a><a href="/top/">Top</a><a href="/feed/">Recent</a>`)
	require.NotContains(t, nav, "<form", "no search form in the navbar")
	require.NotContains(t, nav, "Analyze")
	require.Contains(t, nav, `href="https://github.com/samber/go-mod-graph"`)
	require.Contains(t, nav, `<a class="site-settings" id="settings-link" href="/?settings=1"`, "settings link opens the SPA settings panel")
	require.Less(t, strings.Index(nav, `id="settings-link"`), strings.Index(nav, `class="site-github"`), "settings, GitHub, then the theme toggle")
	require.Contains(t, nav, `<button class="theme-toggle" id="theme-toggle" type="button"`)
	require.Less(t, strings.Index(nav, `class="site-github"`), strings.Index(nav, `id="theme-toggle"`), "the toggle is the rightmost control")
	require.NotContains(t, nav, `aria-current`, "a module page is none of the three sections")
	require.NotContains(t, body, "Interactive graph")
	require.Contains(t, body, `<link rel="stylesheet" href="`+e.pages.ChromePath()+`">`)
	foot := chromeBlock(t, body, `<footer class="site-footer">`, `</footer>`)
	for _, want := range []string{`>Top modules</a>`, `>Recent releases</a>`, `>GitHub</a>`, `>Sponsor</a>`, "CC-BY 4.0", "OSV.dev"} {
		require.Contains(t, foot, want)
	}
}

func TestNavbarMarksTheCurrentSection(t *testing.T) {
	e := newEnv(t, "")
	for path, want := range map[string]string{
		"/top/":           `<a href="/top/" aria-current="page">Top</a>`,
		"/feed/":          `<a href="/feed/" aria-current="page">Recent</a>`,
		"/feed/2026-W07/": `<a href="/feed/" aria-current="page">Recent</a>`,
	} {
		body := e.get(path).Body.String()
		require.Contains(t, body, want, path)
		nav := body[strings.Index(body, `<header class="site-nav-bar">`):strings.Index(body, `</header>`)]
		require.Equal(t, 1, strings.Count(nav, `aria-current`), "exactly one current link in "+path)
	}
}

func TestThemeScript(t *testing.T) {
	e := newEnv(t, "")
	path := e.pages.JSPath()
	require.Regexp(t, `^/assets/theme\.[0-9a-f]{8}\.js$`, path)
	rec := e.get(path)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/javascript; charset=utf-8", rec.Header().Get("Content-Type"))
	require.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	require.Less(t, rec.Body.Len(), 1536, "about 1 KB")
	require.Contains(t, rec.Body.String(), "go-mod-graph.darkMode", "same storage key as the SPA")
}

func TestEveryGoldenPageIsUnderTheHTMLBudget(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.golden"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		b, err := os.ReadFile(f)
		require.NoError(t, err)
		require.Less(t, len(b), maxHTMLBytes, f)
	}
}

// Browsers and the CDN keep assets for a long time: every stylesheet and script an SSR page references
// must carry its content hash in the URL, or a deploy serves new HTML with an old file.
func TestEveryReferencedAssetIsHashedAndImmutable(t *testing.T) {
	e := newEnv(t, "")
	ref := regexp.MustCompile(`<link rel="stylesheet" href="([^"]+)">|<script src="([^"]+)"`)
	hashed := regexp.MustCompile(`^/assets/[a-z-]+\.[0-9a-f]{8}\.(css|js)$`)
	for _, p := range []string{hubLo, versionLo, comparePath, "/top/", "/feed/", "/feed/2026-W07/", "/nope/"} {
		body := e.get(p).Body.String()
		refs := ref.FindAllStringSubmatch(body, -1)
		require.GreaterOrEqual(t, len(refs), 3, "site-chrome.css, site.css and theme.js in %s", p)
		for _, m := range refs {
			url := m[1] + m[2]
			require.Regexp(t, hashed, url, "unhashed asset in %s", p)
			rec := e.get(url)
			require.Equal(t, http.StatusOK, rec.Code, url)
			require.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"), url)
		}
	}
}

func TestLegacyChromeURLIsShortLived(t *testing.T) {
	e := newEnv(t, "")
	rec := e.get("/site-chrome.css")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "public, max-age=300", rec.Header().Get("Cache-Control"))
	require.Equal(t, e.get(e.pages.ChromePath()).Body.String(), rec.Body.String())
}

// The SPA imports app/src/site-chrome.css; the server embeds a copy. They must stay identical.
func TestEmbeddedChromeCSSMatchesTheSPASource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "app", "src", "site-chrome.css"))
	require.NoError(t, err)
	require.Equal(t, string(src), string(newEnv(t, "").pages.ChromeCSSForTest()), "copy app/src/site-chrome.css to server/internal/pages/static/site-chrome.css")
}
