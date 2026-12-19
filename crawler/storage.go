package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"golang.org/x/mod/module"
)

const (
	// dataPrefix is the schema major version: a breaking change moves to "v2/".
	dataPrefix = "v1/"
	// metaSHA256 is the object metadata key holding the SHA-256 of the uncompressed bytes.
	metaSHA256 = "sha256"
	// contentEncodingGzip is stored on every data object so CDNs and browsers decode transparently.
	contentEncodingGzip = "gzip"
	mediaJSON           = "application/json"
	mediaXML            = "application/xml"
	mediaText           = "text/plain; charset=utf-8"
	// Extensions of the raw proxy files cached next to each version's graph file.
	rawModExt  = ".mod"
	rawInfoExt = ".info"
	// gzipMagic1/2 start every gzip stream; JSON and XML never start with 0x1f, so
	// they identify a body an HTTP client already decoded or not.
	gzipMagic1 = 0x1f
	gzipMagic2 = 0x8b
	// maxDecodedBytes bounds gzip decompression (zip-bomb guard); data files are KBs, sitemaps a few MB.
	maxDecodedBytes = 256 << 20
)

// ErrNotExist is returned by a Store for a missing object.
var ErrNotExist = errors.New("object does not exist")

// ObjectInfo is what Head reports about a stored object.
type ObjectInfo struct {
	Size     int64
	Metadata map[string]string // lower-case keys
}

// PutOptions are the HTTP-level attributes stored with an object.
type PutOptions struct {
	ContentType     string
	ContentEncoding string
	Metadata        map[string]string
}

// Store is a flat key/value object store: a local directory or an S3 bucket.
// Keys are slash-separated and never start with a slash.
type Store interface {
	// Head returns ErrNotExist (wrapped) when the key is absent.
	Head(ctx context.Context, key string) (ObjectInfo, error)
	// Get returns the stored bytes (still gzip-encoded for data objects), or ErrNotExist.
	Get(ctx context.Context, key string) ([]byte, error)
	// Put creates or replaces key atomically: readers never see a partial object.
	Put(ctx context.Context, key string, body []byte, opts PutOptions) error
	// List returns every key under prefix (a "/"-terminated directory prefix), sorted.
	List(ctx context.Context, prefix string) ([]string, error)
}

// tempCleaner is implemented by stores that can leave stale in-flight files.
type tempCleaner interface {
	CleanTemps() (int, error)
}

// versionKey is the key of the graph file of mod@ver.
func versionKey(mod, ver string) (string, error) {
	return versionFileKey(mod, ver, ".json")
}

// versionFileKey is the key of a file of mod@ver; every file of a version shares one directory.
func versionFileKey(mod, ver, ext string) (string, error) {
	dir, err := moduleKeyDir(mod)
	if err != nil {
		return "", err
	}
	esc, err := module.EscapeVersion(ver)
	if err != nil {
		return "", fmt.Errorf("escape version %q: %w", ver, err)
	}
	return dir + "/@v/" + esc + ext, nil
}

func indexKey(mod string) (string, error) {
	dir, err := moduleKeyDir(mod)
	if err != nil {
		return "", err
	}
	return dir + "/@index.json", nil
}

func moduleKeyDir(mod string) (string, error) {
	esc, err := module.EscapePath(mod)
	if err != nil {
		return "", fmt.Errorf("escape module path %q: %w", mod, err)
	}
	return dataPrefix + "modules/" + esc, nil
}

// rawKey is the key of a raw cache file, stored next to the graph file of the same version.
// ext is rawModExt or rawInfoExt.
func rawKey(mod, ver, ext string) (string, error) {
	key, err := versionFileKey(mod, ver, ext)
	if err != nil {
		// A requirement naming an invalid module path or version is a permanent property of that go.mod, not a transient failure.
		return "", fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	return key, nil
}

// rawPutOptions returns the content type served for a raw file. Raw files stay uncompressed
// (no content encoding, no sha256 metadata): their bytes are exactly the proxy's.
func rawPutOptions(ext string) PutOptions {
	if ext == rawInfoExt {
		return PutOptions{ContentType: mediaJSON}
	}
	return PutOptions{ContentType: mediaText}
}

// Publisher writes the data API: gzip-compressed, with a sha256 metadata of the
// plain bytes, skipping uploads that would not change anything.
type Publisher struct {
	store Store

	uploaded        atomic.Int64
	bytesUploaded   atomic.Int64
	skippedExisting atomic.Int64 // immutable object already present
	skippedSame     atomic.Int64 // mutable object with identical sha256
}

// NewPublisher wraps store.
func NewPublisher(store Store) *Publisher { return &Publisher{store: store} }

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// gzipBytes compresses deterministically: no header timestamp or name, fixed level.
func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// gunzipIfNeeded decodes body when it is gzip; plain bodies pass through
// (some HTTP clients decode Content-Encoding transparently).
func gunzipIfNeeded(body []byte) ([]byte, error) {
	if len(body) < 2 || body[0] != gzipMagic1 || body[1] != gzipMagic2 {
		return body, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	out, err := io.ReadAll(io.LimitReader(zr, maxDecodedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(out) > maxDecodedBytes {
		return nil, fmt.Errorf("%w: decoded body exceeds %d bytes", ErrMalformed, maxDecodedBytes)
	}
	return out, nil
}

func (p *Publisher) put(ctx context.Context, key string, plain []byte, mediaType string) error {
	z, err := gzipBytes(plain)
	if err != nil {
		return fmt.Errorf("gzip %s: %w", key, err)
	}
	opts := PutOptions{ContentType: mediaType, ContentEncoding: contentEncodingGzip, Metadata: map[string]string{metaSHA256: sha256Hex(plain)}}
	if err := p.store.Put(ctx, key, z, opts); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	p.uploaded.Add(1)
	p.bytesUploaded.Add(int64(len(z)))
	return nil
}

// PutImmutable uploads unless key exists (HEAD). It reports whether it uploaded.
func (p *Publisher) PutImmutable(ctx context.Context, key string, plain []byte, mediaType string) (bool, error) {
	_, err := p.store.Head(ctx, key)
	switch {
	case err == nil:
		p.skippedExisting.Add(1)
		return false, nil
	case !errors.Is(err, ErrNotExist):
		return false, fmt.Errorf("head %s: %w", key, err)
	}
	return true, p.put(ctx, key, plain, mediaType)
}

// PutMutable uploads unless the stored sha256 metadata equals the new content's.
func (p *Publisher) PutMutable(ctx context.Context, key string, plain []byte, mediaType string) (bool, error) {
	info, err := p.store.Head(ctx, key)
	switch {
	case err == nil:
		if info.Metadata[metaSHA256] == sha256Hex(plain) {
			p.skippedSame.Add(1)
			return false, nil
		}
	case !errors.Is(err, ErrNotExist):
		return false, fmt.Errorf("head %s: %w", key, err)
	}
	return true, p.put(ctx, key, plain, mediaType)
}

// List returns the keys under prefix.
func (p *Publisher) List(ctx context.Context, prefix string) ([]string, error) {
	return p.store.List(ctx, prefix)
}

// Exists reports whether key is stored.
func (p *Publisher) Exists(ctx context.Context, key string) (bool, error) {
	_, err := p.store.Head(ctx, key)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("head %s: %w", key, err)
}

// Get returns the plain (decoded) bytes of key, or ErrNotExist.
func (p *Publisher) Get(ctx context.Context, key string) ([]byte, error) {
	body, err := p.store.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	plain, err := gunzipIfNeeded(body)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", key, err)
	}
	return plain, nil
}
