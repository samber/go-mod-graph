import {
  BADGE_CHAR_WIDTH,
  BADGE_HEIGHT,
  BADGE_LABEL,
  BADGE_LABEL_COLOR,
  BADGE_TEXT_PADDING,
  BADGE_VALUE_COLOR,
} from './constants';
import { num, xmlEscape } from './svg';

const textWidth = (text: string) => Math.ceil(text.length * BADGE_CHAR_WIDTH) + BADGE_TEXT_PADDING * 2;

/** shields.io-style flat badge "deps | N". System fonts only, no scripts, no external requests. */
export function renderBadge(total: number, label: string = BADGE_LABEL): string {
  const value = String(total);
  const labelW = textWidth(label);
  const valueW = textWidth(value);
  const width = labelW + valueW;
  const accessible = `${label}: ${value}`;
  const textY = BADGE_HEIGHT / 2 + 4; // baseline offset for 11px text, vertically centred
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${BADGE_HEIGHT}" role="img" aria-label="${xmlEscape(accessible)}">` +
    `<title>${xmlEscape(accessible)}</title>` +
    `<clipPath id="r"><rect width="${width}" height="${BADGE_HEIGHT}" rx="3" fill="#fff"/></clipPath>` +
    `<g clip-path="url(#r)"><rect width="${labelW}" height="${BADGE_HEIGHT}" fill="${BADGE_LABEL_COLOR}"/>` +
    `<rect x="${labelW}" width="${valueW}" height="${BADGE_HEIGHT}" fill="${BADGE_VALUE_COLOR}"/></g>` +
    `<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" font-size="11">` +
    `<text x="${num(labelW / 2)}" y="${textY}">${xmlEscape(label)}</text>` +
    `<text x="${num(labelW + valueW / 2)}" y="${textY}">${xmlEscape(value)}</text></g></svg>`
  );
}
