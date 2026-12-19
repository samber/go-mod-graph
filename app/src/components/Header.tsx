// SPA-only controls of the navbar. The navbar itself is static markup in index.html; these
// buttons are portalled into its #nav-actions slot.

import { createPortal } from 'react-dom';
import { Settings, Moon, Sun } from 'lucide-react';
import { findNavActions } from '../services/chrome';

type NavActionsProps = {
  onSettingsToggle: () => void;
  isDarkMode?: boolean;
  onDarkModeToggle?: () => void;
};

export const NavActions = ({ onSettingsToggle, isDarkMode, onDarkModeToggle }: NavActionsProps) => {
  const slot = findNavActions(document);
  if (!slot) return null;
  return createPortal(
    <>
      {onDarkModeToggle && (
        <button
          onClick={onDarkModeToggle}
          title={isDarkMode ? 'Switch to light mode' : 'Switch to dark mode'}
          aria-label={isDarkMode ? 'Switch to light mode' : 'Switch to dark mode'}
          type="button"
        >
          {isDarkMode ? <Sun size={20} /> : <Moon size={20} />}
        </button>
      )}
      <button onClick={onSettingsToggle} title="Settings" aria-label="Settings" type="button">
        <Settings size={20} />
      </button>
    </>,
    slot,
  );
};
