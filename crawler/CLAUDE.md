# crawler

- Purpose: weekly Go CLI. Walks the module graph from the seeds, fetches go.mod/.info from GOPROXY, runs unpruned MVS, queries OSV, publishes the v1 data API.
- Output: one S3-compatible object storage bucket, public through the CDN: the data API and the raw go.mod/.info cache, in one tree. Never git: no `data/` in the repo.
- Reads go through the CDN (the public data API), writes go through the S3 API (`PutObject` only). Why: traffic between the CDN and the storage is free, storage API requests are not. The S3 client has no Get, Head or List.
- Own Go module: `github.com/samber/go-mod-graph/crawler`. Deps: `golang.org/x/mod`, `aws-sdk-go-v2` (S3 client), testify (tests only).
- Schema: binding contract in `docs/specs/data-schema-v1.md` (paths, key order, sorting, gzip, sha256 metadata). Spec: `docs/specs/programmatic-seo-ssr.md`.

## Input and output

- INPUT `crawler/seeds.txt` (in git): the walk's starting set, depth 0. Never published. `crawler/compare.txt`: curated pairs, published as `v1/compare.json`.
- OUTPUT `v1/modules.json` (bucket): catalog of every module the crawler knows (computed or not). The website reads only the output. The crawler reads it back as its previous state.
- The catalog is not needed to know the seeds: they always come from `seeds.txt`. Its `seed` flag is informative.

## Commands

- Crawl to a local dir: `cd crawler && go run . -seeds seeds.txt -out /tmp/out` (writes one tree, `<out>/data/v1/...`; the server reads it with `DATA_DIR=<out>/data`).
- Crawl to object storage: set the env vars below, then `go run . -seeds seeds.txt`. Writes to the bucket, reads from `-api-url`.
- With `-out` (or no S3 variable) the crawler reads and writes the local tree only, with no HTTP.
- No `-out` and no S3 variable: local `./out` (git-ignored).
- Flags: `-seeds` (default `seeds.txt`), `-compare` (default `compare.txt`, empty = none), `-out`, `-concurrency` (8), `-proxy`, `-osv`, `-api-url` (env `CRAWLER_API_URL`), `-site-url`, `-skip-osv`.
- Caps (0 = unlimited, also env `CRAWLER_MAX_DEPTH`, `CRAWLER_MAX_MODULES`, `CRAWLER_MAX_NEW_VERSIONS`): `-max-depth`, `-max-modules`, `-max-new-versions`.
- Exit non-zero on setup error, cancellation, storage failure, or incomplete OSV/retraction refresh. Per-version fetch errors are logged, not fatal.
- Seeds from deps.dev: `scripts/top-seeds.sql` (BigQuery, run manually, never in CI).
- Update golden files after an intended output change: `go test -run TestGoldenFiles -update`, then review the diff.

## Environment (S3-compatible storage)

- `S3_ENDPOINT`: endpoint host or URL (https assumed without scheme).
- `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`: write credentials. Never logged; redacted from S3 error messages.
- `S3_BUCKET`: bucket name. Never hardcoded, never logged.
- `S3_REGION`: optional, default `us-east-1` (SDK convention).
- `S3_FORCE_PATH_STYLE`: optional bool, default false. Set it for services without virtual-host addressing.
- `S3_CHECKSUM_MODE`: `when_required` (default) or `when_supported`. Many S3-compatible services reject the CRC trailer checksums newer SDKs send by default.
- `CRAWLER_API_URL` / `-api-url`: optional, base URL of the public data API where S3 crawls read. Default `https://api.go-mod-graph.samber.dev/v1/` (production). https only, http for localhost. Reads: 30 s timeout, 3 attempts, 404 = absent, gzip-aware. Ignored in local mode.
- The four first variables set (`S3_ENDPOINT`, both credentials, `S3_BUCKET`): S3. None: local. Partial: error listing variable names only.

## Cache refresh

- The crawler writes no URL lists. Cloudflare cache tags set by the server, plus a short edge TTL on the data API's mutable files, refresh the cache.
- `-site-url` stays: sitemaps need the SSR site base URL.

## Gates

Run all before commit:

- `cd crawler && test -z "$(gofmt -l .)"`
- `go vet ./...`
- `go test -race -count=1 ./...` (no network: fake proxy, fake OSV, fake CDN, in-process fake S3 that fails the test on any GET, HEAD or LIST, all `httptest`)
- `golangci-lint run ./...`

## Walk

