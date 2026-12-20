import { describe, expect, it } from 'vitest';
import { findSettingsLink, findThemeToggle, HAS_GRAPH_CLASS, JS_CLASS, SETTINGS_LINK_ID, setHasGraph, THEME_TOGGLE_ID, wantsSettings } from './chrome';

const fakeBody = () => {
  const classes = new Set<string>();
  return {
    classes,
    classList: {
      toggle: (token: string, force?: boolean) => {
        const on = force ?? !classes.has(token);
        if (on) classes.add(token);
        else classes.delete(token);
        return on;
      },
    },
  };
};

describe('site chrome hooks', () => {
  it('sets and clears the has-graph body class', () => {
    const body = fakeBody();
    setHasGraph(body, true);
    expect(body.classes.has(HAS_GRAPH_CLASS)).toBe(true);
    setHasGraph(body, true);
    expect(body.classes.size).toBe(1);
    setHasGraph(body, false);
    expect(body.classes.has(HAS_GRAPH_CLASS)).toBe(false);
  });

  it('looks the settings link up by its id', () => {
    const link = {} as HTMLElement;
    expect(findSettingsLink({ getElementById: (id: string) => (id === SETTINGS_LINK_ID ? link : null) })).toBe(link);
    expect(findSettingsLink({ getElementById: () => null })).toBeNull();
  });

  it('opens settings only for ?settings=1', () => {
    expect(wantsSettings('?settings=1')).toBe(true);
    expect(wantsSettings('?mod=github.com/samber/lo&settings=1')).toBe(true);
    expect(wantsSettings('?settings=0')).toBe(false);
    expect(wantsSettings('?settings=')).toBe(false);
    expect(wantsSettings('?mod=github.com/samber/lo')).toBe(false);
    expect(wantsSettings('')).toBe(false);
  });

  it('looks the theme toggle up by its id', () => {
    const button = {} as HTMLElement;
    expect(findThemeToggle({ getElementById: (id: string) => (id === THEME_TOGGLE_ID ? button : null) })).toBe(button);
    expect(findThemeToggle({ getElementById: () => null })).toBeNull();
  });

  it('uses the ids the static markup declares', () => {
    expect(SETTINGS_LINK_ID).toBe('settings-link');
    expect(HAS_GRAPH_CLASS).toBe('has-graph');
    expect(THEME_TOGGLE_ID).toBe('theme-toggle');
    expect(JS_CLASS).toBe('js');
  });
});
