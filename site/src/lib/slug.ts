const MAJOR_SUFFIX_RE = /^v\d+$/;

/** Collapse anything outside [a-z0-9] to a single dash so a slug is URL- and FS-safe. */
function normalize(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

/**
 * Candidate slugs for one module, shortest and most readable first:
 *   github.com/labstack/echo/v4 -> echo, echo-v4, labstack-echo, labstack-echo-v4, github-com-labstack-echo-v4
 * Depends on the module path alone, so it is deterministic.
 */
export function slugCandidates(modulePath: string): string[] {
  const segments = modulePath.split('/');
  const last = segments[segments.length - 1] ?? '';
  const hasMajor = segments.length > 1 && MAJOR_SUFFIX_RE.test(last);
  const major = hasMajor ? last : '';
  const base = hasMajor ? segments.slice(0, -1) : segments;
  const name = base[base.length - 1] ?? '';
  const owner = base.length > 1 ? (base[base.length - 2] ?? '') : '';

  const withMajor = (s: string) => (major === '' ? s : `${s}-${major}`);
  const candidates = [
    name,
    withMajor(name),
    owner === '' ? '' : `${owner}-${name}`,
    owner === '' ? '' : withMajor(`${owner}-${name}`),
    modulePath,
  ]
    .map(normalize)
    .filter((c) => c !== '');
  return [...new Set(candidates)];
}

/**
 * Assign every module the shortest candidate no other module could also claim.
 * Guarantees: unique across the set, independent of input order, and a slug only
 * changes when another module appears that shares one of its candidates
 * (the major suffix is dropped only while no other module shares the bare name).
 */
export function buildSlugs(modulePaths: readonly string[]): Map<string, string> {
  const candidatesByModule = new Map(modulePaths.map((p) => [p, slugCandidates(p)] as const));
  const slugs = new Map<string, string>();
  for (const [path, candidates] of candidatesByModule) {
    const chosen = candidates.find((c) =>
      [...candidatesByModule].every(([other, otherCandidates]) => other === path || !otherCandidates.includes(c)),
    );
    if (chosen === undefined) {
      throw new Error(`cannot derive a unique slug for ${path}: every candidate (${candidates.join(', ')}) is shared`);
    }
    slugs.set(path, chosen);
  }
  return slugs;
}

/** Separator between the two module slugs in a comparison URL. */
export const COMPARE_SEPARATOR = '-vs-';

export function compareSlug(slugs: ReadonlyMap<string, string>, a: string, b: string): string {
  const sa = slugs.get(a);
  const sb = slugs.get(b);
  if (sa === undefined || sb === undefined) {
    throw new Error(`no slug for ${sa === undefined ? a : b}`);
  }
  return `${sa}${COMPARE_SEPARATOR}${sb}`;
}
