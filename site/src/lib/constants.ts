/** Public origin; canonical URLs, sitemap and OG tags must be absolute. */
export const SITE_URL = 'https://go-mod-graph.samber.dev';

export const SITE_NAME = 'Go Module Graph';

/** Build-time default; CI overrides it with DATA_DIR=../data (same value, kept explicit). */
export const DEFAULT_DATA_DIR = '../data';

/** OG/Twitter image already shipped by the SPA; reused so no binary is duplicated. */
export const OG_IMAGE_URL = `${SITE_URL}/overview.png`;

/** Query parameter the SPA reads to preload a module (app/src/App.tsx: params.get('mod')). */
export const APP_MODULE_PARAM = 'mod';

/** Query parameter the SPA reads to preload a version. */
export const APP_VERSION_PARAM = 'version';

/** Graph schema this site understands; the contract says bump only on breaking change. */
export const SUPPORTED_GRAPH_SCHEMA = 1;

/** Index of the root module in graph.json nodes (contract: nodes[0] is always the root). */
export const ROOT_NODE_INDEX = 0;

/** Marker Go appends to pre-modules major versions; it is not part of semver ordering. */
export const INCOMPATIBLE_SUFFIX = '+incompatible';

/** Escape marker used by golang.org/x/mod/module.EscapePath for uppercase letters. */
export const ESCAPE_MARKER = '!';

/** File names of the data contract. */
export const DATA_FILES = {
  seeds: 'seeds.txt',
  compare: 'compare.txt',
  versionDir: '@v',
  osv: '@osv.json',
  graph: 'graph.json',
  info: 'info.json',
} as const;

/**
 * Rendered-graph caps. A 1,000-node SVG is unreadable and slow to lay out at
 * build time; depth 2 shows the shape of the tree, the node cap bounds the size.
 */
export const GRAPH_MAX_DEPTH = 2;
export const GRAPH_MAX_NODES = 60;

/** Layout geometry in SVG user units, tuned so a typical module path fits one line. */
export const GRAPH_NODE_HEIGHT = 28;
export const GRAPH_NODE_PADDING_X = 10;
export const GRAPH_CHAR_WIDTH = 7; // monospace 12px glyph advance, rounded up
export const GRAPH_RANK_SEPARATION = 70;
export const GRAPH_NODE_SEPARATION = 12;
export const GRAPH_MARGIN = 16;
export const GRAPH_LABEL_MAX_CHARS = 38; // keeps nodes under ~280 units wide

/** Version-history chart geometry. */
export const CHART_WIDTH = 640;
export const CHART_HEIGHT = 160;
export const CHART_PADDING = 28;

/** Badge geometry (shields.io "flat" proportions). */
export const BADGE_HEIGHT = 20;
export const BADGE_CHAR_WIDTH = 6.6; // Verdana 11px average advance
export const BADGE_TEXT_PADDING = 10;
export const BADGE_LABEL = 'deps';
export const BADGE_LABEL_COLOR = '#555555';
/** White text on this teal has a 4.9:1 contrast ratio (WCAG AA). */
export const BADGE_VALUE_COLOR = '#007D9C';

/** pkg.go.dev hosts docs for every public Go module; used for non-root deps. */
export const PKG_GO_DEV = 'https://pkg.go.dev';

/** Vulnerability database page for a Go vulnerability ID. */
export const VULN_DB_URL = 'https://pkg.go.dev/vuln';

/** Cross-link cap so a popular module does not render hundreds of links. */
export const USED_BY_MAX = 50;

/** Hard limit documented in the spec: Cloudflare free tier allows 20,000, we keep headroom. */
export const MAX_OUTPUT_FILES = 5000;

/** Reachability analysis tool: our counts are version-based only, so we point readers to it. */
export const GOVULNCHECK_URL = 'https://go.dev/doc/tutorial/govulncheck';

/** Honest label for vulnerability counts (MVS-selected versions, no reachability analysis). */
export const VULN_LABEL = 'Known advisories in selected dependency versions';
export const VULN_LABEL_SHORT = 'Advisories';
