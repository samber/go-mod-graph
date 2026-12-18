// Custom hook for managing module input with normalization

import { useState, useCallback } from 'react';

type UseModuleInputResult = {
  moduleInput: string;
  setModuleInput: (value: string) => void;
  normalizedInput: string;
  parseModuleInput: (input: string) => { path: string; release: string | null };
};

const parseModuleInput = (input: string): { path: string; release: string | null } => {
  const withoutProtocol = input.replace(/^https?:\/\//, '');
  const match = withoutProtocol.match(/^(.+?)(?:@(.+))?$/);
  if (match) {
    return { path: match[1].trim().toLowerCase(), release: match[2] || null };
  }
  return { path: withoutProtocol.trim().toLowerCase(), release: null };
};

// Normalize module input (lowercase + remove protocol)
const normalizeModuleInput = (input: string): string => {
  if (!input) return input;
  const { path, release } = parseModuleInput(input);
  return release ? `${path}@${release}` : path;
};

export function useModuleInput(initialValue = ''): UseModuleInputResult {
  // The stored value is always normalized: normalize on write instead of syncing in an effect
  const [moduleInput, setModuleInputState] = useState(() => normalizeModuleInput(initialValue));

  const setModuleInput = useCallback((value: string) => {
    setModuleInputState(normalizeModuleInput(value));
  }, []);

  return {
    moduleInput,
    setModuleInput,
    normalizedInput: moduleInput,
    parseModuleInput,
  };
}
