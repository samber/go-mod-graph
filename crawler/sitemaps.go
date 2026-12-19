package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// defaultSiteURL hosts the SSR pages the sitemaps point to.
	defaultSiteURL = "https://go-mod-graph.samber.dev"
	// sitemapMaxURLs is the sitemaps protocol limit per file.
	sitemapMaxURLs = 50000
	// recentWindow is the age limit of recent*.xml entries: 90 days keeps the
	// "recently released" signal useful to crawlers for a quarter, a product decision.
	recentWindow = 90 * 24 * time.Hour

	sitemapKeyPrefix = dataPrefix + "sitemaps/"
	sitemapXMLHeader = `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
	sitemapNS        = "http://www.sitemaps.org/schemas/sitemap/0.9"
)

// sitemapURL is one <url> entry; Time is timeLayout, which sorts as a string.
type sitemapURL struct {
	Loc  string
	Time string
}

// sitemapFile is a rendered sitemap and the newest lastmod it contains.
type sitemapFile struct {
	Name    string // file name under v1/sitemaps/, also its path under /sitemaps/ on the site
	Data    []byte
	Lastmod string
}

// hubEntry is a module hub page.
type hubEntry struct{ Module, Time string }

// pageURL builds https://<site>/m/<module>/ or /m/<module>/@<version>/ (module path unescaped, URL-encoded).
func pageURL(site, mod, version string) string {
	p := "/m/" + mod + "/"
	if version != "" {
		p += "@" + version + "/"
	}
	u := url.URL{Path: p}
	return strings.TrimRight(site, "/") + u.EscapedPath()
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	// Writing to a bytes.Buffer cannot fail.
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderURLSet(urls []sitemapURL) []byte {
	var b strings.Builder
	b.WriteString(sitemapXMLHeader)
	fmt.Fprintf(&b, `<urlset xmlns="%s">`, sitemapNS)
	for _, u := range urls {
		fmt.Fprintf(&b, "<url><loc>%s</loc><lastmod>%s</lastmod></url>", xmlEscape(u.Loc), u.Time)
	}
	b.WriteString("</urlset>")
	return []byte(b.String())
}

func renderIndex(site string, files []sitemapFile) []byte {
	var b strings.Builder
	b.WriteString(sitemapXMLHeader)
	fmt.Fprintf(&b, `<sitemapindex xmlns="%s">`, sitemapNS)
	for _, f := range files {
		loc := strings.TrimRight(site, "/") + "/sitemaps/" + f.Name
		fmt.Fprintf(&b, "<sitemap><loc>%s</loc>", xmlEscape(loc))
		if f.Lastmod != "" {
			fmt.Fprintf(&b, "<lastmod>%s</lastmod>", f.Lastmod)
		}
		b.WriteString("</sitemap>")
	}
	b.WriteString("</sitemapindex>")
	return []byte(b.String())
}

// chunkURLs splits urls into slices of at most sitemapMaxURLs.
func chunkURLs(urls []sitemapURL) [][]sitemapURL {
	var out [][]sitemapURL
	for len(urls) > sitemapMaxURLs {
		out = append(out, urls[:sitemapMaxURLs])
		urls = urls[sitemapMaxURLs:]
	}
	return append(out, urls)
}

func newest(urls []sitemapURL) string {
	last := ""
	for _, u := range urls {
		last = max(last, u.Time)
	}
	return last
}

// buildSitemaps renders the hubs, weekly version, recent and index files.
// Versions whose graph equals the previous release are left out (they are noindex).
// index.xml is last in the result.
func buildSitemaps(site string, now time.Time, hubs []hubEntry, versions []release) ([]sitemapFile, error) {
	var files []sitemapFile

	hubURLs := make([]sitemapURL, 0, len(hubs))
	for _, h := range hubs {
		hubURLs = append(hubURLs, sitemapURL{Loc: pageURL(site, h.Module, ""), Time: h.Time})
	}
	sort.Slice(hubURLs, func(i, j int) bool { return hubURLs[i].Loc < hubURLs[j].Loc })
	if len(hubURLs) > 0 {
		for n, chunk := range chunkURLs(hubURLs) {
			files = append(files, sitemapFile{Name: fmt.Sprintf("hubs-%d.xml", n+1), Data: renderURLSet(chunk), Lastmod: newest(chunk)})
		}
	}

	byWeek := map[string][]sitemapURL{}
	var recent []sitemapURL
	cutoff := now.UTC().Add(-recentWindow).Format(timeLayout)
	for _, v := range versions {
		if v.SameAsPrevious {
			continue
		}
		t, err := time.Parse(timeLayout, v.Time)
		if err != nil {
			return nil, fmt.Errorf("version %s@%s: bad time %q: %w", v.Module, v.V, v.Time, err)
		}
		u := sitemapURL{Loc: pageURL(site, v.Module, v.V), Time: v.Time}
		wk := isoWeekLabel(t)
		byWeek[wk] = append(byWeek[wk], u)
		if v.Time >= cutoff {
			recent = append(recent, u)
		}
	}
	weeks := make([]string, 0, len(byWeek))
	for w := range byWeek {
		weeks = append(weeks, w)
	}
	sort.Strings(weeks)
	for _, w := range weeks {
		urls := byWeek[w]
		sort.Slice(urls, func(i, j int) bool {
			if urls[i].Time != urls[j].Time {
				return urls[i].Time < urls[j].Time
			}
			return urls[i].Loc < urls[j].Loc
		})
		for n, chunk := range chunkURLs(urls) {
			name := fmt.Sprintf("versions-%s.xml", w)
			if n > 0 {
				name = fmt.Sprintf("versions-%s-%d.xml", w, n+1)
			}
			files = append(files, sitemapFile{Name: name, Data: renderURLSet(chunk), Lastmod: newest(chunk)})
		}
	}

	sort.Slice(recent, func(i, j int) bool {
		if recent[i].Time != recent[j].Time {
			return recent[i].Time > recent[j].Time
		}
		return recent[i].Loc < recent[j].Loc
	})
	// The 90-day window can exceed the URL limit at scale: first file keeps the
	// name recent.xml, overflow goes to recent-2.xml, recent-3.xml (newest first).
	for n, chunk := range chunkURLs(recent) {
		name := "recent.xml"
		if n > 0 {
			name = fmt.Sprintf("recent-%d.xml", n+1)
		}
		files = append(files, sitemapFile{Name: name, Data: renderURLSet(chunk), Lastmod: newest(chunk)})
	}

	files = append(files, sitemapFile{Name: "index.xml", Data: renderIndex(site, files)})
	return files, nil
}
