package pages

import (
	"html/template"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/samber/go-mod-graph/server/internal/data"
)

const (
	// graphMargin leaves room around the layout for arrow heads and stroke widths.
	graphMargin = 4
	// graphWideThreshold is 1.6x the content width (64rem = 1024px): a wider layout would shrink its
	// 12px labels below legibility, so it keeps its natural width inside a scrolling container.
	graphWideThreshold = 1640
	// graphLabelPadding is the horizontal space between a node's edge and its label.
	graphLabelPadding = 8
	// graphCharWidth is the advance of one 12px monospace glyph, rounded up; it sizes label truncation.
	graphCharWidth = 7
	// graphEllipsis marks a label cut on the left: the module's own name (the tail) stays readable.
	graphEllipsis = "…"

	// chartWidth, chartHeight and chartPadding size the version-history chart (SVG user units).
	chartWidth   = 640
	chartHeight  = 160
	chartPadding = 28
	// chartMaxPoints keeps the chart (one <circle> and <title> per release) near 8 KB.
	chartMaxPoints = 60
	chartDotRadius = 3
	// chartLabelOffset is the space between the plot area and the axis labels.
	chartLabelOffset = 14
	// chartAxisLabelGap separates the y-axis labels from the plot area.
	chartAxisLabelGap = 6

	// badge geometry follows shields.io "flat" proportions.
	badgeHeight = 20
	// badgeCharWidth is the average advance of Verdana 11px.
	badgeCharWidth  = 6.6
	badgeTextPad    = 10
	badgeLabel      = "deps"
	badgeLabelColor = "#555555"
	// badgeValueColor with white text has a 4.9:1 contrast ratio (WCAG AA).
	badgeValueColor = "#007D9C"
	badgeFontSize   = 11
	badgeTextBase   = 4 // baseline offset of 11px text, vertically centred
)

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")

func xmlEscape(s string) string { return xmlEscaper.Replace(s) }

// num formats a coordinate: at most two decimals, no trailing zeros.
func num(f float64) string {
	return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64)
}

// pathEscape returns the URL form of a module path (case preserved, never folded).
func pathEscape(p string) string { return (&url.URL{Path: p}).EscapedPath() }

// truncateLeft shortens s to at most max runes by cutting its beginning.
func truncateLeft(s string, max int) string {
	r := []rune(s)
	if len(r) <= max || max < 2 {
		return s
	}
	return graphEllipsis + string(r[len(r)-(max-1):])
}

// graphSVG draws the precomputed layout as inline SVG: nodes as <text> labels crawlers can read,
// a <title> summary, and links to the hub of every dependency that has a page.
func graphSVG(v *data.Version, hasPage func(module string) bool, title, desc string) template.HTML {
	l := v.Layout
	var b strings.Builder
	w, h := l.Width+2*graphMargin, l.Height+2*graphMargin
	// No width/height attributes: the viewBox alone lets CSS fit the SVG to its container. The
	// custom property --w carries the natural width for the CSS caps below.
	class := "graph-svg"
	if w > graphWideThreshold {
		class += " g-wide" // CSS keeps the natural width; the container scrolls
	}
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" class="` + class + `" role="img" aria-labelledby="graph-title graph-desc" style="--w:` + strconv.Itoa(w) + `" viewBox="`)
	b.WriteString(strconv.Itoa(-graphMargin) + " " + strconv.Itoa(-graphMargin) + " " + strconv.Itoa(w) + " " + strconv.Itoa(h))
	b.WriteString(`"><title id="graph-title">`)
	b.WriteString(xmlEscape(title))
	b.WriteString(`</title><desc id="graph-desc">`)
	b.WriteString(xmlEscape(desc))
	b.WriteString(`</desc><defs><marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path class="g-arrow" d="M0 0L10 5L0 10z"/></marker></defs><g>`)
	for _, e := range l.Edges {
		if len(e.Points) < 4 || len(e.Points)%2 != 0 {
			continue
		}
		b.WriteString(`<polyline class="g-edge" points="`)
		for i := 0; i < len(e.Points); i += 2 {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(strconv.Itoa(e.Points[i]) + "," + strconv.Itoa(e.Points[i+1]))
		}
		b.WriteString(`"/>`)
	}
	b.WriteString(`</g><g>`)
	maxChars := (l.NodeWidth - 2*graphLabelPadding) / graphCharWidth
	for _, n := range l.Nodes {
		if n.Index < 0 || n.Index >= len(v.Nodes) {
			continue
		}
		node := v.Nodes[n.Index]
		linked := n.Index != 0 && hasPage(node.Path)
		class := "g-node"
		if n.Index == 0 {
			class += " g-root"
		}
		if linked {
			b.WriteString(`<a href="` + xmlEscape(modulePagePath(node.Path)) + `">`)
		}
		label := truncateLeft(node.Path, maxChars)
		b.WriteString(`<g class="` + class + `">`)
		// The full path rides along as a tooltip only when the label had to be cut: the tables
		// below carry every path and version, and a title per node would double the graph size.
		if label != node.Path {
			b.WriteString(`<title>` + xmlEscape(node.Path+" "+node.Version) + `</title>`)
		}
		b.WriteString(`<rect x="` + strconv.Itoa(n.X) + `" y="` + strconv.Itoa(n.Y) + `" width="` + strconv.Itoa(l.NodeWidth) +
			`" height="` + strconv.Itoa(l.NodeHeight) + `"/>`)
		b.WriteString(`<text x="` + strconv.Itoa(n.X+graphLabelPadding) + `" y="` + strconv.Itoa(n.Y+l.NodeHeight/2) + `">` +
			xmlEscape(label) + `</text></g>`)
		if linked {
			b.WriteString(`</a>`)
		}
	}
	b.WriteString(`</g></svg>`)
	// Every dynamic part above went through xmlEscape or is an integer.
	return template.HTML(b.String())
}

