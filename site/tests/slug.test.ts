import { describe, expect, it } from 'vitest';
import { buildSlugs, compareSlug, slugCandidates } from '../src/lib/slug';

const SEEDS = [
  'github.com/samber/lo',
  'github.com/gin-gonic/gin',
  'github.com/labstack/echo/v4',
  'github.com/go-chi/chi/v5',
  'github.com/spf13/cobra',
  'github.com/spf13/viper',
  'github.com/stretchr/testify',
  'gorm.io/gorm',
  'go.uber.org/zap',
  'github.com/sirupsen/logrus',
];

describe('slug', () => {
  it('drops the major suffix and keeps the module name when unambiguous', () => {
    const slugs = buildSlugs(SEEDS);
    expect(slugs.get('github.com/labstack/echo/v4')).toBe('echo');
    expect(slugs.get('github.com/go-chi/chi/v5')).toBe('chi');
    expect(slugs.get('gorm.io/gorm')).toBe('gorm');
    expect(slugs.get('go.uber.org/zap')).toBe('zap');
  });

  it('is unique across the seed set', () => {
    const slugs = [...buildSlugs(SEEDS).values()];
    expect(new Set(slugs).size).toBe(SEEDS.length);
  });

  it('only produces URL-safe lowercase slugs', () => {
    for (const slug of buildSlugs([...SEEDS, 'github.com/Azure/azure-sdk-for-go', 'gopkg.in/yaml.v3']).values()) {
      expect(slug).toMatch(/^[a-z0-9]+(-[a-z0-9]+)*$/);
    }
  });

  it('is stable: independent of input order and of unrelated additions', () => {
    const base = buildSlugs(SEEDS);
    const shuffled = buildSlugs([...SEEDS].reverse());
    const extended = buildSlugs([...SEEDS, 'github.com/foo/unrelated']);
    for (const path of SEEDS) {
      expect(shuffled.get(path)).toBe(base.get(path));
      expect(extended.get(path)).toBe(base.get(path));
    }
  });

  it('disambiguates collisions, keeping the major suffix when only majors differ', () => {
    const slugs = buildSlugs(['github.com/a/lib', 'github.com/b/lib', 'example.com/x/echo/v3', 'example.com/x/echo/v4']);
    expect(slugs.get('github.com/a/lib')).toBe('a-lib');
    expect(slugs.get('github.com/b/lib')).toBe('b-lib');
    expect(slugs.get('example.com/x/echo/v3')).toBe('echo-v3');
    expect(slugs.get('example.com/x/echo/v4')).toBe('echo-v4');
    expect(new Set(slugs.values()).size).toBe(4);
  });

  it('fails loudly when no candidate can be unique', () => {
    expect(() => buildSlugs(['example.com/a/b-c', 'example.com/a/b.c'])).toThrow(/cannot derive a unique slug/);
  });

  it('builds comparison slugs and rejects unknown modules', () => {
    const slugs = buildSlugs(SEEDS);
    expect(compareSlug(slugs, 'github.com/gin-gonic/gin', 'github.com/labstack/echo/v4')).toBe('gin-vs-echo');
    expect(() => compareSlug(slugs, 'github.com/gin-gonic/gin', 'nope')).toThrow(/no slug for nope/);
  });

  it('lists candidates from short to long', () => {
    expect(slugCandidates('github.com/labstack/echo/v4')).toEqual([
      'echo',
      'echo-v4',
      'labstack-echo',
      'labstack-echo-v4',
      'github-com-labstack-echo-v4',
    ]);
  });
});
