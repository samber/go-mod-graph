import { CHART_HEIGHT, CHART_PADDING, CHART_WIDTH } from './constants';
import { num, xmlEscape } from './svg';
import type { Release } from './types';

const POINT_RADIUS = 3;
const LABEL_OFFSET = 14; // px between the plot area and its axis labels

/** Line chart of total dependencies per release. Needs at least two releases to show a trend. */
export function renderVersionChart(releases: readonly Release[], title: string): string | undefined {
  if (releases.length < 2) return undefined;
  const totals = releases.map((r) => r.stats.total);
  const min = Math.min(...totals);
  const max = Math.max(...totals);
  const span = max - min || 1; // flat series: avoid dividing by zero, line sits at the bottom
  const innerW = CHART_WIDTH - CHART_PADDING * 2;
  const innerH = CHART_HEIGHT - CHART_PADDING * 2;
  const pts = releases.map((r, i) => ({
    x: CHART_PADDING + (innerW * i) / (releases.length - 1),
    y: CHART_PADDING + innerH - (innerH * (r.stats.total - min)) / span,
    r,
  }));
  const line = pts.map((p, i) => `${i === 0 ? 'M' : 'L'}${num(p.x)} ${num(p.y)}`).join(' ');
  const dots = pts
    .map(
      (p) =>
        `<circle class="c-dot" cx="${num(p.x)}" cy="${num(p.y)}" r="${POINT_RADIUS}"><title>${xmlEscape(
          `${p.r.version}: ${p.r.stats.total} dependencies`,
        )}</title></circle>`,
    )
    .join('');
  const first = releases[0] as Release;
  const last = releases[releases.length - 1] as Release;
  const labelY = CHART_HEIGHT - CHART_PADDING + LABEL_OFFSET;
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" class="chart-svg" role="img" aria-labelledby="chart-title" ` +
    `width="${CHART_WIDTH}" height="${CHART_HEIGHT}" viewBox="0 0 ${CHART_WIDTH} ${CHART_HEIGHT}">` +
    `<title id="chart-title">${xmlEscape(title)}</title>` +
    `<line class="c-axis" x1="${CHART_PADDING}" y1="${CHART_HEIGHT - CHART_PADDING}" x2="${CHART_WIDTH - CHART_PADDING}" y2="${CHART_HEIGHT - CHART_PADDING}"/>` +
    `<path class="c-line" d="${line}"/>${dots}` +
    `<text class="c-label" x="${CHART_PADDING}" y="${labelY}">${xmlEscape(first.version)}</text>` +
    `<text class="c-label" x="${CHART_WIDTH - CHART_PADDING}" y="${labelY}" text-anchor="end">${xmlEscape(last.version)}</text>` +
    `<text class="c-label" x="${CHART_PADDING - 6}" y="${CHART_PADDING}" text-anchor="end" dominant-baseline="central">${max}</text>` +
    `<text class="c-label" x="${CHART_PADDING - 6}" y="${CHART_HEIGHT - CHART_PADDING}" text-anchor="end" dominant-baseline="central">${min}</text>` +
    `</svg>`
  );
}
