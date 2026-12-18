package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"golang.org/x/mod/module"
)

const (
	// tmpPrefix marks in-flight writes; a crash may leave one behind, never a partial final file.
	tmpPrefix = ".tmp-"
	// Modes match what git checks out, so the tree is identical locally and in CI.
	dirMode  = 0o755
	fileMode = 0o644

	fileGoMod = "go.mod"
	fileInfo  = "info.json"
	fileGraph = "graph.json"
	fileOSV   = "@osv.json"
	// versionsDir mirrors GOPROXY layout; '@' cannot appear in module paths.
	versionsDir = "@v"
)

// Store is the on-disk data/ directory. Immutable files are written once; mutable ones atomically replaced.
type Store struct {
	root             string
	immutableWritten atomic.Int64
	mutableWritten   atomic.Int64
}

// NewStore returns a Store rooted at dir.
func NewStore(dir string) *Store { return &Store{root: dir} }

// ModuleDir is data/<escaped-module>.
func (s *Store) ModuleDir(mod string) (string, error) {
	esc, err := module.EscapePath(mod)
	if err != nil {
		return "", fmt.Errorf("escape module path %q: %w", mod, err)
	}
	return filepath.Join(s.root, filepath.FromSlash(esc)), nil
}

// VersionFile is data/<escaped-module>/@v/<escaped-version>/<name>.
func (s *Store) VersionFile(mod, ver, name string) (string, error) {
	dir, err := s.ModuleDir(mod)
	if err != nil {
		return "", err
	}
	esc, err := module.EscapeVersion(ver)
	if err != nil {
		return "", fmt.Errorf("escape version %q: %w", ver, err)
	}
	return filepath.Join(dir, versionsDir, esc, name), nil
}

// OSVFile is data/<escaped-module>/@osv.json.
func (s *Store) OSVFile(mod string) (string, error) {
	dir, err := s.ModuleDir(mod)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fileOSV), nil
}

// Exists reports whether path exists.
func Exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// WriteImmutable writes data to path unless it already exists. It never
// modifies an existing file. The returned bool tells whether a file was created.
func (s *Store) WriteImmutable(path string, data []byte) (bool, error) {
	exists, err := Exists(path)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if err := writeAtomic(path, data); err != nil {
		return false, err
	}
	s.immutableWritten.Add(1)
	return true, nil
}

// WriteMutable atomically replaces (or creates) path.
func (s *Store) WriteMutable(path string, data []byte) error {
	if err := writeAtomic(path, data); err != nil {
		return err
	}
	s.mutableWritten.Add(1)
	return nil
}

// writeAtomic writes to a temp file in the destination directory, then renames.
// Readers see the old file or the complete new one, never a partial write.
func writeAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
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
	return os.Rename(tmpName, path)
}

// GraphVersions lists the root versions of mod that already have a graph.json.
func (s *Store) GraphVersions(mod string) ([]string, error) {
	dir, err := s.ModuleDir(mod)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, versionsDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		ver, err := module.UnescapeVersion(e.Name())
		if err != nil {
			return nil, fmt.Errorf("unescape %q: %w", e.Name(), err)
		}
		ok, err := Exists(filepath.Join(dir, versionsDir, e.Name(), fileGraph))
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, ver)
		}
	}
	return out, nil
}

// CleanTemps removes stale in-flight files (tmpPrefix) left by an interrupted
// run and returns how many it removed. The crawler is the only writer, so any
// temp file present at startup is stale.
func (s *Store) CleanTemps() (int, error) {
	n := 0
	err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasPrefix(d.Name(), tmpPrefix) {
			return nil
		}
		if err := os.Remove(path); err != nil {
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
