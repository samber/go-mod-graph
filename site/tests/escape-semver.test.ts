import { describe, expect, it } from 'vitest';
import { escapeModulePath, escapeSegment, unescapeSegment } from '../src/lib/escape';
import { compareVersions, isStable } from '../src/lib/semver';

describe('escape', () => {
  it('escapes uppercase like golang.org/x/mod/module.EscapePath', () => {
    expect(escapeModulePath('github.com/Azure/azure-sdk-for-go')).toBe('github.com/!azure/azure-sdk-for-go');
    expect(escapeSegment('v1.0.0-RC1')).toBe('v1.0.0-!r!c1');
  });

  it('round-trips', () => {
    for (const s of ['github.com/BurntSushi/toml', 'gopkg.in/yaml.v3', 'v2.0.0+incompatible', 'a/B/c/D']) {
      expect(unescapeSegment(escapeSegment(s))).toBe(s);
    }
  });

  it('rejects malformed escapes', () => {
    expect(() => unescapeSegment('abc!')).toThrow(/invalid escaped path/);
    expect(() => unescapeSegment('a!Bc')).toThrow(/invalid escaped path/);
    expect(() => unescapeSegment('a!!b')).toThrow(/invalid escaped path/);
  });
});

describe('semver', () => {
  it('orders numerically, not lexically', () => {
    expect(compareVersions('v1.10.0', 'v1.9.0')).toBeGreaterThan(0);
    expect(compareVersions('v0.3.8', 'v0.3.0')).toBeGreaterThan(0);
    expect(compareVersions('v2.0.0', 'v2.0.0')).toBe(0);
  });

  it('treats pre-releases as older than the release and ignores +incompatible', () => {
    expect(compareVersions('v1.0.0-rc1', 'v1.0.0')).toBeLessThan(0);
    expect(compareVersions('v2.0.0+incompatible', 'v2.0.0')).toBe(0);
    expect(compareVersions('v3.0.0+incompatible', 'v2.9.9')).toBeGreaterThan(0);
  });

  it('detects stable releases', () => {
    expect(isStable('v1.2.3')).toBe(true);
    expect(isStable('v2.0.0+incompatible')).toBe(true);
    expect(isStable('v1.2.3-beta.1')).toBe(false);
  });

  it('throws on garbage', () => {
    expect(() => compareVersions('latest', 'v1.0.0')).toThrow(/invalid semantic version/);
  });
});
