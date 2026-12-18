import { ROOT_NODE_INDEX, USED_BY_MAX } from './constants';
import { adjacency, bfsDepths } from './stats';
import type { Dataset, Graph, GraphNode, RootModule } from './types';

export type DepRow = GraphNode & { depth: number };

const byPath = (a: GraphNode, b: GraphNode) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0);

/** Modules the root requires directly, sorted by path. */
export function directDeps(graph: Graph): DepRow[] {
  const depths = bfsDepths(graph);
  const targets = new Set(adjacency(graph)[ROOT_NODE_INDEX]);
  return [...targets]
    .map((i) => ({ ...(graph.nodes[i] as GraphNode), depth: depths[i] as number }))
    .sort(byPath);
}

/** Transitive-only dependencies (everything except root and direct deps), sorted by path. */
export function indirectDeps(graph: Graph): DepRow[] {
  const depths = bfsDepths(graph);
  const direct = new Set(adjacency(graph)[ROOT_NODE_INDEX]);
  return graph.nodes
    .map((node, i) => ({ node, i }))
    .filter(({ i }) => i !== ROOT_NODE_INDEX && !direct.has(i))
    .map(({ node, i }) => ({ ...node, depth: depths[i] as number }))
    .sort(byPath);
}

/** path -> selected version for every module except the root. */
export function dependencyVersions(graph: Graph): Map<string, string> {
  return new Map(graph.nodes.slice(ROOT_NODE_INDEX + 1).map((n) => [n.path, n.version] as const));
}

export type Comparison = {
  shared: { path: string; versionA: string; versionB: string }[];
  onlyA: GraphNode[];
  onlyB: GraphNode[];
};

/** Set comparison of the dependency closures (latest versions) of two roots. */
export function compareDependencies(a: Graph, b: Graph): Comparison {
  const depsA = dependencyVersions(a);
  const depsB = dependencyVersions(b);
  const shared: Comparison['shared'] = [];
  const onlyA: GraphNode[] = [];
  for (const [path, versionA] of depsA) {
    const versionB = depsB.get(path);
    if (versionB === undefined) onlyA.push({ path, version: versionA });
    else shared.push({ path, versionA, versionB });
  }
  const onlyB = [...depsB].filter(([path]) => !depsA.has(path)).map(([path, version]) => ({ path, version }));
  shared.sort((x, y) => (x.path < y.path ? -1 : 1));
  return { shared, onlyA: onlyA.sort(byPath), onlyB: onlyB.sort(byPath) };
}

export type UsedBy = { module: RootModule; version: string };

/** Crawled roots whose latest dependency graph contains `modulePath`. Capped at USED_BY_MAX. */
export function usedBy(dataset: Dataset, modulePath: string): { rows: UsedBy[]; total: number } {
  const rows: UsedBy[] = [];
  for (const candidate of dataset.modules) {
    if (candidate.path === modulePath) continue;
    const dep = candidate.latestGraph.nodes.slice(ROOT_NODE_INDEX + 1).find((n) => n.path === modulePath);
    if (dep !== undefined) rows.push({ module: candidate, version: dep.version });
  }
  return { rows: rows.slice(0, USED_BY_MAX), total: rows.length };
}

/** "2024-05-01T10:00:00Z" -> "2024-05-01" (UTC date, stable across build machines). */
export function formatDate(iso: string): string {
  return new Date(iso).toISOString().slice(0, 10);
}
