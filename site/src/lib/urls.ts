import {
  APP_MODULE_PARAM,
  APP_VERSION_PARAM,
  PKG_GO_DEV,
  SITE_URL,
  VULN_DB_URL,
} from './constants';

/** Percent-encode each segment of a module path but keep the slashes. */
function encodePath(modulePath: string): string {
  return modulePath.split('/').map(encodeURIComponent).join('/');
}

export const topPath = () => '/top/';
export const modulePagePath = (modulePath: string) => `/m/${encodePath(modulePath)}/`;
export const comparePagePath = (slug: string) => `/compare/${slug}/`;
export const badgePath = (modulePath: string) => `/badge/${encodePath(modulePath)}.svg`;

export const absolute = (path: string) => `${SITE_URL}${path}`;

/** Interactive SPA at / (app/src/App.tsx reads ?mod= and ?version=). */
export function appGraphUrl(modulePath: string, version: string): string {
  const params = new URLSearchParams({ [APP_MODULE_PARAM]: modulePath, [APP_VERSION_PARAM]: version });
  // URLSearchParams encodes "/" as %2F; keep paths readable like the SPA's own links.
  return `/?${params.toString().replace(/%2F/g, '/').replace(/%40/g, '@')}`;
}

export const pkgGoDevUrl = (modulePath: string, version?: string) =>
  `${PKG_GO_DEV}/${encodePath(modulePath)}${version === undefined ? '' : `@${version}`}`;

export const vulnUrl = (id: string) => `${VULN_DB_URL}/${encodeURIComponent(id)}`;

export function markdownBadge(modulePath: string): string {
  return `[![Go Module Graph](${absolute(badgePath(modulePath))})](${absolute(modulePagePath(modulePath))})`;
}

export function htmlBadge(modulePath: string): string {
  return `<a href="${absolute(modulePagePath(modulePath))}"><img src="${absolute(badgePath(modulePath))}" alt="Go Module Graph"></a>`;
}
