// Custom hook for dark mode management with localStorage persistence

import { useEffect, useState } from 'react';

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

    // Persist to localStorage
    localStorage.setItem(STORAGE_KEY, String(isDark));
  }, [isDark]);

  const toggleDarkMode = () => setIsDark((prev) => !prev);

  return { isDark, toggleDarkMode };
}
