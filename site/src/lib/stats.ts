import { ROOT_NODE_INDEX } from './constants';
import type { Graph, GraphStats, Osv, Vuln, VulnHit, VulnSummary } from './types';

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
 * Map each vulnerability to a canonical advisory key. Entries that share an ID or alias
 * (e.g. GO-2022-1059 and GHSA-69ch-w2m2-3vjp / CVE-2022-32149) describe one advisory.
 */
export function advisoryKeys(vulns: readonly Vuln[]): Map<string, string> {
  const parent = new Map<string, string>();
  const find = (x: string): string => {
    let root = parent.get(x) ?? x;
    while ((parent.get(root) ?? root) !== root) root = parent.get(root) as string;
    parent.set(x, root);
    return root;
  };
  const union = (a: string, b: string) => {
    const ra = find(a);
    const rb = find(b);
    // smaller string wins so the key is deterministic regardless of input order
    if (ra !== rb) parent.set(ra < rb ? rb : ra, ra < rb ? ra : rb);
  };
  for (const v of vulns) for (const alias of v.aliases) union(v.id, alias);
  return new Map(vulns.map((v) => [v.id, find(v.id)] as const));
}

/** Number of distinct advisories, merging entries that alias each other. */
export function countAdvisories(vulns: readonly Vuln[]): number {
  return new Set(advisoryKeys(vulns).values()).size;
}

/**
 * Collect every known advisory for the modules of a graph (module versions selected by MVS,
 * no reachability analysis). `osvFor` returns undefined for a module whose @osv.json is absent
 * ("not checked"). Alias duplicates on the same module@version are shown once.
 */
export function summarizeVulns(graph: Graph, osvFor: (modulePath: string) => Osv | undefined): VulnSummary {
  const raw: VulnHit[] = [];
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
      raw.push({
        vuln,
        modulePath: node.path,
        moduleVersion: node.version,
        scope: index === ROOT_NODE_INDEX ? 'module' : 'dependency',
      });
    }
  });

  const keys = advisoryKeys(raw.map((h) => h.vuln));
  const seen = new Set<string>();
  const hits = raw.filter((h) => {
    const k = `${h.modulePath}@${h.moduleVersion}|${keys.get(h.vuln.id)}`;
    if (seen.has(k)) return false;
    seen.add(k);
    return true;
  });
  const distinct = (scope: VulnHit['scope']) => countAdvisories(hits.filter((h) => h.scope === scope).map((h) => h.vuln));
  return {
    hits,
    moduleCount: distinct('module'),
    dependencyCount: distinct('dependency'),
    unchecked,
  };
}

/** Distinct advisories over the whole graph. */
export function distinctVulnCount(summary: VulnSummary): number {
  return countAdvisories(summary.hits.map((h) => h.vuln));
}
