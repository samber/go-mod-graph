# Spec: static SEO pages for top Go modules

Goal: indexable static pages (one per top Go module) showing its dependency graph, so Google ranks go-mod-graph.samber.dev for "<module> dependencies", "<a> vs <b>", etc. Today the site is a client-rendered SPA with one URL in the sitemap.

## Components

| Dir | Owner branch | What |
|---|---|---|
| `crawler/` | `feat/crawler` | Go CLI. Weekly. Fetches go.mod/.info from proxy.golang.org, runs MVS, queries OSV, writes `data/`. Append-only. |
| `data/` | written by crawler, committed to `main` by weekly CI | Immutable accumulated dataset. |
| `site/` | `feat/seo-site` | Astro SSG. Reads `data/` at build time, emits static HTML. Zero client JS. |
| `.github/workflows/`, `wrangler.jsonc`, root `.gitignore`, root `CLAUDE.md` | `ci/weekly-crawl` | Weekly crawl + build + deploy to Cloudflare (Workers static assets). |
| `app/` | unchanged | Existing SPA, keeps owning `/` and `/?module=...`. |

## Data contract (`data/`) — the seam between all branches

```
data/seeds.txt                                   # root modules, one module path per line, ranked; '#' comments allowed
data/compare.txt                                 # comparison pairs, one per line: "<moduleA> <moduleB>"
data/<escaped-module>/@v/<escaped-version>/go.mod     # raw bytes from GOPROXY /@v/<ver>.mod. IMMUTABLE.
data/<escaped-module>/@v/<escaped-version>/info.json  # raw bytes from GOPROXY /@v/<ver>.info ({"Version","Time"}). IMMUTABLE.
data/<escaped-module>/@v/<escaped-version>/graph.json # MVS result. ONLY for root modules (seeds). IMMUTABLE.
data/<escaped-module>/@osv.json                  # OSV vulns for this module. MUTABLE, rewritten each crawl.
```

- `<escaped-module>` / `<escaped-version>`: `golang.org/x/mod/module.EscapePath` / `EscapeVersion` (uppercase → `!` + lowercase). Required: macOS FS is case-insensitive. Path segments of the module become nested dirs (`data/github.com/gin-gonic/gin/@v/v1.10.0/`).
- `@v` and `@osv.json` mirror GOPROXY layout; `@` never appears in module paths, so module subdirs (`.../bar/v2/`) never collide with version dirs.
- Immutability rule: crawler NEVER rewrites an existing `go.mod`, `info.json` or `graph.json`. Existing file = done. Writes are atomic (temp file + rename) so an interrupted run never leaves partial files.
- Dependencies of roots get `go.mod` + `info.json` only (needed for MVS / dates). No `graph.json`, no pages.

### Root versions crawled

- All versions from GOPROXY `/@v/list` for each seed, **stable releases only** (no pre-release, no pseudo-version). `+incompatible` allowed.
- If `/@v/list` is empty, use `/@latest` only if it is a stable release, else skip the module with a log line.

### `graph.json` (compact, no whitespace)

```json
{"v":1,"go":"1.21","nodes":[["github.com/gin-gonic/gin","v1.10.0"],["golang.org/x/net","v0.25.0"]],"edges":[[0,1]],"errors":[["example.com/gone","v1.0.0","404"]]}
```

- `v`: schema version (int). Bump only on breaking change.
- `go`: `go` directive of the root go.mod ("" if absent).
- `nodes[0]` is always the root. Each node = `[path, selectedVersion]`; one node per module path (MVS selection).
- `edges`: `[from, to]` node indexes. Edge exists when the selected version of `from` requires module `to` (at any version). Sorted, deduplicated.
- `errors`: modules whose go.mod could not be fetched (`[path, version, reason]`). Omit key when empty.
- MVS = Go's unpruned algorithm: walk every reachable `(path, version)` requirement from the root, selected version per path = max (by `golang.org/x/mod/semver.Compare`). Root's own version is fixed. `replace`/`exclude` of non-root modules ignored (Go ignores them too); root's `replace`/`exclude` directives: ignored in v1 (document it). Graph pruning (go ≥1.17) NOT applied in v1: result may be a superset of `go list -m all`. Document this in crawler/CLAUDE.md.
- Depth, counts, etc. are NOT stored: site computes them from nodes/edges.

### `@osv.json` (compact)

```json
{"fetched":"2026-12-21T00:00:00Z","vulns":{"GO-2024-1234":{"summary":"...","aliases":["CVE-2024-0001"],"fixed":"v1.9.1"}},"versions":{"v1.9.0":["GO-2024-1234"]}}
```

