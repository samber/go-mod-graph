package pages

import (
	"encoding/json"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/httpx"
)

const (
	// versionMarker separates the module path from the version in /m/ URLs. "@" never appears in
	// a Go module path, so a nested module cannot collide with a version segment.
	versionMarker = "/@"
	// latestAlias is the version segment that redirects to the hub.
	latestAlias = "latest"
)

// moduleRoute dispatches /m/<module>/ and /m/<module>/@<version>/ to their named handlers.
func (h *Handlers) moduleRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/m/")
	hubHandler := h.ssr(httpx.HandlerModuleHub, h.page(httpx.HandlerModuleHub, func(*http.Request) (*response, error) {
		return h.hub(r, rest)
	}))
	versionHandler := h.ssr(httpx.HandlerModuleVersion, h.page(httpx.HandlerModuleVersion, func(*http.Request) (*response, error) {
		return h.versionPage(r, rest)
	}))
	if strings.Contains(rest, versionMarker) {
		versionHandler.ServeHTTP(w, r)
		return
	}
	hubHandler.ServeHTTP(w, r)
}

// splitVersionPath parses "<module>/@<version>[/]". ok is false for malformed input.
func splitVersionPath(rest string) (modulePath, version string, slash, ok bool) {
	i := strings.Index(rest, versionMarker)
	if i < 0 {
		return "", "", false, false
	}
	modulePath, tail := rest[:i], rest[i+len(versionMarker):]
	version, slash = strings.CutSuffix(tail, "/")
	if version == "" || strings.Contains(version, "/") || !validModule(modulePath) {
		return "", "", false, false
	}
	return modulePath, version, slash, true
}

func (h *Handlers) hub(r *http.Request, rest string) (*response, error) {
	modulePath, slash := strings.CutSuffix(rest, "/")
	if modulePath == "" || !validModule(modulePath) {
		return h.notFound(), nil
	}
	if !slash {
		return redirect(modulePagePath(modulePath)), nil
	}
	return h.modulePage(r, modulePath, "")
}

func (h *Handlers) versionPage(r *http.Request, rest string) (*response, error) {
	modulePath, version, slash, ok := splitVersionPath(rest)
	switch {
	case !ok:
		return h.notFound(), nil
	case version == latestAlias:
		return redirect(modulePagePath(modulePath)), nil
	case !validVersion(version):
		return h.notFound(), nil
	case !slash:
		return redirect(versionPagePath(modulePath, version)), nil
	}
	return h.modulePage(r, modulePath, version)
}

// depRow is one line of a dependency table.
type depRow struct {
	Path     string
	Href     string
	Version  string
	Kind     string
	Depth    int
	Advisory []advisoryLink
}

type advisoryLink struct {
	ID  string
	URL string
}

type advisoryRow struct {
	ID       string
	URL      string
	Aliases  string
	Summary  string
	Module   string
	Href     string
	Version  string
	Fixed    string
	Anchor   string
	Reported string
}

type changeRow struct {
	Path    string
	Href    string
	From    string
	To      string
	Version string
}

type historyRow struct {
	Version   string
	Href      string
	Date      string
	Direct    int
	Total     int
	Depth     int
	Retracted bool
	Current   bool
}

type crumb struct {
	Name string
	Href string
}

type link struct {
	Text string
	Href string
}

type retractionNote struct {
	Module    string
	Href      string
	Version   string
	Rationale string
}

