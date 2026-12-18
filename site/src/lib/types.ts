export type GraphNode = { path: string; version: string };

/** Parsed graph.json. Edges are [from, to] indexes into nodes. */
export type Graph = {
  go: string;
  nodes: GraphNode[];
  edges: [number, number][];
  errors: { path: string; version: string; reason: string }[];
};

export type Vuln = {
  id: string;
  summary: string;
  aliases: string[];
  /** First fixed version, "" when none. */
  fixed: string;
};

/** Parsed @osv.json. */
export type Osv = {
  fetched: string;
  vulns: Map<string, Vuln>;
  /** version -> vulnerability IDs affecting it */
  versions: Map<string, string[]>;
};

export type GraphStats = {
  /** Modules the root requires directly. */
  direct: number;
  /** Every other module in the graph (transitive closure, root excluded). */
  total: number;
  /** Longest shortest-path (BFS levels) from the root. */
  maxDepth: number;
};

export type VulnScope = 'module' | 'dependency';

export type VulnHit = {
  vuln: Vuln;
  modulePath: string;
  moduleVersion: string;
  scope: VulnScope;
};

export type VulnSummary = {
  hits: VulnHit[];
  /** Distinct vulnerability IDs hitting the root module. */
  moduleCount: number;
  /** Distinct vulnerability IDs hitting dependencies only. */
  dependencyCount: number;
  /** Graph modules with no @osv.json (crawl ran with -skip-osv or failed): "not checked". */
  unchecked: number;
};

export type Release = {
  version: string;
  /** ISO timestamp from info.json. */
  time: string;
  stats: GraphStats;
  /** Distinct vulnerability IDs across the whole graph of this version. */
  vulnCount: number;
};

export type RootModule = {
  path: string;
  /** 0-based position in seeds.txt. */
  rank: number;
  /** Stable releases, ascending by semver. */
  releases: Release[];
  latest: Release;
  latestGraph: Graph;
  vulns: VulnSummary;
};

export type ComparePair = { a: string; b: string };

export type Dataset = {
  /** Roots with data, in seeds.txt order. */
  modules: RootModule[];
  byPath: Map<string, RootModule>;
  pairs: ComparePair[];
  /** Seeds skipped because no crawled version exists yet. */
  skipped: string[];
};
