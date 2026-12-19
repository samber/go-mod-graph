import { describe, expect, it } from 'vitest';
import { normalizeModuleInput, parseModuleInput } from './parseModuleInput';

describe('parseModuleInput', () => {
  it('keeps the case of the module path', () => {
    expect(parseModuleInput('github.com/Azure/azure-sdk-for-go')).toEqual({
      path: 'github.com/Azure/azure-sdk-for-go',
      release: null,
    });
  });

  it('splits path and release on @', () => {
    expect(parseModuleInput('github.com/BurntSushi/toml@v1.3.2')).toEqual({
      path: 'github.com/BurntSushi/toml',
      release: 'v1.3.2',
    });
  });

  it('keeps the case of the release', () => {
    expect(parseModuleInput('github.com/x/y@v1.0.0-RC1').release).toBe('v1.0.0-RC1');
  });

  it('strips http and https protocols', () => {
    expect(parseModuleInput('https://github.com/Azure/x').path).toBe('github.com/Azure/x');
    expect(parseModuleInput('http://github.com/Azure/x').path).toBe('github.com/Azure/x');
  });

  it('trims whitespace around the path', () => {
    expect(parseModuleInput('  github.com/Azure/x  ').path).toBe('github.com/Azure/x');
  });
});

describe('normalizeModuleInput', () => {
  it('preserves case and rebuilds path@release', () => {
    expect(normalizeModuleInput('https://github.com/BurntSushi/toml@v1.3.2')).toBe(
      'github.com/BurntSushi/toml@v1.3.2'
    );
  });

  it('returns empty input untouched', () => {
    expect(normalizeModuleInput('')).toBe('');
  });
});
