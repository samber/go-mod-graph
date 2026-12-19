package bots

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sync"
)

// crawlerUserAgentsSnapshot is data/crawler-user-agents.json from
// github.com/monperrus/crawler-user-agents (MIT), master at commit
// 73a4dc7f186992bad921274fabd2b25ea56f7c16, taken on 2026-12-19. Refresh with:
//
//	curl -sfL https://raw.githubusercontent.com/monperrus/crawler-user-agents/master/crawler-user-agents.json \
//	  -o internal/bots/data/crawler-user-agents.json
//
//go:embed data/crawler-user-agents.json
var crawlerUserAgentsSnapshot []byte

// SnapshotDate is the date of the embedded crawler-user-agents snapshot.
const SnapshotDate = "2026-12-19"

const (
	// maxCachedUserAgents bounds the memo of generic-match results. Real traffic has a few hundred
	// distinct bot UAs; the cap stops a client rotating random UAs from growing memory.
	maxCachedUserAgents = 4096
)

// genericMatcher flags any user agent matching one of the ~1,500 crawler patterns. One uncached
// match costs ~300 us on a laptop core, so results are memoized by user agent.
type genericMatcher struct {
	re       *regexp.Regexp
	maxCache int

	mu    sync.Mutex
	cache map[string]bool
}

type crawlerEntry struct {
	Pattern string `json:"pattern"`
}

func newGenericMatcher() (*genericMatcher, error) {
	var entries []crawlerEntry
	if err := json.Unmarshal(crawlerUserAgentsSnapshot, &entries); err != nil {
		return nil, fmt.Errorf("decode crawler-user-agents snapshot: %w", err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("crawler-user-agents snapshot is empty")
	}
	// One combined expression: Go's regexp (RE2) matches in linear time regardless of size.
	// Each pattern is validated alone first so a bad entry names itself in the error.
	combined := ""
	for i, e := range entries {
		if _, err := regexp.Compile(e.Pattern); err != nil {
			return nil, fmt.Errorf("crawler-user-agents entry %d %q: %w", i, e.Pattern, err)
		}
		if i > 0 {
			combined += "|"
		}
		combined += "(?:" + e.Pattern + ")"
	}
	re, err := regexp.Compile(combined)
	if err != nil {
		return nil, fmt.Errorf("compile crawler-user-agents patterns: %w", err)
	}
	return &genericMatcher{re: re, maxCache: maxCachedUserAgents, cache: make(map[string]bool)}, nil
}

func (g *genericMatcher) matches(ua string) bool {
	g.mu.Lock()
	hit, ok := g.cache[ua]
	g.mu.Unlock()
	if ok {
		return hit
	}

	hit = g.re.MatchString(ua)

	g.mu.Lock()
	if len(g.cache) >= g.maxCache {
		clear(g.cache)
	}
	g.cache[ua] = hit
	g.mu.Unlock()
	return hit
}
