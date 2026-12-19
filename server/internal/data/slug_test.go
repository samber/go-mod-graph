package data

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var slugSeeds = []string{
	"github.com/samber/lo",
	"github.com/gin-gonic/gin",
	"github.com/labstack/echo/v4",
	"github.com/go-chi/chi/v5",
	"github.com/spf13/cobra",
	"github.com/spf13/viper",
	"github.com/stretchr/testify",
	"gorm.io/gorm",
	"go.uber.org/zap",
	"github.com/sirupsen/logrus",
}

func mustSlugs(t *testing.T, paths []string) map[string]string {
	t.Helper()
	slugs, err := BuildSlugs(paths)
	require.NoError(t, err)
	return slugs
}

func TestSlugDropsMajorSuffixWhenUnambiguous(t *testing.T) {
	slugs := mustSlugs(t, slugSeeds)
	require.Equal(t, "echo", slugs["github.com/labstack/echo/v4"])
	require.Equal(t, "chi", slugs["github.com/go-chi/chi/v5"])
	require.Equal(t, "gorm", slugs["gorm.io/gorm"])
	require.Equal(t, "zap", slugs["go.uber.org/zap"])
}

func TestSlugsAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range mustSlugs(t, slugSeeds) {
		seen[s] = true
	}
	require.Len(t, seen, len(slugSeeds))
}

func TestSlugsAreURLSafe(t *testing.T) {
	paths := append([]string{"github.com/Azure/azure-sdk-for-go", "gopkg.in/yaml.v3"}, slugSeeds...)
	for _, s := range mustSlugs(t, paths) {
		require.Regexp(t, `^[a-z0-9]+(-[a-z0-9]+)*$`, s)
	}
}

func TestSlugsAreStable(t *testing.T) {
	base := mustSlugs(t, slugSeeds)
	reversed := make([]string, len(slugSeeds))
	for i, p := range slugSeeds {
		reversed[len(slugSeeds)-1-i] = p
	}
	extended := mustSlugs(t, append([]string{"github.com/foo/unrelated"}, slugSeeds...))
	for _, p := range slugSeeds {
		require.Equal(t, base[p], mustSlugs(t, reversed)[p])
		require.Equal(t, base[p], extended[p])
	}
}

func TestSlugsDisambiguateCollisions(t *testing.T) {
	slugs := mustSlugs(t, []string{"github.com/a/lib", "github.com/b/lib", "example.com/x/echo/v3", "example.com/x/echo/v4"})
	require.Equal(t, "a-lib", slugs["github.com/a/lib"])
	require.Equal(t, "b-lib", slugs["github.com/b/lib"])
	require.Equal(t, "echo-v3", slugs["example.com/x/echo/v3"])
	require.Equal(t, "echo-v4", slugs["example.com/x/echo/v4"])
}

func TestSlugsFailWhenNoCandidateIsUnique(t *testing.T) {
	_, err := BuildSlugs([]string{"example.com/a/b-c", "example.com/a/b.c"})
	require.ErrorContains(t, err, "cannot derive a unique slug")
}

func TestCompareSlug(t *testing.T) {
	slugs := mustSlugs(t, slugSeeds)
	got, err := CompareSlug(slugs, "github.com/gin-gonic/gin", "github.com/labstack/echo/v4")
	require.NoError(t, err)
	require.Equal(t, "gin-vs-echo", got)
	_, err = CompareSlug(slugs, "github.com/gin-gonic/gin", "nope")
	require.ErrorContains(t, err, "no slug for nope")
}

func TestSlugCandidatesOrder(t *testing.T) {
	require.Equal(t,
		[]string{"echo", "echo-v4", "labstack-echo", "labstack-echo-v4", "github-com-labstack-echo-v4"},
		SlugCandidates("github.com/labstack/echo/v4"))
}

func TestSlugDuplicateInputIsHarmless(t *testing.T) {
	slugs := mustSlugs(t, []string{"gorm.io/gorm", "gorm.io/gorm"})
	require.Equal(t, "gorm", slugs["gorm.io/gorm"])
}
