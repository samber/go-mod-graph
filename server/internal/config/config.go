// Package config reads the server settings from environment variables.
package config

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	// DefaultPort is the port used when PORT is unset (Clever Cloud sets PORT itself).
	DefaultPort = "8080"

	// DefaultProductionOrigin is the public SPA origin allowed to call /proxy from a browser.
	DefaultProductionOrigin = "https://go-mod-graph.samber.dev"
	// DefaultDevOrigin is the Vite dev server origin, so `npm run dev` works against a local server.
	DefaultDevOrigin = "http://localhost:5173"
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
}

// Load builds a Config from getenv (os.Getenv in production, a map lookup in tests).
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Port:            valueOr(getenv("PORT"), DefaultPort),
		MetricsUser:     getenv("METRICS_USER"),
		MetricsPassword: getenv("METRICS_PASSWORD"),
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
