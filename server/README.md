# go-mod-graph server

One Go binary serving the SPA, a hardened GOPROXY relay, Prometheus metrics and server-rendered SEO pages for Go modules.

## Routes

- `/` SPA (embedded `app/dist`)
- `/proxy?path=/github.com/samber/lo/@v/list&proxy=https://proxy.golang.org` GOPROXY relay (`proxy` optional)
- `/health` JSON status
- `/metrics` Prometheus text, basic auth
- `/m/<module>/`, `/m/<module>/@<version>/` dependency pages; `/compare/<a>-vs-<b>/`, `/top/`, `/feed/`, `/feed.xml`, `/badge/<module>.svg`, `/sitemaps/*`, `/robots.txt`
- `POST /internal/reload` refresh the in-memory data (needs `RELOAD_TOKEN`)

`/proxy` accepts `GET`, `HEAD`, `OPTIONS` and only GOPROXY protocol paths (escaped form, `!azure` for `Azure`):
`/<module>/@v/list`, `/<module>/@v/<version>.info|.mod|.zip`, `/<module>/@latest`.
Upstreams must be `https` and resolve to public addresses.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PORT` | `8080` | Listen port |
| `TRUSTED_ORIGINS` | `https://go-mod-graph.samber.dev,http://localhost:5173` | Comma list; the FIRST entry is the static `Access-Control-Allow-Origin` of every `/proxy` response (never echoed) |
| `METRICS_USER`, `METRICS_PASSWORD` | unset | `/metrics` basic auth. Unset: route disabled |
| `DATA_BASE_URL` | `https://go-mod-graph-api.samber.dev/v1/` | Data API root (https, or http on localhost) |
| `DATA_DIR` | unset | Development only: read a crawler `-out` directory (with `v1/`) instead of the API |
| `RELOAD_TOKEN` | unset | Enables `POST /internal/reload`, called with `Authorization: Bearer <token>`. Unset: route disabled |

## Development

```bash
# Go server only (SPA not embedded): http://localhost:8080
cd server && TRUSTED_ORIGINS=http://localhost:5173 go run .

# Frontend dev server pointed at it
cd app && VITE_GO_MOD_PROXY_URL=http://localhost:8080 npm run dev
```

Local SSR pages from a crawler output (`<out>/v1/modules.json` required):

```bash
cd server && DATA_DIR=/path/to/out go run .   # then open http://localhost:8080/top/
```

## Build

```bash
make build   # app build, embed into server/internal/spa/dist, go build => server/bin/server
```

See [CLAUDE.md](./CLAUDE.md) for layout, gates and security notes.
