import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { expect, it } from 'vitest';
import { checkDist, type DistFile } from '../src/lib/dist-check';

/**
 * Post-build gate (npm run check:dist): run after `npm run build`.
 * Lives outside tests/ so `npm test` does not require a build.
 */
const DIST_DIR = 'dist';

function walk(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const full = join(dir, entry.name);
    return entry.isDirectory() ? walk(full) : [full];
  });
}

const files: DistFile[] = walk(DIST_DIR).map((full) => {
  const path = relative(DIST_DIR, full);
  return path.endsWith('.html') ? { path, html: readFileSync(full, 'utf8') } : { path };
});
const htmlCount = files.filter((f) => f.html !== undefined).length;

// File counts are in the test name so the verbose reporter prints them.
it(`built site (${files.length} files, ${htmlCount} html pages) has no client JS, no /index.html, complete SEO tags`, () => {
  expect(files.length).toBeGreaterThan(0);
  expect(checkDist(files)).toEqual([]);
});
