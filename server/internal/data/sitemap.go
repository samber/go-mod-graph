package data

import "regexp"

// sitemapNameRE lists the sitemap files the crawler writes (data-schema-v1.md): the index, hub
// files, weekly version files (split -2, -3 past 50,000 URLs) and the recent files.
var sitemapNameRE = regexp.MustCompile(`^(index|hubs-[0-9]+|versions-[0-9]{4}-W[0-9]{2}(-[0-9]+)?|recent(-[0-9]+)?)\.xml$`)

func sitemapNameOK(name string) bool { return sitemapNameRE.MatchString(name) }