type moduleView struct {
	Head              head
	IsHub             bool
	Module            string
	Version           string
	H1                string
	Lede              string
	Crumbs            []crumb
	Direct, Total     int
	MaxDepth          int
	GoVersion         string
	Released          string
	Seed              bool
	AppURL            string
	GraphSVG          template.HTML
	GraphNote         string
	DirectRows        []depRow
	DirectCount       int
	IndirectRows      []depRow
	IndirectCount     int
	IndirectTruncated bool
	FetchErrors       []data.FetchError
	Previous          *link
	Added             []changeRow
	Removed           []changeRow
	Upgraded          []changeRow
	Downgraded        []changeRow
	DiffMore          bool
	DiffCap           int
	HasPrevious       bool
	Advisories        []advisoryRow
	AdvisoryLabel     string
	GovulncheckURL    string
	OwnRetraction     *retractionNote
	DepRetractions    []retractionNote
	ModuleRanges      []retractionNote
	NewerVersion      *link
	PrevRelease       *link
	NextRelease       *link
	LatestHref        string
	History           []historyRow
	ChartSVG          template.HTML
	UsedBy            []link
	UsedByTotal       int
	Compares          []link
	BadgeURL          string
	BadgeMarkdown     string
	BadgeHTML         string
	PkgGoDev          string
}

// modulePage builds the hub (version == "") or one version page.
func (h *Handlers) modulePage(r *http.Request, modulePath, version string) (*response, error) {
	ctx := r.Context()
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	entry, ok := g.Catalog.Computed(modulePath)
	if !ok {
		return h.notFound(), nil
	}
	ix, err := h.store.Index(ctx, modulePath)
	if err != nil {
		return nil, err
	}
	isHub := version == ""
	if isHub {
		version = ix.Latest
	}
	pos := ix.Position(version)
	if pos < 0 {
		return h.notFound(), nil
	}
	v, err := h.store.Version(ctx, modulePath, version)
	if err != nil {
		return nil, err
	}

	hasPage := func(m string) bool { _, ok := g.Catalog.Computed(m); return ok }
	view := &moduleView{
		IsHub: isHub, Module: modulePath, Version: version, Seed: entry.Seed,
		Direct: v.Stats.Direct, Total: v.Stats.Total, MaxDepth: v.Stats.Depth,
		GoVersion: v.Go, Released: formatDate(v.Time), AppURL: appURL(modulePath, version),
		AdvisoryLabel: advisoryLabel, GovulncheckURL: govulncheckURL, PkgGoDev: pkgGoDev(modulePath),
		LatestHref: modulePagePath(modulePath),
	}

	canonicalPath := versionPagePath(modulePath, version)
	if isHub {
		canonicalPath = modulePagePath(modulePath)
	}
	noindex := !isHub && v.Diff.SameAsPrevious()

	view.Crumbs = []crumb{{"Home", "/"}, {modulePath, modulePagePath(modulePath)}}
	if isHub {
		view.H1 = modulePath + " dependencies"
	} else {
		view.H1 = modulePath + " " + version + " dependencies"
		view.Crumbs = append(view.Crumbs, crumb{version, canonicalPath})
	}
	view.Lede = ledeText(modulePath, version, v, view.Released)

	title, description := titleOf(modulePath, version, isHub, v.Stats)
	view.Head = h.head(title, description, canonicalPath, noindex)
	view.Head.JSONLD = h.moduleJSONLD(modulePath, version, description, canonicalPath, view.Crumbs, v.Time)

	graphTitle := "Dependency graph of " + modulePath + " " + version
	graphDesc := "Layered graph of " + modulePath + " " + version + " and its dependencies up to depth " + itoa(v.Layout.MaxDepth) +
		": " + plural(len(v.Layout.Nodes), "module", "modules") + " shown of " + itoa(len(v.Nodes)) + "."
	view.GraphSVG = graphSVG(v, hasPage, graphTitle, graphDesc)
	view.GraphNote = graphNote(v)

	h.fillDependencies(view, v, g, hasPage)
	h.fillDiff(view, v, hasPage)
	h.fillRetractions(view, v, g, modulePath, version)
	h.fillNavigation(view, ix, pos, modulePath, version, isHub)
	if isHub {
		h.fillHub(view, ix, g, modulePath)
	}

	body, err := h.exec(pageTypeOf(isHub), "module", view)
	if err != nil {
		return nil, err
	}
	cache, kind := cacheVersionPage, tagVersion
	if isHub {
		cache, kind = cacheDefault, tagHub
	}
	// A version page is purgeable as "latest" while it is the latest release: it gains the
	// "newer version available" notice once a new release exists.
	tags := moduleTags(kind, modulePath, entry.Seed, version == ix.Latest)
	return &response{status: http.StatusOK, contentType: htmlType, body: body, cache: cache, tags: tags, canonical: h.absolute(canonicalPath), noindex: noindex}, nil
}

