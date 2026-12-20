# server

## Purpose

- One Go binary: SPA (`app/dist` embedded), hardened GOPROXY relay, health, Prometheus metrics, SSR SEO pages.
- Spec: `docs/specs/programmatic-seo-ssr.md`. Data contract: `docs/specs/data-schema-v1.md`.

## Routes

- `/` and `/assets/*`: embedded SPA. Hashed assets `public, max-age=31536000, immutable`. `index.html` `max-age=300`. Unknown path: 404, no SPA fallback.
- `/proxy?path=<GOPROXY path>&proxy=<https upstream>`: relay. `proxy` defaults to `https://proxy.golang.org`.
- `/health`: JSON status, version, Go version, start time.
- `/metrics`: Prometheus text, basic auth. Route absent unless both credentials are set.
- SSR (handler names in `httpx.Handlers`): `/m/<module>/` (`module_hub`), `/m/<module>/@<version>/` (`module_version`), `/compare/<a>-vs-<b>/` (`compare`), `/top/` and `/top/<n>/` (`top`), `/feed/` (`feed`), `/feed/<YYYY-Www>/` (`feed_week`), `/feed.xml` (`feed_xml`), `/badge/<module>.svg` (`badge`), `/sitemaps/<file>` (`sitemap`, streamed from the data API), `/robots.txt` (`robots`), `POST /internal/reload` (`reload`, absent without `RELOAD_TOKEN`).
- Module paths in URLs are exact (case-sensitive, never folded); `/@` splits module and version. Trailing-slash and `@latest` redirects are 301.
- Unknown module, version or path: HTML 404 (`pages.NotFoundHandler`, also used by the SPA catch-all). Data API failure: 503 + `Retry-After: 30` + `no-store`.

## Env vars

- `PORT` (default `8080`).
- `TRUSTED_ORIGINS`: comma list, validated as origins. Only the FIRST entry is used: it is the static `Access-Control-Allow-Origin` of every `/proxy` response. Default `https://go-mod-graph.samber.dev,http://localhost:5173`. Local dev: `TRUSTED_ORIGINS=http://localhost:5173`. Replaces `ALLOWED_ORIGINS`.
- `METRICS_USER`, `METRICS_PASSWORD`: `/metrics` basic auth.
- `DATA_BASE_URL`: data API root, default `https://go-mod-graph-api.samber.dev/v1/`. https only (http allowed for localhost).
- `DATA_DIR`: dev only. Read a crawler `-out` directory (contains `v1/`) instead of the API.
- `RELOAD_TOKEN`: enables `POST /internal/reload` with `Authorization: Bearer <token>` (constant-time check). Reloads advisories, retractions, catalog, compare pairs, feed; clears the LRUs. A failed reload keeps the old data.
- `SSR_MAX_INFLIGHT`: SSR concurrency limit, integer > 0, default `64`. Invalid value: startup error. See "Cache tags and shedding".
- `GOMEMLIMIT`: set on Clever Cloud (Go runtime, not read by code). Spec value `400MiB`.

## Layout

- `main.go`: thin entrypoint (config, signals, `app.Run`).
- `internal/app`: wiring, `http.Server` timeouts, graceful shutdown, `/health`.
- `internal/proxy`: `/proxy` handler, path validation, SSRF-safe dialer.
- `internal/spa`: `go:embed all:dist`, cache headers. `dist/` is gitignored except `.gitkeep`.
- `internal/httpx`: the single `Instrument` middleware (classify, time, metrics, log, `Server-Timing`), `Recover`, `Named` handler registration, `Limiter` (SSR overload shedding).
- `internal/bots`: traffic class, crawler, verified, referral source.
- `internal/metrics`: registry, collectors, basic-auth handler.
- `internal/config`: env parsing.
- `internal/data`: data API client (HTTP + `DATA_DIR`, gzip, 5 s timeout, 1 retry, 404 vs 503), schema types, `Store` (global files in memory, LRUs 100 MB versions / 50 MB indexes, singleflight), advisory range matching, slugs.
- `internal/lru`: byte-budget LRU.
- `internal/pages`: handlers, `html/template` templates, hashed CSS (`static/site.css`, < 10 KB), inline SVG (graph, chart, badge). Golden files in `testdata/` (`go test ./internal/pages -update`).
- `internal/datatest`: hand-made schema v1 fixtures and an httptest data API for tests.

