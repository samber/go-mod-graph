package httpx

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/bots"
)

type fakeClassifier struct{ result bots.Result }

func (f fakeClassifier) Classify(*http.Request) bots.Result { return f.result }

type fakeRecorder struct {
	mu       sync.Mutex
	inflight map[string]int
	peak     map[string]int
	obs      []Observation
}

func newFakeRecorder() *fakeRecorder {
	return &fakeRecorder{inflight: map[string]int{}, peak: map[string]int{}}
}

func (f *fakeRecorder) InFlight(handler string, d int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inflight[handler] += d
	f.peak[handler] = max(f.peak[handler], f.inflight[handler])
}

func (f *fakeRecorder) Observe(o Observation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.obs = append(f.obs, o)
}

var human = bots.Result{Class: bots.ClassHuman, Crawler: bots.CrawlerNone, Verified: bots.VerifiedUnknown}
var googlebot = bots.Result{Class: bots.ClassSearchEngine, Crawler: "googlebot", Verified: bots.VerifiedTrue}

func chain(res bots.Result, sample func(bots.Class, int) bool, rec *fakeRecorder, logs io.Writer, h http.Handler) http.Handler {
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	return Instrument(Config{Classifier: fakeClassifier{res}, Recorder: rec, Logger: logger, Sample: sample})(Recover(logger)(h))
}

func run(t *testing.T, res bots.Result, sample func(bots.Class, int) bool, h http.Handler, req *http.Request) (*fakeRecorder, []map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	rec := newFakeRecorder()
	var buf bytes.Buffer
	resp := httptest.NewRecorder()
	chain(res, sample, rec, &buf, h).ServeHTTP(resp, req)

	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(l), &m), l)
		lines = append(lines, m)
	}
	return rec, lines, resp
}

func always(bots.Class, int) bool { return true }

func TestInstrumentRecordsHandlerStatusAndBytes(t *testing.T) {
	h := Named(HandlerProxy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("hello"))
	}))
	rec, _, _ := run(t, googlebot, always, h, httptest.NewRequest(http.MethodGet, "/proxy?path=x", http.NoBody))

	require.Len(t, rec.obs, 1)
	o := rec.obs[0]
	assert.Equal(t, HandlerProxy, o.Handler)
	assert.Equal(t, http.StatusTeapot, o.Status)
	assert.EqualValues(t, 5, o.Bytes)
	assert.Equal(t, "GET", o.Method)
	assert.Equal(t, bots.ClassSearchEngine, o.Class)
	assert.Equal(t, "googlebot", o.Crawler)
	assert.Empty(t, o.PageType, "JSON is not a page view")
	assert.Positive(t, o.Duration)
}

func TestInFlightIsTrackedPerHandler(t *testing.T) {
	inside := make(chan struct{})
	release := make(chan struct{})
	h := Named(HandlerSPA, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(inside)
		<-release
	}))
	rec := newFakeRecorder()
	mw := chain(human, always, rec, io.Discard, h)

	done := make(chan struct{})
	go func() {
		mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", http.NoBody))
		close(done)
	}()
	<-inside
	rec.mu.Lock()
	assert.Equal(t, 1, rec.inflight[HandlerSPA], "counted while running")
	rec.mu.Unlock()
	close(release)
	<-done

	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Zero(t, rec.inflight[HandlerSPA], "gauge returns to zero")
	assert.Equal(t, 1, rec.peak[HandlerSPA])
}

func TestUnclaimedRequestsAreNotFoundHandler(t *testing.T) {
	rec, _, _ := run(t, human, always, http.NotFoundHandler(), httptest.NewRequest(http.MethodGet, "/wp-login.php", http.NoBody))
	assert.Equal(t, HandlerNotFound, rec.obs[0].Handler)
	assert.Equal(t, http.StatusNotFound, rec.obs[0].Status)
}

func TestRenameReattributesTheRequest(t *testing.T) {
	h := Named(HandlerSPA, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Rename(r.Context(), HandlerNotFound)
		http.NotFound(w, r)
	}))
	rec, _, _ := run(t, human, always, h, httptest.NewRequest(http.MethodGet, "/x", http.NoBody))
	assert.Equal(t, HandlerNotFound, rec.obs[0].Handler)
	assert.Zero(t, rec.inflight[HandlerSPA], "in-flight decrements the name it incremented")
	assert.Zero(t, rec.inflight[HandlerNotFound])
}

