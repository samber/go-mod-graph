import { ESCAPE_MARKER } from './constants';

/**
 * Port of golang.org/x/mod/module.EscapePath / EscapeVersion: an uppercase
 * letter becomes "!" + lowercase so the layout survives case-insensitive file
 * systems (macOS). Inputs are assumed to be valid module paths / versions.
 */
export function escapeSegment(value: string): string {
  let out = '';
  for (const ch of value) {
    if (ch >= 'A' && ch <= 'Z') {
      out += ESCAPE_MARKER + ch.toLowerCase();
    } else {
      out += ch;
    }
  }
  return out;
}

/** Inverse of escapeSegment. Throws on a malformed escape: the data is corrupt. */
export function unescapeSegment(value: string): string {
  let out = '';
  for (let i = 0; i < value.length; i++) {
    const ch = value.charAt(i);
    if (ch !== ESCAPE_MARKER) {
      out += ch;
      continue;
    }
    const next = value.charAt(i + 1);
    if (next < 'a' || next > 'z' || next === '') {
      throw new Error(`invalid escaped path ${JSON.stringify(value)}: "!" must precede a lowercase letter`);
    }
    out += next.toUpperCase();
    i++;
  }
  return out;
}

/** Escape a slash-separated module path (each segment independently). */
export function escapeModulePath(modulePath: string): string {
  return escapeSegment(modulePath);
}
