import { describe, expect, it } from 'vitest';
import { layoutGraph, renderGraphSvg } from '../src/lib/graph-svg';
import { loadDataset } from '../src/lib/load';
import { comparePages, renderSitemap, sitemapEntries } from '../src/lib/pages';

/**
 * Smoke test against a real crawl. Opt-in, not run in CI:
 *   REAL_DATA_DIR=/path/to/data npm test
 */
const realDataDir = process.env['REAL_DATA_DIR'];

describe.skipIf(realDataDir === undefined || realDataDir === '')('real data smoke test', () => {
  // Lazy: describe bodies run even when skipped, and the directory may be unset.
  let cached: ReturnType<typeof loadDataset> | undefined;
  const getReal = () => (cached ??= loadDataset(realDataDir as string));

  it('loads at least one root module', () => {
    const dataset = getReal();
    expect(dataset.modules.length).toBeGreaterThan(0);
  });

  it('has consistent stats and renders every graph', () => {
    for (const m of getReal().modules) {
      expect(m.latest.stats.total).toBe(m.latestGraph.nodes.length - 1);
      expect(m.latest.stats.direct).toBeLessThanOrEqual(m.latest.stats.total);
      const svg = renderGraphSvg(layoutGraph(m.latestGraph), m.path, m.path);
      expect(svg).not.toContain('NaN');
    }
  });

  it('builds unique comparison slugs and a sitemap entry per page', () => {
    const dataset = getReal();
    const pages = comparePages(dataset);
    expect(new Set(pages.map((p) => p.slug)).size).toBe(pages.length);
    expect(renderSitemap(sitemapEntries(dataset)).match(/<url>/g)).toHaveLength(2 + dataset.modules.length + pages.length);
  });
});
