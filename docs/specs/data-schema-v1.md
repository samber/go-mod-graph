# Data schema v1 (`api.go-mod-graph.samber.dev/v1/`)

Binding contract between the crawler (writer) and the Go app (reader). Complements `docs/specs/programmatic-seo-ssr.md` §2–§3. Any breaking change ⇒ `/v2/`.

## Conventions

- All files: JSON, UTF-8, compact (no whitespace), keys in the order shown, arrays sorted as stated ⇒ byte-deterministic output (same input ⇒ same bytes ⇒ same SHA-256).
- Stored gzip-compressed, object metadata `Content-Encoding: gzip`, `Content-Type: application/json` (`application/xml` for sitemaps). Object metadata `sha256` = hash of the uncompressed bytes (used to skip unchanged uploads).
- `<esc-module>` / `<esc-version>` = `golang.org/x/mod/module.EscapePath` / `EscapeVersion`.
- Times: RFC 3339 UTC, second precision (`2026-02-28T10:00:00Z`).
- Every top-level object starts with the envelope:
  `"schema":1,"license":"CC-BY-4.0","attribution":"go-mod-graph.samber.dev; advisories: OSV.dev, Go Vulnerability Database, GitHub Advisory Database"`.
- Paths use `@` segments, which never appear in Go module paths ⇒ no collision with nested modules.

## Files

| Path | Mutability |
|---|---|
| `/v1/modules/<esc-module>/@v/<esc-version>.json` | Immutable |
| `/v1/modules/<esc-module>/@index.json` | Rewritten when module changes |
| `/v1/advisories.json` | Weekly |
| `/v1/retractions.json` | Weekly |
| `/v1/feed.json` | Weekly |
| `/v1/stats/crawl-<YYYY>-W<ww>.json` | Written once per run |
| `/v1/sitemaps/index.xml`, `/v1/sitemaps/hubs-<n>.xml`, `/v1/sitemaps/versions-<YYYY>-W<ww>[-<k>].xml`, `/v1/sitemaps/recent.xml` | Weekly (`versions-*` frozen once their week is over) |

Note: spec §2 says `index.json`; v1 uses `@index.json` to rule out any collision with a module path element.

## Per-version file `/v1/modules/<esc-module>/@v/<esc-version>.json`

```json
{
  "schema": 1, "license": "CC-BY-4.0", "attribution": "…",
  "module": "github.com/gin-gonic/gin",
  "version": "v1.12.0",
  "time": "2026-02-28T10:00:00Z",
  "go": "1.21",
  "requires": [["github.com/bytedance/sonic", "v1.14.0", false], ["golang.org/x/net", "v0.51.0", true]],
  "nodes": [["github.com/gin-gonic/gin", "v1.12.0", 0], ["github.com/bytedance/sonic", "v1.14.0", 1]],
  "edges": [[0, 1]],
  "stats": {"direct": 35, "total": 60, "depth": 3},
  "diff": {"previous": "v1.11.0", "added": [["p", "v"]], "removed": [["p", "v"]], "upgraded": [["p", "from", "to"]], "downgraded": [["p", "from", "to"]]},
  "layout": {"width": 1200, "height": 640, "node_width": 220, "node_height": 28, "max_depth": 2, "truncated": true, "nodes": [[0, 490, 0]], "edges": [[0, 1, [600, 28, 600, 80]]]},
  "errors": [["example.com/gone", "v1.0.0", "404"]]
}
```

