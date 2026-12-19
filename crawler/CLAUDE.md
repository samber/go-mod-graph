# crawler

- Purpose: weekly Go CLI. Fetches go.mod/.info from GOPROXY, runs unpruned MVS, queries OSV, publishes the v1 data API.
- Output: Backblaze B2 (S3 API) data bucket + private raw-cache bucket. Never git: `data/` is gone from the repo.
- Own Go module: `github.com/samber/go-mod-graph/crawler`. Deps: `golang.org/x/mod`, `aws-sdk-go-v2` (S3), testify (tests only).
- Schema: binding contract in `docs/specs/data-schema-v1.md` (paths, key order, sorting, gzip, sha256 metadata). Spec: `docs/specs/programmatic-seo-ssr.md`.

## Commands

- Crawl to a local dir: `cd crawler && go run . -seeds seeds.txt -out /tmp/out` (writes `<out>/data` and `<out>/raw`).
- Crawl to B2: set the env vars below, then `go run . -seeds seeds.txt`.
- No `-out` and no B2 variable: local `./out` (git-ignored).
- Flags: `-seeds` (default `seeds.txt`), `-out`, `-concurrency` (8), `-max-new-versions` (0 = unlimited), `-skip-osv`, `-proxy`, `-osv`, `-site-url`.
- Exit non-zero on setup error, cancellation, storage failure, or incomplete OSV/retraction refresh. Per-version fetch errors are logged, not fatal.
- Seeds from deps.dev: `scripts/top-seeds.sql` (BigQuery, run manually, never in CI).
- Update golden files after an intended output change: `go test -run TestGoldenFiles -update`, then review the diff.

## Environment (B2)

- `B2_S3_ENDPOINT`: S3 endpoint host or URL (`s3.<region>.backblazeb2.com`). Region derived from it.
- `B2_S3_REGION`: optional, for non-B2 endpoints.
- `B2_KEY_ID`, `B2_APP_KEY`: write key. Never logged; redacted from S3 error messages.
- `B2_DATA_BUCKET`, `B2_RAW_BUCKET`: bucket names. Never hardcoded, never logged.
- All five set: S3. None set: local. Partial: error listing variable names only.

## Gates

Run all before commit:

- `cd crawler && test -z "$(gofmt -l .)"`
- `go vet ./...`
- `go test -race -count=1 ./...` (no network: fake proxy, fake OSV, in-process fake S3, all `httptest`)
- `golangci-lint run ./...`

## Behavior

- Crawl state = each seed's `@index.json` (versions, time, stats, `same_as_previous`). A version listed there is never recomputed or rewritten.
- Per-version reads per run: the previous release of each new version (diff) and the latest version of each seed (used_by). Never every stored file: cost is O(new versions + seeds).
- Index missing or unreadable: list the `@v/` keys and read those files once to rebuild it (recovery only). A listed version absent from the index gets one HEAD; a stored file is adopted, not recomputed.
- `v1/state/modules.json`: crawler state, sorted set of every module seen as a node. Drives OSV and retraction queries without reading old files. Lost: rebuilt once from stored files.
- A seed whose proxy listing fails keeps its stored releases in feed and sitemaps.
- Immutable objects (per-version files): upload only if absent. Mutable (index, advisories, retractions, feed, sitemaps, stats): upload only if `sha256` metadata differs.
- Every data object: gzip, `Content-Encoding: gzip`, `sha256` metadata of the plain bytes. Gzip is deterministic.
- Raw cache (`<esc-module>/@v/<esc-version>.mod|.info`): raw bucket first, proxy.golang.org on miss, never overwritten.
- Roots: stable versions from `/@v/list` (no pre-release, no pseudo-version, `+incompatible` allowed). Empty list: stable `/@latest` only.
- Diff: previous release of the same semver major, latest by proxy publish time strictly before this one. A transient `.info` failure aborts the version (no wrong diff frozen); retried next run.
- A transient fetch error (5xx, timeout, 429 after retries) writes no per-version file. A permanent one (404, 410, malformed go.mod) goes into `errors`.
- Layout: ranks = depth, max depth 2, max 40 per rank, `truncated` when anything is dropped. Nodes unreachable through selected edges (their requirer lost the selection) get depth = deepest + 1.
- Advisories: OSV queried per module (no version: all advisories of the package) for every module in the set; GO-/GHSA- alias groups deduped globally (smallest `GO-` id, else smallest); withdrawn dropped. `last_affected` ranges become unfixed (`""`), since the schema has no inclusive bound.
- Retractions: `retract` of the `@latest` go.mod of every node module. A transient failure keeps the old file and fails the run.
- OSV/retraction failure never deletes or truncates the published file; the run fails after publishing everything else.
- `same_as_previous` = has a previous release and empty diff. Those versions are left out of sitemaps.
- A crash may leave a stray `.tmp-*` file in a local store. The crawler deletes them at startup (logged).
- Scaling limit: index and feed rows of all seeds are held in memory; `@index.json` of one module grows with its versions.

## S3 client choice

- Chosen: `aws-sdk-go-v2/service/s3`. Compared with `minio-go/v7` and `aws-sdk-go` v1.
- aws-sdk-go v1: archived, end of life since 2025-07. Rejected.
- minio-go v7 (v7.4.1): active, simple API, but pulls 20 modules and a 9.5 MB binary for this use (measured with a one-call program), and its default checksum/trailer behavior on B2 could not be verified offline.
- aws-sdk-go-v2 (s3 v1.119): pushed daily, 12 modules and 8.1 MB for the same program, official client, B2 docs name AWS SDKs among supported tools. Pitfall: since 2025 it adds CRC trailer checksums that B2 may reject: the store sets `RequestChecksumCalculation` and `ResponseChecksumValidation` to `WhenRequired`.
- Not tested against real B2 (no credentials in dev): first CI run is the integration test.

## MVS v1 limitations

- Unpruned: walks every reachable `(path, version)`; no go >= 1.17 graph pruning. Result may be a superset of `go list -m all`.
- Root `replace` and `exclude` ignored. Non-root ones ignored, as Go does.
- Requirements on the root module path are ignored (root version fixed); edges to the root are kept.
- Requirements with invalid semver are dropped.
- Missing dep `.info` (404) is logged, not recorded.

## Layout

- `main.go` flags, env, store selection. `crawl.go` orchestration. `mvs.go` resolver. `fetcher.go` raw-cache-backed go.mod/.info source.
- `storage.go` Store interface, keys, `Publisher` (gzip, sha256, skip rules). `store_local.go`, `store_s3.go` implementations.
- `schema.go` wire types (field order = key order). `build.go` per-version/index/feed assembly. `layout.go` depth, layout, previous release, diff.
- Tests: `TestCrawlOneNewVersionReadsOnlyConstantPerVersionFiles` counts per-version reads through a wrapping store.
- `advisories.go`, `dedupe.go`, `osv.go` OSV. `retractions.go`. `sitemaps.go`. `stats.go` counters and crawl stats file.
- `proxy.go` GOPROXY client. `httpx.go` retry/backoff.
- Tests: `fakes3_test.go` in-process S3, `golden_test.go` + `testdata/golden/` byte-exact files and determinism.
