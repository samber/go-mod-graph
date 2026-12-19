package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"golang.org/x/mod/semver"
)

// buildRetractions assembles retractions.json; modules without retractions are omitted.
func buildRetractions(byModule map[string][]RetractLine) RetractionsDoc {
	doc := RetractionsDoc{Envelope: newEnvelope(), Modules: map[string][]Retraction{}}
	for mod, lines := range byModule {
		if len(lines) == 0 {
			continue
		}
		rs := make([]Retraction, 0, len(lines))
		for _, l := range lines {
			rs = append(rs, Retraction{l.Low, l.High, strings.TrimSpace(l.Rationale)})
		}
		sort.Slice(rs, func(i, j int) bool {
			if c := semver.Compare(rs[i][0], rs[j][0]); c != 0 {
				return c < 0
			}
			if c := semver.Compare(rs[i][1], rs[j][1]); c != 0 {
				return c < 0
			}
			return rs[i][2] < rs[j][2]
		})
		doc.Modules[mod] = rs
	}
	return doc
}

// collectRetractions reads the retract directives of the @latest go.mod of every module.
// Permanent failures (module gone, malformed go.mod) are logged and skipped. Any other
// failure aborts the file: writing it would silently drop that module's retractions.
func (c *Crawler) collectRetractions(ctx context.Context, mods []string) (map[string][]RetractLine, error) {
	var (
		mu     sync.Mutex
		out    = map[string][]RetractLine{}
		failed []error
	)
	forEach(ctx, c.cfg.Concurrency, mods, func(mod string) {
		lines, err := c.retractionsOf(ctx, mod)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case err == nil:
			if len(lines) > 0 {
				out[mod] = lines
			}
		case isPermanent(err):
			slog.Warn("retractions skipped: latest go.mod unavailable", "module", mod, "err", err)
		default:
			failed = append(failed, fmt.Errorf("retractions %s: %w", mod, err))
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(failed) > 0 {
		sort.Slice(failed, func(i, j int) bool { return failed[i].Error() < failed[j].Error() })
		return nil, errors.Join(failed...)
	}
	return out, nil
}

func (c *Crawler) retractionsOf(ctx context.Context, mod string) ([]RetractLine, error) {
	latest, err := c.fetcher.Latest(ctx, mod)
	if err != nil {
		return nil, err
	}
	gm, err := c.fetcher.GoMod(ctx, mod, latest)
	if err != nil {
		return nil, err
	}
	return gm.Retracts, nil
}
