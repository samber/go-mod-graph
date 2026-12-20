// The navbar is static markup injected by the server. Its settings link goes to "/?settings=1" on
// server-rendered pages; in the SPA, this component turns a click into a toggle of the settings panel.

import { useEffect } from 'react';
import { findSettingsLink } from '../services/chrome';

type SettingsLinkProps = {
  onSettingsToggle: () => void;
};

export const SettingsLink = ({ onSettingsToggle }: SettingsLinkProps) => {
  useEffect(() => {
    const link = findSettingsLink(document);
    if (!link) return;
    const onClick = (event: MouseEvent) => {
      // Let modified clicks open the link in a new tab, like any link.
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
      event.preventDefault();
      onSettingsToggle();
    };
    link.addEventListener('click', onClick);
    return () => link.removeEventListener('click', onClick);
  }, [onSettingsToggle]);
  return null;
};
