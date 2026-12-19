package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeS3 is an in-process S3 endpoint (path-style, one bucket) that accepts PUT only,
// storing content type, content encoding and x-amz-meta-* headers. The crawler reads through
// the CDN, so any GET, HEAD or LIST fails the test. It does not verify signatures.
// hook runs first and may take over a request.
type fakeS3 struct {
	t      *testing.T
	bucket string
	srv    *httptest.Server

	mu      sync.Mutex
	objects map[string]*fakeObject
	calls   map[string]int // "METHOD key" -> count
	hook    func(w http.ResponseWriter, r *http.Request) bool
}

type fakeObject struct {
	body    []byte
	headers http.Header // content-type, content-encoding, x-amz-meta-*
}

func newFakeS3(t *testing.T, bucket string) *fakeS3 {
	t.Helper()
	f := &fakeS3{t: t, bucket: bucket, objects: map[string]*fakeObject{}, calls: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeS3) callCount(method, key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method+" "+key]
}

func (f *fakeS3) object(key string) (*fakeObject, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	return o, ok
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	return out
}

func (f *fakeS3) s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>`+code+`</Code><Message>`+code+`</Message><RequestId>1</RequestId></Error>`)
}

func (f *fakeS3) serve(w http.ResponseWriter, r *http.Request) {
	prefix := "/" + f.bucket + "/"
	key := strings.TrimPrefix(r.URL.Path, prefix)
	f.mu.Lock()
	f.calls[r.Method+" "+key]++
	hook := f.hook
	f.mu.Unlock()
	if hook != nil && hook(w, r) {
		return
	}
	if r.Method != http.MethodPut {
		f.t.Errorf("S3 read call %s %s: the crawler must read through the CDN, never the storage API", r.Method, r.URL.RequestURI())
		f.s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	if !strings.HasPrefix(r.URL.Path, prefix) {
		f.s3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.s3Error(w, http.StatusBadRequest, "IncompleteBody")
		return
	}
	h := http.Header{}
	for k, v := range r.Header {
		lk := strings.ToLower(k)
		if lk == "content-type" || lk == "content-encoding" || strings.HasPrefix(lk, "x-amz-meta-") {
			h[http.CanonicalHeaderKey(k)] = v
		}
	}
	f.mu.Lock()
	f.objects[key] = &fakeObject{body: body, headers: h}
	f.mu.Unlock()
	w.Header().Set("ETag", `"etag"`)
	w.WriteHeader(http.StatusOK)
}

const (
	testBucket = "secret-bucket-name"
	testKeyID  = "AKIDTESTKEYID"
	testAppKey = "supersecretappkey"
)

func newTestS3(t *testing.T, f *fakeS3, attempts int) *S3Store {
	t.Helper()
	s, err := NewS3Store(S3Config{
		ForcePathStyle: true, Endpoint: f.srv.URL, Region: "us-east-1", AccessKeyID: testKeyID, SecretAccessKey: testAppKey, Bucket: f.bucket,
		Attempts: attempts, OpTimeout: testS3Timeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
