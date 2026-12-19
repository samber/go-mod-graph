package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Wire format of docs/specs/data-schema-v1.md. Struct field order is the
// serialized key order: do not reorder fields.

const (
	schemaVersion = 1
	// Derived graphs are CC-BY 4.0 (spec §10); advisories keep their upstream attribution.
	schemaLicense     = "CC-BY-4.0"
	schemaAttribution = "go-mod-graph.samber.dev; advisories: OSV.dev, Go Vulnerability Database, GitHub Advisory Database"
	// timeLayout is RFC 3339 UTC at second precision.
	timeLayout = "2006-01-02T15:04:05Z"
)

// Envelope starts every top-level object.
type Envelope struct {
	Schema      int    `json:"schema"`
	License     string `json:"license"`
	Attribution string `json:"attribution"`
}

func newEnvelope() Envelope {
	return Envelope{Schema: schemaVersion, License: schemaLicense, Attribution: schemaAttribution}
}

// Require is a root go.mod require line: [path, version, indirect].
type Require struct {
	Path     string
	Version  string
	Indirect bool
}

// MarshalJSON implements json.Marshaler.
func (r Require) MarshalJSON() ([]byte, error) {
	return marshalCompact([]any{r.Path, r.Version, r.Indirect})
}

// Node is [path, selectedVersion, depth].
type Node struct {
	Path    string
	Version string
	Depth   int
}

// MarshalJSON implements json.Marshaler.
func (n Node) MarshalJSON() ([]byte, error) { return marshalCompact([]any{n.Path, n.Version, n.Depth}) }

// UnmarshalJSON implements json.Unmarshaler.
func (n *Node) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if len(raw) != 3 {
		return fmt.Errorf("%w: node has %d elements, want 3", ErrMalformed, len(raw))
	}
	if err := json.Unmarshal(raw[0], &n.Path); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[1], &n.Version); err != nil {
		return err
	}
	return json.Unmarshal(raw[2], &n.Depth)
}

// GraphStats summarises a graph.
type GraphStats struct {
	Direct int `json:"direct"`
	Total  int `json:"total"`
	Depth  int `json:"depth"`
}

// Diff compares a release with the previous one of the same major, by publish time.
type Diff struct {
	Previous   *string     `json:"previous"` // nullable: first release of its major
	Added      [][2]string `json:"added"`
	Removed    [][2]string `json:"removed"`
	Upgraded   [][3]string `json:"upgraded"`
	Downgraded [][3]string `json:"downgraded"`
}

// Empty reports that the dependency set is unchanged.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Upgraded) == 0 && len(d.Downgraded) == 0
}

// LayoutEdge is [from, to, [x1, y1, x2, y2, ...]].
type LayoutEdge struct {
	From, To int
	Points   []int
}

// MarshalJSON implements json.Marshaler.
func (e LayoutEdge) MarshalJSON() ([]byte, error) {
	return marshalCompact([]any{e.From, e.To, e.Points})
}

// Layout is the precomputed layered drawing.
type Layout struct {
	Width      int          `json:"width"`
	Height     int          `json:"height"`
	NodeWidth  int          `json:"node_width"`
	NodeHeight int          `json:"node_height"`
	MaxDepth   int          `json:"max_depth"`
	Truncated  bool         `json:"truncated"`
	Nodes      [][3]int     `json:"nodes"`
	Edges      []LayoutEdge `json:"edges"`
}

// VersionDoc is /v1/modules/<esc-module>/@v/<esc-version>.json.
type VersionDoc struct {
	Envelope
	Module   string      `json:"module"`
	Version  string      `json:"version"`
	Time     string      `json:"time"`
	Go       string      `json:"go"`
	Requires []Require   `json:"requires"`
	Nodes    []Node      `json:"nodes"`
	Edges    [][2]int    `json:"edges"`
	Stats    GraphStats  `json:"stats"`
	Diff     Diff        `json:"diff"`
	Layout   Layout      `json:"layout"`
	Errors   [][3]string `json:"errors,omitempty"`
}

// VersionSummary is the subset of a VersionDoc read back from storage.
type VersionSummary struct {
	Module  string     `json:"module"`
	Version string     `json:"version"`
	Time    string     `json:"time"`
	Nodes   []Node     `json:"nodes"`
	Stats   GraphStats `json:"stats"`
	Diff    Diff       `json:"diff"`
}

