package pages

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModuleTagsSkipsTheModuleTagWhenTooLong(t *testing.T) {
	long := "example.com/" + strings.Repeat("a", maxTagBytes)
	require.Equal(t, "modules,hub,latest,seed", moduleTags(tagHub, long, true, true))

	// The limit is on the tag itself, prefix included: 1024 bytes fit, 1025 do not.
	fit := "example.com/" + strings.Repeat("a", maxTagBytes-len(tagModulePrefix)-len("example.com/"))
	require.Contains(t, moduleTags(tagHub, fit, true, true), ","+tagModulePrefix+fit)
	require.NotContains(t, moduleTags(tagHub, fit+"a", true, true), tagModulePrefix)
}

func TestModuleTagsEscapeUppercase(t *testing.T) {
	require.Equal(t, "modules,hub,latest,seed,m:github.com/!azure/sdk", moduleTags(tagHub, "github.com/Azure/sdk", true, true))
}

func TestModuleTagsAreCloudflareSafe(t *testing.T) {
	for _, tags := range []string{
		moduleTags(tagHub, "github.com/Azure/sdk", true, true), moduleTags(tagVersion, "example.com/x", false, false),
		moduleTags(tagBadge, "example.com/x", false, true), tagsCompare, tagsTop, tagsFeed, tagsSitemap, tagsRobots, tagsNotFound,
	} {
		for _, tag := range strings.Split(tags, ",") {
			require.NotEmpty(t, tag)
			require.LessOrEqual(t, len(tag), maxTagBytes)
			for _, r := range tag {
				require.True(t, r > ' ' && r < 0x7f, "tag %q must be printable ASCII without spaces", tag)
			}
		}
	}
}