func pageTypeOf(isHub bool) string {
	if isHub {
		return httpx.HandlerModuleHub
	}
	return httpx.HandlerModuleVersion
}

func itoa(n int) string { return strconv.Itoa(n) }

// titleOf builds the <title> and meta description. They state facts only: no advisory count,
// which would change weekly and invite stale snippets.
func titleOf(modulePath, version string, isHub bool, s data.Stats) (title, description string) {
	counts := itoa(s.Direct) + " direct, " + itoa(s.Total) + " total"
	if isHub {
		title = modulePath + " dependencies (" + version + "): " + counts + " | " + SiteName
		description = modulePath + " " + version + " depends on " + plural(s.Direct, "module", "modules") + " directly and " +
			plural(s.Total, "module", "modules") + " in total (dependency depth " + itoa(s.Depth) +
			"). See the dependency graph, version history, advisories and badge."
		return title, description
	}
	title = modulePath + " " + version + " dependencies: " + counts + " | " + SiteName
	description = modulePath + " " + version + " depends on " + plural(s.Direct, "module", "modules") + " directly and " +
		plural(s.Total, "module", "modules") + " in total (dependency depth " + itoa(s.Depth) +
		"). See the dependency graph, changes since the previous release and advisories."
	return title, description
}

func ledeText(modulePath, version string, v *data.Version, released string) string {
	text := modulePath + " " + version + " has " + plural(v.Stats.Direct, "direct dependency", "direct dependencies") + " and " +
		itoa(v.Stats.Total) + " in total, maximum depth " + itoa(v.Stats.Depth)
	if v.Go != "" {
		text += ", Go " + v.Go
	}
	return text + ". Released " + released + "."
}

func graphNote(v *data.Version) string {
	shown, total := len(v.Layout.Nodes), len(v.Nodes)
	if v.Layout.Truncated {
		return "Showing " + itoa(shown) + " of " + itoa(total) + " modules: up to " + itoa(v.Layout.MaxDepth) +
			" levels from the root, closest first. The tables below list every module."
	}
	return "All " + itoa(total) + " modules are shown."
}

// moduleJSONLD builds the SoftwareSourceCode and BreadcrumbList structured data. json.Marshal
// escapes <, > and & so the value is safe inside a <script> element.
func (h *Handlers) moduleJSONLD(modulePath, version, description, canonicalPath string, crumbs []crumb, released string) template.JS {
	repo := pkgGoDev(modulePath)
	if parts := strings.Split(modulePath, "/"); parts[0] == "github.com" && len(parts) >= 3 {
		repo = "https://" + strings.Join(parts[:3], "/")
	}
	items := make([]map[string]any, len(crumbs))
	for i, c := range crumbs {
		items[i] = map[string]any{"@type": "ListItem", "position": i + 1, "name": c.Name, "item": h.absolute(c.Href)}
	}
	doc := map[string]any{
		"@context": "https://schema.org",
		"@graph": []any{
			map[string]any{
				"@type": "SoftwareSourceCode", "name": modulePath, "description": description, "url": h.absolute(canonicalPath),
				"codeRepositoryUrl": repo, "programmingLanguage": "Go", "version": version, "dateModified": formatDate(released),
			},
			map[string]any{"@type": "BreadcrumbList", "itemListElement": items},
		},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		h.log.Error("marshal json-ld", "error", err)
		return ""
	}
	// json.Marshal escapes <, > and &, so the value cannot close the script element.
	return template.JS(b)
}

