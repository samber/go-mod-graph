import type { APIRoute, GetStaticPaths } from 'astro';
import { renderBadge } from '../../lib/badge';
import { getDataset } from '../../lib/load';

export const getStaticPaths = (() => {
  return getDataset().modules.map((module) => ({
    params: { module: module.path },
    props: { total: module.latest.stats.total },
  }));
}) satisfies GetStaticPaths;

export const GET: APIRoute = ({ props }) => {
  const total = props['total'];
  if (typeof total !== 'number') {
    throw new Error('badge route rendered without a numeric "total" prop');
  }
  return new Response(renderBadge(total), { headers: { 'Content-Type': 'image/svg+xml' } });
};
