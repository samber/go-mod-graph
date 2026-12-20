// Package spa serves the built Vite SPA embedded in the binary.
//
// The bundle is copied from app/dist into internal/spa/dist by `make embed` before `go build`;
// only dist/.gitkeep is tracked, so a plain `go build` still compiles and serves a clear 404.
//
// Behavior:
//   - "/" and "/index.html" serve index.html with a short cache TTL (the HTML references hashed assets).
//   - "/assets/*" are content-hashed by Vite: cached for a year, immutable.
//   - any other existing file (favicon, robots.txt...) is served with a 1 hour TTL.
//   - unknown paths and directories answer 404. There is no client-side router fallback: the SPA
//     is query-driven (/?mod=...&version=...), and a real 404 keeps crawlers from indexing junk.
package spa

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/samber/go-mod-graph/server/internal/httpx"
)

const (
	// IndexCacheControl keeps the HTML shell fresh so a deploy (new asset hashes) shows up within 5 minutes.
	IndexCacheControl = "public, max-age=300"
	// AssetCacheControl is for /assets/*: file names carry a content hash, so they never change.
	AssetCacheControl = "public, max-age=31536000, immutable"
	// StaticCacheControl is for unhashed root files such as the favicon.
	StaticCacheControl = "public, max-age=3600"

	indexName    = "index.html"
	assetsPrefix = "assets/"
)

//go:embed all:dist
var embedded embed.FS

// Dist returns the embedded bundle rooted at dist/.
func Dist() (fs.FS, error) {
	return fs.Sub(embedded, "dist")
}

// Handler serves files from an fs.FS holding the built SPA.
type Handler struct {
	files fs.FS
	// etags maps a clean file path to its strong ETag, computed once: files are immutable per binary.
	etags map[string]string
	// rewritten holds files whose bytes differ from the bundle (index.html after Fill).
	rewritten map[string][]byte
	// NotFound renders unknown paths. Nil selects the plain-text http.NotFound.
	NotFound http.Handler
}

// New indexes fsys and returns a Handler.
func New(fsys fs.FS) (*Handler, error) {
	h := &Handler{files: fsys, etags: map[string]string{}, rewritten: map[string][]byte{}}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() == ".gitkeep" {
			return nil
		}
		data, readErr := fs.ReadFile(fsys, p)
		if readErr != nil {
			return readErr
		}
		sum := sha256.Sum256(data)
		h.etags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

// Fill replaces each marker of index.html with its markup and refreshes the ETag.
// Every marker must occur exactly once: a missing or repeated marker means the shell and the
// server disagree on the chrome, which would otherwise ship a page without navbar or footer.
// It does nothing when the bundle has no index.html (plain `go build`).
func (h *Handler) Fill(slots map[string]string) error {
	if !h.HasIndex() {
		return nil
	}
	page, err := fs.ReadFile(h.files, indexName)
	if err != nil {
		return fmt.Errorf("read %s: %w", indexName, err)
	}
	for marker, markup := range slots {
		if n := bytes.Count(page, []byte(marker)); n != 1 {
			return fmt.Errorf("%s: marker %q occurs %d times, want 1", indexName, marker, n)
		}
		page = bytes.Replace(page, []byte(marker), []byte(markup), 1)
	}
	sum := sha256.Sum256(page)
	h.rewritten[indexName] = page
	h.etags[indexName] = `"` + hex.EncodeToString(sum[:8]) + `"`
	return nil
}

// HasIndex reports whether the bundle contains index.html (false for a plain `go build`).
func (h *Handler) HasIndex() bool {
	_, ok := h.etags[indexName]
	return ok
}

// ServeHTTP implements http.Handler. Only GET and HEAD reach it (the mux pattern filters methods).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = indexName
	}
	etag, ok := h.etags[name]
	if !ok {
		httpx.Rename(r.Context(), httpx.HandlerNotFound)
		if h.NotFound != nil {
			h.NotFound.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	data, ok := h.rewritten[name]
	var err error
	if !ok {
		data, err = fs.ReadFile(h.files, name)
	}
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	switch {
	case name == indexName:
		w.Header().Set("Cache-Control", IndexCacheControl)
	case strings.HasPrefix(name, assetsPrefix):
		w.Header().Set("Cache-Control", AssetCacheControl)
	default:
		w.Header().Set("Cache-Control", StaticCacheControl)
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// ServeContent sets Content-Type from the extension, honours If-None-Match and HEAD.
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
