// Package datatest builds a hand-made data API (schema v1) for tests: JSON fixtures that follow
// docs/specs/data-schema-v1.md exactly, served over httptest the way the real API serves them
// (gzip objects, Content-Encoding: gzip).
package datatest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"

	"github.com/samber/go-mod-graph/server/internal/data"
)

// Fixture module paths and facts that tests assert against.
const (
	// Lo is a seed with two versions, a truncated layout, an advisory, a retraction and a fetch error.
	Lo = "github.com/samber/lo"
	// Azure is a seed whose path has uppercase letters (stored as github.com/!azure/...), and whose
	// latest version has the same graph as its predecessor (noindex).
	Azure = "github.com/Azure/example-sdk"
	// DepOnly is computed (it has data) but is not a seed.
	DepOnly = "example.com/dep-only"
	// Broken is in the catalog but its index answers 500.
	Broken = "example.com/broken"
	// Deep, Retracted and Unfixed are discovered dependencies without pages.
	Deep      = "example.com/deep"
	Retracted = "example.com/retracted"
	Unfixed   = "example.com/unfixed"
	// Text is a discovered dependency with a fixed advisory.
	Text = "golang.org/x/text"
	// Unknown is not in the catalog.
	Unknown = "example.com/unknown"

	// Generated is the fixture crawl time.
	Generated = "2026-02-20T03:30:00Z"

	license     = "CC-BY-4.0"
	attribution = "go-mod-graph.samber.dev; advisories: OSV.dev, Go Vulnerability Database, GitHub Advisory Database"
)

type node struct {
	path, version string
	depth         int
}

type versionSpec struct {
	module, version, time, goVersion string
	nodes                            []node
	edges                            [][2]int
	previous                         string
	added                            [][]string
	removed                          [][]string
	upgraded                         [][]string
	errs                             [][]string
}

// Files returns every fixture file keyed by its path below /v1/.
func Files() map[string][]byte {
	files := map[string][]byte{}
	put := func(rel string, doc any) {
		b, err := json.Marshal(doc)
		if err != nil {
			panic(err)
		}
		files[rel] = b
	}
	env := func(extra ...any) []any {
		return append([]any{kv{"schema", 1}, kv{"license", license}, kv{"attribution", attribution}}, extra...)
	}

	for _, v := range versionSpecs() {
		rel, err := data.VersionPath(v.module, v.version)
		if err != nil {
			panic(err)
		}
		put(rel, ordered(env(v.fields()...)...))
	}
	for _, ix := range indexSpecs() {
		rel, err := data.ModuleIndexPath(ix.module)
		if err != nil {
			panic(err)
		}
		put(rel, ordered(env(kv{"module", ix.module}, kv{"latest", ix.latest}, kv{"versions", ix.versions}, kv{"used_by", ix.usedBy})...))
	}

	put("advisories.json", ordered(env(kv{"fetched", "2026-02-19T03:12:00Z"}, kv{"advisories", map[string]any{
		"GO-2026-0001": map[string]any{
			"aliases": []string{"CVE-2026-0001", "GHSA-aaaa-bbbb-cccc"}, "summary": "Parsing flaw in x/text",
			"published": "2026-01-10T00:00:00Z", "modules": map[string]any{Text: [][]string{{"v0.0.0", "v0.3.8"}}},
		},
		"GO-2026-0002": map[string]any{
			"aliases": []string{"CVE-2026-0002"}, "summary": "Unfixed flaw in example.com/unfixed",
			"published": "2026-02-01T00:00:00Z", "modules": map[string]any{Unfixed: [][]string{{"v1.0.0", ""}}},
		},
	}})...))
	put("retractions.json", ordered(env(kv{"modules", map[string]any{
		Lo:        [][]string{{"v1.0.0", "v1.0.0", "broken release"}},
		Retracted: [][]string{{"v1.0.0", "v1.0.0", "published by mistake"}},
	}})...))
	put("modules.json", ordered(env(kv{"generated", Generated}, kv{"modules", [][]any{
		{Broken, "v1.0.0", 1, false, 1, "2026-02-19T00:00:00Z"},
		{DepOnly, "v1.0.0", 1, false, 2, "2026-02-19T00:00:00Z"},
		{Deep, "", 0, false, 3, ""},
		{Retracted, "", 0, false, 2, ""},
		{Unfixed, "", 0, false, 2, ""},
		{Azure, "v0.2.0", 2, true, 0, "2026-02-19T00:00:00Z"},
		{Lo, "v1.1.0", 2, true, 0, "2026-02-19T00:00:00Z"},
		{Text, "", 0, false, 1, ""},
	}})...))
	put("compare.json", ordered(env(kv{"pairs", [][]string{{Lo, Azure}, {Lo, Deep}}})...))
	put("feed.json", ordered(env(kv{"generated", Generated}, kv{"releases", []any{
		ordered(kv{"module", Azure}, kv{"version", "v0.2.0"}, kv{"time", "2026-02-17T08:00:00Z"}, kv{"total", 1}),
		ordered(kv{"module", Lo}, kv{"version", "v1.1.0"}, kv{"time", "2026-02-10T10:00:00Z"}, kv{"total", 6}),
		ordered(kv{"module", Azure}, kv{"version", "v0.1.0"}, kv{"time", "2026-01-20T08:00:00Z"}, kv{"total", 1}),
		ordered(kv{"module", Lo}, kv{"version", "v1.0.0"}, kv{"time", "2026-01-05T09:30:00Z"}, kv{"total", 1}),
	}})...))

	files["sitemaps/index.xml"] = []byte(sitemapIndexXML)
	files["sitemaps/hubs-1.xml"] = []byte(sitemapURLSet("https://go-mod-graph.samber.dev/m/" + Lo + "/"))
	files["sitemaps/recent.xml"] = []byte(sitemapURLSet("https://go-mod-graph.samber.dev/m/" + Lo + "/@v1.1.0/"))
	files["sitemaps/versions-2026-W07.xml"] = []byte(sitemapURLSet("https://go-mod-graph.samber.dev/m/" + Lo + "/@v1.1.0/"))
	return files
}

