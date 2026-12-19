// GOPROXY protocol path escaping.
// See https://go.dev/ref/mod#goproxy-protocol

// Marker the protocol puts before a lowercased letter that was uppercase,
// so case-insensitive filesystems and CDNs keep distinct modules apart.
const UPPERCASE_ESCAPE_MARKER = '!';

const UPPERCASE_LETTER = /[A-Z]/g;

// Escape a module path or version: every uppercase letter becomes "!" + lowercase letter.
export const escapeGoProxyPath = (value: string): string =>
  value.replace(UPPERCASE_LETTER, (letter) => `${UPPERCASE_ESCAPE_MARKER}${letter.toLowerCase()}`);