func (h *Handlers) fillDependencies(view *moduleView, v *data.Version, g *data.Global, hasPage func(string) bool) {
	hitsByNode := make([][]data.Hit, len(v.Nodes))
	for i, n := range v.Nodes {
		hitsByNode[i] = g.Advisories.Affecting(n.Path, n.Version)
	}
	row := func(i int) depRow {
		n := v.Nodes[i]
		r := depRow{Path: n.Path, Version: n.Version, Depth: n.Depth, Kind: "indirect"}
		if n.Depth == 1 {
			r.Kind = "direct"
		}
		if hasPage(n.Path) {
			r.Href = modulePagePath(n.Path)
		}
		for _, hit := range hitsByNode[i] {
			r.Advisory = append(r.Advisory, advisoryLink{ID: hit.Advisory.ID, URL: advisoryURL(hit.Advisory.ID)})
		}
		return r
	}

	order := make([]int, 0, len(v.Nodes)-1)
	for i := 1; i < len(v.Nodes); i++ {
		order = append(order, i)
	}
	// Nodes are sorted by path already; a stable sort by depth keeps that order inside a depth.
	slices.SortStableFunc(order, func(a, b int) int { return v.Nodes[a].Depth - v.Nodes[b].Depth })
	// Two tables, never overlapping: direct dependencies (depth 1), then the transitive rest.
	// Depth-0 never occurs here (the root is excluded); a disconnected node sits below the deepest level.
	for _, i := range order {
		if v.Nodes[i].Depth == 1 {
			view.DirectCount++
			if len(view.DirectRows) < maxDepRows {
				view.DirectRows = append(view.DirectRows, row(i))
			}
			continue
		}
		view.IndirectCount++
		if len(view.IndirectRows) == maxDepRows {
			view.IndirectTruncated = true
			continue
		}
		view.IndirectRows = append(view.IndirectRows, row(i))
	}
	view.FetchErrors = v.Errors

	// Advisories of the root module and of every selected dependency version, one row each.
	var hits []data.Hit
	for i := range v.Nodes {
		hits = append(hits, hitsByNode[i]...)
	}
	slices.SortStableFunc(hits, func(a, b data.Hit) int {
		if c := strings.Compare(a.Advisory.ID, b.Advisory.ID); c != 0 {
			return c
		}
		return strings.Compare(a.Module, b.Module)
	})
	for _, hit := range hits {
		ar := advisoryRow{
			ID: hit.Advisory.ID, URL: advisoryURL(hit.Advisory.ID), Aliases: strings.Join(hit.Advisory.Aliases, ", "),
			Summary: hit.Advisory.Summary, Module: hit.Module, Version: hit.Version, Fixed: hit.Fixed,
			Reported: formatDate(hit.Advisory.Published),
		}
		if hasPage(hit.Module) {
			ar.Href = modulePagePath(hit.Module)
		}
		view.Advisories = append(view.Advisories, ar)
	}
}

// advisoryURL links an advisory ID to its public page: pkg.go.dev for Go vulndb IDs, OSV otherwise.
func advisoryURL(id string) string {
	if strings.HasPrefix(id, "GO-") {
		return vulnDBURL + id
	}
	return osvURL + id
}

func (h *Handlers) fillDiff(view *moduleView, v *data.Version, hasPage func(string) bool) {
	if v.Diff.Previous == nil {
		return
	}
	view.HasPrevious = true
	view.DiffCap = maxDiffRows
	view.Previous = &link{Text: *v.Diff.Previous, Href: versionPagePath(view.Module, *v.Diff.Previous)}
	capped := func(n int) int {
		if n > maxDiffRows {
			view.DiffMore = true
		}
		return min(n, maxDiffRows)
	}
	href := func(p string) string {
		if hasPage(p) {
			return modulePagePath(p)
		}
		return ""
	}
	for _, c := range v.Diff.Added[:capped(len(v.Diff.Added))] {
		view.Added = append(view.Added, changeRow{Path: c.Path, Href: href(c.Path), Version: c.Version})
	}
	for _, c := range v.Diff.Removed[:capped(len(v.Diff.Removed))] {
		view.Removed = append(view.Removed, changeRow{Path: c.Path, Href: href(c.Path), Version: c.Version})
	}
	for _, c := range v.Diff.Upgraded[:capped(len(v.Diff.Upgraded))] {
		view.Upgraded = append(view.Upgraded, changeRow{Path: c.Path, Href: href(c.Path), From: c.From, To: c.To})
	}
	for _, c := range v.Diff.Downgraded[:capped(len(v.Diff.Downgraded))] {
		view.Downgraded = append(view.Downgraded, changeRow{Path: c.Path, Href: href(c.Path), From: c.From, To: c.To})
	}
}

