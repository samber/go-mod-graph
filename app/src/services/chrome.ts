// Hooks between the React app and the static site chrome (navbar and footer in index.html).

// Empty element inside the static navbar where SPA-only controls (theme, settings) are mounted.
export const NAV_ACTIONS_ID = 'nav-actions';

// Id of the static theme toggle button, shared with the server-rendered pages.
export const THEME_TOGGLE_ID = 'theme-toggle';

// Class on <html> once a script runs: site-chrome.css shows the theme toggle only then.
export const JS_CLASS = 'js';

// Body class set while a graph is displayed: site-chrome.css hides the footer then.
export const HAS_GRAPH_CLASS = 'has-graph';

type ClassTarget = { classList: { toggle: (token: string, force?: boolean) => boolean } };
type ElementLookup = { getElementById: (id: string) => HTMLElement | null };

export const setHasGraph = (body: ClassTarget, hasGraph: boolean): void => {
  body.classList.toggle(HAS_GRAPH_CLASS, hasGraph);
};

export const findThemeToggle = (doc: ElementLookup): HTMLElement | null => doc.getElementById(THEME_TOGGLE_ID);

export const findNavActions = (doc: ElementLookup): HTMLElement | null => doc.getElementById(NAV_ACTIONS_ID);
