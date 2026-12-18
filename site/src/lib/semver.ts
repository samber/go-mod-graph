import { INCOMPATIBLE_SUFFIX } from './constants';

type Parsed = { major: number; minor: number; patch: number; prerelease: string };

const SEMVER_RE = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/;

function parse(version: string): Parsed {
  const bare = version.endsWith(INCOMPATIBLE_SUFFIX) ? version.slice(0, -INCOMPATIBLE_SUFFIX.length) : version;
  const m = SEMVER_RE.exec(bare);
  if (!m) {
    throw new Error(`invalid semantic version ${JSON.stringify(version)}`);
  }
  return {
    major: Number(m[1]),
    minor: Number(m[2]),
    patch: Number(m[3]),
    prerelease: m[4] ?? '',
  };
}

/** True for a stable release (no pre-release tag); "+incompatible" is allowed. */
export function isStable(version: string): boolean {
  return parse(version).prerelease === '';
}

/** Compare two Go module versions; negative when a < b. Pre-releases sort before releases. */
export function compareVersions(a: string, b: string): number {
  const pa = parse(a);
  const pb = parse(b);
  if (pa.major !== pb.major) return pa.major - pb.major;
  if (pa.minor !== pb.minor) return pa.minor - pb.minor;
  if (pa.patch !== pb.patch) return pa.patch - pb.patch;
  if (pa.prerelease === pb.prerelease) return 0;
  if (pa.prerelease === '') return 1;
  if (pb.prerelease === '') return -1;
  return pa.prerelease < pb.prerelease ? -1 : 1;
}
