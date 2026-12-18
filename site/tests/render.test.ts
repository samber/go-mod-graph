import { describe, expect, it } from 'vitest';
import { renderBadge } from '../src/lib/badge';
import { renderVersionChart } from '../src/lib/chart-svg';
import { GRAPH_MAX_DEPTH, GRAPH_MAX_NODES, MAX_OUTPUT_FILES } from '../src/lib/constants';
import { checkDist } from '../src/lib/dist-check';
import { layoutGraph, renderGraphSvg, selectNodes, shortenLabel } from '../src/lib/graph-svg';
import { moduleDescription, moduleJsonLd, moduleTitle } from '../src/lib/seo';
import { bfsDepths } from '../src/lib/stats';
import type { Graph, Release, RootModule } from '../src/lib/types';
import { appGraphUrl, markdownBadge, modulePagePath } from '../src/lib/urls';

/** Star graph of `n` direct deps, each with one child, so depths 1 and 2 both exist. */
function wideGraph(n: number): Graph {
  const nodes = [{ path: 'root', version: 'v1.0.0' }];
  const edges: [number, number][] = [];
  for (let i = 1; i <= n; i++) {
    nodes.push({ path: `example.com/dep${String(i).padStart(3, '0')}`, version: 'v1.0.0' });
    edges.push([0, i]);
  }
  for (let i = 1; i <= n; i++) {
    nodes.push({ path: `example.com/leaf${String(i).padStart(3, '0')}`, version: 'v1.0.0' });
    edges.push([i, n + i]);
  }
  // depth-3 node that must never be drawn
  nodes.push({ path: 'example.com/deep', version: 'v1.0.0' });
  edges.push([n + 1, nodes.length - 1]);
  return { go: '1.21', nodes, edges, errors: [] };
}

const release = (version: string, total: number): Release => ({
  version,
  time: '2024-01-01T00:00:00Z',
  stats: { direct: 1, total, maxDepth: 1 },
  vulnCount: 0,
});

