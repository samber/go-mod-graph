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
| `/v1/modules/<esc-module>/@v/<esc-version>.mod` | Immutable, raw go.mod |
| `/v1/modules/<esc-module>/@v/<esc-version>.info` | Immutable, raw proxy `.info` |
| `/v1/modules/<esc-module>/@index.json` | Rewritten when module changes |
| `/v1/modules.json` | Catalog of every known module, rewritten each run |
| `/v1/compare.json` | Curated comparison pairs, rewritten when `compare.txt` or the catalog changes |
| `/v1/advisories.json` | Weekly |
| `/v1/retractions.json` | Weekly |
| `/v1/feed.json` | Weekly |
| `/v1/stats/crawl-<YYYY>-W<ww>.json` | Written once per run |
| `/v1/sitemaps/index.xml`, `/v1/sitemaps/hubs-<n>.xml`, `/v1/sitemaps/versions-<YYYY>-W<ww>[-<k>].xml`, `/v1/sitemaps/recent[-<k>].xml` | Weekly (`versions-*` frozen once their week is over) |

## Raw proxy files (`.mod`, `.info`)

- The crawler caches the files it downloads from the Go module proxy next to the graph file of the same version, in the same S3-compatible bucket. They are public through the data API.
- Bytes are identical to the proxy's, and never overwritten. Not part of the JSON conventions above: stored uncompressed (no `Content-Encoding`, no `sha256` metadata, no envelope).
- Content types: `.mod` = `text/plain; charset=utf-8`, `.info` = `application/json`.
- The cache also covers versions that are only dependencies and have no `.json` graph file: such a folder holds only the `.mod`, and sometimes the `.info` (`.info` is fetched only for versions the walk computes). A `.json` file never exists without its `.mod`.
- The crawler reads this tree through the data API itself (`CRAWLER_API_URL`, optional, default production `https://api.go-mod-graph.samber.dev/v1/`), and writes through the S3 API. A 404 means absent, and for a raw file it means "fetch from the proxy and put again" (same bytes).
- Cloudflare cache rule of the data API host:
  - `/@v/*` (`.json`, `.mod`, `.info`): cache status 200 only, edge TTL 1 year. Status 404: at most 60 s, never longer. Otherwise a 404 read just before a write would stick for a year.
  - Every other file: edge TTL 5 minutes.

## Input and output

- INPUT `crawler/seeds.txt` (in git): the walk's starting set. It is never published.
- OUTPUT `/v1/modules.json`: what the crawler actually computed or discovered. The website reads only the output (this catalog plus per-module and per-version files), never `seeds.txt`.
- The crawler reads the catalog back as its previous state. It does not need it to know the seeds (they always come from `seeds.txt`), so the catalog is rebuildable.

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
- `nodes`: `[path, selectedVersion, depth]`; `nodes[0]` is the root (depth 0); others sorted by path. `depth` = shortest edge distance from root over `edges`. A node no edge path reaches (its only requirer lost the version selection, so it is in the build list but disconnected) gets depth = deepest reachable depth + 1.
- `edges`: `[from, to]` node indexes; edge when the selected version of `from` requires module `to`; sorted, deduplicated.
- `stats.direct` = out-degree of root; `stats.total` = `len(nodes) - 1`; `stats.depth` = max node depth.
- `diff`: vs the previous stable release of the same module **by publish time**, same major version. `previous` = `null` and empty arrays when none. Arrays sorted by path. Comparison on selected versions (`nodes`), root excluded.
- `layout`: deterministic layered layout. Rank = `depth`, only nodes with `depth <= max_depth` (`max_depth` = 2), and at most 40 nodes per rank (alphabetical, rest dropped) ⇒ `truncated` = true when anything is dropped. `nodes`: `[nodeIndex, x, y]` (top-left corner, integers). `edges`: `[from, to, [x1, y1, x2, y2, …]]` polyline points, integers. Edges only between laid-out nodes.
- `errors`: deps whose go.mod could not be fetched permanently (404/410/malformed); key omitted when empty.

### Layout geometry (informative)

The `layout` header carries `width`, `height`, `node_width`, `node_height` and `max_depth`: readers use those, never hard-coded values. The gap and rank pitch are fixed in v1 and listed here for reference only.

- Node box: `node_width` 220 x `node_height` 28 (SVG user units). Gap between boxes of one rank: 20. Distance between the tops of two ranks: 80 (a 52-unit corridor for edges).
- Rank `r` is at `y = r * 80`. A rank of `k` nodes is `k*220 + (k-1)*20` wide and centered: `x0 = (width - rankWidth) / 2` (integer division), then `+240` per node.
- `width` = widest rank (at least 220, the root alone). `height` = `last non-empty rank * 80 + 28`. The SVG viewBox is `0 0 width height`.
- Edge polylines: down edge (target in a lower rank) = bottom center of `from` to top center of `to` (4 numbers). Back edge (target in a higher rank) = top center of `from` to bottom center of `to`. Same-rank edge = arch through the corridor above: up 24 from `from`'s top center, across, down into `to`'s top center (8 numbers).
- Every coordinate is a non-negative integer inside `0..width` x `0..height`.

## Module index `/v1/modules/<esc-module>/@index.json`

