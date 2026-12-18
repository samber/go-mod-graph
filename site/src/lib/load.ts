import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { DATA_FILES, DEFAULT_DATA_DIR } from './constants';
import { escapeModulePath, unescapeSegment } from './escape';
import { DataError, parseCompare, parseGraph, parseInfo, parseOsv, parseSeeds } from './parse';
import { compareVersions, isStable } from './semver';
import { computeStats, distinctVulnCount, summarizeVulns } from './stats';
import type { Dataset, Graph, Osv, Release, RootModule } from './types';

function isNotFound(err: unknown): boolean {
  return typeof err === 'object' && err !== null && (err as { code?: string }).code === 'ENOENT';
}

/** Read a file the contract requires; a missing file fails the build with its path. */
function readRequired(file: string): string {
  try {
    return readFileSync(file, 'utf8');
  } catch (err) {
    if (isNotFound(err)) throw new DataError(file, 'required file is missing');
    throw err;
  }
}

/** Read an optional file; undefined only when it does not exist. */
function readOptional(file: string): string | undefined {
  try {
    return readFileSync(file, 'utf8');
  } catch (err) {
    if (isNotFound(err)) return undefined;
    throw err;
  }
}

export function resolveDataDir(env: NodeJS.ProcessEnv = process.env): string {
  return resolve(env['DATA_DIR'] ?? DEFAULT_DATA_DIR);
}

/** Directory holding a module's data: data/<escaped path>/ (slashes become nested dirs). */
export function moduleDir(dataDir: string, modulePath: string): string {
  return join(dataDir, escapeModulePath(modulePath));
}

/**
 * Per-module @osv.json cache. Optional by contract: the crawler can run with -skip-osv,
 * and a module with no file is reported as "not checked", never as "no vulnerabilities".
 */
function createOsvLoader(dataDir: string): (modulePath: string) => Osv | undefined {
  const cache = new Map<string, Osv | undefined>();
  return (modulePath) => {
    if (cache.has(modulePath)) return cache.get(modulePath);
    const file = join(moduleDir(dataDir, modulePath), DATA_FILES.osv);
    const text = readOptional(file);
    const osv = text === undefined ? undefined : parseOsv(file, text);
    cache.set(modulePath, osv);
    return osv;
  };
}

type VersionData = { release: Release; graph: Graph };

function loadVersion(
  dir: string,
  version: string,
  osvFor: (modulePath: string) => Osv | undefined,
): VersionData | undefined {
  const graphFile = join(dir, DATA_FILES.graph);
  const graphText = readOptional(graphFile);
  // Absent graph.json: the crawler had not finished this version (writes are atomic, one file at a time).
  if (graphText === undefined) return undefined;

  const graph = parseGraph(graphFile, graphText);
  const infoFile = join(dir, DATA_FILES.info);
  const info = parseInfo(infoFile, readRequired(infoFile));
  if (info.version !== version) {
    throw new DataError(infoFile, `Version ${JSON.stringify(info.version)} does not match directory ${JSON.stringify(version)}`);
  }
  const root = graph.nodes[0];
  if (root === undefined) throw new DataError(graphFile, 'empty graph'); // parseGraph already rejects this
  if (root.version !== version) {
    throw new DataError(graphFile, `root node version ${root.version} does not match directory ${version}`);
  }

  const vulns = summarizeVulns(graph, osvFor);
  return {
    graph,
    release: { version, time: info.time, stats: computeStats(graph), vulnCount: distinctVulnCount(vulns) },
  };
}

function loadRoot(
  dataDir: string,
  modulePath: string,
  rank: number,
  osvFor: (modulePath: string) => Osv | undefined,
): RootModule | undefined {
  const versionsDir = join(moduleDir(dataDir, modulePath), DATA_FILES.versionDir);
  if (!existsSync(versionsDir)) return undefined;

  const loaded: VersionData[] = [];
  for (const entry of readdirSync(versionsDir)) {
    const dir = join(versionsDir, entry);
    if (!statSync(dir).isDirectory()) continue;
    const version = unescapeSegment(entry);
    // Crawler stores stable releases only; anything else is ignored rather than shown as "latest".
    if (!isStable(version)) continue;
    const data = loadVersion(dir, version, osvFor);
    if (data !== undefined) loaded.push(data);
  }
  if (loaded.length === 0) return undefined;

  loaded.sort((a, b) => compareVersions(a.release.version, b.release.version));
  const newest = loaded[loaded.length - 1] as VersionData;
  const vulns = summarizeVulns(newest.graph, osvFor);
  return {
    path: modulePath,
    rank,
    releases: loaded.map((l) => l.release),
    latest: newest.release,
    latestGraph: newest.graph,
    vulns,
  };
}

/** Load everything the pages need. Throws DataError (naming the file) on any contract violation. */
export function loadDataset(dataDir: string, warn: (message: string) => void = console.warn): Dataset {
  const seedsFile = join(dataDir, DATA_FILES.seeds);
  const seeds = parseSeeds(seedsFile, readRequired(seedsFile));
  const compareFile = join(dataDir, DATA_FILES.compare);
  const compareText = readOptional(compareFile); // no comparisons is a valid dataset
  const rawPairs = compareText === undefined ? [] : parseCompare(compareFile, compareText);

  const osvFor = createOsvLoader(dataDir);
  const modules: RootModule[] = [];
  const skipped: string[] = [];
  seeds.forEach((seed, rank) => {
    const root = loadRoot(dataDir, seed, rank, osvFor);
    if (root === undefined) {
      skipped.push(seed);
      warn(`[data] ${seed}: no crawled stable version with graph.json, page skipped`);
    } else {
      modules.push(root);
    }
  });

  // URL paths are case-sensitive but the deploy FS may not be: refuse two roots that differ only by case.
  const lowered = new Map<string, string>();
  for (const m of modules) {
    const clash = lowered.get(m.path.toLowerCase());
    if (clash !== undefined) throw new DataError(seedsFile, `${m.path} and ${clash} differ only by case`);
    lowered.set(m.path.toLowerCase(), m.path);
  }

  const byPath = new Map(modules.map((m) => [m.path, m] as const));
  const seen = new Set<string>();
  const pairs = rawPairs.filter(({ a, b }) => {
    for (const side of [a, b]) {
      if (!seeds.includes(side)) throw new DataError(compareFile, `${side} is not listed in ${DATA_FILES.seeds}`);
    }
    if (!byPath.has(a) || !byPath.has(b)) {
      warn(`[data] comparison ${a} vs ${b} skipped: a module has no data yet`);
      return false;
    }
    const key = [a, b].sort().join(' ');
    if (seen.has(key)) throw new DataError(compareFile, `duplicate comparison ${a} ${b} (order does not matter)`);
    seen.add(key);
    return true;
  });

  return { modules, byPath, pairs, skipped };
}

let cached: Dataset | undefined;

/** Memoized loader for Astro pages: getStaticPaths and render share one read. */
export function getDataset(): Dataset {
  cached ??= loadDataset(resolveDataDir());
  return cached;
}