describe('badge', () => {
  it('renders a self-contained deps badge', () => {
    const svg = renderBadge(42);
    expect(svg).toContain('aria-label="deps: 42"');
    expect(svg).toContain('>deps<');
    expect(svg).toContain('>42<');
    expect(svg).not.toMatch(/<script|<image|href=|@import|url\(http/i);
  });

  it('widens with the number of digits', () => {
    const width = (s: string) => Number(/width="(\d+)"/.exec(s)?.[1]);
    expect(width(renderBadge(1234))).toBeGreaterThan(width(renderBadge(5)));
  });
});

describe('graph svg', () => {
  it('caps depth and node count', () => {
    const g = wideGraph(100);
    const selected = selectNodes(g);
    const depths = bfsDepths(g);
    expect(selected.length).toBe(GRAPH_MAX_NODES);
    expect(Math.max(...selected.map((i) => depths[i] as number))).toBeLessThanOrEqual(GRAPH_MAX_DEPTH);
    expect(selected[0]).toBe(0); // root always first
  });

  it('never draws nodes deeper than the cap even when the graph is small', () => {
    const layout = layoutGraph(wideGraph(3));
    expect(layout.nodes.map((n) => n.title)).not.toContain('example.com/deep@v1.0.0');
    expect(layout.shown).toBe(7);
    expect(layout.total).toBe(8);
  });

  it('is deterministic and escapes labels', () => {
    const g: Graph = {
      go: '',
      nodes: [
        { path: 'root', version: 'v1.0.0' },
        { path: 'example.com/<b>&"x', version: 'v1.0.0' },
      ],
      edges: [[0, 1]],
      errors: [],
    };
    const a = renderGraphSvg(layoutGraph(g), 't', 'd');
    const b = renderGraphSvg(layoutGraph(g), 't', 'd');
    expect(a).toBe(b);
    expect(a).not.toContain('<b>');
    expect(a).toContain('&lt;b&gt;&amp;&quot;x');
    expect(a).toContain('role="img"');
    expect(a).not.toMatch(/<script/);
  });

  it('shortens long labels keeping the tail', () => {
    const long = `github.com/${'a'.repeat(60)}/name`;
    const short = shortenLabel(long);
    expect(short.startsWith('…')).toBe(true);
    expect(short.endsWith('/name')).toBe(true);
    expect(short.length).toBeLessThan(long.length);
  });
});

describe('version chart', () => {
  it('needs two releases', () => {
    expect(renderVersionChart([release('v1.0.0', 3)], 't')).toBeUndefined();
  });

  it('plots one point per release and survives a flat series', () => {
    const svg = renderVersionChart([release('v1.0.0', 3), release('v1.1.0', 3), release('v1.2.0', 3)], 't') ?? '';
    expect(svg.match(/<circle/g)).toHaveLength(3);
    expect(svg).not.toContain('NaN');
  });
});

describe('seo helpers', () => {
  const module: RootModule = {
    path: 'github.com/samber/lo',
    rank: 0,
    releases: [release('v1.1.0', 3)],
    latest: { ...release('v1.1.0', 3), stats: { direct: 2, total: 3, maxDepth: 2 } },
    latestGraph: { go: '1.21', nodes: [{ path: 'github.com/samber/lo', version: 'v1.1.0' }], edges: [], errors: [] },
    vulns: { hits: [], moduleCount: 0, dependencyCount: 0, unchecked: 0 },
  };

  it('follows the title format of the spec', () => {
    expect(moduleTitle(module)).toBe('github.com/samber/lo dependencies (v1.1.0): 2 direct, 3 total | Go Module Graph');
  });

  it('describes the module and emits SoftwareSourceCode JSON-LD', () => {
    expect(moduleDescription(module)).toContain('2 modules directly and 3 modules in total');
    const ld = moduleJsonLd(module);
    expect(ld['@type']).toBe('SoftwareSourceCode');
    expect(ld['codeRepositoryUrl']).toBe('https://github.com/samber/lo');
    expect(ld['url']).toBe('https://go-mod-graph.samber.dev/m/github.com/samber/lo/');
  });

  it('builds the SPA link with the real parameter names', () => {
    expect(appGraphUrl('github.com/samber/lo', 'v1.1.0')).toBe('/?mod=github.com/samber/lo&version=v1.1.0');
    expect(modulePagePath('github.com/Azure/x')).toBe('/m/github.com/Azure/x/');
    expect(markdownBadge('github.com/samber/lo')).toContain('/badge/github.com/samber/lo.svg');
  });
});

describe('dist check', () => {
  const goodPage = (extra = '') =>
    `<!doctype html><title>t</title><meta name="description" content="d"><link rel="canonical" href="https://x.dev/a/">${extra}`;
  const notFound =
    '<title>t</title><meta name="description" content="d"><meta name="robots" content="noindex">';

  it('accepts a clean build', () => {
    expect(checkDist([{ path: 'a/index.html', html: goodPage() }, { path: '404.html', html: notFound }, { path: 'sitemap.xml' }])).toEqual([]);
  });

  it('rejects module scripts', () => {
    const failures = checkDist([{ path: 'a/index.html', html: goodPage('<script type="module" src="/x.js"></script>') }]);
    expect(failures.join()).toMatch(/a\/index\.html: contains <script type="module">/);
  });

  it('rejects Astro islands', () => {
    const failures = checkDist([{ path: 'a/index.html', html: goodPage('<astro-island uid="1"></astro-island>') }]);
    expect(failures.join()).toMatch(/Astro island/);
  });

  it('allows classic analytics scripts', () => {
    const html = goodPage('<script async src="https://www.googletagmanager.com/gtag/js?id=G-1"></script><script>window.dataLayer=[]</script>');
    expect(checkDist([{ path: 'a/index.html', html }])).toEqual([]);
  });

  it('rejects index.html at the root (the SPA owns /)', () => {
    expect(checkDist([{ path: 'index.html', html: goodPage() }]).join()).toMatch(/dist\/index\.html exists/);
  });

  it('rejects pages without canonical or description, and a 404 without noindex', () => {
    const failures = checkDist([
      { path: 'a/index.html', html: '<title>t</title>' },
      { path: '404.html', html: '<title>t</title><meta name="description" content="d">' },
    ]).join('\n');
    expect(failures).toMatch(/a\/index\.html: missing meta description/);
    expect(failures).toMatch(/a\/index\.html: missing canonical link/);
    expect(failures).toMatch(/404\.html: missing noindex/);
  });

  it('rejects too many files', () => {
    const files = Array.from({ length: MAX_OUTPUT_FILES + 1 }, (_, i) => ({ path: `f${i}.svg` }));
    expect(checkDist(files).join()).toMatch(/exceeds/);
  });
});
