package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testS3Timeout keeps timeout tests fast; real operations on the in-process fake take microseconds.
const testS3Timeout = 3 * time.Second

func TestS3PutStoresBodyAndHeaders(t *testing.T) {
	f := newFakeS3(t, testBucket)
	s := newTestS3(t, f, 1)
	require.NoError(t, s.Put(context.Background(), "v1/modules/x/@v/v1.0.0.json", []byte("body"), PutOptions{
		ContentType: mediaJSON, ContentEncoding: contentEncodingGzip, Metadata: map[string]string{metaSHA256: "abc123"},
	}))
	obj, ok := f.object("v1/modules/x/@v/v1.0.0.json")
	require.True(t, ok)
	assert.Equal(t, "body", string(obj.body))
	assert.Equal(t, mediaJSON, obj.headers.Get("Content-Type"))
	assert.Equal(t, "gzip", obj.headers.Get("Content-Encoding"))
	assert.Equal(t, "abc123", obj.headers.Get("X-Amz-Meta-Sha256"))
}

// The Publisher decides what to upload from what the reader serves (the CDN in production);
// here a local tree stands in for it, and the S3 fake only receives the puts.
func TestS3PublisherNeverUploadsOrReadsBackAKeyTwice(t *testing.T) {
	f := newFakeS3(t, testBucket)
	p := NewPublisher(splitStore{Reader: NewLocalStore(t.TempDir()), Writer: newTestS3(t, f, 1)})
	ctx := context.Background()
	wrote, err := p.PutImmutable(ctx, "v1/k.json", []byte(`{"a":1}`), mediaJSON)
	require.NoError(t, err)
	assert.True(t, wrote)
	wrote, err = p.PutImmutable(ctx, "v1/k.json", []byte(`{"a":2}`), mediaJSON)
	require.NoError(t, err)
	assert.False(t, wrote, "written during the run: never uploaded twice")
	assert.Equal(t, 1, f.callCount("PUT", "v1/k.json"))
	assert.EqualValues(t, 1, p.skippedExisting.Load())
}

func TestS3Forbidden(t *testing.T) {
	f := newFakeS3(t, testBucket)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		f.s3Error(w, http.StatusForbidden, "AccessDenied")
		return true
	}
	require.Error(t, newTestS3(t, f, 1).Put(context.Background(), "k", []byte("x"), PutOptions{}))
}

func TestS3ServerErrorFailsAfterAttempts(t *testing.T) {
	f := newFakeS3(t, testBucket)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		f.s3Error(w, http.StatusInternalServerError, "InternalError")
		return true
	}
	require.Error(t, newTestS3(t, f, 1).Put(context.Background(), "k", []byte("x"), PutOptions{}))
}

func TestS3RetriesTransientServerError(t *testing.T) {
	f := newFakeS3(t, testBucket)
	failures := 1
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if failures > 0 {
			failures--
			f.s3Error(w, http.StatusServiceUnavailable, "SlowDown")
			return true
		}
		return false
	}
	require.NoError(t, newTestS3(t, f, 3).Put(context.Background(), "k", []byte("x"), PutOptions{}))
	_, ok := f.object("k")
	assert.True(t, ok)
}

func TestS3Timeout(t *testing.T) {
	f := newFakeS3(t, testBucket)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return true
	}
	s, err := NewS3Store(S3Config{ForcePathStyle: true, Endpoint: f.srv.URL, Region: "us-east-1", AccessKeyID: testKeyID, SecretAccessKey: testAppKey, Bucket: testBucket, Attempts: 1, OpTimeout: 150 * time.Millisecond})
	require.NoError(t, err)
	start := time.Now()
	require.Error(t, s.Put(context.Background(), "k", []byte("x"), PutOptions{}))
	assert.Less(t, time.Since(start), testS3Timeout, "bounded by the per-operation timeout")
}

func TestS3PutMalformedResponse(t *testing.T) {
	f := newFakeS3(t, testBucket)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>not xml s3 error"))
		return true
	}
	require.Error(t, newTestS3(t, f, 1).Put(context.Background(), "k", []byte("x"), PutOptions{}))
}

func TestS3ErrorsNeverLeakSecretsOrBucket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close()) // nothing listens: connection refused
	s, err := NewS3Store(S3Config{ForcePathStyle: true, Endpoint: "http://" + addr, Region: "us-east-1", AccessKeyID: testKeyID, SecretAccessKey: testAppKey, Bucket: testBucket, Attempts: 1, OpTimeout: testS3Timeout})
	require.NoError(t, err)
	err = s.Put(context.Background(), "some/key.json", []byte("x"), PutOptions{})
	require.Error(t, err)
	msg := err.Error()
	assert.NotContains(t, msg, testBucket)
	assert.NotContains(t, msg, testAppKey)
	assert.NotContains(t, msg, testKeyID)
	assert.Contains(t, msg, "some/key.json")
	assert.Contains(t, msg, redactedBucket)
}

func TestNewS3StoreConfig(t *testing.T) {
	_, err := NewS3Store(S3Config{})
	require.ErrorIs(t, err, errUsage)
	base := S3Config{Endpoint: "s3.example.test", AccessKeyID: "k", SecretAccessKey: "a", Bucket: "b"}
	_, err = NewS3Store(base)
	require.NoError(t, err, "no region configured: the neutral default applies")
	withHTTPS := base
	withHTTPS.Endpoint = "https://s3.example.test:443/"
	withHTTPS.ForcePathStyle = true
	_, err = NewS3Store(withHTTPS)
	require.NoError(t, err)
	for _, mode := range []string{"", checksumWhenRequired, checksumWhenSupported} {
		c := base
		c.ChecksumMode = mode
		_, err = NewS3Store(c)
		require.NoError(t, err, mode)
	}
	bad := base
	bad.ChecksumMode = "sometimes"
	_, err = NewS3Store(bad)
	require.ErrorIs(t, err, errUsage)
}
