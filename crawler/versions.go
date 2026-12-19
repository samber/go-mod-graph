package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/mod/semver"
)

// graphOf resolves (memoized) one root version: MVS and root go.mod. Dependency .info
// files are not fetched here: every module of the walk fetches its own.
func (c *Crawler) graphOf(ctx context.Context, mod, version string) (*resolved, error) {
	return c.graphs.do(pair{mod, version}, func() (*resolved, error) {
		info, err := c.fetcher.Info(ctx, mod, version)
		if err != nil {
			return nil, err
		}
		published, err := time.Parse(time.RFC3339, info.Time)
		if err != nil {
			return nil, fmt.Errorf("%s@%s: %w: info time %q: %v", mod, version, ErrMalformed, info.Time, err)
		}
		begin := time.Now()
		g, err := Resolve(ctx, c.fetcher, mod, version)
		if err != nil {
			return nil, err
		}
		c.metrics.ObserveMVS(time.Since(begin))

		root, err := c.fetcher.GoMod(ctx, mod, version)
		if err != nil {
			if !isPermanent(err) {
				return nil, err
			}
			root = nil
		}
		return &resolved{graph: g, nodes: withDepths(g), root: root, time: published}, nil
	})
}

// timesOf returns the publish time of every listed version of the same major (memoized).
// Crawled versions answer from their index row; the others from their .info. A version
// whose .info is permanently missing is skipped; any other failure aborts, because a
// wrong "previous release" would be frozen into an immutable file.
func (c *Crawler) timesOf(ctx context.Context, s *moduleState, major string) ([]timedVersion, error) {
	return c.times.do(pair{s.mod, major}, func() ([]timedVersion, error) {
		var versions []string
		known := map[string]string{}
		c.rowsMu.Lock()
		for _, v := range s.versions {
			if semver.Major(v) != major {
				continue
			}
			versions = append(versions, v)
			if r, ok := s.rows[v]; ok {
				known[v] = r.Time
			}
		}
		c.rowsMu.Unlock()

		out := make([]timedVersion, len(versions))
		ok := make([]bool, len(versions))
		errs := make([]error, len(versions))
		idx := make([]int, len(versions))
		for i := range idx {
			idx[i] = i
		}
		forEach(ctx, c.cfg.Concurrency, idx, func(i int) {
			if ts, hit := known[versions[i]]; hit {
				out[i], ok[i] = timedVersion{versions[i], ts}, true
				return
			}
			info, err := c.fetcher.Info(ctx, s.mod, versions[i])
			if err == nil {
				var t time.Time
				if t, err = time.Parse(time.RFC3339, info.Time); err == nil {
					out[i], ok[i] = timedVersion{versions[i], t.UTC().Format(timeLayout)}, true
					return
				}
				err = fmt.Errorf("%s@%s: %w: info time %q", s.mod, versions[i], ErrMalformed, info.Time)
			}
			if isPermanent(err) {
				slog.Warn("version has no usable publish time, ignored for diffs", "module", s.mod, "version", versions[i], "err", err)
				return
			}
			errs[i] = err
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := errors.Join(errs...); err != nil {
			return nil, err
		}
		var res []timedVersion
		for i := range out {
			if ok[i] {
				res = append(res, out[i])
			}
		}
		return res, nil
	})
}

// readSummary loads a stored per-version file; ErrNotExist when the version was never written.
func (c *Crawler) readSummary(ctx context.Context, mod, version string) (*VersionSummary, error) {
	return c.summaries.do(pair{mod, version}, func() (*VersionSummary, error) {
		key, err := versionKey(mod, version)
		if err != nil {
			return nil, err
		}
		data, err := c.data.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		var s VersionSummary
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("%s: %w: %v", key, ErrMalformed, err)
		}
		return &s, nil
	})
}

// summaryOf returns a crawled version: from this run's builds, else from storage.
func (c *Crawler) summaryOf(ctx context.Context, mod, version string) (*VersionSummary, error) {
	c.rowsMu.Lock()
	built := c.built[pair{mod, version}]
	c.rowsMu.Unlock()
	if built != nil {
		return built, nil
	}
	return c.readSummary(ctx, mod, version)
}

// nodesOf returns the nodes of a previous release: the stored file when crawled, else a fresh resolution.
func (c *Crawler) nodesOf(ctx context.Context, s *moduleState, version string) ([]Node, error) {
	c.rowsMu.Lock()
	_, crawled := s.rows[version]
	c.rowsMu.Unlock()
	if crawled {
		sum, err := c.summaryOf(ctx, s.mod, version)
		if err != nil {
			return nil, err
		}
		return sum.Nodes, nil
	}
	r, err := c.graphOf(ctx, s.mod, version)
	if err != nil {
		return nil, fmt.Errorf("previous release %s@%s: %w", s.mod, version, err)
	}
	return r.nodes, nil
}

// buildVersion computes and uploads one per-version file. A transient error aborts
// before the upload, so the version is retried by the next run.
func (c *Crawler) buildVersion(ctx context.Context, s *moduleState, version string) (*VersionSummary, error) {
	res, err := c.graphOf(ctx, s.mod, version)
	if err != nil {
		return nil, err
	}
	times, err := c.timesOf(ctx, s, semver.Major(version))
	if err != nil {
		return nil, err
	}
	diff := computeDiff("", nil, nil)
	if prev, ok := pickPrevious(timedVersion{version, res.time.UTC().Format(timeLayout)}, times); ok {
		prevNodes, err := c.nodesOf(ctx, s, prev.Version)
		if err != nil {
			return nil, err
		}
		diff = computeDiff(prev.Version, prevNodes, res.nodes)
	}
	doc := buildVersionDoc(s.mod, version, res.time, res.graph, res.root, diff)
	data, err := marshalCompact(doc)
	if err != nil {
		return nil, err
	}
	key, err := versionKey(s.mod, version)
	if err != nil {
		return nil, err
	}
	uploaded, err := c.data.PutImmutable(ctx, key, data, mediaJSON)
	if err != nil {
		return nil, err
	}
	sum := &VersionSummary{Module: s.mod, Version: version, Time: doc.Time, Nodes: doc.Nodes, Stats: doc.Stats, Diff: doc.Diff}
	c.rowsMu.Lock()
	s.rows[version] = rowOf(*sum)
	c.built[pair{s.mod, version}] = sum
	c.rowsMu.Unlock()
	if uploaded {
		c.changes.version(s.mod, version)
	}
	slog.Info("version written", "module", s.mod, "version", version, "nodes", len(doc.Nodes), "errors", len(doc.Errors))
	return sum, nil
}

// latestRow returns the highest crawled version of a module.
func latestRow(rows map[string]IndexVersion) (IndexVersion, bool) {
	var best IndexVersion
	found := false
	for _, r := range rows {
		if !found || higher(r.V, best.V) {
			best, found = r, true
		}
	}
	return best, found
}