// chartPoint is one release of the history chart.
type chartPoint struct {
	Version string
	Total   int
}

// chartSVG draws total dependencies per release (oldest to newest). It returns "" below two
// releases: one point shows no trend.
func chartSVG(points []chartPoint, title string) template.HTML {
	if len(points) > chartMaxPoints {
		points = points[len(points)-chartMaxPoints:]
	}
	if len(points) < 2 {
		return ""
	}
	lo, hi := points[0].Total, points[0].Total
	for _, p := range points {
		lo, hi = min(lo, p.Total), max(hi, p.Total)
	}
	span := max(hi-lo, 1) // a flat series would divide by zero: the line sits at the bottom
	innerW, innerH := float64(chartWidth-2*chartPadding), float64(chartHeight-2*chartPadding)

	var line, dots strings.Builder
	for i, p := range points {
		x := chartPadding + innerW*float64(i)/float64(len(points)-1)
		y := chartPadding + innerH - innerH*float64(p.Total-lo)/float64(span)
		cmd := "L"
		if i == 0 {
			cmd = "M"
		}
		line.WriteString(cmd + num(x) + " " + num(y) + " ")
		dots.WriteString(`<circle class="c-dot" cx="` + num(x) + `" cy="` + num(y) + `" r="` + strconv.Itoa(chartDotRadius) +
			`"><title>` + xmlEscape(p.Version+": "+strconv.Itoa(p.Total)+" dependencies") + `</title></circle>`)
	}
	labelY := chartHeight - chartPadding + chartLabelOffset
	first, last := points[0], points[len(points)-1]
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" class="chart-svg" role="img" aria-labelledby="chart-title" width="` +
		strconv.Itoa(chartWidth) + `" height="` + strconv.Itoa(chartHeight) + `" viewBox="0 0 ` + strconv.Itoa(chartWidth) + ` ` + strconv.Itoa(chartHeight) + `">`)
	b.WriteString(`<title id="chart-title">` + xmlEscape(title) + `</title>`)
	b.WriteString(`<line class="c-axis" x1="` + strconv.Itoa(chartPadding) + `" y1="` + strconv.Itoa(chartHeight-chartPadding) +
		`" x2="` + strconv.Itoa(chartWidth-chartPadding) + `" y2="` + strconv.Itoa(chartHeight-chartPadding) + `"/>`)
	b.WriteString(`<path class="c-line" d="` + strings.TrimSpace(line.String()) + `"/>` + dots.String())
	b.WriteString(`<text class="c-label" x="` + strconv.Itoa(chartPadding) + `" y="` + strconv.Itoa(labelY) + `">` + xmlEscape(first.Version) + `</text>`)
	b.WriteString(`<text class="c-label" x="` + strconv.Itoa(chartWidth-chartPadding) + `" y="` + strconv.Itoa(labelY) + `" text-anchor="end">` + xmlEscape(last.Version) + `</text>`)
	b.WriteString(`<text class="c-label" x="` + strconv.Itoa(chartPadding-chartAxisLabelGap) + `" y="` + strconv.Itoa(chartPadding) + `" text-anchor="end">` + strconv.Itoa(hi) + `</text>`)
	b.WriteString(`<text class="c-label" x="` + strconv.Itoa(chartPadding-chartAxisLabelGap) + `" y="` + strconv.Itoa(chartHeight-chartPadding) + `" text-anchor="end">` + strconv.Itoa(lo) + `</text>`)
	b.WriteString(`</svg>`)
	// Every dynamic part above went through xmlEscape or is an integer.
	return template.HTML(b.String())
}

func badgeTextWidth(text string) int {
	return int(math.Ceil(float64(len(text))*badgeCharWidth)) + badgeTextPad*2
}

// badgeSVG renders a shields.io-style flat badge "deps | N". System fonts only, no script, no
// external request.
func badgeSVG(total int) string {
	value := strconv.Itoa(total)
	labelW, valueW := badgeTextWidth(badgeLabel), badgeTextWidth(value)
	width := labelW + valueW
	accessible := badgeLabel + ": " + value
	textY := badgeHeight/2 + badgeTextBase
	h := strconv.Itoa(badgeHeight)
	return `<svg xmlns="http://www.w3.org/2000/svg" width="` + strconv.Itoa(width) + `" height="` + h + `" role="img" aria-label="` + xmlEscape(accessible) + `">` +
		`<title>` + xmlEscape(accessible) + `</title>` +
		`<clipPath id="r"><rect width="` + strconv.Itoa(width) + `" height="` + h + `" rx="3" fill="#fff"/></clipPath>` +
		`<g clip-path="url(#r)"><rect width="` + strconv.Itoa(labelW) + `" height="` + h + `" fill="` + badgeLabelColor + `"/>` +
		`<rect x="` + strconv.Itoa(labelW) + `" width="` + strconv.Itoa(valueW) + `" height="` + h + `" fill="` + badgeValueColor + `"/></g>` +
		`<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" font-size="` + strconv.Itoa(badgeFontSize) + `">` +
		`<text x="` + num(float64(labelW)/2) + `" y="` + strconv.Itoa(textY) + `">` + xmlEscape(badgeLabel) + `</text>` +
		`<text x="` + num(float64(labelW)+float64(valueW)/2) + `" y="` + strconv.Itoa(textY) + `">` + xmlEscape(value) + `</text></g></svg>`
}