func TestImplicit200AndMethodLabelIsBounded(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) })
	for method, want := range map[string]string{"GET": "GET", "HEAD": "HEAD", "POST": "POST", "OPTIONS": "OPTIONS", "PROPFIND": "other", "BREW": "other"} {
		rec, _, _ := run(t, human, always, h, httptest.NewRequest(method, "/", http.NoBody))
		assert.Equal(t, want, rec.obs[0].Method, method)
		assert.Equal(t, http.StatusOK, rec.obs[0].Status)
	}
}

func TestServerTimingHeader(t *testing.T) {
	pattern := regexp.MustCompile(`^app;dur=\d+\.\d$`)
	for name, h := range map[string]http.Handler{
		"explicit status": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }),
		"implicit 200":    http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) }),
		"error":           http.NotFoundHandler(),
		"panic":           http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, resp := run(t, human, always, h, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
			assert.Regexp(t, pattern, resp.Header().Get("Server-Timing"))
		})
	}
}

func TestHumanHTMLPageViewCarriesReferralSource(t *testing.T) {
	h := Named(HandlerSPA, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>"))
	}))
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("Referer", "https://chatgpt.com/c/123?secret=1")
	rec, lines, _ := run(t, human, always, h, req)

	o := rec.obs[0]
	assert.Equal(t, HandlerSPA, o.PageType)
	assert.Equal(t, bots.SourceChatGPT, o.Source)
	require.Len(t, lines, 1)
	assert.Equal(t, "chatgpt", lines[0]["source"])
	assert.NotContains(t, lines[0], "referer")
	assert.NotContains(t, lines[0], "referrer")
}

func TestBotPageViewHasNoReferralSource(t *testing.T) {
	h := Named(HandlerSPA, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>"))
	}))
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("Referer", "https://chatgpt.com/")
	rec, _, _ := run(t, googlebot, always, h, req)
	assert.Equal(t, HandlerSPA, rec.obs[0].PageType)
	assert.Empty(t, rec.obs[0].Source)
}

func TestLogLineFieldsAndPrivacy(t *testing.T) {
	h := Named(HandlerProxy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	req := httptest.NewRequest(http.MethodGet, "/proxy?path=/github.com/secret/mod/@v/list", http.NoBody)
	req.RemoteAddr = "203.0.113.77:51234"
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	req.Header.Set("User-Agent", "Mozilla/5.0 Googlebot/2.1 (private-token-xyz)")
	req.Header.Set("Referer", "https://example.com/private?token=abc")
	_, lines, _ := run(t, googlebot, always, h, req)

	require.Len(t, lines, 1)
	line := lines[0]
	assert.Equal(t, "request", line["msg"])
	assert.Equal(t, "proxy", line["handler"])
	assert.Equal(t, "GET", line["method"])
	assert.EqualValues(t, 200, line["status"])
	assert.Equal(t, "search_engine", line["class"])
	assert.Equal(t, "googlebot", line["crawler"])
	assert.Equal(t, "true", line["verified"])
	assert.Contains(t, line, "duration_ms")
	assert.EqualValues(t, 2, line["bytes"])

	raw, err := json.Marshal(line)
	require.NoError(t, err)
	for _, secret := range []string{"203.0.113.77", "198.51.100.9", "private-token-xyz", "token=abc", "secret/mod", "path="} {
		assert.NotContains(t, string(raw), secret)
	}
}

func TestSampling(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("x")) })
	fail := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	notFound := http.NotFoundHandler()

	tests := []struct {
		name    string
		res     bots.Result
		h       http.Handler
		rnd     float64
		wantLog bool
	}{
		{"human 2xx dropped when random is above the rate", human, ok, 0.5, false},
		{"human 2xx kept when random is below the rate", human, ok, 0.05, true},
		{"human 2xx at the rate boundary is dropped", human, ok, HumanSampleRate, false},
		{"human 4xx always kept", human, notFound, 0.99, true},
		{"human 5xx always kept", human, fail, 0.99, true},
		{"bot 2xx always kept", googlebot, ok, 0.99, true},
		{"verified false bot kept", bots.Result{Class: bots.ClassAITraining, Crawler: "gptbot", Verified: bots.VerifiedFalse}, ok, 0.99, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sample := NewSampler(HumanSampleRate, func() float64 { return tt.rnd })
			rec, lines, _ := run(t, tt.res, sample, tt.h, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
			assert.Len(t, rec.obs, 1, "metrics are never sampled")
			assert.Equal(t, tt.wantLog, len(lines) == 1)
		})
	}
}

