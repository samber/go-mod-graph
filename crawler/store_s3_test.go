package main

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testS3Timeout keeps timeout tests fast; real operations on the in-process fake take microseconds.
const testS3Timeout = 3 * time.Second

func TestS3PutHeadGetRoundTrip(t *testing.T) {
	f := newFakeS3(t, testBucket)
	s := newTestS3(t, f, 1)
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "v1/modules/x/@v/v1.0.0.json", []byte("body"), PutOptions{
		ContentType: mediaJSON, ContentEncoding: contentEncodingGzip, Metadata: map[string]string{metaSHA256: "abc123"},
	}))
	obj, ok := f.object("v1/modules/x/@v/v1.0.0.json")
	require.True(t, ok)
	assert.Equal(t, mediaJSON, obj.headers.Get("Content-Type"))
	assert.Equal(t, "gzip", obj.headers.Get("Content-Encoding"))
	assert.Equal(t, "abc123", obj.headers.Get("X-Amz-Meta-Sha256"))

	info, err := s.Head(ctx, "v1/modules/x/@v/v1.0.0.json")
	require.NoError(t, err)
	assert.EqualValues(t, 4, info.Size)
	assert.Equal(t, "abc123", info.Metadata[metaSHA256])
	got, err := s.Get(ctx, "v1/modules/x/@v/v1.0.0.json")
	require.NoError(t, err)
	assert.Equal(t, "body", string(got))
}

func TestS3ListByPrefix(t *testing.T) {
	f := newFakeS3(t, testBucket)
	s := newTestS3(t, f, 1)
	ctx := context.Background()
	for _, k := range []string{"m/a/@v/v1.json", "m/a/@v/v2.json", "m/b/@v/v1.json"} {
		require.NoError(t, s.Put(ctx, k, []byte("x"), PutOptions{}))
	}
	got, err := s.List(ctx, "m/a/@v/")
	require.NoError(t, err)
	assert.Equal(t, []string{"m/a/@v/v1.json", "m/a/@v/v2.json"}, got)
	got, err = s.List(ctx, "nothing/")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestS3ListForbidden(t *testing.T) {
	f := newFakeS3(t, testBucket)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		f.s3Error(w, http.StatusForbidden, "AccessDenied")
		return true
	}
	_, err := newTestS3(t, f, 1).List(context.Background(), "m/")
	require.Error(t, err)
}

func TestS3MissingIsErrNotExist(t *testing.T) {
	f := newFakeS3(t, testBucket)
	s := newTestS3(t, f, 1)
	_, err := s.Head(context.Background(), "nope")
	require.ErrorIs(t, err, ErrNotExist, "HEAD 404")
	_, err = s.Get(context.Background(), "nope")
	require.ErrorIs(t, err, ErrNotExist, "GET 404 NoSuchKey")
}

