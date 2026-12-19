package pages

import (
	"net/http"
	"strings"

	"github.com/samber/go-mod-graph/server/internal/data"
)

type compareSide struct {
	Module  string
	Href    string
	Version string
	Date    string
	Direct  int
	Total   int
	Depth   int
	Go      string
}

type sharedRow struct {
	Path     string
	Href     string
	VersionA string
	VersionB string
}

type onlyRow struct {
	Path    string
	Href    string
	Version string
}

type onlyList struct {
	Module string
	ID     string
	Rows   []onlyRow
	Count  int
}

type compareAdvisories struct {
	Module string
	Rows   []advisoryRow
}

type compareView struct {
	Head           head
	A, B           compareSide
	Lede           string
	Crumbs         []crumb
	Shared         []sharedRow
	SharedCount    int
	Only           []onlyList
	Advisories     []compareAdvisories
	AdvisoryLabel  string
	GovulncheckURL string
}

// compare serves /compare/<slug>/.
func (h *Handlers) compare(r *http.Request) (*response, error) {
	slug, slash := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/compare/"), "/")
	if slug == "" || strings.Contains(slug, "/") {
		return h.notFound(), nil
	}
	if !slash {
		return redirect(comparePagePath(slug)), nil
	}
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	pair, ok := g.ComparePageBySlug(slug)
	if !ok {
		return h.notFound(), nil
	}

	ctx := r.Context()
	sides := [2]struct {
		v  *data.Version
		ix *data.Index
	}{}
	for i, m := range []string{pair.A, pair.B} {
		ix, err := h.store.Index(ctx, m)
		if err != nil {
			return nil, err
		}
		v, err := h.store.Version(ctx, m, ix.Latest)
		if err != nil {
			return nil, err
		}
		sides[i].v, sides[i].ix = v, ix
	}
	a, b := sides[0].v, sides[1].v
	hasPage := func(m string) bool { _, ok := g.Catalog.Computed(m); return ok }
	href := func(p string) string {
		if hasPage(p) {
			return modulePagePath(p)
		}
		return ""
	}

	view := &compareView{AdvisoryLabel: advisoryLabel, GovulncheckURL: govulncheckURL}
	view.A, view.B = sideOf(a), sideOf(b)
	view.Crumbs = []crumb{{"Home", "/"}, {"Top modules", "/top/"}, {pair.A + " vs " + pair.B, comparePagePath(slug)}}

	// Both node lists are sorted by path: one merge pass splits shared and exclusive modules.
	var onlyA, onlyB []onlyRow
	i, j := 1, 1 // index 0 is the root of each graph
	for i < len(a.Nodes) || j < len(b.Nodes) {
		switch {
		case j >= len(b.Nodes) || (i < len(a.Nodes) && a.Nodes[i].Path < b.Nodes[j].Path):
			onlyA = append(onlyA, onlyRow{Path: a.Nodes[i].Path, Href: href(a.Nodes[i].Path), Version: a.Nodes[i].Version})
			i++
		case i >= len(a.Nodes) || b.Nodes[j].Path < a.Nodes[i].Path:
			onlyB = append(onlyB, onlyRow{Path: b.Nodes[j].Path, Href: href(b.Nodes[j].Path), Version: b.Nodes[j].Version})
			j++
		default:
			view.SharedCount++
			if len(view.Shared) < maxCompareRows {
				view.Shared = append(view.Shared, sharedRow{
					Path: a.Nodes[i].Path, Href: href(a.Nodes[i].Path), VersionA: a.Nodes[i].Version, VersionB: b.Nodes[j].Version,
				})
			}
			i++
			j++
		}
	}
	view.Only = []onlyList{
		{Module: pair.A, ID: "only-a", Rows: onlyA[:min(len(onlyA), maxCompareRows)], Count: len(onlyA)},
		{Module: pair.B, ID: "only-b", Rows: onlyB[:min(len(onlyB), maxCompareRows)], Count: len(onlyB)},
	}

	for _, s := range []struct {
		m string
		v *data.Version
	}{{pair.A, a}, {pair.B, b}} {
		ca := compareAdvisories{Module: s.m}
		for _, n := range s.v.Nodes {
			for _, hit := range g.Advisories.Affecting(n.Path, n.Version) {
				ca.Rows = append(ca.Rows, advisoryRow{
					ID: hit.Advisory.ID, URL: advisoryURL(hit.Advisory.ID), Summary: hit.Advisory.Summary,
					Module: hit.Module, Href: href(hit.Module), Version: hit.Version, Fixed: hit.Fixed,
				})
			}
		}
		view.Advisories = append(view.Advisories, ca)
	}

	view.Lede = pair.A + " " + view.A.Version + " has " + plural(view.A.Total, "dependency", "dependencies") + "; " +
		pair.B + " " + view.B.Version + " has " + plural(view.B.Total, "dependency", "dependencies") + ". " +
		plural(view.SharedCount, "module", "modules") + " appear in both graphs."
	title := pair.A + " vs " + pair.B + ": dependencies compared | " + SiteName
	description := pair.A + " has " + plural(view.A.Total, "dependency", "dependencies") + " (" + itoa(view.A.Direct) + " direct), " +
		pair.B + " has " + plural(view.B.Total, "dependency", "dependencies") + " (" + itoa(view.B.Direct) + " direct). They share " +
		plural(view.SharedCount, "module", "modules") + "."
	view.Head = h.head(title, description, comparePagePath(slug), false)

	body, err := h.exec("compare", "compare", view)
	if err != nil {
		return nil, err
	}
	return &response{status: http.StatusOK, contentType: htmlType, body: body, cache: cacheDefault, tags: tagsCompare, canonical: h.absolute(comparePagePath(slug))}, nil
}

func sideOf(v *data.Version) compareSide {
	return compareSide{
		Module: v.Module, Href: modulePagePath(v.Module), Version: v.Version, Date: formatDate(v.Time),
		Direct: v.Stats.Direct, Total: v.Stats.Total, Depth: v.Stats.Depth, Go: v.Go,
	}
}
