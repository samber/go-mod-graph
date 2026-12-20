// Package pages serves the server-rendered, indexable pages: module hubs and version pages,
// comparisons, rankings, feeds, badges, sitemaps and robots.txt. Output is deterministic (no
// clock, no map iteration), carries no client script, and is built from the data API through
// data.Store.
package pages

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/httpx"
)

const (
	// SiteName brands titles, the Atom feed and Open Graph tags.
	SiteName = "Go Module Dependency Graph"
	// BingVerification proves site ownership to Bing Webmaster Tools; it must equal the token in app/index.html.
	BingVerification = "4576E3F85783A82149A0DB35A150F7EB"
	// SectionInteractive is the navbar section of the SPA page.
	SectionInteractive = "interactive"
	// Markers of app/index.html that ChromeSlots fills.
	NavMarker    = "<!--chrome:nav-->"
	FooterMarker = "<!--chrome:footer-->"
	// DefaultSiteURL is the public origin used for canonical URLs, sitemaps and feeds.
	DefaultSiteURL = "https://go-mod-graph.samber.dev"

	// Cache-Control values per route class (spec §7). s-maxage is the Cloudflare edge TTL,
	// max-age the browser TTL. Purges are by Cache-Tag (tags.go): the weekly job purges "latest" and
	// "lists", a site deploy purges the hostname.
	//
	// Version pages: 7-day edge TTL is the ceiling for advisory refresh when no purge runs; the
	// weekly "latest" purge refreshes the latest version of each module sooner (newer-version notice).
	cacheVersionPage = "public, max-age=3600, s-maxage=604800, stale-while-revalidate=604800, stale-if-error=604800"
	// Lists (rankings, feeds, feed weeks, sitemaps) change with every crawl and have the most
	// fetched URLs: a 1 hour edge TTL bounds staleness when a purge is missed, 5 min in browsers,
	// and stale-if-error keeps answering for a day when the origin is down.
	cacheList = "public, max-age=300, s-maxage=3600, stale-while-revalidate=3600, stale-if-error=86400"
	// Hubs, comparisons, badges and robots.txt: 30-day edge TTL because the weekly "latest" and
	// "lists" tag purges, not expiry, refresh them.
	cacheDefault = "public, max-age=300, s-maxage=2592000"
	// A missing page may exist after the next crawl: keep the negative answer short.
	cacheNotFound = "public, max-age=60"
	// Trailing-slash and @latest redirects never change.
	cacheRedirect = "public, max-age=3600"
	// Errors are never cached (spec §5).
	cacheNever = "no-store"

	// retryAfterSeconds tells crawlers when to retry a 503: long enough for a short data API blip to clear.
	retryAfterSeconds = 30

	// contentSecurityPolicy: the pages load one same-origin stylesheet and same-origin images, no script.
	contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	// svgSecurityPolicy locks a standalone SVG (badge): it may not load or run anything.
	svgSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; sandbox"

	// maxDepRows caps each dependency table so a 1,000-module graph stays near the HTML budget;
	// the interactive graph link covers the rest.
	maxDepRows = 300
	// maxDiffRows caps each "changes since" list.
	maxDiffRows = 100
	// maxUsedBy caps the "used by" links.
	maxUsedBy = 50
	// maxCompareRows caps each comparison table.
	maxCompareRows = 300
	// topPageSize is the number of modules per /top/ page (spec: paginated by 1,000).
	topPageSize = 1000
	// topSeedRows caps the ranked seed table of /top/.
	topSeedRows = 500
	// feedPageReleases is the number of releases on /feed/ (spec §2).
	feedPageReleases = 500
	// feedXMLReleases is the number of releases in /feed.xml (spec §2).
	feedXMLReleases = 1000
	// feedWindow is the size of feed.json: a week is complete only when it is newer than the oldest one.
	feedWindow = 1000

	// dateLayout renders release dates (UTC, date only: deterministic and enough for readers).
	dateLayout = "2006-01-02"

	govulncheckURL = "https://go.dev/doc/tutorial/govulncheck"
	vulnDBURL      = "https://pkg.go.dev/vuln/"
	osvURL         = "https://osv.dev/vulnerability/"
	pkgGoDevURL    = "https://pkg.go.dev/"
	// legacyChromeCache applies to the unhashed /site-chrome.css, kept for HTML cached before hashing.
	legacyChromeCache = "public, max-age=300"
	// advisoryLabel is the honest name of advisory data: version-based, no reachability analysis.
	advisoryLabel = "Known advisories in selected dependency versions"
)