## Commands

- Full build from repo root: `make build` (app build, copy into `internal/spa/dist`, `go build` to `server/bin/server`).
- Tests: `cd server && go test -race -count=1 ./...`.
- Run without embedded SPA: `cd server && TRUSTED_ORIGINS=http://localhost:5173 go run .`.
- Dev SPA against this server: `cd app && VITE_GO_MOD_PROXY_URL=http://localhost:8080 npm run dev`.

## Gates

Run all before saying done:

- `cd server && test -z "$(gofmt -l .)"`
- `cd server && go vet ./...`
- `cd server && go test -race -count=1 ./...`
- `cd server && golangci-lint run ./...`
- CI (`.github/workflows/build.yml`) runs `make build`, `gofmt`, `go vet`, race tests. `golangci-lint` runs locally only.

## SSR rules

- Site chrome: navbar and footer markup lives once, in `internal/pages/templates/chrome.gohtml`. `app/index.html` holds the markers `<!--chrome:nav-->` and `<!--chrome:footer-->`; at startup `app.NewHandler` calls `pages.ChromeSlots` and `spa.Handler.Fill` to inject the markup into the SPA shell (each marker must occur exactly once, else startup fails). `/` marks "Interactive" with `aria-current="page"`. `npm run dev` (Vite alone) shows no navbar or footer: run the Go server to see them. A test (`TestSPAShellHasChromeMarkersOnly`) keeps hand-written copies out of the shell. One shared stylesheet: source `app/src/site-chrome.css` (imported by `main.tsx`, so Vite hashes it), copy `internal/pages/static/site-chrome.css` embedded and served as `/assets/site-chrome.<hash>.css` (immutable, 1 year). A test keeps the copy equal to the source: `cp` after editing. Plain `/site-chrome.css` still answers with `max-age=300` for old cached HTML. Every asset an SSR page references must be a hashed `/assets/` URL (test). Navbar: brand, links Interactive `/`, Top, Recent (`aria-current="page"` on the current one, `head.Section`), no search form. The theme toggle is static markup in both; the SPA binds it in `useDarkMode`, SSR pages via `theme.js`. The settings gear is static markup too (`#settings-link`, `href="/?settings=1"`): on SSR pages it navigates to the SPA with the panel open, in the SPA `SettingsLink` turns the click into a panel toggle. The current link is marked by colour and background only (no font-weight change), so the icons never shift between pages. Design tokens (slate neutrals, one blue accent, radii 6/8/12 px, `--page-w` 72rem shared by navbar, SSR content and SPA search) live in `site-chrome.css`; the SPA `--color-*` variables alias them.
- No client JS except the theme toggle script (`static/theme.js`, hashed `/assets/theme.<hash>.js`, `defer`, same origin, CSP `script-src 'self'`, no inline script). It shares the SPA storage key `go-mod-graph.darkMode` and `<html>` classes `dark`/`light`; dark is the default (also without JS); light only when the visitor chose it (stored `false`, class `light`). The other `<script>` is the JSON-LD data block. One `<h1>`, self canonical, `noindex, follow` when the version graph equals the previous release (`diff` empty, previous not null).
- Title and description never carry advisory counts.
- Output is deterministic: no clock, no map iteration. ETag = hash of the body.
- Cache-Control per route class: constants in `internal/pages/pages.go` (spec §7). Lists (`/top/*`, `/feed/*`, `/feed.xml`, `/sitemaps/*`) use `cacheList`: `max-age=300, s-maxage=3600, stale-while-revalidate=3600, stale-if-error=86400`. Hubs, compare, badges, robots: `s-maxage` 30 days. Version pages: 7 days.
- Only the catalog (`modules.json`) gates module pages: unknown modules never reach the data API.
- Seeds are ranked by `used_by` at load (max 2,000 index reads); more seeds still list in `/top/<n>/`.
- Weekly feed pages derive from `feed.json` (last 1,000 releases): only closed weeks fully inside that window exist.

