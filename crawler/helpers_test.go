package main

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/mod/module"
)

func TestMain(m *testing.M) {
	// Retry warnings are expected noise in error-path tests.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

// Test HTTP options: tiny backoff and few attempts keep error-path tests fast.
var testHTTP = HTTPOptions{Timeout: 2 * time.Second, Attempts: 3, Backoff: time.Millisecond}

var fixedNow = time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

// fakeProxy is an in-memory GOPROXY serving fixtures keyed by escaped URL path.
type fakeProxy struct {
	t      *testing.T
	mu     sync.Mutex
	files  map[string]string
	script map[string][]int  // path -> statuses returned (in order) before serving normally
	times  map[string]string // "mod@ver" -> publish time served in .info
	hits   map[string]int
	srv    *httptest.Server
}

func newFakeProxy(t *testing.T) *fakeProxy {
	t.Helper()
	f := &fakeProxy{t: t, files: map[string]string{}, script: map[string][]int{}, times: map[string]string{}, hits: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeProxy) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.EscapedPath()
	f.mu.Lock()
	f.hits[path]++
	if s := f.script[path]; len(s) > 0 {
		status := s[0]
		f.script[path] = s[1:]
		f.mu.Unlock()
		http.Error(w, "scripted", status)
		return
	}
	body, ok := f.files[path]
	f.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func esc(t *testing.T, mod string) string {
	t.Helper()
	e, err := module.EscapePath(mod)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func escV(t *testing.T, ver string) string {
	t.Helper()
	e, err := module.EscapeVersion(ver)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// addMod registers go.mod and .info of mod@ver. requires is a list of "path version".
func (f *fakeProxy) addMod(mod, ver, goDirective string, requires ...string) {
	var b strings.Builder
	fmt.Fprintf(&b, "module %s\n\n", mod)
	if goDirective != "" {
		fmt.Fprintf(&b, "go %s\n\n", goDirective)
	}
	for _, r := range requires {
		fmt.Fprintf(&b, "require %s\n", r)
	}
	f.addRawMod(mod, ver, b.String())
}

func (f *fakeProxy) addRawMod(mod, ver, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	base := "/" + esc(f.t, mod) + "/@v/" + escV(f.t, ver)
	f.files[base+".mod"] = content
	f.files[base+".info"] = fmt.Sprintf(`{"Version":%q,"Time":%q}`, ver, f.timeOf(mod, ver))
}

const defaultInfoTime = "2024-01-02T03:04:05Z"

func (f *fakeProxy) timeOf(mod, ver string) string {
	if t, ok := f.times[mod+"@"+ver]; ok {
		return t
	}
	return defaultInfoTime
}

// setTime sets the publish time of mod@ver and refreshes its .info.
func (f *fakeProxy) setTime(mod, ver, ts string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.times[mod+"@"+ver] = ts
	f.files["/"+esc(f.t, mod)+"/@v/"+escV(f.t, ver)+".info"] = fmt.Sprintf(`{"Version":%q,"Time":%q}`, ver, ts)
}

func (f *fakeProxy) setList(mod string, versions ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files["/"+esc(f.t, mod)+"/@v/list"] = strings.Join(versions, "\n") + "\n"
}

func (f *fakeProxy) setLatest(mod, ver string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files["/"+esc(f.t, mod)+"/@latest"] = fmt.Sprintf(`{"Version":%q,"Time":"2024-01-02T03:04:05Z"}`, ver)
}

// setFile overrides the body served at the escaped URL path.
func (f *fakeProxy) setFile(path, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[path] = body
}

func (f *fakeProxy) delete(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, path)
}

func (f *fakeProxy) setScript(path string, statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.script[path] = statuses
}

func (f *fakeProxy) hitCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

// hitsWithSuffix counts requests whose path ends with suffix.
func (f *fakeProxy) hitsWithSuffix(suffix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for p, c := range f.hits {
		if strings.HasSuffix(p, suffix) {
			n += c
		}
	}
	return n
}

func (f *fakeProxy) allPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.hits {
		out = append(out, p)
	}
	return out
}