//go:embed templates/*.gohtml
var templateFS embed.FS

//go:embed static/site.css
var siteCSS []byte

//go:embed static/theme.js
var themeJS []byte

// chromeCSS is a copy of app/src/site-chrome.css (the SPA imports the original): a test keeps them equal.
//
//go:embed static/site-chrome.css
var chromeCSS []byte

// RenderObserver receives render events for metrics.
type RenderObserver interface {
	Rendered(pageType string, elapsed time.Duration)
	RenderFailed(pageType string)
}

type nopRenderObserver struct{}

func (nopRenderObserver) Rendered(string, time.Duration) {}
func (nopRenderObserver) RenderFailed(string)            {}

// Options configure Handlers.
type Options struct {
	Store  *data.Store
	Logger *slog.Logger
	// Observer may be nil.
	Observer RenderObserver
	// SiteURL is the public origin; it defaults to DefaultSiteURL.
	SiteURL string
	// ReloadToken enables POST /internal/reload when non-empty.
	ReloadToken string
	// Limiter sheds SSR requests above its concurrency limit. Nil means no limit.
	Limiter *httpx.Limiter
}

// Handlers serves every SSR route.
type Handlers struct {
	store      *data.Store
	log        *slog.Logger
	obs        RenderObserver
	siteURL    string
	limiter    *httpx.Limiter
	token      [sha256.Size]byte
	hasToken   bool
	templates  map[string]*template.Template
	cssPath    string
	css        []byte
	cssETag    string
	jsPath     string
	chromePath string
	chromeETag string
	jsETag     string
}

// New parses the embedded templates and hashes the stylesheet.
func New(o Options) (*Handlers, error) {
	h := &Handlers{store: o.Store, log: o.Logger, obs: o.Observer, limiter: o.Limiter, siteURL: strings.TrimRight(o.SiteURL, "/")}
	if h.log == nil {
		h.log = slog.Default()
	}
	if h.obs == nil {
		h.obs = nopRenderObserver{}
	}
	if h.siteURL == "" {
		h.siteURL = DefaultSiteURL
	}
	if o.ReloadToken != "" {
		// Compare digests: the comparison then takes the same time whatever the token length.
		h.token = sha256.Sum256([]byte(o.ReloadToken))
		h.hasToken = true
	}

	sum := sha256.Sum256(siteCSS)
	h.css = siteCSS
	h.cssETag = `"` + hex.EncodeToString(sum[:8]) + `"`
	h.cssPath = "/assets/site." + hex.EncodeToString(sum[:4]) + ".css"
	chromeSum := sha256.Sum256(chromeCSS)
	h.chromeETag = `"` + hex.EncodeToString(chromeSum[:8]) + `"`
	h.chromePath = "/assets/site-chrome." + hex.EncodeToString(chromeSum[:4]) + ".css"
	jsSum := sha256.Sum256(themeJS)
	h.jsETag = `"` + hex.EncodeToString(jsSum[:8]) + `"`
	h.jsPath = "/assets/theme." + hex.EncodeToString(jsSum[:4]) + ".js"

	h.templates = map[string]*template.Template{}
	for _, name := range []string{"module", "compare", "top", "feed", "notfound"} {
		t, err := template.New(name).Funcs(template.FuncMap{"wbr": wbr, "last": func(i int, c []crumb) bool { return i == len(c)-1 }}).
			ParseFS(templateFS, "templates/base.gohtml", "templates/chrome.gohtml", "templates/"+name+".gohtml")
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		h.templates[name] = t
	}
	return h, nil
}

// CSSPath is the hashed URL of the stylesheet.
func (h *Handlers) CSSPath() string { return h.cssPath }

// ChromePath is the hashed URL of the shared tokens, navbar and footer stylesheet.
func (h *Handlers) ChromePath() string { return h.chromePath }

// JSPath is the hashed URL of the theme toggle script, the only client JS of the SSR pages.
func (h *Handlers) JSPath() string { return h.jsPath }

