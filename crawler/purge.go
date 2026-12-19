package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
)

const (
	// defaultAPIURL is the public base URL of the data API (the object storage behind the CDN).
	defaultAPIURL = "https://api.go-mod-graph.samber.dev"

	// compareChangedMarker tells the CDN job that compare pages must be purged: their
	// slugs live in the server, not here.
	compareChangedMarker = "# compare-changed"

	feedKey = dataPrefix + "feed.json"

	// Site paths whose content derives from the data API.
	sitePathTop      = "/top/"
	sitePathFeed     = "/feed/"
	sitePathFeedAtom = "/feed.xml"
	sitePathSitemaps = "/sitemaps/"
	sitemapIndexName = "index.xml"
	// Name prefixes of the sitemaps whose pages are cached and purged. Weekly
	// versions-*.xml files are not: closed weeks never change.
	sitemapRecentPrefix = "recent"
	sitemapHubsPrefix   = "hubs-"

	// listFileMode: the lists are CI artifacts, not secrets.
	listFileMode = 0o644
)

// changeLog records what one run uploaded; it feeds the purge and warm lists.
type changeLog struct {
	mu       sync.Mutex
	keys     map[string]bool // mutable data objects uploaded
	indexes  map[string]bool // modules whose @index.json changed
	versions map[pair]bool   // per-version files created (immutable)
	pairs    [][2]string     // compare pairs of the published compare.json
}

func (l *changeLog) key(k string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil {
		l.keys = map[string]bool{}
	}
	l.keys[k] = true
}

func (l *changeLog) index(mod string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.indexes == nil {
		l.indexes = map[string]bool{}
	}
	l.indexes[mod] = true
}

func (l *changeLog) version(mod, ver string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.versions == nil {
		l.versions = map[pair]bool{}
	}
	l.versions[pair{mod, ver}] = true
}

func (l *changeLog) setPairs(p [][2]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pairs = p
}

func joinURL(base, path string) string { return strings.TrimRight(base, "/") + path }

// badgeURL is https://<site>/badge/<module>.svg (module path unescaped, URL-encoded).
func badgeURL(site, mod string) string {
	u := url.URL{Path: "/badge/" + mod + ".svg"}
	return joinURL(site, u.EscapedPath())
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// lists returns the sorted, deduplicated purge URLs and the sorted warm-up URLs.
//
// Purge: every mutable data object uploaded, plus the site pages derived from them. A
// "# compare-changed" line stands for the compare pages. New version pages were never
// cached, so they only go to the warm list.
func (l *changeLog) lists(site, api string) (purge, warm []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	set := map[string]bool{}
	for k := range l.keys {
		set[joinURL(api, "/"+k)] = true
		switch {
		case k == feedKey:
			set[joinURL(site, sitePathFeed)] = true
			set[joinURL(site, sitePathFeedAtom)] = true
		case strings.HasPrefix(k, sitemapKeyPrefix):
			name := strings.TrimPrefix(k, sitemapKeyPrefix)
			if name == sitemapIndexName || strings.HasPrefix(name, sitemapRecentPrefix) || strings.HasPrefix(name, sitemapHubsPrefix) {
				set[joinURL(site, sitePathSitemaps+name)] = true
			}
		}
	}
	for mod := range l.indexes {
		set[pageURL(site, mod, "")] = true
		set[badgeURL(site, mod)] = true
		set[joinURL(site, sitePathTop)] = true
	}
	compare := l.keys[compareKey]
	for _, p := range l.pairs {
		compare = compare || l.indexes[p[0]] || l.indexes[p[1]]
	}
	if compare {
		set[compareChangedMarker] = true
	}
	warmSet := map[string]bool{}
	for p := range l.versions {
		warmSet[pageURL(site, p.path, p.version)] = true
	}
	return sortedKeys(set), sortedKeys(warmSet)
}

// writeList writes one URL per line; an empty list is an empty file, so a CI step can always read it.
func writeList(path string, lines []string) error {
	var b strings.Builder
	for _, s := range lines {
		b.WriteString(s)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), listFileMode); err != nil {
		return fmt.Errorf("write list %s: %w", path, err)
	}
	return nil
}

// writeLists writes the purge and warm lists requested by the configuration.
func (c *Crawler) writeLists() error {
	if c.cfg.PurgeList == "" && c.cfg.WarmList == "" {
		return nil
	}
	purge, warm := c.changes.lists(c.cfg.SiteURL, c.cfg.APIURL)
	var errs []error
	if c.cfg.PurgeList != "" {
		errs = append(errs, writeList(c.cfg.PurgeList, purge))
	}
	if c.cfg.WarmList != "" {
		errs = append(errs, writeList(c.cfg.WarmList, warm))
	}
	return errors.Join(errs...)
}
