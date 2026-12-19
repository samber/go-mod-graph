// Custom hook for managing module input with normalization

import { useState, useCallback } from 'react';
import { parseModuleInput, normalizeModuleInput, type ParsedModuleInput } from './parseModuleInput';

type UseModuleInputResult = {
  moduleInput: string;
  setModuleInput: (value: string) => void;
  normalizedInput: string;
  parseModuleInput: (input: string) => ParsedModuleInput;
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
