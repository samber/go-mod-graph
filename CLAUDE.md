# go-mod-graph

Go module dependency graph. Frontend in `app/`, Go server in `server/`.

## Sub-projects

- `app/CLAUDE.md`: React + Vite SPA.
- `server/CLAUDE.md`: Go server (SPA, `/proxy`, `/health`, `/metrics`, SSR SEO pages).
- `scripts/ci/cfpurge/`: Go tool for CDN purge by URL and cache warm-up (own module, stdlib only).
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

- `.github/workflows/build.yml`: PR and `main` push. Jobs `server`, `crawler`, `cfpurge` (gofmt, vet, race tests, golangci-lint pinned) and `app` (lint, test, build). `server` also runs `make build`.
- `.github/workflows/weekly-crawl.yml`: cron Monday 03:00 UTC + manual. Crawl, reload server, purge, warm-up. A crawl failure never stops later steps; the last step fails the run.
- Concurrency group `weekly-crawl`, never cancelled mid-run.
- Purge and warm-up: `cd scripts/ci/cfpurge && go run . purge|warm -list <file> [-list <file>]`. Lists hold one absolute URL per line. Marker line `# compare-changed` triggers one prefix purge of `/compare/`. Empty or missing list: no API call.
- Secrets (names only): `S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`, `S3_DATA_BUCKET`, `S3_RAW_BUCKET`, `RELOAD_TOKEN` (same value as the server), `CF_API_TOKEN` (scope Zone > Cache Purge), `CF_ZONE_ID`.
- Variables: `SITE_URL` (default `https://go-mod-graph.samber.dev`), optional `S3_FORCE_PATH_STYLE`, `S3_CHECKSUM_MODE`.
- Dry run: Actions > Weekly crawl > Run workflow, tick `dry_run`, optionally set `max_depth`. Crawls to a runner-local dir with no storage credentials, skips reload, purge and warm-up, uploads the lists as artifact `dry-run-lists`.
- Local dry run: `cd crawler && CRAWLER_MAX_DEPTH=1 CRAWLER_MAX_MODULES=50 go run . -seeds seeds.txt -out /tmp/weekly-pipeline-dry -purge-list /tmp/purge.txt -warm-list /tmp/warm.txt`.
- Never name the storage provider in code, docs or PRs: say "S3-compatible object storage".
