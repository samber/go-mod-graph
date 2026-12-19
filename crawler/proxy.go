package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// Proxy is a minimal GOPROXY client (list, mod, info, latest).
type Proxy struct {
	base string
	http *httpClient
	// Fetches counts logical requests (retries excluded), for the crawl stats.
	Fetches atomic.Int64
}

// NewProxy returns a client for the GOPROXY at base (no trailing slash needed).
func NewProxy(base string, o HTTPOptions) *Proxy {
	return &Proxy{base: strings.TrimRight(base, "/"), http: newHTTPClient(o)}
}

func (p *Proxy) get(ctx context.Context, mod, suffix string) ([]byte, error) {
	esc, err := module.EscapePath(mod)
	if err != nil {
		return nil, fmt.Errorf("escape module path: %w", err)
	}
	p.Fetches.Add(1)
	return p.http.do(ctx, "GET", p.base+"/"+esc+suffix, nil, "")
}

func (p *Proxy) getVersioned(ctx context.Context, mod, ver, ext string) ([]byte, error) {
	escVer, err := module.EscapeVersion(ver)
	if err != nil {
		return nil, fmt.Errorf("escape version: %w", err)
	}
	return p.get(ctx, mod, "/@v/"+escVer+ext)
}

// List returns the versions known to the proxy, in the proxy's order.
func (p *Proxy) List(ctx context.Context, mod string) ([]string, error) {
	data, err := p.get(ctx, mod, "/@v/list")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if v := strings.TrimSpace(line); v != "" {
			out = append(out, v)
		}
	}
	return out, nil
}

// Mod returns the raw go.mod bytes of mod@ver.
func (p *Proxy) Mod(ctx context.Context, mod, ver string) ([]byte, error) {
	return p.getVersioned(ctx, mod, ver, ".mod")
}

// Info returns the raw .info bytes of mod@ver after checking they are valid JSON with a Version.
func (p *Proxy) Info(ctx context.Context, mod, ver string) ([]byte, error) {
	data, err := p.getVersioned(ctx, mod, ver, ".info")
	if err != nil {
		return nil, err
	}
	if _, err := parseInfo(data); err != nil {
		return nil, fmt.Errorf("%s@%s: %w", mod, ver, err)
	}
	return data, nil
}

// Latest returns the version the proxy reports for @latest.
func (p *Proxy) Latest(ctx context.Context, mod string) (string, error) {
	data, err := p.get(ctx, mod, "/@latest")
	if err != nil {
		return "", err
	}
	info, err := parseInfo(data)
	if err != nil {
		return "", fmt.Errorf("%s@latest: %w", mod, err)
	}
	return info.Version, nil
}

type proxyInfo struct {
	Version string
	Time    string
}

func parseInfo(data []byte) (proxyInfo, error) {
	var info proxyInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return info, fmt.Errorf("%w: info: %v", ErrMalformed, err)
	}
	if info.Version == "" {
		return info, fmt.Errorf("%w: info without Version", ErrMalformed)
	}
	return info, nil
}

// isStable reports a release version: valid semver, no pre-release, no pseudo-version.
// "+incompatible" is build metadata, so it passes. Shorthands such as "v1"
// are valid for semver.IsValid but never real release tags, so require canonical form.
func isStable(v string) bool {
	return semver.IsValid(v) && module.CanonicalVersion(v) == v && semver.Prerelease(v) == ""
}

// stableVersions filters and sorts (ascending) the stable releases of list.
func stableVersions(list []string) []string {
	var out []string
	for _, v := range list {
		if isStable(v) {
			out = append(out, v)
		}
	}
	semver.Sort(out)
	return out
}