- One uniform policy: every module appearing as a node of a computed graph gets all its stable versions computed (per-version files + `@index.json`), like a seed.
- Breadth-first to a fixed point. Level d = modules at depth d, processed in path order; the modules found in their new graphs join level d+1. `depth` = min distance from a seed over "appears in a graph of" (transitive: a dependency of a dependency is at depth 1 if a seed's graph holds it).
- A module known from the catalog is processed at its stored depth; a new graph can lower a depth, but already computed modules are not re-walked (depth is exact after a from-scratch run, approximate after).
- Caps cut the farthest depth first, deterministically (decided per level before building, independent of concurrency). Modules beyond a cap are recorded in the catalog with `version_count` 0 and `latest` "". `cap_hit` and `modules_deferred` in the crawl stats say so.
- Module absent from the proxy (404/410): recorded, no version. Transient listing failure: skipped this run, stored data kept.
- Checkpoint after each level: indexes of modules with new versions (carrying their stored `used_by`) and the catalog. A killed run resumes from there.

## Behavior

- Crawl state = the catalog plus each module's `@index.json` (versions, time, stats, `same_as_previous`). A version listed there is never recomputed or rewritten.
- Per-version reads per run: the previous release of each new version (diff) and the latest version of each computed module (used_by). Never every stored file.
- Index missing or unreadable for a catalogued module: recovery only. The CDN cannot list keys, so every version the proxy lists is checked with one HEAD; a stored file is adopted, not recomputed. A listed version absent from the index gets the same check. A module absent from the catalog is computed from scratch (uploads of existing files are skipped by HEAD).
- Immutable objects (per-version files): upload only if the CDN does not have them (HEAD). Mutable (index, catalog, compare, advisories, retractions, feed, sitemaps, stats): read once through the CDN, uploaded only if the sha256 of the plain bytes differs. A copy older than the 5 min edge TTL of mutable files can only cause one extra, harmless upload.
- A key written during the run is remembered in memory and never read back over HTTP (the CDN may still serve a cached 404 or an older copy). Reading one anyway is an error.
- Every data object: gzip, `Content-Encoding: gzip`, `sha256` metadata of the plain bytes. Gzip is deterministic.
- Raw cache (`v1/modules/<esc-module>/@v/<esc-version>.mod|.info`, next to the `.json` of the same version): read through the CDN first, proxy.golang.org on miss, never changed. A CDN 404 on a file that exists (cached before it was written) is treated as a miss: fetched from the proxy and put again, same bytes, so the overwrite is harmless. Uncompressed, proxy bytes, public and immutable; content types `text/plain; charset=utf-8` and `application/json`. Dependency-only versions have no `.json`. Key built by `rawKey` on top of `versionFileKey`.
- Roots: stable versions from `/@v/list` (no pre-release, no pseudo-version, `+incompatible` allowed). Empty list: stable `/@latest` only.
- Diff: previous release of the same semver major, latest by proxy publish time strictly before this one. A transient `.info` failure aborts the version (no wrong diff frozen); retried next run.
- A transient fetch error (5xx, timeout, 429 after retries) writes no per-version file. A permanent one (404, 410, malformed go.mod) goes into `errors`.
- Layout: ranks = depth, max depth 2, max 40 per rank, `truncated` when anything is dropped. Nodes unreachable through selected edges get depth = deepest + 1.
- `used_by`: computed modules whose latest version selects the module; first 1,000 by module plus `used_by_count`.
- Advisories and retractions cover every catalog module. OSV is queried per module without version (all advisories of the package); GO-/GHSA- alias groups are deduped globally (smallest `GO-` id, else smallest); withdrawn dropped. `last_affected` ranges become unfixed (`""`).
- Retractions: `retract` of the `@latest` go.mod of every module. A transient failure keeps the old file and fails the run. OSV/retraction failure never deletes or truncates the published file; the run fails after publishing everything else.
- `same_as_previous` = has a previous release and empty diff. Those versions are left out of sitemaps. `recent.xml` covers the last 90 days.
- `compare.json`: pairs of `compare.txt` whose two modules are computed, ordered A < B, sorted.
- A crash may leave a stray `.tmp-*` file in a local store. The crawler deletes them at startup (logged).
- Scaling: index rows of all modules are held in memory, and each run reads one version file per computed module (used_by) and lists every catalog module on the proxy. All reads cross the CDN: slower than direct storage reads, free of storage API fees.

## S3 client choice

- Chosen: `aws-sdk-go-v2/service/s3`. Compared with `minio-go/v7` and `aws-sdk-go` v1.
- aws-sdk-go v1: archived, end of life since 2025-07. Rejected.
- minio-go v7 (v7.4.1): active, simple API, but pulls 20 modules and a 9.5 MB binary for this use (measured with a one-call program), and its default checksum/trailer behavior against third-party S3 services could not be verified offline.
- aws-sdk-go-v2 (s3 v1.119): pushed daily, 12 modules and 8.1 MB for the same program, official client, explicit checksum switches (`S3_CHECKSUM_MODE`).
- Not tested against a real service (no credentials in dev): the first CI run is the integration test.

## MVS v1 limitations

- Unpruned: walks every reachable `(path, version)`; no go >= 1.17 graph pruning. Result may be a superset of `go list -m all`.
- Root `replace` and `exclude` ignored. Non-root ones ignored, as Go does.
- Requirements on the root module path are ignored (root version fixed); edges to the root are kept.
- Requirements with invalid semver are dropped.
- Dependency `.info` files are fetched only for versions the walk computes (as module versions), not for every graph node.

## Layout

- `main.go` flags, env, store selection. `reader_http.go` CDN reader. `crawl.go` types and `Run`. `walk.go` frontier walk, state loading. `versions.go` per-version build. `publish.go` indexes, catalog, feed, stats.
- `mvs.go` resolver. `fetcher.go` go.mod/.info source backed by the raw cache files.
- `storage.go` Reader/Writer/Store interfaces, keys, `Publisher` (gzip, sha256, skip rules). `store_local.go`, `store_s3.go` implementations.
- `schema.go` wire types (field order = key order). `build.go` per-version/index/feed assembly. `layout.go` depth, layout, previous release, diff. `compare.go` compare pairs.
- `advisories.go`, `dedupe.go`, `osv.go` OSV. `retractions.go`. `sitemaps.go`. `stats.go` counters and crawl stats file.
- `proxy.go` GOPROXY client. `httpx.go` retry/backoff.
- Tests: `fakes3_test.go` in-process S3, `golden_test.go` + `testdata/golden/` byte-exact files and determinism, `walk_test.go` fixed point and caps.
