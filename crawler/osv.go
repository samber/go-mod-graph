package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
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
	Version   string     `json:"version"`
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

// osvVuln is the subset of an OSV record this crawler stores.
type osvVuln struct {
	ID        string   `json:"id"`
	Summary   string   `json:"summary"`
	Aliases   []string `json:"aliases"`
	Withdrawn string   `json:"withdrawn"`
	Affected  []struct {
		Package osvPackage `json:"package"`
		Ranges  []struct {
			Events []struct {
				Fixed string `json:"fixed"`
			} `json:"events"`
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

// OSVVuln and OSVDoc are the @osv.json document.
type OSVVuln struct {
	Summary string   `json:"summary"`
	Aliases []string `json:"aliases"`
	Fixed   string   `json:"fixed"`
}

type OSVDoc struct {
	Fetched  string              `json:"fetched"`
	Vulns    map[string]OSVVuln  `json:"vulns"`
	Versions map[string][]string `json:"versions"`
}

func newOSVDoc(fetched time.Time) *OSVDoc {
	return &OSVDoc{
		Fetched:  fetched.UTC().Format(time.RFC3339),
		Vulns:    map[string]OSVVuln{},
		Versions: map[string][]string{},
	}
}
