package pages

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/samber/go-mod-graph/server/internal/data"
)

type notFoundView struct {
	Head head
}

// badge serves /badge/<module>.svg: the total dependency count of the latest release.
func (h *Handlers) badge(r *http.Request) (*response, error) {
	name, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/badge/"), ".svg")
	if !ok || !validModule(name) {
		return h.notFound(), nil
	}
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	if _, ok := g.Catalog.Computed(name); !ok {
		return h.notFound(), nil
	}
	ix, err := h.store.Index(r.Context(), name)
	if err != nil {
		return nil, err
	}
	pos := ix.Position(ix.Latest)
	if pos < 0 {
		return h.notFound(), nil
	}
	return &response{
		status: http.StatusOK, contentType: svgType, body: []byte(badgeSVG(ix.Versions[pos].Total)), cache: cacheDefault,
		tags: moduleTags(tagBadge, name, false, true), canonical: h.absolute(badgePath(name)), csp: svgSecurityPolicy,
	}, nil
}

// robots serves robots.txt. The sitemap index is the only discovery file listed: it points to
// every other sitemap.
func (h *Handlers) robots(*http.Request) (*response, error) {
	body := "User-agent: *\n" +
		"Allow: /\n" +
		"Disallow: /proxy\n" +
		"Disallow: /internal/\n" +
		"\n" +
		"Sitemap: " + h.absolute("/sitemaps/index.xml") + "\n"
	return &response{status: http.StatusOK, contentType: textType, body: []byte(body), cache: cacheDefault, tags: tagsRobots}, nil
}

// sitemap streams /sitemaps/<file> from the data API: the files hold up to 50,000 URLs each and
// are never held in memory.
func (h *Handlers) sitemap(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/sitemaps/")
	rel, ok := data.SitemapPath(name)
	if !ok {
		h.write(w, r, h.notFound())
		return
	}
	st, err := h.store.Source().Open(r.Context(), data.KindSitemap, rel)
	if err != nil {
		h.write(w, r, h.fail("sitemap", err))
		return
	}
	defer func() { _ = st.Body.Close() }()

	hd := w.Header()
	hd.Set("Content-Type", xmlType)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", cacheList)
	hd.Set(cacheTagHeader, tagsSitemap)
	if st.ETag != "" {
		hd.Set("ETag", st.ETag)
	}
	hd.Set("Link", "<"+h.absolute("/sitemaps/"+name)+`>; rel="canonical"`)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, st.Body); err != nil && !errors.Is(err, r.Context().Err()) {
		h.log.Error("stream sitemap", slog.String("file", name), slog.Any("error", err))
		// Headers are gone: cut the connection so the client sees a failed transfer, not a
		// valid-looking truncated XML file.
		panic(http.ErrAbortHandler)
	}
}
