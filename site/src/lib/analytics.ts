/**
 * Analytics tags copied verbatim from app/index.html so both sites report to the same properties.
 * The gtag bootstrap must push the `arguments` object (an array is ignored by gtag.js), which the
 * prefer-rest-params lint rule rejects in source form; keeping it as a string keeps it byte-identical.
 */
export const GTAG_ID = 'G-WX0SV4HR2B';
export const GTAG_SRC = `https://www.googletagmanager.com/gtag/js?id=${GTAG_ID}`;

export const GTAG_INIT_SCRIPT = `
      window.dataLayer = window.dataLayer || [];
      function gtag(){dataLayer.push(arguments);}
      gtag('js', new Date());

      gtag('config', '${GTAG_ID}');
    `;

export const AHREFS_SRC = 'https://analytics.ahrefs.com/analytics.js';
export const AHREFS_KEY = 'ZlVVDleFCGZPB8Nd2KkKrw';
