package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeS3 is an in-process S3 endpoint (path-style, one bucket): PUT, HEAD and
// GET of objects with content type, content encoding and x-amz-meta-* headers.
// It does not verify signatures. hook runs first and may take over a request.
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

func (f *fakeS3) s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>`+code+`</Code><Message>`+code+`</Message><RequestId>1</RequestId></Error>`)
}

// list answers ListObjectsV2 in one page, keys sorted.
func (f *fakeS3) list(w http.ResponseWriter, prefix string) {
	f.mu.Lock()
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	f.mu.Unlock()
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>` + f.bucket + `</Name><Prefix>` + prefix + `</Prefix>`)
	b.WriteString(`<KeyCount>` + strconv.Itoa(len(keys)) + `</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`)
	for _, k := range keys {
		b.WriteString(`<Contents><Key>` + k + `</Key><Size>1</Size></Contents>`)
	}
	b.WriteString(`</ListBucketResult>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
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
	if r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/"+f.bucket && r.URL.Query().Get("list-type") == "2" {
		f.list(w, r.URL.Query().Get("prefix"))
		return
	}
	if !strings.HasPrefix(r.URL.Path, prefix) {
		f.s3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	switch r.Method {
	case http.MethodPut:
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
	case http.MethodHead, http.MethodGet:
		o, ok := f.object(key)
		if !ok {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			f.s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		for k, v := range o.headers {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(o.body)))
		w.Header().Set("ETag", `"etag"`)
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(o.body)
		}
	default:
		f.s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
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