// IndexVersion is one row of IndexDoc.Versions.
type IndexVersion struct {
	V              string `json:"v"`
	Time           string `json:"time"`
	Direct         int    `json:"direct"`
	Total          int    `json:"total"`
	Depth          int    `json:"depth"`
	SameAsPrevious bool   `json:"same_as_previous"`
}

// IndexDoc is /v1/modules/<esc-module>/@index.json.
type IndexDoc struct {
	Envelope
	Module   string         `json:"module"`
	Latest   string         `json:"latest"`
	Versions []IndexVersion `json:"versions"`
	UsedBy   [][2]string    `json:"used_by"`
	// UsedByCount is the full number of users; UsedBy keeps the first usedByCap by module.
	UsedByCount int `json:"used_by_count"`
}

// Advisory is one deduplicated advisory.
type Advisory struct {
	Aliases   []string               `json:"aliases"`
	Summary   string                 `json:"summary"`
	Published string                 `json:"published"`
	Modules   map[string][][2]string `json:"modules"` // module -> [introduced, fixed] ("" = unfixed)
}

// AdvisoriesDoc is /v1/advisories.json.
type AdvisoriesDoc struct {
	Envelope
	Fetched    string              `json:"fetched"`
	Advisories map[string]Advisory `json:"advisories"`
}

// Retraction is [low, high, rationale].
type Retraction [3]string

// RetractionsDoc is /v1/retractions.json.
type RetractionsDoc struct {
	Envelope
	Modules map[string][]Retraction `json:"modules"`
}

// CatalogRow is [module, latest, version_count, seed, depth, last_crawled].
type CatalogRow struct {
	Module       string
	Latest       string // "" when no version is computed
	VersionCount int
	Seed         bool // informative: started the walk (input seeds.txt is never published)
	Depth        int
	LastCrawled  string // timeLayout; "" when never listed
}

// MarshalJSON implements json.Marshaler.
func (r CatalogRow) MarshalJSON() ([]byte, error) {
	return marshalCompact([]any{r.Module, r.Latest, r.VersionCount, r.Seed, r.Depth, r.LastCrawled})
}

// UnmarshalJSON implements json.Unmarshaler.
func (r *CatalogRow) UnmarshalJSON(b []byte) error {
	var raw [6]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("%w: catalog row: %v", ErrMalformed, err)
	}
	fields := []any{&r.Module, &r.Latest, &r.VersionCount, &r.Seed, &r.Depth, &r.LastCrawled}
	for i, f := range fields {
		if err := json.Unmarshal(raw[i], f); err != nil {
			return err
		}
	}
	return nil
}

// CatalogDoc is /v1/modules.json: every module the crawler knows, computed or not.
// It is also the crawl state: a module absent from it was never discovered.
type CatalogDoc struct {
	Envelope
	Generated string       `json:"generated"`
	Modules   []CatalogRow `json:"modules"`
}

// CompareDoc is /v1/compare.json: the curated comparison pairs whose modules are both computed.
type CompareDoc struct {
	Envelope
	Pairs [][2]string `json:"pairs"`
}

// FeedRelease is one entry of FeedDoc.Releases.
type FeedRelease struct {
	Module  string `json:"module"`
	Version string `json:"version"`
	Time    string `json:"time"`
	Total   int    `json:"total"`
}

// FeedDoc is /v1/feed.json.
type FeedDoc struct {
	Envelope
	Generated string        `json:"generated"`
	Releases  []FeedRelease `json:"releases"`
}

// UnmarshalJSON implements json.Unmarshaler.
func (r *Require) UnmarshalJSON(b []byte) error {
	var raw [3]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("%w: require: %v", ErrMalformed, err)
	}
	if err := json.Unmarshal(raw[0], &r.Path); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[1], &r.Version); err != nil {
		return err
	}
	return json.Unmarshal(raw[2], &r.Indirect)
}

// UnmarshalJSON implements json.Unmarshaler.
func (e *LayoutEdge) UnmarshalJSON(b []byte) error {
	var raw [3]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("%w: layout edge: %v", ErrMalformed, err)
	}
	if err := json.Unmarshal(raw[0], &e.From); err != nil {
		return err
	}
	if err := json.Unmarshal(raw[1], &e.To); err != nil {
		return err
	}
	return json.Unmarshal(raw[2], &e.Points)
}

// marshalCompact encodes v without whitespace, trailing newline or HTML escaping:
// compact, stable bytes (the sha256 of the output identifies the content).
func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
