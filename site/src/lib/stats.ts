import { ROOT_NODE_INDEX } from './constants';
import type { Graph, GraphStats, Osv, VulnHit, VulnSummary } from './types';

/** Adjacency list (out-edges) for a graph. */
export function adjacency(graph: Graph): number[][] {
  const adj: number[][] = graph.nodes.map(() => []);
  for (const [from, to] of graph.edges) {
    adj[from]?.push(to);
  }
  return adj;
}

/**
 * BFS distance of every node from the root; -1 when unreachable.
 * A shortest-path level (not longest chain) keeps the metric finite on cyclic graphs.
 */
export function bfsDepths(graph: Graph): number[] {
  const adj = adjacency(graph);
  const depth = graph.nodes.map(() => -1);
  depth[ROOT_NODE_INDEX] = 0;
  const queue: number[] = [ROOT_NODE_INDEX];
  for (let head = 0; head < queue.length; head++) {
    const node = queue[head] as number;
    const nodeDepth = depth[node] as number;
    for (const next of adj[node] ?? []) {
      if (depth[next] === -1) {
        depth[next] = nodeDepth + 1;
        queue.push(next);
      }
    }
  }
  return depth;
}

export function computeStats(graph: Graph): GraphStats {
  const adj = adjacency(graph);
  const depths = bfsDepths(graph);
  return {
    direct: new Set(adj[ROOT_NODE_INDEX]).size,
    total: graph.nodes.length - 1,
    maxDepth: Math.max(0, ...depths),
  };
}

/** Vulnerability IDs affecting one module@version according to its @osv.json. */
function idsFor(osv: Osv | undefined, version: string): string[] {
  return osv?.versions.get(version) ?? [];
}

/**
 * Collect every known vulnerability for the modules of a graph.
 * `osvFor` returns undefined for a module whose @osv.json is absent ("not checked").
 */
export function summarizeVulns(graph: Graph, osvFor: (modulePath: string) => Osv | undefined): VulnSummary {
  const hits: VulnHit[] = [];
  let unchecked = 0;
  graph.nodes.forEach((node, index) => {
    const osv = osvFor(node.path);
    if (osv === undefined) {
      unchecked++;
      return;
    }
    for (const id of idsFor(osv, node.version)) {
      const vuln = osv.vulns.get(id);
      if (vuln === undefined) continue; // unreachable: parseOsv rejects dangling IDs
      hits.push({
        vuln,
        modulePath: node.path,
        moduleVersion: node.version,
        scope: index === ROOT_NODE_INDEX ? 'module' : 'dependency',
      });
    }
  });

  const distinct = (scope: VulnHit['scope']) => new Set(hits.filter((h) => h.scope === scope).map((h) => h.vuln.id)).size;
  return {
    hits,
    moduleCount: distinct('module'),
    dependencyCount: distinct('dependency'),
    unchecked,
  };
}

/** Distinct vulnerability IDs over the whole graph. */
export function distinctVulnCount(summary: VulnSummary): number {
  return new Set(summary.hits.map((h) => h.vuln.id)).size;
}
