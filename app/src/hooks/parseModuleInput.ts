// Pure parsing helpers for the module input (kept separate from the hook for testability)

export type ParsedModuleInput = { path: string; release: string | null };

const PROTOCOL_PREFIX = /^https?:\/\//;
const PATH_AND_RELEASE = /^(.+?)(?:@(.+))?$/;

// Go module paths are case-sensitive: never change the case of the user input.
export const parseModuleInput = (input: string): ParsedModuleInput => {
  const withoutProtocol = input.replace(PROTOCOL_PREFIX, '');
  const match = withoutProtocol.match(PATH_AND_RELEASE);
  if (match) {
    return { path: match[1].trim(), release: match[2] || null };
  }
  return { path: withoutProtocol.trim(), release: null };
};

// Normalize module input (remove protocol, trim path), preserving case
export const normalizeModuleInput = (input: string): string => {
  if (!input) return input;
  const { path, release } = parseModuleInput(input);
  return release ? `${path}@${release}` : path;
};
