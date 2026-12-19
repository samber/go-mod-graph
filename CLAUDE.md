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
