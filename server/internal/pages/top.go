package pages

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/samber/go-mod-graph/server/internal/httpx"
)

type seedRow struct {
	Rank     int
	Module   string
	Href     string
	Latest   string
	UsedBy   int
	Versions int
}

type moduleRow struct {
	Module   string
	Href     string
	Latest   string
	Versions int
	Seed     bool
}

type topView struct {
	Head    head
	Crumbs  []crumb
	H1      string
	Lede    string
	Page    int
	Pages   int
	Seeds   []seedRow
	Modules []moduleRow
	First   int
	Last    int
	Total   int
	Prev    *link
	Next    *link
}

func topPagePath(n int) string {
	if n <= 1 {
		return "/top/"
	}
	return "/top/" + strconv.Itoa(n) + "/"
}

// top serves /top/ (ranked seeds and the first page of every module) and /top/<n>/.
func (h *Handlers) top(r *http.Request) (*response, error) {
	rest := strings.TrimPrefix(r.URL.Path, "/top/")
	page := 1
	if rest != "" {
		name, slash := strings.CutSuffix(rest, "/")
		n, err := strconv.Atoi(name)
		// Strict form only: "02", "+2" or "2.0" would be extra URLs for the same page.
		if err != nil || strconv.Itoa(n) != name || n < 1 {
			return h.notFound(), nil
		}
		if n == 1 || !slash {
			return redirect(topPagePath(n)), nil
		}
		page = n
	}
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	total := g.Catalog.ComputedCount()
	pages := max((total+topPageSize-1)/topPageSize, 1)
	if page > pages {
		return h.notFound(), nil
	}

	view := &topView{Page: page, Pages: pages, Total: total}
	view.Crumbs = []crumb{{"Home", "/"}, {"Top modules", "/top/"}}
	if page > 1 {
		view.Crumbs = append(view.Crumbs, crumb{"Page " + strconv.Itoa(page), topPagePath(page)})
	}
	from := (page - 1) * topPageSize
	for _, e := range g.Catalog.ComputedPage(from, from+topPageSize) {
		view.Modules = append(view.Modules, moduleRow{
			Module: e.Module, Href: modulePagePath(e.Module), Latest: e.Latest, Versions: e.VersionCount, Seed: e.Seed,
		})
	}
	view.First, view.Last = from+1, from+len(view.Modules)
	if page > 1 {
		view.Prev = &link{Text: "Page " + strconv.Itoa(page-1), Href: topPagePath(page - 1)}
	}
	if page < pages {
		view.Next = &link{Text: "Page " + strconv.Itoa(page+1), Href: topPagePath(page + 1)}
	}

	var title, description string
	if page == 1 {
		for i, s := range g.Seeds[:min(len(g.Seeds), topSeedRows)] {
			view.Seeds = append(view.Seeds, seedRow{Rank: i + 1, Module: s.Module, Href: modulePagePath(s.Module), Latest: s.Latest, UsedBy: s.UsedBy, Versions: s.VersionCount})
		}
		view.H1 = "Top Go modules by dependents"
		view.Lede = "Go modules ranked by the number of crawled modules that depend on them, then every module with a dependency graph page."
		title = "Top Go modules and their dependencies | " + SiteName
		description = "Popular Go modules ranked by how many crawled modules depend on them, with links to every dependency graph."
	} else {
		view.H1 = "All Go modules, page " + strconv.Itoa(page)
		view.Lede = "Modules " + strconv.Itoa(view.First) + " to " + strconv.Itoa(view.Last) + " of " + strconv.Itoa(total) + ", sorted by path."
		title = "All Go modules, page " + strconv.Itoa(page) + " | " + SiteName
		description = "Go modules " + strconv.Itoa(view.First) + " to " + strconv.Itoa(view.Last) + " of " + strconv.Itoa(total) + " with dependency graph pages."
	}
	view.Head = h.head(title, description, topPagePath(page), false)
	view.Head.Section = "top"

	body, err := h.exec(httpx.HandlerTop, "top", view)
	if err != nil {
		return nil, err
	}
	return &response{status: http.StatusOK, contentType: htmlType, body: body, cache: cacheList, tags: tagsTop, canonical: h.absolute(topPagePath(page))}, nil
}
