// URL of the server-rendered, indexable page of a module (hub) or of one of its versions.
// Module paths are case-sensitive and contain slashes: only unsafe characters are escaped, per segment.

// "+" is legal in a path segment and appears in "+incompatible" versions: keep it readable so the
// link equals the page's canonical URL.
const PLUS_ENCODED = /%2B/g;

const encodeSegment = (segment: string): string => encodeURIComponent(segment).replace(PLUS_ENCODED, '+');

export const indexablePagePath = (modulePath: string, release: string | null): string => {
  const encodedPath = modulePath.split('/').map(encodeSegment).join('/');
  return release ? `/m/${encodedPath}/@${encodeSegment(release)}/` : `/m/${encodedPath}/`;
};
