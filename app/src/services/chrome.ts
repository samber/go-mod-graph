// Hooks between the React app and the static site chrome (navbar and footer injected into index.html by the server).

// Id of the static settings link of the navbar. Server-rendered pages follow it to "/?settings=1";
// the SPA intercepts the click and toggles its settings panel.
export const SETTINGS_LINK_ID = 'settings-link';

// Query parameter ("?settings=1") that opens the settings panel on load.
export const SETTINGS_PARAM = 'settings';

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

export const findSettingsLink = (doc: ElementLookup): HTMLElement | null => doc.getElementById(SETTINGS_LINK_ID);

export const wantsSettings = (search: string): boolean => new URLSearchParams(search).get(SETTINGS_PARAM) === '1';