func TestPanicBeforeHeadersIsRecordedAs500(t *testing.T) {
	h := Named(HandlerProxy, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec, lines, resp := run(t, human, always, h, httptest.NewRequest(http.MethodGet, "/proxy", http.NoBody))

	require.Len(t, rec.obs, 1)
	assert.Equal(t, http.StatusInternalServerError, rec.obs[0].Status)
	assert.Equal(t, http.StatusInternalServerError, resp.Code)
	assert.Zero(t, rec.inflight[HandlerProxy])
	var panicLogged bool
	for _, l := range lines {
		panicLogged = panicLogged || l["msg"] == "handler panic"
	}
	assert.True(t, panicLogged)
}

func TestPanicAfterHeadersIsStillRecordedAs5xx(t *testing.T) {
	h := Named(HandlerSPA, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("partial")) // 200 already on the wire
		panic("boom")
	}))
	rec, _, resp := run(t, human, always, h, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	assert.Equal(t, http.StatusOK, resp.Code, "the wire status cannot change")
	assert.Equal(t, http.StatusInternalServerError, rec.obs[0].Status, "metrics still count the failure")
}

func TestAbortHandlerIsReRaisedAndRecordedAs5xx(t *testing.T) {
	rec := newFakeRecorder()
	h := chain(human, always, rec, io.Discard, Named(HandlerProxy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("partial"))
		panic(http.ErrAbortHandler)
	})))

	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	})
	require.Len(t, rec.obs, 1)
	assert.Equal(t, http.StatusInternalServerError, rec.obs[0].Status)
	assert.Zero(t, rec.inflight[HandlerProxy])
}

func TestReadOnlyGuard(t *testing.T) {
	h := ReadOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	for method, want := range map[string]int{"GET": 200, "HEAD": 200, "POST": 405, "PUT": 405, "OPTIONS": 405, "DELETE": 405} {
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, httptest.NewRequest(method, "/", http.NoBody))
		assert.Equal(t, want, resp.Code, method)
		if want == 405 {
			assert.Equal(t, "GET, HEAD", resp.Header().Get("Allow"))
		}
	}
}

func TestNewSamplerBoundaries(t *testing.T) {
	s := NewSampler(0, func() float64 { return 0 })
	assert.False(t, s(bots.ClassHuman, 200), "rate 0 drops every healthy human request")
	s = NewSampler(1, func() float64 { return 0.999 })
	assert.True(t, s(bots.ClassHuman, 200), "rate 1 keeps everything")
}

// The wrapper sits in front of a real net/http server here, because httptest.ResponseRecorder
// implements none of Flusher, Hijacker or ReaderFrom.
func TestWrapperKeepsFlusherHijackerAndReaderFrom(t *testing.T) {
	rec := newFakeRecorder()
	mux := http.NewServeMux()
	mux.Handle("/flush", Named(HandlerSPA, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f, ok := w.(http.Flusher)
		require.True(t, ok, "wrapper must expose http.Flusher")
		_, _ = w.Write([]byte("first;"))
		f.Flush()
		_, _ = w.Write([]byte("second"))
	})))
	mux.Handle("/readfrom", Named(HandlerAsset, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rf, ok := w.(io.ReaderFrom)
		require.True(t, ok, "wrapper must expose io.ReaderFrom")
		n, err := rf.ReadFrom(strings.NewReader("0123456789"))
		assert.NoError(t, err)
		assert.EqualValues(t, 10, n)
	})))
	mux.Handle("/hijack", Named(HandlerProxy, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		require.True(t, ok, "wrapper must expose http.Hijacker")
		conn, buf, err := hj.Hijack()
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 8\r\nConnection: close\r\n\r\nhijacked")
		_ = buf.Flush()
	})))
	srv := httptest.NewServer(chain(human, always, rec, io.Discard, mux))
	t.Cleanup(srv.Close)

	get := func(path string) (string, http.Header) {
		resp, err := http.Get(srv.URL + path)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(b), resp.Header
	}

	body, hdr := get("/flush")
	assert.Equal(t, "first;second", body)
	assert.NotEmpty(t, hdr.Get("Server-Timing"))

	body, _ = get("/readfrom")
	assert.Equal(t, "0123456789", body)

	body, _ = get("/hijack")
	assert.Equal(t, "hijacked", body)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	byHandler := map[string]Observation{}
	for _, o := range rec.obs {
		byHandler[o.Handler] = o
	}
	assert.EqualValues(t, 12, byHandler[HandlerSPA].Bytes)
	assert.EqualValues(t, 10, byHandler[HandlerAsset].Bytes, "ReadFrom bytes are counted")
	assert.Equal(t, http.StatusOK, byHandler[HandlerAsset].Status, "ReadFrom sets the implicit 200")
}

func TestHijackFailsCleanlyWhenUnsupported(t *testing.T) {
	var gotErr error
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _, gotErr = w.(http.Hijacker).Hijack()
	})
	run(t, human, always, h, httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	require.Error(t, gotErr, "ResponseRecorder cannot hijack")
}
