import { describe, expect, it } from 'vitest';
import { parseGraph, parseOsv } from '../src/lib/parse';
import { bfsDepths, computeStats, summarizeVulns } from '../src/lib/stats';
import type { Graph } from '../src/lib/types';

const graph = (nodes: string[], edges: [number, number][]): Graph => ({
  go: '',
  nodes: nodes.map((path) => ({ path, version: 'v1.0.0' })),
  edges,
  errors: [],
});

describe('stats', () => {
  it('counts direct, total and max depth (BFS from node 0)', () => {
    // 0 -> 1 -> 2 -> 3 and 0 -> 3 (shortcut): node 3 is at BFS depth 1, so max depth is 2.
    const g = graph(['r', 'a', 'b', 'c'], [[0, 1], [0, 3], [1, 2], [2, 3]]);
    expect(bfsDepths(g)).toEqual([0, 1, 2, 1]);
    expect(computeStats(g)).toEqual({ direct: 2, total: 3, maxDepth: 2 });
  });

  it('computes the depth of a chain', () => {
    const g = graph(['r', 'a', 'b', 'c', 'd'], [[0, 1], [1, 2], [2, 3], [3, 4]]);
    expect(computeStats(g)).toEqual({ direct: 1, total: 4, maxDepth: 4 });
  });

  it('terminates on cycles', () => {
    const g = graph(['r', 'a', 'b'], [[0, 1], [1, 2], [2, 1], [2, 0]]);
    expect(computeStats(g)).toEqual({ direct: 1, total: 2, maxDepth: 2 });
  });

  it('handles a module without dependencies', () => {
    expect(computeStats(graph(['r'], []))).toEqual({ direct: 0, total: 0, maxDepth: 0 });
  });

  it('does not count duplicate edges twice', () => {
    expect(computeStats(graph(['r', 'a'], [[0, 1], [0, 1]])).direct).toBe(1);
  });
});

describe('vulnerabilities', () => {
  const osv = parseOsv(
    'x.json',
    JSON.stringify({
      fetched: '2026-01-01T00:00:00Z',
      vulns: { 'GO-1': { summary: 's', aliases: [], fixed: 'v1.0.1' } },
      versions: { 'v1.0.0': ['GO-1'] },
    }),
  );

  it('separates module and dependency hits and reports unchecked modules', () => {
    const g = graph(['root', 'dep', 'other'], [[0, 1], [0, 2]]);
    const summary = summarizeVulns(g, (path) => (path === 'dep' || path === 'root' ? osv : undefined));
    expect(summary.moduleCount).toBe(1);
    expect(summary.dependencyCount).toBe(1);
    expect(summary.unchecked).toBe(1);
    expect(summary.hits.map((h) => h.scope)).toEqual(['module', 'dependency']);
  });

  it('ignores vulnerabilities of other versions', () => {
    const g: Graph = { ...graph(['root'], []), nodes: [{ path: 'root', version: 'v1.0.1' }] };
    expect(summarizeVulns(g, () => osv).hits).toEqual([]);
  });
});

describe('parsers', () => {
  it('rejects edges pointing outside the node list and names the file', () => {
    const text = JSON.stringify({ v: 1, go: '', nodes: [['a', 'v1.0.0']], edges: [[0, 5]] });
    expect(() => parseGraph('data/x/graph.json', text)).toThrow(/data\/x\/graph\.json: edges\[0\]/);
  });

  it('rejects an unsupported schema version', () => {
    expect(() => parseGraph('g.json', JSON.stringify({ v: 2, nodes: [], edges: [] }))).toThrow(/unsupported schema version/);
  });

  it('rejects malformed JSON with the file name', () => {
    expect(() => parseGraph('g.json', '{nope')).toThrow(/g\.json: malformed JSON/);
  });

  it('rejects an osv entry that references an unknown vulnerability', () => {
    const text = JSON.stringify({ fetched: 'x', vulns: {}, versions: { 'v1.0.0': ['GO-9'] } });
    expect(() => parseOsv('o.json', text)).toThrow(/GO-9 which has no entry/);
  });
});
