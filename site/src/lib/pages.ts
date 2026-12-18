import { formatDate } from './analysis';
import { absolute, comparePagePath, modulePagePath, topPath } from './urls';
import { buildSlugs, compareSlug } from './slug';
import { xmlEscape } from './svg';
import type { Dataset, RootModule } from './types';

export type ComparePage = { slug: string; a: RootModule; b: RootModule };

/** Comparison pages with unique slugs. Two pairs mapping to one URL is a data error, never silently dropped. */
export function comparePages(dataset: Dataset): ComparePage[] {
  const slugs = buildSlugs(dataset.modules.map((m) => m.path));
  const seen = new Map<string, string>();
  return dataset.pairs.map(({ a, b }) => {
    const slug = compareSlug(slugs, a, b);
    const previous = seen.get(slug);
    if (previous !== undefined) {
      throw new Error(`comparisons "${previous}" and "${a} ${b}" produce the same URL slug ${slug}`);
    }
    seen.set(slug, `${a} ${b}`);
    return { slug, a: dataset.byPath.get(a) as RootModule, b: dataset.byPath.get(b) as RootModule };
  });
}

export type SitemapEntry = { path: string; lastmod?: string };

const latestDate = (...modules: RootModule[]) =>
  formatDate(modules.map((m) => m.latest.time).sort().reverse()[0] as string);

/** Every indexable URL: the SPA root, hub, module pages, comparisons. Badges are assets, not pages. */
export function sitemapEntries(dataset: Dataset): SitemapEntry[] {
  return [
    { path: '/' },
    { path: topPath(), ...(dataset.modules.length > 0 ? { lastmod: latestDate(...dataset.modules) } : {}) },
    ...dataset.modules.map((m) => ({ path: modulePagePath(m.path), lastmod: latestDate(m) })),
    ...comparePages(dataset).map((c) => ({ path: comparePagePath(c.slug), lastmod: latestDate(c.a, c.b) })),
  ];
}

export function renderSitemap(entries: readonly SitemapEntry[]): string {
  const urls = entries
    .map(
      (e) =>
        `  <url>\n    <loc>${xmlEscape(absolute(e.path))}</loc>` +
        (e.lastmod === undefined ? '' : `\n    <lastmod>${e.lastmod}</lastmod>`) +
        `\n  </url>`,
    )
    .join('\n');
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${urls}\n</urlset>\n`;
}
