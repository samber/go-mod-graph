package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testToken = "tok-SECRET-123"
	testZone  = "zone42"
	// testWarmRate keeps warm-up tests fast; the limiter logic is the same at any rate.
	testWarmRate = 2000
)

type purgeCall struct {
	Files    []string `json:"files"`
	Prefixes []string `json:"prefixes"`
	Auth     string   `json:"-"`
	Path     string   `json:"-"`
}

// fakeCF records purge calls and replays scripted statuses before answering 200.
type fakeCF struct {
	mu       sync.Mutex
	calls    []purgeCall
	statuses []int // consumed one per request, then 200
	headers  http.Header
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var c purgeCall
	_ = json.NewDecoder(r.Body).Decode(&c)
	c.Auth, c.Path = r.Header.Get("Authorization"), r.URL.Path
	f.mu.Lock()
	f.calls = append(f.calls, c)
	status := http.StatusOK
	if len(f.statuses) > 0 {
		status, f.statuses = f.statuses[0], f.statuses[1:]
	}
	f.mu.Unlock()
	for k, v := range f.headers {
		w.Header()[k] = v
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, `{"success":true}`)
}

func writeList(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "list.txt")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func urls(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("https://example.test/m/%d/", i)
	}
	return out
}

func runPurgeCmd(t *testing.T, f *fakeCF, list string, siteURL string) (stdout, stderr string, sleeps []time.Duration, err error) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	env := map[string]string{"CF_API_TOKEN": testToken, "CF_ZONE_ID": testZone, "SITE_URL": siteURL}
	var out, errb bytes.Buffer
	err = run(context.Background(), []string{"purge", "-list", list, "-api-base", srv.URL},
		func(k string) string { return env[k] }, &out, &errb,
		func(d time.Duration) { sleeps = append(sleeps, d) })
	return out.String(), errb.String(), sleeps, err
}

func TestPurgeBatchesAt100(t *testing.T) {
	f := &fakeCF{}
	list := writeList(t, urls(250)...)
	out, _, _, err := runPurgeCmd(t, f, list, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(f.calls))
	}
	for i, want := range []int{100, 100, 50} {
		if got := len(f.calls[i].Files); got != want {
			t.Errorf("batch %d = %d files, want %d", i, got, want)
		}
	}
	if !strings.Contains(out, "250 files in 3 batches") {
		t.Errorf("stdout = %q", out)
	}
}

func TestPurgeSendsAuthAndZonePath(t *testing.T) {
	f := &fakeCF{}
	if _, _, _, err := runPurgeCmd(t, f, writeList(t, "https://example.test/top/"), ""); err != nil {
		t.Fatal(err)
	}
	c := f.calls[0]
	if c.Auth != "Bearer "+testToken {
		t.Errorf("Authorization = %q", c.Auth)
	}
	if c.Path != "/zones/"+testZone+"/purge_cache" {
		t.Errorf("path = %q", c.Path)
	}
}

