package pages

import (
	"strings"

	"golang.org/x/mod/module"
)

// Cache-Tag values (spec §7). Cloudflare reads the header and strips it before visitors see it;
// tags are printable ASCII, case-insensitive, without spaces, 1 to 1024 bytes each. The purge
// workflow is written against these exact names: renaming one breaks it.
const (
	// cacheTagHeader is the response header Cloudflare reads for tag purges.
	cacheTagHeader = "Cache-Tag"

	// tagModules marks every page of one module (hub, version, badge): the "all module pages" purge.
	tagModules = "modules"
	// tagHub marks module hubs (/m/<module>/).
	tagHub = "hub"
	// tagVersion marks version pages (/m/<module>/@<version>/).
	tagVersion = "version"
	// tagBadge marks dependency count badges.
	tagBadge = "badge"
	// tagLatest marks pages that show a module's latest release: purged by the weekly job.
	tagLatest = "latest"
	// tagSeed marks pages of seed modules (the catalog's seed flag).
	tagSeed = "seed"
	// tagDependency marks pages of modules that are not seeds.
	tagDependency = "dependency"
	// tagLists marks every ranking, feed, sitemap and robots.txt: purged by the weekly job.
	tagLists = "lists"
	// tagCompare marks comparison pages.
	tagCompare = "compare"
	// tagTop marks /top/ and /top/<n>/.
	tagTop = "top"
	// tagFeed marks /feed/, /feed/<week>/ and /feed.xml.
	tagFeed = "feed"
	// tagSitemap marks /sitemaps/*.
	tagSitemap = "sitemap"
	// tagNotFound marks HTML 404 pages: a missing page may exist after the next crawl.
	tagNotFound = "notfound"

	// tagModulePrefix starts the per-module tag: m:<escaped module path>.
	tagModulePrefix = "m:"
	// maxTagBytes is Cloudflare's limit for one tag; a longer m: tag is skipped, never truncated.
	maxTagBytes = 1024
)

// Cache-Tag header values per route class that carries no module.
var (
	tagsCompare  = joinTags(tagLists, tagCompare, tagLatest)
	tagsTop      = joinTags(tagLists, tagTop)
	tagsFeed     = joinTags(tagLists, tagFeed)
	tagsSitemap  = joinTags(tagLists, tagSitemap)
	tagsRobots   = joinTags(tagLists)
	tagsNotFound = joinTags(tagNotFound)
)

func joinTags(tags ...string) string { return strings.Join(tags, ",") }

// moduleTags builds the tags of a module page. kind is tagHub, tagVersion or tagBadge; latest is
// set when the page shows the module's current latest release. The tag order is fixed so the
// header stays deterministic.
func moduleTags(kind, modulePath string, seed, latest bool) string {
	tags := []string{tagModules, kind}
	if latest {
		tags = append(tags, tagLatest)
	}
	if kind != tagBadge {
		tags = append(tags, seedClass(seed))
	}
	// EscapePath keeps tags unique despite case-insensitivity: "Azure" becomes "!azure".
	if esc, err := module.EscapePath(modulePath); err == nil && len(tagModulePrefix)+len(esc) <= maxTagBytes {
		tags = append(tags, tagModulePrefix+esc)
	}
	return joinTags(tags...)
}

func seedClass(seed bool) string {
	if seed {
		return tagSeed
	}
	return tagDependency
}
