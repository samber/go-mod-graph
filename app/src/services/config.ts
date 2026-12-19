// Proxy base URL - configurable via VITE_GO_MOD_PROXY_URL environment variable.
// Unset means same origin: the Go server serves both the SPA and /proxy.
// For `npm run dev`, set VITE_GO_MOD_PROXY_URL=http://localhost:8080 (or run the built server).
export const LOCAL_PROXY_URL = import.meta.env.VITE_GO_MOD_PROXY_URL || '';