const sitemapIndexXML = `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>https://go-mod-graph.samber.dev/sitemaps/hubs-1.xml</loc></sitemap></sitemapindex>
`

func sitemapURLSet(loc string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>` + loc + `</loc></url></urlset>
`
}

// kv is one JSON object member; a slice of kv marshals in order, as the crawler writes files.
type kv struct {
	key   string
	value any
}

type orderedObject []kv

func ordered(members ...any) orderedObject {
	out := make(orderedObject, 0, len(members))
	for _, m := range members {
		out = append(out, m.(kv))
	}
	return out
}

// MarshalJSON writes members in the order given.
func (o orderedObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := json.Marshal(m.key)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (v versionSpec) fields() []any {
	requires := [][]any{}
	nodes := make([][]any, len(v.nodes))
	direct, deepest := 0, 0
	for i, n := range v.nodes {
		nodes[i] = []any{n.path, n.version, n.depth}
		deepest = max(deepest, n.depth)
		if n.depth == 1 {
			requires = append(requires, []any{n.path, n.version, false})
		}
	}
	for _, e := range v.edges {
		if e[0] == 0 {
			direct++
		}
	}
	slices.SortFunc(requires, func(a, b []any) int { return strings.Compare(a[0].(string), b[0].(string)) })
	var previous any
	if v.previous != "" {
		previous = v.previous
	}
	orEmpty := func(s [][]string) [][]string {
		if s == nil {
			return [][]string{}
		}
		return s
	}
	members := []any{
		kv{"module", v.module}, kv{"version", v.version}, kv{"time", v.time}, kv{"go", v.goVersion},
		kv{"requires", requires}, kv{"nodes", nodes}, kv{"edges", v.edges},
		kv{"stats", ordered(kv{"direct", direct}, kv{"total", len(v.nodes) - 1}, kv{"depth", deepest})},
		kv{"diff", ordered(kv{"previous", previous}, kv{"added", orEmpty(v.added)}, kv{"removed", orEmpty(v.removed)},
			kv{"upgraded", orEmpty(v.upgraded)}, kv{"downgraded", [][]string{}})},
		kv{"layout", layoutOf(v.nodes, v.edges)},
	}
	if len(v.errs) > 0 {
		members = append(members, kv{"errors", v.errs})
	}
	return members
}

const (
	nodeWidth  = 220
	nodeHeight = 28
	nodeGap    = 20
	rankPitch  = 80
	maxDepth   = 2
	maxPerRank = 40
)

// layoutOf computes the deterministic layered layout the crawler writes (schema "Layout geometry").
func layoutOf(nodes []node, edges [][2]int) any {
	ranks := make([][]int, maxDepth+1)
	truncated := false
	for i, n := range nodes {
		switch {
		case n.depth > maxDepth:
			truncated = true
		case len(ranks[n.depth]) >= maxPerRank:
			truncated = true
		default:
			ranks[n.depth] = append(ranks[n.depth], i)
		}
	}
	width, last := nodeWidth, 0
	for r, idx := range ranks {
		if len(idx) > 0 {
			width = max(width, len(idx)*nodeWidth+(len(idx)-1)*nodeGap)
			last = r
		}
	}
	type pos struct{ x, y int }
	at := map[int]pos{}
	laid := [][]int{}
	for r, idx := range ranks {
		rankWidth := len(idx)*nodeWidth + max(len(idx)-1, 0)*nodeGap
		x0 := (width - rankWidth) / 2
		for j, i := range idx {
			at[i] = pos{x0 + j*(nodeWidth+nodeGap), r * rankPitch}
			laid = append(laid, []int{i, at[i].x, at[i].y})
		}
	}
	laidEdges := [][]any{}
	for _, e := range edges {
		from, okF := at[e[0]]
		to, okT := at[e[1]]
		if !okF || !okT {
			continue
		}
		var pts []int
		switch {
		case to.y > from.y: // down edge: bottom center to top center
			pts = []int{from.x + nodeWidth/2, from.y + nodeHeight, to.x + nodeWidth/2, to.y}
		case to.y < from.y: // back edge: top center to bottom center
			pts = []int{from.x + nodeWidth/2, from.y, to.x + nodeWidth/2, to.y + nodeHeight}
		default: // same rank: arch through the corridor above
			pts = []int{from.x + nodeWidth/2, from.y, from.x + nodeWidth/2, from.y - 24, to.x + nodeWidth/2, from.y - 24, to.x + nodeWidth/2, to.y}
		}
		laidEdges = append(laidEdges, []any{e[0], e[1], pts})
	}
	return ordered(kv{"width", width}, kv{"height", last*rankPitch + nodeHeight}, kv{"node_width", nodeWidth},
		kv{"node_height", nodeHeight}, kv{"max_depth", maxDepth}, kv{"truncated", truncated}, kv{"nodes", laid}, kv{"edges", laidEdges})
}

func versionSpecs() []versionSpec {
	return []versionSpec{
		{
			module: Lo, version: "v1.1.0", time: "2026-02-10T10:00:00Z", goVersion: "1.21",
			nodes: []node{
				{Lo, "v1.1.0", 0}, {DepOnly, "v1.0.0", 2}, {Deep, "v1.0.0", 3}, {Retracted, "v1.0.0", 2},
				{Unfixed, "v1.0.0", 2}, {Azure, "v0.2.0", 1}, {Text, "v0.3.0", 1},
			},
			edges:    [][2]int{{0, 5}, {0, 6}, {1, 2}, {5, 1}, {5, 3}, {5, 4}},
			previous: "v1.0.0",
			added:    [][]string{{DepOnly, "v1.0.0"}, {Deep, "v1.0.0"}, {Retracted, "v1.0.0"}, {Unfixed, "v1.0.0"}, {Azure, "v0.2.0"}},
			upgraded: [][]string{{Text, "v0.2.0", "v0.3.0"}},
			errs:     [][]string{{"example.com/gone", "v1.0.0", "404"}},
		},
		{
			module: Lo, version: "v1.0.0", time: "2026-01-05T09:30:00Z", goVersion: "1.20",
			nodes: []node{{Lo, "v1.0.0", 0}, {Text, "v0.2.0", 1}},
			edges: [][2]int{{0, 1}},
		},
		{
			module: Azure, version: "v0.2.0", time: "2026-02-17T08:00:00Z", goVersion: "1.21",
			nodes: []node{{Azure, "v0.2.0", 0}, {DepOnly, "v1.0.0", 1}}, edges: [][2]int{{0, 1}}, previous: "v0.1.0",
		},
		{
			module: Azure, version: "v0.1.0", time: "2026-01-20T08:00:00Z", goVersion: "1.21",
			nodes: []node{{Azure, "v0.1.0", 0}, {DepOnly, "v1.0.0", 1}}, edges: [][2]int{{0, 1}},
		},
		{
			module: DepOnly, version: "v1.0.0", time: "2026-01-01T00:00:00Z", goVersion: "1.20",
			nodes: []node{{DepOnly, "v1.0.0", 0}},
		},
	}
}

type indexSpec struct {
	module, latest string
	versions       []any
	usedBy         [][]string
}

func indexVersion(v, time string, direct, total, depth int, same bool) any {
	return ordered(kv{"v", v}, kv{"time", time}, kv{"direct", direct}, kv{"total", total}, kv{"depth", depth}, kv{"same_as_previous", same})
}

func indexSpecs() []indexSpec {
	return []indexSpec{
		{module: Lo, latest: "v1.1.0", usedBy: [][]string{}, versions: []any{
			indexVersion("v1.1.0", "2026-02-10T10:00:00Z", 2, 6, 3, false),
			indexVersion("v1.0.0", "2026-01-05T09:30:00Z", 1, 1, 1, false),
		}},
		{module: Azure, latest: "v0.2.0", usedBy: [][]string{{Lo, "v1.1.0"}}, versions: []any{
			indexVersion("v0.2.0", "2026-02-17T08:00:00Z", 1, 1, 1, true),
			indexVersion("v0.1.0", "2026-01-20T08:00:00Z", 1, 1, 1, false),
		}},
		{module: DepOnly, latest: "v1.0.0", usedBy: [][]string{{Azure, "v0.2.0"}, {Lo, "v1.1.0"}}, versions: []any{
			indexVersion("v1.0.0", "2026-01-01T00:00:00Z", 0, 0, 0, false),
		}},
	}
}

// Server is a fake data API. Paths are served below /v1/.
type Server struct {
	*httptest.Server
	mu       sync.Mutex
	files    map[string][]byte
	status   map[string]int
	requests map[string]int
}

// NewServer serves files (path below /v1/ ⇒ body) as gzip objects.
func NewServer(files map[string][]byte) *Server {
	s := &Server{files: files, status: map[string]int{}, requests: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// BaseURL is the value for DATA_BASE_URL.
func (s *Server) BaseURL() string { return s.URL + "/v1/" }

// SetStatus forces every response for rel to code (for example 500 to simulate an outage).
// 200 removes the override.
func (s *Server) SetStatus(rel string, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == http.StatusOK {
		delete(s.status, rel)
		return
	}
	s.status[rel] = code
}

// Requests returns how many times rel was requested.
func (s *Server) Requests(rel string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[rel]
}

// Set replaces or adds a file.
func (s *Server) Set(rel string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[rel] = body
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	rel, ok := strings.CutPrefix(r.URL.Path, "/v1/")
	s.mu.Lock()
	s.requests[rel]++
	code, forced := s.status[rel]
	body, found := s.files[rel]
	s.mu.Unlock()
	switch {
	case !ok:
		http.NotFound(w, r)
	case forced:
		http.Error(w, "forced", code)
	case !found:
		http.NotFound(w, r)
	default:
		var gz bytes.Buffer
		zw := gzip.NewWriter(&gz)
		if _, err := zw.Write(body); err != nil || zw.Close() != nil {
			http.Error(w, "gzip", http.StatusInternalServerError)
			return
		}
		contentType := "application/json"
		if strings.HasSuffix(rel, ".xml") {
			contentType = "application/xml"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("CF-Cache-Status", "HIT")
		_, _ = fmt.Fprint(w, gz.String())
	}
}
