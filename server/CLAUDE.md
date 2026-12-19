# server

## Purpose

- One Go binary: SPA (`app/dist` embedded), hardened GOPROXY relay, health, Prometheus metrics.
- SSR pages (`/m/...`) come later: see `docs/specs/programmatic-seo-ssr.md`.

## Routes

- `/` and `/assets/*`: embedded SPA. Hashed assets `public, max-age=31536000, immutable`. `index.html` `max-age=300`. Unknown path: 404, no SPA fallback.
- `/proxy?path=<GOPROXY path>&proxy=<https upstream>`: relay. `proxy` defaults to `https://proxy.golang.org`.
- `/health`: JSON status, version, Go version, start time.
- `/metrics`: Prometheus text, basic auth. Route absent unless both credentials are set.

## Env vars

- `PORT` (default `8080`).
- `TRUSTED_ORIGINS`: comma list, validated as origins. Only the FIRST entry is used: it is the static `Access-Control-Allow-Origin` of every `/proxy` response. Default `https://go-mod-graph.samber.dev,http://localhost:5173`. Local dev: `TRUSTED_ORIGINS=http://localhost:5173`. Replaces `ALLOWED_ORIGINS`.
- `METRICS_USER`, `METRICS_PASSWORD`: `/metrics` basic auth.
- `GOMEMLIMIT`: set on Clever Cloud (Go runtime, not read by code).

## Layout

- `main.go`: thin entrypoint (config, signals, `app.Run`).
- `internal/app`: wiring, `http.Server` timeouts, graceful shutdown, `/health`.
- `internal/proxy`: `/proxy` handler, path validation, SSRF-safe dialer.
- `internal/spa`: `go:embed all:dist`, cache headers. `dist/` is gitignored except `.gitkeep`.
- `internal/httpx`: the single `Instrument` middleware (classify, time, metrics, log, `Server-Timing`), `Recover`, `Named` handler registration.
- `internal/bots`: traffic class, crawler, verified, referral source.
- `internal/metrics`: registry, collectors, basic-auth handler.
- `internal/config`: env parsing.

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

## Metrics

- Request series carry `handler` (name registered with `httpx.Named`, never a raw path), `method`, `status_class`, `class`.
- Add a handler: add its name to `httpx.Handlers`, wrap with `httpx.Named`, add a case to the per-handler metrics test.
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