func (h *Handlers) fillRetractions(view *moduleView, v *data.Version, g *data.Global, modulePath, version string) {
	if r, ok := data.RetractionsFor(g.Retractions, modulePath, version); ok {
		view.OwnRetraction = &retractionNote{Module: modulePath, Version: version, Rationale: r.Rationale}
	}
	for _, n := range v.Nodes[1:] {
		if r, ok := data.RetractionsFor(g.Retractions, n.Path, n.Version); ok {
			note := retractionNote{Module: n.Path, Version: n.Version, Rationale: r.Rationale}
			if _, has := g.Catalog.Computed(n.Path); has {
				note.Href = modulePagePath(n.Path)
			}
			view.DepRetractions = append(view.DepRetractions, note)
		}
	}
}

func (h *Handlers) fillNavigation(view *moduleView, ix *data.Index, pos int, modulePath, version string, isHub bool) {
	if !isHub {
		if semver.Compare(ix.Latest, version) > 0 {
			view.NewerVersion = &link{Text: ix.Latest, Href: modulePagePath(modulePath)}
		}
		if pos+1 < len(ix.Versions) {
			v := ix.Versions[pos+1].V
			view.PrevRelease = &link{Text: v, Href: versionPagePath(modulePath, v)}
		}
		if pos > 0 {
			v := ix.Versions[pos-1].V
			view.NextRelease = &link{Text: v, Href: versionPagePath(modulePath, v)}
		}
	}
}

// fillHub adds what only the hub shows: version history, chart, used-by, comparisons, badge.
func (h *Handlers) fillHub(view *moduleView, ix *data.Index, g *data.Global, modulePath string) {
	points := make([]chartPoint, 0, len(ix.Versions))
	for _, iv := range ix.Versions {
		_, retracted := data.RetractionsFor(g.Retractions, modulePath, iv.V)
		view.History = append(view.History, historyRow{
			Version: iv.V, Href: versionPagePath(modulePath, iv.V), Date: formatDate(iv.Time),
			Direct: iv.Direct, Total: iv.Total, Depth: iv.Depth, Retracted: retracted, Current: iv.V == ix.Latest,
		})
		points = append(points, chartPoint{Version: iv.V, Total: iv.Total})
	}
	slices.Reverse(points) // the index is newest first; the chart reads left to right
	view.ChartSVG = chartSVG(points, "Total dependencies of "+modulePath+" per release")

	view.UsedByTotal = len(ix.UsedBy)
	for _, u := range ix.UsedBy[:min(len(ix.UsedBy), maxUsedBy)] {
		view.UsedBy = append(view.UsedBy, link{Text: u.Module + " (" + u.Version + ")", Href: modulePagePath(u.Module)})
	}
	for _, c := range g.ComparesOf(modulePath) {
		view.Compares = append(view.Compares, link{Text: c.A + " vs " + c.B, Href: comparePagePath(c.Slug)})
	}
	for _, r := range g.Retractions[modulePath] {
		note := retractionNote{Module: modulePath, Version: r.Low, Rationale: r.Rationale}
		if r.High != r.Low {
			note.Version = r.Low + " to " + r.High
		}
		view.ModuleRanges = append(view.ModuleRanges, note)
	}
	view.BadgeURL = badgePath(modulePath)
	pageURL := h.absolute(modulePagePath(modulePath))
	badgeURL := h.absolute(badgePath(modulePath))
	view.BadgeMarkdown = "[![deps](" + badgeURL + ")](" + pageURL + ")"
	view.BadgeHTML = `<a href="` + pageURL + `"><img src="` + badgeURL + `" alt="Dependency count of ` + modulePath + `"></a>`
}
