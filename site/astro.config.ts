import { defineConfig } from 'astro/config';
import { SITE_URL } from './src/lib/constants';

export default defineConfig({
  site: SITE_URL,
  output: 'static',
  // Every URL ends with "/" (spec); directory format emits <path>/index.html.
  trailingSlash: 'always',
  build: {
    format: 'directory',
    // One shared stylesheet: inlining saves a render-blocking request on every page.
    inlineStylesheets: 'always',
  },
  compressHTML: true,
});
