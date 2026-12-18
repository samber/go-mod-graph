# crawler

- Go CLI. Weekly. Fetches go.mod/.info from GOPROXY, runs MVS, queries OSV, writes `../data/`.
- Append-only: never rewrites an existing `go.mod`, `info.json`, `graph.json`. Only `@osv.json` is rewritten each run.
- Own Go module: `github.com/samber/go-mod-graph/crawler`. Deps: `golang.org/x/mod`, testify (tests only).

## Commands

- Crawl: `cd crawler && go run . -data ../data`
- Flags: `-data` (required), `-seeds` (default `<data>/seeds.txt`), `-proxy`, `-osv`, `-concurrency` (8), `-max-new-graphs` (0 = unlimited), `-skip-osv`.
- Exit non-zero on setup error, cancellation, or OSV failure. Per-module fetch errors are logged, not fatal.
- Seeds from deps.dev: `scripts/top-seeds.sql` (BigQuery, run manually, never in CI).

## Gates

Run all before commit:

- `cd crawler && gofmt -l .` (must print nothing)
- `go vet ./...`
- `go test -race -count=1 ./...` (no network: fake proxy and OSV via `httptest`)
- `golangci-lint run ./...`

## Data contract

- Binding: shared by `site/` and CI, change only with all owners. Layout under `data/`:
  - `seeds.txt`, `compare.txt`: inputs.
  - `<mod>/@v/<ver>/go.mod`, `info.json`: raw proxy bytes, immutable, for roots and their deps.
  - `<mod>/@v/<ver>/graph.json`: `{"v":1,"go","nodes":[[path,ver]],"edges":[[from,to]],"errors":[[path,ver,reason]]}`, roots only, `nodes[0]` is root.
  - `<mod>/@osv.json`: `{"fetched","vulns":{id:{summary,aliases,fixed}},"versions":{ver:[id]}}`, mutable.
- Roots: all stable versions from `/@v/list` (no pre-release, no pseudo-version, `+incompatible` allowed). Empty list: stable `/@latest` only.
- Paths use `module.EscapePath` / `EscapeVersion`. `@v` and `@osv.json` mirror GOPROXY.
- `graph.json` is written last: its presence means the root version is done.
- A transient fetch error (5xx, timeout, 429 after retries) writes no `graph.json`; next run retries. A permanent one (404, 410, malformed go.mod) goes into `errors`.
- `@osv.json` lists only versions with vulns in `versions`. A module with none gets empty maps.
- OSV Go versions have no `v` prefix: the client strips it, `fixed` is re-prefixed.
- OSV lists one advisory as `GO-*` and `GHSA-*` (mutual aliases). Per module, ids sharing an id or alias form one group; the smallest `GO-*` id is kept, else the smallest id. Withdrawn records are dropped.
- A crash may leave a stray `.tmp-*` file in `data/`. The crawler deletes them at startup (logged). Never commit them.

## MVS v1 limitations

- Unpruned: walks every reachable `(path, version)`; no go >= 1.17 graph pruning. Result may be a superset of `go list -m all`.
- Root `replace` and `exclude` ignored. Non-root ones ignored, as Go does.
- Requirements on the root module path are ignored (root version fixed); edges to the root are kept.
- Requirements with invalid semver are dropped.
- Missing dep `info.json` (404) is logged, not recorded.

## Layout

- `main.go` flags. `crawl.go` orchestration, seeds, OSV refresh. `mvs.go` resolver. `fetcher.go` disk-backed memoized go.mod source.
- `proxy.go` GOPROXY client. `osv.go` OSV client. `httpx.go` retry/backoff. `store.go` immutable and atomic writes. `dedupe.go` OSV alias dedupe.
