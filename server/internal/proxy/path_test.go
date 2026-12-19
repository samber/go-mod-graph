package proxy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePath(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantKind Kind
		wantPath string
		wantErr  bool
	}{
		{name: "list", in: "/github.com/samber/lo/@v/list", wantKind: KindList, wantPath: "/github.com/samber/lo/@v/list"},
		{name: "info", in: "/github.com/samber/lo/@v/v1.0.0.info", wantKind: KindInfo, wantPath: "/github.com/samber/lo/@v/v1.0.0.info"},
		{name: "mod", in: "/github.com/samber/lo/@v/v1.0.0.mod", wantKind: KindMod, wantPath: "/github.com/samber/lo/@v/v1.0.0.mod"},
		{name: "zip", in: "/github.com/samber/lo/@v/v1.0.0.zip", wantKind: KindZip, wantPath: "/github.com/samber/lo/@v/v1.0.0.zip"},
		{name: "latest", in: "/github.com/samber/lo/@latest", wantKind: KindLatest, wantPath: "/github.com/samber/lo/@latest"},
		{name: "missing leading slash is added", in: "github.com/samber/lo/@v/list", wantKind: KindList, wantPath: "/github.com/samber/lo/@v/list"},
		{name: "escaped module uppercase", in: "/github.com/!azure/azure-sdk-for-go/@v/list", wantKind: KindList, wantPath: "/github.com/!azure/azure-sdk-for-go/@v/list"},
		{name: "escaped version", in: "/github.com/!azure/x/@v/v1.0.0-!r!c1.mod", wantKind: KindMod, wantPath: "/github.com/!azure/x/@v/v1.0.0-!r!c1.mod"},
		{name: "pseudo version", in: "/golang.org/x/net/@v/v0.0.0-20210101000000-abcdef123456.info", wantKind: KindInfo, wantPath: "/golang.org/x/net/@v/v0.0.0-20210101000000-abcdef123456.info"},
		{name: "incompatible build metadata", in: "/github.com/a/b/@v/v2.0.0+incompatible.zip", wantKind: KindZip, wantPath: "/github.com/a/b/@v/v2.0.0+incompatible.zip"},
		{name: "gopkg.in module", in: "/gopkg.in/yaml.v3/@v/list", wantKind: KindList, wantPath: "/gopkg.in/yaml.v3/@v/list"},

		{name: "empty", in: "", wantErr: true},
		{name: "root", in: "/", wantErr: true},
		{name: "unknown resource", in: "/github.com/a/b/@v/v1.0.0.txt", wantErr: true},
		{name: "arbitrary path", in: "/etc/passwd", wantErr: true},
		{name: "sumdb path", in: "/sumdb/sum.golang.org/latest", wantErr: true},
		{name: "raw uppercase module", in: "/github.com/Azure/x/@v/list", wantErr: true},
		{name: "raw uppercase version", in: "/github.com/a/b/@v/v1.0.0-RC1.mod", wantErr: true},
		{name: "lone escape char", in: "/github.com/a!/@v/list", wantErr: true},
		{name: "escape before non letter", in: "/github.com/a!1/@v/list", wantErr: true},
		{name: "double escape", in: "/github.com/!!a/@v/list", wantErr: true},
		{name: "dot dot segment", in: "/github.com/../@v/list", wantErr: true},
		{name: "dot segment", in: "/github.com/./a/@v/list", wantErr: true},
		{name: "empty segment", in: "/github.com//a/@v/list", wantErr: true},
		{name: "empty module", in: "//@v/list", wantErr: true},
		{name: "empty module latest", in: "/@latest", wantErr: true},
		{name: "version without v", in: "/github.com/a/b/@v/1.0.0.info", wantErr: true},
		{name: "empty version", in: "/github.com/a/b/@v/.info", wantErr: true},
		{name: "version is only v", in: "/github.com/a/b/@v/v.info", wantErr: true},
		{name: "query smuggled in path", in: "/github.com/a/b/@v/list?x=1", wantErr: true},
		{name: "fragment smuggled in path", in: "/github.com/a/b/@v/list#x", wantErr: true},
		{name: "percent encoded dot dot", in: "/github.com/%2e%2e/@v/list", wantErr: true},
		{name: "backslash", in: `/github.com/a\b/@v/list`, wantErr: true},
		{name: "newline", in: "/github.com/a/@v/list\n", wantErr: true},
		{name: "nul byte", in: "/github.com/a\x00/@v/list", wantErr: true},
		{name: "space", in: "/github.com/a b/@v/list", wantErr: true},
		{name: "at sign in module", in: "/github.com/a@b/@v/list", wantErr: true},
		{name: "module too long", in: "/" + strings.Repeat("a", maxModulePathLen+1) + "/@v/list", wantErr: true},
		{name: "version too long", in: "/a.com/b/@v/v" + strings.Repeat("1", maxVersionLen) + ".info", wantErr: true},
		{name: "module at length cap", in: "/" + strings.Repeat("a", maxModulePathLen) + "/@v/list", wantKind: KindList, wantPath: "/" + strings.Repeat("a", maxModulePathLen) + "/@v/list"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParsePath(tt.in)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidPath)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantKind, got.Kind)
			assert.Equal(t, tt.wantPath, got.Path)
		})
	}
}
