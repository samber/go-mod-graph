package data

import (
	"encoding/json"
	"fmt"
)

// SupportedSchema is the only data schema version this server reads (docs/specs/data-schema-v1.md).
const SupportedSchema = 1

// Envelope is the header every top-level file starts with.
type Envelope struct {
	Schema      int    `json:"schema"`
	License     string `json:"license"`
	Attribution string `json:"attribution"`
}

func (e Envelope) check(file string) error {
	if e.Schema != SupportedSchema {
		return fmt.Errorf("%s: schema %d, want %d", file, e.Schema, SupportedSchema)
	}
	return nil
}

// tuple splits a JSON array of exactly n elements. Schema v1 stores small records as arrays to
// keep files compact, so every record type below implements json.Unmarshaler on top of it.
func tuple(b []byte, n int) ([]json.RawMessage, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if len(raw) != n {
		return nil, fmt.Errorf("tuple has %d elements, want %d", len(raw), n)
	}
	return raw, nil
}

// fill unmarshals raw[i] into dst[i].
func fill(raw []json.RawMessage, dst ...any) error {
	for i, d := range dst {
		if err := json.Unmarshal(raw[i], d); err != nil {
			return fmt.Errorf("element %d: %w", i, err)
		}
	}
	return nil
}

// Require is one root go.mod require line: [path, version, indirect].
type Require struct {
	Path     string
	Version  string
	Indirect bool
}

// UnmarshalJSON implements json.Unmarshaler.
func (r *Require) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &r.Path, &r.Version, &r.Indirect)
}

// Node is one module of the build list: [path, selectedVersion, depth]. Nodes[0] is the root.
type Node struct {
	Path    string
	Version string
	Depth   int
}

// UnmarshalJSON implements json.Unmarshaler.
func (n *Node) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &n.Path, &n.Version, &n.Depth)
}

// Stats are the headline counts of a version.
type Stats struct {
	Direct int `json:"direct"`
	Total  int `json:"total"`
	Depth  int `json:"depth"`
}

// ModuleVersion is a [path, version] pair of a diff.
type ModuleVersion struct {
	Path    string
	Version string
}

// UnmarshalJSON implements json.Unmarshaler.
func (m *ModuleVersion) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 2)
	if err != nil {
		return err
	}
	return fill(raw, &m.Path, &m.Version)
}

// VersionChange is a [path, from, to] triple of a diff.
type VersionChange struct {
	Path string
	From string
	To   string
}

// UnmarshalJSON implements json.Unmarshaler.
func (c *VersionChange) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &c.Path, &c.From, &c.To)
}

// Diff compares a version with the previous stable release (by publish time, same major).
type Diff struct {
	Previous   *string         `json:"previous"`
	Added      []ModuleVersion `json:"added"`
	Removed    []ModuleVersion `json:"removed"`
	Upgraded   []VersionChange `json:"upgraded"`
	Downgraded []VersionChange `json:"downgraded"`
}

// Empty reports whether the dependency graph equals the previous release's.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Upgraded) == 0 && len(d.Downgraded) == 0
}

// SameAsPrevious reports a version whose graph equals its predecessor's: its page is noindex.
// A first release (no previous) is never "same".
func (d Diff) SameAsPrevious() bool { return d.Previous != nil && d.Empty() }

// LayoutNode is a laid-out node: [nodeIndex, x, y] (top-left corner).
type LayoutNode struct {
	Index int
	X, Y  int
}

// UnmarshalJSON implements json.Unmarshaler.
func (n *LayoutNode) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &n.Index, &n.X, &n.Y)
}

// LayoutEdge is a laid-out edge: [from, to, [x1, y1, x2, y2, ...]].
type LayoutEdge struct {
	From, To int
	Points   []int
}

// UnmarshalJSON implements json.Unmarshaler.
func (e *LayoutEdge) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &e.From, &e.To, &e.Points)
}

// Layout is the precomputed layered layout (depth <= MaxDepth, at most 40 nodes per rank).
type Layout struct {
	Width      int          `json:"width"`
	Height     int          `json:"height"`
	NodeWidth  int          `json:"node_width"`
	NodeHeight int          `json:"node_height"`
	MaxDepth   int          `json:"max_depth"`
	Truncated  bool         `json:"truncated"`
	Nodes      []LayoutNode `json:"nodes"`
	Edges      []LayoutEdge `json:"edges"`
}

// FetchError is a dependency whose go.mod could not be fetched: [path, version, reason].
type FetchError struct {
	Path    string
	Version string
	Reason  string
}

// UnmarshalJSON implements json.Unmarshaler.
func (e *FetchError) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &e.Path, &e.Version, &e.Reason)
}