- `requires`: root go.mod `require` lines `[path, version, indirect]`, sorted by path.
- `nodes`: `[path, selectedVersion, depth]`; `nodes[0]` is the root (depth 0); others sorted by path. `depth` = shortest edge distance from root.
- `edges`: `[from, to]` node indexes; edge when the selected version of `from` requires module `to`; sorted, deduplicated.
- `stats.direct` = out-degree of root; `stats.total` = `len(nodes) - 1`; `stats.depth` = max node depth.
- `diff`: vs the previous stable release of the same module **by publish time**, same major version. `previous` = `null` and empty arrays when none. Arrays sorted by path. Comparison on selected versions (`nodes`), root excluded.
- `layout`: deterministic layered layout. Rank = `depth`, only nodes with `depth <= max_depth` (`max_depth` = 2), and at most 40 nodes per rank (alphabetical, rest dropped) ⇒ `truncated` = true when anything is dropped. `nodes`: `[nodeIndex, x, y]` (top-left corner, integers). `edges`: `[from, to, [x1, y1, x2, y2, …]]` polyline points, integers. Edges only between laid-out nodes.
- `errors`: deps whose go.mod could not be fetched permanently (404/410/malformed); key omitted when empty.

## Module index `/v1/modules/<esc-module>/@index.json`

```json
{
  "schema": 1, "license": "CC-BY-4.0", "attribution": "…",
  "module": "github.com/gin-gonic/gin",
  "latest": "v1.12.0",
  "versions": [{"v": "v1.12.0", "time": "2026-02-28T10:00:00Z", "direct": 35, "total": 60, "depth": 3, "same_as_previous": false}],
  "used_by": [["github.com/foo/bar", "v2.3.0"]]
}
```

- `versions`: every crawled stable version, sorted by semver descending. `same_as_previous` = `diff` has no added/removed/upgraded/downgraded (page gets `noindex, follow`).
- `latest`: highest stable semver crawled.
- `used_by`: crawled root modules whose **latest** version selects this module; `[rootModule, rootLatestVersion]`, sorted by module.
- Written for every root module (seed). Not written for deps-only modules.

## Advisories `/v1/advisories.json`

```json
{
  "schema": 1, "license": "CC-BY-4.0", "attribution": "…",
  "fetched": "2026-12-21T03:12:00Z",
  "advisories": {
    "GO-2026-5014": {"aliases": ["CVE-2026-39828", "GHSA-45gg-vh54-h5m9"], "summary": "…", "published": "2026-05-02T00:00:00Z", "modules": {"golang.org/x/crypto": [["v0.0.0", "v0.52.0"]]}}
  }
}
```

- Deduped: one entry per alias group, id preference `GO-` (smallest), else smallest id; withdrawn dropped.
- `modules`: affected module ⇒ list of `[introduced, fixed]` semver ranges, `v`-prefixed; `fixed` = `""` when unfixed. Covers every module appearing as a node in any crawled graph.

## Retractions `/v1/retractions.json`

```json
{"schema": 1, "license": "CC-BY-4.0", "attribution": "…", "modules": {"example.com/m": [["v1.0.0", "v1.0.5", "rationale text"]]}}
```

- From the `retract` directives of the latest go.mod (`@latest`) of every module appearing as a node. Single version ⇒ `low == high`. Modules without retractions omitted.

## Feed `/v1/feed.json`

```json
{"schema": 1, "license": "CC-BY-4.0", "attribution": "…", "generated": "2026-12-21T03:30:00Z", "releases": [{"module": "github.com/gin-gonic/gin", "version": "v1.12.0", "time": "2026-02-28T10:00:00Z", "total": 60}]}
```

- Last 1,000 crawled releases by `time` descending.

## Crawl stats `/v1/stats/crawl-<YYYY>-W<ww>.json`

Seeds, new versions, MVS duration p50/p95 (ms), proxy fetches, raw-cache hit ratio, advisories raw vs deduped, bytes uploaded, files skipped (same hash), errors, duration. Field names: snake_case, free-form v1.

## Sitemaps

- Standard sitemaps protocol, URLs on `https://go-mod-graph.samber.dev`.
- `hubs-<n>.xml`: `/m/<module>/` for every root, `<lastmod>` = time of latest version; ≤ 50,000 URLs per file.
- `versions-<YYYY>-W<ww>.xml`: version pages released (by `time`) in that ISO week, excluding `same_as_previous`; `<lastmod>` = release time; split `-2`, `-3` past 50,000.
- `recent.xml`: versions released in the last 7 days.
- `index.xml`: sitemap index of all of the above, `<lastmod>` = newest entry of each file.
