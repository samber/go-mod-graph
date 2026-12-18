import { SUPPORTED_GRAPH_SCHEMA } from './constants';
import type { ComparePair, Graph, Osv, Vuln } from './types';

/** Error carrying the offending file so a failed build names it. */
export class DataError extends Error {
  constructor(source: string, message: string) {
    super(`${source}: ${message}`);
    this.name = 'DataError';
  }
}

type Json = unknown;

function parseJson(source: string, text: string): Json {
  try {
    return JSON.parse(text) as Json;
  } catch (err) {
    throw new DataError(source, `malformed JSON (${err instanceof Error ? err.message : String(err)})`);
  }
}

function isRecord(value: Json): value is Record<string, Json> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asRecord(source: string, what: string, value: Json): Record<string, Json> {
  if (!isRecord(value)) throw new DataError(source, `${what} must be an object`);
  return value;
}

function asArray(source: string, what: string, value: Json): Json[] {
  if (!Array.isArray(value)) throw new DataError(source, `${what} must be an array`);
  return value as Json[];
}

function asString(source: string, what: string, value: Json): string {
  if (typeof value !== 'string') throw new DataError(source, `${what} must be a string`);
  return value;
}

function asStringArray(source: string, what: string, value: Json): string[] {
  return asArray(source, what, value).map((v, i) => asString(source, `${what}[${i}]`, v));
}

function significantLines(text: string): string[] {
  return text
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '' && !line.startsWith('#'));
}

/** seeds.txt: one module path per line, '#' comments and blank lines ignored. */
export function parseSeeds(source: string, text: string): string[] {
  const seeds = significantLines(text);
  const seen = new Set<string>();
  for (const seed of seeds) {
    if (/\s/.test(seed)) throw new DataError(source, `seed ${JSON.stringify(seed)} contains whitespace`);
    if (seen.has(seed)) throw new DataError(source, `duplicate seed ${seed}`);
    seen.add(seed);
  }
  return seeds;
}

/** compare.txt: "<moduleA> <moduleB>" per line. */
export function parseCompare(source: string, text: string): ComparePair[] {
  return significantLines(text).map((line) => {
    const parts = line.split(/\s+/);
    const [a, b] = parts;
    if (parts.length !== 2 || a === undefined || b === undefined) {
      throw new DataError(source, `expected "<moduleA> <moduleB>", got ${JSON.stringify(line)}`);
    }
    if (a === b) throw new DataError(source, `cannot compare ${a} with itself`);
    return { a, b };
  });
}

/** graph.json (schema v1). Validates every index so later code can trust it. */
export function parseGraph(source: string, text: string): Graph {
  const root = asRecord(source, 'document', parseJson(source, text));
  if (root['v'] !== SUPPORTED_GRAPH_SCHEMA) {
    throw new DataError(source, `unsupported schema version ${JSON.stringify(root['v'])}, expected ${SUPPORTED_GRAPH_SCHEMA}`);
  }
  const go = root['go'] === undefined ? '' : asString(source, 'go', root['go']);

  const nodes = asArray(source, 'nodes', root['nodes']).map((raw, i) => {
    const pair = asArray(source, `nodes[${i}]`, raw);
    return {
      path: asString(source, `nodes[${i}][0]`, pair[0]),
      version: asString(source, `nodes[${i}][1]`, pair[1]),
    };
  });
  if (nodes.length === 0) throw new DataError(source, 'nodes is empty: nodes[0] must be the root');

  const seenPaths = new Set<string>();
  for (const node of nodes) {
    if (seenPaths.has(node.path)) throw new DataError(source, `duplicate node ${node.path}`);
    seenPaths.add(node.path);
  }

  const edges = asArray(source, 'edges', root['edges']).map((raw, i): [number, number] => {
    const pair = asArray(source, `edges[${i}]`, raw);
    const from = pair[0];
    const to = pair[1];
    const inRange = (n: Json): n is number => Number.isInteger(n) && (n as number) >= 0 && (n as number) < nodes.length;
    if (pair.length !== 2 || !inRange(from) || !inRange(to)) {
      throw new DataError(source, `edges[${i}] ${JSON.stringify(raw)} references a node outside 0..${nodes.length - 1}`);
    }
    return [from, to];
  });

  const errors =
    root['errors'] === undefined
      ? []
      : asArray(source, 'errors', root['errors']).map((raw, i) => {
          const triple = asArray(source, `errors[${i}]`, raw);
          return {
            path: asString(source, `errors[${i}][0]`, triple[0]),
            version: asString(source, `errors[${i}][1]`, triple[1]),
            reason: asString(source, `errors[${i}][2]`, triple[2]),
          };
        });

  return { go, nodes, edges, errors };
}

/** info.json: raw GOPROXY .info body ({"Version","Time"}). */
export function parseInfo(source: string, text: string): { version: string; time: string } {
  const root = asRecord(source, 'document', parseJson(source, text));
  const version = asString(source, 'Version', root['Version']);
  const time = asString(source, 'Time', root['Time']);
  if (Number.isNaN(Date.parse(time))) throw new DataError(source, `Time ${JSON.stringify(time)} is not a valid timestamp`);
  return { version, time };
}

/** @osv.json. Cross-checks that every referenced vulnerability ID has details. */
export function parseOsv(source: string, text: string): Osv {
  const root = asRecord(source, 'document', parseJson(source, text));
  const fetched = asString(source, 'fetched', root['fetched']);

  const vulns = new Map<string, Vuln>();
  for (const [id, raw] of Object.entries(asRecord(source, 'vulns', root['vulns']))) {
    const v = asRecord(source, `vulns.${id}`, raw);
    vulns.set(id, {
      id,
      summary: asString(source, `vulns.${id}.summary`, v['summary']),
      aliases: asStringArray(source, `vulns.${id}.aliases`, v['aliases'] ?? []),
      fixed: asString(source, `vulns.${id}.fixed`, v['fixed'] ?? ''),
    });
  }

  const versions = new Map<string, string[]>();
  for (const [version, raw] of Object.entries(asRecord(source, 'versions', root['versions']))) {
    const ids = asStringArray(source, `versions.${version}`, raw);
    for (const id of ids) {
      if (!vulns.has(id)) throw new DataError(source, `versions.${version} references ${id} which has no entry in vulns`);
    }
    versions.set(version, ids);
  }

  return { fetched, vulns, versions };
}
