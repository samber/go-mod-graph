# site/

Astro static site (TypeScript strict). Reads `../data` at build, emits SEO pages. Zero client JS (except analytics tags copied from `app/index.html`). Never emits `/index.html`: the SPA in `app/` owns `/`.

## Commands

- Install: `npm ci`
- Build: `DATA_DIR=../data npm run build` → `dist/` (`DATA_DIR` default `../data`)
- Build on fixtures: `DATA_DIR=./test-fixtures/data npm run build`
- Preview: `npm run preview` (daemon; stop with `npx astro preview stop`)
- Sandbox: set `ASTRO_TELEMETRY_DISABLED=1` when `$HOME` is not writable.

## Gates (all must pass)

- `npm run lint` (eslint, typescript-eslint, eslint-plugin-astro)
- `npx tsc --noEmit`
- `npm run check` (astro check, covers `.astro` files)
- `npm test` (vitest, unit tests in `tests/`, fixtures in `test-fixtures/data`)
- Optional real-data smoke test: `REAL_DATA_DIR=<path to data> npm test` (skipped otherwise, not in CI)
- `npm run check:dist` after a build: fails on `<script type="module">`, Astro islands, `dist/index.html`, missing title/description/canonical, >5000 files

## Data contract

- Source of truth: "Data contract" section of the static SEO pages spec. Summary: `data/seeds.txt`, `data/compare.txt`, `data/<escaped-module>/@v/<escaped-version>/{go.mod,info.json,graph.json}`, `data/<escaped-module>/@osv.json`.
- Loader: `src/lib/load.ts` (IO), `src/lib/parse.ts` (validation), `src/lib/stats.ts` (direct, total, max depth = BFS levels from node 0, vulns).
- Missing or malformed required file → build fails naming the file.
- Documented optional cases: no `compare.txt`; seed with no crawled version (warn, page skipped); version dir without `graph.json` (crawl in progress, ignored); missing `@osv.json` (shown as "not checked", never "no vulnerabilities"); pre-release dirs ignored.

## Pages

- `/m/<module>/` module page (latest stable version): stats, static SVG graph (dagre, depth ≤ 2, ≤ 60 nodes), dep lists, vulns, version history + chart, used by, compare links, badge snippets, JSON-LD.
- `/top/` ranked hub, linked from every page.
- `/compare/<a>-vs-<b>/` from `compare.txt`; slugs from `src/lib/slug.ts` (unique, order-independent, tested).
- Vuln counts mean "known advisories in selected dependency versions" (MVS versions, no reachability, GO-/GHSA-/CVE alias pairs merged). Keep them out of title, meta description and JSON-LD; link govulncheck.
- `/badge/<module>.svg` shields-style "deps | N".
- `/404.html` (noindex), `/sitemap.xml` (all pages + `/`).

## Conventions

- `type` only, no `interface`. No magic values: named constants in `src/lib/constants.ts` with a justification.
- Pure logic in `src/lib/*.ts`, tested; `.astro` files only render.
- `public/logo.svg` is a byte copy of `app/public/logo.svg` (identical on deploy overlay).
- SPA deep link: `/?mod=<module>&version=<version>` (see `app/src/App.tsx`).
