# Merge the SPA and the SSR pages into one site

Status: draft, awaiting approval. Size: small project (about 1 to 2 days).

## Intent

The repo serves two front ends from one Go binary: the React SPA at `/` (search and interactive graph) and the SSR SEO pages (`/m/`, `/top/`, `/feed/`, `/compare/`). Visitors experience two sites. The goal is one consistent UX: one navbar, one footer, one theme, with natural navigation between the graph and the SEO pages.

## Goals

- One source of truth for the site chrome (navbar, footer, theme toggle, head tags).
- Every SSR page links to the interactive graph for its module (`/?module=<path>`).
- The SPA navbar and footer are the same markup as SSR pages, with no hand-synced copy.
- Existing URLs keep working, including `/?module=` links.

## Non-goals

- No rewrite of SSR pages in React.
- No inline graph on module pages (decided: link out).
- No new routes. `/` stays search plus graph.

## Anti-goals

- Adding client JS to SSR pages beyond the theme script.
- Breaking the SEO spec (`docs/specs/programmatic-seo-ssr.md`): CSS under 10 KB, CSP `script-src 'self'`, deterministic output.

## Constraints

- `app/index.html` is a static Vite entry. Chrome markup currently lives there and in `server/internal/pages/templates/chrome.gohtml`, kept equal by a test.
- Hashed `/assets/` URLs only for assets referenced by SSR pages.

## Approaches considered

1. Link-bridge: cross-links only, two chromes stay. Cheapest, leaves duplication.
2. SSR shell plus graph island: `chrome.gohtml` becomes the single chrome source; the server renders `/` by injecting the SPA entry into that shell. **Picked.**
3. Full SPA with hydration: rewrite SSR pages in React. Breaks the no-JS design and the SEO spec.

## Design (your call: approach 2, scoped down)

1. Make `chrome.gohtml` the only chrome. Vite builds `app/index.html` with placeholder slots (`<!--chrome:head-->`, `<!--chrome:nav-->`, `<!--chrome:footer-->`).
2. The `spa` package renders `/` by filling those slots from the same templates SSR uses, then serves it with the current cache headers (`index.html` `max-age=300`, ETag by body hash).
3. Delete the duplicate chrome from `app/index.html` and the markup-equality test. Keep the CSS copy test.
4. Add a "Graph" link and a per-module "Open interactive graph" button to SSR pages, pointing to `/?module=<path>` (and `@version` when on a version page). Add "Top" and "Recent" links inside the SPA empty state.
5. Navbar `aria-current` is set by the server for `/` too (Interactive).
6. Update `CLAUDE.md`, `server/CLAUDE.md`, `app/CLAUDE.md`.

## Open points left to the builder

- Exact slot syntax and how Vite output is post-processed (read built `index.html` at embed time vs at build time).
- Whether the SPA `#nav-actions` mount point survives unchanged.

## Gates

`cd server && gofmt -l . && go vet ./... && go test -race -count=1 ./... && golangci-lint run ./...`, then `cd app && npm run lint && npm test && npm run build`, then `make build`.
