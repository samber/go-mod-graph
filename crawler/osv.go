package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"golang.org/x/mod/semver"
)

const (
	defaultOSVURL = "https://api.osv.dev"
	// OSV's documented maximum of queries per /v1/querybatch request.
	osvBatchLimit = 1000
	// Safety bound on pagination rounds so a server that always returns a token cannot loop forever.
	osvMaxPages = 50
	// OSV ecosystem name for Go modules.
	osvEcosystemGo = "Go"
	jsonMediaType  = "application/json"
	// OSV range types that carry Go module versions.
	osvRangeSemver    = "SEMVER"
	osvRangeEcosystem = "ECOSYSTEM"
	// osvZeroVersion is OSV's "from the first release" introduced marker.
	osvZeroVersion = "0"
)

// OSV is an api.osv.dev client.
type OSV struct {
	base string
	http *httpClient
}

// NewOSV returns a client for the OSV API at base.
func NewOSV(base string, o HTTPOptions) *OSV {
	return &OSV{base: strings.TrimRight(base, "/"), http: newHTTPClient(o)}
}

type osvPackage struct {
	Name      string `json:"name"`
	Ecosystem string `json:"ecosystem"`
}

type osvQuery struct {
	Package   osvPackage `json:"package"`
	Version   string     `json:"version,omitempty"` // empty: every version of the package
	PageToken string     `json:"page_token,omitempty"`
}

type osvBatchResult struct {
	Vulns []struct {
		ID string `json:"id"`
	} `json:"vulns"`
	NextPageToken string `json:"next_page_token"`
}

// osvVersion converts a Go module version to OSV's Go notation: no "v" prefix
// (the API returns nothing for "v1.6.0" but matches "1.6.0").
func osvVersion(v string) string { return strings.TrimPrefix(v, "v") }

// QueryBatch returns, for each input pair, the sorted IDs of vulnerabilities affecting it.
func (o *OSV) QueryBatch(ctx context.Context, pairs []pair) ([][]string, error) {
	out := make([][]string, len(pairs))
	for start := 0; start < len(pairs); start += osvBatchLimit {
		end := min(start+osvBatchLimit, len(pairs))
		if err := o.queryChunk(ctx, pairs[start:end], out[start:end]); err != nil {
			return nil, err
		}
	}
	for i := range out {
		sort.Strings(out[i])
	}
	return out, nil
}