func TestPurgeRetriesOn429ThenSucceeds(t *testing.T) {
	f := &fakeCF{statuses: []int{429, 503}}
	_, _, sleeps, err := runPurgeCmd(t, f, writeList(t, "https://example.test/top/"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 {
		t.Fatalf("calls = %d, want 3 (429, 503, 200)", len(f.calls))
	}
	if len(sleeps) != 2 || sleeps[1] != 2*sleeps[0] {
		t.Errorf("backoff = %v, want exponential", sleeps)
	}
}

func TestPurgeHonorsRetryAfter(t *testing.T) {
	f := &fakeCF{statuses: []int{429}, headers: http.Header{"Retry-After": {"7"}}}
	_, _, sleeps, err := runPurgeCmd(t, f, writeList(t, "https://example.test/top/"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sleeps) != 1 || sleeps[0] != 7*time.Second {
		t.Errorf("sleeps = %v, want [7s]", sleeps)
	}
}

func TestPurgeGivesUpAfterMaxAttempts(t *testing.T) {
	f := &fakeCF{statuses: []int{500, 500, 500, 500, 500, 500}}
	_, stderr, _, err := runPurgeCmd(t, f, writeList(t, "https://example.test/top/"), "")
	if err == nil {
		t.Fatal("want error")
	}
	if len(f.calls) != PurgeMaxAttempts {
		t.Errorf("calls = %d, want %d", len(f.calls), PurgeMaxAttempts)
	}
	for _, s := range []string{err.Error(), stderr} {
		if strings.Contains(s, testToken) {
			t.Errorf("token leaked: %q", s)
		}
	}
}

func TestPurgeDoesNotRetryClientErrors(t *testing.T) {
	f := &fakeCF{statuses: []int{403}}
	_, _, sleeps, err := runPurgeCmd(t, f, writeList(t, "https://example.test/top/"), "")
	if err == nil {
		t.Fatal("want error")
	}
	if len(f.calls) != 1 || len(sleeps) != 0 {
		t.Errorf("calls = %d sleeps = %d, want 1 and 0", len(f.calls), len(sleeps))
	}
}

func TestPurgeCompareMarkerUsesPrefix(t *testing.T) {
	f := &fakeCF{}
	list := writeList(t, "# compare-changed", "https://example.test/top/")
	out, _, _, err := runPurgeCmd(t, f, list, "https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls = %d, want files + prefix", len(f.calls))
	}
	if got := f.calls[1].Prefixes; len(got) != 1 || got[0] != "example.test/compare/" {
		t.Errorf("prefixes = %v", got)
	}
	if len(f.calls[0].Files) != 1 || strings.Contains(strings.Join(f.calls[0].Files, ","), "compare-changed") {
		t.Errorf("marker leaked into files: %v", f.calls[0].Files)
	}
	if !strings.Contains(out, "1 prefixes") {
		t.Errorf("stdout = %q", out)
	}
}

func TestPurgeMarkerDefaultsToProductionHost(t *testing.T) {
	f := &fakeCF{}
	if _, _, _, err := runPurgeCmd(t, f, writeList(t, "# compare-changed"), ""); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || f.calls[0].Prefixes[0] != "go-mod-graph.samber.dev/compare/" {
		t.Errorf("calls = %+v", f.calls)
	}
}

func TestPurgeEmptyListMakesNoAPICall(t *testing.T) {
	f := &fakeCF{}
	out, _, _, err := runPurgeCmd(t, f, writeList(t, "", "# just a comment"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %d, want 0", len(f.calls))
	}
	if !strings.Contains(out, "no API call") {
		t.Errorf("stdout = %q", out)
	}
}

func TestPurgeMissingListIsEmpty(t *testing.T) {
	f := &fakeCF{}
	_, _, _, err := runPurgeCmd(t, f, filepath.Join(t.TempDir(), "absent.txt"), "")
	if err != nil || len(f.calls) != 0 {
		t.Errorf("err = %v calls = %d", err, len(f.calls))
	}
}

func TestPurgeDeduplicatesURLs(t *testing.T) {
	f := &fakeCF{}
	list := writeList(t, "https://example.test/a/", "https://example.test/a/", "https://example.test/b/")
	if _, _, _, err := runPurgeCmd(t, f, list, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.calls[0].Files) != 2 {
		t.Errorf("files = %v", f.calls[0].Files)
	}
}

func TestPurgeRequiresCredentialsWhenWorkToDo(t *testing.T) {
	var out, errb bytes.Buffer
	err := run(context.Background(), []string{"purge", "-list", writeList(t, "https://example.test/a/")},
		func(string) string { return "" }, &out, &errb, nil)
	if err == nil || !strings.Contains(err.Error(), "CF_API_TOKEN") {
		t.Errorf("err = %v", err)
	}
}

func TestWarmCountsAndUserAgent(t *testing.T) {
	var hits, badUA atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("User-Agent") != WarmUserAgent {
			badUA.Add(1)
		}
		switch r.URL.Path {
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/boom":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = fmt.Fprint(w, "ok")
		}
	}))
	defer srv.Close()

	purge := writeList(t, srv.URL+"/a", srv.URL+"/missing", "# compare-changed")
	warm := writeList(t, srv.URL+"/b", srv.URL+"/boom", srv.URL+"/a")
	var out, errb bytes.Buffer
	err := run(context.Background(), []string{"warm", "-rate", fmt.Sprint(testWarmRate), "-list", purge, "-list", warm},
		func(string) string { return "" }, &out, &errb, nil)
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 4 { // /a deduplicated across both lists
		t.Errorf("hits = %d, want 4", hits.Load())
	}
	if badUA.Load() != 0 {
		t.Errorf("%d requests without the warm-up User-Agent", badUA.Load())
	}
	if !strings.Contains(out.String(), "4 urls, 2 ok, 1 not found (ignored), 1 failed") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestWarmRespectsRate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	const (
		n    = 20
		rate = 100
	)
	list := make([]string, n)
	for i := range list {
		list[i] = fmt.Sprintf("%s/%d", srv.URL, i)
	}
	start := time.Now()
	res := Warm(context.Background(), srv.Client(), list, rate, &bytes.Buffer{})
	// n requests at `rate` per second need at least (n-1)/rate seconds.
	if min := time.Duration(n-1) * time.Second / rate; time.Since(start) < min {
		t.Errorf("elapsed %v < %v: rate not enforced", time.Since(start), min)
	}
	if res.OK != n {
		t.Errorf("ok = %d", res.OK)
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errb bytes.Buffer
	if err := run(context.Background(), []string{"nope"}, func(string) string { return "" }, &out, &errb, nil); err == nil {
		t.Error("want error")
	}
}
