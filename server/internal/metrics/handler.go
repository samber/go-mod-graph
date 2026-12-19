package metrics

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// ErrMissingCredentials is returned when the metrics endpoint would be served without a login.
var ErrMissingCredentials = errors.New("METRICS_USER and METRICS_PASSWORD must both be set")

const basicAuthRealm = `Basic realm="metrics", charset="UTF-8"`

// Handler returns the /metrics handler behind HTTP basic auth. It refuses to build an
// unauthenticated handler: the caller then leaves the route unregistered.
func (m *Metrics) Handler(user, password string) (http.Handler, error) {
	if user == "" || password == "" {
		return nil, ErrMissingCredentials
	}
	inner := promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})

	// Compare fixed-size digests: ConstantTimeCompare leaks the length of unequal inputs, and
	// hashing first makes the length of the secret unobservable.
	wantUser, wantPass := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		gotUser, gotPass, ok := r.BasicAuth()
		gu, gp := sha256.Sum256([]byte(gotUser)), sha256.Sum256([]byte(gotPass))
		// Evaluate both comparisons before branching so timing does not reveal which one failed.
		userOK := subtle.ConstantTimeCompare(gu[:], wantUser[:])
		passOK := subtle.ConstantTimeCompare(gp[:], wantPass[:])
		if !ok || userOK&passOK != 1 {
			w.Header().Set("WWW-Authenticate", basicAuthRealm)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		inner.ServeHTTP(w, r)
	}), nil
}
