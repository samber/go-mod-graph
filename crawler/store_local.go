package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// tmpPrefix marks in-flight writes; a crash may leave one behind, never a partial final file.
	tmpPrefix = ".tmp-"
	// Modes match what git checks out, so a local tree is identical locally and in CI.
	dirMode  = 0o755
	fileMode = 0o644
	// metaSuffix names the sidecar file holding the HTTP attributes of an object
	// (S3 object metadata has no equivalent on a plain file system).
	metaSuffix = ".meta"
)

// LocalStore is a Store on a local directory (dev runs and tests).
type LocalStore struct {
	root string
}

// NewLocalStore returns a store rooted at dir. The directory is created lazily.
func NewLocalStore(dir string) *LocalStore { return &LocalStore{root: dir} }

type localMeta struct {
	ContentType     string            `json:"content_type,omitempty"`
	ContentEncoding string            `json:"content_encoding,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// filePath maps a key to a path inside root and rejects anything that could escape it.
func (s *LocalStore) filePath(key string) (string, error) {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") || strings.HasSuffix(key, metaSuffix) {
		return "", fmt.Errorf("invalid key %q", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid key %q", key)
		}
	}
	return filepath.Join(s.root, filepath.FromSlash(path.Clean(key))), nil
}

// Head implements Store.
func (s *LocalStore) Head(_ context.Context, key string) (ObjectInfo, error) {
	p, err := s.filePath(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return ObjectInfo{}, fmt.Errorf("%s: %w", key, ErrNotExist)
	}
	if err != nil {
		return ObjectInfo{}, err
	}
	info := ObjectInfo{Size: fi.Size(), Metadata: map[string]string{}}
	data, err := os.ReadFile(p + metaSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return info, nil
	}
	if err != nil {
		return ObjectInfo{}, err
	}
	var m localMeta
	if err := json.Unmarshal(data, &m); err != nil {
		return ObjectInfo{}, fmt.Errorf("%s: %w: %v", key+metaSuffix, ErrMalformed, err)
	}
	for k, v := range m.Metadata {
		info.Metadata[strings.ToLower(k)] = v
	}
	return info, nil
}

// Exists implements Reader.
func (s *LocalStore) Exists(ctx context.Context, key string) (bool, error) {
	_, err := s.Head(ctx, key)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// Get implements Reader.
func (s *LocalStore) Get(_ context.Context, key string) ([]byte, error) {
	p, err := s.filePath(key)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", key, ErrNotExist)
	}
	return data, err
}

// Put implements Writer. The sidecar is written after the body: a crash between the
// two leaves an object without sha256, which only costs one re-upload.
func (s *LocalStore) Put(_ context.Context, key string, body []byte, opts PutOptions) error {
	p, err := s.filePath(key)
	if err != nil {
		return err
	}
	if err := writeAtomic(p, body); err != nil {
		return err
	}
	if opts.ContentType == "" && opts.ContentEncoding == "" && len(opts.Metadata) == 0 {
		return nil
	}
	meta, err := json.Marshal(localMeta(opts))
	if err != nil {
		return err
	}
	return writeAtomic(p+metaSuffix, meta)
}

// List implements Store: files under the directory prefix, without sidecars and temp files.
func (s *LocalStore) List(_ context.Context, prefix string) ([]string, error) {
	if !strings.HasSuffix(prefix, "/") {
		return nil, fmt.Errorf("invalid prefix %q: must end with /", prefix)
	}
	dir, err := s.filePath(strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return nil, err
	}
	var keys []string
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), tmpPrefix) || strings.HasSuffix(d.Name(), metaSuffix) {
			return nil
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		keys = append(keys, filepath.ToSlash(rel))
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sort.Strings(keys)
	return keys, nil
}

// writeAtomic writes to a temp file in the destination directory, then renames.
// Readers see the old file or the complete new one, never a partial write.
func writeAtomic(dest string, data []byte) (err error) {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPrefix+"*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			// Best effort: the original error is the one worth reporting.
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmpName, fileMode); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

// CleanTemps removes stale in-flight files (tmpPrefix) left by an interrupted
// run and returns how many it removed. The crawler is the only writer, so any
// temp file present at startup is stale.
func (s *LocalStore) CleanTemps() (int, error) {
	n := 0
	err := filepath.WalkDir(s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasPrefix(d.Name(), tmpPrefix) {
			return nil
		}
		if err := os.Remove(p); err != nil {
			return err
		}
		n++
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) && n == 0 {
		return 0, nil
	}
	return n, err
}
