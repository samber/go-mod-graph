package main

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"
)

// loadLatest returns the stored summary of each module's latest crawled version, keyed
// by module. ok is false when one could not be read: used_by would be incomplete, so
// no index is rewritten.
func (c *Crawler) loadLatest(ctx context.Context) (map[string]VersionSummary, bool) {
	type result struct {
		sum *VersionSummary
		err error
	}
	var todo []*moduleState
	for _, n := range c.sortedNames() {
		if m := c.mods[n]; m.loaded && len(m.rows) > 0 {
			todo = append(todo, m)
		}
	}
	results := make([]result, len(todo))
	idx := make([]int, len(todo))
	for i := range idx {
		idx[i] = i
	}
	forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
		r, _ := latestRow(todo[i].rows)
		sum, err := c.summaryOf(ctx, todo[i].mod, r.V)
		results[i] = result{sum, err}
	})
	out := map[string]VersionSummary{}
	ok := true
	for i, r := range results {
		switch {
		case r.err != nil:
			if ctx.Err() == nil {
				c.fail(fmt.Errorf("read latest version of %s, indexes not refreshed: %w", todo[i].mod, r.err))
			}
			ok = false
		case r.sum != nil:
			out[todo[i].mod] = *r.sum
		}
	}
	return out, ok
}

func sortedRows(rows map[string]IndexVersion) []IndexVersion {
	out := make([]IndexVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, r)
	}
	return out
}

// publishIndexes writes @index.json of every processed module with crawled versions.
func (c *Crawler) publishIndexes(ctx context.Context, latest map[string]VersionSummary) {
	usedBy := buildUsedBy(latest)
	for _, n := range c.sortedNames() {
		m := c.mods[n]
		if !m.processed || !m.loaded || len(m.rows) == 0 {
			continue
		}
		c.putIndex(ctx, n, buildIndex(n, sortedRows(m.rows), usedBy[n]))
	}
}

// checkpoint writes the index of the level's modules that got new versions (carrying
// their stored used_by) and the catalog, so an interrupted run resumes where it stopped.
func (c *Crawler) checkpoint(ctx context.Context, level []*moduleState, st *Stats) {
	for _, m := range level {
		if !m.builtNow {
			continue
		}
		m.builtNow = false
		doc := buildIndex(m.mod, sortedRows(m.rows), nil)
		doc.UsedBy, doc.UsedByCount = m.prevUsedBy, m.prevUsedCnt
		if doc.UsedBy == nil {
			doc.UsedBy = [][2]string{}
		}
		c.putIndex(ctx, m.mod, doc)
	}
	c.publishCatalog(ctx, st)
}

// putIndex writes the @index.json of mod and records the module when the file changed.
func (c *Crawler) putIndex(ctx context.Context, mod string, doc any) {
	key, err := indexKey(mod)
	if err != nil {
		c.fail(err)
		return
	}
	if c.putMutableKey(ctx, key, doc) {
		c.changes.index(mod)
	}
}

// putMutableKey encodes and uploads a JSON document; it reports whether the object changed.
func (c *Crawler) putMutableKey(ctx context.Context, key string, doc any) bool {
	data, err := marshalCompact(doc)
	if err != nil {
		c.fail(fmt.Errorf("encode %s: %w", key, err))
		return false
	}
	return c.putMutableBytes(ctx, key, data, mediaJSON)
}

// putMutableBytes uploads a mutable object and records it for the purge list when it changed.
func (c *Crawler) putMutableBytes(ctx context.Context, key string, data []byte, media string) bool {
	uploaded, err := c.data.PutMutable(ctx, key, data, media)
	if err != nil {
		if ctx.Err() == nil {
			c.fail(err)
		}
		return false
	}
	if uploaded {
		c.changes.key(key)
	}
	return uploaded
}

// catalogRow is the catalog entry of a module: live values when its rows are known,
// else the stored ones.
func (c *Crawler) catalogRow(m *moduleState) CatalogRow {
	row := CatalogRow{Module: m.mod, Seed: m.seed, Depth: m.depth, Latest: m.prev.Latest, VersionCount: m.prev.VersionCount, LastCrawled: m.prev.LastCrawled}
	if m.loaded {
		row.Latest, row.VersionCount = "", len(m.rows)
		if r, ok := latestRow(m.rows); ok {
			row.Latest = r.V
		}
	}
	if m.lastCrawled != "" {
		row.LastCrawled = m.lastCrawled
	}
	return row
}

