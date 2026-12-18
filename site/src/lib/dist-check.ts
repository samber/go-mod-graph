import { MAX_OUTPUT_FILES } from './constants';

/**
 * Rules for the built site (see scripts/check-dist.ts). Pure so they can be tested
 * against synthetic inputs, including inputs that must fail.
 */

/** Client JS markers: Astro hydration islands or any ES-module script. */
const FORBIDDEN_HTML_PATTERNS: { name: string; re: RegExp }[] = [
  { name: '<script type="module">', re: /<script\b[^>]*\btype\s*=\s*["']?module["']?/i },
  { name: 'Astro island', re: /<astro-island\b|<astro-slot\b/i },
  { name: 'Astro client directive output', re: /\bclient:(?:load|idle|visible|media|only)\b/ },
];

export function findForbiddenMarkers(html: string): string[] {
  return FORBIDDEN_HTML_PATTERNS.filter(({ re }) => re.test(html)).map(({ name }) => name);
}

/** Problems every indexable HTML page must not have. `isIndexable` is false for 404 pages. */
export function findSeoProblems(html: string, isIndexable: boolean): string[] {
  const problems: string[] = [];
  if (!/<title>[^<]+<\/title>/.test(html)) problems.push('missing <title>');
  if (!/<meta name="description" content="[^"]+"/.test(html)) problems.push('missing meta description');
  if (isIndexable && !/<link rel="canonical" href="https:\/\/[^"]+"/.test(html)) problems.push('missing canonical link');
  if (!isIndexable && !/<meta name="robots" content="noindex/.test(html)) problems.push('missing noindex');
  return problems;
}

export type DistFile = { path: string; html?: string };

/** Check a list of built files (paths relative to dist/, html set for .html files). */
export function checkDist(files: readonly DistFile[]): string[] {
  const failures: string[] = [];
  if (files.length > MAX_OUTPUT_FILES) {
    failures.push(`${files.length} output files exceeds the ${MAX_OUTPUT_FILES} limit`);
  }
  if (files.some((f) => f.path === 'index.html')) {
    failures.push('dist/index.html exists: the SPA owns "/" and the site must not emit it');
  }
  for (const file of files) {
    if (file.html === undefined) continue;
    for (const marker of findForbiddenMarkers(file.html)) failures.push(`${file.path}: contains ${marker}`);
    const isNotFound = file.path === '404.html';
    for (const problem of findSeoProblems(file.html, !isNotFound)) failures.push(`${file.path}: ${problem}`);
  }
  return failures;
}
