import { describe, expect, it } from 'vitest';
import { moduleDescription, moduleJsonLd, moduleTitle } from '../src/lib/seo';
import { countAdvisories, distinctVulnCount, summarizeVulns } from '../src/lib/stats';
import type { Graph, Osv, RootModule, Vuln } from '../src/lib/types';

const vuln = (id: string, aliases: string[]): Vuln => ({ id, summary: `summary ${id}`, aliases, fixed: '' });

describe('advisory dedupe by aliases', () => {
  it('merges a GO- entry and a GHSA- entry that alias each other', () => {
    expect(countAdvisories([vuln('GO-2022-1', ['CVE-2022-1', 'GHSA-aaaa']), vuln('GHSA-aaaa', ['CVE-2022-1'])])).toBe(1);
  });

  it('merges through a chain of shared aliases, whatever the order', () => {
    const a = vuln('GO-1', ['CVE-1']);
    const b = vuln('GHSA-1', ['CVE-1', 'CVE-2']);
    const c = vuln('GHSA-2', ['CVE-2']);
    expect(countAdvisories([a, b, c])).toBe(1);
    expect(countAdvisories([c, b, a])).toBe(1);
  });

  it('keeps unrelated advisories apart', () => {
    expect(countAdvisories([vuln('GO-1', ['CVE-1']), vuln('GO-2', ['CVE-2'])])).toBe(2);
  });

  it('counts an alias pair once in a graph summary and shows one row per module', () => {
    const osv: Osv = {
      fetched: 'x',
      vulns: new Map([
        ['GO-1', vuln('GO-1', ['GHSA-1'])],
        ['GHSA-1', vuln('GHSA-1', ['GO-1'])],
      ]),
      versions: new Map([['v1.0.0', ['GO-1', 'GHSA-1']]]),
    };
    const graph: Graph = {
      go: '',
      nodes: [
        { path: 'root', version: 'v1.0.0' },
        { path: 'dep', version: 'v1.0.0' },
      ],
      edges: [[0, 1]],
      errors: [],
    };
    const summary = summarizeVulns(graph, () => osv);
    expect(summary.moduleCount).toBe(1);
    expect(summary.dependencyCount).toBe(1);
    expect(summary.hits).toHaveLength(2); // one per module@version
    expect(distinctVulnCount(summary)).toBe(1); // same advisory in both
  });
});

describe('SEO text stays neutral about vulnerabilities', () => {
  const module: RootModule = {
    path: 'github.com/example/mod',
    rank: 0,
    releases: [],
    latest: {
      version: 'v1.0.0',
      time: '2024-01-01T00:00:00Z',
      stats: { direct: 2, total: 7, maxDepth: 3 },
      vulnCount: 4,
    },
    latestGraph: { go: '1.21', nodes: [{ path: 'github.com/example/mod', version: 'v1.0.0' }], edges: [], errors: [] },
    vulns: {
      hits: [1, 2, 3, 4].map((i) => ({
        vuln: vuln(`GO-2024-000${i}`, []),
        modulePath: 'golang.org/x/text',
        moduleVersion: 'v0.3.0',
        scope: 'dependency' as const,
      })),
      moduleCount: 0,
      dependencyCount: 4,
      unchecked: 0,
    },
  };

  it('description, title and JSON-LD description carry no vulnerability wording or count', () => {
    const texts = [moduleDescription(module), moduleTitle(module), String(moduleJsonLd(module)['description'])];
    for (const text of texts) {
      expect(text).not.toMatch(/vulnerab|advisor|\b4 known\b/i);
    }
    expect(moduleDescription(module)).toContain('2 modules directly and 7 modules in total');
  });
});
