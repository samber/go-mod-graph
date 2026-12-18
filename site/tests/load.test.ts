import { cpSync, mkdirSync, mkdtempSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { describe, expect, it } from 'vitest';
import { compareDependencies, directDeps, indirectDeps, usedBy } from '../src/lib/analysis';
import { loadDataset, resolveDataDir } from '../src/lib/load';
import { comparePages, renderSitemap, sitemapEntries } from '../src/lib/pages';
import { DataError } from '../src/lib/parse';

const FIXTURES = resolve(__dirname, '../test-fixtures/data');
const noWarn = () => {};

/** Copy the fixture dataset to a temp dir so a test can corrupt it. */
function scratchCopy(): string {
  const dir = mkdtempSync(join(tmpdir(), 'seo-site-fixture-'));
  cpSync(FIXTURES, dir, { recursive: true });
  return dir;
}

describe('loadDataset (fixtures)', () => {
  const dataset = loadDataset(FIXTURES, noWarn);
  const lo = dataset.byPath.get('github.com/samber/lo');
  const azure = dataset.byPath.get('github.com/Azure/example-sdk');
  const widgets = dataset.byPath.get('example.com/widgets/v2');

  it('loads the three roots in seeds order, reading the escaped uppercase path', () => {
    expect(dataset.modules.map((m) => m.path)).toEqual([
      'github.com/samber/lo',
      'github.com/Azure/example-sdk',
      'example.com/widgets/v2',
    ]);
    expect(azure?.rank).toBe(1);
  });

  it('picks the latest stable version and sorts releases by semver', () => {
    expect(lo?.latest.version).toBe('v1.1.0');
    expect(lo?.releases.map((r) => r.version)).toEqual(['v1.0.0', 'v1.1.0']);
    expect(widgets?.latest.version).toBe('v2.1.0');
  });

  it('computes stats from the graph', () => {
    expect(lo?.latest.stats).toEqual({ direct: 2, total: 3, maxDepth: 2 });
    expect(azure?.latest.stats).toEqual({ direct: 3, total: 5, maxDepth: 3 });
    expect(widgets?.latest.stats).toEqual({ direct: 2, total: 3, maxDepth: 2 });
  });

  it('records the fetch error of the graph', () => {
    expect(azure?.latestGraph.errors).toEqual([{ path: 'example.com/gone', version: 'v1.0.0', reason: '404' }]);
  });

  it('attaches the vulnerability found in a dependency and counts it per release', () => {
    expect(widgets?.vulns.dependencyCount).toBe(1);
    expect(widgets?.vulns.moduleCount).toBe(0);
    expect(widgets?.vulns.hits[0]?.vuln.id).toBe('GO-2022-1059');
    expect(lo?.releases.map((r) => r.vulnCount)).toEqual([1, 0]);
    expect(lo?.vulns.hits).toEqual([]);
  });

  it('reports modules without @osv.json as unchecked, not as clean', () => {
    // widgets v2.1.0: x/net and x/sys have no @osv.json
    expect(widgets?.vulns.unchecked).toBe(2);
  });

  it('lists direct and indirect dependencies', () => {
    expect(directDeps(azure!.latestGraph).map((d) => d.path)).toEqual([
      'example.com/gone',
      'github.com/samber/lo',
      'golang.org/x/text',
    ]);
    expect(indirectDeps(azure!.latestGraph).map((d) => [d.path, d.depth])).toEqual([
      ['golang.org/x/exp', 2],
      ['golang.org/x/sys', 3],
    ]);
  });

  it('finds roots that use another root and shared dependencies', () => {
    const users = usedBy(dataset, 'github.com/samber/lo');
    expect(users.rows.map((r) => r.module.path)).toEqual(['github.com/Azure/example-sdk']);
    const diff = compareDependencies(lo!.latestGraph, widgets!.latestGraph);
    expect(diff.shared.map((s) => s.path)).toEqual(['golang.org/x/sys', 'golang.org/x/text']);
    expect(diff.onlyB.map((d) => d.path)).toEqual(['golang.org/x/net']);
    expect(diff.onlyA.map((d) => d.path)).toEqual(['golang.org/x/exp']);
  });

  it('builds comparison pages and a sitemap with every page plus the SPA root', () => {
    expect(comparePages(dataset).map((c) => c.slug)).toEqual(['lo-vs-widgets', 'example-sdk-vs-widgets']);
    const xml = renderSitemap(sitemapEntries(dataset));
    expect(xml).toContain('<loc>https://go-mod-graph.samber.dev/</loc>');
    expect(xml).toContain('<loc>https://go-mod-graph.samber.dev/top/</loc>');
    expect(xml).toContain('<loc>https://go-mod-graph.samber.dev/m/github.com/Azure/example-sdk/</loc>');
    expect(xml).toContain('<loc>https://go-mod-graph.samber.dev/compare/lo-vs-widgets/</loc>');
    expect(xml.match(/<url>/g)).toHaveLength(1 + 1 + 3 + 2);
  });
});

describe('loadDataset (broken data fails loudly)', () => {
  it('fails when seeds.txt is missing, accepts an empty one', () => {
    const dir = scratchCopy();
    writeFileSync(join(dir, 'seeds.txt'), '');
    writeFileSync(join(dir, 'compare.txt'), '');
    expect(loadDataset(dir, noWarn).modules).toEqual([]);
    expect(() => loadDataset(join(dir, 'nope'), noWarn)).toThrow(/seeds\.txt: required file is missing/);
  });

  it('fails on malformed graph.json and names the file', () => {
    const dir = scratchCopy();
    writeFileSync(join(dir, 'github.com/samber/lo/@v/v1.1.0/graph.json'), '{"v":1,');
    expect(() => loadDataset(dir, noWarn)).toThrow(DataError);
    expect(() => loadDataset(dir, noWarn)).toThrow(/v1\.1\.0\/graph\.json: malformed JSON/);
  });

  it('fails when graph.json exists without info.json', () => {
    const dir = scratchCopy();
    const versionDir = join(dir, 'github.com/samber/lo/@v/v1.0.0');
    renameSync(join(versionDir, 'info.json'), join(versionDir, 'info.json.bak'));
    expect(() => loadDataset(dir, noWarn)).toThrow(/v1\.0\.0\/info\.json: required file is missing/);
  });

  it('fails when info.json disagrees with its directory', () => {
    const dir = scratchCopy();
    writeFileSync(join(dir, 'github.com/samber/lo/@v/v1.0.0/info.json'), '{"Version":"v9.9.9","Time":"2024-01-01T00:00:00Z"}');
    expect(() => loadDataset(dir, noWarn)).toThrow(/does not match directory/);
  });

  it('fails on a comparison that references a non-seed module', () => {
    const dir = scratchCopy();
    writeFileSync(join(dir, 'compare.txt'), 'github.com/samber/lo github.com/not/a-seed\n');
    expect(() => loadDataset(dir, noWarn)).toThrow(/compare\.txt: github\.com\/not\/a-seed is not listed in seeds\.txt/);
  });

  it('fails on a duplicate comparison regardless of order', () => {
    const dir = scratchCopy();
    writeFileSync(
      join(dir, 'compare.txt'),
      'github.com/samber/lo example.com/widgets/v2\nexample.com/widgets/v2 github.com/samber/lo\n',
    );
    expect(() => loadDataset(dir, noWarn)).toThrow(/duplicate comparison/);
  });

  it('skips, with a warning, a seed that has no crawled data yet', () => {
    const dir = scratchCopy();
    const text = readFileSync(join(dir, 'seeds.txt'), 'utf8');
    writeFileSync(join(dir, 'seeds.txt'), `${text}example.com/not-crawled\n`);
    const warnings: string[] = [];
    const dataset = loadDataset(dir, (m) => warnings.push(m));
    expect(dataset.skipped).toEqual(['example.com/not-crawled']);
    expect(warnings.join('\n')).toMatch(/not-crawled/);
    expect(dataset.modules).toHaveLength(3);
  });

  it('ignores a version directory that has no graph.json yet (crawl in progress)', () => {
    const dir = scratchCopy();
    mkdirSync(join(dir, 'github.com/samber/lo/@v/v1.2.0'), { recursive: true });
    const dataset = loadDataset(dir, noWarn);
    expect(dataset.byPath.get('github.com/samber/lo')?.latest.version).toBe('v1.1.0');
  });
});

describe('resolveDataDir', () => {
  it('defaults to ../data and honours DATA_DIR', () => {
    expect(resolveDataDir({})).toBe(resolve('../data'));
    expect(resolveDataDir({ DATA_DIR: './test-fixtures/data' })).toBe(resolve('./test-fixtures/data'));
  });
});