// Register mounts every route on mux, each under its metrics handler name.
func (h *Handlers) Register(mux *http.ServeMux) {
	ro := httpx.ReadOnly
	mux.Handle("GET "+h.cssPath, httpx.Named(httpx.HandlerAsset, http.HandlerFunc(h.serveCSS)))
	mux.Handle("GET "+h.chromePath, httpx.Named(httpx.HandlerAsset, http.HandlerFunc(h.serveChrome)))
	// Unhashed URL for HTML cached before the hashed one existed: short max-age, so it never outlives a deploy by long.
	mux.Handle("GET /site-chrome.css", httpx.Named(httpx.HandlerAsset, http.HandlerFunc(h.serveLegacyChrome)))
	mux.Handle("GET "+h.jsPath, httpx.Named(httpx.HandlerAsset, http.HandlerFunc(h.serveJS)))
	// ServeMux would answer a missing trailing slash with a 307; the spec asks for a 301 (§6).
	slashRedirects := map[string]string{"/m": httpx.HandlerModuleHub, "/compare": httpx.HandlerCompare, "/top": httpx.HandlerTop, "/feed": httpx.HandlerFeed}
	for path, name := range slashRedirects {
		mux.Handle(path, h.ssr(name, ro(h.page(name, func(*http.Request) (*response, error) { return redirect(path + "/"), nil }))))
	}
	mux.Handle("/m/", ro(http.HandlerFunc(h.moduleRoute)))
	mux.Handle("/compare/", h.ssr(httpx.HandlerCompare, ro(h.page(httpx.HandlerCompare, h.compare))))
	mux.Handle("/top/", h.ssr(httpx.HandlerTop, ro(h.page(httpx.HandlerTop, h.top))))
	mux.Handle("/feed/", ro(http.HandlerFunc(h.feedRoute)))
	mux.Handle("/feed.xml", h.ssr(httpx.HandlerFeedXML, ro(h.page(httpx.HandlerFeedXML, h.feedXML))))
	mux.Handle("/badge/", h.ssr(httpx.HandlerBadge, ro(h.page(httpx.HandlerBadge, h.badge))))
	mux.Handle("/sitemaps/", h.ssr(httpx.HandlerSitemap, ro(http.HandlerFunc(h.sitemap))))
	mux.Handle("/robots.txt", h.ssr(httpx.HandlerRobots, ro(h.page(httpx.HandlerRobots, h.robots))))
	if h.hasToken {
		mux.Handle("/internal/reload", httpx.Named(httpx.HandlerReload, http.HandlerFunc(h.reload)))
	}
}

// ChromeSlots renders the navbar and footer shared with the SPA shell, keyed by their marker in app/index.html.
// The navbar marks "Interactive" as the current page: the SPA owns "/".
func (h *Handlers) ChromeSlots() (map[string]string, error) {
	t := h.templates["notfound"]
	var nav, foot bytes.Buffer
	if err := t.ExecuteTemplate(&nav, "chrome-nav", SectionInteractive); err != nil {
		return nil, fmt.Errorf("render navbar: %w", err)
	}
	if err := t.ExecuteTemplate(&foot, "chrome-footer", nil); err != nil {
		return nil, fmt.Errorf("render footer: %w", err)
	}
	return map[string]string{NavMarker: nav.String(), FooterMarker: foot.String()}, nil
}

// NotFoundHandler serves the HTML 404 page; the SPA handler uses it for unknown paths.
func (h *Handlers) NotFoundHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.write(w, r, h.notFound())
	})
}

func (h *Handlers) serveCSS(w http.ResponseWriter, r *http.Request) {
	serveImmutable(w, r, "text/css; charset=utf-8", h.cssETag, "site.css", h.css)
}

func (h *Handlers) serveChrome(w http.ResponseWriter, r *http.Request) {
	serveImmutable(w, r, "text/css; charset=utf-8", h.chromeETag, "site-chrome.css", chromeCSS)
}

func (h *Handlers) serveLegacyChrome(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", legacyChromeCache)
	serveImmutable(w, r, "text/css; charset=utf-8", h.chromeETag, "site-chrome.css", chromeCSS)
}

func (h *Handlers) serveJS(w http.ResponseWriter, r *http.Request) {
	serveImmutable(w, r, "text/javascript; charset=utf-8", h.jsETag, "theme.js", themeJS)
}

