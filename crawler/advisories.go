package main

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// advisoryResult is what the OSV step produced.
type advisoryResult struct {
	Doc     AdvisoriesDoc
	Raw     int // distinct ids returned by OSV, withdrawn included
	Deduped int
}

// buildAdvisories queries OSV for every (module, version) node and folds the
// answers into one deduplicated, alias-merged document. Nothing is returned when
// the batch query or any record fetch fails, so stale data survives an outage.
func (c *Crawler) buildAdvisories(ctx context.Context, byModule map[string][]string) (*advisoryResult, error) {
	mods := make([]string, 0, len(byModule))
	for m := range byModule {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	var pairs []pair
	for _, m := range mods {
		for _, v := range byModule[m] {
			pairs = append(pairs, pair{m, v})
		}
	}
	slog.Info("osv query", "modules", len(mods), "versions", len(pairs))

	ids, err := c.osv.QueryBatch(ctx, pairs)
	if err != nil {
		return nil, err
	}
	uniq := map[string]bool{}
	var all []string
	for _, l := range ids {
		for _, id := range l {
			if !uniq[id] {
				uniq[id] = true
				all = append(all, id)
			}
		}
	}
	sort.Strings(all)
	vulns, missing := c.fetchVulns(ctx, all)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if missing > 0 {
		return nil, fmt.Errorf("osv: %d vulnerability records unavailable, advisories not refreshed", missing)
	}

	canon := canonicalIDs(all, vulns)
	// group -> module -> record id -> ranges
	ranges := map[string]map[string]map[string][][2]string{}
	for i, p := range pairs {
		for _, id := range ids[i] {
			g, ok := canon[id]
			if !ok {
				continue // withdrawn
			}
			rg := vulns[id].rangesFor(p.path)
			if len(rg) == 0 {
				slog.Warn("osv record lists no version range for module", "id", id, "module", p.path)
				continue
			}
			if ranges[g] == nil {
				ranges[g] = map[string]map[string][][2]string{}
			}
			if ranges[g][p.path] == nil {
				ranges[g][p.path] = map[string][][2]string{}
			}
			ranges[g][p.path][id] = rg
		}
	}

	members := map[string][]string{} // group -> member ids
	for _, id := range all {
		if g, ok := canon[id]; ok {
			members[g] = append(members[g], id)
		}
	}

	doc := AdvisoriesDoc{Envelope: newEnvelope(), Fetched: c.now().UTC().Format(timeLayout), Advisories: map[string]Advisory{}}
	for g, byMod := range ranges {
		adv := Advisory{Aliases: groupAliases(g, members[g], vulns), Summary: vulns[g].Summary, Published: normalizeTime(vulns[g].Published), Modules: map[string][][2]string{}}
		for m, byID := range byMod {
			adv.Modules[m] = pickRanges(g, byID)
		}
		doc.Advisories[g] = adv
	}
	return &advisoryResult{Doc: doc, Raw: len(all), Deduped: len(doc.Advisories)}, nil
}

// pickRanges prefers the canonical record's ranges, else those of the smallest member id.
func pickRanges(canonical string, byID map[string][][2]string) [][2]string {
	if r, ok := byID[canonical]; ok {
		return r
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return byID[ids[0]]
}

// groupAliases is every id and alias of the group's records except the kept id, sorted.
func groupAliases(canonical string, members []string, vulns map[string]*osvVuln) []string {
	set := map[string]bool{}
	for _, id := range members {
		set[id] = true
		for _, a := range vulns[id].Aliases {
			set[a] = true
		}
	}
	delete(set, canonical)
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// normalizeTime rewrites an RFC 3339 timestamp at second precision in UTC; unparseable input becomes "".
func normalizeTime(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ""
	}
	return t.UTC().Format(timeLayout)
}

// fetchVulns downloads each record once and returns them with the number that failed (logged).
func (c *Crawler) fetchVulns(ctx context.Context, ids []string) (map[string]*osvVuln, int) {
	var mu sync.Mutex
	out := map[string]*osvVuln{}
	missing := 0
	forEach(ctx, c.cfg.Concurrency, ids, func(id string) {
		v, err := c.osv.Vuln(ctx, id)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			missing++
			slog.Error("osv vuln unavailable", "id", id, "err", err)
			return
		}
		out[id] = v
	})
	return out, missing
}
