package pages

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/samber/go-mod-graph/server/internal/data"
)

func TestTruncateLeftKeepsTheTail(t *testing.T) {
	require.Equal(t, "short", truncateLeft("short", 10))
	require.Equal(t, "exactly-10", truncateLeft("exactly-10", 10))
	require.Equal(t, "…ne/example", truncateLeft("github.com/some/long/module/line/example", 11))
	require.Equal(t, "…é", truncateLeft("abcé", 2), "cuts on runes, never inside one")
	require.Equal(t, "abc", truncateLeft("abc", 1), "a limit too small for an ellipsis leaves the label alone")
}

func TestChartSVG(t *testing.T) {
	require.Empty(t, chartSVG(nil, "t"))
	require.Empty(t, chartSVG([]chartPoint{{"v1.0.0", 3}}, "t"), "one release shows no trend")

	flat := string(chartSVG([]chartPoint{{"v1.0.0", 3}, {"v1.1.0", 3}}, "flat <b>"))
	require.Contains(t, flat, "<title id=\"chart-title\">flat &lt;b&gt;</title>")
	require.NotContains(t, flat, "NaN")
	require.NotContains(t, flat, "Inf")
	require.NoError(t, xml.Unmarshal([]byte(flat), new(struct{ XMLName xml.Name })))

	many := make([]chartPoint, 200)
	for i := range many {
		many[i] = chartPoint{Version: "v1." + strings.Repeat("0", 0) + string(rune('a'+i%26)), Total: i}
	}
	svg := string(chartSVG(many, "many"))
	require.Equal(t, chartMaxPoints, strings.Count(svg, "<circle"), "the chart keeps the most recent releases")
	require.Contains(t, svg, ">199</text>", "the axis shows the maximum of the plotted points")
}

func TestBadgeSVGIsValidXML(t *testing.T) {
	for _, n := range []int{0, 7, 1234567} {
		svg := badgeSVG(n)
		require.NoError(t, xml.Unmarshal([]byte(svg), new(struct{ XMLName xml.Name })))
		require.NotContains(t, svg, "<script")
	}
	require.Greater(t, len(badgeSVG(1234567)), len(badgeSVG(7)))
}

func TestGraphSVGEscapesLabelsAndSkipsBadIndexes(t *testing.T) {
	v := &data.Version{
		Nodes: []data.Node{{Path: "example.com/root", Version: "v1.0.0"}, {Path: `example.com/<x>&"y"`, Version: "v1.0.0", Depth: 1}},
		Layout: data.Layout{
			Width: 500, Height: 108, NodeWidth: 220, NodeHeight: 28, MaxDepth: 2,
			Nodes: []data.LayoutNode{{Index: 0, X: 140, Y: 0}, {Index: 1, X: 140, Y: 80}, {Index: 9, X: 0, Y: 0}, {Index: -1}},
			Edges: []data.LayoutEdge{{From: 0, To: 1, Points: []int{250, 28, 250, 80}}, {From: 0, To: 1, Points: []int{1, 2, 3}}},
		},
	}
	svg := string(graphSVG(v, func(string) bool { return true }, "t", "d"))
	require.NoError(t, xml.Unmarshal([]byte(svg), new(struct{ XMLName xml.Name })), svg)
	require.Contains(t, svg, "example.com/&lt;x&gt;&amp;&quot;y&quot;")
	require.Equal(t, 1, strings.Count(svg, "<polyline"), "an edge with an odd number of coordinates is dropped")
	require.Equal(t, 2, strings.Count(svg, `class="g-node`), "nodes pointing outside the node list are dropped")
}

func TestParseWeek(t *testing.T) {
	for _, ok := range []string{"2026-W01", "2026-W07", "2026-W53", "2020-W53"} {
		k, valid := parseWeek(ok)
		require.True(t, valid, ok)
		require.Equal(t, ok, k.String())
	}
	for _, bad := range []string{"", "2026-W00", "2026-W54", "2025-W53", "2026-w07", "2026-7", "26-W07", "2026-W7", "2026-W07/"} {
		_, valid := parseWeek(bad)
		require.False(t, valid, bad)
	}
}

func TestWeekBounds(t *testing.T) {
	k, _ := parseWeek("2026-W07")
	require.Equal(t, time.Date(2026, 2, 9, 0, 0, 0, 0, time.UTC), k.start(), "ISO weeks start on Monday")
	k, _ = parseWeek("2026-W01")
	require.Equal(t, time.Date(2025, 12, 29, 0, 0, 0, 0, time.UTC), k.start(), "week 1 may start in the previous year")
	require.Equal(t, weekKey{2026, 1}, keyOf(time.Date(2026, 1, 4, 23, 59, 59, 0, time.UTC)))
	require.Equal(t, weekKey{2026, 2}, keyOf(time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)))
}

func TestCompleteWeeksSkipOpenAndPartialWeeks(t *testing.T) {
	releases := []data.FeedRelease{
		{Time: "2026-02-17T08:00:00Z"}, {Time: "2026-02-10T10:00:00Z"}, {Time: "2026-01-20T08:00:00Z"},
	}
	generated := time.Date(2026, 2, 20, 3, 30, 0, 0, time.UTC)
	require.Equal(t, []weekKey{{2026, 4}, {2026, 7}}, completeWeeks(data.Feed{Generated: generated, Releases: releases}), "W08 is still open")
	require.Equal(t, []weekKey{{2026, 4}, {2026, 7}, {2026, 8}}, completeWeeks(data.Feed{Generated: generated.AddDate(0, 0, 3), Releases: releases}))
	require.Empty(t, completeWeeks(data.Feed{}))
}

func TestTitleAndDescriptionStateFactsOnly(t *testing.T) {
	title, desc := titleOf("example.com/m", "v1.2.3", true, data.Stats{Direct: 1, Total: 1, Depth: 1})
	require.Equal(t, "example.com/m dependencies (v1.2.3): 1 direct, 1 total | Go Module Dependency Graph", title)
	require.Contains(t, desc, "depends on 1 module directly and 1 module in total")
	title, _ = titleOf("example.com/m", "v1.2.3", false, data.Stats{})
	require.Equal(t, "example.com/m v1.2.3 dependencies: 0 direct, 0 total | Go Module Dependency Graph", title)
}

func TestAdvisoryURL(t *testing.T) {
	require.Equal(t, "https://pkg.go.dev/vuln/GO-2026-0001", advisoryURL("GO-2026-0001"))
	require.Equal(t, "https://osv.dev/vulnerability/GHSA-aaaa-bbbb-cccc", advisoryURL("GHSA-aaaa-bbbb-cccc"))
}

func TestSplitVersionPath(t *testing.T) {
	m, v, slash, ok := splitVersionPath("github.com/Azure/x/@v1.0.0/")
	require.True(t, ok)
	require.Equal(t, "github.com/Azure/x", m)
	require.Equal(t, "v1.0.0", v)
	require.True(t, slash)
	_, v, slash, ok = splitVersionPath("github.com/a/b/@v1.0.0+incompatible")
	require.True(t, ok)
	require.Equal(t, "v1.0.0+incompatible", v)
	require.False(t, slash)
	for _, bad := range []string{"github.com/a/b", "github.com/a/b/@/", "github.com/a/b/@v1/x/", "bad module/@v1.0.0/", "/@v1.0.0/"} {
		_, _, _, ok := splitVersionPath(bad)
		require.False(t, ok, bad)
	}
}
