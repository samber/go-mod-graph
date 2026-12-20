# Spec: programmatic SEO pages for Go modules (SSR)

Goal: rank go-mod-graph.samber.dev for "<module> dependencies", "<module> <version> dependencies", "<a> vs <b>" across ~10M module@version pages, < €10/month, small git repo.

## 0. Decisions

- Metrics include aggregate human + AI-referral counters, in public code.
- `/proxy`: upstream stays open (no allowlist), hardened by a static CORS origin + request/response shape (§5).
- Metrics: `/metrics` with basic auth, scraped by Clever Cloud.
- Regions: Clever Cloud app in EU. Bucket in US: acceptable, Cloudflare caches `api.` reads; full cold miss adds one transatlantic hop (~80–100 ms).
- Launch with 10 seeds (`seeds.txt`), grow after Search Console shows indexation.
- The website shows seeds AND their dependencies, with the same pages. One uniform policy: every module that appears as a node in any computed graph is itself computed (all its stable versions), breadth-first to a fixed point. Safety caps (`-max-depth`, `-max-modules`, `-max-new-versions`) are set explicitly by CI, never defaulted.
- Two files, two roles: INPUT `crawler/seeds.txt` (in git, the walk's starting set, never published); OUTPUT `v1/modules.json` (catalog of what the crawler actually computed or discovered, the only module list the website reads).

- The bucket name is not published: set via the CI secret / env `S3_BUCKET` and the Cloudflare rewrite rule. One bucket holds the data API and the raw go.mod/.info cache.

## 1. Architecture

```
Googlebot / users
   │
   ▼
Cloudflare (Free plan: cache, Tiered Cache, rules, purge by tag)
   ├── go-mod-graph.samber.dev ──► Go app `server/` (Clever Cloud, 512 MB)
   │                                 ├─ /            SPA (app/dist embedded, current UX)
   │                                 ├─ /proxy       existing GOPROXY CORS proxy
   │                                 └─ /m/ … SSR    indexable pages
   │                                      │ data reads: HTTPS via Cloudflare only
   │                                      ▼
   └── go-mod-graph-api.samber.dev ──► public bucket `<bucket>` (/v1/…)

Weekly GitHub Action: crawler ──► writes to S3-compatible object storage directly (`<bucket>`, PutObject only)
                              ◄── reads through `api.` (CDN), never through the storage API
                              └─► reload server ──► purge tags `latest` + `lists`
```

- Today `go-mod-graph.samber.dev` = SPA on Vercel, proxy = separate Clever Cloud app. Target: **one Go app** (`proxy/` renamed `server/`) serving SPA + proxy + SSR pages. Vercel retired after DNS cutover.
- SPA built by Vite, embedded with `go:embed` at build time. `/` UX unchanged.
- Server never talks to the object storage: no storage key on Clever Cloud. Reads go `server ⇒ Cloudflare (api.) ⇒ bucket`. Only the CI job holds the storage write key (uploads). The crawler writes through the S3 API and reads everything back (catalog, indexes, version files, raw cache) through the public data API: traffic between the CDN and the storage is free, storage API requests are not. Local `-out` runs read and write the local tree.
- No HTML in storage, no static site build.
- Git holds code + `seeds.txt` + `compare.txt` only.

## 2. Hosts and URLs

### `go-mod-graph.samber.dev` (SSR, indexed)

| URL                                                                                                          | Content                                                                                                                                                                       | Changes when                                      |
| ------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------- |
| `/`                                                                                                          | Existing interactive SPA (`/?mod=…&version=…`), unchanged UX. `<link rel="canonical" href="/">` for every query variant; once module loaded, SPA shows link to its `/m/` page | App deploy                                        |
| `/proxy`, `/health`                                                                                          | Existing CORS proxy for SPA (moved into same app)                                                                                                                             | Deploy                                            |
| `/m/<module>/`                                                                                               | Hub: latest version graph, version history table + deps-over-time chart, used-by, compare links, badge snippet, advisories, retractions                                       | Module release, weekly advisories, template       |
| `/m/<module>/@<version>/`                                                                                    | Version page: graph (SVG), deps table, stats, diff vs previous release, advisories of selected deps, retraction notice, "newer version" notice                                | Weekly advisories/retractions, template           |
| `/compare/<a>-vs-<b>/`                                                                                       | Side-by-side (curated pairs from `compare.txt`)                                                                                                                               | Release of either, template                       |
| `/top/`                                                                                                      | Ranked hub of seeds                                                                                                                                                           | Weekly, template                                  |
| `/feed/`                                                                                                     | Last 500 releases                                                                                                                                                             | Weekly, template                                  |
| `/feed/<YYYY-Www>/`                                                                                          | Releases of one ISO week                                                                                                                                                      | Template only (closed weeks)                      |
| `/feed.xml`                                                                                                  | Atom, last 1,000 releases                                                                                                                                                     | Weekly                                            |
| `/badge/<module>.svg`                                                                                        | `deps: N` badge                                                                                                                                                               | Module release                                    |
| `/sitemaps/index.xml`, `/sitemaps/hubs-<n>.xml`, `/sitemaps/versions-<YYYY-Www>.xml`, `/sitemaps/recent.xml` | Sitemaps (streamed from `<bucket>`, see §4)                                                                                                                                   | Weekly (index, hubs, recent); weekly files frozen |
| `/robots.txt`, `/404`                                                                                        | —                                                                                                                                                                             | Template                                          |
| `/assets/*`                                                                                                  | Hashed CSS + SPA bundle                                                                                                                                                       | Deploy (new hash)                                 |

- Module path in URL = exact Go module path (case-sensitive), not escaped.
- All HTML complete server-side. No content loaded by client JS (SPA at `/` excepted).

### `go-mod-graph-api.samber.dev` (public data, never indexed)

| URL                                              | Content                                                                                  | Changes when                |
| ------------------------------------------------ | ---------------------------------------------------------------------------------------- | --------------------------- |
| `/v1/modules/<esc-module>/@v/<esc-version>.json` | Fat per-version JSON (§3)                                                                | Never (new schema ⇒ `/v2/`) |
| `/v1/modules/<esc-module>/@v/<esc-version>.mod`  | Raw go.mod, bytes of proxy.golang.org (`text/plain`)                                     | Never                       |
| `/v1/modules/<esc-module>/@v/<esc-version>.info` | Raw proxy `.info` (`application/json`)                                                   | Never                       |
| `/v1/modules/<esc-module>/index.json`            | Versions list + summary rows + latest                                                    | Module release              |
| `/v1/modules.json`                               | Catalog: every known module `[module, latest, version_count, seed, depth, last_crawled]` | Weekly                      |
| `/v1/compare.json`                               | Curated comparison pairs (both modules computed)                                         | Weekly                      |
| `/v1/advisories.json`                            | Global OSV advisories, deduped by alias                                                  | Weekly                      |
| `/v1/retractions.json`                           | Global retracted versions per module                                                     | Weekly                      |
| `/v1/feed.json`                                  | Last 1,000 releases                                                                      | Weekly                      |
| `/v1/sitemaps/*.xml`                             | Prebuilt sitemap files                                                                   | Weekly                      |
| `/v1/LICENSE`                                    | Attribution + licenses                                                                   | Rarely                      |

- `<esc-*>` = `golang.org/x/mod/module` `EscapePath` / `EscapeVersion` (uppercase → `!`+lower).
- Every JSON has `{"schema":1,"license":"CC-BY-4.0","attribution":"go-mod-graph.samber.dev; advisories: OSV.dev, Go vulndb, GitHub Advisory Database",…}`.
- CORS `Access-Control-Allow-Origin: *`.

### Raw go.mod / .info cache

- `go.mod` + `.info` of every fetched version, public and immutable, stored uncompressed next to the `.json` of the same version (dependency-only versions have no `.json`). Same bucket, same `api.` host. Disposable: proxy.golang.org is source of truth.
- Never changed: a re-upload carries identical bytes (after a cached CDN 404, the crawler fetches the file from the proxy and puts it again).

## 3. Data files

### Per-version JSON (one read per page)

- `module`, `version`, `time`, `go`.
- `requires`: `[[path, version, indirect]]` from root go.mod.
- `nodes`: `[[path, selectedVersion]]`, `nodes[0]` = root. `edges`: `[[i, j]]`.
- `layout`: precomputed SVG coordinates per node + viewBox (computed once at crawl, never per request). Large graphs: layout capped at depth ≤ 2, flag `layout_truncated`.
- `stats`: `direct`, `total`, `depth`.
- `diff`: vs previous release **by publish time** within same major (`added`, `removed`, `upgraded`). Time order keeps file immutable when backport ships later.
- `errors`: deps whose go.mod could not be fetched.
- MVS: unpruned Go MVS (as in current crawler). Document limits.

### Catalog and compare pairs

- `modules.json`: `[module, latest, version_count, seed, depth, last_crawled]` for every module the crawler knows (computed or discovered). `depth` = min distance from a seed over "appears in a graph of". The website reads only this output, never `seeds.txt`. Modules beyond a crawl cap appear with `version_count` 0.
- `compare.json`: pairs from `compare.txt` whose two modules are both computed.
- `index.json` of any computed module: `used_by` = computed modules whose latest version selects it (first 1,000 + `used_by_count`).

### Global in-memory files (server loads at boot + on weekly reload)

- `advisories.json`: `{id: {aliases, summary, affected: {module: [[introduced, fixed]]}}}`. Deduped GO-/GHSA- pairs, withdrawn dropped. Few MB.
- `retractions.json`: `{module: [[low, high, rationale]]}` from latest go.mod of each module. Small.
- Server computes advisories/retractions for any page at render time: O(nodes) in-memory lookups. No extra I/O.

### Size and cost

- ~2–4 KB per version raw, gzip ~1 KB. 10M versions ≈ 10–20 GB of object storage ≈ $0.07–0.14/month (~$0.007/GB-month assumed).
- Store files gzip-encoded (`Content-Encoding: gzip`), `Content-Type: application/json`.
- Bucket lifecycle: keep only last file version (overwrites must not double storage).

## 4. Indexable page design (`/m/…`, `/compare/…`, `/top/`, `/feed/`)

SPA renders ReactFlow canvas from client-side fetches: search engines see empty `<div id="root">`. SEO pages follow opposite rules:

1. **Text first.** Answer to query in first screen as plain text: "`github.com/gin-gonic/gin` v1.12.0 has 35 direct and 60 total dependencies, max depth 3, Go 1.21. Released 2026-02-28."
2. **One `<h1>`** = module + version. `<h2>` per section: Direct dependencies, All dependencies, Changes since vX, Advisories, Versions, Used by, Compare.
3. **Tables, not widgets.** Dependencies as `<table>` (module link, selected version, direct/indirect, depth, advisories). Crawlable text and links.
4. **Inline SVG graph** (server-rendered from precomputed layout): labels are `<text>`, crawler-readable; capped size; `<title>`/`aria-label` summary. Link "Open interactive graph" ⇒ `/?mod=…&version=…`.
5. **Unique content per page**: diff vs previous release, version history chart (inline SVG), used-by, retraction and advisory notes. No boilerplate-only pages.
6. **Links everywhere**: breadcrumbs (home › module › version), deps link to their hub when exists, prev/next release, related comparisons. No orphan page.
7. **No client JS except the theme toggle script** (one small same-origin file, `defer`, no inline script) on these pages, no web fonts, one hashed CSS file (< 10 KB), HTML < 100 KB (uncompressed; Cloudflare compresses it). LCP = text.
8. **Head**: unique `<title>` and meta description from data, self-canonical, JSON-LD (`SoftwareSourceCode`, `BreadcrumbList`), Open Graph.
9. **Real status codes**: 200 / 301 / 404 / 503, never 200 "not found" page.

## 5. Go app (`server/`)

- Go, `html/template`, one Clever Cloud app replacing current proxy app. Routes in §2. Existing `/proxy` and `/health` handlers kept as-is.
- `/proxy` hardening (must ship before DNS cutover). Upstream stays open: any public mirror allowed (dependencies can live on other GOPROXY mirrors), no allowlist. Risk reduced by shape, not host:
  1. **CORS**: every response carries the same static `Access-Control-Allow-Origin`: the first entry of `TRUSTED_ORIGINS` (default `https://go-mod-graph.samber.dev`). Never echoed from the request, no `Vary: Origin`, preflight answers identically, so Cloudflare (Free ignores `Vary: Origin`) can cache `/proxy` safely. Browsers on other origins are blocked (not `curl`; items 2–6 do). After cutover the SPA is same-origin and needs no CORS; local dev uses `TRUSTED_ORIGINS=http://localhost:5173`. Replaces today's `ALLOWED_ORIGINS` default `*`.
  2. **Methods**: `GET`, `HEAD`, `OPTIONS` only (today also forwards `POST` and any method).
  3. **Path shape**: only GOPROXY protocol paths: `/<escaped-module>/@v/list`, `/@v/<escaped-version>.info|.mod|.zip`, `/<escaped-module>/@latest`. Anything else ⇒ 400. No query string forwarded.
  4. **Upstream URL**: `https` only, no credentials in URL, no IP-literal host. Dialer resolves host, refuses private, loopback, link-local, multicast, cloud-metadata ranges (SSRF). Redirects re-checked with same rule, max 3.
  5. **Response forced safe**: `Content-Type` set from path (`text/plain; charset=utf-8` for list/mod, `application/json` for info/latest, `application/zip` for zip), never copied from upstream. Plus `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox; default-src 'none'`, `Content-Disposition: attachment` on `.zip`. Phishing page fetched through proxy cannot render under our domain.
  6. **Limits**: body cap 10 MB for list/info/mod; `.zip` `HEAD` only (SPA reads `Content-Length` for module weight) or GET capped 500 MB (Go's own module zip limit); timeouts 10 s connect / 30 s total.
  7. **Cache**: Cloudflare caches `/proxy` with query in cache key: `.info`/`.mod`/`.zip` 1 year (immutable per GOPROXY protocol), `list`/`@latest` 10 min. Most SPA traffic never reaches origin.
  8. **Rate limit**: Cloudflare rate-limiting rule (Free plan: 1 rule per zone, shared with `api.`): per IP on `/proxy` + `api.` host.
  9. **Metrics**: `proxy_requests_total{upstream_host_class (default|other), status}`, rejections by reason (`method`, `path`, `ssrf`, `size`).
- Memory budget (512 MB, `GOMEMLIMIT=400MiB`):
  - advisories + retractions + seeds/compare index: < 30 MB.
  - LRU of per-version JSON: 100 MB.
  - LRU of module `index.json`: 50 MB.
- Data fetch: HTTP GET `https://go-mod-graph-api.samber.dev/v1/...` only (Cloudflare cache first; the bucket only on miss). No storage SDK, no storage credentials in app. Timeout 5 s, 1 retry. Data missing ⇒ 404 page. Fetch error ⇒ 503 + `Retry-After` (never cache errors).
- Sitemaps / feed.xml: streamed from `/v1/sitemaps/` (no 10M-entry index in RAM).
- Measured: 0.49 ms render on 1 Apple M3 core ⇒ ~700–1,000 pages/s per cheap vCPU. Expected origin load (cache misses, mostly Googlebot): 5–50 req/s.
- Deterministic output (no timestamps except data dates), so ETags stay stable.
- Response headers: `Cache-Control` and `Cache-Tag` per §7, `ETag`, `Link: <canonical>; rel=canonical` mirrors HTML tag.
- Weekly reload: `POST /internal/reload` with shared secret header; reloads global files, clears LRUs.
- Logs and metrics: see §11.

## 6. Redirects and rewrites

1. `/m/<module>` (no trailing slash) ⇒ 301 `/m/<module>/`. Same for version pages.
2. `/m/<module>/@latest/` ⇒ 301 `/m/<module>/` (stable target: hub).
3. No redirect from latest to version page. Hub answers 200.
4. Unknown module ⇒ 404 (not redirect to search).
5. No case folding: `/m/github.com/azure/x/` and `/m/github.com/Azure/x/` are different modules.
6. `api.` host: Cloudflare Transform Rule rewrites `/v1/…` to the bucket's public path (internal, no redirect).
7. `http` ⇒ `https` (Cloudflare "Always Use HTTPS").

## 7. Cache rules, purge by tag, shedding

### Main host

| Rule            | Match                                           | Edge TTL                                                          | Browser                       |
| --------------- | ----------------------------------------------- | ----------------------------------------------------------------- | ----------------------------- |
| Hashed assets   | `/assets/*`                                     | 1 year                                                            | `max-age=31536000, immutable` |
| Version pages   | `/m/*/@*/`                                      | 7 days + `stale-while-revalidate=604800`, `stale-if-error=604800` | `max-age=3600`                |
| Lists           | `/top/*`, `/feed/*`, `/feed.xml`, `/sitemaps/*` | 1 hour + `stale-while-revalidate=3600`, `stale-if-error=86400`    | `max-age=300`                 |
| Everything else | hubs, compare, badges, `/robots.txt`            | 30 days, purged by tag                                            | `max-age=300`                 |
| HTML 404        | unknown page                                    | none (browser only)                                               | `max-age=60`                  |

- Lists have a short edge TTL: they change with every crawl, so a missed purge heals within 1 hour. Closed feed weeks and weekly sitemaps use the same TTL (one rule, no frozen class).
- Cache key ignores query string, except on `/` (SPA reads it client-side, HTML identical anyway ⇒ ignore everywhere).
- Tiered Cache (Smart) on.

### Cache-Tag

Every server-rendered response carries `Cache-Tag: <comma-separated tags>`. Cloudflare reads the header and strips it before visitors see it. Tags are printable ASCII, no spaces, case-insensitive, 1 to 1024 bytes each. Tags are headers only: never in the HTML body (output stays deterministic). Redirects, 5xx and shed 503 carry no tag.

`<esc>` = `module.EscapePath(module)`, so `Azure` and `azure` stay distinct tags despite case-insensitivity. The `m:` tag is skipped when it would exceed 1024 bytes. `seed` comes from the `seed` flag of `modules.json`; every other module is `dependency`.

| Route                                  | `Cache-Tag`                                                                     |
| -------------------------------------- | ------------------------------------------------------------------------------- |
| `/m/<module>/` (hub)                   | `modules,hub,latest,<seed\|dependency>,m:<esc>`                                 |
| `/m/<module>/@<version>/`              | `modules,version,<seed\|dependency>,m:<esc>`, plus `latest` if it is the latest |
| `/badge/<module>.svg`                  | `modules,badge,latest,m:<esc>`                                                  |
| `/compare/<slug>/`                     | `lists,compare,latest`                                                          |
| `/top/`, `/top/<n>/`                   | `lists,top`                                                                     |
| `/feed/`, `/feed/<week>/`, `/feed.xml` | `lists,feed`                                                                    |
| `/sitemaps/*`                          | `lists,sitemap`                                                                 |
| `/robots.txt`                          | `lists`                                                                         |
| HTML 404                               | `notfound`                                                                      |

- A version page is tagged `latest` while it is the module's latest release: it gains the "A newer version is available" notice once a new release exists, so the weekly purge of `latest` refreshes it.
- Tag names live in constants in `server/internal/pages/tags.go`; a table-driven test pins every route class. Renaming a tag breaks the purge workflow.

### Purge workflow

1. Weekly job (after reload): purge tags `latest` and `lists` through the Cloudflare API (`POST /zones/<zone>/purge_cache` with `{"tags":["latest","lists"]}`, `curl` in CI).
2. Site deploy: purge the hostname `go-mod-graph.samber.dev` (`{"hosts":["go-mod-graph.samber.dev"]}`) once `/health` reports the new commit, or after 5 minutes at the latest, so a purge never refills the cache from the old instance.
3. Dependabot commits: no purge.
4. Manual purge workflow (`workflow_dispatch`): input a list of tags or a hostname. For one module: `m:<esc>`.
5. Never use "Purge Everything": it empties the whole zone, including the `api.` host and hashed assets.
6. No purge by URL list, no warm-up: Googlebot and users warm the cache, and the short list TTL bounds the cost of a cold edge.

### `api.` host

| Match                                                       | Edge TTL           | Browser                       |
| ----------------------------------------------------------- | ------------------ | ----------------------------- |
| `/v1/modules/*/@v/*` (`.json`, `.mod`, `.info`), status 200 | 1 year (immutable) | `max-age=31536000, immutable` |
| `/v1/modules/*/@v/*`, status 404                            | 60 s at most       | none                          |
| every other file                                            | 5 minutes          | `max-age=300`                 |

- A 404 must never stick for a year: the crawler may read a file just before it writes it.
- Cloudflare cache rule, no purge. The weekly job waits 5 minutes after the crawl before calling reload, so every edge copy of a global file has expired and the server reads the new data.
- Rate limiting rule (Free plan, 1 rule): `/proxy` only. Never on the data API host: the crawler reads it from one CI IP, thousands of requests per run.
- `robots.txt` on `api.`: `Disallow: /`. Plus `X-Robots-Tag: noindex` response header rule.

### Overload shedding

- A concurrency limiter wraps the SSR handlers only (`module_hub`, `module_version`, `compare`, `top`, `feed`, `feed_week`, `feed_xml`, `badge`, `sitemap`, `robots`). `/proxy`, `/health`, `/metrics`, the SPA, `/assets` and `/internal/reload` are never shed.
- `SSR_MAX_INFLIGHT` (default 64, > 0) requests are served at once. Above it: immediate 503, `Retry-After: 30`, `Cache-Control: no-store`, small HTML body, no `Cache-Tag`.
- Metrics: `ssr_shed_total{handler}`, `ssr_inflight`.

### Cloudflare checklist

- DNS: `go-mod-graph` CNAME to the Clever Cloud app domain, `go-mod-graph-api` CNAME (a first-level subdomain: the free Universal SSL certificate covers `*.samber.dev` only, not `*.go-mod-graph.samber.dev`) to the bucket's public host. Both proxied. SSL Full (strict); if the `api.` host answers 526, a Configuration Rule sets SSL Full for that host only.
- URL rewrite, `api.` host: `/v1/...` to the bucket's public path (`/file/<bucket>/v1/...` or the provider's equivalent).
- Cache rule, main host: eligible for cache except `/internal/*`, `/health`, `/metrics`; edge TTL "use cache-control header if present, bypass if not"; browser TTL respects origin. The server's `s-maxage` per route already encodes the TTLs (assets 1 year, versions 7 days, lists 1 hour, the rest 30 days).
- Cache rule, `api.` host: `/@v/*` (`.json`, `.mod`, `.info`) status 200 edge TTL 1 year, status 404 at most 60 s; other files 5 minutes. Ignore origin cache headers.
- API token scoped Zone > Cache Purge (`CF_API_TOKEN`), plus `CF_ZONE_ID`, as CI secrets.
- WAF custom rules: block `/metrics` (scraped inside Clever Cloud, never through the CDN); block `/internal/*` unless the method is `POST` (the weekly reload goes through the CDN, the server checks its bearer token); block every `api.` path outside `/v1/` (otherwise the host would serve any public bucket of the storage provider).
- Rate limiting rule on `/proxy` only: one rule on the Free plan, 100 requests per 10 s per IP, block 10 s. The data API host stays unlimited (the crawler reads it from one IP).
- WAF rules on the data API host test `raw.http.request.uri.path`: URL rewrites run before the WAF, so `http.request.uri.path` is already the bucket path (`/file/<bucket>/v1/...`).
- Tiered Cache (Smart), Always Use HTTPS, Crawler Hints on.
- Purge only by tag or hostname. Never "Purge Everything".

## 8. Indexing

- Sitemaps with accurate `<lastmod>` (release time for versions, last release for hubs). No `changefreq`/`priority`.
- Weekly version sitemaps (`versions-YYYY-Www.xml`, ≤ 50k URLs each, split `-2`, `-3` if needed) + `recent.xml` (last 90 days; split `recent-2.xml`, `recent-3.xml` past 50k URLs).
- `/feed.xml` (Atom) submitted in Search Console as sitemap.
- Cloudflare Crawler Hints on (IndexNow for Bing/Yandex).
- No `crawl-delay`. Crawl rate follows response time + zero 5xx.
- Internal links: home → `/feed/`, `/top/`; hub → all versions; version → prev/next release + hub; feed week ⇒ prev/next week.
- `noindex, follow` on version page when its dependency graph equals previous release's (decided from immutable `diff`).
- Canonical: every page self-canonical. Hub and latest version page distinct (hub has history/used-by/compare).
- JSON-LD `SoftwareSourceCode` on hub + version pages; `BreadcrumbList` everywhere.
- Hubs and version pages exist for every computed module, seed or dependency; sitemaps list them all (hubs: every computed module).
- Rollout: seeds top 1k ⇒ 100k ⇒ all; grow while Search Console indexation rate holds.

## 9. Weekly job (GitHub Actions, cron Mon 03:00 UTC + manual)

1. Walk from `seeds.txt` (depth 0), breadth-first to a fixed point: for each module (depth, then path order), proxy `@v/list` ⇒ stable versions missing from its `@index.json` (state: `v1/modules.json` + indexes, no time window). Every module found in a new graph joins the next level.
2. MVS for new versions only (go.mod via the raw cache next to the data, read through `api.`, else proxy). Compute layout, stats, diff. Upload per-version JSON (gzip). Caps (`-max-depth`, `-max-modules`, `-max-new-versions`) stop the walk farthest depth first: modules beyond are recorded in the catalog, not computed, and the crawl stats say so.
3. Rewrite `@index.json` of changed modules (every computed module, seed or dependency), `modules.json` (catalog), `compare.json`, `advisories.json`, `advisories.json`, `retractions.json`, `feed.json`, sitemaps. Upload only when bytes differ (compare the `sha256` of the copy read through `api.`).
4. Wait 5 minutes (edge TTL of the `api.` global files), then `POST /internal/reload` on server.
5. Purge tags `latest` and `lists` through the Cloudflare API (§7).
6. Job fails loudly on crawl/OSV/reload/purge errors, never deletes data.

- Seeds: `seeds.txt` in git (test: 10 modules). Later from deps.dev BigQuery (manual query, never in CI).

## 10. Public data policy (`api.`)

- License: derived graphs CC-BY 4.0, advisories keep upstream CC-BY 4.0 attribution. `/v1/LICENSE` + credits page on main host.
- Versioned paths `/v1/`; breaking change ⇒ `/v2/`, `/v1/` kept frozen.
- No bulk dump for now (copycat risk). Revisit once traffic established.

## 11. Metrics and observability

### Where traffic is visible

- **Origin (Go app)** sees only Cloudflare cache misses. Most long-tail crawler hits are misses, popular pages not ⇒ origin metrics undercount.
- **Edge totals** (all requests, incl. cache hits): Cloudflare AI Crawl Control (all plans) + Cloudflare analytics; Google Search Console Crawl stats. Weekly job pulls what Free plan API exposes into weekly report (verify GraphQL Analytics availability/retention on Free).
- Both layers use same crawler names and categories, so dashboards compare.

### Crawler classification (per request, at origin)

1. **Verified category from Cloudflare** (preferred, not spoofable): Request Header Transform Rule sets `X-CF-Bot-Category: cf.verified_bot_category` and `X-CF-Verified: cf.client.bot`. Values: `Search Engine Crawler`, `AI Crawler`, `AI Assistant`, `AI Search`, … (taxonomy changed 2026-07-01: new search crawlers now land in Search). ⚠️ Verify fields usable in Transform Rules on Free plan; else fall back to 2–3 only.
2. **User-Agent parsing** (crawler name + category), libraries to compare before picking (activity, stars, update cadence):
   - `github.com/monperrus/crawler-user-agents`: broad crawler pattern list (confirm Go package).
   - `ai-robots-txt/ai.robots.txt` `robots.json`: AI agents with function (training / search / user-triggered). Not Go module: snapshot embedded via `go:embed`, refreshed by Dependabot-like weekly CI PR.
   - `github.com/emorilebo/aibouncer`: Go, AI crawler classification + IP / reverse DNS / Web Bot Auth verification. Young project: check maturity.
3. **IP verification** for top bots when Cloudflare signal missing: official ranges (Googlebot, Bingbot, GPTBot `openai.com/gptbot.json`, Anthropic `claude.com/crawling/bots.json`), refreshed daily in memory.

Categories (label `class`, fixed set ⇒ bounded cardinality):

| `class`          | Examples                                                                                 |
| ---------------- | ---------------------------------------------------------------------------------------- |
| `search_engine`  | Googlebot, Bingbot, YandexBot, Baiduspider, DuckDuckBot, Applebot                        |
| `ai_search`      | OAI-SearchBot, Claude-SearchBot, PerplexityBot                                           |
| `ai_assistant`   | ChatGPT-User, Claude-User, Perplexity-User (user-triggered fetch)                        |
| `ai_training`    | GPTBot, ClaudeBot, CCBot, Google-Extended (robots token), Bytespider, meta-externalagent |
| `seo_tool`       | AhrefsBot, SemrushBot, MJ12bot                                                           |
| `social_preview` | Slackbot, Twitterbot, facebookexternalhit, LinkedInBot, Discordbot                       |
| `monitoring`     | Better Stack, UptimeRobot, Cloudflare health checks                                      |
| `other_bot`      | known bot, no category                                                                   |
| `human`          | no bot match                                                                             |

Label `crawler` = normalized bot name from allowlist of ~50 names, else `other`. Label `verified` = `true` / `false` (UA claims bot, IP disagrees ⇒ spoofed) / `unknown`.

### Metrics (Prometheus text format, `GET /metrics`)

- Basic auth (`METRICS_USER` / `METRICS_PASSWORD` env). Scraped by Clever Cloud's built-in Prometheus scraper (configure via `CC_METRICS_PROMETHEUS_*` env vars: path, port, credentials; verify exact names in Clever Cloud docs).
- Cloudflare WAF custom rule blocks `/metrics` and `/internal/*` at edge (Clever Cloud scrapes app directly, not through Cloudflare). Never cached.

HTTP:

- One middleware wraps every handler. `http_request_duration_seconds{handler, method, status_class, class}` (histogram) measures handler entry to last byte handed to the server. Buckets: 1 ms, 2.5 ms, 5 ms, 10 ms, 25 ms, 50 ms, 100 ms, 250 ms, 500 ms, 1 s, 2.5 s, 5 s, 10 s (static files answer in 1-5 ms, SSR renders in 10-250 ms, cold upstream proxy calls in 0.25-5 s).
- `http_requests_total{handler, method, status_class, class}`, `http_requests_in_flight{handler}`, `http_response_bytes_total{handler, class}`, `ssr_shed_total{handler}` and `ssr_inflight` (overload shedding, §7).
- `crawler_requests_total{crawler, class, verified, status_class}` (bots only) ⇒ crawler req/s = `rate(...[1m])` per crawler / per class. Kept apart from `http_*` so `crawler` and `verified` do not multiply the histogram series.
- `handler` = stable name registered next to each route, never a raw path: `spa`, `asset`, `proxy`, `health`, `metrics`, `not_found`, later `module_hub`, `module_version`, `compare`, `feed`, `sitemap`, `badge`. Missing static files and unknown paths are `not_found`.
- `method` = `GET`, `HEAD`, `OPTIONS`, `POST` or `other`. `status_class` = `2xx`, `3xx`, `4xx`, `5xx` (a panic counts as `5xx`, even after headers were sent).
- Every response carries `Server-Timing: app;dur=<ms>` (time until the response headers are written).
- Series budget: worst case ~16k for the histogram family, ~2-3k in practice (2-3 methods, 3-4 status classes, 4-6 classes seen).

SEO serving:

- `pages_served_total{page_type, class, indexable}` (indexable = no `noindex`).
- `not_found_total{page_type, class}` (demand for modules not crawled yet).
- Alert on `crawler_requests_total{class="search_engine", status_class=~"5xx|429"}`. In this metric only, `status_class` also takes the value `429` (split out of `4xx`).

Render and data:

- `render_duration_seconds{page_type}`, `render_errors_total{page_type}`.
- `data_fetch_duration_seconds{kind}` (`version`, `module_index`, `global`, `sitemap`).
- `data_fetch_total{kind, status, cf_cache}` (`cf_cache` from `CF-Cache-Status` of `api.` response ⇒ edge hit ratio of data reads).
- `data_fetch_retries_total{kind}`, `data_fetch_timeouts_total{kind}`.
- `lru_hits_total{cache}`, `lru_misses_total{cache}`, `lru_evictions_total{cache}`, `lru_bytes{cache}`.

Global data:

- `advisories_loaded`, `retractions_loaded`, `modules_indexed`.
- `data_reload_timestamp_seconds`, `data_reload_errors_total`, `data_age_seconds` (now − crawl time).

Human traffic and AI referrals (aggregate counters only, no IP, no cookie, no per-user data):

- `human_pageviews_total{page_type}`.
- `referral_visits_total{source, page_type}`: `source` from `Referer` host mapped to fixed set: `chatgpt`, `perplexity`, `claude`, `gemini`, `copilot`, `google`, `bing`, `duckduckgo`, `github`, `other`, `none`. Measures how often AI answers send people to site (GEO).

Proxy (`/proxy`):

- `proxy_requests_total{upstream_host_class (default|other|none), status}`, `proxy_rejections_total{reason}` (`method`, `path`, `ssrf`, `size`), `proxy_duration_seconds`, `proxy_bytes_total`.

Runtime:

- Go + process collectors: heap, GC pause, goroutines, RSS, CPU, open FDs; `go_memlimit_bytes` vs RSS.

Weekly job (written as public JSON `/v1/stats/crawl-<YYYY-Www>.json` + job summary):

- seeds, new versions, MVS duration p50/p95, proxy.golang.org fetches, raw-cache hit ratio, OSV advisories (raw vs deduped), bytes uploaded, files skipped (same SHA1), purge status, job duration, errors.

### Logs

- `slog` JSON, one line per request: handler, method, status, duration_ms, bytes, class, crawler, verified, cf_cache, page_type. No IP, no full UA stored beyond parsed crawler name (see §15 privacy question).
- Sampling: 100% for bots and errors, 10% for `human` 2xx.

### Dashboards and alerts

- Dashboard "Crawlers": req/s per class (stacked), top crawlers, verified vs spoofed, status mix per crawler, pages/day per crawler and page_type.
- Dashboard "Serving": p50/p95 latency per handler, render time, data fetch time + `cf_cache` hit ratio, LRU hit ratio, memory vs `GOMEMLIMIT`.
- Alerts: any 5xx/429 to `search_engine` over 5 min; origin 5xx > 1 %; p95 > 500 ms for 15 min; `data_age_seconds` > 8 days; reload error; RSS > 450 MB; spoofed bot rate spike.
- Backend: Clever Cloud metrics (scrapes `/metrics`), dashboards + alerts in Clever Cloud's Grafana. Label cardinality budget: < 10k series.

## 12. Cost (monthly)

| Item                                                                           | Cost      |
| ------------------------------------------------------------------------------ | --------- |
| Clever Cloud nano instance (existing proxy app, upsized if needed)             | ~€5       |
| S3-compatible object storage (10–20 GB gzip data + raw cache)                  | ~$0.1–0.2 |
| Object storage uploads, reads, egress to the CDN (free egress to CDN assumed)  | $0        |
| Cloudflare Free (cache, Tiered Cache, rules, purge, rate limit, Crawler Hints) | $0        |
| GitHub Actions (public repo)                                                   | $0        |
| **Total**                                                                      | **~€5–6** |

## 13. Repo footprint

- Code + `seeds.txt` + `compare.txt`. No `data/`, no generated HTML. Target < 10 MB, < 1,000 files.

## 14. Impact on open PRs

- #81 `feat/crawler`: keep MVS, OSV dedupe, atomic logic. Change output: S3-compatible storage (one bucket, `<bucket>`) instead of `data/` in git; add layout + diff + global files. Drop `data/` commits.
- #82 `feat/seo-site` (Astro): replaced by Go templates in server. Reuse page designs, slug function, advisory wording, tests as spec. Close.
- #80 `ci/weekly-crawl`: replace wrangler deploy with crawl ⇒ reload ⇒ purge by tag. Keep root `.gitignore`, `CLAUDE.md`.
- New: `git mv proxy server`, embed `app/dist`, add SSR routes, restrict `/proxy`. Clever Cloud build: `npm ci && npm run build` in `app/`, then `go build` in `server/`.
- Cutover: DNS `go-mod-graph.samber.dev` Vercel ⇒ Cloudflare (proxied) ⇒ Clever Cloud; then retire Vercel project + old proxy hostname (keep it redirecting 301 to new `/proxy` for one release).
- #83 `fix/app-lint`, `fix/module-path-case`: unchanged.

## 15. Open questions

- None. Remaining unknowns marked ⚠️ verify in sections above.