// serveImmutable answers GET and HEAD for a content-hashed static asset.
func serveImmutable(w http.ResponseWriter, r *http.Request, contentType, etag, name string, body []byte) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}

// response is a finished answer, before headers are written.
type response struct {
	status      int
	contentType string
	body        []byte
	cache       string
	// canonical is the absolute self URL; it feeds the Link header.
	canonical string
	noindex   bool
	// location, when set, makes the response a 301.
	location   string
	retryAfter bool
	// csp overrides the page content-security-policy.
	csp string
	// tags is the Cache-Tag header value (tags.go). Empty for redirects and errors: nothing to purge.
	tags string
}

// ssr registers an SSR handler under its metrics name, behind the concurrency limiter.
func (h *Handlers) ssr(name string, next http.Handler) http.Handler {
	return httpx.Named(name, h.limiter.Wrap(name, next))
}

const (
	htmlType = "text/html; charset=utf-8"
	textType = "text/plain; charset=utf-8"
	atomType = "application/atom+xml; charset=utf-8"
	svgType  = "image/svg+xml"
	xmlType  = "application/xml; charset=utf-8"
)

func redirect(to string) *response {
	return &response{status: http.StatusMovedPermanently, location: to, cache: cacheRedirect}
}

func (h *Handlers) unavailable() *response {
	return &response{
		status: http.StatusServiceUnavailable, contentType: textType, cache: cacheNever, retryAfter: true,
		body: []byte("Service temporarily unavailable. Retry shortly.\n"),
	}
}

func (h *Handlers) notFound() *response {
	body, err := h.exec("notfound", "notfound", notFoundView{Head: h.head("Page not found | "+SiteName, "This page does not exist.", "", true)})
	if err != nil {
		return &response{status: http.StatusNotFound, contentType: textType, cache: cacheNotFound, body: []byte("not found\n"), tags: tagsNotFound}
	}
	return &response{status: http.StatusNotFound, contentType: htmlType, cache: cacheNotFound, body: body, noindex: true, tags: tagsNotFound}
}

// fail maps a data error to the status the spec asks for: 404 for missing data, 503 for the rest.
func (h *Handlers) fail(pageType string, err error) *response {
	switch {
	case errors.Is(err, data.ErrNotFound):
		return h.notFound()
	case errors.Is(err, data.ErrUnavailable):
		h.log.Warn("data unavailable", slog.String("page_type", pageType), slog.Any("error", err))
		return h.unavailable()
	default:
		h.log.Error("render failed", slog.String("page_type", pageType), slog.Any("error", err))
		return &response{status: http.StatusInternalServerError, contentType: textType, cache: cacheNever, body: []byte("internal server error\n")}
	}
}

// page adapts a builder to http.Handler.
func (h *Handlers) page(pageType string, build func(*http.Request) (*response, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := build(r)
		if err != nil {
			resp = h.fail(pageType, err)
		}
		h.write(w, r, resp)
	})
}

// write sends resp: headers, ETag, conditional requests.
func (h *Handlers) write(w http.ResponseWriter, r *http.Request, resp *response) {
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	if resp.location != "" {
		hd.Set("Cache-Control", resp.cache)
		http.Redirect(w, r, resp.location, resp.status)
		return
	}
	hd.Set("Content-Type", resp.contentType)
	hd.Set("Cache-Control", resp.cache)
	if resp.tags != "" {
		hd.Set(cacheTagHeader, resp.tags)
	}
	if strings.HasPrefix(resp.contentType, "text/html") {
		csp := contentSecurityPolicy
		if resp.csp != "" {
			csp = resp.csp
		}
		hd.Set("Content-Security-Policy", csp)
		hd.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	}
	if resp.csp != "" && !strings.HasPrefix(resp.contentType, "text/html") {
		hd.Set("Content-Security-Policy", resp.csp)
	}
	if resp.canonical != "" {
		hd.Set("Link", "<"+resp.canonical+`>; rel="canonical"`)
	}
	if resp.noindex {
		hd.Set("X-Robots-Tag", "noindex, follow")
	}
	if resp.retryAfter {
		hd.Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	}
	if resp.status == http.StatusOK {
		sum := sha256.Sum256(resp.body)
		hd.Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
		// ServeContent answers If-None-Match with 304 and handles HEAD and ranges.
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(resp.body))
		return
	}
	hd.Set("Content-Length", strconv.Itoa(len(resp.body)))
	w.WriteHeader(resp.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(resp.body)
	}
}

