# go-mod-graph

Go module dependency visualizer (SPA) plus static SEO pages for top Go modules.

## Repo map

- `app/` — React + Vite SPA, owns `/` and `/?module=...`. See `app/CLAUDE.md`.
- `proxy/` — Go CORS proxy for Go module proxies. Stdlib only.
- `crawler/` — Go CLI. Weekly: fetches go.mod/info from GOPROXY, runs MVS, queries OSV, writes `data/`. See `crawler/CLAUDE.md`.
- `site/` — Astro SSG. Reads `data/`, emits static HTML to `site/dist/`. Zero client JS. See `site/CLAUDE.md`.
- `data/` — crawler output, committed to `main` by weekly CI. Append-only.
- `docs/specs/static-seo-pages.md` — spec for crawler, data contract, site, CI. Source of truth.
- `wrangler.jsonc` — Cloudflare Workers static assets config (assets dir `./public`).
- `.github/workflows/` — `build.yml` (checks), `deploy.yml` (build + deploy), `weekly-crawl.yml` (crawl, commit, deploy).

## Gates

Run before commit. CI runs the same commands.

- Proxy: `go build proxy/main.go`
- Crawler: `cd crawler && go vet ./... && go test -race -count=1 ./...`
- Site (with `ASTRO_TELEMETRY_DISABLED=1`): `cd site && npm ci && npm run lint && npx tsc --noEmit && npm run check && npm test && DATA_DIR=../data npm run build && npm run check:dist`
- App: `cd app && npm ci && npm run lint && npm run build`
- Workflows: `actionlint .github/workflows/*.yml`
- Wrangler config: `npx wrangler@4 deploy --dry-run` (needs a `public/` dir)

## Commands

- Crawl: `cd crawler && go run . -data ../data`
- Site build: `cd site && npm ci && DATA_DIR=../data npm run build`
- Deploy assembly: `rm -rf public && mkdir public && cp -R app/dist/. public/ && cp -R site/dist/. public/`
- Site output overwrites app output on conflict (only `sitemap.xml`). Site MUST NOT emit `/index.html`.

## Hosting

- Cloudflare Workers static assets. Build runs in GitHub Actions, wrangler only uploads.
- Secrets: `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_ACCOUNT_ID`.
- Repo Variable: `VITE_GO_MOD_PROXY_URL` (production proxy URL baked into the SPA). Deploy fails early if empty.
- Frontend is currently hosted on Vercel; Clever Cloud hosts only the proxy. Cutover = move `go-mod-graph.samber.dev` DNS from Vercel to Cloudflare.
- Weekly crawl: crawler may exit non-zero after writing valid data (OSV failure). Data is still committed and deployed, then the workflow fails to notify.
- Push to `main` deploys. Weekly crawl (Mon 03:00 UTC) commits `data/` then deploys in the same workflow, because `GITHUB_TOKEN` pushes do not trigger other workflows.
- Deploys never overlap (`concurrency: deploy`).

## Domain jargon

- **MVS**: Minimal Version Selection. Selected version per module path = highest version required anywhere in the graph. Crawler applies the unpruned algorithm.
- **Root / seed**: module listed in `data/seeds.txt`. Only roots get `graph.json` and a `/m/<module>/` page. Dependencies get `go.mod` + `info.json` only.
- **GOPROXY escaping**: uppercase letters become `!` + lowercase (`module.EscapePath`, `EscapeVersion`) in `data/` paths. Needed because macOS filesystems are case-insensitive.
- **Immutable data contract**: existing `go.mod`, `info.json`, `graph.json` are never rewritten. Only `@osv.json` is rewritten each crawl. Writes are atomic (temp file + rename).

## Conventions

- Conventional Commits, imperative, lowercase, subject up to 72 chars.
- Never commit `public/`, `.wrangler/`, `node_modules/`.
