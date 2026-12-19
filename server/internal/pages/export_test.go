package pages

import (
	"html/template"

	"github.com/samber/go-mod-graph/server/internal/data"
)

// GraphSVGForTest renders a graph with every module linkable.
func GraphSVGForTest(v *data.Version) template.HTML {
	return graphSVG(v, func(string) bool { return true }, "t", "d")
}

// CSSForTest returns the embedded stylesheet.
func (h *Handlers) CSSForTest() []byte { return h.css }

// ChromeCSSForTest returns the embedded shared stylesheet.
func (h *Handlers) ChromeCSSForTest() []byte { return chromeCSS }
