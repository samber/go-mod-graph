import dagre from '@dagrejs/dagre';
import {
  GRAPH_CHAR_WIDTH,
  GRAPH_LABEL_MAX_CHARS,
  GRAPH_MARGIN,
  GRAPH_MAX_DEPTH,
  GRAPH_MAX_NODES,
  GRAPH_NODE_HEIGHT,
  GRAPH_NODE_PADDING_X,
  GRAPH_NODE_SEPARATION,
  GRAPH_RANK_SEPARATION,
  ROOT_NODE_INDEX,
} from './constants';
import { bfsDepths } from './stats';
import { num, xmlEscape } from './svg';
import type { Graph } from './types';

export type LayoutNode = { index: number; label: string; title: string; x: number; y: number; width: number; height: number; isRoot: boolean };
export type LayoutEdge = { from: number; to: number; points: { x: number; y: number }[] };
export type GraphLayout = {
  nodes: LayoutNode[];
  edges: LayoutEdge[];
  width: number;
  height: number;
  /** Nodes drawn vs nodes in the graph; differs when the caps apply. */
  shown: number;
  total: number;
};

/**
 * Pick the nodes to draw: BFS levels up to GRAPH_MAX_DEPTH, closest to the root first,
 * at most GRAPH_MAX_NODES, ties broken by path so the output is deterministic.
 */
export function selectNodes(graph: Graph): number[] {
  const depths = bfsDepths(graph);
  return graph.nodes
    .map((node, index) => ({ index, depth: depths[index] as number, path: node.path }))
    .filter((n) => n.depth >= 0 && n.depth <= GRAPH_MAX_DEPTH)
    .sort((a, b) => a.depth - b.depth || (a.path < b.path ? -1 : a.path > b.path ? 1 : 0))
    .slice(0, GRAPH_MAX_NODES)
    .map((n) => n.index);
}

/** Shorten a long path keeping its tail, which carries the module name. */
export function shortenLabel(path: string): string {
  if (path.length <= GRAPH_LABEL_MAX_CHARS) return path;
  return `…${path.slice(path.length - (GRAPH_LABEL_MAX_CHARS - 1))}`;
}

export function layoutGraph(graph: Graph): GraphLayout {
  const selected = selectNodes(graph);
  const inView = new Set(selected);
  const depths = bfsDepths(graph);

  const g = new dagre.graphlib.Graph();
  g.setGraph({
    rankdir: 'LR',
    ranksep: GRAPH_RANK_SEPARATION,
    nodesep: GRAPH_NODE_SEPARATION,
    marginx: GRAPH_MARGIN,
    marginy: GRAPH_MARGIN,
  });
  g.setDefaultEdgeLabel(() => ({}));

  for (const index of selected) {
    const node = graph.nodes[index];
    if (node === undefined) continue;
    const label = shortenLabel(node.path);
    g.setNode(String(index), {
      width: label.length * GRAPH_CHAR_WIDTH + GRAPH_NODE_PADDING_X * 2,
      height: GRAPH_NODE_HEIGHT,
    });
  }

  // Only edges pointing deeper: drops back/sideways edges, which keeps the layout acyclic and readable.
  const seen = new Set<string>();
  const edgeList: [number, number][] = [];
  for (const [from, to] of graph.edges) {
    const key = `${from}>${to}`;
    if (seen.has(key) || !inView.has(from) || !inView.has(to)) continue;
    if ((depths[to] as number) <= (depths[from] as number)) continue;
    seen.add(key);
    edgeList.push([from, to]);
    g.setEdge(String(from), String(to));
  }

  dagre.layout(g);

  const nodes: LayoutNode[] = selected.flatMap((index) => {
    const placed = g.node(String(index));
    const node = graph.nodes[index];
    if (placed === undefined || node === undefined) return [];
    return [
      {
        index,
        label: shortenLabel(node.path),
        title: `${node.path}@${node.version}`,
        x: placed.x,
        y: placed.y,
        width: placed.width,
        height: placed.height,
        isRoot: index === ROOT_NODE_INDEX,
      },
    ];
  });
  const edges: LayoutEdge[] = edgeList.map(([from, to]) => ({
    from,
    to,
    points: g.edge(String(from), String(to)).points,
  }));

  const dims = g.graph();
  return {
    nodes,
    edges,
    width: Math.ceil(dims.width ?? 0),
    height: Math.ceil(dims.height ?? 0),
    shown: nodes.length,
    total: graph.nodes.length,
  };
}

const ARROW_ID = 'graph-arrow';

/** Render a layout as a standalone, script-free SVG string. Colors come from CSS custom properties. */
export function renderGraphSvg(layout: GraphLayout, title: string, description: string): string {
  const edges = layout.edges
    .map((e) => {
      const d = e.points.map((p, i) => `${i === 0 ? 'M' : 'L'}${num(p.x)} ${num(p.y)}`).join(' ');
      return `<path class="g-edge" d="${d}" marker-end="url(#${ARROW_ID})"/>`;
    })
    .join('');
  const nodes = layout.nodes
    .map((n) => {
      const x = n.x - n.width / 2;
      const y = n.y - n.height / 2;
      return (
        `<g class="g-node${n.isRoot ? ' g-root' : ''}"><title>${xmlEscape(n.title)}</title>` +
        `<rect x="${num(x)}" y="${num(y)}" width="${num(n.width)}" height="${num(n.height)}" rx="6"/>` +
        `<text x="${num(n.x)}" y="${num(n.y)}" text-anchor="middle" dominant-baseline="central">${xmlEscape(n.label)}</text></g>`
      );
    })
    .join('');
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" class="graph-svg" role="img" aria-labelledby="graph-title graph-desc" ` +
    `width="${layout.width}" height="${layout.height}" viewBox="0 0 ${layout.width} ${layout.height}">` +
    `<title id="graph-title">${xmlEscape(title)}</title><desc id="graph-desc">${xmlEscape(description)}</desc>` +
    `<defs><marker id="${ARROW_ID}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">` +
    `<path d="M0 0L10 5L0 10z" class="g-arrow"/></marker></defs>` +
    `${edges}${nodes}</svg>`
  );
}
