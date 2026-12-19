// Package proxy implements the hardened GOPROXY relay behind /proxy.
//
// The upstream host is open (any public GOPROXY mirror may be used) so safety
// comes from the shape of what is relayed: GOPROXY protocol paths only, https
// upstreams only, no private destinations, forced response headers and size caps.
package proxy

import (
	"errors"
	"strings"
)

// Kind is the GOPROXY protocol resource requested.
type Kind int

const (
	// KindList is /<module>/@v/list.
	KindList Kind = iota
	// KindLatest is /<module>/@latest.
	KindLatest
	// KindInfo is /<module>/@v/<version>.info.
	KindInfo
	// KindMod is /<module>/@v/<version>.mod.
	KindMod
	// KindZip is /<module>/@v/<version>.zip.
	KindZip
)

const (
	// maxModulePathLen bounds the escaped module path. Go itself imposes no hard limit;
	// 512 covers every real module and keeps hostile inputs cheap to reject.
	maxModulePathLen = 512
	// maxVersionLen bounds the escaped version. Pseudo-versions are ~40 chars; 128 leaves room for build metadata.
	maxVersionLen = 128

	versionSegment = "/@v/"
	latestSuffix   = "/@latest"
	listName       = "list"
	// escapeChar introduces an uppercase letter in an escaped GOPROXY path ("!azure" is "Azure").
	escapeChar = '!'
)

// ErrInvalidPath is returned when a path is not a GOPROXY protocol path.
var ErrInvalidPath = errors.New("path is not a GOPROXY protocol path")

// Target is a validated GOPROXY request path.
type Target struct {
	// Path is the normalized path, always starting with "/".
	Path string
	Kind Kind
}

// ParsePath accepts only the GOPROXY paths of the protocol, in their escaped form:
//
//	/<module>/@v/list
//	/<module>/@v/<version>.info|.mod|.zip
//	/<module>/@latest
//
// Uppercase letters are never valid in an escaped path (they must be written "!" plus
// the lowercase letter), so they are rejected rather than passed through.
func ParsePath(p string) (Target, error) {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}

	if mod, ok := strings.CutSuffix(p, latestSuffix); ok {
		if !validEscapedModule(strings.TrimPrefix(mod, "/")) {
			return Target{}, ErrInvalidPath
		}
		return Target{Path: p, Kind: KindLatest}, nil
	}

	idx := strings.Index(p, versionSegment)
	if idx < 0 {
		return Target{}, ErrInvalidPath
	}
	mod, rest := strings.TrimPrefix(p[:idx], "/"), p[idx+len(versionSegment):]
	if !validEscapedModule(mod) {
		return Target{}, ErrInvalidPath
	}

	if rest == listName {
		return Target{Path: p, Kind: KindList}, nil
	}
	for suffix, kind := range map[string]Kind{".info": KindInfo, ".mod": KindMod, ".zip": KindZip} {
		if version, ok := strings.CutSuffix(rest, suffix); ok {
			if !validEscapedVersion(version) {
				return Target{}, ErrInvalidPath
			}
			return Target{Path: p, Kind: kind}, nil
		}
	}
	return Target{}, ErrInvalidPath
}

func validEscapedModule(mod string) bool {
	if mod == "" || len(mod) > maxModulePathLen {
		return false
	}
	for _, seg := range strings.Split(mod, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return validEscapedChars(mod, func(c byte) bool {
		return c == '/' || c == '.' || c == '-' || c == '_' || c == '~'
	})
}

func validEscapedVersion(v string) bool {
	if len(v) < 2 || len(v) > maxVersionLen || v[0] != 'v' {
		return false
	}
	return validEscapedChars(v, func(c byte) bool {
		return c == '.' || c == '-' || c == '+'
	})
}

// validEscapedChars checks lowercase letters, digits, extra punctuation, and "!"
// followed by exactly one lowercase letter.
func validEscapedChars(s string, extra func(byte) bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', extra(c):
		case c == escapeChar:
			if i+1 >= len(s) || s[i+1] < 'a' || s[i+1] > 'z' {
				return false
			}
			i++
		default:
			return false
		}
	}
	return true
}