## Cache tags and shedding

- Every server-rendered response sets `Cache-Tag` (header only, never in the HTML body). Cloudflare strips it. Names are constants in `internal/pages/tags.go`: the purge workflow (spec §7) depends on them.
- Tags: hub `modules,hub,latest,<seed|dependency>,m:<esc>`; version `modules,version,<seed|dependency>,m:<esc>` plus `latest` when it is the latest release; badge `modules,badge,latest,m:<esc>`; compare `lists,compare,latest`; top `lists,top`; feed, feed week, feed.xml `lists,feed`; sitemaps `lists,sitemap`; robots `lists`; HTML 404 `notfound`.
- `<esc>` = `module.EscapePath`. The `m:` tag is skipped above 1,024 bytes. `seed` = catalog seed flag. Redirects, 5xx and shed 503 carry no tag.
- Add a route class: add its tags, extend `TestCacheTagPerRouteClass` (`internal/pages/cachetag_test.go`).
- Shedding: `httpx.Limiter` wraps only the SSR handlers (`h.ssr` in `pages.Register`). Above `SSR_MAX_INFLIGHT` in flight: 503, `Retry-After: 30`, `Cache-Control: no-store`, small HTML body, no `Cache-Tag`. `/proxy`, `/health`, `/metrics`, SPA, `/assets`, `/internal/reload` are never shed. A new SSR route must go through `h.ssr`.

## Metrics

- Request series carry `handler` (name registered with `httpx.Named`, never a raw path), `method`, `status_class`, `class`.
- Add a handler: add its name to `httpx.Handlers`, wrap with `httpx.Named`, add a case to the per-handler metrics test.
- Shedding series: `ssr_shed_total{handler}` (counter), `ssr_inflight` (gauge, no label).
- SSR series: `data_fetch_*`, `lru_*`, `render_*`, `advisories_loaded`, `retractions_loaded`, `modules_indexed`, `data_reload_*`, `data_age_seconds` (`internal/metrics/seo.go`).
- Cardinality: worst case ~16k histogram series, realistic 2-3k. Warn the user before adding a label to `http_request_duration_seconds`.
- Bot classes and crawler allowlist: `internal/bots/rules.go`. Keep the allowlist near 50 names.

## Bot data

- `internal/bots/data/crawler-user-agents.json`: snapshot 2026-12-19 of `monperrus/crawler-user-agents` (MIT), commit `73a4dc7`. Flags unnamed bots as `other_bot`.
- Refresh with the `curl` command in `internal/bots/generic.go`, update `SnapshotDate`, run tests.
- IP-range verification is not implemented. A future verifier implements `bots.Verifier`.

## Security notes

- `/proxy` upstream is open by design. Safety comes from shape: GOPROXY paths only, GET/HEAD/OPTIONS, https only, no credentials or IP literals in the upstream URL.
- `SafeDialer` resolves the host, refuses private, loopback, link-local, multicast, CGNAT, metadata, NAT64, 6to4 ranges, then dials the vetted IP. Redirects (max 3) go through the same checks.
- Response `Content-Type` is derived from the path, never copied. `nosniff`, `Content-Security-Policy: sandbox`, `Content-Disposition: attachment` on `.zip`.
- Caps: 10 MB text, 500 MB zip, 10 s connect, 30 s total.
- Browser-side access control is CORS only: a page on another origin is blocked by the browser. `curl` is not stopped by it: Cloudflare rate limiting must cover `/proxy`.
- `/proxy` responses never depend on the request `Origin` (static CORS header, no `Vary: Origin`, preflight answers the same), so shared caches such as Cloudflare Free can store them safely. After cutover the SPA is same-origin and needs no CORS.
- Logs hold no IP, raw UA, raw Referer, path or query.
