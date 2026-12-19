package data

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func testAdvisories() *AdvisoryDB {
	return NewAdvisoryDB(AdvisoriesFile{Advisories: map[string]Advisory{
		"GO-2026-0001": {
			Aliases: []string{"CVE-2026-0001"}, Summary: "fixed bug",
			Modules: map[string][]AdvisoryRange{"example.com/lib": {{Introduced: "v1.2.0", Fixed: "v1.4.0"}}},
		},
		"GO-2026-0002": {
			Summary: "never fixed",
			Modules: map[string][]AdvisoryRange{"example.com/lib": {{Introduced: "v0.0.0", Fixed: ""}}},
		},
	}})
}

func versionsHit(db *AdvisoryDB, module, version string) []string {
	var ids []string
	for _, h := range db.Affecting(module, version) {
		ids = append(ids, h.Advisory.ID)
	}
	return ids
}

func TestAdvisoryRangeBoundaries(t *testing.T) {
	db := testAdvisories()
	cases := []struct {
		version string
		want    []string
	}{
		{"v1.1.9", []string{"GO-2026-0002"}},                 // below introduced: only the open range
		{"v1.2.0", []string{"GO-2026-0001", "GO-2026-0002"}}, // introduced is inclusive
		{"v1.3.9", []string{"GO-2026-0001", "GO-2026-0002"}},
		{"v1.4.0", []string{"GO-2026-0002"}}, // fixed is exclusive
		{"v2.0.0", []string{"GO-2026-0002"}},
		{"v1.2.0-rc.1", []string{"GO-2026-0002"}}, // pre-release sorts below its release
		{"v1.3.0+incompatible", []string{"GO-2026-0001", "GO-2026-0002"}},
		{"not-semver", nil},
		{"", nil},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, versionsHit(db, "example.com/lib", tc.version), tc.version)
	}
	require.Empty(t, db.Affecting("example.com/other", "v1.3.0"))
}

func TestUnfixedAdvisoryHasEmptyFix(t *testing.T) {
	hits := testAdvisories().Affecting("example.com/lib", "v5.0.0")
	require.Len(t, hits, 1)
	require.Empty(t, hits[0].Fixed)
}

func TestIntroducedZeroCoversPseudoVersions(t *testing.T) {
	db := testAdvisories()
	require.Equal(t, []string{"GO-2026-0002"}, versionsHit(db, "example.com/lib", "v0.0.0-20200101000000-abcdef123456"))
}

func TestAdvisoryOrderIsDeterministic(t *testing.T) {
	for range 20 {
		require.Equal(t, []string{"GO-2026-0001", "GO-2026-0002"}, versionsHit(testAdvisories(), "example.com/lib", "v1.3.0"))
	}
}

func TestNilAdvisoryDB(t *testing.T) {
	var db *AdvisoryDB
	require.Empty(t, db.Affecting("m", "v1.0.0"))
	require.Zero(t, db.Len())
}

func TestRetractionsFor(t *testing.T) {
	retractions := map[string][]Retraction{"example.com/m": {
		{Low: "v1.0.0", High: "v1.0.0", Rationale: "single"},
		{Low: "v1.2.0", High: "v1.2.5", Rationale: "range"},
	}}
	r, ok := RetractionsFor(retractions, "example.com/m", "v1.0.0")
	require.True(t, ok)
	require.Equal(t, "single", r.Rationale)
	_, ok = RetractionsFor(retractions, "example.com/m", "v1.0.1")
	require.False(t, ok)
	_, ok = RetractionsFor(retractions, "example.com/m", "v1.2.5")
	require.True(t, ok, "high bound is inclusive")
	_, ok = RetractionsFor(retractions, "example.com/m", "v1.2.6")
	require.False(t, ok)
	_, ok = RetractionsFor(retractions, "example.com/m", "garbage")
	require.False(t, ok)
	_, ok = RetractionsFor(retractions, "example.com/none", "v1.0.0")
	require.False(t, ok)
}
