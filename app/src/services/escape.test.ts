import { describe, expect, it } from 'vitest';
import { escapeGoProxyPath } from './escape';

describe('escapeGoProxyPath', () => {
  it('escapes uppercase letters in a module path', () => {
    expect(escapeGoProxyPath('github.com/Azure/x')).toBe('github.com/!azure/x');
  });

  it('escapes uppercase letters in a version', () => {
    expect(escapeGoProxyPath('v1.0.0-RC1')).toBe('v1.0.0-!r!c1');
  });

  it('leaves lowercase input unchanged', () => {
    expect(escapeGoProxyPath('github.com/samber/lo')).toBe('github.com/samber/lo');
  });

  it('returns an empty string for empty input', () => {
    expect(escapeGoProxyPath('')).toBe('');
  });
});
