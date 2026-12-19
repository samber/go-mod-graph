// Custom hook for dark mode management with localStorage persistence.
// The toggle button is static markup in index.html (shared with the server-rendered pages): the hook binds it.

import { useEffect, useState } from 'react';
import { findThemeToggle, JS_CLASS } from '../services/chrome';

const STORAGE_KEY = 'go-mod-graph.darkMode';

export function useDarkMode() {
  const [isDark, setIsDark] = useState(() => {
    const stored = localStorage.getItem(STORAGE_KEY);
    if (stored !== null) {
      return stored === 'true';
    }
    // Default to system preference
    return window.matchMedia('(prefers-color-scheme: dark)').matches;
  });

  useEffect(() => {
    // Update the document class
    const root = document.documentElement;
    // "light" tells the shared site-chrome.css to ignore prefers-color-scheme when the user chose light.
    root.classList.toggle('dark', isDark);
    root.classList.toggle('light', !isDark);
    // Reveals the toggle button, which is hidden until a script runs.
    root.classList.add(JS_CLASS);

    // Persist to localStorage
    localStorage.setItem(STORAGE_KEY, String(isDark));
  }, [isDark]);

  const toggleDarkMode = () => setIsDark((prev) => !prev);

  useEffect(() => {
    const button = findThemeToggle(document);
    if (!button) return;
    const onClick = () => setIsDark((prev) => !prev);
    button.addEventListener('click', onClick);
    return () => button.removeEventListener('click', onClick);
  }, []);

  return { isDark, toggleDarkMode };
}
