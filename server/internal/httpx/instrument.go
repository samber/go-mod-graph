package httpx

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/samber/go-mod-graph/server/internal/bots"
)

const (
	// HumanSampleRate is the share of successful human requests that are logged (spec §11):
	// bots and errors are always logged, humans are the bulk of the volume and the least interesting.
	HumanSampleRate = 0.1
	// errorStatusFloor is the first status counted as an error for log sampling.
	errorStatusFloor = http.StatusBadRequest
	// htmlContentType prefixes the Content-Type of HTML documents (page views).
	htmlContentType = "text/html"
	// serverTimingHeader reports time spent in the app, visible in browser devtools and Cloudflare logs.
	serverTimingHeader = "Server-Timing"
)

// Observation is one finished request, as seen by metrics.
type Observation struct {
	Handler  string
	Method   string
	Status   int
	Class    bots.Class
	Crawler  string
	Verified bots.Verified
	// PageType is non-empty when the response is an HTML document; it equals the handler name.
	PageType string
	// Source is the referral source, set only for human HTML page views.
	Source bots.Source
	// Duration runs from middleware entry to the handler's return, i.e. the last byte handed to the server.
	Duration time.Duration
	Bytes    int64
}

// Recorder receives request observations. Implementations must be safe for concurrent use.
type Recorder interface {
	// InFlight adds delta to the in-flight gauge of one handler.
	InFlight(handler string, delta int)
	Observe(Observation)
}

// Classifier classifies a request.
type Classifier interface {
	Classify(*http.Request) bots.Result
}

// Config configures Instrument.
type Config struct {
	Classifier Classifier
	Recorder   Recorder
	Logger     *slog.Logger
	// Sample decides whether a finished request is logged. Defaults to NewSampler(HumanSampleRate, rand.Float64).
	Sample func(class bots.Class, status int) bool
}

// NewSampler logs every bot request and every error, and humanRate of successful human requests.
// rnd returns a uniform value in [0,1); it is injected so tests stay deterministic.
func NewSampler(humanRate float64, rnd func() float64) func(bots.Class, int) bool {
	return func(class bots.Class, status int) bool {
		if class != bots.ClassHuman || status >= errorStatusFloor {
			return true
		}
		return rnd() < humanRate
	}
}

// Instrument is the single middleware around every handler: it classifies the request, times it,
// records metrics, sets Server-Timing and writes one sampled JSON log line. It never logs IP
// addresses, the raw User-Agent, the raw Referer or the raw path/query.
func Instrument(cfg Config) func(http.Handler) http.Handler {
	sample := cfg.Sample
	if sample == nil {
		sample = NewSampler(HumanSampleRate, rand.Float64)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			result := cfg.Classifier.Classify(r)
			r, hd := withHolder(r, cfg.Recorder)
			rec := &statusWriter{ResponseWriter: w, status: http.StatusOK, start: start}

			// Deferred so a panicking handler is still counted (Recover marks the writer panicked).
			defer func() {
				status := rec.status
				if rec.panicked {
					status = http.StatusInternalServerError
				}
				obs := Observation{
					Handler: hd.name, Method: methodLabel(r.Method), Status: status,
					Class: result.Class, Crawler: result.Crawler, Verified: result.Verified,
					Duration: time.Since(start), Bytes: rec.bytes,
				}
				if strings.HasPrefix(rec.contentType, htmlContentType) {
					obs.PageType = hd.name
					if result.Class == bots.ClassHuman {
						obs.Source = bots.ReferralSource(r.Referer())
					}
				}
				cfg.Recorder.Observe(obs)
				if cfg.Logger != nil && sample(obs.Class, obs.Status) {
					logRequest(cfg.Logger, obs)
				}
			}()

			next.ServeHTTP(rec, r)
		})
	}
}

func logRequest(l *slog.Logger, o Observation) {
	attrs := []slog.Attr{
		slog.String("handler", o.Handler),
		slog.String("method", o.Method),
		slog.Int("status", o.Status),
		slog.Float64("duration_ms", durationMS(o.Duration)),
		slog.Int64("bytes", o.Bytes),
		slog.String("class", string(o.Class)),
		slog.String("crawler", o.Crawler),
		slog.String("verified", string(o.Verified)),
	}
	if o.PageType != "" {
		attrs = append(attrs, slog.String("page_type", o.PageType))
	}
	if o.Source != "" {
		attrs = append(attrs, slog.String("source", string(o.Source)))
	}
	level := slog.LevelInfo
	if o.Status >= http.StatusInternalServerError {
		level = slog.LevelError
	}
	l.LogAttrs(context.Background(), level, "request", attrs...)
}

func durationMS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// methodLabel bounds the method label: anything unusual is "other".
func methodLabel(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPost:
		return m
	default:
		return "other"
	}
}

// statusWriter records status, body size and content type, and stamps Server-Timing. It forwards
// http.Flusher, http.Hijacker and io.ReaderFrom so streaming, upgrades and sendfile keep working.
type statusWriter struct {
	http.ResponseWriter
	start       time.Time
	status      int
	bytes       int64
	contentType string
	wroteHeader bool
	panicked    bool
}

func (s *statusWriter) WriteHeader(status int) {
	if s.wroteHeader {
		return
	}
	s.wroteHeader = true
	s.status = status
	s.contentType = s.Header().Get("Content-Type")
	// Headers precede the body, so the value is the time to first byte; for the buffered responses
	// this server sends it is within microseconds of the total.
	s.Header().Set(serverTimingHeader, "app;dur="+strconv.FormatFloat(durationMS(time.Since(s.start)), 'f', 1, 64))
	s.ResponseWriter.WriteHeader(status)
}

func (s *statusWriter) Write(p []byte) (int, error) {
	s.WriteHeader(http.StatusOK)
	n, err := s.ResponseWriter.Write(p)
	s.bytes += int64(n)
	return n, err
}

// ReadFrom keeps the underlying writer's zero-copy path (sendfile) and still counts bytes.
func (s *statusWriter) ReadFrom(src io.Reader) (int64, error) {
	s.WriteHeader(http.StatusOK)
	var n int64
	var err error
	if rf, ok := s.ResponseWriter.(io.ReaderFrom); ok {
		n, err = rf.ReadFrom(src)
	} else {
		// Hide *statusWriter's own ReadFrom so io.Copy writes straight to the underlying writer.
		n, err = io.Copy(struct{ io.Writer }{s.ResponseWriter}, src)
	}
	s.bytes += n
	return n, err
}

// Flush implements http.Flusher.
func (s *statusWriter) Flush() {
	s.WriteHeader(http.StatusOK)
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack implements http.Hijacker.
func (s *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := s.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("httpx: underlying ResponseWriter does not support hijacking")
	}
	return hj.Hijack()
}

// Unwrap lets http.ResponseController reach the underlying writer (deadlines, full duplex).
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Recover turns a handler panic into a logged 500 and marks the request as failed for metrics, even
// when headers were already sent. http.ErrAbortHandler is re-raised: it is the documented way to cut
// a connection and must not be logged as a crash.
func Recover(l *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				sw, isStatusWriter := w.(*statusWriter)
				if isStatusWriter {
					sw.panicked = true
				}
				if v == http.ErrAbortHandler {
					panic(v)
				}
				l.Error("handler panic", slog.Any("panic", v), slog.String("method", r.Method))
				if !isStatusWriter || !sw.wroteHeader {
					http.Error(w, "internal server error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