// queryChunk fills out (aligned with pairs), following next_page_token until exhausted.
func (o *OSV) queryChunk(ctx context.Context, pairs []pair, out [][]string) error {
	queries := make([]osvQuery, len(pairs))
	for i, p := range pairs {
		queries[i] = osvQuery{Package: osvPackage{Name: p.path, Ecosystem: osvEcosystemGo}, Version: osvVersion(p.version)}
	}
	pending := make([]int, len(pairs))
	for i := range pending {
		pending[i] = i
	}
	for page := 0; len(pending) > 0; page++ {
		if page >= osvMaxPages {
			return fmt.Errorf("osv querybatch: %w: pagination exceeds %d pages", ErrMalformed, osvMaxPages)
		}
		batch := make([]osvQuery, len(pending))
		for k, idx := range pending {
			batch[k] = queries[idx]
		}
		body, err := json.Marshal(map[string]any{"queries": batch})
		if err != nil {
			return err
		}
		data, err := o.http.do(ctx, "POST", o.base+"/v1/querybatch", body, jsonMediaType)
		if err != nil {
			return fmt.Errorf("osv querybatch: %w", err)
		}
		var resp struct {
			Results []osvBatchResult `json:"results"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return fmt.Errorf("osv querybatch: %w: %v", ErrMalformed, err)
		}
		if len(resp.Results) != len(pending) {
			return fmt.Errorf("osv querybatch: %w: %d results for %d queries", ErrMalformed, len(resp.Results), len(pending))
		}
		var nextPending []int
		for k, idx := range pending {
			r := resp.Results[k]
			for _, v := range r.Vulns {
				out[idx] = append(out[idx], v.ID)
			}
			if r.NextPageToken != "" {
				queries[idx].PageToken = r.NextPageToken
				nextPending = append(nextPending, idx)
			}
		}
		pending = nextPending
	}
	return nil
}

// osvEvent is one event of an OSV range; exactly one field is set.
type osvEvent struct {
	Introduced   string `json:"introduced"`
	Fixed        string `json:"fixed"`
	LastAffected string `json:"last_affected"`
}

// osvVuln is the subset of an OSV record this crawler stores.
type osvVuln struct {
	ID        string   `json:"id"`
	Summary   string   `json:"summary"`
	Aliases   []string `json:"aliases"`
	Published string   `json:"published"`
	Withdrawn string   `json:"withdrawn"`
	Affected  []struct {
		Package osvPackage `json:"package"`
		Ranges  []struct {
			Type   string     `json:"type"`
			Events []osvEvent `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

// Vuln fetches one vulnerability record.
func (o *OSV) Vuln(ctx context.Context, id string) (*osvVuln, error) {
	data, err := o.http.do(ctx, "GET", o.base+"/v1/vulns/"+url.PathEscape(id), nil, "")
	if err != nil {
		return nil, fmt.Errorf("osv vuln %s: %w", id, err)
	}
	var v osvVuln
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("osv vuln %s: %w: %v", id, ErrMalformed, err)
	}
	return &v, nil
}

// fixedFor is the first "fixed" event of the Go module mod, as a "v"-prefixed version ("" if none).
func (v *osvVuln) fixedFor(mod string) string {
	for _, a := range v.Affected {
		if a.Package.Name != mod || a.Package.Ecosystem != osvEcosystemGo {
			continue
		}
		for _, r := range a.Ranges {
			for _, e := range r.Events {
				if e.Fixed != "" {
					return "v" + strings.TrimPrefix(e.Fixed, "v")
				}
			}
		}
	}
	return ""
}

// versionRanges converts OSV events into [introduced, fixed] semver ranges, "v"-prefixed.
// "introduced: 0" becomes v0.0.0. A range with no fixed event, or closed by
// last_affected (an inclusive bound the schema cannot express), ends with "" = unfixed.
func versionRanges(events []osvEvent) [][2]string {
	var out [][2]string
	open, intro := false, ""
	closeRange := func(fixed string) {
		out = append(out, [2]string{semverV(intro), semverV(fixed)})
		open = false
	}
	for _, e := range events {
		switch {
		case e.Introduced != "":
			if open {
				closeRange("")
			}
			open, intro = true, e.Introduced
		case e.Fixed != "" && open:
			closeRange(e.Fixed)
		case e.LastAffected != "" && open:
			closeRange("")
		}
	}
	if open {
		closeRange("")
	}
	return out
}

func semverV(v string) string {
	if v == "" {
		return ""
	}
	if v == osvZeroVersion {
		return "v0.0.0"
	}
	return "v" + strings.TrimPrefix(v, "v")
}

// rangesFor returns the sorted, distinct affected ranges the record lists for Go module mod.
func (v *osvVuln) rangesFor(mod string) [][2]string {
	var out [][2]string
	seen := map[[2]string]bool{}
	for _, a := range v.Affected {
		if a.Package.Name != mod || a.Package.Ecosystem != osvEcosystemGo {
			continue
		}
		for _, r := range a.Ranges {
			if r.Type != osvRangeSemver && r.Type != osvRangeEcosystem {
				continue
			}
			for _, rg := range versionRanges(r.Events) {
				if !seen[rg] {
					seen[rg] = true
					out = append(out, rg)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if c := semver.Compare(out[i][0], out[j][0]); c != 0 {
			return c < 0
		}
		return out[i][1] < out[j][1]
	})
	return out
}
