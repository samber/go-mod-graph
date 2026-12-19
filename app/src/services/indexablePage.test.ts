import { describe, expect, it } from 'vitest';
import { indexablePagePath } from './indexablePage';

describe('indexablePagePath', () => {
  it('links the hub when no release is selected', () => {
    expect(indexablePagePath('github.com/samber/lo', null)).toBe('/m/github.com/samber/lo/');
  });

  it('links the version page when a release is selected', () => {
    expect(indexablePagePath('github.com/samber/lo', 'v1.1.0')).toBe('/m/github.com/samber/lo/@v1.1.0/');
  });

  it('never changes the case of the module path', () => {
    expect(indexablePagePath('github.com/Azure/azure-sdk-for-go', 'v1.0.0')).toBe(
      '/m/github.com/Azure/azure-sdk-for-go/@v1.0.0/',
    );
  });

  it('keeps a plus sign readable and escapes unsafe characters', () => {
    expect(indexablePagePath('example.com/m', 'v2.0.0+incompatible')).toBe('/m/example.com/m/@v2.0.0+incompatible/');
    expect(indexablePagePath('example.com/a b', null)).toBe('/m/example.com/a%20b/');
  });
});
