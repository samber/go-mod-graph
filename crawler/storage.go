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
	"strings"
	"sync"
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

// ObjectInfo is what a LocalStore Head reports about a stored object.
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

// Reader reads the published tree. In production every read goes through the public data
// API (HTTPReader): traffic between the CDN and the object storage is free, requests to
// the storage API are not. Keys are slash-separated and never start with a slash.
type Reader interface {
	// Get returns the bytes as served (gzip-encoded when the transport did not decode
	// them), or ErrNotExist (wrapped).
	Get(ctx context.Context, key string) ([]byte, error)
	// Exists reports whether key is present; absence is (false, nil).
	Exists(ctx context.Context, key string) (bool, error)
}

// Writer writes the published tree. In production it is the S3 API, used for PutObject only.
type Writer interface {
	// Put creates or replaces key atomically: readers never see a partial object.
	Put(ctx context.Context, key string, body []byte, opts PutOptions) error
}

// Store reads and writes one tree: a local directory, or an HTTP reader plus an S3 writer.
type Store interface {
	Reader
	Writer
}

// splitStore reads from one backend and writes to another.
type splitStore struct {
	Reader
	Writer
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
// plain bytes, skipping uploads that would not change anything. Reads go through the
// store's Reader (the CDN in production), so the decisions below rest on what the CDN serves.
//
// A key written during the run is never read back: it is remembered here, because the CDN
// may still serve a cached 404 or an older copy for a moment.
type Publisher struct {
	store Store

	mu      sync.Mutex
	written map[string]struct{} // keys written during this run
	shas    map[string]string   // sha256 of the plain bytes of mutable keys read or written during this run

	uploaded        atomic.Int64
	bytesUploaded   atomic.Int64
	skippedExisting atomic.Int64 // immutable object already present
	skippedSame     atomic.Int64 // mutable object with identical sha256
}

// errReadAfterWrite reports a read of a key this run wrote: a bug, since the data is in memory.
var errReadAfterWrite = errors.New("read of a key written during this run")

// NewPublisher wraps store.
func NewPublisher(store Store) *Publisher {
	return &Publisher{store: store, written: map[string]struct{}{}, shas: map[string]string{}}
}

// isVersionedKey reports a per-version file (graph or raw): immutable, so no sha256 is tracked.
func isVersionedKey(key string) bool { return strings.Contains(key, "/@v/") }

func (p *Publisher) wasWritten(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.written[key]
	return ok
}

// remember records the sha256 of a mutable key's plain bytes; sha is "" for no hash.
func (p *Publisher) remember(key, sha string, written bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if written {
		p.written[key] = struct{}{}
	}
	if sha != "" && !isVersionedKey(key) {
		p.shas[key] = sha
	}
}

func (p *Publisher) knownSHA(key string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	sha, ok := p.shas[key]
	return sha, ok
}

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
	sha := sha256Hex(plain)
	opts := PutOptions{ContentType: mediaType, ContentEncoding: contentEncodingGzip, Metadata: map[string]string{metaSHA256: sha}}
	if err := p.store.Put(ctx, key, z, opts); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	p.remember(key, sha, true)
	p.uploaded.Add(1)
	p.bytesUploaded.Add(int64(len(z)))
	return nil
}

// PutImmutable uploads unless key exists. It reports whether it uploaded. A key the CDN
// wrongly reports absent (cached 404) is uploaded again: same bytes, so harmless.
func (p *Publisher) PutImmutable(ctx context.Context, key string, plain []byte, mediaType string) (bool, error) {
	found, err := p.Exists(ctx, key)
	if err != nil {
		return false, err
	}
	if found {
		p.skippedExisting.Add(1)
		return false, nil
	}
	return true, p.put(ctx, key, plain, mediaType)
}

// PutMutable uploads unless the stored content has the same sha256 as the new one. The stored
// hash comes from this run's earlier read or write of the key, else from one read of the key.
func (p *Publisher) PutMutable(ctx context.Context, key string, plain []byte, mediaType string) (bool, error) {
	sha := sha256Hex(plain)
	stored, known := p.knownSHA(key)
	if !known {
		body, err := p.store.Get(ctx, key)
		switch {
		case err == nil:
			old, derr := gunzipIfNeeded(body)
			if derr != nil {
				return false, fmt.Errorf("decode %s: %w", key, derr)
			}
			stored = sha256Hex(old)
			p.remember(key, stored, false)
		case !errors.Is(err, ErrNotExist):
			return false, fmt.Errorf("read %s: %w", key, err)
		}
	}
	if stored == sha {
		p.skippedSame.Add(1)
		return false, nil
	}
	return true, p.put(ctx, key, plain, mediaType)
}

// Exists reports whether key is stored. A key written during this run exists, without any read.
func (p *Publisher) Exists(ctx context.Context, key string) (bool, error) {
	if p.wasWritten(key) {
		return true, nil
	}
	found, err := p.store.Exists(ctx, key)
	if err != nil {
		return false, fmt.Errorf("check %s: %w", key, err)
	}
	return found, nil
}

// Get returns the plain (decoded) bytes of key, or ErrNotExist.
func (p *Publisher) Get(ctx context.Context, key string) ([]byte, error) {
	body, err := p.GetRaw(ctx, key)
	if err != nil {
		return nil, err
	}
	plain, err := gunzipIfNeeded(body)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", key, err)
	}
	p.remember(key, sha256Hex(plain), false)
	return plain, nil
}

// GetRaw returns the bytes of key as served, or ErrNotExist.
func (p *Publisher) GetRaw(ctx context.Context, key string) ([]byte, error) {
	if p.wasWritten(key) {
		return nil, fmt.Errorf("%s: %w", key, errReadAfterWrite)
	}
	return p.store.Get(ctx, key)
}

// PutRaw stores bytes exactly as given (no gzip, no sha256). Putting a key again with the
// same bytes is harmless: raw files never change, they are only ever re-uploaded identical.
func (p *Publisher) PutRaw(ctx context.Context, key string, data []byte, opts PutOptions) error {
	if err := p.store.Put(ctx, key, data, opts); err != nil {
		return fmt.Errorf("put %s: %w", key, err)
	}
	p.remember(key, "", true)
	return nil
}