func TestS3PublisherImmutableSkipsExisting(t *testing.T) {
	f := newFakeS3(t, testBucket)
	p := NewPublisher(newTestS3(t, f, 1))
	ctx := context.Background()
	wrote, err := p.PutImmutable(ctx, "k.json", []byte(`{"a":1}`), mediaJSON)
	require.NoError(t, err)
	assert.True(t, wrote)
	wrote, err = p.PutImmutable(ctx, "k.json", []byte(`{"a":2}`), mediaJSON)
	require.NoError(t, err)
	assert.False(t, wrote)
	assert.Equal(t, 1, f.callCount("PUT", "k.json"), "an immutable object is uploaded once")
	assert.EqualValues(t, 1, p.skippedExisting.Load())
	got, err := p.Get(ctx, "k.json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":1}`, string(got), "existing content untouched")
}

func TestS3PublisherMutableSkipsSameSHA256(t *testing.T) {
	f := newFakeS3(t, testBucket)
	p := NewPublisher(newTestS3(t, f, 1))
	ctx := context.Background()
	for i, tc := range []struct {
		body      string
		wantWrote bool
	}{{`{"v":1}`, true}, {`{"v":1}`, false}, {`{"v":2}`, true}, {`{"v":2}`, false}} {
		wrote, err := p.PutMutable(ctx, "g.json", []byte(tc.body), mediaJSON)
		require.NoError(t, err, i)
		assert.Equal(t, tc.wantWrote, wrote, i)
	}
	assert.Equal(t, 2, f.callCount("PUT", "g.json"))
	assert.EqualValues(t, 2, p.skippedSame.Load())
	obj, _ := f.object("g.json")
	assert.Equal(t, sha256Hex([]byte(`{"v":2}`)), obj.headers.Get("X-Amz-Meta-Sha256"))
	assert.Equal(t, "gzip", obj.headers.Get("Content-Encoding"))
	assert.Equal(t, mediaJSON, obj.headers.Get("Content-Type"))
	assert.Equal(t, byte(gzipMagic1), obj.body[0], "uploaded body is gzip")
}

func TestS3PublisherMutableUploadsWhenMetadataMissing(t *testing.T) {
	f := newFakeS3(t, testBucket)
	s := newTestS3(t, f, 1)
	require.NoError(t, s.Put(context.Background(), "g.json", []byte("old"), PutOptions{}))
	wrote, err := NewPublisher(s).PutMutable(context.Background(), "g.json", []byte(`{}`), mediaJSON)
	require.NoError(t, err)
	assert.True(t, wrote, "an object without sha256 metadata is replaced")
}

func TestS3Forbidden(t *testing.T) {
	f := newFakeS3(t, testBucket)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		f.s3Error(w, http.StatusForbidden, "AccessDenied")
		return true
	}
	s := newTestS3(t, f, 1)
	ctx := context.Background()
	_, err := s.Head(ctx, "k")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotExist, "403 is not absence: the publisher must not overwrite on it")
	_, err = NewPublisher(s).PutImmutable(ctx, "k", []byte("x"), mediaJSON)
	require.Error(t, err)
	assert.Zero(t, f.callCount("PUT", "k"), "no upload after a failed HEAD")
	require.Error(t, s.Put(ctx, "k", []byte("x"), PutOptions{}))
	_, err = s.Get(ctx, "k")
	require.Error(t, err)
}

func TestS3ServerErrorFailsAfterAttempts(t *testing.T) {
	f := newFakeS3(t, testBucket)
	f.hook = func(w http.ResponseWriter, r *http.Request) bool {
		f.s3Error(w, http.StatusInternalServerError, "InternalError")
		return true
	}
	s := newTestS3(t, f, 1)
	_, err := s.Head(context.Background(), "k")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotExist)
	require.Error(t, s.Put(context.Background(), "k", []byte("x"), PutOptions{}))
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
	s := newTestS3(t, f, 3)
	require.NoError(t, s.Put(context.Background(), "k", []byte("x"), PutOptions{}))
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
	_, err = s.Head(context.Background(), "k")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotExist)
	assert.Less(t, time.Since(start), testS3Timeout, "bounded by the per-operation timeout")
}

func TestS3MalformedResponses(t *testing.T) {
	t.Run("not http", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("this is not http\r\n\r\n"))
				_ = c.Close()
			}
		}()
		s, err := NewS3Store(S3Config{ForcePathStyle: true, Endpoint: "http://" + ln.Addr().String(), Region: "us-east-1", AccessKeyID: testKeyID, SecretAccessKey: testAppKey, Bucket: testBucket, Attempts: 1, OpTimeout: testS3Timeout})
		require.NoError(t, err)
		_, err = s.Head(context.Background(), "k")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotExist)
	})
	t.Run("truncated body", func(t *testing.T) {
		f := newFakeS3(t, testBucket)
		f.hook = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet {
				return false
			}
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("short"))
			return true
		}
		s := newTestS3(t, f, 1)
		_, err := s.Get(context.Background(), "k")
		require.Error(t, err)
	})
	t.Run("garbage error body", func(t *testing.T) {
		f := newFakeS3(t, testBucket)
		f.hook = func(w http.ResponseWriter, r *http.Request) bool {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>not xml s3 error"))
			return true
		}
		s := newTestS3(t, f, 1)
		_, err := s.Get(context.Background(), "k")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrNotExist)
	})
}

func TestS3ErrorsNeverLeakSecretsOrBucket(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close()) // nothing listens: connection refused
	s, err := NewS3Store(S3Config{ForcePathStyle: true, Endpoint: "http://" + addr, Region: "us-east-1", AccessKeyID: testKeyID, SecretAccessKey: testAppKey, Bucket: testBucket, Attempts: 1, OpTimeout: testS3Timeout})
	require.NoError(t, err)
	_, err = s.Head(context.Background(), "some/key.json")
	require.Error(t, err)
	msg := err.Error()
	assert.NotContains(t, msg, testBucket)
	assert.NotContains(t, msg, testAppKey)
	assert.NotContains(t, msg, testKeyID)
	assert.Contains(t, msg, "some/key.json")
	assert.True(t, strings.Contains(msg, redactedBucket), msg)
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
