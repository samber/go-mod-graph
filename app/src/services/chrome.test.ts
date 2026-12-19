import { describe, expect, it } from 'vitest';
import { findNavActions, findThemeToggle, HAS_GRAPH_CLASS, JS_CLASS, NAV_ACTIONS_ID, setHasGraph, THEME_TOGGLE_ID } from './chrome';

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

  it('looks the navbar slot up by its id', () => {
    const slot = {} as HTMLElement;
    const doc = { getElementById: (id: string) => (id === NAV_ACTIONS_ID ? slot : null) };
    expect(findNavActions(doc)).toBe(slot);
    expect(findNavActions({ getElementById: () => null })).toBeNull();
  });

  it('looks the theme toggle up by its id', () => {
    const button = {} as HTMLElement;
    expect(findThemeToggle({ getElementById: (id: string) => (id === THEME_TOGGLE_ID ? button : null) })).toBe(button);
    expect(findThemeToggle({ getElementById: () => null })).toBeNull();
  });

  it('uses the ids the static markup declares', () => {
    expect(NAV_ACTIONS_ID).toBe('nav-actions');
    expect(HAS_GRAPH_CLASS).toBe('has-graph');
    expect(THEME_TOGGLE_ID).toBe('theme-toggle');
    expect(JS_CLASS).toBe('js');
  });
});
