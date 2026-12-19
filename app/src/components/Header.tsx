// SPA-only controls of the navbar. The navbar itself (links, GitHub, theme toggle) is static markup
// in index.html; the settings button is portalled into its #nav-actions slot.

import { createPortal } from 'react-dom';
import { Settings } from 'lucide-react';
import { findNavActions } from '../services/chrome';

type NavActionsProps = {
  onSettingsToggle: () => void;
};

export const NavActions = ({ onSettingsToggle }: NavActionsProps) => {
  const slot = findNavActions(document);
  if (!slot) return null;
  return createPortal(
    <button onClick={onSettingsToggle} title="Settings" aria-label="Settings" type="button">
      <Settings size={20} />
    </button>,
    slot,
  );
};
