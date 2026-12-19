// Package config reads the server settings from environment variables.
package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	// DefaultPort is the port used when PORT is unset (Clever Cloud sets PORT itself).
	DefaultPort = "8080"

	// DefaultProductionOrigin is the public SPA origin allowed to call /proxy from a browser.
	DefaultProductionOrigin = "https://go-mod-graph.samber.dev"
	// DefaultDevOrigin is the Vite dev server origin, so `npm run dev` works against a local server.
	DefaultDevOrigin = "http://localhost:5173"

	// DefaultDataBaseURL is the public data API (Cloudflare in front of object storage). The server
	// reads it over HTTPS only and holds no storage credentials.
	DefaultDataBaseURL = "https://api.go-mod-graph.samber.dev/v1/"

	// DefaultSSRMaxInflight caps concurrent SSR requests. A render takes under 1 ms plus a cached
	// data read, so 64 absorbs crawler bursts on the single small instance while bounding memory.
	DefaultSSRMaxInflight = 64
)

// Config holds every setting read from the environment.
type Config struct {
	Port string
	// TrustedOrigins is the TRUSTED_ORIGINS list. /proxy sends only the first entry as its static
	// Access-Control-Allow-Origin; the others are validated but unused.
	TrustedOrigins []string
	// MetricsUser and MetricsPassword protect /metrics. When either is empty the route is not served.
	MetricsUser     string
	MetricsPassword string
	// DataBaseURL is the data API root (DATA_BASE_URL), with a trailing slash. Ignored when DataDir is set.
	DataBaseURL string
	// DataDir (DATA_DIR) reads a crawler output directory instead of the API. Development only.
	DataDir string
	// ReloadToken (RELOAD_TOKEN) enables POST /internal/reload. Empty: the route does not exist.
	ReloadToken string
	// SSRMaxInflight (SSR_MAX_INFLIGHT, > 0) is the number of SSR requests served at once; more are shed with a 503.
	SSRMaxInflight int
}

// Load builds a Config from getenv (os.Getenv in production, a map lookup in tests).
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Port:            valueOr(getenv("PORT"), DefaultPort),
		MetricsUser:     getenv("METRICS_USER"),
		MetricsPassword: getenv("METRICS_PASSWORD"),
		DataDir:         strings.TrimSpace(getenv("DATA_DIR")),
		ReloadToken:     getenv("RELOAD_TOKEN"),
	}

	dataBase, err := validateDataBaseURL(valueOr(getenv("DATA_BASE_URL"), DefaultDataBaseURL))
	if err != nil {
		return Config{}, fmt.Errorf("DATA_BASE_URL: %w", err)
	}
	cfg.DataBaseURL = dataBase

	cfg.SSRMaxInflight = DefaultSSRMaxInflight
	if raw := strings.TrimSpace(getenv("SSR_MAX_INFLIGHT")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("SSR_MAX_INFLIGHT: %q must be a positive integer", raw)
		}
		cfg.SSRMaxInflight = n
	}

	origins := []string{DefaultProductionOrigin, DefaultDevOrigin}
	if raw := strings.TrimSpace(getenv("TRUSTED_ORIGINS")); raw != "" {
		origins = splitList(raw)
	}
	if len(origins) == 0 {
		return Config{}, fmt.Errorf("TRUSTED_ORIGINS: no origin in %q", getenv("TRUSTED_ORIGINS"))
	}
	for _, o := range origins {
		if err := validateOrigin(o); err != nil {
			return Config{}, fmt.Errorf("TRUSTED_ORIGINS: %w", err)
		}
	}
	cfg.TrustedOrigins = origins

	return cfg, nil
}

func valueOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimSpace(v)
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// validateOrigin rejects entries that can never equal a browser Origin header
// (scheme://host[:port], no path): they would silently disable CORS for that entry.
func validateOrigin(o string) error {
	u, err := url.Parse(o)
	if err != nil {
		return fmt.Errorf("invalid origin %q: %w", o, err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("origin %q must look like https://host[:port]", o)
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("origin %q must not contain a path, query, fragment or credentials", o)
	}
	return nil
}

// validateDataBaseURL accepts an https URL, or http on a loopback host (tests and local mirrors),
// and returns it with exactly one trailing slash. The server only ever appends escaped relative
// paths to it, so the base is the single place the upstream host is decided.
func validateDataBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	secure := u.Scheme == "https" || (u.Scheme == "http" && loopback)
	if u.Host == "" || !secure {
		return "", fmt.Errorf("%q must be an https URL (http only for localhost)", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q must not contain credentials, query or fragment", raw)
	}
	return strings.TrimRight(u.String(), "/") + "/", nil
}
