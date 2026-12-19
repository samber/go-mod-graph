# go-mod-graph

Go module dependency graph. Frontend in `app/`, Go server in `server/`.

## Sub-projects

- `app/CLAUDE.md`: React + Vite SPA.
- `server/CLAUDE.md`: Go server (SPA, `/proxy`, `/health`, `/metrics`, SSR SEO pages).
- `docs/specs/programmatic-seo-ssr.md`: programmatic SEO spec (SSR pages, crawler, metrics, caching).

## Commands

- `make build`: app build, embed into the server, `go build` to `server/bin/server`.
- `make test`: server tests with `-race`.
- `make lint`: `gofmt`, `go vet`, `golangci-lint` on `server/`.
- App gates: `cd app && npm ci && npm run lint && npm test && npm run build`.

## Rules

- Keep these docs in sync after every change.
- Never commit `server/internal/spa/dist/*` except `.gitkeep`.

## CI and weekly pipeline

- `.github/workflows/build.yml`: PR and `main` push. Jobs `server`, `crawler` (gofmt, vet, race tests, golangci-lint pinned) and `app` (lint, test, build). `server` also runs `make build`.
- `.github/workflows/weekly-crawl.yml`: cron Monday 03:00 UTC + manual. Crawl, wait 5 min (data API edge TTL on mutable files), reload server, purge tags `latest` and `lists`. A crawl failure never stops later steps; the last step fails the run. Concurrency group `weekly-crawl`, never cancelled mid-run.
- `.github/workflows/purge-cache.yml`: Cloudflare cache purge, concurrency group `purge-cache`, never cancelled.
- `.github/scripts/cf-purge.sh tags|hosts <value>...`: the only purge call, shared by both workflows. One `purge_cache` POST, retries on 429 and 5xx, checks the JSON `success` field. Never "Purge Everything".
- Cache tags set by the server in `Cache-Tag`: `modules`, `hub`, `version`, `badge`, `latest`, `seed`, `dependency`, `m:<escaped module path>`, `lists`, `top`, `feed`, `compare`, `sitemap`, `notfound`.

### Purge rules

- Weekly crawl: tags `latest` + `lists`. Old version pages are immutable.
- Deploy: push to `main` touching `app/**` (except `app/package.json`, `app/package-lock.json`), `server/internal/pages/**`, `server/internal/data/**` or `server/internal/spa/**`. Sleep 60 s, poll `$SITE_URL/health` every 15 s until `version` equals the commit SHA (5 min max), then purge the site hostname. Timeout: purge anyway with a `::warning::`.
- Dependabot: no purge (manifest and lockfile changes only).
- Manual: Actions > Purge cache > Run workflow, pick `scope`: `site`, `latest`, `lists`, `modules`, `seed`, `dependency`, `hub`, `version`, `badge`, `module` (needs the `module` input, tag `m:` + Go-escaped path, uppercase letter becomes `!` + lowercase, strict regex check), `api` (data API hostname, rarely needed).

### Secrets and variables

- Secrets (names only): `S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`, `S3_BUCKET`, `RELOAD_TOKEN` (same value as the server), `CF_API_TOKEN` (scope Zone > Cache Purge), `CF_ZONE_ID`.
- Cloudflare cache rule of the data API host: `/@v/*` (`.json`, `.mod`, `.info`, all immutable) caches status 200 only, edge TTL 1 year, and status 404 at most 60 s (a 404 read before a write must not stick). Every other file: 5 minutes.
- The crawler reads through the data API and writes through S3 (free CDN-to-storage traffic). Optional `CRAWLER_API_URL` (default production `https://api.go-mod-graph.samber.dev/v1/`); the weekly workflow does not set it.
- Variables: `SITE_URL` (default `https://go-mod-graph.samber.dev`), `API_URL` (default `https://api.go-mod-graph.samber.dev`), optional `S3_FORCE_PATH_STYLE`, `S3_CHECKSUM_MODE`.

### Dry run

- Actions > Weekly crawl > Run workflow, tick `dry_run`, optionally set `max_depth`. Crawls to a runner-local dir with no storage credentials, skips wait, reload and purge.
- Local: `cd crawler && CRAWLER_MAX_DEPTH=1 CRAWLER_MAX_MODULES=50 go run . -seeds seeds.txt -out /tmp/weekly-pipeline-dry`.

### Rules

- Never name the storage provider in code, docs or PRs: say "S3-compatible object storage".
- Pass workflow inputs to shell through env vars, never inline `${{ }}`.
