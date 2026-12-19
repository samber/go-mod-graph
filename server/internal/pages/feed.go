package pages

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/go-mod-graph/server/internal/data"
	"github.com/samber/go-mod-graph/server/internal/httpx"
)

const (
	// daysPerWeek and hoursPerDay build ISO week boundaries.
	daysPerWeek = 7
	// isoWeekAnchorDay: 4 January is always in ISO week 1.
	isoWeekAnchorDay = 4
	maxISOWeek       = 53
)

var weekRE = regexp.MustCompile(`^(\d{4})-W(\d{2})$`)

// weekKey is an ISO year and week.
type weekKey struct{ year, week int }

func (k weekKey) String() string { return fmt.Sprintf("%04d-W%02d", k.year, k.week) }

func (k weekKey) less(o weekKey) bool {
	return k.year < o.year || (k.year == o.year && k.week < o.week)
}

func keyOf(t time.Time) weekKey {
	y, w := t.UTC().ISOWeek()
	return weekKey{y, w}
}

// start is the Monday 00:00 UTC of the week.
func (k weekKey) start() time.Time {
	jan4 := time.Date(k.year, time.January, isoWeekAnchorDay, 0, 0, 0, 0, time.UTC)
	monday := jan4.AddDate(0, 0, -((int(jan4.Weekday())+daysPerWeek-1)%daysPerWeek)+(k.week-1)*daysPerWeek)
	return monday
}

// parseWeek reads "2026-W07"; ok is false for anything that is not a real ISO week.
func parseWeek(s string) (weekKey, bool) {
	m := weekRE.FindStringSubmatch(s)
	if m == nil {
		return weekKey{}, false
	}
	year, _ := strconv.Atoi(m[1])
	week, _ := strconv.Atoi(m[2])
	if week < 1 || week > maxISOWeek {
		return weekKey{}, false
	}
	k := weekKey{year, week}
	return k, keyOf(k.start()) == k // week 53 of a 52-week year rolls into the next year
}

type feedRow struct {
	Module  string
	Href    string
	Version string
	Date    string
	Total   int
}

type feedView struct {
	Head    head
	Crumbs  []crumb
	H1      string
	Lede    string
	Rows    []feedRow
	Weeks   []link
	Prev    *link
	Next    *link
	AtomURL string
}

// completeWeeks lists, oldest first, the weeks a page can show without gaps: closed (their last
// second is before the crawl time) and fully covered by the feed window.
func completeWeeks(f data.Feed) []weekKey {
	if len(f.Releases) == 0 {
		return nil
	}
	seen := map[weekKey]bool{}
	var oldest weekKey
	first := true
	for _, r := range f.Releases {
		t, err := time.Parse(time.RFC3339, r.Time)
		if err != nil {
			continue
		}
		k := keyOf(t)
		seen[k] = true
		if first || k.less(oldest) {
			oldest, first = k, false
		}
	}
	truncated := len(f.Releases) >= feedWindow
	var out []weekKey
	for k := range seen {
		closed := !k.start().AddDate(0, 0, daysPerWeek).After(f.Generated)
		if closed && (!truncated || oldest.less(k)) {
			out = append(out, k)
		}
	}
	sortWeeks(out)
	return out
}

func sortWeeks(w []weekKey) {
	slices.SortFunc(w, func(a, b weekKey) int {
		switch {
		case a.less(b):
			return -1
		case b.less(a):
			return 1
		}
		return 0
	})
}

func rowsOf(releases []data.FeedRelease) []feedRow {
	rows := make([]feedRow, 0, len(releases))
	for _, r := range releases {
		rows = append(rows, feedRow{
			Module: r.Module, Href: versionPagePath(r.Module, r.Version), Version: r.Version, Date: formatDate(r.Time), Total: r.Total,
		})
	}
	return rows
}

// feedRoute dispatches /feed/ and /feed/<YYYY-Www>/ to their named handlers.
func (h *Handlers) feedRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/feed/")
	if rest == "" {
		h.ssr(httpx.HandlerFeed, h.page(httpx.HandlerFeed, h.feed)).ServeHTTP(w, r)
		return
	}
	h.ssr(httpx.HandlerFeedWeek, h.page(httpx.HandlerFeedWeek, func(r *http.Request) (*response, error) {
		return h.feedWeek(r, rest)
	})).ServeHTTP(w, r)
}

func (h *Handlers) weekLinks(weeks []weekKey) []link {
	links := make([]link, 0, len(weeks))
	for i := len(weeks) - 1; i >= 0; i-- { // newest first
		links = append(links, link{Text: weeks[i].String(), Href: "/feed/" + weeks[i].String() + "/"})
	}
	return links
}