```json
{
  "schema": 1, "license": "CC-BY-4.0", "attribution": "…",
  "module": "github.com/gin-gonic/gin",
  "latest": "v1.12.0",
  "versions": [{"v": "v1.12.0", "time": "2026-02-28T10:00:00Z", "direct": 35, "total": 60, "depth": 3, "same_as_previous": false}],
  "used_by": [["github.com/foo/bar", "v2.3.0"]],
  "used_by_count": 1
}
```

- `versions`: every crawled stable version, sorted by semver descending. `same_as_previous` = `diff.previous` is not `null` and `diff` has no added/removed/upgraded/downgraded (page gets `noindex, follow`). A first release (no previous) is always `false`: it stays indexable.
- `latest`: highest stable semver crawled.
- `used_by`: computed modules whose **latest** version selects this module; `[module, itsLatestVersion]`, sorted by module, capped at the first 1,000 entries. `used_by_count` = the real number of users (may exceed the list).
- Written for every computed module, seed or dependency (same pages for both). Not written for modules known but not computed.

## Catalog `/v1/modules.json`

```json
{
  "schema": 1, "license": "CC-BY-4.0", "attribution": "…",
  "generated": "2026-12-21T03:30:00Z",
  "modules": [["github.com/gin-gonic/gin", "v1.12.0", 62, true, 0, "2026-12-21T03:12:00Z"]]
}
```

- Row = `[module, latest, version_count, seed, depth, last_crawled]`, types `[string, string, int, bool, int, string]`, sorted by module. Arrays keep the file compact at a million rows.
- Policy: every module that appears as a node of any computed graph is itself computed, with all its stable versions, exactly like a seed. The crawler walks breadth-first to a fixed point.
- `depth` = minimum distance from a seed, where module X is at distance 1 from M when X appears as a node in a computed graph of M (transitive, any version). Seeds are 0. Exact after a from-scratch run; later incremental runs lower a depth when a new graph shows a shorter path but do not re-walk old versions.
- `seed`: informative (the module started the walk). `seeds.txt` is the input and is never published.
- `latest` = highest stable version computed, `version_count` = number of computed versions. A module discovered but not computed (stopped by a crawl cap, absent from the proxy, or without stable version) has `latest` `""` and `version_count` 0.
- `last_crawled`: time of the last run that listed the module on the proxy, `""` if never.
- Coverage: `advisories.json` and `retractions.json` cover every catalog module.

## Compare pairs `/v1/compare.json`

```json
{"schema": 1, "license": "CC-BY-4.0", "attribution": "…", "pairs": [["github.com/gin-gonic/gin", "github.com/labstack/echo/v4"]]}
```

- Built from the curated `crawler/compare.txt`. Each pair is ordered A < B, pairs are sorted and deduplicated. A pair whose two modules are not both computed is dropped (logged by the crawler).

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
- `modules`: affected module ⇒ list of `[introduced, fixed]` semver ranges, `v`-prefixed; `fixed` = `""` when unfixed. A range closed by OSV `last_affected` (an inclusive bound this schema cannot express) is also unfixed (`""`): readers over-report rather than miss. Covers every catalog module, for every version of it (ranges, not versions, are listed); modules with no advisory are absent.

## Retractions `/v1/retractions.json`

```json
{"schema": 1, "license": "CC-BY-4.0", "attribution": "…", "modules": {"example.com/m": [["v1.0.0", "v1.0.5", "rationale text"]]}}
```

- From the `retract` directives of the latest go.mod (`@latest`) of every catalog module. Single version ⇒ `low == high`. Modules without retractions omitted.

## Feed `/v1/feed.json`

```json
{"schema": 1, "license": "CC-BY-4.0", "attribution": "…", "generated": "2026-12-21T03:30:00Z", "releases": [{"module": "github.com/gin-gonic/gin", "version": "v1.12.0", "time": "2026-02-28T10:00:00Z", "total": 60}]}
```

- Last 1,000 crawled releases by `time` descending.

## Crawl stats `/v1/stats/crawl-<YYYY>-W<ww>.json`

Seeds, modules (total, computed, deferred by a cap, per depth), cap hit, new versions, MVS duration p50/p95 (ms), proxy fetches, raw-cache hit ratio, advisories raw vs deduped, bytes uploaded, files skipped (same hash), errors, duration. Field names: snake_case, free-form v1.

## Sitemaps

- Standard sitemaps protocol, URLs on `https://go-mod-graph.samber.dev`.
- `hubs-<n>.xml`: `/m/<module>/` for every computed module, `<lastmod>` = time of latest version; ≤ 50,000 URLs per file.
- `versions-<YYYY>-W<ww>.xml`: version pages released (by `time`) in that ISO week, excluding `same_as_previous`; `<lastmod>` = release time; split `-2`, `-3` past 50,000.
- `recent.xml`: versions released in the last 90 days (release time `>= generation time - 90 days`), newest first, excluding `same_as_previous`. Past 50,000 URLs it splits like the weekly files: the first file keeps the name `recent.xml`, the rest are `recent-2.xml`, `recent-3.xml`, … (newest first). `recent.xml` always exists, possibly empty.
- `index.xml`: sitemap index of all of the above, `<lastmod>` = newest entry of each file.