// head carries the document head fields shared by every HTML page.
type head struct {
	Title       string
	Description string
	Canonical   string
	NoIndex     bool
	JSONLD      template.JS
	CSS         string
	ChromeCSS   string
	JS          string
	// Section is the navbar link of the current page ("top", "feed"), empty elsewhere.
	Section  string
	SiteName string
	OGImage  string
	// BingVerification is the Bing Webmaster Tools ownership token, also present in the SPA shell.
	BingVerification string
}

func (h *Handlers) head(title, description, canonicalPath string, noindex bool) head {
	hd := head{Title: title, Description: description, NoIndex: noindex, CSS: h.cssPath, ChromeCSS: h.chromePath, JS: h.jsPath, SiteName: SiteName, OGImage: h.siteURL + "/overview.png", BingVerification: BingVerification}
	if canonicalPath != "" {
		hd.Canonical = h.absolute(canonicalPath)
	}
	return hd
}

func (h *Handlers) absolute(path string) string { return h.siteURL + path }

// exec renders a page template to bytes, timing it for the render metric.
func (h *Handlers) exec(pageType, name string, view any) ([]byte, error) {
	start := time.Now()
	var buf bytes.Buffer
	if err := h.templates[name].ExecuteTemplate(&buf, "base", view); err != nil {
		h.obs.RenderFailed(pageType)
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	h.obs.Rendered(pageType, time.Since(start))
	return buf.Bytes(), nil
}

// global loads the global files, mapping failures to page errors.
func (h *Handlers) global(r *http.Request) (*data.Global, error) {
	return h.store.Global(r.Context())
}

func formatDate(rfc3339 string) string {
	t, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		return rfc3339
	}
	return t.UTC().Format(dateLayout)
}

// Paths of the pages, shared by templates, sitemaps links and tests.
func modulePagePath(m string) string { return "/m/" + pathEscape(m) + "/" }

func versionPagePath(m, v string) string { return "/m/" + pathEscape(m) + "/@" + pathEscape(v) + "/" }

func comparePagePath(slug string) string { return "/compare/" + slug + "/" }

func badgePath(m string) string { return "/badge/" + pathEscape(m) + ".svg" }

func appURL(m, v string) string {
	return "/?mod=" + url.QueryEscape(m) + "&version=" + url.QueryEscape(v)
}

func pkgGoDev(m string) string { return pkgGoDevURL + pathEscape(m) }

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, pluralForm)
}

// validModule reports whether p is a syntactically valid module path: the cheap gate before any
// data read, so junk URLs never reach the data API.
func validModule(p string) bool { return module.CheckPath(p) == nil }

// validVersion reports whether v is a canonical-looking semver the data API may hold.
func validVersion(v string) bool { return semver.IsValid(v) }

// reload implements POST /internal/reload.
func (h *Handlers) reload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="reload"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	g, err := h.store.Reload(r.Context())
	w.Header().Set("Cache-Control", cacheNever)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		h.log.Error("reload failed", slog.Any("error", err))
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"status":"error","error":"reload failed, previous data kept"}`+"\n")
		return
	}
	h.log.Info("reloaded")
	_, _ = fmt.Fprintf(w, `{"status":"ok","modules":%d,"computed":%d,"advisories":%d,"retractions":%d}`+"\n",
		g.Catalog.Len(), g.Catalog.ComputedCount(), g.Advisories.Len(), len(g.Retractions))
}

// authorized checks the bearer token in constant time.
func (h *Handlers) authorized(r *http.Request) bool {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, prefix) {
		return false
	}
	got := sha256.Sum256([]byte(strings.TrimPrefix(auth, prefix)))
	return subtle.ConstantTimeCompare(got[:], h.token[:]) == 1
}

// wbr escapes a module path and adds a <wbr> after each slash, the only place a path may wrap.
func wbr(path string) template.HTML {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = template.HTMLEscapeString(part)
	}
	return template.HTML(strings.Join(parts, "/<wbr>")) // every part is escaped above
}