- Written for every module that appears as a node in any `graph.json`, covering the versions that appear (root versions + selected dep versions).
- Source: `https://api.osv.dev/v1/querybatch` (ecosystem `Go`), details from `https://api.osv.dev/v1/vulns/<id>`. `fixed` = first `fixed` event for that module, "" if none.
- Module with zero vulns: still write file with empty maps (so "no known vulns" ≠ "not checked").

### Seeds (test phase)

```
github.com/samber/lo
github.com/gin-gonic/gin
github.com/labstack/echo/v4
github.com/go-chi/chi/v5
github.com/spf13/cobra
github.com/spf13/viper
github.com/stretchr/testify
gorm.io/gorm
go.uber.org/zap
github.com/sirupsen/logrus
```

compare.txt (test phase):
```
github.com/gin-gonic/gin github.com/labstack/echo/v4
github.com/gin-gonic/gin github.com/go-chi/chi/v5
github.com/labstack/echo/v4 github.com/go-chi/chi/v5
go.uber.org/zap github.com/sirupsen/logrus
github.com/spf13/cobra github.com/spf13/viper
```

Later, seeds come from deps.dev BigQuery (`bigquery-public-data.deps_dev_v1.DependentsLatest`, Go system, ranked by dependent count). Query kept in `crawler/scripts/top-seeds.sql`, run manually, never in CI.

## Commands (fixed — CI depends on them)

- Crawl: `cd crawler && go run . -data ../data` (flags: `-data` dir, `-seeds` default `<data>/seeds.txt`, `-proxy` default `https://proxy.golang.org`, `-concurrency` default 8, `-max-new-graphs` default 0 = unlimited, `-skip-osv`). Exit non-zero on fatal error; per-module fetch errors are logged + recorded, not fatal.
- Site build: `cd site && npm ci && DATA_DIR=../data npm run build` → output `site/dist/`. `DATA_DIR` default `../data`.
- Deploy assembly: `rm -rf public && mkdir public && cp -R app/dist/. public/ && cp -R site/dist/. public/` then `npx wrangler deploy`. Site output overwrites app output on conflict (only `sitemap.xml`). **Site MUST NOT emit `/index.html`** (SPA owns `/`).

## Pages (site)

All URLs trailing slash, real module path (not escaped) in URL.

1. `/m/<module>/` — latest stable crawled version. Title: `<module> dependencies (<ver>): N direct, M total | Go Module Graph`. Content:
   - Summary stats: direct deps, total (transitive) deps, max depth, go directive, release date (info.json Time), known vulns in module + in deps.
   - Static SVG dependency graph rendered at build time (layout with `@dagrejs/dagre`, same lib as app). Large graphs: cap rendered nodes (e.g. depth ≤ 2) and say so.
   - Direct deps list + full transitive list (links to `/m/<dep>/` only when dep is a root with a page; else link to pkg.go.dev).
   - Vulnerabilities table (module + deps at selected versions) from `@osv.json`.
   - Version history table: every crawled version with date, direct count, total count, vuln count. Small inline SVG chart of total deps over versions.
   - "Used by" among crawled roots (cross-links).
   - CTA "Open interactive graph" → `/?<param>=<module>` (check `app/src/App.tsx` for the param name).
   - Badge embed snippet (Markdown + HTML) for README.
2. `/top/` — ranked table of all roots (seeds order) with stats. Hub page linked from every page.
3. `/compare/<a-slug>-vs-<b-slug>/` — from compare.txt. Side-by-side stats, shared deps, unique deps, vulns. Slug = last meaningful path segments, lowercased, `/` → `-`, drop major suffix only if unambiguous; must be stable and unique — define + test the slug function.
4. `/badge/<module>.svg` — shields-style SVG "deps | <total>" for latest version. No JS, no external fonts.
5. `/404.html`, `/sitemap.xml` (all pages + `/`), JSON-LD `SoftwareSourceCode` on module pages, `<link rel=canonical>`, OG/Twitter meta, meta description per page.

Constraints: zero client JS on SEO pages (analytics tags copied from `app/index.html` allowed). Lighthouse SEO + perf ≥ 90. Total output files ≤ 5,000 (Cloudflare free limit is 20,000; no per-version pages). Reuse app look (colors/logo) roughly; no design overreach.

## Hosting

Cloudflare Workers static assets (`wrangler.jsonc`, `assets.directory: ./public`, `not_found_handling: "404-page"`). Build happens in GitHub Actions; wrangler only uploads. Secrets: `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_ACCOUNT_ID`.

## Weekly CI

- Cron weekly (Mon 03:00 UTC) + `workflow_dispatch`: run crawler → commit `data/` changes to `main` as bot (`chore(data): weekly crawl YYYY-MM-DD`) → build app + site → assemble → deploy.
- On push to `main`: build + deploy (no crawl).
- On PR: build + tests only, no deploy.
