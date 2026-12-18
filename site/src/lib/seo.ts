import { formatDate } from './analysis';
import { SITE_NAME } from './constants';
import { absolute, modulePagePath, pkgGoDevUrl } from './urls';
import type { RootModule } from './types';

export const plural = (n: number, singular: string, pluralForm = `${singular}s`) => `${n} ${n === 1 ? singular : pluralForm}`;

/** `<module> dependencies (<ver>): N direct, M total | Go Module Graph` (spec, Pages 1). */
export function moduleTitle(m: RootModule): string {
  const { direct, total } = m.latest.stats;
  return `${m.path} dependencies (${m.latest.version}): ${direct} direct, ${total} total | ${SITE_NAME}`;
}

export function moduleDescription(m: RootModule): string {
  const { direct, total, maxDepth } = m.latest.stats;
  const vulns = m.vulns.hits.length === 0 ? 'no known vulnerabilities' : `${plural(m.vulns.moduleCount + m.vulns.dependencyCount, 'known vulnerability', 'known vulnerabilities')}`;
  return (
    `${m.path} ${m.latest.version} depends on ${plural(direct, 'module')} directly and ${plural(total, 'module')} in total ` +
    `(dependency depth ${maxDepth}), with ${vulns}. See the dependency graph, version history and badge.`
  );
}

export function compareTitle(a: RootModule, b: RootModule): string {
  return `${a.path} vs ${b.path}: dependencies compared | ${SITE_NAME}`;
}

export function compareDescription(a: RootModule, b: RootModule, shared: number): string {
  return (
    `${a.path} has ${plural(a.latest.stats.total, 'dependency', 'dependencies')} (${a.latest.stats.direct} direct), ` +
    `${b.path} has ${plural(b.latest.stats.total, 'dependency', 'dependencies')} (${b.latest.stats.direct} direct). ` +
    `They share ${plural(shared, 'module')}.`
  );
}

/** schema.org SoftwareSourceCode for a module page. */
export function moduleJsonLd(m: RootModule): Record<string, unknown> {
  const isGitHub = m.path.startsWith('github.com/');
  return {
    '@context': 'https://schema.org',
    '@type': 'SoftwareSourceCode',
    name: m.path,
    description: moduleDescription(m),
    url: absolute(modulePagePath(m.path)),
    codeRepositoryUrl: isGitHub ? `https://${m.path.split('/').slice(0, 3).join('/')}` : pkgGoDevUrl(m.path),
    programmingLanguage: 'Go',
    version: m.latest.version,
    dateModified: formatDate(m.latest.time),
  };
}
