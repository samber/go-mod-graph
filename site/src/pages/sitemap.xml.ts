import type { APIRoute } from 'astro';
import { getDataset } from '../lib/load';
import { renderSitemap, sitemapEntries } from '../lib/pages';

export const GET: APIRoute = () =>
  new Response(renderSitemap(sitemapEntries(getDataset())), { headers: { 'Content-Type': 'application/xml' } });