// Version is one /v1/modules/<esc-module>/@v/<esc-version>.json file. It is immutable.
type Version struct {
	Envelope
	Module   string       `json:"module"`
	Version  string       `json:"version"`
	Time     string       `json:"time"`
	Go       string       `json:"go"`
	Requires []Require    `json:"requires"`
	Nodes    []Node       `json:"nodes"`
	Edges    [][2]int     `json:"edges"`
	Stats    Stats        `json:"stats"`
	Diff     Diff         `json:"diff"`
	Layout   Layout       `json:"layout"`
	Errors   []FetchError `json:"errors"`

	// size is the JSON size the value was decoded from, used to charge the LRU budget.
	size int
}

// IndexVersion is one row of a module index.
type IndexVersion struct {
	V              string `json:"v"`
	Time           string `json:"time"`
	Direct         int    `json:"direct"`
	Total          int    `json:"total"`
	Depth          int    `json:"depth"`
	SameAsPrevious bool   `json:"same_as_previous"`
}

// UsedBy is a crawled root module that selects the indexed module: [rootModule, rootLatestVersion].
type UsedBy struct {
	Module  string
	Version string
}

// UnmarshalJSON implements json.Unmarshaler.
func (u *UsedBy) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 2)
	if err != nil {
		return err
	}
	return fill(raw, &u.Module, &u.Version)
}

// Index is one /v1/modules/<esc-module>/@index.json file. Versions are sorted by semver, newest first.
type Index struct {
	Envelope
	Module   string         `json:"module"`
	Latest   string         `json:"latest"`
	Versions []IndexVersion `json:"versions"`
	UsedBy   []UsedBy       `json:"used_by"`

	// size is the JSON size the value was decoded from, used to charge the LRU budget.
	size int
}

// Position returns the index of version in Versions, or -1.
func (ix *Index) Position(version string) int {
	for i := range ix.Versions {
		if ix.Versions[i].V == version {
			return i
		}
	}
	return -1
}

// AdvisoryRange is an affected [introduced, fixed) semver range; Fixed "" means no fix.
type AdvisoryRange struct {
	Introduced string
	Fixed      string
}

// UnmarshalJSON implements json.Unmarshaler.
func (r *AdvisoryRange) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 2)
	if err != nil {
		return err
	}
	return fill(raw, &r.Introduced, &r.Fixed)
}

// Advisory is one deduplicated advisory of advisories.json.
type Advisory struct {
	Aliases   []string                   `json:"aliases"`
	Summary   string                     `json:"summary"`
	Published string                     `json:"published"`
	Modules   map[string][]AdvisoryRange `json:"modules"`
}

// AdvisoriesFile is /v1/advisories.json.
type AdvisoriesFile struct {
	Envelope
	Fetched    string              `json:"fetched"`
	Advisories map[string]Advisory `json:"advisories"`
}

// Retraction is a retracted version range: [low, high, rationale]; low == high for one version.
type Retraction struct {
	Low       string
	High      string
	Rationale string
}

// UnmarshalJSON implements json.Unmarshaler.
func (r *Retraction) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 3)
	if err != nil {
		return err
	}
	return fill(raw, &r.Low, &r.High, &r.Rationale)
}

// RetractionsFile is /v1/retractions.json.
type RetractionsFile struct {
	Envelope
	Modules map[string][]Retraction `json:"modules"`
}

// FeedRelease is one entry of the weekly feed.
type FeedRelease struct {
	Module  string `json:"module"`
	Version string `json:"version"`
	Time    string `json:"time"`
	Total   int    `json:"total"`
}

// FeedFile is /v1/feed.json: the last 1,000 crawled releases by time, newest first.
type FeedFile struct {
	Envelope
	Generated string        `json:"generated"`
	Releases  []FeedRelease `json:"releases"`
}

// CatalogEntry is one row of modules.json: [module, latest, version_count, seed, depth, last_crawled].
// An empty Latest with a zero count is a module discovered as a dependency but never computed.
type CatalogEntry struct {
	Module       string
	Latest       string
	VersionCount int
	Seed         bool
	Depth        int
	LastCrawled  string
}

// Computed reports whether the module has data, hence pages.
func (c CatalogEntry) Computed() bool { return c.Latest != "" && c.VersionCount > 0 }

// UnmarshalJSON implements json.Unmarshaler.
func (c *CatalogEntry) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 6)
	if err != nil {
		return err
	}
	return fill(raw, &c.Module, &c.Latest, &c.VersionCount, &c.Seed, &c.Depth, &c.LastCrawled)
}

// CatalogFile is /v1/modules.json.
type CatalogFile struct {
	Envelope
	Generated string         `json:"generated"`
	Modules   []CatalogEntry `json:"modules"`
}

// ComparePair is one curated pair of compare.json: [moduleA, moduleB].
type ComparePair struct {
	A string
	B string
}

// UnmarshalJSON implements json.Unmarshaler.
func (p *ComparePair) UnmarshalJSON(b []byte) error {
	raw, err := tuple(b, 2)
	if err != nil {
		return err
	}
	return fill(raw, &p.A, &p.B)
}

// CompareFile is /v1/compare.json.
type CompareFile struct {
	Envelope
	Pairs []ComparePair `json:"pairs"`
}
