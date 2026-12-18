/** Escape text for use in XML character data or double-quoted attributes. */
export function xmlEscape(text: string): string {
  return text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&apos;');
}

/** Number formatting for SVG coordinates: 1 decimal max keeps output small and deterministic. */
export const num = (n: number): string => String(Math.round(n * 10) / 10);