// publishCatalog writes /v1/modules.json, sorted by module, and refreshes the module counters.
func (c *Crawler) publishCatalog(ctx context.Context, st *Stats) {
	doc := CatalogDoc{Envelope: newEnvelope(), Generated: c.now().UTC().Format(timeLayout), Modules: make([]CatalogRow, 0, len(c.mods))}
	st.ModulesTotal, st.ModulesComputed, st.ModulesDeferred = len(c.mods), 0, 0
	for _, n := range c.sortedNames() {
		m := c.mods[n]
		doc.Modules = append(doc.Modules, c.catalogRow(m))
		switch {
		case !m.processed:
			st.ModulesDeferred++
		case len(m.rows) > 0:
			st.ModulesComputed++
		}
	}
	c.putMutableKey(ctx, catalogKey, doc)
}

func (c *Crawler) publishRetractions(ctx context.Context, mods []string) {
	byModule, err := c.collectRetractions(ctx, mods)
	if err != nil {
		if ctx.Err() == nil {
			c.fail(fmt.Errorf("retractions not refreshed: %w", err))
		}
		return
	}
	c.putMutableKey(ctx, dataPrefix+"retractions.json", buildRetractions(byModule))
}

func (c *Crawler) publishAdvisories(ctx context.Context, mods []string, st *Stats) {
	res, err := c.buildAdvisories(ctx, mods)
	if err != nil {
		if ctx.Err() == nil {
			c.fail(err)
		}
		return
	}
	st.AdvisoriesRaw, st.AdvisoriesDeduped = res.Raw, res.Deduped
	c.putMutableKey(ctx, dataPrefix+"advisories.json", res.Doc)
}

func (c *Crawler) publishFeedAndSitemaps(ctx context.Context) {
	var all []release
	var hubs []hubEntry
	for _, n := range c.sortedNames() {
		m := c.mods[n]
		if !m.loaded {
			continue
		}
		for _, r := range m.rows {
			all = append(all, release{Module: n, IndexVersion: r})
		}
		if r, ok := latestRow(m.rows); ok {
			hubs = append(hubs, hubEntry{Module: n, Time: r.Time})
		}
	}
	c.putMutableKey(ctx, feedKey, buildFeed(c.now(), all))

	files, err := buildSitemaps(c.cfg.SiteURL, c.now(), hubs, all)
	if err != nil {
		c.fail(err)
		return
	}
	for _, f := range files {
		c.putMutableBytes(ctx, sitemapKeyPrefix+f.Name, f.Data, mediaXML)
	}
}

func (c *Crawler) publishCrawlStats(ctx context.Context, st *Stats, started time.Time) {
	m := c.metrics
	hits, misses := m.RawHits.Load(), m.RawMisses.Load()
	ratio := 0.0
	if hits+misses > 0 {
		ratio = math.Round(float64(hits)/float64(hits+misses)*ratioPrecision) / ratioPrecision
	}
	depths := make([]int, 0, len(st.PerDepth))
	for d := range st.PerDepth {
		depths = append(depths, d)
	}
	sort.Ints(depths)
	perDepth := make([][2]int, 0, len(depths))
	for _, d := range depths {
		perDepth = append(perDepth, [2]int{d, st.PerDepth[d]})
	}
	now := c.now()
	doc := CrawlStatsDoc{
		Envelope: newEnvelope(), Generated: now.UTC().Format(timeLayout),
		Seeds: st.Seeds, SeedsFailed: st.SeedsFailed.Load(), NewVersions: st.VersionsWritten.Load(), VersionsFailed: st.VersionsFailed.Load(),
		ModulesTotal: st.ModulesTotal, ModulesComputed: st.ModulesComputed, ModulesDeferred: st.ModulesDeferred,
		CapHit: st.CapHit, ModulesPerDepth: perDepth,
		MVSMsP50: m.mvsPercentile(percentileP50), MVSMsP95: m.mvsPercentile(percentileP95),
		ProxyFetches: c.proxy.Fetches.Load(), RawCacheHitRatio: ratio,
		AdvisoriesRaw: st.AdvisoriesRaw, AdvisoriesDeduped: st.AdvisoriesDeduped,
		BytesUploaded: c.data.bytesUploaded.Load(), FilesUploaded: c.data.uploaded.Load(),
		FilesSkippedSame: c.data.skippedSame.Load(), FilesSkippedExists: c.data.skippedExisting.Load(),
		Errors: m.Errors.Load(), DurationMs: now.Sub(started).Milliseconds(),
	}
	c.putMutableKey(ctx, statsKeyPrefix+isoWeekLabel(now)+".json", doc)
}
