package main

import (
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	statsKeyPrefix = dataPrefix + "stats/crawl-"
	// Percentiles reported for MVS duration.
	percentileP50 = 50
	percentileP95 = 95
	percentBase   = 100
)

// Metrics are the counters of one run, shared by every component.
type Metrics struct {
	RawHits   atomic.Int64
	RawMisses atomic.Int64
	Errors    atomic.Int64

	mu           sync.Mutex
	mvsDurations []time.Duration
}

// ObserveMVS records the duration of one MVS resolution.
func (m *Metrics) ObserveMVS(d time.Duration) {
	m.mu.Lock()
	m.mvsDurations = append(m.mvsDurations, d)
	m.mu.Unlock()
}

// mvsPercentile returns the nearest-rank percentile of MVS durations in milliseconds (0 when none).
func (m *Metrics) mvsPercentile(p int) int64 {
	m.mu.Lock()
	ds := append([]time.Duration(nil), m.mvsDurations...)
	m.mu.Unlock()
	if len(ds) == 0 {
		return 0
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	rank := (p*len(ds) + percentBase - 1) / percentBase // ceil(p/100 * n)
	return ds[max(rank, 1)-1].Milliseconds()
}

// CrawlStatsDoc is /v1/stats/crawl-<YYYY>-W<ww>.json (free-form in v1).
type CrawlStatsDoc struct {
	Envelope
	Generated          string   `json:"generated"`
	Seeds              int      `json:"seeds"`
	SeedsFailed        int64    `json:"seeds_failed"`
	NewVersions        int64    `json:"new_versions"`
	ModulesTotal       int      `json:"modules_total"`
	ModulesComputed    int      `json:"modules_computed"`
	ModulesDeferred    int      `json:"modules_deferred"`  // known, not computed this run: a cap stopped the walk
	CapHit             string   `json:"cap_hit"`           // "" when the walk reached its fixed point
	ModulesPerDepth    [][2]int `json:"modules_per_depth"` // [depth, modules processed]
	VersionsFailed     int64    `json:"versions_failed"`
	MVSMsP50           int64    `json:"mvs_ms_p50"`
	MVSMsP95           int64    `json:"mvs_ms_p95"`
	ProxyFetches       int64    `json:"proxy_fetches"`
	RawCacheHitRatio   float64  `json:"raw_cache_hit_ratio"`
	AdvisoriesRaw      int      `json:"advisories_raw"`
	AdvisoriesDeduped  int      `json:"advisories_deduped"`
	BytesUploaded      int64    `json:"bytes_uploaded"`
	FilesUploaded      int64    `json:"files_uploaded"`
	FilesSkippedSame   int64    `json:"files_skipped_same_hash"`
	FilesSkippedExists int64    `json:"files_skipped_existing"`
	Errors             int64    `json:"errors"`
	DurationMs         int64    `json:"duration_ms"`
}

// isoWeekLabel formats a time as "<YYYY>-W<ww>" (ISO 8601 week-numbering year).
func isoWeekLabel(t time.Time) string {
	y, w := t.UTC().ISOWeek()
	return fmt.Sprintf("%04d-W%02d", y, w)
}
