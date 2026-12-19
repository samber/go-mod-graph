package app

import (
	"encoding/json"
	"net/http"
	"runtime"
	"runtime/debug"
	"time"
)

// serviceName is reported by /health; unchanged from the previous proxy-only binary so existing monitors keep matching.
const serviceName = "go-mod-graph-proxy"

type healthResponse struct {
	Status    string  `json:"status"`
	Service   string  `json:"service"`
	Version   string  `json:"version"`
	GoVersion string  `json:"go_version"`
	StartedAt string  `json:"started_at"`
	ElapsedMS float64 `json:"elapsed_ms"`
}

// NewHealth returns the /health handler. The server has no dependency to ping (data reads arrive
// with the SSR routes), so it always answers ok while the process serves requests.
func NewHealth(startedAt time.Time) http.Handler {
	version := buildVersion()
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		begin := time.Now()
		body := healthResponse{
			Status:    "ok",
			Service:   serviceName,
			Version:   version,
			GoVersion: runtime.Version(),
			StartedAt: startedAt.UTC().Format(time.RFC3339),
		}
		body.ElapsedMS = float64(time.Since(begin).Microseconds()) / 1000
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(body) // a failed write means the client left
	})
}

// buildVersion returns the VCS revision stamped by `go build`, or "dev" outside a git checkout.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && s.Value != "" {
			return s.Value
		}
	}
	return "dev"
}