func (h *Handlers) feed(r *http.Request) (*response, error) {
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	releases := g.Feed.Releases[:min(len(g.Feed.Releases), feedPageReleases)]
	view := &feedView{
		Crumbs: []crumb{{"Home", "/"}, {"Recent releases", "/feed/"}},
		H1:     "Recent Go module releases",
		Lede:   "The " + plural(len(releases), "most recent release", "most recent releases") + " crawled, with the number of modules each one depends on.",
		Rows:   rowsOf(releases), Weeks: h.weekLinks(completeWeeks(g.Feed)), AtomURL: "/feed.xml",
	}
	view.Head = h.head("Recent Go module releases and their dependencies | "+SiteName,
		"Latest Go module releases with their dependency counts. Browse by ISO week or subscribe to the Atom feed.", "/feed/", false)
	view.Head.Section = "feed"
	body, err := h.exec(httpx.HandlerFeed, "feed", view)
	if err != nil {
		return nil, err
	}
	return &response{status: http.StatusOK, contentType: htmlType, body: body, cache: cacheList, tags: tagsFeed, canonical: h.absolute("/feed/")}, nil
}

func (h *Handlers) feedWeek(r *http.Request, rest string) (*response, error) {
	name, slash := strings.CutSuffix(rest, "/")
	week, ok := parseWeek(name)
	if !ok {
		return h.notFound(), nil
	}
	if !slash {
		return redirect("/feed/" + week.String() + "/"), nil
	}
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	weeks := completeWeeks(g.Feed)
	idx := -1
	for i, w := range weeks {
		if w == week {
			idx = i
		}
	}
	if idx < 0 {
		return h.notFound(), nil
	}
	var releases []data.FeedRelease
	for _, rel := range g.Feed.Releases {
		if t, err := time.Parse(time.RFC3339, rel.Time); err == nil && keyOf(t) == week {
			releases = append(releases, rel)
		}
	}
	path := "/feed/" + week.String() + "/"
	view := &feedView{
		Crumbs: []crumb{{"Home", "/"}, {"Recent releases", "/feed/"}, {week.String(), path}},
		H1:     "Go module releases of " + week.String(),
		Lede: plural(len(releases), "release", "releases") + " published in ISO week " + week.String() + " (" +
			week.start().Format(dateLayout) + " to " + week.start().AddDate(0, 0, daysPerWeek-1).Format(dateLayout) + ").",
		Rows: rowsOf(releases),
	}
	if idx > 0 {
		view.Prev = &link{Text: weeks[idx-1].String(), Href: "/feed/" + weeks[idx-1].String() + "/"}
	}
	if idx+1 < len(weeks) {
		view.Next = &link{Text: weeks[idx+1].String(), Href: "/feed/" + weeks[idx+1].String() + "/"}
	}
	view.Head = h.head("Go module releases of "+week.String()+" | "+SiteName,
		plural(len(releases), "Go module release", "Go module releases")+" in ISO week "+week.String()+", with their dependency counts.", path, false)
	view.Head.Section = "feed"
	body, err := h.exec(httpx.HandlerFeedWeek, "feed", view)
	if err != nil {
		return nil, err
	}
	return &response{status: http.StatusOK, contentType: htmlType, body: body, cache: cacheList, tags: tagsFeed, canonical: h.absolute(path)}, nil
}

// feedXML serves the Atom feed of the last 1,000 releases.
func (h *Handlers) feedXML(r *http.Request) (*response, error) {
	if r.URL.Path != "/feed.xml" {
		return h.notFound(), nil
	}
	g, err := h.global(r)
	if err != nil {
		return nil, err
	}
	releases := g.Feed.Releases[:min(len(g.Feed.Releases), feedXMLReleases)]
	updated := g.Feed.Generated.UTC().Format(time.RFC3339)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">`)
	b.WriteString(`<id>` + xmlEscape(h.absolute("/feed/")) + `</id>`)
	b.WriteString(`<title>` + xmlEscape(SiteName+": recent Go module releases") + `</title>`)
	b.WriteString(`<updated>` + updated + `</updated>`)
	b.WriteString(`<link rel="self" type="application/atom+xml" href="` + xmlEscape(h.absolute("/feed.xml")) + `"/>`)
	b.WriteString(`<link rel="alternate" type="text/html" href="` + xmlEscape(h.absolute("/feed/")) + `"/>`)
	b.WriteString(`<author><name>` + xmlEscape(SiteName) + `</name></author>` + "\n")
	for _, rel := range releases {
		u := h.absolute(versionPagePath(rel.Module, rel.Version))
		b.WriteString(`<entry><id>` + xmlEscape(u) + `</id>`)
		b.WriteString(`<title>` + xmlEscape(rel.Module+" "+rel.Version) + `</title>`)
		b.WriteString(`<link rel="alternate" type="text/html" href="` + xmlEscape(u) + `"/>`)
		b.WriteString(`<updated>` + xmlEscape(rel.Time) + `</updated>`)
		b.WriteString(`<summary>` + xmlEscape(rel.Module+" "+rel.Version+" depends on "+plural(rel.Total, "module", "modules")+" in total.") + `</summary></entry>` + "\n")
	}
	b.WriteString(`</feed>` + "\n")
	return &response{status: http.StatusOK, contentType: atomType, body: []byte(b.String()), cache: cacheList, tags: tagsFeed, canonical: h.absolute("/feed.xml")}, nil
}
